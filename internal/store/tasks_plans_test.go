package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// TestPlanRollupsForProject_KeepsCompletePlansActivePlansDrops pins the one
// difference between the two rollup views: the console needs the finished plans
// (it renders them as a collapsed group), the briefing contract does not.
func TestPlanRollupsForProject_KeepsCompletePlansActivePlansDrops(t *testing.T) {
	db := newTaskDB(t)
	ctx := context.Background()
	now := time.Date(2026, 7, 11, 9, 0, 0, 0, time.UTC)

	seed := func(plan, title string, status core.TaskStatus, at time.Time) {
		t.Helper()
		id, err := core.NewID()
		require.NoError(t, err)
		require.NoError(t, CreateTask(ctx, db, core.Task{
			ID: id, ProjectSlug: "demo", Title: title, Status: status,
			PlanSlug: plan, CreatedAt: at, UpdatedAt: at,
		}))
	}
	// "shipped" is fully closed; "running" still has an open step.
	seed("shipped", "wire it up", core.TaskDone, now.Add(-2*time.Hour))
	seed("shipped", "ship it", core.TaskDropped, now.Add(-time.Hour))
	seed("running", "keep going", core.TaskOpen, now)

	all, err := PlanRollupsForProject(ctx, db, "demo")
	require.NoError(t, err)
	bySlug := map[string]PlanRollup{}
	for _, p := range all {
		bySlug[p.Slug] = p
	}
	require.Len(t, all, 2, "the full set carries every plan")
	require.Equal(t, 2, bySlug["shipped"].Total)
	require.Equal(t, 2, bySlug["shipped"].Done, "dropped counts as closed")
	require.False(t, bySlug["shipped"].LastActivity.IsZero())

	active, err := ActivePlans(ctx, db, "demo")
	require.NoError(t, err)
	require.Len(t, active, 1, "ActivePlans still drops the complete plan")
	require.Equal(t, "running", active[0].Slug)
	require.Equal(t, 1, active[0].Claimable, "an unblocked open step is claimable")
}

// TestPlanRollupsForProject_EmptyProject keeps the no-plans case a nil slice
// rather than an error, so the console can range over it directly.
func TestPlanRollupsForProject_EmptyProject(t *testing.T) {
	db := newTaskDB(t)
	rollups, err := PlanRollupsForProject(context.Background(), db, "nobody")
	require.NoError(t, err)
	require.Empty(t, rollups)
}

// TestPlanRollup_AtFinishLine pins the qualification both momentum surfaces
// derive from: integer math against PlanFinishLinePct, complete plans excluded.
func TestPlanRollup_AtFinishLine(t *testing.T) {
	for _, tc := range []struct {
		done, total int
		want        bool
	}{
		{4, 5, true},  // exactly 80%
		{8, 9, true},  // the "one step from shipped" shape
		{3, 4, false}, // 75% is under the line, never rounded up
		{1, 2, false}, // small plans do not qualify early
		{5, 5, false}, // complete is shipped, not at the finish line
		{0, 0, false}, // no steps, no line
		{9, 10, true},
	} {
		p := PlanRollup{Done: tc.done, Total: tc.total}
		require.Equal(t, tc.want, p.AtFinishLine(), "%d/%d", tc.done, tc.total)
	}
	require.Equal(t, "one step from shipped", PlanRollup{Done: 8, Total: 9}.FinishLinePhrase())
	require.Equal(t, "2 steps from shipped", PlanRollup{Done: 8, Total: 10}.FinishLinePhrase())
}

// A slug's steps name their projects once each, and the dropped steps are
// counted per plan, keyed by project and slug: one slug in two projects is
// two plans (plan:console-ux-pass UX 07).
func TestPvbPlanStepProjectsAndDroppedCounts(t *testing.T) {
	db := newTaskDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	seed := func(project, plan string, status core.TaskStatus) {
		t.Helper()
		id, err := core.NewID()
		require.NoError(t, err)
		require.NoError(t, CreateTask(ctx, db, core.Task{
			ID: id, ProjectSlug: project, Title: "step", Status: status,
			PlanSlug: plan, CreatedAt: now, UpdatedAt: now,
		}))
	}
	seed("example-web", "shared", core.TaskOpen)
	seed("example-ops", "shared", core.TaskDropped)
	seed("example-ops", "shared", core.TaskDone)
	seed("example-ops", "shared", core.TaskDropped)
	seed("", "shared", core.TaskOpen)
	seed("example-ops", "other", core.TaskDone)
	seed("example-ops", "", core.TaskDropped) // off-plan: no plan's drop

	projects, err := PlanStepProjects(ctx, db, "shared")
	require.NoError(t, err)
	require.Equal(t, []string{"", "example-ops", "example-web"}, projects)
	none, err := PlanStepProjects(ctx, db, "no-such-plan")
	require.NoError(t, err)
	require.Empty(t, none)
	offPlan, err := PlanStepProjects(ctx, db, "")
	require.NoError(t, err)
	require.Empty(t, offPlan, "the empty slug is no plan")

	dropped, err := PlanDroppedCounts(ctx, db)
	require.NoError(t, err)
	require.Equal(t, map[PlanRef]int{{Project: "example-ops", Slug: "shared"}: 2}, dropped)
}
