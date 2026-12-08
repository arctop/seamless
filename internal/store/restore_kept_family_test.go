package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// The restore's rule for family fences (restore_kept_fences.go): a restore
// keeps today's fenced families, members and open standing flows; each project
// keeps the stricter of its two roles and levels; a family dissolved or a
// member detached since the backup does not come back sharing; a flow ended
// since stays ended; and a family only the backup has comes back only where
// that tightens.

var rkNow = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

// rkSnapshot copies db as a backup holds it: the restored database starts as
// this copy, and db goes on to become today's.
func rkSnapshot(t *testing.T, db *sql.DB) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "backup.db")
	_, err := db.Exec(`VACUUM INTO ?`, path)
	require.NoError(t, err)
	snap, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = snap.Close() })
	return snap
}

// rkRestore carries today's kept state into restored.
func rkRestore(t *testing.T, today, restored *sql.DB) KeptReport {
	t.Helper()
	ctx := context.Background()
	kept, err := ReadKeptState(ctx, today)
	require.NoError(t, err)
	rep, err := ApplyKeptState(ctx, restored, kept, ApplyKeptOptions{Now: rkNow})
	require.NoError(t, err)
	return rep
}

// rkFences maps each fenced family in db to its level, and each member to
// its family.
func rkFences(t *testing.T, db *sql.DB) (levels map[string]core.Isolation, members map[string]string) {
	t.Helper()
	families, err := FencedFamilies(context.Background(), db)
	require.NoError(t, err)
	levels, members = map[string]core.Isolation{}, map[string]string{}
	for _, f := range families {
		levels[f.Name] = f.Isolation
		for _, m := range f.Members {
			members[m.Project] = f.Name
		}
	}
	return levels, members
}

func rkFence(t *testing.T, db *sql.DB, slug string) Fence {
	t.Helper()
	f, err := FenceOf(context.Background(), db, slug)
	require.NoError(t, err)
	return f
}

func rkStandalone(slug string, level core.Isolation) Fence {
	return Fence{Project: slug, Inner: level, Outer: level}
}

func rkReads(t *testing.T, db *sql.DB, caller, target string) bool {
	t.Helper()
	ok, err := CanRead(context.Background(), db, caller, target)
	require.NoError(t, err)
	return ok
}

func rkFlowsByTo(t *testing.T, db *sql.DB, family string) map[string]FamilyFlow {
	t.Helper()
	flows, err := FamilyFlows(context.Background(), db, family)
	require.NoError(t, err)
	out := map[string]FamilyFlow{}
	for _, f := range flows {
		out[f.To] = f
	}
	return out
}

