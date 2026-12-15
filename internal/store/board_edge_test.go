package store

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
)

// What each class lets through, and the meet a channel post takes (E21):
// free and control is control; control and status is nothing.
func TestBoardClass_AllowsAndMeet(t *testing.T) {
	types := []BoardMessageType{BoardText, BoardControl, BoardStatus}
	for _, tc := range []struct {
		class BoardClass
		lets  []BoardMessageType
	}{
		{BoardClassFree, types},
		{BoardClassTyped, []BoardMessageType{BoardControl, BoardStatus}},
		{BoardClassControl, []BoardMessageType{BoardControl}},
		{BoardClassStatus, []BoardMessageType{BoardStatus}},
		{BoardClassNone, nil},
	} {
		for _, typ := range types {
			require.Equal(t, slices.Contains(tc.lets, typ), tc.class.Allows(typ), "%s lets %s", tc.class, typ)
		}
		require.False(t, tc.class.Allows(BoardMessageType("other")))
	}
	for _, tc := range []struct{ a, b, want BoardClass }{
		{BoardClassFree, BoardClassFree, BoardClassFree},
		{BoardClassFree, BoardClassTyped, BoardClassTyped},
		{BoardClassFree, BoardClassControl, BoardClassControl},
		{BoardClassTyped, BoardClassStatus, BoardClassStatus},
		{BoardClassControl, BoardClassStatus, BoardClassNone},
		{BoardClassStatus, BoardClassNone, BoardClassNone},
		{BoardClassControl, BoardClassControl, BoardClassControl},
	} {
		require.Equal(t, tc.want, tc.a.Meet(tc.b), "%s meet %s", tc.a, tc.b)
		require.Equal(t, tc.want, tc.b.Meet(tc.a), "the meet is symmetric")
	}
}

// holding is a judged conversation holding label, judged through the
// fixture's topology.
func holding(t *testing.T, ctx context.Context, label ...string) access.Grants {
	t.Helper()
	return holdingIn(t, ctx, nil, label...)
}

func holdingIn(t *testing.T, ctx context.Context, topo *access.Topology, label ...string) access.Grants {
	t.Helper()
	c := access.Conversation{Key: "claude-code/example", Label: label}
	if topo != nil {
		c.Topology = *topo
	}
	return access.JudgeRecorded(ffNow, c)
}

// Free text needs the recipient's home cleared for everything every holder
// holds: the sender's conversation, and the request's own when a post acts
// for another conversation's session. One that is not cleared narrows the
// edge to typed messages and says why.
func TestBoardEdge_EveryHeldClearanceMustClear(t *testing.T) {
	ctx := context.Background()
	db := ffDB(t)
	topo, err := FenceTopology(ctx, db)
	require.NoError(t, err)
	clean := holdingIn(t, ctx, &topo, ffCoA)
	dirty := holdingIn(t, ctx, &topo, ffConf)

	e, err := BoardEdge(ctx, db, ffCoA, ffCoB, BoardLeg{})
	require.NoError(t, err)
	require.Equal(t, BoardEdgeResult{Class: BoardClassFree, Relation: RelationSameUnit}, e, "nothing held, nothing narrows")
	e, err = BoardEdge(ctx, db, ffCoA, ffCoB, BoardLeg{}, clean)
	require.NoError(t, err)
	require.Equal(t, BoardClassFree, e.Class)
	for _, held := range [][]access.Grants{{dirty}, {clean, dirty}, {dirty, clean}} {
		e, err = BoardEdge(ctx, db, ffCoA, ffCoB, BoardLeg{}, held...)
		require.NoError(t, err)
		require.Equal(t, BoardEdgeResult{Class: BoardClassTyped, Why: BoardWhyHeld, Relation: RelationSameUnit}, e)
	}
	// The relation's own narrowing comes first: no clearance widens it.
	e, err = BoardEdge(ctx, db, ffCoA, ffVault, BoardLeg{}, clean)
	require.NoError(t, err)
	require.Equal(t, BoardEdgeResult{Class: BoardClassControl, Why: BoardWhyCompartment, Relation: RelationIntoCompartment}, e)
	e, err = BoardEdge(ctx, db, ffOpen, ffOpen2, BoardLeg{}, holding(t, ctx))
	require.NoError(t, err)
	require.Equal(t, BoardClassFree, e.Class, "two open projects, nothing held")
}

