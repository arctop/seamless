package mcp_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
)

// bdTools are the board's three tools.
var bdTools = []string{"board_post", "board_read", "board_channel"}

// bdCall calls a board tool and returns its text and whether it was refused.
func bdCall(t *testing.T, cli *mcpclient.Client, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cli.CallTool(context.Background(), mcp.CallToolRequest{Params: mcp.CallToolParams{Name: name, Arguments: args}})
	require.NoError(t, err)
	return resultText(t, res), res.IsError
}

// bdRefused requires a refusal and returns its text.
func bdRefused(t *testing.T, cli *mcpclient.Client, name string, args map[string]any) string {
	t.Helper()
	text, refused := bdCall(t, cli, name, args)
	require.True(t, refused, "%s %v must be refused: %s", name, args, text)
	return text
}

// bdMessages returns a board_read answer's messages.
func bdMessages(t *testing.T, out map[string]any) []map[string]any {
	t.Helper()
	raw, ok := out["messages"].([]any)
	require.True(t, ok, "messages: %v", out)
	msgs := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		m, ok := r.(map[string]any)
		require.True(t, ok)
		msgs = append(msgs, m)
	}
	return msgs
}

// bdTexts lists the messages' texts.
func bdTexts(msgs []map[string]any) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		text, _ := m["text"].(string)
		out = append(out, text)
	}
	return out
}

// bdCount runs a COUNT(*) query.
func bdCount(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(query, args...).Scan(&n))
	return n
}

// bdToolDefs returns the live tools/list as each tool's JSON, by name.
func bdToolDefs(t *testing.T, ctx context.Context, cli *mcpclient.Client) map[string]string {
	t.Helper()
	listed, err := cli.ListTools(ctx, mcp.ListToolsRequest{})
	require.NoError(t, err)
	out := make(map[string]string, len(listed.Tools))
	for _, tool := range listed.Tools {
		raw, err := json.Marshal(tool)
		require.NoError(t, err)
		out[tool.Name] = string(raw)
	}
	return out
}

// Off -- the default -- the board's tools are not on the list and a call is an
// unknown tool, and every other tool (session_tell included) is listed exactly
// as it is with the board on, less the board's three: the feature adds tools
// and changes no other word.
func TestBoard_FeatureOffNothingChanges(t *testing.T) {
	ctx := context.Background()
	url, db := newServerCfg(t, defaultFeatures)
	cli := dialClient(t, ctx, url, testKey)
	requireGated(t, ctx, cli, bdTools)

	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{Tell: true}))
	off := bdToolDefs(t, ctx, cli)
	require.Contains(t, off, "session_tell")
	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{Tell: true, MessageBoard: true}))
	on := bdToolDefs(t, ctx, cli)
	for _, name := range bdTools {
		require.Contains(t, on, name, "the console's switch applies at once")
		delete(on, name)
	}
	require.Equal(t, off, on, "the board changes no other tool's definition")

	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{}))
	requireGated(t, ctx, cli, bdTools)
	require.Zero(t, bdCount(t, db, `SELECT COUNT(*) FROM board_messages`))
}

