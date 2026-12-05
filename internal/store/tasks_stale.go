// Stale tasks: the gardener's stale-task pass reads its candidates here.
package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// StaleTasks returns the ready steps nobody has touched since cutoff, across
// every project, oldest touched first (ties by id): open, ready (sqlReady: no
// unfinished blocker and no open gate, which also leaves out every gate), not
// a favorite, and updated_at at or before cutoff. Plan steps are candidates
// like any other task. Every status or claim write bumps updated_at (only a
// favorite flip does not), so an unchanged updated_at also says nobody
// claimed, released or reopened the task since.
func StaleTasks(ctx context.Context, db *sql.DB, cutoff time.Time) ([]core.Task, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT `+prefixCols("t", taskCols)+` FROM tasks t
		 WHERE `+sqlReady("t")+`
		   AND t.favorite = 0
		   AND t.updated_at <= ?
		 ORDER BY t.updated_at ASC, t.id ASC`, core.FormatTime(cutoff))
	if err != nil {
		return nil, fmt.Errorf("store.StaleTasks: %w", err)
	}
	return scanTasksWithDeps(ctx, db, rows)
}
