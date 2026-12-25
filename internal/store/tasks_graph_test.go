package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	sqlite "modernc.org/sqlite"

	"github.com/arctop/seamless/internal/core"
)

// tgQueryLog records the text of every statement a counting handle runs.
type tgQueryLog struct {
	mu      sync.Mutex
	queries []string
}

func (l *tgQueryLog) add(q string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.queries = append(l.queries, q)
}

// take returns the statements logged so far and starts over.
func (l *tgQueryLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.queries
	l.queries = nil
	return out
}

// tgConnector opens SQLite connections whose queries are logged.
type tgConnector struct {
	driver.Connector
	log *tgQueryLog
}

func (c tgConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &tgConn{Conn: conn, log: c.log}, nil
}

// tgConn logs each query and passes it on. database/sql reaches a statement
// through QueryContext when the connection offers it, so one db.QueryContext
// is one entry.
type tgConn struct {
	driver.Conn
	log *tgQueryLog
}

func (c *tgConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.log.add(query)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c *tgConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func (c *tgConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	c.log.add(query)
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
}

func (c *tgConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

// tgCountingDB opens a second handle on the database at path whose queries
// are logged, beside the handle the test seeds through.
func tgCountingDB(t *testing.T, path string) (*sql.DB, *tgQueryLog) {
	t.Helper()
	inner, err := sqlite.NewConnector(dsn(path))
	require.NoError(t, err)
	log := &tgQueryLog{}
	db := sql.OpenDB(tgConnector{Connector: inner, log: log})
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.PingContext(context.Background()))
	log.take()
	return db, log
}

// tgBase is the oldest created_at a fixture task gets.
var tgBase = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// tgTask creates a task and returns its id: an open step of plan in project
// (plan "" is off-plan), created seq minutes after tgBase, waiting on deps;
// mut adjusts it before it is written.
func tgTask(t *testing.T, db *sql.DB, project, plan, title string, seq int, mut func(*core.Task), deps ...string) string {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	at := tgBase.Add(time.Duration(seq) * time.Minute)
	k := core.Task{ID: id, ProjectSlug: project, PlanSlug: plan, Title: title, Body: "body of " + title,
		Status: core.TaskOpen, CreatedBy: "test", DependsOn: deps, CreatedAt: at, UpdatedAt: at}
	if mut != nil {
		mut(&k)
	}
	require.NoError(t, CreateTask(context.Background(), db, k))
	return id
}

// tgClosed marks a fixture task done or dropped as it is created.
func tgClosed(status core.TaskStatus) func(*core.Task) {
	return func(k *core.Task) {
		at := k.CreatedAt.Add(time.Hour)
		k.Status, k.ClosedAt = status, &at
	}
}

// tgTitles is the titles of tasks, in their order.
func tgTitles(tasks []core.Task) []string {
	out := make([]string, 0, len(tasks))
	for _, k := range tasks {
		out = append(out, k.Title)
	}
	return out
}

// PlanGraph reads the plan's steps and what their edges reach, and no
// further: a finished blocker is read and not walked past, an unfinished one
// is walked through, an unfinished dependent is followed to the end of its
// chain, and a finished dependent is neither read nor walked past.
func TestPlanGraph_ReadsThePlanAndWhatItsEdgesReach(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	// Above the plan: an old finished task, a finished blocker that waited on
	// it, and an unfinished blocker with a blocker of its own.
	ancient := tgTask(t, db, "example-ops", "", "ancient history", 0, tgClosed(core.TaskDone))
	doneUp := tgTask(t, db, "example-ops", "", "finished blocker", 1, tgClosed(core.TaskDone), ancient)
	far := tgTask(t, db, "example-web", "other", "far blocker", 2, nil)
	openUp := tgTask(t, db, "example-web", "other", "open blocker", 3, nil, far)
	// The plan: a done step, two open ones, a dropped one.
	s1 := tgTask(t, db, "example-ops", "move", "step one", 4, tgClosed(core.TaskDone), doneUp)
	s2 := tgTask(t, db, "example-ops", "move", "step two", 5, nil, s1, openUp)
	s3 := tgTask(t, db, "example-ops", "move", "step three", 6, nil, s2)
	tgTask(t, db, "example-ops", "move", "step dropped", 7, tgClosed(core.TaskDropped), s2)
	// Below it: a chain of unfinished tasks outside the plan, a finished
	// dependent, and a task behind that finished one.
	below := tgTask(t, db, "example-ops", "", "waits on step three", 8, nil, s3)
	tgTask(t, db, "example-web", "", "waits further", 9, nil, below)
	closedBelow := tgTask(t, db, "example-ops", "", "finished dependent", 10, tgClosed(core.TaskDone), s3)
	tgTask(t, db, "example-ops", "", "behind the finished dependent", 11, nil, closedBelow)
	// The same slug in another project is another plan, and nothing here
	// leads to it; an unrelated task is never read.
	tgTask(t, db, "example-web", "move", "the other project's step", 12, nil)
	tgTask(t, db, "example-ops", "", "unrelated", 13, nil)

	got, err := PlanGraph(ctx, db, "example-ops", "move")
	require.NoError(t, err)
	require.Equal(t, []string{
		"finished blocker", "far blocker", "open blocker",
		"step one", "step two", "step three", "step dropped",
		"waits on step three", "waits further",
	}, tgTitles(got), "oldest created first")

	// Each row is the task as every other read returns it, edges included.
	want, err := ListTasksForPlan(ctx, db, "example-ops", "", "move")
	require.NoError(t, err)
	byID := map[string]core.Task{}
	for _, k := range got {
		byID[k.ID] = k
	}
	for _, k := range want {
		require.Equal(t, k, byID[k.ID], k.Title)
	}
	require.Equal(t, []string{ancient}, byID[doneUp].DependsOn, "a finished blocker keeps its edge; the task behind it is not read")
	require.NotContains(t, byID, ancient)
	require.Nil(t, byID[far].DependsOn, "no edge reads as nil, as every other read leaves it")

	none, err := PlanGraph(ctx, db, "example-ops", "no-such-plan")
	require.NoError(t, err)
	require.Empty(t, none)
	_, err = PlanGraph(ctx, db, "example-ops", "")
	require.Error(t, err, "the project's off-plan tasks are no plan")
}

// One statement per plan, whatever the plan holds: three steps or sixty with
// blockers and dependents outside it. And the statement is the walk.
func TestPlanGraph_OneStatementPerPlan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := OpenFresh(t, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()

	prev := tgTask(t, db, "example-ops", "small", "small 0", 0, nil)
	for i := 1; i < 3; i++ {
		prev = tgTask(t, db, "example-ops", "small", fmt.Sprintf("small %d", i), i, nil, prev)
	}
	outside := tgTask(t, db, "example-web", "", "outside blocker", 100, nil)
	prev = tgTask(t, db, "example-ops", "large", "large 0", 101, nil, outside)
	for i := 1; i < 60; i++ {
		prev = tgTask(t, db, "example-ops", "large", fmt.Sprintf("large %d", i), 101+i, nil, prev)
		tgTask(t, db, "example-web", "", fmt.Sprintf("waits on large %d", i), 300+i, nil, prev)
	}

	counted, log := tgCountingDB(t, path)
	small, err := PlanGraph(ctx, counted, "example-ops", "small")
	require.NoError(t, err)
	require.Len(t, small, 3)
	queries := log.take()
	require.Len(t, queries, 1, "three steps: one statement")
	require.Contains(t, queries[0], "WITH RECURSIVE")

	large, err := PlanGraph(ctx, counted, "example-ops", "large")
	require.NoError(t, err)
	require.Len(t, large, 60+1+59)
	require.Len(t, log.take(), 1, "sixty steps, a blocker and 59 dependents outside the plan: still one statement")

	// The reads it replaces cost a statement per step past the first two.
	_, err = ListTasksForPlan(ctx, counted, "example-ops", "", "large")
	require.NoError(t, err)
	require.Len(t, log.take(), 2, "the steps and their edges, and nothing outside the plan")
	_, err = TasksBlockedBy(ctx, counted, prev)
	require.NoError(t, err)
	require.Len(t, log.take(), 2, "one task's dependents: two statements for each task asked")
}

// The walk ends on edges the store would have refused: a cycle written
// straight into the table reads once around, each task once.
func TestPlanGraph_EndsOnACycle(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	a := tgTask(t, db, "example-ops", "loop", "a", 0, nil)
	b := tgTask(t, db, "example-ops", "loop", "b", 1, nil, a)
	c := tgTask(t, db, "example-web", "", "c outside the plan", 2, nil, b)
	_, err := UpdateTask(ctx, db, a, TaskPatch{AddDependsOn: []string{c}}, "", time.Now().UTC())
	require.ErrorIs(t, err, ErrTaskCycle, "the store refuses the edge")
	_, err = db.ExecContext(ctx, `INSERT INTO task_deps (task_id, depends_on) VALUES (?, ?)`, a, c)
	require.NoError(t, err)

	got, err := PlanGraph(ctx, db, "example-ops", "loop")
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b", "c outside the plan"}, tgTitles(got))
	require.Equal(t, []string{c}, got[0].DependsOn)
}

// A filtered handle leaves a locked project's tasks and their edges out of
// the walk itself: its blocker, its dependent, and whatever lies past it are
// absent, never read and dropped afterwards.
func TestPlanGraph_ALockedProjectIsAbsent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := OpenFresh(t, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	secretUp := tgTask(t, db, "example-finance", "", "locked blocker", 0, nil)
	gate := tgTask(t, db, "example-ops", "move", "the gate", 1, func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign"}
	})
	step := tgTask(t, db, "example-ops", "move", "the step", 2, nil, gate, secretUp)
	secretDown := tgTask(t, db, "example-finance", "", "locked dependent", 3, nil, gate)
	tgTask(t, db, "example-ops", "", "past the locked dependent", 4, nil, secretDown)
	tgTask(t, db, "example-ops", "", "open dependent", 5, nil, step)

	all, err := PlanGraph(ctx, db, "example-ops", "move")
	require.NoError(t, err)
	require.Equal(t, []string{"locked blocker", "the gate", "the step", "locked dependent", "past the locked dependent", "open dependent"},
		tgTitles(all), "the owner's handle reads it all")

	view, err := OpenView(path, []string{"example-finance"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	seen, err := PlanGraph(ctx, view, "example-ops", "move")
	require.NoError(t, err)
	require.Equal(t, []string{"the gate", "the step", "open dependent"}, tgTitles(seen))
	for _, k := range seen {
		require.NotContains(t, k.DependsOn, secretUp, "the edge to a locked task is absent too")
	}
	hidden, err := PlanGraph(ctx, view, "example-finance", "anything")
	require.NoError(t, err)
	require.Empty(t, hidden)
}

// TaskGraph reads the same walk from tasks named by id: the tasks, what they
// wait on and what waits on them; each once however many seeds reach it; an
// id that names nothing is absent; and a set past one batch still reads
// oldest first.
func TestTaskGraph_ReadsFromTasksNamedByID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := OpenFresh(t, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	gate := tgTask(t, db, "example-ops", "", "gate", 0, func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign"}
	})
	first := tgTask(t, db, "example-ops", "", "first", 1, nil, gate)
	second := tgTask(t, db, "example-web", "", "second", 2, nil, first)
	ready := tgTask(t, db, "example-ops", "", "ready", 3, nil)
	tgTask(t, db, "example-ops", "", "unrelated", 4, nil)

	got, err := TaskGraph(ctx, db, []string{gate, ready, gate, "", "01NOSUCHTASK00000000000000"})
	require.NoError(t, err)
	require.Equal(t, []string{"gate", "first", "second", "ready"}, tgTitles(got))
	require.Equal(t, []string{first}, got[2].DependsOn)

	got, err = TaskGraph(ctx, db, []string{second})
	require.NoError(t, err)
	require.Equal(t, []string{"gate", "first", "second"}, tgTitles(got), "from the far end: everything it waits on")

	none, err := TaskGraph(ctx, db, nil)
	require.NoError(t, err)
	require.Empty(t, none)

	// Past one batch: a statement per batch, each task once, oldest first.
	ids := []string{second}
	for i := range depsBatchSize + 10 {
		ids = append(ids, tgTask(t, db, "example-ops", "", fmt.Sprintf("bulk %04d", i), 10+i, nil))
	}
	ids = append(ids, gate)
	counted, log := tgCountingDB(t, path)
	got, err = TaskGraph(ctx, counted, ids)
	require.NoError(t, err)
	require.Len(t, log.take(), 2, "one statement per batch of ids")
	require.Len(t, got, 3+depsBatchSize+10, "gate, first and second once, and the bulk")
	require.True(t, slices.IsSortedFunc(got, func(a, b core.Task) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	}), "oldest created first across the batches")
}