func rkForeignKeysHold(t *testing.T, db *sql.DB) {
	t.Helper()
	rows, err := db.Query(`PRAGMA foreign_key_check`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	require.False(t, rows.Next(), "no row is left pointing at a missing one")
	require.NoError(t, rows.Err())
}

// TestApplyKeptState_KeepsTodaysFamiliesMembersAndOpenFlows: a family fenced
// since the backup stays fenced, with its members (one the backup lacks comes
// back registered), its standing flow and its change record. The open family
// of the same name the backup holds is gone, as the fence moved it, and a
// member leaves the open family it was in.
func TestApplyKeptState_KeepsTodaysFamiliesMembersAndOpenFlows(t *testing.T) {
	ctx := context.Background()
	today := openTestDB(t)
	ffRegister(t, today, map[string]core.Isolation{"example-a": core.IsolationOpen, "example-b": core.IsolationOpen,
		"example-c": core.IsolationConfidential, "example-x": core.IsolationOpen, "example-q": core.IsolationOpen})
	_, err := AddFamilyMembers(ctx, today, "example-co", []string{"example-a", "example-b"})
	require.NoError(t, err)
	_, err = AddFamilyMembers(ctx, today, "example-pals", []string{"example-b", "example-q"})
	require.NoError(t, err)
	restored := rkSnapshot(t, today)

	// Since the backup: the open family is fenced with a compartment added, a
	// project created and attached, and a standing flow opened.
	ffApply(t, today, FamilyChange{Kind: FamilyChangeFence, Family: "example-co", Level: core.IsolationConfidential,
		Members: []string{"example-c"}})
	ffRegister(t, today, map[string]core.Isolation{"example-n": core.IsolationOpen})
	ffApply(t, today, FamilyChange{Kind: FamilyChangeAttach, Family: "example-co", Project: "example-n", Own: core.IsolationOpen})
	ffApply(t, today, FamilyChange{Kind: FamilyChangeFlowAdd, Family: "example-co", Project: "example-x",
		Kinds: []string{access.FlowKindTask}})

	rep := rkRestore(t, today, restored)

	levels, members := rkFences(t, restored)
	require.Equal(t, map[string]core.Isolation{"example-co": core.IsolationConfidential}, levels)
	require.Equal(t, map[string]string{"example-a": "example-co", "example-b": "example-co", "example-c": "example-co",
		"example-n": "example-co"}, members)
	require.Equal(t, Fence{Project: "example-c", Family: "example-co", Compartment: true,
		Inner: core.IsolationConfidential, Outer: core.IsolationConfidential}, rkFence(t, restored, "example-c"))
	require.True(t, rkReads(t, restored, "example-a", "example-n"), "plain members are one unit")

	todayFlows, err := FamilyFlows(ctx, today, "example-co")
	require.NoError(t, err)
	restoredFlows, err := FamilyFlows(ctx, restored, "example-co")
	require.NoError(t, err)
	require.Equal(t, todayFlows, restoredFlows, "today's standing flow stays open, under its own id")
	todayChanges, err := FamilyChanges(ctx, today, "example-co")
	require.NoError(t, err)
	restoredChanges, err := FamilyChanges(ctx, restored, "example-co")
	require.NoError(t, err)
	require.Equal(t, todayChanges, restoredChanges, "the change record comes with the family")

	open, err := ProjectFamilies(ctx, restored)
	require.NoError(t, err)
	require.Equal(t, map[string][]string{"example-pals": {"example-q"}}, open,
		"the fence moved the open family, and a fenced member is in no open family")

	require.Equal(t, []string{"example-n"}, rep.Registered)
	require.Equal(t, []string{
		"example-a: open -> confidential (plain member of family example-co)",
		"example-b: open -> confidential (plain member of family example-co)",
		"example-c: confidential -> confidential (confidential compartment of family example-co)",
		"example-n: open -> confidential (plain member of family example-co)",
	}, rep.Tightened)
	rkForeignKeysHold(t, restored)
}

// TestApplyKeptState_FamilyKeepsTheStricterRoleAndLevel: a family in both
// keeps the stricter of its two levels, each member the stricter of its two
// roles, and a member that moved to another family since keeps today's family
// but never presents less than it did.
func TestApplyKeptState_FamilyKeepsTheStricterRoleAndLevel(t *testing.T) {
	ctx := context.Background()
	today := openTestDB(t)
	ffRegister(t, today, map[string]core.Isolation{"example-a": core.IsolationConfidential, "example-b": core.IsolationOpen,
		"example-c": core.IsolationOpen, "example-p": core.IsolationOpen, "example-g": core.IsolationOpen})
	ffApply(t, today, FamilyChange{Kind: FamilyChangeFence, Family: "example-co", Level: core.IsolationSealed,
		Members: []string{"example-a", "example-b", "example-c", "example-p"}})
	ffApply(t, today, FamilyChange{Kind: FamilyChangeFence, Family: "example-lab", Level: core.IsolationConfidential,
		Members: []string{"example-g"}})
	restored := rkSnapshot(t, today)

	// Since the backup: the family loosened to confidential, a's role
	// loosened to plain, b's tightened to a sealed compartment, and p moved
	// to the other family as a plain member.
	ffApply(t, today, FamilyChange{Kind: FamilyChangeLevel, Family: "example-co", Level: core.IsolationConfidential})
	ffApply(t, today, FamilyChange{Kind: FamilyChangeRole, Family: "example-co", Project: "example-a", Own: core.IsolationOpen})
	ffApply(t, today, FamilyChange{Kind: FamilyChangeRole, Family: "example-co", Project: "example-b", Own: core.IsolationSealed})
	ffApply(t, today, FamilyChange{Kind: FamilyChangeDetach, Family: "example-co", Project: "example-p"})
	ffApply(t, today, FamilyChange{Kind: FamilyChangeAttach, Family: "example-lab", Project: "example-p", Own: core.IsolationOpen})

	rep := rkRestore(t, today, restored)

	levels, members := rkFences(t, restored)
	require.Equal(t, map[string]core.Isolation{"example-co": core.IsolationSealed, "example-lab": core.IsolationConfidential},
		levels, "the stricter of the family's two levels")
	require.Equal(t, map[string]string{"example-a": "example-co", "example-b": "example-co", "example-c": "example-co",
		"example-p": "example-lab", "example-g": "example-lab"}, members, "today's members")
	require.Equal(t, Fence{Project: "example-a", Family: "example-co", Compartment: true,
		Inner: core.IsolationConfidential, Outer: core.IsolationSealed}, rkFence(t, restored, "example-a"),
		"the backup's compartment stays one")
	require.Equal(t, Fence{Project: "example-b", Family: "example-co", Compartment: true,
		Inner: core.IsolationSealed, Outer: core.IsolationSealed}, rkFence(t, restored, "example-b"),
		"today's compartment stays one")
	require.Equal(t, Fence{Project: "example-c", Family: "example-co", Inner: core.IsolationOpen,
		Outer: core.IsolationSealed}, rkFence(t, restored, "example-c"))
	require.Equal(t, Fence{Project: "example-p", Family: "example-lab", Compartment: true,
		Inner: core.IsolationSealed, Outer: core.IsolationSealed}, rkFence(t, restored, "example-p"),
		"p presented sealed in the backup: in today's confidential family it is a sealed compartment")
	require.False(t, rkReads(t, restored, "example-g", "example-p"))

	f, ok, err := FencedFamilyByName(ctx, restored, "example-co")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, rkNow, f.UpdatedAt, "the level the restore raised is dated by it")

	require.Equal(t, []string{
		"example-b: sealed (plain member of family example-co) -> sealed (sealed compartment of family example-co)",
		"example-p: sealed (plain member of family example-co) -> sealed (sealed compartment of family example-lab)",
	}, rep.Tightened)
	require.Empty(t, rep.Registered)
	rkForeignKeysHold(t, restored)
}

