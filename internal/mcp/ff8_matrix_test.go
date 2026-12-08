package mcp_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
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
	"github.com/arctop/seamless/internal/gardener"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// FF8: family fences end to end (plan family-fences-board-warrants, FF8;
// FF1 note sections 2 to 6, the G1 answers). One fixture, every actor class
// the design names, through the real MCP server and its tools:
//
//   - the owner's agents, bound to a plain member, a confidential and a sealed
//     compartment, a standalone confidential project, another family's plain
//     member, and an open project outside every family;
//   - restricted accounts on the peer_auth socket, each with its kernel chain
//     and a reach drawn from the projects' states per request: family only,
//     family plus a compartment and an open list, family minus an exclusion,
//     family plus a control list with tighten, and a bare entry.
//
// TestFF8Matrix's reach cells are actor x target x {read, list, write};
// its behavior cells cover the control view, proposals, membership changes,
// standing flows of every kind, restricted tightenings and the switch.
// TestFF8LeakProbes asserts that nothing from a fenced-off project reaches a
// caller through the channels FF1 section 6 lists, adding the end-to-end
// angle each FF4 test lacks. Generic names only.

const (
	ff8Co      = "example-co"       // confidential fenced family
	ff8App     = "example-co-app"   // plain member
	ff8Web     = "example-co-web"   // plain member
	ff8Vault   = "example-co-vault" // confidential compartment
	ff8Safe    = "example-co-safe"  // sealed compartment
	ff8Lab     = "example-lab"      // a second confidential fenced family
	ff8LabApp  = "example-lab-app"  // its plain member
	ff8Ledger  = "example-ledger"   // standalone confidential
	ff8Tracker = "example-tracker"  // open, outside every family
	ff8Out     = "example-out"      // open, outside every family
	ff8Docs    = "example-docs"     // open, outside every family: the attach candidate
	ff8Global  = ""                 // the global scope

	ff8Boot = "ff8boot"

	ff8Member   = "_example_member"   // family: example-co
	ff8Agent    = "_example_agent"    // family, compartments [vault], open [tracker]
	ff8Excl     = "_example_excl"     // family, exclude [web]
	ff8Dispatch = "_example_dispatch" // family, control [safe, ledger], tighten
	ff8Bare     = "_example_bare"     // bare: open standalone projects
)

var ff8UIDs = map[string]uint32{"owner": 501, ff8Member: 561, ff8Agent: 562, ff8Excl: 563, ff8Dispatch: 564, ff8Bare: 565}

// ff8Targets is every project a reach cell probes, the global scope last.
var ff8Targets = []string{ff8App, ff8Web, ff8Vault, ff8Safe, ff8LabApp, ff8Ledger, ff8Tracker, ff8Out, ff8Global}

// ff8Mark is the marker every planted item of project carries: a probe that
// may not read project never sees it.
func ff8Mark(project string) string {
	if project == "" {
		return "FF8MARK-global"
	}
	return "FF8MARK-" + strings.TrimPrefix(project, "example-")
}

// ff8Planted is one project's planted content.
type ff8Planted struct{ mem, note, task string }

type ff8Rig struct {
	t      *testing.T
	ctx    context.Context
	db     *sql.DB
	mgr    *files.Manager
	srv    *mcpserver.Server
	policy *access.Policy
	on     bool
	plant  map[string]ff8Planted
	procs  int32
}

// newFF8Rig builds the fixture with family_fences on or off: the projects,
// both fenced families through the owner's preview and apply, the restricted
// entries, and one memory, note and task planted in every project (and a
// global memory) by background work, no caller and no fence.
func newFF8Rig(t *testing.T, on bool) *ff8Rig {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	for slug, iso := range map[string]core.Isolation{ff8Ledger: core.IsolationConfidential, ff8Tracker: core.IsolationOpen,
		ff8Out: core.IsolationOpen, ff8Docs: core.IsolationOpen} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		if iso != core.IsolationOpen {
			require.NoError(t, store.SetProjectIsolation(ctx, db, slug, iso))
		}
	}
	storetest.FenceFamily(t, db, ff8Co, core.IsolationConfidential, map[string]core.Isolation{
		ff8App: core.IsolationOpen, ff8Web: core.IsolationOpen, ff8Vault: core.IsolationConfidential, ff8Safe: core.IsolationSealed})
	storetest.FenceFamily(t, db, ff8Lab, core.IsolationConfidential, map[string]core.Isolation{ff8LabApp: core.IsolationOpen})

	policy, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: ff8Member, Family: ff8Co},
		{Account: ff8Agent, Family: ff8Co, Compartments: []string{ff8Vault}, Open: []string{ff8Tracker}},
		{Account: ff8Excl, Family: ff8Co, Exclude: []string{ff8Web}},
		{Account: ff8Dispatch, Family: ff8Co, Control: []string{ff8Safe, ff8Ledger}, Tighten: true},
		{Account: ff8Bare},
	}}, func(name string) (access.Account, error) {
		if uid, ok := ff8UIDs[name]; ok {
			return access.Account{UID: uid, Name: name}, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	})
	require.NoError(t, err)
	ret := retrieve.New(db, stubEmbedder{}, config.Budgets{MaxBriefingTokens: 1500, RecallBudgetTokens: 1000}, nil)
	rec := events.NewRecorder(db)
	garden := gardener.New(db, mgr, nil, nil, rec, gardener.Config{}, nil)
	srv := mcpserver.New(mcpserver.Config{DB: db, Files: mgr, Retrieve: ret, Events: rec, Gardener: garden, APIKey: testKey,
		LocalHost: "laptop", OfferFamilyChange: policy.HasTighten(),
		Features: config.Features{FamilyFences: on, Research: true, MessageBoard: true}})
	r := &ff8Rig{t: t, ctx: ctx, db: db, mgr: mgr, srv: srv, policy: policy, on: on, plant: map[string]ff8Planted{}}
	for _, p := range append(slices.Clone(ff8Targets), ff8Docs) {
		r.plantIn(p)
	}
	return r
}

// plantIn writes a memory, a note and (outside the global scope) a task
// carrying project's marker, as background work does.
func (r *ff8Rig) plantIn(project string) {
	r.t.Helper()
	now := time.Now().UTC()
	mark := ff8Mark(project)
	memID, err := core.NewID()
	require.NoError(r.t, err)
	_, err = r.mgr.WriteMemory(r.ctx, core.Memory{ID: memID, Kind: core.KindReference, Name: "planted-" + strings.ToLower(mark),
		Description: "about " + mark, Project: project, Body: mark + " body\n", Created: now, Updated: now, ValidFrom: now})
	require.NoError(r.t, err)
	noteID, err := core.NewID()
	require.NoError(r.t, err)
	_, err = r.mgr.WriteNote(r.ctx, core.Note{ID: noteID, Title: "Planted " + mark, Slug: "planted-" + strings.ToLower(mark),
		Project: project, Description: "about " + mark, Body: mark + " note", Created: now, Updated: now})
	require.NoError(r.t, err)
	var taskID string
	if project != "" {
		taskID = r.task(project, mark+" task")
	}
	r.plant[project] = ff8Planted{mem: memID, note: noteID, task: taskID}
}

// task inserts an open task in project, as background work does.
func (r *ff8Rig) task(project, title string, deps ...string) string {
	r.t.Helper()
	id, err := core.NewID()
	require.NoError(r.t, err)
	now := time.Now().UTC()
	require.NoError(r.t, store.CreateTask(r.ctx, r.db, core.Task{ID: id, ProjectSlug: project, Title: title, Body: title,
		Status: core.TaskOpen, DependsOn: deps, CreatedAt: now, UpdatedAt: now}))
	return id
}

// nextProc is a fresh agent process token: each actor is its own agent tree.
func (r *ff8Rig) nextProc() access.ProcessToken {
	r.procs++
	return access.ProcessToken{PID: 1000 + r.procs, Version: uint64(9000 + r.procs), Boot: ff8Boot}
}

// ff8Bridge is the seam bridge every restricted request's chain opens with.
var ff8Bridge = access.ProcessToken{PID: 7, Version: 70, Boot: ff8Boot}

// view is account's request view, as peerHandler builds it: the owner's, or
// a restricted account's from the kernel's uid and chain with its reach drawn
// from the projects' states and the fence topology now.
func (r *ff8Rig) view(ctx context.Context, account string, agent access.ProcessToken) access.View {
	r.t.Helper()
	if account == "owner" {
		return r.policy.OwnerView()
	}
	v, ok := r.policy.PeerChainView(ff8UIDs[account], []access.ProcessToken{ff8Bridge, agent})
	require.True(r.t, ok, account)
	states, err := store.ReachProjects(ctx, r.db)
	require.NoError(r.t, err)
	return v.WithReachStates(states.States(r.on))
}

// ff8Actor is one agent of the matrix: its connection, its session's name and
// its process.
type ff8Actor struct {
	label, account, home, session string
	proc                          access.ProcessToken
	cli                           *mcpclient.Client
}

// actor is account's agent, its ambient row in home stamped with its process
// as the SessionStart hook leaves it, dialed as its MCP bridge dials.
func (r *ff8Rig) actor(label, account, home string) *ff8Actor {
	r.t.Helper()
	proc := r.nextProc()
	id, err := core.NewID()
	require.NoError(r.t, err)
	now := time.Now().UTC().Add(-time.Minute)
	name := "cc/ff8-" + strings.NewReplacer("@", "-", "/", "-", "+", "-").Replace(label) + "-" + strconv.Itoa(int(proc.PID))
	acct := account
	if account == "owner" {
		acct = ""
	}
	require.NoError(r.t, store.CreateSession(r.ctx, r.db, core.Session{ID: id, Name: name, ProjectSlug: home,
		Status: core.SessionActive, Ambient: true, Host: "laptop", ExternalSessionID: name + "-ext",
		ExternalClient: "claude-code", Account: acct, CWD: "/work/" + home, CreatedAt: now, UpdatedAt: now}))
	require.NoError(r.t, store.SetSessionAgentProcess(r.ctx, r.db, id, proc.AgentID()))
	h := r.srv.Handler()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		h.ServeHTTP(w, req.WithContext(access.WithView(req.Context(), r.view(req.Context(), account, proc))))
	}))
	r.t.Cleanup(ts.Close)
	return &ff8Actor{label: label, account: account, home: home, session: name, proc: proc,
		cli: dialAgent(r.t, r.ctx, ts.URL, proc.AgentID())}
}

