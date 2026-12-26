package console

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
)

// The work record's reasons read as sentences, each in the owner's words.
func TestWgProposalWhy_WorkRecordReasons(t *testing.T) {
	for reason, want := range map[string]string{
		// stale_tasks.go
		"open and ready, untouched for 61d":                          "It has been ready for anyone to claim, and nobody has touched it in 61 days.",
		"open and ready, untouched for 90d, but 1 commit(s) name it": "Nobody has touched it in 90 days, but 1 commit names it, so the work looks done.",
		"open and ready, untouched for 90d, but 3 commit(s) name it": "Nobody has touched it in 90 days, but 3 commits name it, so the work looks done.",
		// stalled_plans.go
		"11 of 12 steps closed and 1 open, none claimed or waiting on people, nothing moved in 40d": "11 of its 12 steps are closed and 1 is still open, but none is claimed or waits on people, and nothing in it moved in 40 days.",
		"1 of 4 steps closed and 3 open, none claimed or waiting on people, nothing moved in 31d":   "1 of its 4 steps is closed and 3 are still open, but none is claimed or waits on people, and nothing in it moved in 31 days.",
		"a plan note and no steps, no note of the plan updated in 50d":                              "It has a plan note but no steps, and none of its notes changed in 50 days.",
	} {
		require.Equal(t, want, proposalWhy(store.ProposalStaleTask, map[string]any{"reason": reason}, proposalCard{}), reason)
	}
}

// wgSeedWorkRecord files one proposal of each work-record shape.
func wgSeedWorkRecord(t *testing.T, f gtFixture) (drop, done, stalled, empty store.Proposal) {
	t.Helper()
	mk := func(kind string, payload map[string]any) store.Proposal {
		p, err := store.CreateProposal(f.ctx, f.db, kind, payload)
		require.NoError(t, err)
		return p
	}
	drop = mk(store.ProposalStaleTask, map[string]any{
		"key": "stale_task:T1:1", "id": "01M90TASKDROPAAAAAAAAAAAAA", "title": "Rotate the old keys", "project": "example-ops",
		"settle": "drop", "updated_at": "2026-09-01T10:00:00.000000000Z", "idle_days": 91.0,
		"reason": "open and ready, untouched for 91d",
	})
	done = mk(store.ProposalStaleTask, map[string]any{
		"key": "stale_task:T2:1", "id": "01M90TASKDONEAAAAAAAAAAAAA", "title": "Fix the export", "project": "example-ops",
		"plan_slug": "rollout", "settle": "done", "updated_at": "2026-09-02T10:00:00.000000000Z", "idle_days": 90.0,
		"commits": []any{"bbbb00000000 commit: fix the export (01m90taskdoneaaaaaaaaaaaaa)"}, "matched_count": 1.0,
		"repo": "/src/example", "reason": "open and ready, untouched for 90d, but 1 commit(s) name it",
	})
	stalled = mk(store.ProposalSettlePlan, map[string]any{
		"key": "settle_plan:example-ops:rollout:1", "variant": "stalled", "project": "example-ops", "slug": "rollout",
		"title": "Roll out the export", "done": 11.0, "total": 12.0, "idle_days": 40.0,
		"steps":  []any{map[string]any{"id": "01M90STEPAAAAAAAAAAAAAAAAA", "title": "the last step", "status": "open"}},
		"reason": "11 of 12 steps closed and 1 open, none claimed or waiting on people, nothing moved in 40d",
	})
	empty = mk(store.ProposalSettlePlan, map[string]any{
		"key": "settle_plan:example-ops:idea:1", "variant": "empty", "project": "example-ops", "slug": "idea",
		"title": "An idea nobody started", "note": "01M90NOTEAAAAAAAAAAAAAAAAA", "plan_status": "", "done": 0.0, "total": 0.0,
		"idle_days": 50.0, "reason": "a plan note and no steps, no note of the plan updated in 50d",
	})
	return drop, done, stalled, empty
}

