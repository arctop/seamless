package console

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

// streamRun is one event stream served by the handler itself, under a context
// withReach judged.
type streamRun struct {
	mu     sync.Mutex
	header http.Header
	body   strings.Builder
	up     chan struct{} // closed at the first write: the stream subscribed before it
	done   chan struct{}
}

func (r *streamRun) Header() http.Header { return r.header }
func (r *streamRun) WriteHeader(int)     {}
func (r *streamRun) Flush()              {}

func (r *streamRun) Write(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.body.Len() == 0 {
		close(r.up)
	}
	return r.body.Write(b)
}

func serveStream(t *testing.T, lc *lockedConsole, ctx context.Context) *streamRun {
	t.Helper()
	return serveStreamAs(t, lc, ctx, "")
}

// serveStreamAs is serveStream for a request with that Accept header: a page's
// own stream, which carries the counts too, asks for text/event-stream.
func serveStreamAs(t *testing.T, lc *lockedConsole, ctx context.Context, accept string) *streamRun {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	run := &streamRun{header: http.Header{}, up: make(chan struct{}), done: make(chan struct{})}
	req := httptest.NewRequest(http.MethodGet, "/console/events", nil).WithContext(ctx)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	go func() {
		defer close(run.done)
		lc.cs.sse(run, req)
	}()
	t.Cleanup(func() { cancel(); <-run.done })
	<-run.up
	return run
}

// text is what the stream has sent so far.
func (r *streamRun) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.body.String()
}

func (r *streamRun) ended(within time.Duration) bool {
	select {
	case <-r.done:
		return true
	case <-time.After(within):
		return false
	}
}

// A stream ends once a lease it was opened under is gone: at the next event,
// which it does not send -- one the daemon recorded with no project of its
// own, about a session of the leased project, included -- or, with none, at
// the next ping. One whose lease stands, and one that never had a lease, go
// on, whatever else ends.
func TestLockedConsole_LiveFeedEndsWithTheLease(t *testing.T) {
	const boot = "6c2f1a3e-0b7d-4c55-9a51-3d8f00a1b2c3"
	for _, quiet := range []bool{false, true} {
		t.Run(map[bool]string{false: "at an event", true: "at a ping"}[quiet], func(t *testing.T) {
			lc := newLockedConsole(t)
			lc.cs.pingEvery = map[bool]time.Duration{false: time.Hour, true: 5 * time.Millisecond}[quiet]
			ctx := context.Background()
			one := leasedStream{lc, access.ProcessToken{PID: 200, Version: 2000, Boot: boot}}
			two := leasedStream{lc, access.ProcessToken{PID: 300, Version: 3000, Boot: boot}}
			none := leasedStream{lc, access.ProcessToken{PID: 400, Version: 4000, Boot: boot}}
			held := one.lease(t)
			two.lease(t)
			ended, stands, unleased := serveStream(t, lc, one.open(t)), serveStream(t, lc, two.open(t)), serveStream(t, lc, none.open(t))
			if quiet {
				require.False(t, ended.ended(50*time.Millisecond), "the lease stands, so pings do not end it")
			}
			require.NoError(t, store.RevokeAccessLease(ctx, lc.db, held.ID, store.LeaseRevokedOwner, time.Now()))
			if !quiet {
				_, err := lc.rec.Record(ctx, core.Event{Kind: core.EventToolCall, SessionID: "01M8000000000000000000SESS",
					Payload: map[string]any{"tool": "a-tool-of-no-project"}})
				require.NoError(t, err)
			}
			require.True(t, ended.ended(5*time.Second))
			require.NotContains(t, ended.body.String(), "a-tool-of-no-project")
			require.False(t, stands.ended(50*time.Millisecond), "another process's lease is its own")
			require.False(t, unleased.ended(time.Millisecond))
		})
	}
}

// A page's stream reads its badges again a moment after an event. A lease
// revoked in that moment ends the stream there, before the badges are read
// through what it opened: no event and no ping has to come first.
func TestLockedConsole_LiveFeedEndsAtARecount(t *testing.T) {
	const boot = "6c2f1a3e-0b7d-4c55-9a51-3d8f00a1b2c3"
	lc := newLockedConsole(t)
	lc.cs.pingEvery = time.Hour
	ctx := context.Background()
	one := leasedStream{lc, access.ProcessToken{PID: 200, Version: 2000, Boot: boot}}
	two := leasedStream{lc, access.ProcessToken{PID: 300, Version: 3000, Boot: boot}}
	held := one.lease(t)
	two.lease(t)
	ended := serveStreamAs(t, lc, one.open(t), "text/event-stream")
	stands := serveStreamAs(t, lc, two.open(t), "text/event-stream")
	id, err := lc.rec.Record(ctx, core.Event{Kind: core.EventMemoryWritten, ProjectSlug: lockedSlug})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return strings.Contains(ended.text(), id) }, 5*time.Second, time.Millisecond,
		"the lease stands, so the event is sent and the badges are to be read again")
	require.NoError(t, store.RevokeAccessLease(ctx, lc.db, held.ID, store.LeaseRevokedOwner, time.Now()))
	require.True(t, ended.ended(5*time.Second))
	require.Equal(t, 1, strings.Count(ended.text(), "event: "+sseCountsEvent+"\n"), "the counts it opened with, and none after the lease")
	require.False(t, stands.ended(50*time.Millisecond), "another process's lease is its own")
}

// Locking a project again ends the streams of the browser it was unlocked in,
// and no other browser's.
func TestLockedConsole_LiveFeedEndsWithTheUnlock(t *testing.T) {
	lc := newLockedConsole(t)
	ctx := context.Background()
	open := func(cookie string) context.Context {
		req := lc.browser(http.MethodGet, "/console/events", cookie, nil)
		return lc.cs.withReach(req.WithContext(access.WithView(req.Context(), lc.policy.OwnerView())), credCookie).Context()
	}
	cookie := lc.unlockByTerminal(t)
	unlocked, locked := open(cookie), open("")
	require.True(t, lc.cs.reachStands(unlocked))
	live, err := store.LiveConsoleUnlocks(ctx, lc.db, lc.tokenHash(t, cookie), time.Now())
	require.NoError(t, err)
	_, err = store.EndConsoleUnlock(ctx, lc.db, live[0].ID, store.ConsoleUnlockEndLocked, time.Now())
	require.NoError(t, err)
	require.False(t, lc.cs.reachStands(unlocked))
	require.True(t, lc.cs.reachStands(locked))
	require.True(t, lc.cs.reachStands(ctx), "a console with nothing locked asks nothing")
}