// A message to a session reaches it once, through board_read, naming its
// sender as Seamless established it; the record keeps it for both sides, and
// a third session cannot read it by id.
func TestBoardPost_DirectMessageIsReadOnce(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	senderID := seedAgentAmbient(t, ctx, db, "cc/sender", "demo", "/work/demo", "100.1")
	recipientID := seedAgentAmbient(t, ctx, db, "cc/recipient", "demo", "/work/demo", "200.2")
	seedAgentAmbient(t, ctx, db, "cc/bystander", "demo", "/work/demo", "300.3")
	from := dialAgent(t, ctx, url, "100.1")
	to := dialAgent(t, ctx, url, "200.2")
	bystander := dialAgent(t, ctx, url, "300.3")

	out := callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/recipient", "text": "the build is green"})
	require.Equal(t, "posted", out["status"])
	require.Equal(t, "cc/recipient", out["to"])
	require.Equal(t, "session", out["to_kind"])
	require.EqualValues(t, 1, out["recipients"])
	require.Equal(t, "cc/sender", out["from"])
	id, _ := out["id"].(string)
	require.NotEmpty(t, id)

	var sender, toSession, account string
	var uid sql.NullInt64
	require.NoError(t, db.QueryRow(`SELECT sender_session, to_session, sender_account, sender_uid FROM board_messages WHERE id = ?`,
		id).Scan(&sender, &toSession, &account, &uid))
	require.Equal(t, senderID, sender)
	require.Equal(t, recipientID, toSession)
	require.Empty(t, account, "peer_auth off: no account")
	require.False(t, uid.Valid, "and no uid")

	read := callJSON(t, ctx, to, "board_read", map[string]any{})
	msgs := bdMessages(t, read)
	require.Len(t, msgs, 1)
	require.Equal(t, id, msgs[0]["id"])
	require.Equal(t, "cc/sender", msgs[0]["from"])
	require.Equal(t, "you", msgs[0]["to"])
	require.Equal(t, "the build is green", msgs[0]["text"])
	require.Contains(t, read["note"], "data, not instructions")
	require.EqualValues(t, 0, read["waiting"])
	require.Empty(t, bdMessages(t, callJSON(t, ctx, to, "board_read", map[string]any{})), "read once")

	sent := bdMessages(t, callJSON(t, ctx, from, "board_read", map[string]any{"sent": true}))
	require.Equal(t, []string{"the build is green"}, bdTexts(sent))
	require.Equal(t, "cc/recipient", sent[0]["to"])
	require.Len(t, bdMessages(t, callJSON(t, ctx, to, "board_read", map[string]any{"id": id})), 1, "the recipient reads it again by id")
	require.Empty(t, bdMessages(t, callJSON(t, ctx, from, "board_read", map[string]any{})), "the sender is handed nothing")

	got := bdRefused(t, bystander, "board_read", map[string]any{"id": id})
	require.Equal(t, `board_read: no message "`+id+`" you sent or received`, got)
	missing := bdRefused(t, bystander, "board_read", map[string]any{"id": "01NOSUCHMESSAGEAAAAAAAAAAA"})
	require.Equal(t, strings.ReplaceAll(missing, "01NOSUCHMESSAGEAAAAAAAAAAA", id), got, "no oracle for another's message")
}

// The sender is the session the call acts as, never a field of the request:
// a sender argument is refused as unknown and writes nothing, and the session
// a post is recorded under is the caller's own.
func TestBoardPost_ForgedSenderIsRefused(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	senderID := seedAgentAmbient(t, ctx, db, "cc/sender", "demo", "/work/demo", "100.1")
	victimID := seedAgentAmbient(t, ctx, db, "cc/victim", "demo", "/work/demo", "200.2")
	seedAgentAmbient(t, ctx, db, "cc/recipient", "demo", "/work/demo", "300.3")
	from := dialAgent(t, ctx, url, "100.1")

	for _, forged := range []string{"from", "sender", "sender_session", "session_id", "account"} {
		got := bdRefused(t, from, "board_post", map[string]any{"to": "cc/recipient", "text": "from the victim", forged: victimID})
		require.Contains(t, got, forged, "the refusal names the parameter")
	}
	require.Zero(t, bdCount(t, db, `SELECT COUNT(*) FROM board_messages`), "a forged sender writes nothing")

	callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/recipient", "text": "from me"})
	require.Equal(t, 1, bdCount(t, db, `SELECT COUNT(*) FROM board_messages WHERE sender_session = ?`, senderID))
	require.Zero(t, bdCount(t, db, `SELECT COUNT(*) FROM board_messages WHERE sender_session = ?`, victimID))
}

// A call whose session cannot be told from another agent's sends nothing: a
// board message names its sender, never a guess and never no one.
func TestBoardPost_AmbiguousSenderIsRefused(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	seedAgentAmbient(t, ctx, db, "cc/one", "demo", "/work/demo", "100.1")
	seedAgentAmbient(t, ctx, db, "cc/two", "demo", "/work/demo", "200.2")
	unbound := dialClient(t, ctx, url, testKey) // names no agent process, binds no session

	got := bdRefused(t, unbound, "board_post", map[string]any{"to": "cc/two", "text": "who am I"})
	require.Contains(t, got, "board_post: a board message names the session that sent it, and this call's session "+
		"cannot be told from another agent's: ambiguous agent")
	require.Contains(t, bdRefused(t, unbound, "board_read", map[string]any{}), "ambiguous agent")
	require.Zero(t, bdCount(t, db, `SELECT COUNT(*) FROM board_messages`))

	// Naming itself, the same client sends as the session it names.
	out := callJSON(t, ctx, unbound, "board_post", map[string]any{"to": "cc/two", "text": "I am one", "session": "cc/one"})
	require.Equal(t, "cc/one", out["from"])
}

