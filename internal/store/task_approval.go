package store

// Task approval (plan family-fences-board-warrants, FF5; memory
// family-fences-board-warrants-decisions, the G1 answers and F4). A task a
// restricted account files through its control view is a real task in its
// plan, held in the proposed state: not ready, not claimable, listed in a
// queue group of its own (sqlProposed). The owner approves it -- one or a
// batch, from the console (FF6) -- and approval records the task's content
// hash, so a broker can ask "approved at hash H, or not" without reading a
// byte of the task (TaskApprovalOf). A later change of that content returns
// the task to proposed (approvalTextDemotes, demoteIfChanged): its title or
// body replaced, its dependencies changed, its project moved, or a line
// appended by anyone but the console acting as the owner (AsOwnerConsole) or
// a session homed in its project. Status, gate and claim changes never
// demote, so a worker's progress never kicks a running task back.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/jcs"
)

// ErrTaskProposed is returned when a claim, or a move to in progress, targets
// a task held for the owner's approval. Nobody holds it; it becomes claimable
// once the owner approves it.
var ErrTaskProposed = errors.New("task proposed")

// proposedRefusal is ErrTaskProposed's words for task id: its own, never a
// claim conflict or a gate.
func proposedRefusal(id string) error {
	return fmt.Errorf("%w: task %q is waiting for the owner's approval: a proposed task is not ready and nobody "+
		"claims or starts it until the owner approves it", ErrTaskProposed, id)
}

// ErrTaskApproval marks an approval the store refuses: a task that is not
// proposed, a hash the owner was not shown, a caller that is not the owner.
// Nothing of the batch is approved.
var ErrTaskApproval = errors.New("task approval refused")

// checkApprovalState refuses a state the column does not hold.
func checkApprovalState(s core.TaskApprovalState) error {
	switch s {
	case core.TaskApprovalNative, core.TaskApprovalProposed, core.TaskApprovalApproved:
		return nil
	}
	return fmt.Errorf("%w: approval state %q", ErrTaskApproval, s)
}

