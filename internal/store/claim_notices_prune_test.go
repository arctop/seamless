package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The prune takes only delivered notices older than the cutoff: a pending one
// stays however old, and so does one delivered after the cutoff.
func TestPruneDeliveredClaimNotices_TakesOnlyOldDeliveredRows(t *testing.T) {
	ctx := context.Background()
	db, err := OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	old := now.AddDate(0, 0, -40)

	require.NoError(t, RecordClaimNotice(ctx, db, clNotice("sessOld", old)))     // delivered 40 days ago
	require.NoError(t, RecordClaimNotice(ctx, db, clNotice("sessRecent", old)))  // delivered yesterday
	require.NoError(t, RecordClaimNotice(ctx, db, clNotice("sessPending", old))) // never delivered
	got, err := DeliverClaimNotices(ctx, db, []string{"sessOld"}, old.Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, got, 1)
	got, err = DeliverClaimNotices(ctx, db, []string{"sessRecent"}, now.AddDate(0, 0, -1))
	require.NoError(t, err)
	require.Len(t, got, 1)

	n, err := PruneDeliveredClaimNotices(ctx, db, now.AddDate(0, 0, -30))
	require.NoError(t, err)
	require.EqualValues(t, 1, n, "only the notice delivered before the cutoff")

	left := func() []string {
		rows, err := db.QueryContext(ctx, `SELECT session_id FROM claim_notices ORDER BY session_id`)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		var ids []string
		for rows.Next() {
			var s string
			require.NoError(t, rows.Scan(&s))
			ids = append(ids, s)
		}
		require.NoError(t, rows.Err())
		return ids
	}
	require.Equal(t, []string{"sessPending", "sessRecent"}, left())

	pending, err := PendingClaimNotices(ctx, db, "sessPending")
	require.NoError(t, err)
	require.Len(t, pending, 1, "a pending notice survives the prune")

	n, err = PruneDeliveredClaimNotices(ctx, db, now.AddDate(0, 0, -30))
	require.NoError(t, err)
	require.Zero(t, n, "a second prune finds nothing")
}
