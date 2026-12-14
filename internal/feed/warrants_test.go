package feed

import (
	"encoding/json"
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

// A warrant-bound filing (task.filed) leaves as an agent frame with the
// task, the warrant, the executor, the owner's label, the requester's
// account and session, the content hash, the sizes and whether it landed
// proposed -- never the task's title or body, whatever the payload carries.
// A refused tasks_file leaves as access.refused with its fixed reason code
// and the warrant, and no message.
func TestFrames_TaskFiled(t *testing.T) {
	m := testMapper()
	ts := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	const (
		task     = "01KX0000000000000000000070"
		warrant  = "01KX0000000000000000000071"
		reqSess  = "01KX0000000000000000000072"
		hash     = "sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		secret   = "Ship the vault's numbers"
		bodyText = "the quarterly figures, in full"
	)
	f := m.frame(core.Event{ID: "01KX0000000000000000000073", TS: ts, Kind: core.EventTaskFiled, ItemID: task,
		ProjectSlug: "example-tracker", Payload: map[string]any{
			"warrant": warrant, "executor": "guard", "label": "example-co guard", "catalog": "outward",
			"warrant_action": "file_task", "requester_account": "_example_hub", "requester_session": reqSess,
			"hash": hash, "title_bytes": 24, "body_bytes": 30, "proposed": true,
			"title": secret, "body": bodyText, "params": map[string]any{"title": secret},
		}}, session{})
	require.NoError(t, f.validate())
	require.Equal(t, "agent", f.Class)
	require.Equal(t, "success", f.Outcome)
	for k, v := range map[string]any{
		"warrant_id": warrant, "executor": "guard", "label": "example-co guard", "catalog": "outward",
		"warrant_action": "file_task", "requester_account": "_example_hub", "requester_session_id": reqSess,
		"content_hash": hash, "title_bytes": float64(24), "body_bytes": float64(30), "proposed": true,
	} {
		require.EqualValues(t, v, f.Fields[k], k)
	}
	raw, err := json.Marshal(f)
	require.NoError(t, err)
	require.NotContains(t, string(raw), secret)
	require.NotContains(t, string(raw), bodyText)
	for _, k := range []string{"title", "body", "params"} {
		require.NotContains(t, f.Fields, k)
	}

	// A label off the config's pattern is dropped, not passed through.
	odd := m.frame(core.Event{TS: ts, Kind: core.EventTaskFiled, Payload: map[string]any{
		"label": "line one\nline two", "warrant": "../../etc"}}, session{})
	require.NotContains(t, odd.Fields, "label")
	require.NotContains(t, odd.Fields, "warrant_id")

	refused := m.frame(core.Event{TS: ts, Kind: core.EventAccessRefused, Payload: map[string]any{
		"reason": "no_valid_chain", "surface": "tasks_file", "tool": "tasks_file", "executor": "guard",
		"warrant": warrant, "message": "refused (no_valid_chain): secret words"}}, session{})
	require.NoError(t, refused.validate())
	require.Equal(t, "blocked", refused.Outcome)
	for k, v := range map[string]any{"reason": "no_valid_chain", "surface": "tasks_file", "executor": "guard",
		"warrant_id": warrant} {
		require.Equal(t, v, refused.Fields[k], k)
	}
	raw, err = json.Marshal(refused)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "secret words")
}
