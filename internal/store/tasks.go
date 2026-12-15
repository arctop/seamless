// Task CRUD and the declarations the rest of the tasks_*.go files share.
// The dependency-aware queue splits across: tasks_claim.go (leases), tasks_deps.go
// (the edge DAG), tasks_query.go (the ready/blocked/list reads), tasks_plans.go
// (plan rollups) and tasks_scan.go (row scanning).
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// taskCols is the SELECT list for the tasks table, matching scanTask.
const taskCols = `id, project_slug, title, body, status, created_by,
	plan_slug, claimed_by, lease_expires_at, favorite, created_at, updated_at, closed_at,
	account, updated_account,
	kind, gate_who, gate_what, gate_decision, gate_ready_when, gate_cleared_at, gate_cleared_by, gate_note,
	approval_state, approved_hash, approved_at, approved_by,
	filed_warrant, filed_for, filed_via`

// ErrTaskNotFound is returned when a task id does not exist (e.g. a dangling
// depends_on reference).
var ErrTaskNotFound = errors.New("task not found")

// rowQuerier is the read subset shared by *sql.DB and *sql.Tx, so the cycle and
// dangling-reference checks run identically inside or outside a transaction.
type rowQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// TaskPatch is the set of mutable fields UpdateTask may change; nil fields are
// left untouched. AddDependsOn edges are added (existing edges are kept).
// ProjectSlug reassigns the task to another project (used when a split moves a
// project's open work to a child); the holder-lock still applies.
//
// RemoveDependsOn edges are removed: each id that is one of the task's
// blockers stops being one, and an id that is not is left alone and reported
// (TaskUpdateResult.AbsentDependsOn) -- a no-op, never an error. A blocker in a
// project the request's View does not reach (access.Visible, peer_auth) counts
// as not a blocker: it is neither removed nor told apart from an id that
// names nothing, the rule the MCP surface applies to an added one. An id may
// not be both added and removed in one patch (ErrTaskDepConflict).
//
// AddCommits records commit ids on the task (commit records: full lowercase
// ids, each a no-op when already recorded), attributed to the actor. They land
// in the same transaction as the rest of the patch and behind the same holder
// lock, so whoever may update the task may record its commits, and a task
// another session holds refuses them like any other change.
//
// IfClaimedBy changes nothing: it is a precondition. Set, the patch applies
// only while the task's claim, live or lapsed, is held by that session, read
// inside the update's transaction; otherwise the update is refused with
// ErrTaskClaimConflict and writes nothing. A receipt's write (SendReceipt)
// sets it to the pre-move session whose claim JudgeReceipt judged.
//
// Kind turns a step into a gate or back. Gate edits the task's gate and
// ClearGate clears it (TaskGatePatch, TaskGateClear: one patch may not carry
// both); the task must satisfy the gate rules afterwards (ErrTaskGate).
//
// Body replaces the whole body. AppendBody adds a line to it instead, read and
// written inside the update's transaction (appendTaskBody: a blank line, the
// UTC minute, " -- " and the text), so two appends cannot lose one; it may not
// be blank, nor ride beside Body (ErrTaskBodyAppendBlank, ErrTaskBodyConflict).
// Whichever changes the stored body keeps the body it replaced as the task's
// newest revision, in the same transaction (keepBodyRevisionTx); a patch that
// leaves the body as it was, or replaces an empty one, keeps none.
type TaskPatch struct {
	Status          *core.TaskStatus
	Title           *string
	Body            *string
	AppendBody      *string
	ProjectSlug     *string
	AddDependsOn    []string
	RemoveDependsOn []string
	AddCommits      []string
	IfClaimedBy     *string
	Kind            *core.TaskKind
	Gate            *TaskGatePatch
	ClearGate       *TaskGateClear
}

// onlyRemovals reports whether the patch asks for nothing but blocker
// removals, so a patch whose every removal names a non-blocker changes nothing.
func (p TaskPatch) onlyRemovals() bool {
	return len(p.RemoveDependsOn) > 0 && p.Status == nil && p.Title == nil && p.Body == nil &&
		p.AppendBody == nil && p.ProjectSlug == nil && len(p.AddDependsOn) == 0 && len(p.AddCommits) == 0 &&
		p.Kind == nil && p.Gate == nil && p.ClearGate == nil
}

