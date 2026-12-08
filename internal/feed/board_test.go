package feed

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// A board event leaves with its allowlisted fields only: the message's id,
// type and schema, the recipient's kind, counts, the size and a reason, never
// the text, a typed message's values, a channel's name or the refs, whatever
// the payload carries.
func TestFrames_Board(t *testing.T) {
	m := testMapper()
	ts := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	msg := "01KX0000000000000000000061"
	sender, recipient := "01KX0000000000000000000062", "01KX0000000000000000000063"
	leaks := map[string]any{"text": "secret", "fields": map[string]any{"task": "secret"}, "channel": "example-ops",
		"refs": []any{"01KX0000000000000000000064"}, "body": "secret"}
	with := func(p map[string]any) map[string]any {
		for k, v := range leaks {
			p[k] = v
		}
		return p
	}

	posted := m.frame(core.Event{TS: ts, Kind: core.EventBoardPosted, SessionID: sender, ItemID: msg, ProjectSlug: "example-app",
		Payload: with(map[string]any{"message": msg, "msg_type": "status", "schema": "status/1", "to": "channel",
			"recipients": 3, "dropped": 1, "size": 120, "needs_owner": true})}, session{})
	require.NoError(t, posted.validate())
	for k, v := range map[string]any{"message_id": msg, "msg_type": "status", "schema": "status/1", "to": "channel",
		"recipients": 3, "dropped": 1, "size": 120, "needs_owner": true} {
		require.EqualValues(t, v, posted.Fields[k], k)
	}
	for k := range leaks {
		require.NotContains(t, posted.Fields, k)
	}

	delivered := m.frame(core.Event{TS: ts, Kind: core.EventBoardDelivered, SessionID: recipient, ItemID: msg,
		Payload: with(map[string]any{"message": msg, "msg_type": "text", "to": "session", "to_session": recipient,
			"from_session": sender, "via": "hook"})}, session{})
	require.NoError(t, delivered.validate())
	for k, v := range map[string]any{"message_id": msg, "msg_type": "text", "to": "session", "to_session_id": recipient,
		"from_session_id": sender, "via": "hook"} {
		require.Equal(t, v, delivered.Fields[k], k)
	}
	for k := range leaks {
		require.NotContains(t, delivered.Fields, k)
	}

	// A refusal at a fence, of a type, or of a message whose edge changed is
	// an auth decision; one a limit made is the agent's own.
	for reason, want := range map[string][2]string{
		"fence": {"auth", "medium"}, "type": {"auth", "medium"}, "edge_changed": {"auth", "medium"},
		"rate": {"agent", "low"}, "size": {"agent", "low"}, "pending": {"agent", "low"}, "members": {"agent", "low"},
	} {
		f := m.frame(core.Event{TS: ts, Kind: core.EventBoardRefused, SessionID: sender, Payload: with(map[string]any{
			"reason": reason, "to": "session", "msg_type": "control", "size": 40, "suppressed": 2})}, session{})
		require.NoError(t, f.validate(), reason)
		require.Equal(t, want[0], f.Class, reason)
		require.Equal(t, want[1], f.Severity, reason)
		require.Equal(t, "blocked", f.Outcome, reason)
		require.Equal(t, reason, f.Fields["reason"])
		require.EqualValues(t, 2, f.Fields["suppressed"])
		for k := range leaks {
			require.NotContains(t, f.Fields, k)
		}
	}
}
