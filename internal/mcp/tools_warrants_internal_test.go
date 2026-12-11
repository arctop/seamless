package mcp

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/warrants"
)

// The validity read's answer, byte for byte: a broker parses it with a strict
// key allowlist (chain, status, valid_until, warrant), so the plain read must
// never grow a key. Only a read asked with pending adds request, and
// request_id unless request is none.
func TestValidityJSON_Pinned(t *testing.T) {
	until := time.Date(2026, 12, 12, 13, 0, 0, 0, time.UTC)
	w := store.Warrant{ID: "01M9WARRANTWARRANTWARRANTW", State: store.WarrantSigned, Hash: "ab12",
		Canonical: []byte(`{"v":1}`), ExpiresAt: until, Renews: "01M9RENEWEDRENEWEDRENEWEDR"}
	valid := warrants.Validity{Chain: "01M9CHAINCHAINCHAINCHAINCH", Status: warrants.ValidityValid, ValidUntil: &until,
		Warrant: &w, Proof: &store.WarrantProof{Kind: "passkey", Proof: []byte(`{"p":1}`)}}
	revoked := warrants.Validity{Chain: "01M9CHAINCHAINCHAINCHAINCH", Status: warrants.ValidityRevoked, Warrant: &w}
	none := warrants.Validity{Chain: "01M9CHAINCHAINCHAINCHAINCH", Status: warrants.ValidityNone}

	pinned := func(v warrants.Validity) string {
		t.Helper()
		b, err := json.Marshal(validityJSON(v))
		require.NoError(t, err)
		return string(b)
	}
	const signed = `"warrant":{"canonical":"eyJ2IjoxfQ","expires_at":"2026-12-12T13:00:00Z","hash":"ab12",` +
		`"id":"01M9WARRANTWARRANTWARRANTW","proof":{"p":1},"proof_kind":"passkey",` +
		`"renews":"01M9RENEWEDRENEWEDRENEWEDR","state":"signed"}`
	require.Equal(t, `{"chain":"01M9CHAINCHAINCHAINCHAINCH","status":"valid","valid_until":"2026-12-12T13:00:00Z",`+
		signed+`}`, pinned(valid))
	require.Equal(t, `{"chain":"01M9CHAINCHAINCHAINCHAINCH","status":"revoked",`+
		`"warrant":{"id":"01M9WARRANTWARRANTWARRANTW","state":"signed"}}`, pinned(revoked))
	require.Equal(t, `{"chain":"01M9CHAINCHAINCHAINCHAINCH","status":"none"}`, pinned(none))

	valid.Request, valid.RequestID = store.WarrantDeclined, "01M9REQUESTREQUESTREQUESTR"
	require.Equal(t, `{"chain":"01M9CHAINCHAINCHAINCHAINCH","request":"declined",`+
		`"request_id":"01M9REQUESTREQUESTREQUESTR","status":"valid","valid_until":"2026-12-12T13:00:00Z",`+
		signed+`}`, pinned(valid))
	none.Request = warrants.ValidityNone
	require.Equal(t, `{"chain":"01M9CHAINCHAINCHAINCHAINCH","request":"none","status":"none"}`, pinned(none))
}
