package events

import (
	"context"
	"fmt"

	"github.com/arctop/seamless/internal/core"
)

// SessionTally counts a session's events: all of them, by kind, and the tool
// calls that failed.
type SessionTally struct {
	Events, FailedCalls int
	ByKind              map[core.EventKind]int
}

// Add counts one event, by the rule TallyBySession counts by in SQL.
func (t *SessionTally) Add(e core.Event) {
	if t.ByKind == nil {
		t.ByKind = map[core.EventKind]int{}
	}
	t.Events++
	t.ByKind[e.Kind]++
	if failed, _ := e.Payload["is_error"].(bool); failed && e.Kind == core.EventToolCall {
		t.FailedCalls++
	}
}

// TallyBySession counts all of a session's events: everything BySession and
// LatestBySession page through, so a page that reads only their limit can say
// what the whole session did and how much it left out. It reads the same handle
// they do (the console's filtered one, through ReadingFrom), so an event a
// locked project hides is not counted either. An empty id counts none.
func (r *Recorder) TallyBySession(ctx context.Context, sessionID string) (SessionTally, error) {
	t := SessionTally{ByKind: map[core.EventKind]int{}}
	if sessionID == "" {
		return t, nil
	}
	rows, err := r.rdb().QueryContext(ctx, `
		SELECT kind, COUNT(*), COALESCE(SUM(kind = ?1 AND json_valid(payload) AND json_type(payload, '$.is_error') = 'true'), 0)
		FROM events WHERE session_id = ?2 GROUP BY kind`, string(core.EventToolCall), sessionID)
	if err != nil {
		return SessionTally{}, fmt.Errorf("events.TallyBySession: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			kind      string
			n, failed int
		)
		if err := rows.Scan(&kind, &n, &failed); err != nil {
			return SessionTally{}, fmt.Errorf("events.TallyBySession: %w", err)
		}
		t.ByKind[core.EventKind(kind)] = n
		t.Events += n
		t.FailedCalls += failed
	}
	if err := rows.Err(); err != nil {
		return SessionTally{}, fmt.Errorf("events.TallyBySession: %w", err)
	}
	return t, nil
}
