package mcp_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
)

// access_request's withdraw: an agent whose refused call filed a request it
// did not mean takes it back, by the id the refusal names.

// A read refused at a fence says how to take its request back, and the
// session that filed it does; no other session can.
func TestAccessWithdraw_TheRefusalNamesItAndTheFilerWithdraws(t *testing.T) {
	r := newGrantRig(t, true)
	ops := r.bind(gOps, "cc/ops")
	other := r.bind(gHR, "cc/hr")
	text := r.refused(ops, "memory_read", map[string]any{"id": r.finMem})
	short := gShort.FindString(text)
	require.Contains(t, text, "; retry once it is approved. If you did not mean to ask, withdraw it: `seam access withdraw "+
		short+"` with your own shell tool. ")

	// Another session, a wrong id: the same words, and the request waits on.
	strange := r.refused(other, mcpserver.AccessRequestTool, map[string]any{"withdraw": short})
	require.Equal(t, "access_request: this agent filed no request \""+short+"\": only the agent that filed a request can "+
		"withdraw it, while it waits for the owner", strange)
	require.Equal(t, "access_request: this agent filed no request \"R-0000\": only the agent that filed a request can "+
		"withdraw it, while it waits for the owner", r.refused(ops, mcpserver.AccessRequestTool, map[string]any{"withdraw": "R-0000"}))
	pending := func() int {
		facts, err := r.grants.Pending(context.Background())
		require.NoError(t, err)
		return len(facts)
	}
	require.Equal(t, 1, pending())

	got := r.ok(ops, mcpserver.AccessRequestTool, map[string]any{"withdraw": short})
	require.Equal(t, short, got["short_id"])
	require.Equal(t, store.ApprovalWithdrawn, got["status"])
	require.Equal(t, gFin, got["project"])
	require.Equal(t, gOps, got["from"])
	require.Equal(t, false, got["filed"])
	require.Equal(t, approval.ReasonNone, got["reason"])
	require.Contains(t, got["next"], "it left the owner's queue, undecided")
	require.Zero(t, pending())
	require.Equal(t, 1, r.count(`SELECT COUNT(*) FROM events WHERE kind = 'access.withdrawn'`))

	require.Equal(t, "access_request: "+short+" was already withdrawn: only a request still waiting for the owner can be withdrawn",
		r.refused(ops, mcpserver.AccessRequestTool, map[string]any{"withdraw": short}))

	// The fence files as it always did: the next refused read asks anew.
	again := gShort.FindString(r.refused(ops, "memory_read", map[string]any{"id": r.finMem}))
	require.NotEqual(t, short, again)
	require.Equal(t, 1, pending())

	// Once the owner answered, there is nothing to take back.
	r.approveKey(again, approval.For1h)
	items, isErr := r.call(ops, mcpserver.AccessRequestTool, map[string]any{"withdraw": again})
	require.True(t, isErr)
	require.Equal(t, "access_request: "+again+" was already approved: only a request still waiting for the owner can be withdrawn",
		items[0], "the grant's notice follows it")
}

func TestAccessWithdraw_TakesTheIDAlone(t *testing.T) {
	r := newGrantRig(t, true)
	ops := r.bind(gOps, "cc/ops")
	short := gShort.FindString(r.refused(ops, "memory_read", map[string]any{"id": r.finMem}))
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"withdraw": short, "project": gFin}, "withdraw takes the request's id alone: call again without project"},
		{map[string]any{"withdraw": short, "reason": "a slip"}, "withdraw takes the request's id alone: call again without reason"},
		{map[string]any{"withdraw": short, "write": true}, "withdraw takes the request's id alone: call again without write"},
		{map[string]any{"withdraw": "  "}, "name the request to withdraw: its id or short id (R-7F3K)"},
		{map[string]any{}, "name a project: the global scope is never locked (withdraw takes a request's id instead)"},
	} {
		require.Equal(t, "access_request: "+c.want, r.refused(ops, mcpserver.AccessRequestTool, c.args), "%v", c.args)
	}
	require.Equal(t, 1, r.count(`SELECT COUNT(*) FROM access_approvals WHERE status = 'pending'`))
}