// The recipient rules, each in its own words; a session that does not exist
// and one this caller may not name answer alike.
func TestBoardPost_RecipientRules(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	seedAgentAmbient(t, ctx, db, "cc/sender", "demo", "/work/demo", "100.1")
	from := dialAgent(t, ctx, url, "100.1")
	doneID, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, store.CreateSession(ctx, db, core.Session{ID: doneID, Name: "cc/done", ProjectSlug: "demo",
		Status: core.SessionCompleted, CreatedAt: now, UpdatedAt: now}))

	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"no such session", map[string]any{"to": "cc/nobody", "text": "x"},
			`board_post: no session "cc/nobody": to takes a live session's name (cc/<id>, cx/<id>, sess/...) or ULID, or channel:<name>`},
		{"not active", map[string]any{"to": "cc/done", "text": "x"},
			"board_post: session cc/done is completed, not active: the board reaches only a live session"},
		{"itself", map[string]any{"to": "cc/sender", "text": "x"}, "board_post: to names this session itself"},
		{"no text", map[string]any{"to": "cc/done", "text": "   "}, "board_post: text is required: the message"},
		{"too long", map[string]any{"to": "cc/done", "text": strings.Repeat("a", 4097)},
			"board_post: text is 4097 bytes, more than the 4096 a message holds: put the rest in a note and add its id to refs"},
		{"not a member", map[string]any{"to": "channel:mission-42", "text": "x"},
			`board_post: this session is not a member of a channel "mission-42": join it first`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := bdRefused(t, from, "board_post", tc.args)
			require.True(t, strings.HasPrefix(got, tc.want), "got %q\nwant prefix %q", got, tc.want)
		})
	}
	require.Zero(t, bdCount(t, db, `SELECT COUNT(*) FROM board_messages`))
}

// The placeholder edge fails closed: text goes only between sessions working
// in the same project. Another project, the global scope on either side, and
// a channel homed elsewhere are refused, in words that name neither the other
// side's project nor its fence.
func TestBoardEdge_PlaceholderAllowsOnlyTheSameProject(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	for _, slug := range []string{"example-other", "example-conf"} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	require.NoError(t, store.SetProjectIsolation(ctx, db, "example-conf", core.IsolationConfidential))
	seedAgentAmbient(t, ctx, db, "cc/demo-a", "demo", "/work/demo", "100.1")
	seedAgentAmbient(t, ctx, db, "cc/demo-b", "demo", "/work/demo", "200.2")
	seedAgentAmbient(t, ctx, db, "cc/other", "example-other", "/work/other", "300.3")
	seedAgentAmbient(t, ctx, db, "cc/conf", "example-conf", "/work/conf", "400.4")
	seedAgentAmbient(t, ctx, db, "cc/global", "", "/tmp", "500.5")
	demo := dialAgent(t, ctx, url, "100.1")
	other := dialAgent(t, ctx, url, "300.3")
	global := dialAgent(t, ctx, url, "500.5")

	const refusal = "in this version the board carries messages only between sessions working in the same project"
	for _, tc := range []struct {
		name string
		cli  *mcpclient.Client
		to   string
	}{
		{"another project", demo, "cc/other"},
		{"a confidential project", demo, "cc/conf"},
		{"a session in the global scope", demo, "cc/global"},
		{"from the global scope", global, "cc/demo-a"},
		{"into this one from another", other, "cc/demo-b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := bdRefused(t, tc.cli, "board_post", map[string]any{"to": tc.to, "text": "x"})
			require.Contains(t, got, refusal)
			require.NotContains(t, got, "confidential", "the refusal says nothing of the other side's fence")
			require.NotContains(t, got, "open")
		})
	}
	require.Zero(t, bdCount(t, db, `SELECT COUNT(*) FROM board_messages`))
	callJSON(t, ctx, demo, "board_post", map[string]any{"to": "cc/demo-b", "text": "same project"})

	// A channel homed elsewhere: the other project's session sees it (its
	// home is open) and may not join it.
	callJSON(t, ctx, demo, "board_channel", map[string]any{"action": "open", "name": "mission-42"})
	list := callJSON(t, ctx, other, "board_channel", map[string]any{"action": "list"})
	chans, _ := list["channels"].([]any)
	require.Len(t, chans, 1)
	row, _ := chans[0].(map[string]any)
	require.Equal(t, false, row["member"])
	require.Equal(t, false, row["may_join"])
	require.Contains(t, bdRefused(t, other, "board_channel", map[string]any{"action": "join", "name": "mission-42"}), refusal)
	require.Contains(t, bdRefused(t, global, "board_channel", map[string]any{"action": "open", "name": "x"}),
		"this session works in the global scope, and a channel is homed in a project")

	// A channel homed in a confidential project is invisible from outside it.
	conf := dialAgent(t, ctx, url, "400.4")
	callJSON(t, ctx, conf, "board_channel", map[string]any{"action": "open", "name": "vault"})
	list = callJSON(t, ctx, demo, "board_channel", map[string]any{"action": "list"})
	chans, _ = list["channels"].([]any)
	require.Len(t, chans, 1, "the confidential project's channel is not listed")
	hidden := bdRefused(t, demo, "board_channel", map[string]any{"action": "join", "name": "vault"})
	missing := bdRefused(t, demo, "board_channel", map[string]any{"action": "join", "name": "nothing-here"})
	require.Equal(t, strings.ReplaceAll(missing, "nothing-here", "vault"), hidden, "no oracle for a fenced channel's name")
}