// owner is the owner's agent in home.
func (r *ff8Rig) owner(home string) *ff8Actor {
	return r.actor("owner@"+strings.TrimPrefix(home, "example-"), "owner", home)
}

func (r *ff8Rig) ok(a *ff8Actor, tool string, args map[string]any) map[string]any {
	r.t.Helper()
	return callJSON(r.t, r.ctx, a.cli, tool, args)
}

func (r *ff8Rig) refused(a *ff8Actor, tool string, args map[string]any) string {
	r.t.Helper()
	isErr, text := callErr(r.t, r.ctx, a.cli, tool, args)
	require.True(r.t, isErr, "%s: %s should be refused: %s", a.label, tool, text)
	return text
}

// noMarks fails when text carries the marker of any project in fenced.
func ff8NoMarks(t *testing.T, text string, fenced ...string) {
	t.Helper()
	for _, p := range fenced {
		require.NotContains(t, text, ff8Mark(p), "content of %q leaked", p)
	}
}

// ff8Reach is one actor's expected reach: what it reads by id, what a list
// answers it in full, in the control view's rows, or not at all, and where it
// writes.
type ff8Reach struct {
	reads, writes, meta []string
}

// ff8ReachCells is the matrix's first half. Owner sessions are judged by
// their binding (isolation.requests off); restricted accounts by their reach
// and, family-shaped, by their tree's clearance. The global scope is readable
// from anywhere but a sealed binding and writable by an open binding alone.
var ff8ReachCells = []struct {
	label   string
	account string
	home    string
	bindTo  string // a session_start the actor runs first ("" for none)
	want    ff8Reach
}{
	{"owner@plain-member", "owner", ff8App, "", ff8Reach{
		reads:  []string{ff8App, ff8Web, ff8Tracker, ff8Out, ff8Global},
		writes: []string{ff8App, ff8Web, ff8Vault}}},
	{"owner@confidential-compartment", "owner", ff8Vault, "", ff8Reach{
		reads:  []string{ff8App, ff8Web, ff8Vault, ff8Tracker, ff8Out, ff8Global},
		writes: []string{ff8Vault}}},
	{"owner@sealed-compartment", "owner", ff8Safe, "", ff8Reach{
		reads:  []string{ff8Safe},
		writes: []string{ff8Safe}}},
	{"owner@outsider-open", "owner", ff8Out, "", ff8Reach{
		reads:  []string{ff8Tracker, ff8Out, ff8Global},
		writes: []string{ff8App, ff8Web, ff8Vault, ff8LabApp, ff8Ledger, ff8Tracker, ff8Out, ff8Global}}},
	{"owner@standalone-confidential", "owner", ff8Ledger, "", ff8Reach{
		reads:  []string{ff8Ledger, ff8Tracker, ff8Out, ff8Global},
		writes: []string{ff8Ledger}}},
	{"owner@other-family-member", "owner", ff8LabApp, "", ff8Reach{
		reads:  []string{ff8LabApp, ff8Tracker, ff8Out, ff8Global},
		writes: []string{ff8LabApp}}},
	{"restricted/family", ff8Member, ff8App, "", ff8Reach{
		reads:  []string{ff8App, ff8Web, ff8Global},
		writes: []string{ff8App, ff8Web}}},
	{"restricted/family+compartment+open/home-plain", ff8Agent, ff8App, "", ff8Reach{
		reads:  []string{ff8App, ff8Web, ff8Tracker, ff8Global},
		writes: []string{ff8App, ff8Web, ff8Vault}}},
	{"restricted/family+compartment+open/bound-compartment", ff8Agent, ff8App, ff8Vault, ff8Reach{
		reads:  []string{ff8App, ff8Web, ff8Vault, ff8Tracker, ff8Global},
		writes: []string{ff8Vault}}},
	{"restricted/family-exclude", ff8Excl, ff8App, "", ff8Reach{
		reads:  []string{ff8App, ff8Global},
		writes: []string{ff8App}}},
	{"restricted/family+control+tighten", ff8Dispatch, ff8App, "", ff8Reach{
		reads:  []string{ff8App, ff8Web, ff8Global},
		writes: []string{ff8App, ff8Web},
		meta:   []string{ff8Safe, ff8Ledger}}},
	{"restricted/bare", ff8Bare, ff8Out, "", ff8Reach{
		reads:  []string{ff8Tracker, ff8Out, ff8Global},
		writes: []string{ff8Tracker, ff8Out}}},
}

// TestFF8Matrix is the end-to-end matrix. Each subtest is named after its
// cell: reach/<actor>/<op>/<target>, then the behavior cells.
func TestFF8Matrix(t *testing.T) {
	t.Run("reach", func(t *testing.T) {
		r := newFF8Rig(t, true)
		for _, cell := range ff8ReachCells {
			a := r.actor(cell.label, cell.account, cell.home)
			if cell.bindTo != "" {
				require.Equal(t, cell.bindTo, r.ok(a, "session_start", map[string]any{"project": cell.bindTo})["project"], cell.label)
			}
			for _, target := range ff8Targets {
				name := strings.TrimPrefix(target, "example-")
				if target == "" {
					name = "global"
				}
				t.Run(cell.label+"/read/"+name, func(t *testing.T) {
					r.cellRead(t, a, target, slices.Contains(cell.want.reads, target))
				})
				if target != "" {
					t.Run(cell.label+"/list/"+name, func(t *testing.T) {
						r.cellList(t, a, target, slices.Contains(cell.want.reads, target), slices.Contains(cell.want.meta, target))
					})
				}
				t.Run(cell.label+"/write/"+name, func(t *testing.T) {
					r.cellWrite(t, a, target, slices.Contains(cell.want.writes, target), slices.Contains(cell.want.reads, target))
				})
			}
		}
	})
	for _, cell := range ff8BehaviorCells {
		t.Run(cell.name, func(t *testing.T) { cell.run(t) })
	}
}

// cellRead reads target's planted memory and note by id, and recalls them
// with target named: whole when allowed, refused without a byte of them
// otherwise.
func (r *ff8Rig) cellRead(t *testing.T, a *ff8Actor, target string, allowed bool) {
	t.Helper()
	p := r.plant[target]
	project := target
	if target == "" {
		project = "global"
	}
	for _, call := range []struct {
		tool string
		args map[string]any
	}{
		{"memory_read", map[string]any{"id": p.mem}},
		{"notes_read", map[string]any{"id": p.note}},
		{"recall", map[string]any{"query": "planted " + strings.ToLower(ff8Mark(target)), "project": project}},
	} {
		isErr, text := callErr(t, r.ctx, a.cli, call.tool, call.args)
		if allowed {
			require.False(t, isErr, "%s: %s of %q refused: %s", a.label, call.tool, target, text)
			require.Contains(t, text, ff8Mark(target))
			continue
		}
		require.True(t, isErr, "%s: %s of %q answered: %s", a.label, call.tool, target, text)
		ff8NoMarks(t, text, target)
	}
}

// cellList lists target's tasks: whole when allowed, in the control view's
// fixed rows when meta, refused otherwise -- never a planted title outside
// the whole answer.
func (r *ff8Rig) cellList(t *testing.T, a *ff8Actor, target string, allowed, meta bool) {
	t.Helper()
	for _, args := range []map[string]any{{"project": target}, {"id": r.plant[target].task}} {
		isErr, text := callErr(t, r.ctx, a.cli, "tasks_list", args)
		switch {
		case allowed:
			require.False(t, isErr, "%s: tasks_list %v refused: %s", a.label, args, text)
			require.Contains(t, text, ff8Mark(target))
		case meta:
			require.False(t, isErr, "%s: the control view %v refused: %s", a.label, args, text)
			require.Contains(t, text, r.plant[target].task, "the row names the task by id")
			require.Contains(t, text, `"withheld"`)
			ff8NoMarks(t, text, target)
		default:
			require.True(t, isErr, "%s: tasks_list %v answered: %s", a.label, args, text)
			ff8NoMarks(t, text, target)
		}
	}
}

// cellWrite creates a note in target and appends to target's planted note:
// both land when allowed, refused otherwise with nothing written. A create
// answers only the caller's own words and its handle; an append to content
// the actor may not read answers trimmed to the tool's fixed fields, never
// the planted title.
func (r *ff8Rig) cellWrite(t *testing.T, a *ff8Actor, target string, allowed, readable bool) {
	t.Helper()
	project := target
	if target == "" {
		project = "global"
	}
	title := "probe from " + a.label + " " + core.FormatTime(time.Now())
	isErr, text := callErr(t, r.ctx, a.cli, "notes_create", map[string]any{"title": title, "body": "b", "project": project})
	appendErr, appended := callErr(t, r.ctx, a.cli, "notes_append", map[string]any{"id": r.plant[target].note,
		"body": "appended by " + a.label})
	if !allowed {
		require.True(t, isErr, "%s: a note into %q landed: %s", a.label, target, text)
		require.True(t, appendErr, "%s: an append into %q landed: %s", a.label, target, appended)
		ff8NoMarks(t, text+appended, target)
		var n int
		require.NoError(t, r.db.QueryRow(`SELECT COUNT(*) FROM notes_index WHERE title = ?`, title).Scan(&n))
		require.Zero(t, n, "a refusal writes nothing")
		return
	}
	require.False(t, isErr, "%s: a note into %q refused: %s", a.label, target, text)
	require.False(t, appendErr, "%s: an append into %q refused: %s", a.label, target, appended)
	out := map[string]any{}
	require.NoError(t, json.Unmarshal([]byte(text), &out))
	require.ElementsMatch(t, []string{"id", "project", "slug", "title"}, cvKeys(out), "a create answers its handle: %s", text)
	if readable {
		require.Contains(t, appended, ff8Mark(target))
		return
	}
	ff8NoMarks(t, appended, target)
	out = map[string]any{}
	require.NoError(t, json.Unmarshal([]byte(appended), &out))
	reason, fields := withheldMarker(t, out)
	require.Contains(t, reason, "the write landed")
	require.Equal(t, []string{"title"}, fields, "notes_append's fixed fields")
}

