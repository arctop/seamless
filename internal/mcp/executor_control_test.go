package mcp_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/internal/warrants"
)

// A warrant executor's control list (plan family-fences-board-warrants,
// FF5b): an executor whose entry lists control projects reads their tasks'
// metadata through tasks_list and tasks_ready -- a fixed row with the project
// and plan slugs, the kind, whether a gate is open, its dependencies'
// statuses and the approval -- and nothing else: no content, no write, and a
// project outside the list answers as one that does not exist. Generic names
// only.

const (
	ecFamily  = "example-co"
	ecApp     = "example-co-app"   // plain member: controlled
	ecVault   = "example-co-vault" // confidential compartment: not controlled
	ecLedger  = "example-ledger"   // standalone confidential: controlled
	ecArchive = "example-archive"  // standalone confidential: not controlled
	ecTracker = "example-tracker"  // open: not controlled
	ecLocked  = "example-locked"   // open, controlled, locked by the owner
	ecPlan    = "example-launch"
	ecSecret  = "rotate the vault's signing hardware"
	ecHelper  = "_example_helper" // a bare restricted account
	ecDispAct = "_example_dispatch"
	ecDispNm  = "example-dispatch"
	ecHostAct = "_example_code_host"
	ecHostNm  = "example-code-host"
	ecHash    = "5d41402abc4b2a76b9719d911017c592aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

var ecUIDs = map[string]uint32{"owner": 501, ecHelper: 502, ecDispAct: 503, ecHostAct: 504}

type ecRig struct {
	t      *testing.T
	ctx    context.Context
	db     *sql.DB
	policy *access.Policy
	h      http.Handler
	// The seeded tasks.
	blocker, step, approved, ledgerDone, archiveOpen, vaultTask, trackerTask, lockedTask, globalTask string
}

func newECRig(t *testing.T, on bool) *ecRig {
	t.Helper()
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for slug, iso := range map[string]core.Isolation{ecLedger: core.IsolationConfidential,
		ecArchive: core.IsolationConfidential, ecTracker: core.IsolationOpen, ecLocked: core.IsolationOpen} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		if iso != core.IsolationOpen {
			require.NoError(t, store.SetProjectIsolation(ctx, db, slug, iso))
		}
	}
	storetest.FenceFamily(t, db, ecFamily, core.IsolationConfidential, map[string]core.Isolation{
		ecApp: core.IsolationOpen, ecVault: core.IsolationConfidential})

	resolve := func(name string) (access.Account, error) {
		if uid, ok := ecUIDs[name]; ok {
			return access.Account{UID: uid, Name: name}, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	}
	policy, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: config.BareRestricted(ecHelper)}, resolve)
	require.NoError(t, err)
	wc := config.Warrants{
		Executors: []config.WarrantExecutor{
			{Account: ecDispAct, Name: ecDispNm, Catalogs: []string{ecDispNm}, Control: []string{ecApp, ecLedger, ecLocked}},
			{Account: ecHostAct, Name: ecHostNm, Catalogs: []string{ecHostNm}},
		},
		MaxBatch: 20, PendingPerRequester: 20, RequestsPerHour: 60,
		DefaultTTL: config.Duration(24 * time.Hour), ExpiringLead: config.Duration(6 * time.Hour),
	}
	policy, err = policy.WithExecutors(wc.Executors, resolve)
	require.NoError(t, err)
	policy = policy.WithConsoleLocks([]string{ecLocked})
	rec := events.NewRecorder(db)
	svc, err := warrants.New(warrants.Config{DB: db, Events: rec, Warrants: wc})
	require.NoError(t, err)
	r := &ecRig{t: t, ctx: ctx, db: db, policy: policy,
		h: mcpserver.New(mcpserver.Config{DB: db, Events: rec, APIKey: testKey, Warrants: svc,
			Features: config.Features{Warrants: on}}).Handler()}
	r.seed()
	return r
}

// task files one task as the owner's own write, its title and body the
// secret every answer must leave out.
func (r *ecRig) task(project string, mutate func(*core.Task)) string {
	r.t.Helper()
	id, err := core.NewID()
	require.NoError(r.t, err)
	now := time.Now().UTC()
	tk := core.Task{ID: id, ProjectSlug: project, Title: ecSecret, Body: ecSecret, Status: core.TaskOpen,
		CreatedBy: "sess/owner", CreatedAt: now, UpdatedAt: now}
	if mutate != nil {
		mutate(&tk)
	}
	require.NoError(r.t, store.CreateTask(r.ctx, r.db, tk))
	return id
}

