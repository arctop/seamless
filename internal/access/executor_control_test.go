package access

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

// ecPolicy is exPolicy with one executor whose control list names a plain
// member and a standalone fenced project, and a second executor with none.
func ecPolicy(t *testing.T) *Policy {
	t.Helper()
	p, err := exPolicy(t).WithExecutors([]config.WarrantExecutor{
		{Account: "_example_executor", Name: "example-dispatch", Catalogs: []string{"example-dispatch"},
			Control: []string{"example-ledger", "example-co-app"}},
		{Account: "_example_executor2", Name: "example-code-host", Catalogs: []string{"example-code-host"}},
	}, exResolver)
	require.NoError(t, err)
	return p
}

// An executor's control list (FF5b) is what its view controls: those
// projects' task metadata, sorted, and nothing else -- never Visible, never
// Writable, never the global scope. A locked project reads as one outside
// the list. An executor with no list controls nothing.
func TestExecutor_ControlList(t *testing.T) {
	p := ecPolicy(t)
	require.Equal(t, []string{"example-co-app", "example-ledger"}, p.Executors()[0].Control)

	v, ok := p.PeerView(503)
	require.True(t, ok)
	require.True(t, v.ExecutorControl())
	require.Equal(t, []string{"example-co-app", "example-ledger"}, v.Controlled())
	for _, project := range []string{"example-co-app", "example-ledger"} {
		require.True(t, v.Controls(project), project)
		require.False(t, v.Visible(project), project)
		require.False(t, v.Writable(project), project)
	}
	for _, project := range []string{"", "example-tracker", "example-nowhere"} {
		require.False(t, v.Controls(project), project)
		require.False(t, v.Visible(project), project)
	}
	ctx := WithView(context.Background(), v)
	require.True(t, Controls(ctx, "example-ledger"))
	require.True(t, ExecutorControl(ctx))
	require.False(t, ControlListed(ctx, "example-ledger"), "an executor reads no gate's words: no gate notice is owed")
	_, shaped := ShapedFamily(ctx)
	require.False(t, shaped, "an executor proposes nothing")

	// Its refusal names no project, so an unlisted project and a missing one
	// read alike.
	require.Equal(t, v.Refusal("example-tracker").Error(), v.Refusal("example-nowhere").Error())
	require.Contains(t, v.Refusal("example-tracker").Error(), "control list")

	// A locked project is never controlled while it stays locked.
	locked, ok := p.WithConsoleLocks([]string{"example-ledger"}).PeerView(503)
	require.True(t, ok)
	require.False(t, locked.Controls("example-ledger"))
	require.Equal(t, []string{"example-co-app"}, locked.Controlled())
	require.True(t, locked.ExecutorControl(), "the tools it is offered do not change with a lock")

	plain, ok := p.PeerView(504)
	require.True(t, ok)
	require.False(t, plain.ExecutorControl())
	require.Nil(t, plain.Controlled())
	require.False(t, plain.Controls("example-ledger"))
	require.NotContains(t, plain.Refusal("example-ledger").Error(), "control list")
}

// The executor's control list is its own: a restricted account -- bare, or
// family-shaped with a control list of its own -- and the owner never
// control a project through it.
func TestExecutor_ControlIsNoOtherPrincipals(t *testing.T) {
	p := ecPolicy(t)
	bare, ok := p.PeerView(502)
	require.True(t, ok)
	bare = bare.WithReachStates(ReachStates{Open: []string{"example-tracker"}, Fenced: []string{"example-ledger", "example-co-app"}})
	require.False(t, bare.Controls("example-ledger"))
	require.False(t, bare.Controls("example-co-app"))
	require.Nil(t, bare.Controlled())
	require.False(t, bare.ExecutorControl())
	require.False(t, p.OwnerView().Controls("example-ledger"))
	require.False(t, p.OwnerView().ExecutorControl())

	fam, err := New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: "_example_dispatcher", Family: "example-co", Control: []string{"example-co-vault"}},
	}}, exResolver)
	require.NoError(t, err)
	fam, err = fam.WithExecutors([]config.WarrantExecutor{{Account: "_example_executor", Name: "example-dispatch",
		Catalogs: []string{"example-dispatch"}, Control: []string{"example-ledger"}}}, exResolver)
	require.NoError(t, err)
	d, ok := fam.PeerChainView(502, []ProcessToken{{PID: 10, Version: 100, Boot: "b"}})
	require.True(t, ok)
	d = d.WithReachStates(ReachStates{Fenced: []string{"example-ledger", "example-co-vault", "example-co-app"},
		Topology: Topology{Members: map[string]FencePath{
			"example-co-app":   {Family: "example-co"},
			"example-co-vault": {Family: "example-co", Compartment: true},
		}}, FamilyFences: true})
	require.True(t, d.Controls("example-co-vault"), "its own control list is FF3's")
	require.False(t, d.Controls("example-ledger"), "never the executor's")
	require.False(t, d.ExecutorControl())
}