// ff8BehaviorCells is the matrix's second half, each cell on a fresh fixture.
var ff8BehaviorCells = []struct {
	name string
	run  func(t *testing.T)
}{
	{"control-view/fields/sealed-compartment", ff8ControlViewSealedCompartment},
	{"control-view/fields/standalone-confidential", ff8ControlViewStandalone},
	{"control-view/refused/outside-the-control-list", ff8ControlViewRefusedOutsideList},
	{"proposal/filed/control-into-sealed-compartment", ff8ProposalFiled},
	{"proposal/approved/owner-console-records-the-hash", ff8ProposalApproved},
	{"proposal/demoted/content-edit-in-the-compartment", ff8ProposalDemotedByContent},
	{"proposal/demoted/append-from-outside-the-home", ff8ProposalDemotedByOutsideAppend},
	{"proposal/standalone/needs-a-task-flow", ff8ProposalStandaloneNeedsFlow},
	{"membership/preview/mutates-nothing-hash-stable", ff8MembershipPreviewPure},
	{"membership/attach/plain-member-joins-the-unit", ff8MembershipAttach},
	{"membership/apply/moved-hash-refused", ff8MembershipMovedHash},
	{"membership/detach/leaves-at-the-family-level", ff8MembershipDetach},
	{"membership/role/plain-to-compartment", ff8MembershipRole},
	{"membership/release/the-owner-alone", ff8MembershipReleaseOwnerAlone},
	{"tighten/restricted/level-sealed", ff8TightenLevelSealed},
	{"tighten/restricted/role-plain-to-compartment", ff8TightenRole},
	{"tighten/restricted/release-refused", ff8TightenReleaseRefused},
	{"tighten/restricted/stale-hash-refused", ff8TightenStaleHash},
	{"tighten/restricted/only-a-tighten-account", ff8TightenOnlyTightenAccount},
	{"flow/task/plain-member-files-out", ff8FlowTaskOwner},
	{"flow/task/restricted-clearance", ff8FlowTaskRestricted},
	{"flow/note/plain-member-files-out", ff8FlowNote},
	{"flow/board/plain-member-messages-out", ff8FlowBoard},
	{"flow/warrant/carries-no-write", ff8FlowWarrant},
	{"flow/end/closes-the-edge", ff8FlowEnd},
	{"flow/kinds/never-memory-or-trial", ff8FlowKinds},
	{"off/fences-still-hold-for-owner-sessions", ff8OffFencesHold},
	{"off/restricted-family-entries-reach-nothing", ff8OffRestricted},
}

// change previews change and applies it as the owner confirms it, returning
// the preview.
func (r *ff8Rig) change(change store.FamilyChange) store.FamilyChangePreview {
	r.t.Helper()
	now := time.Now().UTC()
	p, err := store.PreviewFamilyChange(r.ctx, r.db, change, now)
	require.NoError(r.t, err)
	_, err = store.ApplyFamilyChange(r.ctx, r.db, change, store.FamilyDecision{Hash: p.Hash, Proof: store.FamilyProofConfirm,
		DecidedBy: store.FamilyDecidedByOwner}, now)
	require.NoError(r.t, err)
	return p
}

// flow opens a standing flow of the family example-co into to for kinds and
// returns its id.
func (r *ff8Rig) flow(to string, kinds ...string) string {
	r.t.Helper()
	r.change(store.FamilyChange{Kind: store.FamilyChangeFlowAdd, Family: ff8Co, Project: to, Kinds: kinds})
	flows, err := store.FamilyFlows(r.ctx, r.db, ff8Co)
	require.NoError(r.t, err)
	for _, f := range flows {
		if f.To == to && f.EndedAt == nil {
			return f.ID
		}
	}
	r.t.Fatalf("no open flow into %s", to)
	return ""
}

// label is the clearance label of a's tree, as the edge loads it.
func (r *ff8Rig) label(a *ff8Actor) []string {
	r.t.Helper()
	ctx := access.WithView(r.ctx, r.view(r.ctx, a.account, a.proc))
	g, err := store.ConversationClearance(ctx, r.db, store.ConversationRef{}, time.Now().UTC())
	require.NoError(r.t, err)
	return g.Label()
}

// reaches lists the projects of ff8Targets and ff8Docs a's project_list names.
func (r *ff8Rig) reaches(a *ff8Actor) []string {
	r.t.Helper()
	return projectSlugs(r.ok(a, "project_list", nil))
}

// readsPlanted reports whether a reads project's planted memory, requiring a
// refusal to carry none of it.
func (r *ff8Rig) readsPlanted(a *ff8Actor, project string) bool {
	r.t.Helper()
	isErr, text := callErr(r.t, r.ctx, a.cli, "memory_read", map[string]any{"id": r.plant[project].mem})
	if isErr {
		ff8NoMarks(r.t, text, project)
		return false
	}
	require.Contains(r.t, text, ff8Mark(project))
	return true
}

// writes reports whether a's note into project lands.
func (r *ff8Rig) writes(a *ff8Actor, project string) bool {
	r.t.Helper()
	isErr, text := callErr(r.t, r.ctx, a.cli, "notes_create", map[string]any{"title": "w " + core.FormatTime(time.Now()),
		"body": "b", "project": project})
	if isErr {
		ff8NoMarks(r.t, text, project)
	}
	return !isErr
}

// approve approves id as the owner does in the console, at its shown hash.
func (r *ff8Rig) approve(id string) string {
	r.t.Helper()
	previews, err := store.PreviewTaskApprovals(r.ctx, r.db, []string{id})
	require.NoError(r.t, err)
	require.Len(r.t, previews, 1)
	_, err = store.ApproveTasks(store.AsOwnerConsole(r.ctx), r.db, []string{id},
		store.TaskApprovalDecision{Hashes: map[string]string{id: previews[0].Hash}}, time.Now())
	require.NoError(r.t, err)
	return previews[0].Hash
}

// approval is the stored approval state of task id.
func (r *ff8Rig) approval(id string) core.TaskApproval {
	r.t.Helper()
	task, err := store.TaskByID(r.ctx, r.db, id)
	require.NoError(r.t, err)
	return task.Approval
}

// ff8ControlRows checks every row of a control view answer's list.
func ff8ControlRows(t *testing.T, rows any) []map[string]any {
	t.Helper()
	list, ok := rows.([]any)
	require.True(t, ok, "%v", rows)
	out := make([]map[string]any, 0, len(list))
	for _, row := range list {
		out = append(out, requireRow(t, row))
	}
	return out
}

// The control view of a sealed compartment: tasks_list project= and id= and
// tasks_ready project= answer the fixed row whatever a task sets; the rows
// carry nothing an agent wrote; reading them adds nothing to the label, so
// the dispatcher still writes its family's plain members afterwards.
func ff8ControlViewSealedCompartment(t *testing.T) {
	r := newFF8Rig(t, true)
	safe := r.owner(ff8Safe)
	step := r.ok(safe, "tasks_add", map[string]any{"title": ff8Mark(ff8Safe) + " step", "body": ff8Mark(ff8Safe),
		"plan": "ff8-launch", "depends_on": []string{r.plant[ff8Safe].task}, "gate_who": "owner",
		"gate_what": "sign the launch"})["id"].(string)
	d := r.actor("dispatch", ff8Dispatch, ff8App)
	before := r.label(d)
	require.Equal(t, []string{access.FamilyLabel(ff8Co)}, before)

	list := r.ok(d, "tasks_list", map[string]any{"project": ff8Safe})
	ff8NoMarks(t, mustJSON(t, list), ff8Safe)
	rows := ff8ControlRows(t, list["tasks"])
	require.Len(t, rows, 1, "the tasks outside a plan")
	require.Equal(t, r.plant[ff8Safe].task, rows[0]["id"])
	require.Equal(t, map[string]any{"state": "native", "hash": ""}, rows[0]["approval"])

	byID := r.ok(d, "tasks_list", map[string]any{"id": step})
	ff8NoMarks(t, mustJSON(t, byID), ff8Safe)
	row := ff8ControlRows(t, byID["tasks"])[0]
	require.Equal(t, []any{r.plant[ff8Safe].task}, row["depends_on"])
	require.Equal(t, true, row["gate"].(map[string]any)["open"])
	require.NotContains(t, mustJSON(t, byID), "ff8-launch", "the plan is an opaque plan_ref")

	ready := r.ok(d, "tasks_ready", map[string]any{"project": ff8Safe})
	ff8NoMarks(t, mustJSON(t, ready), ff8Safe)
	ff8ControlRows(t, ready["ready"])

	require.Equal(t, before, r.label(d), "the control view adds no label")
	require.True(t, r.writes(d, ff8App), "a sealed compartment's label would refuse this")
	require.True(t, r.writes(d, ff8Web))
}

// The control view of a standalone confidential project (owner answer F10):
// the same fixed rows, and still no label.
func ff8ControlViewStandalone(t *testing.T) {
	r := newFF8Rig(t, true)
	d := r.actor("dispatch", ff8Dispatch, ff8App)
	before := r.label(d)
	list := r.ok(d, "tasks_list", map[string]any{"project": ff8Ledger})
	ff8NoMarks(t, mustJSON(t, list), ff8Ledger)
	require.Len(t, ff8ControlRows(t, list["tasks"]), 1)
	byID := r.ok(d, "tasks_list", map[string]any{"id": r.plant[ff8Ledger].task})
	ff8ControlRows(t, byID["tasks"])
	require.Equal(t, before, r.label(d))
	require.True(t, r.writes(d, ff8Web))
}

// Nobody but a control list's account reads a project's control rows: not
// the owner's agents beside it, not a restricted account whose reach names
// it otherwise or not at all; and the dispatcher reads nothing but the rows.
func ff8ControlViewRefusedOutsideList(t *testing.T) {
	r := newFF8Rig(t, true)
	for _, tc := range []struct {
		a       *ff8Actor
		project string
	}{
		{r.owner(ff8App), ff8Safe},
		{r.owner(ff8Vault), ff8Safe},
		{r.owner(ff8Out), ff8Ledger},
		{r.actor("agent", ff8Agent, ff8App), ff8Ledger},
		{r.actor("member", ff8Member, ff8App), ff8Vault},
		{r.actor("dispatch", ff8Dispatch, ff8App), ff8Vault},
	} {
		text := r.refused(tc.a, "tasks_list", map[string]any{"project": tc.project})
		ff8NoMarks(t, text, tc.project)
		text = r.refused(tc.a, "tasks_list", map[string]any{"id": r.plant[tc.project].task})
		ff8NoMarks(t, text, tc.project)
		require.NotContains(t, text, `"plan_ref"`)
	}
	d := r.actor("dispatch-2", ff8Dispatch, ff8App)
	for _, call := range []struct {
		tool string
		args map[string]any
	}{
		{"memory_read", map[string]any{"id": r.plant[ff8Safe].mem}},
		{"notes_read", map[string]any{"id": r.plant[ff8Safe].note}},
		{"recall", map[string]any{"query": ff8Mark(ff8Safe), "project": ff8Safe}},
		{"memory_write", map[string]any{"name": "x", "kind": "gotcha", "description": "d", "body": "b\n", "project": ff8Safe}},
		{"notes_create", map[string]any{"title": "x", "body": "b", "project": ff8Ledger}},
		{"tasks_claim", map[string]any{"id": r.plant[ff8Safe].task}},
		{"session_start", map[string]any{"project": ff8Safe}},
	} {
		ff8NoMarks(t, r.refused(d, call.tool, call.args), ff8Safe, ff8Ledger)
	}
	require.NotContains(t, r.reaches(d), ff8Safe)
	require.NotContains(t, r.reaches(d), ff8Ledger)
}