// TestApplyKeptState_DissolvedFamilyAndDetachedMemberDoNotComeBackSharing: a
// member detached since the backup and the members of a family dissolved since
// stand alone after the restore, each at the level it presented, even when the
// owner loosened it after it left.
func TestApplyKeptState_DissolvedFamilyAndDetachedMemberDoNotComeBackSharing(t *testing.T) {
	ctx := context.Background()
	today := openTestDB(t)
	ffRegister(t, today, map[string]core.Isolation{"example-a": core.IsolationOpen, "example-b": core.IsolationOpen,
		"example-c": core.IsolationOpen, "example-h1": core.IsolationOpen, "example-h2": core.IsolationOpen})
	ffApply(t, today, FamilyChange{Kind: FamilyChangeFence, Family: "example-co", Level: core.IsolationConfidential,
		Members: []string{"example-a", "example-b", "example-c"}})
	ffApply(t, today, FamilyChange{Kind: FamilyChangeFence, Family: "example-lab", Level: core.IsolationSealed,
		Members: []string{"example-h1", "example-h2"}})
	restored := rkSnapshot(t, today)

	ffApply(t, today, FamilyChange{Kind: FamilyChangeDetach, Family: "example-co", Project: "example-c"})
	require.NoError(t, SetProjectIsolation(ctx, today, "example-c", core.IsolationOpen))
	ffApply(t, today, FamilyChange{Kind: FamilyChangeUnfence, Family: "example-lab"})
	require.NoError(t, SetProjectIsolation(ctx, today, "example-h1", core.IsolationOpen))

	rep := rkRestore(t, today, restored)

	levels, members := rkFences(t, restored)
	require.Equal(t, map[string]core.Isolation{"example-co": core.IsolationConfidential}, levels,
		"a family dissolved since stays dissolved")
	require.Equal(t, map[string]string{"example-a": "example-co", "example-b": "example-co"}, members,
		"a member detached since stays detached")
	require.Equal(t, rkStandalone("example-c", core.IsolationConfidential), rkFence(t, restored, "example-c"))
	require.Equal(t, rkStandalone("example-h1", core.IsolationSealed), rkFence(t, restored, "example-h1"))
	require.Equal(t, rkStandalone("example-h2", core.IsolationSealed), rkFence(t, restored, "example-h2"))
	for _, pair := range [][2]string{{"example-c", "example-a"}, {"example-a", "example-c"},
		{"example-h1", "example-h2"}, {"example-h2", "example-h1"}} {
		require.False(t, rkReads(t, restored, pair[0], pair[1]), "%s reads %s", pair[0], pair[1])
	}
	require.Equal(t, []string{
		"example-c: confidential (plain member of family example-co) -> confidential",
		"example-h1: sealed (plain member of family example-lab) -> sealed",
		"example-h2: sealed (plain member of family example-lab) -> sealed",
	}, rep.Tightened)
	rkForeignKeysHold(t, restored)
}

