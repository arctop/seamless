package warrant

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"unicode/utf8"
)

// The COSE algorithms a pinned passkey may use (RFC 9053, IANA COSE
// Algorithms), the same three Seamless enrolls.
const (
	AlgES256 int64 = -7
	AlgEdDSA int64 = -8
	AlgRS256 int64 = -257
)

// MinRSABits is the smallest RSA modulus a pinned passkey may have.
const MinRSABits = 2048

// errCOSE is a COSE_Key this package will not use.
var errCOSE = errors.New("COSE key")

// coseKey is a parsed COSE_Key: its algorithm and its public key.
type coseKey struct {
	alg int64
	pub crypto.PublicKey
}

// The COSE_Key labels (RFC 9052 section 7.1, RFC 9053 section 7) this
// package reads. Labels 2 (kid), 4 (key_ops) and 5 (Base IV) are allowed
// and ignored; any other label -- a private key part among them -- is
// refused.
const (
	labelKty = 1
	labelAlg = 3
	labelCrv = -1 // EC2 and OKP: the curve; RSA: n
	labelX   = -2 // EC2 and OKP: x; RSA: e
	labelY   = -3 // EC2: y
)

// parseCOSEKey parses a COSE_Key of one of the three accepted algorithms:
// EC2 on P-256 with ES256, OKP Ed25519 with EdDSA, or RSA (at least
// MinRSABits) with RS256. The encoding is plain CBOR: one map with integer
// labels, definite lengths, no tags or floats, and no trailing bytes.
func parseCOSEKey(b []byte) (*coseKey, error) {
	d := cborDecoder{b: b}
	v, err := d.item(0)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errCOSE, err)
	}
	if d.pos != len(b) {
		return nil, fmt.Errorf("%w: %d trailing bytes", errCOSE, len(b)-d.pos)
	}
	m, ok := v.(cborMap)
	if !ok {
		return nil, fmt.Errorf("%w: not a CBOR map", errCOSE)
	}
	kty, ok := m[labelKty].(int64)
	if !ok {
		return nil, fmt.Errorf("%w: no integer kty (label 1)", errCOSE)
	}
	alg, ok := m[labelAlg].(int64)
	if !ok {
		return nil, fmt.Errorf("%w: no integer alg (label 3)", errCOSE)
	}
	allowed := map[int64]bool{labelKty: true, labelAlg: true, 2: true, 4: true, 5: true, labelCrv: true, labelX: true}
	switch kty {
	case 2: // EC2
		allowed[labelY] = true
	case 1, 3: // OKP, RSA
	default:
		return nil, fmt.Errorf("%w: key type %d (accepted: 1 OKP, 2 EC2, 3 RSA)", errCOSE, kty)
	}
	for label := range m {
		if !allowed[label] {
			return nil, fmt.Errorf("%w: label %d is not allowed in a public key of type %d", errCOSE, label, kty)
		}
	}
	bytesAt := func(label int64, want int) ([]byte, error) {
		v, ok := m[label].([]byte)
		if !ok {
			return nil, fmt.Errorf("%w: label %d is not a byte string", errCOSE, label)
		}
		if want > 0 && len(v) != want {
			return nil, fmt.Errorf("%w: label %d is %d bytes, want %d", errCOSE, label, len(v), want)
		}
		return v, nil
	}
	switch kty {
	case 2:
		if alg != AlgES256 {
			return nil, fmt.Errorf("%w: an EC2 key with algorithm %d (accepted: -7, ES256)", errCOSE, alg)
		}
		if crv, _ := m[labelCrv].(int64); crv != 1 {
			return nil, fmt.Errorf("%w: an EC2 key not on P-256 (crv 1)", errCOSE)
		}
		x, err := bytesAt(labelX, 32)
		if err != nil {
			return nil, err
		}
		y, err := bytesAt(labelY, 32)
		if err != nil {
			return nil, err
		}
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errCOSE, err)
		}
		return &coseKey{alg: alg, pub: pub}, nil
	case 1:
		if alg != AlgEdDSA {
			return nil, fmt.Errorf("%w: an OKP key with algorithm %d (accepted: -8, EdDSA)", errCOSE, alg)
		}
		if crv, _ := m[labelCrv].(int64); crv != 6 {
			return nil, fmt.Errorf("%w: an OKP key not on Ed25519 (crv 6)", errCOSE)
		}
		x, err := bytesAt(labelX, ed25519.PublicKeySize)
		if err != nil {
			return nil, err
		}
		return &coseKey{alg: alg, pub: ed25519.PublicKey(x)}, nil
	default:
		if alg != AlgRS256 {
			return nil, fmt.Errorf("%w: an RSA key with algorithm %d (accepted: -257, RS256)", errCOSE, alg)
		}
		n, err := bytesAt(labelCrv, 0)
		if err != nil {
			return nil, err
		}
		e, err := bytesAt(labelX, 0)
		if err != nil {
			return nil, err
		}
		if len(n) == 0 || n[0] == 0 || len(e) == 0 || len(e) > 4 || e[0] == 0 {
			return nil, fmt.Errorf("%w: an RSA key's n or e is not a minimal big-endian integer", errCOSE)
		}
		N := new(big.Int).SetBytes(n)
		if N.BitLen() < MinRSABits {
			return nil, fmt.Errorf("%w: an RSA key of %d bits, under %d", errCOSE, N.BitLen(), MinRSABits)
		}
		E := int64(0)
		for _, c := range e {
			E = E<<8 | int64(c)
		}
		if E < 3 || E%2 == 0 || E > 1<<31-1 {
			return nil, fmt.Errorf("%w: an RSA key with exponent %d", errCOSE, E)
		}
		return &coseKey{alg: alg, pub: &rsa.PublicKey{N: N, E: int(E)}}, nil
	}
}

