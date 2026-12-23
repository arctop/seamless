package access

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

// Family-shaped restricted entries (plan family-fences-board-warrants, FF3;
// FF1 section 4): a fenced family's plain members, the compartments an entry
// lists, the open projects its open list names, and the control view's
// projects -- per request, from the topology at the request, and only while
// family_fences is on. Generic names only.

const (
	frFamily = "example-co"
	frApp    = "example-co-app"   // plain member
	frWeb    = "example-co-web"   // plain member
	frVault  = "example-co-vault" // confidential compartment
	frSafe   = "example-co-safe"  // sealed compartment
	frLedger = "example-ledger"   // standalone confidential
	frOpen   = "example-tracker"  // open, outside the family
	frOther  = "example-other-a"  // plain member of another family
	frLocked = "example-co-docs"  // plain member, locked
)

var frAccounts = map[string]Account{
	"owner":             {UID: 501, Name: "owner"},
	"_example_agent":    {UID: 520, Name: "_example_agent"},
	"_example_dispatch": {UID: 521, Name: "_example_dispatch"},
	"_example_bare":     {UID: 522, Name: "_example_bare"},
	"_example_excl":     {UID: 523, Name: "_example_excl"},
	"_example_desk":     {UID: 524, Name: "_example_desk"},
}

func frResolve(n string) (Account, error) {
	if a, ok := frAccounts[n]; ok {
		return a, nil
	}
	return Account{}, fmt.Errorf("unknown account %q", n)
}

func frPolicy(t *testing.T) *Policy {
	t.Helper()
	p, err := New(config.PeerAuth{
		Enabled: true, Owner: "owner", ForceLocked: []string{frLocked},
		Restricted: []config.RestrictedAccount{
			{Account: "_example_agent", Family: frFamily, Compartments: []string{frVault}, Exclude: []string{frWeb},
				Open: []string{frOpen}},
			{Account: "_example_dispatch", Family: frFamily, Control: []string{frSafe, frLedger, frApp}, Tighten: true},
			{Account: "_example_bare"},
			{Account: "_example_excl", Exclude: []string{frOpen}},
			{Account: "_example_desk", Only: []string{frLedger}},
		},
	}, frResolve)
	require.NoError(t, err)
	return p
}

// frStates is the request's states: Open and Fenced by the level each
// project presents (a family's member presents its family's), and the
// topology.
func frStates(on bool) ReachStates {
	return ReachStates{
		Open:   []string{frOpen},
		Fenced: []string{frApp, frWeb, frVault, frSafe, frLedger, frOther, frLocked},
		Topology: Topology{Members: map[string]FencePath{
			frApp: {Family: frFamily}, frWeb: {Family: frFamily}, frLocked: {Family: frFamily},
			frVault: {Family: frFamily, Compartment: true}, frSafe: {Family: frFamily, Compartment: true},
			frOther: {Family: "example-other"},
		}},
		FamilyFences: on,
	}
}

var frChain = []ProcessToken{{PID: 900, Version: 9000, Boot: "b1"}, {PID: 901, Version: 9001, Boot: "b1"}}

// frView is account's view for a request with the kernel's chain (chained)
// or without one.
func frView(t *testing.T, p *Policy, account string, chained bool, s ReachStates) View {
	t.Helper()
	uid := frAccounts[account].UID
	v, ok := p.PeerView(uid)
	if chained {
		v, ok = p.PeerChainView(uid, frChain)
	}
	require.True(t, ok, account)
	return v.WithReachStates(s)
}