// Every wording of access_request lists withdraw, and requires no argument in
// its schema: an ask names a project, a withdrawal none.
func TestAccessWithdraw_IsListedInEveryWording(t *testing.T) {
	check := func(tool mcp.Tool) {
		t.Helper()
		require.Contains(t, tool.InputSchema.Properties, "withdraw")
		require.Empty(t, tool.InputSchema.Required)
		require.Contains(t, tool.Description, "call this with withdraw and the request's id alone")
	}
	check(p11CatalogTool(t, mcpserver.AccessRequestTool))
	r := newGrantRig(t, true)
	check(p11Tool(t, r.bind(gOps, "cc/ops"), mcpserver.AccessRequestTool))
	tg := newTGRig(t, true)
	agent := access.ProcessToken{PID: 40, Version: 400, Boot: tgBoot}
	tg.tab("tab-1", agent)
	check(p11Tool(t, tg.dial([]access.ProcessToken{agent}, agent.AgentID()), mcpserver.AccessRequestTool))
}

// At a lock, under peer_auth: the filer is the agent process the kernel names.
func TestAccessWithdraw_AtALock(t *testing.T) {
	d := newDialogRig(t, dialogOpts{})
	d.session("cc/ops", lkOps)
	agent := d.dial(d.agentSocket(), true)
	text := d.refused(agent, "recall", map[string]any{"query": "ledger", "project": lkFin})
	short := gShort.FindString(text)
	require.Contains(t, text, "and keep to other projects until then. If you did not mean to ask, withdraw it: `seam access withdraw "+
		short+"` with your own shell tool.")

	stranger := d.dial(d.listen(d.socketView(lkStranger)), false)
	require.Contains(t, d.refused(stranger, mcpserver.AccessRequestTool, map[string]any{"withdraw": short}),
		"only the agent that filed a request can withdraw it")
	require.Len(t, d.pending(), 1)

	out, _ := d.ok(agent, mcpserver.AccessRequestTool, map[string]any{"withdraw": short})
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	require.Equal(t, store.ApprovalWithdrawn, got["status"])
	require.Empty(t, d.pending(), "taking a request back files none")
}

// A request withdrawn while its dialog is up: the refused call says so, rather
// than that it still waits.
func TestAccessWithdraw_WhileItsDialogIsUp(t *testing.T) {
	d := newDialogRig(t, dialogOpts{wait: dlgLong})
	d.session("cc/ops", lkOps)
	d.enrollTouchID()
	o := newOwner(func(ctx context.Context, req mcp.ElicitationRequest) (*mcp.ElicitationResult, error) {
		pending := d.pending()
		require.Len(t, pending, 1)
		require.NoError(t, store.WithdrawAccess(context.Background(), d.db, pending[0].ID, d.clock()))
		return answerWith(mcp.ElicitationResponseActionDecline, nil)(ctx, req)
	})
	agent := d.dialOwner(d.agentSocket(), o, nil)
	ls := lines(d.refused(agent, "recall", map[string]any{"query": "ledger", "project": lkFin}))
	require.Len(t, ls, 2)
	require.Regexp(t, `^Remedy: this agent withdrew access request R-[0-9A-Z]{4} before the owner decided; keep to other projects`, ls[1])

	out, _ := d.ok(agent, mcpserver.AccessRequestTool, map[string]any{"project": lkFin})
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	require.Equal(t, store.ApprovalWithdrawn, got["status"])
	require.Contains(t, got["next"], "this agent withdrew it before the owner decided")
}

// An agent tab's refused session_start names the tool, which it reaches, not
// the command, which goes through the console, and the tab withdraws with it.
// An account that may not ask hears that it files none.
func TestAccessWithdraw_ATab(t *testing.T) {
	r := newTGRig(t, true)
	agent := access.ProcessToken{PID: 40, Version: 400, Boot: tgBoot}
	r.tab("tab-w", agent)
	cli := r.dial([]access.ProcessToken{agent}, agent.AgentID())
	text := r.refused(cli, "session_start", map[string]any{"project": tgVault})
	short := gShort.FindString(text)
	require.Contains(t, text, "If you did not mean to ask, withdraw it: access_request with withdraw="+short)
	require.NotContains(t, text, "seam access withdraw")

	second := access.ProcessToken{PID: 41, Version: 410, Boot: tgBoot}
	r.tab("tab-x", second)
	require.Contains(t, r.refused(r.dial([]access.ProcessToken{second}, second.AgentID()), mcpserver.AccessRequestTool,
		map[string]any{"withdraw": short}), "this agent filed no request")

	got := callJSON(t, r.ctx, cli, mcpserver.AccessRequestTool, map[string]any{"withdraw": short})
	require.Equal(t, store.ApprovalWithdrawn, got["status"])
	require.Equal(t, store.ApprovalWithdrawn, r.requests()[0].Status)

	bare := newTGRig(t, false)
	bare.tab("tab-n", agent)
	require.Contains(t, bare.refused(bare.dial([]access.ProcessToken{agent}, agent.AgentID()), mcpserver.AccessRequestTool,
		map[string]any{"withdraw": short}), "files no access requests")
}
