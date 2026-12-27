// The console Tasks page's filtered reads (plan:console-ux-pass UX 08): the
// queue's groups narrowed by project, plan and text, the closed tasks a page at
// a time, the open tasks per project for its menu, when each task's state
// began, and a task's history. UX 30's list adds the week's closes, what each
// gate holds, and the open tasks a locked project blocks. They build on the queue's predicates
// (tasks_gates.go) and add none of their own, so the page's groups stay the
// partition the board counts (TaskCountsByProject).
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/arctop/seamless/internal/core"
)

// TaskFilter narrows the console's task lists. The zero filter is the
// default list: every project's tasks outside a plan, which is what
// tasks_ready means for agents.
type TaskFilter struct {
	// ByProject narrows to Project's tasks; Project "" is then the global
	// scope.
	ByProject bool
	Project   string
	// Plan narrows to that plan's steps. Without it, Steps includes the plan
	// steps beside the tasks outside a plan, and neither keeps those alone.
	Plan  string
	Steps bool
	// Query keeps the tasks whose title and body hold each of its words, in
	// any order and any case, as the finder reads a query (SearchWords); a
	// single word is matched as typed. It also keeps the task whose id it is
	// and -- 8 characters or more of a ULID's alphabet -- the ones whose id
	// begins or ends with it: the console prints a task's last 8 characters,
	// so a pasted short id finds its task.
	Query string
}

// where renders the filter's conditions over alias, each led by AND.
func (f TaskFilter) where(alias string) (string, []any) {
	where, args := f.whereScope(alias)
	if f.offPlanOnly() {
		where += " AND " + alias + ".plan_slug = ''"
	}
	return where, args
}

// offPlanOnly reports a filter that keeps the plan steps out: no plan named,
// and the steps not asked for.
func (f TaskFilter) offPlanOnly() bool { return f.Plan == "" && !f.Steps }

// whereScope renders every condition of the filter but the one that keeps
// the plan steps out (offPlanOnly): the project, the plan it names, the text.
func (f TaskFilter) whereScope(alias string) (string, []any) {
	var (
		b    strings.Builder
		args []any
	)
	if f.ByProject {
		b.WriteString(" AND " + alias + ".project_slug = ?")
		args = append(args, f.Project)
	}
	if f.Plan != "" {
		b.WriteString(" AND " + alias + ".plan_slug = ?")
		args = append(args, f.Plan)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		pred, qargs := taskTextPredicate(alias, q)
		b.WriteString(" AND (" + pred + ")")
		args = append(args, qargs...)
	}
	return b.String(), args
}

// WithOwnerQueue is f widened, when it keeps the plan steps out, to the plan
// steps too: the Tasks list reads the people's queue and the work in
// progress this way, because what waits on the owner (a gate on the owner, a
// lapsed claim, a claimless start) shows whether or not it is a plan's step.
// The console keeps the steps that wait on the owner and leaves the rest.
func (f TaskFilter) WithOwnerQueue() TaskFilter {
	if f.offPlanOnly() {
		f.Steps = true
	}
	return f
}

// taskTextPredicate matches q (trimmed) in a task's title and body, as its
// whole id, or as the start or end of its id (taskIDPart).
//
// In the text, q matches by the finder's rule (SearchWords, wordsLikeSQL):
// every word, each one in the title or the body, in any order. It also
// matches as typed. That is all one word needs: "10%" and "v1.2" keep the
// characters SearchWords drops from them. And it keeps a phrase finding what
// it is written in where LIKE cannot fold its case (only ASCII's).
func taskTextPredicate(alias, q string) (string, []any) {
	text := []string{alias + ".title", alias + ".body"}
	pred, args := wordsLikeSQL(text, []string{q})
	if words := SearchWords(q); len(words) > 1 || len(words) == 1 && strings.ContainsFunc(q, unicode.IsSpace) {
		each, wargs := wordsLikeSQL(text, words)
		pred += " OR (" + each + ")"
		args = append(args, wargs...)
	}
	pred += ` OR ` + alias + `.id = ? COLLATE NOCASE`
	args = append(args, q)
	if part, ok := taskIDPart(q); ok {
		pred += ` OR ` + alias + `.id LIKE ? ESCAPE '\' OR ` + alias + `.id LIKE ? ESCAPE '\'`
		args = append(args, escapeLikePrefix(part)+"%", "%"+escapeLikePrefix(part))
	}
	return pred, args
}