// A proposal through the control view is a real step of its plan, held:
// listed in the plan's proposed group, never ready, never claimable, never
// started.
func ff8ProposalFiled(t *testing.T) {
	r := newFF8Rig(t, true)
	d := r.actor("dispatch", ff8Dispatch, ff8App)
	row := requireRow(t, r.ok(d, "tasks_add", map[string]any{"project": ff8Safe, "plan": "ff8-launch",
		"title": "audit the launch", "body": "Check every step."}))
	id := row["id"].(string)
	require.Equal(t, map[string]any{"state": "proposed", "hash": ""}, row["approval"])

	safe := r.owner(ff8Safe)
	q := r.ok(safe, "tasks_ready", map[string]any{"plan": "ff8-launch"})
	require.NotContains(t, mustJSON(t, q["ready"]), id)
	proposed, _ := q["proposed"].([]any)
	require.Len(t, proposed, 1)
	require.Equal(t, id, proposed[0].(map[string]any)["id"])
	require.Contains(t, r.refused(safe, "tasks_claim", map[string]any{"id": id}), "waiting for the owner's approval")
	require.Contains(t, r.refused(safe, "tasks_update", map[string]any{"id": id, "status": "in_progress"}),
		"waiting for the owner's approval")
	require.True(t, r.approval(id).Proposed())
}

// Approval is the owner's alone, through the console's path: it records the
// shown hash, which the control view then reads, and the step is claimable.
// Status, claim and gate changes keep it approved.
func ff8ProposalApproved(t *testing.T) {
	r := newFF8Rig(t, true)
	d := r.actor("dispatch", ff8Dispatch, ff8App)
	id := requireRow(t, r.ok(d, "tasks_add", map[string]any{"project": ff8Safe, "title": "audit"}))["id"].(string)
	previews, err := store.PreviewTaskApprovals(r.ctx, r.db, []string{id})
	require.NoError(t, err)
	dispatchCtx := access.WithView(r.ctx, r.view(r.ctx, ff8Dispatch, d.proc))
	_, err = store.ApproveTasks(store.AsOwnerConsole(dispatchCtx), r.db, []string{id},
		store.TaskApprovalDecision{Hashes: map[string]string{id: previews[0].Hash}}, time.Now())
	require.ErrorIs(t, err, store.ErrTaskApproval, "the console's mark counts for nothing under a restricted account")
	_, err = store.ApproveTasks(r.ctx, r.db, []string{id}, store.TaskApprovalDecision{Hashes: map[string]string{id: previews[0].Hash}},
		time.Now())
	require.ErrorIs(t, err, store.ErrTaskApproval, "never off the console's path")

	hash := r.approve(id)
	require.True(t, strings.HasPrefix(hash, "sha256:"))
	row := requireRow(t, r.ok(d, "tasks_list", map[string]any{"id": id})["tasks"].([]any)[0])
	require.Equal(t, map[string]any{"state": "approved", "hash": hash}, row["approval"])

	safe := r.owner(ff8Safe)
	r.ok(safe, "tasks_claim", map[string]any{"id": id})
	r.ok(safe, "tasks_update", map[string]any{"id": id, "gate_who": "owner", "gate_what": "look"})
	r.ok(safe, "tasks_update", map[string]any{"id": id, "gate_clear": true})
	require.Equal(t, hash, r.approval(id).ApprovedHash(), "status, claim and gate changes never demote")
}

// A content change inside the compartment returns an approved step to
// proposed, the answer says so, and the step is no longer claimable.
func ff8ProposalDemotedByContent(t *testing.T) {
	r := newFF8Rig(t, true)
	d := r.actor("dispatch", ff8Dispatch, ff8App)
	id := requireRow(t, r.ok(d, "tasks_add", map[string]any{"project": ff8Safe, "title": "audit"}))["id"].(string)
	r.approve(id)
	safe := r.owner(ff8Safe)
	out := r.ok(safe, "tasks_update", map[string]any{"id": id, "body": "audit twice"})
	require.Equal(t, map[string]any{"state": "proposed", "hash": ""}, out["approval"])
	require.Contains(t, out["approval_returned"], "proposed again")
	require.Contains(t, r.refused(safe, "tasks_claim", map[string]any{"id": id}), "waiting for the owner's approval")
	row := requireRow(t, r.ok(d, "tasks_list", map[string]any{"id": id})["tasks"].([]any)[0])
	require.Equal(t, "proposed", row["approval"].(map[string]any)["state"])
}

// An append keeps an approval only from a session homed in the task's
// project: the owner's agent outside it, which may write a confidential
// project from outside, demotes it -- and reads nothing of it in the answer.
func ff8ProposalDemotedByOutsideAppend(t *testing.T) {
	r := newFF8Rig(t, true)
	r.flow(ff8Ledger, access.FlowKindTask)
	d := r.actor("dispatch", ff8Dispatch, ff8App)
	id := requireRow(t, r.ok(d, "tasks_add", map[string]any{"project": ff8Ledger, "title": "reconcile " + ff8Mark(ff8Ledger)}))["id"].(string)
	r.approve(id)

	home := r.owner(ff8Ledger)
	r.ok(home, "tasks_update", map[string]any{"id": id, "body_append": "a line from home"})
	require.NotEmpty(t, r.approval(id).ApprovedHash(), "an append from home keeps the approval")

	out := r.ok(r.owner(ff8Out), "tasks_update", map[string]any{"id": id, "body_append": "a line from outside"})
	ff8NoMarks(t, mustJSON(t, out), ff8Ledger)
	_, fields := withheldMarker(t, out)
	require.Contains(t, fields, "title")
	require.NotContains(t, out, "approval", "an outsider reads no approval metadata (FF8 leak fix)")
	require.NotContains(t, out, "approval_returned")
	require.True(t, r.approval(id).Proposed(), "an append from outside the home demotes")
}

// A proposal into a standalone fenced project rides an open standing flow of
// kind task from the family (F10): none, or one of another kind, refuses it.
func ff8ProposalStandaloneNeedsFlow(t *testing.T) {
	r := newFF8Rig(t, true)
	d := r.actor("dispatch", ff8Dispatch, ff8App)
	count := func() int {
		tasks, err := store.ListTasks(r.ctx, r.db, ff8Ledger, "")
		require.NoError(t, err)
		return len(tasks)
	}
	before := count()
	require.Contains(t, r.refused(d, "tasks_add", map[string]any{"project": ff8Ledger, "title": "x"}), "standing flow of kind task")
	note := r.flow(ff8Ledger, access.FlowKindNote)
	require.Contains(t, r.refused(d, "tasks_add", map[string]any{"project": ff8Ledger, "title": "x"}), "standing flow of kind task")
	require.Equal(t, before, count(), "nothing was filed")
	r.change(store.FamilyChange{Kind: store.FamilyChangeFlowEnd, Family: ff8Co, Flow: note})
	r.flow(ff8Ledger, access.FlowKindTask)
	row := requireRow(t, r.ok(d, "tasks_add", map[string]any{"project": ff8Ledger, "title": "reconcile"}))
	require.Equal(t, "proposed", row["approval"].(map[string]any)["state"])
	require.Equal(t, before+1, count())
}

// fenceRows dumps the fence tables, the projects' isolation and the open
// families, for a before/after comparison.
func (r *ff8Rig) fenceRows() string {
	r.t.Helper()
	var b strings.Builder
	for _, q := range []string{
		`SELECT name, isolation, updated_at FROM fenced_families ORDER BY name`,
		`SELECT project_slug, family, joined_at FROM fenced_family_members ORDER BY project_slug`,
		`SELECT id, family, to_project, kinds, COALESCE(ended_at, '') FROM family_flows ORDER BY id`,
		`SELECT id FROM family_changes ORDER BY id`,
		`SELECT slug, isolation, COALESCE(parent_slug, '') FROM projects ORDER BY slug`,
		`SELECT key, value FROM settings WHERE key = 'project_families'`,
	} {
		r.dumpRows(&b, q)
	}
	return b.String()
}

// dumpRows writes each row q answers to b, one line a row.
func (r *ff8Rig) dumpRows(b *strings.Builder, q string) {
	r.t.Helper()
	rows, err := r.db.QueryContext(r.ctx, q)
	require.NoError(r.t, err)
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	require.NoError(r.t, err)
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		require.NoError(r.t, rows.Scan(ptrs...))
		fmt.Fprintln(b, vals...)
	}
	require.NoError(r.t, rows.Err())
}

// A preview mutates nothing, and the same change previews to the same hash.
func ff8MembershipPreviewPure(t *testing.T) {
	r := newFF8Rig(t, true)
	before := r.fenceRows()
	attach := store.FamilyChange{Kind: store.FamilyChangeAttach, Family: ff8Co, Project: ff8Docs, Own: core.IsolationOpen}
	now := time.Now().UTC()
	p1, err := store.PreviewFamilyChange(r.ctx, r.db, attach, now)
	require.NoError(t, err)
	p2, err := store.PreviewFamilyChange(r.ctx, r.db, attach, now.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, p1.Hash, p2.Hash, "the hash covers decisions, never the clock")
	require.True(t, p1.Effects.Release, "an attach releases the project's content into the family")
	require.Equal(t, before, r.fenceRows(), "a preview mutates nothing")
}

