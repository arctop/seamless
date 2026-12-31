package mcp_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// What a connection remembers of a lab opened in a fenced project stays there: once
// the connection is bound elsewhere, no later call there is told the lab's name or its
// goal, and no trial carries either into another project.
func TestLabMemory_StaysBehindTheFence(t *testing.T) {
	for _, level := range []core.Isolation{core.IsolationConfidential, core.IsolationSealed} {
		t.Run(string(level), func(t *testing.T) {
			ctx := context.Background()
			url, db := newServer(t)
			isolate(t, ctx, db, "secret", level)
			cli := bindClient(t, ctx, db, url, "secret")
			callJSON(t, ctx, cli, "lab_open", map[string]any{"lab": "hidden-lab", "goal": "the hidden valve"})
			callJSON(t, ctx, cli, "session_start", map[string]any{"project": "demo", "name": "sess/after"})

			_, text := callErr(t, ctx, cli, "trial_record", map[string]any{"title": "an open trial"})
			require.NotContains(t, text, "hidden", "a trial that names no lab")
			_, text = callErr(t, ctx, cli, "trial_record", map[string]any{"title": "another", "lab": "hidden-lab"})
			require.NotContains(t, text, "the hidden valve", "a trial in a lab of that name")
			_, text = callErr(t, ctx, cli, "lab_open", map[string]any{"lab": "hidden-lab"})
			require.NotContains(t, text, "the hidden valve", "the lab opened again")
		})
		t.Run(string(level)+", two labs", func(t *testing.T) {
			ctx := context.Background()
			url, db := newServer(t)
			isolate(t, ctx, db, "secret", level)
			cli := bindClient(t, ctx, db, url, "secret")
			callJSON(t, ctx, cli, "lab_open", map[string]any{"lab": "hidden-lab"})
			callJSON(t, ctx, cli, "lab_open", map[string]any{"lab": "hidden-lab-2"})
			callJSON(t, ctx, cli, "session_start", map[string]any{"project": "demo", "name": "sess/after"})
			_, text := callErr(t, ctx, cli, "trial_query", map[string]any{})
			require.NotContains(t, text, "hidden")
		})
	}
}

// The memory is kept for whoever may be told of it: back in the fenced project
// the lab is open and its goal waits, and between open projects both follow the
// connection.
func TestLabMemory_WaitsWhereItWasMade(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	isolate(t, ctx, db, "secret", core.IsolationConfidential)
	cli := bindClient(t, ctx, db, url, "secret")
	callJSON(t, ctx, cli, "lab_open", map[string]any{"lab": "valve", "goal": "the hidden valve"})

	// The same name in an open project is a lab of its own.
	callJSON(t, ctx, cli, "session_start", map[string]any{"project": "demo", "name": "sess/open"})
	opened := callJSON(t, ctx, cli, "lab_open", map[string]any{"lab": "valve", "goal": "the garden valve"})
	require.NotContains(t, opened, "previous_goal")
	trial := callJSON(t, ctx, cli, "trial_record", map[string]any{"title": "an open trial"})
	require.Equal(t, "the garden valve", trial["goal"])

	callJSON(t, ctx, cli, "session_start", map[string]any{"name": "sess/secret"})
	trial = callJSON(t, ctx, cli, "trial_record", map[string]any{"title": "a hidden trial"})
	require.Equal(t, "valve", trial["lab"])
	require.Equal(t, "the hidden valve", trial["goal"])
	require.Equal(t, "secret", trial["project"])

	free := bindClient(t, ctx, db, url, "demo2")
	callJSON(t, ctx, free, "lab_open", map[string]any{"lab": "gate", "goal": "why the gate sticks"})
	callJSON(t, ctx, free, "session_start", map[string]any{"project": "demo3", "name": "sess/free"})
	trial = callJSON(t, ctx, free, "trial_record", map[string]any{"title": "moved on"})
	require.Equal(t, "gate", trial["lab"])
	require.Equal(t, "why the gate sticks", trial["goal"])
	trial = callJSON(t, ctx, free, "trial_record", map[string]any{"title": "once more"})
	require.NotContains(t, trial, "goal", "a goal goes with one trial, whichever scope gave it")
}

// A locked project's labs are behind its lock: a lab_open the lock refuses
// leaves nothing on the connection, and once a lease has ended the answer is
// the lock's, never a lab's name.
func TestLabMemory_StaysBehindTheLock(t *testing.T) {
	r := newLockRig(t)
	r.session("cc/fin", lkFin)
	agent := r.dial(r.socket(lkBridge, lkAgent), true)
	text := r.refused(agent, "lab_open", map[string]any{"lab": "refused-lab", "goal": "the hidden ledger"})
	require.Regexp(t, lkShortID, text)
	pending := r.pending()
	require.Len(t, pending, 1)
	r.approve(pending[0].ID, time.Hour)

	first, _ := r.ok(agent, "lab_open", map[string]any{"lab": "ledger-one", "goal": "the hidden ledger"})
	require.NotContains(t, first, "refused-lab")
	trial, _ := r.ok(agent, "trial_record", map[string]any{"title": "under the lease"})
	require.Contains(t, trial, "ledger-one", "the refused lab was never open")
	r.ok(agent, "lab_open", map[string]any{"lab": "ledger-two", "goal": "the hidden ledger"})

	r.set(r.clock().Add(2 * time.Hour))
	for tool, args := range map[string]map[string]any{"trial_record": {"title": "after the lease"}, "trial_query": {}} {
		text = r.refused(agent, tool, args)
		require.Regexp(t, lkShortID, text, tool)
		require.NotContains(t, text, "ledger-", tool)
	}
	text = r.refused(agent, "trial_record", map[string]any{"title": "elsewhere", "project": lkOps})
	require.NotContains(t, text, "ledger-")
}
