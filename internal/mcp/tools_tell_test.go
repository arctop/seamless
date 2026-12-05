package mcp_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// tlSecret is a note body no tell, refusal or notice may carry.
const tlSecret = "the vendor shortlist is ACME and INITECH"

// tlCaller is what the tests call session_tell through: an agent's or a
// bound client's connection.
type tlCaller interface {
	CallTool(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error)
}

// tlRefused requires session_tell with args to be refused, and returns the
// refusal, which never carries the note.
func tlRefused(t *testing.T, cli tlCaller, args map[string]any) string {
	t.Helper()
	res, err := cli.CallTool(context.Background(), mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "session_tell", Arguments: args}})
	require.NoError(t, err)
	text := resultText(t, res)
	require.True(t, res.IsError, "%v must be refused: %s", args, text)
	require.NotContains(t, text, tlSecret, "a refusal never carries the note")
	return text
}

// tlCount runs a COUNT(*) query.
func tlCount(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(query, args...).Scan(&n))
	return n
}

// Off -- the default -- session_tell is not on the list and a call is an
// unknown tool; on, it is listed with the rest.
func TestSessionTell_OffIsHidden(t *testing.T) {
	ctx := context.Background()
	url, db := newServerCfg(t, defaultFeatures)
	cli := dialClient(t, ctx, url, testKey)
	require.NotContains(t, listedTools(t, ctx, cli), "session_tell")
	_, err := cli.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "session_tell",
		Arguments: map[string]any{"to": "cc/x", "note": "01NOTEAAAAAAAAAAAAAAAAAAAA"}}})
	require.Error(t, err, "an unknown tool while the feature is off")

	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{Tell: true}))
	require.Contains(t, listedTools(t, ctx, cli), "session_tell", "the console's switch applies at once")
}

// A tell reaches its recipient once, in its next tool result, naming the
// sender, the note and its project and never a word of the note; the
// sender's own result carries nothing, and the event holds ids only.
func TestSessionTell_ReachesItsRecipientOnce(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	sender := seedAgentAmbient(t, ctx, db, "cc/sender", "demo", "/work/demo", "100.1")
	recipient := seedAgentAmbient(t, ctx, db, "cc/recipient", "demo", "/work/demo", "200.2")
	from := dialAgent(t, ctx, url, "100.1")
	noteID, _ := callJSON(t, ctx, from, "notes_create", map[string]any{"title": "vendor question", "body": tlSecret})["id"].(string)
	require.NotEmpty(t, noteID)

	res := clNoticeCall(t, ctx, from, "session_tell", map[string]any{"to": "cc/recipient", "note": noteID})
	require.False(t, res.IsError, resultText(t, res))
	require.Empty(t, clNoticeTexts(res), "the sender is told nothing")
	out := resultText(t, res)
	require.Contains(t, out, `"status":"told"`)
	require.Contains(t, out, `"to":"cc/recipient"`)
	require.Contains(t, out, `"to_session_id":"`+recipient+`"`)
	require.NotContains(t, out, tlSecret)

	to := dialAgent(t, ctx, url, "200.2")
	notices := clNoticeTexts(clNoticeCall(t, ctx, to, "tasks_ready", map[string]any{}))
	require.Len(t, notices, 1)
	require.True(t, strings.HasPrefix(notices[0], "Message: session cc/sender left a message for you in note "+noteID+
		" (project demo) at "), notices[0])
	require.True(t, strings.HasSuffix(notices[0], ". Read it with notes_read id="+noteID+", act on it, and answer in that note."),
		notices[0])
	require.NotContains(t, notices[0], tlSecret)
	require.Empty(t, clNoticeTexts(clNoticeCall(t, ctx, to, "tasks_ready", map[string]any{})), "told once")

	var session, project, item, payload string
	require.NoError(t, db.QueryRow(`SELECT session_id, project_slug, item_id, payload FROM events WHERE kind = ?`,
		string(core.EventSessionTold)).Scan(&session, &project, &item, &payload))
	require.Equal(t, sender, session)
	require.Equal(t, "demo", project)
	require.Equal(t, noteID, item)
	require.JSONEq(t, `{"to_session":"`+recipient+`"}`, payload)
}

