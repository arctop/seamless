package feed

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// A rule.matched frame (tool-time rules): the memory, the tool, the trigger's
// mode and what came of it reach the frame; a confirmed refuse is blocked,
// medium. The event never carries the command, and the frame has no field
// that could.
func TestFrames_RuleMatched(t *testing.T) {
	m := testMapper()
	ts := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	mem := "01KX0000000000000000000M51"
	warned := m.frame(core.Event{ID: "01KX0000000000000000000051", TS: ts, Kind: core.EventRuleMatched,
		SessionID: "S1", ProjectSlug: "demo", ItemID: mem, Payload: map[string]any{
			"item_ids": []string{mem}, "tool": "bash", "mode": "warn", "outcome": "warned"}},
		session{name: "cc/ab12cd34"})
	require.NoError(t, warned.validate())
	require.Equal(t, "rule_matched", warned.Activity)
	require.Equal(t, "agent", warned.Class)
	require.Equal(t, "low", warned.Severity)
	require.Equal(t, "success", warned.Outcome)
	require.Equal(t, map[string]any{"event_id": "01KX0000000000000000000051", "item_id": mem, "item_ids": mem,
		"tool": "bash", "mode": "warn", "outcome": "warned"}, warned.Fields)

	refused := m.frame(core.Event{ID: "01KX0000000000000000000052", TS: ts, Kind: core.EventRuleMatched,
		SessionID: "S1", ProjectSlug: "vault-project", ItemID: mem, Payload: map[string]any{
			"item_ids": []string{mem}, "tool": "bash", "mode": "refuse", "outcome": "refused"}},
		session{name: "cc/ab12cd34"})
	require.NoError(t, refused.validate())
	require.Equal(t, "medium", refused.Severity)
	require.Equal(t, "blocked", refused.Outcome)
	raw, err := json.Marshal(refused)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "vault-project", "an isolated project leaves as a keyed hash")
}