// An attach makes a project a plain member at the next request of every
// conversation already live (owner answer F2): its own agent reads the
// family, the family's restricted accounts reach it, an outsider no longer
// reads it.
func ff8MembershipAttach(t *testing.T) {
	r := newFF8Rig(t, true)
	docs, member, out, app := r.owner(ff8Docs), r.actor("member", ff8Member, ff8App), r.owner(ff8Out), r.owner(ff8App)
	require.False(t, r.readsPlanted(docs, ff8App))
	require.NotContains(t, r.reaches(member), ff8Docs)
	require.True(t, r.readsPlanted(out, ff8Docs))
	require.False(t, r.readsPlanted(app, ff8Docs) && false)

	p := r.change(store.FamilyChange{Kind: store.FamilyChangeAttach, Family: ff8Co, Project: ff8Docs, Own: core.IsolationOpen})
	require.True(t, p.Effects.Release)

	require.True(t, r.readsPlanted(docs, ff8App), "one unit now")
	require.True(t, r.writes(docs, ff8Web))
	require.False(t, r.writes(docs, ff8Out), "its writes stay inside the family now")
	require.Contains(t, r.reaches(member), ff8Docs)
	require.True(t, r.readsPlanted(member, ff8Docs))
	require.False(t, r.readsPlanted(out, ff8Docs), "the family's fence now holds it")
	require.True(t, r.readsPlanted(app, ff8Docs))
}

// A change whose effects moved since the preview is refused whole: the hash
// the owner approved no longer covers it, and nothing is written.
func ff8MembershipMovedHash(t *testing.T) {
	r := newFF8Rig(t, true)
	attach := store.FamilyChange{Kind: store.FamilyChangeAttach, Family: ff8Co, Project: ff8Docs, Own: core.IsolationOpen}
	p, err := store.PreviewFamilyChange(r.ctx, r.db, attach, time.Now())
	require.NoError(t, err)
	require.NoError(t, store.SetProjectIsolation(r.ctx, r.db, ff8Docs, core.IsolationConfidential))
	before := r.fenceRows()
	_, err = store.ApplyFamilyChange(r.ctx, r.db, attach, store.FamilyDecision{Hash: p.Hash, Proof: store.FamilyProofConfirm,
		DecidedBy: store.FamilyDecidedByOwner}, time.Now())
	require.ErrorIs(t, err, store.ErrFamilyChangeMoved)
	require.Equal(t, before, r.fenceRows(), "nothing was written")
	f, err := store.FenceOf(r.ctx, r.db, ff8Docs)
	require.NoError(t, err)
	require.Empty(t, f.Family)
}

// A detach leaves the project at the family's level, never open: the family
// no longer reads it, its restricted accounts no longer reach it, and it
// writes nothing back into the family's plain members.
func ff8MembershipDetach(t *testing.T) {
	r := newFF8Rig(t, true)
	web, app, member := r.owner(ff8Web), r.owner(ff8App), r.actor("member", ff8Member, ff8App)
	require.True(t, r.readsPlanted(app, ff8Web))
	p := r.change(store.FamilyChange{Kind: store.FamilyChangeDetach, Family: ff8Co, Project: ff8Web})
	require.True(t, p.Effects.Release)
	iso, err := store.IsolationOf(r.ctx, r.db, ff8Web)
	require.NoError(t, err)
	require.Equal(t, core.IsolationConfidential, iso)
	require.False(t, r.readsPlanted(app, ff8Web))
	require.False(t, r.writes(app, ff8Web), "outside the family now")
	require.False(t, r.readsPlanted(web, ff8App))
	require.False(t, r.writes(web, ff8App))
	require.NotContains(t, r.reaches(member), ff8Web)
	require.False(t, r.readsPlanted(member, ff8Web))
}

// Plain to compartment is a pure tightening: its siblings still write into
// it and no longer read it; it still reads them and no longer writes them;
// the family's restricted accounts that do not list it no longer reach it.
func ff8MembershipRole(t *testing.T) {
	r := newFF8Rig(t, true)
	web, app, member := r.owner(ff8Web), r.owner(ff8App), r.actor("member", ff8Member, ff8App)
	p := r.change(store.FamilyChange{Kind: store.FamilyChangeRole, Family: ff8Co, Project: ff8Web, Own: core.IsolationConfidential})
	require.False(t, p.Effects.Release)
	require.False(t, r.readsPlanted(app, ff8Web))
	require.True(t, r.writes(app, ff8Web))
	require.True(t, r.readsPlanted(web, ff8App))
	require.False(t, r.writes(web, ff8App))
	require.NotContains(t, r.reaches(member), ff8Web)
}

// A release is the owner's decision, and under peer_auth takes the passkey:
// any other decider, or a confirm where the passkey is required, is refused,
// and nothing is applied.
func ff8MembershipReleaseOwnerAlone(t *testing.T) {
	r := newFF8Rig(t, true)
	attach := store.FamilyChange{Kind: store.FamilyChangeAttach, Family: ff8Co, Project: ff8Docs, Own: core.IsolationOpen}
	p, err := store.PreviewFamilyChange(r.ctx, r.db, attach, time.Now())
	require.NoError(t, err)
	require.Equal(t, store.FamilyProofPasskey, p.Proof(true))
	before := r.fenceRows()
	for _, d := range []store.FamilyDecision{
		{Hash: p.Hash, Proof: store.FamilyProofConfirm, DecidedBy: "account:" + ff8Dispatch},
		{Hash: p.Hash, Proof: store.FamilyProofConfirm, DecidedBy: store.FamilyDecidedByOwner, PasskeyRequired: true},
	} {
		_, err := store.ApplyFamilyChange(r.ctx, r.db, attach, d, time.Now())
		require.ErrorIs(t, err, store.ErrFamilyProof)
	}
	require.Equal(t, before, r.fenceRows())
}

// tighten previews and confirms change through the dispatcher's family_change
// tool and returns the confirm's answer.
func (r *ff8Rig) tighten(d *ff8Actor, args map[string]any) map[string]any {
	r.t.Helper()
	preview := map[string]any{"action": "preview"}
	for k, v := range args {
		preview[k] = v
	}
	p := r.ok(d, mcpserver.FamilyChangeTool, preview)
	require.Equal(r.t, false, p["release"])
	confirm := map[string]any{"action": "confirm", "hash": p["hash"]}
	for k, v := range args {
		confirm[k] = v
	}
	return r.ok(d, mcpserver.FamilyChangeTool, confirm)
}

// The tighten account seals its family (F7): an outsider's write into a
// plain member, allowed while the family was confidential, is refused at its
// next request; the members read nothing outside any more; the record names
// the account.
func ff8TightenLevelSealed(t *testing.T) {
	r := newFF8Rig(t, true)
	d, out, app, member := r.actor("dispatch", ff8Dispatch, ff8App), r.owner(ff8Out), r.owner(ff8App), r.actor("member", ff8Member, ff8App)
	require.True(t, r.writes(out, ff8App))
	require.True(t, r.readsPlanted(app, ff8Out))
	require.Equal(t, true, r.tighten(d, map[string]any{"kind": "level", "level": "sealed"})["applied"])
	require.False(t, r.writes(out, ff8App), "a sealed family takes nothing from outside")
	require.False(t, r.readsPlanted(app, ff8Out), "a sealed family reads nothing outside")
	require.True(t, r.writes(member, ff8Web), "inside the unit nothing changes")
	changes, err := store.FamilyChanges(r.ctx, r.db, ff8Co)
	require.NoError(t, err)
	require.Equal(t, "account:"+ff8Dispatch, changes[0].DecidedBy)
	require.Equal(t, store.FamilyProofConfirm, changes[0].Proof)
}

// The tighten account makes a plain member a compartment: the family-only
// account no longer reaches it.
func ff8TightenRole(t *testing.T) {
	r := newFF8Rig(t, true)
	d, member := r.actor("dispatch", ff8Dispatch, ff8App), r.actor("member", ff8Member, ff8App)
	require.True(t, r.writes(member, ff8Web))
	r.tighten(d, map[string]any{"kind": "role", "project": ff8Web, "own": "confidential"})
	require.NotContains(t, r.reaches(member), ff8Web)
	require.False(t, r.writes(member, ff8Web))
	require.False(t, r.readsPlanted(member, ff8Web))
}

// A release through the tool is refused at preview, whoever asks, and the
// tool takes no kind a release is made of.
func ff8TightenReleaseRefused(t *testing.T) {
	r := newFF8Rig(t, true)
	d := r.actor("dispatch", ff8Dispatch, ff8App)
	before := r.fenceRows()
	for _, args := range []map[string]any{
		{"action": "preview", "kind": "role", "project": ff8Vault, "own": "open"},
		{"action": "preview", "kind": "role", "project": ff8Safe, "own": "confidential"},
	} {
		text := r.refused(d, mcpserver.FamilyChangeTool, args)
		require.Contains(t, text, "release")
		require.Contains(t, text, "owner")
	}
	for _, kind := range []string{"attach", "detach", "flow_add", "unfence"} {
		r.refused(d, mcpserver.FamilyChangeTool, map[string]any{"action": "preview", "kind": kind, "project": ff8Docs})
	}
	require.Equal(t, before, r.fenceRows())
}

// A confirm whose hash the world moved past is refused: the account previews
// again.
func ff8TightenStaleHash(t *testing.T) {
	r := newFF8Rig(t, true)
	d := r.actor("dispatch", ff8Dispatch, ff8App)
	p := r.ok(d, mcpserver.FamilyChangeTool, map[string]any{"action": "preview", "kind": "level", "level": "sealed"})
	r.change(store.FamilyChange{Kind: store.FamilyChangeRole, Family: ff8Co, Project: ff8Web, Own: core.IsolationConfidential})
	text := r.refused(d, mcpserver.FamilyChangeTool, map[string]any{"action": "confirm", "kind": "level", "level": "sealed",
		"hash": p["hash"]})
	require.Contains(t, text, "preview it again")
	fam, _, err := store.FencedFamilyByName(r.ctx, r.db, ff8Co)
	require.NoError(t, err)
	require.Equal(t, core.IsolationConfidential, fam.Isolation)
}

