package store

// Warrant-bound task filing (plan dispatcher-hub, S2; migration 074). A
// warrant executor whose config entry has a file_tasks block asks Seamless,
// with tasks_file warrant=<id>, to create exactly the task a warrant it
// claimed asks for. The warrants domain (internal/warrants filing.go) reads
// the warrant's params, checks the executor's config, the destination's
// place in it and its standing warrant, and builds the task; this file makes
// the write and keeps, inside the one transaction that inserts the task, the
// rules a race could break:
//
//   - the warrant is still claimed by this executor and has no receipt: a
//     receipt and a filing never cross; and it has not expired, since a
//     claim is no credential to file at any later time;
//   - no task was filed for it before (and the unique index on
//     tasks.filed_warrant holds it should two filings race);
//   - the destination is, at this request, a registered project that is
//     open and in no fenced family -- read through the fence topology
//     (fenceOfTx), never re-derived -- so a project fenced between the claim
//     and the filing refuses it;
//   - the provenance stamps land with the task.
//
// A filing is the one write an executor makes, and Seamless never executes:
// the executor asks for a write bound to a warrant, and Seamless makes it.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// ErrTaskFiling marks a filing refused (FilingRefusal): every refusal
// tasks_file answers wraps it.
var ErrTaskFiling = errors.New("store: task filing refused")

// The reason codes a refused filing records (access.refused, surface
// tasks_file): a closed set, the one a monitor matches on.
const (
	// FilingNotClaimed: the warrant is not one this executor claimed (no
	// such warrant, another executor's, or not claimed at all).
	FilingNotClaimed = "not_claimed"
	// FilingReceipted: the executor already sent the warrant's receipt.
	FilingReceipted = "receipted"
	// FilingExpired: the warrant's expiry has passed. A claim is no standing
	// credential: its task is filed before the warrant expires, or the
	// requester asks again.
	FilingExpired = "expired"
	// FilingNotFilingAction: the warrant's catalog/action is not one of the
	// executor's file_tasks.actions, or the executor files nothing.
	FilingNotFilingAction = "not_filing_action"
	// FilingAlreadyFiled: a task was already filed for the warrant.
	FilingAlreadyFiled = "already_filed"
	// FilingDestination: the destination is not one file_tasks.into lists,
	// or at this request it is locked, fenced, a fenced family's member or
	// not a registered project.
	FilingDestination = "destination"
	// FilingSize: the title is empty or over the limit, or the body over
	// file_tasks.max_body_bytes.
	FilingSize = "size"
	// FilingParams: the warrant's params are not a task: a missing or
	// non-string field, a field the filing does not take, a title on more
	// than one line, or a plan that is no plan slug.
	FilingParams = "params"
	// FilingNoValidChain: file_tasks.under is set and no valid signed scope
	// warrant of that action covers the destination.
	FilingNoValidChain = "no_valid_chain"
	// FilingConverse: the requesting session's tab heard a converse
	// conversation since it requested the warrant (access.Grants.ConverseHeard),
	// and has no task filed for it.
	FilingConverse = "converse"
)

// FilingRefusalCodes lists every reason code, in the order the guides list
// them.
var FilingRefusalCodes = []string{FilingNotClaimed, FilingReceipted, FilingExpired, FilingNotFilingAction,
	FilingAlreadyFiled, FilingDestination, FilingSize, FilingParams, FilingNoValidChain, FilingConverse}

// ErrTaskFiledProposal refuses a change of the title or body of a filed task
// that waits for the owner's approval and still carries its filing mark
// (core.TaskFiling): until the owner approves it, its words stay exactly the
// warrant's, the words the executor checked, so the owner never approves
// other words under the executor's label. A patch that closes it may append
// its closing line; once approved, an edit clears the mark instead.
var ErrTaskFiledProposal = errors.New("filed task waits for the owner's approval")

// filedProposalRefusal is ErrTaskFiledProposal's words for task id.
func filedProposalRefusal(id string) error {
	return fmt.Errorf("%w: task %q was filed through a warrant and waits for the owner's approval: its title and "+
		"body stay the warrant's own words until the owner approves or drops it", ErrTaskFiledProposal, id)
}

