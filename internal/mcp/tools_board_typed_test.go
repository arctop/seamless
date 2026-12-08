package mcp_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// Every control verb and the status schema go through board_post as typed
// messages: validated strictly, stored as their canonical form with their
// schema version, and read back as such; a status that asks for the owner is
// marked so. Text and fields never mix, and the ids a typed message names
// must be items the sender can see.
func TestBoardPost_TypedMessagesAreValidatedAndStoredCanonical(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	_, err := store.EnsureProject(ctx, db, "example-vault", "example-vault")
	require.NoError(t, err)
	require.NoError(t, store.SetProjectIsolation(ctx, db, "example-vault", core.IsolationSealed))
	seedAgentAmbient(t, ctx, db, "cc/sender", "demo", "/work/demo", "100.1")
	seedAgentAmbient(t, ctx, db, "cc/recipient", "demo", "/work/demo", "200.2")
	seedAgentAmbient(t, ctx, db, "cc/vault", "example-vault", "/work/vault", "300.3")
	from, to := dialAgent(t, ctx, url, "100.1"), dialAgent(t, ctx, url, "200.2")
	vault := dialAgent(t, ctx, url, "300.3")
	task, _ := callJSON(t, ctx, from, "tasks_add", map[string]any{"title": "fix the flake"})["id"].(string)
	note, _ := callJSON(t, ctx, from, "notes_create", map[string]any{"title": "flake notes", "body": "b"})["id"].(string)
	mem, _ := writeMemory(t, ctx, from, "flake-cause", nil)["id"].(string)
	sealedTask, _ := callJSON(t, ctx, vault, "tasks_add", map[string]any{"title": "sealed work"})["id"].(string)

	before := bdCount(t, db, `SELECT COUNT(*) FROM tasks`)
	for _, tc := range []struct {
		typ    string
		fields map[string]any
		body   string
	}{
		{"control", map[string]any{"verb": "pause", "task": strings.ToLower(task), "until": "2026-12-08T06:00:10Z", "reason": "budget"},
			`{"reason":"budget","schema":"control/1","task":"` + task + `","until":"2026-12-08T06:00:00Z","verb":"pause"}`},
		{"control", map[string]any{"verb": "resume", "task": task}, `{"schema":"control/1","task":"` + task + `","verb":"resume"}`},
		{"control", map[string]any{"verb": "wrap_up", "by": "2026-12-08T07:00:00Z"},
			`{"by":"2026-12-08T07:00:00Z","schema":"control/1","verb":"wrap_up"}`},
		{"control", map[string]any{"verb": "reread_task", "task": task, "revision": 2},
			`{"revision":2,"schema":"control/1","task":"` + task + `","verb":"reread_task"}`},
		{"control", map[string]any{"schema": "control/1", "verb": "pool_switch", "pool": "pool-b"},
			`{"pool":"pool-b","schema":"control/1","verb":"pool_switch"}`},
		{"status", map[string]any{"state": "blocked", "reason": "needs_decision", "task": task, "ids": []any{note, mem},
			"needs_owner": true},
			`{"ids":["` + note + `","` + mem + `"],"needs_owner":true,"reason":"needs_decision","schema":"status/1","state":"blocked","task":"` + task + `"}`},
	} {
		out := callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/recipient", "type": tc.typ, "fields": tc.fields})
		var typ, schema, body string
		var needsOwner bool
		require.NoError(t, db.QueryRow(`SELECT type, schema, body, needs_owner FROM board_messages WHERE id = ?`, out["id"]).
			Scan(&typ, &schema, &body, &needsOwner))
		require.Equal(t, tc.typ, typ)
		require.Equal(t, tc.typ+"/1", schema)
		require.Equal(t, tc.body, body, "the canonical form is stored")
		require.Equal(t, tc.typ == "status", needsOwner, "only the status asked for the owner")
	}
	require.Equal(t, before, bdCount(t, db, `SELECT COUNT(*) FROM tasks`), "a typed message changes no task")
	got := bdMessages(t, callJSON(t, ctx, to, "board_read", map[string]any{"limit": 20}))
	require.Len(t, got, 6)
	require.Equal(t, "control", got[0]["type"])
	require.Equal(t, "control/1", got[0]["schema"])
	require.NotContains(t, got[0], "text")
	require.Equal(t, "status/1", got[5]["schema"])

	// A status may name a message the sender sent or received.
	posted := callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/recipient", "text": "see this"})
	callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/recipient", "type": "status",
		"fields": map[string]any{"state": "done", "reason": "none", "ids": []any{posted["id"]}}})

	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"text on a typed message", map[string]any{"type": "control", "text": "pause please",
			"fields": map[string]any{"verb": "pause", "reason": "budget"}},
			"board_post: a control message carries no text, only its fields: put words in a note and point at it in refs"},
		{"fields on a text message", map[string]any{"text": "hi", "fields": map[string]any{"verb": "pause"}},
			"board_post: fields are a typed message's: pass type=control or type=status with them, or send text alone"},
		{"a typed message without fields", map[string]any{"type": "status"},
			`board_post: type=status takes fields: {"state":"blocked","reason":"needs_decision","needs_owner":true} ` +
				`(status/1: state, reason, task, ids, needs_owner)`},
		{"an unknown field", map[string]any{"type": "control", "fields": map[string]any{"verb": "pause", "reason": "budget",
			"note": "because"}}, `board_post: control/1 pause takes task (a task id), until (a time) and reason (one of ` +
			`owner_request, budget, warrant_expiring, conflict, maintenance, other); "note" is not one of its fields`},
		{"an unknown version", map[string]any{"type": "status", "fields": map[string]any{"schema": "status/2", "state": "done",
			"reason": "none"}}, `board_post: schema "status/2" is not one this server takes: a status message is status/1`},
		{"no such task", map[string]any{"type": "control", "fields": map[string]any{"verb": "resume",
			"task": "01M99AG6PM65CCDRG746CKTJGZ"}},
			"board_post: control/1 resume's task (01M99AG6PM65CCDRG746CKTJGZ) names no task this session can see"},
		{"a sealed project's task", map[string]any{"type": "control", "fields": map[string]any{"verb": "resume",
			"task": sealedTask}}, "board_post: control/1 resume's task (" + sealedTask + ") names no task this session can see"},
		// warrant_expiring's warrant must be one the sender may see: with
		// peer_auth off no warrant exists (TestBoardPost_WarrantExpiringNamesAVisibleWarrant
		// has the visible case).
		{"no such warrant", map[string]any{"type": "control", "fields": map[string]any{"verb": "warrant_expiring",
			"warrant": "01M99AF2BB4H0TMFZ68F842DXV", "expires_at": "2026-12-09T00:00:00Z"}},
			"board_post: control/1 warrant_expiring's warrant (01M99AF2BB4H0TMFZ68F842DXV) names no warrant this session can see"},
		{"an id it cannot see", map[string]any{"type": "status", "fields": map[string]any{"state": "done", "reason": "none",
			"ids": []any{note, sealedTask}}},
			"board_post: status/1's ids[1] (" + sealedTask + ") names no task, note, memory or message this session can see"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.args["to"] = "cc/recipient"
			require.Equal(t, tc.want, bdRefused(t, from, "board_post", tc.args))
		})
	}
	require.Contains(t, bdRefused(t, from, "board_post", map[string]any{"to": "cc/recipient", "type": "memo", "text": "x"}),
		"memo")
}