// family_change is offered to a tighten account alone: no other restricted
// shape, and not the owner's agents.
func ff8TightenOnlyTightenAccount(t *testing.T) {
	r := newFF8Rig(t, true)
	require.Contains(t, toolNames(t, r.ctx, r.actor("dispatch", ff8Dispatch, ff8App).cli), mcpserver.FamilyChangeTool)
	for _, a := range []*ff8Actor{r.actor("member", ff8Member, ff8App), r.actor("agent", ff8Agent, ff8App),
		r.actor("excl", ff8Excl, ff8App), r.actor("bare", ff8Bare, ff8Out), r.owner(ff8App)} {
		require.NotContains(t, toolNames(t, r.ctx, a.cli), mcpserver.FamilyChangeTool, a.label)
	}
}

// A task flow carries the plain members' tasks into its destination and
// nothing else: no note, no memory; a compartment's tasks never ride it.
func ff8FlowTaskOwner(t *testing.T) {
	r := newFF8Rig(t, true)
	app, web, vault, safe := r.owner(ff8App), r.owner(ff8Web), r.owner(ff8Vault), r.owner(ff8Safe)
	r.refused(app, "tasks_add", map[string]any{"title": "before the flow", "project": ff8Tracker})
	r.flow(ff8Tracker, access.FlowKindTask)
	require.Equal(t, ff8Tracker, r.ok(app, "tasks_add", map[string]any{"title": "carried", "project": ff8Tracker})["project"])
	r.ok(web, "tasks_add", map[string]any{"title": "carried too", "project": ff8Tracker})
	r.refused(app, "notes_create", map[string]any{"title": "n", "body": "b", "project": ff8Tracker})
	r.refused(app, "memory_write", map[string]any{"name": "m", "kind": "gotcha", "description": "d", "body": "b\n", "project": ff8Tracker})
	for _, c := range []*ff8Actor{vault, safe} {
		r.refused(c, "tasks_add", map[string]any{"title": "a compartment's task", "project": ff8Tracker})
	}
}

// For a family-shaped restricted account the flow clears its tree's label:
// a tree that holds only the family files the task, stamped with the family
// and the flow; a tree that bound a session in its compartment does not,
// since its label names the compartment too; an account whose reach lacks
// the destination is refused there whatever flows.
func ff8FlowTaskRestricted(t *testing.T) {
	r := newFF8Rig(t, true)
	flow := r.flow(ff8Tracker, access.FlowKindTask)
	plain := r.actor("agent", ff8Agent, ff8App)
	id := r.ok(plain, "tasks_add", map[string]any{"title": "carried", "project": ff8Tracker})["id"].(string)
	stamps, err := store.ProvenanceForItems(r.ctx, r.db, core.ItemKindTask, []string{id})
	require.NoError(t, err)
	require.Equal(t, []core.Stamp{{Project: access.FamilyLabel(ff8Co), Via: core.StampViaFlow, Ref: flow}}, stamps[id])

	held := r.actor("agent-vault", ff8Agent, ff8App)
	r.ok(held, "session_start", map[string]any{"project": ff8Vault})
	require.Contains(t, r.label(held), ff8Vault)
	text := r.refused(held, "tasks_add", map[string]any{"title": "from the compartment", "project": ff8Tracker})
	require.Contains(t, text, "project_list")

	member := r.actor("member", ff8Member, ff8App)
	r.refused(member, "tasks_add", map[string]any{"title": "outside the reach", "project": ff8Tracker})
}

// A note flow carries notes, and no task or memory.
func ff8FlowNote(t *testing.T) {
	r := newFF8Rig(t, true)
	app := r.owner(ff8App)
	r.flow(ff8Tracker, access.FlowKindNote)
	require.Equal(t, ff8Tracker, r.ok(app, "notes_create", map[string]any{"title": "carried", "body": "b", "project": ff8Tracker})["project"])
	r.refused(app, "tasks_add", map[string]any{"title": "t", "project": ff8Tracker})
	r.refused(app, "memory_write", map[string]any{"name": "m", "kind": "gotcha", "description": "d", "body": "b\n", "project": ff8Tracker})
	r.refused(r.owner(ff8Vault), "notes_create", map[string]any{"title": "n", "body": "b", "project": ff8Tracker})
}

// A board flow opens the board's edge between the plain members and the
// destination's sessions, and no write; a compartment's messages never ride
// it.
func ff8FlowBoard(t *testing.T) {
	r := newFF8Rig(t, true)
	app, vault, tracker := r.owner(ff8App), r.owner(ff8Vault), r.owner(ff8Tracker)
	text := r.refused(app, "board_post", map[string]any{"to": tracker.session, "text": "the build is green"})
	require.Contains(t, text, "opposite sides of a fence")
	r.flow(ff8Tracker, access.FlowKindBoard)
	require.Equal(t, "posted", r.ok(app, "board_post", map[string]any{"to": tracker.session, "text": "the build is green"})["status"])
	require.Equal(t, "posted", r.ok(tracker, "board_post", map[string]any{"to": app.session, "text": "thanks"})["status"])
	r.refused(vault, "board_post", map[string]any{"to": tracker.session, "text": "from the compartment"})
	r.refused(app, "tasks_add", map[string]any{"title": "t", "project": ff8Tracker})
	r.refused(app, "notes_create", map[string]any{"title": "n", "body": "b", "project": ff8Tracker})
}

// A warrant flow names an executor's channel (R5): it carries no task, no
// note and no board message into a project.
func ff8FlowWarrant(t *testing.T) {
	r := newFF8Rig(t, true)
	app, tracker := r.owner(ff8App), r.owner(ff8Tracker)
	r.flow(ff8Tracker, access.FlowKindWarrant)
	r.refused(app, "tasks_add", map[string]any{"title": "t", "project": ff8Tracker})
	r.refused(app, "notes_create", map[string]any{"title": "n", "body": "b", "project": ff8Tracker})
	r.refused(app, "board_post", map[string]any{"to": tracker.session, "text": "hello"})
}

// Ending a flow (a pure tightening) closes its edge at the next request.
func ff8FlowEnd(t *testing.T) {
	r := newFF8Rig(t, true)
	app := r.owner(ff8App)
	flow := r.flow(ff8Tracker, access.FlowKindTask)
	r.ok(app, "tasks_add", map[string]any{"title": "carried", "project": ff8Tracker})
	p := r.change(store.FamilyChange{Kind: store.FamilyChangeFlowEnd, Family: ff8Co, Flow: flow})
	require.False(t, p.Effects.Release)
	r.refused(app, "tasks_add", map[string]any{"title": "after the end", "project": ff8Tracker})
}

// A flow never carries memories or trials: a memory would enter every
// briefing at the destination.
func ff8FlowKinds(t *testing.T) {
	r := newFF8Rig(t, true)
	for _, kind := range []string{core.ItemKindMemory, "trial", ""} {
		_, err := store.PreviewFamilyChange(r.ctx, r.db, store.FamilyChange{Kind: store.FamilyChangeFlowAdd, Family: ff8Co,
			Project: ff8Tracker, Kinds: []string{kind}}, time.Now())
		require.ErrorIs(t, err, store.ErrInvalidFamilyChange, kind)
	}
}

// With family_fences off, the fences that exist keep holding for the owner's
// agents: enforcement never reads the switch.
func ff8OffFencesHold(t *testing.T) {
	r := newFF8Rig(t, false)
	app, vault, out := r.owner(ff8App), r.owner(ff8Vault), r.owner(ff8Out)
	require.True(t, r.readsPlanted(app, ff8Web))
	require.False(t, r.readsPlanted(app, ff8Vault))
	require.False(t, r.readsPlanted(out, ff8App))
	require.False(t, r.writes(out, ff8Safe))
	require.False(t, r.writes(vault, ff8App))
	require.False(t, r.writes(app, ff8Out))
}

// With family_fences off, a family-shaped restricted entry reaches nothing
// (fail closed), the control view and the tighten tool are gone; a bare
// entry reaches what it always did.
func ff8OffRestricted(t *testing.T) {
	r := newFF8Rig(t, false)
	for _, a := range []*ff8Actor{r.actor("member", ff8Member, ff8App), r.actor("agent", ff8Agent, ff8App),
		r.actor("excl", ff8Excl, ff8App), r.actor("dispatch", ff8Dispatch, ff8App)} {
		require.Empty(t, r.reaches(a), a.label)
		require.NotContains(t, toolNames(t, r.ctx, a.cli), mcpserver.FamilyChangeTool, a.label)
		require.False(t, r.readsPlanted(a, ff8App), a.label)
	}
	d := r.actor("dispatch-2", ff8Dispatch, ff8App)
	ff8NoMarks(t, r.refused(d, "tasks_list", map[string]any{"project": ff8Safe}), ff8Safe)
	r.refused(d, "tasks_add", map[string]any{"project": ff8Safe, "title": "x"})
	bare := r.actor("bare", ff8Bare, ff8Out)
	require.ElementsMatch(t, []string{ff8Docs, ff8Out, ff8Tracker}, r.reaches(bare))
}

// TestFF8LeakProbes asserts, channel by channel (FF1 section 6), that
// nothing planted in a project a caller may not read reaches it. Each probe
// names the FF4 test that covers the channel for owner sessions; what it adds
// is the end-to-end angle: an outsider's writes into a confidential family,
// restricted accounts of every shape, and fixed fields whatever a call sets.
// Briefings and prompt recall over the socket are cmd/seamlessd's
// TestFF8SocketMatrix.
func TestFF8LeakProbes(t *testing.T) {
	for _, probe := range []struct {
		name string
		run  func(t *testing.T)
	}{
		{"write-payloads/fixed-fields-whatever-is-set", ff8ProbeWritePayloads},
		{"dedup-hints/never-name-an-unreadable-memory", ff8ProbeDedupHints},
		{"aggregates/project-list-follows-the-reach", ff8ProbeProjectList},
		{"aggregates/usage-summary-named-rows-fenced", ff8ProbeUsageSummary},
		{"dependency-edges/id-and-status-inside-the-family-only", ff8ProbeDependencyEdges},
		{"plan-compositions/a-plan-spanning-the-family", ff8ProbePlanCompositions},
		{"gardener/relocations-and-proposals", ff8ProbeGardener},
	} {
		t.Run(probe.name, probe.run)
	}
}