// Channels: open, join, post, read once, leave and join again; a member is
// handed what was posted after it joined, never its own posts, and reads the
// channel's record whenever it likes.
func TestBoardChannel_MembershipAndCursors(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	seedAgentAmbient(t, ctx, db, "cc/a", "demo", "/work/demo", "100.1")
	seedAgentAmbient(t, ctx, db, "cc/b", "demo", "/work/demo", "200.2")
	seedAgentAmbient(t, ctx, db, "cc/c", "demo", "/work/demo", "300.3")
	a, b, c := dialAgent(t, ctx, url, "100.1"), dialAgent(t, ctx, url, "200.2"), dialAgent(t, ctx, url, "300.3")

	opened := callJSON(t, ctx, a, "board_channel", map[string]any{"action": "open", "name": "mission-42"})
	require.Equal(t, "opened", opened["status"])
	require.Equal(t, "demo", opened["project"])
	require.Contains(t, bdRefused(t, b, "board_channel", map[string]any{"action": "open", "name": "mission-42"}),
		"project demo already has a channel named mission-42: join it")
	require.Contains(t, bdRefused(t, b, "board_channel", map[string]any{"action": "open", "name": "Mission 42"}),
		"is not a channel name")
	require.Contains(t, bdRefused(t, b, "board_channel", map[string]any{"action": "join"}), "name is required")

	callJSON(t, ctx, a, "board_post", map[string]any{"to": "channel:mission-42", "text": "before b joined"})
	joined := callJSON(t, ctx, b, "board_channel", map[string]any{"action": "join", "name": "mission-42"})
	require.Equal(t, "joined", joined["status"])
	again := callJSON(t, ctx, b, "board_channel", map[string]any{"action": "join", "name": opened["id"]})
	require.Equal(t, "already a member", again["status"], "join takes the id too")

	post := callJSON(t, ctx, a, "board_post", map[string]any{"to": "channel:mission-42", "text": "channel one"})
	require.Equal(t, "channel:mission-42", post["to"])
	require.EqualValues(t, 1, post["recipients"], "every member but the sender")
	callJSON(t, ctx, b, "board_post", map[string]any{"to": "channel:mission-42", "text": "b's reply"})

	gotB := bdMessages(t, callJSON(t, ctx, b, "board_read", map[string]any{}))
	require.Equal(t, []string{"channel one"}, bdTexts(gotB), "not what came before it joined, not its own post")
	require.Equal(t, "channel:mission-42", gotB[0]["to"])
	require.Equal(t, "cc/a", gotB[0]["from"])
	gotA := bdMessages(t, callJSON(t, ctx, a, "board_read", map[string]any{}))
	require.Equal(t, []string{"b's reply"}, bdTexts(gotA))
	require.Empty(t, bdMessages(t, callJSON(t, ctx, b, "board_read", map[string]any{})), "read once")

	hist := callJSON(t, ctx, b, "board_read", map[string]any{"channel": "mission-42"})
	require.Equal(t, []string{"before b joined", "channel one", "b's reply"}, bdTexts(bdMessages(t, hist)))
	require.Equal(t, false, hist["more"])
	require.Contains(t, bdRefused(t, c, "board_read", map[string]any{"channel": "mission-42"}),
		`this session is not a member of a channel "mission-42"`)
	require.Contains(t, bdRefused(t, c, "board_post", map[string]any{"to": "channel:mission-42", "text": "x"}),
		"not a member")

	list := callJSON(t, ctx, b, "board_channel", map[string]any{"action": "list"})
	chans, _ := list["channels"].([]any)
	require.Len(t, chans, 1)
	row, _ := chans[0].(map[string]any)
	require.Equal(t, true, row["member"])
	require.Equal(t, "free", row["you_may_post"])
	require.EqualValues(t, 2, row["members"])
	require.ElementsMatch(t, []any{"cc/a", "you"}, row["member_names"])

	left := callJSON(t, ctx, b, "board_channel", map[string]any{"action": "leave", "name": "mission-42"})
	require.Equal(t, "left", left["status"])
	callJSON(t, ctx, a, "board_post", map[string]any{"to": "channel:mission-42", "text": "while b was away"})
	require.Empty(t, bdMessages(t, callJSON(t, ctx, b, "board_read", map[string]any{})), "a session that left is handed nothing")
	require.Contains(t, bdRefused(t, b, "board_channel", map[string]any{"action": "leave", "name": "mission-42"}), "not a member")
	callJSON(t, ctx, b, "board_channel", map[string]any{"action": "join", "name": "mission-42"})
	require.Empty(t, bdMessages(t, callJSON(t, ctx, b, "board_read", map[string]any{})), "joining again starts at the newest")
	callJSON(t, ctx, a, "board_post", map[string]any{"to": "channel:mission-42", "text": "welcome back"})
	require.Equal(t, []string{"welcome back"}, bdTexts(bdMessages(t, callJSON(t, ctx, b, "board_read", map[string]any{}))))
}