// ErrTaskDepConflict is returned when one patch both adds and removes the same
// dependency: the two orders mean opposite things, so neither is guessed.
var ErrTaskDepConflict = errors.New("dependency both added and removed")

// TaskUpdateResult is UpdateTaskDetailed's answer: the task after the patch,
// and what the patch's removals did.
type TaskUpdateResult struct {
	Task core.Task
	// From is the task's status before the patch, read inside its transaction:
	// a history record of the update tells a status move (From !=
	// Task.Status) from an update that moved none.
	From core.TaskStatus
	// RemovedDependsOn are the RemoveDependsOn ids that were blockers of the
	// task and no longer are; AbsentDependsOn the rest (not a blocker, no such
	// task, or a blocker the request may not reach). Both keep the patch's
	// order, deduplicated.
	RemovedDependsOn []string
	AbsentDependsOn  []string
	// Unchanged is true when the patch carried only removals and none named a
	// blocker: nothing was written, updated_at included.
	Unchanged bool
	// Demoted is true when the patch changed the content an approved task was
	// approved at, which returned it to proposed (FF5, approvalTextDemotes
	// and demoteIfChanged).
	Demoted bool
}

// CreateTask inserts a task and its dependency edges in one transaction. Every
// depends_on must reference an existing task (dangling references are rejected)
// and must not create a cycle. The caller mints the ULID id and timestamps.
//
// The task's account is the restricted account the request in ctx speaks for
// (access.AccountOf) unless the caller set one, so a plan step a restricted
// account created says so whichever tool created it. updated_account is the
// text's label after that, and only UpdateTask moves it (taskTextAccount).
//
// Kind "" is a step. A gate is checked against the gate rules (ErrTaskGate),
// and a gate already cleared is refused: a task starts with its gate open.
//
// Approval is stored as given: the zero value, native, for every task written
// where it lives; proposed for one a restricted account's control view files
// (FF5, task_approval.go).
func CreateTask(ctx context.Context, db *sql.DB, t core.Task) error {
	if t.Account == "" {
		t.Account = access.AccountOf(ctx)
	}
	if t.Kind == "" {
		t.Kind = core.TaskKindStep
	}
	t.Gate = normalizeGate(t.Gate)
	if t.Gate.ClearedAt != nil || t.Gate.ClearedBy != "" || t.Gate.Note != "" {
		return fmt.Errorf("store.CreateTask: %w: a new task's gate starts open", ErrTaskGate)
	}
	if err := checkTaskGate(t); err != nil {
		return fmt.Errorf("store.CreateTask: %w", err)
	}
	if err := checkApprovalState(t.Approval.State); err != nil {
		return fmt.Errorf("store.CreateTask: %w", err)
	}
	if t.Filed.Set() {
		// A filing is FileTask's alone: it judges the warrant, the
		// destination and the once-per-warrant rule in the insert's own
		// transaction.
		return fmt.Errorf("store.CreateTask: %w: a filed task is created by FileTask", ErrTaskFiling)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store.CreateTask: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := createTaskTx(ctx, tx, t); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store.CreateTask: commit: %w", err)
	}
	return nil
}

