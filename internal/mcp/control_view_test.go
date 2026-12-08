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
	"github.com/arctop/seamless/internal/files"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The control view (plan family-fences-board-warrants, FF5): a family-shaped
// restricted account's control list names compartments of its family and
// standalone fenced projects; for those the task tools answer in one fixed
// row, reading adds nothing to its label, it files proposals that are real
// plan steps held for the owner's approval, and every other call into them
// is refused as for any project outside its reach. Generic names only.

const (
	cvFamily  = "example-co"
	cvApp     = "example-co-app"   // plain member: the dispatcher's home
	cvWeb     = "example-co-web"   // plain member
	cvVault   = "example-co-vault" // confidential compartment, controlled
	cvLedger  = "example-ledger"   // standalone confidential, controlled, a task flow reaches it
	cvArchive = "example-archive"  // standalone confidential, controlled, no flow
	cvTracker = "example-tracker"  // open, outside the family
	cvBoot    = "cvboot"
	cvSecret  = "rotate the vault's signing hardware"
	cvDispat  = "_example_dispatch"
)

var cvUIDs = map[string]uint32{"owner": 501, cvDispat: 551}

type cvRig struct {
	t      *testing.T
	ctx    context.Context
	db     *sql.DB
	srv    *mcpserver.Server
	policy *access.Policy
	on     bool
	agent  access.ProcessToken
	bridge access.ProcessToken
}

func newCVRig(t *testing.T, on bool) *cvRig {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	for slug, iso := range map[string]core.Isolation{cvLedger: core.IsolationConfidential,
		cvArchive: core.IsolationConfidential, cvTracker: core.IsolationOpen} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		if iso != core.IsolationOpen {
			require.NoError(t, store.SetProjectIsolation(ctx, db, slug, iso))
		}
	}
	storetest.FenceFamily(t, db, cvFamily, core.IsolationConfidential, map[string]core.Isolation{
		cvApp: core.IsolationOpen, cvWeb: core.IsolationOpen, cvVault: core.IsolationConfidential})
	storetest.FamilyChange(t, db, store.FamilyChange{Kind: store.FamilyChangeFlowAdd, Family: cvFamily, Project: cvLedger,
		Kinds: []string{access.FlowKindTask}})
	policy, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: cvDispat, Family: cvFamily, Control: []string{cvVault, cvLedger, cvArchive}},
	}}, func(name string) (access.Account, error) {
		if uid, ok := cvUIDs[name]; ok {
			return access.Account{UID: uid, Name: name}, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	})
	require.NoError(t, err)
	ret := retrieve.New(db, nil, config.Budgets{MaxBriefingTokens: 1500, RecallBudgetTokens: 1000}, nil)
	srv := mcpserver.New(mcpserver.Config{DB: db, Files: mgr, Retrieve: ret, Events: events.NewRecorder(db), APIKey: testKey,
		LocalHost: "laptop", Features: config.Features{FamilyFences: on}})
	return &cvRig{t: t, ctx: ctx, db: db, srv: srv, policy: policy, on: on,
		agent:  access.ProcessToken{PID: 20, Version: 200, Boot: cvBoot},
		bridge: access.ProcessToken{PID: 10, Version: 100, Boot: cvBoot}}
}

// view is account's request view, as peerHandler builds it.
func (r *cvRig) view(ctx context.Context, account string) access.View {
	r.t.Helper()
	if account == "owner" {
		return r.policy.OwnerView()
	}
	v, ok := r.policy.PeerChainView(cvUIDs[account], []access.ProcessToken{r.bridge, r.agent})
	require.True(r.t, ok)
	states, err := store.ReachProjects(ctx, r.db)
	require.NoError(r.t, err)
	return v.WithReachStates(states.States(r.on))
}

func (r *cvRig) dial(account, proc string) *mcpclient.Client {
	r.t.Helper()
	h := r.srv.Handler()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		h.ServeHTTP(w, req.WithContext(access.WithView(req.Context(), r.view(req.Context(), account))))
	}))
	r.t.Cleanup(ts.Close)
	return dialAgent(r.t, r.ctx, ts.URL, proc)
}

