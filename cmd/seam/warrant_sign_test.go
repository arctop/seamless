package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/sshsig"
	"github.com/arctop/seamless/internal/sshsig/sshsigtest"
	"github.com/arctop/seamless/warrant"
)

var wsNow = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

// wsWarrant is a signed-tier warrant's canonical bytes.
func wsWarrant(t *testing.T, id, justification string, expires time.Time) []byte {
	t.Helper()
	issued := wsNow
	if !expires.After(issued) {
		issued = expires.Add(-time.Hour)
	}
	w := &warrant.Warrant{
		ID: id, Kind: warrant.KindAction, Audience: "example-code-host", Catalog: "example-code-host",
		CatalogHash: strings.Repeat("ab", 32), Action: "merge_change", Params: map[string]any{"method": "squash <b>now</b>"},
		Target: map[string]string{"repo": "example/app", "change": "42"}, Objects: map[string]string{"head": "sha1:" + strings.Repeat("1", 40)},
		Preconditions: []string{"checks_green"}, Tier: warrant.TierSigned, IssuedAt: issued, ExpiresAt: expires,
		Nonce:         "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		Requester:     warrant.Requester{Principal: "_example_dispatcher", Session: "cc/example", Mission: "keep main green"},
		Justification: justification,
	}
	b, err := w.Canonical()
	require.NoError(t, err)
	return b
}

// wsConsole is a stand-in for the console's warrant routes: docs maps a path
// to the bytes or JSON it answers; every sshsig post is recorded.
type wsConsole struct {
	srv   *httptest.Server
	mu    sync.Mutex
	docs  map[string][]byte
	sigs  map[string]string
	reply map[string]string
}

