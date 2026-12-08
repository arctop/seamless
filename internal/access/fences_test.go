package access

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Family fences in the clearance rule (FF1 section 1.4 and 2.4): labels
// normalized through the topology, a family's members cleared for its label,
// and standing flows that carry only their kinds.

const (
	ffCo      = "example-co"
	ffCoApp   = "example-co-app"
	ffCoWeb   = "example-co-web"
	ffCoVault = "example-co-vault" // a compartment of example-co
	ffLabA    = "example-lab-a"    // plain member of example-lab
	ffOpen    = "example-open"
)

func ffTopology() Topology {
	return Topology{
		Members: map[string]FencePath{
			ffCoApp:   {Family: ffCo},
			ffCoWeb:   {Family: ffCo},
			ffCoVault: {Family: ffCo, Compartment: true},
			ffLabA:    {Family: "example-lab"},
		},
		Flows: []StandingFlow{{ID: "01FLOW", Family: ffCo, To: ffOpen, Kinds: []string{FlowKindTask}}},
	}
}

func TestFamilyLabel(t *testing.T) {
	require.Equal(t, "family:example-co", FamilyLabel(ffCo))
	name, ok := FamilyOfLabel("family:example-co")
	require.True(t, ok)
	require.Equal(t, ffCo, name)
	for _, entry := range []string{"example-co", "family:", ""} {
		_, ok := FamilyOfLabel(entry)
		require.False(t, ok, entry)
	}
}

func TestTopology_Normalize(t *testing.T) {
	topo := ffTopology()
	require.Equal(t, []string{"family:example-co"}, topo.LabelEntries(ffCoApp))
	require.Equal(t, []string{ffCoVault, "family:example-co"}, topo.LabelEntries(ffCoVault))
	require.Equal(t, []string{clFin}, topo.LabelEntries(clFin))
	require.Nil(t, topo.LabelEntries(""))
	require.Equal(t, []string{ffCoVault, clFin, "family:example-co", "family:example-lab"},
		topo.Normalize([]string{ffCoApp, ffCoWeb, ffCoVault, ffLabA, clFin, ""}))
	require.Equal(t, []string{ffCoApp, ffCoVault, ffCoWeb}, topo.FamilyMembers(ffCo))
	// The zero topology normalizes every label to itself.
	require.Equal(t, []string{ffCoApp, clFin}, Topology{}.Normalize([]string{clFin, ffCoApp}))
	require.True(t, Topology{}.Empty())
	require.False(t, topo.Empty())
}

func TestClearedKind_FamilyRules(t *testing.T) {
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	topo := ffTopology()
	type probe struct {
		dest, kind string
		want       bool
	}
	for _, tc := range []struct {
		name   string
		label  []string
		flows  []Flow
		probes []probe
	}{
		{"a plain member holds its family", []string{ffCoApp}, nil, []probe{
			{ffCoApp, "", true}, {ffCoWeb, "", true}, {ffCoVault, "", true},
			{ffOpen, "", false}, {ffOpen, FlowKindTask, true}, {ffOpen, FlowKindNote, false},
			{ffLabA, FlowKindTask, false}, {"", FlowKindTask, false},
		}},
		{"a compartment holds itself and its family", []string{ffCoVault}, nil, []probe{
			{ffCoVault, "", true}, {ffCoApp, "", false}, {ffOpen, FlowKindTask, false},
		}},
		{"a family and a standalone project need flows for each", []string{ffCoApp, clFin},
			[]Flow{{From: "family:example-co", To: clFin}}, []probe{
				{clFin, "", true}, {ffCoApp, "", false}, {ffOpen, FlowKindTask, false},
			}},
		{"an old flow from a member clears nothing for its family", []string{ffCoApp, clFin},
			[]Flow{{From: ffCoApp, To: clFin}}, []probe{
				{clFin, "", false},
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := JudgeConversation(context.Background(), now, Conversation{Key: clConvKey, Label: tc.label, Flows: tc.flows,
				Topology: topo})
			ctx := clCtx(g)
			for _, p := range tc.probes {
				require.Equal(t, p.want, WriteClearedKind(ctx, p.dest, p.kind), "WriteClearedKind(%q, %q)", p.dest, p.kind)
				if p.kind == "" {
					require.Equal(t, p.want, WriteCleared(ctx, p.dest), "WriteCleared(%q)", p.dest)
				}
			}
		})
	}

	// A project the label still names by its slug, now a plain member of the
	// destination's family, is cleared into the family (an attach releases it).
	g := Grants{judged: true, label: []string{ffCoApp}, topo: topo}
	require.True(t, g.Cleared(ffCoWeb))
	require.False(t, g.Cleared(ffOpen))
}