// A refused post is recorded with its reason -- board.fence or board.type --
// as an access.refused event while write screening is on: the tool, the
// recipient's project as the target, the sender session and its project,
// never the message. Off, nothing is recorded.
func TestBoardPost_RefusalsAreRecordedWithTheirReason(t *testing.T) {
	ctx := context.Background()
	f := beFixture(t, func(c *mcpserver.Config) {
		on := &atomic.Bool{}
		on.Store(true)
		c.Screening = screening.New(screening.Config{DB: c.DB, Files: c.Files, Events: c.Events, Gardener: c.Gardener,
			Enabled: func(context.Context) bool { return on.Load() }})
		c.Features.Screening = true
	})
	bdRefused(t, f.as("cc/app"), "board_post", map[string]any{"to": "cc/vault", "text": "the secret plan"})
	bdRefused(t, f.as("cc/vault"), "board_post", beArgs("cc/desk", "control"))
	callJSON(t, ctx, f.as("cc/app"), "board_channel", map[string]any{"action": "open", "name": "mission-42"})
	callJSON(t, ctx, f.as("cc/vault"), "board_channel", map[string]any{"action": "join", "name": "mission-42"})
	bdRefused(t, f.as("cc/vault"), "board_post", map[string]any{"to": "channel:mission-42", "text": "out of the vault"})
	callJSON(t, ctx, f.as("cc/open"), "board_channel", map[string]any{"action": "open", "name": "lobby"})
	bdRefused(t, f.as("cc/conf"), "board_channel", map[string]any{"action": "join", "name": "lobby"})

	ev := eventsOf(t, f.db, core.EventAccessRefused)
	require.Len(t, ev, 4)
	for i, want := range []struct{ reason, target, project, session string }{
		{"board.type", beVault, beApp, "cc/app"},
		{"board.fence", beDesk, beVault, "cc/vault"},
		{"board.type", beApp, beVault, "cc/vault"},
		{"board.fence", beOpen, beConf, "cc/conf"},
	} {
		require.Equal(t, want.reason, ev[i]["reason"], "event %d", i)
		require.Equal(t, want.target, ev[i]["target"], "event %d", i)
		require.Equal(t, want.project, ev[i]["_project"], "event %d", i)
		require.Equal(t, f.ids[want.session], ev[i]["_session"], "event %d", i)
		require.Equal(t, "mcp", ev[i]["surface"])
		require.NotContains(t, ev[i]["_raw"], "secret plan", "never the message")
		require.NotContains(t, ev[i]["_raw"], "out of the vault", "never the message")
	}
	require.Equal(t, "board_post", ev[0]["tool"])
	require.Equal(t, "board_channel", ev[3]["tool"])

	off := beFixture(t, nil)
	bdRefused(t, off.as("cc/app"), "board_post", map[string]any{"to": "cc/vault", "text": "x"})
	require.Empty(t, eventsOf(t, off.db, core.EventAccessRefused), "screening off: nothing is recorded")
}