// createTaskTx is CreateTask's insert inside tx, for a t its caller checked:
// the row, its dependency edges and its fts mirror.
func createTaskTx(ctx context.Context, tx *sql.Tx, t core.Task) error {
	var closedAt any
	if t.ClosedAt != nil {
		closedAt = core.FormatTime(*t.ClosedAt)
	}
	var leaseAt any
	if t.LeaseExpiresAt != nil {
		leaseAt = core.FormatTime(*t.LeaseExpiresAt)
	}
	var approvedAt any
	if t.Approval.At != nil {
		approvedAt = core.FormatTime(*t.Approval.At)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO tasks (id, project_slug, title, body, status, created_by,
		                   plan_slug, claimed_by, lease_expires_at,
		                   created_at, updated_at, closed_at, account,
		                   kind, gate_who, gate_what, gate_decision, gate_ready_when,
		                   approval_state, approved_hash, approved_at, approved_by,
		                   filed_warrant, filed_for, filed_via)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.ProjectSlug, t.Title, t.Body, string(t.Status), t.CreatedBy,
		t.PlanSlug, t.ClaimedBy, leaseAt,
		core.FormatTime(t.CreatedAt), core.FormatTime(t.UpdatedAt), closedAt, t.Account,
		string(t.Kind), t.Gate.Who, t.Gate.What, t.Gate.Decision, t.Gate.ReadyWhen,
		string(t.Approval.State), t.Approval.Hash, approvedAt, t.Approval.By,
		t.Filed.Warrant, t.Filed.For, t.Filed.Via); err != nil {
		return fmt.Errorf("store.CreateTask: insert: %w", err)
	}
	if err := addDeps(ctx, tx, t.ID, t.DependsOn); err != nil {
		return err
	}
	if err := IndexTaskFTS(ctx, tx, t); err != nil {
		return fmt.Errorf("store.CreateTask: %w", err)
	}
	return nil
}

// UpdateTask applies patch to the task and returns the updated task (with deps).
// Moving to a terminal status stamps closed_at; reopening clears it. Added deps
// are validated for existence and cycles like CreateTask; removed ones need no
// check (dropping an edge cannot close a cycle). A kind or gate change is
// applied by applyGatePatch and checked against the gate rules; clearing a
// gate-kind task closes it as done, through the same status move as any other.
//
// actor is the caller's session id (empty for callers with no session). A task
// with a live claim (see core.Task.ClaimLive) is locked to its holder: any
// mutation by a different actor is rejected with ErrTaskClaimConflict, so an
// agent's claimed task cannot be edited or closed out from under it. The holder
// itself, an expired lease, and the owner override (ForceReleaseTask) are the
// only ways past the lock. The lock is judged before anything else, a removal
// that would be a no-op included. One patch passes it: clearing the open gate
// of a step and nothing else (passesHolderLock), since the gate waits on a
// person, not on the holder; the holder is told once (recordGateCleared, a
// claim notice written in this transaction), unless it cleared the gate itself.
//
// updated_account moves only when the title, the body or the gate's words
// actually change (taskTextAccount, gateTextAccount); a status, project,
// dependency or commit change keeps it. A restricted account's append stamps
// it; the owner's append never clears it.
//
// A body the patch replaces or appends to is kept as the task's newest
// revision (TaskBodyRevisions), in the same transaction, with now and actor as
// its when and by whom; a status, title, gate, dependency, commit or project
// change keeps none, and the revisions follow the task through a move.
//
// An approved task whose content the patch changes returns to proposed
// (task_approval.go: approvalTextDemotes, demoteIfChanged): its title or body
// replaced, its dependencies or project changed, or a line appended by anyone
// but the owner or a session homed in its project. Status, gate, claim and
// commit changes never demote. A proposed task is never moved to in progress
// (ErrTaskProposed).
//
// A task filed through a warrant (tasks_file) keeps the warrant's words while
// its mark vouches for them: an open filed proposal refuses a change of its
// title or body (ErrTaskFiledProposal), and any other such change clears the
// requester from the mark (core.TaskFiling.Edited), whoever makes it.
//
// A task moved to another project takes its provenance stamps along
// (item_provenance, ProvenanceRelocate) once the move commits, whichever
// surface moved it; a stamp naming its new project as the source leaves the
// index. Should that step fail, the error says the move landed and the
// stamps did not follow.
//
// UpdateTaskDetailed is the same update, answering what the removals did too.
func UpdateTask(ctx context.Context, db *sql.DB, id string, patch TaskPatch, actor string, now time.Time) (core.Task, error) {
	res, err := UpdateTaskDetailed(ctx, db, id, patch, actor, now)
	if err != nil {
		return core.Task{}, err
	}
	return res.Task, nil
}

