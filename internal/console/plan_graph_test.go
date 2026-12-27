package console

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	sqlite "modernc.org/sqlite"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The graph pass on the console (plan:console-next, step P1): a gate's "holds
// N" counts the whole chain behind it, a plan page's JSON carries the edges
// and the pass's facts, Now's "unblocks N" comes from one batched read, and
// none of it costs a query per row, or per plan.

// pgQueryLog records the text of every statement a counting handle runs.
type pgQueryLog struct {
	mu      sync.Mutex
	queries []string
}

func (l *pgQueryLog) add(q string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.queries = append(l.queries, q)
}

// take returns the statements logged so far and starts over.
func (l *pgQueryLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.queries
	l.queries = nil
	return out
}

// pgConnector opens SQLite connections whose queries are logged.
type pgConnector struct {
	driver.Connector
	log *pgQueryLog
}

func (c pgConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &pgConn{Conn: conn, log: c.log}, nil
}

// pgConn logs each query and passes it on: database/sql reaches a statement
// through QueryContext when the connection offers it, so one read is one
// entry.
type pgConn struct {
	driver.Conn
	log *pgQueryLog
}

func (c *pgConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.log.add(query)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c *pgConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func (c *pgConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	c.log.add(query)
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
}

func (c *pgConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

// pgCountedConsole builds a console whose every read goes through a handle
// that logs its statements, and returns a second handle on the same database
// to seed through, the console's mux and the log.
func pgCountedConsole(t *testing.T) (*sql.DB, *http.ServeMux, *pgQueryLog) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "seam.db")
	seed, err := storetest.OpenFresh(t, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = seed.Close() })
	inner, err := sqlite.NewConnector("file:" + url.PathEscape(path) +
		"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	log := &pgQueryLog{}
	counted := sql.OpenDB(pgConnector{Connector: inner, log: log})
	counted.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = counted.Close() })
	svc, err := New(Config{
		DB: counted, Events: events.NewRecorder(counted), APIKey: testKey,
		Retrieve: retrieve.New(counted, nil, config.Defaults().Budgets, nil),
		Level:    "advanced",
	})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	return seed, mux, log
}

// pgStatements fetches path once to warm whatever a first request reads once,
// then again, and returns the statements of the second request.
func pgStatements(t *testing.T, mux *http.ServeMux, log *pgQueryLog, path string) []string {
	t.Helper()
	require.Equal(t, http.StatusOK, getPeek(t, mux, path).Code, path)
	log.take()
	require.Equal(t, http.StatusOK, getPeek(t, mux, path).Code, path)
	return log.take()
}

// pgWalks counts the graph reads among statements.
func pgWalks(statements []string) int {
	n := 0
	for _, q := range statements {
		if strings.Contains(q, "WITH RECURSIVE tg(") {
			n++
		}
	}
	return n
}

// pgGate marks a fixture task as a gate the owner answers.
func pgGate(what string) func(*core.Task) {
	return func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: what}
	}
}

// pgPlanJSON is a plan page's JSON as a reader outside the console sees it.
type pgPlanJSON struct {
	Tasks []struct {
		ID string `json:"id"`
	} `json:"tasks"`
	Graph *struct {
		Edges []struct {
			Task      string `json:"task"`
			DependsOn string `json:"dependsOn"`
		} `json:"edges"`
		Layers              [][]string `json:"layers"`
		Start               []string   `json:"start"`
		NoDependencyBetween []string   `json:"noDependencyBetween"`
		Steps               []struct {
			ID       string   `json:"id"`
			Outside  bool     `json:"outside"`
			Layer    int      `json:"layer"`
			Ready    bool     `json:"ready"`
			Unblocks int      `json:"unblocks"`
			HeldBy   []string `json:"heldBy"`
		} `json:"steps"`
		Gates []struct {
			ID    string   `json:"id"`
			Own   bool     `json:"own"`
			Holds []string `json:"holds"`
		} `json:"gates"`
		LongestChain []string `json:"longestChain"`
		Cycle        []string `json:"cycle"`
		Outside      []struct {
			ID      string   `json:"id"`
			Title   string   `json:"title"`
			Project string   `json:"project"`
			Plan    string   `json:"plan"`
			Status  string   `json:"status"`
			Word    taskWord `json:"word"`
		} `json:"outside"`
	} `json:"graph"`
}

