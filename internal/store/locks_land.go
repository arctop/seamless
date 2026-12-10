package store

// The landing queue (migration 071; core/locks_land.go): changes waiting to
// land on the refs a repo lock guards.
//
//   - Submit adds an entry to a lock's queue, at its back. One open entry per
//     (lock, ref), and per (lock, task) when a task is named: a resubmit of a
//     queued entry's ref by its submitter updates its tip, its base and its
//     task in its place, and a resubmit while the entry is in a batch is
//     refused (the lander may be landing that very tip). A queued entry whose
//     submitter's session has ended passes to the next session that submits
//     its ref.
//   - Withdraw ejects a queued entry of the caller's own (reason withdrawn).
//   - Take is the lock's live holder's: it fills its batch, at most max
//     entries, first with the entries a holder before it took and never
//     settled (each in a batch whose taker no longer holds the lock), then with
//     queued entries in queue order. It answers the whole batch.
//   - Settle is the holder's too, on entries in its own batch: landed (the
//     commit each landed as), ejected (a reason code), or requeued, back to its
//     place. A landed or ejected entry's submitter is told once (a claim notice
//     of kind landing), unless the submitter settled it itself.
//
// A settled entry is history: readable for RepoLockEntryRetention, then pruned
// by the daemon's upkeep (PruneSettledRepoLockEntries).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/arctop/seamless/internal/core"
)

// ClaimResourceLanding is the kind of a landing-queue entry's notice: its
// resource id is the entry's, its label the lock's (LOCK seamless main's
// "seamless main"), its new_holder the commit it landed as or the reason it
// was ejected for, and it has no project.
const ClaimResourceLanding = "landing"

// The landing notices' reasons (ClaimNotice.Reason, kind landing only).
const (
	ClaimLanded  = "landed"
	ClaimEjected = "ejected"
)

// Landing queue refusals.
var (
	// ErrRepoLockEntryNotFound: no entry with that id (on that lock).
	ErrRepoLockEntryNotFound = errors.New("landing entry not found")
	// ErrRepoLockEntryInBatch: the entry is in a batch, being landed.
	ErrRepoLockEntryInBatch = errors.New("landing entry is in a batch")
	// ErrRepoLockEntrySettled: the entry already landed or was ejected.
	ErrRepoLockEntrySettled = errors.New("landing entry already settled")
	// ErrRepoLockEntryTaken: another open entry holds the ref or the task, or
	// another live session submitted the entry.
	ErrRepoLockEntryTaken = errors.New("landing entry conflict")
	// ErrRepoLockEntryNotYours: the entry is another session's to withdraw, or
	// in another session's batch to settle.
	ErrRepoLockEntryNotYours = errors.New("landing entry not yours")
	// ErrRepoLockNoLanding: a host lock, which guards no refs, has no landing
	// queue.
	ErrRepoLockNoLanding = errors.New("lock has no landing queue")
)

// RepoLockSubmission is a change submitted to a lock's landing queue.
type RepoLockSubmission struct {
	LockID  string
	Session string
	Ref     string
	Tip     string
	Base    string
	// Task is the change's task, "" for none. A resubmit that names none
	// keeps the entry's task.
	Task string
}

// RepoLockSubmitted reports a submission: the entry as it now stands, and
// whether it was an open entry updated in its place.
type RepoLockSubmitted struct {
	Lock        core.RepoLock
	Entry       core.RepoLockEntry
	Resubmitted bool
}

// RepoLockTaken reports a take: the lock, the caller's whole batch in queue
// order, and how many entries this take moved into it.
type RepoLockTaken struct {
	Lock  core.RepoLock
	Batch []core.RepoLockEntry
	Taken int
}

// The outcomes of a settle.
const (
	RepoLockSettleLanded  = "landed"
	RepoLockSettleEjected = "ejected"
	RepoLockSettleRequeue = "requeue"
)

// RepoLockSettleOutcomes are the outcomes a settle may name.
var RepoLockSettleOutcomes = []string{RepoLockSettleLanded, RepoLockSettleEjected, RepoLockSettleRequeue}

// RepoLockSettlement is how a settle settles its entries: landed as LandedSHA,
// ejected for Reason, or requeued.
type RepoLockSettlement struct {
	Outcome   string
	LandedSHA string
	Reason    string
}