func newWSConsole(t *testing.T) *wsConsole {
	t.Helper()
	c := &wsConsole{docs: map[string][]byte{}, sigs: map[string]string{}, reply: map[string]string{}}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sshsig") {
			_ = r.ParseForm()
			c.sigs[r.URL.Path] = r.PostForm.Get("signature")
			_, _ = io.WriteString(w, c.reply[r.URL.Path])
			return
		}
		doc, ok := c.docs[r.URL.RequestURI()]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"no such warrant"}`)
			return
		}
		_, _ = w.Write(doc)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *wsConsole) signature(path string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sigs[path]
}

// env is a test env aimed at the stand-in, whose ssh-keygen signs with key
// and records each run; terminal says whether it may ask.
func (c *wsConsole) env(t *testing.T, key *sshsigtest.Key, terminal bool, answer string) (*env, *bytes.Buffer, *bytes.Buffer, *[][]string) {
	t.Helper()
	e, out, errb := stubEnv()
	e.stdin = strings.NewReader(answer)
	cfg := config.Defaults()
	cfg.Addr = strings.TrimPrefix(c.srv.URL, "http://")
	cfg.MCP.APIKey = "fixture-key"
	e.loadConfig = func() (config.Config, error) { return cfg, nil }
	e.terminal = func() bool { return terminal }
	e.now = func() time.Time { return wsNow }
	runs := &[][]string{}
	e.exec = func(_ context.Context, argv []string, _ io.Reader, _, _ io.Writer) (int, error) {
		*runs = append(*runs, argv)
		file := argv[len(argv)-1]
		msg, err := os.ReadFile(file)
		if err != nil {
			return 1, err
		}
		sig, err := key.Sign(argv[4], msg, sshsigtest.Options{})
		if err != nil {
			return 1, err
		}
		return 0, os.WriteFile(file+".sig", sig, 0o600)
	}
	return e, out, errb, runs
}

func wsKeyFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "id_ed25519_sk")
	require.NoError(t, os.WriteFile(path, []byte("a private key ssh-keygen reads"), 0o600))
	return path
}

// wsVerify checks sig is an SSHSIG by key over message in the warrant
// namespace.
func wsVerify(t *testing.T, key *sshsigtest.Key, message []byte, sig string) {
	t.Helper()
	signers, err := sshsig.ParseAllowedSigners([]byte(key.SignersLine("owner", warrant.Namespace) + "\n"))
	require.NoError(t, err)
	_, err = sshsig.Verify(signers, sshsig.Policy{Namespace: warrant.Namespace}, message, []byte(sig))
	require.NoError(t, err)
}

// The owner reads every field, from the very bytes signed, answers y, and
// the signature ssh-keygen made over those bytes is attached.
func TestWarrantSign_RendersSignsAndAttaches(t *testing.T) {
	const id = "01M9AWR4V00000000000000001"
	canonical := wsWarrant(t, id, "checks passed\nsecond line \u200b", wsNow.Add(26*time.Hour+30*time.Minute))
	c := newWSConsole(t)
	c.docs["/console/warrants/"+id+"/bytes"] = canonical
	c.reply["/console/warrants/"+id+"/sshsig"] = `{"signed":["` + id + `"]}`
	key, err := sshsigtest.NewKey(sshsig.KeyEd25519)
	require.NoError(t, err)
	keyFile := wsKeyFile(t)
	e, out, errb, runs := c.env(t, key, true, "y\n")

	code := dispatch(context.Background(), e, []string{"warrant", "sign", id, "--key", keyFile})
	require.Equal(t, 0, code, errb.String())
	text := out.String()
	for _, want := range []string{
		"Warrant " + id + " (action, signed tier)",
		"  Action:        merge_change in catalog example-code-host",
		"  Executor:      example-code-host",
		"    change: 42\n    repo: example/app\n",
		"    method: squash <b>now</b>\n",
		"    head: sha1 11111111 11111111 11111111 11111111 11111111\n",
		"  Preconditions: checks_green",
		"  Expires:       2026-12-08 14:30 UTC (in 26h30m)",
		"  Requester:     _example_dispatcher, session cc/example",
		"  Mission:       keep main green (self-reported)",
		"  The requester's words:\n    | checks passed\n    | second line \\u200b\n",
		"  Hash:          " + wsGroups(warrant.HashHex(canonical)),
		"Sign this warrant with " + keyFile + "? [y/N] ",
		"Signed warrant " + id + ". Its executor may claim it now.",
	} {
		require.Contains(t, text, want)
	}
	require.Len(t, *runs, 1)
	argv := (*runs)[0]
	require.Equal(t, []string{"ssh-keygen", "-Y", "sign", "-n", "seamless-warrant", "-f", keyFile}, argv[:7])
	wsVerify(t, key, canonical, c.signature("/console/warrants/"+id+"/sshsig"))
	_, err = os.Stat(argv[7])
	require.True(t, os.IsNotExist(err), "the temporary bytes are removed")
}

// No answer, no signature: a no, a question nobody can answer, a warrant that
// expired or names another id, and a missing key all stop before ssh-keygen
// runs.
func TestWarrantSign_SignsNothingUnasked(t *testing.T) {
	const id = "01M9AWR4V00000000000000001"
	c := newWSConsole(t)
	c.docs["/console/warrants/"+id+"/bytes"] = wsWarrant(t, id, "ok", wsNow.Add(time.Hour))
	c.docs["/console/warrants/01M9AWR4V00000000000000002/bytes"] = wsWarrant(t, id, "ok", wsNow.Add(time.Hour))
	c.docs["/console/warrants/01M9AWR4V00000000000000003/bytes"] = wsWarrant(t, "01M9AWR4V00000000000000003", "ok", wsNow.Add(-time.Minute))
	key, err := sshsigtest.NewKey(sshsig.KeyEd25519)
	require.NoError(t, err)
	keyFile := wsKeyFile(t)

	e, out, _, runs := c.env(t, key, true, "n\n")
	require.Equal(t, 0, dispatch(context.Background(), e, []string{"warrant", "sign", id, "--key", keyFile}))
	require.Contains(t, out.String(), "Nothing was signed.")
	require.Empty(t, *runs)

	e, _, errb, runs := c.env(t, key, false, "y\n")
	require.Equal(t, 1, dispatch(context.Background(), e, []string{"warrant", "sign", id, "--key", keyFile}))
	require.Contains(t, errb.String(), "answer the question in a terminal, or pass --yes")
	require.Empty(t, *runs)

	e, _, errb, runs = c.env(t, key, true, "y\n")
	require.Equal(t, 1, dispatch(context.Background(), e, []string{"warrant", "sign", "01M9AWR4V00000000000000002", "--key", keyFile}))
	require.Contains(t, errb.String(), "the console answered warrant "+id)
	require.Equal(t, 1, dispatch(context.Background(), e, []string{"warrant", "sign", "01M9AWR4V00000000000000003", "--key", keyFile}))
	require.Contains(t, errb.String(), "expired at")
	require.Equal(t, 1, dispatch(context.Background(), e, []string{"warrant", "sign", id, "--key", filepath.Join(t.TempDir(), "none")}))
	require.Contains(t, errb.String(), "--key")
	require.Equal(t, 1, dispatch(context.Background(), e, []string{"warrant", "sign", "01M9AWR4V0000000000000000X", "--key", keyFile}))
	require.Contains(t, errb.String(), "no such warrant")
	require.Empty(t, *runs)
	require.Empty(t, c.signature("/console/warrants/"+id+"/sshsig"))

	// --yes signs without a terminal, after printing the fields.
	c.reply["/console/warrants/"+id+"/sshsig"] = `{"signed":["` + id + `"]}`
	e, out, errb, runs = c.env(t, key, false, "")
	require.Equal(t, 0, dispatch(context.Background(), e, []string{"warrant", "sign", id, "--key", keyFile, "--yes", "--json"}), errb.String())
	require.Contains(t, out.String(), "Warrant "+id)
	require.Contains(t, out.String(), `{"signed":["`+id+`"]}`)
	require.Len(t, *runs, 1)
}

// A batch: every warrant it lists is printed from bytes whose hash is the
// one listed, and one signature over the batch's bytes is attached. Bytes
// that do not hash to the listed hash stop it.
func TestWarrantSign_Batch(t *testing.T) {
	const a, b, batchID = "01M9AWR4V00000000000000001", "01M9AWR4V00000000000000002", "01M9AWR4V0000000000000000B"
	wa := wsWarrant(t, a, "first", wsNow.Add(time.Hour))
	wb := wsWarrant(t, b, "second", wsNow.Add(2*time.Hour))
	batch, err := (&warrant.Batch{ID: batchID, IssuedAt: wsNow, Warrants: []string{warrant.HashHex(wa), warrant.HashHex(wb)}}).Canonical()
	require.NoError(t, err)
	page, err := json.Marshal(map[string]any{"view": "batch", "members": []map[string]string{
		{"id": a, "hash": warrant.HashHex(wa)}, {"id": b, "hash": warrant.HashHex(wb)}}})
	require.NoError(t, err)
	c := newWSConsole(t)
	c.docs["/console/warrants/"+batchID+"/bytes"] = batch
	c.docs["/console/warrants/"+batchID+"?format=json"] = page
	c.docs["/console/warrants/"+a+"/bytes"] = wa
	c.docs["/console/warrants/"+b+"/bytes"] = wb
	c.reply["/console/warrants/"+batchID+"/sshsig"] = `{"signed":["` + a + `","` + b + `"]}`
	key, err := sshsigtest.NewKey(sshsig.KeyEd25519)
	require.NoError(t, err)
	keyFile := wsKeyFile(t)

	e, out, errb, _ := c.env(t, key, true, "yes\n")
	require.Equal(t, 0, dispatch(context.Background(), e, []string{"warrant", "sign", batchID, "--key", keyFile}), errb.String())
	text := out.String()
	require.Contains(t, text, "Batch "+batchID+": one signature over its hash signs exactly these 2 warrants.")
	require.Contains(t, text, "1 of 2. Warrant "+a)
	require.Contains(t, text, "2 of 2. Warrant "+b)
	require.Contains(t, text, "    | second\n")
	require.Contains(t, text, "Sign these 2 warrants (one signature over the batch) with "+keyFile+"? [y/N] ")
	require.Contains(t, text, "Signed 2 warrants: "+a+", "+b+".")
	wsVerify(t, key, batch, c.signature("/console/warrants/"+batchID+"/sshsig"))

	// The console sends other bytes for a member than the batch lists.
	c.mu.Lock()
	c.docs["/console/warrants/"+b+"/bytes"] = wsWarrant(t, b, "changed", wsNow.Add(2*time.Hour))
	c.sigs = map[string]string{}
	c.mu.Unlock()
	e, _, errb, runs := c.env(t, key, true, "y\n")
	require.Equal(t, 1, dispatch(context.Background(), e, []string{"warrant", "sign", batchID, "--key", keyFile}))
	require.Contains(t, errb.String(), "not the "+warrant.HashHex(wb)+" batch "+batchID+" lists")
	require.Empty(t, *runs)
	require.Empty(t, c.signature("/console/warrants/"+batchID+"/sshsig"))
}
