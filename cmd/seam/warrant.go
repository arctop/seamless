package main

// seam warrant verify -- verify a warrant and its proof offline, as an
// executor does, for executors that cannot link the Go package
// (github.com/arctop/seamless/warrant). It reads files and nothing else: no
// config, no daemon, no network. An executor runs it after fetching a
// warrant and before claiming it.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/arctop/seamless/warrant"
)

var warrantVerifyCmd = spec("warrant verify", groupWarrants, "verify a warrant and its proof offline, as an executor does (no daemon, no config)",
	noArgs(), bindWarrantVerify, runWarrantVerify).withLong(`Runs the verification spec's checks 1 to 10 over one warrant, in order, from
files alone: it loads no config and never contacts a daemon, so it runs
anywhere an executor does. The spec is the "Verify a warrant (for executors)"
page; this is the Go library's Verify (github.com/arctop/seamless/warrant)
behind a command line.

--keys is the document seamlessd approvers export --warrants prints;
--signers an allowed_signers file whose keys may sign in namespace
seamless-warrant. Repeat --catalog for each older catalog version the
executor still accepts. Leave --proof out for an automatic warrant.

On success it prints the warrant's id, hash and nonce: claim the warrant with
that hash, record the nonce until the time it names, and only then act.
Without --spent the nonce is checked against nothing, and the output says so.

Exit status: 0 when every check passed; 3 when the warrant was refused, with
the refusal code on stderr (and, with --json, as "code" on stdout); 1 when it
could not be judged (a file missing or invalid); 2 for a bad command line.
Act only on 0.`)

// wvExitRefused is the exit status of a refused warrant: apart from 1 (it
// could not be judged) and 2 (the command line), so a script can tell them.
const wvExitRefused = 3

// wvMaxFile bounds every file the command reads; the largest real one, a
// batch proof, is a few hundred kilobytes.
const wvMaxFile = 4 << 20

type warrantVerifyOpts struct {
	audience  *string
	catalogs  *[]string
	keys      *string
	signers   *string
	canonical *string
	proof     *string
	spent     *string
	now       *time.Time
	asJSON    *bool
}

// wvFilesValue is a repeatable file flag.
type wvFilesValue struct{ files *[]string }

func (v wvFilesValue) String() string {
	if v.files == nil {
		return ""
	}
	return strings.Join(*v.files, ",")
}

func (v wvFilesValue) Set(s string) error {
	*v.files = append(*v.files, s)
	return nil
}

// wvTimeValue is an RFC 3339 time flag, refused at parse time when it is not
// one.
type wvTimeValue struct{ t *time.Time }

func (v wvTimeValue) String() string {
	if v.t == nil || v.t.IsZero() {
		return ""
	}
	return v.t.Format(time.RFC3339)
}

func (v wvTimeValue) Set(s string) error {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return errors.New("want an RFC 3339 time such as 2026-12-07T23:20:00Z")
	}
	*v.t = t
	return nil
}

func bindWarrantVerify(fs *flag.FlagSet) *warrantVerifyOpts {
	o := &warrantVerifyOpts{catalogs: new([]string), now: new(time.Time)}
	o.audience = fs.String("audience", "", "the executor's own `NAME` (required)")
	fs.Var(wvFilesValue{files: o.catalogs}, "catalog", "the executor's catalog document `FILE` (required; repeatable)")
	o.keys = fs.String("keys", "", "the pinned seamless.warrant-keys/1 `FILE`")
	o.signers = fs.String("signers", "", "an allowed_signers `FILE` for SSHSIG proofs")
	o.canonical = fs.String("canonical", "", "the warrant's canonical bytes `FILE`, - for stdin (required)")
	o.proof = fs.String("proof", "", "the proof record `FILE` (none for an automatic warrant)")
	o.spent = fs.String("spent", "", "the spent nonces `FILE`, one per line")
	fs.Var(wvTimeValue{t: o.now}, "now", "judge expiry at `TIME` (RFC 3339) instead of now")
	o.asJSON = jsonFlag(fs, "print the result as JSON")
	return o
}

// wvRefusedError is a refused warrant: exit 3.
type wvRefusedError struct{ err error }

func (e *wvRefusedError) Error() string     { return e.err.Error() }
func (e *wvRefusedError) Unwrap() error     { return e.err }
func (e *wvRefusedError) seamExitCode() int { return wvExitRefused }

