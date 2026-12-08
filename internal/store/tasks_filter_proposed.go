package store

// The Tasks list's proposed group (FF6): the tasks held for the owner's
// approval under the page's filters, plan steps included whatever the steps
// toggle says, as the people's queue is read (TaskFilter.WithOwnerQueue).

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/arctop/seamless/internal/core"
)

// sqlProposedHeld holds for a row of alias held for the owner's approval that
// no other group of the list holds: an open task, or a gate in progress (no
// queue group takes a proposed gate). A proposed step in progress -- an
// approved one whose content changed while it ran -- stays with the steps in
// progress, as TaskCounts counts it, so every unfinished task is in one group.
func sqlProposedHeld(alias string) string {
	return "(" + alias + ".approval_state = 'proposed' AND (" + alias + ".status = 'open' OR (" +
		alias + ".kind = 'gate' AND " + alias + ".status = 'in_progress')))"
}

// FilteredProposedTasks is the list's proposed group (sqlProposedHeld, the
// tasks TaskCounts.Proposed counts) under f widened to the plan steps,
// oldest-created first: what waits for the owner's approval, as TaskPlace's
// taskRankProposed places it.
func FilteredProposedTasks(ctx context.Context, db *sql.DB, f TaskFilter) ([]core.Task, error) {
	rows, err := filteredQueue(ctx, db, sqlProposedHeld("t"), oldestFirst, f.WithOwnerQueue())
	if err != nil {
		return nil, fmt.Errorf("store.FilteredProposedTasks: %w", err)
	}
	return scanTasksWithDeps(ctx, db, rows)
}
