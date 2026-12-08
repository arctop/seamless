package console

// Proposed steps (plan family-fences-board-warrants, FF6; FF5's store): a
// task filed through a restricted account's control view is a real task in
// its plan, held in the proposed state -- not ready, not claimable -- until
// the owner approves it here. There is no queue of its own: the proposals are
// the plan's own view. They show in their plan on the plan's page, on the
// Tasks list's "Waiting for your approval" group and on the task's own page,
// marked proposed, each with its project, title, body, dependencies and
// content hash, and an Approve button; a batch approves the selected ones.
//
// The proof (R1): under peer_auth one passkey over the batch's hash
// (store.TaskApprovalBatchHash, the assertion's challenge); without it the
// owner's confirm. Either way an agent's process is refused: approval is the
// owner's, and the console's owner path (store.AsOwnerConsole) is the only
// one store.ApproveTasks accepts. The store checks each task's hash against
// the one the page showed, inside its write, and approves nothing of a batch
// when one moved; the page then shows the new content. Each approved task
// records its hash, and task.approved is recorded once per task, with ids and
// hashes only.
//
// Reads go through the request's handle (s.db), so a locked project's
// proposed step is absent from the panel and its approval answers 404; the
// write goes to the write handle.

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/validate"
)

// approveAction is where a batch of proposed steps is approved.
const approveAction = "/console/tasks/approve"

// proofConfirm is an approval's or a family change's proof without a
// passkey: the owner's confirm (today's loosen proof, R1).
const proofConfirm = "confirm"

// needStepApproval is the Overview's item kind for the proposed steps
// waiting for the owner's approval (needs.go's kinds); the Plans badge counts
// it beside the plans awaiting approval.
const needStepApproval = "step-approval"

// taskGroupProposed is the Tasks list's group of the proposed steps,
// "Waiting for your approval" (tasks.go's groups).
const taskGroupProposed = "proposed"

// maxApprovalBatch bounds the tasks one approval names.
const maxApprovalBatch = 200

// proposalsPanel is the approval panel a plan's page, a proposed task's page
// and the Tasks list draw: the proposed steps it holds, each with its hash,
// and how they are approved here.
type proposalsPanel struct {
	Rows []proposalRow `json:"rows"`
	// On says the feature is on: Approve is offered. Off, the rows still
	// show as proposed, with nothing to press.
	On bool `json:"on"`
	// Passkey says an approval takes the owner's passkey here (peer_auth),
	// Ready where its ceremony stands for this request.
	Passkey bool         `json:"passkey"`
	Ready   passkeyReady `json:"-"`
	// Next is where an approval returns; Action where it posts.
	Next   string `json:"-"`
	Action string `json:"-"`
}

// proposalRow is one proposed step as the owner reads it before approving.
type proposalRow struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Plan    string `json:"plan,omitempty"`
	Title   string `json:"title"`
	// BodyText is the body as written; Body as the page renders it.
	BodyText string        `json:"body"`
	Body     template.HTML `json:"-"`
	Deps     []proposalDep `json:"dependsOn"`
	// Hash is the content hash an approval binds it to (store.TaskContentHash).
	Hash string `json:"hash"`
	// Account is the restricted account that filed it ("" for none).
	Account string    `json:"account,omitempty"`
	Created time.Time `json:"created"`
	// LostApproval says it was approved once and its content changed since,
	// which returned it here.
	LostApproval bool `json:"lostApproval,omitempty"`
}

// ShortHash is the hash's first twelve hex digits.
func (p proposalRow) ShortHash() string { return shortHash(p.Hash) }

// proposalDep is one task a proposed step depends on: its title and word
// when this request reads it, its id alone otherwise.
type proposalDep struct {
	ID    string   `json:"id"`
	Title string   `json:"title,omitempty"`
	Word  taskWord `json:"word"`
	Shown bool     `json:"shown"`
}

