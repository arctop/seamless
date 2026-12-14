package hooks

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// A tab grant at the hooks (plan dispatcher-hub, DA-T3): the grant the owner
// gave one agent tab of a family-shaped account ends at that tab's
// SessionEnd -- the hook `seam hook` sends from the tab's own tree, through
// the one revoker serve wires in (leases, then grants) -- and at no other
// tree's. Generic names only.

// newTabGrantHooks is the family-shaped hook server of
// newFamilyRestrictedHooks, with example-co-vault grantable instead of a
// standing compartment, the SessionEnd revoker serve builds, and requests
// carrying the tab grants the caller's chain holds, as peerHandler draws them.
func newTabGrantHooks(t *testing.T, agent *access.ProcessToken) (*restrictedHooks, *approval.Grants) {
	t.Helper()
	var grants *approval.Grants
	lock := newLockHooksWith(t, true, func(db *sql.DB, cfg *Config) {
		svc, ok := cfg.Approvals.(*approval.Service)
		require.True(t, ok)
		grants = approval.NewGrants(approval.GrantsConfig{DB: db, Approvals: svc, Events: cfg.Events,
			Host: localHostName, Now: cfg.Now})
		leases := cfg.RevokeSessionLeases
		cfg.RevokeSessionLeases = func(ctx context.Context, id string) (int64, error) {
			n, err := leases(ctx, id)
			if err != nil {
				return n, err
			}
			m, err := grants.RevokeSession(ctx, id)
			return n + m, err
		}
	})
	e := &restrictedHooks{pushHooks: &pushHooks{lockHooks: lock}}
	ctx := context.Background()
	for slug, repo := range map[string]string{fhApp: "/work/co-app", fhVault: "/work/co-vault"} {
		_, err := store.EnsureProject(ctx, e.db, slug, slug)
		require.NoError(t, err)
		require.NoError(t, store.AddRepoMapping(ctx, e.db, repo, slug))
	}
	require.NoError(t, store.SetProjectIsolation(ctx, e.db, fhVault, core.IsolationConfidential))
	storetest.FamilyChange(t, e.db, store.FamilyChange{Kind: store.FamilyChangeFence, Family: fhFamily,
		Level: core.IsolationConfidential, Members: []string{fhApp, fhVault}})
	policy, err := access.New(config.PeerAuth{Owner: "owner",
		Restricted: []config.RestrictedAccount{{Account: rAcct, Family: fhFamily, Grantable: []string{fhVault}}}},
		func(n string) (access.Account, error) {
			switch n {
			case "owner":
				return access.Account{UID: 501, Name: "owner"}, nil
			case rAcct:
				return access.Account{UID: rUID, Name: rAcct}, nil
			}
			return access.Account{}, fmt.Errorf("no account %s", n)
		})
	require.NoError(t, err)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.policy = policy
	e.view = func() (access.View, bool) {
		v, ok := policy.PeerChainView(rUID, []access.ProcessToken{rHookProc, *agent})
		require.True(t, ok)
		bg := context.Background()
		rows, err := store.TabGrantsFor(bg, e.db, v.Principal().ChainKeys())
		require.NoError(t, err)
		states, err := store.ReachProjects(bg, e.db)
		require.NoError(t, err)
		return v.WithTabGrants(e.clock(), store.AccessGrants(rows)).WithReachStates(states.States(true)), true
	}
	return e, grants
}

func TestTabGrantSessionEnd_RevokesOnlyFromTheTabsOwnTree(t *testing.T) {
	agent := rAgent
	e, grants := newTabGrantHooks(t, &agent)
	ctx := context.Background()

	start := func(proc access.ProcessToken, id string) core.Session {
		t.Helper()
		agent = proc
		e.sendAs(proc, "session-start", "", map[string]any{"session_id": id, "cwd": "/work/co-app", "source": "startup"}, nil)
		amb := requireAmbientSession(t, e.db, ClientClaudeCode, rExt(id))
		require.Equal(t, fhApp, amb.ProjectSlug)
		require.Equal(t, proc.AgentID(), e.agentProcess(amb.ID))
		return amb
	}
	grant := func(proc access.ProcessToken, amb core.Session) store.AccessGrant {
		t.Helper()
		agent = proc
		v, ok := e.view()
		require.True(t, ok)
		a, err := grants.RequestTab(access.WithView(ctx, v), approval.TabInput{Project: fhVault, SessionID: amb.ID,
			Reason: "reconcile the vault's notes", Via: approval.ViaRequest})
		require.NoError(t, err)
		facts, err := grants.Facts(ctx, a.ID)
		require.NoError(t, err)
		g, err := grants.Approve(ctx, approval.Decision{ID: a.ID, Duration: approval.ForSession, Digest: facts.Digest,
			Proof: approval.Proof{Kind: approval.ProofDaemon}})
		require.NoError(t, err)
		return g
	}
	revoked := func(id string) *store.AccessGrant {
		t.Helper()
		row, err := store.AccessGrantByID(ctx, e.db, id)
		require.NoError(t, err)
		return &row
	}

	tab := start(rAgent, "tab-1")
	g := grant(rAgent, tab)
	e.linkInto(tab, fhVault) // its session_start project=example-co-vault

	// Another tree of the account naming the tab's conversation is foreign:
	// it ends nothing and revokes nothing.
	start(fhSibling, "tab-2")
	e.sendAs(fhSibling, "session-end", "", map[string]any{"session_id": "tab-1", "reason": "exit"}, nil)
	require.Nil(t, revoked(g.ID).RevokedAt)
	require.Equal(t, core.SessionActive, requireAmbientSession(t, e.db, ClientClaudeCode, rExt("tab-1")).Status)
	// Its own end leaves the tab's grant alone.
	e.sendAs(fhSibling, "session-end", "", map[string]any{"session_id": "tab-2", "reason": "exit"}, nil)
	require.Equal(t, core.SessionCompleted, requireAmbientSession(t, e.db, ClientClaudeCode, rExt("tab-2")).Status)
	require.Nil(t, revoked(g.ID).RevokedAt)

	// The tab's own SessionEnd completes its sessions and revokes the grant.
	agent = rAgent
	e.sendAs(rAgent, "session-end", "", map[string]any{"session_id": "tab-1", "reason": "exit"}, nil)
	require.Equal(t, core.SessionCompleted, requireAmbientSession(t, e.db, ClientClaudeCode, rExt("tab-1")).Status)
	require.Zero(t, e.count(`SELECT count(*) FROM sessions WHERE claude_session_id = ? AND status = ?`,
		rExt("tab-1"), core.SessionActive))
	row := revoked(g.ID)
	require.NotNil(t, row.RevokedAt)
	require.Equal(t, store.LeaseRevokedSessionEnded, row.RevokedReason)
	require.Equal(t, 1, e.count(`SELECT count(*) FROM events WHERE kind = ? AND session_id = ?
		AND json_extract(payload, '$.reason') = ?`, core.EventAccessRevoked, tab.ID, store.LeaseRevokedSessionEnded))
	v, ok := e.view()
	require.True(t, ok)
	require.False(t, v.Visible(fhVault), "the ended grant reaches nothing")
}