// taskIDPart reads q as part of a task id: 8 to 25 characters of the ULID
// alphabet (Crockford base32), upper-cased. A shorter word would match ids by
// chance; 26 is a whole id, which the exact arm matches.
func taskIDPart(q string) (string, bool) {
	part := strings.ToUpper(strings.TrimSpace(q))
	if len(part) < minSearchIDPrefix || len(part) >= 26 {
		return "", false
	}
	const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	for _, r := range part {
		if !strings.ContainsRune(crockford, r) {
			return "", false
		}
	}
	return part, true
}

// filteredQueue runs one queue group's query (group, a predicate over t) under
// the filter, ordered by order.
func filteredQueue(ctx context.Context, db *sql.DB, group, order string, f TaskFilter) (*sql.Rows, error) {
	where, args := f.where("t")
	return db.QueryContext(ctx, `SELECT `+prefixCols("t", taskCols)+` FROM tasks t
		WHERE `+group+where+`
		ORDER BY `+order, args...)
}

// FilteredReadyTasks is the ready group (sqlReady) under f, oldest-created
// first: the order agents claim in.
func FilteredReadyTasks(ctx context.Context, db *sql.DB, f TaskFilter) ([]core.Task, error) {
	rows, err := filteredQueue(ctx, db, sqlReady("t"), oldestFirst, f)
	if err != nil {
		return nil, fmt.Errorf("store.FilteredReadyTasks: %w", err)
	}
	return scanTasksWithDeps(ctx, db, rows)
}

// FilteredBlockedTasks is the blocked group (sqlBlocked) under f, each task
// with its unfinished blockers, oldest first.
func FilteredBlockedTasks(ctx context.Context, db *sql.DB, f TaskFilter) ([]BlockedTask, error) {
	rows, err := filteredQueue(ctx, db, sqlBlocked("t"), oldestFirst, f)
	if err != nil {
		return nil, fmt.Errorf("store.FilteredBlockedTasks: %w", err)
	}
	return attachBlockers(ctx, db, rows)
}

// FilteredGatedTasks is the steps an open gate holds (sqlGated) under f, each
// with its unfinished blockers, oldest first.
func FilteredGatedTasks(ctx context.Context, db *sql.DB, f TaskFilter) ([]BlockedTask, error) {
	rows, err := filteredQueue(ctx, db, sqlGated("t"), oldestFirst, f)
	if err != nil {
		return nil, fmt.Errorf("store.FilteredGatedTasks: %w", err)
	}
	return attachBlockers(ctx, db, rows)
}

// FilteredGateTasks is the gates open or in progress (sqlGates) under f, each
// with its unfinished blockers, by who must act and then oldest first.
func FilteredGateTasks(ctx context.Context, db *sql.DB, f TaskFilter) ([]BlockedTask, error) {
	rows, err := filteredQueue(ctx, db, sqlGates("t"), byWho, f)
	if err != nil {
		return nil, fmt.Errorf("store.FilteredGateTasks: %w", err)
	}
	return attachBlockers(ctx, db, rows)
}

// FilteredStartedTasks is the steps in progress under f -- held by a live
// claim, lapsed, or started with no claim; a gate someone started stays with
// the gates (FilteredGateTasks) -- oldest-created first.
func FilteredStartedTasks(ctx context.Context, db *sql.DB, f TaskFilter) ([]core.Task, error) {
	rows, err := filteredQueue(ctx, db, "t.status = 'in_progress' AND t.kind <> 'gate'", oldestFirst, f)
	if err != nil {
		return nil, fmt.Errorf("store.FilteredStartedTasks: %w", err)
	}
	return scanTasksWithDeps(ctx, db, rows)
}

