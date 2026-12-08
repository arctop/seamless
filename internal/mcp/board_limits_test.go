package mcp_test

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/board"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// bdlClock is a settable clock for the board's limit tests: the refusal
// coalescing reads the server's clock.
type bdlClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *bdlClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *bdlClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// bdlServer is a full MCP server with the board on, the given limits, and a
// clock the test moves; the server itself is returned for the hooks' entry
// point.
func bdlServer(t *testing.T, limits config.Board) (*mcpserver.Server, string, *sql.DB, *bdlClock) {
	t.Helper()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	clock := &bdlClock{now: time.Now().UTC()}
	srv := mcpserver.New(mcpserver.Config{
		DB: db, Files: mgr, Events: events.NewRecorder(db), APIKey: testKey, Features: bddAllOn, Board: limits,
		Retrieve: retrieve.New(db, nil, config.Budgets{MaxBriefingTokens: 1500, RecallBudgetTokens: 1000}, nil),
		Now:      clock.Now,
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts.URL, db, clock
}

// bdlNoText requires that no board event's payload holds any of words.
func bdlNoText(t *testing.T, db *sql.DB, words ...string) {
	t.Helper()
	for _, kind := range []core.EventKind{core.EventBoardPosted, core.EventBoardDelivered, core.EventBoardRefused} {
		for _, ev := range eventsOf(t, db, kind) {
			for _, w := range words {
				require.NotContains(t, ev["_raw"], w, "%s carries no message content", kind)
			}
		}
	}
}

// bdlKeys are a payload's keys, the decoration eventsOf adds aside.
func bdlKeys(ev map[string]any) []string {
	var out []string
	for k := range ev {
		if !strings.HasPrefix(k, "_") {
			out = append(out, k)
		}
	}
	return out
}

// The board's ceilings in the config are the store's and the typed schemas':
// no configured limit can pass what a lower layer refuses anyway.
func TestBoardLimits_CeilingsAgree(t *testing.T) {
	require.Equal(t, store.BoardBodyCeiling, config.BoardMaxTextCeiling)
	require.Equal(t, board.MaxBytes, config.BoardMaxTypedCeiling)
	require.Equal(t, store.BoardMaxRefs, config.BoardMaxRefsCeiling)
	require.Equal(t, config.DefaultBoard(), config.Defaults().Board)
}

// Each size limit refuses in its own words and is recorded as board.refused
// with reason size, the type, the recipient's kind left out (nothing was
// resolved yet) and the size; nothing is written.
func TestBoardLimits_SizeRefusals(t *testing.T) {
	ctx := context.Background()
	_, url, db, _ := bdlServer(t, config.Board{MaxTextBytes: 10, MaxTypedBytes: 50, MaxRefs: 1})
	seedAgentAmbient(t, ctx, db, "cc/sender", "demo", "/work/demo", "100.1")
	seedAgentAmbient(t, ctx, db, "cc/recipient", "demo", "/work/demo", "200.2")
	from := dialAgent(t, ctx, url, "100.1")
	task, _ := callJSON(t, ctx, from, "tasks_add", map[string]any{"title": "a"})["id"].(string)
	note, _ := callJSON(t, ctx, from, "notes_create", map[string]any{"title": "n", "body": "b"})["id"].(string)

	require.Equal(t, "board_post: text is 21 bytes, more than the 10 a message holds: put the rest in a note and add "+
		"its id to refs", bdRefused(t, from, "board_post", map[string]any{"to": "cc/recipient", "text": "a secret long message"}))
	got := bdRefused(t, from, "board_post", map[string]any{"to": "cc/recipient", "type": "status",
		"fields": map[string]any{"state": "blocked", "reason": "needs_decision", "task": task}})
	require.Contains(t, got, "the status message is ")
	require.Contains(t, got, "more than the 50 a typed message holds")
	require.Equal(t, "board_post: refs names 2 items, at most 1: point at a note that lists the rest",
		bdRefused(t, from, "board_post", map[string]any{"to": "cc/recipient", "text": "hi", "refs": []any{task, note}}))
	require.Zero(t, bdCount(t, db, `SELECT COUNT(*) FROM board_messages`), "a refused post writes nothing")

	ev := eventsOf(t, db, core.EventBoardRefused)
	require.Len(t, ev, 1, "three size refusals in one window coalesce into one event")
	require.Equal(t, "size", ev[0]["reason"])
	require.Equal(t, "text", ev[0]["msg_type"])
	require.EqualValues(t, 21, ev[0]["size"])
	require.NotContains(t, ev[0], "to", "refused before its recipient was resolved")
	bdlNoText(t, db, "a secret long message")

	// Within the limits the same posts go.
	callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/recipient", "text": "short", "refs": []any{note}})
}

// A session past its rate, and an account past its own, are refused until the
// window moves on; each refusal is board.refused with reason rate.
func TestBoardLimits_RateRefusals(t *testing.T) {
	ctx := context.Background()
	_, url, db, _ := bdlServer(t, config.Board{RatePerSession: 2, RatePerAccount: 3})
	for i, name := range []string{"cc/one", "cc/two", "cc/recipient"} {
		seedAgentAmbient(t, ctx, db, name, "demo", "/work/demo", []string{"100.1", "200.2", "300.3"}[i])
	}
	one, two := dialAgent(t, ctx, url, "100.1"), dialAgent(t, ctx, url, "200.2")
	for range 2 {
		callJSON(t, ctx, one, "board_post", map[string]any{"to": "cc/recipient", "text": "hi"})
	}
	require.Equal(t, "board_post: this session posted 2 messages in the last 10m, the most the board takes: wait, or "+
		"say more in one message", bdRefused(t, one, "board_post", map[string]any{"to": "cc/recipient", "text": "hi"}))
	callJSON(t, ctx, two, "board_post", map[string]any{"to": "cc/recipient", "text": "hi"})
	require.Equal(t, "board_post: this account's sessions posted 3 messages in the last 10m, the most the board takes "+
		"from one account: wait, or say more in one message",
		bdRefused(t, two, "board_post", map[string]any{"to": "cc/recipient", "text": "hi"}))
	require.Equal(t, 3, bdCount(t, db, `SELECT COUNT(*) FROM board_messages`))

	ev := eventsOf(t, db, core.EventBoardRefused)
	require.Len(t, ev, 2, "one per sender session and reason")
	for _, e := range ev {
		require.Equal(t, "rate", e["reason"])
		require.Equal(t, "session", e["to"])
		require.Equal(t, "text", e["msg_type"])
	}
}

// A direct post to a session that already has max_pending messages waiting
// is refused, in words that name the recipient only as the sender sees it,
// and recorded with reason pending.
func TestBoardLimits_PendingRefusesADirectPost(t *testing.T) {
	ctx := context.Background()
	_, url, db, _ := bdlServer(t, config.Board{MaxPending: 1})
	seedAgentAmbient(t, ctx, db, "cc/sender", "demo", "/work/demo", "100.1")
	seedAgentAmbient(t, ctx, db, "cc/recipient", "demo", "/work/demo", "200.2")
	from, to := dialAgent(t, ctx, url, "100.1"), dialAgent(t, ctx, url, "200.2")
	callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/recipient", "text": "first"})
	require.Equal(t, "board_post: cc/recipient already has 1 messages waiting, the most the board holds for one "+
		"session: wait for it to read them, or reach it another way",
		bdRefused(t, from, "board_post", map[string]any{"to": "cc/recipient", "text": "second"}))
	ev := eventsOf(t, db, core.EventBoardRefused)
	require.Len(t, ev, 1)
	require.Equal(t, "pending", ev[0]["reason"])
	require.EqualValues(t, 6, ev[0]["size"])

	callJSON(t, ctx, to, "board_read", map[string]any{})
	callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/recipient", "text": "second"})
}

// A channel post lands for the members with room; a member whose queue is
// full gets a drop record instead, the sender's answer counts it, and the
// member's next delivery says once how many posts of which channel it missed.
func TestBoardLimits_FullChannelMemberGetsADropRecordAndANotice(t *testing.T) {
	ctx := context.Background()
	_, url, db, _ := bdlServer(t, config.Board{MaxPending: 1})
	seedAgentAmbient(t, ctx, db, "cc/sender", "demo", "/work/demo", "100.1")
	full := seedAgentAmbient(t, ctx, db, "cc/full", "demo", "/work/demo", "200.2")
	seedAgentAmbient(t, ctx, db, "cc/room", "demo", "/work/demo", "300.3")
	from, fullCli, room := dialAgent(t, ctx, url, "100.1"), dialAgent(t, ctx, url, "200.2"), dialAgent(t, ctx, url, "300.3")
	callJSON(t, ctx, from, "board_channel", map[string]any{"action": "open", "name": "mission-42"})
	callJSON(t, ctx, fullCli, "board_channel", map[string]any{"action": "join", "name": "mission-42"})
	callJSON(t, ctx, room, "board_channel", map[string]any{"action": "join", "name": "mission-42"})
	callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/full", "text": "fills the queue"})

	out := callJSON(t, ctx, from, "board_post", map[string]any{"to": "channel:mission-42", "text": "to everyone"})
	require.EqualValues(t, 1, out["recipients"], "the member with room")
	require.EqualValues(t, 1, out["dropped"])
	require.Contains(t, out["dropped_note"], "1 member already had 1 messages waiting")
	require.Equal(t, 1, bdCount(t, db, `SELECT COUNT(*) FROM board_drops WHERE session_id = ? AND message_id = ?`, full, out["id"]))
	posted := eventsOf(t, db, core.EventBoardPosted)
	require.EqualValues(t, 1, posted[len(posted)-1]["dropped"])
	require.EqualValues(t, 1, posted[len(posted)-1]["recipients"])

	res := bddCall(t, ctx, fullCli, "project_list", nil)
	blocks, extras := bddBlocks(res), bddExtras(res)
	require.Len(t, blocks, 1, "only the message that fit")
	require.Contains(t, blocks[0], "fills the queue")
	require.Contains(t, extras, "Seamless: 1 post in channel mission-42 were not delivered to session cc/full because "+
		"1 messages were already waiting for it: board_read channel=mission-42 shows them.")
	require.Empty(t, bddExtras(bddCall(t, ctx, fullCli, "project_list", nil)), "said once")
	history := bdMessages(t, callJSON(t, ctx, fullCli, "board_read", map[string]any{"channel": "mission-42"}))
	require.Equal(t, []string{"to everyone"}, bdTexts(history), "the post stays in the channel's record")
	require.Len(t, bddBlocks(bddCall(t, ctx, room, "project_list", nil)), 1)

	// board_read says it too, for a drop the notice path has not told yet.
	callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/room", "text": "fills the room"})
	callJSON(t, ctx, from, "board_post", map[string]any{"to": "channel:mission-42", "text": "again"})
	read := callJSON(t, ctx, room, "board_read", map[string]any{})
	require.Equal(t, []any{"Seamless: 1 post in channel mission-42 were not delivered to session cc/room because 1 " +
		"messages were already waiting for it: board_read channel=mission-42 shows them."}, read["not_delivered"])
}

// A join past max_channel_members is refused and recorded with reason
// members; a member is never refused for joining again.
func TestBoardLimits_ChannelMemberCap(t *testing.T) {
	ctx := context.Background()
	_, url, db, _ := bdlServer(t, config.Board{MaxChannelMembers: 2})
	for i, name := range []string{"cc/a", "cc/b", "cc/c"} {
		seedAgentAmbient(t, ctx, db, name, "demo", "/work/demo", []string{"100.1", "200.2", "300.3"}[i])
	}
	a, b, c := dialAgent(t, ctx, url, "100.1"), dialAgent(t, ctx, url, "200.2"), dialAgent(t, ctx, url, "300.3")
	callJSON(t, ctx, a, "board_channel", map[string]any{"action": "open", "name": "pair"})
	callJSON(t, ctx, b, "board_channel", map[string]any{"action": "join", "name": "pair"})
	require.Equal(t, "board_channel: channel pair already has 2 members, the most a channel holds: ask a member to "+
		"leave, or open another channel", bdRefused(t, c, "board_channel", map[string]any{"action": "join", "name": "pair"}))
	require.Equal(t, "already a member", callJSON(t, ctx, b, "board_channel", map[string]any{"action": "join", "name": "pair"})["status"])
	ev := eventsOf(t, db, core.EventBoardRefused)
	require.Len(t, ev, 1)
	require.Equal(t, "members", ev[0]["reason"])
	require.Equal(t, "channel", ev[0]["to"])
	callJSON(t, ctx, b, "board_channel", map[string]any{"action": "leave", "name": "pair"})
	require.Equal(t, "joined", callJSON(t, ctx, c, "board_channel", map[string]any{"action": "join", "name": "pair"})["status"])
}

// board.posted and board.delivered carry their fixed fields and nothing else:
// a delivery by a tool result, by a hook and by board_read each say so, filed
// under the recipient; no event carries the text or a typed value.
func TestBoardEvents_PostedAndDeliveredFixedFields(t *testing.T) {
	ctx := context.Background()
	srv, url, db, _ := bdlServer(t, config.Board{})
	sender := seedAgentAmbient(t, ctx, db, "cc/sender", "demo", "/work/demo", "100.1")
	recipient := seedAgentAmbient(t, ctx, db, "cc/recipient", "demo", "/work/demo", "200.2")
	from, to := dialAgent(t, ctx, url, "100.1"), dialAgent(t, ctx, url, "200.2")
	task, _ := callJSON(t, ctx, from, "tasks_add", map[string]any{"title": "a"})["id"].(string)

	viaTool := callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/recipient", "text": "a secret by tool"})
	ask := callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/recipient", "type": "status",
		"fields": map[string]any{"state": "blocked", "reason": "needs_decision", "task": task, "needs_owner": true}})
	posted := eventsOf(t, db, core.EventBoardPosted)
	require.Len(t, posted, 2)
	require.ElementsMatch(t, []string{"message", "msg_type", "to", "recipients", "dropped", "size"}, bdlKeys(posted[0]))
	require.Equal(t, viaTool["id"], posted[0]["message"])
	require.Equal(t, viaTool["id"], posted[0]["_item"])
	require.Equal(t, sender, posted[0]["_session"], "the sender acted")
	require.Equal(t, "demo", posted[0]["_project"])
	require.Equal(t, "text", posted[0]["msg_type"])
	require.Equal(t, "session", posted[0]["to"])
	require.EqualValues(t, 1, posted[0]["recipients"])
	require.EqualValues(t, 0, posted[0]["dropped"])
	require.EqualValues(t, len("a secret by tool"), posted[0]["size"])
	require.ElementsMatch(t, []string{"message", "msg_type", "schema", "to", "recipients", "dropped", "size", "needs_owner"},
		bdlKeys(posted[1]))
	require.Equal(t, "status/1", posted[1]["schema"])
	require.Equal(t, true, posted[1]["needs_owner"])

	bddCall(t, ctx, to, "project_list", nil) // both, through the tool result
	viaHook := callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/recipient", "text": "a secret by hook"})
	_, blocks := srv.BoardHookDelivery(ctx, []string{recipient}, true)
	require.Contains(t, blocks, "a secret by hook")
	viaRead := callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/recipient", "text": "a secret by read"})
	require.Len(t, bdMessages(t, callJSON(t, ctx, to, "board_read", map[string]any{})), 1)

	delivered := eventsOf(t, db, core.EventBoardDelivered)
	require.Len(t, delivered, 4)
	via := map[any]any{}
	for _, ev := range delivered {
		require.ElementsMatch(t, []string{"message", "msg_type", "to", "to_session", "from_session", "via"}, bdlKeys(ev))
		require.Equal(t, recipient, ev["_session"], "the recipient acted")
		require.Equal(t, recipient, ev["to_session"])
		require.Equal(t, sender, ev["from_session"])
		require.Equal(t, "demo", ev["_project"])
		via[ev["message"]] = ev["via"]
	}
	require.Equal(t, map[any]any{viaTool["id"]: "tool", ask["id"]: "tool", viaHook["id"]: "hook", viaRead["id"]: "read"}, via)
	bdlNoText(t, db, "a secret", "needs_decision", "blocked", task)
}