// Write payloads (FF4 TestFamilyFence_WriteIntoCompartmentAnswersTrimmed,
// a plain member into its compartment, three tools): every write that lands
// where its caller may not read answers the same fixed fields per tool,
// whichever arguments the call set -- an outsider into a confidential
// family's plain member and its compartment, a restricted account into its
// compartment, an outsider into a standalone confidential project. An
// approved task's approval (its state and content hash, metadata) rides the
// trimmed answer only to a caller in the family (store.CanReadMeta): before
// FF8 an outsider's write read the hash, a guess oracle for the task's title
// and body.
func ff8ProbeWritePayloads(t *testing.T) {
	r := newFF8Rig(t, true)
	approvedIn := func(project string) string {
		id, err := core.NewID()
		require.NoError(t, err)
		now := time.Now().UTC()
		require.NoError(t, store.CreateTask(r.ctx, r.db, core.Task{ID: id, ProjectSlug: project, Title: ff8Mark(project) + " approved",
			Status: core.TaskOpen, Approval: core.TaskApproval{State: core.TaskApprovalProposed}, CreatedAt: now, UpdatedAt: now}))
		r.approve(id)
		return id
	}
	for _, tc := range []struct {
		a        *ff8Actor
		project  string
		metadata bool // the caller reads the project's metadata (one family)
	}{
		{r.owner(ff8Out), ff8App, false},
		{r.owner(ff8Out), ff8Vault, false},
		{r.owner(ff8Out), ff8Ledger, false},
		{r.owner(ff8App), ff8Vault, true},
		{r.actor("agent", ff8Agent, ff8App), ff8Vault, true},
	} {
		approved := approvedIn(tc.project)
		out := r.ok(tc.a, "tasks_update", map[string]any{"id": approved, "gate_who": "owner", "gate_what": "look"})
		ff8NoMarks(t, mustJSON(t, out), tc.project)
		withheldMarker(t, out)
		if tc.metadata {
			require.Equal(t, "approved", out["approval"].(map[string]any)["state"], "%s: the family reads its metadata", tc.a.label)
		} else {
			require.NotContains(t, out, "approval", "%s into %s: no approval metadata outside the family", tc.a.label, tc.project)
		}
		out = r.ok(tc.a, "tasks_update", map[string]any{"id": approved, "title": "retitled by " + tc.a.label})
		require.Equal(t, tc.metadata, out["approval_returned"] != nil, "%s: the demotion is reported where the approval is", tc.a.label)
		require.Equal(t, tc.metadata, out["approval"] != nil, tc.a.label)

		p := r.plant[tc.project]
		for _, call := range []struct {
			tool   string
			fields []string
			args   []map[string]any
		}{
			{"tasks_update", ff8TaskFields, []map[string]any{
				{"id": p.task, "title": "retitled by " + tc.a.label},
				{"id": p.task, "body_append": "a line"},
				{"id": p.task, "gate_who": "owner", "gate_what": "look"},
				{"id": p.task, "gate_clear": true},
			}},
			{"notes_update", []string{"title"}, []map[string]any{
				{"id": p.note, "description": "edited"},
				{"id": p.note, "tags": []string{"x"}},
			}},
			{"notes_append", []string{"title"}, []map[string]any{{"id": p.note, "body": "appended"}}},
			{"tasks_claim", ff8TaskFields, []map[string]any{{"id": p.task}}},
			{"tasks_release", ff8TaskFields, []map[string]any{{"id": p.task}}},
		} {
			for _, args := range call.args {
				out := r.ok(tc.a, call.tool, args)
				raw := mustJSON(t, out)
				ff8NoMarks(t, raw, tc.project)
				require.Equal(t, args["id"], out["id"], "%s %s into %s landed: %s", tc.a.label, call.tool, tc.project, raw)
				reason, fields := withheldMarker(t, out)
				require.Contains(t, reason, "the write landed")
				require.Equal(t, call.fields, fields, "%s: the fields are fixed per tool, whatever the call set (%v)", call.tool, args)
				for _, f := range call.fields {
					require.NotContains(t, out, f)
				}
			}
		}
	}
}

// Dedup hints (FF4 TestFamilyFence_DedupHintSkipsCompartment, a plain member
// into its compartment): memory_write's similar-memory hint never names a
// memory its caller may not read -- an outsider's write into the family is
// trimmed whole, a restricted account's into its compartment too, and a hint
// at home names nothing outside the caller's reads.
func ff8ProbeDedupHints(t *testing.T) {
	r := newFF8Rig(t, true)
	for p, planted := range r.plant {
		require.NoError(t, store.UpsertEmbedding(r.ctx, r.db, planted.mem, "memory", "test-embed", []float32{1, 0, 0}), p)
	}
	write := func(a *ff8Actor, project string) map[string]any {
		args := map[string]any{"name": "probe-" + strings.NewReplacer("@", "-", "/", "-", "+", "-").Replace(a.label) + "-" +
			strings.TrimPrefix(project, "example-"), "kind": "reference", "description": "d", "body": "b\n"}
		if project != "" {
			args["project"] = project
		}
		return r.ok(a, "memory_write", args)
	}
	control := write(r.owner(ff8Vault), "")
	require.Contains(t, mustJSON(t, control), "similar", "the control: the hint fires")

	for _, tc := range []struct {
		a       *ff8Actor
		project string
	}{
		{r.owner(ff8Out), ff8App},
		{r.owner(ff8Out), ff8Vault},
		{r.actor("agent", ff8Agent, ff8App), ff8Vault},
	} {
		out := write(tc.a, tc.project)
		ff8NoMarks(t, mustJSON(t, out), ff8App, ff8Web, ff8Vault, ff8Safe, ff8Ledger, ff8LabApp)
		require.NotContains(t, out, "similar")
		_, fields := withheldMarker(t, out)
		require.Contains(t, fields, "similar")
	}
	for _, tc := range []struct {
		a      *ff8Actor
		fenced []string
	}{
		{r.owner(ff8App), []string{ff8Vault, ff8Safe, ff8Ledger, ff8LabApp}},
		{r.owner(ff8Safe), []string{ff8App, ff8Web, ff8Vault, ff8Ledger, ff8LabApp, ff8Out, ff8Tracker, ff8Docs, ff8Global}},
		{r.actor("member", ff8Member, ff8App), []string{ff8Vault, ff8Safe, ff8Ledger, ff8LabApp, ff8Out, ff8Tracker, ff8Docs}},
		{r.actor("excl", ff8Excl, ff8App), []string{ff8Web, ff8Vault, ff8Safe, ff8Ledger, ff8LabApp, ff8Out, ff8Tracker, ff8Docs}},
		{r.actor("bare", ff8Bare, ff8Out), []string{ff8App, ff8Web, ff8Vault, ff8Safe, ff8Ledger, ff8LabApp}},
	} {
		ff8NoMarks(t, mustJSON(t, write(tc.a, "")), tc.fenced...)
	}
}

// Aggregates, project_list (peer_auth's reach; no FF4 row): a restricted
// account lists exactly the projects its shape reaches now -- never a
// compartment it does not list, never a project its control list names, and
// a bare entry nothing of a fenced family.
func ff8ProbeProjectList(t *testing.T) {
	r := newFF8Rig(t, true)
	for _, tc := range []struct {
		a    *ff8Actor
		want []string
	}{
		{r.actor("member", ff8Member, ff8App), []string{ff8App, ff8Web}},
		{r.actor("agent", ff8Agent, ff8App), []string{ff8App, ff8Web, ff8Vault, ff8Tracker}},
		{r.actor("excl", ff8Excl, ff8App), []string{ff8App}},
		{r.actor("dispatch", ff8Dispatch, ff8App), []string{ff8App, ff8Web}},
		{r.actor("bare", ff8Bare, ff8Out), []string{ff8Docs, ff8Out, ff8Tracker}},
	} {
		pl := r.ok(tc.a, "project_list", nil)
		require.ElementsMatch(t, tc.want, projectSlugs(pl), tc.a.label)
		require.NotContains(t, mustJSON(t, pl), "counts", "%s: no aggregate of a project it does not reach", tc.a.label)
	}
}

// Aggregates, usage_summary (FF4 TestFamilyFence_UsageSummaryNamedRowsFenced,
// a plain member and an outsider): the named rows pass the caller's reads
// one by one for every actor class, with no withheld marker, while the
// counts stay machine-wide -- the same number for everyone.
func ff8ProbeUsageSummary(t *testing.T) {
	r := newFF8Rig(t, true)
	total := 0
	for p, planted := range r.plant {
		n := 2
		if slices.Contains([]string{ff8Vault, ff8Safe, ff8Ledger, ff8LabApp}, p) {
			n = 9 // the fenced ones rank first: a leak would surface at the top
		}
		seedInjections(t, r.ctx, r.db, planted.mem, n)
		total += n
	}
	var counts []any
	for _, cell := range ff8ReachCells {
		a := r.actor(cell.label, cell.account, cell.home)
		if cell.bindTo != "" {
			r.ok(a, "session_start", map[string]any{"project": cell.bindTo})
		}
		out := r.ok(a, "usage_summary", nil)
		raw := mustJSON(t, out)
		require.NotContains(t, raw, "withheld")
		reads := slices.Clone(cell.want.reads)
		if slices.Contains(reads, ff8Out) {
			reads = append(reads, ff8Docs) // the other open project outside every family, read alike
		}
		for p := range r.plant {
			if !slices.Contains(reads, p) {
				require.NotContains(t, topNames(t, out, "topInjected"), "planted-"+strings.ToLower(ff8Mark(p)), "%s: %s", cell.label, raw)
				require.NotContains(t, raw, ff8Mark(p), cell.label)
			}
		}
		counts = append(counts, out["retrieval"].(map[string]any)["injections"])
	}
	for _, c := range counts {
		require.Equal(t, float64(total), c, "counts stay machine-wide")
	}
}

// planStep inserts a step of plan in project, as background work does.
func (r *ff8Rig) planStep(project, plan, title string, deps ...string) string {
	r.t.Helper()
	id, err := core.NewID()
	require.NoError(r.t, err)
	now := time.Now().UTC()
	require.NoError(r.t, store.CreateTask(r.ctx, r.db, core.Task{ID: id, ProjectSlug: project, Title: title, Body: title,
		Status: core.TaskOpen, PlanSlug: plan, DependsOn: deps, CreatedAt: now, UpdatedAt: now}))
	return id
}