// check refuses a settlement that names no outcome, or one without what its
// outcome needs.
func (s RepoLockSettlement) check() error {
	switch s.Outcome {
	case RepoLockSettleLanded:
		if s.Reason != "" {
			return fmt.Errorf("%w: a landed entry carries no reason", core.ErrRepoLockEntry)
		}
		return core.ValidCommitID("landed commit", s.LandedSHA)
	case RepoLockSettleEjected:
		if s.LandedSHA != "" {
			return fmt.Errorf("%w: an ejected entry landed as no commit", core.ErrRepoLockEntry)
		}
		return core.ValidEjectReason(s.Reason)
	case RepoLockSettleRequeue:
		if s.LandedSHA != "" || s.Reason != "" {
			return fmt.Errorf("%w: a requeued entry carries no commit and no reason", core.ErrRepoLockEntry)
		}
		return nil
	}
	return fmt.Errorf("%w: outcome %q: valid values are %s", core.ErrRepoLockEntry, s.Outcome,
		strings.Join(RepoLockSettleOutcomes, ", "))
}

// llEntryCols are an entry's columns, in llScanEntry's order.
const llEntryCols = `id, lock_id, state, ref, tip, base, landed_sha, reason, task_id, session_id, taken_by,
	submitted_at, queued_at, taken_at, settled_at`

// llQueueOrder orders entries as the queue does: first queued, first landed.
const llQueueOrder = ` ORDER BY queued_at, id`

func llScanEntry(row interface{ Scan(...any) error }) (core.RepoLockEntry, error) {
	var e core.RepoLockEntry
	var state, submitted, queued string
	var taken, settled sql.NullString
	if err := row.Scan(&e.ID, &e.LockID, &state, &e.Ref, &e.Tip, &e.Base, &e.LandedSHA, &e.Reason, &e.Task,
		&e.Session, &e.TakenBy, &submitted, &queued, &taken, &settled); err != nil {
		return core.RepoLockEntry{}, err
	}
	e.State = core.RepoLockEntryState(state)
	var err error
	if e.SubmittedAt, err = core.ParseTime(submitted); err != nil {
		return core.RepoLockEntry{}, fmt.Errorf("entry %s: submitted_at: %w", e.ID, err)
	}
	if e.QueuedAt, err = core.ParseTime(queued); err != nil {
		return core.RepoLockEntry{}, fmt.Errorf("entry %s: queued_at: %w", e.ID, err)
	}
	for _, f := range []struct {
		src sql.NullString
		dst **time.Time
	}{{taken, &e.TakenAt}, {settled, &e.SettledAt}} {
		if !f.src.Valid {
			continue
		}
		t, err := core.ParseTime(f.src.String)
		if err != nil {
			return core.RepoLockEntry{}, fmt.Errorf("entry %s: %w", e.ID, err)
		}
		*f.dst = &t
	}
	return e, nil
}

