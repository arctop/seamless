package store

// The repo lock queue (plan repo-locks, step RL5, migration 048): the sessions
// waiting for a lock, first come, first served. While a lock has waiters, only
// the head of the queue takes it (AcquireRepoLockAs); everyone else is
// refused with the head and their own place. The grant is an ordinary hold, so
// every other surface sees an ordinary holder. A place is a session's, or one
// of its runs' (core.RepoLockActor), each apart.
//
// A waiter counts only while a grant could still reach it: its place has not
// lapsed (it asked again within core.RepoLockWaitLease), and its session is
// live (core.Session.LiveAsOf, here in its SQL form, sessionLive). The rows
// that fail either are skipped by every read (core.RepoLock.Waiters) and
// pruned by the writes that read the queue.
//
// The session's liveness is judged with core.SessionIdleTTL, LiveAsOf's own
// fallback: the readers that fill Waiters take no threshold. The configured
// threshold reaches the queue through the reaper, which expires an idle
// session -- and a session that is not active is skipped at once.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// ErrRepoLockQueued is an acquire refused because the lock's queue puts
// another session first: the lock is free, or its hold lapsed, and the head
// takes it next. The refusal carries the lock (its Waiters, the head first)
// and the caller's own place (RepoLockAcquired.Position; 0 for none).
var ErrRepoLockQueued = errors.New("lock queued: another session is next")

// lqLapsedWaiter matches a repo_lock_waiters row a grant can no longer reach
// at the bound instant: a place that lapsed, or a session that ended or is not
// live. A session the reading handle does not show (the console's filtered
// view hides a locked project's sessions) is judged by its place alone. Three
// binds: now, the idle cutoff, now.
const lqLapsedWaiter = `(repo_lock_waiters.place_until <= ? OR EXISTS (SELECT 1 FROM sessions
	WHERE sessions.id = repo_lock_waiters.session_id AND NOT ` + sessionLive + `))`

// lqBinds are lqLapsedWaiter's binds at now.
func lqBinds(now time.Time) []any {
	nowStr := core.FormatTime(now.UTC())
	return []any{nowStr, core.FormatTime(now.Add(-core.SessionIdleTTL).UTC()), nowStr}
}

