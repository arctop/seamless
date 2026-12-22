package mcp_test

import (
	"context"
	"testing"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	mcpserver "github.com/arctop/seamless/internal/mcp"
)

// callRun calls a lock tool as the run of `seam lock run` named run.
func callRun(t *testing.T, ctx context.Context, cli *mcpclient.Client, tool string, args map[string]any, run any) *mcp.CallToolResult {
	t.Helper()
	res, err := cli.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: tool, Arguments: args,
		Meta: mcp.NewMetaFromMap(map[string]any{mcpserver.LockRunMetaKey: run})}})
	require.NoError(t, err)
	return res
}

func runText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	require.NotEmpty(t, res.Content)
	text, ok := res.Content[0].(mcp.TextContent)
	require.True(t, ok)
	return text.Text
}

// Two runs of one session are two holders: the second waits for the first. The
// session's own release ends neither, and says whose hold it is.
func TestLocksTools_RunsOfOneSessionHoldApart(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	seedAmbient(t, ctx, db, "cc/lr-agent", "demo")
	cli := lhDial(t, ctx, url, "example-host")
	callJSON(t, ctx, cli, "locks_declare", map[string]any{"kind": "host", "name": "gate"})
	const one, two = "01KRVNRVNRVNRVNRVNRVNRVNR1", "01KRVNRVNRVNRVNRVNRVNRVNR2"
	target := map[string]any{"kind": "host", "name": "gate", "session": "cc/lr-agent"}
	wait := map[string]any{"kind": "host", "name": "gate", "session": "cc/lr-agent", "wait": true}

	res := callRun(t, ctx, cli, "locks_acquire", wait, one)
	require.False(t, res.IsError, runText(t, res))
	require.Contains(t, runText(t, res), `"acquired":true`)
	res = callRun(t, ctx, cli, "locks_acquire", wait, two)
	require.Contains(t, runText(t, res), `"queued":true`)
	res = callRun(t, ctx, cli, "locks_acquire", target, two)
	require.True(t, res.IsError)
	require.Contains(t, runText(t, res), "1 of 1 slots held (by session cc/lr-agent in a `seam lock run`)")

	isErr, text := callErr(t, ctx, cli, "locks_release", target)
	require.True(t, isErr)
	require.Contains(t, text, "HOST example-host gate is held by a `seam lock run` of this session, which releases it when its command ends")

	res = callRun(t, ctx, cli, "locks_release", target, one)
	require.Contains(t, runText(t, res), `"released":true`)
	res = callRun(t, ctx, cli, "locks_acquire", wait, two)
	require.Contains(t, runText(t, res), `"acquired":true`)

	for _, bad := range []any{"", "r1", 7} {
		res = callRun(t, ctx, cli, "locks_acquire", wait, bad)
		require.True(t, res.IsError, "%v", bad)
		require.Contains(t, runText(t, res), "invalid _meta seamless/lock_run")
	}
}

// A registry that cannot be read is a fault, marked as one: never a lock that
// does not exist. A refusal carries no mark.
func TestLocksTools_AFaultIsNotAnAnswer(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	seedAmbient(t, ctx, db, "cc/lr-agent", "demo")
	cli := lhDial(t, ctx, url, "example-host")
	callJSON(t, ctx, cli, "locks_declare", map[string]any{"kind": "host", "name": "gate"})
	call := func(tool, name string) *mcp.CallToolResult {
		t.Helper()
		res, err := cli.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: tool,
			Arguments: map[string]any{"kind": "host", "name": name, "session": "cc/lr-agent"}}})
		require.NoError(t, err)
		require.True(t, res.IsError)
		return res
	}
	marked := func(res *mcp.CallToolResult) bool {
		return res.Meta != nil && res.Meta.AdditionalFields[mcpserver.RetryableMetaKey] == true
	}
	missing := call("locks_acquire", "build")
	require.Contains(t, runText(t, missing), "lock not found")
	require.False(t, marked(missing))

	// The registry alone, then a table the session's own lookup reads too.
	_, err := db.ExecContext(ctx, `ALTER TABLE repo_lock_projects RENAME TO repo_lock_projects_away`)
	require.NoError(t, err)
	for _, tool := range []string{"locks_acquire", "locks_release"} {
		res := call(tool, "gate")
		require.True(t, marked(res), "%s: %s", tool, runText(t, res))
		require.Contains(t, runText(t, res), "which says nothing about the lock: ask again")
	}
	_, err = db.ExecContext(ctx, `ALTER TABLE repo_lock_projects_away RENAME TO repo_lock_projects`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `ALTER TABLE repo_lock_holds RENAME TO repo_lock_holds_away`)
	require.NoError(t, err)
	for _, tool := range []string{"locks_acquire", "locks_release"} {
		res := call(tool, "gate")
		require.True(t, marked(res), "%s: %s", tool, runText(t, res))
		require.NotContains(t, runText(t, res), "not found")
	}
	_, err = db.ExecContext(ctx, `ALTER TABLE repo_lock_holds_away RENAME TO repo_lock_holds`)
	require.NoError(t, err)
	require.Equal(t, true, callJSON(t, ctx, cli, "locks_acquire",
		map[string]any{"kind": "host", "name": "gate", "session": "cc/lr-agent"})["acquired"])
}
