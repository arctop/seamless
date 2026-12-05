package store

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// The shared stalled rule: unfinished steps, none held by a live claim, and
// nothing moved for longer than the threshold. The boundary is strict --
// exactly the threshold ago is still moving -- and days counts whole days.
func TestWgPlanStalled(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	week := 7 * 24 * time.Hour
	for _, tc := range []struct {
		name       string
		last       time.Time
		open, held int
		after      time.Duration
		stalled    bool
		days       int
	}{
		{"idle past the threshold", now.Add(-8*24*time.Hour - time.Hour), 1, 0, week, true, 8},
		{"exactly the threshold is still moving", now.Add(-week), 1, 0, week, false, 0},
		{"a nanosecond past it stalls", now.Add(-week - time.Nanosecond), 1, 0, week, true, 7},
		{"nothing open", now.Add(-90 * 24 * time.Hour), 0, 0, week, false, 0},
		{"a live claim holds a step", now.Add(-90 * 24 * time.Hour), 2, 1, week, false, 0},
		{"no activity known", time.Time{}, 1, 0, week, false, 0},
		{"the gardener's thirty days", now.Add(-31 * 24 * time.Hour), 3, 0, 30 * 24 * time.Hour, true, 31},
		{"inside the gardener's thirty days", now.Add(-29 * 24 * time.Hour), 3, 0, 30 * 24 * time.Hour, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stalled, days := PlanStalled(tc.last, now, tc.open, tc.held, tc.after)
			require.Equal(t, tc.stalled, stalled)
			require.Equal(t, tc.days, days)
		})
	}
}

// wgPlanTask creates one task of plan slug in example-ops.
func wgPlanTask(t *testing.T, db *sql.DB, slug, title string, status core.TaskStatus, mods ...func(*core.Task)) core.Task {
	t.Helper()
	now := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	id, err := core.NewID()
	require.NoError(t, err)
	tk := core.Task{ID: id, ProjectSlug: "example-ops", Title: title, Status: status, PlanSlug: slug, CreatedAt: now, UpdatedAt: now}
	if status.Closed() {
		tk.ClosedAt = &now
	}
	for _, m := range mods {
		m(&tk)
	}
	require.NoError(t, CreateTask(context.Background(), db, tk))
	return tk
}

// A plan waits on people when an unfinished task of it is a gate, has its own
// gate open, or depends on an unfinished gate anywhere; a gate cleared, or a
// gate in front of a closed step, holds nothing.
func TestWgPlanWaitsOnPeople(t *testing.T) {
	ctx := context.Background()
	gate := func(who, what string) func(*core.Task) {
		return func(tk *core.Task) { tk.Kind, tk.Gate = core.TaskKindGate, core.TaskGate{Who: who, What: what} }
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, db *sql.DB)
		waits bool
	}{
		{"plain open steps", func(t *testing.T, db *sql.DB) {
			wgPlanTask(t, db, "p", "a", core.TaskOpen)
			wgPlanTask(t, db, "p", "b", core.TaskInProgress)
		}, false},
		{"a gate of the plan", func(t *testing.T, db *sql.DB) {
			wgPlanTask(t, db, "p", "a", core.TaskOpen)
			wgPlanTask(t, db, "p", "sign-off", core.TaskOpen, gate("owner", "sign off"))
		}, true},
		{"a step's own gate", func(t *testing.T, db *sql.DB) {
			wgPlanTask(t, db, "p", "a", core.TaskOpen, func(tk *core.Task) { tk.Gate = core.TaskGate{Who: "legal", What: "review"} })
		}, true},
		{"an in-progress step behind a gate elsewhere", func(t *testing.T, db *sql.DB) {
			g := wgPlanTask(t, db, "", "vendor", core.TaskOpen, gate("vendor", "quote"))
			wgPlanTask(t, db, "p", "a", core.TaskInProgress, func(tk *core.Task) { tk.DependsOn = []string{g.ID} })
		}, true},
		{"a closed gate holds nothing", func(t *testing.T, db *sql.DB) {
			g := wgPlanTask(t, db, "", "vendor", core.TaskDone, gate("vendor", "quote"))
			wgPlanTask(t, db, "p", "a", core.TaskOpen, func(tk *core.Task) { tk.DependsOn = []string{g.ID} })
		}, false},
		{"a gate in front of a closed step holds nothing", func(t *testing.T, db *sql.DB) {
			g := wgPlanTask(t, db, "", "vendor", core.TaskOpen, gate("vendor", "quote"))
			wgPlanTask(t, db, "p", "a", core.TaskDone, func(tk *core.Task) { tk.DependsOn = []string{g.ID} })
			wgPlanTask(t, db, "p", "b", core.TaskOpen)
		}, false},
		{"another plan's gate is that plan's", func(t *testing.T, db *sql.DB) {
			wgPlanTask(t, db, "p", "a", core.TaskOpen)
			wgPlanTask(t, db, "q", "sign-off", core.TaskOpen, gate("owner", "sign off"))
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openTestDB(t)
			tc.setup(t, db)
			waits, err := PlanWaitsOnPeople(ctx, db, "example-ops", "p")
			require.NoError(t, err)
			require.Equal(t, tc.waits, waits)
		})
	}
}
