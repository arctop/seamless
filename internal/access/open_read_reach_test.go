package access

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

// open_read on a family-shaped restricted entry (plan dispatcher-hub, DA-T1):
// open projects the account reads and never writes, places no session in,
// and judged per request as the rest of the reach is (B-D6). Generic names
// only; the family fixtures are family_reach_test.go's.

const (
	orWiki = "example-wiki" // open, outside the family
	orGone = "example-gone" // named, never registered
)

func orPolicy(t *testing.T) *Policy {
	t.Helper()
	p, err := New(config.PeerAuth{
		Enabled: true, Owner: "owner", ForceLocked: []string{frLocked},
		Restricted: []config.RestrictedAccount{
			{Account: "_example_dispatch", Family: frFamily, Control: []string{frLedger},
				OpenRead: []string{frOpen, orWiki, orGone}, Exclude: []string{orWiki}},
			{Account: "_example_agent", Family: frFamily, Open: []string{frOpen}},
			{Account: "_example_bare"},
		},
	}, frResolve)
	require.NoError(t, err)
	return p
}

// orStates is frStates with example-wiki open too.
func orStates(on bool) ReachStates {
	s := frStates(on)
	s.Open = append(s.Open, orWiki)
	return s
}

func TestOpenRead_ReadOnlyReach(t *testing.T) {
	p := orPolicy(t)
	d := frView(t, p, "_example_dispatch", true, orStates(true))

	require.True(t, d.Visible(frOpen), "reads an open_read project")
	require.False(t, d.Writable(frOpen), "and never writes it")
	require.True(t, d.ReadOnly(frOpen))
	require.True(t, d.SessionVisible(frOpen), "its session rows are read like any of its content")
	_, err := d.SessionScope(frOpen)
	require.ErrorIs(t, err, ErrNotReachable, "no session is placed there")
	require.False(t, d.Visible(orWiki), "exclude wins over open_read")
	require.False(t, d.ReadOnly(orWiki))
	require.False(t, d.Visible(orGone), "a slug nobody registered is never reached")

	reach, _ := d.Allowed()
	require.Equal(t, []string{frApp, frWeb, frOpen}, reach, "Allowed is the read set: the plain members and the open_read project")
	require.True(t, d.Writable(frApp), "the family's plain members are written as before")
	require.False(t, d.ReadOnly(frApp))
	require.Equal(t, []string{frLedger}, d.Controlled(), "control is unchanged")
	require.False(t, d.ReadOnly(""), "the global scope is no project")
	require.True(t, d.ReachShaped())

	// The refusal names the read-only reach in the shaped entries' neutral
	// words (B-D9): project_list, never "open", never a request.
	msg := d.Refusal(frOpen).Error()
	require.ErrorIs(t, d.Refusal(frOpen), ErrNotReachable)
	require.Contains(t, msg, "account _example_dispatch reads project "+frOpen+" and does not write it")
	require.Contains(t, msg, "project_list")
	require.NotRegexp(t, `\bopen\b`, msg)
	require.NotContains(t, msg, "request")
	require.Equal(t, restrictedRefusal("_example_dispatch", frVault, true).Error(), d.Refusal(frVault).Error(),
		"a project it does not reach reads as before")

	// Without the kernel's chain the entry reaches the plain members alone,
	// as an open list does.
	unchained := frView(t, p, "_example_dispatch", false, orStates(true))
	require.False(t, unchained.Visible(frOpen))
	require.False(t, unchained.ReadOnly(frOpen))

	// family_fences off: nothing at all.
	off := frView(t, p, "_example_dispatch", true, orStates(false))
	require.False(t, off.Visible(frOpen))
	reach, _ = off.Allowed()
	require.Empty(t, reach)
}

// The reach is judged per request (B-D6): a project that is fenced, locked or
// no longer registered at the request is no longer read.
func TestOpenRead_JudgedPerRequest(t *testing.T) {
	p := orPolicy(t)

	fenced := orStates(true)
	fenced.Open = []string{orWiki}
	fenced.Fenced = append(fenced.Fenced, frOpen)
	v := frView(t, p, "_example_dispatch", true, fenced)
	require.False(t, v.Visible(frOpen), "confidential now: not read")
	require.False(t, v.ReadOnly(frOpen))
	require.NotContains(t, v.Refusal(frOpen).Error(), "reads project", "the refusal no longer names a reach it lost")

	locked := p.WithConsoleLocks([]string{frOpen})
	v = frView(t, locked, "_example_dispatch", true, orStates(true))
	require.False(t, v.Visible(frOpen), "locked now: not read")

	joined := orStates(true)
	joined.Open = []string{orWiki}
	joined.Fenced = append(joined.Fenced, frOpen)
	joined.Topology.Members[frOpen] = FencePath{Family: frFamily}
	v = frView(t, p, "_example_dispatch", true, joined)
	require.True(t, v.Writable(frOpen), "a plain member of the family now: reached as a plain member")
	require.False(t, v.ReadOnly(frOpen))

	v = frView(t, p, "_example_dispatch", true, orStates(true))
	require.True(t, v.ReadOnly(frOpen), "open again: read again")
}

