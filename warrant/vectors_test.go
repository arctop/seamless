package warrant

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/arctop/seamless/internal/sshsig"
	"github.com/arctop/seamless/jcs"
	"github.com/stretchr/testify/require"
)

// loadVectors reads every committed vector.
func loadVectors(t *testing.T) []vectorFile {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("testdata", "vectors", "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	var out []vectorFile
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		var v vectorFile
		require.NoError(t, json.Unmarshal(raw, &v), path)
		require.Equal(t, filepath.Base(path), v.Name+".json")
		out = append(out, v)
	}
	return out
}

// runVector verifies one vector the way an executor would, from its files
// alone, and returns the results of its run (and its replay run).
func runVector(t *testing.T, v vectorFile) (first, then error) {
	t.Helper()
	catalog, err := ParseCatalog(v.Catalog)
	require.NoError(t, err)
	keys, err := ParseKeys(v.Keys)
	require.NoError(t, err)
	signers, err := ParseSSHSigners([]byte(v.AllowedSigners))
	require.NoError(t, err)
	now, err := time.Parse(time.RFC3339, v.Now)
	require.NoError(t, err)
	canonical, err := unb64(v.Canonical)
	require.NoError(t, err)
	nonces := &MemoryNonces{}
	for _, n := range v.Spent {
		require.NoError(t, nonces.Spend(t.Context(), n, now.Add(time.Hour)))
	}
	ver := &Verifier{Audience: v.Audience, Catalogs: []*Catalog{catalog}, Keys: keys, Signers: signers, Nonces: nonces}
	req := Request{Canonical: canonical, Proof: v.Proof, Now: now}
	got, first := ver.Verify(t.Context(), req)
	if v.Then == "" {
		return first, nil
	}
	require.NoError(t, first, "%s: the first run of a replay pair passes", v.Name)
	require.NoError(t, nonces.Spend(t.Context(), got.Warrant.Nonce, got.KeepNonceUntil))
	_, then = ver.Verify(context.WithoutCancel(t.Context()), req)
	return first, then
}

func expectResult(t *testing.T, name, want string, err error) {
	t.Helper()
	if want == "ok" {
		require.NoError(t, err, name)
		return
	}
	require.Error(t, err, name)
	require.Equal(t, Code(want), CodeOf(err), "%s: %v", name, err)
}

// Every committed vector gives its expected result.
func TestVectors(t *testing.T) {
	for _, v := range loadVectors(t) {
		t.Run(v.Name, func(t *testing.T) {
			first, then := runVector(t, v)
			expectResult(t, v.Name, v.Expect, first)
			if v.Then != "" {
				expectResult(t, v.Name+" (again)", v.Then, then)
			}
		})
	}
}

// The vectors cover what the spec says they cover: every refusal code at
// least once, every proof kind and algorithm passing, a batch, an automatic
// warrant and the replay pair.
func TestVectors_Coverage(t *testing.T) {
	seen := map[string]bool{}
	var replayPair, automatic bool
	for _, v := range loadVectors(t) {
		seen[v.Expect] = true
		if v.Then != "" {
			seen[v.Then] = true
			replayPair = replayPair || v.Then == string(CodeReplayed)
		}
		automatic = automatic || (v.Expect == "ok" && len(v.Proof) == 0)
	}
	for _, c := range Codes {
		require.True(t, seen[string(c)], "no vector refuses with %s", c)
	}
	require.True(t, replayPair, "a stateful replay pair")
	require.True(t, automatic, "an automatic warrant that passes")
	for _, name := range []string{"ok-passkey-es256", "ok-passkey-eddsa", "ok-passkey-rs256", "ok-batch-passkey", "ok-batch-sshsig",
		"ok-sshsig-sk-ed25519", "ok-sshsig-ed25519", "ok-automatic", "ok-scope-passkey", "ok-scope-renewal", "expired-scope-grace",
		"replayed"} {
		require.True(t, slicesContainsVector(loadVectors(t), name), name)
	}
}