// R5: a requested warrant reaches its executor before a signature when the
// conversation's label is cleared into executor:<name> for kind warrant, the
// executor's cleared_for read as standing flows into it.
func TestGrants_ClearsExecutor(t *testing.T) {
	topo := Topology{Members: map[string]FencePath{
		"example-co-app":   {Family: "example-co"},
		"example-co-web":   {Family: "example-co"},
		"example-co-vault": {Family: "example-co", Compartment: true},
	}}
	const exec = "example-dispatch"
	require.Equal(t, "executor:example-dispatch", ExecutorDestination(exec))
	for _, tc := range []struct {
		name       string
		held       []string
		clearedFor []string
		want       bool
	}{
		{"nothing fenced held, nothing listed", nil, nil, true},
		{"nothing fenced held, a project listed", nil, []string{"example-ledger"}, true},
		{"a fenced project, listed", []string{"example-ledger"}, []string{"example-ledger"}, true},
		{"a fenced project, not listed", []string{"example-ledger"}, []string{"example-archive"}, false},
		{"a fenced project, nothing listed", []string{"example-ledger"}, nil, false},
		{"two fenced projects, one listed", []string{"example-ledger", "example-archive"}, []string{"example-ledger"}, false},
		{"a plain member, its family listed", []string{"example-co-app"}, []string{"family:example-co"}, true},
		{"a plain member, only its slug listed", []string{"example-co-app"}, []string{"example-co-app"}, false},
		{"two plain members, their family listed", []string{"example-co-app", "example-co-web"}, []string{"family:example-co"}, true},
		{"a plain member, another family listed", []string{"example-co-app"}, []string{"family:example-other"}, false},
		{"a compartment, its slug and family listed", []string{"example-co-vault"}, []string{"example-co-vault", "family:example-co"}, true},
		{"a compartment, its family alone listed", []string{"example-co-vault"}, []string{"family:example-co"}, false},
		{"a compartment, its slug alone listed", []string{"example-co-vault"}, []string{"example-co-vault"}, false},
	} {
		g := HeldGrants(tc.held, topo)
		require.True(t, g.Judged(), tc.name)
		require.Equal(t, tc.want, g.ClearsExecutor(exec, tc.clearedFor), tc.name)
	}

	// Another executor's destination is not this one's, a name that is no
	// executor's clears nothing, and a state no conversation was judged into
	// clears nothing either (fail closed).
	g := HeldGrants([]string{"example-ledger"}, topo)
	require.True(t, g.ClearsExecutor(exec, []string{"example-ledger"}))
	require.False(t, g.ClearsExecutor("Example Dispatch", []string{"example-ledger"}))
	require.False(t, Grants{}.ClearsExecutor(exec, nil))

	// A conversation's own approved flow into a fenced project clears nothing
	// into the executor, and the store's standing flows into projects neither.
	topo.Flows = []StandingFlow{{ID: "f1", Family: "example-co", To: "example-ledger", Kinds: []string{FlowKindWarrant, FlowKindTask}}}
	fam := HeldGrants([]string{"example-co-app"}, topo)
	require.False(t, fam.ClearsExecutor(exec, []string{"example-ledger"}))
	require.True(t, fam.ClearsExecutor(exec, []string{"family:example-co"}))
	require.Len(t, fam.Topology().Flows, 1, "the cleared_for flows are read, never kept")

	// WithHeld adds what a judged conversation holds besides, normalized.
	held := HeldGrants(nil, topo).WithHeld("example-co-web")
	require.Equal(t, []string{"family:example-co"}, held.Label())
	require.Equal(t, Grants{}, Grants{}.WithHeld("example-ledger"), "a state not judged comes back unchanged")
}
