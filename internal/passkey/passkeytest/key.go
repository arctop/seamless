package passkeytest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
)

// The authenticator-data flags a test sets by hand (WebAuthn section 6.1).
const (
	// FlagUserPresent: the user touched the authenticator.
	FlagUserPresent byte = flagUP
	// FlagUserVerified: the authenticator verified the user (PIN, biometric).
	FlagUserVerified byte = flagUV
)

// COSE algorithm identifiers of the keys Key makes.
const (
	AlgES256 int64 = -7
	AlgEdDSA int64 = -8
	AlgRS256 int64 = -257
)

// Key is a software credential key of one COSE algorithm, ES256, EdDSA or
// RS256, made from fixed material so a test vector can be rebuilt: the
// pieces an assertion is made of (AuthenticatorData, ClientDataJSON, Sign)
// are separate, so a test can build a valid one or tamper with any field.
// EdDSA and RS256 signatures are deterministic; an ES256 signature is
// randomized, as crypto/ecdsa makes it, so a test that needs the same bytes
// each run sets testing/cryptotest.SetGlobalRandom.
type Key struct {
	// Alg is the key's COSE algorithm (AlgES256, AlgEdDSA, AlgRS256).
	Alg int64
	ec  *ecdsa.PrivateKey
	ed  ed25519.PrivateKey
	rsa *rsa.PrivateKey
}

// ES256Key makes a P-256 key from a 32-byte big-endian scalar.
func ES256Key(scalar []byte) (*Key, error) {
	priv, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), scalar)
	if err != nil {
		return nil, fmt.Errorf("passkeytest.ES256Key: %w", err)
	}
	return &Key{Alg: AlgES256, ec: priv}, nil
}

// EdDSAKey makes an Ed25519 key from a 32-byte seed.
func EdDSAKey(seed []byte) (*Key, error) {
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("passkeytest.EdDSAKey: seed is %d bytes, want %d", len(seed), ed25519.SeedSize)
	}
	return &Key{Alg: AlgEdDSA, ed: ed25519.NewKeyFromSeed(seed)}, nil
}

// RS256Key makes an RSA key, exponent 65537, from its two primes.
func RS256Key(p, q *big.Int) (*Key, error) {
	e := big.NewInt(65537)
	one := big.NewInt(1)
	phi := new(big.Int).Mul(new(big.Int).Sub(p, one), new(big.Int).Sub(q, one))
	d := new(big.Int).ModInverse(e, phi)
	if d == nil {
		return nil, errors.New("passkeytest.RS256Key: 65537 is not invertible for these primes")
	}
	priv := &rsa.PrivateKey{
		PublicKey: rsa.PublicKey{N: new(big.Int).Mul(p, q), E: 65537},
		D:         d,
		Primes:    []*big.Int{p, q},
	}
	priv.Precompute()
	if err := priv.Validate(); err != nil {
		return nil, fmt.Errorf("passkeytest.RS256Key: %w", err)
	}
	return &Key{Alg: AlgRS256, rsa: priv}, nil
}

// Public is the key's public half.
func (k *Key) Public() crypto.PublicKey {
	switch {
	case k.ec != nil:
		return &k.ec.PublicKey
	case k.ed != nil:
		return k.ed.Public()
	default:
		return &k.rsa.PublicKey
	}
}

// COSEKey is the public key as a COSE_Key, the form a passkey's public key
// is stored and exported in.
func (k *Key) COSEKey() ([]byte, error) {
	switch {
	case k.ec != nil:
		point, err := k.ec.PublicKey.Bytes()
		if err != nil {
			return nil, err
		}
		return webauthncbor.Marshal(map[int]any{1: 2, 3: AlgES256, -1: 1, -2: point[1:33], -3: point[33:]})
	case k.ed != nil:
		return webauthncbor.Marshal(map[int]any{1: 1, 3: AlgEdDSA, -1: 6, -2: []byte(k.ed.Public().(ed25519.PublicKey))})
	default:
		e := big.NewInt(int64(k.rsa.E)).Bytes()
		return webauthncbor.Marshal(map[int]any{1: 3, 3: AlgRS256, -1: k.rsa.N.Bytes(), -2: e})
	}
}

// Sign signs an assertion: authenticatorData followed by the SHA-256 of
// clientDataJSON, as WebAuthn section 7.2 step 20 verifies it. ES256 returns
// an ASN.1 DER signature, EdDSA the 64 raw bytes, RS256 PKCS #1 v1.5.
func (k *Key) Sign(authenticatorData, clientDataJSON []byte) ([]byte, error) {
	cd := sha256.Sum256(clientDataJSON)
	msg := slices.Concat(authenticatorData, cd[:])
	switch {
	case k.ec != nil:
		digest := sha256.Sum256(msg)
		return ecdsa.SignASN1(rand.Reader, k.ec, digest[:])
	case k.ed != nil:
		return ed25519.Sign(k.ed, msg), nil
	default:
		digest := sha256.Sum256(msg)
		return rsa.SignPKCS1v15(nil, k.rsa, crypto.SHA256, digest[:])
	}
}

// AuthenticatorData is an assertion's authenticator data: SHA-256 of rpID,
// the flags byte and the big-endian signature counter, with no attested
// credential data or extensions.
func AuthenticatorData(rpID string, flags byte, counter uint32) []byte {
	return authData(rpID, flags, counter, nil)
}

// ClientDataJSON is the clientDataJSON a browser writes for a ceremony of
// typ ("webauthn.get" or "webauthn.create") from origin, in the browser's
// member order: type, challenge (base64url, unpadded), origin, crossOrigin
// false. typ and origin are printable ASCII in every test, so strconv.Quote
// writes them as JSON does.
func ClientDataJSON(typ string, challenge []byte, origin string) []byte {
	return []byte(`{"type":` + strconv.Quote(typ) + `,"challenge":` + strconv.Quote(b64(challenge)) +
		`,"origin":` + strconv.Quote(origin) + `,"crossOrigin":false}`)
}