// proposalsPanelFor builds the panel over tasks (proposed, read with their
// dependencies through the request's handle), returning to next. Nil when
// there is none.
func (s *Service) proposalsPanelFor(r *http.Request, tasks []core.Task, next string) (*proposalsPanel, error) {
	if len(tasks) == 0 {
		return nil, nil
	}
	ctx := r.Context()
	var deps []string
	for _, t := range tasks {
		for _, id := range t.DependsOn {
			if !slices.Contains(deps, id) {
				deps = append(deps, id)
			}
		}
	}
	known, err := store.TasksByIDs(ctx, s.db(ctx), deps)
	if err != nil {
		return nil, err
	}
	words, err := s.wordTasks(ctx, mapValues(known), time.Now().UTC())
	if err != nil {
		return nil, err
	}
	p := &proposalsPanel{On: s.familiesOn(ctx), Passkey: s.passkeyRequired(), Next: next, Action: approveAction}
	if p.Passkey {
		if p.Ready, err = s.passkeyReadyFor(r); err != nil {
			return nil, err
		}
	}
	for _, t := range tasks {
		h, err := store.TaskContentHash(t)
		if err != nil {
			return nil, err
		}
		row := proposalRow{ID: t.ID, Project: t.ProjectSlug, Plan: t.PlanSlug, Title: t.Title, BodyText: t.Body,
			Body: s.renderBody(ctx, t.Body, t.ProjectSlug), Deps: []proposalDep{}, Hash: h, Account: t.Account,
			Created: t.CreatedAt, LostApproval: t.Approval.Hash != ""}
		for _, id := range t.DependsOn {
			d := proposalDep{ID: id}
			if b, ok := known[id]; ok {
				d.Title, d.Word, d.Shown = b.Title, words[id], true
			}
			row.Deps = append(row.Deps, d)
		}
		p.Rows = append(p.Rows, row)
	}
	return p, nil
}

// mapValues is m's values, in no order.
func mapValues(m map[string]core.Task) []core.Task {
	out := make([]core.Task, 0, len(m))
	for _, t := range m {
		out = append(out, t)
	}
	return out
}

// proposedGroup is the Tasks list's Waiting for your approval: the proposed
// tasks under the list's filters (store.FilteredProposedTasks), plan steps
// included whatever the steps toggle says, as the steps of Needs you are.
// Each row opens its task, whose page holds the approval (its hash, its
// Approve).
func proposedGroup(rows []taskListRow) taskGroup {
	return taskGroup{Key: taskGroupProposed, Label: "Waiting for your approval",
		Gloss: "proposed through a control view: nobody claims it until you approve it",
		Pill:  "proposed", PillClass: "status-blocked", Rows: rows, Total: len(rows)}
}

// proposedSteps counts the proposed tasks waiting for the owner's approval,
// through the request's handle, and the plans they sit in (in order, "" for
// a task outside a plan, with each plan's project): the Overview's item and
// the Plans badge count it alike.
func (s *Service) proposedSteps(ctx context.Context) ([]core.Task, error) {
	return store.AllProposedTasks(ctx, s.db(ctx))
}

