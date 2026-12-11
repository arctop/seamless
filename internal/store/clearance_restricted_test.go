package store

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
)

// A family-shaped restricted account's clearance (plan
// family-fences-board-warrants, FF3; FF1 section 4.1): its kernel-verified
// process chain holds its conversation, and its label is the projects of its
// tree's sessions, taken over every agent hop of the chain, so an agent the
// tree starts inherits what its ancestors read. Bare, exclude and only
// entries hold nothing, as before. The fixture is FF2's (ffDB): example-co, a
// confidential family with plain members example-co-app and example-co-web
// and compartments example-co-vault (confidential) and example-co-safe
// (sealed).

const (
	rcBoot  = "rcboot"
	rcAgent = "_example_agent"
	rcBare  = "_example_bare"
)

var rcAccounts = map[string]access.Account{
	"owner": {UID: 501, Name: "owner"},
	rcAgent: {UID: 530, Name: rcAgent},
	rcBare:  {UID: 531, Name: rcBare},
}

func rcPolicy(t *testing.T) *access.Policy {
	t.Helper()
	p, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: rcAgent, Family: ffCo, Compartments: []string{ffVault}, Open: []string{ffOpen}},
		{Account: rcBare},
	}}, func(n string) (access.Account, error) {
		if a, ok := rcAccounts[n]; ok {
			return a, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", n)
	})
	require.NoError(t, err)
	return p
}

// rcRequest is a restricted request's ctx: account's socket view with chain
// (the peer first), its reach drawn from the store's states now, family_fences
// on.
func rcRequest(t *testing.T, db *sql.DB, p *access.Policy, account string, chain ...access.ProcessToken) context.Context {
	t.Helper()
	ctx := context.Background()
	v, ok := p.PeerChainView(rcAccounts[account].UID, chain)
	require.True(t, ok)
	states, err := ReachProjects(ctx, db)
	require.NoError(t, err)
	return access.WithView(ctx, v.WithReachStates(states.States(true)))
}

// rcAmbient records account's conversation ext, its ambient row in project
// stamped with agent's process identity, as the SessionStart hook leaves it.
func rcAmbient(t *testing.T, db *sql.DB, account, ext, project string, agent access.ProcessToken) core.Session {
	t.Helper()
	ctx := context.Background()
	s := core.Session{ID: crID(t), Name: "cc/" + ext, ProjectSlug: project, Status: core.SessionActive, Ambient: true,
		Host: "laptop", ExternalSessionID: ext, ExternalClient: crClient, Account: account, CWD: "/work/" + project,
		CreatedAt: crNow, UpdatedAt: crNow}
	require.NoError(t, CreateSession(ctx, db, s))
	require.NoError(t, SetSessionAgentProcess(ctx, db, s.ID, agent.AgentID()))
	return s
}

// rcLink opens an explicit session of account's conversation ext in project,
// as session_start links one.
func rcLink(t *testing.T, db *sql.DB, account, ext, project string) {
	t.Helper()
	s := core.Session{ID: crID(t), Name: "sess/" + ext + "-" + project, ProjectSlug: project, Status: core.SessionActive,
		Host: "laptop", ExternalSessionID: ext, ExternalClient: crClient, Account: account, CWD: "/work/" + project,
		CreatedAt: crNow, UpdatedAt: crNow}
	require.NoError(t, CreateSession(context.Background(), db, s))
}

// rcJudged is ctx with its clearance planted, as the MCP edge plants it.
func rcJudged(t *testing.T, db *sql.DB, ctx context.Context) (context.Context, access.Grants) {
	t.Helper()
	g, err := ConversationClearance(ctx, db, ConversationRef{}, crNow)
	require.NoError(t, err)
	return access.WithGrants(ctx, g), g
}

func rcCanWrite(t *testing.T, ctx context.Context, db *sql.DB, caller, target string) bool {
	t.Helper()
	ok, err := CanWrite(ctx, db, caller, target)
	require.NoError(t, err)
	return ok
}

