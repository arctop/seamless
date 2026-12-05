// The stalled-plan rule: one predicate the console's plan boards and the
// gardener's stalled-plan pass share, each with its own threshold.
package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// PlanStalled reports whether a plan has stalled as of now: it has unfinished
// steps (open counts them: open or in progress), none held by a live claim
// (held counts the steps core.Task.ClaimLive holds, the only held-claim rule),
// and nothing in it moved for longer than after (last is the plan's
// LastActivity, the newest updated_at across its steps). days is for how
// long, in whole days.
//
// The boundary is strict: a plan whose last activity is exactly after ago is
// still moving. A live claim's heartbeat bumps its step's updated_at, so a
// held plan is moving anyway; held makes that hold between heartbeats too.
//
// The rule is shared, the threshold is not: the console's boards ask it with
// their 7-day display threshold, the gardener's stalled-plan pass with
// gardener.stalled_plan_days. An open gate is outside it: the boards read a
// plan that waits on people as needing the owner before they read it as
// stalled, and the gardener never proposes settling one (PlanWaitsOnPeople).
func PlanStalled(last, now time.Time, open, held int, after time.Duration) (stalled bool, days int) {
	if open <= 0 || held > 0 || last.IsZero() || now.Sub(last) <= after {
		return false, 0
	}
	return true, int(now.Sub(last) / (24 * time.Hour))
}

// PlanWaitsOnPeople reports whether an unfinished task of the plan (project,
// slug) waits on people: a gate of the plan still open or in progress, a step
// whose own gate is open, or an unfinished task an unfinished gate blocks,
// wherever that gate lives. It is the plan's share of the Tasks page's people
// rails (sqlGates, sqlGated), widened to in-progress tasks, which the plan
// boards also word as waiting. A plan that waits on people is not stalled:
// it waits on a decision, and the gardener never settles one.
func PlanWaitsOnPeople(ctx context.Context, db *sql.DB, project, slug string) (bool, error) {
	var waits bool
	err := db.QueryRowContext(ctx, `
		SELECT EXISTS (
		  SELECT 1 FROM tasks t
		   WHERE t.project_slug = ? AND t.plan_slug = ? AND t.plan_slug <> ''
		     AND t.status IN ('open','in_progress')
		     AND (`+sqlHeldByGate("t")+` OR `+sqlOpenBlocker("t", true)+`))`,
		project, slug).Scan(&waits)
	if err != nil {
		return false, fmt.Errorf("store.PlanWaitsOnPeople: %w", err)
	}
	return waits, nil
}