// TaskContentHash is the hash an approval binds a task to: SHA-256 over the
// RFC 8785 form (the jcs package) of
//
//	{"v":1,"project":<slug>,"title":<title>,"body":<body>,"depends_on":[<ids, sorted>]}
//
// written "sha256:<hex>". The tree is built here member by member, never from
// encoding/json's output, which would repair invalid UTF-8 and let two
// different tasks reach one hash (jcs refuses such a string instead). The
// gate, the plan, the status and the claim are not content: changing them
// never moves the hash.
func TaskContentHash(t core.Task) (string, error) {
	deps := slices.Compact(slices.Sorted(slices.Values(t.DependsOn)))
	if deps == nil {
		deps = []string{}
	}
	b, err := jcs.Encode(map[string]any{"v": 1, "project": t.ProjectSlug, "title": t.Title, "body": t.Body,
		"depends_on": deps})
	if err != nil {
		return "", fmt.Errorf("store.TaskContentHash: task %q: %w", t.ID, err)
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// approvalTextDemotes reports whether an update returns the approved task it
// began on (before) to proposed for its text (after is the row the update
// will write): the title or the body replaced with other text, the project
// moved (the hash names it), or a line appended by anyone but the console's
// owner path or a session homed in the task's project (appendKeepsApproval). A task that is
// not approved has nothing to lose. Its dependencies are demoteIfChanged's.
func approvalTextDemotes(ctx context.Context, tx *sql.Tx, before, after core.Task, patch TaskPatch, actor string) (bool, error) {
	if before.Approval.State != core.TaskApprovalApproved {
		return false, nil
	}
	if after.Title != before.Title || after.ProjectSlug != before.ProjectSlug ||
		(patch.Body != nil && after.Body != before.Body) {
		return true, nil
	}
	if patch.AppendBody == nil || after.Body == before.Body {
		return false, nil
	}
	keeps, err := appendKeepsApproval(ctx, tx, actor, before.ProjectSlug)
	return !keeps, err
}

// appendKeepsApproval reports whether a line actor appends to an approved
// task in project keeps its approval (F4). Exactly two writers keep it: the
// console's own write path acting as the owner (OwnerConsole), and a session
// homed in that project. Everything else demotes the task -- a session homed
// elsewhere, a restricted account, an MCP caller no session names, a seam
// command run with no session, the gardener -- because the owner's account
// runs ordinary agents too (owner answer M2), and "no session" says nothing
// about who wrote the line.
func appendKeepsApproval(ctx context.Context, tx *sql.Tx, actor, project string) (bool, error) {
	if OwnerConsole(ctx) {
		return true, nil
	}
	if actor == "" {
		return false, nil
	}
	var home string
	err := tx.QueryRowContext(ctx, `SELECT project_slug FROM sessions WHERE id = ?`, actor).Scan(&home)
	switch {
	case err == nil:
		return home == project, nil
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	default:
		return false, fmt.Errorf("the appending session's project: %w", err)
	}
}

// ownerConsoleKey is the context key AsOwnerConsole sets.
type ownerConsoleKey struct{}

// AsOwnerConsole marks ctx as the console's own write path acting as the
// owner: the one actor kind, besides a session homed in the task's project,
// whose appended line keeps an approved task approved, and the only one
// ApproveTasks accepts. Only the console's handlers call it, after the
// console has signed the browser in as the owner (and taken whatever
// assertion the write needs); no MCP tool and no seam command reaches a
// store call through it.
func AsOwnerConsole(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownerConsoleKey{}, true)
}

// OwnerConsole reports whether ctx is the console's owner write path
// (AsOwnerConsole) with no restricted account speaking.
func OwnerConsole(ctx context.Context) bool {
	marked, _ := ctx.Value(ownerConsoleKey{}).(bool)
	return marked && access.AccountOf(ctx) == ""
}

// demoteIfChanged returns the approved task t to proposed, inside the
// update's transaction, when textDemotes says its text changed or its
// dependencies now differ from depsBefore (read before the update). It
// answers whether it did. The record of the approval it lost stays.
func demoteIfChanged(ctx context.Context, tx *sql.Tx, t core.Task, depsBefore []string, textDemotes bool) (bool, error) {
	if t.Approval.State != core.TaskApprovalApproved {
		return false, nil
	}
	demote := textDemotes
	if !demote {
		after, err := dependsOnOf(ctx, tx, t.ID)
		if err != nil {
			return false, err
		}
		demote = !slices.Equal(slices.Sorted(slices.Values(depsBefore)), slices.Sorted(slices.Values(after)))
	}
	if !demote {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET approval_state = 'proposed' WHERE id = ?`, t.ID); err != nil {
		return false, fmt.Errorf("return task %q to proposed: %w", t.ID, err)
	}
	return true, nil
}

// TaskApprovalPreview is one task as the owner approves it: the task, its
// dependencies included, and the content hash it would be approved at.
type TaskApprovalPreview struct {
	Task core.Task
	Hash string
}

// PreviewTaskApprovals reads the tasks ids names for an approval, in that
// order, each with its content hash now (TaskContentHash). It changes nothing
// and refuses nothing: ApproveTasks judges. A missing id is ErrTaskNotFound.
func PreviewTaskApprovals(ctx context.Context, db *sql.DB, ids []string) ([]TaskApprovalPreview, error) {
	out := make([]TaskApprovalPreview, 0, len(ids))
	for _, id := range ids {
		t, err := TaskByID(ctx, db, id)
		if err != nil {
			return nil, fmt.Errorf("store.PreviewTaskApprovals: %w", err)
		}
		h, err := TaskContentHash(t)
		if err != nil {
			return nil, fmt.Errorf("store.PreviewTaskApprovals: %w", err)
		}
		out = append(out, TaskApprovalPreview{Task: t, Hash: h})
	}
	return out, nil
}

// TaskApprovalBatchHash is the hash of an approval batch: SHA-256 over the
// RFC 8785 form of {"v":1,"tasks":[{"id":<id>,"hash":<content hash>}, ...]},
// the tasks sorted by id, written "sha256:<hex>". It is what one passkey
// assertion over a console batch signs (FF6), so the batch verifies later
// with the same canonicalization.
func TaskApprovalBatchHash(previews []TaskApprovalPreview) (string, error) {
	sorted := slices.Clone(previews)
	slices.SortFunc(sorted, func(a, b TaskApprovalPreview) int { return strings.Compare(a.Task.ID, b.Task.ID) })
	tasks := make([]any, len(sorted))
	for i, p := range sorted {
		tasks[i] = map[string]any{"id": p.Task.ID, "hash": p.Hash}
	}
	b, err := jcs.Encode(map[string]any{"v": 1, "tasks": tasks})
	if err != nil {
		return "", fmt.Errorf("store.TaskApprovalBatchHash: %w", err)
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// TaskApprovedByOwner is who an approval names when its decision names no
// one.
const TaskApprovedByOwner = "owner"

// TaskApprovalDecision is the owner's approval of a batch: the content hash
// shown for each task (PreviewTaskApprovals' Hash, by id) and who decided.
// FF6's console batch adds the passkey's proof around it.
type TaskApprovalDecision struct {
	Hashes map[string]string
	By     string
}

// ApproveTasks approves the proposed tasks ids names, for the owner alone, on
// the console: ctx must be the console's owner write path (AsOwnerConsole),
// so an agent in the owner's own account, over MCP or a seam command, never
// approves anything, and a restricted account's request is refused.
// Inside one transaction each task must exist, be proposed and unfinished,
// and hash now (TaskContentHash) to exactly the hash d shows for it --
// otherwise the world moved since the owner looked, and nothing of the batch
// is approved (ErrTaskApproval, ErrTaskNotFound). Each task then records the
// hash, now and d.By (TaskApprovedByOwner when empty) and turns approved,
// which makes it ready once nothing else holds it: readiness is derived, never
// stored. The tasks are answered in ids' order. The store records no event:
// the surface does.
func ApproveTasks(ctx context.Context, db *sql.DB, ids []string, d TaskApprovalDecision, now time.Time) ([]core.Task, error) {
	const op = "store.ApproveTasks"
	if account := access.AccountOf(ctx); account != "" {
		return nil, fmt.Errorf("%s: %w: account %s may not approve tasks: approval is the owner's", op, ErrTaskApproval, account)
	}
	if !OwnerConsole(ctx) {
		return nil, fmt.Errorf("%s: %w: tasks are approved on the console, as the owner", op, ErrTaskApproval)
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("%s: %w: no task named", op, ErrTaskApproval)
	}
	by := strings.TrimSpace(d.By)
	if by == "" {
		by = TaskApprovedByOwner
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	at := core.FormatTime(now.UTC())
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			return nil, fmt.Errorf("%s: %w: task %q is named twice", op, ErrTaskApproval, id)
		}
		seen[id] = true
		want, shown := d.Hashes[id]
		if !shown || want == "" {
			return nil, fmt.Errorf("%s: %w: task %q carries no content hash: preview it, and approve what the preview showed", op, ErrTaskApproval, id)
		}
		t, ok, err := taskByIDTx(ctx, tx, id)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		if !ok {
			return nil, fmt.Errorf("%s: %w: %q", op, ErrTaskNotFound, id)
		}
		switch {
		case !t.Approval.Proposed():
			return nil, fmt.Errorf("%s: %w: task %q is %s, not proposed", op, ErrTaskApproval, id, t.Approval.State.Word())
		case t.Status.Closed():
			return nil, fmt.Errorf("%s: %w: task %q is %s: nothing to approve", op, ErrTaskApproval, id, t.Status)
		}
		if t.DependsOn, err = dependsOnOf(ctx, tx, id); err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		got, err := TaskContentHash(t)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		if got != want {
			return nil, fmt.Errorf("%s: %w: task %q changed since it was previewed (its content hashes to %s now): "+
				"preview it again", op, ErrTaskApproval, id, got)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET approval_state = 'approved', approved_hash = ?,
			approved_at = ?, approved_by = ?, updated_at = ? WHERE id = ?`, got, at, by, at, id); err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%s: commit: %w", op, err)
	}
	out := make([]core.Task, 0, len(ids))
	for _, id := range ids {
		t, err := TaskByID(ctx, db, id)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		out = append(out, t)
	}
	return out, nil
}

