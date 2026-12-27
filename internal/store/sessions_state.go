package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// Which agents are live, said once (plan:console-next S3).
//
// A session is in one of four states, and SessionStateAt is the one function
// that says which. Two of them are open: live, by the one liveness rule
// (core.Session.LiveAsOf: heard from within the idle threshold, or holding a
// claim or a lock whose lease runs), and idle, open and neither. An open
// session is never called live, active or working for being open: that is how
// a page once said "63 sessions active" beside 7 live agents.
//
// The rule has two forms, and both are here: SessionStateAt over a session
// that was read, and sessionLive (sessions.go) in a statement, which
// LiveSessions, LiveSessionCount, SessionFilter.State, TallySessions,
// ProjectSessionTallyAt, ProjectsWithCounts, LiveRepoPeers and the reaper use.
// TestSessionState_TheStatementsAndTheRuleAgree holds the two together.

// SessionState is where a session stands. The words are the console's
// (words.go: live, idle) and the two closed statuses.
type SessionState string

// The four states.
const (
	SessionStateLive      SessionState = "live"
	SessionStateIdle      SessionState = "idle" // open, not live: the reaper closes it as expired
	SessionStateCompleted SessionState = SessionState(core.SessionCompleted)
	SessionStateExpired   SessionState = SessionState(core.SessionExpired)
)

// SessionStates is every state, in the order a list shows them.
var SessionStates = []SessionState{SessionStateLive, SessionStateIdle, SessionStateCompleted, SessionStateExpired}

// SessionStateAt is s's state at now, idle being the configured threshold
// (gardener.session_idle_minutes; <= 0 is core.SessionIdleTTL).
func SessionStateAt(s core.Session, now time.Time, idle time.Duration) SessionState {
	switch {
	case s.LiveAsOf(now, idle):
		return SessionStateLive
	case s.Status == core.SessionActive:
		return SessionStateIdle
	}
	return SessionState(s.Status)
}

// liveBinds are sessionLive's two binds at now: the idle cutoff, then now.
func liveBinds(now time.Time, idle time.Duration) []any {
	if idle <= 0 {
		idle = core.SessionIdleTTL
	}
	now = now.UTC()
	return []any{core.FormatTime(now.Add(-idle)), core.FormatTime(now)}
}

// LiveSessions is every session live at now, the last heard from first. It
// has no cap: its length is LiveSessionCount's number.
func LiveSessions(ctx context.Context, db *sql.DB, now time.Time, idle time.Duration) ([]core.Session, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE `+sessionLive+`
		ORDER BY updated_at DESC, id DESC`, liveBinds(now, idle)...)
	if err != nil {
		return nil, fmt.Errorf("store.LiveSessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []core.Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("store.LiveSessions: %w", err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.LiveSessions: %w", err)
	}
	return out, nil
}

// SessionTally counts sessions by state.
type SessionTally struct {
	Total, Live, Idle, Completed, Expired int
}

// TallySessions counts the sessions f keeps by their state now, f's Limit
// aside: what a list that shows the newest Limit of them says over it, so a
// capped list counts every match and not its own rows. f.Idle is the
// threshold.
func TallySessions(ctx context.Context, db *sql.DB, f SessionFilter) (SessionTally, error) {
	now := time.Now().UTC()
	where, args := f.where(now)
	var t SessionTally
	var open int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*),
		       COALESCE(SUM(CASE WHEN `+sessionLive+` THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN status = 'active' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN status = 'completed' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN status = 'expired' THEN 1 ELSE 0 END), 0)
		FROM sessions`+where, append(liveBinds(now, f.Idle), args...)...).
		Scan(&t.Total, &t.Live, &open, &t.Completed, &t.Expired)
	if err != nil {
		return SessionTally{}, fmt.Errorf("store.TallySessions: %w", err)
	}
	t.Idle = open - t.Live
	return t, nil
}

// state is SessionFilter.State as a condition with its binds; "" for a value
// that is no state, which keeps nothing.
func (f SessionFilter) state(now time.Time) (string, []any) {
	switch f.State {
	case SessionStateLive:
		return sessionLive, liveBinds(now, f.Idle)
	case SessionStateIdle:
		return `(status = 'active' AND NOT ` + sessionLive + `)`, liveBinds(now, f.Idle)
	default:
		return `status = ?`, []any{string(f.State)}
	}
}

// ClosedTask is a task a session closed as done.
type ClosedTask struct{ ID, Title string }

// SessionsClosedTasks returns the tasks each of the given sessions closed as
// done, the last closed first, by the session's own task.transition events (a
// change that moved no status closed nothing). A task deleted since, or one
// the handle does not hold, is absent.
func SessionsClosedTasks(ctx context.Context, db *sql.DB, sessionIDs []string) (map[string][]ClosedTask, error) {
	ids := slices.DeleteFunc(slices.Clone(sessionIDs), func(id string) bool { return id == "" })
	slices.Sort(ids)
	ids = slices.Compact(ids)
	out := map[string][]ClosedTask{}
	for chunk := range slices.Chunk(ids, sessionClaimChunk) {
		if err := eachRowArgs(ctx, db, `SELECT e.session_id, t.id, t.title FROM events e JOIN tasks t ON t.id = e.item_id
			WHERE e.session_id IN (`+placeholders(len(chunk))+`) AND +e.kind = ?
			  AND json_extract(e.payload, '$.to') = ? AND COALESCE(json_extract(e.payload, '$.from'), '') <> ?
			GROUP BY e.session_id, t.id ORDER BY MAX(e.ts) DESC, t.id`,
			append(anySlice(chunk), string(core.EventTaskTransition), string(core.TaskDone), string(core.TaskDone)),
			func(rows *sql.Rows) error {
				var session string
				var t ClosedTask
				if err := rows.Scan(&session, &t.ID, &t.Title); err != nil {
					return err
				}
				out[session] = append(out[session], t)
				return nil
			}); err != nil {
			return nil, fmt.Errorf("store.SessionsClosedTasks: %w", err)
		}
	}
	return out, nil
}
