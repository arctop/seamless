package mcp_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// familyApply previews a family change and applies it as the owner confirms
// it.
func familyApply(t *testing.T, ctx context.Context, db *sql.DB, change store.FamilyChange) {
	t.Helper()
	now := time.Now().UTC()
	p, err := store.PreviewFamilyChange(ctx, db, change, now)
	require.NoError(t, err)
	_, err = store.ApplyFamilyChange(ctx, db, change, store.FamilyDecision{Hash: p.Hash, Proof: store.FamilyProofConfirm,
		DecidedBy: store.FamilyDecidedByOwner}, now)
	require.NoError(t, err)
}

// The write funnel passes its tool's item kind (resolveWriteScope): a fenced
// family's standing flow carries exactly the kinds it names, so a plain
// member files a task into the open project the flow reaches and nothing
// else -- no note, no memory, no trial.
func TestFamilyFence_WriteFunnelPassesTheKind(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	for _, slug := range []string{"example-co-app", "example-tracker"} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	familyApply(t, ctx, db, store.FamilyChange{Kind: store.FamilyChangeFence, Family: "example-co",
		Level: core.IsolationConfidential, Members: []string{"example-co-app"}})
	familyApply(t, ctx, db, store.FamilyChange{Kind: store.FamilyChangeFlowAdd, Family: "example-co",
		Project: "example-tracker", Kinds: []string{access.FlowKindTask}})

	cli := bindClient(t, ctx, db, url, "example-co-app")
	out := callJSON(t, ctx, cli, "tasks_add", map[string]any{"title": "carried by the flow", "project": "example-tracker"})
	require.NotEmpty(t, out["id"], "a task rides the standing flow")

	for _, tc := range createArgs("example-tracker", "flow") {
		if tc.tool == "tasks_add" || tc.tool == "capture_url" {
			continue // the task is above; an accepted capture would reach the network
		}
		isErr, txt := callErr(t, ctx, cli, tc.tool, tc.args)
		require.True(t, isErr, "%s into example-tracker must be refused: the flow carries tasks only (%s)", tc.tool, txt)
	}
	// The family's own content stays writable inside it, the flow aside.
	w := callJSON(t, ctx, cli, "memory_write", map[string]any{
		"name": "inside", "kind": "reference", "description": "d", "body": "b\n",
	})
	require.Equal(t, "example-co-app", w["project"])
}