// FilteredClosedTasks is one page of the done and dropped tasks under f,
// newest-closed first (a row with no closed_at by its last update), limit to
// a page from offset, and how many there are in all.
func FilteredClosedTasks(ctx context.Context, db *sql.DB, f TaskFilter, limit, offset int) ([]core.Task, int, error) {
	where, args := f.where("t")
	const closed = "t.status IN ('done','dropped')"
	var total int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks t WHERE `+closed+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("store.FilteredClosedTasks: count: %w", err)
	}
	if total == 0 || limit <= 0 {
		return nil, total, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT `+prefixCols("t", taskCols)+` FROM tasks t
		WHERE `+closed+where+`
		ORDER BY COALESCE(t.closed_at, t.updated_at) DESC, t.id DESC
		LIMIT ? OFFSET ?`, append(args, limit, max(offset, 0))...)
	if err != nil {
		return nil, 0, fmt.Errorf("store.FilteredClosedTasks: %w", err)
	}
	tasks, err := scanTasksWithDeps(ctx, db, rows)
	if err != nil {
		return nil, 0, fmt.Errorf("store.FilteredClosedTasks: %w", err)
	}
	return tasks, total, nil
}

// CountClosedSince counts the done and dropped tasks under f that closed at
// or after since (a row with no closed_at by its last update): the Tasks
// list's recently closed.
func CountClosedSince(ctx context.Context, db *sql.DB, f TaskFilter, since time.Time) (int, error) {
	where, args := f.where("t")
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks t
		WHERE t.status IN ('done','dropped') AND COALESCE(t.closed_at, t.updated_at) >= ?`+where,
		append([]any{core.FormatTime(since.UTC())}, args...)...).Scan(&n); err != nil {
		return 0, fmt.Errorf("store.CountClosedSince: %w", err)
	}
	return n, nil
}

// CountDoneSince counts the tasks closed as done at or after since: what the
// Diary and Now count as a day's closed tasks, a dropped one left out.
func CountDoneSince(ctx context.Context, db *sql.DB, since time.Time) (int, error) {
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE status = 'done' AND closed_at >= ?`,
		core.FormatTime(since.UTC())).Scan(&n); err != nil {
		return 0, fmt.Errorf("store.CountDoneSince: %w", err)
	}
	return n, nil
}

// LockedBlockedTasks is the open tasks with an unfinished blocker in one of
// projects, by id. The console asks it on the main handle for the locked
// projects a request does not read (OpenBlockerProjects' rule): the
// request's handle hides those blockers and their edges, so such a task
// reads as ready there, and the Tasks list counts it as blocked.
func LockedBlockedTasks(ctx context.Context, db *sql.DB, projects []string) ([]string, error) {
	projects = dedupeStrings(projects)
	if len(projects) == 0 {
		return nil, nil
	}
	args := make([]any, len(projects))
	for i, p := range projects {
		args[i] = p
	}
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT d.task_id FROM task_deps d
		JOIN tasks b ON b.id = d.depends_on
		JOIN tasks t ON t.id = d.task_id
		WHERE t.status = 'open' AND b.status IN ('open','in_progress')
		  AND b.project_slug IN (`+placeholders(len(args))+`)
		ORDER BY d.task_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("store.LockedBlockedTasks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store.LockedBlockedTasks: scan: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.LockedBlockedTasks: %w", err)
	}
	return out, nil
}

// OpenDependentCounts counts, for each of ids, the unfinished tasks (open or
// in progress) that depend on it: what a gate holds. An id nothing
// unfinished depends on is absent.
func OpenDependentCounts(ctx context.Context, db *sql.DB, ids []string) (map[string]int, error) {
	ids = dedupeStrings(ids)
	out := map[string]int{}
	for start := 0; start < len(ids); start += depsBatchSize {
		batch := ids[start:min(start+depsBatchSize, len(ids))]
		args := make([]any, len(batch))
		for i, id := range batch {
			args[i] = id
		}
		if err := countDependents(ctx, db, args, out); err != nil {
			return nil, fmt.Errorf("store.OpenDependentCounts: %w", err)
		}
	}
	return out, nil
}

// countDependents runs one batch of OpenDependentCounts into out.
func countDependents(ctx context.Context, db *sql.DB, ids []any, out map[string]int) error {
	rows, err := db.QueryContext(ctx, `SELECT d.depends_on, COUNT(*) FROM task_deps d
		JOIN tasks t ON t.id = d.task_id
		WHERE d.depends_on IN (`+placeholders(len(ids))+`) AND t.status IN ('open','in_progress')
		GROUP BY d.depends_on`, ids...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			id string
			n  int
		)
		if err := rows.Scan(&id, &n); err != nil {
			return err
		}
		out[id] = n
	}
	return rows.Err()
}