// Turning the feature off hides the tool, not what it already sent: a tell
// sent while it was on still reaches its recipient, once.
func TestSessionTell_ASentTellOutlivesTheSwitch(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	seedAgentAmbient(t, ctx, db, "cc/sender", "demo", "/work/demo", "100.1")
	seedAgentAmbient(t, ctx, db, "cc/recipient", "demo", "/work/demo", "200.2")
	from := dialAgent(t, ctx, url, "100.1")
	noteID, _ := callJSON(t, ctx, from, "notes_create", map[string]any{"title": "vendor question", "body": tlSecret})["id"].(string)
	require.NotEmpty(t, noteID)
	res := clNoticeCall(t, ctx, from, "session_tell", map[string]any{"to": "cc/recipient", "note": noteID})
	require.False(t, res.IsError, resultText(t, res))

	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{}))
	require.NotContains(t, listedTools(t, ctx, from), "session_tell", "off hides the tool")

	to := dialAgent(t, ctx, url, "200.2")
	notices := clNoticeTexts(clNoticeCall(t, ctx, to, "tasks_ready", map[string]any{}))
	require.Len(t, notices, 1, "a tell sent while the feature was on is still delivered")
	require.True(t, strings.HasPrefix(notices[0], "Message: session cc/sender left a message for you in note "+noteID), notices[0])
	require.NotContains(t, notices[0], tlSecret)
	require.Empty(t, clNoticeTexts(clNoticeCall(t, ctx, to, "tasks_ready", map[string]any{})), "told once")
}

// Each rule refuses in its own words, and none of them carries the note.
func TestSessionTell_EachRuleRefusesInItsOwnWords(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	for slug, state := range map[string]core.Isolation{"example-vault": core.IsolationSealed, "example-conf": core.IsolationConfidential} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		require.NoError(t, store.SetProjectIsolation(ctx, db, slug, state))
	}
	seedAgentAmbient(t, ctx, db, "cc/sender", "demo", "/work/demo", "100.1")
	recipient := seedAgentAmbient(t, ctx, db, "cc/recipient", "demo", "/work/demo", "200.2")
	from := dialAgent(t, ctx, url, "100.1")
	noteID, _ := callJSON(t, ctx, from, "notes_create", map[string]any{"title": "vendor question", "body": tlSecret})["id"].(string)

	// Notes elsewhere: one in a sealed project, one in a confidential one.
	vault := dialClient(t, ctx, url, testKey)
	callJSON(t, ctx, vault, "session_start", map[string]any{"project": "example-vault", "name": "cc/vault"})
	vaultNote, _ := callJSON(t, ctx, vault, "notes_create", map[string]any{"title": "sealed", "body": tlSecret})["id"].(string)
	conf := dialClient(t, ctx, url, testKey)
	callJSON(t, ctx, conf, "session_start", map[string]any{"project": "example-conf", "name": "cc/conf"})
	confNote, _ := callJSON(t, ctx, conf, "notes_create", map[string]any{"title": "confidential", "body": tlSecret})["id"].(string)

	doneID, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, store.CreateSession(ctx, db, core.Session{ID: doneID, Name: "cc/done", ProjectSlug: "demo",
		Status: core.SessionCompleted, CreatedAt: now, UpdatedAt: now}))

	for _, tc := range []struct {
		name string
		from tlCaller
		args map[string]any
		want string
	}{
		{"no such note", from, map[string]any{"to": "cc/recipient", "note": "01NOSUCHNOTEAAAAAAAAAAAAAA"},
			`session_tell: no note with id "01NOSUCHNOTEAAAAAAAAAAAAAA": write the message in a note first (notes_create), then tell its id`},
		{"a note the sender cannot read", from, map[string]any{"to": "cc/recipient", "note": vaultNote},
			"session_tell: a tell points only at a note you can read, and note " + vaultNote + " is not one: project example-vault is sealed"},
		{"no such session", from, map[string]any{"to": "cc/nobody", "note": noteID},
			`session_tell: no session "cc/nobody" to tell: to takes a session's name`},
		{"a session that is not active", from, map[string]any{"to": "cc/done", "note": noteID},
			"session_tell: session cc/done is completed, not active: a tell reaches only a live session"},
		{"a project the sender may not write into", conf, map[string]any{"to": "cc/recipient", "note": confNote},
			"session_tell: a tell writes into the told session's project, and this session may not write into project demo: " +
				"this session is bound to confidential project example-conf: writes outside it are disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tlRefused(t, tc.from, tc.args)
			require.True(t, strings.HasPrefix(got, tc.want), "got %q\nwant prefix %q", got, tc.want)
		})
	}

	// At most TellCap tells wait for one session; the next is refused, and
	// one delivered makes room again.
	for range store.TellCap {
		_, err := store.RecordTell(ctx, db, store.Tell{To: recipient, NoteID: noteID, Project: "demo", At: time.Now().UTC()})
		require.NoError(t, err)
	}
	require.Equal(t, "session_tell: session cc/recipient already has 20 tells waiting: add to a note it was told about, "+
		"or tell it again once it has read them", tlRefused(t, from, map[string]any{"to": "cc/recipient", "note": noteID}))
	_, err = store.DeliverClaimNotices(ctx, db, []string{recipient}, time.Now().UTC())
	require.NoError(t, err)
	callJSON(t, ctx, from, "session_tell", map[string]any{"to": recipient, "note": noteID})

	require.Equal(t, 1, tlCount(t, db, `SELECT COUNT(*) FROM events WHERE kind = ?`, string(core.EventSessionTold)),
		"only the tell that went is recorded")
	require.Zero(t, tlCount(t, db, `SELECT COUNT(*) FROM access_approvals`), "a tell files no request")
}

