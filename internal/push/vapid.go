package push

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/arctop/seamless/internal/files"
)

const (
	keyDir  = "push"
	keyFile = "vapid.pem"
	keyType = "PRIVATE KEY" // PKCS #8
	// maxKeyFile bounds a read; a P-256 key's file is about 240 bytes.
	maxKeyFile = 4 << 10
	// tokenLife is how long a token is good for: the middle of the 24 hours
	// RFC 8292 allows, so a clock that is hours off, either way, still signs a
	// token the push service takes.
	tokenLife = 12 * time.Hour
)

// ErrKeyFile is the key file's refusal: it is there and is not the one key
// file this package writes, or somebody else may read it. It is never replaced
// by a new key: the owner who removes it gets one, and every phone has to
// register again.
var ErrKeyFile = errors.New("push: not a usable key file")

// ErrContact is CheckContact's refusal.
var ErrContact = errors.New("push: the contact is neither a mailto: nor an https: address")

// b64 is base64url without padding, the encoding of every binary value here,
// refusing a last character with bits that say nothing.
var b64 = base64.RawURLEncoding.Strict()

// Keys is this install's VAPID key pair (RFC 8292), which a push service ties
// a registration to: the phone registers with Public, and each push is signed
// with the private half.
//
// It lives in one file, <data_dir>/push/vapid.pem (the folder 0700, the file
// 0600), made the first time Public or a push needs it, so an install that
// never pushes has none. It is not in a backup and a restore leaves it alone.
// Without it (another computer, a file removed) the next use makes another
// pair, and what was registered under the old one is answered with a refusal
// until the phone registers again; a restore revokes every phone anyway.
type Keys struct {
	path string

	mu  sync.Mutex
	key *ecdsa.PrivateKey
}

// NewKeys names the key pair of the install at dataDir. It reads nothing and
// makes nothing.
func NewKeys(dataDir string) *Keys {
	return &Keys{path: filepath.Join(dataDir, keyDir, keyFile)}
}

// Public is the public key a phone registers with: the uncompressed point in
// base64url. The first call of an install makes the key pair.
func (k *Keys) Public() (string, error) {
	key, err := k.get()
	if err != nil {
		return "", err
	}
	return publicPoint(key)
}

func publicPoint(key *ecdsa.PrivateKey) (string, error) {
	pub, err := key.PublicKey.ECDH()
	if err != nil {
		return "", fmt.Errorf("push: public key: %w", err)
	}
	return b64.EncodeToString(pub.Bytes()), nil
}

// get reads the key pair, and makes it when there is none.
func (k *Keys) get() (*ecdsa.PrivateKey, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.key != nil {
		return k.key, nil
	}
	key, err := readKey(k.path)
	if errors.Is(err, fs.ErrNotExist) {
		key, err = makeKey(k.path)
	}
	if err != nil {
		return nil, err
	}
	k.key = key
	return key, nil
}

// readKey reads the key file strictly: a plain file nobody else may read, whose
// bytes are exactly what makeKey writes for the key in it.
func readKey(path string) (*ecdsa.PrivateKey, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("push: key file: %w", err)
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a plain file", ErrKeyFile, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("push: key file: %w", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("push: key file: %w", err)
	}
	if !os.SameFile(before, info) {
		return nil, fmt.Errorf("%w: %s was replaced while it was read", ErrKeyFile, path)
	}
	// Windows reports 0666 whatever a file's access list says.
	if perm := info.Mode().Perm(); perm&0o077 != 0 && runtime.GOOS != "windows" {
		return nil, fmt.Errorf("%w: %s has mode %04o: other accounts may read it; give it 0600, or remove it if somebody did", ErrKeyFile, path, perm)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxKeyFile+1))
	if err != nil {
		return nil, fmt.Errorf("push: key file: %w", err)
	}
	key, ok := parseKey(raw)
	if !ok {
		return nil, fmt.Errorf("%w: %s does not hold one P-256 key as Seamless writes it; remove it to make a new one, and register every phone again", ErrKeyFile, path)
	}
	return key, nil
}

func parseKey(raw []byte) (*ecdsa.PrivateKey, bool) {
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != keyType {
		return nil, false
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, false
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, false
	}
	// pem.Decode passes over what stands around a block, and over its headers.
	again, err := marshalKey(key)
	return key, err == nil && bytes.Equal(again, raw)
}

func marshalKey(key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("push: key: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: keyType, Bytes: der}), nil
}

func makeKey(path string) (*ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("push: make a key: %w", err)
	}
	raw, err := marshalKey(key)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("push: key folder: %w", err)
	}
	if err := files.AtomicWrite(path, raw, 0o600); err != nil {
		return nil, fmt.Errorf("push: key file: %w", err)
	}
	return key, nil
}

// CheckContact reports whether contact may be a token's "sub": empty (no
// claim), or a mailto: or https: address the push service can reach the
// server's owner at (RFC 8292, section 2.1).
func CheckContact(contact string) error {
	if contact == "" {
		return nil
	}
	rest, mail := strings.CutPrefix(contact, "mailto:")
	if !mail {
		var web bool
		if rest, web = strings.CutPrefix(contact, "https://"); !web {
			return ErrContact
		}
	}
	if rest == "" || len(contact) > 256 || strings.ContainsFunc(contact, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return ErrContact
	}
	return nil
}

// authorization is the header of a request to the push service at audience, an
// origin (RFC 8292, section 3): a token signed for that origin alone, which
// ends at expires, and the public key. contact is the token's "sub", left out
// when empty.
func (k *Keys) authorization(audience, contact string, expires time.Time) (string, error) {
	key, err := k.get()
	if err != nil {
		return "", err
	}
	point, err := publicPoint(key)
	if err != nil {
		return "", err
	}
	signed, err := tokenClaims(audience, contact, expires)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		return "", fmt.Errorf("push: sign a token: %w", err)
	}
	// JWS's ES256 is the two numbers side by side, 32 bytes each, not DER
	// (RFC 7518, section 3.4).
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return "vapid t=" + signed + "." + b64.EncodeToString(sig) + ", k=" + point, nil
}

// tokenClaims is the part of a token that is signed: its header and claims.
func tokenClaims(audience, contact string, expires time.Time) (string, error) {
	claims, err := json.Marshal(struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub,omitempty"`
	}{audience, expires.Unix(), contact})
	if err != nil {
		return "", fmt.Errorf("push: token claims: %w", err)
	}
	return b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(claims), nil
}
