package main

// seam warrant sign -- the owner signs a warrant (or a batch) with an SSH key
// of their own, in their own terminal. It fetches the canonical bytes from the
// console, renders every field from those very bytes here -- so a console page
// that lied could not change what the owner approves -- asks, signs them with
// ssh-keygen -Y sign in namespace seamless-warrant, and attaches the signature
// (POST /console/warrants/<id>/sshsig), where Seamless checks it before it
// signs the warrant. Its executor verifies it again, offline.
//
// It is the owner's command: the console refuses a process an agent started.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/jcs"
	"github.com/arctop/seamless/warrant"
)

var warrantSignCmd = spec("warrant sign", groupWarrants, "sign a warrant or a batch with your SSH key, after reading it in your terminal (the owner)",
	exactly(1, "id"), bindWarrantSign, runWarrantSign).withLong(`Fetches the warrant's canonical bytes (or a batch's, and every warrant it
lists) from the console, prints every field read from those bytes, and asks
before it signs. It then runs ssh-keygen -Y sign -n seamless-warrant -f <key>
over exactly those bytes and attaches the signature, which Seamless checks
before the warrant is signed.

A security key (sk-ssh-ed25519, sk-ecdsa) must have been made with
ssh-keygen -O verify-required, so that its signature records your PIN: one
without user verification is refused. Seamless checks the key against
warrants.ssh_signers when that is set; the executor verifies it in every case.

Run it in your own terminal: the console refuses a process an agent started.
--yes skips the question, for a terminal that cannot answer one.`)

type warrantSignOpts struct {
	key    *string
	yes    *bool
	asJSON *bool
}

func bindWarrantSign(fs *flag.FlagSet) *warrantSignOpts {
	return &warrantSignOpts{
		key:    fs.String("key", "", "the SSH private key `FILE` to sign with (required), as ssh-keygen -f takes it"),
		yes:    fs.Bool("yes", false, "sign without asking, after the fields are printed"),
		asJSON: jsonFlag(fs, "print the console's answer as JSON"),
	}
}

// wsSigned is the sshsig route's answer.
type wsSigned struct {
	Signed []string `json:"signed"`
}

// wsBatchPage is the part of a batch's console page this reads: which
// warrant each listed hash is.
type wsBatchPage struct {
	View    string `json:"view"`
	Members []struct {
		ID   string `json:"id"`
		Hash string `json:"hash"`
	} `json:"members"`
}

func runWarrantSign(ctx context.Context, e *env, o *warrantSignOpts, pos []string) error {
	id := strings.TrimSpace(pos[0])
	if strings.TrimSpace(*o.key) == "" {
		return errors.New("--key is required: the SSH private key to sign with, as ssh-keygen -f takes it")
	}
	if _, err := os.Stat(*o.key); err != nil {
		return fmt.Errorf("--key: %w", err)
	}
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	base := "/console/warrants/" + url.PathEscape(id)
	canonical, err := accessCallVia(nil, cfg, http.MethodGet, base+"/bytes", nil)
	if err != nil {
		return fmt.Errorf("warrant %s: %w", id, err)
	}
	now := e.clock()
	hash := warrant.HashHex(canonical)
	what := "this warrant"
	if w, werr := warrant.ParseWarrant(canonical); werr == nil {
		if w.ID != id {
			return fmt.Errorf("the console answered warrant %s for %s: nothing was signed", printable(w.ID), id)
		}
		if err := wsCheckOpen(w, now); err != nil {
			return err
		}
		wsRender(e.stdout, w, hash, now)
	} else {
		b, berr := warrant.ParseBatch(canonical)
		if berr != nil {
			return fmt.Errorf("the bytes the console sent for %s are neither a warrant (%w) nor a batch (%w): nothing was signed", id, werr, berr)
		}
		if b.ID != id {
			return fmt.Errorf("the console answered batch %s for %s: nothing was signed", printable(b.ID), id)
		}
		if err := wsRenderBatch(e, cfg, base, b, hash, now); err != nil {
			return err
		}
		what = fmt.Sprintf("these %d warrants (one signature over the batch)", len(b.Warrants))
	}
	if !*o.yes {
		if !e.isTerminal() {
			return errors.New("nothing was signed: answer the question in a terminal, or pass --yes once you have read the fields above")
		}
		fmt.Fprintf(e.stdout, "\nSign %s with %s? [y/N] ", what, *o.key)
		line, err := bufio.NewReader(e.stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("reading your answer: %w", err)
		}
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			fmt.Fprintln(e.stdout, "Nothing was signed.")
			return nil
		}
	}
	sig, err := wsSign(ctx, e, *o.key, id, canonical)
	if err != nil {
		return err
	}
	answer, err := accessCallVia(nil, cfg, http.MethodPost, base+"/sshsig", url.Values{"signature": {string(sig)}})
	if err != nil {
		return fmt.Errorf("the signature was not attached: %w", err)
	}
	if *o.asJSON {
		return writeRaw(e.stdout, answer)
	}
	var got wsSigned
	if err := json.Unmarshal(answer, &got); err != nil {
		return fmt.Errorf("unreadable console response from %s/sshsig: %w", base, err)
	}
	if len(got.Signed) == 1 {
		fmt.Fprintf(e.stdout, "Signed warrant %s. Its executor may claim it now.\n", printable(got.Signed[0]))
		return nil
	}
	fmt.Fprintf(e.stdout, "Signed %d warrants: %s. Their executors may claim them now.\n", len(got.Signed), printable(strings.Join(got.Signed, ", ")))
	return nil
}