// A standing flow of kind board opens an edge out of a family both ways, and
// the far side's own fence still holds: a compartment of another family takes
// control messages in and lets status messages out, and a sealed side takes
// typed messages only. A flow of other kinds opens nothing, and nothing goes
// from a compartment along its family's flow.
func TestBoardEdge_FlowsKeepTheFarSidesFence(t *testing.T) {
	ctx := context.Background()
	db := ffDB(t)
	ffApply(t, db, FamilyChange{Kind: FamilyChangeFlowAdd, Family: ffLab, Project: ffVault, Kinds: []string{access.FlowKindBoard}})
	ffApply(t, db, FamilyChange{Kind: FamilyChangeFlowAdd, Family: ffLab, Project: ffOpen2, Kinds: []string{access.FlowKindBoard}})
	ffApply(t, db, FamilyChange{Kind: FamilyChangeFlowAdd, Family: ffCo, Project: ffOpen2, Kinds: []string{access.FlowKindBoard}})
	for _, tc := range []struct {
		from, to string
		class    BoardClass
		why      BoardWhy
	}{
		{ffLabA, ffVault, BoardClassControl, BoardWhyCompartment},
		{ffVault, ffLabB, BoardClassStatus, BoardWhyCompartment},
		{ffLabA, ffOpen2, BoardClassTyped, BoardWhySealed}, // example-lab is a sealed family
		{ffOpen2, ffLabB, BoardClassTyped, BoardWhySealed},
		{ffCoA, ffOpen2, BoardClassFree, BoardWhyFree},
		{ffOpen2, ffCoB, BoardClassFree, BoardWhyFree},
		{ffCoA, ffOpen, BoardClassNone, BoardWhyFence}, // that flow carries tasks only
		{ffVault, ffOpen2, BoardClassNone, BoardWhyFence},
		{ffSafe, ffOpen2, BoardClassNone, BoardWhyFence},
		{ffOtherA, ffOpen2, BoardClassNone, BoardWhyFence},
	} {
		e, err := BoardEdge(ctx, db, tc.from, tc.to, BoardLeg{})
		require.NoError(t, err)
		require.Equal(t, tc.class, e.Class, "%s -> %s", tc.from, tc.to)
		require.Equal(t, tc.why, e.Why, "%s -> %s", tc.from, tc.to)
		require.Equal(t, RelationOutside, e.Relation)
	}
}

// A sender's position, for a message's record.
func TestBoardPosition(t *testing.T) {
	ctx := context.Background()
	db := ffDB(t)
	topo, err := FenceTopology(ctx, db)
	require.NoError(t, err)
	for _, tc := range []struct {
		home string
		held []access.Grants
		want string
	}{
		{"", nil, "open"},
		{ffOpen, []access.Grants{holding(t, ctx)}, "open"},
		{ffCoA, []access.Grants{holdingIn(t, ctx, &topo, ffCoA)}, "plain:" + ffCo},
		{ffVault, []access.Grants{holdingIn(t, ctx, &topo, ffVault)}, "compartment:" + ffVault},
		{ffSeal, nil, "standalone:" + ffSeal},
		{ffOpen, []access.Grants{holding(t, ctx, ffConf)}, "mixed"},
		{ffCoA, []access.Grants{holdingIn(t, ctx, &topo, ffCoA, ffVault)}, "mixed"},
	} {
		got, err := BoardPosition(ctx, db, tc.home, tc.held...)
		require.NoError(t, err)
		require.Equal(t, tc.want, got, "%s holding %v", tc.home, tc.held)
	}
}