func (r *ecRig) seed() {
	r.ledgerDone = r.task(ecLedger, func(t *core.Task) { t.Status = core.TaskDone })
	r.archiveOpen = r.task(ecArchive, nil)
	r.vaultTask = r.task(ecVault, nil)
	r.trackerTask = r.task(ecTracker, nil)
	r.lockedTask = r.task(ecLocked, nil)
	r.globalTask = r.task("", nil)
	r.blocker = r.task(ecApp, nil)
	r.approved = r.task(ecApp, func(t *core.Task) {
		t.Approval = core.TaskApproval{State: core.TaskApprovalApproved, Hash: ecHash}
	})
	r.step = r.task(ecApp, func(t *core.Task) {
		t.PlanSlug = ecPlan
		t.DependsOn = []string{r.blocker, r.ledgerDone, r.archiveOpen}
		t.Gate = core.TaskGate{Who: "owner", What: ecSecret, Decision: ecSecret, ReadyWhen: ecSecret}
	})
}

// dial is account's MCP connection, its view as the socket's door builds it.
func (r *ecRig) dial(account string) *mcpclient.Client {
	r.t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		v, ok := r.policy.PeerView(ecUIDs[account])
		require.True(r.t, ok)
		if account == ecHelper {
			open, err := store.OpenProjectSlugs(req.Context(), r.db)
			require.NoError(r.t, err)
			v = v.WithOpenProjects(open)
		}
		r.h.ServeHTTP(w, req.WithContext(access.WithView(req.Context(), v)))
	}))
	r.t.Cleanup(ts.Close)
	return dialClient(r.t, r.ctx, ts.URL, testKey)
}

func (r *ecRig) refused(cli *mcpclient.Client, tool string, args map[string]any) string {
	r.t.Helper()
	isErr, text := callErr(r.t, r.ctx, cli, tool, args)
	require.True(r.t, isErr, "%s %v should be refused: %s", tool, args, text)
	require.NotContains(r.t, text, ecSecret)
	return text
}

// ecRowKeys are an executor row's keys, exactly; ecAnswerKeys every key any
// of its answers may hold, at any depth. Nothing else -- no title, body,
// gate words, claim, author, account or plan_ref -- may appear.
var (
	ecRowKeys    = []string{"approval", "depends_on", "gate", "id", "kind", "plan", "project", "status", "updated_at", "withheld"}
	ecAnswerKeys = []string{"project", "plan", "tasks", "ready", "blocked", "gated", "gates", "proposed", "omitted",
		"id", "status", "kind", "gate", "open", "depends_on", "approval", "state", "hash", "updated_at", "withheld", "fields", "reason"}
)

// requireExecutorRow checks one executor row: exactly its keys and its
// nested objects' keys.
func requireExecutorRow(t *testing.T, row any) map[string]any {
	t.Helper()
	m, ok := row.(map[string]any)
	require.True(t, ok, "%v", row)
	require.Equal(t, ecRowKeys, cvKeys(m))
	gate, ok := m["gate"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, []string{"open"}, cvKeys(gate), "an open gate yes or no, never its words")
	approval, ok := m["approval"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, []string{"hash", "state"}, cvKeys(approval))
	deps, ok := m["depends_on"].([]any)
	require.True(t, ok, "depends_on is always a list")
	for _, d := range deps {
		dm, ok := d.(map[string]any)
		require.True(t, ok)
		require.Equal(t, []string{"id", "status"}, cvKeys(dm))
	}
	withheld, ok := m["withheld"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, []any{"title", "body", "gate.who", "gate.what", "gate.decision", "gate.ready_when", "claimed_by",
		"created_by", "commits"}, withheld["fields"])
	return m
}

// requireNoContent walks an answer and requires every key, at any depth, to
// be one an executor's answers hold, and no byte an agent wrote.
func requireNoContent(t *testing.T, answer map[string]any) {
	t.Helper()
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, sub := range x {
				require.Contains(t, ecAnswerKeys, k, "key %q in %s", k, mustJSON(t, answer))
				walk(sub)
			}
		case []any:
			for _, sub := range x {
				walk(sub)
			}
		}
	}
	walk(answer)
	require.NotContains(t, mustJSON(t, answer), ecSecret)
}