// TestApplyKeptState_FlowEndedSinceStaysEnded: exactly today's open standing
// flows are open after a restore. One ended since the backup stays ended (as
// today ended it), one opened since stays open, and one only the backup holds
// open ends with the restore.
func TestApplyKeptState_FlowEndedSinceStaysEnded(t *testing.T) {
	ctx := context.Background()
	today := openTestDB(t)
	ffRegister(t, today, map[string]core.Isolation{"example-a": core.IsolationOpen, "example-x": core.IsolationOpen,
		"example-y": core.IsolationOpen, "example-z": core.IsolationOpen, "example-w": core.IsolationOpen})
	ffApply(t, today, FamilyChange{Kind: FamilyChangeFence, Family: "example-co", Level: core.IsolationConfidential,
		Members: []string{"example-a"}})
	for _, to := range []string{"example-x", "example-y"} {
		ffApply(t, today, FamilyChange{Kind: FamilyChangeFlowAdd, Family: "example-co", Project: to,
			Kinds: []string{access.FlowKindTask}})
	}
	restored := rkSnapshot(t, today)

	ended := rkFlowsByTo(t, today, "example-co")["example-x"]
	ffApply(t, today, FamilyChange{Kind: FamilyChangeFlowEnd, Family: "example-co", Flow: ended.ID})
	ffApply(t, today, FamilyChange{Kind: FamilyChangeFlowAdd, Family: "example-co", Project: "example-z",
		Kinds: []string{access.FlowKindTask}})
	// A flow today's database never had (it was itself restored from an older
	// backup since this one was taken).
	ffApply(t, restored, FamilyChange{Kind: FamilyChangeFlowAdd, Family: "example-co", Project: "example-w",
		Kinds: []string{access.FlowKindTask}})

	rkRestore(t, today, restored)

	todays := rkFlowsByTo(t, today, "example-co")
	got := rkFlowsByTo(t, restored, "example-co")
	require.Equal(t, todays["example-x"], got["example-x"], "ended since the backup: ended as today ended it")
	require.NotNil(t, got["example-x"].EndedAt)
	require.Equal(t, todays["example-y"], got["example-y"], "open on both sides: open")
	require.Equal(t, todays["example-z"], got["example-z"], "opened since: open")
	require.NotNil(t, got["example-w"].EndedAt, "only the backup's: ended by the restore")
	require.Equal(t, rkNow, *got["example-w"].EndedAt)
	for to, open := range map[string]bool{"example-x": false, "example-y": true, "example-z": true, "example-w": false} {
		covers, err := StandingFlowCovers(ctx, restored, "example-co", to, access.FlowKindTask)
		require.NoError(t, err)
		require.Equal(t, open, covers, to)
	}
	rkForeignKeysHold(t, restored)
}