// needProposedSteps is the Overview's item for the proposed tasks waiting for
// the owner's approval, while family fences are on: the Tasks badge counts the
// same read (navCounts). Approving one is read first, so the item links to
// the one plan they sit in (its proposals panel), or else to the Tasks list's
// Waiting for your approval.
func (s *Service) needProposedSteps(ctx context.Context) []attnCard {
	if !s.familiesOn(ctx) {
		return nil
	}
	tasks, err := s.proposedSteps(ctx)
	if err != nil {
		s.logger.Warn("console: proposed tasks for the needs strip", "error", err)
		return nil
	}
	if len(tasks) == 0 {
		return nil
	}
	type planAt struct{ project, plan string }
	var (
		plansIn []planAt
		names   []string
	)
	for _, t := range tasks {
		pa := planAt{t.ProjectSlug, t.PlanSlug}
		if !slices.Contains(plansIn, pa) {
			plansIn = append(plansIn, pa)
		}
		name := "a task outside a plan"
		if t.PlanSlug != "" {
			name = "plan:" + t.PlanSlug
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	card := attnCard{
		Kind: needStepApproval, Sev: "warn", Icon: "list-checks", Count: len(tasks), Blocking: true,
		Title: plural(len(tasks), "proposed task waits for your approval", "proposed tasks wait for your approval"),
		Sub:   "in " + approval.JoinAnd(names),
		Href:  "/console/tasks#" + taskGroupID(taskGroupProposed),
	}
	if len(plansIn) == 1 && plansIn[0].plan != "" {
		card.Href = planHref(plansIn[0].project, plansIn[0].plan) + "#proposals"
	}
	return []attnCard{card}
}

// approvalSelection reads the tasks an approval names and the hash the page
// showed for each: only=<id> (a row's own Approve), else every approve=<id>
// (the batch's selection), each with hash.<id> exactly once.
func approvalSelection(r *http.Request) ([]string, map[string]string, error) {
	var ids []string
	if only, present := r.PostForm["only"]; present {
		if len(only) != 1 {
			return nil, nil, errors.New("only must be given at most once")
		}
		ids = []string{strings.TrimSpace(only[0])}
	} else {
		for _, id := range r.PostForm["approve"] {
			if id = strings.TrimSpace(id); id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return nil, nil, errors.New("choose at least one proposed step to approve")
	}
	if len(ids) > maxApprovalBatch {
		return nil, nil, fmt.Errorf("%d steps named: one approval takes at most %d", len(ids), maxApprovalBatch)
	}
	hashes := make(map[string]string, len(ids))
	for _, id := range ids {
		if err := validate.Name(id); err != nil {
			return nil, nil, fmt.Errorf("task id %q: %w", id, err)
		}
		vals := r.PostForm["hash."+id]
		if len(vals) != 1 || strings.TrimSpace(vals[0]) == "" {
			return nil, nil, fmt.Errorf("task %s carries no content hash: approve what the page showed", id)
		}
		hashes[id] = strings.TrimSpace(vals[0])
	}
	return ids, hashes, nil
}

// approvalBatch is a selection read and checked against the world as it
// stands: each task's preview (through the request's handle), and the batch
// hash over them.
type approvalBatch struct {
	IDs       []string
	Hashes    map[string]string
	Previews  []store.TaskApprovalPreview
	BatchHash string
	Next      string
}

// approvalMovedWords say a batch whose content moved since the owner looked.
const approvalMovedWords = "changed since you looked, so nothing was approved. Its content as it stands now is shown: read it, and approve it again."

// readApprovalBatch reads the request's selection and checks it, answering
// (and reporting false) when it cannot go on: a task this request does not
// read is a 404, one that is not waiting for approval a 409, and a hash that
// moved a 409 naming the task, with the content as it stands now.
func (s *Service) readApprovalBatch(w http.ResponseWriter, r *http.Request) (approvalBatch, bool) {
	ctx := r.Context()
	b := approvalBatch{Next: safeNext(r.PostForm.Get("next"))}
	if r.PostForm.Get("next") == "" {
		b.Next = "/console/tasks"
	}
	var err error
	if b.IDs, b.Hashes, err = approvalSelection(r); err != nil {
		s.approvalRefused(w, r, b.Next, http.StatusBadRequest, err.Error(), nil)
		return approvalBatch{}, false
	}
	b.Previews, err = store.PreviewTaskApprovals(ctx, s.db(ctx), b.IDs)
	if errors.Is(err, store.ErrTaskNotFound) {
		s.approvalRefused(w, r, b.Next, http.StatusNotFound, "No such task: it may sit in a locked project this browser has not unlocked.", nil)
		return approvalBatch{}, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return approvalBatch{}, false
	}
	for _, p := range b.Previews {
		switch {
		case !p.Task.Approval.Proposed() || p.Task.Status.Closed():
			s.approvalRefused(w, r, b.Next, http.StatusConflict,
				fmt.Sprintf("%q is not waiting for your approval (it is %s).", shownTitle(p.Task.Title), approvalWord(p.Task)), nil)
			return approvalBatch{}, false
		case p.Hash != b.Hashes[p.Task.ID]:
			s.approvalRefused(w, r, b.Next, http.StatusConflict,
				fmt.Sprintf("%q %s", shownTitle(p.Task.Title), approvalMovedWords), b.Previews)
			return approvalBatch{}, false
		}
	}
	if b.BatchHash, err = store.TaskApprovalBatchHash(b.Previews); err != nil {
		s.serverError(w, r, err)
		return approvalBatch{}, false
	}
	return b, true
}

// approvalWord says where a task stands that is not waiting for approval.
func approvalWord(t core.Task) string {
	if t.Status.Closed() {
		return string(t.Status)
	}
	return t.Approval.State.Word()
}

// approvalPreviewJSON is one task's content hash as it stands, for a JSON
// caller a refusal answers.
type approvalPreviewJSON struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Title   string `json:"title"`
	Hash    string `json:"hash"`
}

// approvalRefused answers an approval that wrote nothing: a JSON 4xx (with
// the content hashes as they stand, when they moved), or back to next with
// the error.
func (s *Service) approvalRefused(w http.ResponseWriter, r *http.Request, next string, status int, msg string, fresh []store.TaskApprovalPreview) {
	if wantsJSON(r) {
		out := map[string]any{"error": msg}
		if fresh != nil {
			rows := make([]approvalPreviewJSON, 0, len(fresh))
			for _, p := range fresh {
				rows = append(rows, approvalPreviewJSON{ID: p.Task.ID, Project: p.Task.ProjectSlug, Title: p.Task.Title, Hash: p.Hash})
			}
			out["moved"], out["previews"] = true, rows
		}
		writeJSON(w, status, out)
		return
	}
	http.Redirect(w, r, withQueryParam(next, "error", msg), http.StatusSeeOther)
}

// withQueryParam adds key=value to href's query, before its fragment.
func withQueryParam(href, key, value string) string {
	base, frag, _ := strings.Cut(href, "#")
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	out := base + sep + key + "=" + url.QueryEscape(value)
	if frag != "" {
		out += "#" + frag
	}
	return out
}

// approvedTask is one approved task in an approval's JSON answer.
type approvedTask struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Hash    string `json:"hash"`
}

// approveAnswer is an approval that landed, as a JSON caller reads it.
type approveAnswer struct {
	Approved  []approvedTask `json:"approved"`
	Batch     string         `json:"batch"`
	BatchHash string         `json:"batch_hash"`
	Proof     string         `json:"proof"`
	Message   string         `json:"message"`
	Next      string         `json:"next"`
}

// approveBatch approves b as the owner on the console's owner path with
// proof (and the passkey that signed, for a passkey's), records task.approved
// for each task, and answers.
func (s *Service) approveBatch(w http.ResponseWriter, r *http.Request, b approvalBatch, proof, credential string) {
	ctx := store.AsOwnerConsole(r.Context())
	approved, err := store.ApproveTasks(ctx, s.writeDB(), b.IDs, store.TaskApprovalDecision{Hashes: b.Hashes,
		By: store.TaskApprovedByOwner}, time.Now().UTC())
	if errors.Is(err, store.ErrTaskApproval) || errors.Is(err, store.ErrTaskNotFound) {
		fresh, ferr := store.PreviewTaskApprovals(r.Context(), s.db(r.Context()), b.IDs)
		if ferr != nil {
			fresh = nil
		}
		s.approvalRefused(w, r, b.Next, http.StatusConflict, "A step "+approvalMovedWords, fresh)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	batch, err := core.NewID()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	out := approveAnswer{Approved: make([]approvedTask, 0, len(approved)), Batch: batch, BatchHash: b.BatchHash,
		Proof: proof, Next: b.Next}
	for _, t := range approved {
		hash := t.Approval.ApprovedHash()
		out.Approved = append(out.Approved, approvedTask{ID: t.ID, Project: t.ProjectSlug, Hash: hash})
		s.recordTaskApproved(r.Context(), t, hash, batch, b.BatchHash, proof, credential)
	}
	out.Message = "Approved " + plural(len(approved), "proposed step", "proposed steps") + ": ready once nothing else holds them."
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, out)
		return
	}
	http.Redirect(w, r, withQueryParam(b.Next, "notice", out.Message), http.StatusSeeOther)
}