// With no open_read anywhere nothing changes: no view reads anything only,
// and the owner never does.
func TestOpenRead_AbsentChangesNothing(t *testing.T) {
	for _, p := range []*Policy{frPolicy(t), orPolicy(t)} {
		for _, account := range []string{"_example_agent", "_example_bare"} {
			if _, ok := frAccounts[account]; !ok {
				continue
			}
			v := frView(t, p, account, true, orStates(true))
			require.False(t, v.ReadOnly(frOpen), account)
			require.False(t, v.ReadOnly(frApp), account)
		}
		require.False(t, p.OwnerView().ReadOnly(frOpen))
	}
	agent := frView(t, orPolicy(t), "_example_agent", true, orStates(true))
	require.True(t, agent.Writable(frOpen), "an open list is read and written, as before")
	require.False(t, View{}.ReadOnly(frOpen), "no View")
}

func TestOpenRead_EntriesAndDoctorReach(t *testing.T) {
	p := orPolicy(t)
	entries := p.RestrictedEntries()
	var d RestrictedEntry
	for _, e := range entries {
		if e.Account.Name == "_example_dispatch" {
			d = e
		}
	}
	require.Equal(t, []string{orGone, frOpen, orWiki}, d.OpenRead, "sorted")
	require.Nil(t, entries[0].OpenRead, "an entry without the key")
	require.Equal(t, []string{frOpen}, p.EntryReadOnly(d, orStates(true)), "excluded and unregistered slugs are not read")
	reach, controls := p.EntryReach(d, orStates(true))
	require.Equal(t, []string{frApp, frWeb}, reach, "EntryReach is the written reach: open_read is not in it")
	require.Equal(t, []string{frLedger}, controls)
	require.Nil(t, p.EntryReadOnly(entries[0], orStates(true)))
}

// A block built in code is held to the open_read shapes a load refuses.
func TestOpenRead_NewRefusesWideningShapes(t *testing.T) {
	for _, e := range []config.RestrictedAccount{
		{Account: "_example_dispatch", OpenRead: []string{frOpen}},
		{Account: "_example_dispatch", Only: []string{frApp}, OpenRead: []string{frOpen}},
		{Account: "_example_dispatch", Family: frFamily, Open: []string{frOpen}, OpenRead: []string{frOpen}},
		{Account: "_example_dispatch", Family: frFamily, Compartments: []string{frVault}, OpenRead: []string{frVault}},
		{Account: "_example_dispatch", Family: frFamily, Grantable: []string{frOpen}, OpenRead: []string{frOpen}},
		{Account: "_example_dispatch", Family: frFamily, Control: []string{frLedger}, OpenRead: []string{" " + frLedger}},
	} {
		_, err := New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{e}}, frResolve)
		require.ErrorIs(t, err, ErrInvalidPolicy, "%+v", e)
	}
	_, err := New(config.PeerAuth{Enabled: true, Owner: "owner", Relays: map[string]config.PeerRelay{
		"example-laptop": {OwnerUID: 501, Restricted: map[string]config.RelayRestricted{
			"_example_dispatch": {UID: 502, OpenRead: []string{frOpen}}}}}}, frResolve)
	require.ErrorIs(t, err, ErrInvalidPolicy)

	// A relay's family-shaped account reads its open_read list as this
	// machine's does, with the chain its relay reported.
	p, err := New(config.PeerAuth{Enabled: true, Owner: "owner", Relays: map[string]config.PeerRelay{
		"example-laptop": {OwnerUID: 501, Restricted: map[string]config.RelayRestricted{
			"_example_dispatch": {UID: 502, Family: frFamily, OpenRead: []string{frOpen}}}}}}, frResolve)
	require.NoError(t, err)
	v, ok := p.RelayChainView("dev1", "example-laptop", 502, []ProcessToken{{PID: 40, Version: 400, Boot: "rb"}})
	require.True(t, ok)
	v = v.WithReachStates(orStates(true))
	require.True(t, v.ReadOnly(frOpen))
	require.False(t, v.Writable(frOpen))
}

// A rule whose open list names an open_read project too (a code-built entry
// that config and New refuse) fails closed: the project is read only.
func TestOpenRead_OverlapWithOpenFailsClosed(t *testing.T) {
	rule := newReachRule(shapeFields{family: frFamily, open: []string{frOpen}, openRead: []string{frOpen}})
	keep := func(slug string) bool { return slug != "" }
	reach, readOnly, _ := rule.reachIn(orStates(true), keep, true, nil)
	require.False(t, reach[frOpen], "never written")
	require.True(t, readOnly[frOpen])
}