// board_direct's unit (plan dispatcher-hub, DA-T5, with the DA-T7a B2 fix):
// both homes plain members of one fenced family, that family one of the two
// accounts' board_direct families, and each account's own rule reaching both
// homes, whichever side set board_direct. Every other pair -- a compartment,
// another family, an open project, the global scope or no session at all --
// is outside it.
func TestBoardDirectUnit_BothAccountsReachBothHomes(t *testing.T) {
	db := ffDB(t)
	uids := map[string]uint32{"owner": 501, "_example_hub": 560, "_example_member": 561, "_example_narrow": 562,
		"_example_lab": 563}
	pol, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: "_example_hub", Family: ffCo, BoardDirect: true},
		{Account: "_example_member", Family: ffCo},
		{Account: "_example_narrow", Family: ffCo, Exclude: []string{ffCoB}},
		{Account: "_example_lab", Family: ffLab, BoardDirect: true},
	}}, func(name string) (access.Account, error) {
		if uid, ok := uids[name]; ok {
			return access.Account{UID: uid, Name: name}, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	})
	require.NoError(t, err)
	ctx := access.WithView(context.Background(), pol.OwnerView())
	const hub, member, narrow, lab, owner = "_example_hub", "_example_member", "_example_narrow", "_example_lab", ""
	for _, tc := range []struct {
		name     string
		from, to BoardDirectSide
		want     bool
	}{
		{"hub to the owner's", BoardDirectSide{ffCoA, hub}, BoardDirectSide{ffCoB, owner}, true},
		{"the owner's to the hub", BoardDirectSide{ffCoB, owner}, BoardDirectSide{ffCoA, hub}, true},
		{"a member to the hub", BoardDirectSide{ffCoA, member}, BoardDirectSide{ffCoB, hub}, true},
		{"one member", BoardDirectSide{ffCoA, hub}, BoardDirectSide{ffCoA, owner}, true},
		{"nobody opted in", BoardDirectSide{ffCoA, owner}, BoardDirectSide{ffCoB, member}, false},
		{"the recipient excludes the sender's home", BoardDirectSide{ffCoB, hub}, BoardDirectSide{ffCoA, narrow}, false},
		{"the sender excludes the recipient's home", BoardDirectSide{ffCoA, narrow}, BoardDirectSide{ffCoB, hub}, false},
		{"both in a home neither excludes", BoardDirectSide{ffCoA, narrow}, BoardDirectSide{ffCoA, hub}, true},
		{"a compartment", BoardDirectSide{ffCoA, hub}, BoardDirectSide{ffVault, owner}, false},
		{"an open project", BoardDirectSide{ffCoA, hub}, BoardDirectSide{ffOpen, owner}, false},
		{"the global scope", BoardDirectSide{ffCoA, hub}, BoardDirectSide{"", owner}, false},
		{"another family", BoardDirectSide{ffCoA, hub}, BoardDirectSide{ffOtherA, owner}, false},
		{"two families", BoardDirectSide{ffCoA, hub}, BoardDirectSide{ffLabA, lab}, false},
		{"the other family's own board_direct", BoardDirectSide{ffLabA, lab}, BoardDirectSide{ffLabB, owner}, true},
		{"a member of another family's entry", BoardDirectSide{ffLabA, lab}, BoardDirectSide{ffLabB, member}, false},
	} {
		got, err := BoardDirectUnit(ctx, db, tc.from, tc.to)
		require.NoError(t, err, tc.name)
		require.Equal(t, tc.want, got, tc.name)
	}
	// With no policy, nobody's board_direct is set.
	got, err := BoardDirectUnit(context.Background(), db, BoardDirectSide{ffCoA, hub}, BoardDirectSide{ffCoB, owner})
	require.NoError(t, err)
	require.False(t, got)
}