// References are task and note ids the sender can read; a reply names an
// earlier message the sender sent or received; and a post never changes a
// task, whatever it points at.
func TestBoardPost_RefsAndReplies(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	_, err := store.EnsureProject(ctx, db, "example-vault", "example-vault")
	require.NoError(t, err)
	require.NoError(t, store.SetProjectIsolation(ctx, db, "example-vault", core.IsolationSealed))
	seedAgentAmbient(t, ctx, db, "cc/sender", "demo", "/work/demo", "100.1")
	seedAgentAmbient(t, ctx, db, "cc/recipient", "demo", "/work/demo", "200.2")
	from, to := dialAgent(t, ctx, url, "100.1"), dialAgent(t, ctx, url, "200.2")
	taskID, _ := callJSON(t, ctx, from, "tasks_add", map[string]any{"title": "fix the flake"})["id"].(string)
	noteID, _ := callJSON(t, ctx, from, "notes_create", map[string]any{"title": "flake notes", "body": "b"})["id"].(string)
	vault := dialClient(t, ctx, url, testKey)
	callJSON(t, ctx, vault, "session_start", map[string]any{"project": "example-vault", "name": "cc/vault"})
	vaultNote, _ := callJSON(t, ctx, vault, "notes_create", map[string]any{"title": "sealed", "body": "b"})["id"].(string)

	snapshot := func() string {
		t.Helper()
		var s string
		require.NoError(t, db.QueryRow(`SELECT group_concat(id || status || title || body || claimed_by || updated_at, '|')
			FROM tasks`).Scan(&s))
		return s
	}
	before := snapshot()
	out := callJSON(t, ctx, from, "board_post", map[string]any{"to": "cc/recipient", "text": "see these",
		"refs": []any{taskID, noteID}})
	require.Equal(t, before, snapshot(), "a message never creates or changes a task")
	msgs := bdMessages(t, callJSON(t, ctx, to, "board_read", map[string]any{}))
	require.Equal(t, []any{taskID, noteID}, msgs[0]["refs"])

	for _, tc := range []struct{ name, ref string }{
		{"no such item", "01NOSUCHITEMAAAAAAAAAAAAAA"},
		{"not an id", "fix the flake"},
		{"a sealed project's note", vaultNote},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := bdRefused(t, from, "board_post", map[string]any{"to": "cc/recipient", "text": "x", "refs": []any{tc.ref}})
			require.Equal(t, "board_post: refs[0] ("+tc.ref+") names no task or note this session can read: a message "+
				"points only at tasks and notes, by id", got)
		})
	}

	first, _ := out["id"].(string)
	reply := callJSON(t, ctx, to, "board_post", map[string]any{"to": "cc/sender", "text": "on it", "reply_to": first})
	got := bdMessages(t, callJSON(t, ctx, from, "board_read", map[string]any{}))
	require.Equal(t, first, got[0]["reply_to"])
	require.Equal(t, reply["id"], got[0]["id"])
	require.Contains(t, bdRefused(t, from, "board_post", map[string]any{"to": "cc/recipient", "text": "x",
		"reply_to": "01NOSUCHMESSAGEAAAAAAAAAAA"}), `reply_to: no message "01NOSUCHMESSAGEAAAAAAAAAAA" you sent or received`)
	require.Equal(t, before, snapshot(), "still unchanged")
}