// UpdateTaskDetailed is UpdateTask answering a TaskUpdateResult: which of the
// patch's RemoveDependsOn ids were blockers (now removed) and which were not,
// and the status the task had before. A patch of removals alone that names no
// blocker writes nothing (Unchanged). Its errors carry UpdateTask's prefix:
// they reach agents verbatim through tasks_update.
func UpdateTaskDetailed(ctx context.Context, db *sql.DB, id string, patch TaskPatch, actor string, now time.Time) (TaskUpdateResult, error) {
	remove := dedupeStrings(patch.RemoveDependsOn)
	for _, dep := range patch.AddDependsOn {
		if slices.Contains(remove, dep) {
			return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: %w: %q", ErrTaskDepConflict, dep)
		}
	}
	if err := patch.checkGate(); err != nil {
		return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: %w", err)
	}
	if err := patch.checkBody(); err != nil {
		return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	t, ok, err := taskByIDTx(ctx, tx, id)
	if err != nil {
		return TaskUpdateResult{}, err
	}
	if !ok {
		return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: %w: %q", ErrTaskNotFound, id)
	}
	if t.ClaimLive(now) && t.ClaimedBy != actor && !passesHolderLock(t, patch) {
		return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: %w: task %q held by %q",
			ErrTaskClaimConflict, id, t.ClaimedBy)
	}
	if patch.IfClaimedBy != nil && t.ClaimedBy != *patch.IfClaimedBy {
		return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: %w: task %q is no longer held by %q",
			ErrTaskClaimConflict, id, *patch.IfClaimedBy)
	}

	res := TaskUpdateResult{From: t.Status}
	before := t // recordGateCleared judges the holder the update began with
	fromProject := t.ProjectSlug
	// An approved task's dependencies are part of the content it was approved
	// at: read them before the patch changes them, to tell (approvalAfter).
	var depsBefore []string
	if t.Approval.State == core.TaskApprovalApproved {
		if depsBefore, err = dependsOnOf(ctx, tx, t.ID); err != nil {
			return TaskUpdateResult{}, err
		}
	}
	res.RemovedDependsOn, res.AbsentDependsOn, err = removeDeps(ctx, tx, t.ID, remove)
	if err != nil {
		return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: %w", err)
	}
	if patch.onlyRemovals() && len(res.RemovedDependsOn) == 0 {
		// Nothing to change: answer the row as it stands, read inside this
		// transaction (the pool has one connection), and roll back.
		deps, err := dependsOnOf(ctx, tx, t.ID)
		if err != nil {
			return TaskUpdateResult{}, err
		}
		t.DependsOn = deps
		res.Task, res.Unchanged = t, true
		return res, nil
	}

	prevTitle, prevBody, prevGate, prevAccount := t.Title, t.Body, t.Gate, t.UpdatedAccount
	if patch.Title != nil {
		t.Title = *patch.Title
	}
	// The append reads the body this transaction holds, so a concurrent
	// append lands before or after it and never in its place.
	change := core.TaskBodyReplaced
	switch {
	case patch.Body != nil:
		t.Body = *patch.Body
	case patch.AppendBody != nil:
		t.Body = appendTaskBody(t.Body, *patch.AppendBody, now)
		change = core.TaskBodyAppended
	}
	if patch.ProjectSlug != nil {
		t.ProjectSlug = *patch.ProjectSlug
	}
	status, err := applyGatePatch(&t, patch, now)
	if err != nil {
		return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: task %q: %w", id, err)
	}
	writer := access.AccountOf(ctx)
	bodyChanged := t.Body != prevBody
	// The approval (FF5): a change of the content an approved task was
	// approved at returns it to proposed (textDemotes here, its dependencies
	// below), and a proposed task is not started.
	textDemotes, err := approvalTextDemotes(ctx, tx, before, t, patch, actor)
	if err != nil {
		return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: %w", err)
	}
	if (t.Approval.Proposed() || textDemotes) && status != nil && *status == core.TaskInProgress && t.Status != core.TaskInProgress {
		return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: %w", proposedRefusal(id))
	}
	// A filed task's mark vouches only for the warrant's words (tasks_file,
	// core.TaskFiling). While the owner has not approved a filed proposal,
	// its words stay the warrant's: a change of its title or body is refused,
	// except the closing line of a patch that closes it. Any other change of
	// them clears the requester from the mark, which then says the task was
	// edited since its filing.
	if wordsChanged := t.Title != prevTitle || bodyChanged; wordsChanged && filingVouches(before) {
		closes := t.Status.Closed()
		if status != nil {
			closes = status.Closed()
		}
		if before.Approval.Proposed() && !closes {
			return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: %w", filedProposalRefusal(id))
		}
		t.Filed.For = ""
	}
	// An append keeps every word the body had. A restricted account's append
	// puts its words in the body like any change, so it stamps the label; the
	// owner's leaves words it did not write, so it never clears one (a note's
	// append keeps its label the same way, mcp's accountAfter).
	bodyLabeled := bodyChanged && (patch.AppendBody == nil || writer != "")
	t.UpdatedAccount = gateTextAccount(t.UpdatedAccount,
		taskTextAccount(t.UpdatedAccount, writer, t.Title != prevTitle, bodyLabeled, t.Body),
		writer, prevGate, t.Gate)
	if status != nil && *status != t.Status {
		t.Status = *status
		if t.Status.Closed() {
			at := now.UTC()
			t.ClosedAt = &at
			// A finished task releases its claim so it never lingers as a
			// stale holder or blocks a lease reclaim.
			t.ClaimedBy = ""
			t.LeaseExpiresAt = nil
		} else {
			t.ClosedAt = nil
			if t.Status == core.TaskOpen {
				// Reopening returns the task to the queue, so it releases the
				// claim like ReleaseTask does, keeping the invariant that an
				// open task carries no claim. ClaimTask tolerates stale residue
				// on open rows (self-healing), but every write of status='open'
				// still clears the claim so the residue never propagates.
				t.ClaimedBy = ""
				t.LeaseExpiresAt = nil
			}
		}
	}
	t.UpdatedAt = now.UTC()

	var closedAt any
	if t.ClosedAt != nil {
		closedAt = core.FormatTime(*t.ClosedAt)
	}
	var leaseAt any
	if t.LeaseExpiresAt != nil {
		leaseAt = core.FormatTime(*t.LeaseExpiresAt)
	}
	var gateAt any
	if t.Gate.ClearedAt != nil {
		gateAt = core.FormatTime(*t.Gate.ClearedAt)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE tasks SET title = ?, body = ?, project_slug = ?, status = ?, updated_at = ?, closed_at = ?,
		                 claimed_by = ?, lease_expires_at = ?, updated_account = ?,
		                 kind = ?, gate_who = ?, gate_what = ?, gate_decision = ?, gate_ready_when = ?,
		                 gate_cleared_at = ?, gate_cleared_by = ?, gate_note = ?, filed_for = ?
		 WHERE id = ?`,
		t.Title, t.Body, t.ProjectSlug, string(t.Status), core.FormatTime(t.UpdatedAt), closedAt,
		t.ClaimedBy, leaseAt, t.UpdatedAccount,
		string(t.Kind), t.Gate.Who, t.Gate.What, t.Gate.Decision, t.Gate.ReadyWhen,
		gateAt, t.Gate.ClearedBy, t.Gate.Note, t.Filed.For, t.ID); err != nil {
		return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: update: %w", err)
	}
	// The body this change replaced is kept, in this transaction: a revision
	// lands with its change or not at all. A body left as it was, or an empty
	// one replaced, keeps nothing.
	if bodyChanged && prevBody != "" {
		if err := keepBodyRevisionTx(ctx, tx, core.TaskBodyRevision{TaskID: t.ID, Body: prevBody, Change: change,
			ReplacedAt: now.UTC(), ReplacedBy: actor, UpdatedAccount: prevAccount}); err != nil {
			return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: %w", err)
		}
	}
	if err := addDeps(ctx, tx, t.ID, patch.AddDependsOn); err != nil {
		return TaskUpdateResult{}, err
	}
	if res.Demoted, err = demoteIfChanged(ctx, tx, t, depsBefore, textDemotes); err != nil {
		return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: %w", err)
	}
	if _, err := recordCommitsTx(ctx, tx, CommitOwnerTask, t.ID, actor, patch.AddCommits, now); err != nil {
		return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: %w", err)
	}
	// Title, body, and project are all indexed, and a patch may change any of
	// them; refreshing unconditionally keeps the mirror correct without the
	// writer having to know which fields FTS reads.
	if err := IndexTaskFTS(ctx, tx, t); err != nil {
		return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: %w", err)
	}
	if err := recordGateCleared(ctx, tx, before, patch, actor, now); err != nil {
		return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: commit: %w", err)
	}
	if t.ProjectSlug != fromProject {
		// The stamps follow the task, so the came-from lists by project stay
		// true. It runs on the pool once the move committed: the pool's one
		// connection is the transaction's until then.
		if err := ProvenanceRelocate(ctx, db, core.ItemKindTask, t.ID, t.ProjectSlug); err != nil {
			return TaskUpdateResult{}, fmt.Errorf("store.UpdateTask: task %q moved to project %q, but its provenance "+
				"stamps did not follow: %w", id, t.ProjectSlug, err)
		}
	}
	res.Task, err = TaskByID(ctx, db, id)
	if err != nil {
		return TaskUpdateResult{}, err
	}
	return res, nil
}

// taskTextAccount is a task's updated_account after a change: the restricted
// account (peer_auth.restricted) whose words the title or body may still
// carry, or "" when none can. It follows the text, the rule a memory's or
// note's account label follows (mcp's accountAfter), and nothing else: a
// status flip, a claim or release, a lease lapsing, a project move, a
// dependency added or removed, a recorded commit or a star keeps the value the
// row has, so the owner closing a task an account rewrote leaves the label on,
// and an account that only claimed the owner's task never puts one there.
//
// writer is the account the change speaks for ("" for the owner). A
// restricted account's change of the title or the body stamps its name. The
// owner's change clears the label only once it leaves no text it did not
// write: the title rewritten, and the body rewritten too unless it is empty.
// The column names one account for the whole task, not which field it wrote,
// so an owner's edit of one field cannot know the other is its own; keeping a
// label a little too long names an account whose words are gone, while
// clearing it early would pass an account's title off as the owner's on every
// task line. (A memory's account can follow its body alone because its
// description only summarizes the body; a task's title is its text.)
// Unchanged values count as no change, so resending the same text moves
// nothing.
func taskTextAccount(current, writer string, titleChanged, bodyChanged bool, body string) string {
	switch {
	case writer != "" && (titleChanged || bodyChanged):
		return writer
	case writer == "" && titleChanged && (bodyChanged || body == ""):
		return ""
	}
	return current
}

// TaskByID returns a task with its dependency ids populated. found is false when
// absent.
func TaskByID(ctx context.Context, db *sql.DB, id string) (core.Task, error) {
	t, ok, err := taskByIDTx(ctx, db, id)
	if err != nil {
		return core.Task{}, err
	}
	if !ok {
		return core.Task{}, fmt.Errorf("store.TaskByID: %w: %q", ErrTaskNotFound, id)
	}
	deps, err := dependsOnOf(ctx, db, id)
	if err != nil {
		return core.Task{}, err
	}
	t.DependsOn = deps
	return t, nil
}

// taskByIDTx loads a task row (without deps) via any querier.
func taskByIDTx(ctx context.Context, q rowQuerier, id string) (core.Task, bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+taskCols+` FROM tasks WHERE id = ? LIMIT 1`, id)
	if err != nil {
		return core.Task{}, false, fmt.Errorf("store: taskByID: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return core.Task{}, false, rows.Err()
	}
	t, err := scanTask(rows)
	if err != nil {
		return core.Task{}, false, fmt.Errorf("store: scan task: %w", err)
	}
	return t, true, nil
}
