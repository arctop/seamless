package push

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// ppToken takes an Authorization header apart as a push service does, and
// checks the token's signature against the key beside it.
func ppToken(t *testing.T, header string) (signed, claims, key string) {
	t.Helper()
	params, ok := strings.CutPrefix(header, "vapid ")
	require.True(t, ok, "the scheme")
	token, key, ok := strings.Cut(params, ", ")
	require.True(t, ok)
	token, ok = strings.CutPrefix(token, "t=")
	require.True(t, ok)
	key, ok = strings.CutPrefix(key, "k=")
	require.True(t, ok)
	parts := strings.Split(token, ".")
	require.Len(t, parts, 3)

	point, err := b64.DecodeString(key)
	require.NoError(t, err)
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
	require.NoError(t, err)
	sig, err := b64.DecodeString(parts[2])
	require.NoError(t, err)
	require.Len(t, sig, 64)
	signed = parts[0] + "." + parts[1]
	sum := sha256.Sum256([]byte(signed))
	require.True(t, ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])), "the signature")
	raw, err := b64.DecodeString(parts[1])
	require.NoError(t, err)
	return signed, string(raw), key
}

// The example of RFC 8292, section 2.4. It checks itself: the published token
// verifies under the published key. What we sign for its claims is what it
// signed, byte for byte.
func TestToken_RFC8292Example(t *testing.T) {
	const example = "vapid " +
		"t=eyJ0eXAiOiJKV1QiLCJhbGciOiJFUzI1NiJ9.eyJhdWQiOiJodHRwczovL3" +
		"B1c2guZXhhbXBsZS5uZXQiLCJleHAiOjE0NTM1MjM3NjgsInN1YiI6Im1ha" +
		"Wx0bzpwdXNoQGV4YW1wbGUuY29tIn0.i3CYb7t4xfxCDquptFOepC9GAu_H" +
		"LGkMlMuCGSK2rpiUfnK9ojFwDXb1JrErtmysazNjjvW2L9OkSSHzvoD1oA, " +
		"k=BA1Hxzyi1RUM1b5wjxsn7nGxAszw2u61m164i3MrAIxHF6YK5h4SDYic-dRuU_RCPCfA5aq9ojSwk5Y2EmClBPs"
	signed, claims, _ := ppToken(t, example)
	require.JSONEq(t, `{"aud":"https://push.example.net","exp":1453523768,"sub":"mailto:push@example.com"}`, claims)
	ours, err := tokenClaims("https://push.example.net", "mailto:push@example.com", time.Unix(1453523768, 0))
	require.NoError(t, err)
	require.Equal(t, signed, ours)
}

func TestAuthorization_ClaimsAndKey(t *testing.T) {
	keys := NewKeys(t.TempDir())
	expires := time.Date(2026, 12, 26, 21, 30, 0, 999, time.UTC)
	header, err := keys.authorization("https://push.example.net", "", expires)
	require.NoError(t, err)
	_, claims, key := ppToken(t, header)
	require.Equal(t, `{"aud":"https://push.example.net","exp":1798320600}`, claims, "no sub, and nothing of the install")
	public, err := keys.Public()
	require.NoError(t, err)
	require.Equal(t, public, key, "what a phone registers with is what a push is signed with")

	header, err = keys.authorization("https://push.example.net", "https://example.com/contact", expires)
	require.NoError(t, err)
	_, claims, _ = ppToken(t, header)
	require.Equal(t, `{"aud":"https://push.example.net","exp":1798320600,"sub":"https://example.com/contact"}`, claims)
}

func TestCheckContact(t *testing.T) {
	for _, ok := range []string{"", "mailto:push@example.com", "https://example.com/contact"} {
		require.NoError(t, CheckContact(ok), ok)
	}
	for _, bad := range []string{"push@example.com", "mailto:", "https://", "http://example.com", "MAILTO:push@example.com",
		"mailto:a b@example.com", "mailto:push@example.com\n", "mailto:ünsafe@example.com", "https://" + strings.Repeat("a", 250)} {
		require.ErrorIs(t, CheckContact(bad), ErrContact, bad)
	}
}

