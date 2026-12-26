package store

// The last-seen stamp (plan:console-next, step P4): the moment through which
// the owner has seen the console, moved only when the owner presses Caught up
// there. It is the installation's, not a browser's: every browser and device
// that opens this console reads the same stamp, so "since you caught up" names
// one span everywhere, and the "new" marks on Plans, a project's tab and
// Tasks agree with the Overview's line. One settings key holding a UTC time
// in core.TimeFormat, as the mishaps-reviewed stamp is; no migration. The
// stamp never moves back: a press from a page drawn before the stamp keeps
// the stamp.

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// SettingLastSeen is the settings key of the stamp.
const SettingLastSeen = "console_last_seen_at"

// LastSeen returns the stamp. found is false before the owner first presses
// Caught up; a stored value that is not a time is an error naming it, never a
// quiet zero.
func LastSeen(ctx context.Context, db *sql.DB) (at time.Time, found bool, err error) {
	return lastSeenTx(ctx, db)
}

// lastSeenTx is LastSeen through any executor.
func lastSeenTx(ctx context.Context, q settingsExecutor) (time.Time, bool, error) {
	raw, found, err := getSettingTx(ctx, q, SettingLastSeen)
	if err != nil || !found {
		return time.Time{}, false, err
	}
	at, err := core.ParseTime(raw)
	if err != nil || at.IsZero() {
		return time.Time{}, false, fmt.Errorf("store.LastSeen: stored %s %q is not a time", SettingLastSeen, raw)
	}
	return at, true, nil
}

// LastSeenMark is what a MarkLastSeen did: the stamp in force afterwards,
// whether this call moved it, and the stamp it replaced (HadPrevious false
// when there was none, or when the stored value was not a time).
type LastSeenMark struct {
	At          time.Time
	Moved       bool
	Previous    time.Time
	HadPrevious bool
}

// MarkLastSeen moves the stamp to through, unless the stamp is already at or
// past it. The read and the write share one transaction, so two presses
// cannot leave the older of their two moments. A stored value that is not a
// time is replaced.
func MarkLastSeen(ctx context.Context, db *sql.DB, through time.Time) (LastSeenMark, error) {
	const op = "store.MarkLastSeen"
	if through.IsZero() {
		return LastSeenMark{}, fmt.Errorf("%s: no moment to mark", op)
	}
	through = through.UTC()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return LastSeenMark{}, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }() // no-op after Commit

	prev, found, rerr := lastSeenTx(ctx, tx)
	found = found && rerr == nil
	if found && !prev.Before(through) {
		return LastSeenMark{At: prev, Previous: prev, HadPrevious: true}, nil
	}
	if err := setSettingTx(ctx, tx, SettingLastSeen, core.FormatTime(through)); err != nil {
		return LastSeenMark{}, fmt.Errorf("%s: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return LastSeenMark{}, fmt.Errorf("%s: commit: %w", op, err)
	}
	return LastSeenMark{At: through, Moved: true, Previous: prev, HadPrevious: found}, nil
}

// GateMove is a task's last gate change in a span, with the gate as the
// task's row holds it now: Move is what the task.transition recorded (set,
// cleared or removed), Who the gate's who, and Open whether it still holds
// the task.
type GateMove struct {
	TaskID string
	Move   string
	Who    string
	Open   bool
}

// The gate changes a task.transition records in its payload's gate field.
const (
	GateMoveSet     = "set"
	GateMoveCleared = "cleared"
	GateMoveRemoved = "removed"
)

// GateMovesBetween returns each task's last gate change recorded in
// [from, to), by task id. It reads the handle it is given: on the console's
// filtered one a locked project's tasks, and the events about them, are
// absent. A task the handle no longer holds is left out.
func GateMovesBetween(ctx context.Context, db *sql.DB, from, to time.Time) (map[string]GateMove, error) {
	out := map[string]GateMove{}
	if !from.Before(to) {
		return out, nil
	}
	// Oldest first, so the last row of a task is its last change.
	rows, err := db.QueryContext(ctx, `
		SELECT e.item_id, json_extract(e.payload, '$.gate'), t.gate_who, t.gate_who <> '' AND t.gate_cleared_at IS NULL
		FROM events e JOIN tasks t ON t.id = e.item_id
		WHERE e.kind = ? AND e.ts >= ? AND e.ts < ? AND json_type(e.payload, '$.gate') = 'text'
		ORDER BY e.ts, e.id`,
		string(core.EventTaskTransition), core.FormatTime(from), core.FormatTime(to))
	if err != nil {
		return nil, fmt.Errorf("store.GateMovesBetween: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var m GateMove
		if err := rows.Scan(&m.TaskID, &m.Move, &m.Who, &m.Open); err != nil {
			return nil, fmt.Errorf("store.GateMovesBetween: scan: %w", err)
		}
		out[m.TaskID] = m
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.GateMovesBetween: %w", err)
	}
	return out, nil
}
