package gardener

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The upkeep prunes claim notices delivered before the tool-event retention
// window, leaves a pending one however old, and does nothing at retention 0.
func TestPruneDeliveredNotices_OnTheToolEventWindow(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	old := now.AddDate(0, 0, -45)
	notice := func(session string) store.ClaimNotice {
		return store.ClaimNotice{SessionID: session, Kind: store.ClaimResourceTask, ResourceID: "01TASKAAAAAAAAAAAAAAAAAAAA",
			Project: "example-ops", Reason: store.ClaimLostReleased, LostAt: old}
	}
	require.NoError(t, store.RecordClaimNotice(ctx, db, notice("sessDelivered")))
	require.NoError(t, store.RecordClaimNotice(ctx, db, notice("sessPending")))
	got, err := store.DeliverClaimNotices(ctx, db, []string{"sessDelivered"}, old.Add(time.Minute))
	require.NoError(t, err)
	require.Len(t, got, 1)

	count := func() int {
		var n int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM claim_notices`).Scan(&n))
		return n
	}

	off := New(db, nil, nil, nil, nil, Config{ToolEventRetentionDays: 0}, slog.Default())
	off.now = func() time.Time { return now }
	off.pruneDeliveredNotices(ctx)
	require.Equal(t, 2, count(), "retention 0 prunes nothing")

	g := New(db, nil, nil, nil, nil, Config{ToolEventRetentionDays: 30}, slog.Default())
	g.now = func() time.Time { return now }
	g.pruneDeliveredNotices(ctx)
	require.Equal(t, 1, count(), "the delivered notice is pruned")
	pending, err := store.PendingClaimNotices(ctx, db, "sessPending")
	require.NoError(t, err)
	require.Len(t, pending, 1, "the pending notice stays")
}