// dispatcher is the dispatcher's agent, its ambient row in its home.
func (r *cvRig) dispatcher() *mcpclient.Client {
	r.t.Helper()
	id, err := core.NewID()
	require.NoError(r.t, err)
	now := time.Now().UTC()
	require.NoError(r.t, store.CreateSession(r.ctx, r.db, core.Session{ID: id, Name: "cc/conv-d", ProjectSlug: cvApp,
		Status: core.SessionActive, Ambient: true, Host: "laptop", ExternalSessionID: "conv-d", ExternalClient: "claude-code",
		Account: cvDispat, CWD: "/work/" + cvApp, CreatedAt: now, UpdatedAt: now}))
	require.NoError(r.t, store.SetSessionAgentProcess(r.ctx, r.db, id, r.agent.AgentID()))
	return r.dial(cvDispat, r.agent.AgentID())
}

// ownerIn is the owner's agent bound to a session in project.
func (r *cvRig) ownerIn(project string) *mcpclient.Client {
	r.t.Helper()
	id, err := core.NewID()
	require.NoError(r.t, err)
	now := time.Now().UTC()
	name := "sess/owner-" + project
	require.NoError(r.t, store.CreateSession(r.ctx, r.db, core.Session{ID: id, Name: name, ProjectSlug: project,
		Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	cli := r.dial("owner", "")
	require.Equal(r.t, project, callJSON(r.t, r.ctx, cli, "session_start", map[string]any{"name": name})["project"])
	return cli
}

func (r *cvRig) refused(cli *mcpclient.Client, tool string, args map[string]any) string {
	r.t.Helper()
	isErr, text := callErr(r.t, r.ctx, cli, tool, args)
	require.True(r.t, isErr, "%s should be refused: %s", tool, text)
	return text
}

// requireRow checks one control view row: exactly its keys, its gate's and
// its withheld marker's, and nothing an agent wrote.
func requireRow(t *testing.T, row any) map[string]any {
	t.Helper()
	m, ok := row.(map[string]any)
	require.True(t, ok, "%v", row)
	require.ElementsMatch(t, []string{"id", "status", "gate", "depends_on", "updated_at", "approval", "plan_ref", "withheld"},
		cvKeys(m))
	gate, ok := m["gate"].(map[string]any)
	require.True(t, ok)
	require.ElementsMatch(t, []string{"open", "who", "what", "decision", "ready_when"}, cvKeys(gate))
	approval, ok := m["approval"].(map[string]any)
	require.True(t, ok)
	require.ElementsMatch(t, []string{"state", "hash"}, cvKeys(approval))
	withheld, ok := m["withheld"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, []any{"title", "body", "plan", "claimed_by", "created_by", "commits"}, withheld["fields"])
	_, isList := m["depends_on"].([]any)
	require.True(t, isList, "depends_on is always a list")
	require.NotContains(t, mustJSON(t, m), cvSecret)
	return m
}

func cvKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// cvSeed is the vault's own work, written by the owner's agent there: a
// native step behind a native blocker, the step in plan example-launch with
// a gate.
func (r *cvRig) cvSeed(owner *mcpclient.Client) (blocker, step string) {
	r.t.Helper()
	blocker = callJSON(r.t, r.ctx, owner, "tasks_add", map[string]any{"title": cvSecret, "body": cvSecret})["id"].(string)
	step = callJSON(r.t, r.ctx, owner, "tasks_add", map[string]any{"title": cvSecret + " step", "body": cvSecret,
		"plan": "example-launch", "depends_on": []string{blocker}, "gate_who": "owner", "gate_what": "sign the launch",
		"gate_decision": "ship or hold", "gate_ready_when": "after the audit"})["id"].(string)
	return blocker, step
}

// The fixed row, per tool: tasks_list project= and id=, tasks_ready
// project= with and without plan=. Gates carry their words (F6), the plan
// is an opaque plan_ref, and a plan's slug is named only through it.
func TestControlView_FixedRowPerTool(t *testing.T) {
	r := newCVRig(t, true)
	owner := r.ownerIn(cvVault)
	blocker, step := r.cvSeed(owner)
	d := r.dispatcher()

	list := callJSON(t, r.ctx, d, "tasks_list", map[string]any{"project": cvVault})
	require.Equal(t, cvVault, list["project"])
	rows := list["tasks"].([]any)
	require.Len(t, rows, 1, "the tasks outside a plan")
	row := requireRow(t, rows[0])
	require.Equal(t, blocker, row["id"])
	require.Equal(t, "open", row["status"])
	require.Equal(t, map[string]any{"state": "native", "hash": ""}, row["approval"])
	require.Equal(t, "", row["plan_ref"])
	require.Equal(t, map[string]any{"open": false, "who": "", "what": "", "decision": "", "ready_when": ""}, row["gate"])

	byID := callJSON(t, r.ctx, d, "tasks_list", map[string]any{"id": step})
	require.Equal(t, cvVault, byID["project"])
	srow := requireRow(t, byID["tasks"].([]any)[0])
	require.Equal(t, []any{blocker}, srow["depends_on"])
	require.Equal(t, map[string]any{"open": true, "who": "owner", "what": "sign the launch", "decision": "ship or hold",
		"ready_when": "after the audit"}, srow["gate"], "the gate's words are the view's to read")
	ref := srow["plan_ref"].(string)
	require.Len(t, ref, 32)
	require.NotContains(t, mustJSON(t, byID), "example-launch")
	text := r.refused(d, "tasks_list", map[string]any{"id": step, "body_revisions": true})
	require.Contains(t, text, "control view")
	require.NotContains(t, text, cvSecret)

	ready := callJSON(t, r.ctx, d, "tasks_ready", map[string]any{"project": cvVault})
	require.ElementsMatch(t, []string{"project", "ready", "blocked", "gated", "gates", "proposed"}, cvKeys(ready))
	require.Len(t, ready["ready"].([]any), 1)
	requireRow(t, ready["ready"].([]any)[0])
	for _, g := range []string{"blocked", "gated", "gates", "proposed"} {
		require.Empty(t, ready[g], g)
	}

	// A plan named by its plan_ref; a native plan's slug names nothing.
	planned := callJSON(t, r.ctx, d, "tasks_ready", map[string]any{"project": cvVault, "plan": ref})
	require.Len(t, planned["gated"].([]any), 1)
	require.Equal(t, step, requireRow(t, planned["gated"].([]any)[0])["id"])
	guessed := callJSON(t, r.ctx, d, "tasks_ready", map[string]any{"project": cvVault, "plan": "example-launch"})
	for _, g := range []string{"ready", "blocked", "gated", "gates", "proposed"} {
		require.Empty(t, guessed[g], "a slug the view did not file under names nothing: %s", g)
	}
	steps := callJSON(t, r.ctx, d, "tasks_list", map[string]any{"project": cvVault, "plan": ref})["tasks"].([]any)
	require.Len(t, steps, 1)
	require.Empty(t, callJSON(t, r.ctx, d, "tasks_list", map[string]any{"project": cvVault, "plan": "example-launch"})["tasks"])
	who := callJSON(t, r.ctx, d, "tasks_ready", map[string]any{"project": cvVault, "plan": ref, "who": "owner"})
	require.Len(t, who["gated"].([]any), 1)
	agent := callJSON(t, r.ctx, d, "tasks_ready", map[string]any{"project": cvVault, "agent": true})
	require.Equal(t, map[string]any{"blocked": float64(0), "gated": float64(0), "gates": float64(0), "proposed": float64(0)},
		agent["omitted"])
}

// Reading the view adds nothing to the dispatcher's label -- it still writes
// its plain members -- and nothing else of a controlled project is
// reachable: every other tool refuses as for a project outside its reach.
func TestControlView_AddsNoLabelReadsNothingElse(t *testing.T) {
	r := newCVRig(t, true)
	owner := r.ownerIn(cvVault)
	_, step := r.cvSeed(owner)
	note := callJSON(t, r.ctx, owner, "notes_create", map[string]any{"title": "vault plan", "body": cvSecret,
		"tags": []string{"plan:example-launch"}})["id"].(string)
	callJSON(t, r.ctx, owner, "memory_write", map[string]any{"name": "vault-rule", "kind": "gotcha", "description": cvSecret,
		"body": cvSecret + "\n"})
	d := r.dispatcher()

	label := func() []string {
		ctx := access.WithView(r.ctx, r.view(r.ctx, cvDispat))
		g, err := store.ConversationClearance(ctx, r.db, store.ConversationRef{}, time.Now().UTC())
		require.NoError(t, err)
		return g.Label()
	}
	before := label()
	require.Equal(t, []string{access.FamilyLabel(cvFamily)}, before)
	for _, p := range []string{cvVault, cvLedger} {
		callJSON(t, r.ctx, d, "tasks_list", map[string]any{"project": p})
		callJSON(t, r.ctx, d, "tasks_ready", map[string]any{"project": p})
	}
	callJSON(t, r.ctx, d, "tasks_list", map[string]any{"id": step})
	require.Equal(t, before, label(), "the control view adds no label")
	callJSON(t, r.ctx, d, "notes_create", map[string]any{"title": "web note", "body": "From the dispatcher.", "project": cvWeb})

	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"memory_write", map[string]any{"name": "x", "kind": "gotcha", "description": "d", "body": "b\n", "project": cvVault}},
		{"memory_read", map[string]any{"name": "vault-rule", "project": cvVault}},
		{"notes_create", map[string]any{"title": "x", "body": "b", "project": cvVault}},
		{"notes_read", map[string]any{"id": note}},
		{"notes_read", map[string]any{"slug": "example-launch", "project": cvVault}},
		{"recall", map[string]any{"query": "vault", "project": cvVault}},
		{"tasks_claim", map[string]any{"id": step}},
		{"tasks_release", map[string]any{"id": step}},
		{"tasks_update", map[string]any{"id": step, "status": "done"}},
		{"session_start", map[string]any{"project": cvVault}},
		{"favorite_set", map[string]any{"kind": "task", "id": step, "favorite": true}},
	} {
		text := r.refused(d, tc.tool, tc.args)
		require.NotContains(t, text, cvSecret, tc.tool)
	}
	require.NotContains(t, projectSlugs(callJSON(t, r.ctx, d, "project_list", nil)), cvVault, "never listed")
}

// Proposals are plan steps held for the owner's approval: not ready, not
// claimable, in the plan's own proposed group; the dispatcher adjusts or
// drops only its own, until the owner approves; any session that writes the
// vault may adjust one and it stays proposed; approval records the hash, and
// a later content change returns it to proposed.
func TestControlView_ProposalsArePlanSteps(t *testing.T) {
	r := newCVRig(t, true)
	owner := r.ownerIn(cvVault)
	native, _ := r.cvSeed(owner)
	d := r.dispatcher()

	row := requireRow(t, callJSON(t, r.ctx, d, "tasks_add", map[string]any{"project": cvVault, "plan": "example-launch",
		"title": "audit the launch", "body": "Check every step."}))
	id := row["id"].(string)
	require.Equal(t, map[string]any{"state": "proposed", "hash": ""}, row["approval"])
	stored, err := store.TaskByID(r.ctx, r.db, id)
	require.NoError(t, err)
	require.Equal(t, cvDispat, stored.Account)
	require.Equal(t, "example-launch", stored.PlanSlug, "a real step of its plan")

	// The vault's own queue: in the plan's proposed group, never ready.
	q := callJSON(t, r.ctx, owner, "tasks_ready", map[string]any{"plan": "example-launch"})
	require.NotContains(t, mustJSON(t, q["ready"]), id)
	proposed := q["proposed"].([]any)
	require.Len(t, proposed, 1)
	require.Equal(t, id, proposed[0].(map[string]any)["id"])
	require.Equal(t, map[string]any{"state": "proposed", "hash": ""}, proposed[0].(map[string]any)["approval"])
	text := r.refused(owner, "tasks_claim", map[string]any{"id": id})
	require.Contains(t, text, "waiting for the owner's approval")
	text = r.refused(owner, "tasks_update", map[string]any{"id": id, "status": "in_progress"})
	require.Contains(t, text, "waiting for the owner's approval")

	// The dispatcher's view of its plan: by the slug it filed under.
	mine := callJSON(t, r.ctx, d, "tasks_ready", map[string]any{"project": cvVault, "plan": "example-launch"})
	require.Len(t, mine["proposed"].([]any), 1)
	require.Equal(t, id, requireRow(t, mine["proposed"].([]any)[0])["id"])
	require.Len(t, mine["gated"].([]any), 1, "and the plan's other steps, as rows")

	// Adjusting: the vault's agent edits it, it stays proposed; so does the
	// dispatcher's edit of its own.
	out := callJSON(t, r.ctx, owner, "tasks_update", map[string]any{"id": id, "body": "Check every step twice."})
	require.Equal(t, map[string]any{"state": "proposed", "hash": ""}, out["approval"])
	row = requireRow(t, callJSON(t, r.ctx, d, "tasks_update", map[string]any{"id": id, "title": "audit the launch twice",
		"add_depends_on": []string{native}}))
	require.Equal(t, "proposed", row["approval"].(map[string]any)["state"])
	require.Equal(t, []any{native}, row["depends_on"])
	text = r.refused(d, "tasks_update", map[string]any{"id": id, "status": "done"})
	require.Contains(t, text, "dropped")
	text = r.refused(d, "tasks_update", map[string]any{"id": native, "body_append": "a line"})
	require.Contains(t, text, "only its own proposals")

	// Approval, the owner's alone: records the hash; the dispatcher may no
	// longer adjust it.
	previews, err := store.PreviewTaskApprovals(r.ctx, r.db, []string{id})
	require.NoError(t, err)
	_, err = store.ApproveTasks(access.WithView(r.ctx, r.view(r.ctx, cvDispat)), r.db, []string{id},
		store.TaskApprovalDecision{Hashes: map[string]string{id: previews[0].Hash}}, time.Now())
	require.ErrorIs(t, err, store.ErrTaskApproval, "never the dispatcher's")
	_, err = store.ApproveTasks(r.ctx, r.db, []string{id}, store.TaskApprovalDecision{Hashes: map[string]string{id: previews[0].Hash}},
		time.Now())
	require.ErrorIs(t, err, store.ErrTaskApproval, "never the owner's account off the console")
	_, err = store.ApproveTasks(store.AsOwnerConsole(r.ctx), r.db, []string{id},
		store.TaskApprovalDecision{Hashes: map[string]string{id: previews[0].Hash}}, time.Now())
	require.NoError(t, err)
	row = requireRow(t, callJSON(t, r.ctx, d, "tasks_list", map[string]any{"id": id})["tasks"].([]any)[0])
	require.Equal(t, map[string]any{"state": "approved", "hash": previews[0].Hash}, row["approval"])
	text = r.refused(d, "tasks_update", map[string]any{"id": id, "title": "after approval"})
	require.Contains(t, text, "until the owner approves them")

	// A content edit returns it to proposed, and the answer says so; a
	// status change would not have.
	out = callJSON(t, r.ctx, owner, "tasks_update", map[string]any{"id": id, "title": "audit the launch, revised"})
	require.Equal(t, map[string]any{"state": "proposed", "hash": ""}, out["approval"])
	require.Contains(t, out["approval_returned"], "proposed again")
	row = requireRow(t, callJSON(t, r.ctx, d, "tasks_list", map[string]any{"id": id})["tasks"].([]any)[0])
	require.Equal(t, "proposed", row["approval"].(map[string]any)["state"])

	// Dropping: its own unpromoted proposal only.
	drop := requireRow(t, callJSON(t, r.ctx, d, "tasks_add", map[string]any{"project": cvVault, "title": "a second thought"}))
	dropped := requireRow(t, callJSON(t, r.ctx, d, "tasks_update", map[string]any{"id": drop["id"], "status": "dropped"}))
	require.Equal(t, "dropped", dropped["status"])
}

// A line appended to an approved task keeps its approval only from a session
// homed in its project (or the console's owner path, store's test): an MCP
// caller no session names -- an agent in the owner's own account included --
// returns it to proposed. No tool approves a task.
func TestControlView_AppendKeepsApprovalOnlyFromHome(t *testing.T) {
	r := newCVRig(t, true)
	id, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, store.CreateTask(r.ctx, r.db, core.Task{ID: id, ProjectSlug: cvTracker, Title: "triage the backlog",
		Status: core.TaskOpen, Approval: core.TaskApproval{State: core.TaskApprovalProposed}, CreatedAt: now, UpdatedAt: now}))
	approve := func() {
		t.Helper()
		previews, err := store.PreviewTaskApprovals(r.ctx, r.db, []string{id})
		require.NoError(t, err)
		_, err = store.ApproveTasks(store.AsOwnerConsole(r.ctx), r.db, []string{id},
			store.TaskApprovalDecision{Hashes: map[string]string{id: previews[0].Hash}}, time.Now())
		require.NoError(t, err)
	}
	approve()

	home := r.ownerIn(cvTracker)
	out := callJSON(t, r.ctx, home, "tasks_update", map[string]any{"id": id, "body_append": "a line from home"})
	require.Equal(t, "approved", out["approval"].(map[string]any)["state"])
	require.NotContains(t, out, "approval_returned")

	anon := r.dial("owner", "")
	out = callJSON(t, r.ctx, anon, "tasks_update", map[string]any{"id": id, "body_append": "a line from nobody named"})
	require.Equal(t, map[string]any{"state": "proposed", "hash": ""}, out["approval"])
	require.Contains(t, out["approval_returned"], "proposed again")
	got, err := store.TaskByID(r.ctx, r.db, id)
	require.NoError(t, err)
	require.True(t, got.Approval.Proposed())

	for _, tool := range mcpserver.Catalog() {
		require.NotContains(t, strings.ToLower(tool.Name), "approve", "no tool approves a task")
	}
}

