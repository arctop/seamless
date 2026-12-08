package feed

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// A warrant event leaves with its allowlisted names only: never params,
// target values, a justification, a mission or bytes, whatever the payload
// carries.
func TestFrames_Warrants(t *testing.T) {
	m := testMapper()
	ts := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	id := "01KX0000000000000000000051"
	f := m.frame(core.Event{ID: "01KX0000000000000000000050", TS: ts, Kind: core.EventWarrantRequested, ItemID: id,
		ProjectSlug: "example-app", Payload: map[string]any{
			"catalog": "example-code-host", "warrant_action": "merge_change", "tier": "signed", "state": "requested",
			"executor": "example-code-host", "warrant_reason": "requested",
			"params": map[string]any{"method": "squash"}, "justification": "secret", "mission": "secret", "canonical": "e30",
		}}, session{})
	require.NoError(t, f.validate())
	require.Equal(t, "agent", f.Class)
	for k, v := range map[string]any{"catalog": "example-code-host", "warrant_action": "merge_change", "tier": "signed",
		"state": "requested", "executor": "example-code-host", "warrant_reason": "requested"} {
		require.Equal(t, v, f.Fields[k], k)
	}
	for _, k := range []string{"params", "justification", "mission", "canonical"} {
		require.NotContains(t, f.Fields, k)
	}

	refused := m.frame(core.Event{TS: ts, Kind: core.EventWarrantRefused, ItemID: id, Payload: map[string]any{
		"catalog": "example-code-host", "warrant_action": "merge_change", "warrant_reason": "precondition:checks_green",
		"detail": "secret"}}, session{})
	require.NoError(t, refused.validate())
	require.Equal(t, "failure", refused.Outcome)
	require.Equal(t, "precondition:checks_green", refused.Fields["warrant_reason"])
	require.NotContains(t, refused.Fields, "detail")

	signed := m.frame(core.Event{TS: ts, Kind: core.EventWarrantSigned, ItemID: id, Payload: map[string]any{
		"catalog": "example-code-host", "warrant_action": "create_change", "batch": "01KX0000000000000000000052"}}, session{})
	require.NoError(t, signed.validate())
	require.Equal(t, "auth", signed.Class)
	require.Equal(t, "01KX0000000000000000000052", signed.Fields["batch_id"])

	// A code that is not one is dropped, not passed through.
	odd := m.frame(core.Event{TS: ts, Kind: core.EventWarrantRefused, Payload: map[string]any{
		"warrant_reason": "Not A Code; rm -rf"}}, session{})
	require.NotContains(t, odd.Fields, "warrant_reason")
}
