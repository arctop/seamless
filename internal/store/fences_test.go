package store

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// Family fences (plan family-fences-board-warrants, FF2): the topology, the
// extended matrix, and the families the fixture below builds through the real
// preview-and-apply path.

var ffNow = time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)

// The fixture's projects. example-co is a confidential family with two plain
// members and a compartment of each level; example-lab a sealed family;
// example-other a second confidential family; the rest stand alone.
const (
	ffOpen   = "example-open"
	ffOpen2  = "example-open2"
	ffConf   = "example-conf"
	ffSeal   = "example-seal"
	ffCoA    = "example-co-app"
	ffCoB    = "example-co-web"
	ffVault  = "example-co-vault" // confidential compartment of example-co
	ffSafe   = "example-co-safe"  // sealed compartment of example-co
	ffLabA   = "example-lab-a"
	ffLabB   = "example-lab-b"
	ffOtherA = "example-other-a"

	ffCo    = "example-co"
	ffLab   = "example-lab"
	ffOther = "example-other"
)

var ffProjects = map[string]core.Isolation{
	ffOpen: core.IsolationOpen, ffOpen2: core.IsolationOpen, ffConf: core.IsolationConfidential,
	ffSeal: core.IsolationSealed, ffCoA: core.IsolationOpen, ffCoB: core.IsolationOpen,
	ffVault: core.IsolationConfidential, ffSafe: core.IsolationSealed, ffLabA: core.IsolationOpen,
	ffLabB: core.IsolationOpen, ffOtherA: core.IsolationOpen,
}

// ffRegister registers projects with their own isolation.
func ffRegister(t *testing.T, db *sql.DB, projects map[string]core.Isolation) {
	t.Helper()
	for slug, state := range projects {
		require.NoError(t, CreateProject(context.Background(), db, core.Project{ID: "01" + slug, Slug: slug, Name: slug,
			Isolation: state, CreatedAt: ffNow, UpdatedAt: ffNow}))
	}
}

// ffApply previews change and applies it as the owner confirms it.
func ffApply(t *testing.T, db *sql.DB, change FamilyChange) FamilyChangeRecord {
	t.Helper()
	ctx := context.Background()
	p, err := PreviewFamilyChange(ctx, db, change, ffNow)
	require.NoError(t, err)
	rec, err := ApplyFamilyChange(ctx, db, change, FamilyDecision{Hash: p.Hash, Proof: FamilyProofConfirm,
		DecidedBy: FamilyDecidedByOwner}, ffNow)
	require.NoError(t, err)
	return rec
}

// ffDB is the fixture: the projects, three fenced families and the standing
// flows the matrix's flow column reads.
func ffDB(t *testing.T) *sql.DB {
	t.Helper()
	db := openTestDB(t)
	ffRegister(t, db, ffProjects)
	ffApply(t, db, FamilyChange{Kind: FamilyChangeFence, Family: ffCo, Level: core.IsolationConfidential,
		Members: []string{ffCoA, ffCoB, ffVault, ffSafe}})
	ffApply(t, db, FamilyChange{Kind: FamilyChangeFence, Family: ffLab, Level: core.IsolationSealed,
		Members: []string{ffLabA, ffLabB}})
	ffApply(t, db, FamilyChange{Kind: FamilyChangeFence, Family: ffOther, Level: core.IsolationConfidential,
		Members: []string{ffOtherA}})
	for _, f := range []struct {
		family, to string
		kinds      []string
	}{
		{ffCo, ffOpen, []string{access.FlowKindTask}},
		{ffCo, ffConf, []string{access.FlowKindNote, access.FlowKindTask}},
		{ffCo, ffSeal, []string{access.FlowKindTask}},
		{ffCo, ffOtherA, []string{access.FlowKindNote}},
		{ffLab, ffOpen, []string{access.FlowKindTask}},
	} {
		ffApply(t, db, FamilyChange{Kind: FamilyChangeFlowAdd, Family: f.family, Project: f.to, Kinds: f.kinds})
	}
	return db
}