// The review fixture's shape (ops-storage-migration): a gate holds the step
// that names it, and that step holds another. The gate's row says "holds 2
// steps" on the plan's page and in the board's opened card, names both in its title,
// nearest first, and the page's JSON carries the edges and what the pass
// reads from them.
func TestPgPlan_AGateHoldsTheWholeChainBehindIt(t *testing.T) {
	db, mgr, mux := newConsoleWithFiles(t)
	ctx := context.Background()
	now := time.Now().UTC()
	_, err := store.EnsureProject(ctx, db, "example-ops", "example-ops")
	require.NoError(t, err)
	pvbNote(t, mgr, "example-ops", "plan-storage", "Storage migration", "storage", now.Add(-time.Hour))
	at := func(minutes int) time.Time { return now.Add(time.Duration(minutes-60) * time.Minute) }
	done := pvbStep(t, db, "example-ops", "storage", "inventory the disks", at(0), func(k *core.Task) {
		closed := at(5)
		k.Status, k.ClosedAt = core.TaskDone, &closed
	})
	bench := pvbStep(t, db, "example-ops", "storage", "benchmark the pool", at(1), func(k *core.Task) { k.DependsOn = []string{done} })
	gate := pvbStep(t, db, "example-ops", "storage", "approve the window", at(2), pgGate("approve the window"))
	migrate := pvbStep(t, db, "example-ops", "storage", "run the migration", at(3), func(k *core.Task) {
		k.DependsOn = []string{bench, gate}
	})
	verify := pvbStep(t, db, "example-ops", "storage", "verify a restore", at(4), func(k *core.Task) { k.DependsOn = []string{migrate} })

	for _, path := range []string{"/console/plans/storage?project=example-ops", "/console/plans/storage?project=example-ops&steps=1"} {
		page := getHTMLBody(t, mux, path)
		row := opRow(t, page, gate)
		require.Contains(t, row, "holds 2 steps</span>", "%s: the step that names the gate, and the step behind that one", path)
		require.Contains(t, row, `title="holds run the migration · verify a restore"`, "%s: both named, nearest first", path)
		require.NotContains(t, row, "</svg>unblocks", "a gate holds; it does not unblock")
		require.Contains(t, opRow(t, page, bench), "unblocks 2</span>", "%s: a step's chip counts the whole chain too, as its JSON and Now do", path)
		require.Contains(t, opRow(t, page, bench), `title="unblocks run the migration · verify a restore"`, path)
	}

	var d pgPlanJSON
	getJSON(t, mux, "/console/plans/storage?project=example-ops&format=json", &d)
	require.Len(t, d.Tasks, 5, "the steps are listed as before")
	require.NotNil(t, d.Graph)
	g := d.Graph
	edges := make([]string, 0, len(g.Edges))
	for _, e := range g.Edges {
		edges = append(edges, e.Task+">"+e.DependsOn)
	}
	require.ElementsMatch(t, []string{bench + ">" + done, migrate + ">" + bench, migrate + ">" + gate, verify + ">" + migrate}, edges,
		"every edge, a finished step's included")
	require.Equal(t, [][]string{{bench, gate}, {migrate}, {verify}}, g.Layers)
	require.Equal(t, []string{bench}, g.Start)
	require.Equal(t, []string{bench}, g.NoDependencyBetween)
	require.Equal(t, []string{bench, migrate, verify}, g.LongestChain)
	require.Empty(t, g.Cycle)
	require.Len(t, g.Gates, 1)
	require.Equal(t, gate, g.Gates[0].ID)
	require.False(t, g.Gates[0].Own)
	require.Equal(t, []string{migrate, verify}, g.Gates[0].Holds)
	facts := map[string]int{}
	for _, f := range g.Steps {
		facts[f.ID] = f.Unblocks
		if f.ID == verify || f.ID == migrate {
			require.Equal(t, []string{gate}, f.HeldBy, "the step behind the held step is held by the gate too")
		}
	}
	require.Equal(t, map[string]int{bench: 2, gate: 2, migrate: 1, verify: 0}, facts, "no fact for the finished step")
	require.Empty(t, g.Outside)

	// A plan with a narrative and no step has no graph.
	pvbNote(t, mgr, "example-ops", "plan-empty", "Nothing yet", "empty", now)
	var empty map[string]json.RawMessage
	getJSON(t, mux, "/console/plans/empty?project=example-ops&format=json", &empty)
	require.NotContains(t, empty, "graph")
}

