package mcp_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// Tab grants at the MCP edge (plan dispatcher-hub, DA-T3): a family-shaped
// account's agent tab asks for a grantable compartment, the owner approves
// it, and the tab -- and only that tab -- works there until the grant ends,
// writing nowhere else; after the end it writes nowhere at all. Generic names
// only.

const (
	tgFamily  = "example-co"
	tgApp     = "example-co-app"   // plain member: where the tabs work
	tgWeb     = "example-co-web"   // plain member
	tgVault   = "example-co-vault" // confidential compartment, grantable
	tgAudit   = "example-co-audit" // sealed compartment, grantable
	tgLegal   = "example-co-legal" // confidential compartment, locked, grantable
	tgTracker = "example-tracker"  // open, outside the family, on the open list
	tgAcct    = "_example_dispatch"
	tgUID     = 541
	tgBoot    = "tgboot"
)

type tgRig struct {
	t      *testing.T
	ctx    context.Context
	db     *sql.DB
	srv    *mcpserver.Server
	policy *access.Policy
	grants *approval.Grants
	clock  time.Time
}

func newTGRig(t *testing.T, grantable bool) *tgRig {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	for slug, iso := range map[string]core.Isolation{tgApp: core.IsolationOpen, tgWeb: core.IsolationOpen,
		tgVault: core.IsolationConfidential, tgAudit: core.IsolationSealed, tgLegal: core.IsolationConfidential,
		tgTracker: core.IsolationOpen} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		if iso != core.IsolationOpen {
			require.NoError(t, store.SetProjectIsolation(ctx, db, slug, iso))
		}
	}
	r := &tgRig{t: t, ctx: ctx, db: db, clock: time.Now().UTC().Truncate(time.Second)}
	fence := store.FamilyChange{Kind: store.FamilyChangeFence, Family: tgFamily, Level: core.IsolationConfidential,
		Members: []string{tgApp, tgWeb, tgVault, tgAudit, tgLegal}}
	p, err := store.PreviewFamilyChange(ctx, db, fence, r.clock)
	require.NoError(t, err)
	_, err = store.ApplyFamilyChange(ctx, db, fence, store.FamilyDecision{Hash: p.Hash, Proof: store.FamilyProofConfirm,
		DecidedBy: store.FamilyDecidedByOwner}, r.clock)
	require.NoError(t, err)

	entry := config.RestrictedAccount{Account: tgAcct, Family: tgFamily, Open: []string{tgTracker}, Control: []string{tgVault}}
	if grantable {
		entry.Grantable = []string{tgVault, tgAudit, tgLegal}
	}
	r.policy, err = access.New(config.PeerAuth{Enabled: true, Owner: "owner", ForceLocked: []string{tgLegal},
		Restricted: []config.RestrictedAccount{entry}}, func(name string) (access.Account, error) {
		switch name {
		case "owner":
			return access.Account{UID: 501, Name: "owner"}, nil
		case tgAcct:
			return access.Account{UID: tgUID, Name: tgAcct}, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	})
	require.NoError(t, err)
	rec := events.NewRecorder(db)
	now := func() time.Time { return r.clock }
	svc := approval.New(approval.Config{DB: db, Events: rec, ForceLocked: []string{tgLegal}, Now: now})
	r.grants = approval.NewGrants(approval.GrantsConfig{Approvals: svc})
	ret := retrieve.New(db, nil, config.Budgets{MaxBriefingTokens: 1500, RecallBudgetTokens: 1000}, nil)
	r.srv = mcpserver.New(mcpserver.Config{DB: db, Files: mgr, Retrieve: ret, Events: rec, APIKey: testKey,
		LocalHost: "laptop", Features: config.Features{FamilyFences: true}, Grants: r.grants, Approvals: svc,
		OfferAccessRequest: true, Now: now})
	return r
}

// dial serves the account's requests the way peerHandler builds them -- the
// kernel's chain, the tab grants that chain holds (tabGrantedView), the reach
// from the store's states now -- and dials as its agent.
func (r *tgRig) dial(chain []access.ProcessToken, proc string) *mcpclient.Client {
	r.t.Helper()
	h := r.srv.Handler()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		v, ok := r.policy.PeerChainView(tgUID, chain)
		require.True(r.t, ok)
		rows, err := store.TabGrantsFor(req.Context(), r.db, v.Principal().ChainKeys())
		require.NoError(r.t, err)
		states, err := store.ReachProjects(req.Context(), r.db)
		require.NoError(r.t, err)
		v = v.WithTabGrants(r.clock, store.AccessGrants(rows)).WithReachStates(states.States(true))
		h.ServeHTTP(w, req.WithContext(access.WithView(req.Context(), v)))
	}))
	r.t.Cleanup(ts.Close)
	return dialAgent(r.t, r.ctx, ts.URL, proc)
}

