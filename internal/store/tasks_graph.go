// The dependency read behind the graph pass (internal/plans/graph.go): the
// tasks a plan's facts are computed from, in one statement, for one plan
// (PlanGraph), for many (PlanGraphs) or for a set of tasks (TaskGraph). The
// pass needs more than a plan's own steps -- a blocker outside the plan, and
// whatever waits on a step from outside it -- and reading those one edge at a
// time is the query per row the pass replaces.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/core"
)

// taskGraphSQL is the one statement of a graph read. seed is the condition
// that picks the tasks the graph is about, over the tasks alias written as
// %s; the statement uses it three times, so its bound arguments are passed
// three times over (taskGraph does). It returns the seeds and, walking the
// edges both ways from them:
//
//   - up: every task a seed waits on, and every task an unfinished task on
//     the way waits on. A finished blocker is returned and not walked past:
//     what it waited on blocks nothing now.
//   - down: every unfinished task that waits on an unfinished seed, through
//     unfinished tasks only. A finished task holds nothing, so the walk
//     stops at it, and a finished dependent is not returned.
//
// So every edge of a seed, and of an unfinished task above a seed, ends at a
// returned task. The walk is one recursive query whose rows carry which way
// they still go (up, down): a seed goes both ways, a blocker only further
// up, a dependent only further down. A step that lands on a seed adds
// nothing (the seed is there, going at least as far), so it is left out,
// and a plan with no edge out of it costs no step at all. UNION drops a row
// seen before, so the walk ends on any edges, a cycle included. Each task
// leads with its depends-on ids as a JSON array, so the edges cost no second
// statement.
//
// The names tasks and task_deps are unqualified on purpose: on a filtered
// handle (view.go) they are the views that leave a locked project out, so
// the walk never enters one, and never crosses one either.
func taskGraphSQL(seed string) string {
	const unfinished = "status IN ('open','in_progress')"
	on := func(alias string) string { return strings.ReplaceAll(seed, "%s", alias) }
	return `WITH RECURSIVE tg(id, up, down) AS (
			SELECT s.id, 1, s.` + unfinished + ` FROM tasks s WHERE ` + on("s") + `
			UNION
			SELECT d.depends_on, b.` + unfinished + `, 0
			  FROM tg
			  JOIN task_deps d ON d.task_id = tg.id
			  JOIN tasks b ON b.id = d.depends_on
			 WHERE tg.up AND NOT (` + on("b") + `)
			UNION
			SELECT d.task_id, 0, 1
			  FROM tg
			  JOIN task_deps d ON d.depends_on = tg.id
			  JOIN tasks c ON c.id = d.task_id
			 WHERE tg.down AND c.` + unfinished + ` AND NOT (` + on("c") + `)
		)
		SELECT (SELECT json_group_array(e.depends_on) FROM task_deps e WHERE e.task_id = t.id),
		       ` + prefixCols("t", taskCols) + `
		  FROM tasks t
		 WHERE t.id IN (SELECT id FROM tg)
		 ORDER BY t.created_at ASC, t.id ASC`
}

// PlanGraph reads, in one statement, the tasks the graph pass needs for the
// plan slug in project (plans.GraphForPlan): the plan's steps, finished ones
// included, and the tasks outside the plan that its dependency edges reach
// (taskGraphSQL's walk), each with its DependsOn, oldest created first. A
// plan is keyed by its project and slug: the same slug in another project is
// read only where an edge leads there. A plan with no step reads as no task.
func PlanGraph(ctx context.Context, db *sql.DB, project, slug string) ([]core.Task, error) {
	if slug == "" {
		return nil, errors.New("store.PlanGraph: empty plan slug -- plan_slug='' rows are a project's off-plan tasks, which are no plan; name the tasks with TaskGraph")
	}
	tasks, err := taskGraph(ctx, db, `%s.project_slug = ? AND %s.plan_slug = ?`, project, slug)
	if err != nil {
		return nil, fmt.Errorf("store.PlanGraph: %w", err)
	}
	return tasks, nil
}

// planGraphBatch caps the plans per statement in PlanGraphs: two bound
// parameters each, comfortably under SQLite's limit.
const planGraphBatch = 200

// PlanGraphs is PlanGraph for many plans at once: one statement for every
// planGraphBatch plans, not one per plan, and for each plan exactly the tasks
// PlanGraph reads for it, oldest created first. The statement walks from
// every plan's steps together; each plan's own tasks are then picked out of
// what it read by the same walk (graphWalk). A plan with no step is absent
// from the answer.
func PlanGraphs(ctx context.Context, db *sql.DB, refs []PlanRef) (map[PlanRef][]core.Task, error) {
	out := make(map[PlanRef][]core.Task, len(refs))
	var plans []PlanRef
	asked := make(map[PlanRef]bool, len(refs))
	for _, r := range refs {
		if r.Slug == "" {
			return nil, errors.New("store.PlanGraphs: empty plan slug -- plan_slug='' rows are a project's off-plan tasks, which are no plan; name the tasks with TaskGraph")
		}
		if !asked[r] {
			asked[r] = true
			plans = append(plans, r)
		}
	}
	for start := 0; start < len(plans); start += planGraphBatch {
		batch := plans[start:min(start+planGraphBatch, len(plans))]
		args := make([]any, 0, 2*len(batch))
		for _, r := range batch {
			args = append(args, r.Project, r.Slug)
		}
		values := strings.TrimSuffix(strings.Repeat("(?,?),", len(batch)), ",")
		tasks, err := taskGraph(ctx, db, `(%s.project_slug, %s.plan_slug) IN (VALUES `+values+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("store.PlanGraphs: %w", err)
		}
		walk := newGraphWalk(tasks)
		for _, r := range batch {
			own := walk.from(func(t core.Task) bool { return t.ProjectSlug == r.Project && t.PlanSlug == r.Slug })
			if len(own) > 0 {
				out[r] = own
			}
		}
	}
	return out, nil
}

