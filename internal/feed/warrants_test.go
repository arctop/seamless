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

// A scope warrant's renewal events (WR5) leave with the chain, the warrant
// renewed and the state an expiry came from, and nothing else: warrant.renewed
// an auth frame, warrant.expiring and warrant.expired agent frames.
func TestFrames_WarrantRenewals(t *testing.T) {
	m := testMapper()
	ts := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	const (
		chain   = "01KX0000000000000000000060"
		renewal = "01KX0000000000000000000061"
	)
	renewed := m.frame(core.Event{TS: ts, Kind: core.EventWarrantRenewed, ItemID: renewal, ProjectSlug: "example-app",
		Payload: map[string]any{"renews": chain, "chain": chain, "executor": "example-code-host",
			"scope": map[string]any{"accounts": []string{"_example_dispatcher"}}, "attachments": "secret"}}, session{})
	require.NoError(t, renewed.validate())
	require.Equal(t, "auth", renewed.Class)
	require.Equal(t, map[string]any{"renews_id": chain, "chain_id": chain, "executor": "example-code-host"},
		without(renewed.Fields, "item_id", "project"))

	expiring := m.frame(core.Event{TS: ts, Kind: core.EventWarrantExpiring, ItemID: renewal, Payload: map[string]any{
		"catalog": "example-code-host", "warrant_action": "work_scope", "executor": "example-code-host", "chain": chain,
		"expires_at": "2026-12-08T13:00:00Z"}}, session{})
	require.NoError(t, expiring.validate())
	require.Equal(t, "agent", expiring.Class)
	require.Equal(t, chain, expiring.Fields["chain_id"])
	require.Equal(t, "work_scope", expiring.Fields["warrant_action"])

	expired := m.frame(core.Event{TS: ts, Kind: core.EventWarrantExpired, ItemID: renewal, Payload: map[string]any{
		"from": "signed", "chain": chain, "renews": chain}}, session{})
	require.NoError(t, expired.validate())
	require.Equal(t, "signed", expired.Fields["from"])
	require.Equal(t, chain, expired.Fields["chain_id"])
	require.Equal(t, chain, expired.Fields["renews_id"])

	// A chain that is no id is dropped, not passed through.
	odd := m.frame(core.Event{TS: ts, Kind: core.EventWarrantRenewed, Payload: map[string]any{"chain": "../../etc"}}, session{})
	require.NotContains(t, odd.Fields, "chain_id")
}

// without is fields less keys.
func without(fields map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for k, v := range fields {
		out[k] = v
	}
	for _, k := range keys {
		delete(out, k)
	}
	return out
}