// tab records the tab's own (ambient) row in tgApp, stamped with agent, as
// its SessionStart hook leaves it.
func (r *tgRig) tab(ext string, agent access.ProcessToken) core.Session {
	r.t.Helper()
	id, err := core.NewID()
	require.NoError(r.t, err)
	s := core.Session{ID: id, Name: tgAcct + ":cc/" + ext, ProjectSlug: tgApp, Status: core.SessionActive, Ambient: true,
		Host: "laptop", ExternalSessionID: tgAcct + ":" + ext, ExternalClient: "claude-code", Account: tgAcct,
		CWD: "/work/app", CreatedAt: r.clock, UpdatedAt: r.clock}
	require.NoError(r.t, store.CreateSession(r.ctx, r.db, s))
	require.NoError(r.t, store.SetSessionAgentProcess(r.ctx, r.db, id, agent.AgentID()))
	return s
}

func (r *tgRig) refused(cli *mcpclient.Client, tool string, args map[string]any) string {
	r.t.Helper()
	isErr, text := callErr(r.t, r.ctx, cli, tool, args)
	require.True(r.t, isErr, "%s should be refused: %s", tool, text)
	return text
}

func (r *tgRig) requests() []store.AccessApproval {
	r.t.Helper()
	rows, err := store.AccessApprovalsSince(r.ctx, r.db, r.clock.Add(-time.Hour))
	require.NoError(r.t, err)
	return rows
}

// approve decides request id as seam approve does (the daemon's account).
func (r *tgRig) approve(id, duration string) store.AccessGrant {
	r.t.Helper()
	facts, err := r.grants.Facts(r.ctx, id)
	require.NoError(r.t, err)
	g, err := r.grants.Approve(r.ctx, approval.Decision{ID: id, Duration: duration, Digest: facts.Digest,
		Proof: approval.Proof{Kind: approval.ProofDaemon}})
	require.NoError(r.t, err)
	return g
}