func TestRestrictedClearance_FamilyShapedTree(t *testing.T) {
	db := ffDB(t)
	p := rcPolicy(t)
	fam := access.FamilyLabel(ffCo)
	shell := access.ProcessToken{PID: 10, Version: 100, Boot: rcBoot}
	agent := access.ProcessToken{PID: 20, Version: 200, Boot: rcBoot}
	child := access.ProcessToken{PID: 30, Version: 300, Boot: rcBoot}
	bridge := access.ProcessToken{PID: 40, Version: 400, Boot: rcBoot}
	sibling := access.ProcessToken{PID: 50, Version: 500, Boot: rcBoot}

	// The agent works in a plain member: its tree holds the family.
	rcAmbient(t, db, rcAgent, "conv-a", ffCoA, agent)
	ctx, g := rcJudged(t, db, rcRequest(t, db, p, rcAgent, bridge, agent, shell))
	require.True(t, g.Judged())
	require.Equal(t, []string{fam}, g.Label())
	require.Empty(t, g.Home(), "the clearance names no home for a restricted account")
	require.True(t, rcCanWrite(t, ctx, db, ffCoA, ffCoB), "read a plain member, then write another: allowed")
	require.True(t, rcCanWrite(t, ctx, db, ffCoA, ffVault), "a plain member writes into its compartment")
	require.False(t, rcCanWrite(t, ctx, db, ffCoA, ffOpen), "family content stays out of its open list")

	// It binds a session in its compartment: from then on its tree holds the
	// compartment, which is cleared only into itself.
	rcLink(t, db, rcAgent, "conv-a", ffVault)
	ctx, g = rcJudged(t, db, rcRequest(t, db, p, rcAgent, bridge, agent, shell))
	require.Equal(t, []string{ffVault, fam}, g.Label())
	require.False(t, rcCanWrite(t, ctx, db, ffCoA, ffCoB), "read a compartment, then write a plain member: refused")
	require.False(t, rcCanWrite(t, ctx, db, ffVault, ffCoA), "nor from a session bound in the compartment")
	require.True(t, rcCanWrite(t, ctx, db, ffVault, ffVault), "read a compartment, then write that compartment: allowed")
	require.True(t, rcCanWrite(t, ctx, db, ffCoA, ffVault))

	// An agent the tree starts -- its own conversation, its own ambient row in
	// a plain member -- inherits what its ancestor's tree holds: its chain
	// runs through the agent's process.
	rcAmbient(t, db, rcAgent, "conv-child", ffCoB, child)
	cctx, cg := rcJudged(t, db, rcRequest(t, db, p, rcAgent, bridge, child, agent, shell))
	require.Equal(t, []string{ffVault, fam}, cg.Label(), "the label is taken over every agent hop of the chain")
	require.False(t, rcCanWrite(t, cctx, db, ffCoB, ffCoA), "the child writes no plain member either")
	require.True(t, rcCanWrite(t, cctx, db, ffCoB, ffVault))

	// A sibling tree of the same account -- its chain does not run through the
	// agent -- holds only what its own sessions read.
	rcAmbient(t, db, rcAgent, "conv-s", ffCoB, sibling)
	sctx, sg := rcJudged(t, db, rcRequest(t, db, p, rcAgent, bridge, sibling, shell))
	require.Equal(t, []string{fam}, sg.Label())
	require.True(t, rcCanWrite(t, sctx, db, ffCoB, ffCoA))

	// Another account's rows with the same stamps are never read.
	rcAmbient(t, db, rcBare, "conv-other", ffVault, access.ProcessToken{PID: 60, Version: 600, Boot: rcBoot})
	require.NoError(t, SetSessionAgentProcess(context.Background(), db, mustAmbient(t, db, rcBare, "conv-other"), sibling.AgentID()))
	_, sg = rcJudged(t, db, rcRequest(t, db, p, rcAgent, bridge, sibling, shell))
	require.Equal(t, []string{fam}, sg.Label(), "the account scopes the rows")

	// A tree with no session in a fenced project holds nothing, and its open
	// list is cleared.
	fresh := access.ProcessToken{PID: 70, Version: 700, Boot: rcBoot}
	rcAmbient(t, db, rcAgent, "conv-f", ffOpen, fresh)
	fctx, fg := rcJudged(t, db, rcRequest(t, db, p, rcAgent, bridge, fresh, shell))
	require.Empty(t, fg.Label())
	require.True(t, rcCanWrite(t, fctx, db, ffOpen, ffOpen))
}

// A hookless job's tree -- no ambient row, its session recorded against the
// job's process (SetSessionTreeProcess) -- holds that session's project
// through every hop that is the job: a later call's chain runs through it.
// A tree the job did not head, and another account's session recorded
// against the same process, add nothing.
func TestRestrictedClearance_TreeProcessSession(t *testing.T) {
	db := ffDB(t)
	p := rcPolicy(t)
	fam := access.FamilyLabel(ffCo)
	job := access.ProcessToken{PID: 80, Version: 800, Boot: rcBoot}
	call := access.ProcessToken{PID: 81, Version: 810, Boot: rcBoot}
	other := access.ProcessToken{PID: 90, Version: 900, Boot: rcBoot}

	_, g := rcJudged(t, db, rcRequest(t, db, p, rcAgent, call, job))
	require.Empty(t, g.Label(), "no session yet: the tree holds nothing")

	s := core.Session{ID: crID(t), Name: "sess/job", ProjectSlug: ffVault, Status: core.SessionActive, Host: "laptop",
		Account: rcAgent, CWD: "/", CreatedAt: crNow, UpdatedAt: crNow}
	require.NoError(t, CreateSession(context.Background(), db, s))
	require.NoError(t, SetSessionTreeProcess(context.Background(), db, s.ID, job.Key()))

	later := access.ProcessToken{PID: 82, Version: 820, Boot: rcBoot}
	ctx, g := rcJudged(t, db, rcRequest(t, db, p, rcAgent, later, job))
	require.Equal(t, []string{ffVault, fam}, g.Label())
	require.False(t, rcCanWrite(t, ctx, db, ffVault, ffCoA), "read the compartment, then write a plain member: refused")
	require.True(t, rcCanWrite(t, ctx, db, ffVault, ffVault))

	_, g = rcJudged(t, db, rcRequest(t, db, p, rcAgent, call, other))
	require.Empty(t, g.Label(), "another job's tree never started it")

	// A process of another boot with the job's pid and start time -- Linux
	// counts a start time from boot -- is not the job.
	reborn := access.ProcessToken{PID: job.PID, Version: job.Version, Boot: rcBoot + "-2"}
	rebornCall := access.ProcessToken{PID: later.PID, Version: later.Version, Boot: reborn.Boot}
	require.Equal(t, job.AgentID(), reborn.AgentID())
	_, g = rcJudged(t, db, rcRequest(t, db, p, rcAgent, rebornCall, reborn))
	require.Empty(t, g.Label(), "the boot is part of the process")

	b := core.Session{ID: crID(t), Name: "sess/bare-job", ProjectSlug: ffConf, Status: core.SessionActive, Host: "laptop",
		Account: rcBare, CWD: "/", CreatedAt: crNow, UpdatedAt: crNow}
	require.NoError(t, CreateSession(context.Background(), db, b))
	require.NoError(t, SetSessionTreeProcess(context.Background(), db, b.ID, job.Key()))
	_, g = rcJudged(t, db, rcRequest(t, db, p, rcAgent, later, job))
	require.Equal(t, []string{ffVault, fam}, g.Label(), "the account scopes the rows")

	require.Error(t, SetSessionTreeProcess(context.Background(), db, "01NOSUCHSESSION0000000000", job.Key()))
}

