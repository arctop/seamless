package store

// The last-seen stamp (plan:console-next, step P4): the moment through which
// the owner has seen the console, moved only when the owner presses Caught up
// there. It is the installation's, not a browser's: every browser and device
// that opens this console reads the same stamp, so "since you caught up" names
// one span everywhere, and the "new" marks on Plans, a project's tab and
// Tasks agree with Home's briefing. One settings key holding a UTC time
// in core.TimeFormat, as the mishaps-reviewed stamp is; no migration. The
// stamp never moves back: a press from a page drawn before the stamp keeps
// the stamp.

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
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

// sinceCounted are the events "since you caught up" counts something of: the
// writes and the mishaps of the six counts (GetActivitySince), and what moves
// a task or a captured plan (diary.Since).
var sinceCounted = []core.EventKind{
	core.EventMemoryWritten, core.EventNoteWritten, core.EventAgentMishap, core.EventTaskTransition,
	core.EventPlanCaptured, core.EventPlanPresented, core.EventPlanApproved,
}

// NewestCounted returns when the newest thing "since you caught up" counts
// was recorded: one of the sinceCounted events, a session's start or a
// gardener proposal. A page reads it before anything it draws, so everything
// up to that moment is on the page (what is recorded while the page is drawn
// is after it). found is false while nothing is recorded.
func NewestCounted(ctx context.Context, db *sql.DB) (at time.Time, found bool, err error) {
	args := make([]any, len(sinceCounted))
	for i, k := range sinceCounted {
		args[i] = string(k)
	}
	// One subquery for every kind, not one a kind: on a filtered handle each
	// mention of a table reads the hidden rows' ids again. The proposals are
	// read from the newest id, which is the newest or beside it: the handle
	// decodes the payload of every one it looks at.
	return oneMoment(ctx, db, "store.NewestCounted", `SELECT MAX(at) FROM (
		SELECT (SELECT e.ts FROM events e WHERE e.kind = k.column1 ORDER BY e.ts DESC LIMIT 1) AS at
			FROM (VALUES `+strings.TrimSuffix(strings.Repeat(`(?),`, len(sinceCounted)), ",")+`) k
		UNION ALL SELECT MAX(created_at) FROM sessions
		UNION ALL SELECT MAX(created_at) FROM (SELECT created_at FROM gardener_proposals ORDER BY id DESC LIMIT 20))`, args...)
}

// FirstCountedAfter returns when the first thing "since you caught up" counts
// was recorded after after and no later than now: what a page whose newest
// one was at after did not show. A closed task counts by its row's closed_at,
// which its transition's own moment may follow by an instant, so the earlier
// of the two is the answer. found is false when nothing was.
func FirstCountedAfter(ctx context.Context, db *sql.DB, after, now time.Time) (at time.Time, found bool, err error) {
	lo, hi := core.FormatTime(after), core.FormatTime(now)
	var args []any
	for _, k := range sinceCounted {
		args = append(args, string(k), lo, hi)
	}
	args = append(args, lo, hi, lo, hi, lo, hi, string(core.EventTaskTransition), lo)
	return oneMoment(ctx, db, "store.FirstCountedAfter", `SELECT MIN(at) FROM (`+
		strings.Repeat(`SELECT MIN(ts) AS at FROM events WHERE kind = ? AND ts > ? AND ts <= ? UNION ALL `, len(sinceCounted))+`
		SELECT MIN(created_at) FROM sessions WHERE created_at > ? AND created_at <= ?
		UNION ALL SELECT MIN(created_at) FROM gardener_proposals WHERE created_at > ? AND created_at <= ?
		UNION ALL SELECT MIN(t.closed_at) FROM tasks t WHERE t.status = 'done' AND t.closed_at > ? AND t.closed_at <= ?
			AND EXISTS (SELECT 1 FROM events e WHERE e.item_id = t.id AND +e.kind = ? AND e.ts > ?))`, args...)
}

// oneMoment reads one timestamp, not found when it is NULL.
func oneMoment(ctx context.Context, db *sql.DB, op, query string, args ...any) (time.Time, bool, error) {
	var raw sql.NullString
	if err := db.QueryRowContext(ctx, query, args...).Scan(&raw); err != nil {
		return time.Time{}, false, fmt.Errorf("%s: %w", op, err)
	}
	if !raw.Valid || raw.String == "" {
		return time.Time{}, false, nil
	}
	at, err := core.ParseTime(raw.String)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("%s: %w", op, err)
	}
	return at, true, nil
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