// A proposal into a standalone fenced project needs an open standing flow of
// kind task from the dispatcher's family to it (F10): refused without one,
// filed with one.
func TestControlView_ProposalIntoStandaloneNeedsAFlow(t *testing.T) {
	r := newCVRig(t, true)
	d := r.dispatcher()
	row := requireRow(t, callJSON(t, r.ctx, d, "tasks_add", map[string]any{"project": cvLedger, "title": "reconcile"}))
	require.Equal(t, "proposed", row["approval"].(map[string]any)["state"])

	text := r.refused(d, "tasks_add", map[string]any{"project": cvArchive, "title": "index the archive"})
	require.Contains(t, text, "standing flow of kind task")
	require.Contains(t, text, cvFamily)
	tasks, err := store.ListTasks(r.ctx, r.db, cvArchive, "")
	require.NoError(t, err)
	require.Empty(t, tasks, "nothing was filed")

	storetest.FamilyChange(t, r.db, store.FamilyChange{Kind: store.FamilyChangeFlowAdd, Family: cvFamily, Project: cvArchive,
		Kinds: []string{access.FlowKindTask}})
	row = requireRow(t, callJSON(t, r.ctx, d, "tasks_add", map[string]any{"project": cvArchive, "title": "index the archive"}))
	require.Equal(t, "proposed", row["approval"].(map[string]any)["state"])
}

