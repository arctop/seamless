package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// HookFailures is what the hook.error events since a moment say about the hook
// calls behind them.
type HookFailures struct {
	// Calls is how many hook calls failed. One call that runs out of time fails
	// at every step it still makes, each an event of its own, and counts once.
	// An event from before events named their call counts as one.
	Calls int
	// ByHook is Calls by the hook's name ("session-start"), "" for the events
	// that name none.
	ByHook map[string]int
	// LatestID and LatestAt are the newest event's, zero when Calls is 0.
	LatestID string
	LatestAt time.Time
}

// hookFailedSQL matches the hook.error events that are failures: a step left
// out on purpose for an agent on another computer (stage remote-host-skip,
// RemoteSkipsSince) is recorded as one too, and is none.
const hookFailedSQL = `kind = ? AND ts >= ?
	AND COALESCE(json_extract(CASE WHEN json_valid(payload) THEN payload ELSE '{}' END, '$.stage'), '') <> 'remote-host-skip'`

// HookFailuresSince counts the hook calls that failed at or after since.
func HookFailuresSince(ctx context.Context, db *sql.DB, since time.Time) (HookFailures, error) {
	const op = "store.HookFailuresSince"
	db = walkHandle(db)
	out := HookFailures{ByHook: map[string]int{}}
	args := []any{string(core.EventHookError), core.FormatTime(since.UTC())}
	err := eachRow(ctx, db, `SELECT hook, COUNT(DISTINCT call) FROM (
			SELECT COALESCE(json_extract(p, '$.hook'), '') AS hook, COALESCE(json_extract(p, '$.call'), id) AS call
			  FROM (SELECT id, CASE WHEN json_valid(payload) THEN payload ELSE '{}' END AS p FROM events WHERE `+hookFailedSQL+`))
		GROUP BY hook`, args, func(rows *sql.Rows) error {
		var hook string
		var n int
		if err := rows.Scan(&hook, &n); err != nil {
			return err
		}
		out.ByHook[hook] = n
		out.Calls += n
		return nil
	})
	if err != nil {
		return HookFailures{}, fmt.Errorf("%s: %w", op, err)
	}
	if out.Calls == 0 {
		return out, nil
	}
	var at string
	err = db.QueryRowContext(ctx, `SELECT id, ts FROM events WHERE `+hookFailedSQL+` ORDER BY ts DESC, id DESC LIMIT 1`, args...).
		Scan(&out.LatestID, &at)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return HookFailures{}, fmt.Errorf("%s: latest: %w", op, err)
	}
	if err == nil {
		if out.LatestAt, err = core.ParseTime(at); err != nil {
			return HookFailures{}, fmt.Errorf("%s: latest: %w", op, err)
		}
	}
	return out, nil
}
