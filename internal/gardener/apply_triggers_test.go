package gardener

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// A merge keeps the survivor's triggers (tool-time rules): none of the
// absorbed memory's is copied over, and they stop applying with it
// (lifecycle.UnionStamps carries provenance stamps only).
func TestApplyMerge_KeepsTheSurvivorsTriggers(t *testing.T) {
	g, mgr, cx := newApplyFixture(t)
	ctx := cx()
	now := time.Now().UTC()
	write := func(name string, at time.Time, triggers ...core.MemoryTrigger) core.Memory {
		t.Helper()
		m, err := mgr.WriteMemory(ctx, core.Memory{ID: mustID(t), Kind: core.KindGotcha, Name: name,
			Description: name + " description", Body: "body\n", Created: at, Updated: at, ValidFrom: at, Triggers: triggers})
		require.NoError(t, err)
		return m
	}
	keep := write("keep-rule", now, core.MemoryTrigger{Tool: core.TriggerToolBash, Command: `make\s+install`})
	drop := write("drop-rule", now.Add(-time.Hour),
		core.MemoryTrigger{Tool: core.TriggerToolBash, Command: `git\s+push`, Mode: core.TriggerModeRefuse})

	p, err := store.CreateProposal(ctx, g.db, store.ProposalMerge, map[string]any{
		"key":  mergeKey(keep.ID, drop.ID),
		"keep": map[string]any{"id": keep.ID, "name": keep.Name},
		"drop": map[string]any{"id": drop.ID, "name": drop.Name},
	})
	require.NoError(t, err)
	res, err := g.Apply(ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, "applied", res["status"])

	kept, err := mgr.Store().ReadMemory(keep.FilePath)
	require.NoError(t, err)
	require.Equal(t, keep.Triggers, kept.Triggers, "the survivor's triggers, and only those")
	applied, err := store.ActiveTriggersForScopes(ctx, g.db, []string{""})
	require.NoError(t, err)
	require.Len(t, applied, 1, "the absorbed memory's trigger stopped applying")
	require.Equal(t, keep.ID, applied[0].MemoryID)
	require.Equal(t, `make\s+install`, applied[0].Command)
}