func TestRestrictedFamily_Reach(t *testing.T) {
	p := frPolicy(t)

	agent := frView(t, p, "_example_agent", true, frStates(true))
	reach, _ := agent.Allowed()
	require.Equal(t, []string{frApp, frVault, frOpen}, reach,
		"plain members but the excluded and the locked, the listed compartment, the open list")
	require.True(t, agent.Writable(frVault))
	require.False(t, agent.Visible(frWeb), "excluded")
	require.False(t, agent.Visible(frLocked), "a lock closes a plain member too")
	require.False(t, agent.Visible(frSafe), "a compartment the entry does not list")
	require.False(t, agent.Visible(frOther), "another family's member")
	require.False(t, agent.Visible(frLedger))
	require.False(t, agent.Writable(""), "never the global scope")
	require.True(t, agent.Visible(""), "reads global")
	require.True(t, agent.ReachShaped(), "a family-shaped entry reads the shaped texts")
	fam, ok := agent.FamilyShaped()
	require.True(t, ok)
	require.Equal(t, frFamily, fam)
	_, tighten := agent.TightenFamily()
	require.False(t, tighten, "no tighten: true")

	// Without the kernel's chain no clearance can be kept, so nothing is
	// reached.
	unchained := frView(t, p, "_example_agent", false, frStates(true))
	reach, _ = unchained.Allowed()
	require.Empty(t, reach)
	require.False(t, unchained.Writable(frApp))

	// family_fences off: nothing at all (fail closed), and WithReach alone
	// (no topology, the feature off) the same.
	off := frView(t, p, "_example_agent", true, frStates(false))
	reach, _ = off.Allowed()
	require.Empty(t, reach)
	require.Empty(t, off.Controlled())
	plain := frView(t, p, "_example_agent", true, ReachStates{Open: frStates(true).Open, Fenced: frStates(true).Fenced})
	reach, _ = plain.Allowed()
	require.Empty(t, reach)

	// The topology is read per request (B-D6): a compartment made plain is
	// reached as a plain member, a member detached is not reached, an
	// excluded project stays excluded whatever it becomes.
	moved := frStates(true)
	moved.Topology.Members[frSafe] = FencePath{Family: frFamily}
	delete(moved.Topology.Members, frApp)
	moved.Topology.Members[frWeb] = FencePath{Family: frFamily, Compartment: true}
	v := frView(t, p, "_example_agent", true, moved)
	reach, _ = v.Allowed()
	require.Equal(t, []string{frSafe, frVault, frOpen}, reach)
	moved.Open = append(moved.Open, frWeb)
	v = frView(t, p, "_example_agent", true, moved)
	require.False(t, v.Visible(frWeb), "excluded in every state")

	// An open list's project that is not open now is not reached.
	closed := frStates(true)
	closed.Open, closed.Fenced = nil, append(closed.Fenced, frOpen)
	v = frView(t, p, "_example_agent", true, closed)
	require.False(t, v.Visible(frOpen))

	// An unknown family reaches nothing.
	unknown := frStates(true)
	unknown.Topology = Topology{}
	v = frView(t, p, "_example_agent", true, unknown)
	reach, _ = v.Allowed()
	require.Equal(t, []string{frOpen}, reach, "only its open list")
}

// The control view: a control slug that is a compartment of the family or a
// standalone fenced project is controlled -- task metadata only -- and is
// never Visible and never Writable.
func TestRestrictedFamily_ControlsNeverVisibleOrWritable(t *testing.T) {
	p := frPolicy(t)
	for _, chained := range []bool{true, false} {
		d := frView(t, p, "_example_dispatch", chained, frStates(true))
		require.Equal(t, []string{frSafe, frLedger}, d.Controlled(), "chained=%v", chained)
		for _, slug := range []string{frSafe, frLedger} {
			require.True(t, d.Controls(slug), slug)
			require.False(t, d.Visible(slug), "%s: a controlled project is never Visible", slug)
			require.False(t, d.Writable(slug), "%s: a controlled project is never Writable", slug)
			_, err := d.SessionScope(slug)
			require.Error(t, err, "%s: no session there", slug)
		}
		require.False(t, d.Controls(frApp), "a plain member it reaches is content, not control")
		require.Equal(t, chained, d.Visible(frApp))
		require.False(t, d.Controls(frVault), "a compartment its control list does not name")
		require.False(t, d.Controls(""))
		fam, ok := d.TightenFamily()
		require.True(t, ok)
		require.Equal(t, frFamily, fam)
	}
	// Off, nothing is controlled; a lock closes control too; the owner and a
	// bare account control nothing.
	require.Empty(t, frView(t, p, "_example_dispatch", true, frStates(false)).Controlled())
	locked := frStates(true)
	q := p.WithConsoleLocks([]string{frLedger})
	require.False(t, frView(t, q, "_example_dispatch", true, locked).Controls(frLedger))
	require.False(t, p.OwnerView().Controls(frLedger))
	require.False(t, frView(t, p, "_example_bare", true, frStates(true)).Controls(frLedger))
	require.True(t, p.HasTighten())
}

