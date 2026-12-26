package gardener

import (
	"context"
	"database/sql"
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

// isolate registers a project and fences it. The row has to exist before a
// project can be isolated at all (an unregistered slug is open by construction).
func isolate(t *testing.T, db *sql.DB, slug string, state core.Isolation) {
	t.Helper()
	ctx := context.Background()
	_, err := store.EnsureProject(ctx, db, slug, slug)
	require.NoError(t, err)
	require.NoError(t, store.SetProjectIsolation(ctx, db, slug, state))
}

// briefName pulls a memory name out of a proposal payload sub-object
// ("keep"/"drop"), so a test can assert which pair was proposed.
func briefName(t *testing.T, payload map[string]any, field string) string {
	t.Helper()
	obj, ok := payload[field].(map[string]any)
	require.True(t, ok, "payload[%q] is a memory brief", field)
	name, ok := obj["name"].(string)
	require.True(t, ok, "payload[%q].name is a string", field)
	return name
}

// A merge proposal names both memories and, applied, supersedes one with the
// other -- so a pair spanning a fence is a leak in the review surface before it
// is one in the store. An isolated memory only ever dedups within its own
// project.
func TestProposeMerges_SkipsPairsSpanningAnIsolatedProject(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mgr, err := files.NewManager(dir, db, slog.Default())
	require.NoError(t, err)
	mgr.SetEmbedder(fakeEmbedder{})
	defer func() { _ = mgr.Close() }()

	// Every memory sits on the same embedding axis, so every pair clears the
	// dedup threshold and only the isolation fence can separate them.
	now := time.Now().UTC()
	writeMem(t, mgr, "open-a", "alpha", "1", core.KindGotcha, now, "first copy")
	writeMem(t, mgr, "open-b", "beta", "1", core.KindGotcha, now.Add(-1*time.Hour), "second copy")
	writeMem(t, mgr, "conf-a", "conf", "1", core.KindGotcha, now.Add(-2*time.Hour), "third copy")
	writeMem(t, mgr, "conf-b", "conf", "1", core.KindGotcha, now.Add(-3*time.Hour), "fourth copy")
	writeMem(t, mgr, "sealed-one", "vault", "1", core.KindGotcha, now.Add(-4*time.Hour), "fifth copy")

	isolate(t, db, "conf", core.IsolationConfidential)
	isolate(t, db, "vault", core.IsolationSealed)

	g := New(db, mgr, fakeEmbedder{}, events.NewRecorder(db),
		Config{DedupThreshold: 0.88}, slog.Default())

	created, err := g.proposeMerges(ctx, seenKeys{})
	require.NoError(t, err)
	require.Equal(t, 2, created, "the two open projects pair, and conf pairs within itself")

	merges, err := store.PendingProposals(ctx, db, store.ProposalMerge)
	require.NoError(t, err)
	var pairs []string
	for _, m := range merges {
		pair := []string{briefName(t, m.Payload, "keep"), briefName(t, m.Payload, "drop")}
		slices.Sort(pair)
		pairs = append(pairs, pair[0]+"|"+pair[1])
	}
	slices.Sort(pairs)
	require.Equal(t, []string{"conf-a|conf-b", "open-a|open-b"}, pairs)
}

// A split relocates the source's memories into new projects and leaves it with
// children, so an isolated source is refused outright rather than partly filed.
func TestSplit_RefusesAnIsolatedSource(t *testing.T) {
	for _, state := range []core.Isolation{core.IsolationConfidential, core.IsolationSealed} {
		t.Run(string(state), func(t *testing.T) {
			ctx, db, _, g := poAll(t)
			isolate(t, db, "example-app", state)

			_, err := g.ProposeOps(ctx, OpsInput{Ops: []Op{poSplit()}})
			require.ErrorIs(t, err, ErrIsolatedProject)
			require.Contains(t, err.Error(), string(state))
			require.Empty(t, poProposals(t, ctx, db), "a refused split files nothing")
		})
	}

	// The same source splits fine once it is open again.
	ctx, db, _, g := poAll(t)
	isolate(t, db, "example-app", core.IsolationConfidential)
	require.NoError(t, store.SetProjectIsolation(ctx, db, "example-app", core.IsolationOpen))
	res, err := g.ProposeOps(ctx, OpsInput{Ops: []Op{poSplit()}})
	require.NoError(t, err)
	require.Equal(t, 4, res.Total)
}
