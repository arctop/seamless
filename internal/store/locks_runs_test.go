package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// The runs of `seam lock run` (migration 079): one session's runs hold and wait
// apart, on a host lock and on a repo lock alike.

// lrLocks declares one one-slot lock of each kind.
func lrLocks(t *testing.T, db *sql.DB) map[string]core.RepoLock {
	t.Helper()
	return map[string]core.RepoLock{
		"host": lhDeclare(t, db, "example-host", "gate", 1),
		"repo": lkTestDeclare(t, db, CWDIdentity{Host: "h", RepoRoot: "/work/app"}, "land").Lock,
	}
}

// Two runs of one session take a one-slot lock one after the other: the second
// waits in a place of its own, the first's heartbeat and release touch neither,
// and the second takes the lock only once the first has let it go.
func TestLockRuns_OneSessionsRunsTakeTurns(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := lqNow()
	a := lqSession(t, db, "cc/lr-a", core.SessionActive, now)
	one, two := core.RepoLockActor{Session: a, Run: "r1"}, core.RepoLockActor{Session: a, Run: "r2"}
	for kind, l := range lrLocks(t, db) {
		t.Run(kind, func(t *testing.T) {
			ask := func(who core.RepoLockActor, at time.Time) RepoLockAcquired {
				t.Helper()
				got, err := AcquireRepoLockAs(ctx, db, l.ID, who, time.Minute, at, true)
				require.NoError(t, err)
				return got
			}
			require.False(t, ask(one, now).Queued)
			second := ask(two, now)
			require.True(t, second.Queued, "the first run's hold is not the second's heartbeat")
			require.Equal(t, 1, second.Position)

			beat := ask(one, now.Add(10*time.Second))
			require.True(t, beat.Heartbeat, "the first keeps its own")
			require.Equal(t, []core.RepoLockActor{two}, beat.Lock.Waiters, "whoever waits")
			require.True(t, ask(two, now.Add(11*time.Second)).Queued)

			// The session itself ends neither run's hold nor its place.
			_, err := ReleaseRepoLock(ctx, db, l.ID, a, now.Add(12*time.Second))
			require.ErrorIs(t, err, ErrRepoLockNotHolder)
			_, left, err := LeaveRepoLockQueue(ctx, db, l.ID, a, now.Add(12*time.Second))
			require.NoError(t, err)
			require.False(t, left)

			_, err = ReleaseRepoLockAs(ctx, db, l.ID, one, now.Add(13*time.Second))
			require.NoError(t, err)
			took := ask(two, now.Add(14*time.Second))
			require.False(t, took.Queued)
			require.False(t, took.Heartbeat)
			require.Empty(t, took.Lock.Waiters)

			// The first run's late release cannot free the second's hold.
			_, err = ReleaseRepoLockAs(ctx, db, l.ID, one, now.Add(15*time.Second))
			require.ErrorIs(t, err, ErrRepoLockNotHolder)
			cur, _, err := RepoLockByID(ctx, db, l.ID)
			require.NoError(t, err)
			require.True(t, cur.HeldBy(a, now.Add(15*time.Second)))
		})
	}
}

// A run that leaves the queue leaves only its own place.
func TestLockRuns_LeavingKeepsTheOtherRunsPlace(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := lqNow()
	a, b := lqSession(t, db, "cc/lr-a", core.SessionActive, now), lqSession(t, db, "cc/lr-b", core.SessionActive, now)
	l := lhDeclare(t, db, "example-host", "gate", 1)
	_, err := AcquireRepoLock(ctx, db, l.ID, b, time.Minute, now)
	require.NoError(t, err)
	one, two := core.RepoLockActor{Session: a, Run: "r1"}, core.RepoLockActor{Session: a, Run: "r2"}
	for i, who := range []core.RepoLockActor{one, two} {
		got, err := AcquireRepoLockAs(ctx, db, l.ID, who, time.Minute, now.Add(time.Duration(i)*time.Second), true)
		require.NoError(t, err)
		require.Equal(t, i+1, got.Position)
	}
	cur, left, err := LeaveRepoLockQueueAs(ctx, db, l.ID, one, now.Add(2*time.Second))
	require.NoError(t, err)
	require.True(t, left)
	require.Equal(t, []core.RepoLockActor{two}, cur.Waiters)

	// A session that ends takes every hold and place of its with it.
	_, err = ReleaseRepoLock(ctx, db, l.ID, b, now)
	require.NoError(t, err)
	_, err = AcquireRepoLockAs(ctx, db, l.ID, two, time.Minute, now.Add(3*time.Second), true)
	require.NoError(t, err)
	_, err = AcquireRepoLockAs(ctx, db, l.ID, one, time.Minute, now.Add(4*time.Second), true)
	require.NoError(t, err)
	n, err := ReleaseRepoLocksForSession(ctx, db, a, now.Add(5*time.Second))
	require.NoError(t, err)
	require.Equal(t, 1, n)
	cur, _, err = RepoLockByID(ctx, db, l.ID)
	require.NoError(t, err)
	require.Empty(t, cur.Holds)
	require.Empty(t, cur.Waiters)
}