// Bare, exclude and only entries are byte for byte what they were: the same
// reach from the same states, the topology and the feature ignored, and no
// clearance (JudgeConversation holds nothing for them).
func TestRestrictedFamily_OtherShapesUnchanged(t *testing.T) {
	p := frPolicy(t)
	for _, account := range []string{"_example_bare", "_example_excl", "_example_desk"} {
		s := frStates(true)
		want := frView(t, p, account, false, ReachStates{Open: s.Open, Fenced: s.Fenced})
		got := frView(t, p, account, true, s)
		wantReach, _ := want.Allowed()
		gotReach, _ := got.Allowed()
		require.Equal(t, wantReach, gotReach, account)
		_, shaped := got.FamilyShaped()
		require.False(t, shaped, account)
		require.False(t, got.ChainHolds(), "%s holds nothing under the clearance rule", account)
		g := JudgeConversation(WithView(t.Context(), got), time.Now(), Conversation{Label: []string{frVault}})
		require.Equal(t, Grants{}, g, account)
	}
	reach, _ := frView(t, p, "_example_bare", false, frStates(true)).Allowed()
	require.Equal(t, []string{frOpen}, reach, "a plain member presents its family's level: never in a bare reach")
	reach, _ = frView(t, p, "_example_desk", false, frStates(true)).Allowed()
	require.Equal(t, []string{frLedger}, reach)
}

// The clearance rule for a family-shaped account (FF1 section 4.1): its
// chain holds its conversation, its label normalizes through the topology,
// and a session that read a compartment writes only where that compartment
// is cleared.
func TestRestrictedFamily_ClearanceRule(t *testing.T) {
	p := frPolicy(t)
	s := frStates(true)
	agent := frView(t, p, "_example_agent", true, s)
	require.True(t, agent.ChainHolds())
	ctx := WithView(t.Context(), agent)
	judge := func(label ...string) Grants {
		return JudgeConversation(ctx, time.Now(), Conversation{Label: label, Topology: s.Topology,
			// A row naming one of its processes is never its approval.
			Grants: []Grant{{ID: "g1", Project: frSafe, From: frApp, Process: frChain[0].Key(), Expires: time.Now().Add(time.Hour)}}})
	}

	readPlain := judge(frApp)
	require.True(t, readPlain.Judged())
	require.Equal(t, []string{FamilyLabel(frFamily)}, readPlain.Label())
	require.Empty(t, readPlain.Live(), "a restricted account takes no grants")
	require.True(t, readPlain.Cleared(frWeb), "read a plain member, then write another: allowed")
	require.True(t, readPlain.Cleared(frVault), "the family's content may enter its compartments")
	require.False(t, readPlain.Cleared(frOpen), "family content stays out of an open project")
	require.False(t, readPlain.Cleared(""))

	readCompartment := judge(frApp, frVault)
	require.Equal(t, []string{frVault, FamilyLabel(frFamily)}, readCompartment.Label())
	require.False(t, readCompartment.Cleared(frApp), "read a compartment, then write a plain member: refused")
	require.True(t, readCompartment.Cleared(frVault), "read a compartment, then write that compartment: allowed")
	require.False(t, readCompartment.Cleared(frSafe), "nor another compartment")
	require.Equal(t, []string{frVault}, readCompartment.ClearedProjects())

	nothing := judge()
	require.True(t, nothing.Cleared(frOpen), "an empty label clears everything it may reach")

	// Without the chain it holds nothing (and reaches no compartment).
	unchained := frView(t, p, "_example_agent", false, s)
	require.False(t, unchained.ChainHolds())
	require.Equal(t, Grants{}, JudgeConversation(WithView(t.Context(), unchained), time.Now(), Conversation{Label: []string{frVault}}))
}

