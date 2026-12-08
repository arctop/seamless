package warrant

import (
	"bytes"
	"crypto"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arctop/seamless/jcs"
)

// ErrKeys is a pinned-keys document this package will not use.
var ErrKeys = errors.New("warrant: invalid keys document")

// MaxKeysBytes bounds a pinned-keys document.
const MaxKeysBytes = 1 << 20

// maxPasskeyNameRunes bounds a passkey's label, as Seamless bounds it.
const maxPasskeyNameRunes = 64

// Keys is the pinned-keys document (seamless.warrant-keys/1): the owner's
// passkeys an executor accepts proofs from, exported once from Seamless
// (`seamlessd approvers export --warrants`, or the console's Approvers
// page) and pinned. An executor never fetches keys while it verifies.
type Keys struct {
	GeneratedAt time.Time
	// RPID is the WebAuthn relying party every listed passkey was enrolled
	// under; an assertion's authenticator data must name it.
	RPID string
	// Origins are the console origins an assertion may come from.
	Origins  []string
	Passkeys []Passkey
}

// Passkey is one pinned passkey.
type Passkey struct {
	Name string
	// Fingerprint is KeyFingerprint(COSEKey): what the owner checks against
	// `seamlessd approvers list` before pinning.
	Fingerprint  string
	CredentialID []byte
	Alg          int64
	// COSEKey is the public key as the authenticator gave it at enrollment.
	COSEKey []byte
	// SPKI is the same key as a PEM "PUBLIC KEY" block.
	SPKI string

	pub crypto.PublicKey
}

// keysWire is the document's JSON form.
type keysWire struct {
	Type        string        `json:"type"`
	GeneratedAt string        `json:"generated_at"`
	RPID        string        `json:"rp_id"`
	Origins     []string      `json:"origins"`
	Passkeys    []passkeyWire `json:"passkeys"`
}

type passkeyWire struct {
	Name         string `json:"name"`
	Fingerprint  string `json:"fingerprint"`
	CredentialID string `json:"credential_id"`
	Alg          int64  `json:"alg"`
	COSEKey      string `json:"cose_key"`
	SPKI         string `json:"spki"`
}

var (
	keysFields    = map[string]bool{"type": true, "generated_at": true, "rp_id": true, "origins": true, "passkeys": true}
	passkeyFields = map[string]bool{"name": true, "fingerprint": true, "credential_id": true, "alg": true, "cose_key": true, "spki": true}
)

// NewKeys starts a pinned-keys document for the relying party rpID and its
// origins, generated at generatedAt.
func NewKeys(rpID string, origins []string, generatedAt time.Time) *Keys {
	return &Keys{GeneratedAt: generatedAt.UTC().Truncate(time.Second), RPID: rpID, Origins: slices.Clone(origins)}
}

// AddPasskey adds an enrolled passkey by its label, credential id and COSE
// public key, computing its algorithm, fingerprint and SPKI. It refuses a
// key Verify could not use (an algorithm other than ES256, EdDSA or RS256,
// an RSA key under MinRSABits, a key that does not parse) and a credential
// id already listed.
func (k *Keys) AddPasskey(name string, credentialID, coseKey []byte) error {
	ck, err := parseCOSEKey(coseKey)
	if err != nil {
		return fmt.Errorf("%w: passkey %q: %w", ErrKeys, name, err)
	}
	spki, err := spkiPEM(ck.pub)
	if err != nil {
		return fmt.Errorf("%w: passkey %q: %w", ErrKeys, name, err)
	}
	p := Passkey{
		Name: name, Fingerprint: KeyFingerprint(coseKey), CredentialID: slices.Clone(credentialID),
		Alg: ck.alg, COSEKey: slices.Clone(coseKey), SPKI: spki, pub: ck.pub,
	}
	if err := k.checkPasskey(p); err != nil {
		return err
	}
	k.Passkeys = append(k.Passkeys, p)
	return nil
}

