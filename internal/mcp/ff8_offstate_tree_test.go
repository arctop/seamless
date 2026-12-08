package mcp_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/store"
)

// The two pieces of TestFF8OffState_SameCallsAsThePreviousRelease that this
// tree spells differently from the previous release: how a restricted
// account's reach is drawn for a request (peerHandler's own call), and the
// variants compared with its golden -- family_fences off, and on with no
// fenced family.

func ff8OffReach(ctx context.Context, t *testing.T, db *sql.DB, v access.View) access.View {
	t.Helper()
	states, err := store.ReachProjects(ctx, db)
	require.NoError(t, err)
	return v.WithReachStates(states.States(false))
}

func ff8OffVariants() []struct {
	name     string
	features config.Features
} {
	base := config.Features{Research: true, RepoLocks: true, Tell: true}
	on := base
	on.FamilyFences = true
	return []struct {
		name     string
		features config.Features
	}{{"family_fences-off", base}, {"family_fences-on-nothing-fenced", on}}
}