func TestRestrictedFamily_RefusalTexts(t *testing.T) {
	err := RestrictedClearanceRefusal("_example_agent", frApp, []string{frVault})
	require.ErrorIs(t, err, ErrNotReachable)
	for _, e := range []error{err, RestrictedClearanceRefusal("_example_agent", "", nil)} {
		require.Contains(t, e.Error(), "project_list")
		require.NotRegexp(t, `\bopen\b`, e.Error(), "B-D9: never says open")
		require.NotContains(t, e.Error(), "request", "a restricted account files no request")
	}
	require.Contains(t, err.Error(), "only into "+frVault)
	require.Contains(t, err.Error(), "project "+frApp)

	p := frPolicy(t)
	agent := frView(t, p, "_example_agent", true, frStates(true))
	require.NotRegexp(t, `\bopen\b`, agent.Refusal(frSafe).Error())
	require.Contains(t, agent.Refusal(frSafe).Error(), "project_list")
}

func TestRestrictedFamily_EntriesAndLog(t *testing.T) {
	p := frPolicy(t)
	entries := p.RestrictedEntries()
	require.Len(t, entries, 5)
	agent, dispatch := entries[0], entries[1]
	require.Equal(t, frFamily, agent.Family)
	require.Equal(t, []string{frVault}, agent.Compartments)
	require.Equal(t, []string{frOpen}, agent.Open)
	require.Equal(t, []string{frWeb}, agent.Exclude)
	require.False(t, agent.Tighten)
	require.True(t, agent.Shaped())
	require.Equal(t, []string{frApp, frSafe, frLedger}, dispatch.Control)
	require.True(t, dispatch.Tighten)

	reach, controls := p.EntryReach(agent, frStates(true))
	require.Equal(t, []string{frApp, frVault, frOpen}, reach, "as a request with a chain would")
	require.Empty(t, controls)
	reach, controls = p.EntryReach(dispatch, frStates(true))
	require.Equal(t, []string{frApp, frWeb}, reach)
	require.Equal(t, []string{frSafe, frLedger}, controls)
}

// A block built in code is held to the shapes a load refuses: a family's
// lists or tighten without one, only beside a family.
func TestRestrictedFamily_NewRefusesWideningShapes(t *testing.T) {
	for _, e := range []config.RestrictedAccount{
		{Account: "_example_agent", Compartments: []string{frVault}},
		{Account: "_example_agent", Control: []string{frVault}},
		{Account: "_example_agent", Open: []string{frOpen}},
		{Account: "_example_agent", Tighten: true},
		{Account: "_example_agent", Family: frFamily, Only: []string{frApp}},
	} {
		_, err := New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{e}}, frResolve)
		require.ErrorIs(t, err, ErrInvalidPolicy, "%+v", e)
	}
	_, err := New(config.PeerAuth{Enabled: true, Owner: "owner", Relays: map[string]config.PeerRelay{
		"example-laptop": {OwnerUID: 501, Restricted: map[string]config.RelayRestricted{
			"_example_agent": {UID: 502, Control: []string{frVault}}}}}}, frResolve)
	require.ErrorIs(t, err, ErrInvalidPolicy)
}

// A relay's family-shaped account carries the chain its relay reported, each
// token naming the relay, and reaches as this machine's does; every other
// relay account still carries none.
func TestRestrictedFamily_RelayChain(t *testing.T) {
	p, err := New(config.PeerAuth{Enabled: true, Owner: "owner", Relays: map[string]config.PeerRelay{
		"example-laptop": {OwnerUID: 501, Restricted: map[string]config.RelayRestricted{
			"_example_agent": {UID: 502, Family: frFamily, Compartments: []string{frVault}, Tighten: true},
			"_example_plain": {UID: 503},
		}}}}, frResolve)
	require.NoError(t, err)
	chain := []ProcessToken{{PID: 40, Version: 400, Boot: "rb"}, {PID: 41, Version: 401, Boot: "rb"}}
	v, ok := p.RelayChainView("dev1", "example-laptop", 502, chain)
	require.True(t, ok)
	require.True(t, v.Principal().HasProcess)
	for _, tok := range v.Principal().Chain {
		require.Equal(t, "dev1", tok.Relay)
	}
	require.True(t, v.ChainHolds())
	reach, _ := v.WithReachStates(frStates(true)).Allowed()
	require.Equal(t, []string{frApp, frLocked, frVault, frWeb}, reach, "nothing is locked in this policy")
	require.True(t, p.HasTighten())

	plain, ok := p.RelayChainView("dev1", "example-laptop", 503, chain)
	require.True(t, ok)
	require.False(t, plain.Principal().HasProcess, "a bare relay account carries no chain, as before")
	require.False(t, plain.ChainHolds())
}
