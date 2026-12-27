package events

import (
	"context"
	"fmt"

	"github.com/arctop/seamless/internal/core"
)

// SessionTally counts a session's events: all of them, by kind, and the tool
// calls that failed. RepeatedCalls are the calls its tool.repeated events
// count, which have no event of their own.
type SessionTally struct {
	Events, FailedCalls, RepeatedCalls int
	ByKind                             map[core.EventKind]int
}

// ToolCalls is every tool call the session made.
func (t SessionTally) ToolCalls() int { return t.ByKind[core.EventToolCall] + t.RepeatedCalls }

// repeatsOf is how many calls a tool.repeated event counts: a number as it was
// recorded, or as JSON reads it back.
func repeatsOf(e core.Event) int {
	switch n := e.Payload["repeats"].(type) {
	case int:
		return n
	case float64:
		return int(n)
	}
	return 0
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
	if e.Kind == core.EventToolRepeated {
		t.RepeatedCalls += repeatsOf(e)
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
		SELECT kind, COUNT(*), COALESCE(SUM(kind = ?1 AND json_valid(payload) AND json_type(payload, '$.is_error') = 'true'), 0),
			COALESCE(SUM(CASE WHEN kind = ?3 AND json_valid(payload) THEN json_extract(payload, '$.repeats') END), 0)
		FROM events WHERE session_id = ?2 GROUP BY kind`, string(core.EventToolCall), sessionID, string(core.EventToolRepeated))
	if err != nil {
		return SessionTally{}, fmt.Errorf("events.TallyBySession: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			kind                string
			n, failed, repeated int
		)
		if err := rows.Scan(&kind, &n, &failed, &repeated); err != nil {
			return SessionTally{}, fmt.Errorf("events.TallyBySession: %w", err)
		}
		t.ByKind[core.EventKind(kind)] = n
		t.Events += n
		t.FailedCalls += failed
		t.RepeatedCalls += repeated
	}
	if err := rows.Err(); err != nil {
		return SessionTally{}, fmt.Errorf("events.TallyBySession: %w", err)
	}
	return t, nil
}