func (k *Keys) checkPasskey(p Passkey) error {
	if n := utf8.RuneCountInString(p.Name); n == 0 || n > maxPasskeyNameRunes || strings.ContainsFunc(p.Name, forbiddenRune) {
		return fmt.Errorf("%w: passkey name %q is not 1 to %d characters without controls", ErrKeys, p.Name, maxPasskeyNameRunes)
	}
	if len(p.CredentialID) == 0 || len(p.CredentialID) > 1023 {
		return fmt.Errorf("%w: passkey %q: a credential id is 1 to 1023 bytes", ErrKeys, p.Name)
	}
	for _, other := range k.Passkeys {
		if bytes.Equal(other.CredentialID, p.CredentialID) {
			return fmt.Errorf("%w: credential id %s is listed twice", ErrKeys, b64(p.CredentialID))
		}
	}
	return nil
}

// Marshal writes the document as indented JSON, the form the export prints
// and ParseKeys reads.
func (k *Keys) Marshal() ([]byte, error) {
	w := keysWire{Type: TypeKeys, GeneratedAt: FormatTime(k.GeneratedAt), RPID: k.RPID, Origins: orNone(k.Origins), Passkeys: []passkeyWire{}}
	for _, p := range k.Passkeys {
		w.Passkeys = append(w.Passkeys, passkeyWire{
			Name: p.Name, Fingerprint: p.Fingerprint, CredentialID: b64(p.CredentialID),
			Alg: p.Alg, COSEKey: b64(p.COSEKey), SPKI: p.SPKI,
		})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(w); err != nil {
		return nil, fmt.Errorf("warrant.Keys.Marshal: %w", err)
	}
	return buf.Bytes(), nil
}

// passkey returns the pinned passkey with credential id id.
func (k *Keys) passkey(id []byte) (*Passkey, bool) {
	if k == nil {
		return nil, false
	}
	for i := range k.Passkeys {
		if bytes.Equal(k.Passkeys[i].CredentialID, id) {
			return &k.Passkeys[i], true
		}
	}
	return nil, false
}

// ParseKeys parses a pinned-keys document strictly. Each passkey's COSE key
// must parse and be one Verify can use; its alg, fingerprint and SPKI must
// all agree with that COSE key, so the fingerprint the owner checked names
// the very key Verify uses. rp_id must be set and every origin must be an
// http or https origin.
func ParseKeys(data []byte) (*Keys, error) {
	if len(data) > MaxKeysBytes {
		return nil, fmt.Errorf("%w: %d bytes, over %d", ErrKeys, len(data), MaxKeysBytes)
	}
	v, err := jcs.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrKeys, err)
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: not a JSON object", ErrKeys)
	}
	if t, _ := m["type"].(string); t != TypeKeys {
		return nil, fmt.Errorf("%w: type is %s, not %q", ErrKeys, describe(m["type"]), TypeKeys)
	}
	o := openObj(m, "keys", CodeBadType, keysFields)
	k := &Keys{GeneratedAt: o.time("generated_at"), RPID: o.runes("rp_id", 1, 253), Origins: o.strings("origins")}
	if o.err != nil {
		return nil, fmt.Errorf("%w: %s", ErrKeys, o.err.Detail)
	}
	if len(k.Origins) == 0 {
		return nil, fmt.Errorf("%w: origins is empty", ErrKeys)
	}
	for _, origin := range k.Origins {
		if err := checkOrigin(origin); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrKeys, err)
		}
	}
	arr, ok := m["passkeys"].([]any)
	if !ok {
		return nil, fmt.Errorf("%w: passkeys is %s, not an array", ErrKeys, describe(m["passkeys"]))
	}
	for i, e := range arr {
		p, err := passkeyFrom(e, fmt.Sprintf("passkeys[%d]", i))
		if err != nil {
			return nil, err
		}
		if err := k.checkPasskey(p); err != nil {
			return nil, err
		}
		k.Passkeys = append(k.Passkeys, p)
	}
	return k, nil
}

