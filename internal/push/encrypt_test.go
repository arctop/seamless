package push

import (
	"crypto/ecdh"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/notify"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/jcs"
)

// The worked example of RFC 8291 (section 5 and Appendix A). It checks itself:
// the published body comes out only of the published keys, salt and text.
func TestSeal_RFC8291Example(t *testing.T) {
	decode := func(s string) []byte {
		out, err := b64.DecodeString(s)
		require.NoError(t, err)
		return out
	}
	const (
		plaintext = "V2hlbiBJIGdyb3cgdXAsIEkgd2FudCB0byBiZSBhIHdhdGVybWVsb24"
		asPrivate = "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"
		asPublic  = "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8"
		uaPrivate = "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"
		uaPublic  = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
		salt      = "DGv6ra1nlYgDCS1FRnbzlw"
		auth      = "BTBZMqHH6r4Tts7J_aSIgg"
		cek       = "oIhVW04MRdy2XN9CiKLxTg"
		nonce     = "4h_95klXJ5E_qnoN"
		body      = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27ml" +
			"mlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPT" +
			"pK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	)
	server, err := ecdh.P256().NewPrivateKey(decode(asPrivate))
	require.NoError(t, err)
	require.Equal(t, asPublic, b64.EncodeToString(server.PublicKey().Bytes()))
	phoneKey, err := ecdh.P256().NewPrivateKey(decode(uaPrivate))
	require.NoError(t, err)
	require.Equal(t, uaPublic, b64.EncodeToString(phoneKey.PublicKey().Bytes()))
	text := decode(plaintext)
	require.Equal(t, "When I grow up, I want to be a watermelon", string(text))

	shared, err := server.ECDH(phoneKey.PublicKey())
	require.NoError(t, err)
	gotKey, gotNonce, err := contentKeys(shared, decode(salt), decode(uaPublic), decode(asPublic), decode(auth))
	require.NoError(t, err)
	require.Equal(t, cek, b64.EncodeToString(gotKey))
	require.Equal(t, nonce, b64.EncodeToString(gotNonce))

	got, err := seal(server, decode(salt), phoneKey.PublicKey(), decode(auth), append(decode(plaintext), lastRecord))
	require.NoError(t, err)
	require.Equal(t, body, b64.EncodeToString(got))
	require.Equal(t, text, ppPhone{key: phoneKey, auth: decode(auth)}.open(t, decode(body)))
}

// The message, byte for byte: four members and no fifth.
func TestPayload_Golden(t *testing.T) {
	full := ppSignal
	full.Item = "access:01MAQ0000000000000000000ZZ" // only a full signal has one, and it stays here
	got, err := payload(full)
	require.NoError(t, err)
	require.Equal(t, `{"id":"01MAQ0000000000000000000AA","kind":"access","ts":"2026-12-26T09:30:00.000000000Z","v":1}`, string(got))

	var members map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(got, &members))
	require.Len(t, members, 4)
	canonical, err := jcs.Canonicalize(got)
	require.NoError(t, err)
	require.Equal(t, string(canonical), string(got))
}

// Whatever kind began to wait, and whenever, the push service sees one length;
// and no two messages share a key or a salt.
func TestEncrypt_OneLengthForEveryKind(t *testing.T) {
	p := ppNewPhone(t)
	heads := map[string]bool{}
	for _, kind := range ownerneeds.Kinds {
		sig := notify.Signal{ID: ppSignal.ID, Kind: kind, Time: ppSignal.Time.Add(time.Duration(len(kind)))}
		message, err := payload(sig)
		require.NoError(t, err)
		require.Less(t, len(message), paddedSize/2, "room for a longer kind")
		body, err := encrypt(p.key.PublicKey(), p.auth, message)
		require.NoError(t, err)
		require.Len(t, body, bodySize, kind)
		require.Equal(t, string(message), string(p.open(t, body)))
		heads[string(body[:saltSize])] = true
		heads[string(body[saltSize+5:saltSize+5+pointSize])] = true
	}
	require.Len(t, heads, 2*len(ownerneeds.Kinds))
	require.LessOrEqual(t, bodySize, 4096, "what a push service must take (RFC 8030, section 7.2)")

	longest := make([]byte, paddedSize-1)
	for i := range longest {
		longest[i] = 'x'
	}
	body, err := encrypt(p.key.PublicKey(), p.auth, longest)
	require.NoError(t, err)
	require.Len(t, body, bodySize)
	require.Equal(t, longest, p.open(t, body))
	_, err = encrypt(p.key.PublicKey(), p.auth, append(longest, 'x'))
	require.ErrorIs(t, err, errTooLong, "one that does not fit is refused, never longer")
}