// mustAmbient returns the id of account's ambient row of conversation ext.
func mustAmbient(t *testing.T, db *sql.DB, account, ext string) string {
	t.Helper()
	var id string
	require.NoError(t, db.QueryRowContext(context.Background(),
		`SELECT id FROM sessions WHERE account = ? AND claude_session_id = ? AND ambient = 1`,
		account, access.QualifiedSessionName(account, ext)).Scan(&id))
	return id
}

// Bare, exclude and only entries hold nothing under the clearance rule, with
// or without a chain, exactly as before; so does a family-shaped request whose
// chain the kernel did not give.
func TestRestrictedClearance_OtherShapesHoldNothing(t *testing.T) {
	db := ffDB(t)
	p := rcPolicy(t)
	agent := access.ProcessToken{PID: 20, Version: 200, Boot: rcBoot}
	rcAmbient(t, db, rcBare, "conv-b", ffOpen, agent)
	rcLink(t, db, rcBare, "conv-b", ffConf)
	_, g := rcJudged(t, db, rcRequest(t, db, p, rcBare, agent))
	require.Equal(t, access.Grants{}, g)

	v, ok := p.PeerView(rcAccounts[rcAgent].UID)
	require.True(t, ok)
	g, err := ConversationClearance(access.WithView(context.Background(), v), db, ConversationRef{}, crNow)
	require.NoError(t, err)
	require.Equal(t, access.Grants{}, g, "no chain, no holder")
}

// ReachProjects reads each project's Outer level: a fenced family's plain
// member presents its family's, so it is Fenced, never in a bare reach; the
// topology rides along.
func TestReachProjects_FencedFamilies(t *testing.T) {
	db := ffDB(t)
	got, err := ReachProjects(context.Background(), db)
	require.NoError(t, err)
	require.Equal(t, []string{ffOpen, ffOpen2}, got.Open)
	require.Contains(t, got.Fenced, ffCoA, "a plain member presents its family's level")
	require.Contains(t, got.Fenced, ffVault)
	require.Contains(t, got.Fenced, ffConf)
	path, member := got.Topology.PathOf(ffVault)
	require.True(t, member)
	require.Equal(t, access.FencePath{Family: ffCo, Compartment: true}, path)
	s := got.States(true)
	require.True(t, s.FamilyFences)
	require.Equal(t, got.Open, s.Open)
}

// CanReadMeta reads a controlled project's metadata (access.Controls) and
// nothing grows from it; CanRead and CanWrite still refuse it.
func TestCanReadMeta_ControlView(t *testing.T) {
	db := ffDB(t)
	p, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: rcAgent, Family: ffCo, Control: []string{ffSafe, ffConf}},
	}}, func(n string) (access.Account, error) { return rcAccounts[n], nil })
	require.NoError(t, err)
	ctx := rcRequest(t, db, p, rcAgent, access.ProcessToken{PID: 20, Version: 200, Boot: rcBoot})
	for _, target := range []string{ffSafe, ffConf} {
		meta, err := CanReadMeta(ctx, db, ffCoA, target)
		require.NoError(t, err)
		require.True(t, meta, "%s: the control view reads its metadata", target)
		read, err := CanRead(ctx, db, ffCoA, target)
		require.NoError(t, err)
		require.False(t, read, "%s: never its content", target)
		write, err := CanWrite(ctx, db, ffCoA, target)
		require.NoError(t, err)
		require.False(t, write, "%s: never a write", target)
	}
	meta, err := CanReadMeta(ctx, db, ffCoA, ffVault)
	require.NoError(t, err)
	require.False(t, meta, "a compartment it neither reaches nor controls")
}
