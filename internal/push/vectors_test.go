package push

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/notify"
	"github.com/arctop/seamless/internal/ownerneeds"
)

// testdata/wakes.json is what the phone app's tests read (android/app, package
// wake): the message of every kind, and the body a phone is sent for it. It is
// made here by the code the daemon sends with, for a phone whose keys are the
// ones printed in RFC 8291, with a server key and a salt derived from the
// kind's name instead of drawn, so that it is made alike every time:
//
//	PUSH_VECTORS=write go test ./internal/push -run TestWakeVectors_AreTheSenders -count=1
//
// Without the variable the test holds the committed file to it byte for byte.

const (
	wvFile    = "testdata/wakes.json"
	wvRebuild = "PUSH_VECTORS=write go test ./internal/push -run TestWakeVectors_AreTheSenders -count=1"
	// The user agent's private key and the auth secret of RFC 8291, section 5.
	wvPrivate = "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"
	wvAuth    = "BTBZMqHH6r4Tts7J_aSIgg"
)

type (
	wvPhone struct {
		// PrivateKey is the key as PKCS #8 has it (DER), PublicKey its point.
		PrivateKey string `json:"private_key"`
		P256dh     string `json:"p256dh"`
		Auth       string `json:"auth"`
	}
	wvWake struct {
		Kind string `json:"kind,omitempty"`
		// Message is the message as text, Body what the push service is handed.
		Message string `json:"message"`
		Body    string `json:"body"`
	}
	wvVectors struct {
		About string   `json:"about"`
		Phone wvPhone  `json:"phone"`
		Wakes []wvWake `json:"wakes"`
		// Longest is a body whose message is as long as a message can be.
		Longest wvWake `json:"longest"`
	}
)

func wvRender(t *testing.T) []byte {
	t.Helper()
	private, err := b64.DecodeString(wvPrivate)
	require.NoError(t, err)
	phone, err := ecdh.P256().NewPrivateKey(private)
	require.NoError(t, err)
	auth, err := b64.DecodeString(wvAuth)
	require.NoError(t, err)
	signer, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), private)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(signer)
	require.NoError(t, err)

	body := func(name string, message []byte) string {
		server := sha256.Sum256([]byte("server key for " + name))
		ephemeral, err := ecdh.P256().NewPrivateKey(server[:])
		require.NoError(t, err)
		salt := sha256.Sum256([]byte("salt for " + name))
		require.Less(t, len(message), paddedSize)
		record := make([]byte, paddedSize)
		copy(record, message)
		record[len(message)] = lastRecord
		out, err := seal(ephemeral, salt[:saltSize], phone.PublicKey(), auth, record)
		require.NoError(t, err)
		require.Len(t, out, bodySize)
		require.Equal(t, message, ppPhone{key: phone, auth: auth}.open(t, out))
		return b64.EncodeToString(out)
	}
	file := wvVectors{
		About: "What a phone is sent for each kind of thing that waits, made by internal/push's tests: " + wvRebuild +
			". The keys are RFC 8291's own example and protect nothing. Binary values are base64url without padding.",
		Phone: wvPhone{b64.EncodeToString(der), b64.EncodeToString(phone.PublicKey().Bytes()), wvAuth},
	}
	at := time.Date(2026, 12, 26, 12, 0, 0, 123456789, time.UTC)
	for i, kind := range ownerneeds.Kinds {
		id := "01MAQ00000000000000000000" + string("0123456789ABCDEFGHJKMNPQRSTVWXYZ"[i])
		message, err := payload(notify.Signal{ID: id, Kind: kind, Time: at.Add(time.Duration(i) * time.Second)})
		require.NoError(t, err)
		file.Wakes = append(file.Wakes, wvWake{Kind: kind, Message: string(message), Body: body(kind, message)})
	}
	longest := make([]byte, paddedSize-1)
	for i := range longest {
		longest[i] = 'x'
	}
	file.Longest = wvWake{Message: string(longest), Body: body("longest", longest)}
	out, err := json.MarshalIndent(file, "", "  ")
	require.NoError(t, err)
	return append(out, '\n')
}

func TestWakeVectors_AreTheSenders(t *testing.T) {
	want := wvRender(t)
	path := filepath.FromSlash(wvFile)
	if os.Getenv("PUSH_VECTORS") == "write" {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, want, 0o644))
	}
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, string(want), string(got),
		"%s is not what the sender makes. Phones read what it says: once the change is meant, %s", wvFile, wvRebuild)
}
