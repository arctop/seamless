package mcp

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// Rule 4 judges project to project: the sender's read grant of a confidential
// project is its own conversation's, so a session in the sender's home -- or
// anywhere else -- is not let into that project by it, while the project's
// own sessions and open projects are.
func TestTellReadable_SetsTheSendersGrantsAside(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for slug, state := range map[string]core.Isolation{"example-ops": core.IsolationOpen, "example-fin": core.IsolationConfidential} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		require.NoError(t, store.SetProjectIsolation(ctx, db, slug, state))
	}
	s := &Server{cfg: Config{DB: db}}
	now := time.Now()
	granted := access.WithGrants(ctx, access.JudgeGrants(ctx, "sessA", now, []access.Grant{
		{Project: "example-fin", From: "example-ops", Session: "sessA", Expires: now.Add(time.Hour)},
	}))
	viaGrant, err := store.CanRead(granted, db, "example-ops", "example-fin")
	require.NoError(t, err)
	require.True(t, viaGrant, "the grant lets the sender's own conversation read the project")

	for _, tc := range []struct {
		recipient, project string
		want               bool
	}{
		{"example-ops", "example-fin", false},
		{"example-fin", "example-fin", true},
		{"example-fin", "example-ops", true},
		{"example-ops", "example-ops", true},
		{"", "example-fin", false},
	} {
		got, err := s.tellReadable(granted, tc.recipient, tc.project)
		require.NoError(t, err)
		require.Equal(t, tc.want, got, "%q reads %q", tc.recipient, tc.project)
	}
}