// filingVouches reports whether t's filing mark still vouches for its words:
// filed through a warrant and not edited since.
func filingVouches(t core.Task) bool { return t.Filed.Set() && !t.Filed.Edited() }

// FilingRefusal is one refused filing: its reason code and its sentence. It
// is ErrTaskFiling to errors.Is.
type FilingRefusal struct {
	Code string
	Msg  string
}

func (e *FilingRefusal) Error() string { return "refused (" + e.Code + "): " + e.Msg }

// Is makes every refusal ErrTaskFiling.
func (e *FilingRefusal) Is(target error) bool { return target == ErrTaskFiling }

// RefuseFiling is a FilingRefusal with code and the sentence format makes.
func RefuseFiling(code, format string, args ...any) error {
	return &FilingRefusal{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// FilingCode is err's reason code when it is a refused filing, "" otherwise.
func FilingCode(err error) string {
	var r *FilingRefusal
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}

// FileTaskRequest is one filing, as the warrants domain built it.
type FileTaskRequest struct {
	// Task is the task to create: its id, project, title, body, plan,
	// creator, account, approval and Filed (warrant, for, via) set by the
	// caller from the warrant; status open, times now.
	Task core.Task
	// Executor is the filing executor's name: the warrant must be claimed by
	// it.
	Executor string
	// Stamps are the task's provenance stamps (core.StampViaWarrant).
	Stamps []core.Stamp
	// Check, when set, runs inside the transaction before the insert, over
	// the same transaction (the standing warrant's validity read, so a
	// revocation never crosses a filing). Its error refuses the filing as
	// returned.
	Check func(ctx context.Context, tx *sql.Tx) error
	Now   time.Time
}

// FileTask creates the task r describes for the warrant r.Task.Filed.Warrant,
// in one transaction that also judges what a race could change: the warrant
// still claimed by r.Executor with no receipt, no task filed for it yet (judged
// before the expiry, so a late retry learns the task it filed), not expired at
// r.Now, the destination a registered open project in no fenced family, and
// r.Check. Each refusal is a FilingRefusal with its code.
// The stamps land with the task. It answers the task as stored.
func FileTask(ctx context.Context, db *sql.DB, r FileTaskRequest) (core.Task, error) {
	const op = "store.FileTask"
	t := r.Task
	id := t.Filed.Warrant
	switch {
	case !t.Filed.Set() || t.Filed.Via == "" || t.Filed.For == "":
		return core.Task{}, fmt.Errorf("%s: a filed task names its warrant, its requester and its label", op)
	case t.ProjectSlug == "":
		return core.Task{}, RefuseFiling(FilingDestination, "a filed task lands in a project, never in the global scope")
	case t.Kind != "" && t.Kind != core.TaskKindStep, t.Gate.Set(), len(t.DependsOn) > 0, t.ClaimedBy != "":
		return core.Task{}, fmt.Errorf("%s: a filed task is a plain step: no gate, dependency or claim", op)
	}
	if err := checkApprovalState(t.Approval.State); err != nil {
		return core.Task{}, fmt.Errorf("%s: %w", op, err)
	}
	if t.Approval.State == core.TaskApprovalApproved {
		return core.Task{}, fmt.Errorf("%s: a filed task is native or proposed, never approved at its filing", op)
	}
	t.Kind = core.TaskKindStep

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return core.Task{}, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()

	w, found, err := warrantByIDTx(ctx, tx, id)
	if err != nil {
		return core.Task{}, fmt.Errorf("%s: %w", op, err)
	}
	switch {
	case !found || w.Executor != r.Executor:
		return core.Task{}, RefuseFiling(FilingNotClaimed, "no warrant %s addressed to %s", id, r.Executor)
	case w.State == WarrantExecuted || w.State == WarrantRefused:
		return core.Task{}, RefuseFiling(FilingReceipted, "warrant %s is %s: its receipt was sent, and a filing comes "+
			"before the receipt", id, w.State)
	case w.State != WarrantClaimed || w.ClaimedBy != r.Executor:
		return core.Task{}, RefuseFiling(FilingNotClaimed, "warrant %s is %s, not claimed by %s: claim it "+
			"(warrant_claim) before filing its task", id, w.State, r.Executor)
	}
	var prior string
	err = tx.QueryRowContext(ctx, `SELECT id FROM tasks WHERE filed_warrant = ?`, id).Scan(&prior)
	switch {
	case err == nil:
		return core.Task{}, RefuseFiling(FilingAlreadyFiled, "warrant %s already filed task %s: a warrant files one "+
			"task, once", id, prior)
	case !errors.Is(err, sql.ErrNoRows):
		return core.Task{}, fmt.Errorf("%s: %w", op, err)
	}
	if !r.Now.Before(w.ExpiresAt) {
		return core.Task{}, RefuseFiling(FilingExpired, "warrant %s expired at %s: a claim files its task before the "+
			"warrant expires; send a refused receipt, and the requester asks again", id, core.FormatTime(w.ExpiresAt))
	}
	if err := filingDestinationTx(ctx, tx, t.ProjectSlug); err != nil {
		return core.Task{}, err
	}
	if r.Check != nil {
		if err := r.Check(ctx, tx); err != nil {
			return core.Task{}, err
		}
	}
	if err := createTaskTx(ctx, tx, t); err != nil {
		if isUniqueViolation(err) {
			return core.Task{}, RefuseFiling(FilingAlreadyFiled, "warrant %s already filed a task: a warrant files "+
				"one task, once", id)
		}
		return core.Task{}, fmt.Errorf("%s: %w", op, err)
	}
	for _, row := range stampRows(core.ItemKindTask, t.ID, t.ProjectSlug, r.Stamps) {
		if err := ProvenanceUpsert(ctx, tx, row, r.Now); err != nil {
			return core.Task{}, fmt.Errorf("%s: %w", op, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return core.Task{}, fmt.Errorf("%s: commit: %w", op, err)
	}
	out, err := TaskByID(ctx, db, t.ID)
	if err != nil {
		return core.Task{}, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}

// filingDestinationTx refuses a destination that is not, at this request, a
// registered project, open and in no fenced family: the fence topology's
// reading of it (fenceOfTx), the same one every fence check reads.
func filingDestinationTx(ctx context.Context, tx *sql.Tx, project string) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM projects WHERE slug = ?`, project).Scan(&n); err != nil {
		return fmt.Errorf("store.FileTask: %w", err)
	}
	if n == 0 {
		return RefuseFiling(FilingDestination, "project %s is not a registered project: a filing lands only in a "+
			"project that exists", project)
	}
	f, err := fenceOfTx(ctx, tx, project)
	if err != nil {
		return fmt.Errorf("store.FileTask: %w", err)
	}
	switch {
	case f.Family != "":
		return RefuseFiling(FilingDestination, "project %s is a member of a fenced family now: a filing lands only in "+
			"an open project outside every fenced family", project)
	case f.Outer != core.IsolationOpen:
		return RefuseFiling(FilingDestination, "project %s is %s now: a filing lands only in an open project", project,
			f.Outer)
	}
	return nil
}

// ScopeChainsTx lists the renewal chains of the scope warrants of
// catalog/action, inside tx, in id order: what a file_tasks.under check
// reads before each chain's links (WarrantChainTx).
func ScopeChainsTx(ctx context.Context, tx *sql.Tx, catalog, action string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT chain FROM warrants
		WHERE kind = ? AND catalog = ? AND action = ? AND chain <> '' ORDER BY chain`, WarrantKindScope, catalog, action)
	if err != nil {
		return nil, fmt.Errorf("store.ScopeChains: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, fmt.Errorf("store.ScopeChains: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// WarrantChainTx is WarrantChain inside tx.
func WarrantChainTx(ctx context.Context, tx *sql.Tx, chain string) ([]WarrantChainLink, error) {
	return warrantChainTx(ctx, tx, chain)
}

// TaskFiledFor answers the task filed for warrant id, false when none was.
func TaskFiledFor(ctx context.Context, db *sql.DB, id string) (string, bool, error) {
	var task string
	err := db.QueryRowContext(ctx, `SELECT id FROM tasks WHERE filed_warrant = ?`, id).Scan(&task)
	switch {
	case errors.Is(err, sql.ErrNoRows) || id == "":
		return "", false, nil
	case err != nil:
		return "", false, fmt.Errorf("store.TaskFiledFor: %w", err)
	}
	return task, true, nil
}