// A plan's graph reaches outside it: a blocker in another project leads the
// layers and is named in the JSON's outside list with its word, a task that
// waits on a step from outside the plan counts in what the step unblocks and
// in what the gate holds, and two steps that can both start are said to have
// no dependency between them.
func TestPgPlan_TheGraphNamesTheTasksOutsideThePlan(t *testing.T) {
	db, mgr, mux := newConsoleWithFiles(t)
	now := time.Now().UTC()
	pvbNote(t, mgr, "example-ops", "plan-rollout", "Rollout", "rollout", now.Add(-time.Hour))
	at := func(minutes int) time.Time { return now.Add(time.Duration(minutes-60) * time.Minute) }
	off := func(project, title string, minutes int, deps ...string) string {
		return opTask(t, db, project, title, func(k *core.Task) {
			k.CreatedAt, k.UpdatedAt, k.DependsOn = at(minutes), at(minutes), deps
		})
	}
	upstream := off("example-web", "ship the web build", 0)
	first := pvbStep(t, db, "example-ops", "rollout", "stage the build", at(1), func(k *core.Task) { k.DependsOn = []string{upstream} })
	gate := pvbStep(t, db, "example-ops", "rollout", "sign off the rollout", at(2), pgGate("sign off"))
	last := pvbStep(t, db, "example-ops", "rollout", "roll out", at(3), func(k *core.Task) { k.DependsOn = []string{first, gate} })
	free1 := pvbStep(t, db, "example-ops", "rollout", "write the notes", at(4), nil)
	free2 := pvbStep(t, db, "example-ops", "rollout", "warn the on-call", at(5), nil)
	downstream := off("example-web", "announce the rollout", 6, last)
	further := off("example-web", "close the milestone", 7, downstream)

	var d pgPlanJSON
	getJSON(t, mux, "/console/plans/rollout?project=example-ops&format=json", &d)
	require.NotNil(t, d.Graph)
	g := d.Graph
	require.Equal(t, [][]string{{upstream, gate, free1, free2}, {first}, {last}}, g.Layers,
		"the blocker outside the plan is where the plan's work begins; what waits on the plan from outside has no layer")
	require.Equal(t, []string{free1, free2}, g.Start, "the blocker outside the plan is not the plan's to start")
	require.Equal(t, []string{free1, free2}, g.NoDependencyBetween)
	require.Equal(t, []string{upstream, first, last}, g.LongestChain)
	require.Len(t, g.Gates, 1)
	require.Equal(t, []string{last, downstream, further}, g.Gates[0].Holds, "the tasks outside the plan that wait on the held step")
	for _, f := range g.Steps {
		switch f.ID {
		case upstream:
			require.True(t, f.Outside)
			require.Equal(t, 4, f.Unblocks)
			require.Equal(t, 0, f.Layer)
		case last:
			require.Equal(t, 2, f.Unblocks)
		case downstream:
			require.True(t, f.Outside)
			require.Equal(t, -1, f.Layer)
		}
	}
	outside := map[string]string{}
	for _, o := range g.Outside {
		outside[o.ID] = o.Project + "|" + o.Title + "|" + o.Word.Key
	}
	require.Equal(t, map[string]string{
		upstream:   "example-web|ship the web build|" + wordReady,
		downstream: "example-web|announce the rollout|" + wordBlocked,
		further:    "example-web|close the milestone|" + wordBlocked,
	}, outside)

	// The page's rows read the blocker outside the plan from the same read.
	page := getHTMLBody(t, mux, "/console/plans/rollout?project=example-ops")
	require.Contains(t, opRow(t, page, first), `title="blocked by ship the web build`)
	require.Contains(t, opRow(t, page, gate), "holds 1 step here and 2 outside the plan</span>")
}