func TestTabGrants_OneTabAsksIsGrantedAndIsSpentAfter(t *testing.T) {
	r := newTGRig(t, true)
	bridge := access.ProcessToken{PID: 10, Version: 100, Boot: tgBoot}
	agent := access.ProcessToken{PID: 20, Version: 200, Boot: tgBoot}
	r.tab("tab-a", agent)
	cli := r.dial([]access.ProcessToken{bridge, agent}, agent.AgentID())

	res, err := cli.ListTools(r.ctx, mcp.ListToolsRequest{})
	require.NoError(t, err)
	var desc string
	for _, tool := range res.Tools {
		if tool.Name == mcpserver.AccessRequestTool {
			desc = tool.Description
		}
	}
	require.Contains(t, desc, "grantable list", "a tab that may ask reads access_request in its own words")

	// Refused without filing: an open project on its open list, a plain
	// member, a slug nobody registered, a sealed compartment.
	for _, slug := range []string{tgTracker, tgWeb, "example-nowhere"} {
		text := r.refused(cli, mcpserver.AccessRequestTool, map[string]any{"project": slug})
		require.Contains(t, text, "files no access request for project "+slug)
	}
	text := r.refused(cli, mcpserver.AccessRequestTool, map[string]any{"project": tgAudit})
	require.Contains(t, text, "sealed project is reached only by its own sessions")
	require.Empty(t, r.requests(), "nothing was filed")

	// Before the grant: the compartment is refused, and session_start there
	// files the request.
	text = r.refused(cli, "memory_read", map[string]any{"name": "vault-rule", "project": tgVault})
	require.Contains(t, text, "access_request with project="+tgVault)
	text = r.refused(cli, "session_start", map[string]any{"project": tgVault})
	require.Contains(t, text, "without the owner's grant")
	require.Contains(t, text, "seam approve R-")
	require.Contains(t, text, "Touch ID dialog is not offered")
	reqs := r.requests()
	require.Len(t, reqs, 1)
	require.Equal(t, tgAcct, reqs[0].Account)
	require.Equal(t, agent.Key(), reqs[0].ProcessKey)
	require.Contains(t, text, approval.ShortID(reqs[0].ID))

	// access_request finds it waiting, and its reason fills it in.
	got := callJSON(t, r.ctx, cli, mcpserver.AccessRequestTool, map[string]any{"project": tgVault,
		"reason": "reconcile the vault's open tasks"})
	require.Equal(t, reqs[0].ID, got["id"])
	require.Equal(t, false, got["filed"])
	require.Equal(t, approval.ReasonAdded, got["reason"])
	require.Equal(t, store.ApprovalPending, got["status"])
	require.Equal(t, store.GrantAccessWrite, got["access"])
	require.Contains(t, got["next"], "not offered")

	grant := r.approve(reqs[0].ID, approval.For1h)
	require.Equal(t, r.clock.Add(time.Hour), grant.ExpiresAt)
	got = callJSON(t, r.ctx, cli, mcpserver.AccessRequestTool, map[string]any{"project": tgVault})
	require.Equal(t, store.ApprovalApproved, got["status"], "the live grant answers, nothing is filed")
	require.Len(t, r.requests(), 1)

	// While it lives: a session in the compartment, its reads and writes.
	start := callJSON(t, r.ctx, cli, "session_start", map[string]any{"project": tgVault})
	require.Equal(t, tgVault, start["project"])
	callJSON(t, r.ctx, cli, "memory_write", map[string]any{"name": "vault-rule", "kind": "gotcha", "description": "vault",
		"body": "Vault gotcha.\n"})
	read := callJSON(t, r.ctx, cli, "memory_read", map[string]any{"name": "vault-rule"})
	require.Contains(t, read["body"], "Vault gotcha.")
	// And nowhere else: a plain member, an open project it reaches, the
	// global scope.
	text = r.refused(cli, "notes_create", map[string]any{"title": "leak", "body": "Vault content.", "project": tgApp})
	require.Contains(t, text, "only into "+tgVault)
	text = r.refused(cli, "notes_create", map[string]any{"title": "leak", "body": "Vault content.", "project": tgTracker})
	require.Contains(t, text, "only into "+tgVault)
	r.refused(cli, "memory_write", map[string]any{"name": "leak", "kind": "gotcha", "description": "x",
		"body": "Vault content.\n", "project": "global"})

	// Another tab of the same account holds none of it.
	other := access.ProcessToken{PID: 30, Version: 300, Boot: tgBoot}
	r.tab("tab-b", other)
	cli2 := r.dial([]access.ProcessToken{{PID: 31, Version: 310, Boot: tgBoot}, other}, other.AgentID())
	r.refused(cli2, "memory_read", map[string]any{"name": "vault-rule", "project": tgVault})
	callJSON(t, r.ctx, cli2, "notes_create", map[string]any{"title": "web note", "body": "From app.", "project": tgWeb})

	// After the end: the compartment is out of reach, and the tab -- which
	// holds its content -- writes nowhere.
	r.clock = r.clock.Add(61 * time.Minute)
	r.refused(cli, "memory_read", map[string]any{"name": "vault-rule", "project": tgVault})
	r.refused(cli, "notes_create", map[string]any{"title": "late", "body": "Vault content.", "project": tgVault})
	for _, dest := range []string{tgApp, tgWeb, tgTracker} {
		r.refused(cli, "notes_create", map[string]any{"title": "late", "body": "Vault content.", "project": dest})
	}
	// The other tab is unaffected.
	callJSON(t, r.ctx, cli2, "notes_create", map[string]any{"title": "web note 2", "body": "From app.", "project": tgWeb})
}

// A locked grantable compartment is covered by the grant alone: no lease, one
// approval with one end.
func TestTabGrants_LockedCompartmentByTheGrantAlone(t *testing.T) {
	r := newTGRig(t, true)
	agent := access.ProcessToken{PID: 40, Version: 400, Boot: tgBoot}
	r.tab("tab-l", agent)
	cli := r.dial([]access.ProcessToken{agent}, agent.AgentID())
	got := callJSON(t, r.ctx, cli, mcpserver.AccessRequestTool, map[string]any{"project": tgLegal, "reason": "file the contract"})
	require.Equal(t, true, got["filed"])
	facts, err := r.grants.Facts(r.ctx, got["id"].(string))
	require.NoError(t, err)
	require.True(t, facts.Locked)
	r.approve(got["id"].(string), approval.ForSession)
	start := callJSON(t, r.ctx, cli, "session_start", map[string]any{"project": tgLegal})
	require.Equal(t, tgLegal, start["project"])
	callJSON(t, r.ctx, cli, "notes_create", map[string]any{"title": "contract", "body": "Terms.", "project": tgLegal})
	leases, err := store.ActiveAccessLeasesFor(r.ctx, r.db, []string{agent.Key()}, r.clock)
	require.NoError(t, err)
	require.Empty(t, leases)
}

