package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// StaleTasks reads the ready steps touched at or before the cutoff, across
// projects, oldest touched first: never a gate, a gated, blocked, claimed,
// closed or starred task, and never one touched after the cutoff.
func TestWgStaleTasks(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	cutoff := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	mk := func(project, title string, at time.Time, mods ...func(*core.Task)) core.Task {
		t.Helper()
		id, err := core.NewID()
		require.NoError(t, err)
		tk := core.Task{ID: id, ProjectSlug: project, Title: title, Status: core.TaskOpen, CreatedAt: at, UpdatedAt: at}
		for _, m := range mods {
			m(&tk)
		}
		require.NoError(t, CreateTask(ctx, db, tk))
		return tk
	}
	older := mk("example-app", "older", cutoff.Add(-48*time.Hour))
	atCutoff := mk("example-ops", "at the cutoff", cutoff)
	plan := mk("example-ops", "a plan step", cutoff.Add(-24*time.Hour), func(tk *core.Task) { tk.PlanSlug = "rollout" })
	mk("example-ops", "after the cutoff", cutoff.Add(time.Nanosecond))
	gate := mk("example-ops", "a gate", cutoff.Add(-72*time.Hour), func(tk *core.Task) {
		tk.Kind, tk.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "decide"}
	})
	mk("example-ops", "behind the gate", cutoff.Add(-72*time.Hour), func(tk *core.Task) { tk.DependsOn = []string{gate.ID} })
	mk("example-ops", "own gate", cutoff.Add(-72*time.Hour), func(tk *core.Task) { tk.Gate = core.TaskGate{Who: "owner", What: "decide"} })
	mk("example-ops", "blocked", cutoff.Add(-72*time.Hour), func(tk *core.Task) { tk.DependsOn = []string{atCutoff.ID} })
	mk("example-ops", "in progress", cutoff.Add(-72*time.Hour), func(tk *core.Task) { tk.Status = core.TaskInProgress })
	closed := cutoff.Add(-72 * time.Hour)
	mk("example-ops", "dropped", closed, func(tk *core.Task) { tk.Status, tk.ClosedAt = core.TaskDropped, &closed })
	starred := mk("example-ops", "starred", cutoff.Add(-72*time.Hour))
	require.NoError(t, SetTaskFavorite(ctx, db, starred.ID, true))

	got, err := StaleTasks(ctx, db, cutoff)
	require.NoError(t, err)
	var titles []string
	for _, tk := range got {
		titles = append(titles, tk.Title)
	}
	require.Equal(t, []string{older.Title, plan.Title, atCutoff.Title}, titles, "oldest touched first")
	require.Equal(t, "rollout", got[1].PlanSlug)
}