// One graph read and no statement per row: a plan's page costs the same
// statements with three steps as with forty, gates and tasks outside the
// plan included; the board reads every plan's graph in one statement, and
// costs nothing more for one more plan or for more steps.
func TestPgQueries_OneReadAndNonePerRow(t *testing.T) {
	db, mux, log := pgCountedConsole(t)
	now := time.Now().UTC()
	at := func(minutes int) time.Time { return now.Add(time.Duration(minutes-600) * time.Minute) }
	chain := func(plan string, n, from int) []string {
		var ids []string
		for i := range n {
			ids = append(ids, pvbStep(t, db, "example-ops", plan, fmt.Sprintf("%s step %d", plan, i), at(from+i), func(k *core.Task) {
				if i > 0 {
					k.DependsOn = []string{ids[i-1]}
				}
			}))
		}
		return ids
	}
	chain("pg-small", 3, 0)
	// A second plan with a gate: its card opens with its rows on the board
	// from the start, so the board already reads what an open card reads.
	other := chain("pg-other", 3, 10)
	otherGate := pvbStep(t, db, "example-ops", "pg-other", "pg-other gate", at(20), func(k *core.Task) {
		pgGate("answer")(k)
		k.DependsOn = []string{other[2]}
	})
	// A step behind that gate: the rows that wait on the owner (the board's
	// frame) read what a gate holds once something does, so the two-plan
	// board has such a step too.
	pvbStep(t, db, "example-ops", "pg-other", "pg-other after the gate", at(21), func(k *core.Task) { k.DependsOn = []string{otherGate} })

	smallPage := pgStatements(t, mux, log, "/console/plans/pg-small?project=example-ops")
	require.Equal(t, 1, pgWalks(smallPage), "a plan's page: one graph read")
	twoPlans := pgStatements(t, mux, log, "/console/plans")
	require.Equal(t, 1, pgWalks(twoPlans), "the board: one graph read for both plans")

	// A third plan: forty steps in a chain, a gate every tenth step, a
	// blocker outside the plan for every fifth, and a task outside the plan
	// waiting on every fourth.
	var large []string
	for i := range 40 {
		id := pvbStep(t, db, "example-ops", "pg-large", fmt.Sprintf("large step %d", i), at(100+i), func(k *core.Task) {
			if i > 0 {
				k.DependsOn = []string{large[i-1]}
			}
			if i%10 == 9 {
				pgGate("answer")(k)
			}
			if i%5 == 2 {
				k.DependsOn = append(k.DependsOn, opTask(t, db, "example-web", fmt.Sprintf("blocker of %d", i), nil))
			}
		})
		large = append(large, id)
		if i%4 == 3 {
			opTask(t, db, "example-web", fmt.Sprintf("waits on %d", i), func(k *core.Task) { k.DependsOn = []string{id} })
		}
	}
	largePage := pgStatements(t, mux, log, "/console/plans/pg-large?project=example-ops")
	require.Equal(t, 1, pgWalks(largePage))
	require.Len(t, largePage, len(smallPage),
		"forty steps, four gates, eight blockers and ten dependents outside the plan: the statements of a three-step plan's page")
	body := getHTMLBody(t, mux, "/console/plans/pg-large?project=example-ops")
	require.Contains(t, opRow(t, body, large[9]), "holds 27 steps here and 8 outside the plan</span>",
		"the 30 steps behind the first gate less the 3 gates among them, and the 8 tasks outside the plan that wait on them")

	threePlans := pgStatements(t, mux, log, "/console/plans")
	require.Equal(t, 1, pgWalks(threePlans))
	require.Len(t, threePlans, len(twoPlans), "one more plan, forty steps of it: no more statements on the board")

	// More steps on a plan the board already lists: nothing more.
	chain("pg-other", 12, 200)
	grown := pgStatements(t, mux, log, "/console/plans")
	require.Len(t, grown, len(threePlans), "twelve more steps on a listed plan cost the board no statement")
	t.Logf("a plan's page: %d statements with 3 steps, %d with 40; the board: %d with 2 plans, %d with 3, %d with 12 more steps",
		len(smallPage), len(largePage), len(twoPlans), len(threePlans), len(grown))
}