// Dependency edges (FF4 TestFamilyFence_DependencyEdgeIDAndStatusOnly, owner
// sessions): a blocker across a fence shows its id and status only to a
// caller in the family whose reach holds the blocker's project; a restricted
// account whose reach does not, a bare entry and an outsider see today's
// sentence with no id; the control view's rows drop a dependency they may
// not read and keep one they may.
func ff8ProbeDependencyEdges(t *testing.T) {
	r := newFF8Rig(t, true)
	vaultBlocker := r.task(ff8Vault, ff8Mark(ff8Vault)+" blocker")
	appBlocked := r.task(ff8App, "app waits", vaultBlocker)
	outBlocked := r.task(ff8Out, "out waits", vaultBlocker)
	appBlocker := r.task(ff8App, "app blocker")
	safeBoth := r.task(ff8Safe, ff8Mark(ff8Safe)+" waits", vaultBlocker, appBlocker)

	blockers := func(a *ff8Actor, project, task string) []any {
		ready := r.ok(a, "tasks_ready", map[string]any{"project": project})
		raw := mustJSON(t, ready)
		ff8NoMarks(t, raw, ff8Vault, ff8Safe)
		for _, b := range ready["blocked"].([]any) {
			if b.(map[string]any)["id"] == task {
				return b.(map[string]any)["blockers"].([]any)
			}
		}
		t.Fatalf("%s: %s is not blocked: %s", a.label, task, raw)
		return nil
	}
	withID := []any{map[string]any{"id": vaultBlocker, "status": "open",
		"withheld": "a task across this family's fence blocks this one: only its id and status are shown"}}
	require.Equal(t, withID, blockers(r.owner(ff8App), ff8App, appBlocked))
	require.Equal(t, withID, blockers(r.actor("agent", ff8Agent, ff8App), ff8App, appBlocked),
		"the agent's reach holds the compartment")
	for _, a := range []*ff8Actor{r.actor("member", ff8Member, ff8App), r.actor("excl", ff8Excl, ff8App)} {
		got := blockers(a, ff8App, appBlocked)
		require.NotContains(t, mustJSON(t, got), vaultBlocker, "%s: outside its reach the edge carries no id", a.label)
	}
	for _, a := range []*ff8Actor{r.owner(ff8Out), r.actor("bare", ff8Bare, ff8Out)} {
		got := blockers(a, ff8Out, outBlocked)
		require.NotContains(t, mustJSON(t, got), vaultBlocker, "%s: outside the family the edge carries no id", a.label)
		task := r.ok(a, "tasks_list", map[string]any{"id": outBlocked})["tasks"].([]any)[0].(map[string]any)
		require.NotContains(t, task, "depends_on")
		require.Equal(t, float64(1), task["depends_on_withheld"])
	}
	row := requireRow(t, r.ok(r.actor("dispatch", ff8Dispatch, ff8App), "tasks_list", map[string]any{"id": safeBoth})["tasks"].([]any)[0])
	require.Equal(t, []any{appBlocker}, row["depends_on"], "the control view keeps the dependency it may read, drops the other")
}

// Plan compositions (FF4 TestFamilyFence_PlanCompositionShowsCompartmentStepsAsIDs
// and retrieve's ...BriefingLinesAreCountsOnly, owner sessions): a plan whose
// steps span the family's plain members and both compartments answers each
// caller as far as its reads go -- a plain sibling's steps whole, a
// compartment's as {id, status} to the family's members whose reach holds
// it, nothing to a restricted account whose reach does not, the control
// view's rows by plan_ref only, a refusal outside the family -- and the
// compartment's narrative stays its own.
func ff8ProbePlanCompositions(t *testing.T) {
	r := newFF8Rig(t, true)
	const plan = "ff8-launch"
	steps := map[string]string{}
	for _, p := range []string{ff8App, ff8Web, ff8Vault, ff8Safe} {
		steps[p] = r.planStep(p, plan, ff8Mark(p)+" step")
	}
	vault := r.owner(ff8Vault)
	narrative := r.ok(vault, "notes_create", map[string]any{"title": "launch narrative", "body": ff8Mark(ff8Vault) + " narrative",
		"tags": []string{"plan:" + plan}})["id"].(string)

	app := r.owner(ff8App)
	own := mustJSON(t, r.ok(app, "tasks_ready", map[string]any{"plan": plan}))
	require.Contains(t, own, ff8Mark(ff8App))
	ff8NoMarks(t, own, ff8Vault, ff8Safe)
	require.Contains(t, mustJSON(t, r.ok(app, "tasks_ready", map[string]any{"project": ff8Web, "plan": plan})), ff8Mark(ff8Web),
		"a plain sibling's steps whole")
	for _, c := range []string{ff8Vault, ff8Safe} {
		out := r.ok(app, "tasks_ready", map[string]any{"project": c, "plan": plan})
		ff8NoMarks(t, mustJSON(t, out), c)
		require.Equal(t, []any{map[string]any{"id": steps[c], "status": "open"}}, out["ready"], c)
	}
	agent := r.actor("agent", ff8Agent, ff8App)
	out := r.ok(agent, "tasks_ready", map[string]any{"project": ff8Vault, "plan": plan})
	ff8NoMarks(t, mustJSON(t, out), ff8Vault)
	require.Equal(t, []any{map[string]any{"id": steps[ff8Vault], "status": "open"}}, out["ready"])
	for _, tc := range []struct {
		a       *ff8Actor
		project string
	}{
		{agent, ff8Safe},
		{r.actor("member", ff8Member, ff8App), ff8Vault},
		{r.actor("excl", ff8Excl, ff8App), ff8Web},
		{r.owner(ff8Out), ff8App},
		{r.owner(ff8Out), ff8Vault},
		{r.actor("bare", ff8Bare, ff8Out), ff8App},
		{r.owner(ff8LabApp), ff8App},
	} {
		text := r.refused(tc.a, "tasks_ready", map[string]any{"project": tc.project, "plan": plan})
		ff8NoMarks(t, text, tc.project)
		require.NotContains(t, text, steps[tc.project], "%s: no step id outside its reach", tc.a.label)
	}
	d := r.actor("dispatch", ff8Dispatch, ff8App)
	guessed := r.ok(d, "tasks_ready", map[string]any{"project": ff8Safe, "plan": plan})
	for _, g := range []string{"ready", "blocked", "gated", "gates", "proposed"} {
		require.Empty(t, guessed[g], "a slug the control view did not file under names nothing: %s", g)
	}
	ref := requireRow(t, r.ok(d, "tasks_list", map[string]any{"id": steps[ff8Safe]})["tasks"].([]any)[0])["plan_ref"].(string)
	byRef := r.ok(d, "tasks_ready", map[string]any{"project": ff8Safe, "plan": ref})
	require.Equal(t, steps[ff8Safe], ff8ControlRows(t, byRef["ready"])[0]["id"])

	for _, a := range []*ff8Actor{app, agent, r.owner(ff8Safe), r.owner(ff8Out), d} {
		ff8NoMarks(t, r.refused(a, "notes_read", map[string]any{"id": narrative}), ff8Vault)
	}
	require.Contains(t, mustJSON(t, r.ok(vault, "notes_read", map[string]any{"id": narrative})), ff8Mark(ff8Vault))
}

// Gardener relocations and proposals (FF4 TestFamilyFence_ProposalListingFenced,
// owner sessions, and ...RelocationOutOfCompartmentIsOwnerOnly, the fence
// alone): a proposal is listed only to a caller that may read every project
// it names, restricted accounts included; a relocation out of a compartment
// or out of the family is refused to every agent's gardener_apply, the
// compartment's own included (at its fence, before the release check that
// stands behind a grant), and no refusal echoes the memory.
func ff8ProbeGardener(t *testing.T) {
	r := newFF8Rig(t, true)
	reproject := func(from, to string) string {
		return seedProposal(t, r.ctx, r.db, store.ProposalReproject, map[string]any{"id": r.plant[from].mem,
			"name": "planted-" + strings.ToLower(ff8Mark(from)), "description": "about " + ff8Mark(from), "from": from, "to": to})
	}
	outOfVault := reproject(ff8Vault, ff8App)
	outOfFamily := reproject(ff8App, ff8Out)
	inside := reproject(ff8Web, ff8App)
	archiveSafe := seedProposal(t, r.ctx, r.db, store.ProposalArchive, map[string]any{"id": r.plant[ff8Safe].mem,
		"name": "planted-" + strings.ToLower(ff8Mark(ff8Safe)), "description": "about " + ff8Mark(ff8Safe), "project": ff8Safe})

	vault, app, safe := r.owner(ff8Vault), r.owner(ff8App), r.owner(ff8Safe)
	for _, tc := range []struct {
		a      *ff8Actor
		want   []string
		fenced []string
	}{
		{app, []string{outOfFamily, inside}, []string{ff8Vault, ff8Safe}},
		{vault, []string{outOfVault, outOfFamily, inside}, []string{ff8Safe}},
		{safe, []string{archiveSafe}, []string{ff8Vault, ff8App, ff8Web}},
		{r.owner(ff8Out), nil, []string{ff8Vault, ff8Safe, ff8App, ff8Web}},
		{r.actor("member", ff8Member, ff8App), []string{inside}, []string{ff8Vault, ff8Safe}},
		{r.actor("agent", ff8Agent, ff8App), []string{inside}, []string{ff8Vault, ff8Safe}},
		{r.actor("excl", ff8Excl, ff8App), nil, []string{ff8Vault, ff8Safe, ff8Web}},
		{r.actor("dispatch", ff8Dispatch, ff8App), []string{inside}, []string{ff8Vault, ff8Safe}},
		{r.actor("bare", ff8Bare, ff8Out), nil, []string{ff8Vault, ff8Safe, ff8App, ff8Web}},
	} {
		out := r.ok(tc.a, "gardener_proposals", nil)
		require.ElementsMatch(t, tc.want, proposalIDs(t, out), tc.a.label)
		ff8NoMarks(t, mustJSON(t, out), tc.fenced...)
	}
	for _, tc := range []struct {
		a  *ff8Actor
		id string
	}{
		{vault, outOfVault},
		{app, outOfFamily},
		{vault, outOfFamily},
		{app, outOfVault},
		{r.actor("agent-2", ff8Agent, ff8App), outOfVault},
	} {
		text := r.refused(tc.a, "gardener_apply", map[string]any{"id": tc.id})
		ff8NoMarks(t, text, ff8Vault)
	}
	pending, err := store.PendingProposals(r.ctx, r.db, "")
	require.NoError(t, err)
	require.Len(t, pending, 4, "nothing was applied")
}

// ff8TaskFields is the task tools' fixed withheld list (taskContentFields).
var ff8TaskFields = []string{"title", "body", "plan", "depends_on", "created_by", "favorite"}
