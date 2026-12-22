package console

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// leasedStream is an event stream's context opened by one agent process on
// the owner's socket, under the leases that process holds right now.
type leasedStream struct {
	lc    *lockedConsole
	agent access.ProcessToken
}

func (ls leasedStream) lease(t *testing.T) store.AccessLease {
	t.Helper()
	ctx := context.Background()
	a, err := store.CreateAccessApproval(ctx, ls.lc.db, store.AccessRequest{Project: lockedSlug, Kind: store.AccessKindRequest,
		Lease: time.Hour, TTL: time.Minute, PeerUID: 501, PeerPID: ls.agent.PID, ProcessKey: ls.agent.Key()}, time.Now())
	require.NoError(t, err)
	l, err := store.ApproveAccessFor(ctx, ls.lc.db, a.ID, a.Challenge, "daemon-account", time.Hour, time.Now())
	require.NoError(t, err)
	return l
}

func (ls leasedStream) open(t *testing.T) context.Context {
	t.Helper()
	v, ok := ls.lc.policy.PeerChainView(501, []access.ProcessToken{ls.agent})
	require.True(t, ok)
	rows, err := store.ActiveAccessLeasesFor(context.Background(), ls.lc.db, []string{ls.agent.Key()}, time.Now())
	require.NoError(t, err)
	v = v.WithLeases(time.Now(), store.AccessLeases(rows))
	req := httptest.NewRequest(http.MethodGet, "/console/events", nil)
	req = req.WithContext(access.WithView(req.Context(), v))
	return ls.lc.cs.withReach(req, credBearer).Context()
}

// The live feed follows the lease as it follows the unlock: an event of the
// locked project reaches a stream opened under a lease of it, and stops the
// moment that lease is revoked, on the stream already open. What the lease
// never decided keeps passing: an open project's events on that stream, and
// another process's stream under its own lease.
func TestLockedConsole_LiveFeedFollowsTheLease(t *testing.T) {
	lc := newLockedConsole(t)
	ctx := context.Background()
	const boot = "6c2f1a3e-0b7d-4c55-9a51-3d8f00a1b2c3"
	one := leasedStream{lc, access.ProcessToken{PID: 200, Version: 2000, Boot: boot}}
	two := leasedStream{lc, access.ProcessToken{PID: 300, Version: 3000, Boot: boot}}
	none := leasedStream{lc, access.ProcessToken{PID: 400, Version: 4000, Boot: boot}}
	held := one.lease(t)
	two.lease(t)
	record := func(project, tool string) core.Event {
		id, err := lc.rec.Record(ctx, core.Event{Kind: core.EventToolCall, ProjectSlug: project, Payload: map[string]any{"tool": tool}})
		require.NoError(t, err)
		ev, ok, err := lc.rec.ByID(ctx, id)
		require.NoError(t, err)
		require.True(t, ok)
		return ev
	}

	stream, other, unleased := one.open(t), two.open(t), none.open(t)
	require.False(t, reachOf(stream).until.IsZero(), "the stream ends with the lease")
	before, open := record(lockedSlug, "recall"), record(openSlug, "recall")
	require.True(t, lc.cs.liveEventVisible(stream, before))
	require.True(t, lc.cs.liveEventVisible(other, before))
	require.False(t, lc.cs.liveEventVisible(unleased, before), "a stream with no lease never read it")
	for _, s := range []context.Context{stream, other, unleased} {
		require.True(t, lc.cs.liveEventVisible(s, open))
	}

	require.NoError(t, store.RevokeAccessLease(ctx, lc.db, held.ID, store.LeaseRevokedOwner, time.Now()))
	after, openAfter := record(lockedSlug, "memory_read"), record(openSlug, "memory_read")
	require.False(t, lc.cs.liveEventVisible(stream, after), "revoked: the open stream stops passing the project's events")
	require.False(t, lc.cs.liveEventVisible(stream, before), "an earlier event of it is refused as well")
	require.True(t, lc.cs.liveEventVisible(stream, openAfter), "an open project's events still pass")
	require.True(t, lc.cs.liveEventVisible(other, after), "another process's lease is its own")
	require.False(t, lc.cs.liveEventVisible(unleased, after))
	row, signal := reducedAccessRequestRow(after)
	require.False(t, signal, "a refused event of the project is dropped whole: %v", row)

	// A new lease for the same process opens the project again on the
	// stream it had open, as a new request would be judged.
	one.lease(t)
	require.True(t, lc.cs.liveEventVisible(stream, after))
}

// A browser's console unlock is not a lease's to close: its stream passes
// the unlocked project's events whatever happens to an agent's lease of it.
func TestLockedConsole_LiveFeedUnlockOutlivesALease(t *testing.T) {
	lc := newLockedConsole(t)
	ctx := context.Background()
	agent := leasedStream{lc, access.ProcessToken{PID: 200, Version: 2000, Boot: "6c2f1a3e-0b7d-4c55-9a51-3d8f00a1b2c3"}}
	held := agent.lease(t)
	cookie := lc.unlockByTerminal(t)
	req := lc.browser(http.MethodGet, "/console/events", cookie, nil)
	req = req.WithContext(access.WithView(req.Context(), lc.policy.OwnerView()))
	browser := lc.cs.withReach(req, credCookie).Context()

	id, err := lc.rec.Record(ctx, core.Event{Kind: core.EventToolCall, ProjectSlug: lockedSlug, Payload: map[string]any{"tool": "recall"}})
	require.NoError(t, err)
	ev, ok, err := lc.rec.ByID(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, lc.cs.liveEventVisible(browser, ev))
	require.NoError(t, store.RevokeAccessLease(ctx, lc.db, held.ID, store.LeaseRevokedOwner, time.Now()))
	require.True(t, lc.cs.liveEventVisible(browser, ev), "the unlock still opens it")
}