// wsCheckOpen refuses, before a PIN is asked for, a warrant that cannot be
// signed: automatic, or expired.
func wsCheckOpen(w *warrant.Warrant, now time.Time) error {
	switch {
	case w.Tier != warrant.TierSigned:
		return fmt.Errorf("warrant %s runs at the %s tier: no signature is needed", w.ID, w.Tier)
	case !now.Before(w.ExpiresAt):
		return fmt.Errorf("warrant %s expired at %s: nothing was signed", w.ID, w.ExpiresAt.UTC().Format("2006-01-02 15:04 UTC"))
	}
	return nil
}

// wsRenderBatch prints every warrant b lists, fetching each one's bytes and
// checking their hash is the one b lists: what the signature covers is the
// list of hashes, so each is shown from bytes that have it.
func wsRenderBatch(e *env, cfg config.Config, base string, b *warrant.Batch, hash string, now time.Time) error {
	var page wsBatchPage
	if err := accessGetVia(nil, cfg, base+"?format=json", &page); err != nil {
		return fmt.Errorf("batch %s: %w", b.ID, err)
	}
	ids := map[string]string{}
	for _, m := range page.Members {
		ids[m.Hash] = m.ID
	}
	fmt.Fprintf(e.stdout, "Batch %s: one signature over its hash signs exactly these %d warrants.\n", b.ID, len(b.Warrants))
	fmt.Fprintf(e.stdout, "  Batch hash:  %s\n", wsGroups(hash))
	for i, h := range b.Warrants {
		id, ok := ids[h]
		if !ok {
			return fmt.Errorf("batch %s lists warrant hash %s, which the console does not show: nothing was signed", b.ID, h)
		}
		raw, err := accessCallVia(nil, cfg, http.MethodGet, "/console/warrants/"+url.PathEscape(id)+"/bytes", nil)
		if err != nil {
			return fmt.Errorf("warrant %s: %w", id, err)
		}
		if got := warrant.HashHex(raw); got != h {
			return fmt.Errorf("the bytes the console sent for warrant %s hash to %s, not the %s batch %s lists: nothing was signed", id, got, h, b.ID)
		}
		w, err := warrant.ParseWarrant(raw)
		if err != nil {
			return fmt.Errorf("warrant %s: %w", id, err)
		}
		if err := wsCheckOpen(w, now); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "\n%d of %d. ", i+1, len(b.Warrants))
		wsRender(e.stdout, w, h, now)
	}
	return nil
}

