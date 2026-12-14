package feed

import (
	"encoding/json"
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

// A board conversation's events (plan dispatcher-hub, DA-T4) leave with ids,
// both sides' accounts, the project, times, counts and the end's reason,
// never the requester's words or a message's text; the board's events of its
// messages name the conversation, and an opening with the release reads high.
func TestFrames_BoardConversation(t *testing.T) {
	m := testMapper()
	ts := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	conv := "01KX0000000000000000000071"
	requester, counterpart := "01KX0000000000000000000072", "01KX0000000000000000000073"
	opened := ts.Add(-time.Hour)
	leaks := map[string]any{"text": "secret", "body": "secret", "reason": "compare the secret notes"}
	payload := func(release bool) map[string]any {
		p := map[string]any{"conversation": conv, "project": "example-co-vault", "state": "open",
			"requester_session": requester, "requester_account": "_example_hub", "counterpart_session": counterpart,
			"counterpart_account": "", "requested_at": opened, "opened_at": opened, "expires_at": ts.Add(time.Hour),
			"release": release, "proof": "passkey", "messages": 4, "bytes": 300, "end_reason": "closed",
			"ended_at": ts.Format(time.RFC3339Nano)}
		for k, v := range leaks {
			p[k] = v
		}
		return p
	}
	for _, kind := range []core.EventKind{core.EventBoardConversationRequested, core.EventBoardConversationOpened,
		core.EventBoardConversationClosed, core.EventBoardConversationExpired} {
		f := m.frame(core.Event{TS: ts, Kind: kind, SessionID: requester, ItemID: conv, ProjectSlug: "example-co-app",
			Payload: payload(false)}, session{})
		require.NoError(t, f.validate(), kind)
		for k, v := range map[string]any{"conversation_id": conv, "requester_session_id": requester,
			"counterpart_session_id": counterpart, "message_count": 4, "bytes": 300, "end_reason": "closed", "state": "open",
			"proof": "passkey", "release": false, "requester_account": "_example_hub",
			"opened_at": opened.Format("2006-01-02T15:04:05.000Z"), "ended_at": ts.Format("2006-01-02T15:04:05.000Z")} {
			require.EqualValues(t, v, f.Fields[k], "%s %s", kind, k)
		}
		require.NotEmpty(t, f.Fields["target_project"], kind)
		require.NotContains(t, f.Fields, "counterpart_account", "the owner's account is no restricted account")
		for k := range leaks {
			require.NotContains(t, f.Fields, k, kind)
		}
		raw, err := json.Marshal(f)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "secret", kind)
	}
	f := m.frame(core.Event{TS: ts, Kind: core.EventBoardConversationOpened, SessionID: requester, ItemID: conv,
		Payload: payload(true)}, session{})
	require.Equal(t, "high", f.Severity, "a release lets heard content into the requester's unit")
	f = m.frame(core.Event{TS: ts, Kind: core.EventBoardConversationOpened, SessionID: requester, ItemID: conv,
		Payload: payload(false)}, session{})
	require.Equal(t, "medium", f.Severity)

	posted := m.frame(core.Event{TS: ts, Kind: core.EventBoardPosted, SessionID: requester, ItemID: conv,
		Payload: map[string]any{"message": conv, "msg_type": "text", "to": "session", "conversation": conv,
			"text": "secret"}}, session{})
	require.Equal(t, conv, posted.Fields["conversation_id"])
	require.NotContains(t, posted.Fields, "text")
	for reason, want := range map[string]string{"conversation_limit": "low", "conversation_ended": "medium"} {
		f := m.frame(core.Event{TS: ts, Kind: core.EventBoardRefused, SessionID: requester, Payload: map[string]any{
			"reason": reason, "to": "session", "conversation": conv}}, session{})
		require.Equal(t, want, f.Severity, reason)
		require.Equal(t, conv, f.Fields["conversation_id"], reason)
	}
}