// Now reads what its ready rows unblock once: the page costs the same
// statements with one ready row as with twelve that each hold a chain.
func TestPgQueries_NowReadsItsReadyRowsOnce(t *testing.T) {
	db, mux, log := pgCountedConsole(t)
	opTask(t, db, "example-ops", "the one ready task", nil)
	one := pgStatements(t, mux, log, "/console/now")
	require.Equal(t, 1, pgWalks(one), "one batched read for the ready rows shown")

	for i := range 11 {
		head := opTask(t, db, "example-web", fmt.Sprintf("ready %d", i), nil)
		next := opTask(t, db, "example-web", fmt.Sprintf("after ready %d", i), func(k *core.Task) { k.DependsOn = []string{head} })
		opTask(t, db, "example-web", fmt.Sprintf("after after ready %d", i), func(k *core.Task) { k.DependsOn = []string{next} })
	}
	twelve := pgStatements(t, mux, log, "/console/now")
	require.Equal(t, 1, pgWalks(twelve))
	require.Len(t, twelve, len(one), "eleven more ready rows, each with a chain of two behind it, cost Now no statement")
	t.Logf("Now: %d statements with 1 ready row, %d with 12", len(one), len(twelve))

	var data nowData
	getJSON(t, mux, "/console/now?format=json", &data)
	require.Len(t, data.UpNext, 12)
	chains := 0
	for _, r := range data.UpNext {
		if r.Unblocks == 2 {
			chains++
		}
	}
	require.Equal(t, 11, chains)
}

// Now's "unblocks N" counts the unfinished tasks behind a ready task through
// the whole chain, wherever they are: not the tasks that name it alone, and
// not a finished one.
func TestPgNow_UnblocksCountsTheWholeChain(t *testing.T) {
	db, mux := newConsole(t)
	head := opTask(t, db, "example-ops", "pg head", nil)
	second := opTask(t, db, "example-ops", "pg second", func(k *core.Task) { k.DependsOn = []string{head} })
	opTask(t, db, "example-web", "pg third, in another project", func(k *core.Task) { k.DependsOn = []string{second} })
	opTask(t, db, "example-ops", "pg done already", func(k *core.Task) {
		closed := time.Now().UTC()
		k.Status, k.ClosedAt, k.DependsOn = core.TaskDone, &closed, []string{head}
	})
	alone := opTask(t, db, "example-ops", "pg alone", nil)

	var data nowData
	getJSON(t, mux, "/console/now?format=json", &data)
	got := map[string]int{}
	for _, r := range data.UpNext {
		got[r.ID] = r.Unblocks
	}
	require.Equal(t, map[string]int{head: 2, alone: 0}, got)
	body := getHTMLBody(t, mux, "/console/now")
	row := body[strings.Index(body, `id="up-`+head+`"`):]
	row = row[:strings.Index(row, "</div>")]
	require.Contains(t, row, "unblocks 2")
}