func passkeyFrom(v any, path string) (Passkey, error) {
	o := openObj(v, path, CodeBadType, passkeyFields)
	p := Passkey{Name: o.str("name"), Fingerprint: o.str("fingerprint"), SPKI: o.str("spki")}
	credID, cose := o.str("credential_id"), o.str("cose_key")
	p.Alg = o.integer("alg", -MaxSafeInteger, MaxSafeInteger)
	if o.err != nil {
		return p, fmt.Errorf("%w: %s", ErrKeys, o.err.Detail)
	}
	var err error
	if p.CredentialID, err = unb64(credID); err != nil {
		return p, fmt.Errorf("%w: %s.credential_id: %w", ErrKeys, path, err)
	}
	if p.COSEKey, err = unb64(cose); err != nil {
		return p, fmt.Errorf("%w: %s.cose_key: %w", ErrKeys, path, err)
	}
	ck, err := parseCOSEKey(p.COSEKey)
	if err != nil {
		return p, fmt.Errorf("%w: %s: %w", ErrKeys, path, err)
	}
	p.pub = ck.pub
	if ck.alg != p.Alg {
		return p, fmt.Errorf("%w: %s.alg is %d, and its COSE key's is %d", ErrKeys, path, p.Alg, ck.alg)
	}
	if want := KeyFingerprint(p.COSEKey); p.Fingerprint != want {
		return p, fmt.Errorf("%w: %s.fingerprint is %q, and its COSE key's is %s", ErrKeys, path, p.Fingerprint, want)
	}
	block, rest := pem.Decode([]byte(p.SPKI))
	if block == nil || block.Type != "PUBLIC KEY" || len(bytes.TrimSpace(rest)) != 0 {
		return p, fmt.Errorf("%w: %s.spki is not one PEM PUBLIC KEY block", ErrKeys, path)
	}
	spki, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return p, fmt.Errorf("%w: %s.spki: %w", ErrKeys, path, err)
	}
	if eq, ok := spki.(interface{ Equal(crypto.PublicKey) bool }); !ok || !eq.Equal(ck.pub) {
		return p, fmt.Errorf("%w: %s.spki is not the key its cose_key holds", ErrKeys, path)
	}
	return p, nil
}

// checkOrigin requires an origin as WebAuthn's clientDataJSON writes it:
// http or https, a host, an optional port, and nothing else.
func checkOrigin(origin string) error {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Path != "" ||
		u.RawQuery != "" || u.Fragment != "" || u.User != nil || u.Scheme+"://"+u.Host != origin {
		return fmt.Errorf("origin %q is not scheme://host[:port]", origin)
	}
	return nil
}

// KeyFingerprint names a public key the way Seamless shows it when the owner
// enrolls or lists one: the first 80 bits of SHA-256 over the key's bytes
// (for a passkey, its COSE key), in Crockford base32 (no I, L, O or U),
// grouped XXXX-XXXX-XXXX-XXXX.
func KeyFingerprint(publicKey []byte) string {
	const symbols = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	sum := sha256.Sum256(publicKey)
	var b strings.Builder
	var acc, bits uint32
	n := 0
	for _, v := range sum {
		acc, bits = acc<<8|uint32(v), bits+8
		for bits >= 5 && n < 16 {
			bits -= 5
			if n > 0 && n%4 == 0 {
				b.WriteByte('-')
			}
			b.WriteByte(symbols[(acc>>bits)&31])
			n++
		}
		if n == 16 {
			break
		}
	}
	return b.String()
}

// b64 is base64url without padding, the encoding every binary field of
// these documents uses.
func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// unb64 decodes base64url without padding, strictly: no padding, no
// whitespace, and no stray bits in the last character.
func unb64(s string) ([]byte, error) {
	if strings.ContainsAny(s, "\r\n") { // the decoder skips line breaks even in strict mode
		return nil, errors.New("not base64url without padding (it holds a line break)")
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil {
		return nil, errors.New("not base64url without padding")
	}
	return b, nil
}