// The fixed row, per tool, for a plain member and a standalone fenced
// project: the project and plan slugs, the kind, whether a gate is open,
// each readable dependency with its status, the approval and the time --
// and no content field in any answer.
func TestExecutorControl_ExactRow(t *testing.T) {
	r := newECRig(t, true)
	d := r.dial(ecDispAct)
	var answers []map[string]any
	call := func(tool string, args map[string]any) map[string]any {
		t.Helper()
		out := callJSON(t, r.ctx, d, tool, args)
		answers = append(answers, out)
		return out
	}

	byID := call("tasks_list", map[string]any{"id": r.step})
	require.Equal(t, ecApp, byID["project"])
	tasks := byID["tasks"].([]any)
	require.Len(t, tasks, 1)
	row := requireExecutorRow(t, tasks[0])
	require.Equal(t, r.step, row["id"])
	require.Equal(t, ecApp, row["project"])
	require.Equal(t, ecPlan, row["plan"])
	require.Equal(t, "open", row["status"])
	require.Equal(t, "step", row["kind"])
	require.Equal(t, map[string]any{"open": true}, row["gate"])
	require.Equal(t, map[string]any{"state": "native", "hash": ""}, row["approval"])
	require.ElementsMatch(t, []any{
		map[string]any{"id": r.blocker, "status": "open"},
		map[string]any{"id": r.ledgerDone, "status": "done"},
	}, row["depends_on"], "a dependency outside the control list drops out")
	_, err := core.ParseTime(row["updated_at"].(string))
	require.NoError(t, err)

	// A plain member's tasks outside a plan, one approved at its hash.
	list := call("tasks_list", map[string]any{"project": ecApp})
	require.Equal(t, ecApp, list["project"])
	byTask := map[string]map[string]any{}
	for _, tk := range list["tasks"].([]any) {
		m := requireExecutorRow(t, tk)
		byTask[m["id"].(string)] = m
	}
	require.Len(t, byTask, 2)
	require.Equal(t, map[string]any{"state": "approved", "hash": ecHash}, byTask[r.approved]["approval"])
	require.Equal(t, "", byTask[r.blocker]["plan"])
	require.Equal(t, map[string]any{"open": false}, byTask[r.blocker]["gate"])

	// A plan's steps, by the slug its rows carry.
	steps := call("tasks_list", map[string]any{"project": ecApp, "plan": ecPlan})["tasks"].([]any)
	require.Len(t, steps, 1)
	require.Equal(t, r.step, requireExecutorRow(t, steps[0])["id"])
	require.Empty(t, call("tasks_list", map[string]any{"project": ecApp, "plan": "example-nowhere"})["tasks"])
	done := call("tasks_list", map[string]any{"project": ecApp, "status": "done"})
	require.Empty(t, done["tasks"])

	// A standalone fenced project.
	ledger := call("tasks_list", map[string]any{"project": ecLedger})["tasks"].([]any)
	require.Len(t, ledger, 1)
	lrow := requireExecutorRow(t, ledger[0])
	require.Equal(t, ecLedger, lrow["project"])
	require.Equal(t, "done", lrow["status"])
	require.Equal(t, ecLedger, call("tasks_list", map[string]any{"id": r.ledgerDone})["project"])

	// tasks_ready: every group, rows in each.
	ready := call("tasks_ready", map[string]any{"project": ecApp})
	require.ElementsMatch(t, []string{"project", "ready", "blocked", "gated", "gates", "proposed"}, cvKeys(ready))
	var readyIDs []string
	for _, tk := range ready["ready"].([]any) {
		readyIDs = append(readyIDs, requireExecutorRow(t, tk)["id"].(string))
	}
	require.ElementsMatch(t, []string{r.blocker, r.approved}, readyIDs)
	planned := call("tasks_ready", map[string]any{"project": ecApp, "plan": ecPlan})
	require.Equal(t, ecPlan, planned["plan"])
	require.Empty(t, planned["ready"])
	gated := planned["gated"].([]any)
	require.Len(t, gated, 1)
	require.Equal(t, r.step, requireExecutorRow(t, gated[0])["id"])
	agent := call("tasks_ready", map[string]any{"project": ecApp, "plan": ecPlan, "agent": true})
	require.Equal(t, map[string]any{"blocked": float64(0), "gated": float64(1), "gates": float64(0), "proposed": float64(0)},
		agent["omitted"])
	call("tasks_ready", map[string]any{"project": ecLedger})

	for _, a := range answers {
		requireNoContent(t, a)
	}

	// Who a gate waits on is not the executor's to read, nor a task's
	// earlier bodies.
	require.Contains(t, r.refused(d, "tasks_ready", map[string]any{"project": ecApp, "plan": ecPlan, "who": "owner"}),
		"never who it waits on")
	require.Contains(t, r.refused(d, "tasks_list", map[string]any{"id": r.step, "body_revisions": true}), "control view")
}