// SinceScope narrows what a span since a moment reads to what one page shows:
// the tasks named by id, else the steps of the plans named, else the tasks of
// the projects named ("" is the global scope). The first of the three that is
// not empty holds; the zero scope is everything the handle holds.
type SinceScope struct {
	Tasks    []string
	Plans    []PlanRef
	Projects []string
}

// all reports the zero scope.
func (sc SinceScope) all() bool {
	return len(sc.Tasks) == 0 && len(sc.Plans) == 0 && len(sc.Projects) == 0
}

// wheres is the scope as conditions on tasks t, one per statement (an id list
// is cut at diaryChunk), each with its arguments.
func (sc SinceScope) wheres() (conds []string, args [][]any) {
	switch {
	case len(sc.Tasks) > 0:
		for chunk := range slices.Chunk(diaryDistinct(sc.Tasks), diaryChunk) {
			conds = append(conds, `t.id IN (`+placeholders(len(chunk))+`)`)
			args = append(args, anySlice(chunk))
		}
	case len(sc.Plans) > 0:
		for chunk := range slices.Chunk(sc.Plans, diaryChunk/2) {
			terms := make([]string, len(chunk))
			var as []any
			for i, p := range chunk {
				terms[i] = `(t.project_slug = ? AND t.plan_slug = ?)`
				as = append(as, p.Project, p.Slug)
			}
			conds = append(conds, `t.plan_slug <> '' AND (`+strings.Join(terms, " OR ")+`)`)
			args = append(args, as)
		}
	default:
		conds = append(conds, `t.project_slug IN (`+placeholders(len(sc.Projects))+`)`)
		args = append(args, anySlice(sc.Projects))
	}
	return conds, args
}

// MovedTask is a task with a transition in a span: its row as it is now, when
// its last one in the span was recorded, and whether the row holds a gate
// (only then can GateMovesBetween have an answer that still says something).
type MovedTask struct {
	DiaryTask
	Last time.Time
	Gate bool
}