// An agent that sets a gate in a controlled project is told the control view
// reads the gate's words; nowhere else, and never with family_fences off.
func TestControlView_GateNotice(t *testing.T) {
	gate := map[string]any{"gate_who": "owner", "gate_what": "sign it"}
	with := func(args map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range gate {
			out[k] = v
		}
		for k, v := range args {
			out[k] = v
		}
		return out
	}
	r := newCVRig(t, true)
	vault := r.ownerIn(cvVault)
	out := callJSON(t, r.ctx, vault, "tasks_add", with(map[string]any{"title": "gated"}))
	require.Contains(t, out["gate_notice"], "control view")
	require.Contains(t, out["gate_notice"], cvVault)
	plain := callJSON(t, r.ctx, vault, "tasks_add", map[string]any{"title": "plain"})
	require.NotContains(t, plain, "gate_notice", "no gate, no notice")
	out = callJSON(t, r.ctx, vault, "tasks_update", map[string]any{"id": plain["id"], "gate_who": "owner", "gate_what": "x"})
	require.Contains(t, out["gate_notice"], "control view")
	out = callJSON(t, r.ctx, vault, "tasks_update", map[string]any{"id": plain["id"], "gate_clear": true})
	require.NotContains(t, out, "gate_notice", "clearing a gate writes no words")

	web := r.ownerIn(cvWeb)
	require.NotContains(t, callJSON(t, r.ctx, web, "tasks_add", with(map[string]any{"title": "web gate"})), "gate_notice",
		"no control list names a plain member")
	tracker := r.ownerIn(cvTracker)
	require.NotContains(t, callJSON(t, r.ctx, tracker, "tasks_add", with(map[string]any{"title": "open gate"})), "gate_notice")

	off := newCVRig(t, false)
	ov := off.ownerIn(cvVault)
	require.NotContains(t, callJSON(t, off.ctx, ov, "tasks_add", with(map[string]any{"title": "gated"})), "gate_notice",
		"family_fences off: no control view, no notice")
}

