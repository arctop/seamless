package store

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// lhDeclare declares an active host lock and returns it.
func lhDeclare(t *testing.T, db *sql.DB, host, name string, slots int, projects ...string) core.RepoLock {
	t.Helper()
	out, err := DeclareHostLock(context.Background(), db, HostLockDeclaration{
		Name: name, Host: host, Slots: slots, Projects: projects, State: core.RepoLockActive,
	}, lkNow)
	require.NoError(t, err)
	return out.Lock
}

// lhHolders lists the sessions holding the lock live at now.
func lhHolders(t *testing.T, db *sql.DB, id string, now time.Time) []string {
	t.Helper()
	l, ok, err := RepoLockByID(context.Background(), db, id)
	require.NoError(t, err)
	require.True(t, ok)
	var out []string
	for _, h := range l.LiveHolds(now) {
		out = append(out, h.Session)
	}
	return out
}

// A host lock is declared once per machine and name. The machine is keyed in
// one form, so the names it answers to as the network changes are one lock;
// a second declaration returns the first unchanged, and a host lock answers to
// no repository identity.
func TestDeclareHostLock_OncePerMachineAndName(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	first, err := DeclareHostLock(ctx, db, HostLockDeclaration{Name: "gate", Host: "Example-Host.local", Slots: 2,
		Projects: []string{"example-ops"}, State: core.RepoLockActive}, lkNow)
	require.NoError(t, err)
	require.True(t, first.Created)
	l := first.Lock
	require.Equal(t, core.RepoLockKindHost, l.Kind)
	require.Equal(t, "example-host", l.Host)
	require.Equal(t, 2, l.Slots)
	require.Empty(t, l.Refs, "a host lock guards no refs")
	require.Empty(t, l.Aliases)
	require.Equal(t, []string{"example-ops"}, l.Projects)
	require.Equal(t, "example-host gate", l.Label())
	require.Equal(t, "HOST example-host gate", l.Title())

	again, err := DeclareHostLock(ctx, db, HostLockDeclaration{Name: "gate", Host: "example-host", Slots: 5,
		State: core.RepoLockActive}, lkNow)
	require.NoError(t, err)
	require.False(t, again.Created)
	require.Equal(t, l.ID, again.Lock.ID)
	require.Equal(t, 2, again.Lock.Slots, "a second declaration changes nothing")

	got, ok, err := ResolveHostLock(ctx, db, "EXAMPLE-HOST.lan", "gate")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, l.ID, got.ID)
	_, ok, err = ResolveHostLock(ctx, db, "other-host", "gate")
	require.NoError(t, err)
	require.False(t, ok, "another machine's lock of the same name is another lock")

	// A repository lock of the same name is another lock, and a repository's
	// locks never include a host lock.
	repo := lkTestDeclare(t, db, CWDIdentity{Host: "example-host", RepoRoot: "/work/app"}, "gate")
	require.True(t, repo.Created)
	require.NotEqual(t, l.ID, repo.Lock.ID)
	mine, err := RepoLocksFor(ctx, db, lkAliases(t, CWDIdentity{Host: "example-host", RepoRoot: "/work/app"}))
	require.NoError(t, err)
	require.Len(t, mine, 1)
	require.Equal(t, repo.Lock.ID, mine[0].ID)

	hosts, err := HostLocks(ctx, db, "example-host.local")
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	all, err := HostLocks(ctx, db, "")
	require.NoError(t, err)
	require.Len(t, all, 1)
	every, err := ListRepoLocks(ctx, db)
	require.NoError(t, err)
	require.Len(t, every, 2, "the registry lists both kinds")
}

// Concurrent declarations of one machine's lock make one lock.
func TestDeclareHostLock_ConcurrentDeclarationsMakeOneLock(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	var wg sync.WaitGroup
	ids := make([]string, 8)
	errs := make([]error, 8)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := DeclareHostLock(ctx, db, HostLockDeclaration{Name: "gate", Host: "example-host", State: core.RepoLockActive}, lkNow)
			ids[i], errs[i] = out.Lock.ID, err
		}()
	}
	wg.Wait()
	for i := range ids {
		require.NoError(t, errs[i])
		require.Equal(t, ids[0], ids[i])
	}
	n, _, err := CountRepoLocks(ctx, db)
	require.NoError(t, err)
	require.Equal(t, 1, n)
}