// graphWalk is taskGraphSQL's walk in memory, over the tasks one statement
// read for several plans together: from picks out of them what the statement
// would have read for one plan alone. It can, because the statement walked
// from that plan's steps too: every task and every edge the plan's own walk
// follows is among the tasks read.
type graphWalk struct {
	tasks []core.Task    // as read: oldest created first
	at    map[string]int // a task's place in tasks, by id
	// waiting is, for each task, the unfinished tasks that depend on it.
	waiting [][]int
}

// newGraphWalk indexes tasks for from.
func newGraphWalk(tasks []core.Task) graphWalk {
	w := graphWalk{tasks: tasks, at: make(map[string]int, len(tasks)), waiting: make([][]int, len(tasks))}
	for i, t := range tasks {
		w.at[t.ID] = i
	}
	for i, t := range tasks {
		if t.Status.Closed() {
			continue
		}
		for _, dep := range t.DependsOn {
			if j, ok := w.at[dep]; ok {
				w.waiting[j] = append(w.waiting[j], i)
			}
		}
	}
	return w
}

// from returns the tasks taskGraphSQL reads from the seeds seed picks, in
// the order they were read, by its rule: a seed goes both ways, up whatever
// its status and down while it is unfinished; a blocker is taken and goes
// further up while it is unfinished; an unfinished dependent is taken and
// goes further down.
func (w graphWalk) from(seed func(core.Task) bool) []core.Task {
	const up, down = 1, 2
	in := make([]bool, len(w.tasks))
	walked := make([]uint8, len(w.tasks)) // the ways already walked from a task
	type hop struct {
		at   int
		ways uint8
	}
	var queue []hop
	push := func(i int, ways uint8) {
		if ways &^= walked[i]; ways != 0 {
			walked[i] |= ways
			queue = append(queue, hop{i, ways})
		}
	}
	for i, t := range w.tasks {
		if !seed(t) {
			continue
		}
		in[i] = true
		if t.Status.Closed() {
			push(i, up)
		} else {
			push(i, up|down)
		}
	}
	for len(queue) > 0 {
		h := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if h.ways&up != 0 {
			for _, dep := range w.tasks[h.at].DependsOn {
				j, ok := w.at[dep]
				if !ok {
					continue
				}
				in[j] = true
				if !w.tasks[j].Status.Closed() {
					push(j, up)
				}
			}
		}
		if h.ways&down != 0 {
			for _, j := range w.waiting[h.at] {
				in[j] = true
				push(j, down)
			}
		}
	}
	var out []core.Task
	for i, t := range w.tasks {
		if in[i] {
			out = append(out, t)
		}
	}
	return out
}

// TaskGraph is PlanGraph's read from a set of tasks instead of a plan's
// steps (plans.GraphForTasks): the tasks named by ids, and the tasks their
// dependency edges reach, each once, oldest created first. One statement per
// depsBatchSize ids; an id that names no task is absent.
func TaskGraph(ctx context.Context, db *sql.DB, ids []string) ([]core.Task, error) {
	ids = dedupeStrings(ids)
	var out []core.Task
	seen := make(map[string]bool, len(ids))
	for start := 0; start < len(ids); start += depsBatchSize {
		batch := ids[start:min(start+depsBatchSize, len(ids))]
		args := make([]any, len(batch))
		for i, id := range batch {
			args[i] = id
		}
		tasks, err := taskGraph(ctx, db, `%s.id IN (`+placeholders(len(batch))+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("store.TaskGraph: %w", err)
		}
		for _, t := range tasks {
			if !seen[t.ID] {
				seen[t.ID] = true
				out = append(out, t)
			}
		}
	}
	if len(ids) > depsBatchSize {
		slices.SortStableFunc(out, func(a, b core.Task) int {
			if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		})
	}
	return out, nil
}

// taskGraph runs taskGraphSQL over seed, whose bound arguments are args, and
// scans its rows: each task with its DependsOn sorted by id, the order
// dependsOnForTasks yields.
func taskGraph(ctx context.Context, db *sql.DB, seed string, args ...any) ([]core.Task, error) {
	rows, err := db.QueryContext(ctx, taskGraphSQL(seed), slices.Concat(args, args, args)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []core.Task
	for rows.Next() {
		var deps string
		t, err := scanTask(rows, &deps)
		if err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		if err := json.Unmarshal([]byte(deps), &t.DependsOn); err != nil {
			return nil, fmt.Errorf("task %q: depends-on list: %w", t.ID, err)
		}
		if len(t.DependsOn) == 0 {
			t.DependsOn = nil // as scanTasksWithDeps leaves a task with no edge
		}
		slices.Sort(t.DependsOn)
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
