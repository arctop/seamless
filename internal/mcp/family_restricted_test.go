package mcp_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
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

// Family-shaped restricted accounts at the MCP edge (plan
// family-fences-board-warrants, FF3): the clearance is loaded for their calls
// with isolation.requests off, a call bound where the tree's label does not
// reach is refused, and a tighten: true account previews and confirms pure
// tightenings of its family through family_change -- a tool no other caller
// sees, and nobody while family_fences is off. Generic names only.

const (
	frmFamily  = "example-co"
	frmApp     = "example-co-app"   // plain member
	frmWeb     = "example-co-web"   // plain member
	frmVault   = "example-co-vault" // confidential compartment
	frmTracker = "example-tracker"  // open, outside the family
	frmLedger  = "example-ledger"   // standalone confidential
	frmBoot    = "frmboot"
)

var frmUIDs = map[string]uint32{"owner": 501, "_example_agent": 540, "_example_dispatch": 541, "_example_member": 542}

type frmRig struct {
	t      *testing.T
	ctx    context.Context
	db     *sql.DB
	srv    *mcpserver.Server
	policy *access.Policy
	on     bool
	// stateless serves the stateless MCP revision too, and dials asking for
	// it: a connection that keeps no MCP session.
	stateless bool
}

func newFRMRig(t *testing.T, on bool) *frmRig {
	t.Helper()
	return newFRMRigWith(t, on, false)
}

func newFRMRigWith(t *testing.T, on, stateless bool) *frmRig {
	t.Helper()
	return newFRMRigEntries(t, on, stateless, []config.RestrictedAccount{
		{Account: "_example_agent", Family: frmFamily, Compartments: []string{frmVault}, Open: []string{frmTracker}},
		{Account: "_example_dispatch", Family: frmFamily, Control: []string{frmLedger}, Tighten: true},
		{Account: "_example_member", Family: frmFamily},
	})
}

// newFRMRigEntries is newFRMRigWith with the restricted entries given: each
// account's name is one frmUIDs holds. Each of with changes the server's
// config.
func newFRMRigEntries(t *testing.T, on, stateless bool, entries []config.RestrictedAccount, with ...func(*mcpserver.Config)) *frmRig {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	for slug, iso := range map[string]core.Isolation{frmApp: core.IsolationOpen, frmWeb: core.IsolationOpen,
		frmVault: core.IsolationConfidential, frmTracker: core.IsolationOpen, frmLedger: core.IsolationConfidential} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		if iso != core.IsolationOpen {
			require.NoError(t, store.SetProjectIsolation(ctx, db, slug, iso))
		}
	}
	fence := store.FamilyChange{Kind: store.FamilyChangeFence, Family: frmFamily, Level: core.IsolationConfidential,
		Members: []string{frmApp, frmWeb, frmVault}}
	p, err := store.PreviewFamilyChange(ctx, db, fence, time.Now())
	require.NoError(t, err)
	_, err = store.ApplyFamilyChange(ctx, db, fence, store.FamilyDecision{Hash: p.Hash, Proof: store.FamilyProofConfirm,
		DecidedBy: store.FamilyDecidedByOwner}, time.Now())
	require.NoError(t, err)

	policy, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: entries}, func(name string) (access.Account, error) {
		if uid, ok := frmUIDs[name]; ok {
			return access.Account{UID: uid, Name: name}, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	})
	require.NoError(t, err)
	ret := retrieve.New(db, nil, config.Budgets{MaxBriefingTokens: 1500, RecallBudgetTokens: 1000}, nil)
	cfg := mcpserver.Config{DB: db, Files: mgr, Retrieve: ret, Events: events.NewRecorder(db), APIKey: testKey,
		LocalHost: "laptop", Features: config.Features{FamilyFences: on}, OfferFamilyChange: policy.HasTighten(),
		ServeStatelessMCP: stateless}
	for _, change := range with {
		change(&cfg)
	}
	return &frmRig{t: t, ctx: ctx, db: db, srv: mcpserver.New(cfg), policy: policy, on: on, stateless: stateless}
}

// dial serves account's requests the way peerHandler builds them -- the
// kernel's uid and chain (the peer first), then the reach from the store's
// states now -- and dials as its agent: with proc's identity when set.
func (r *frmRig) dial(account string, chain []access.ProcessToken, proc string) *mcpclient.Client {
	r.t.Helper()
	return r.dialTree(account, func() []access.ProcessToken { return chain }, proc)
}

