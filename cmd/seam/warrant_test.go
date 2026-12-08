package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// wvVector is the part of a warrant test vector (warrant/testdata/vectors)
// the command reads.
type wvVector struct {
	Name           string          `json:"name"`
	Audience       string          `json:"audience"`
	Now            string          `json:"now"`
	Keys           json.RawMessage `json:"keys"`
	AllowedSigners string          `json:"allowed_signers"`
	Catalog        json.RawMessage `json:"catalog"`
	Canonical      string          `json:"canonical"`
	Proof          json.RawMessage `json:"proof"`
	Spent          []string        `json:"spent"`
	Expect         string          `json:"expect"`
	Then           string          `json:"then"`
}

// wvArgs writes a vector's inputs to files and returns the command line
// that verifies it, with spent as the --spent file's nonces.
func wvArgs(t *testing.T, v wvVector, spent []string) []string {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, body []byte) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, body, 0o600))
		return path
	}
	canonical, err := base64.RawURLEncoding.DecodeString(v.Canonical)
	require.NoError(t, err)
	args := []string{"warrant", "verify", "--audience", v.Audience, "--now", v.Now,
		"--catalog", write("catalog.json", v.Catalog), "--keys", write("keys.json", v.Keys),
		"--signers", write("allowed_signers", []byte(v.AllowedSigners)), "--canonical", write("warrant.json", canonical)}
	if len(v.Proof) > 0 && string(v.Proof) != "null" {
		args = append(args, "--proof", write("proof.json", v.Proof))
	}
	if spent != nil {
		args = append(args, "--spent", write("spent", []byte(strings.Join(spent, "\n")+"\n")))
	}
	return args
}

func wvVectors(t *testing.T) []wvVector {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("..", "..", "warrant", "testdata", "vectors", "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	var out []wvVector
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		var v wvVector
		require.NoError(t, json.Unmarshal(raw, &v), path)
		out = append(out, v)
	}
	return out
}

// Every warrant test vector gives its result through the command: exit 0
// for ok, 3 with the code for a refusal. The replay pair's second run
// passes the first run's nonce as spent. None of it needs a config or a
// daemon (stubEnv has neither).
func TestWarrantVerify_Vectors(t *testing.T) {
	for _, v := range wvVectors(t) {
		t.Run(v.Name, func(t *testing.T) {
			e, out, errb := stubEnv()
			code := dispatch(context.Background(), e, wvArgs(t, v, v.Spent))
			wvRequireResult(t, v.Expect, code, out.String(), errb.String())
			if v.Then == "" {
				return
			}
			var first struct {
				Nonce string `json:"nonce"`
			}
			e, out, _ = stubEnv()
			require.Equal(t, 0, dispatch(context.Background(), e, append(wvArgs(t, v, v.Spent), "--json")))
			require.NoError(t, json.Unmarshal(out.Bytes(), &first))
			e, out, errb = stubEnv()
			code = dispatch(context.Background(), e, wvArgs(t, v, append(v.Spent, first.Nonce)))
			wvRequireResult(t, v.Then, code, out.String(), errb.String())
		})
	}
}

func wvRequireResult(t *testing.T, want string, code int, stdout, stderr string) {
	t.Helper()
	if want == "ok" {
		require.Equal(t, 0, code, stderr)
		require.True(t, strings.HasPrefix(stdout, "ok: warrant "), stdout)
		return
	}
	require.Equal(t, wvExitRefused, code, "stdout %q stderr %q", stdout, stderr)
	require.Contains(t, stderr, "warrant refused: "+want+":")
	require.Empty(t, stdout)
}

