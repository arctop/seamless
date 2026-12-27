package mcp_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
)

// An agent that asks again and is told the same leaves one tool.call; the next
// answer that differs is logged after a tool.repeated that counts the rest.
// A refusal and a write are logged each time, whatever they repeat.
func TestRepeats_AReadToldTheSameIsCountedNotLogged(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	cli := dialClient(t, ctx, url, testKey)
	sess := callJSON(t, ctx, cli, "session_start", map[string]any{"cwd": "/work/demo"})["session_id"].(string)
	id := callJSON(t, ctx, cli, "tasks_add", map[string]any{"title": "a step"})["id"].(string)

	calls := func(tool string) (n int) {
		for _, e := range toolCallEvents(t, db) {
			if e.Payload["tool"] == tool {
				n++
			}
		}
		return n
	}
	for range 5 {
		callJSON(t, ctx, cli, "tasks_list", map[string]any{"id": id})
	}
	callJSON(t, ctx, cli, "tasks_list", map[string]any{"status": "open"}) // another question
	require.Equal(t, 2, calls("tasks_list"))
	require.Empty(t, eventsOf(t, db, core.EventToolRepeated), "still being counted")

	callJSON(t, ctx, cli, "tasks_update", map[string]any{"id": id, "body": "new words"})
	callJSON(t, ctx, cli, "tasks_list", map[string]any{"id": id})
	require.Equal(t, 3, calls("tasks_list"), "a new answer is logged")
	repeated := eventsOf(t, db, core.EventToolRepeated)
	require.Len(t, repeated, 1)
	require.Equal(t, "tasks_list", repeated[0]["tool"])
	require.Equal(t, map[string]any{"id": id}, repeated[0]["args"])
	require.EqualValues(t, 4, repeated[0]["repeats"])
	require.Equal(t, sess, repeated[0]["_session"])
	require.Equal(t, "demo", repeated[0]["_project"])

	for range 3 {
		res, err := cli.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "tasks_list",
			Arguments: map[string]any{"id": "01KNOSUCHTASK000000000000X"}}})
		require.NoError(t, err)
		require.True(t, res.IsError)
		callJSON(t, ctx, cli, "tasks_update", map[string]any{"id": id, "status": "open"})
	}
	require.Equal(t, 6, calls("tasks_list"), "every refusal is on record")
	require.Equal(t, 4, calls("tasks_update"), "and every write")
}

// A message board read that finds nothing is counted; the one that hands a
// message out is logged, and so is the first that finds nothing after it.
func TestRepeats_ABoardReadThatHandsOutAMessageIsLogged(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	cli := dialClient(t, ctx, url, testKey)
	sess := callJSON(t, ctx, cli, "session_start", map[string]any{"cwd": "/work/demo"})["session_id"].(string)
	sender := seedAmbient(t, ctx, db, "cc/sender000", "demo")
	reads := func() (n int) {
		for _, e := range toolCallEvents(t, db) {
			if e.Payload["tool"] == "board_read" {
				n++
			}
		}
		return n
	}
	for range 4 {
		callJSON(t, ctx, cli, "board_read", nil)
	}
	require.Equal(t, 1, reads())
	_, err := store.PostBoardMessage(ctx, db, store.BoardMessage{CreatedAt: time.Now().UTC(),
		Sender: store.BoardSender{Session: sender, Project: "demo"}, ToKind: store.BoardToSession, ToSession: sess,
		Type: store.BoardText, Body: "the build is green"})
	require.NoError(t, err)
	callJSON(t, ctx, cli, "board_read", nil)
	require.Equal(t, 2, reads())
	callJSON(t, ctx, cli, "board_read", nil)
	callJSON(t, ctx, cli, "board_read", nil)
	require.Equal(t, 3, reads())
}