// A session belongs to the account that started it: a restricted account
// tells only its own sessions, and the owner none of a restricted account's.
// A note in a project the account may not reach reads as no note at all.
func TestSessionTell_StaysInsideTheAccount(t *testing.T) {
	r := newWkRig(t)
	ctx := context.Background()
	require.NoError(t, store.SetFeaturesConfig(ctx, r.db, config.Features{Research: true, Tell: true}))
	now := time.Now().UTC()
	owners := r.ambient("cc/owner-agent", wkOpen, "", wkOwnerProc, core.SessionActive, now)
	accts := r.ambient("cc/acct-agent", wkOpen, wkAcct, wkAcctProc, core.SessionActive, now)
	r.ambient("cc/acct-other", wkOpen, wkAcct, "", core.SessionActive, now)

	owner := r.owner(wkOwnerProc)
	ownerNote, _ := r.ok(owner, "notes_create", map[string]any{"project": wkOpen, "title": "owner's", "body": tlSecret})["id"].(string)
	confNote, _ := r.ok(owner, "notes_create", map[string]any{"project": wkConf, "title": "conf", "body": tlSecret})["id"].(string)
	acct := r.acct(wkAcctProc)

	require.Equal(t, "session_tell: a tell stays inside the account that started both sessions: session "+owners.ID+
		" is not reachable from this connection: a session belongs to the account that started it -- start your own with "+
		"session_start", tlRefused(t, acct, map[string]any{"to": owners.ID, "note": ownerNote}))
	require.True(t, strings.HasPrefix(tlRefused(t, owner, map[string]any{"to": accts.Name, "note": ownerNote}),
		"session_tell: a tell stays inside the account that started both sessions: "))

	// The account's own session, about a note it can read: told.
	r.ok(acct, "session_tell", map[string]any{"to": "cc/acct-other", "note": ownerNote})

	// A note it may not reach answers exactly as one that does not exist.
	closed := tlRefused(t, acct, map[string]any{"to": "cc/acct-other", "note": confNote})
	missing := tlRefused(t, acct, map[string]any{"to": "cc/acct-other", "note": "01NOSUCHNOTEAAAAAAAAAAAAAA"})
	require.Equal(t, strings.ReplaceAll(missing, "01NOSUCHNOTEAAAAAAAAAAAAAA", "<id>"), strings.ReplaceAll(closed, confNote, "<id>"))
	require.NotContains(t, closed, wkConf)
	require.Zero(t, r.count(`SELECT COUNT(*) FROM access_approvals`), "a tell files no request")
}