func runWarrantVerify(ctx context.Context, e *env, o *warrantVerifyOpts, _ []string) error {
	switch {
	case strings.TrimSpace(*o.audience) == "":
		return errors.New("--audience is required: the executor's own name, which a warrant's audience must equal")
	case len(*o.catalogs) == 0:
		return errors.New("--catalog is required: the executor's catalog document, whose hash warrants carry")
	case *o.canonical == "":
		return errors.New("--canonical is required: the file holding the warrant's canonical bytes")
	}
	v := &warrant.Verifier{Audience: *o.audience, Nonces: &warrant.MemoryNonces{}}
	for _, path := range *o.catalogs {
		raw, err := wvRead(e, path)
		if err != nil {
			return err
		}
		c, err := warrant.ParseCatalog(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		v.Catalogs = append(v.Catalogs, c)
	}
	if *o.keys != "" {
		raw, err := wvRead(e, *o.keys)
		if err != nil {
			return err
		}
		if v.Keys, err = warrant.ParseKeys(raw); err != nil {
			return fmt.Errorf("%s: %w", *o.keys, err)
		}
	}
	if *o.signers != "" {
		raw, err := wvRead(e, *o.signers)
		if err != nil {
			return err
		}
		if v.Signers, err = warrant.ParseSSHSigners(raw); err != nil {
			return fmt.Errorf("%s: %w", *o.signers, err)
		}
	}
	spentChecked := *o.spent != ""
	if spentChecked {
		raw, err := wvRead(e, *o.spent)
		if err != nil {
			return err
		}
		sc := bufio.NewScanner(bytes.NewReader(raw))
		for sc.Scan() {
			if n := strings.TrimSpace(sc.Text()); n != "" {
				if err := v.Nonces.Spend(ctx, n, time.Time{}); err != nil && warrant.CodeOf(err) != warrant.CodeReplayed {
					return err
				}
			}
		}
		if err := sc.Err(); err != nil {
			return fmt.Errorf("%s: %w", *o.spent, err)
		}
	}
	req := warrant.Request{Now: *o.now}
	if req.Now.IsZero() {
		req.Now = e.clock()
	}
	var err error
	if req.Canonical, err = wvRead(e, *o.canonical); err != nil {
		return err
	}
	if *o.proof != "" {
		if req.Proof, err = wvRead(e, *o.proof); err != nil {
			return err
		}
	}

	got, err := v.Verify(ctx, req)
	if code := warrant.CodeOf(err); code != "" {
		if *o.asJSON {
			var r *warrant.Refusal
			errors.As(err, &r)
			if werr := wvJSON(e.stdout, map[string]any{"result": "refused", "code": string(code), "detail": r.Detail}); werr != nil {
				return werr
			}
		}
		return &wvRefusedError{err: err}
	}
	if err != nil {
		return err
	}
	w := got.Warrant
	if *o.asJSON {
		out := map[string]any{
			"result": "ok", "id": w.ID, "hash": got.HashHex(), "audience": w.Audience, "catalog": w.Catalog,
			"action": w.Action, "kind": w.Kind, "tier": w.Tier, "nonce": w.Nonce,
			"keep_nonce_until": warrant.FormatTime(got.KeepNonceUntil), "nonce_checked": spentChecked,
			"expires_at": warrant.FormatTime(w.ExpiresAt),
		}
		if got.Proof != "" {
			out["proof"], out["covers"], out["signer"], out["signer_name"], out["sign_count"] =
				got.Proof, got.Covers, got.Signer, got.SignerName, got.SignCount
		}
		if got.Batch != nil {
			out["batch"], out["batch_hash"] = got.Batch.ID, fmt.Sprintf("%x", got.BatchHash)
		}
		return wvJSON(e.stdout, out)
	}
	fmt.Fprintf(e.stdout, "ok: warrant %s (%s/%s for %s), hash %s\n", w.ID, w.Catalog, w.Action, w.Audience, got.HashHex())
	switch {
	case got.Proof == "":
		fmt.Fprintln(e.stdout, "proof: none, tier automatic (the action accepts it)")
	case got.Covers == warrant.CoversBatch:
		fmt.Fprintf(e.stdout, "proof: %s by %s (%s), over batch %s (%x)\n", got.Proof, got.Signer, got.SignerName, got.Batch.ID, got.BatchHash)
	default:
		fmt.Fprintf(e.stdout, "proof: %s by %s (%s), over the warrant\n", got.Proof, got.Signer, got.SignerName)
	}
	if spentChecked {
		fmt.Fprintf(e.stdout, "nonce: %s, not spent; record it before acting and keep it until %s\n", w.Nonce, warrant.FormatTime(got.KeepNonceUntil))
	} else {
		fmt.Fprintf(e.stdout, "nonce: %s, NOT checked (no --spent); record it before acting and keep it until %s\n", w.Nonce, warrant.FormatTime(got.KeepNonceUntil))
	}
	return nil
}

// wvRead reads one input file, - meaning stdin, at most wvMaxFile bytes.
func wvRead(e *env, path string) ([]byte, error) {
	var r io.Reader
	if path == "-" {
		r = e.stdin
	} else {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	raw, err := io.ReadAll(io.LimitReader(r, wvMaxFile+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(raw) > wvMaxFile {
		return nil, fmt.Errorf("%s: over %d bytes, larger than any warrant input", path, wvMaxFile)
	}
	return raw, nil
}

func wvJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