// A fence or type refusal is recorded as board.refused whether or not write
// screening is on (access.refused only with it): the reason, the recipient's
// kind, the type and the size, filed under the sender in its project.
func TestBoardEvents_FenceAndTypeRefusalsAreRecorded(t *testing.T) {
	f := beFixture(t, nil)
	bdRefused(t, f.as("cc/app"), "board_post", map[string]any{"to": "cc/vault", "text": "the secret plan"})
	bdRefused(t, f.as("cc/vault"), "board_post", beArgs("cc/desk", "control"))
	ev := eventsOf(t, f.db, core.EventBoardRefused)
	require.Len(t, ev, 2)
	require.Equal(t, "type", ev[0]["reason"])
	require.Equal(t, "session", ev[0]["to"])
	require.Equal(t, "text", ev[0]["msg_type"])
	require.EqualValues(t, len("the secret plan"), ev[0]["size"])
	require.Equal(t, f.ids["cc/app"], ev[0]["_session"])
	require.Equal(t, beApp, ev[0]["_project"])
	require.ElementsMatch(t, []string{"reason", "to", "msg_type", "size"}, bdlKeys(ev[0]))
	require.Equal(t, "fence", ev[1]["reason"])
	require.Equal(t, "control", ev[1]["msg_type"])
	require.Equal(t, f.ids["cc/vault"], ev[1]["_session"])
	bdlNoText(t, f.db, "the secret plan", beVault, beDesk)
	require.Empty(t, eventsOf(t, f.db, core.EventAccessRefused), "screening off: no access.refused")
}

