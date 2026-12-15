package access

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

// board_direct judges both sessions' accounts by their own rules (plan
// dispatcher-hub, DA-T7a B2): an account reaches a pair of its family's plain
// members only when its entry is that family's and excludes neither and
// neither is locked, found by its session label on this machine or a relay's
// computer. Generic names only.

const bdrHubUID = 640 // the relay's family-shaped hub, uid on example-laptop

func bdrPolicy(t *testing.T) *Policy {
	t.Helper()
	p, err := New(config.PeerAuth{
		Enabled: true, Owner: "owner", ForceLocked: []string{frLocked},
		Restricted: []config.RestrictedAccount{
			{Account: "_example_agent", Family: frFamily, Exclude: []string{frWeb}, BoardDirect: true},
			{Account: "_example_dispatch", Family: frFamily},
			{Account: "_example_bare"},
			{Account: "_example_excl", Exclude: []string{frOpen}},
			{Account: "_example_desk", Only: []string{frApp}},
		},
		Relays: map[string]config.PeerRelay{rrLaptop: {OwnerUID: judgeRelayUID, Restricted: map[string]config.RelayRestricted{
			"hub": {UID: bdrHubUID, Family: frFamily, BoardDirect: true},
		}}},
	}, frResolve)
	require.NoError(t, err)
	return p
}

func TestAccountReachesPlainMembers(t *testing.T) {
	p := bdrPolicy(t)
	ctx := WithView(context.Background(), p.OwnerView())
	relayHub := RelayAccountLabel("hub", rrLaptop)
	for _, tc := range []struct {
		name, account, family string
		projects              []string
		want                  bool
	}{
		{"the owner's account", "", frFamily, []string{frApp, frWeb, frLocked}, true},
		{"a family entry that excludes nothing", "_example_dispatch", frFamily, []string{frApp, frWeb}, true},
		{"one it does not exclude", "_example_agent", frFamily, []string{frApp}, true},
		{"one it excludes", "_example_agent", frFamily, []string{frApp, frWeb}, false},
		{"a locked member", "_example_dispatch", frFamily, []string{frApp, frLocked}, false},
		{"another family", "_example_dispatch", "example-lab", []string{frApp}, false},
		{"no family", "_example_dispatch", "", []string{frApp}, false},
		{"the global scope", "_example_dispatch", frFamily, []string{""}, false},
		{"a plain entry", "_example_bare", frFamily, []string{frApp}, false},
		{"an exclude entry", "_example_excl", frFamily, []string{frApp}, false},
		{"an only entry that names the member", "_example_desk", frFamily, []string{frApp}, false},
		{"an account the policy does not list", "_example_nobody", frFamily, []string{frApp}, false},
		{"a relay's family entry, by its label", relayHub, frFamily, []string{frApp, frWeb}, true},
		{"a relay account's bare name", "hub", frFamily, []string{frApp}, false},
	} {
		require.Equal(t, tc.want, AccountReachesPlainMembers(ctx, tc.account, tc.family, tc.projects...), tc.name)
	}

	fam, ok := AccountBoardDirectFamily(ctx, relayHub)
	require.True(t, ok, "a relay account's board_direct is found by its label")
	require.Equal(t, frFamily, fam)

	// An account serve disabled reaches nothing, here or on a relay.
	disabled := WithView(context.Background(),
		p.WithDisabled([]uint32{frAccounts["_example_dispatch"].UID}).WithRelayDisabled(rrLaptop, []uint32{bdrHubUID}).OwnerView())
	require.False(t, AccountReachesPlainMembers(disabled, "_example_dispatch", frFamily, frApp))
	require.False(t, AccountReachesPlainMembers(disabled, relayHub, frFamily, frApp))
	_, ok = AccountBoardDirectFamily(disabled, relayHub)
	require.False(t, ok)

	// With no policy, only the owner's account reaches anything.
	require.True(t, AccountReachesPlainMembers(context.Background(), "", frFamily, frApp))
	require.False(t, AccountReachesPlainMembers(context.Background(), "_example_dispatch", frFamily, frApp))
}
