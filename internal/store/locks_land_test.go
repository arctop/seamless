package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// llSHA is a full commit id made of one hex digit.
func llSHA(c string) string { return strings.Repeat(c, 40) }

// llRig is a repo lock with two live sessions that submit, and a lander that
// holds the lock. Its clock moves on a millisecond with each submit (tick):
// entries queued at one instant are in id order, and ids made within a
// millisecond are not in the order they were made.
type llRig struct {
	db                 *sql.DB
	lock               core.RepoLock
	alice, bob, lander string
	now                time.Time
}

func llNewRig(t *testing.T) *llRig {
	t.Helper()
	db := openTestDB(t)
	now := lqNow()
	r := &llRig{db: db, now: now,
		lock:   lkTestDeclare(t, db, CWDIdentity{Host: "h", RepoRoot: "/work/app"}, "main").Lock,
		alice:  lqSession(t, db, "cc/alice", core.SessionActive, now),
		bob:    lqSession(t, db, "cc/bob", core.SessionActive, now),
		lander: lqSession(t, db, "cc/lander", core.SessionActive, now),
	}
	_, err := AcquireRepoLock(context.Background(), db, r.lock.ID, r.lander, time.Hour, now)
	require.NoError(t, err)
	return r
}

// tick moves the rig's clock on a millisecond.
func (r *llRig) tick() { r.now = r.now.Add(time.Millisecond) }

func (r *llRig) submit(t *testing.T, session, ref, tip, task string) RepoLockSubmitted {
	t.Helper()
	r.tick()
	got, err := SubmitRepoLockEntry(context.Background(), r.db, RepoLockSubmission{LockID: r.lock.ID, Session: session,
		Ref: ref, Tip: tip, Base: llSHA("0"), Task: task}, r.now)
	require.NoError(t, err)
	return got
}

func llIDs(es []core.RepoLockEntry) []string {
	out := make([]string, 0, len(es))
	for _, e := range es {
		out = append(out, e.ID)
	}
	return out
}

// An entry joins the back of its lock's queue; its submitter's resubmit of the
// same ref updates its tip, base and task in its place. One open entry per ref
// and per task; a ref another live session submitted is refused, and one whose
// submitter's session ended passes to the next submitter.
func TestSubmitRepoLockEntry_OneOpenEntryPerRefAndTask(t *testing.T) {
	r := llNewRig(t)
	ctx := context.Background()
	taskA, err := core.NewID()
	require.NoError(t, err)

	a := r.submit(t, r.alice, "refs/heads/land/a", llSHA("a"), taskA)
	require.False(t, a.Resubmitted)
	require.Equal(t, core.RepoLockEntryQueued, a.Entry.State)
	require.Equal(t, 1, a.Entry.Position)
	require.Equal(t, taskA, a.Entry.Task)
	require.Equal(t, core.RepoLockLanding{Queued: 1}, a.Lock.Landing)
	b := r.submit(t, r.bob, "refs/heads/land/b", llSHA("b"), "")
	require.Equal(t, 2, b.Entry.Position)

	again := r.submit(t, r.alice, "refs/heads/land/a", llSHA("c"), "")
	require.True(t, again.Resubmitted)
	require.Equal(t, a.Entry.ID, again.Entry.ID)
	require.Equal(t, llSHA("c"), again.Entry.Tip)
	require.Equal(t, 1, again.Entry.Position, "a resubmit keeps its place")
	require.Equal(t, taskA, again.Entry.Task, "a resubmit that names no task keeps the entry's")

	_, err = SubmitRepoLockEntry(ctx, r.db, RepoLockSubmission{LockID: r.lock.ID, Session: r.alice,
		Ref: "refs/heads/land/other", Tip: llSHA("d"), Base: llSHA("0"), Task: taskA}, r.now)
	require.ErrorIs(t, err, ErrRepoLockEntryTaken, "a task has one open entry")
	require.Contains(t, err.Error(), a.Entry.ID)

	_, err = SubmitRepoLockEntry(ctx, r.db, RepoLockSubmission{LockID: r.lock.ID, Session: r.alice,
		Ref: "refs/heads/land/b", Tip: llSHA("d"), Base: llSHA("0")}, r.now)
	require.ErrorIs(t, err, ErrRepoLockEntryTaken, "bob's live session submitted that ref")

	_, err = r.db.ExecContext(ctx, `UPDATE sessions SET status = ? WHERE id = ?`, string(core.SessionCompleted), r.bob)
	require.NoError(t, err)
	adopted := r.submit(t, r.alice, "refs/heads/land/b", llSHA("e"), "")
	require.True(t, adopted.Resubmitted)
	require.Equal(t, b.Entry.ID, adopted.Entry.ID)
	require.Equal(t, r.alice, adopted.Entry.Session, "an ended submitter's entry passes on")
	require.Equal(t, 2, adopted.Entry.Position)
}