// TestApplyKeptState_BackupOnlyFamilyComesBackOnlyWhereItTightens: a family
// today's change record never names comes back with the members it only
// tightens -- those open and standalone today, and those today lacks. A
// member fenced today stays standalone at the stricter of its levels (joining
// would share its content or its items' metadata with the family), a member
// of another family today stays there, a family left with no member does not
// come back, and the backup's standing flows end.
func TestApplyKeptState_BackupOnlyFamilyComesBackOnlyWhereItTightens(t *testing.T) {
	ctx := context.Background()
	today := openTestDB(t)
	ffRegister(t, today, map[string]core.Isolation{"example-a": core.IsolationOpen, "example-b": core.IsolationConfidential,
		"example-s": core.IsolationSealed, "example-g": core.IsolationOpen, "example-g2": core.IsolationOpen,
		"example-e1": core.IsolationConfidential, "example-e2": core.IsolationSealed, "example-y": core.IsolationOpen})
	ffApply(t, today, FamilyChange{Kind: FamilyChangeFence, Family: "example-lab", Level: core.IsolationConfidential,
		Members: []string{"example-g", "example-g2"}})

	restored := openTestDB(t)
	ffRegister(t, restored, map[string]core.Isolation{"example-a": core.IsolationOpen, "example-b": core.IsolationOpen,
		"example-s": core.IsolationOpen, "example-g": core.IsolationOpen, "example-x": core.IsolationOpen,
		"example-e1": core.IsolationOpen, "example-e2": core.IsolationOpen, "example-y": core.IsolationOpen})
	ffApply(t, restored, FamilyChange{Kind: FamilyChangeFence, Family: "example-co", Level: core.IsolationConfidential,
		Members: []string{"example-a", "example-b", "example-s", "example-g", "example-x"}})
	ffApply(t, restored, FamilyChange{Kind: FamilyChangeFence, Family: "example-vault", Level: core.IsolationSealed,
		Members: []string{"example-e1", "example-e2"}})
	ffApply(t, restored, FamilyChange{Kind: FamilyChangeFlowAdd, Family: "example-co", Project: "example-y",
		Kinds: []string{access.FlowKindTask}})

	rep := rkRestore(t, today, restored)

	levels, members := rkFences(t, restored)
	require.Equal(t, map[string]core.Isolation{"example-co": core.IsolationConfidential,
		"example-lab": core.IsolationConfidential}, levels, "a family left with no member does not come back")
	require.Equal(t, map[string]string{"example-a": "example-co", "example-x": "example-co",
		"example-g": "example-lab", "example-g2": "example-lab"}, members)
	require.True(t, rkReads(t, restored, "example-a", "example-x"), "the members it tightens are one unit again")
	require.Equal(t, rkStandalone("example-b", core.IsolationConfidential), rkFence(t, restored, "example-b"))
	require.Equal(t, rkStandalone("example-s", core.IsolationSealed), rkFence(t, restored, "example-s"))
	require.Equal(t, rkStandalone("example-e1", core.IsolationSealed), rkFence(t, restored, "example-e1"),
		"it presented sealed in the backup")
	require.Equal(t, rkStandalone("example-e2", core.IsolationSealed), rkFence(t, restored, "example-e2"))
	for _, pair := range [][2]string{{"example-a", "example-b"}, {"example-b", "example-a"},
		{"example-s", "example-a"}, {"example-g", "example-a"}} {
		require.False(t, rkReads(t, restored, pair[0], pair[1]), "%s reads %s", pair[0], pair[1])
	}
	covers, err := StandingFlowCovers(ctx, restored, "example-co", "example-y", access.FlowKindTask)
	require.NoError(t, err)
	require.False(t, covers, "a standing flow never comes back open: it only loosens")

	require.Equal(t, []string{"example-g2"}, rep.Registered)
	require.Equal(t, []string{
		"example-b: confidential (plain member of family example-co) -> confidential",
		"example-e1: sealed (plain member of family example-vault) -> sealed",
		"example-e2: sealed (plain member of family example-vault) -> sealed",
		"example-g: confidential (plain member of family example-co) -> confidential (plain member of family example-lab)",
		"example-g2: open -> confidential (plain member of family example-lab)",
		"example-s: confidential (plain member of family example-co) -> sealed",
	}, rep.Tightened)
	rkForeignKeysHold(t, restored)
}