// A message whose edge no longer lets it through when it is delivered is taken
// unshown and recorded as board.refused with reason edge_changed, the message
// and the recipient, filed under the sender; no board.delivered.
func TestBoardEvents_EdgeChangedAtDelivery(t *testing.T) {
	ctx := context.Background()
	_, url, db, _ := bdlServer(t, config.Board{})
	sender := seedAgentAmbient(t, ctx, db, "cc/sender", "demo", "/work/demo", "100.1")
	recipient := seedAgentAmbient(t, ctx, db, "cc/recipient", "demo", "/work/demo", "200.2")
	from, to := dialAgent(t, ctx, url, "100.1"), dialAgent(t, ctx, url, "200.2")
	_, err := store.EnsureProject(ctx, db, "example-other", "example-other")
	require.NoError(t, err)
	require.NoError(t, store.SetProjectIsolation(ctx, db, "example-other", core.IsolationConfidential))
	out := callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/recipient", "text": "for demo only"})
	_, err = db.ExecContext(ctx, `UPDATE sessions SET project_slug = 'example-other' WHERE id = ?`, recipient)
	require.NoError(t, err)
	require.Empty(t, bddBlocks(bddCall(t, ctx, to, "project_list", nil)))

	ev := eventsOf(t, db, core.EventBoardRefused)
	require.Len(t, ev, 1)
	require.Equal(t, "edge_changed", ev[0]["reason"])
	require.Equal(t, out["id"], ev[0]["message"])
	require.Equal(t, out["id"], ev[0]["_item"])
	require.Equal(t, recipient, ev[0]["to_session"])
	require.Equal(t, sender, ev[0]["_session"], "the sender's message was refused")
	require.Equal(t, "demo", ev[0]["_project"])
	require.Empty(t, eventsOf(t, db, core.EventBoardDelivered))
	bdlNoText(t, db, "for demo only")
}