// dialTree is dial for a caller whose process tree changes under its
// connection: chain is read at each request, as the kernel's is.
func (r *frmRig) dialTree(account string, chain func() []access.ProcessToken, proc string) *mcpclient.Client {
	r.t.Helper()
	h := r.srv.Handler()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var v access.View
		if account == "owner" {
			v = r.policy.OwnerView()
		} else {
			var ok bool
			v, ok = r.policy.PeerChainView(frmUIDs[account], chain())
			require.True(r.t, ok)
			states, err := store.ReachProjects(req.Context(), r.db)
			require.NoError(r.t, err)
			v = v.WithReachStates(states.States(r.on))
		}
		h.ServeHTTP(w, req.WithContext(access.WithView(req.Context(), v)))
	}))
	r.t.Cleanup(ts.Close)
	if r.stateless {
		return dialAgentAt(r.t, r.ctx, ts.URL, proc, mcp.LATEST_PROTOCOL_VERSION)
	}
	return dialAgent(r.t, r.ctx, ts.URL, proc)
}

// sessionStatus is the status of account's sessions in project, by name.
func (r *frmRig) sessionStatus(account, project string) map[string]core.SessionStatus {
	r.t.Helper()
	all, err := store.ListSessionsWhere(r.ctx, r.db, store.SessionFilter{ByProject: true, Project: project, Limit: 500})
	require.NoError(r.t, err)
	out := map[string]core.SessionStatus{}
	for _, s := range all {
		if s.Account == account {
			out[s.Name] = s.Status
		}
	}
	return out
}

// ambient is account's agent's ambient row in project, stamped with agent's
// process identity, as the SessionStart hook leaves it.
func (r *frmRig) ambient(account, ext, project string, agent access.ProcessToken) core.Session {
	r.t.Helper()
	id, err := core.NewID()
	require.NoError(r.t, err)
	now := time.Now().UTC()
	s := core.Session{ID: id, Name: "cc/" + ext, ProjectSlug: project, Status: core.SessionActive, Ambient: true,
		Host: "laptop", ExternalSessionID: ext, ExternalClient: "claude-code", Account: account,
		CWD: "/work/" + project, CreatedAt: now, UpdatedAt: now}
	require.NoError(r.t, store.CreateSession(r.ctx, r.db, s))
	require.NoError(r.t, store.SetSessionAgentProcess(r.ctx, r.db, id, agent.AgentID()))
	s, _, err = store.SessionByID(r.ctx, r.db, id)
	require.NoError(r.t, err)
	return s
}

func (r *frmRig) refused(cli *mcpclient.Client, tool string, args map[string]any) string {
	r.t.Helper()
	isErr, text := callErr(r.t, r.ctx, cli, tool, args)
	require.True(r.t, isErr, "%s should be refused: %s", tool, text)
	return text
}

func toolNames(t *testing.T, ctx context.Context, cli *mcpclient.Client) []string {
	t.Helper()
	res, err := cli.ListTools(ctx, mcp.ListToolsRequest{})
	require.NoError(t, err)
	var out []string
	for _, tool := range res.Tools {
		out = append(out, tool.Name)
	}
	return out
}

