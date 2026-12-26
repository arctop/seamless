package gardener

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// newReorgGardener builds a gardener over a fresh, empty store and returns the
// file manager too, so a test can seed memories and projects itself.
func newReorgGardener(t *testing.T) (context.Context, *sql.DB, *files.Manager, *Service) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, slog.Default())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	g := New(db, mgr, nil, events.NewRecorder(db), Config{}, slog.Default())
	return ctx, db, mgr, g
}

// poStoredProposal is one proposal as an earlier release stored it.
type poStoredProposal struct {
	Kind    string         `json:"kind"`
	Payload map[string]any `json:"payload"`
}

// poStored reads the proposals gardener_request and gardener_split stored, by
// scenario (poScenarios), in the order they stored them. The file is a
// record, taken from the last build that had both tools: it is never
// regenerated, because nothing can write it again.
func poStored(t *testing.T) map[string][]poStoredProposal {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "stored_request_proposals.json"))
	require.NoError(t, err)
	var out map[string][]poStoredProposal
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

// A proposal gardener_request or gardener_split left in a queue is still the
// owner's to decide, with no migration: each shape they stored applies, and
// each whose kind can be undone goes back.
func TestStoredRequestProposals_ApplyAndUndo(t *testing.T) {
	kinds := map[string]bool{}
	for _, tc := range poScenarios {
		t.Run(tc.name, func(t *testing.T) {
			ctx, db, mgr, g := newReorgGardener(t)
			ctx = WithActor(ctx, ByOwner)
			poSeed(t, mgr, tc.mems...)
			for _, slug := range tc.projects {
				_, err := store.EnsureProject(ctx, db, slug, slug)
				require.NoError(t, err)
			}
			mem := func(id string) core.Memory {
				m, ok, err := store.MemoryByID(ctx, db, id)
				require.NoError(t, err)
				require.True(t, ok, id)
				return m
			}
			sub := func(p map[string]any, field string) string {
				return p[field].(map[string]any)["id"].(string)
			}

			// The queue as the earlier release left it.
			var queued []store.Proposal
			for _, stored := range poStored(t)[tc.name] {
				kinds[stored.Kind] = true
				p, err := store.CreateProposal(ctx, db, stored.Kind, stored.Payload)
				require.NoError(t, err)
				queued = append(queued, p)
			}
			require.NotEmpty(t, queued)

			before := map[string]core.Memory{}
			for _, m := range tc.mems {
				before[poID(m.n)] = mem(poID(m.n))
			}
			for _, p := range queued {
				res, err := g.Apply(ctx, p.ID)
				require.NoError(t, err, p.Kind)
				require.Equal(t, store.ProposalApplied, res["status"], "%s applied, not settled: %v", p.Kind, res)
				id, _ := p.Payload["id"].(string)
				switch p.Kind {
				case store.ProposalArchive:
					require.False(t, mem(id).Active())
				case store.ProposalMerge:
					require.Equal(t, sub(p.Payload, "keep"), mem(sub(p.Payload, "drop")).SupersededBy)
				case store.ProposalReproject:
					require.Equal(t, p.Payload["to"], mem(id).Project)
				case store.ProposalRekind:
					require.Equal(t, p.Payload["to"], string(mem(id).Kind))
				case store.ProposalConsolidate:
					made, ok, err := store.MemoryByName(ctx, db, "", "unified")
					require.NoError(t, err)
					require.True(t, ok)
					full, err := mgr.Store().ReadMemory(made.FilePath)
					require.NoError(t, err)
					require.Contains(t, full.Body, "combined")
					require.Equal(t, "fake-chat", full.Model, "the model that wrote the body, as it was recorded then")
					for _, m := range tc.mems {
						require.Equal(t, made.ID, mem(poID(m.n)).SupersededBy)
					}
				case store.ProposalSplit:
					shared, _ := p.Payload["shared"].(map[string]any)["slug"].(string)
					for _, c := range p.Payload["children"].([]any) {
						child, ok, err := store.ProjectBySlug(ctx, db, c.(map[string]any)["slug"].(string))
						require.NoError(t, err)
						require.True(t, ok)
						require.Equal(t, c.(map[string]any)["label"], child.Name)
						require.Equal(t, shared, child.ParentSlug)
					}
					family := shared
					if family == "" {
						family = "example-app-split"
					}
					require.Equal(t, family, res["family"])
					source, ok, err := store.ProjectBySlug(ctx, db, p.Payload["source_project"].(string))
					require.NoError(t, err)
					require.True(t, ok)
					require.True(t, source.Retired(), "the setup retires the project it split")
				default:
					t.Fatalf("an apply of kind %s is not checked here", p.Kind)
				}
			}

			// And back, newest first.
			for i := len(queued) - 1; i >= 0; i-- {
				p := queued[i]
				if !CanUndoApply(p.Kind) {
					require.ErrorContains(t, g.Undo(ctx, p.ID), "cannot be undone from here", p.Kind)
					continue
				}
				require.NoError(t, g.Undo(ctx, p.ID), p.Kind)
				got, ok, err := store.ProposalByID(ctx, db, p.ID)
				require.NoError(t, err)
				require.True(t, ok)
				require.Equal(t, store.ProposalPending, got.Status, "%s waits again", p.Kind)
				id, _ := p.Payload["id"].(string)
				if p.Kind == store.ProposalMerge {
					id = sub(p.Payload, "drop")
				}
				now, was := mem(id), before[id]
				require.True(t, now.Active(), p.Kind)
				require.Empty(t, now.SupersededBy, p.Kind)
				require.Equal(t, was.Project, now.Project, p.Kind)
				require.Equal(t, was.Kind, now.Kind, p.Kind)
			}
		})
	}
	for _, kind := range OpNames {
		require.True(t, kinds[kind], "a stored %s is applied here", kind)
	}
	require.Len(t, kinds, len(OpNames))
}