// The key pair is made by the first use and kept: the next start of the daemon
// has the same.
func TestKeys_MadeOnFirstUseAndKept(t *testing.T) {
	dir := t.TempDir()
	keys := NewKeys(dir)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries, "naming it makes nothing")

	first, err := keys.Public()
	require.NoError(t, err)
	path := filepath.Join(dir, "push", "vapid.pem")
	info, err := os.Lstat(path)
	require.NoError(t, err)
	folder, err := os.Lstat(filepath.Dir(path))
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		require.Equal(t, fs.FileMode(0o600), info.Mode())
		require.Equal(t, fs.FileMode(0o700), folder.Mode().Perm())
	}
	again, err := NewKeys(dir).Public()
	require.NoError(t, err)
	require.Equal(t, first, again)
	entries, err = os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	require.Len(t, entries, 1, "and no temporary file is left")

	require.NoError(t, os.Remove(path))
	other, err := NewKeys(dir).Public()
	require.NoError(t, err)
	require.NotEqual(t, first, other, "a file that is gone is another key pair")
}

// A key file that is not exactly ours, or that others may read, is refused and
// left as it is, and what is refused names the path and nothing of the key.
func TestKeys_AFileThatIsNotOursIsRefusedAndKept(t *testing.T) {
	good := func(t *testing.T) []byte {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		raw, err := marshalKey(key)
		require.NoError(t, err)
		return raw
	}
	otherCurve := func(t *testing.T) []byte {
		key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
		require.NoError(t, err)
		raw, err := marshalKey(key)
		require.NoError(t, err)
		return raw
	}
	sec1 := func(t *testing.T) []byte {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		der, err := x509.MarshalECPrivateKey(key)
		require.NoError(t, err)
		return pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
	}
	plain := func(raw []byte) func(*testing.T, string) {
		return func(t *testing.T, path string) { require.NoError(t, os.WriteFile(path, raw, 0o600)) }
	}
	for name, write := range map[string]func(t *testing.T, path string){
		"empty":          plain(nil),
		"half":           func(t *testing.T, path string) { raw := good(t); plain(raw[:len(raw)/2])(t, path) },
		"text before":    func(t *testing.T, path string) { plain(append([]byte("a note\n"), good(t)...))(t, path) },
		"text after":     func(t *testing.T, path string) { plain(append(good(t), '\n'))(t, path) },
		"two keys":       func(t *testing.T, path string) { plain(append(good(t), good(t)...))(t, path) },
		"another curve":  func(t *testing.T, path string) { plain(otherCurve(t))(t, path) },
		"another format": func(t *testing.T, path string) { plain(sec1(t))(t, path) },
		"too long":       plain([]byte(strings.Repeat("x", maxKeyFile+1))),
		"a folder":       func(t *testing.T, path string) { require.NoError(t, os.Mkdir(path, 0o700)) },
		"readable by the group": func(t *testing.T, path string) {
			if runtime.GOOS == "windows" {
				t.Skip("no modes")
			}
			require.NoError(t, os.WriteFile(path, good(t), 0o600))
			require.NoError(t, os.Chmod(path, 0o640))
		},
		"a link": func(t *testing.T, path string) {
			if runtime.GOOS == "windows" {
				t.Skip("links need a privilege")
			}
			elsewhere := filepath.Join(t.TempDir(), "key.pem")
			require.NoError(t, os.WriteFile(elsewhere, good(t), 0o600))
			require.NoError(t, os.Symlink(elsewhere, path))
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "push", "vapid.pem")
			require.NoError(t, os.Mkdir(filepath.Dir(path), 0o700))
			write(t, path)
			before, err := os.Lstat(path)
			require.NoError(t, err)

			_, err = NewKeys(dir).Public()
			require.ErrorIs(t, err, ErrKeyFile)
			require.Contains(t, err.Error(), path)
			require.NotContains(t, err.Error(), "BEGIN")
			after, err := os.Lstat(path)
			require.NoError(t, err)
			require.True(t, os.SameFile(before, after), "no new key replaces it")
			require.Equal(t, before.Size(), after.Size())
		})
	}
}

// A token's claims are JSON a push service parses, whatever the contact and the
// origin hold.
func TestTokenClaims_AreJSON(t *testing.T) {
	signed, err := tokenClaims("https://[2001:db8::1]:8443", "https://example.com/?a=1&b=<2>", time.Unix(1, 0))
	require.NoError(t, err)
	_, claims, _ := strings.Cut(signed, ".")
	raw, err := b64.DecodeString(claims)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	require.Equal(t, map[string]any{"aud": "https://[2001:db8::1]:8443", "exp": 1.0, "sub": "https://example.com/?a=1&b=<2>"}, got)
}