// The clearance holds a family-shaped account's agent tree with
// isolation.requests off: read a plain member and write another, allowed;
// bind a session in its compartment, and a plain member is refused while the
// compartment is not; an agent tree that never read the compartment writes
// the plain members still.
func TestFamilyRestricted_ClearanceAtTheEdge(t *testing.T) {
	r := newFRMRig(t, true)
	bridge := access.ProcessToken{PID: 10, Version: 100, Boot: frmBoot}
	agent := access.ProcessToken{PID: 20, Version: 200, Boot: frmBoot}
	r.ambient("_example_agent", "conv-a", frmApp, agent)
	cli := r.dial("_example_agent", []access.ProcessToken{bridge, agent}, agent.AgentID())

	callJSON(t, r.ctx, cli, "memory_write", map[string]any{"name": "app-rule", "kind": "gotcha", "description": "app",
		"body": "App gotcha.\n"})
	callJSON(t, r.ctx, cli, "notes_create", map[string]any{"title": "web note", "body": "From app.", "project": frmWeb})
	text := r.refused(cli, "notes_create", map[string]any{"title": "out", "body": "Family content.", "project": frmTracker})
	require.Contains(t, text, "project_list")

	start := callJSON(t, r.ctx, cli, "session_start", map[string]any{"project": frmVault})
	require.Equal(t, frmVault, start["project"])
	callJSON(t, r.ctx, cli, "memory_write", map[string]any{"name": "vault-rule", "kind": "gotcha", "description": "vault",
		"body": "Vault gotcha.\n"})
	text = r.refused(cli, "notes_create", map[string]any{"title": "leak", "body": "Vault content.", "project": frmApp})
	require.Contains(t, text, "only into "+frmVault, "names where it may still write")
	require.Contains(t, text, "project_list")
	require.NotRegexp(t, `\bopen\b`, text)
	require.NotContains(t, text, "request")

	// Another tree of the same account, in the other plain member, never read
	// the compartment.
	sibling := access.ProcessToken{PID: 30, Version: 300, Boot: frmBoot}
	r.ambient("_example_agent", "conv-s", frmWeb, sibling)
	other := r.dial("_example_agent", []access.ProcessToken{{PID: 31, Version: 310, Boot: frmBoot}, sibling}, sibling.AgentID())
	callJSON(t, r.ctx, other, "notes_create", map[string]any{"title": "app note", "body": "From web.", "project": frmApp})

	// It may not borrow the first tree's compartment session: what it read
	// there would not count against its writes.
	vaultSession := start["session_id"].(string)
	text = r.refused(other, "memory_read", map[string]any{"name": "vault-rule", "session": vaultSession})
	require.Contains(t, text, "process tree did not start there")

	// Nor resume its own session pinned into the compartment.
	text = r.refused(other, "session_start", map[string]any{"name": "cc/conv-s", "project": frmVault})
	require.Contains(t, text, "process tree did not start there")
	callJSON(t, r.ctx, other, "notes_create", map[string]any{"title": "still web", "body": "Web.", "project": frmApp})
}

// A family-shaped account's job that no agent client runs -- a scheduled job
// that runs one `seam call` per tool call, so no SessionStart hook ever left
// a conversation for its tree -- starts its session in its compartment with
// session_start, as the refusal tells it to, and names that session from the
// sibling seam processes its later calls run in. The session counts in the
// label of every tree the job's process heads: the job writes the compartment
// and ends the session, is refused a plain member, and another job's tree may
// not borrow the session. A process the connection names outside its own
// chain starts nothing there.
func TestFamilyRestricted_OneShotClientSession(t *testing.T) {
	r := newFRMRig(t, true)
	job := access.ProcessToken{PID: 50, Version: 500, Boot: frmBoot}
	first := access.ProcessToken{PID: 51, Version: 510, Boot: frmBoot}
	cli := r.dial("_example_agent", []access.ProcessToken{first, job}, job.AgentID())
	start := callJSON(t, r.ctx, cli, "session_start", map[string]any{"project": frmVault})
	require.Equal(t, frmVault, start["project"])
	name, _ := start["name"].(string)
	require.NotEmpty(t, name)

	second := access.ProcessToken{PID: 52, Version: 520, Boot: frmBoot}
	sibling := r.dial("_example_agent", []access.ProcessToken{second, job}, job.AgentID())
	callJSON(t, r.ctx, sibling, "notes_create", map[string]any{"session": name, "title": "vault digest",
		"body": "Vault content.", "project": frmVault})
	text := r.refused(sibling, "notes_create", map[string]any{"session": name, "title": "leak", "body": "Vault content.",
		"project": frmApp})
	require.Contains(t, text, "only into "+frmVault, "the compartment is in the job's label")
	callJSON(t, r.ctx, sibling, "session_end", map[string]any{"session": name, "findings": "Digest written."})

	// Another job's tree never started it: it may neither borrow the session
	// nor resume it, and the refused resume leaves the ended session ended.
	otherJob := access.ProcessToken{PID: 60, Version: 600, Boot: frmBoot}
	otherCall := access.ProcessToken{PID: 61, Version: 610, Boot: frmBoot}
	other := r.dial("_example_agent", []access.ProcessToken{otherCall, otherJob}, otherJob.AgentID())
	text = r.refused(other, "memory_read", map[string]any{"name": "vault-rule", "session": name})
	require.Contains(t, text, "process tree did not start there")
	text = r.refused(other, "session_start", map[string]any{"name": name})
	require.Contains(t, text, "process tree did not start there")
	require.Contains(t, text, "session_start (no name)", "a resumed session's remedy is a session of its own")
	require.Equal(t, map[string]core.SessionStatus{name: core.SessionCompleted}, r.sessionStatus("_example_agent", frmVault))
	callJSON(t, r.ctx, other, "notes_create", map[string]any{"title": "app note", "body": "From app.", "project": frmApp})

	// A connection naming the job's process from outside the job's tree: the
	// session it starts is recorded against the process the kernel's chain
	// gives, so its own label holds the compartment and the job's is as it was.
	outsider := access.ProcessToken{PID: 70, Version: 700, Boot: frmBoot}
	forged := r.dial("_example_agent", []access.ProcessToken{outsider}, job.AgentID())
	started := callJSON(t, r.ctx, forged, "session_start", map[string]any{"project": frmVault})
	tree, err := store.SessionTreeProcess(r.ctx, r.db, started["session_id"].(string))
	require.NoError(t, err)
	require.Equal(t, outsider.Key(), tree)
	text = r.refused(forged, "notes_create", map[string]any{"title": "app note 2", "body": "From vault.", "project": frmApp})
	require.Contains(t, text, "only into "+frmVault)
	require.Equal(t, core.SessionCompleted, r.sessionStatus("_example_agent", frmVault)[name], "the job's session is untouched")
}