// llEntries runs an entries query. The rows are closed before it returns, so
// the caller may query again on a one-connection pool.
func llEntries(ctx context.Context, q lkQuerier, query string, args ...any) ([]core.RepoLockEntry, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []core.RepoLockEntry{}
	for rows.Next() {
		e, err := llScanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// llPosition fills a queued entry's place in its lock's queue.
func llPosition(ctx context.Context, q lkQuerier, e *core.RepoLockEntry) error {
	e.Position = 0
	if e.State != core.RepoLockEntryQueued {
		return nil
	}
	var ahead int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM repo_lock_entries WHERE lock_id = ? AND state = 'queued'
		AND (queued_at < ? OR (queued_at = ? AND id < ?))`, e.LockID, core.FormatTime(e.QueuedAt),
		core.FormatTime(e.QueuedAt), e.ID).Scan(&ahead); err != nil {
		return err
	}
	e.Position = ahead + 1
	return nil
}

// llEntryByID reads one entry with its place; found is false when the id
// names none.
func llEntryByID(ctx context.Context, q lkQuerier, id string) (core.RepoLockEntry, bool, error) {
	got, err := llEntries(ctx, q, `SELECT `+llEntryCols+` FROM repo_lock_entries WHERE id = ?`, id)
	if err != nil || len(got) == 0 {
		return core.RepoLockEntry{}, false, err
	}
	e := got[0]
	if err := llPosition(ctx, q, &e); err != nil {
		return core.RepoLockEntry{}, false, err
	}
	return e, true, nil
}

// RepoLockEntryByID returns one landing-queue entry, its place filled when it
// is queued; found is false when the id names none.
func RepoLockEntryByID(ctx context.Context, db *sql.DB, id string) (core.RepoLockEntry, bool, error) {
	e, ok, err := llEntryByID(ctx, db, id)
	if err != nil {
		return core.RepoLockEntry{}, false, fmt.Errorf("store.RepoLockEntryByID: %w", err)
	}
	return e, ok, nil
}

// RepoLockEntries returns a lock's landing queue: its entries in a batch, then
// its queued entries, each in queue order with its place, then up to settled
// of its settled entries, the most recently settled first.
func RepoLockEntries(ctx context.Context, db *sql.DB, lockID string, settled int) ([]core.RepoLockEntry, error) {
	const op = "store.RepoLockEntries"
	open, err := llEntries(ctx, db, `SELECT `+llEntryCols+` FROM repo_lock_entries WHERE lock_id = ?
		AND state IN ('in_batch', 'queued') ORDER BY CASE state WHEN 'in_batch' THEN 0 ELSE 1 END, queued_at, id`, lockID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	place := 0
	for i := range open {
		if open[i].State == core.RepoLockEntryQueued {
			place++
			open[i].Position = place
		}
	}
	if settled <= 0 {
		return open, nil
	}
	done, err := llEntries(ctx, db, `SELECT `+llEntryCols+` FROM repo_lock_entries WHERE lock_id = ?
		AND state IN ('landed', 'ejected') ORDER BY settled_at DESC, id DESC LIMIT ?`, lockID, settled)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return append(open, done...), nil
}

// llLandingLock reads the lock a landing-queue call names, inside its
// transaction, refusing one that has no queue: none at all, a host lock, or
// a declaration the owner has not approved.
func llLandingLock(ctx context.Context, tx *sql.Tx, id string, now time.Time) (core.RepoLock, error) {
	l, ok, err := lkLockByID(ctx, tx, id, now)
	switch {
	case err != nil:
		return core.RepoLock{}, err
	case !ok:
		return core.RepoLock{}, fmt.Errorf("%w: %q", ErrRepoLockNotFound, id)
	case l.IsHost():
		return core.RepoLock{}, fmt.Errorf("%w: %s guards no refs", ErrRepoLockNoLanding, l.Title())
	case l.State != core.RepoLockActive:
		return core.RepoLock{}, fmt.Errorf("%w: %s", ErrRepoLockRequested, l.Title())
	}
	return l, nil
}

// llSessionActive reports whether session id is an active session.
func llSessionActive(ctx context.Context, q lkQuerier, id string) (bool, error) {
	var status string
	err := q.QueryRowContext(ctx, `SELECT status FROM sessions WHERE id = ?`, id).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return status == string(core.SessionActive), err
}

// SubmitRepoLockEntry submits a change to a lock's landing queue: a new entry
// at the back of the queue, or the caller's queued entry of the same ref
// updated in its place (Resubmitted). It refuses a lock with no queue
// (ErrRepoLockNoLanding, ErrRepoLockRequested), a ref, a tip or a base that
// is not one (core.ErrRepoLockEntry), an entry of the ref that is in a batch
// (ErrRepoLockEntryInBatch), and an open entry of the ref another active
// session submitted, or of the task with another ref (ErrRepoLockEntryTaken).
func SubmitRepoLockEntry(ctx context.Context, db *sql.DB, s RepoLockSubmission, now time.Time) (RepoLockSubmitted, error) {
	const op = "store.SubmitRepoLockEntry"
	if s.Session == "" {
		return RepoLockSubmitted{}, errors.New(op + ": empty session id")
	}
	if s.Task != "" {
		if _, err := ulid.ParseStrict(s.Task); err != nil {
			return RepoLockSubmitted{}, fmt.Errorf("%s: %w: task %q is no task id", op, core.ErrRepoLockEntry, s.Task)
		}
	}
	if err := core.ValidLandingRef(s.Ref); err != nil {
		return RepoLockSubmitted{}, fmt.Errorf("%s: %w", op, err)
	}
	if err := core.ValidCommitID("tip", s.Tip); err != nil {
		return RepoLockSubmitted{}, fmt.Errorf("%s: %w", op, err)
	}
	if err := core.ValidCommitID("base", s.Base); err != nil {
		return RepoLockSubmitted{}, fmt.Errorf("%s: %w", op, err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return RepoLockSubmitted{}, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }() // no-op after Commit
	l, err := llLandingLock(ctx, tx, s.LockID, now)
	if err != nil {
		return RepoLockSubmitted{}, fmt.Errorf("%s: %w", op, err)
	}
	open, err := llEntries(ctx, tx, `SELECT `+llEntryCols+` FROM repo_lock_entries WHERE lock_id = ?
		AND state IN ('queued', 'in_batch') AND (ref = ? OR (task_id <> '' AND task_id = ?))`, l.ID, s.Ref, s.Task)
	if err != nil {
		return RepoLockSubmitted{}, fmt.Errorf("%s: %w", op, err)
	}
	var same *core.RepoLockEntry
	for i, e := range open {
		if e.Ref == s.Ref {
			same = &open[i]
			continue
		}
		return RepoLockSubmitted{}, fmt.Errorf("%s: %w: task %s already has entry %s on %s, for %s: withdraw it first",
			op, ErrRepoLockEntryTaken, s.Task, e.ID, l.Title(), e.Ref)
	}
	nowStr := core.FormatTime(now.UTC())
	out := RepoLockSubmitted{}
	var id string
	switch {
	case same == nil:
		if id, err = core.NewID(); err != nil {
			return RepoLockSubmitted{}, fmt.Errorf("%s: %w", op, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO repo_lock_entries (id, lock_id, state, ref, tip, base, task_id,
			session_id, submitted_at, queued_at) VALUES (?, ?, 'queued', ?, ?, ?, ?, ?, ?, ?)`,
			id, l.ID, s.Ref, s.Tip, s.Base, s.Task, s.Session, nowStr, nowStr); err != nil {
			return RepoLockSubmitted{}, fmt.Errorf("%s: %w", op, err)
		}
	case same.State == core.RepoLockEntryInBatch:
		return RepoLockSubmitted{}, fmt.Errorf("%s: %w: entry %s for %s is in a batch on %s, being landed: wait for it to "+
			"settle, then submit again if it did not land", op, ErrRepoLockEntryInBatch, same.ID, same.Ref, l.Title())
	default:
		if same.Session != s.Session {
			live, err := llSessionActive(ctx, tx, same.Session)
			if err != nil {
				return RepoLockSubmitted{}, fmt.Errorf("%s: %w", op, err)
			}
			if live {
				return RepoLockSubmitted{}, fmt.Errorf("%s: %w: entry %s for %s on %s was submitted by another session",
					op, ErrRepoLockEntryTaken, same.ID, same.Ref, l.Title())
			}
		}
		id, out.Resubmitted = same.ID, true
		task := same.Task
		if s.Task != "" {
			task = s.Task
		}
		if _, err := tx.ExecContext(ctx, `UPDATE repo_lock_entries SET tip = ?, base = ?, task_id = ?, session_id = ?
			WHERE id = ? AND state = 'queued'`, s.Tip, s.Base, task, s.Session, id); err != nil {
			return RepoLockSubmitted{}, fmt.Errorf("%s: %w", op, err)
		}
	}
	e, ok, err := llEntryByID(ctx, tx, id)
	if err != nil || !ok {
		return RepoLockSubmitted{}, fmt.Errorf("%s: read the entry back: %w", op, errors.Join(err, ErrRepoLockEntryNotFound))
	}
	if l, err = llTouchLock(ctx, tx, l.ID, now); err != nil {
		return RepoLockSubmitted{}, fmt.Errorf("%s: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return RepoLockSubmitted{}, fmt.Errorf("%s: commit: %w", op, err)
	}
	out.Lock, out.Entry = l, e
	return out, nil
}

// llTouchLock stamps the lock's updated_at (its landing queue changed, which a
// briefing's lock line and the console's stream read as a change) and reads
// it again, counts and all.
func llTouchLock(ctx context.Context, tx *sql.Tx, id string, now time.Time) (core.RepoLock, error) {
	if _, err := tx.ExecContext(ctx, `UPDATE repo_locks SET updated_at = ? WHERE id = ?`, core.FormatTime(now.UTC()), id); err != nil {
		return core.RepoLock{}, err
	}
	l, ok, err := lkLockByID(ctx, tx, id, now)
	if err != nil {
		return core.RepoLock{}, err
	}
	if !ok {
		return core.RepoLock{}, fmt.Errorf("%w: %q", ErrRepoLockNotFound, id)
	}
	return l, nil
}

// WithdrawRepoLockEntry ejects a queued entry of sessionID's own from its
// lock's queue (reason withdrawn), and returns it. It refuses an entry that is
// none (ErrRepoLockEntryNotFound), another session's (ErrRepoLockEntryNotYours),
// one in a batch (ErrRepoLockEntryInBatch) and one already settled
// (ErrRepoLockEntrySettled). Nobody is told: the submitter withdrew it.
func WithdrawRepoLockEntry(ctx context.Context, db *sql.DB, entryID, sessionID string, now time.Time) (core.RepoLockEntry, core.RepoLock, error) {
	const op = "store.WithdrawRepoLockEntry"
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return core.RepoLockEntry{}, core.RepoLock{}, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }() // no-op after Commit
	e, ok, err := llEntryByID(ctx, tx, entryID)
	switch {
	case err != nil:
		return core.RepoLockEntry{}, core.RepoLock{}, fmt.Errorf("%s: %w", op, err)
	case !ok:
		return core.RepoLockEntry{}, core.RepoLock{}, fmt.Errorf("%s: %w: %q", op, ErrRepoLockEntryNotFound, entryID)
	case e.Session != sessionID:
		return core.RepoLockEntry{}, core.RepoLock{}, fmt.Errorf("%s: %w: entry %s was submitted by another session; only its "+
			"submitter withdraws it", op, ErrRepoLockEntryNotYours, e.ID)
	case e.State == core.RepoLockEntryInBatch:
		return core.RepoLockEntry{}, core.RepoLock{}, fmt.Errorf("%s: %w: entry %s is being landed; wait for it to settle",
			op, ErrRepoLockEntryInBatch, e.ID)
	case !e.State.Open():
		return core.RepoLockEntry{}, core.RepoLock{}, fmt.Errorf("%s: %w: entry %s %s", op, ErrRepoLockEntrySettled, e.ID, e.State)
	}
	nowStr := core.FormatTime(now.UTC())
	if _, err := tx.ExecContext(ctx, `UPDATE repo_lock_entries SET state = 'ejected', reason = ?, settled_at = ?
		WHERE id = ? AND state = 'queued'`, core.RepoLockEjectWithdrawn, nowStr, e.ID); err != nil {
		return core.RepoLockEntry{}, core.RepoLock{}, fmt.Errorf("%s: %w", op, err)
	}
	got, _, err := llEntryByID(ctx, tx, e.ID)
	if err != nil {
		return core.RepoLockEntry{}, core.RepoLock{}, fmt.Errorf("%s: %w", op, err)
	}
	l, err := llTouchLock(ctx, tx, e.LockID, now)
	if err != nil {
		return core.RepoLockEntry{}, core.RepoLock{}, fmt.Errorf("%s: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return core.RepoLockEntry{}, core.RepoLock{}, fmt.Errorf("%s: commit: %w", op, err)
	}
	return got, l, nil
}

// llHolder refuses a take or a settle by a session that does not hold the
// lock live.
func llHolder(l core.RepoLock, sessionID string, now time.Time) error {
	if l.HeldBy(sessionID, now) {
		return nil
	}
	return fmt.Errorf("%w: only the live holder of %s takes and settles its landing queue: acquire it first",
		ErrRepoLockNotHolder, l.Title())
}

// TakeRepoLockEntries fills sessionID's batch of the lock's landing queue, up
// to max entries in all (0 means core.MaxRepoLockBatch): first the entries in a
// batch whose taker no longer holds the lock, then queued entries, each in
// queue order. sessionID must hold the lock live (ErrRepoLockNotHolder). It
// answers the whole batch, in queue order, and how many entries this take
// moved into it.
func TakeRepoLockEntries(ctx context.Context, db *sql.DB, lockID, sessionID string, max int, now time.Time) (RepoLockTaken, error) {
	const op = "store.TakeRepoLockEntries"
	if max <= 0 || max > core.MaxRepoLockBatch {
		max = core.MaxRepoLockBatch
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return RepoLockTaken{}, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }() // no-op after Commit
	l, err := llLandingLock(ctx, tx, lockID, now)
	if err != nil {
		return RepoLockTaken{}, fmt.Errorf("%s: %w", op, err)
	}
	if err := llHolder(l, sessionID, now); err != nil {
		return RepoLockTaken{}, fmt.Errorf("%s: %w", op, err)
	}
	var have int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM repo_lock_entries WHERE lock_id = ? AND state = 'in_batch'
		AND taken_by = ?`, l.ID, sessionID).Scan(&have); err != nil {
		return RepoLockTaken{}, fmt.Errorf("%s: %w", op, err)
	}
	nowStr := core.FormatTime(now.UTC())
	taken := 0
	for _, pick := range []struct {
		where string
		args  []any
	}{
		// First a batch a holder before this one took and never settled:
		// whoever took it no longer holds the lock.
		{`state = 'in_batch' AND taken_by <> ?`, []any{sessionID}},
		{`state = 'queued'`, nil},
	} {
		room := max - have - taken
		if room <= 0 {
			break
		}
		args := append([]any{sessionID, nowStr, l.ID}, pick.args...)
		res, err := tx.ExecContext(ctx, `UPDATE repo_lock_entries SET state = 'in_batch', taken_by = ?, taken_at = ?
			WHERE id IN (SELECT id FROM repo_lock_entries WHERE lock_id = ? AND `+pick.where+llQueueOrder+` LIMIT ?)`,
			append(args, room)...)
		if err != nil {
			return RepoLockTaken{}, fmt.Errorf("%s: %w", op, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return RepoLockTaken{}, fmt.Errorf("%s: rows affected: %w", op, err)
		}
		taken += int(n)
	}
	batch, err := llEntries(ctx, tx, `SELECT `+llEntryCols+` FROM repo_lock_entries WHERE lock_id = ? AND state = 'in_batch'
		AND taken_by = ?`+llQueueOrder, l.ID, sessionID)
	if err != nil {
		return RepoLockTaken{}, fmt.Errorf("%s: %w", op, err)
	}
	if taken > 0 {
		if l, err = llTouchLock(ctx, tx, l.ID, now); err != nil {
			return RepoLockTaken{}, fmt.Errorf("%s: %w", op, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return RepoLockTaken{}, fmt.Errorf("%s: commit: %w", op, err)
	}
	return RepoLockTaken{Lock: l, Batch: batch, Taken: taken}, nil
}

// SettleRepoLockEntries settles entries of sessionID's batch on the lock, all
// or none: landed as how.LandedSHA, ejected for how.Reason, or requeued, back
// to its place. sessionID must hold the lock live (ErrRepoLockNotHolder), and
// every entry must be in its batch (ErrRepoLockEntryNotFound for an entry that
// is none of the lock's, ErrRepoLockEntryNotYours for one that is not in the
// caller's batch, ErrRepoLockEntrySettled for one settled already). Each
// landed or ejected entry's submitter is told once, unless sessionID submitted
// it. It returns the entries as they now stand, in the order named.
func SettleRepoLockEntries(ctx context.Context, db *sql.DB, lockID, sessionID string, ids []string, how RepoLockSettlement,
	now time.Time) ([]core.RepoLockEntry, core.RepoLock, error) {
	const op = "store.SettleRepoLockEntries"
	if len(ids) == 0 {
		return nil, core.RepoLock{}, fmt.Errorf("%s: %w: name the entries to settle", op, core.ErrRepoLockEntry)
	}
	if err := how.check(); err != nil {
		return nil, core.RepoLock{}, fmt.Errorf("%s: %w", op, err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, core.RepoLock{}, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }() // no-op after Commit
	l, err := llLandingLock(ctx, tx, lockID, now)
	if err != nil {
		return nil, core.RepoLock{}, fmt.Errorf("%s: %w", op, err)
	}
	if err := llHolder(l, sessionID, now); err != nil {
		return nil, core.RepoLock{}, fmt.Errorf("%s: %w", op, err)
	}
	var entries []core.RepoLockEntry
	for _, id := range ids {
		if slices.ContainsFunc(entries, func(e core.RepoLockEntry) bool { return e.ID == id }) {
			continue
		}
		e, ok, err := llEntryByID(ctx, tx, id)
		switch {
		case err != nil:
			return nil, core.RepoLock{}, fmt.Errorf("%s: %w", op, err)
		case !ok || e.LockID != l.ID:
			return nil, core.RepoLock{}, fmt.Errorf("%s: %w: no entry %q in the landing queue of %s", op,
				ErrRepoLockEntryNotFound, id, l.Title())
		case !e.State.Open():
			return nil, core.RepoLock{}, fmt.Errorf("%s: %w: entry %s %s", op, ErrRepoLockEntrySettled, e.ID, e.State)
		case e.State != core.RepoLockEntryInBatch || e.TakenBy != sessionID:
			return nil, core.RepoLock{}, fmt.Errorf("%s: %w: entry %s is not in your batch: take it first (take)", op,
				ErrRepoLockEntryNotYours, e.ID)
		}
		entries = append(entries, e)
	}
	nowStr := core.FormatTime(now.UTC())
	for _, e := range entries {
		var q string
		var args []any
		switch how.Outcome {
		case RepoLockSettleLanded:
			q, args = `UPDATE repo_lock_entries SET state = 'landed', landed_sha = ?, settled_at = ? WHERE id = ?`,
				[]any{how.LandedSHA, nowStr, e.ID}
		case RepoLockSettleEjected:
			q, args = `UPDATE repo_lock_entries SET state = 'ejected', reason = ?, settled_at = ? WHERE id = ?`,
				[]any{how.Reason, nowStr, e.ID}
		default:
			q, args = `UPDATE repo_lock_entries SET state = 'queued', taken_by = '', taken_at = NULL WHERE id = ?`, []any{e.ID}
		}
		if _, err := tx.ExecContext(ctx, q+` AND state = 'in_batch' AND taken_by = ?`, append(args, sessionID)...); err != nil {
			return nil, core.RepoLock{}, fmt.Errorf("%s: %w", op, err)
		}
		if how.Outcome == RepoLockSettleRequeue || e.Session == sessionID {
			continue
		}
		reason, said := ClaimLanded, how.LandedSHA
		if how.Outcome == RepoLockSettleEjected {
			reason, said = ClaimEjected, how.Reason
		}
		if err := RecordClaimNotice(ctx, tx, ClaimNotice{
			SessionID: e.Session, Kind: ClaimResourceLanding, ResourceID: e.ID, Label: l.Label(),
			NewHolder: said, Reason: reason, LostAt: now,
		}); err != nil {
			return nil, core.RepoLock{}, fmt.Errorf("%s: %w", op, err)
		}
	}
	out := make([]core.RepoLockEntry, 0, len(entries))
	for _, e := range entries {
		got, _, err := llEntryByID(ctx, tx, e.ID)
		if err != nil {
			return nil, core.RepoLock{}, fmt.Errorf("%s: %w", op, err)
		}
		out = append(out, got)
	}
	if l, err = llTouchLock(ctx, tx, l.ID, now); err != nil {
		return nil, core.RepoLock{}, fmt.Errorf("%s: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, core.RepoLock{}, fmt.Errorf("%s: commit: %w", op, err)
	}
	return out, l, nil
}

// PruneSettledRepoLockEntries deletes the landing-queue entries settled before
// cutoff and reports how many. An open entry is never touched.
func PruneSettledRepoLockEntries(ctx context.Context, db *sql.DB, cutoff time.Time) (int64, error) {
	res, err := db.ExecContext(ctx, `DELETE FROM repo_lock_entries WHERE settled_at IS NOT NULL AND settled_at < ?
		AND state IN ('landed', 'ejected')`, core.FormatTime(cutoff.UTC()))
	if err != nil {
		return 0, fmt.Errorf("store.PruneSettledRepoLockEntries: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store.PruneSettledRepoLockEntries: rows affected: %w", err)
	}
	return n, nil
}

// llAttachLanding counts each lock's open landing-queue entries, for lkLocks.
func llAttachLanding(ctx context.Context, q lkQuerier, out []core.RepoLock, ids []any, in string) error {
	at := make(map[string]int, len(out))
	for i, l := range out {
		at[l.ID] = i
	}
	rows, err := q.QueryContext(ctx, `SELECT lock_id, state, COUNT(*) FROM repo_lock_entries WHERE lock_id IN `+in+`
		AND state IN ('queued', 'in_batch') GROUP BY lock_id, state`, ids...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var lockID, state string
		var n int
		if err := rows.Scan(&lockID, &state, &n); err != nil {
			return err
		}
		i, ok := at[lockID]
		if !ok {
			continue
		}
		if state == string(core.RepoLockEntryQueued) {
			out[i].Landing.Queued = n
		} else {
			out[i].Landing.InBatch = n
		}
	}
	return rows.Err()
}