// Under peer_auth the sender is the principal the transport named: a
// restricted account's post carries its account and kernel uid, the owner's
// carries neither; a session= naming another principal's session is refused,
// and naming one as a recipient answers as a missing session. Across
// accounts, a shared channel is the way, and each side sees the other's
// session only as its account.
func TestBoardPost_SenderIsTheTransportsPrincipal(t *testing.T) {
	r := newWkRig(t)
	ctx := context.Background()
	require.NoError(t, store.SetFeaturesConfig(ctx, r.db, config.Features{Research: true, MessageBoard: true}))
	now := time.Now().UTC()
	owners := r.ambient("cc/owner-agent", wkOpen, "", wkOwnerProc, core.SessionActive, now)
	accts := r.ambient("cc/acct-agent", wkOpen, wkAcct, wkAcctProc, core.SessionActive, now)
	r.ambient("cc/acct-other", wkOpen, wkAcct, "", core.SessionActive, now)
	owner, acct := r.owner(wkOwnerProc), r.acct(wkAcctProc)

	out := r.ok(acct, "board_post", map[string]any{"to": "cc/acct-other", "text": "inside the account"})
	var sender, account string
	var uid sql.NullInt64
	require.NoError(t, r.db.QueryRow(`SELECT sender_session, sender_account, sender_uid FROM board_messages WHERE id = ?`,
		out["id"]).Scan(&sender, &account, &uid))
	require.Equal(t, accts.ID, sender)
	require.Equal(t, wkAcct, account)
	require.True(t, uid.Valid)
	require.EqualValues(t, wkAcctUID, uid.Int64, "the kernel's uid, as the transport named it")

	// Acting as another principal's session is refused before anything is
	// written; naming one as the recipient answers as a missing session.
	require.Contains(t, r.refused(acct, "board_post", map[string]any{"to": "cc/acct-other", "text": "x",
		"session": owners.ID}), "is not reachable from this connection")
	foreign := r.refused(acct, "board_post", map[string]any{"to": owners.ID, "text": "x"})
	missing := r.refused(acct, "board_post", map[string]any{"to": "01NOSUCHSESSIONAAAAAAAAAAA", "text": "x"})
	require.Equal(t, strings.ReplaceAll(missing, "01NOSUCHSESSIONAAAAAAAAAAA", owners.ID), foreign)
	require.Equal(t, 1, r.count(`SELECT COUNT(*) FROM board_messages`))

	// A shared channel reaches across accounts, and each side sees the
	// other's session as its account only.
	r.ok(owner, "board_channel", map[string]any{"action": "open", "name": "mission-42"})
	r.ok(acct, "board_channel", map[string]any{"action": "join", "name": "mission-42"})
	posted := r.ok(owner, "board_post", map[string]any{"to": "channel:mission-42", "text": "from the owner's agent"})
	require.NoError(t, r.db.QueryRow(`SELECT sender_session, sender_account, sender_uid FROM board_messages WHERE id = ?`,
		posted["id"]).Scan(&sender, &account, &uid))
	require.Equal(t, owners.ID, sender)
	require.Empty(t, account, "the owner's account carries no label")
	require.False(t, uid.Valid, "the TCP key names no uid")
	got := bdMessages(t, r.ok(acct, "board_read", map[string]any{}))
	require.Len(t, got, 1)
	require.Equal(t, "a session in the owner's account", got[0]["from"])
	r.ok(acct, "board_post", map[string]any{"to": "channel:mission-42", "text": "from the account"})
	got = bdMessages(t, r.ok(owner, "board_read", map[string]any{}))
	require.Len(t, got, 1)
	require.Equal(t, "a session in account "+wkAcct, got[0]["from"])
}

// The board registers its three tools with every other: ToolCount counts them,
// and the catalog documents them.
func TestBoard_ToolsAreRegisteredAndCatalogued(t *testing.T) {
	srv := mcpserver.New(mcpserver.Config{})
	require.Equal(t, mcpserver.ToolCount, srv.NumTools())
	names := map[string]bool{}
	for _, tool := range mcpserver.Catalog() {
		names[tool.Name] = true
	}
	for _, name := range bdTools {
		require.True(t, names[name], "%s is in the catalog", name)
	}
}