// On a connection that keeps no MCP session (the stateless revision, which a
// server may serve: Config.ServeStatelessMCP), session_start records no
// connection binding, so its judgment after the bind reads the session it
// bound instead: one started by a client that names no process counts against
// the processes the kernel's chain gives, and the hookless job's own session
// starts and is threaded by name.
func TestFamilyRestricted_StatelessSessionStartIsJudged(t *testing.T) {
	r := newFRMRigWith(t, true, true)
	call := access.ProcessToken{PID: 80, Version: 800, Boot: frmBoot}
	bare := r.dial("_example_agent", []access.ProcessToken{call}, "")
	require.Equal(t, frmVault, callJSON(t, r.ctx, bare, "session_start", map[string]any{"project": frmVault})["project"])
	text := r.refused(bare, "notes_create", map[string]any{"title": "leak", "body": "Vault content.", "project": frmApp})
	require.Contains(t, text, "only into "+frmVault)

	job := access.ProcessToken{PID: 90, Version: 900, Boot: frmBoot}
	first := access.ProcessToken{PID: 91, Version: 910, Boot: frmBoot}
	cli := r.dial("_example_agent", []access.ProcessToken{first, job}, job.AgentID())
	start := callJSON(t, r.ctx, cli, "session_start", map[string]any{"project": frmVault})
	name, _ := start["name"].(string)
	require.Contains(t, start["stateless"], "session="+name)
	callJSON(t, r.ctx, cli, "notes_create", map[string]any{"session": name, "title": "vault digest",
		"body": "Vault content.", "project": frmVault})
	text = r.refused(cli, "notes_create", map[string]any{"session": name, "title": "leak", "body": "Vault content.",
		"project": frmApp})
	require.Contains(t, text, "only into "+frmVault)
}