// TaskApprovalRead is the broker read of one task: its project, its approval
// state, and the hash it is approved at ("" unless approved). It carries no
// byte an agent wrote.
type TaskApprovalRead struct {
	ID      string
	Project string
	State   core.TaskApprovalState
	Hash    string
}

// TaskApprovalOf is the broker read: "approved at hash H, or not", for one
// task id. It judges no principal: the surface that answers it does -- the
// control view's row today (access.Controls), and an executor's configured
// principal once one exists (WR2), each before calling it.
func TaskApprovalOf(ctx context.Context, db *sql.DB, id string) (TaskApprovalRead, error) {
	t, ok, err := taskByIDTx(ctx, db, id)
	if err != nil {
		return TaskApprovalRead{}, fmt.Errorf("store.TaskApprovalOf: %w", err)
	}
	if !ok {
		return TaskApprovalRead{}, fmt.Errorf("store.TaskApprovalOf: %w: %q", ErrTaskNotFound, id)
	}
	return ApprovalReadOf(t), nil
}

// ApprovalReadOf is TaskApprovalOf for a task already loaded.
func ApprovalReadOf(t core.Task) TaskApprovalRead {
	return TaskApprovalRead{ID: t.ID, Project: t.ProjectSlug, State: t.Approval.State, Hash: t.Approval.ApprovedHash()}
}