// TestFamilyFenceMatrix is the family matrix (FF1 section 6): callers and
// targets from {global, open, standalone confidential, standalone sealed,
// plain member of a confidential family, plain member of a sealed family,
// confidential compartment, sealed compartment, plain member of another
// family}, times read, write, and write of a kind a standing flow carries
// (task). No request carries a grant or a conversation here: the grants and
// the clearance have their own tests.
func TestFamilyFenceMatrix(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()

	// The parties, in matrix order.
	parties := []string{"", ffOpen, ffConf, ffSeal, ffCoA, ffLabA, ffVault, ffSafe, ffOtherA}
	names := []string{"global", "open", "confidential", "sealed", "plain-confidential-family", "plain-sealed-family",
		"confidential-compartment", "sealed-compartment", "plain-other-family"}
	// Rows are callers, columns targets, in parties' order. 1 allows, 0 refuses.
	read := []string{
		"110000000", // global: reads itself and open; every fence holds outsiders out
		"110000000", // open
		"111000000", // confidential: reads in (global, open), not out
		"000100000", // sealed: itself alone
		"110010000", // plain member of a confidential family: reads in, and its unit; its compartments stay closed
		"000001000", // plain member of a sealed family: its unit alone
		"110010100", // confidential compartment: reads in, and its family's plain members
		"000000010", // sealed compartment: itself alone
		"110000001", // plain member of another family
	}
	write := []string{
		"111010101", // global: confidential (projects, families' plain members, compartments) stays writable
		"111010101", // open
		"001000000", // confidential: itself alone
		"000100000", // sealed
		"000010100", // plain confidential member: itself and its confidential compartment, never the sealed one
		"000001000", // plain sealed member
		"000000100", // confidential compartment: itself alone
		"000000010", // sealed compartment
		"000000001", // plain member of another family
	}
	// A task: example-co's standing flows carry it into example-open and
	// example-conf (example-seal's flow still meets the sealed inbound fence,
	// and example-other-a's carries notes only); example-lab's into
	// example-open.
	writeTask := []string{
		"111010101",
		"111010101",
		"001000000",
		"000100000",
		"011010100",
		"010001000",
		"000000100",
		"000000010",
		"000000001",
	}
	for i, caller := range parties {
		for j, target := range parties {
			name := names[i] + "->" + names[j]
			t.Run(name, func(t *testing.T) {
				gotRead, err := CanRead(ctx, db, caller, target)
				require.NoError(t, err)
				require.Equal(t, read[i][j] == '1', gotRead, "CanRead(%s)", name)

				gotWrite, err := CanWrite(ctx, db, caller, target)
				require.NoError(t, err)
				require.Equal(t, write[i][j] == '1', gotWrite, "CanWrite(%s)", name)

				gotTask, err := CanWriteKind(ctx, db, caller, target, access.FlowKindTask)
				require.NoError(t, err)
				require.Equal(t, writeTask[i][j] == '1', gotTask, "CanWriteKind(%s, task)", name)
			})
		}
	}

	// One unit reads and writes itself; the compartment fence holds inside
	// the family both ways.
	for _, tt := range []struct {
		caller, target  string
		canRead, canWri bool
	}{
		{ffCoA, ffCoB, true, true},
		{ffCoB, ffCoA, true, true},
		{ffLabA, ffLabB, true, true},
		{ffCoA, ffSafe, false, false},
		{ffVault, ffSafe, false, false},
		{ffSafe, ffVault, false, false},
		{ffSafe, ffCoA, false, false},
	} {
		got, err := CanRead(ctx, db, tt.caller, tt.target)
		require.NoError(t, err)
		require.Equal(t, tt.canRead, got, "CanRead(%s->%s)", tt.caller, tt.target)
		got, err = CanWrite(ctx, db, tt.caller, tt.target)
		require.NoError(t, err)
		require.Equal(t, tt.canWri, got, "CanWrite(%s->%s)", tt.caller, tt.target)
	}

	// A flow carries only its kinds: notes reach example-other-a, tasks do not;
	// nothing carries a memory or a trial.
	for _, tt := range []struct {
		target, kind string
		want         bool
	}{
		{ffOtherA, access.FlowKindNote, true},
		{ffOtherA, access.FlowKindTask, false},
		{ffConf, access.FlowKindNote, true},
		{ffOpen, access.FlowKindNote, false},
		{ffOpen, core.ItemKindMemory, false},
		{ffOpen, core.ItemKindTrial, false},
		{"", access.FlowKindTask, false},
	} {
		got, err := CanWriteKind(ctx, db, ffCoA, tt.target, tt.kind)
		require.NoError(t, err)
		require.Equal(t, tt.want, got, "CanWriteKind(%s -> %s, %s)", ffCoA, tt.target, tt.kind)
	}
}