// family_change: a tighten: true account previews and confirms a pure
// tightening of its family; a release is refused, and so is another family.
// An account without tighten, the owner, and everyone while family_fences is
// off never see the tool.
func TestFamilyRestricted_TightenTool(t *testing.T) {
	r := newFRMRig(t, true)
	proc := access.ProcessToken{PID: 40, Version: 400, Boot: frmBoot}
	dispatch := r.dial("_example_dispatch", []access.ProcessToken{proc}, "")
	require.Contains(t, toolNames(t, r.ctx, dispatch), mcpserver.FamilyChangeTool)
	for _, who := range []string{"_example_member", "owner"} {
		cli := r.dial(who, []access.ProcessToken{proc}, "")
		require.NotContains(t, toolNames(t, r.ctx, cli), mcpserver.FamilyChangeTool, who)
		_, err := cli.CallTool(r.ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: mcpserver.FamilyChangeTool,
			Arguments: map[string]any{"action": "preview", "kind": "level", "level": "sealed"}}})
		require.Error(t, err, "%s: an unknown tool", who)
	}

	preview := callJSON(t, r.ctx, dispatch, mcpserver.FamilyChangeTool, map[string]any{"action": "preview", "kind": "level",
		"level": "sealed"})
	require.Equal(t, false, preview["release"])
	require.Equal(t, frmFamily, preview["family"])
	hash, _ := preview["hash"].(string)
	require.NotEmpty(t, hash)
	require.NotContains(t, mustJSON(t, preview), frmVault, "a preview names no member")
	text := r.refused(dispatch, mcpserver.FamilyChangeTool, map[string]any{"action": "confirm", "kind": "level", "level": "sealed"})
	require.Contains(t, text, "hash is required")
	text = r.refused(dispatch, mcpserver.FamilyChangeTool, map[string]any{"action": "confirm", "kind": "level", "level": "sealed",
		"hash": "sha256:" + fmt.Sprintf("%064d", 0)})
	require.Contains(t, text, "preview it again")
	applied := callJSON(t, r.ctx, dispatch, mcpserver.FamilyChangeTool, map[string]any{"action": "confirm", "kind": "level",
		"level": "sealed", "hash": hash})
	require.Equal(t, true, applied["applied"])
	fam, found, err := store.FencedFamilyByName(r.ctx, r.db, frmFamily)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, core.IsolationSealed, fam.Isolation)
	changes, err := store.FamilyChanges(r.ctx, r.db, frmFamily)
	require.NoError(t, err)
	require.Equal(t, "account:_example_dispatch", changes[0].DecidedBy)
	require.Equal(t, store.FamilyProofConfirm, changes[0].Proof)

	// Plain to compartment is a tightening too.
	preview = callJSON(t, r.ctx, dispatch, mcpserver.FamilyChangeTool, map[string]any{"action": "preview", "kind": "role",
		"project": frmWeb, "own": "confidential"})
	callJSON(t, r.ctx, dispatch, mcpserver.FamilyChangeTool, map[string]any{"action": "confirm", "kind": "role",
		"project": frmWeb, "own": "confidential", "hash": preview["hash"]})

	// A release -- a looser level, a compartment made plain -- is the owner's.
	for _, args := range []map[string]any{
		{"action": "preview", "kind": "level", "level": "confidential"},
		{"action": "preview", "kind": "role", "project": frmWeb, "own": "open"},
	} {
		text = r.refused(dispatch, mcpserver.FamilyChangeTool, args)
		require.Contains(t, text, "release")
		require.Contains(t, text, "owner")
	}
	fam, _, err = store.FencedFamilyByName(r.ctx, r.db, frmFamily)
	require.NoError(t, err)
	require.Equal(t, core.IsolationSealed, fam.Isolation, "nothing released")

	text = r.refused(dispatch, mcpserver.FamilyChangeTool, map[string]any{"action": "preview", "kind": "level",
		"level": "sealed", "family": "example-lab"})
	require.Contains(t, text, "tightens only family "+frmFamily)
}

// With family_fences off, no new tool: the catalog, ToolCount and every
// caller's tools/list are as before -- even the tightening account's, whose
// entry then reaches nothing.
func TestFamilyRestricted_FeatureOffNoNewTool(t *testing.T) {
	require.False(t, slices.ContainsFunc(mcpserver.Catalog(), func(tool mcp.Tool) bool {
		return tool.Name == mcpserver.FamilyChangeTool
	}), "family_change is never part of the documented catalog")
	require.Equal(t, mcpserver.ToolCount, mcpserver.New(mcpserver.Config{}).NumTools())
	require.Equal(t, mcpserver.ToolCount+1, mcpserver.New(mcpserver.Config{OfferFamilyChange: true}).NumTools(),
		"registered only while an account may tighten")

	r := newFRMRig(t, false)
	proc := access.ProcessToken{PID: 50, Version: 500, Boot: frmBoot}
	owner := r.dial("owner", nil, "")
	want := toolNames(t, r.ctx, owner)
	for _, who := range []string{"_example_dispatch", "_example_agent"} {
		cli := r.dial(who, []access.ProcessToken{proc}, "")
		require.NotContains(t, toolNames(t, r.ctx, cli), mcpserver.FamilyChangeTool, who)
		_, err := cli.CallTool(r.ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: mcpserver.FamilyChangeTool,
			Arguments: map[string]any{"action": "preview", "kind": "level", "level": "sealed"}}})
		require.Error(t, err, who)
		pl := callJSON(t, r.ctx, cli, "project_list", nil)
		require.Empty(t, projectSlugs(pl), "%s reaches nothing while family_fences is off", who)
	}
	require.NotContains(t, want, mcpserver.FamilyChangeTool)
}