// A submission refuses what it cannot store, and a lock with no landing queue.
func TestSubmitRepoLockEntry_RefusesWhatItCannotStore(t *testing.T) {
	r := llNewRig(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		s    RepoLockSubmission
	}{
		{"a pattern", RepoLockSubmission{Ref: "refs/heads/land/*", Tip: llSHA("a"), Base: llSHA("0")}},
		{"a short ref", RepoLockSubmission{Ref: "land/a", Tip: llSHA("a"), Base: llSHA("0")}},
		{"a short tip", RepoLockSubmission{Ref: "refs/heads/land/a", Tip: "abc1234", Base: llSHA("0")}},
		{"an upper-case base", RepoLockSubmission{Ref: "refs/heads/land/a", Tip: llSHA("a"), Base: llSHA("A")}},
		{"no base", RepoLockSubmission{Ref: "refs/heads/land/a", Tip: llSHA("a")}},
		{"a task that is no id", RepoLockSubmission{Ref: "refs/heads/land/a", Tip: llSHA("a"), Base: llSHA("0"), Task: "fix-it"}},
	} {
		tc.s.LockID, tc.s.Session = r.lock.ID, r.alice
		_, err := SubmitRepoLockEntry(ctx, r.db, tc.s, r.now)
		require.ErrorIs(t, err, core.ErrRepoLockEntry, tc.name)
	}
	sha256 := strings.Repeat("f", 64)
	_, err := SubmitRepoLockEntry(ctx, r.db, RepoLockSubmission{LockID: r.lock.ID, Session: r.alice,
		Ref: "refs/heads/land/a", Tip: sha256, Base: sha256}, r.now)
	require.NoError(t, err, "a SHA-256 repository's ids are full ids too")

	host := lhDeclare(t, r.db, "example-host", "gate", 1)
	_, err = SubmitRepoLockEntry(ctx, r.db, RepoLockSubmission{LockID: host.ID, Session: r.alice,
		Ref: "refs/heads/land/b", Tip: llSHA("b"), Base: llSHA("0")}, r.now)
	require.ErrorIs(t, err, ErrRepoLockNoLanding)
	_, err = SubmitRepoLockEntry(ctx, r.db, RepoLockSubmission{LockID: "01NOSUCHLOCK", Session: r.alice,
		Ref: "refs/heads/land/b", Tip: llSHA("b"), Base: llSHA("0")}, r.now)
	require.ErrorIs(t, err, ErrRepoLockNotFound)
}

