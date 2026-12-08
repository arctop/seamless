package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// FF6: the Tasks list's proposed group is what TaskCounts.Proposed counts --
// the open proposed tasks and a proposed gate in progress, plan steps
// included whatever the steps toggle says -- and a proposed step in progress
// stays with the steps in progress, so every unfinished task is in one group.
func TestFF6FilteredProposedTasks_AgreesWithTaskCounts(t *testing.T) {
	db := newTaskDB(t)
	ctx := context.Background()
	open := taTask(t, db, "demo", "proposed off-plan", core.TaskApprovalProposed, 1)
	step, err := core.NewID()
	require.NoError(t, err)
	require.NoError(t, CreateTask(ctx, db, core.Task{ID: step, ProjectSlug: "demo", PlanSlug: "demo-plan", Title: "proposed step",
		Status: core.TaskOpen, Approval: core.TaskApproval{State: core.TaskApprovalProposed},
		CreatedAt: taNow.Add(2 * time.Minute), UpdatedAt: taNow.Add(2 * time.Minute)}))
	taTask(t, db, "demo", "native", core.TaskApprovalNative, 3)
	taTask(t, db, "other", "proposed elsewhere", core.TaskApprovalProposed, 4)
	running := taTask(t, db, "demo", "running", core.TaskApprovalProposed, 5)
	taApprove(t, db, running)
	_, err = ClaimTask(ctx, db, running, "01HOLDER", time.Hour, taNow)
	require.NoError(t, err)
	title := "rewritten while it runs"
	res, err := UpdateTaskDetailed(ctx, db, running, TaskPatch{Title: &title}, "01HOLDER", taNow)
	require.NoError(t, err)
	require.True(t, res.Demoted)

	got, err := FilteredProposedTasks(ctx, db, TaskFilter{ByProject: true, Project: "demo"})
	require.NoError(t, err)
	require.Equal(t, []string{open, step}, taskIDs(got), "the plan step is in whatever the steps toggle says; the running step is not")
	counts, err := TaskCountsByProject(ctx, db, taNow)
	require.NoError(t, err)
	require.Equal(t, len(got), counts["demo"].Proposed)
	require.Equal(t, 1, counts["demo"].InProgress, "the running step counts in progress, once")

	all, err := FilteredProposedTasks(ctx, db, TaskFilter{})
	require.NoError(t, err)
	require.Len(t, all, 3)
	byPlan, err := FilteredProposedTasks(ctx, db, TaskFilter{Plan: "demo-plan"})
	require.NoError(t, err)
	require.Equal(t, []string{step}, taskIDs(byPlan))
	byText, err := FilteredProposedTasks(ctx, db, TaskFilter{Query: "elsewhere"})
	require.NoError(t, err)
	require.Len(t, byText, 1)

	// TaskPlace finds a proposed plan step in the default list, which keeps
	// the other plan steps out.
	place, found, err := TaskPlace(ctx, db, TaskList{}, taNow, step)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, 5, place.Total, "the three proposed tasks, the native ready one and the running step")
	require.Equal(t, 2, place.Pos, "the proposed group comes first here (nothing needs the owner), oldest first")
	require.Equal(t, open, place.Prev.ID)
}