// recordTaskApproved records task.approved for one approved task: its id,
// its project, the hash it was approved at and the batch's, never its text.
func (s *Service) recordTaskApproved(ctx context.Context, t core.Task, hash, batch, batchHash, proof, credential string) {
	log := s.eventLog(ctx)
	if log == nil {
		return
	}
	payload := map[string]any{"hash": hash, "batch": batch, "batch_hash": batchHash, "proof": proof, "by": "console"}
	if credential != "" {
		payload["credential"] = credential
	}
	if _, err := log.Record(ctx, core.Event{Kind: core.EventTaskApproved, ItemID: t.ID, ProjectSlug: t.ProjectSlug,
		Payload: payload}); err != nil {
		s.logger.Warn("console: record task approval", "task", t.ID, "error", err)
	}
}

// taskApprove approves the selected proposed steps with a confirm: POST
// /console/tasks/approve, approve=<id>... (or only=<id>), hash.<id> each, and
// confirm=1. Only without peer_auth: under it an approval takes the passkey
// (the /begin and /finish routes). The owner's alone (ownerHands).
func (s *Service) taskApprove(w http.ResponseWriter, r *http.Request) {
	if v, once, _ := formOnce(r, "confirm"); !once || v != "1" {
		s.badRequest(w, r, `confirm must be exactly one value of "1": read the proposed steps, then approve them`)
		return
	}
	b, ok := s.readApprovalBatch(w, r)
	if !ok {
		return
	}
	if s.passkeyRequired() {
		s.approvalRefused(w, r, b.Next, http.StatusConflict,
			"Under peer_auth an approval takes your passkey: use Approve on the steps' page in the browser you sign in with.", nil)
		return
	}
	s.approveBatch(w, r, b, proofConfirm, "")
}