// A declaration DeclareHostLock cannot store is refused; a restricted
// account's waits for the owner, whose own declaration of it is refused.
func TestDeclareHostLock_RefusesAndWaits(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	for _, tc := range []struct {
		name string
		d    HostLockDeclaration
		want error
	}{
		{"no host", HostLockDeclaration{Name: "gate", State: core.RepoLockActive}, core.ErrLockHost},
		{"a host with a slash", HostLockDeclaration{Name: "gate", Host: "a/b", State: core.RepoLockActive}, core.ErrLockHost},
		{"a bad name", HostLockDeclaration{Name: "Gate", Host: "h", State: core.RepoLockActive}, core.ErrRepoLockName},
		{"too many slots", HostLockDeclaration{Name: "gate", Host: "h", Slots: core.MaxHostLockSlots + 1, State: core.RepoLockActive}, ErrHostLockSlots},
		{"negative slots", HostLockDeclaration{Name: "gate", Host: "h", Slots: -1, State: core.RepoLockActive}, ErrHostLockSlots},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DeclareHostLock(ctx, db, tc.d, lkNow)
			require.ErrorIs(t, err, tc.want)
		})
	}

	req, err := DeclareHostLock(ctx, db, HostLockDeclaration{Name: "gate", Host: "h", Projects: []string{"example-ops"},
		State: core.RepoLockRequested, Account: "example-agent"}, lkNow)
	require.NoError(t, err)
	require.Equal(t, core.RepoLockRequested, req.Lock.State)
	_, err = AcquireRepoLock(ctx, db, req.Lock.ID, "sessA", time.Minute, lkNow)
	require.ErrorIs(t, err, ErrRepoLockRequested, "nobody holds a declaration waiting for the owner")
	_, err = DeclareHostLock(ctx, db, HostLockDeclaration{Name: "gate", Host: "h", State: core.RepoLockActive}, lkNow)
	require.ErrorIs(t, err, ErrRepoLockRequested)
	_, err = ApproveRepoLock(ctx, db, req.Lock.ID, lkNow)
	require.NoError(t, err)
	_, err = AcquireRepoLock(ctx, db, req.Lock.ID, "sessA", time.Minute, lkNow)
	require.NoError(t, err)
}

// Slots sessions hold a host lock at once; the next is refused while every
// slot is live, joins the queue with wait, and takes the first slot freed. A
// heartbeat keeps when the hold began.
func TestHostLock_SlotsAndTheQueue(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := lqNow()
	a := lqSession(t, db, "cc/lh-a", core.SessionActive, now)
	b := lqSession(t, db, "cc/lh-b", core.SessionActive, now)
	c := lqSession(t, db, "cc/lh-c", core.SessionActive, now)
	d := lqSession(t, db, "cc/lh-d", core.SessionActive, now)
	l := lhDeclare(t, db, "example-host", "gate", 2)

	for _, s := range []string{a, b} {
		got, err := AcquireRepoLock(ctx, db, l.ID, s, time.Minute, now)
		require.NoError(t, err)
		require.False(t, got.Heartbeat)
	}
	require.ElementsMatch(t, []string{a, b}, lhHolders(t, db, l.ID, now))
	refused, err := AcquireRepoLock(ctx, db, l.ID, c, time.Minute, now)
	require.ErrorIs(t, err, ErrRepoLockHeld)
	require.True(t, refused.Lock.Full(now))

	queued, err := AcquireRepoLockWaiting(ctx, db, l.ID, c, time.Minute, now, true)
	require.NoError(t, err)
	require.True(t, queued.Queued)
	require.Equal(t, 1, queued.Position)
	queuedD, err := AcquireRepoLockWaiting(ctx, db, l.ID, d, time.Minute, now, true)
	require.NoError(t, err)
	require.Equal(t, 2, queuedD.Position)

	// A heartbeat keeps the hold's start.
	beat, err := AcquireRepoLock(ctx, db, l.ID, a, 2*time.Minute, now.Add(10*time.Second))
	require.NoError(t, err)
	require.True(t, beat.Heartbeat)
	h, ok := beat.Lock.HoldOf(core.RepoLockActor{Session: a})
	require.True(t, ok)
	require.Equal(t, now, h.HeldSince)
	require.Equal(t, now.Add(10*time.Second+2*time.Minute), h.LeaseExpiresAt)

	// One slot frees: only the head of the queue may take it.
	_, err = ReleaseRepoLock(ctx, db, l.ID, b, now)
	require.NoError(t, err)
	barge, err := AcquireRepoLock(ctx, db, l.ID, d, time.Minute, now)
	require.ErrorIs(t, err, ErrRepoLockQueued, "no barging past the head")
	require.Equal(t, 2, barge.Position)
	took, err := AcquireRepoLockWaiting(ctx, db, l.ID, c, time.Minute, now, true)
	require.NoError(t, err)
	require.False(t, took.Queued)
	require.ElementsMatch(t, []string{a, c}, lhHolders(t, db, l.ID, now))
	require.Equal(t, []string{d}, lqWaiters(t, db, l.ID), "the grant left the queue")

	// A session that holds no slot cannot release one.
	_, err = ReleaseRepoLock(ctx, db, l.ID, d, now)
	require.ErrorIs(t, err, ErrRepoLockNotHolder)
}