// waitingBehind answers many tasks from one read: each gate's whole chain,
// nearest first, a task nothing waits on absent, an id named twice once.
func TestPgWaitingBehind_ManyTasksOneRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := storetest.OpenFresh(t, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	svc, err := New(Config{DB: db, Events: events.NewRecorder(db), APIKey: testKey})
	require.NoError(t, err)
	ctx := context.Background()
	base := time.Now().UTC().Add(-time.Hour)
	mk := func(title string, minutes int, mut func(*core.Task), deps ...string) string {
		return opTask(t, db, "example-ops", title, func(k *core.Task) {
			k.CreatedAt, k.UpdatedAt, k.DependsOn = base.Add(time.Duration(minutes)*time.Minute), base.Add(time.Duration(minutes)*time.Minute), deps
			if mut != nil {
				mut(k)
			}
		})
	}
	gateA := mk("gate a", 0, pgGate("a"))
	a1 := mk("a1", 1, nil, gateA)
	a2 := mk("a2", 2, nil, a1)
	a3 := mk("a3 waits on the gate too", 3, nil, gateA)
	gateB := mk("gate b", 4, pgGate("b"))
	b1 := mk("b1", 5, nil, gateB, a2)
	lone := mk("lone", 6, nil)

	got, err := svc.waitingBehind(ctx, []string{gateA, gateB, lone, gateA})
	require.NoError(t, err)
	ids := func(tasks []core.Task) []string {
		out := make([]string, 0, len(tasks))
		for _, k := range tasks {
			out = append(out, k.ID)
		}
		return out
	}
	require.Equal(t, []string{a1, a3, a2, b1}, ids(got[gateA]), "by layer, then oldest first")
	require.Equal(t, []string{b1}, ids(got[gateB]))
	require.NotContains(t, got, lone)
	require.Len(t, got, 2)
	require.Equal(t, "b1", got[gateB][0].Title, "the tasks themselves, as the store reads them")

	none, err := svc.waitingBehind(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, none)
}

// Under peer_auth the graph is read through the request's handle: a locked
// project's task that waits on the plan's gate is not counted and not named,
// a step a locked task blocks cannot start and its blocker is nowhere in the
// JSON, and once the browser unlocked the project both are read.
func TestPgLockedProjectIsAbsentFromTheGraph(t *testing.T) {
	lc := newLockedConsole(t)
	lockedBlocker := opTask(t, lc.db, lockedSlug, "audit "+lockedSecret, nil)
	inPlan := func(deps ...string) func(*core.Task) {
		return func(k *core.Task) { k.PlanSlug, k.DependsOn = "pg-ops", deps }
	}
	held := opTask(t, lc.db, openSlug, "pg waits on the audit", inPlan(lockedBlocker))
	gate := opTask(t, lc.db, openSlug, "pg sign-off", func(k *core.Task) {
		inPlan()(k)
		pgGate("sign off")(k)
	})
	ships := opTask(t, lc.db, openSlug, "pg ships after sign-off", inPlan(gate))
	lockedDependent := opTask(t, lc.db, lockedSlug, "mirror "+lockedSecret, func(k *core.Task) { k.DependsOn = []string{ships} })

	read := func(cookie string) (string, pgPlanJSON) {
		req := lc.browser(http.MethodGet, "/console/plans/pg-ops?project="+openSlug+"&format=json", cookie, nil)
		req.Header.Set("Accept", "application/json")
		rr := lc.do(req)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var d pgPlanJSON
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &d))
		require.NotNil(t, d.Graph)
		return rr.Body.String(), d
	}
	raw, d := read("")
	require.NotContains(t, raw, lockedSecret)
	require.NotContains(t, raw, lockedBlocker, "the locked blocker's id is nowhere")
	require.NotContains(t, raw, lockedDependent)
	g := d.Graph
	require.Empty(t, g.Start, "the step a locked task blocks cannot start")
	require.Equal(t, [][]string{{held, gate}, {ships}}, g.Layers)
	require.Equal(t, []string{ships}, g.Gates[0].Holds, "the locked dependent is not counted")
	require.Empty(t, g.Outside)
	for _, f := range g.Steps {
		if f.ID == held {
			require.False(t, f.Ready)
		}
	}

	raw, d = read(lc.unlockByTerminal(t))
	g = d.Graph
	require.Contains(t, raw, lockedBlocker)
	require.Equal(t, [][]string{{lockedBlocker, gate}, {held, ships}}, g.Layers, "unlocked, the blocker is read: it leads the layers")
	require.Equal(t, []string{ships, lockedDependent}, g.Gates[0].Holds)
	require.Len(t, g.Outside, 2)
}
