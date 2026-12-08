package archive

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// TestFamilyFence_ArchiveMergeSkipsFences is row 13 of FF1's leak inventory:
// exports and backups are the owner's surfaces, at full fidelity, but a merge
// carries no fence decision -- no fenced family, member, standing flow or
// family change -- since a merged fence or flow would be a decision nobody
// made here. A merged item keeps its stamps, a family's label included, as
// the warning they are: the flow that cleared it is not here to name, so its
// Via reads as unknown. (The approval state FF1 also resets on a merge is
// FF5's column; it does not exist yet.)
func TestFamilyFence_ArchiveMergeSkipsFences(t *testing.T) {
	ctx := context.Background()
	src := seedIndexed(t, specA)
	srcDB, err := store.Open(filepath.Join(src, DBName))
	require.NoError(t, err)
	now := time.Now().UTC()
	for _, slug := range []string{"example-fenced-app", "example-fenced-tracker"} {
		_, err = store.EnsureProject(ctx, srcDB, slug, slug)
		require.NoError(t, err)
	}
	for _, change := range []store.FamilyChange{
		{Kind: store.FamilyChangeFence, Family: "example-fenced", Level: core.IsolationConfidential,
			Members: []string{"example-fenced-app"}},
		{Kind: store.FamilyChangeFlowAdd, Family: "example-fenced", Project: "example-fenced-tracker",
			Kinds: []string{access.FlowKindTask}},
	} {
		p, err := store.PreviewFamilyChange(ctx, srcDB, change, now)
		require.NoError(t, err)
		_, err = store.ApplyFamilyChange(ctx, srcDB, change, store.FamilyDecision{Hash: p.Hash,
			Proof: store.FamilyProofConfirm, DecidedBy: store.FamilyDecidedByOwner}, now)
		require.NoError(t, err)
	}
	flows, err := store.FamilyFlows(ctx, srcDB, "example-fenced")
	require.NoError(t, err)
	require.Len(t, flows, 1)
	taskID, err := core.NewID()
	require.NoError(t, err)
	require.NoError(t, store.CreateTask(ctx, srcDB, core.Task{ID: taskID, ProjectSlug: "example-fenced-tracker",
		Title: "filed through the flow", Status: core.TaskOpen, CreatedAt: now, UpdatedAt: now}))
	stamp := core.Stamp{Project: access.FamilyLabel("example-fenced"), Via: core.StampViaFlow, Ref: flows[0].ID}
	require.NoError(t, store.StampWorkItem(ctx, srcDB, core.ItemKindTask, taskID, "example-fenced-tracker", []core.Stamp{stamp}, now))
	got, err := store.ProvenanceForItems(ctx, srcDB, core.ItemKindTask, []string{taskID})
	require.NoError(t, err)
	require.Equal(t, []core.Stamp{stamp}, got[taskID], "the source reads the flow back")
	require.NoError(t, srcDB.Close())

	data := exportOf(t, src)
	dst := seedIndexed(t, specB)
	_, err = Import(ctx, ImportOptions{DataDir: dst, Src: bytes.NewReader(data)})
	require.NoError(t, err)
	after := countsOf(t, dst)
	for _, table := range []string{"fenced_families", "fenced_family_members", "family_flows", "family_changes"} {
		require.Zero(t, after[table], "a merge carries no fence decision: %s", table)
	}
	dstDB, err := store.Open(filepath.Join(dst, DBName))
	require.NoError(t, err)
	defer func() { _ = dstDB.Close() }()
	f, err := store.FenceOf(ctx, dstDB, "example-fenced-app")
	require.NoError(t, err)
	require.Empty(t, f.Family, "no member row came with the merge")
	got, err = store.ProvenanceForItems(ctx, dstDB, core.ItemKindTask, []string{taskID})
	require.NoError(t, err)
	require.Equal(t, []core.Stamp{{Project: access.FamilyLabel("example-fenced"), Ref: flows[0].ID}}, got[taskID],
		"the stamp is kept as a warning; the flow it names is not here")
}
