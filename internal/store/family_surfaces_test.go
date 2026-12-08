package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// Family fences at the surfaces (plan family-fences-board-warrants, FF4): the
// store's halves of FF1's leak inventory, over the matrix fixture (ffDB).

// TestFamilyFence_HarvestStaysInHome is row 11: where a conversation's own
// record goes (RecordDestinationOf) reads the fences on Outer and counts them
// by unit. A compartment home keeps its own record; a plain home keeps it at
// home, where its family's plain members share it; links into two plain
// members of one family are one unit, so the record follows the newest of
// them, while a plain member and its compartment are two units, and the
// record goes nowhere rather than carry the compartment's content out.
func TestFamilyFence_HarvestStaysInHome(t *testing.T) {
	tests := []struct {
		name    string
		ambient string
		links   []string // oldest first
		kind    RecordDestKind
		link    int
		fenced  []string
	}{
		{name: "a plain home keeps its record", ambient: ffCoA,
			kind: RecordDestAmbient, fenced: []string{ffCoA}},
		{name: "a compartment home keeps its record", ambient: ffVault,
			kind: RecordDestAmbient, fenced: []string{ffVault}},
		{name: "a compartment home bound to a plain sibling keeps its record", ambient: ffVault,
			links: []string{ffCoA}, kind: RecordDestAmbient, fenced: []string{ffCoA, ffVault}},
		{name: "a plain home bound to its compartment keeps its record", ambient: ffCoA,
			links: []string{ffVault}, kind: RecordDestAmbient, fenced: []string{ffCoA, ffVault}},
		{name: "an open home bound to two plain members of one family: one unit, the newest", ambient: ffOpen,
			links: []string{ffCoA, ffCoB}, kind: RecordDestLink, link: 1, fenced: []string{ffCoA, ffCoB}},
		{name: "an open home bound to a plain member and its compartment: two units, nowhere", ambient: ffOpen,
			links: []string{ffCoA, ffVault}, kind: RecordDestWithheld, fenced: []string{ffCoA, ffVault}},
		{name: "an open home bound to a compartment: the compartment", ambient: ffOpen,
			links: []string{ffSafe}, kind: RecordDestLink, link: 0, fenced: []string{ffSafe}},
		{name: "an open home bound to members of two families: nowhere", ambient: ffOpen,
			links: []string{ffCoA, ffOtherA}, kind: RecordDestWithheld, fenced: []string{ffCoA, ffOtherA}},
		{name: "an open home bound to a plain member of a sealed family, then back to open", ambient: ffOpen,
			links: []string{ffLabA, ffOpen2}, kind: RecordDestLink, link: 0, fenced: []string{ffLabA}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := ffDB(t)
			ctx := context.Background()
			base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
			const ext = "conv-ff4"
			linkSession(t, db, "01AMB", tc.ambient, true, "claude-code", ext, core.SessionActive, base)
			ids := make([]string, len(tc.links))
			for i, p := range tc.links {
				ids[i] = "01LNK" + string(rune('A'+i))
				linkSession(t, db, ids[i], p, false, "claude-code", ext, core.SessionActive, base.Add(time.Duration(i+1)*time.Minute))
			}
			d, err := RecordDestinationOf(ctx, db, "claude-code", ext)
			require.NoError(t, err)
			require.Equal(t, tc.kind, d.Kind)
			require.Equal(t, tc.fenced, d.Fenced)
			if tc.kind == RecordDestLink {
				require.Equal(t, ids[tc.link], d.Session.ID)
			} else {
				require.Empty(t, d.Session.ID)
			}
			if home, ok := d.Home(); ok {
				require.Equal(t, tc.ambient, home)
			}
		})
	}
}

// RelocationReleases (row 7b's store half): a move out of a compartment, or
// out of a fenced family, is a release; a move inside one unit, into a
// compartment from its family, or between projects outside every family is
// not.
func TestRelocationReleases(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		{ffCoA, ffCoB, false},     // one unit
		{ffCoA, ffVault, false},   // into the family's compartment
		{ffVault, ffCoA, true},    // out of a compartment
		{ffVault, ffSafe, true},   // compartment to compartment
		{ffVault, ffVault, false}, // nowhere
		{ffCoA, ffOpen, true},     // out of the family
		{ffCoA, "", true},         // into the global scope
		{ffCoA, ffOtherA, true},   // into another family
		{ffLabA, ffLabB, false},   // one unit of a sealed family
		{ffOpen, ffCoA, false},    // into the family from outside
		{ffConf, ffOpen, false},   // standalone: the matrix judges it as before
		{"", ffOpen, false},
	} {
		got, err := RelocationReleases(ctx, db, tc.from, tc.to)
		require.NoError(t, err)
		require.Equal(t, tc.want, got, "%q -> %q", tc.from, tc.to)
	}
}

// TestFamilyFence_StampsOnlyAcrossTheFamilyEdge is row 15, judged over the
// clearance the store loads: a write inside one family carries no stamp (the
// family rule clears it, no approval names it), a write a standing flow
// carries out of the family names the family's label and the flow, and the
// index reads the flow back as its Via. Stamps name labels and approvals,
// never content.
func TestFamilyFence_StampsOnlyAcrossTheFamilyEdge(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	topo, err := FenceTopology(ctx, db)
	require.NoError(t, err)
	now := time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC)
	// A conversation homed in a plain member: its label is the family's.
	g := access.JudgeRecorded(now, access.Conversation{Key: "claude-code/conv-ff4", Home: ffCoA, HomeKnown: true, Label: []string{ffCoA}, Topology: topo})
	require.Equal(t, []string{access.FamilyLabel(ffCo)}, g.Label())

	for _, inside := range []string{ffCoA, ffCoB, ffVault, ffSafe} {
		require.Empty(t, StampsOfGrants(g, inside), "a write inside the family carries no stamp: %s", inside)
	}
	require.True(t, g.ClearedKind(ffOpen, access.FlowKindTask), "the standing flow carries tasks into %s", ffOpen)
	stamps := StampsOfGrants(g, ffOpen)
	require.Len(t, stamps, 1)
	flows, err := FamilyFlows(ctx, db, ffCo)
	require.NoError(t, err)
	var flowID string
	for _, f := range flows {
		if f.To == ffOpen {
			flowID = f.ID
		}
	}
	require.NotEmpty(t, flowID)
	require.Equal(t, core.Stamp{Project: access.FamilyLabel(ffCo), Via: core.StampViaFlow, Ref: flowID}, stamps[0])
	require.Equal(t, core.StampViaFlow, access.ViaStandingFlow, "access and core name a standing flow's stamp alike")

	// The index keeps it, and reads the flow back as what cleared it.
	require.NoError(t, StampWorkItem(ctx, db, core.ItemKindTask, "01TASKFLOW", ffOpen, stamps, now))
	got, err := ProvenanceForItems(ctx, db, core.ItemKindTask, []string{"01TASKFLOW"})
	require.NoError(t, err)
	require.Equal(t, []core.Stamp{{Project: access.FamilyLabel(ffCo), Via: core.StampViaFlow, Ref: flowID}}, got["01TASKFLOW"])
	require.Contains(t, got["01TASKFLOW"][0].Label(), "family:"+ffCo+" (flow ")
}