// grantable absent: the account files nothing and reads today's words.
func TestTabGrants_AbsentIsTodaysBehavior(t *testing.T) {
	r := newTGRig(t, false)
	agent := access.ProcessToken{PID: 50, Version: 500, Boot: tgBoot}
	r.tab("tab-n", agent)
	cli := r.dial([]access.ProcessToken{agent}, agent.AgentID())
	text := r.refused(cli, mcpserver.AccessRequestTool, map[string]any{"project": tgVault})
	require.Contains(t, text, "files no access requests")
	text = r.refused(cli, "session_start", map[string]any{"project": tgVault})
	require.NotContains(t, text, "access_request")
	require.Empty(t, r.requests())
}

// A tab grant is the lock's lease for that tab, and its events keep the
// granted project's content where a lease's do (DA-T7a review R1): the
// tool.call of a call that read the locked compartment from the tab's home in
// a plain member is filed there with its tool and outcome only, since the home
// is not cleared for the compartment (no flow runs from a grant's target to
// the home). The calls the tab makes in the compartment itself keep their
// text there, and before the grant the home's calls kept theirs.
func TestTabGrants_LockedReadEventStaysInItsProject(t *testing.T) {
	r := newTGRig(t, true)
	agent := access.ProcessToken{PID: 60, Version: 600, Boot: tgBoot}
	r.tab("tab-ev", agent)
	home := r.dial([]access.ProcessToken{agent}, agent.AgentID())
	callJSON(t, r.ctx, home, "notes_create", map[string]any{"title": "app note", "body": "APPWORD plan."})
	got := callJSON(t, r.ctx, home, mcpserver.AccessRequestTool, map[string]any{"project": tgLegal,
		"reason": "file the contract"})
	r.approve(got["id"].(string), approval.For1h)

	// The tab works in the locked compartment from a session there...
	inLegal := r.dial([]access.ProcessToken{agent}, agent.AgentID())
	start := callJSON(t, r.ctx, inLegal, "session_start", map[string]any{"project": tgLegal})
	require.Equal(t, tgLegal, start["project"])
	callJSON(t, r.ctx, inLegal, "memory_write", map[string]any{"name": "legal-terms", "kind": "gotcha",
		"description": "terms", "body": "LEGALSECRET terms.\n"})

	// ...and reads it from its home in the plain member, as the grant lets it.
	read := callJSON(t, r.ctx, home, "memory_read", map[string]any{"name": "legal-terms", "project": tgLegal})
	require.Contains(t, read["body"], "LEGALSECRET")
	// A call the schema refuses before the clearance is judged still carries
	// the tab's words.
	isErr, _ := callErr(t, r.ctx, home, "memory_write", map[string]any{"name": "app-terms", "kind": "no-such-kind",
		"description": "terms", "body": "LEGALSECRET copied.\n"})
	require.True(t, isErr)

	require.Zero(t, tgCount(t, r, `SELECT COUNT(*) FROM events WHERE payload LIKE ? AND project_slug <> ?`,
		"%LEGALSECRET%", tgLegal), "an event filed outside the locked project carries its content")
	require.Positive(t, tgCount(t, r, `SELECT COUNT(*) FROM events WHERE kind = ? AND project_slug = ? AND payload LIKE ?`,
		string(core.EventToolCall), tgLegal, "%LEGALSECRET%"), "the compartment's own record keeps the call's text")
	var payload string
	require.NoError(t, r.db.QueryRowContext(r.ctx, `SELECT payload FROM events WHERE kind = ? AND project_slug = ?
		AND payload LIKE '%"memory_read"%' ORDER BY ts DESC, id DESC LIMIT 1`, string(core.EventToolCall), tgApp).Scan(&payload))
	require.Contains(t, payload, `"withheld":true`, "the home's event keeps the call, its tool and its outcome only")
	require.NotContains(t, payload, `"args"`)
	require.NotContains(t, payload, `"result"`)
	require.Positive(t, tgCount(t, r, `SELECT COUNT(*) FROM events WHERE kind = ? AND project_slug = ? AND payload LIKE ?`,
		string(core.EventToolCall), tgApp, "%APPWORD%"), "before the grant the home's call kept its text")
}

func tgCount(t *testing.T, r *tgRig, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, r.db.QueryRowContext(r.ctx, query, args...).Scan(&n))
	return n
}
