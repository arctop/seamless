package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// llSHA is a full commit id made of one hex digit.
func llSHA(c string) string { return strings.Repeat(c, 40) }

// llEntry reads an answer's entry.
func llEntryOf(t *testing.T, v any) map[string]any {
	t.Helper()
	return lqLock(t, v)
}

// The landing queue end to end: two agents submit, a session that does not
// hold the lock may not take, the holder takes a batch and settles it, and
// each settled submitter's next tool result tells it how its entry settled.
func TestLocksLand_SubmitTakeSettle(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	alice := seedAgentAmbient(t, ctx, db, "cc/ll-alice", "demo", "/work/demo", "100.1")
	seedAgentAmbient(t, ctx, db, "cc/ll-bob", "demo", "/work/demo", "200.2")
	lander := seedAgentAmbient(t, ctx, db, "cc/ll-lander", "demo", "/work/demo", "300.3")
	a, b, l := dialAgent(t, ctx, url, "100.1"), dialAgent(t, ctx, url, "200.2"), dialAgent(t, ctx, url, "300.3")
	id := lqLock(t, callJSON(t, ctx, l, "locks_declare", lkCheckout(nil))["lock"])["id"].(string)
	task := callJSON(t, ctx, a, "tasks_add", map[string]any{"title": "land me", "project": "demo"})["id"].(string)

	sub := callJSON(t, ctx, a, "locks_land", lkCheckout(map[string]any{"action": "submit", "ref": "refs/heads/land/" + task,
		"tip": llSHA("a"), "base": llSHA("0"), "task": task}))
	require.Equal(t, false, sub["resubmitted"])
	ea := llEntryOf(t, sub["entry"])
	require.Equal(t, "queued", ea["state"])
	require.EqualValues(t, 1, ea["position"])
	require.Equal(t, task, ea["task"])
	require.Equal(t, alice, ea["session"])
	require.Equal(t, "cc/ll-alice", ea["submitter_session"])
	require.Equal(t, true, ea["yours"])
	require.Equal(t, map[string]any{"queued": float64(1), "in_batch": float64(0)}, lqLock(t, sub["lock"])["landing"])
	eb := llEntryOf(t, callJSON(t, ctx, b, "locks_land", map[string]any{"action": "submit", "id": id,
		"ref": "refs/heads/land/b", "tip": llSHA("b"), "base": llSHA("0")})["entry"])
	require.EqualValues(t, 2, eb["position"])

	isErr, text := callErr(t, ctx, b, "locks_land", map[string]any{"action": "take", "id": id})
	require.True(t, isErr)
	require.Contains(t, text, "only the live holder of LOCK app main takes and settles its landing queue")
	isErr, text = callErr(t, ctx, a, "locks_land", map[string]any{"action": "submit", "id": id,
		"ref": "refs/heads/land/x", "tip": llSHA("c"), "base": llSHA("0"), "task": "01NOSUCHTASKNOSUCHTASKNOSU"})
	require.True(t, isErr)
	require.Contains(t, text, "no task with id")

	callJSON(t, ctx, l, "locks_acquire", map[string]any{"id": id})
	took := callJSON(t, ctx, l, "locks_land", map[string]any{"action": "take", "id": id})
	require.EqualValues(t, 2, took["taken"])
	batch := took["batch"].([]any)
	require.Len(t, batch, 2)
	require.Equal(t, ea["id"], llEntryOf(t, batch[0])["id"])
	require.Equal(t, true, llEntryOf(t, batch[0])["in_your_batch"])
	require.Equal(t, lander, llEntryOf(t, batch[0])["taken_by"])

	// Settle finds its lock by the entries.
	landed := callJSON(t, ctx, l, "locks_land", map[string]any{"action": "settle", "entries": []any{ea["id"]},
		"outcome": "landed", "landed_sha": llSHA("1")})
	got := llEntryOf(t, landed["entries"].([]any)[0])
	require.Equal(t, "landed", got["state"])
	require.Equal(t, llSHA("1"), got["landed_sha"])
	callJSON(t, ctx, l, "locks_land", map[string]any{"action": "settle", "entries": []any{eb["id"]},
		"outcome": "ejected", "reason": "gate_failed"})
	isErr, text = callErr(t, ctx, l, "locks_land", map[string]any{"action": "settle", "entries": []any{eb["id"]},
		"outcome": "ejected", "reason": "withdrawn"})
	require.True(t, isErr, "only a withdrawal withdraws")
	require.Contains(t, text, "reason")

	res := clNoticeCall(t, ctx, a, "locks_land", map[string]any{"action": "show", "entry": ea["id"]})
	require.False(t, res.IsError, resultText(t, res))
	notices := clNoticeTexts(res)
	require.Len(t, notices, 1)
	require.True(t, strings.HasPrefix(notices[0], "Landed: your entry "+ea["id"].(string)+
		" in the landing queue of LOCK app main landed as "+llSHA("1")+" at "), notices[0])
	res = clNoticeCall(t, ctx, b, "locks_list", map[string]any{})
	notices = clNoticeTexts(res)
	require.Len(t, notices, 1)
	require.True(t, strings.HasPrefix(notices[0], "Ejected: your entry "+eb["id"].(string)+" in the landing queue of LOCK app main was ejected at "), notices[0])
	require.Contains(t, notices[0], "(gate_failed): it did not land.")

	queue := callJSON(t, ctx, b, "locks_land", lkCheckout(map[string]any{"action": "show"}))
	entries := queue["entries"].([]any)
	require.Len(t, entries, 2, "the settled entries, newest first")
	require.Equal(t, "ejected", llEntryOf(t, entries[0])["state"])
	require.Equal(t, "gate_failed", llEntryOf(t, entries[0])["reason"])

	// A withdrawal is the submitter's alone, of a queued entry.
	ec := llEntryOf(t, callJSON(t, ctx, b, "locks_land", map[string]any{"action": "submit", "id": id,
		"ref": "refs/heads/land/c", "tip": llSHA("c"), "base": llSHA("0")})["entry"])
	isErr, text = callErr(t, ctx, a, "locks_land", map[string]any{"action": "withdraw", "entry": ec["id"]})
	require.True(t, isErr)
	require.Contains(t, text, "only its submitter withdraws it")
	w := callJSON(t, ctx, b, "locks_land", map[string]any{"action": "withdraw", "entry": ec["id"]})
	require.Equal(t, "withdrawn", llEntryOf(t, w["entry"])["reason"])

	var n int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE kind = ? AND item_id = ?
		AND json_extract(payload, '$.action') IN ('submitted', 'taken', 'settled', 'withdrawn')`,
		string(core.EventRepoLockChanged), id).Scan(&n))
	require.Equal(t, 7, n, "3 submitted, 1 taken, 2 settled, 1 withdrawn")
}

// A host lock has no landing queue, and an entry is found only through a lock
// the caller reaches.
func TestLocksLand_RefusesWhatHasNoQueue(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	seedAgentAmbient(t, ctx, db, "cc/ll-a", "demo", "/work/demo", "100.1")
	cli := dialAgent(t, ctx, url, "100.1")
	host := lqLock(t, callJSON(t, ctx, cli, "locks_declare", map[string]any{"kind": "host", "name": "gate", "host": "example-host"})["lock"])
	isErr, text := callErr(t, ctx, cli, "locks_land", map[string]any{"action": "submit", "id": host["id"],
		"ref": "refs/heads/land/a", "tip": llSHA("a"), "base": llSHA("0")})
	require.True(t, isErr)
	require.Contains(t, text, "has no landing queue")
	isErr, text = callErr(t, ctx, cli, "locks_land", map[string]any{"action": "show", "entry": "01NOSUCHENTRYNOSUCHENTRYNO"})
	require.True(t, isErr)
	require.Contains(t, text, "no entry with id")
	isErr, text = callErr(t, ctx, cli, "locks_land", map[string]any{"action": "settle"})
	require.True(t, isErr)
	require.Contains(t, text, "name the entries to settle")
}

// A conversation that may not write the global scope submits only a ref of
// ids -- refs/heads/land/<task id>, with that task -- since a ref is its own
// text, written where every caller reaching the lock reads it.
func TestLocksLand_AConfinedConversationSubmitsOnlyARefOfIds(t *testing.T) {
	ctx := context.Background()
	c := lqNewConfined(t)
	id := lqLock(t, callJSON(t, ctx, c.open.cli, "locks_declare", lkCheckout(nil))["lock"])["id"].(string)
	task := callJSON(t, ctx, c.confined.cli, "tasks_add", map[string]any{"title": "land me"})["id"].(string)

	isErr, text := callErr(t, ctx, c.confined.cli, "locks_land", map[string]any{"action": "submit", "id": id,
		"ref": "refs/heads/land/acme-merger", "tip": llSHA("a"), "base": llSHA("0"), "task": task})
	require.True(t, isErr)
	require.Contains(t, text, "this session is bound to confidential project example-conf: writes outside it are disabled")
	require.Contains(t, text, "submit only ref=refs/heads/land/<task id> with that task")
	got := callJSON(t, ctx, c.confined.cli, "locks_land", map[string]any{"action": "submit", "id": id,
		"ref": "refs/heads/land/" + task, "tip": llSHA("a"), "base": llSHA("0"), "task": task})
	require.Equal(t, "queued", llEntryOf(t, got["entry"])["state"])

	// The open conversation sees the ref and the commits, never the confined
	// session or its task.
	shown := callJSON(t, ctx, c.open.cli, "locks_land", map[string]any{"action": "show", "id": id})
	e := llEntryOf(t, shown["entries"].([]any)[0])
	require.Equal(t, "refs/heads/land/"+task, e["ref"])
	require.Equal(t, llSHA("a"), e["tip"])
	require.Nil(t, e["task"], "a confidential project's task is not shown outside it")
	raw, err := json.Marshal(shown)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "example-conf")
	require.NotContains(t, string(raw), "cc/lq-conf")
}

// A restricted reader of a lock's queue sees every entry's ref and commits,
// and no submitter or task it may not read.
func TestLocksLand_RestrictedReaderSeesRefsNotSubmitters(t *testing.T) {
	ctx := context.Background()
	r := lkNewRig(t)
	lkSession(t, r.db, "cc/ll-owner", "example-ops", "")
	id := lqLock(t, callJSON(t, ctx, r.owner, "locks_declare", map[string]any{"repo_root": "/work/open",
		"repo_origin": "https://example.com/team/open.git", "projects": []any{"example-open"}})["lock"])["id"].(string)
	task := callJSON(t, ctx, r.owner, "tasks_add", map[string]any{"title": "ops work", "project": "example-ops",
		"session": "cc/ll-owner"})["id"].(string)
	callJSON(t, ctx, r.owner, "locks_land", map[string]any{"action": "submit", "id": id, "session": "cc/ll-owner",
		"ref": "refs/heads/land/" + task, "tip": llSHA("a"), "base": llSHA("0"), "task": task})

	seen := callJSON(t, ctx, r.agent, "locks_land", map[string]any{"action": "show", "id": id})
	e := llEntryOf(t, seen["entries"].([]any)[0])
	require.Equal(t, llSHA("a"), e["tip"])
	require.Nil(t, e["session"], "another principal's session is not named")
	require.Nil(t, e["submitter_session"])
	require.Nil(t, e["task"], "a task in a project it may not read is not shown")
	owner := callJSON(t, ctx, r.owner, "locks_land", map[string]any{"action": "show", "id": id})
	require.Equal(t, task, llEntryOf(t, owner["entries"].([]any)[0])["task"])
}
