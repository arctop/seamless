package push

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	// saltSize and recordSize are in the message's header (RFC 8188, section
	// 2.1). The record size is only a bound here: a push is one record.
	saltSize   = 16
	recordSize = 4096
	// lastRecord ends the last record's plaintext; what follows it is padding
	// (RFC 8188, section 2).
	lastRecord = 2
	// paddedSize is the length of every plaintext, its end mark and padding
	// included. The longest message today is under half of it, and a message
	// that would not fit is refused, never sent longer. A change shows a push
	// service which version an install runs, so leave it.
	paddedSize = 256
	// bodySize is therefore the length of every body: the header (salt, record
	// size, key length, key), the plaintext and GCM's tag.
	bodySize = saltSize + 4 + 1 + pointSize + paddedSize + 16
)

// pointSize is an uncompressed P-256 point, authSize a registration's auth
// secret.
const (
	pointSize = 65
	authSize  = 16
)

var errTooLong = errors.New("push: the message is longer than every message is")

// encrypt encrypts plaintext for the phone that holds the private half of
// p256dh and the auth secret, as RFC 8291 says (aes128gcm). Every result has
// one length, bodySize: plaintext is padded up to it, and one that does not fit
// is an error. The key pair and the salt are new for every message.
func encrypt(p256dh *ecdh.PublicKey, auth, plaintext []byte) ([]byte, error) {
	ephemeral, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("push.encrypt: %w", err)
	}
	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("push.encrypt: %w", err)
	}
	if len(plaintext) >= paddedSize {
		return nil, fmt.Errorf("push.encrypt: %w", errTooLong)
	}
	record := make([]byte, paddedSize) // zeros after the end mark
	copy(record, plaintext)
	record[len(plaintext)] = lastRecord
	body, err := seal(ephemeral, salt, p256dh, auth, record)
	if err != nil {
		return nil, fmt.Errorf("push.encrypt: %w", err)
	}
	return body, nil
}

// seal is the message whose one record is record, end mark and padding
// included.
func seal(ephemeral *ecdh.PrivateKey, salt []byte, p256dh *ecdh.PublicKey, auth, record []byte) ([]byte, error) {
	shared, err := ephemeral.ECDH(p256dh)
	if err != nil {
		return nil, fmt.Errorf("key agreement: %w", err)
	}
	own := ephemeral.PublicKey().Bytes()
	key, nonce, err := contentKeys(shared, salt, p256dh.Bytes(), own, auth)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	body := make([]byte, 0, saltSize+4+1+len(own)+len(record)+gcm.Overhead())
	body = append(body, salt...)
	body = binary.BigEndian.AppendUint32(body, recordSize)
	body = append(body, byte(len(own)))
	body = append(body, own...)
	return gcm.Seal(body, nonce, record, nil), nil
}

// contentKeys derives the record's key and nonce from the shared secret (RFC
// 8291, section 3.4). phone and server are the two public points.
func contentKeys(shared, salt, phone, server, auth []byte) (key, nonce []byte, err error) {
	info := "WebPush: info\x00" + string(phone) + string(server)
	ikm, err := hkdf.Key(sha256.New, shared, auth, info, sha256.Size)
	if err != nil {
		return nil, nil, fmt.Errorf("derive: %w", err)
	}
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, nil, fmt.Errorf("derive: %w", err)
	}
	if key, err = hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16); err != nil {
		return nil, nil, fmt.Errorf("derive: %w", err)
	}
	if nonce, err = hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12); err != nil {
		return nil, nil, fmt.Errorf("derive: %w", err)
	}
	return key, nonce, nil
}