// lqAttachWaiters fills each lock's Waiters with the sessions a grant could
// still reach at now, head first. ids and in are lkLocks' lock ids and their
// placeholder list.
func lqAttachWaiters(ctx context.Context, q lkQuerier, out []core.RepoLock, ids []any, in string, now time.Time) error {
	at := make(map[string]int, len(out))
	for i, l := range out {
		at[l.ID] = i
	}
	args := append(append([]any{}, ids...), lqBinds(now)...)
	rows, err := q.QueryContext(ctx, `SELECT lock_id, session_id, run_id FROM repo_lock_waiters
		WHERE lock_id IN `+in+` AND NOT `+lqLapsedWaiter+`
		ORDER BY lock_id, queued_at, rowid`, args...)
	if err != nil {
		return fmt.Errorf("lock waiters: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			lockID string
			who    core.RepoLockActor
		)
		if err := rows.Scan(&lockID, &who.Session, &who.Run); err != nil {
			return fmt.Errorf("lock waiters: %w", err)
		}
		if i, ok := at[lockID]; ok {
			out[i].Waiters = append(out[i].Waiters, who)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("lock waiters: %w", err)
	}
	return nil
}

// lqPrune deletes the lock's waiters a grant can no longer reach at now, so a
// place that lapsed rejoins at the back when its session asks again.
func lqPrune(ctx context.Context, q lkQuerier, lockID string, now time.Time) error {
	args := append([]any{lockID}, lqBinds(now)...)
	if _, err := q.ExecContext(ctx, `DELETE FROM repo_lock_waiters WHERE lock_id = ? AND `+lqLapsedWaiter, args...); err != nil {
		return fmt.Errorf("prune lock waiters: %w", err)
	}
	return nil
}

// lqLeave deletes who's place in the lock's queue, if it has one.
func lqLeave(ctx context.Context, q lkQuerier, lockID string, who core.RepoLockActor) error {
	if _, err := q.ExecContext(ctx, `DELETE FROM repo_lock_waiters WHERE lock_id = ? AND session_id = ? AND run_id = ?`,
		lockID, who.Session, who.Run); err != nil {
		return fmt.Errorf("leave lock queue: %w", err)
	}
	return nil
}

// lqJoin gives who a place in the lock's queue that lasts
// core.RepoLockWaitLease from now: it keeps the place it holds (queued is its
// current 1-based place, 0 for none), or joins at the back. It returns the
// place's end.
func lqJoin(ctx context.Context, q lkQuerier, lockID string, who core.RepoLockActor, queued int, now time.Time) (time.Time, error) {
	until := now.Add(core.RepoLockWaitLease).UTC()
	untilStr := core.FormatTime(until)
	if queued > 0 {
		res, err := q.ExecContext(ctx, `UPDATE repo_lock_waiters SET place_until = ? WHERE lock_id = ? AND session_id = ? AND run_id = ?`,
			untilStr, lockID, who.Session, who.Run)
		if err != nil {
			return time.Time{}, fmt.Errorf("keep lock queue place: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return time.Time{}, fmt.Errorf("keep lock queue place: rows affected: %w", err)
		}
		if n == 1 {
			return until, nil
		}
	}
	// No place, or one pruned after the look: a new one, at the back. A row
	// that survived as unreachable (its session not live) is replaced, so the
	// insert never collides.
	if err := lqLeave(ctx, q, lockID, who); err != nil {
		return time.Time{}, err
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO repo_lock_waiters (lock_id, session_id, run_id, queued_at, place_until)
		VALUES (?, ?, ?, ?, ?)`, lockID, who.Session, who.Run, core.FormatTime(now.UTC()), untilStr); err != nil {
		return time.Time{}, fmt.Errorf("join lock queue: %w", err)
	}
	return until, nil
}

// lqKeepEvery is how much of a place's lease a waiter spends before asking again
// refreshes it. A wait asks every few seconds (seam lock acquire --wait, seam
// lock run), and a refresh for each ask put a write on the store's one writer
// connection every time, for a place that had minutes left.
const lqKeepEvery = 30 * time.Second

// lqStillWaits answers a waiter's ask that changes nothing, with no write: who
// has a place with most of its lease left, and a grant could not reach it now.
// It reads beside the writer (readHandle). ok is false when the acquire has
// something to do -- take the lock, join the queue, refresh the place or a hold
// -- or when a read fails, and the transaction then judges it all again. A
// change it just missed is seen by the next ask.
func lqStillWaits(ctx context.Context, db *sql.DB, id string, who core.RepoLockActor, now time.Time) (RepoLockAcquired, bool) {
	r := readHandle(db)
	var end string
	if err := r.QueryRowContext(ctx, `SELECT place_until FROM repo_lock_waiters WHERE lock_id = ? AND session_id = ? AND run_id = ?`,
		id, who.Session, who.Run).Scan(&end); err != nil {
		return RepoLockAcquired{}, false
	}
	until, err := core.ParseTime(end)
	if err != nil || until.Before(now.Add(core.RepoLockWaitLease-lqKeepEvery)) {
		return RepoLockAcquired{}, false
	}
	l, ok, err := lkLockByID(ctx, r, id, now)
	if err != nil || !ok || l.State != core.RepoLockActive {
		return RepoLockAcquired{}, false
	}
	position := l.PlaceOf(who)
	if position == 0 || l.Holder == who.Session ||
		slices.ContainsFunc(l.Holds, func(h core.RepoLockHold) bool { return h.Session == who.Session }) {
		return RepoLockAcquired{}, false
	}
	free := 0
	switch {
	case l.IsHost():
		free = max(l.Slots, 1) - len(l.LiveHolds(now))
	case !l.HoldLive(now):
		free = 1
	}
	if position <= free {
		return RepoLockAcquired{}, false
	}
	return RepoLockAcquired{Lock: l, Queued: true, Position: position, PlaceUntil: &until}, true
}

// lqRefuseOrQueue answers an acquire that may not take the lock now: someone
// else's live hold (held), or a queue whose head is someone else. With wait
// who keeps or takes a place and the answer is Queued; without, it is refused
// with its place as it stands (ErrRepoLockHeld,
// ErrRepoLockQueued). Either way the prune the acquire made is committed, and
// the lock is read again so its Waiters match the answer.
func lqRefuseOrQueue(ctx context.Context, tx *sql.Tx, prior core.RepoLock, who core.RepoLockActor, position int, held, wait bool,
	now time.Time) (RepoLockAcquired, error) {
	out := RepoLockAcquired{Position: position}
	if wait {
		until, err := lqJoin(ctx, tx, prior.ID, who, position, now)
		if err != nil {
			return RepoLockAcquired{}, fmt.Errorf("store.AcquireRepoLock: %w", err)
		}
		out.Queued, out.PlaceUntil = true, &until
	}
	cur, ok, err := lkLockByID(ctx, tx, prior.ID, now)
	if err != nil {
		return RepoLockAcquired{}, fmt.Errorf("store.AcquireRepoLock: %w", err)
	}
	if !ok {
		return RepoLockAcquired{}, fmt.Errorf("store.AcquireRepoLock: %w: %q", ErrRepoLockNotFound, prior.ID)
	}
	if err := tx.Commit(); err != nil {
		return RepoLockAcquired{}, fmt.Errorf("store.AcquireRepoLock: commit: %w", err)
	}
	out.Lock = cur
	if wait {
		// The place as the queue now reads it: a session whose own session is
		// not live holds no place a grant could reach.
		out.Position = cur.PlaceOf(who)
		return out, nil
	}
	if held {
		return out, fmt.Errorf("store.AcquireRepoLock: %w: lock %q held by %q", ErrRepoLockHeld, prior.ID, cur.Holder)
	}
	return out, fmt.Errorf("store.AcquireRepoLock: %w: lock %q", ErrRepoLockQueued, prior.ID)
}

// LeaveRepoLockQueue is LeaveRepoLockQueueAs for the session itself.
func LeaveRepoLockQueue(ctx context.Context, db *sql.DB, id, sessionID string, now time.Time) (core.RepoLock, bool, error) {
	return LeaveRepoLockQueueAs(ctx, db, id, core.RepoLockActor{Session: sessionID}, now)
}

// LeaveRepoLockQueueAs gives up who's place in the lock's queue: what a release
// by one that waits for the lock but does not hold it does, and what `seam
// lock acquire --wait` and `seam lock run` do when their timeout ends the wait.
// left is false when who held no place a grant could still reach. It returns
// the lock as it now stands; ErrRepoLockNotFound when the id names no lock.
func LeaveRepoLockQueueAs(ctx context.Context, db *sql.DB, id string, who core.RepoLockActor, now time.Time) (core.RepoLock, bool, error) {
	const op = "store.LeaveRepoLockQueue"
	if who.Session == "" {
		return core.RepoLock{}, false, errors.New(op + ": empty session id")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return core.RepoLock{}, false, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lqPrune(ctx, tx, id, now); err != nil {
		return core.RepoLock{}, false, fmt.Errorf("%s: %w", op, err)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM repo_lock_waiters WHERE lock_id = ? AND session_id = ? AND run_id = ?`,
		id, who.Session, who.Run)
	if err != nil {
		return core.RepoLock{}, false, fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return core.RepoLock{}, false, fmt.Errorf("%s: rows affected: %w", op, err)
	}
	cur, ok, err := lkLockByID(ctx, tx, id, now)
	if err != nil {
		return core.RepoLock{}, false, fmt.Errorf("%s: %w", op, err)
	}
	if !ok {
		return core.RepoLock{}, false, fmt.Errorf("%s: %w: %q", op, ErrRepoLockNotFound, id)
	}
	if err := tx.Commit(); err != nil {
		return core.RepoLock{}, false, fmt.Errorf("%s: commit: %w", op, err)
	}
	return cur, n > 0, nil
}