// The reader says what each work-record proposal does and to what; the rail
// files a stale task under Task cleanup and a plan settlement under Plan
// settlements, and the Type filter narrows to either.
func TestWgGardenerReader_WorkRecordCards(t *testing.T) {
	f := gtConsole(t)
	drop, done, stalled, empty := wgSeedWorkRecord(t, f)

	reader := getPeek(t, f.mux, "/console/gardener/"+drop.ID+"?reader=1").Body.String()
	require.Contains(t, reader, "Settle a stale task")
	require.Contains(t, reader, `href="/console/tasks/01M90TASKDROPAAAAAAAAAAAAA"`)
	require.Contains(t, reader, "untouched since 2026-09-01")
	require.Contains(t, reader, "Drops the task and adds one line to its body saying why; undo reopens it.")
	require.Contains(t, reader, "It has been ready for anyone to claim, and nobody has touched it in 91 days.")
	require.NotContains(t, reader, "data-confirm=", "undoable: no confirm")

	reader = getPeek(t, f.mux, "/console/gardener/"+done.ID+"?reader=1").Body.String()
	require.Contains(t, reader, "Marks the task done and adds one line")
	require.Contains(t, reader, "Commits whose subject names the task")
	require.Contains(t, reader, "bbbb00000000 commit: fix the export")
	require.Contains(t, reader, "plan <a href=")

	reader = getPeek(t, f.mux, "/console/gardener/"+stalled.ID+"?reader=1").Body.String()
	require.Contains(t, reader, "Settle a stalled plan")
	require.Contains(t, reader, "11 of 12 done")
	require.Contains(t, reader, "Open steps it drops")
	require.Contains(t, reader, `href="/console/tasks/01M90STEPAAAAAAAAAAAAAAAAA"`)
	require.Contains(t, reader, "a drop never counts as shipping the plan")

	reader = getPeek(t, f.mux, "/console/gardener/"+empty.ID+"?reader=1").Body.String()
	require.Contains(t, reader, "Plan with a narrative and no steps")
	require.Contains(t, reader, "Marks the plan note abandoned, which takes the plan off the active board")
	require.NotContains(t, reader, "Open steps it drops")

	page := getPeek(t, f.mux, "/console/gardener").Body.String()
	require.Contains(t, rvGroup(t, page, "stale-task"), "1 stale task</h2>")
	require.Contains(t, rvGroup(t, page, "stale-task"), ">Drop</button>")
	require.Contains(t, rvGroup(t, page, "done-task"), "1 stale task that looks done</h2>")
	require.Contains(t, rvGroup(t, page, "done-task"), ">Mark done</button>")
	require.Contains(t, rvGroup(t, page, "stalled-plan"), ">Settle</button>")
	require.Contains(t, rvGroup(t, page, "empty-plan"), ">Retire</button>")
	require.Less(t, strings.Index(page, `id="rg-stalled-plan"`), strings.Index(page, `id="rg-stale-task"`), "plans, then tasks")

	tasks := getPeek(t, f.mux, "/console/gardener?group=tasks")
	require.Equal(t, http.StatusOK, tasks.Code)
	require.Contains(t, tasks.Body.String(), `id="rg-stale-task"`)
	require.NotContains(t, tasks.Body.String(), `id="rg-empty-plan"`)
	plansOnly := getPeek(t, f.mux, "/console/gardener?group=plans").Body.String()
	require.Contains(t, plansOnly, `id="rg-empty-plan"`)
	require.NotContains(t, plansOnly, `id="rg-stale-task"`)
}

// The one-line summaries name the outcome and the objects.
func TestWgRowSummary_WorkRecord(t *testing.T) {
	title, detail := rowSummary(store.ProposalStaleTask, proposalCard{StaleTask: &staleTaskView{
		Title: "Rotate -- the keys", Project: "", Settle: "drop", IdleDays: 1,
	}})
	require.Equal(t, "Drop stale task", title)
	require.Equal(t, "Rotate: the keys · global · untouched 1 day", detail)
	title, _ = rowSummary(store.ProposalStaleTask, proposalCard{StaleTask: &staleTaskView{Settle: "done"}})
	require.Equal(t, "Mark stale task done", title)

	title, detail = rowSummary(store.ProposalSettlePlan, proposalCard{SettlePlan: &settlePlanView{
		Variant: "stalled", Title: "Roll out", Done: 11, Total: 12, Steps: []settleStepView{{ID: "a"}},
	}})
	require.Equal(t, "Drop stalled plan's open steps", title)
	require.Equal(t, "Roll out · 11 of 12 done · 1 open step", detail)
	title, detail = rowSummary(store.ProposalSettlePlan, proposalCard{SettlePlan: &settlePlanView{
		Variant: "empty", Title: "An idea", Project: "example-ops",
	}})
	require.Equal(t, "Retire empty plan", title)
	require.Equal(t, "An idea · example-ops", detail)
}
