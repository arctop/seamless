package store

// Claim notices (migration 046): a session that lost a claim learns it once,
// on its next hook injection or Seamless tool result.
//
// A claim is lost three ways, and each records its notice in the transaction
// that takes the claim away, so a notice says exactly what happened: another
// session claims the task after its lease lapsed (ClaimTask's reclaim), the
// owner releases it (ForceReleaseTask), or the reaper releases it from a
// session that went idle once the lease had lapsed (ReleaseReapedClaims). A
// repo lock's hold is lost the same three ways (AcquireRepoLock's take of a
// lapsed hold, ForceReleaseRepoLock, ReleaseReapedRepoLocks). A holder that
// releases or closes its own task, releases its own lock, or ends its own
// session, loses nothing it does not know about, and is told nothing.
//
// Delivery claims the rows before anything renders (DeliverClaimNotices): the
// row's delivered_at is the claim, as access_moves.briefed_at is for a move's
// briefing (ClaimMoveBriefing), so "once" holds across a daemon restart and two
// concurrent deliveries cannot both carry a notice.
//
// Notices that are not losses ride the same table and the same delivery, with
// no migration of their own; each column keeps its type and only its reading
// changes:
//
//	reason        resource_kind  resource_id  new_holder       lease_expires_at  lost_at
//	gate_cleared  task           the step's   ""               NULL              when the gate was cleared
//	message       note           the note's   the sender's id  NULL              when the tell was sent
//	landed        landing        the entry's  the commit       NULL              when it settled
//	ejected       landing        the entry's  the reason code  NULL              when it settled
//
// A gate cleared on a step a session holds (ClaimGateCleared) is told to the
// holder unless the holder cleared it (recordGateCleared, in UpdateTask's
// transaction). It carries no text from the task.
//
// A message row is a tell: a session's pointer to a note another session left
// for it, from the tell feature, which the message board replaced. Nothing
// records one any more (RecordClaimNotice refuses its kind and reason), but a
// tell an earlier release recorded and never delivered is still carried once,
// in its own words (legacyTellText), so an upgrade loses no message and a
// notice wait it woke is answered by the next tool call. Warrants' notices
// (claim_notices_warrant.go) ride the table too.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// ClaimResourceTask is the kind of a task claim (tasks_claim): its notice's
// resource id is the task's (ClaimNotice.Kind).
const ClaimResourceTask = "task"

// ClaimResourceLock is the kind of a repo lock's hold (locks_acquire): its
// notice's resource id is the lock's, its label the lock's name, and it has no
// project.
const ClaimResourceLock = "lock"

// ClaimResourceHostLock is the kind of a host lock's hold (locks_acquire with
// kind host): its notice's resource id is the lock's, its label the lock's
// machine and name ("example-host gate"), and it has no project.
const ClaimResourceHostLock = "host_lock"

// How a claim was lost (ClaimNotice.Reason).
const (
	// ClaimLostReclaimed: another session claimed it after its lease lapsed.
	ClaimLostReclaimed = "reclaimed"
	// ClaimLostReleased: the owner released it (the console's release button,
	// `seam task release --force`).
	ClaimLostReleased = "released"
	// ClaimLostReaped: the reaper released it when the session went idle after
	// its lease lapsed.
	ClaimLostReaped = "reaped"
)

// ClaimGateCleared is the notice that is not a loss (the file comment's
// table): someone other than the holder cleared the gate on a step the
// session holds (kind task only).
const ClaimGateCleared = "gate_cleared"

// legacyTellKind and legacyTellReason are a tell's row (the file comment's
// table): kind note, reason message. Only an earlier release recorded them;
// RecordClaimNotice accepts neither, and Text still reads them.
const (
	legacyTellKind   = "note"
	legacyTellReason = "message"
)

// claimResourceKinds and claimLostReasons are the kinds and reasons
// RecordClaimNotice accepts.
var (
	claimResourceKinds = []string{ClaimResourceTask, ClaimResourceLock, ClaimResourceHostLock, ClaimResourceWarrant,
		ClaimResourceLanding}
	claimLostReasons = append([]string{ClaimLostReclaimed, ClaimLostReleased, ClaimLostReaped, ClaimGateCleared,
		ClaimLanded, ClaimEjected}, warrantNoticeStates...)
)