// A run started while its session holds the lock itself takes that hold over,
// rather than wait for its own session; one that was queued first does not.
func TestLockRuns_ARunTakesOverItsSessionsOwnHold(t *testing.T) {
	ctx := context.Background()
	now := lqNow()
	for _, kind := range []string{"host", "repo"} {
		t.Run(kind, func(t *testing.T) {
			db := openTestDB(t)
			l := lrLocks(t, db)[kind]
			a, b := lqSession(t, db, "cc/lr-a", core.SessionActive, now), lqSession(t, db, "cc/lr-b", core.SessionActive, now)
			one, two := core.RepoLockActor{Session: a, Run: "r1"}, core.RepoLockActor{Session: a, Run: "r2"}
			_, err := AcquireRepoLock(ctx, db, l.ID, a, time.Minute, now)
			require.NoError(t, err)
			over, err := AcquireRepoLockAs(ctx, db, l.ID, one, time.Minute, now.Add(time.Second), true)
			require.NoError(t, err)
			require.True(t, over.Heartbeat)
			require.False(t, over.Reclaimed)
			waits, err := AcquireRepoLockAs(ctx, db, l.ID, two, time.Minute, now.Add(2*time.Second), true)
			require.NoError(t, err)
			require.True(t, waits.Queued, "the hold is the first run's now")
			_, err = ReleaseRepoLockAs(ctx, db, l.ID, one, now.Add(3*time.Second))
			require.NoError(t, err)
			_, _, err = LeaveRepoLockQueueAs(ctx, db, l.ID, two, now.Add(3*time.Second))
			require.NoError(t, err)

			// b holds; the run queues, then its session does, ahead of nobody.
			_, err = AcquireRepoLock(ctx, db, l.ID, b, time.Minute, now.Add(4*time.Second))
			require.NoError(t, err)
			for i, who := range []core.RepoLockActor{{Session: a}, one} {
				_, err = AcquireRepoLockAs(ctx, db, l.ID, who, time.Minute, now.Add(time.Duration(5+i)*time.Second), true)
				require.NoError(t, err)
			}
			_, err = ReleaseRepoLock(ctx, db, l.ID, b, now.Add(7*time.Second))
			require.NoError(t, err)
			_, err = AcquireRepoLock(ctx, db, l.ID, a, time.Minute, now.Add(8*time.Second))
			require.NoError(t, err)
			queued, err := AcquireRepoLockAs(ctx, db, l.ID, one, time.Minute, now.Add(9*time.Second), true)
			require.NoError(t, err)
			require.True(t, queued.Queued, "a run already in the queue keeps its place there")
			require.Equal(t, 1, queued.Position)
		})
	}
}

// Migration 079 keeps the holds and the queue of a database from before it, in
// order, as their sessions' own; the previous release's statements, which name
// their columns, run on the new schema; and a cut-back migration record
// migrates forward again.
func TestMigration079_LockRuns(t *testing.T) {
	ctx := context.Background()
	db := openPartialDB(t, 79)
	now := lqNow()
	nowStr, until := core.FormatTime(now), core.FormatTime(now.Add(time.Minute))
	_, err := db.ExecContext(ctx, `INSERT INTO repo_locks (id, name, refs, state, created_by, account, created_at, updated_at,
		kind, host, slots) VALUES ('01HOSTLOCK', 'gate', '[]', 'active', '', '', ?, ?, 'host', 'example-host', 1)`, nowStr, nowStr)
	require.NoError(t, err)
	hold := func(session string) {
		t.Helper()
		_, err := db.ExecContext(ctx, `INSERT INTO repo_lock_holds (lock_id, session_id, held_since, lease_expires_at)
			VALUES ('01HOSTLOCK', ?, ?, ?)`, session, nowStr, until)
		require.NoError(t, err)
	}
	wait := func(session string) {
		t.Helper()
		_, err := db.ExecContext(ctx, `INSERT INTO repo_lock_waiters (lock_id, session_id, queued_at, place_until)
			VALUES ('01HOSTLOCK', ?, ?, ?)`, session, nowStr, until)
		require.NoError(t, err)
	}
	hold("holder")
	for _, s := range []string{"w3", "w1", "w2"} { // one instant: the rowid keeps the order
		wait(s)
	}

	check := func(waiters ...string) {
		t.Helper()
		l, ok, err := lkLockByID(ctx, db, "01HOSTLOCK", now)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, "holder", l.Holds[0].Session)
		require.Empty(t, l.Holds[0].Run)
		require.Equal(t, waiters, lqSessions(l))
	}
	require.NoError(t, migrate(db, migrationList()))
	check("w3", "w1", "w2")
	wait("w0")
	check("w3", "w1", "w2", "w0")

	_, err = db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version >= 79`)
	require.NoError(t, err)
	require.NoError(t, migrate(db, migrationList()), "a cut-back record migrates forward again")
	check("w3", "w1", "w2", "w0")
	fresh := openTestDB(t)
	for _, table := range []string{"repo_locks", "repo_lock_holds", "repo_lock_waiters"} {
		require.Equal(t, wgColumns(t, db, table), wgColumns(t, fresh, table), table)
	}
}

// IsFault tells the database's failure to answer from what it answered.
func TestIsFault(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	_, err := db.ExecContext(ctx, `SELECT 1 FROM no_such_table`)
	require.Error(t, err)
	require.True(t, IsFault(fmt.Errorf("store.X: %w", err)), "a SQLite error")
	require.True(t, IsFault(fmt.Errorf("store.X: %w", context.DeadlineExceeded)), "a query out of time")
	for _, answer := range []error{nil, ErrRepoLockNotFound, ErrRepoLockHeld, sql.ErrNoRows, context.Canceled, errors.New("no")} {
		require.False(t, IsFault(answer), "%v", answer)
	}
}