// With no control view and no proposal, the task tools answer exactly as
// before: no proposed group, no approval key, and the catalog's count.
func TestControlView_NothingChangesWithoutIt(t *testing.T) {
	require.Equal(t, mcpserver.ToolCount, mcpserver.New(mcpserver.Config{}).NumTools())
	r := newCVRig(t, false)
	owner := r.ownerIn(cvVault)
	_, step := r.cvSeed(owner)
	q := callJSON(t, r.ctx, owner, "tasks_ready", map[string]any{"plan": "example-launch"})
	require.NotContains(t, q, "proposed")
	q = callJSON(t, r.ctx, owner, "tasks_ready", map[string]any{"agent": true})
	require.NotContains(t, q["omitted"], "proposed")
	task := callJSON(t, r.ctx, owner, "tasks_list", map[string]any{"id": step})["tasks"].([]any)[0].(map[string]any)
	require.NotContains(t, task, "approval")
	require.NotContains(t, task, "plan_ref")

	// The dispatcher's entry reaches nothing while family_fences is off: no
	// control view either.
	d := r.dispatcher()
	text := r.refused(d, "tasks_list", map[string]any{"project": cvVault})
	require.NotContains(t, text, cvSecret)
	r.refused(d, "tasks_add", map[string]any{"project": cvVault, "title": "x"})
}