// The holder takes a batch in queue order, at most max in all, and settles
// each entry: landed, ejected or requeued (back to its place). Each landed or
// ejected submitter is told once; a resubmit while in a batch is refused, and
// only the holder takes or settles.
func TestLandingQueue_TakeAndSettle(t *testing.T) {
	r := llNewRig(t)
	ctx := context.Background()
	a := r.submit(t, r.alice, "refs/heads/land/a", llSHA("a"), "").Entry
	b := r.submit(t, r.bob, "refs/heads/land/b", llSHA("b"), "").Entry
	c := r.submit(t, r.alice, "refs/heads/land/c", llSHA("c"), "").Entry

	_, err := TakeRepoLockEntries(ctx, r.db, r.lock.ID, r.alice, 0, r.now)
	require.ErrorIs(t, err, ErrRepoLockNotHolder)

	one, err := TakeRepoLockEntries(ctx, r.db, r.lock.ID, r.lander, 1, r.now)
	require.NoError(t, err)
	require.Equal(t, 1, one.Taken)
	require.Equal(t, []string{a.ID}, llIDs(one.Batch))
	require.Equal(t, core.RepoLockEntryInBatch, one.Batch[0].State)
	require.Equal(t, r.lander, one.Batch[0].TakenBy)
	require.Equal(t, core.RepoLockLanding{Queued: 2, InBatch: 1}, one.Lock.Landing)

	all, err := TakeRepoLockEntries(ctx, r.db, r.lock.ID, r.lander, 0, r.now)
	require.NoError(t, err)
	require.Equal(t, 2, all.Taken)
	require.Equal(t, []string{a.ID, b.ID, c.ID}, llIDs(all.Batch), "the whole batch, in queue order")

	_, err = SubmitRepoLockEntry(ctx, r.db, RepoLockSubmission{LockID: r.lock.ID, Session: r.alice,
		Ref: "refs/heads/land/a", Tip: llSHA("d"), Base: llSHA("0")}, r.now)
	require.ErrorIs(t, err, ErrRepoLockEntryInBatch, "the lander may be landing that very tip")
	_, _, err = WithdrawRepoLockEntry(ctx, r.db, a.ID, r.alice, r.now)
	require.ErrorIs(t, err, ErrRepoLockEntryInBatch)

	_, _, err = SettleRepoLockEntries(ctx, r.db, r.lock.ID, r.alice, []string{a.ID},
		RepoLockSettlement{Outcome: RepoLockSettleLanded, LandedSHA: llSHA("1")}, r.now)
	require.ErrorIs(t, err, ErrRepoLockNotHolder)
	_, _, err = SettleRepoLockEntries(ctx, r.db, r.lock.ID, r.lander, []string{a.ID},
		RepoLockSettlement{Outcome: RepoLockSettleLanded}, r.now)
	require.ErrorIs(t, err, core.ErrRepoLockEntry, "a landed entry names its commit")
	_, _, err = SettleRepoLockEntries(ctx, r.db, r.lock.ID, r.lander, []string{a.ID},
		RepoLockSettlement{Outcome: RepoLockSettleEjected, Reason: core.RepoLockEjectWithdrawn}, r.now)
	require.ErrorIs(t, err, core.ErrRepoLockEntry, "only a withdrawal withdraws")
	_, _, err = SettleRepoLockEntries(ctx, r.db, r.lock.ID, r.lander, []string{a.ID, "01NOSUCHENTRY"},
		RepoLockSettlement{Outcome: RepoLockSettleLanded, LandedSHA: llSHA("1")}, r.now)
	require.ErrorIs(t, err, ErrRepoLockEntryNotFound)
	got, ok, err := RepoLockEntryByID(ctx, r.db, a.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, core.RepoLockEntryInBatch, got.State, "a settle is all or none")

	landed, l, err := SettleRepoLockEntries(ctx, r.db, r.lock.ID, r.lander, []string{a.ID},
		RepoLockSettlement{Outcome: RepoLockSettleLanded, LandedSHA: llSHA("1")}, r.now)
	require.NoError(t, err)
	require.Equal(t, core.RepoLockEntryLanded, landed[0].State)
	require.Equal(t, llSHA("1"), landed[0].LandedSHA)
	require.NotNil(t, landed[0].SettledAt)
	require.Equal(t, core.RepoLockLanding{InBatch: 2}, l.Landing)
	landedAt := r.now
	r.tick()
	ejectedAt := r.now
	ejected, _, err := SettleRepoLockEntries(ctx, r.db, r.lock.ID, r.lander, []string{b.ID},
		RepoLockSettlement{Outcome: RepoLockSettleEjected, Reason: core.RepoLockEjectConflict}, r.now)
	require.NoError(t, err)
	require.Equal(t, core.RepoLockEjectConflict, ejected[0].Reason)
	_, _, err = SettleRepoLockEntries(ctx, r.db, r.lock.ID, r.lander, []string{b.ID},
		RepoLockSettlement{Outcome: RepoLockSettleRequeue}, r.now)
	require.ErrorIs(t, err, ErrRepoLockEntrySettled)

	// A requeue goes back to its place, ahead of what was submitted since.
	d := r.submit(t, r.bob, "refs/heads/land/d", llSHA("d"), "").Entry
	back, _, err := SettleRepoLockEntries(ctx, r.db, r.lock.ID, r.lander, []string{c.ID},
		RepoLockSettlement{Outcome: RepoLockSettleRequeue}, r.now)
	require.NoError(t, err)
	require.Equal(t, core.RepoLockEntryQueued, back[0].State)
	require.Equal(t, 1, back[0].Position)
	require.Empty(t, back[0].TakenBy)
	queue, err := RepoLockEntries(ctx, r.db, r.lock.ID, 10)
	require.NoError(t, err)
	require.Equal(t, []string{c.ID, d.ID, b.ID, a.ID}, llIDs(queue), "queued in order, then settled, newest first")
	require.Equal(t, 2, queue[1].Position)

	// Alice hears once that a landed; bob that b was ejected; nobody of c.
	notices, err := DeliverClaimNotices(ctx, r.db, []string{r.alice, r.bob}, r.now)
	require.NoError(t, err)
	texts := ClaimNoticeTexts(ctx, r.db, notices)
	require.Len(t, texts, 2)
	require.Contains(t, texts, "Landed: your entry "+a.ID+" in the landing queue of LOCK app main landed as "+llSHA("1")+
		" at "+access.Clock(landedAt)+".")
	require.Contains(t, texts, "Ejected: your entry "+b.ID+" in the landing queue of LOCK app main was ejected at "+
		access.Clock(ejectedAt)+" (conflict): it did not land. Fix the change, then submit it again (locks_land action=submit, "+
		"or `seam lock submit`).")
}

