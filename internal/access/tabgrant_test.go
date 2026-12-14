package access

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

// Tab grants (plan dispatcher-hub, DA-T3): a family-shaped entry's grantable
// projects are reached only while the owner's grant to one tab -- one
// kernel-verified process chain -- lives, and only by that tab. Generic names
// only.

const tgAccount = "_example_dispatch"

func tgPolicy(t *testing.T, locked ...string) *Policy {
	t.Helper()
	p, err := New(config.PeerAuth{
		Enabled: true, Owner: "owner", ForceLocked: locked,
		Restricted: []config.RestrictedAccount{
			{Account: tgAccount, Family: frFamily, Control: []string{frLedger},
				Grantable: []string{frVault, frSafe, frLedger, frApp, frOpen, frOther}},
			{Account: "_example_agent", Family: frFamily, Compartments: []string{frVault}},
			{Account: "_example_bare"},
		},
	}, frResolve)
	require.NoError(t, err)
	return p
}

// tgStates is frStates with frSafe sealed (its own isolation).
func tgStates() ReachStates {
	s := frStates(true)
	s.Sealed = []string{frSafe}
	return s
}

var tgOtherTab = []ProcessToken{{PID: 700, Version: 7000, Boot: "b1"}, {PID: 701, Version: 7001, Boot: "b1"}}

func tgView(t *testing.T, p *Policy, account string, chain []ProcessToken) View {
	t.Helper()
	v, ok := p.PeerChainView(frAccounts[account].UID, chain)
	require.True(t, ok)
	return v
}

func tgGrant(project string, chain []ProcessToken, expires time.Time) Grant {
	return Grant{ID: "g-" + project, Project: project, From: frApp, Process: chain[1].Key(), Session: "",
		Expires: expires, Write: true, Account: tgAccount}
}

func TestTabGrant_ReachOnlyWhileLiveAndOnlyForItsTab(t *testing.T) {
	p := tgPolicy(t)
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	live := []Grant{tgGrant(frVault, frChain, now.Add(time.Hour))}

	none := tgView(t, p, tgAccount, frChain).WithReachStates(tgStates())
	require.False(t, none.Visible(frVault), "a grantable project is never standing reach")
	require.True(t, none.TabAsks())
	require.True(t, none.Grantable(frVault))
	err := none.Refusal(frVault)
	require.True(t, errors.Is(err, ErrNotReachable))
	require.Contains(t, err.Error(), "access_request with project="+frVault)
	require.Contains(t, err.Error(), "not offered", "the refusal says the Touch ID dialog is not offered")

	// Either order: the grants before or after the states.
	for name, v := range map[string]View{
		"grants then states": tgView(t, p, tgAccount, frChain).WithTabGrants(now, live).WithReachStates(tgStates()),
		"states then grants": tgView(t, p, tgAccount, frChain).WithReachStates(tgStates()).WithTabGrants(now, live),
	} {
		require.True(t, v.Visible(frVault), name)
		require.True(t, v.Writable(frVault), name)
		got, err := v.SessionScope(frVault)
		require.NoError(t, err, name)
		require.Equal(t, frVault, got)
		g, ok := v.TabGrant(frVault)
		require.True(t, ok, name)
		require.Equal(t, "g-"+frVault, g.ID)
		require.False(t, v.Visible(frLedger), "%s: only the granted project", name)
		require.True(t, v.Controls(frLedger), "%s: its control row stays", name)
	}

	// Another tab of the same account: its chain names no process of the grant.
	other := tgView(t, p, tgAccount, tgOtherTab).WithTabGrants(now, live).WithReachStates(tgStates())
	require.False(t, other.Visible(frVault), "another tab of the same account does not hold it")
	require.Empty(t, other.TabGrants())

	// Ended: expired at now, or revoked.
	expired := tgView(t, p, tgAccount, frChain).WithTabGrants(now, []Grant{tgGrant(frVault, frChain, now)}).
		WithReachStates(tgStates())
	require.False(t, expired.Visible(frVault), "a grant that ended at now")
	revoked := tgGrant(frVault, frChain, now.Add(time.Hour))
	revoked.Ended = true
	require.False(t, tgView(t, p, tgAccount, frChain).WithTabGrants(now, []Grant{revoked}).WithReachStates(tgStates()).
		Visible(frVault))

	// A grant that names another account, or none, is never this tab's.
	foreign := tgGrant(frVault, frChain, now.Add(time.Hour))
	foreign.Account = "_example_agent"
	owners := tgGrant(frVault, frChain, now.Add(time.Hour))
	owners.Account = ""
	for _, g := range []Grant{foreign, owners} {
		require.False(t, tgView(t, p, tgAccount, frChain).WithTabGrants(now, []Grant{g}).WithReachStates(tgStates()).
			Visible(frVault), "account %q", g.Account)
	}

	// Without a verified chain no grant is held.
	unchained, ok := p.PeerView(frAccounts[tgAccount].UID)
	require.True(t, ok)
	require.False(t, unchained.WithTabGrants(now, live).WithReachStates(tgStates()).Visible(frVault))

	// family_fences off: nothing at all.
	off := tgStates()
	off.FamilyFences = false
	require.False(t, tgView(t, p, tgAccount, frChain).WithTabGrants(now, live).WithReachStates(off).Visible(frVault))
}