// ErrInvalidClaimNotice is a notice RecordClaimNotice refuses: one nobody could
// read, or one that could not say what happened.
var ErrInvalidClaimNotice = errors.New("store: invalid claim notice")

// ClaimNotice is one lost claim, as recorded and as delivered.
type ClaimNotice struct {
	ID string
	// SessionID is the session that held the claim: the one the notice is for.
	SessionID string
	// Kind and ResourceID name what the claim was on (ClaimResourceTask and the
	// task's id).
	Kind, ResourceID string
	// Label is a short identifier the holder knew the resource by beside its
	// id, "" when the id is its whole name (a task). Never free text: the
	// notice renders it as it is.
	Label string
	// Project is the resource's project, "" the global scope.
	Project string
	// NewHolder is the session that holds the resource now, "" when none does.
	NewHolder string
	// Reason is how the claim was lost (ClaimLost*).
	Reason string
	// LeaseExpiresAt is the lost claim's lease: when it lapsed, or would have.
	// nil when the claim carried none.
	LeaseExpiresAt *time.Time
	// LostAt is when the claim was lost.
	LostAt time.Time
	// DeliveredAt is when a hook injection or tool result carried the notice,
	// nil until one did.
	DeliveredAt *time.Time
}

// claimNoticeExecutor is the write subset shared by *sql.DB and *sql.Tx, so a
// notice lands inside the transaction that loses the claim.
type claimNoticeExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// RecordClaimNotice records that n.SessionID lost the claim n names, for
// DeliverClaimNotices to carry to it once. Call it inside the transaction that
// takes the claim away (ex is that *sql.Tx), so the notice exists exactly when
// the loss does. It mints the id when n.ID is empty. A notice without a
// session, a known kind, a resource id, a known reason or the time of the loss
// is refused (ErrInvalidClaimNotice), as is a reason on a kind it does not
// fit: a cleared gate is on a task, and a warrant's states on a warrant.
func RecordClaimNotice(ctx context.Context, ex claimNoticeExecutor, n ClaimNotice) error {
	const op = "store.RecordClaimNotice"
	if err := n.prepare(); err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if _, err := ex.ExecContext(ctx, `INSERT INTO claim_notices (`+claimNoticeInsertCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, n.insertArgs()...); err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	return nil
}

// claimNoticeInsertCols are the columns a recorded notice fills, in
// insertArgs' order.
const claimNoticeInsertCols = `id, session_id, resource_kind, resource_id, resource_label, project_slug,
	new_holder, reason, lease_expires_at, lost_at`

// prepare checks n against RecordClaimNotice's refusals and mints its id when
// it has none.
func (n *ClaimNotice) prepare() error {
	switch {
	case strings.TrimSpace(n.SessionID) == "":
		return fmt.Errorf("%w: no session", ErrInvalidClaimNotice)
	case !slices.Contains(claimResourceKinds, n.Kind):
		return fmt.Errorf("%w: resource kind %q: valid values are %s", ErrInvalidClaimNotice,
			n.Kind, strings.Join(claimResourceKinds, ", "))
	case strings.TrimSpace(n.ResourceID) == "":
		return fmt.Errorf("%w: no resource id", ErrInvalidClaimNotice)
	case !slices.Contains(claimLostReasons, n.Reason):
		return fmt.Errorf("%w: reason %q: valid values are %s", ErrInvalidClaimNotice,
			n.Reason, strings.Join(claimLostReasons, ", "))
	case n.Reason == ClaimGateCleared && n.Kind != ClaimResourceTask,
		(n.Kind == ClaimResourceWarrant) != warrantNoticeReason(n.Reason),
		(n.Kind == ClaimResourceLanding) != (n.Reason == ClaimLanded || n.Reason == ClaimEjected):
		return fmt.Errorf("%w: reason %q does not fit resource kind %q", ErrInvalidClaimNotice, n.Reason, n.Kind)
	case n.LostAt.IsZero():
		return fmt.Errorf("%w: no time of loss", ErrInvalidClaimNotice)
	}
	if n.ID == "" {
		id, err := core.NewID()
		if err != nil {
			return err
		}
		n.ID = id
	}
	return nil
}

