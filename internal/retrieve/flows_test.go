package retrieve

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// The rule read for every project at once (one map) answers what it answers
// for one project from the database, which is what the briefing asks: over a
// fenced family with compartments, an open family, parents, and topology rows
// that outlived a tighten.
func TestMemoryFlows_IsTheBriefingsRule(t *testing.T) {
	db := rfFamily(t)
	ctx := context.Background()
	const suite, misc, sealed, stray = "example-suite", "example-misc", "example-sealed", "example-stray"
	for _, slug := range []string{suite, misc, sealed} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	now := time.Now().UTC()
	require.NoError(t, store.SetProjectParent(ctx, db, rfOut, suite, now))
	// stray is in the open family and in no registry row.
	require.NoError(t, store.SetProjectFamilies(ctx, db, map[string][]string{"open": {suite, rfOut, misc, stray}}))
	// An edge the isolation refuses today: sealed after it got its parent.
	require.NoError(t, store.SetProjectParent(ctx, db, sealed, suite, now))
	_, err := db.Exec(`UPDATE projects SET isolation = 'sealed' WHERE slug = ?`, sealed)
	require.NoError(t, err)

	m, err := store.LoadFamilyMap(ctx, db)
	require.NoError(t, err)
	one, all := dbFamilies{db}, mapFamilies{m}
	slugs := append(m.Projects(), "")
	require.ElementsMatch(t, []string{rfApp, rfWeb, rfVault, rfSafe, rfOut, suite, misc, sealed, stray, ""}, slugs)
	parents := config.Briefing{IncludeParentMemories: true}
	both := config.Briefing{IncludeParentMemories: true, IncludeSiblingMemories: true}
	for _, cfg := range []config.Briefing{{}, parents, both} {
		for _, p := range slugs {
			wantParent, err := parentScope(ctx, one, p, cfg)
			require.NoError(t, err)
			gotParent, err := parentScope(ctx, all, p, cfg)
			require.NoError(t, err)
			require.Equal(t, wantParent, gotParent, "the parent of %q", p)
			want, err := siblingScope(ctx, one, p, wantParent, cfg)
			require.NoError(t, err)
			got, err := siblingScope(ctx, all, p, wantParent, cfg)
			require.NoError(t, err)
			require.ElementsMatch(t, want, got, "the siblings of %q", p)
			for _, target := range slugs {
				want, err := one.canRead(ctx, p, target)
				require.NoError(t, err)
				got, err := all.canRead(ctx, p, target)
				require.NoError(t, err)
				require.Equal(t, want, got, "%q reads %q", p, target)
			}
		}
	}

	off, err := MemoryFlows(ctx, db, config.Briefing{})
	require.NoError(t, err)
	require.Empty(t, off.Edges, "both knobs off: a project's memories stay its own")
	require.ElementsMatch(t, []string{rfSafe, sealed}, off.NoGlobal, "a sealed project's sessions get no global memory")

	inherit, err := MemoryFlows(ctx, db, parents)
	require.NoError(t, err)
	require.Equal(t, []store.MemoryFlow{{From: suite, To: rfOut, Rules: true}}, inherit.Edges, "never into the sealed child")

	wide, err := MemoryFlows(ctx, db, both)
	require.NoError(t, err)
	require.Contains(t, wide.Edges, store.MemoryFlow{From: suite, To: rfOut, Rules: true})
	require.NotContains(t, wide.Edges, store.MemoryFlow{From: suite, To: rfOut}, "a parent is no sibling too")
	require.Contains(t, wide.Edges, store.MemoryFlow{From: rfOut, To: suite})
	require.Contains(t, wide.Edges, store.MemoryFlow{From: misc, To: stray})
	require.Contains(t, wide.Edges, store.MemoryFlow{From: rfApp, To: rfVault}, "a compartment reads its plain siblings")
	for _, e := range wide.Edges {
		require.NotContains(t, []string{rfVault, rfSafe, sealed}, e.From, "nothing leaves a compartment or a sealed project")
		require.NotContains(t, []string{rfSafe, sealed}, e.To)
	}
	require.False(t, crossesToSiblings(core.KindConstraint))
	require.False(t, crossesToSiblings(core.KindStage))
	require.True(t, crossesToSiblings(core.KindGotcha))
}
