package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// needRow is a need.began row of the event log.
type needRow struct {
	row     int64
	id      string
	at      time.Time
	project string
	item    string
}

const needCols = `e.rowid, e.id, e.ts, e.project_slug, e.item_id`

// A unary plus keeps a column out of the choice of index: the signals, which
// are few, are read through (kind, ts) and never as the whole log after a
// cursor, and what an item or a thing went through is read through
// (item_id, ts) and never as every task's transitions.

// signalsAfter reads the signals after row, in the order they were recorded.
func signalsAfter(ctx context.Context, db *sql.DB, row int64, limit int) ([]needRow, error) {
	return readNeeds(ctx, db, `SELECT `+needCols+` FROM events e
		WHERE e.kind = ? AND +e.rowid > ? ORDER BY +e.rowid LIMIT ?`,
		string(core.EventNeedBegan), row, limit)
}

// openRows reads the signals up to row upTo whose items still wait, as the log
// has it: the item's newest row began.
func openRows(ctx context.Context, db *sql.DB, upTo int64) ([]needRow, error) {
	return readNeeds(ctx, db, `SELECT `+needCols+` FROM events e
		WHERE e.kind = ? AND +e.rowid <= ?
		  AND NOT EXISTS (SELECT 1 FROM events l WHERE l.item_id = e.item_id AND +l.kind IN (?, ?) AND +l.rowid > e.rowid)
		ORDER BY +e.rowid`,
		string(core.EventNeedBegan), upTo, string(core.EventNeedBegan), string(core.EventNeedEnded))
}

func readNeeds(ctx context.Context, db *sql.DB, q string, args ...any) ([]needRow, error) {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("read signals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []needRow
	for rows.Next() {
		var r needRow
		var ts string
		if err := rows.Scan(&r.row, &r.id, &ts, &r.project, &r.item); err != nil {
			return nil, fmt.Errorf("read signals: scan: %w", err)
		}
		if r.at, err = core.ParseTime(ts); err != nil {
			return nil, fmt.Errorf("read signals: ts: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read signals: %w", err)
	}
	return out, nil
}

// signalRow is the row of the signal id names, 0 when none has it.
func signalRow(ctx context.Context, db *sql.DB, id string) (int64, error) {
	var row int64
	err := db.QueryRowContext(ctx, `SELECT rowid FROM events WHERE id = ? AND kind = ?`,
		id, string(core.EventNeedBegan)).Scan(&row)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("read cursor: %w", err)
	}
	return row, nil
}

// newestSignal is the newest signal's row and id, zero when there is none.
func newestSignal(ctx context.Context, db *sql.DB) (row int64, id string, err error) {
	err = db.QueryRowContext(ctx, `SELECT rowid, id FROM events WHERE kind = ? ORDER BY +rowid DESC LIMIT 1`,
		string(core.EventNeedBegan)).Scan(&row, &id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, "", fmt.Errorf("read newest signal: %w", err)
	}
	return row, id, nil
}

// settling are the kinds of event that can end a wait (endsWait).
var settling = []core.EventKind{core.EventTaskTransition, core.EventTaskApproved, core.EventPlanCaptured, core.EventPlanApproved}

// settlement is an event about a thing that waits: what endsWait reads of it.
type settlement struct {
	row       int64
	kind      core.EventKind
	thing     string
	to        string // task.transition: the status after
	gate      string // task.transition: set, cleared or removed
	claimedBy string // task.transition: the session a claim is for
}

// settlementsAfter reads the settling events after row about things.
func settlementsAfter(ctx context.Context, db *sql.DB, things []string, row int64) ([]settlement, error) {
	list, err := json.Marshal(things)
	if err != nil {
		return nil, fmt.Errorf("read settlements: %w", err)
	}
	args := []any{string(list)}
	marks := slices.Repeat([]byte("?,"), len(settling))
	for _, k := range settling {
		args = append(args, string(k))
	}
	rows, err := db.QueryContext(ctx, `SELECT e.rowid, e.kind, e.item_id, COALESCE(json_extract(e.payload, '$.to'), ''),
		       COALESCE(json_extract(e.payload, '$.gate'), ''), COALESCE(json_extract(e.payload, '$.claimed_by'), '')
		  FROM events e
		 WHERE e.item_id IN (SELECT value FROM json_each(?)) AND +e.kind IN (`+string(marks[:len(marks)-1])+`) AND +e.rowid > ?
		 ORDER BY +e.rowid`, append(args, row)...)
	if err != nil {
		return nil, fmt.Errorf("read settlements: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []settlement
	for rows.Next() {
		var s settlement
		var kind string
		if err := rows.Scan(&s.row, &kind, &s.thing, &s.to, &s.gate, &s.claimedBy); err != nil {
			return nil, fmt.Errorf("read settlements: scan: %w", err)
		}
		s.kind = core.EventKind(kind)
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read settlements: %w", err)
	}
	return out, nil
}
