package gardener

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The upkeep records access.expired once for a tab grant whose end passed
// unrevoked (plan dispatcher-hub, DA-T3): not before the end, not again on a
// second sweep, never for a revoked one or an owner's grant, and not at all
// with no recorder (the transport's judgment records it then).
func TestRecordTabExpiries_OncePerUnrevokedEnd(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	for _, slug := range []string{"example-co-app", "example-co-vault"} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	grant := func(account, processKey, session string) store.AccessGrant {
		t.Helper()
		a, err := store.CreateGrantRequest(ctx, db, store.GrantRequest{Project: "example-co-vault", From: "example-co-app",
			Lease: time.Hour, TTL: time.Hour, PeerUID: 541, PeerPID: 20, ProcessKey: processKey, Program: "claude",
			SessionID: session, SessionName: "_example_dispatch:cc/" + session, Access: store.GrantAccessWrite,
			Account: account}, now)
		require.NoError(t, err)
		g, err := store.GrantAccessApprove(ctx, db, a.ID, a.Challenge, "owner", time.Hour, store.GrantAccessWrite, now)
		require.NoError(t, err)
		return g
	}
	lapses := grant("_example_dispatch", "boot:20:200", "sess-a")
	cut := grant("_example_dispatch", "boot:30:300", "sess-b")
	require.NoError(t, store.RevokeAccessGrant(ctx, db, cut.ID, store.LeaseRevokedOwner, now.Add(time.Minute)))
	owners := grant("", "boot:40:400", "sess-c")

	expired := func() []core.Event {
		t.Helper()
		evs, err := events.NewRecorder(db).ByKinds(ctx, []core.EventKind{core.EventAccessExpired}, "", "", 10)
		require.NoError(t, err)
		return evs
	}
	at := func(rec *events.Recorder, when time.Time) {
		g := New(db, nil, nil, nil, rec, Config{}, slog.Default())
		g.now = func() time.Time { return when }
		g.recordTabExpiries(ctx)
	}
	rec := events.NewRecorder(db)
	at(rec, now.Add(59*time.Minute))
	require.Empty(t, expired(), "nothing has ended yet")
	at(nil, now.Add(2*time.Hour))
	require.Empty(t, expired())
	row, err := store.AccessGrantByID(ctx, db, lapses.ID)
	require.NoError(t, err)
	require.Nil(t, row.ExpiryRecordedAt, "with no recorder the marker stays for the transport")

	at(rec, now.Add(2*time.Hour))
	got := expired()
	require.Len(t, got, 1)
	require.Equal(t, lapses.ApprovalID, got[0].ItemID)
	require.Equal(t, "sess-a", got[0].SessionID)
	require.Equal(t, "example-co-vault", got[0].ProjectSlug)
	require.Equal(t, lapses.ID, got[0].Payload["grant"])
	require.Equal(t, "_example_dispatch", got[0].Payload["account"])
	require.Equal(t, core.FormatTime(now.Add(time.Hour)), got[0].Payload["ended_at"])

	at(rec, now.Add(3*time.Hour))
	require.Len(t, expired(), 1, "a second sweep records nothing")
	marked, err := store.MarkTabGrantExpired(ctx, db, lapses.ID, now.Add(3*time.Hour))
	require.NoError(t, err)
	require.False(t, marked, "nor does a judgment after it")
	for _, id := range []string{cut.ID, owners.ID} {
		row, err := store.AccessGrantByID(ctx, db, id)
		require.NoError(t, err)
		require.Nil(t, row.ExpiryRecordedAt, "a revoked grant and an owner's grant are never recorded")
	}
}