// insertArgs are n's values for claimNoticeInsertCols.
func (n ClaimNotice) insertArgs() []any {
	var lease any // NULL: the claim carried no lease
	if n.LeaseExpiresAt != nil {
		lease = core.FormatTime(*n.LeaseExpiresAt)
	}
	return []any{n.ID, n.SessionID, n.Kind, n.ResourceID, n.Label, n.Project, n.NewHolder, n.Reason,
		lease, core.FormatTime(n.LostAt)}
}

const claimNoticeCols = `id, session_id, resource_kind, resource_id, resource_label, project_slug,
	new_holder, reason, lease_expires_at, lost_at, delivered_at`

// DeliverClaimNotices claims every notice pending for the given sessions and
// returns them, oldest loss first: the caller carries each to its holder now,
// and no later call returns it again. The claim is the row's delivered_at, set
// to now in one statement, so of two concurrent calls one gets each notice,
// and a daemon restart does not deliver one twice. It commits only once every
// claimed row is read: a failure claims nothing. No sessions, nothing claimed.
//
// Every tool call and every prompt asks, and almost every answer is "none", so
// an indexed read (idx_claim_notices_pending) answers that first: only a
// session with a notice waiting takes the write lock.
func DeliverClaimNotices(ctx context.Context, db *sql.DB, sessionIDs []string, now time.Time) ([]ClaimNotice, error) {
	const op = "store.DeliverClaimNotices"
	var ids []any
	for _, id := range sessionIDs {
		if id != "" && !slices.Contains(ids, any(id)) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	in := `session_id IN (` + placeholders(len(ids)) + `) AND delivered_at IS NULL`
	var waiting int
	err := readHandle(db).QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM claim_notices WHERE `+in+`)`, ids...).Scan(&waiting)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	if waiting == 0 {
		return nil, nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	args := append([]any{core.FormatTime(now)}, ids...)
	rows, err := tx.QueryContext(ctx, `UPDATE claim_notices SET delivered_at = ? WHERE `+in+`
		 RETURNING `+claimNoticeCols, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	notices, err := scanClaimNotices(rows)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%s: commit: %w", op, err)
	}
	slices.SortFunc(notices, func(a, b ClaimNotice) int {
		if c := a.LostAt.Compare(b.LostAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return notices, nil
}

// PendingClaimNotices returns the notices waiting for sessionID, oldest loss
// first, without claiming them.
func PendingClaimNotices(ctx context.Context, db *sql.DB, sessionID string) ([]ClaimNotice, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+claimNoticeCols+` FROM claim_notices
		WHERE session_id = ? AND delivered_at IS NULL ORDER BY lost_at, id`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("store.PendingClaimNotices: %w", err)
	}
	notices, err := scanClaimNotices(rows)
	if err != nil {
		return nil, fmt.Errorf("store.PendingClaimNotices: %w", err)
	}
	return notices, nil
}

// PendingClaimNoticeCount returns how many notices wait for sessionID, without
// claiming them: the count a seam CLI call is answered with
// (internal/mcp claim_notice.go), so `seam task wait` can wake a session that
// has something waiting while only the agent's own tool calls take it. The
// pending index answers it.
func PendingClaimNoticeCount(ctx context.Context, db *sql.DB, sessionID string) (int, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM claim_notices
		WHERE session_id = ? AND delivered_at IS NULL`, sessionID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store.PendingClaimNoticeCount: %w", err)
	}
	return n, nil
}

// PruneDeliveredClaimNotices deletes the notices delivered before cutoff and
// returns how many it deleted. Every reader asks only for pending notices, so
// a delivered row is never read again; the gardener's upkeep prunes them on
// the tool-event retention window, keeping the table bounded now that gate
// and warrant notices add to it. A pending notice is kept however old: its
// conversation may still come back for it.
func PruneDeliveredClaimNotices(ctx context.Context, db *sql.DB, cutoff time.Time) (int64, error) {
	res, err := db.ExecContext(ctx, `DELETE FROM claim_notices WHERE delivered_at IS NOT NULL AND delivered_at < ?`,
		core.FormatTime(cutoff))
	if err != nil {
		return 0, fmt.Errorf("store.PruneDeliveredClaimNotices: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store.PruneDeliveredClaimNotices: rows affected: %w", err)
	}
	return n, nil
}

