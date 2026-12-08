package approval

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The kind of a request follows the level each side presents to the other
// (store.Fence.Facing; FF1 section 7, D4): inside one fenced family a plain
// sibling is no request at all, a confidential compartment is a grant from a
// plain member (whose home is fenced), and a sealed compartment is a move;
// from outside, a plain member presents its family's level, so an open home
// moves and a confidential one asks for a grant; a plain member of a sealed
// family still asks for its own confidential compartment.
func TestKindFor_FollowsFacingInsideAFamily(t *testing.T) {
	f := newKindFixture(t)
	g := f.advisory()
	ctx := context.Background()
	const (
		app, web, vault, safe = "example-co-app", "example-co-web", "example-co-vault", "example-co-safe"
		labA, labVault        = "example-lab-a", "example-lab-vault"
	)
	storetest.FenceFamily(t, f.db, "example-co", core.IsolationConfidential, map[string]core.Isolation{
		app: core.IsolationOpen, web: core.IsolationOpen, vault: core.IsolationConfidential, safe: core.IsolationSealed,
	})
	storetest.FenceFamily(t, f.db, "example-lab", core.IsolationSealed, map[string]core.Isolation{
		labA: core.IsolationOpen, labVault: core.IsolationConfidential,
	})
	for _, tc := range []struct {
		home, target, want string
		err                error
	}{
		{app, web, "", ErrNotConfidential},
		{vault, app, "", ErrNotConfidential},
		{app, vault, store.AccessKindGrant, nil},
		{app, safe, store.AccessKindMove, nil},
		{vault, safe, store.AccessKindMove, nil},
		{safe, vault, "", ErrSealed},
		{labA, labVault, store.AccessKindGrant, nil},
		{labA, confDataroom, "", ErrSealed},
		{openOps, app, store.AccessKindMove, nil},
		{"", app, store.AccessKindMove, nil},
		{confDataroom, app, store.AccessKindGrant, nil},
		{confDataroom, labA, store.AccessKindMove, nil},
		{app, confDataroom, store.AccessKindGrant, nil},
	} {
		got, err := g.KindFor(ctx, tc.home, tc.target)
		if tc.err != nil {
			require.ErrorIs(t, err, tc.err, "%s -> %s", tc.home, tc.target)
			continue
		}
		require.NoError(t, err, "%s -> %s", tc.home, tc.target)
		require.Equal(t, tc.want, got, "%s -> %s", tc.home, tc.target)
	}
	for _, tc := range []struct {
		target, from string
		err          error
	}{
		{vault, app, nil},
		{labVault, labA, nil},
		{web, app, ErrNotConfidential},
		{vault, safe, ErrSealed},
	} {
		err := g.eligible(ctx, tc.target, tc.from)
		if tc.err == nil {
			require.NoError(t, err, "%s from %s", tc.target, tc.from)
		} else {
			require.ErrorIs(t, err, tc.err, "%s from %s", tc.target, tc.from)
		}
	}
}