// A grant reaches a compartment of the entry's family or a standalone fenced
// project -- locked or not -- and never a sealed one, a plain member, an open
// project, another family's member, or a project no longer grantable.
func TestTabGrant_WhatAGrantReaches(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	p := tgPolicy(t, frVault)
	var grants []Grant
	for _, slug := range []string{frVault, frSafe, frLedger, frApp, frOpen, frOther} {
		grants = append(grants, tgGrant(slug, frChain, now.Add(time.Hour)))
	}
	v := tgView(t, p, tgAccount, frChain).WithTabGrants(now, grants).WithReachStates(tgStates())
	require.True(t, v.Visible(frVault), "a locked compartment: the grant is the lock's lease for this tab")
	require.True(t, v.Writable(frVault))
	require.True(t, v.Visible(frLedger), "a standalone fenced project")
	require.False(t, v.Controls(frLedger), "reached, so no longer the control view's")
	require.False(t, v.Visible(frSafe), "never a sealed project")
	require.True(t, v.Visible(frApp), "a plain member is the family's reach, grant or not")
	require.False(t, v.Visible(frOpen), "never an open project")
	require.False(t, v.Visible(frOther), "never another family's member")
	reach, _ := v.Allowed()
	require.Equal(t, []string{frApp, frLocked, frVault, frWeb, frLedger}, reach,
		"the plain members (none locked here), the locked compartment and the standalone project")

	// The entry's grantable list as it reads now: a grant of a project it no
	// longer lists holds nothing.
	q, err := New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: tgAccount, Family: frFamily, Grantable: []string{frLedger}},
	}}, frResolve)
	require.NoError(t, err)
	w := tgView(t, q, tgAccount, frChain).WithTabGrants(now, grants).WithReachStates(tgStates())
	require.False(t, w.Visible(frVault), "no longer grantable")
	require.True(t, w.Visible(frLedger))

	// A grantable compartment made plain, or detached and opened, is reached
	// as the topology says, never by the grant.
	moved := tgStates()
	moved.Topology.Members[frVault] = FencePath{Family: frFamily}
	m := tgView(t, p, tgAccount, frChain).WithTabGrants(now, grants[:1]).WithReachStates(moved)
	require.False(t, m.Visible(frVault), "a locked plain member is not reached")
}

// JudgeConversation keeps a tab grant for its own chain alone, and the owner's
// chain never holds one.
func TestTabGrant_JudgeConversationKeepsItsOwn(t *testing.T) {
	p := tgPolicy(t)
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	c := Conversation{Grants: []Grant{
		tgGrant(frVault, frChain, now.Add(time.Hour)),
		tgGrant(frSafe, frChain, now.Add(time.Hour)), // grantable, so kept here; the reach drops it (sealed)
	}}
	mine := tgView(t, p, tgAccount, frChain).WithReachStates(tgStates())
	g := JudgeConversation(WithView(t.Context(), mine), now, c)
	require.Len(t, g.Live(), 2)
	require.Equal(t, frSafe, g.Live()[0].Project)

	other := tgView(t, p, tgAccount, tgOtherTab).WithReachStates(tgStates())
	require.Empty(t, JudgeConversation(WithView(t.Context(), other), now, c).Live(), "another tab")

	agent := tgView(t, p, "_example_agent", frChain).WithReachStates(tgStates())
	require.Empty(t, JudgeConversation(WithView(t.Context(), agent), now, c).Live(), "another account's chain")

	owner, ok := p.PeerChainView(frAccounts["owner"].UID, frChain)
	require.True(t, ok)
	require.Empty(t, JudgeConversation(WithView(t.Context(), owner), now, c).Live(), "never the owner's")

	// Without peer_auth a tab grant names no conversation and no session.
	noView := Conversation{Key: "claude/x", Sessions: []string{"s1"}, Grants: []Grant{{ID: "g", Project: frVault,
		From: frApp, Session: "s1", Conversation: "claude/x", Expires: now.Add(time.Hour), Account: tgAccount}}}
	require.Empty(t, JudgeConversation(t.Context(), now, noView).Live())
}

func TestTabGrant_PolicyAndEntries(t *testing.T) {
	p := tgPolicy(t)
	require.True(t, p.HasGrantable())
	for _, e := range p.RestrictedEntries() {
		if e.Account.Name == tgAccount {
			require.Equal(t, []string{frApp, frSafe, frVault, frLedger, frOther, frOpen}, e.Grantable)
		} else {
			require.Empty(t, e.Grantable)
		}
	}
	q, err := New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: tgAccount, Family: frFamily}, {Account: "_example_bare"},
	}}, frResolve)
	require.NoError(t, err)
	require.False(t, q.HasGrantable(), "grantable absent: nothing to ask for")
	v := tgView(t, q, tgAccount, frChain).WithReachStates(tgStates())
	require.False(t, v.TabAsks())
	require.False(t, v.Grantable(frVault))
	require.NotContains(t, v.Refusal(frVault).Error(), "access_request", "today's refusal, word for word")
	bare := tgView(t, p, "_example_bare", frChain)
	require.False(t, bare.TabAsks())
	require.False(t, p.OwnerView().Grantable(frVault))
}