// Grants open what they opened before, judged by the level each side presents:
// a live grant reads a confidential compartment from a sibling, and a live
// read-and-write grant opens a confidential family's plain member outward from
// its home; nothing opens a sealed side.
func TestFamilyFenceMatrix_Grants(t *testing.T) {
	db := ffDB(t)
	exp := ffNow.Add(time.Hour)
	g := access.JudgeConversation(context.Background(), ffNow, access.Conversation{Key: "claude-code/conv", Home: ffCoA,
		Grants: []access.Grant{
			{ID: "g1", Project: ffVault, From: ffCoA, Conversation: "claude-code/conv", Expires: exp},
			{ID: "g2", Project: ffSafe, From: ffCoA, Conversation: "claude-code/conv", Expires: exp},
			{ID: "g3", Project: ffConf, From: ffCoA, Conversation: "claude-code/conv", Expires: exp, Write: true},
			{ID: "g4", Project: ffLabA, From: ffCoA, Conversation: "claude-code/conv", Expires: exp, Write: true},
		}})
	ctx := access.WithGrants(context.Background(), g)
	for _, tt := range []struct {
		name           string
		caller, target string
		read, write    bool
	}{
		{"sibling reads a confidential compartment by grant", ffCoA, ffVault, true, true},
		{"no grant opens a sealed compartment", ffCoA, ffSafe, false, false},
		{"a write grant reads, and opens the home's outbound fence", ffCoA, ffConf, true, true},
		{"no grant opens a sealed family", ffCoA, ffLabA, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := CanRead(ctx, db, tt.caller, tt.target)
			require.NoError(t, err)
			require.Equal(t, tt.read, got)
			got, err = CanWrite(ctx, db, tt.caller, tt.target)
			require.NoError(t, err)
			require.Equal(t, tt.write, got)
		})
	}
}

func TestFenceOf_PathsAndLevels(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	for _, tt := range []struct {
		slug string
		want Fence
	}{
		{"", Fence{Inner: core.IsolationOpen, Outer: core.IsolationOpen}},
		{"never-registered", Fence{Project: "never-registered", Inner: core.IsolationOpen, Outer: core.IsolationOpen}},
		{ffConf, Fence{Project: ffConf, Inner: core.IsolationConfidential, Outer: core.IsolationConfidential}},
		{ffCoA, Fence{Project: ffCoA, Family: ffCo, Inner: core.IsolationOpen, Outer: core.IsolationConfidential}},
		{ffVault, Fence{Project: ffVault, Family: ffCo, Compartment: true, Inner: core.IsolationConfidential,
			Outer: core.IsolationConfidential}},
		{ffSafe, Fence{Project: ffSafe, Family: ffCo, Compartment: true, Inner: core.IsolationSealed, Outer: core.IsolationSealed}},
		{ffLabA, Fence{Project: ffLabA, Family: ffLab, Inner: core.IsolationOpen, Outer: core.IsolationSealed}},
	} {
		got, err := FenceOf(ctx, db, tt.slug)
		require.NoError(t, err)
		require.Equal(t, tt.want, got, tt.slug)
		// IsolationOf is the level a project presents to the outside.
		iso, err := IsolationOf(ctx, db, tt.slug)
		require.NoError(t, err)
		require.Equal(t, tt.want.Outer, iso, tt.slug)
	}

	// A compartment presents the tighter of its own level and its family's.
	ffRegister(t, db, map[string]core.Isolation{"example-lab-vault": core.IsolationConfidential})
	ffApply(t, db, FamilyChange{Kind: FamilyChangeAttach, Family: ffLab, Project: "example-lab-vault", Own: core.IsolationConfidential})
	got, err := FenceOf(ctx, db, "example-lab-vault")
	require.NoError(t, err)
	require.Equal(t, core.IsolationConfidential, got.Inner)
	require.Equal(t, core.IsolationSealed, got.Outer)

	// Facing: Inner inside the family, Outer to everyone else.
	a, err := FenceOf(ctx, db, ffCoA)
	require.NoError(t, err)
	b, err := FenceOf(ctx, db, ffCoB)
	require.NoError(t, err)
	o, err := FenceOf(ctx, db, ffOpen)
	require.NoError(t, err)
	require.Equal(t, core.IsolationOpen, a.Facing(b))
	require.Equal(t, core.IsolationConfidential, a.Facing(o))
	require.True(t, a.SameUnit(b))
	require.Equal(t, access.FamilyLabel(ffCo), a.Unit())
	require.Equal(t, ffOpen, o.Unit())

	// IsolatedSlugs reads the Outer level: a plain member is fenced.
	fenced, err := IsolatedSlugs(ctx, db, []string{ffOpen, ffCoA, ffLabA})
	require.NoError(t, err)
	require.Equal(t, []ProjectIsolation{{Slug: ffCoA, State: core.IsolationConfidential}, {Slug: ffLabA, State: core.IsolationSealed}}, fenced)
}