// scanClaimNotices reads every row a claimNoticeCols query returns, closing
// them.
func scanClaimNotices(rows *sql.Rows) ([]ClaimNotice, error) {
	defer func() { _ = rows.Close() }()
	var out []ClaimNotice
	for rows.Next() {
		var (
			n                ClaimNotice
			lease, delivered sql.NullString
			lost             string
			err              error
		)
		if err := rows.Scan(&n.ID, &n.SessionID, &n.Kind, &n.ResourceID, &n.Label, &n.Project,
			&n.NewHolder, &n.Reason, &lease, &lost, &delivered); err != nil {
			return nil, err
		}
		if n.LostAt, err = core.ParseTime(lost); err != nil {
			return nil, fmt.Errorf("claim notice %s lost_at: %w", n.ID, err)
		}
		for _, f := range []struct {
			raw sql.NullString
			dst **time.Time
		}{{lease, &n.LeaseExpiresAt}, {delivered, &n.DeliveredAt}} {
			if !f.raw.Valid {
				continue
			}
			t, err := core.ParseTime(f.raw.String)
			if err != nil {
				return nil, fmt.Errorf("claim notice %s: %w", n.ID, err)
			}
			*f.dst = &t
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// ClaimNoticeTexts renders notices for the request in ctx (ClaimNotice.Text).
// The session that holds a claim now, or that sent a tell, is named only when
// this request may see it: a session its own principal started
// (access.SessionAccountOK), in a project it may see (access.Visible). Any
// other is "another session", as is one this read cannot find: a less specific
// notice, never a wrong one.
func ClaimNoticeTexts(ctx context.Context, db *sql.DB, notices []ClaimNotice) []string {
	out := make([]string, 0, len(notices))
	for _, n := range notices {
		if n.Kind == ClaimResourceWarrant || n.Kind == ClaimResourceLanding {
			// A warrant's new_holder is the warrant that replaced it, and a
			// landing entry's the commit it landed as or its reason: no session.
			out = append(out, n.Text(""))
			continue
		}
		out = append(out, n.Text(claimNoticeHolderName(ctx, db, n.NewHolder)))
	}
	return out
}

// claimNoticeHolderName is the name the request in ctx may know session id by,
// "" when it may not see it or there is none to find.
func claimNoticeHolderName(ctx context.Context, db *sql.DB, id string) string {
	if id == "" {
		return ""
	}
	sess, found, err := SessionByID(ctx, db, id)
	if err != nil || !found {
		return ""
	}
	if !access.SessionAccountOK(ctx, sess.Account) || !access.Visible(ctx, sess.ProjectSlug) {
		return ""
	}
	if sess.Name == "" {
		return sess.ID
	}
	return sess.Name
}

// Text is the notice as its holder reads it: what the claim was on, how and
// when it was lost and to whom, and what to do now. newHolder is the name to
// give the session that holds the resource now; "" says "another session"
// (ClaimNoticeTexts decides which this reader may see). It carries identifiers
// and times only: no text from the resource itself. A cleared gate and a tell
// an earlier release recorded read as what they are (gateClearedText,
// legacyTellText), newHolder naming a tell's sender.
func (n ClaimNotice) Text(newHolder string) string {
	switch {
	case n.Kind == ClaimResourceWarrant:
		return n.warrantText()
	case n.Kind == ClaimResourceLanding:
		return n.landingText()
	case n.Reason == ClaimGateCleared:
		return n.gateClearedText()
	case n.Kind == legacyTellKind && n.Reason == legacyTellReason:
		return n.legacyTellText(newHolder)
	}
	w := n.words()
	what := n.Kind + " " + n.ResourceID
	switch n.Kind {
	case ClaimResourceLock:
		what = "repo lock " + n.ResourceID
	case ClaimResourceHostLock:
		what = "host lock " + n.ResourceID
	}
	if n.Label != "" {
		what += " (" + n.Label + ")"
	}
	switch {
	case n.Kind == ClaimResourceLock, n.Kind == ClaimResourceHostLock:
		// A repo lock is no project's: it guards a repository's refs. A host
		// lock is a machine's.
	case n.Project != "":
		what += " in project " + n.Project
	default:
		what += " in the global scope"
	}
	lapsed := "had no lease"
	if n.LeaseExpiresAt != nil {
		lapsed = "lapsed at " + access.Clock(*n.LeaseExpiresAt)
	}
	at := access.Clock(n.LostAt)
	switch n.Reason {
	case ClaimLostReclaimed:
		who := "another session"
		if newHolder != "" {
			who = "session " + newHolder
		}
		return w.title + ": your " + w.hold + " on " + what + " " + lapsed + ", and " + who + " " + w.took + " it at " + at +
			". Pick other work, or " + w.take + " it again" + w.how + " once it is free." + w.keep
	case ClaimLostReleased:
		return w.title + ": the owner released your " + w.hold + " on " + what + " at " + at +
			". " + w.Take + " it again" + w.how + " if it is still free, or pick other work."
	case ClaimLostReaped:
		return w.title + ": your " + w.hold + " on " + what + " " + lapsed + ", and it was released at " + at +
			", when this session had gone idle. " + w.Take + " it again" + w.how + " if it is still free, or pick other work." + w.keep
	}
	return w.title + ": your " + w.hold + " on " + what + " ended at " + at + "."
}

// where is the notice's project as a phrase: "in project p", or the global
// scope's words.
func (n ClaimNotice) where() string {
	if n.Project == "" {
		return "in the global scope"
	}
	return "in project " + n.Project
}

// gateClearedText is a cleared gate's notice: which step, where and when, and
// how to read what the clearing said. Never the gate's note: the holder reads
// that through the task, under its own read fence.
func (n ClaimNotice) gateClearedText() string {
	return "Gate cleared: the gate on task " + n.ResourceID + " " + n.where() + " was cleared at " +
		access.Clock(n.LostAt) + ". Read it with tasks_list id=" + n.ResourceID + "."
}

// landingText is the notice of a landing-queue entry that settled: landed as
// the commit new_holder names, or ejected for the reason it names. It names
// the entry and its lock, never the change's text.
func (n ClaimNotice) landingText() string {
	what := "your entry " + n.ResourceID
	if n.Label != "" {
		what += " in the landing queue of LOCK " + n.Label
	}
	at := access.Clock(n.LostAt)
	if n.Reason == ClaimLanded {
		return "Landed: " + what + " landed as " + n.NewHolder + " at " + at + "."
	}
	return "Ejected: " + what + " was ejected at " + at + " (" + n.NewHolder + "): it did not land. Fix the change, " +
		"then submit it again (locks_land action=submit, or `seam lock submit`)."
}

// legacyTellText is the notice of a tell an earlier release recorded: who
// left a message (sender, "" for another session, or for none when the tell
// came from no session), in which note, and what to do. Never the note's
// text: the recipient reads that itself.
func (n ClaimNotice) legacyTellText(sender string) string {
	who := "another session left a message for you"
	switch {
	case sender != "":
		who = "session " + sender + " left a message for you"
	case n.NewHolder == "":
		who = "a message was left for you"
	}
	where := "project " + n.Project
	if n.Project == "" {
		where = "the global scope"
	}
	return "Message: " + who + " in note " + n.ResourceID + " (" + where + ") at " + access.Clock(n.LostAt) +
		". Read it with notes_read id=" + n.ResourceID + ", act on it, and answer in that note."
}

// claimNoticeWords are the words a notice uses for its kind of hold.
type claimNoticeWords struct {
	title, hold, took, take, Take, how, keep string
}

// words picks a notice's words: a repo lock is held and acquired, a task
// claimed.
func (n ClaimNotice) words() claimNoticeWords {
	if n.Kind == ClaimResourceLock {
		return claimNoticeWords{title: "Lock lost", hold: "hold", took: "acquired", take: "acquire", Take: "Acquire",
			how: " with locks_acquire", keep: " To keep a lock through a long landing, acquire it again before its lease lapses."}
	}
	if n.Kind == ClaimResourceHostLock {
		return claimNoticeWords{title: "Lock lost", hold: "hold", took: "acquired", take: "acquire", Take: "Acquire",
			how: " with locks_acquire kind=host", keep: " To keep a host lock through a long job, acquire it again " +
				"before its lease lapses, or run the job under `seam lock run`, which does."}
	}
	w := claimNoticeWords{title: "Claim lost", hold: "claim", took: "claimed", take: "claim", Take: "Claim",
		keep: " To keep a claim through long work, re-claim it before its lease lapses."}
	if n.Kind == ClaimResourceTask {
		w.how = " with tasks_claim"
	}
	return w
}
