package gardener

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// Family fences in the gardener (plan family-fences-board-warrants, FF4; FF1
// section 6, rows 7a and 7c): one confidential family, example-co, with two
// plain members, a confidential compartment and a sealed one.
var gfMembers = map[string]core.Isolation{
	"example-co-app": core.IsolationOpen, "example-co-web": core.IsolationOpen,
	"example-co-vault": core.IsolationConfidential, "example-co-safe": core.IsolationSealed,
}

// TestFamilyFence_DedupPairsStayInOneUnit is row 7a: a merge pairs two
// memories only when each side may read the other -- one unit. Plain members
// pair with each other; a compartment pairs with nothing but itself; nothing
// of the family pairs with an outsider or the global scope.
func TestFamilyFence_DedupPairsStayInOneUnit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	mgr, err := files.NewManager(dir, db, slog.Default())
	require.NoError(t, err)
	mgr.SetEmbedder(fakeEmbedder{})
	defer func() { _ = mgr.Close() }()

	// One embedding axis: every pair clears the threshold, and only the fences
	// separate them.
	now := time.Now().UTC()
	for i, m := range []struct{ name, project string }{
		{"app-copy", "example-co-app"}, {"web-copy", "example-co-web"},
		{"vault-copy-a", "example-co-vault"}, {"vault-copy-b", "example-co-vault"},
		{"safe-copy", "example-co-safe"}, {"out-copy", "example-out"},
	} {
		writeMem(t, mgr, m.name, m.project, "1", core.KindGotcha, now.Add(-time.Duration(i)*time.Hour), m.name+" body")
	}
	_, err = store.EnsureProject(ctx, db, "example-out", "example-out")
	require.NoError(t, err)
	storetest.FenceFamily(t, db, "example-co", core.IsolationConfidential, gfMembers)

	g := New(db, mgr, fakeEmbedder{}, nil, events.NewRecorder(db), Config{DedupThreshold: 0.88}, slog.Default())
	_, err = g.proposeMerges(ctx, seenKeys{})
	require.NoError(t, err)
	merges, err := store.PendingProposals(ctx, db, store.ProposalMerge)
	require.NoError(t, err)
	var pairs []string
	for _, m := range merges {
		pair := []string{briefName(t, m.Payload, "keep"), briefName(t, m.Payload, "drop")}
		slices.Sort(pair)
		pairs = append(pairs, pair[0]+"|"+pair[1])
	}
	slices.Sort(pairs)
	require.Equal(t, []string{"app-copy|web-copy", "vault-copy-a|vault-copy-b"}, pairs)
}

// TestFamilyFence_SplitAndRequestStayInUnit is row 7c: a fenced family's
// member, plain or compartment, does not split -- the children would stand
// outside the family, and every move into one would be a release -- so its
// children stay in the family by being attached first. A request scan reads
// what its scope may read: a plain member's own memories and the global
// scope's, never a compartment's, and the whole-machine scan none of the
// family's.
func TestFamilyFence_SplitAndRequestStayInUnit(t *testing.T) {
	for _, member := range []string{"example-co-app", "example-co-vault"} {
		t.Run(member, func(t *testing.T) {
			ctx, db, g := newSplitGardener(t, splitJSON)
			storetest.FenceFamily(t, db, "example-co", core.IsolationConfidential, gfMembers)
			_, err := g.Split(ctx, member, "split into ios and android")
			require.ErrorIs(t, err, ErrIsolatedProject)
			require.Contains(t, err.Error(), member+" is a member of fenced family example-co")
			all, err := store.PendingProposals(ctx, db, "")
			require.NoError(t, err)
			require.Empty(t, all, "a refused split plans nothing")
		})
	}

	ctx, db, mgr, g := newReorgGardener(t, "")
	now := time.Now().UTC()
	writeMem(t, mgr, "a-global", "", "1", core.KindReference, now, "global body")
	writeMem(t, mgr, "in-app", "example-co-app", "1", core.KindReference, now, "app body")
	writeMem(t, mgr, "in-web", "example-co-web", "1", core.KindReference, now, "web body")
	writeMem(t, mgr, "in-vault", "example-co-vault", "1", core.KindReference, now, "vault body")
	storetest.FenceFamily(t, db, "example-co", core.IsolationConfidential, gfMembers)
	names := func(scope RequestScope) []string {
		mems, err := g.requestCandidates(ctx, scope)
		require.NoError(t, err)
		out := make([]string, 0, len(mems))
		for _, m := range mems {
			out = append(out, m.Name)
		}
		slices.Sort(out)
		return out
	}
	require.Equal(t, []string{"a-global", "in-app"}, names(RequestScope{Project: "example-co-app"}))
	require.Equal(t, []string{"a-global", "in-vault"}, names(RequestScope{Project: "example-co-vault"}))
	require.Equal(t, []string{"a-global"}, names(RequestScope{AllProjects: true}))

	// The destination half: a plain member's request proposes moves within
	// its family (its sibling, its compartments), never out of it.
	projects, err := store.ListProjects(ctx, db)
	require.NoError(t, err)
	writable, err := g.writableProjects(ctx, RequestScope{Project: "example-co-app"}, projects)
	require.NoError(t, err)
	var slugs []string
	for _, p := range writable {
		slugs = append(slugs, p.Slug)
	}
	require.ElementsMatch(t, []string{"example-co-app", "example-co-web", "example-co-vault"}, slugs)
}
