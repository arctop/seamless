package mcp

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// TestFamilyFence_RelocationOutOfCompartmentIsOwnerOnly is row 7b: a
// relocation is a read of the source plus a write into the destination, and
// one out of a compartment, or out of a fenced family, is the owner's alone.
// Here a compartment's conversation holds a live read-and-write grant of its
// plain sibling, so the fences let both halves through -- and the apply is
// still refused, as a release. A move inside one unit is not, and neither
// relocating kind is ever applied by itself.
func TestFamilyFence_RelocationOutOfCompartmentIsOwnerOnly(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	const (
		app, web, vault, out = "example-co-app", "example-co-web", "example-co-vault", "example-out"
	)
	_, err = store.EnsureProject(ctx, db, out, out)
	require.NoError(t, err)
	storetest.FenceFamily(t, db, "example-co", core.IsolationConfidential, map[string]core.Isolation{
		app: core.IsolationOpen, web: core.IsolationOpen, vault: core.IsolationConfidential,
	})
	topo, err := store.FenceTopology(ctx, db)
	require.NoError(t, err)
	s := &Server{cfg: Config{DB: db}}
	now := time.Now()
	as := func(home string, grants ...access.Grant) context.Context {
		c := withConversation(ctx, conversation{identified: true, home: home})
		return access.WithGrants(c, access.JudgeRecorded(now, access.Conversation{Key: "claude-code/conv", Home: home,
			HomeKnown: true, Grants: grants, Topology: topo}))
	}
	reproject := func(from, to string) store.Proposal {
		return store.Proposal{ID: "01PROPOSAL", Kind: store.ProposalReproject,
			Payload: map[string]any{"id": "01NOMEMORY", "name": "m", "from": from, "to": to}}
	}

	granted := as(vault, access.Grant{ID: "01GRANT", Project: app, From: vault, Conversation: "claude-code/conv",
		Expires: now.Add(time.Hour), Write: true})
	ok, err := store.CanWrite(granted, db, vault, app)
	require.NoError(t, err)
	require.True(t, ok, "the premise: the grant opens the compartment's write into its sibling")
	err = s.fenceProposal(granted, reproject(vault, app))
	require.Error(t, err)
	require.Contains(t, err.Error(), "out of a compartment or out of its fenced family")
	require.Contains(t, err.Error(), "only the owner applies")

	// Inside one unit a move is the family's own business.
	require.NoError(t, s.fenceProposal(as(app), reproject(app, web)))
	// Out of the family it is a release whatever the fences say.
	released, err := gardener.ReleasesFromFence(ctx, db, reproject(app, out))
	require.NoError(t, err)
	require.True(t, released)
	released, err = gardener.ReleasesFromFence(ctx, db, store.Proposal{Kind: store.ProposalRelocate,
		Payload: map[string]any{"id": "01NOMEMORY", "from": vault, "to": ""}})
	require.NoError(t, err)
	require.True(t, released, "a relocate kind is judged alike")
	released, err = gardener.ReleasesFromFence(ctx, db, store.Proposal{Kind: store.ProposalArchive,
		Payload: map[string]any{"id": "01NOMEMORY", "project": vault}})
	require.NoError(t, err)
	require.False(t, released, "only the relocating kinds move anything")

	for _, kind := range []string{store.ProposalReproject, store.ProposalRelocate} {
		require.False(t, gardener.AutoSafe(kind), "%s is never applied by itself", kind)
	}
}

// The approval kind follows the level each side presents to the other
// (approval.KindFor over store.Fence.Facing), and a grant refusal reads a
// family's label for its asking project: a plain sibling is no request, a
// confidential compartment is a grant from a plain member, and a plain
// member's own family label counts as held.
func TestFamilyFence_GrantRemedyReadsFamilyLabels(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	storetest.FenceFamily(t, db, "example-co", core.IsolationConfidential, map[string]core.Isolation{
		"example-co-app": core.IsolationOpen, "example-co-vault": core.IsolationConfidential,
	})
	_, err = store.EnsureProject(ctx, db, "example-out", "example-out")
	require.NoError(t, err)
	topo, err := store.FenceTopology(ctx, db)
	require.NoError(t, err)
	g := access.JudgeRecorded(time.Now(), access.Conversation{Key: "k", Home: "example-co-app", HomeKnown: true,
		Label: []string{"example-co-app"}, Topology: topo})
	require.True(t, labelHolds(g, "example-co-app"), "a plain member is held as its family's label")
	require.False(t, labelHolds(g, "example-co-vault"), "its compartment is not held until read")
	require.False(t, labelHolds(g, "example-out"), "an open project is never held")
	require.False(t, labelHolds(g, ""))
}
