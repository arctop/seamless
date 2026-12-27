package store

// Host locks (migration 070): a lock on a machine rather than on a
// repository's refs, for a job that saturates the machine whichever repository
// runs it -- a full test gate, say, whose cost is process starts, so two at
// once slow each other down instead of finishing sooner. It is keyed by the
// machine's name (core.LockHost's form) and the lock's name, answers to no
// alias, guards no refs (so the commit-time lock check never sees one), and may
// let up to Slots sessions hold it at once.
//
// Everything else is a repo lock's: the declaration once per (host, name), the
// owner's approval of a restricted account's declaration, the listed projects
// and so the reach (RepoLockReachable), the lease and its ceiling, the FIFO
// queue with no barging (locks_queue.go), the lost-hold notices, the liveness a
// hold lends its session (sessionHolds), and the releases at session end and by
// the reaper. Only the hold's shape differs: a repo lock's one hold is its
// row's holder, a host lock's holds are repo_lock_holds rows, one per session
// and one per run of `seam lock run` a session has (core.RepoLockActor).
//
// A hold is live while its lease has not run out (core.RepoLockHold.Live). A
// lapsed hold stays its holder's -- its heartbeat refreshes it -- until another
// session takes a slot, which ends every lapsed hold of the lock and tells each
// holder once (ClaimLostReclaimed), as a repo lock's lapsed hold is taken over.
// So a lock never has more rows than slots: a take inserts one only while
// fewer than Slots holds are live, and deletes the lapsed ones as it does.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// ErrHostLockSlots is a host lock declared with a number of slots it may not
// have.
var ErrHostLockSlots = errors.New("invalid slots")

// HostLockDeclaration is one declaration of a host lock, as DeclareHostLock
// stores it. Projects are validated by the caller (existing projects the
// caller may write); DeclareHostLock refuses what it can check itself.
type HostLockDeclaration struct {
	Name string
	// Host is the machine, in any form core.LockHost reads ("Example-Host.local"
	// is "example-host").
	Host string
	// Slots is how many sessions may hold the lock at once; 0 means 1.
	Slots int
	// Projects are the projects whose restricted accounts may hold the lock: a
	// new lock lists them.
	Projects []string
	// AddProjects are the projects a declaration of a lock that exists adds to
	// the ones it lists, as RepoLockDeclaration's: the owner principal's alone,
	// and none is ever removed.
	AddProjects []string
	// State is active for the owner principal's declaration, requested for a
	// restricted account's.
	State     core.RepoLockState
	CreatedBy string
	Account   string
}

// lhCheckDeclaration refuses a host lock declaration DeclareHostLock cannot
// store as it is, and returns its host and slots in their stored form.
func lhCheckDeclaration(d HostLockDeclaration) (string, int, error) {
	if err := core.ValidRepoLockName(d.Name); err != nil {
		return "", 0, err
	}
	host, err := core.LockHost(d.Host)
	if err != nil {
		return "", 0, err
	}
	if !d.State.Valid() {
		return "", 0, fmt.Errorf("invalid lock state %q", d.State)
	}
	slots := d.Slots
	if slots == 0 {
		slots = 1
	}
	if slots < 1 || slots > core.MaxHostLockSlots {
		return "", 0, fmt.Errorf("%w %d: a host lock has 1 to %d slots", ErrHostLockSlots, d.Slots, core.MaxHostLockSlots)
	}
	if err := lkCheckProjects(d.State, d.Projects, d.AddProjects); err != nil {
		return "", 0, err
	}
	return host, slots, nil
}