// OpenTaskCountsByProject counts the unfinished tasks (open or in progress)
// under f in each project that has one, keyed by slug ("" is the global
// scope), for a menu of projects: f's own project, if any, is not applied.
func OpenTaskCountsByProject(ctx context.Context, db *sql.DB, f TaskFilter) (map[string]int, error) {
	f.ByProject, f.Project = false, ""
	where, args := f.where("t")
	rows, err := db.QueryContext(ctx, `SELECT t.project_slug, COUNT(*) FROM tasks t
		WHERE t.status IN ('open','in_progress')`+where+`
		GROUP BY t.project_slug`, args...)
	if err != nil {
		return nil, fmt.Errorf("store.OpenTaskCountsByProject: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var (
			slug string
			n    int
		)
		if err := rows.Scan(&slug, &n); err != nil {
			return nil, fmt.Errorf("store.OpenTaskCountsByProject: scan: %w", err)
		}
		out[slug] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.OpenTaskCountsByProject: %w", err)
	}
	return out, nil
}

// TaskProjectExists reports whether any task, in any status, sits in project
// ("" is the global scope).
func TaskProjectExists(ctx context.Context, db *sql.DB, project string) (bool, error) {
	var found bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM tasks WHERE project_slug = ?)`, project).Scan(&found); err != nil {
		return false, fmt.Errorf("store.TaskProjectExists: %w", err)
	}
	return found, nil
}

// TaskPlanExists reports whether any task, in any status, is a step of plan.
func TaskPlanExists(ctx context.Context, db *sql.DB, plan string) (bool, error) {
	if plan == "" {
		return false, nil
	}
	var found bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM tasks WHERE plan_slug = ?)`, plan).Scan(&found); err != nil {
		return false, fmt.Errorf("store.TaskPlanExists: %w", err)
	}
	return found, nil
}