// A lock's waiter is logged when it joins the queue, when its place moves and
// when it gets the lock; the asks between are counted, though each answer names
// new times. So are its holder's renewals.
func TestRepeats_ALockWaitLogsItsMoves(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	decl, err := store.DeclareRepoLock(ctx, db, store.RepoLockDeclaration{Name: "main", State: core.RepoLockActive,
		Refs: []string{"refs/heads/main"}, Aliases: []core.RepoLockAlias{{Kind: core.RepoLockAliasOrigin, Alias: "example.com/demo"}}}, time.Now().UTC())
	require.NoError(t, err)
	id := decl.Lock.ID
	holder, waiter := dialClient(t, ctx, url, testKey), dialClient(t, ctx, url, testKey)
	hs := callJSON(t, ctx, holder, "session_start", map[string]any{"cwd": "/work/demo", "name": "sess/holder"})["session_id"].(string)
	ws := callJSON(t, ctx, waiter, "session_start", map[string]any{"cwd": "/work/demo", "name": "sess/waiter"})["session_id"].(string)
	acquires := func(session string) (n int) {
		for _, e := range toolCallEvents(t, db) {
			if e.Payload["tool"] == "locks_acquire" && e.SessionID == session {
				n++
			}
		}
		return n
	}
	for range 4 {
		callJSON(t, ctx, holder, "locks_acquire", map[string]any{"id": id})
	}
	require.Equal(t, 2, acquires(hs), "taken, then renewed")
	for range 5 {
		require.Equal(t, true, callJSON(t, ctx, waiter, "locks_acquire", map[string]any{"id": id, "wait": true})["queued"])
	}
	require.Equal(t, 2, acquires(ws), "joined, then waiting")
	callJSON(t, ctx, holder, "locks_release", map[string]any{"id": id})
	require.Equal(t, true, callJSON(t, ctx, waiter, "locks_acquire", map[string]any{"id": id, "wait": true})["acquired"])
	require.Equal(t, 3, acquires(ws), "and got it")
}

// What the runs under way counted is written as the server stops, under the
// account that asked.
func TestRepeats_FlushedAsTheServerStops(t *testing.T) {
	r := newWkRig(t)
	acct := r.acct(wkAcctProc)
	r.ok(acct, "session_start", map[string]any{"name": "sess/repeats", "project": wkOpen})
	for range 3 {
		r.ok(acct, "tasks_ready", nil)
	}
	require.Empty(t, eventsOf(t, r.db, core.EventToolRepeated))
	r.srv.FlushRepeats()
	repeated := eventsOf(t, r.db, core.EventToolRepeated)
	require.Len(t, repeated, 1)
	require.EqualValues(t, 2, repeated[0]["repeats"])
	require.Equal(t, wkAcct, repeated[0]["account"])
	r.srv.FlushRepeats()
	require.Len(t, eventsOf(t, r.db, core.EventToolRepeated), 1, "once")
}

// A call that asks for task rows is answered without their bodies, one task or
// many; every other call is answered whole.
func TestTaskRows_AnswersWithoutBodies(t *testing.T) {
	ctx := context.Background()
	url, _ := newServer(t)
	cli := dialClient(t, ctx, url, testKey)
	callJSON(t, ctx, cli, "session_start", map[string]any{"cwd": "/work/demo"})
	id := callJSON(t, ctx, cli, "tasks_add", map[string]any{"title": "a step", "body": "BODYWORDS"})["id"].(string)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{{"tasks_list", map[string]any{"id": id}}, {"tasks_list", nil}, {"tasks_ready", nil}} {
		for _, rows := range []bool{false, true} {
			p := mcp.CallToolParams{Name: c.tool, Arguments: c.args}
			if rows {
				p.Meta = mcp.NewMetaFromMap(map[string]any{mcpserver.TaskRowsMetaKey: true})
			}
			res, err := cli.CallTool(ctx, mcp.CallToolRequest{Params: p})
			require.NoError(t, err)
			text := resultText(t, res)
			require.False(t, res.IsError, text)
			require.Contains(t, text, "a step", c.tool)
			require.Equal(t, !rows, strings.Contains(text, "BODYWORDS"), "%s %v rows=%v", c.tool, c.args, rows)
		}
	}
}

// Two callers with no session who ask the same and are told the same are two
// callers: the restricted account's call is on record beside the owner's.
func TestRepeats_AnotherAccountsCallIsItsOwn(t *testing.T) {
	r := newWkRig(t)
	args := map[string]any{"project": wkOpen}
	r.ok(r.owner(""), "tasks_ready", args)
	r.ok(r.acct(""), "tasks_ready", args)
	accounts := map[any]int{}
	for _, e := range eventsOf(t, r.db, core.EventToolCall) {
		if e["tool"] == "tasks_ready" {
			accounts[e["account"]]++
		}
	}
	require.Equal(t, map[any]int{nil: 1, wkAcct: 1}, accounts)
}
