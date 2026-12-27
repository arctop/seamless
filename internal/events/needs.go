package events

import (
	"context"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// needKinds are the rows internal/notify keeps about what waits on the owner
// (core.EventNeedBegan, core.EventNeedEnded). Nobody did anything when one is
// recorded: it restates what the events and rows around it already say. So
// every read that walks the log without naming its kinds leaves them out:
// Tail (the metadata feed), RecentExcluding (the activity feeds and the
// stream's recent frame), ProjectEvents and TimestampsSince (the pulse). They
// carry no session, so a session's reads never meet one.
var needKinds = []core.EventKind{core.EventNeedBegan, core.EventNeedEnded}

// RecordNeed appends that the item (an id of internal/needs), a thing of
// project, began or ended its wait on the owner: kind is core.EventNeedBegan
// or core.EventNeedEnded. An item's rows alternate, starting with one that
// began. The insert and the check that it is this kind's turn are one
// statement, so a wait is recorded once whoever asks and however often;
// recorded is false when it was not its turn, and nothing was written.
//
// It returns the row, which is the order such rows are read in. It wakes
// nobody: no live subscriber, no Wake and no milestone sees it.
func (r *Recorder) RecordNeed(ctx context.Context, kind core.EventKind, item, project string) (row int64, recorded bool, err error) {
	if kind != core.EventNeedBegan && kind != core.EventNeedEnded {
		return 0, false, fmt.Errorf("events.RecordNeed: kind %q is neither %q nor %q", kind, core.EventNeedBegan, core.EventNeedEnded)
	}
	if item == "" {
		return 0, false, fmt.Errorf("events.RecordNeed: empty item id")
	}
	id, err := core.NewID()
	if err != nil {
		return 0, false, fmt.Errorf("events.RecordNeed: %w", err)
	}
	// An item with no row yet has ended nothing and begun nothing: it reads
	// as ended, so only a beginning can be its first row.
	res, err := r.db.ExecContext(ctx,
		`INSERT INTO events (id, ts, kind, session_id, project_slug, item_id, payload)
		 SELECT ?, ?, ?, '', ?, ?, '{}'
		 WHERE ? <> COALESCE((SELECT kind FROM events WHERE item_id = ? AND +kind IN (?, ?)
		                      ORDER BY +rowid DESC LIMIT 1), ?)`,
		id, core.FormatTime(time.Now()), string(kind), project, item,
		string(kind), item, string(core.EventNeedBegan), string(core.EventNeedEnded), string(core.EventNeedEnded),
	)
	if err != nil {
		return 0, false, fmt.Errorf("events.RecordNeed: insert: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, false, fmt.Errorf("events.RecordNeed: rows affected: %w", err)
	}
	if n == 0 {
		return 0, false, nil
	}
	if row, err = res.LastInsertId(); err != nil {
		return 0, false, fmt.Errorf("events.RecordNeed: row: %w", err)
	}
	return row, true, nil
}