// DeclareHostLock declares a lock on a machine, once per (machine, name). A
// declaration of a lock that exists changes none of its slots or state, removes
// none of its projects, lists the ones the owner principal's declaration adds
// (AddProjects), and returns it (Created false); the owner principal's
// declaration of one that still waits for the owner is refused
// (ErrRepoLockRequested), as DeclareRepoLock refuses it. One that names none
// stores a new lock in the declaration's state.
func DeclareHostLock(ctx context.Context, db *sql.DB, d HostLockDeclaration, now time.Time) (RepoLockDeclared, error) {
	const op = "store.DeclareHostLock"
	host, slots, err := lhCheckDeclaration(d)
	if err != nil {
		return RepoLockDeclared{}, fmt.Errorf("%s: %w", op, err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return RepoLockDeclared{}, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }() // no-op after Commit
	nowStr := core.FormatTime(now.UTC())
	l, found, err := lhResolve(ctx, tx, host, d.Name, now)
	if err != nil {
		return RepoLockDeclared{}, fmt.Errorf("%s: %w", op, err)
	}
	created := false
	if !found {
		id, err := core.NewID()
		if err != nil {
			return RepoLockDeclared{}, fmt.Errorf("%s: %w", op, err)
		}
		// idx_repo_locks_host makes (host, name) one lock: a declaration that
		// committed after the look above is the lock this one resolves to.
		res, err := tx.ExecContext(ctx, `INSERT INTO repo_locks (id, name, refs, state, created_by, account, created_at, updated_at,
			kind, host, slots) VALUES (?, ?, '[]', ?, ?, ?, ?, ?, 'host', ?, ?) ON CONFLICT DO NOTHING`,
			id, d.Name, string(d.State), d.CreatedBy, d.Account, nowStr, nowStr, host, slots)
		if err != nil {
			return RepoLockDeclared{}, fmt.Errorf("%s: %w", op, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return RepoLockDeclared{}, fmt.Errorf("%s: rows affected: %w", op, err)
		}
		if created = n == 1; created {
			for _, p := range d.Projects {
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO repo_lock_projects (lock_id, project_slug) VALUES (?, ?)`, id, p); err != nil {
					return RepoLockDeclared{}, fmt.Errorf("%s: %w", op, err)
				}
			}
		}
		if l, found, err = lhResolve(ctx, tx, host, d.Name, now); err != nil {
			return RepoLockDeclared{}, fmt.Errorf("%s: %w", op, err)
		}
		if !found {
			return RepoLockDeclared{}, fmt.Errorf("%s: %w: host %s, name %s, just stored", op, ErrRepoLockNotFound, host, d.Name)
		}
	}
	var addedProjects []string
	if !created {
		if l.State == core.RepoLockRequested && d.State == core.RepoLockActive {
			return RepoLockDeclared{Lock: l}, fmt.Errorf("%s: %w: lock %s (%s) is a restricted account's declaration: "+
				"approve or discard it on the console's Locks page", op, ErrRepoLockRequested, l.ID, l.Title())
		}
		if addedProjects, err = lkAddProjects(ctx, tx, l.ID, d.AddProjects); err != nil {
			return RepoLockDeclared{}, fmt.Errorf("%s: %w", op, err)
		}
		if len(addedProjects) > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE repo_locks SET updated_at = ? WHERE id = ?`, nowStr, l.ID); err != nil {
				return RepoLockDeclared{}, fmt.Errorf("%s: %w", op, err)
			}
			if l, found, err = lhResolve(ctx, tx, host, d.Name, now); err != nil {
				return RepoLockDeclared{}, fmt.Errorf("%s: %w", op, err)
			}
			if !found {
				return RepoLockDeclared{}, fmt.Errorf("%s: %w: host %s, name %s, vanished during the declaration", op,
					ErrRepoLockNotFound, host, d.Name)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return RepoLockDeclared{}, fmt.Errorf("%s: commit: %w", op, err)
	}
	return RepoLockDeclared{Lock: l, Created: created, AddedProjects: addedProjects}, nil
}

// ResolveHostLock returns the lock named name on host (any form core.LockHost
// reads); found is false when there is none. A host no lock may be keyed by is
// an error.
func ResolveHostLock(ctx context.Context, db *sql.DB, host, name string) (core.RepoLock, bool, error) {
	h, err := core.LockHost(host)
	if err != nil {
		return core.RepoLock{}, false, fmt.Errorf("store.ResolveHostLock: %w", err)
	}
	l, ok, err := lhResolve(ctx, db, h, name, time.Now().UTC())
	if err != nil {
		return core.RepoLock{}, false, fmt.Errorf("store.ResolveHostLock: %w", err)
	}
	return l, ok, nil
}

// lhResolve reads the host lock named name on host, a host in its stored form.
func lhResolve(ctx context.Context, q lkQuerier, host, name string, now time.Time) (core.RepoLock, bool, error) {
	locks, err := lkLocks(ctx, q, now, `SELECT `+lkLockCols+` FROM repo_locks WHERE kind = 'host' AND host = ? AND name = ?`, host, name)
	if err != nil || len(locks) == 0 {
		return core.RepoLock{}, false, err
	}
	return locks[0], true, nil
}

// HostLocks returns the host locks of host (any form core.LockHost reads), or
// every host lock when host is "", waiting declarations included, oldest first.
func HostLocks(ctx context.Context, db *sql.DB, host string) ([]core.RepoLock, error) {
	query, args := `SELECT `+lkLockCols+` FROM repo_locks WHERE kind = 'host' ORDER BY created_at, id`, []any(nil)
	if host != "" {
		h, err := core.LockHost(host)
		if err != nil {
			return nil, fmt.Errorf("store.HostLocks: %w", err)
		}
		query, args = `SELECT `+lkLockCols+` FROM repo_locks WHERE kind = 'host' AND host = ? ORDER BY created_at, id`, []any{h}
	}
	locks, err := lkLocks(ctx, readHandle(db), time.Now().UTC(), query, args...)
	if err != nil {
		return nil, fmt.Errorf("store.HostLocks: %w", err)
	}
	return locks, nil
}

// lhAttachHolds fills each host lock's Holds, lapsed ones included, oldest
// first. ids and in are lkLocks' lock ids and their placeholder list.
func lhAttachHolds(ctx context.Context, q lkQuerier, out []core.RepoLock, ids []any, in string) error {
	at := make(map[string]int, len(out))
	for i, l := range out {
		at[l.ID] = i
	}
	rows, err := q.QueryContext(ctx, `SELECT lock_id, session_id, run_id, held_since, lease_expires_at FROM repo_lock_holds
		WHERE lock_id IN `+in+` ORDER BY lock_id, held_since, session_id, run_id`, ids...)
	if err != nil {
		return fmt.Errorf("host lock holds: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			lockID, since, until string
			h                    core.RepoLockHold
		)
		if err := rows.Scan(&lockID, &h.Session, &h.Run, &since, &until); err != nil {
			return fmt.Errorf("host lock holds: %w", err)
		}
		if h.HeldSince, err = core.ParseTime(since); err != nil {
			return fmt.Errorf("host lock %s: hold since: %w", lockID, err)
		}
		if h.LeaseExpiresAt, err = core.ParseTime(until); err != nil {
			return fmt.Errorf("host lock %s: hold until: %w", lockID, err)
		}
		if i, ok := at[lockID]; ok {
			out[i].Holds = append(out[i].Holds, h)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("host lock holds: %w", err)
	}
	return nil
}

// lhAcquire is AcquireRepoLockAs for a host lock, inside its transaction
// (the queue already pruned, prior read in it):
//
//   - who holds the lock already, live or lapsed, refreshes its lease (a
//     heartbeat; its held_since stays) whoever waits, as a repo lock's holder
//     does -- and a run whose session holds it itself takes that hold over
//     (lkTakesOver);
//   - otherwise it takes a slot when one is free -- fewer than Slots holds
//     live -- and the queue lets it: while anyone waits, only the first k
//     waiters may take, k being the free slots (no barging). The take ends
//     every lapsed hold and tells its holder once;
//   - otherwise it is refused (ErrRepoLockHeld when every slot is held live,
//     ErrRepoLockQueued when the free ones are the waiters'), or, with wait,
//     keeps or takes a place in the queue.
func lhAcquire(ctx context.Context, tx *sql.Tx, prior core.RepoLock, who core.RepoLockActor, lease time.Duration, now time.Time,
	wait bool) (RepoLockAcquired, error) {
	const op = "store.AcquireRepoLock"
	nowStr := core.FormatTime(now.UTC())
	expStr := core.FormatTime(now.Add(lease).UTC())
	hold, held := prior.HoldOf(who)
	if own, ok := prior.HoldOf(core.RepoLockActor{Session: who.Session}); !held && lkTakesOver(prior, who, ok) {
		hold, held = own, true
	}
	if held {
		res, err := tx.ExecContext(ctx, `UPDATE repo_lock_holds SET lease_expires_at = ?, run_id = ?
			WHERE lock_id = ? AND session_id = ? AND run_id = ?`, expStr, who.Run, prior.ID, hold.Session, hold.Run)
		if err != nil {
			return RepoLockAcquired{}, fmt.Errorf("%s: heartbeat: %w", op, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return RepoLockAcquired{}, fmt.Errorf("%s: heartbeat: rows affected: %w", op, err)
		}
		if n != 1 {
			return RepoLockAcquired{}, fmt.Errorf("%s: heartbeat: the hold of %q on %q vanished during the acquire; retry", op, who.Session, prior.ID)
		}
		return lhCommitTake(ctx, tx, prior.ID, who, now, RepoLockAcquired{Heartbeat: true})
	}
	free := max(prior.Slots, 1) - len(prior.LiveHolds(now))
	position := prior.PlaceOf(who)
	if free <= 0 || (len(prior.Waiters) > 0 && (position == 0 || position > free)) {
		return lqRefuseOrQueue(ctx, tx, prior, who, position, free <= 0, wait, now)
	}
	// The take: first the lapsed holds end -- each is its holder's only until
	// someone else takes a slot -- and each holder hears once.
	out := RepoLockAcquired{}
	for _, h := range prior.Holds {
		if h.Live(now) {
			continue
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM repo_lock_holds
			WHERE lock_id = ? AND session_id = ? AND run_id = ? AND lease_expires_at <= ?`, prior.ID, h.Session, h.Run, nowStr)
		if err != nil {
			return RepoLockAcquired{}, fmt.Errorf("%s: end a lapsed hold: %w", op, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return RepoLockAcquired{}, fmt.Errorf("%s: end a lapsed hold: rows affected: %w", op, err)
		}
		if n == 0 {
			continue
		}
		lease := h.LeaseExpiresAt
		if err := RecordClaimNotice(ctx, tx, ClaimNotice{
			SessionID: h.Session, Kind: ClaimResourceHostLock, ResourceID: prior.ID, Label: prior.Label(),
			NewHolder: who.Session, Reason: ClaimLostReclaimed, LeaseExpiresAt: &lease, LostAt: now,
		}); err != nil {
			return RepoLockAcquired{}, fmt.Errorf("%s: %w", op, err)
		}
		if !out.Reclaimed {
			out.Reclaimed, out.PriorHolder = true, h.Session
		}
	}
	// The slot count is checked again by the insert itself, so a take never
	// makes more live holds than slots.
	res, err := tx.ExecContext(ctx, `INSERT INTO repo_lock_holds (lock_id, session_id, run_id, held_since, lease_expires_at)
		SELECT ?, ?, ?, ?, ? WHERE (SELECT COUNT(*) FROM repo_lock_holds WHERE lock_id = ? AND lease_expires_at > ?)
			< (SELECT slots FROM repo_locks WHERE id = ? AND state = 'active')`,
		prior.ID, who.Session, who.Run, nowStr, expStr, prior.ID, nowStr, prior.ID)
	if err != nil {
		return RepoLockAcquired{}, fmt.Errorf("%s: take: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return RepoLockAcquired{}, fmt.Errorf("%s: take: rows affected: %w", op, err)
	}
	if n == 0 {
		cur, ok, err := lkLockByID(ctx, tx, prior.ID, now)
		if err != nil || !ok {
			return RepoLockAcquired{}, fmt.Errorf("%s: lock %q changed during the acquire; retry", op, prior.ID)
		}
		return RepoLockAcquired{Lock: cur, Position: position}, fmt.Errorf("%s: %w: host lock %q is full", op, ErrRepoLockHeld, prior.ID)
	}
	return lhCommitTake(ctx, tx, prior.ID, who, now, out)
}

// lhCommitTake finishes a host lock's take or heartbeat: the lock's updated_at,
// the holder's place in the queue given up (a holder waits for nothing), the
// lock read again for the answer, and the commit.
func lhCommitTake(ctx context.Context, tx *sql.Tx, id string, who core.RepoLockActor, now time.Time, out RepoLockAcquired) (RepoLockAcquired, error) {
	const op = "store.AcquireRepoLock"
	if _, err := tx.ExecContext(ctx, `UPDATE repo_locks SET updated_at = ? WHERE id = ?`, core.FormatTime(now.UTC()), id); err != nil {
		return RepoLockAcquired{}, fmt.Errorf("%s: %w", op, err)
	}
	if err := lqLeave(ctx, tx, id, who); err != nil {
		return RepoLockAcquired{}, fmt.Errorf("%s: %w", op, err)
	}
	cur, ok, err := lkLockByID(ctx, tx, id, now)
	if err != nil {
		return RepoLockAcquired{}, fmt.Errorf("%s: %w", op, err)
	}
	if !ok {
		return RepoLockAcquired{}, fmt.Errorf("%s: %w: %q", op, ErrRepoLockNotFound, id)
	}
	if err := tx.Commit(); err != nil {
		return RepoLockAcquired{}, fmt.Errorf("%s: commit: %w", op, err)
	}
	out.Lock = cur
	return out, nil
}

// lhRelease ends who's hold of the host lock id, live or lapsed, inside
// ReleaseRepoLockAs's transaction, and reports how many holds it ended (0 or 1;
// always 0 for a repo lock, which has no holds rows).
func lhRelease(ctx context.Context, tx *sql.Tx, id string, who core.RepoLockActor, now time.Time) (int64, error) {
	res, err := tx.ExecContext(ctx, `DELETE FROM repo_lock_holds WHERE lock_id = ? AND session_id = ? AND run_id = ?
		AND EXISTS (SELECT 1 FROM repo_locks WHERE id = ? AND state = 'active')`, id, who.Session, who.Run, id)
	if err != nil {
		return 0, fmt.Errorf("host hold: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("host hold: rows affected: %w", err)
	}
	if n > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE repo_locks SET updated_at = ? WHERE id = ?`, core.FormatTime(now.UTC()), id); err != nil {
			return 0, fmt.Errorf("host hold: %w", err)
		}
	}
	return n, nil
}

// lhForceRelease is ForceReleaseRepoLock for a host lock, inside its
// transaction: every hold ends, live or lapsed, and each holder hears once
// (ClaimLostReleased). ErrRepoLockFree when nobody holds it.
func lhForceRelease(ctx context.Context, tx *sql.Tx, cur core.RepoLock, now time.Time) (RepoLockForceReleased, bool, error) {
	const op = "store.ForceReleaseRepoLock"
	if len(cur.Holds) == 0 {
		return RepoLockForceReleased{Lock: cur}, false, fmt.Errorf("%s: %w: lock %q", op, ErrRepoLockFree, cur.ID)
	}
	var prior []string
	for _, h := range cur.Holds {
		res, err := tx.ExecContext(ctx, `DELETE FROM repo_lock_holds WHERE lock_id = ? AND session_id = ? AND run_id = ?`,
			cur.ID, h.Session, h.Run)
		if err != nil {
			return RepoLockForceReleased{}, false, fmt.Errorf("%s: %w", op, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return RepoLockForceReleased{}, false, fmt.Errorf("%s: rows affected: %w", op, err)
		}
		if n == 0 {
			continue
		}
		lease := h.LeaseExpiresAt
		if err := RecordClaimNotice(ctx, tx, ClaimNotice{
			SessionID: h.Session, Kind: ClaimResourceHostLock, ResourceID: cur.ID, Label: cur.Label(),
			Reason: ClaimLostReleased, LeaseExpiresAt: &lease, LostAt: now,
		}); err != nil {
			return RepoLockForceReleased{}, false, fmt.Errorf("%s: %w", op, err)
		}
		if !slices.Contains(prior, h.Session) {
			prior = append(prior, h.Session)
		}
	}
	if len(prior) == 0 {
		return RepoLockForceReleased{}, false, nil // the holds changed since the look: look again
	}
	if _, err := tx.ExecContext(ctx, `UPDATE repo_locks SET updated_at = ? WHERE id = ?`, core.FormatTime(now.UTC()), cur.ID); err != nil {
		return RepoLockForceReleased{}, false, fmt.Errorf("%s: %w", op, err)
	}
	freed, ok, err := lkLockByID(ctx, tx, cur.ID, now)
	if err != nil {
		return RepoLockForceReleased{}, false, fmt.Errorf("%s: %w", op, err)
	}
	if !ok {
		return RepoLockForceReleased{}, false, fmt.Errorf("%s: %w: %q", op, ErrRepoLockNotFound, cur.ID)
	}
	if err := tx.Commit(); err != nil {
		return RepoLockForceReleased{}, false, fmt.Errorf("%s: commit: %w", op, err)
	}
	return RepoLockForceReleased{Lock: freed, PriorHolder: prior[0], PriorHolders: prior}, true, nil
}

// lhLapsedHold is one host lock hold whose lease has run out.
type lhLapsedHold struct {
	lock  core.RepoLock
	run   string
	until time.Time
}

// lhLapsedHolds reads sessionID's host lock holds whose lease ran out by now.
func lhLapsedHolds(ctx context.Context, tx *sql.Tx, sessionID, nowStr string) ([]lhLapsedHold, error) {
	rows, err := tx.QueryContext(ctx, `SELECT h.lock_id, h.run_id, h.lease_expires_at, l.name, l.host FROM repo_lock_holds h
		JOIN repo_locks l ON l.id = h.lock_id WHERE h.session_id = ? AND h.lease_expires_at <= ?`, sessionID, nowStr)
	if err != nil {
		return nil, fmt.Errorf("host holds: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var held []lhLapsedHold
	for rows.Next() {
		var id, run, until, name, host string
		if err := rows.Scan(&id, &run, &until, &name, &host); err != nil {
			return nil, fmt.Errorf("host holds: %w", err)
		}
		t, err := core.ParseTime(until)
		if err != nil {
			return nil, fmt.Errorf("host hold of %s: %w", id, err)
		}
		held = append(held, lhLapsedHold{lock: core.RepoLock{ID: id, Name: name, Host: host, Kind: core.RepoLockKindHost},
			run: run, until: t})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("host holds: %w", err)
	}
	return held, nil
}

// lhReleaseReaped is ReleaseReapedRepoLocks for host locks, inside its
// transaction: every hold sessionID still has under a lapsed lease ends, and
// its holder hears once (ClaimLostReaped). A hold live at now is left alone.
func lhReleaseReaped(ctx context.Context, tx *sql.Tx, sessionID string, now time.Time) (int, error) {
	nowStr := core.FormatTime(now.UTC())
	held, err := lhLapsedHolds(ctx, tx, sessionID, nowStr)
	if err != nil {
		return 0, err
	}
	released := 0
	for _, h := range held {
		res, err := tx.ExecContext(ctx, `DELETE FROM repo_lock_holds
			WHERE lock_id = ? AND session_id = ? AND run_id = ? AND lease_expires_at <= ?`, h.lock.ID, sessionID, h.run, nowStr)
		if err != nil {
			return 0, fmt.Errorf("host hold: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("host hold: rows affected: %w", err)
		}
		if n == 0 {
			continue
		}
		until := h.until
		if err := RecordClaimNotice(ctx, tx, ClaimNotice{
			SessionID: sessionID, Kind: ClaimResourceHostLock, ResourceID: h.lock.ID, Label: h.lock.Label(),
			Reason: ClaimLostReaped, LeaseExpiresAt: &until, LostAt: now,
		}); err != nil {
			return 0, err
		}
		released++
	}
	return released, nil
}