// ProposedTasks returns a project's proposed tasks outside a plan, open or
// in progress, oldest first: the queue's proposed group (sqlProposed).
func ProposedTasks(ctx context.Context, db *sql.DB, project string) ([]core.Task, error) {
	return proposedTasks(ctx, db, queueScope{project: project})
}

// ProposedTasksForPlan is ProposedTasks over one plan's steps.
func ProposedTasksForPlan(ctx context.Context, db *sql.DB, project, plan string) ([]core.Task, error) {
	return proposedTasks(ctx, db, queueScope{project: project, plan: plan})
}

// AllProposedTasks is ProposedTasks across every project, plan steps
// included: what waits for the owner's approval (FF6's console batch).
func AllProposedTasks(ctx context.Context, db *sql.DB) ([]core.Task, error) {
	return proposedTasks(ctx, db, queueScope{all: true})
}

func proposedTasks(ctx context.Context, db *sql.DB, scope queueScope) ([]core.Task, error) {
	rows, err := queueTasks(ctx, db, sqlProposed("t"), oldestFirst, scope)
	if err != nil {
		return nil, fmt.Errorf("store.ProposedTasks: %w", err)
	}
	return scanTasksWithDeps(ctx, db, rows)
}

// SettingPlanRefSecret is the settings key holding this install's plan_ref
// secret: 32 random bytes, hex, minted the first time the control view asks
// (PlanRefSecret) and kept as it is across a restore (RestoreKeptSettings).
const SettingPlanRefSecret = "plan_ref_secret"

// PlanRefSecret returns this install's plan_ref secret, minting and storing
// one the first time. Two first calls racing agree: the insert keeps a secret
// already there, and the secret is read back after it.
func PlanRefSecret(ctx context.Context, db *sql.DB) ([]byte, error) {
	const op = "store.PlanRefSecret"
	read := func() ([]byte, bool, error) {
		v, found, err := GetSetting(ctx, db, SettingPlanRefSecret)
		if err != nil || !found || strings.TrimSpace(v) == "" {
			return nil, false, err
		}
		b, err := hex.DecodeString(strings.TrimSpace(v))
		if err != nil || len(b) < 16 {
			return nil, false, fmt.Errorf("the stored secret is not 16 or more hex bytes")
		}
		return b, true, nil
	}
	if b, ok, err := read(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	} else if ok {
		return b, nil
	}
	fresh := make([]byte, 32)
	if _, err := rand.Read(fresh); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value WHERE trim(settings.value) = ''`,
		SettingPlanRefSecret, hex.EncodeToString(fresh)); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	b, ok, err := read()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	if !ok {
		return nil, fmt.Errorf("%s: the secret did not stick", op)
	}
	return b, nil
}

// planRefBytes is how many bytes of the HMAC a plan_ref keeps: 128 bits,
// plenty to group a project's plans and never to tell two apart by chance.
const planRefBytes = 16

// OpaquePlanRef is the control view's opaque plan id, its plan_ref:
// HMAC-SHA256 under secret (PlanRefSecret) of project, a NUL and plan, its
// first planRefBytes in hex. It is stable for grouping a project's steps and
// useless for guessing the slug, which a bare hash would be one dictionary
// away from. A task in no plan has none ("").
func OpaquePlanRef(secret []byte, project, plan string) string {
	if plan == "" {
		return ""
	}
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(project + "\x00" + plan))
	return hex.EncodeToString(m.Sum(nil)[:planRefBytes])
}

// PlanFiledBy reports whether the restricted account labeled account
// (core.Task.Account) created a task of plan in project: the plans whose slug
// a control view may name (its own proposals'). An empty account -- the
// owner, background work -- or an empty plan files none.
func PlanFiledBy(ctx context.Context, db *sql.DB, project, plan, account string) (bool, error) {
	if account == "" || plan == "" {
		return false, nil
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE project_slug = ? AND plan_slug = ? AND account = ?`,
		project, plan, account).Scan(&n); err != nil {
		return false, fmt.Errorf("store.PlanFiledBy: %w", err)
	}
	return n > 0, nil
}
