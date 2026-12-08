package gardener

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The upkeep keeps every board message while board.retention is unset, and
// with it set deletes the ones older than it that wait for nobody.
func TestHousekeep_PrunesBoardMessagesOnlyWithRetention(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	sender, err := core.NewID()
	require.NoError(t, err)
	require.NoError(t, store.CreateSession(ctx, db, core.Session{ID: sender, Name: "cc/sender", ProjectSlug: "example-ops",
		Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	post := func(at time.Time) string {
		m, err := store.PostBoardMessage(ctx, db, store.BoardMessage{CreatedAt: at, Sender: store.BoardSender{Session: sender},
			ToKind: store.BoardToSession, ToSession: "01KX00000000000000000000GN", Type: store.BoardText, Body: "hi"})
		require.NoError(t, err)
		return m.ID
	}
	old, recent := post(now.AddDate(0, 0, -10)), post(now.Add(-time.Hour))
	kept := func(id string) bool {
		_, ok, err := store.BoardMessageByID(ctx, db, id)
		require.NoError(t, err)
		return ok
	}

	off := New(db, nil, nil, nil, nil, Config{}, slog.Default())
	off.now = func() time.Time { return now }
	off.Housekeep(ctx)
	require.True(t, kept(old), "no retention keeps every message")

	g := New(db, nil, nil, nil, nil, Config{BoardRetention: 7 * 24 * time.Hour}, slog.Default())
	g.now = func() time.Time { return now }
	g.Housekeep(ctx)
	require.False(t, kept(old), "older than the retention, waiting for nobody")
	require.True(t, kept(recent))
}
