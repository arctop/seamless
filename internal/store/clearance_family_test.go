package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// The clearance rule with family labels (FF1 section 1.4 and 2.4): the label
// is normalized through the topology at the request, a plain member is cleared
// for its family, a compartment for itself and its family, and nothing outside
// the family is cleared except through standing flows, for their kinds.
func TestConversationClearance_FamilyLabels(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	fam := access.FamilyLabel(ffCo)
	canWrite := func(ctx context.Context, caller, target, kind string) bool {
		t.Helper()
		ok, err := CanWriteKind(ctx, db, caller, target, kind)
		require.NoError(t, err)
		return ok
	}

	plain := crStart(t, db, ffCoA)
	pctx := plain.judged(ctx)
	g, _ := access.GrantsFrom(pctx)
	require.Equal(t, []string{fam}, g.Label(), "a plain member holds its family, not itself")
	require.Equal(t, []string{ffCoA, ffSafe, ffVault, ffCoB}, g.ClearedProjects(), "sorted by slug")
	for _, tt := range []struct {
		target, kind string
		want         bool
	}{
		{ffCoA, "", true},
		{ffCoB, "", true},
		{ffVault, "", true},
		{ffOpen, "", false},
		{ffOpen, access.FlowKindTask, true},
		{ffOpen, core.ItemKindMemory, false},
		{ffConf, access.FlowKindNote, true},
		{ffSeal, access.FlowKindTask, false},
		{"", access.FlowKindTask, false},
	} {
		require.Equal(t, tt.want, canWrite(pctx, ffCoA, tt.target, tt.kind), "%s -> %s (%s)", ffCoA, tt.target, tt.kind)
	}

	compartment := crStart(t, db, ffVault)
	cctx := compartment.judged(ctx)
	g, _ = access.GrantsFrom(cctx)
	require.Equal(t, []string{ffVault, fam}, g.Label(), "a compartment holds itself and its family")
	require.True(t, canWrite(cctx, ffVault, ffVault, ""))
	require.False(t, canWrite(cctx, ffVault, ffCoA, ""), "a compartment's content stays in it")
	require.False(t, canWrite(cctx, ffVault, ffOpen, access.FlowKindTask), "no standing flow leaves a compartment")

	// A conversation homed outside the family that linked a session into a
	// plain member holds the family: it is cleared into the family's members
	// and no longer into its open home.
	visitor := crStart(t, db, ffOpen)
	visitor.link(ffCoB)
	vctx := visitor.judged(ctx)
	g, _ = access.GrantsFrom(vctx)
	require.Equal(t, []string{fam}, g.Label())
	require.False(t, canWrite(vctx, ffOpen, ffOpen, ""))
	require.True(t, canWrite(vctx, ffOpen, ffCoA, ""))

	// A fenced home keeps its record whatever its own sessions reach: the
	// native flow runs from the family's label into the home.
	native := crStart(t, db, ffConf)
	native.link(ffCoA)
	nctx := native.judged(ctx)
	g, _ = access.GrantsFrom(nctx)
	require.Equal(t, []string{ffConf, fam}, g.Label())
	require.True(t, canWrite(nctx, ffConf, ffConf, ""))
	require.False(t, canWrite(nctx, ffConf, ffCoA, ""), "the home's own content is not cleared into the family")
}

// The loader by session (R2) judges a conversation that is not the request's:
// its home, its normalized label and its grants, from its rows alone.
func TestSessionClearance_JudgesTheSessionsConversation(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()

	c := crStart(t, db, ffCoA)
	linked := c.link(ffVault)
	for _, id := range []string{c.amb.ID, linked.ID} {
		g, err := SessionClearance(ctx, db, id, crNow)
		require.NoError(t, err)
		require.True(t, g.Judged())
		require.Equal(t, ffCoA, g.Home())
		require.True(t, g.HomeKnown())
		require.Equal(t, []string{ffVault, access.FamilyLabel(ffCo)}, g.Label())
	}

	// A grant the conversation holds, and one its agent process holds under
	// peer_auth (keyed by the process the request was anchored to, naming the
	// session that asked), are both its own.
	g1 := c.grant(ffConf, false)
	c.process, c.pid = crBoot+":4242:7", 4242
	g2 := c.grant(ffSeal, false)
	got, err := SessionClearance(ctx, db, c.amb.ID, crNow)
	require.NoError(t, err)
	var live []string
	for _, l := range got.Live() {
		live = append(live, l.ID)
	}
	require.ElementsMatch(t, []string{g1.ID, g2.ID}, live)
	require.Contains(t, got.Label(), ffConf)

	// Another conversation's session sees none of it.
	other := crStart(t, db, ffOpen)
	og, err := SessionClearance(ctx, db, other.amb.ID, crNow)
	require.NoError(t, err)
	require.Empty(t, og.Live())
	require.Empty(t, og.Label())
	require.Equal(t, ffOpen, og.Home())

	// A session with no external identity holds what its own session holds.
	bare := core.Session{ID: crID(t), Name: "sess/bare", ProjectSlug: ffLabA, Status: core.SessionActive,
		CreatedAt: crNow, UpdatedAt: crNow}
	require.NoError(t, CreateSession(ctx, db, bare))
	bg, err := SessionClearance(ctx, db, bare.ID, crNow)
	require.NoError(t, err)
	require.Equal(t, ffLabA, bg.Home())
	require.Equal(t, []string{access.FamilyLabel(ffLab)}, bg.Label())

	_, err = SessionClearance(ctx, db, "01NOSUCHSESSION", crNow)
	require.ErrorIs(t, err, ErrSessionNotFound)
}

// A restore keeps today's stricter fence on a project the restored data has in
// a fenced family only the backup holds: joining would share what today's
// sealed project keeps to itself, so it stays standalone and sealed, while the
// open project the family only tightens comes back into it
// (restore_kept_fences.go).
func TestApplyKeptState_FamilyMemberKeepsTodaysStricterFence(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	today := openTestDB(t)
	ffRegister(t, today, map[string]core.Isolation{"example-app": core.IsolationSealed, "example-web": core.IsolationOpen})
	kept, err := ReadKeptState(ctx, today)
	require.NoError(t, err)

	restored := openTestDB(t)
	ffRegister(t, restored, map[string]core.Isolation{"example-app": core.IsolationOpen, "example-web": core.IsolationOpen})
	ffApply(t, restored, FamilyChange{Kind: FamilyChangeFence, Family: "example-co", Level: core.IsolationConfidential,
		Members: []string{"example-app", "example-web"}})

	rep, err := ApplyKeptState(ctx, restored, kept, ApplyKeptOptions{Now: now})
	require.NoError(t, err)
	require.Equal(t, []string{"example-app: confidential (plain member of family example-co) -> sealed"}, rep.Tightened)
	f, err := FenceOf(ctx, restored, "example-app")
	require.NoError(t, err)
	require.Equal(t, Fence{Project: "example-app", Inner: core.IsolationSealed, Outer: core.IsolationSealed}, f)
	f, err = FenceOf(ctx, restored, "example-web")
	require.NoError(t, err)
	require.Equal(t, Fence{Project: "example-web", Family: "example-co", Inner: core.IsolationOpen,
		Outer: core.IsolationConfidential}, f)
}