// Refusals coalesce per sender session and reason: one event per 10 seconds,
// the next one carrying how many were suppressed; another reason or another
// sender has its own window.
func TestBoardEvents_RefusalsCoalescePerSenderAndReason(t *testing.T) {
	ctx := context.Background()
	_, url, db, clock := bdlServer(t, config.Board{MaxTextBytes: 4})
	seedAgentAmbient(t, ctx, db, "cc/sender", "demo", "/work/demo", "100.1")
	seedAgentAmbient(t, ctx, db, "cc/other", "demo", "/work/demo", "200.2")
	from, other := dialAgent(t, ctx, url, "100.1"), dialAgent(t, ctx, url, "200.2")
	for range 4 {
		bdRefused(t, from, "board_post", map[string]any{"to": "cc/other", "text": "too long"})
	}
	bdRefused(t, other, "board_post", map[string]any{"to": "cc/sender", "text": "too long"})
	require.Len(t, eventsOf(t, db, core.EventBoardRefused), 2, "one per sender in the window")
	clock.advance(11 * time.Second)
	bdRefused(t, from, "board_post", map[string]any{"to": "cc/other", "text": "too long"})
	ev := eventsOf(t, db, core.EventBoardRefused)
	require.Len(t, ev, 3)
	require.EqualValues(t, 3, ev[2]["suppressed"])
}