// A project the control list does not name -- open, a compartment, a
// standalone fenced one, a locked one it does name -- answers exactly as a
// project that does not exist, by project or by task id, and so does the
// implicit scope: never the global tasks.
func TestExecutorControl_UnlistedProjectAnswersNothing(t *testing.T) {
	r := newECRig(t, true)
	d := r.dial(ecDispAct)
	for _, tool := range []string{"tasks_list", "tasks_ready"} {
		missing := r.refused(d, tool, map[string]any{"project": "example-nowhere"})
		require.Contains(t, missing, "control list")
		require.NotContains(t, missing, "example-nowhere")
		for _, p := range []string{ecTracker, ecVault, ecArchive, ecLocked} {
			require.Equal(t, missing, r.refused(d, tool, map[string]any{"project": p}), "%s %s", tool, p)
			require.Equal(t, missing, r.refused(d, tool, map[string]any{"project": p, "plan": ecPlan}), "%s %s plan=", tool, p)
		}
		require.Equal(t, missing, r.refused(d, tool, map[string]any{}), "%s: the implicit scope", tool)
		require.Equal(t, missing, r.refused(d, tool, map[string]any{"project": "global"}), "%s: the global scope", tool)
	}
	none, err := core.NewID()
	require.NoError(t, err)
	missing := r.refused(d, "tasks_list", map[string]any{"id": none})
	for _, id := range []string{r.trackerTask, r.vaultTask, r.archiveOpen, r.lockedTask, r.globalTask} {
		require.Equal(t, strings.ReplaceAll(missing, none, id), r.refused(d, "tasks_list", map[string]any{"id": id}))
	}
}

// The executor reads and nothing else: it is offered the warrant tools and
// the two task reads, every write and every other read is no tool at all;
// an executor without a control list is offered the warrant tools alone;
// and with the feature off, nothing.
func TestExecutorControl_ReadsOnlyAndNothingElse(t *testing.T) {
	r := newECRig(t, true)
	d := r.dial(ecDispAct)
	want := append(mcpserver.WarrantTools(), "tasks_list", "tasks_ready")
	require.ElementsMatch(t, want, warrantToolNames(t, d))
	for _, tool := range []string{"tasks_add", "tasks_update", "tasks_claim", "tasks_release", "notes_create",
		"notes_update", "memory_write", "memory_append", "favorite_set", "session_start", "project_list", "recall",
		"notes_read", "memory_read", "usage_summary", "trial_query"} {
		requireToolNotFound(t, d, tool)
	}

	host := r.dial(ecHostAct)
	require.ElementsMatch(t, mcpserver.WarrantTools(), warrantToolNames(t, host))
	requireToolNotFound(t, host, "tasks_list")

	off := newECRig(t, false)
	require.Empty(t, warrantToolNames(t, off.dial(ecDispAct)))
	requireToolNotFound(t, off.dial(ecDispAct), "tasks_list")
}

// The control list is the executor's alone: a restricted account reading a
// project an executor controls gets its own answer -- refused outside its
// reach, a full task where it reaches -- never the executor's row.
func TestExecutorControl_NoOtherPrincipalUsesIt(t *testing.T) {
	r := newECRig(t, true)
	helper := r.dial(ecHelper)
	for _, p := range []string{ecApp, ecLedger} {
		r.refused(helper, "tasks_list", map[string]any{"project": p})
		r.refused(helper, "tasks_ready", map[string]any{"project": p})
	}
	r.refused(helper, "tasks_list", map[string]any{"id": r.step})
	tracker := callJSON(t, r.ctx, helper, "tasks_list", map[string]any{"project": ecTracker})["tasks"].([]any)
	require.Len(t, tracker, 1)
	m := tracker[0].(map[string]any)
	require.Equal(t, ecSecret, m["title"], "its own reach reads as always")
	require.False(t, slices.Equal(ecRowKeys, cvKeys(m)))
}
