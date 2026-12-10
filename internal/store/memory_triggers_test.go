package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// memory_triggers (migration 062, the tool_rules feature): the mirror holds
// exactly what it was last given per memory, the scope read returns the
// applied triggers of active memories in the scopes it is asked about only,
// and the problems, counts and match counts read the same rows.

func TestMemoryTriggers_MirrorScopeProblemsCounts(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	const stamp = "2026-12-05T09:00:00Z"
	insertMemory(t, db, "01OPS", "gotcha", "ops-rule", "ops", "example-ops", "b", stamp, "")
	insertMemory(t, db, "01FIN", "constraint", "fin-rule", "fin", "example-finance", "b", stamp, "")
	insertMemory(t, db, "01GLB", "gotcha", "global-rule", "global", "", "b", stamp, "")
	insertMemory(t, db, "01OLD", "gotcha", "old-rule", "old", "example-ops", "b", stamp, stamp)

	mirror := func(id string, rows ...TriggerRow) {
		t.Helper()
		require.NoError(t, MirrorMemoryTriggers(ctx, db, id, rows))
	}
	mirror("01OPS",
		TriggerRow{Position: 0, Tool: "Bash", Command: `git\s+push`, Mode: "warn"},
		TriggerRow{Position: 1, Tool: "Edit", Command: "x", Mode: "", Problem: `triggers[1].tool: unknown tool "Edit"`})
	mirror("01FIN", TriggerRow{Position: 0, Tool: "Bash", Command: "deploy", Mode: "refuse"})
	mirror("01GLB", TriggerRow{Position: 0, Tool: "Bash", Command: `rm\s+-rf`, Mode: "warn"})
	mirror("01OLD", TriggerRow{Position: 0, Tool: "Bash", Command: "old", Mode: "warn"})

	// A second mirror replaces the first: no row of the old set is left.
	mirror("01GLB", TriggerRow{Position: 0, Tool: "Bash", Command: `rm\s+-r`, Mode: "warn"})
	rows, err := MemoryTriggerRows(ctx, db, "01GLB")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, `rm\s+-r`, rows[0].Command)

	// The scope read: applied triggers of active memories in the given scopes.
	got, err := ActiveTriggersForScopes(ctx, db, []string{"example-ops", ""})
	require.NoError(t, err)
	var ids []string
	for _, st := range got {
		ids = append(ids, st.MemoryID+"/"+st.Command)
	}
	require.ElementsMatch(t, []string{`01OPS/git\s+push`, `01GLB/rm\s+-r`}, ids,
		"not the skipped entry, not the archived memory, not another project's")
	none, err := ActiveTriggersForScopes(ctx, db, nil)
	require.NoError(t, err)
	require.Empty(t, none)

	problems, err := MemoryTriggerProblems(ctx, db)
	require.NoError(t, err)
	require.Len(t, problems, 1)
	require.Equal(t, "ops-rule", problems[0].Name)
	require.True(t, problems[0].Active)

	counts, err := CountMemoryTriggers(ctx, db)
	require.NoError(t, err)
	require.Equal(t, TriggerCounts{Triggers: 3, Memories: 3}, counts, "ops, fin, global: applied and active only")

	// Forget drops a memory's rows.
	require.NoError(t, ForgetMemoryTriggers(ctx, db, "01OPS"))
	rows, err = MemoryTriggerRows(ctx, db, "01OPS")
	require.NoError(t, err)
	require.Empty(t, rows)
	require.Error(t, MirrorMemoryTriggers(ctx, db, "", nil), "a row needs its memory")
}

func TestRuleMatchCount_CountsTheMemorysEvents(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	for i, item := range []string{"01M1", "01M1", "01M2"} {
		_, err := db.ExecContext(ctx, `INSERT INTO events (id, ts, kind, item_id, payload) VALUES (?, ?, ?, ?, '{}')`,
			"01EV"+string(rune('A'+i)), "2026-12-05T09:00:00Z", string(core.EventRuleMatched), item)
		require.NoError(t, err)
	}
	_, err := db.ExecContext(ctx, `INSERT INTO events (id, ts, kind, item_id, payload) VALUES ('01EVZ', ?, 'memory.read', '01M1', '{}')`,
		"2026-12-05T09:00:00Z")
	require.NoError(t, err)
	n, err := RuleMatchCount(ctx, db, "01M1")
	require.NoError(t, err)
	require.Equal(t, 2, n)
}

// A rule shown at a command is exposure, not demand: the pre-tool-use hook's
// injections carry no utility weight (constraint closed-loop-utility-signal-contract).
func TestInjectedUtilityWeight_PreToolUseIsExposure(t *testing.T) {
	w, class := injectedUtilityWeight(injectedPayload{Hook: "pre-tool-use"})
	require.Zero(t, w)
	require.Empty(t, class)
	w, _ = injectedUtilityWeight(injectedPayload{Hook: "user-prompt-submit"})
	require.Positive(t, w, "the control: a prompt's recall is demand")
}

// Each read of the mirror carries an entry's message (migration 069): the
// item page's rows, the scope read the matcher compiles, and doctor's
// problems.
func TestMemoryTriggers_MessageReadsBack(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	const stamp = "2026-12-05T09:00:00Z"
	insertMemory(t, db, "01OPS", "gotcha", "ops-rule", "ops", "example-ops", "b", stamp, "")
	require.NoError(t, MirrorMemoryTriggers(ctx, db, "01OPS", []TriggerRow{
		{Position: 0, Tool: "Bash", Command: `git\s+push`, Mode: "warn", Message: "push through the release script"},
		{Position: 1, Tool: "Bash", Command: "x", Mode: "warn", Message: "a\nb", Problem: "triggers[1].message: one line: no line break"},
	}))

	rows, err := MemoryTriggerRows(ctx, db, "01OPS")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "push through the release script", rows[0].Message)
	require.Equal(t, "a\nb", rows[1].Message)

	active, err := ActiveTriggersForScopes(ctx, db, []string{"example-ops"})
	require.NoError(t, err)
	require.Len(t, active, 1)
	require.Equal(t, "push through the release script", active[0].Message)

	problems, err := MemoryTriggerProblems(ctx, db)
	require.NoError(t, err)
	require.Len(t, problems, 1)
	require.Equal(t, "a\nb", problems[0].Message)
}