// wsRender prints w's fields, each read from its canonical bytes; strings
// show their invisible and reordering characters as escapes (printable).
func wsRender(out io.Writer, w *warrant.Warrant, hash string, now time.Time) {
	fmt.Fprintf(out, "Warrant %s (%s, %s tier)\n", w.ID, w.Kind, w.Tier)
	fmt.Fprintf(out, "  Action:        %s in catalog %s\n", w.Action, w.Catalog)
	fmt.Fprintf(out, "  Executor:      %s\n", w.Audience)
	fmt.Fprintf(out, "  Catalog hash:  %s\n", w.CatalogHash)
	wsMap(out, "Parameters", wsParams(w.Params))
	wsMap(out, "Target", wsStrings(w.Target))
	if len(w.Objects) > 0 {
		fmt.Fprintln(out, "  Objects:")
		for _, k := range slices.Sorted(maps.Keys(w.Objects)) {
			alg, hex, _ := strings.Cut(w.Objects[k], ":")
			fmt.Fprintf(out, "    %s: %s %s\n", printable(k), alg, wsGroups(hex))
		}
	}
	if len(w.Preconditions) > 0 {
		fmt.Fprintf(out, "  Preconditions: %s (the executor checks each immediately before acting)\n", printable(strings.Join(w.Preconditions, ", ")))
	}
	if s := w.Scope; s != nil {
		fmt.Fprintln(out, "  Scope:")
		fmt.Fprintf(out, "    accounts: %s\n", printable(wsList(s.Accounts)))
		fmt.Fprintf(out, "    projects: %s\n", printable(wsList(s.Projects)))
		fmt.Fprintf(out, "    plans: %s\n", printable(wsList(s.Plans)))
		fmt.Fprintf(out, "    session budget: %d, urgent: %t, renewal period: %ds\n", s.SessionBudget, s.Urgent, s.RenewalPeriodS)
	}
	if w.Chain != "" {
		fmt.Fprintf(out, "  Chain:         %s\n", printable(w.Chain))
	}
	if w.Renews != "" {
		fmt.Fprintf(out, "  Renews:        %s\n", printable(w.Renews))
	}
	for _, a := range w.Attachments {
		fmt.Fprintf(out, "  Attachment:    %s (sha256 %s)\n", printable(a.Note), a.SHA256)
	}
	fmt.Fprintf(out, "  Expires:       %s (%s)\n", w.ExpiresAt.UTC().Format("2006-01-02 15:04 UTC"), wsLeft(w.ExpiresAt.Sub(now)))
	fmt.Fprintf(out, "  Issued:        %s\n", w.IssuedAt.UTC().Format("2006-01-02 15:04 UTC"))
	fmt.Fprintf(out, "  Requester:     %s, session %s\n", printable(w.Requester.Principal), printable(w.Requester.Session))
	if w.Requester.Mission != "" {
		fmt.Fprintf(out, "  Mission:       %s (self-reported)\n", printable(w.Requester.Mission))
	}
	fmt.Fprintln(out, "  The requester's words:")
	if w.Justification == "" {
		fmt.Fprintln(out, "    (none given)")
	} else {
		for line := range strings.SplitSeq(w.Justification, "\n") {
			fmt.Fprintf(out, "    | %s\n", printable(line))
		}
	}
	fmt.Fprintf(out, "  Hash:          %s\n", wsGroups(hash))
}

// wsField is one key and its value as printed.
type wsField struct{ key, value string }

func wsParams(m map[string]any) []wsField {
	out := make([]wsField, 0, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		v := m[k]
		if s, ok := v.(string); ok {
			out = append(out, wsField{k, printable(s)})
			continue
		}
		b, err := jcs.Encode(v)
		if err != nil {
			out = append(out, wsField{k, fmt.Sprintf("(no canonical form: %v)", err)})
			continue
		}
		out = append(out, wsField{k, printable(string(b))})
	}
	return out
}

func wsStrings(m map[string]string) []wsField {
	out := make([]wsField, 0, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		out = append(out, wsField{k, printable(m[k])})
	}
	return out
}

func wsMap(out io.Writer, title string, fields []wsField) {
	if len(fields) == 0 {
		fmt.Fprintf(out, "  %s: none\n", title)
		return
	}
	fmt.Fprintf(out, "  %s:\n", title)
	for _, f := range fields {
		fmt.Fprintf(out, "    %s: %s\n", printable(f.key), f.value)
	}
}

func wsList(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}

// wsGroups is a hex hash in groups of eight, as the console shows it.
func wsGroups(hex string) string {
	var parts []string
	for len(hex) > 8 {
		parts = append(parts, hex[:8])
		hex = hex[8:]
	}
	if hex != "" {
		parts = append(parts, hex)
	}
	return strings.Join(parts, " ")
}

// wsLeft says how long until the expiry, in hours and minutes.
func wsLeft(d time.Duration) string {
	if d <= 0 {
		return "expired"
	}
	d = d.Round(time.Minute)
	h, m := int(d.Hours()), int(d.Minutes())%60
	switch {
	case h == 0:
		return fmt.Sprintf("in %dm", m)
	case m == 0:
		return fmt.Sprintf("in %dh", h)
	}
	return fmt.Sprintf("in %dh%02dm", h, m)
}

// wsSign signs canonical with ssh-keygen in namespace seamless-warrant and
// returns the armored signature. The bytes go to a private temporary file,
// which ssh-keygen signs to <file>.sig; ssh-keygen talks to the owner (the
// PIN, the touch) on the terminal itself.
func wsSign(ctx context.Context, e *env, key, id string, canonical []byte) ([]byte, error) {
	dir, err := os.MkdirTemp("", "seam-warrant-sign-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, "warrant-"+filepath.Base(id)+".json")
	if err := os.WriteFile(file, canonical, 0o600); err != nil {
		return nil, err
	}
	code, err := e.run(ctx, []string{"ssh-keygen", "-Y", "sign", "-n", warrant.Namespace, "-f", key, file}, e.stdin, e.stderr, e.stderr)
	if err != nil {
		return nil, fmt.Errorf("could not run ssh-keygen: %w", err)
	}
	if code != 0 {
		return nil, fmt.Errorf("ssh-keygen -Y sign exited %d: nothing was signed", code)
	}
	sig, err := os.ReadFile(file + ".sig")
	if err != nil {
		return nil, fmt.Errorf("ssh-keygen wrote no signature: %w", err)
	}
	return sig, nil
}