func slicesContainsVector(vs []vectorFile, name string) bool {
	for _, v := range vs {
		if v.Name == name {
			return true
		}
	}
	return false
}

// A refusal vector differs from a passing one in one respect only, so a
// verifier that skipped the check would accept it: each signed refusal's
// proof is a real signature, by a pinned key, over what it covers -- except
// where the forgery or the stranger key is the point.
func TestVectors_RefusalsCarryRealSignatures(t *testing.T) {
	for _, v := range loadVectors(t) {
		if v.Expect == "ok" || len(v.Proof) == 0 {
			continue
		}
		switch v.Name {
		case "bad-signature-passkey", "bad-signature-passkey-eddsa", "bad-signature-sshsig", "bad-proof", "unknown-credential",
			"ssh-unlisted", "wrong-challenge", "not-in-batch":
			continue
		}
		p, err := ParseProof(v.Proof)
		require.NoError(t, err, v.Name)
		canonical, err := unb64(v.Canonical)
		require.NoError(t, err)
		message, challenge := canonical, Hash(canonical)
		if p.Covers == CoversBatch {
			message, challenge = p.Batch, Hash(p.Batch)
		}
		keys, err := ParseKeys(v.Keys)
		require.NoError(t, err)
		if p.Kind == ProofPasskey {
			pk, ok := keys.passkey(p.CredentialID)
			require.True(t, ok, v.Name)
			cdHash := Hash(p.ClientDataJSON)
			require.True(t, verifyAssertion(pk, append(append([]byte(nil), p.AuthenticatorData...), cdHash[:]...), p.Signature), v.Name)
			var cd map[string]any
			require.NoError(t, json.Unmarshal(p.ClientDataJSON, &cd))
			require.Equal(t, b64(challenge[:]), cd["challenge"], v.Name)
		} else {
			// A real signature, in whatever namespace it names, by a key the
			// allowed_signers file lists.
			sig, err := sshsig.ParseSignature([]byte(p.SSHSignature))
			require.NoError(t, err, v.Name)
			listed, err := sshsig.ParseAllowedSigners([]byte(v.AllowedSigners))
			require.NoError(t, err)
			require.True(t, slices.ContainsFunc(listed, func(s sshsig.Signer) bool { return bytes.Equal(s.Key.Marshal(), sig.Key.Marshal()) }), v.Name)
			own, err := sshsig.ParseAllowedSigners([]byte("vector " + sig.Key.Type() + " " + base64.StdEncoding.EncodeToString(sig.Key.Marshal())))
			require.NoError(t, err)
			_, err = sshsig.Verify(own, sshsig.Policy{Namespace: sig.Namespace}, message, []byte(p.SSHSignature))
			require.NoError(t, err, v.Name)
		}
	}
}

// testdata/jcs.json: every canonical case, number and refusal holds for
// package jcs, as it must for an executor's own JCS.
func TestVectors_JCS(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "jcs.json"))
	require.NoError(t, err)
	var v jcsVectors
	require.NoError(t, json.Unmarshal(raw, &v))
	require.NotEmpty(t, v.Canonical)
	require.NotEmpty(t, v.Refused)
	require.Len(t, v.Numbers, 24)
	input := func(c jcsCase) []byte {
		if c.InputB64 != "" {
			b, err := unb64(c.InputB64)
			require.NoError(t, err)
			return b
		}
		return []byte(c.Input)
	}
	for _, c := range v.Canonical {
		got, err := jcs.Canonicalize(input(c))
		require.NoError(t, err, c.Name)
		require.Equal(t, c.Output, string(got), c.Name)
	}
	for _, c := range v.Refused {
		_, err := jcs.Canonicalize(input(c))
		require.Error(t, err, c.Name)
	}
	for _, n := range v.Numbers {
		bits, err := hex.DecodeString(n.Bits)
		require.NoError(t, err)
		got, err := jcs.FormatNumber(math.Float64frombits(binary.BigEndian.Uint64(bits)))
		require.NoError(t, err)
		require.Equal(t, n.Output, got, n.Bits)
	}
}