// AnyPlanStep reports whether any task, in any status, is a plan's step.
func AnyPlanStep(ctx context.Context, db *sql.DB) (bool, error) {
	var found bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM tasks WHERE plan_slug <> '')`).Scan(&found); err != nil {
		return false, fmt.Errorf("store.AnyPlanStep: %w", err)
	}
	return found, nil
}

// TaskSince is when a task's state began, as far as the record tells. Each
// is zero when nothing records it.
type TaskSince struct {
	// Status is when the task's latest run of task.transition events whose
	// to is its current status began: when it was created, reopened or
	// released (open), first claimed or started (in progress), or closed. A
	// heartbeat's re-claim, an edit, or a gate set or cleared continues the
	// run. Zero when the task's latest recorded status is another one.
	Status time.Time
	// GateSet is the latest task.transition that set the task's gate.
	GateSet time.Time
	// BlockersClosed is the latest closed_at among the task's finished
	// dependencies: when the last of them closed.
	BlockersClosed time.Time
}

// TaskStateSince reads, for each of tasks (each with its status as read), when
// its state began (TaskSince): two batched queries, whatever the count.
func TaskStateSince(ctx context.Context, db *sql.DB, tasks []core.Task) (map[string]TaskSince, error) {
	out := make(map[string]TaskSince, len(tasks))
	status := make(map[string]string, len(tasks))
	ids := make([]string, 0, len(tasks))
	for _, t := range tasks {
		if _, seen := status[t.ID]; !seen {
			ids = append(ids, t.ID)
		}
		status[t.ID] = string(t.Status)
	}
	for start := 0; start < len(ids); start += depsBatchSize {
		batch := ids[start:min(start+depsBatchSize, len(ids))]
		if err := taskRunStarts(ctx, db, batch, status, out); err != nil {
			return nil, err
		}
		if err := taskBlockersClosed(ctx, db, batch, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// taskRunStarts fills each batch task's Status and GateSet from its
// task.transition events, read oldest first.
func taskRunStarts(ctx context.Context, db *sql.DB, batch []string, status map[string]string, out map[string]TaskSince) error {
	args := make([]any, 0, len(batch)+1)
	args = append(args, string(core.EventTaskTransition))
	for _, id := range batch {
		args = append(args, id)
	}
	// +kind keeps the planner on the item index: one task's events, in order.
	rows, err := db.QueryContext(ctx, `SELECT item_id, ts,
		       COALESCE(CASE WHEN json_valid(payload) THEN json_extract(payload, '$.to') END, ''),
		       COALESCE(CASE WHEN json_valid(payload) THEN json_extract(payload, '$.gate') END, '')
		  FROM events
		 WHERE +kind = ? AND item_id IN (`+placeholders(len(batch))+`)
		 ORDER BY item_id, ts, id`, args...)
	if err != nil {
		return fmt.Errorf("store.TaskStateSince: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var (
		cur, runTo string
		runStart   time.Time
	)
	flush := func() {
		if cur != "" && runTo != "" && runTo == status[cur] {
			s := out[cur]
			s.Status = runStart
			out[cur] = s
		}
	}
	for rows.Next() {
		var item, ts, to, gate string
		if err := rows.Scan(&item, &ts, &to, &gate); err != nil {
			return fmt.Errorf("store.TaskStateSince: scan: %w", err)
		}
		at, err := core.ParseTime(ts)
		if err != nil {
			return fmt.Errorf("store.TaskStateSince: ts: %w", err)
		}
		if item != cur {
			flush()
			cur, runTo, runStart = item, "", time.Time{}
		}
		if to != "" && to != runTo {
			runTo, runStart = to, at
		}
		if gate == "set" {
			s := out[item]
			s.GateSet = at
			out[item] = s
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store.TaskStateSince: %w", err)
	}
	flush()
	return nil
}

// taskBlockersClosed fills each batch task's BlockersClosed.
func taskBlockersClosed(ctx context.Context, db *sql.DB, batch []string, out map[string]TaskSince) error {
	args := make([]any, len(batch))
	for i, id := range batch {
		args[i] = id
	}
	rows, err := db.QueryContext(ctx, `SELECT d.task_id, MAX(b.closed_at)
		  FROM task_deps d JOIN tasks b ON b.id = d.depends_on
		 WHERE d.task_id IN (`+placeholders(len(batch))+`) AND b.closed_at IS NOT NULL AND b.closed_at <> ''
		 GROUP BY d.task_id`, args...)
	if err != nil {
		return fmt.Errorf("store.TaskStateSince: blockers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, closed string
		if err := rows.Scan(&id, &closed); err != nil {
			return fmt.Errorf("store.TaskStateSince: blockers: scan: %w", err)
		}
		at, err := core.ParseTime(closed)
		if err != nil {
			return fmt.Errorf("store.TaskStateSince: blockers: closed_at: %w", err)
		}
		s := out[id]
		s.BlockersClosed = at
		out[id] = s
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store.TaskStateSince: blockers: %w", err)
	}
	return nil
}

// TaskTransitions returns a task's newest limit task.transition events, oldest
// first: its history as the task's writers recorded it (tasks_add, tasks_claim,
// tasks_release, tasks_update, the console's task writes). A payload that is
// not JSON reads as empty.
func TaskTransitions(ctx context.Context, db *sql.DB, id string, limit int) ([]core.Event, error) {
	if id == "" || limit <= 0 {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT id, ts, session_id, project_slug, item_id, payload
		  FROM events
		 WHERE item_id = ? AND +kind = ?
		 ORDER BY ts DESC, id DESC
		 LIMIT ?`, id, string(core.EventTaskTransition), limit)
	if err != nil {
		return nil, fmt.Errorf("store.TaskTransitions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []core.Event
	for rows.Next() {
		var (
			e           core.Event
			ts, payload string
		)
		if err := rows.Scan(&e.ID, &ts, &e.SessionID, &e.ProjectSlug, &e.ItemID, &payload); err != nil {
			return nil, fmt.Errorf("store.TaskTransitions: scan: %w", err)
		}
		if e.TS, err = core.ParseTime(ts); err != nil {
			return nil, fmt.Errorf("store.TaskTransitions: ts: %w", err)
		}
		e.Kind = core.EventTaskTransition
		if json.Unmarshal([]byte(payload), &e.Payload) != nil || e.Payload == nil {
			e.Payload = map[string]any{}
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.TaskTransitions: %w", err)
	}
	slices.Reverse(out)
	return out, nil
}
