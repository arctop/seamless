package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// doctor's executor row shows a file_tasks block -- the label, the actions,
// the destinations with the proposed ones marked, the standing warrant and
// the body cap -- and warns on a destination that is not a registered open
// project: every filing into it is refused until it is. An executor without
// the block shows no "files tasks" at all.
func TestWarrantChecks_FileTasks(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for _, slug := range []string{"example-app", "example-ledger", "example-tracker", "example-review", "example-legal"} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	require.NoError(t, store.SetProjectIsolation(ctx, db, "example-legal", core.IsolationConfidential))

	cfg := wdConfig()
	policy, err := access.New(cfg.PeerAuth, wdResolve)
	require.NoError(t, err)
	policy, err = policy.WithExecutors(cfg.Warrants.Executors, wdResolve)
	require.NoError(t, err)
	require.NotContains(t, checksText(warrantChecks(ctx, cfg, db, policy)), "files tasks")

	cfg.Warrants.Executors[0].FileTasks = &config.WarrantFileTasks{Actions: []string{"example-code-host/create_change"},
		Into:     []string{"example-tracker", "example-review", "example-legal", "example-nowhere"},
		Proposed: []string{"example-review"}, Under: "example-code-host/work_scope", Label: "example-co guard"}
	text := checksText(warrantChecks(ctx, cfg, db, policy))
	require.Contains(t, text, "[warn] warrants.executors: example-code-host, account _example_executor (uid 503)")
	require.Contains(t, text, `; files tasks via "example-co guard": actions [example-code-host/create_change] `+
		`into [example-tracker, example-review (proposed), example-legal, example-nowhere], under example-code-host/work_scope, `+
		`body at most 16384 bytes; every filing is refused into example-legal (confidential), example-nowhere (no project yet): `+
		`a filing lands only in a registered open project outside every fenced family`)

	cfg.Warrants.Executors[0].FileTasks.Into = []string{"example-tracker", "example-review"}
	cfg.Warrants.Executors[0].FileTasks.Under = ""
	cfg.Warrants.Executors[0].FileTasks.MaxBodyBytes = 4096
	text = checksText(warrantChecks(ctx, cfg, db, policy))
	require.Contains(t, text, "[ok] warrants.executors: example-code-host, account _example_executor (uid 503)")
	require.Contains(t, text, `; files tasks via "example-co guard": actions [example-code-host/create_change] `+
		`into [example-tracker, example-review (proposed)], body at most 4096 bytes`)
	require.NotContains(t, text, "every filing is refused")
}