func TestFenceRelation(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	for _, tt := range []struct {
		from, to string
		want     Relation
	}{
		{ffCoA, ffCoA, RelationSameUnit},
		{ffCoA, ffCoB, RelationSameUnit},
		{ffCoA, ffVault, RelationIntoCompartment},
		{ffVault, ffCoB, RelationOutOfCompartment},
		{ffVault, ffSafe, RelationCompartmentToCompartment},
		{ffCoA, ffLabA, RelationOutside},
		{ffCoA, ffOpen, RelationOutside},
		{ffVault, ffConf, RelationOutside},
		{"", ffOpen, RelationOutside},
		{ffOpen, ffOpen2, RelationOutside},
	} {
		got, err := FenceRelation(ctx, db, tt.from, tt.to)
		require.NoError(t, err)
		require.Equal(t, tt.want, got, "%s -> %s", tt.from, tt.to)
	}
}

// CanReadMeta is the one metadata class: CanRead, plus a caller in the same
// fenced family, whose members see the state of each other's items.
func TestCanReadMeta(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	for _, tt := range []struct {
		caller, target string
		want           bool
	}{
		{ffCoA, ffVault, true},
		{ffCoA, ffSafe, true},
		{ffSafe, ffCoA, true},
		{ffCoA, ffCoB, true},
		{ffCoA, ffLabA, false},
		{ffOpen, ffVault, false},
		{ffOpen, ffOpen2, true},
	} {
		got, err := CanReadMeta(ctx, db, tt.caller, tt.target)
		require.NoError(t, err)
		require.Equal(t, tt.want, got, "%s -> %s", tt.caller, tt.target)
	}
}

// A write's kind is its item's: the standing-flow kinds task and note are the
// item kinds of the same names.
func TestFlowKinds_AreItemKinds(t *testing.T) {
	require.Equal(t, core.ItemKindTask, access.FlowKindTask)
	require.Equal(t, core.ItemKindNote, access.FlowKindNote)
	require.NotContains(t, access.FlowKinds, core.ItemKindMemory)
	require.NotContains(t, access.FlowKinds, core.ItemKindTrial)
}

func TestStandingFlowCovers(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	for _, tt := range []struct {
		family, dest, kind string
		want               bool
	}{
		{ffCo, ffOpen, access.FlowKindTask, true},
		{ffCo, ffOpen, access.FlowKindNote, false},
		{ffCo, ffConf, access.FlowKindNote, true},
		{ffCo, ffOpen, "", false},
		{ffLab, ffConf, access.FlowKindTask, false},
		{"", ffOpen, access.FlowKindTask, false},
	} {
		got, err := StandingFlowCovers(ctx, db, tt.family, tt.dest, tt.kind)
		require.NoError(t, err)
		require.Equal(t, tt.want, got, "%s -> %s (%s)", tt.family, tt.dest, tt.kind)
	}
	topo, err := FenceTopology(ctx, db)
	require.NoError(t, err)
	require.Len(t, topo.Flows, 5)
	require.Equal(t, access.FencePath{Family: ffCo, Compartment: true}, topo.Members[ffVault])
	require.Equal(t, access.FencePath{Family: ffCo}, topo.Members[ffCoA])
	_, member := topo.PathOf(ffConf)
	require.False(t, member, "a standalone project is no member")
}