func TestGrants_FamilyLabelsInTheText(t *testing.T) {
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	g := JudgeConversation(context.Background(), now, Conversation{Key: clConvKey, Label: []string{ffCoApp},
		Topology: ffTopology()})
	require.Equal(t, []string{"family:example-co"}, g.Label())
	require.Equal(t, []string{ffCoApp, ffCoVault, ffCoWeb}, g.ClearedProjects())
	topo := g.Topology()
	topo.Members[ffOpen] = FencePath{Family: ffCo}
	require.NotContains(t, g.Topology().Members, ffOpen, "the judged state keeps its own copy")

	// A read grant of a plain member joins as its family, and the family's
	// label flows into the fenced home it was asked from.
	after := g.WithRead(ffLabA, clFin, true)
	require.Equal(t, []string{clFin, "family:example-co", "family:example-lab"}, after.Label())
	require.Contains(t, after.Flows(), Flow{From: "family:example-lab", To: clFin})
}

// JudgeRecorded keeps the grants the conversation's own rows hold -- by its
// key, its sessions or its processes -- and reads no View.
func TestJudgeRecorded(t *testing.T) {
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	exp := now.Add(time.Hour)
	rows := []Grant{
		{ID: "conv", Project: clFin, From: ffCoApp, Conversation: clConvKey, Expires: exp},
		{ID: "sess", Project: clLegal, From: ffCoApp, Session: "01S", Expires: exp},
		{ID: "proc", Project: clVault, From: ffCoApp, Process: "boot:1:2", Expires: exp},
		{ID: "other-proc", Project: clVault, From: ffCoApp, Process: "boot:9:9", Expires: exp},
		{ID: "other-conv", Project: clFin, From: ffCoApp, Conversation: "claude-code/other", Expires: exp},
		{ID: "ended", Project: clLegal, From: ffCoApp, Session: "01S", Expires: exp, Ended: true},
	}
	g := JudgeRecorded(now, Conversation{Key: clConvKey, Sessions: []string{"01S"}, Processes: []string{"boot:1:2"},
		Home: ffCoApp, HomeKnown: true, Grants: rows, Label: []string{ffCoApp}, Topology: ffTopology()})
	var live []string
	for _, l := range g.Live() {
		live = append(live, l.ID)
	}
	require.ElementsMatch(t, []string{"conv", "sess", "proc"}, live)
	require.Equal(t, []string{"family:example-co"}, g.Label())
	require.True(t, g.HomeKnown())

	// Under peer_auth a request's own judgment still keys on the View's chain:
	// the recorded processes are JudgeRecorded's alone.
	require.Empty(t, JudgeConversation(context.Background(), now, Conversation{Processes: []string{"boot:1:2"},
		Grants: rows}).Live(), "no key, no session: nothing held")
	require.False(t, JudgeRecorded(now, Conversation{Grants: rows}).Judged())
}

func TestStandingFlow_Covers(t *testing.T) {
	f := StandingFlow{Kinds: []string{FlowKindTask, FlowKindNote}}
	require.True(t, f.Covers(FlowKindTask))
	require.False(t, f.Covers(FlowKindBoard))
	require.False(t, f.Covers(""))
}
