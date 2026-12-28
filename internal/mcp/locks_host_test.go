package mcp_test

// Host locks (store/locks_host.go) through the lock tools: kind=host names a
// lock on the caller's machine by its name alone; it is declared once per
// machine and name, held by up to its slots sessions at once, only from its own
// machine, and shown to a reader who may not see its holders as counts alone.

import (
	"context"
	"testing"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/mcp/mcpversion"
)

// lhDial dials url as a client on host (the X-Seamless-Host header seam sends).
func lhDial(t *testing.T, ctx context.Context, url, host string) *mcpclient.Client {
	t.Helper()
	cli, err := mcpclient.NewStreamableHttpClient(url, transport.WithHTTPHeaders(map[string]string{
		"Authorization": "Bearer " + testKey, mcpserver.HostHeader: host,
	}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	require.NoError(t, cli.Start(ctx))
	var initReq mcp.InitializeRequest
	initReq.Params.ProtocolVersion = mcpversion.Client
	initReq.Params.ClientInfo = mcp.Implementation{Name: "test", Version: "0"}
	_, err = cli.Initialize(ctx, initReq)
	require.NoError(t, err)
	return cli
}

// The host lock's whole path for the owner: declared once on the caller's
// machine (its short name, whatever form the header sends), held by up to its
// slots sessions, refused past them with the holders named, queued with wait,
// released, and held only from its own machine.
func TestLocksTools_HostLock(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	a := seedAmbient(t, ctx, db, "cc/lh-agent-a", "demo")
	seedAmbient(t, ctx, db, "cc/lh-agent-b", "demo")
	seedAmbient(t, ctx, db, "cc/lh-agent-c", "demo")
	here := lhDial(t, ctx, url, "Example-Host.local")
	there := lhDial(t, ctx, url, "other-host")

	first := callJSON(t, ctx, here, "locks_declare", map[string]any{"kind": "host", "name": "gate", "slots": 2})
	require.Equal(t, true, first["declared"])
	lock := lqLock(t, first["lock"])
	require.Equal(t, "host", lock["kind"])
	require.Equal(t, "example-host", lock["host"])
	require.Equal(t, "HOST example-host gate", lock["title"])
	require.Equal(t, float64(2), lock["slots"])
	require.Equal(t, []any{}, lock["refs"])
	require.Equal(t, []any{}, lock["projects"])
	id := lock["id"].(string)

	again := callJSON(t, ctx, there, "locks_declare", map[string]any{"kind": "host", "name": "gate", "host": "example-host", "slots": 4})
	require.Equal(t, false, again["declared"])
	require.Equal(t, id, lqLock(t, again["lock"])["id"])
	require.Equal(t, float64(2), lqLock(t, again["lock"])["slots"], "declared once")

	for _, args := range []map[string]any{
		{"kind": "host"},
		{"kind": "host", "name": "gate", "cwd": "/work/demo"},
		{"kind": "host", "name": "gate", "refs": []any{"refs/heads/main"}},
		{"kind": "host", "name": "gate", "slots": 0},
		{"name": "main", "repo_root": "/work/demo", "slots": 2},
		{"kind": "planet", "name": "gate"},
	} {
		isErr, text := callErr(t, ctx, here, "locks_declare", args)
		require.True(t, isErr, "%v: %s", args, text)
	}

	mine := callJSON(t, ctx, here, "locks_list", map[string]any{"kind": "host"})
	require.Len(t, mine["locks"], 1, "this machine's host locks")
	require.Empty(t, callJSON(t, ctx, there, "locks_list", map[string]any{"kind": "host"})["locks"], "another machine has none")
	require.Len(t, callJSON(t, ctx, there, "locks_list", map[string]any{})["locks"], 1, "the whole registry lists it")
	require.Empty(t, callJSON(t, ctx, here, "locks_list", map[string]any{"kind": "repo"})["locks"])

	for _, s := range []string{"cc/lh-agent-a", "cc/lh-agent-b"} {
		got := callJSON(t, ctx, here, "locks_acquire", map[string]any{"kind": "host", "name": "gate", "session": s})
		require.Equal(t, true, got["acquired"], s)
	}
	held := lqLock(t, callJSON(t, ctx, here, "locks_list", map[string]any{"kind": "host"})["locks"].([]any)[0])
	require.Equal(t, true, held["held"])
	require.Equal(t, true, held["full"])
	require.Equal(t, float64(2), held["held_slots"])
	require.Equal(t, float64(0), held["free_slots"])
	require.Len(t, held["holds"], 2, "the owner may see both holders")
	require.Equal(t, a, lqLock(t, held["holds"].([]any)[0])["holder"])

	isErr, text := callErr(t, ctx, here, "locks_acquire", map[string]any{"kind": "host", "name": "gate", "session": "cc/lh-agent-c"})
	require.True(t, isErr)
	require.Contains(t, text, "HOST example-host gate is busy: 2 of 2 slots held (by session cc/lh-agent-a, session cc/lh-agent-b)")
	queued := callJSON(t, ctx, here, "locks_acquire", map[string]any{"kind": "host", "name": "gate", "session": "cc/lh-agent-c", "wait": true})
	require.Equal(t, true, queued["queued"])
	require.Equal(t, float64(1), queued["position"])

	isErr, text = callErr(t, ctx, there, "locks_acquire", map[string]any{"id": id, "session": "cc/lh-agent-c"})
	require.True(t, isErr)
	require.Contains(t, text, "HOST example-host gate is machine example-host's: a host lock is held from its own machine, "+
		"and this call comes from machine other-host")
	isErr, text = callErr(t, ctx, there, "locks_acquire", map[string]any{"kind": "host", "name": "gate", "session": "cc/lh-agent-c"})
	require.True(t, isErr)
	require.Contains(t, text, "no host lock named gate is declared for machine other-host")

	rel := callJSON(t, ctx, here, "locks_release", map[string]any{"kind": "host", "name": "gate", "session": "cc/lh-agent-b"})
	require.Equal(t, true, rel["released"])
	took := callJSON(t, ctx, here, "locks_acquire", map[string]any{"kind": "host", "name": "gate", "session": "cc/lh-agent-c", "wait": true})
	require.Equal(t, true, took["acquired"], "the head of the queue takes the freed slot")

	isErr, _ = callErr(t, ctx, here, "locks_acquire", map[string]any{"id": id, "kind": "host", "session": "cc/lh-agent-c"})
	require.True(t, isErr, "id, or kind and name, not both")
}

// A restricted account reaches a host lock only through a listed project it
// may write, as a repo lock. Through it, the answer lists only the projects in
// its reach and names no holder it may not see: busy, how many of how many.
func TestLocksReach_HostLockShowsARestrictedReaderCountsAndItsOwnProjects(t *testing.T) {
	ctx := context.Background()
	r := lkNewRig(t)
	lkSession(t, r.db, "_example_agent:cc/lh-agent", "example-open", "_example_agent")
	owner := lkSession(t, r.db, "cc/lh-owner", "example-ops", "")
	r.owner, r.agent = lhDial(t, ctx, r.ownerURL, "example-host"), lhDial(t, ctx, r.agentURL, "example-host")

	unlisted := lqLock(t, callJSON(t, ctx, r.owner, "locks_declare", map[string]any{"kind": "host", "name": "build"})["lock"])
	gate := lqLock(t, callJSON(t, ctx, r.owner, "locks_declare", map[string]any{"kind": "host", "name": "gate",
		"projects": []any{"example-open", "example-ops"}})["lock"])
	require.Equal(t, []any{"example-open", "example-ops"}, gate["projects"], "the owner sees every listed project")
	require.Equal(t, []any{}, unlisted["projects"])

	listed := callJSON(t, ctx, r.agent, "locks_list", map[string]any{"kind": "host"})["locks"].([]any)
	require.Len(t, listed, 1, "a lock listing none of its projects is not there for it")
	seen := lqLock(t, listed[0])
	require.Equal(t, gate["id"], seen["id"])
	require.Equal(t, []any{"example-open"}, seen["projects"], "never a listed project outside its reach")

	require.Equal(t, true, callJSON(t, ctx, r.owner, "locks_acquire", map[string]any{"kind": "host", "name": "gate", "session_id": owner})["acquired"])
	seen = lqLock(t, callJSON(t, ctx, r.agent, "locks_list", map[string]any{"kind": "host"})["locks"].([]any)[0])
	require.Equal(t, true, seen["held"])
	require.Equal(t, true, seen["full"])
	require.Equal(t, []any{}, seen["holds"], "the owner's holder is no restricted account's to see")
	require.Equal(t, float64(1), seen["holds_hidden"])

	isErr, text := callErr(t, ctx, r.agent, "locks_acquire", map[string]any{"kind": "host", "name": "gate", "session": "cc/lh-agent"})
	require.True(t, isErr)
	require.Contains(t, text, "HOST example-host gate is busy: 1 of 1 slots held (by 1 other session)")
	require.NotContains(t, text, "cc/lh-owner")

	isErr, real := callErr(t, ctx, r.agent, "locks_acquire", map[string]any{"kind": "host", "name": "build", "session": "cc/lh-agent"})
	require.True(t, isErr)
	_, none := callErr(t, ctx, r.agent, "locks_acquire", map[string]any{"kind": "host", "name": "nothing", "session": "cc/lh-agent"})
	require.Contains(t, real, "no host lock named build is declared")
	require.Contains(t, none, "no host lock named nothing is declared", "an unreachable lock reads as a missing one")

	req := callJSON(t, ctx, r.agent, "locks_declare", map[string]any{"kind": "host", "name": "bench", "projects": []any{"example-open"}})
	require.Equal(t, "requested", lqLock(t, req["lock"])["state"], "a restricted account's declaration waits for the owner")
	isErr, _ = callErr(t, ctx, r.agent, "locks_declare", map[string]any{"kind": "host", "name": "other"})
	require.True(t, isErr, "and must list a project it may write")
}

// A session that ended has no place in a queue: a place counts only while its
// session is live. Its wait is refused with the reason, whether it ended before
// it asked or while it waited, and it holds nobody up.
func TestLocksTools_AnEndedSessionDoesNotWait(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	seedAmbient(t, ctx, db, "cc/lh-agent-a", "demo")
	b := seedAmbient(t, ctx, db, "cc/lh-agent-b", "demo")
	seedAmbient(t, ctx, db, "cc/lh-agent-c", "demo")
	cli := lhDial(t, ctx, url, "example-host")
	callJSON(t, ctx, cli, "locks_declare", map[string]any{"kind": "host", "name": "gate"})
	as := func(session string, wait bool) map[string]any {
		return map[string]any{"kind": "host", "name": "gate", "session": session, "wait": wait}
	}
	require.Equal(t, true, callJSON(t, ctx, cli, "locks_acquire", as("cc/lh-agent-a", false))["acquired"])
	require.Equal(t, float64(1), callJSON(t, ctx, cli, "locks_acquire", as("cc/lh-agent-b", true))["position"])

	for _, status := range []string{"expired", "completed"} {
		_, err := db.ExecContext(ctx, `UPDATE sessions SET status = ? WHERE id = ?`, status, b)
		require.NoError(t, err)
		isErr, text := callErr(t, ctx, cli, "locks_acquire", as("cc/lh-agent-b", true))
		require.True(t, isErr, "%s: %s", status, text)
		require.Contains(t, text, "session cc/lh-agent-b has ended, so it has no place in the queue of HOST example-host gate")
		require.Contains(t, text, "session=")
	}
	next := callJSON(t, ctx, cli, "locks_acquire", as("cc/lh-agent-c", true))
	require.Equal(t, float64(1), next["position"])
	require.Equal(t, float64(1), lqLock(t, next["lock"])["waiting"], "the one that ended is not in line")
}