// MovedTasksBetween returns the tasks of the scope a task.transition named in
// [from, to), in no particular order. It reads no payload. A scope is read
// from its tasks (each asks the item index for its last transition), so what
// other projects did in the span costs it nothing; the zero scope is read
// from the span's transitions. A task the handle no longer holds is absent.
func MovedTasksBetween(ctx context.Context, db *sql.DB, scope SinceScope, from, to time.Time) ([]MovedTask, error) {
	if !from.Before(to) {
		return nil, nil
	}
	const cols = `t.id, t.project_slug, t.plan_slug, t.title, t.status, t.created_at, t.closed_at, t.gate_who <> ''`
	kind, lo, hi := string(core.EventTaskTransition), core.FormatTime(from), core.FormatTime(to)
	var out []MovedTask
	read := func(query string, args []any) error {
		rows, err := db.QueryContext(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("store.MovedTasksBetween: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				t                     MovedTask
				status, created, last string
				closed                sql.NullString
			)
			if err := rows.Scan(&t.ID, &t.Project, &t.Plan, &t.Title, &status, &created, &closed, &t.Gate, &last); err != nil {
				return fmt.Errorf("store.MovedTasksBetween: scan: %w", err)
			}
			t.Status = core.TaskStatus(status)
			if t.Created, err = core.ParseTime(created); err != nil {
				return fmt.Errorf("store.MovedTasksBetween: task %s created: %w", t.ID, err)
			}
			if t.Closed, err = nullTimePtr(closed); err != nil {
				return fmt.Errorf("store.MovedTasksBetween: task %s closed: %w", t.ID, err)
			}
			if t.Last, err = core.ParseTime(last); err != nil {
				return fmt.Errorf("store.MovedTasksBetween: transition of %s: %w", t.ID, err)
			}
			out = append(out, t)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("store.MovedTasksBetween: %w", err)
		}
		return nil
	}
	if scope.all() {
		return out, read(`SELECT `+cols+`, m.last
			FROM (SELECT item_id, MAX(ts) AS last FROM events
				WHERE kind = ? AND ts >= ? AND ts < ? AND item_id <> '' GROUP BY item_id) m
			JOIN tasks t ON t.id = m.item_id`, []any{kind, lo, hi})
	}
	conds, args := scope.wheres()
	for i, cond := range conds {
		// +kind keeps the planner on the item index, as in DiaryTransitions.
		if err := read(`SELECT * FROM (SELECT `+cols+`, (SELECT e.ts FROM events e
				WHERE e.item_id = t.id AND +e.kind = ? AND e.ts >= ? AND e.ts < ? ORDER BY e.ts DESC LIMIT 1) AS last
			FROM tasks t WHERE `+cond+`) WHERE last IS NOT NULL`, append([]any{kind, lo, hi}, args[i]...)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// TransitionsDeciding returns, for each of the tasks that has a transition
// before to, the one that says its status just before at: the last one before
// at that moved it to a status, else its first one ever (what it moved the
// task from is what the task was). It stands for the task's whole history
// (DiaryTransitions) wherever only that moment is asked about, and costs a
// payload or two a task, however long the history is.
func TransitionsDeciding(ctx context.Context, db *sql.DB, taskIDs []string, at, to time.Time) (map[string]DiaryTransition, error) {
	kind := string(core.EventTaskTransition)
	out := make(map[string]DiaryTransition, len(taskIDs))
	for chunk := range slices.Chunk(diaryDistinct(taskIDs), diaryChunk) {
		args := append([]any{kind, core.FormatTime(at), kind, core.FormatTime(to)}, anySlice(chunk)...)
		rows, err := db.QueryContext(ctx, `SELECT d.item_id, d.ts,
			COALESCE(json_extract(d.payload, '$.to'), ''), COALESCE(json_extract(d.payload, '$.from'), ''),
			json_extract(d.payload, '$.created') IS 1,
			COALESCE(json_extract(d.payload, '$.claimed_by'), '') <> '',
			json_extract(d.payload, '$.released') IS 1
			FROM (SELECT COALESCE(
					(SELECT e.id FROM events e WHERE e.item_id = t.id AND +e.kind = ? AND e.ts < ?
						AND COALESCE(json_extract(e.payload, '$.to'), '') <> '' ORDER BY e.ts DESC, e.id DESC LIMIT 1),
					(SELECT e.id FROM events e WHERE e.item_id = t.id AND +e.kind = ? AND e.ts < ?
						ORDER BY e.ts, e.id LIMIT 1)) AS id
				FROM tasks t WHERE t.id IN (`+placeholders(len(chunk))+`)) p
			JOIN events d ON d.id = p.id`, args...)
		if err != nil {
			return nil, fmt.Errorf("store.TransitionsDeciding: %w", err)
		}
		got, err := scanDiaryTransitions(rows)
		if err != nil {
			return nil, fmt.Errorf("store.TransitionsDeciding: %w", err)
		}
		for _, t := range got {
			out[t.TaskID] = t
		}
	}
	return out, nil
}

// PlanMove is one stage of a captured plan recorded in a span: which plan,
// the kind (plan.captured, plan.presented or plan.approved) and when.
type PlanMove struct {
	Plan PlanRef
	Kind core.EventKind
	At   time.Time
}

// PlanMovesBetween returns the captures, presentations and approvals of the
// scope's plans recorded in [from, to), oldest first. A scope of tasks names
// no plan and reads nothing.
func PlanMovesBetween(ctx context.Context, db *sql.DB, scope SinceScope, from, to time.Time) ([]PlanMove, error) {
	if !from.Before(to) || len(scope.Tasks) > 0 {
		return nil, nil
	}
	projects := scope.Projects
	for _, p := range scope.Plans {
		projects = append(projects[:len(projects):len(projects)], p.Project)
	}
	slices.Sort(projects)
	projects = slices.Compact(projects)
	args := []any{string(core.EventPlanCaptured), string(core.EventPlanPresented), string(core.EventPlanApproved),
		core.FormatTime(from), core.FormatTime(to)}
	where := ""
	if len(projects) > 0 && len(projects) <= diaryChunk { // past it, the check below alone
		where = ` AND project_slug IN (` + placeholders(len(projects)) + `)`
		args = append(args, anySlice(projects)...)
	}
	rows, err := db.QueryContext(ctx, `SELECT project_slug, COALESCE(json_extract(payload, '$.plan_slug'), ''), kind, ts
		FROM events WHERE kind IN (?, ?, ?) AND ts >= ? AND ts < ?`+where+` ORDER BY ts, id`, args...)
	if err != nil {
		return nil, fmt.Errorf("store.PlanMovesBetween: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []PlanMove
	for rows.Next() {
		var (
			m        PlanMove
			kind, ts string
		)
		if err := rows.Scan(&m.Plan.Project, &m.Plan.Slug, &kind, &ts); err != nil {
			return nil, fmt.Errorf("store.PlanMovesBetween: scan: %w", err)
		}
		if m.Plan.Slug == "" || (len(scope.Plans) > 0 && !slices.Contains(scope.Plans, m.Plan)) {
			continue
		}
		m.Kind = core.EventKind(kind)
		if m.At, err = core.ParseTime(ts); err != nil {
			return nil, fmt.Errorf("store.PlanMovesBetween: %s of %s: %w", kind, m.Plan.Slug, err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.PlanMovesBetween: %w", err)
	}
	return out, nil
}

// LastMovedByOwner reports which of the tasks the owner moved last in
// [from, to), from the console. It reads one payload a task, however many
// transitions the span holds.
func LastMovedByOwner(ctx context.Context, db *sql.DB, taskIDs []string, from, to time.Time) (map[string]bool, error) {
	out := map[string]bool{}
	if !from.Before(to) {
		return out, nil
	}
	for chunk := range slices.Chunk(diaryDistinct(taskIDs), diaryChunk) {
		args := append(anySlice(chunk), string(core.EventTaskTransition), core.FormatTime(from), core.FormatTime(to))
		// +kind keeps the planner on the item index, as in DiaryTransitions.
		rows, err := db.QueryContext(ctx, `SELECT t.id FROM tasks t WHERE t.id IN (`+placeholders(len(chunk))+`)
			AND json_extract((SELECT e.payload FROM events e
				WHERE e.item_id = t.id AND +e.kind = ? AND e.ts >= ? AND e.ts < ?
				ORDER BY e.ts DESC, e.id DESC LIMIT 1), '$.by') IS 'console'`, args...)
		if err != nil {
			return nil, fmt.Errorf("store.LastMovedByOwner: %w", err)
		}
		if err := scanIDs(rows, out); err != nil {
			return nil, fmt.Errorf("store.LastMovedByOwner: %w", err)
		}
	}
	return out, nil
}

// GateMovesBetween returns the last gate change recorded in [from, to) of
// each of the tasks, by task id. It reads the handle it is given: on the
// console's filtered one a locked project's tasks, and the events about them,
// are absent. A task the handle no longer holds is left out.
func GateMovesBetween(ctx context.Context, db *sql.DB, taskIDs []string, from, to time.Time) (map[string]GateMove, error) {
	out := map[string]GateMove{}
	if !from.Before(to) {
		return out, nil
	}
	for chunk := range slices.Chunk(diaryDistinct(taskIDs), diaryChunk) {
		if err := gateMoves(ctx, db, chunk, from, to, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// gateMoves is GateMovesBetween for one statement's ids, into out.
func gateMoves(ctx context.Context, db *sql.DB, ids []string, from, to time.Time, out map[string]GateMove) error {
	args := append(anySlice(ids), string(core.EventTaskTransition), core.FormatTime(from), core.FormatTime(to))
	// Oldest first, so the last row of a task is its last change; +kind keeps
	// the planner on the item index.
	rows, err := db.QueryContext(ctx, `
		SELECT e.item_id, json_extract(e.payload, '$.gate'), t.gate_who, t.gate_who <> '' AND t.gate_cleared_at IS NULL
		FROM events e JOIN tasks t ON t.id = e.item_id
		WHERE e.item_id IN (`+placeholders(len(ids))+`) AND +e.kind = ? AND e.ts >= ? AND e.ts < ?
			AND json_type(e.payload, '$.gate') = 'text'
		ORDER BY e.ts, e.id`, args...)
	if err != nil {
		return fmt.Errorf("store.GateMovesBetween: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var m GateMove
		if err := rows.Scan(&m.TaskID, &m.Move, &m.Who, &m.Open); err != nil {
			return fmt.Errorf("store.GateMovesBetween: scan: %w", err)
		}
		out[m.TaskID] = m
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store.GateMovesBetween: %w", err)
	}
	return nil
}
