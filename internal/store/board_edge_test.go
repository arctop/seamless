package store

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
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