func TestWarrantVerify_Output(t *testing.T) {
	byName := map[string]wvVector{}
	for _, v := range wvVectors(t) {
		byName[v.Name] = v
	}

	e, out, _ := stubEnv()
	require.Equal(t, 0, dispatch(context.Background(), e, wvArgs(t, byName["ok-batch-passkey"], nil)))
	require.Contains(t, out.String(), "proof: passkey by ")
	require.Contains(t, out.String(), "over batch ")
	require.Contains(t, out.String(), "NOT checked (no --spent)")

	e, out, _ = stubEnv()
	require.Equal(t, 0, dispatch(context.Background(), e, wvArgs(t, byName["ok-automatic"], []string{})))
	require.Contains(t, out.String(), "proof: none, tier automatic")
	require.Contains(t, out.String(), ", not spent; record it before acting")

	e, out, _ = stubEnv()
	require.Equal(t, 0, dispatch(context.Background(), e, append(wvArgs(t, byName["ok-sshsig-sk-ed25519"], []string{}), "--json")))
	var ok map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &ok))
	require.Equal(t, "ok", ok["result"])
	require.Equal(t, "sshsig", ok["proof"])
	require.Equal(t, "warrant", ok["covers"])
	require.Equal(t, "owner", ok["signer_name"])
	require.InDelta(t, 12, ok["sign_count"], 0)
	require.Equal(t, true, ok["nonce_checked"])
	require.Len(t, ok["hash"], 64)

	e, out, errb := stubEnv()
	require.Equal(t, wvExitRefused, dispatch(context.Background(), e, append(wvArgs(t, byName["wrong-origin"], nil), "--json")))
	var refused map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &refused))
	require.Equal(t, "refused", refused["result"])
	require.Equal(t, "wrong_origin", refused["code"])
	require.Contains(t, refused["detail"], "http://localhost:8082")
	require.Contains(t, errb.String(), "warrant refused: wrong_origin")

	// The canonical bytes may come on stdin.
	v := byName["ok-passkey-eddsa"]
	args := wvArgs(t, v, nil)
	canonical, err := base64.RawURLEncoding.DecodeString(v.Canonical)
	require.NoError(t, err)
	for i, a := range args {
		if a == "--canonical" {
			args[i+1] = "-"
		}
	}
	e, out, _ = stubEnv()
	e.stdin = strings.NewReader(string(canonical))
	require.Equal(t, 0, dispatch(context.Background(), e, args), out.String())
}

// What it cannot judge exits 1, and a bad command line 2; neither ever
// passes.
func TestWarrantVerify_Errors(t *testing.T) {
	v := wvVectors(t)[0]
	base := wvArgs(t, v, nil)
	without := func(flag string) []string {
		var out []string
		for i := 0; i < len(base); i++ {
			if base[i] == flag {
				i++
				continue
			}
			out = append(out, base[i])
		}
		return out
	}
	for flag, want := range map[string]string{
		"--audience":  "--audience is required",
		"--catalog":   "--catalog is required",
		"--canonical": "--canonical is required",
	} {
		e, _, errb := stubEnv()
		require.Equal(t, 1, dispatch(context.Background(), e, without(flag)), flag)
		require.Contains(t, errb.String(), want)
	}
	dir := t.TempDir()
	bogus := filepath.Join(dir, "bogus.json")
	require.NoError(t, os.WriteFile(bogus, []byte(`{"type":"something else"}`), 0o600))
	for _, flag := range []string{"--catalog", "--keys", "--signers"} {
		args := append(without(flag), flag, bogus)
		e, out, _ := stubEnv()
		require.Equal(t, 1, dispatch(context.Background(), e, args), flag)
		require.Empty(t, out.String())
	}
	e, _, errb := stubEnv()
	require.Equal(t, 1, dispatch(context.Background(), e, append(without("--canonical"), "--canonical", filepath.Join(dir, "missing"))))
	require.Contains(t, errb.String(), "missing")

	e, _, errb = stubEnv()
	require.Equal(t, 2, dispatch(context.Background(), e, append(base, "--now", "yesterday")))
	require.Contains(t, errb.String(), "RFC 3339")
	e, _, _ = stubEnv()
	require.Equal(t, 2, dispatch(context.Background(), e, append(base, "extra")))
}