// With the feature off nothing of this runs: a call records no board event
// and delivers no drop notice, and a waiting drop is still told once the
// board is on again.
func TestBoardLimits_FeatureOffChangesNothing(t *testing.T) {
	ctx := context.Background()
	_, url, db, _ := bdlServer(t, config.Board{MaxPending: 1})
	seedAgentAmbient(t, ctx, db, "cc/sender", "demo", "/work/demo", "100.1")
	seedAgentAmbient(t, ctx, db, "cc/full", "demo", "/work/demo", "200.2")
	from, full := dialAgent(t, ctx, url, "100.1"), dialAgent(t, ctx, url, "200.2")
	callJSON(t, ctx, from, "board_channel", map[string]any{"action": "open", "name": "ops"})
	callJSON(t, ctx, full, "board_channel", map[string]any{"action": "join", "name": "ops"})
	callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/full", "text": "fills it"})
	callJSON(t, ctx, from, "board_post", map[string]any{"to": "channel:ops", "text": "dropped"})
	before := bdCount(t, db, `SELECT COUNT(*) FROM events WHERE kind LIKE 'board.%'`)

	off := bddAllOn
	off.MessageBoard = false
	require.NoError(t, store.SetFeaturesConfig(ctx, db, off))
	require.Empty(t, bddExtras(bddCall(t, ctx, full, "project_list", nil)))
	requireGated(t, ctx, from, bdTools)
	require.Equal(t, before, bdCount(t, db, `SELECT COUNT(*) FROM events WHERE kind LIKE 'board.%'`))
	require.Equal(t, 1, bdCount(t, db, `SELECT COUNT(*) FROM board_drops WHERE told_at IS NULL`))

	require.NoError(t, store.SetFeaturesConfig(ctx, db, bddAllOn))
	extras := bddExtras(bddCall(t, ctx, full, "project_list", nil))
	require.Len(t, extras, 2, "the waiting message and the drop's line")
}