// spkiPEM is a public key as a PEM "PUBLIC KEY" block (SubjectPublicKeyInfo),
// the form most languages' crypto libraries load.
func spkiPEM(pub crypto.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})), nil
}

// cborMap is a CBOR map with integer keys, the only kind a COSE_Key is.
type cborMap map[int64]any

// cborDecoder reads the CBOR subset a COSE_Key needs (RFC 8949): unsigned
// and negative integers, byte and text strings, arrays, maps with integer
// keys, and false, true and null. Lengths are definite; tags, floats and
// other simple values are refused.
type cborDecoder struct {
	b   []byte
	pos int
}

const maxCBORDepth = 4

func (d *cborDecoder) head() (major byte, arg uint64, err error) {
	if d.pos >= len(d.b) {
		return 0, 0, errors.New("truncated")
	}
	ib := d.b[d.pos]
	d.pos++
	major, ai := ib>>5, ib&0x1f
	switch {
	case ai < 24:
		return major, uint64(ai), nil
	case ai <= 27:
		n := 1 << (ai - 24)
		if d.pos+n > len(d.b) {
			return 0, 0, errors.New("truncated")
		}
		var buf [8]byte
		copy(buf[8-n:], d.b[d.pos:d.pos+n])
		d.pos += n
		return major, binary.BigEndian.Uint64(buf[:]), nil
	default:
		return 0, 0, fmt.Errorf("additional information %d (indefinite or reserved) is not accepted", ai)
	}
}

func (d *cborDecoder) item(depth int) (any, error) {
	if depth > maxCBORDepth {
		return nil, errors.New("nested too deeply")
	}
	major, arg, err := d.head()
	if err != nil {
		return nil, err
	}
	switch major {
	case 0:
		if arg > 1<<63-1 {
			return nil, errors.New("integer out of range")
		}
		return int64(arg), nil
	case 1:
		if arg > 1<<63-1 {
			return nil, errors.New("integer out of range")
		}
		return -1 - int64(arg), nil
	case 2, 3:
		if arg > uint64(len(d.b)-d.pos) {
			return nil, errors.New("truncated string")
		}
		s := d.b[d.pos : d.pos+int(arg)]
		d.pos += int(arg)
		if major == 3 {
			if !utf8.Valid(s) {
				return nil, errors.New("text string is not UTF-8")
			}
			return string(s), nil
		}
		return append([]byte(nil), s...), nil
	case 4:
		if arg > uint64(len(d.b)-d.pos) {
			return nil, errors.New("truncated array")
		}
		arr := make([]any, 0, arg)
		for range arg {
			v, err := d.item(depth + 1)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		return arr, nil
	case 5:
		if arg > uint64(len(d.b)-d.pos) {
			return nil, errors.New("truncated map")
		}
		m := make(cborMap, arg)
		for range arg {
			k, err := d.item(depth + 1)
			if err != nil {
				return nil, err
			}
			label, ok := k.(int64)
			if !ok {
				return nil, errors.New("a map key is not an integer")
			}
			if _, dup := m[label]; dup {
				return nil, fmt.Errorf("label %d appears twice", label)
			}
			v, err := d.item(depth + 1)
			if err != nil {
				return nil, err
			}
			m[label] = v
		}
		return m, nil
	case 7:
		switch arg {
		case 20:
			return false, nil
		case 21:
			return true, nil
		case 22:
			return nil, nil
		}
		return nil, fmt.Errorf("simple value or float %d is not accepted", arg)
	default: // 6: tags
		return nil, errors.New("tags are not accepted")
	}
}