// approvalCeremony reads what both passkey routes share: the hash-bound
// ceremony, a browser's request, and the batch as it stands. It answers and
// reports false when the request cannot go on.
func (s *Service) approvalCeremony(w http.ResponseWriter, r *http.Request) (approvalBatch, hashApprover, bool) {
	approvals, ok := s.hashApprovals()
	if !ok || !s.cfg.Approvals.PasskeysOn() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "passkeys are not configured on this daemon: without peer_auth an approval takes your confirm"})
		return approvalBatch{}, nil, false
	}
	if s.classify(r) != credCookie {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "an approval needs your passkey: open the steps' page in the browser you sign in to the console with"})
		return approvalBatch{}, nil, false
	}
	// The ceremony routes answer JSON whatever the request accepts.
	r.Header.Set("Accept", "application/json")
	b, ok := s.readApprovalBatch(w, r)
	return b, approvals, ok
}

// taskApproveBegin starts the passkey ceremony over the batch's hash: POST
// /console/tasks/approve/begin.
func (s *Service) taskApproveBegin(w http.ResponseWriter, r *http.Request) {
	b, approvals, ok := s.approvalCeremony(w, r)
	if !ok {
		return
	}
	begun, err := approvals.BeginHashApproval(r.Context(), approval.HashTaskApprovals, b.BatchHash)
	if err != nil {
		s.hashCeremonyError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": begun.ID, "options": begun.Options, "batch_hash": b.BatchHash})
}

// taskApproveFinish verifies the passkey's assertion over the batch's hash
// and approves the batch as the owner: POST /console/tasks/approve/finish.
func (s *Service) taskApproveFinish(w http.ResponseWriter, r *http.Request) {
	b, approvals, ok := s.approvalCeremony(w, r)
	if !ok {
		return
	}
	cred, err := approvals.FinishHashApproval(r.Context(), r.PostForm.Get("id"), approval.HashTaskApprovals, b.BatchHash,
		[]byte(r.PostForm.Get("response")))
	if err != nil {
		s.hashCeremonyError(w, r, err)
		return
	}
	s.approveBatch(w, r, b, approval.ProofPasskey, cred.ID)
}