// A lapsed hold is still its holder's (its heartbeat refreshes it) until
// another session takes a slot: the take ends every lapsed hold and tells
// each holder once, in a host lock's words.
func TestHostLock_ATakeEndsLapsedHoldsAndTellsThem(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	l := lhDeclare(t, db, "example-host", "gate", 1)

	_, err := AcquireRepoLock(ctx, db, l.ID, "sessA", time.Minute, lkNow)
	require.NoError(t, err)
	late := lkNow.Add(2 * time.Minute)
	beat, err := AcquireRepoLock(ctx, db, l.ID, "sessA", time.Minute, late)
	require.NoError(t, err, "nobody took the lapsed slot: it is still A's")
	require.True(t, beat.Heartbeat)

	took, err := AcquireRepoLock(ctx, db, l.ID, "sessB", time.Minute, late.Add(2*time.Minute))
	require.NoError(t, err)
	require.True(t, took.Reclaimed)
	require.Equal(t, "sessA", took.PriorHolder)
	pending, err := PendingClaimNotices(ctx, db, "sessA")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	n := pending[0]
	require.Equal(t, ClaimResourceHostLock, n.Kind)
	require.Equal(t, l.ID, n.ResourceID)
	require.Equal(t, "example-host gate", n.Label)
	require.Equal(t, "sessB", n.NewHolder)
	require.Equal(t, ClaimLostReclaimed, n.Reason)
	text := n.Text("cc/taker")
	require.Contains(t, text, "Lock lost: your hold on host lock "+l.ID+" (example-host gate) lapsed at ")
	require.Contains(t, text, "with locks_acquire kind=host")
	require.NotContains(t, text, "project")
	require.NotContains(t, text, "global scope")

	_, err = AcquireRepoLock(ctx, db, l.ID, "sessA", time.Minute, late.Add(2*time.Minute))
	require.ErrorIs(t, err, ErrRepoLockHeld, "A's hold ended: it waits like anyone")
}

// A host lock's hold keeps its session live until it lapses, as a repo lock's
// does, and ends with the session.
func TestHostLock_HoldKeepsItsSessionLiveAndEndsWithIt(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := time.Now().UTC().Truncate(time.Second)
	const idle = 45 * time.Minute
	holder := clSession(t, db, "cc/gating", "example-ops", core.SessionActive, now.Add(-2*time.Hour))
	l := lhDeclare(t, db, "example-host", "gate", 1)
	_, err := AcquireRepoLock(ctx, db, l.ID, holder, 30*time.Minute, now)
	require.NoError(t, err)

	sess, ok, err := SessionByID(ctx, db, holder)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotNil(t, sess.HeldUntil)
	require.Equal(t, now.Add(30*time.Minute), *sess.HeldUntil)
	expired, err := ExpireIdleSessions(ctx, db, now, idle)
	require.NoError(t, err)
	require.Empty(t, expired, "a live host hold keeps its quiet session")

	n, err := ReleaseRepoLocksForSession(ctx, db, holder, now)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Empty(t, lhHolders(t, db, l.ID, now))
	sess, _, err = SessionByID(ctx, db, holder)
	require.NoError(t, err)
	require.Nil(t, sess.HeldUntil)
}

// The reaper ends only a reaped session's lapsed host holds, and tells it;
// the owner's force-release ends every hold and tells each holder.
func TestHostLock_ReaperAndForceRelease(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	l := lhDeclare(t, db, "example-host", "gate", 2)
	_, err := AcquireRepoLock(ctx, db, l.ID, "sessA", time.Minute, lkNow)
	require.NoError(t, err)
	_, err = AcquireRepoLock(ctx, db, l.ID, "sessB", time.Hour, lkNow)
	require.NoError(t, err)

	later := lkNow.Add(5 * time.Minute)
	n, err := ReleaseReapedRepoLocks(ctx, db, "sessB", later)
	require.NoError(t, err)
	require.Zero(t, n, "B's hold is live")
	n, err = ReleaseReapedRepoLocks(ctx, db, "sessA", later)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	pending, err := PendingClaimNotices(ctx, db, "sessA")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.Equal(t, ClaimLostReaped, pending[0].Reason)
	require.Equal(t, ClaimResourceHostLock, pending[0].Kind)

	_, err = AcquireRepoLock(ctx, db, l.ID, "sessC", time.Hour, later)
	require.NoError(t, err)
	freed, err := ForceReleaseRepoLock(ctx, db, l.ID, later)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"sessB", "sessC"}, freed.PriorHolders)
	require.Empty(t, freed.Lock.Holds)
	for _, s := range []string{"sessB", "sessC"} {
		got, err := PendingClaimNotices(ctx, db, s)
		require.NoError(t, err)
		require.Len(t, got, 1, s)
		require.Equal(t, ClaimLostReleased, got[0].Reason)
	}
	_, err = ForceReleaseRepoLock(ctx, db, l.ID, later)
	require.ErrorIs(t, err, ErrRepoLockFree)
}

// Concurrent takes never hold more slots than the lock has.
func TestHostLock_ConcurrentTakesNeverExceedSlots(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	l := lhDeclare(t, db, "example-host", "gate", 3)
	var wg sync.WaitGroup
	won := make([]bool, 12)
	for i := range won {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := core.NewID()
			require.NoError(t, err)
			_, err = AcquireRepoLock(ctx, db, l.ID, id, time.Minute, lkNow)
			won[i] = err == nil
		}()
	}
	wg.Wait()
	n := 0
	for _, w := range won {
		if w {
			n++
		}
	}
	require.Equal(t, 3, n)
	require.Len(t, lhHolders(t, db, l.ID, lkNow), 3)
}