// A batch its taker never settled -- the lander lost the lock -- is the next
// holder's: its take takes those entries first.
func TestLandingQueue_TheNextHolderTakesAnUnsettledBatch(t *testing.T) {
	r := llNewRig(t)
	ctx := context.Background()
	a := r.submit(t, r.alice, "refs/heads/land/a", llSHA("a"), "").Entry
	_, err := TakeRepoLockEntries(ctx, r.db, r.lock.ID, r.lander, 0, r.now)
	require.NoError(t, err)
	b := r.submit(t, r.bob, "refs/heads/land/b", llSHA("b"), "").Entry
	_, err = ReleaseRepoLock(ctx, r.db, r.lock.ID, r.lander, r.now)
	require.NoError(t, err)

	_, err = AcquireRepoLock(ctx, r.db, r.lock.ID, r.bob, time.Hour, r.now)
	require.NoError(t, err)
	got, err := TakeRepoLockEntries(ctx, r.db, r.lock.ID, r.bob, 0, r.now)
	require.NoError(t, err)
	require.Equal(t, 2, got.Taken)
	require.Equal(t, []string{a.ID, b.ID}, llIDs(got.Batch))
	for _, e := range got.Batch {
		require.Equal(t, r.bob, e.TakenBy)
	}
	// The settler that submitted b itself is told nothing of it.
	_, _, err = SettleRepoLockEntries(ctx, r.db, r.lock.ID, r.bob, []string{a.ID, b.ID},
		RepoLockSettlement{Outcome: RepoLockSettleLanded, LandedSHA: llSHA("2")}, r.now)
	require.NoError(t, err)
	pending, err := PendingClaimNotices(ctx, r.db, r.bob)
	require.NoError(t, err)
	require.Empty(t, pending)
	pending, err = PendingClaimNotices(ctx, r.db, r.alice)
	require.NoError(t, err)
	require.Len(t, pending, 1)
}