// PlanGraphs answers many plans from one statement, and for each plan
// exactly what PlanGraph reads for it alone: plans whose edges cross each
// other, the same slug in two projects, finished steps, tasks outside every
// plan, and a cycle.
func TestPlanGraphs_EachPlanAsPlanGraphReadsIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := OpenFresh(t, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	gate := func(k *core.Task) { k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign"} }

	x0 := tgTask(t, db, "example-ops", "", "x0 done, off-plan", 0, tgClosed(core.TaskDone))
	x1 := tgTask(t, db, "example-ops", "", "x1 off-plan blocker", 1, nil, x0)
	a1 := tgTask(t, db, "example-ops", "alpha", "a1", 2, tgClosed(core.TaskDone))
	a2 := tgTask(t, db, "example-ops", "alpha", "a2", 3, nil, a1, x1)
	a3 := tgTask(t, db, "example-ops", "alpha", "a3 gate", 4, gate)
	a4 := tgTask(t, db, "example-ops", "alpha", "a4", 5, nil, a2, a3)
	tgTask(t, db, "example-ops", "alpha", "a5 dropped", 6, tgClosed(core.TaskDropped), a4)
	b1 := tgTask(t, db, "example-ops", "beta", "b1 waits on alpha", 7, nil, a4)
	b2 := tgTask(t, db, "example-ops", "beta", "b2", 8, nil, b1)
	b3 := tgTask(t, db, "example-ops", "beta", "b3 done early", 9, tgClosed(core.TaskDone), b2)
	tgTask(t, db, "example-ops", "beta", "b4 behind the done step", 10, nil, b3)
	c1 := tgTask(t, db, "example-web", "alpha", "c1 the other project's alpha", 11, nil)
	tgTask(t, db, "example-web", "alpha", "c2 waits on both alphas", 12, nil, c1, a2)
	y1 := tgTask(t, db, "example-web", "", "y1 off-plan, waits on beta", 13, nil, b2)
	tgTask(t, db, "example-web", "", "y2 off-plan, waits on y1", 14, nil, y1)
	d1 := tgTask(t, db, "example-ops", "delta", "d1", 15, nil)
	d2 := tgTask(t, db, "example-ops", "delta", "d2", 16, nil, d1)
	_, err = db.ExecContext(ctx, `INSERT INTO task_deps (task_id, depends_on) VALUES (?, ?)`, d1, d2)
	require.NoError(t, err)
	e0 := tgTask(t, db, "example-web", "", "e0 done, off-plan", 17, tgClosed(core.TaskDone), x0)
	tgTask(t, db, "example-web", "epsilon", "e1 all done", 18, tgClosed(core.TaskDone), e0)
	tgTask(t, db, "example-ops", "", "unrelated", 19, nil)

	refs := []PlanRef{
		{Project: "example-ops", Slug: "alpha"}, {Project: "example-ops", Slug: "beta"},
		{Project: "example-web", Slug: "alpha"}, {Project: "example-ops", Slug: "delta"},
		{Project: "example-web", Slug: "epsilon"},
	}
	counted, log := tgCountingDB(t, path)
	all, err := PlanGraphs(ctx, counted, append(refs, PlanRef{Project: "example-web", Slug: "no-such-plan"}, refs[0]))
	require.NoError(t, err)
	require.Len(t, log.take(), 1, "five plans, one named twice, one that is not there: one statement")
	require.Len(t, all, len(refs), "a plan with no step is absent")
	want := map[string][]string{
		"example-ops/alpha": {"x0 done, off-plan", "x1 off-plan blocker", "a1", "a2", "a3 gate", "a4", "a5 dropped",
			"b1 waits on alpha", "b2", "c2 waits on both alphas", "y1 off-plan, waits on beta", "y2 off-plan, waits on y1"},
		"example-ops/beta": {"x0 done, off-plan", "x1 off-plan blocker", "a1", "a2", "a3 gate", "a4",
			"b1 waits on alpha", "b2", "b3 done early", "b4 behind the done step", "y1 off-plan, waits on beta", "y2 off-plan, waits on y1"},
		"example-web/alpha":   {"x0 done, off-plan", "x1 off-plan blocker", "a1", "a2", "c1 the other project's alpha", "c2 waits on both alphas"},
		"example-ops/delta":   {"d1", "d2"},
		"example-web/epsilon": {"e0 done, off-plan", "e1 all done"},
	}
	for _, r := range refs {
		alone, err := PlanGraph(ctx, db, r.Project, r.Slug)
		require.NoError(t, err)
		require.Equal(t, want[r.Project+"/"+r.Slug], tgTitles(alone), "%s/%s read alone", r.Project, r.Slug)
		require.Equal(t, alone, all[r], "%s/%s: together as alone, task for task", r.Project, r.Slug)
	}

	none, err := PlanGraphs(ctx, db, nil)
	require.NoError(t, err)
	require.Empty(t, none)
	_, err = PlanGraphs(ctx, db, []PlanRef{{Project: "example-ops"}})
	require.Error(t, err, "the project's off-plan tasks are no plan")

	// Past one batch: a statement per batch.
	many := slices.Clone(refs)
	for i := range planGraphBatch {
		many = append(many, PlanRef{Project: "example-ops", Slug: fmt.Sprintf("absent-%03d", i)})
	}
	log.take()
	got, err := PlanGraphs(ctx, counted, many)
	require.NoError(t, err)
	require.Len(t, log.take(), 2, "one statement per batch of plans")
	require.Len(t, got, len(refs))
	for _, r := range refs {
		require.Equal(t, all[r], got[r])
	}
}