// Only an entry's submitter withdraws it, and only while it is queued.
func TestWithdrawRepoLockEntry(t *testing.T) {
	r := llNewRig(t)
	ctx := context.Background()
	a := r.submit(t, r.alice, "refs/heads/land/a", llSHA("a"), "").Entry
	_, _, err := WithdrawRepoLockEntry(ctx, r.db, a.ID, r.bob, r.now)
	require.ErrorIs(t, err, ErrRepoLockEntryNotYours)
	got, l, err := WithdrawRepoLockEntry(ctx, r.db, a.ID, r.alice, r.now)
	require.NoError(t, err)
	require.Equal(t, core.RepoLockEntryEjected, got.State)
	require.Equal(t, core.RepoLockEjectWithdrawn, got.Reason)
	require.Equal(t, core.RepoLockLanding{}, l.Landing)
	_, _, err = WithdrawRepoLockEntry(ctx, r.db, a.ID, r.alice, r.now)
	require.ErrorIs(t, err, ErrRepoLockEntrySettled)
	_, _, err = WithdrawRepoLockEntry(ctx, r.db, "01NOSUCHENTRY", r.alice, r.now)
	require.ErrorIs(t, err, ErrRepoLockEntryNotFound)
	// The ref is free for a new entry, at the back of the queue.
	again := r.submit(t, r.alice, "refs/heads/land/a", llSHA("b"), "")
	require.False(t, again.Resubmitted)
	require.NotEqual(t, a.ID, again.Entry.ID)
	pending, err := PendingClaimNotices(ctx, r.db, r.alice)
	require.NoError(t, err)
	require.Empty(t, pending, "a withdrawal tells nobody")
}

// The upkeep prunes settled entries past the cutoff, never an open one.
func TestPruneSettledRepoLockEntries(t *testing.T) {
	r := llNewRig(t)
	ctx := context.Background()
	a := r.submit(t, r.alice, "refs/heads/land/a", llSHA("a"), "").Entry
	b := r.submit(t, r.alice, "refs/heads/land/b", llSHA("b"), "").Entry
	_, _, err := WithdrawRepoLockEntry(ctx, r.db, a.ID, r.alice, r.now)
	require.NoError(t, err)

	n, err := PruneSettledRepoLockEntries(ctx, r.db, r.now)
	require.NoError(t, err)
	require.Zero(t, n, "settled at the cutoff is kept")
	n, err = PruneSettledRepoLockEntries(ctx, r.db, r.now.Add(time.Second))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	_, ok, err := RepoLockEntryByID(ctx, r.db, a.ID)
	require.NoError(t, err)
	require.False(t, ok)
	_, ok, err = RepoLockEntryByID(ctx, r.db, b.ID)
	require.NoError(t, err)
	require.True(t, ok, "an open entry is never pruned")
}

// A landing notice fits only its own kind.
func TestRecordClaimNotice_LandingReasonsFitTheirKind(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	for _, n := range []ClaimNotice{
		{SessionID: "s", Kind: ClaimResourceLanding, ResourceID: "e", Reason: ClaimLostReleased, LostAt: lkNow},
		{SessionID: "s", Kind: ClaimResourceTask, ResourceID: "t", Reason: ClaimLanded, LostAt: lkNow},
	} {
		require.True(t, errors.Is(RecordClaimNotice(ctx, db, n), ErrInvalidClaimNotice), n)
	}
}
