package mcp

// locks_land: a repo lock's landing queue (store locks_land.go). One tool,
// five actions:
//
//   - submit: a gated change joins the lock's queue (ref, tip, base, task).
//   - withdraw: its submitter takes a queued entry back out.
//   - take: the lock's live holder fills its batch, in queue order.
//   - settle: the holder settles entries of its batch -- landed, ejected or
//     requeued -- and each landed or ejected submitter is told once.
//   - show: one entry, or a lock's queue.
//
// An entry is the repository's, not a project's: its ref and commit ids are
// shown to every caller who reaches the lock (they are in the shared
// repository), its submitter, its taker and its task only where the caller may
// read them. A ref is the caller's text written where every such caller reads
// it, so a conversation that may not write the global scope submits only
// refs/heads/land/<task id> with that task: a ref of ids, no words.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// The locks_land actions.
const (
	llSubmit   = "submit"
	llWithdraw = "withdraw"
	llTake     = "take"
	llSettle   = "settle"
	llShow     = "show"
)

var llActions = []string{llSubmit, llWithdraw, llTake, llSettle, llShow}

// llDefaultSettled is how many settled entries a lock's queue shows unless
// settled says.
const llDefaultSettled = 10

// llLandRef is the ref a fenced conversation may submit for task.
func llLandRef(task string) string { return "refs/heads/land/" + task }

func lkLandTool() mcp.Tool {
	opts := []mcp.ToolOption{hintAdd(),
		mcp.WithDescription("A repo lock's landing queue: changes waiting to land on the refs it guards, so one lander " +
			"stacks and gates many of them once instead of each agent rebasing and gating again whenever another lands " +
			"first. action=submit adds your gated change: the ref holding it (refs/heads/land/<task>), its tip and the " +
			"base it was gated on, all full commit ids, and optionally its task; a resubmit of the same ref updates it " +
			"in its place, refused while it is in a batch. action=withdraw takes your queued entry back out. " +
			"action=take is for the lock's live holder (locks_acquire first): it fills your batch, at most max " +
			"entries, first with a batch a holder before you never settled, then in queue order, and answers the whole " +
			"batch. action=settle is the holder's too, on entries of its batch: outcome landed (landed_sha, the commit " +
			"each landed as), ejected (reason) or requeue (back to its place); each landed or ejected submitter is told " +
			"once, at its next Seamless call. action=show reads one entry, or the lock's queue. Seamless runs nothing " +
			"and pushes nothing: the lander does. Name the lock by id, or by the checkout and name (default main); " +
			"withdraw, settle and show of an entry find its lock themselves."),
		mcp.WithString("action", mcp.Required(), mcp.Enum(llActions...), mcp.Description("submit, withdraw, take, "+
			"settle or show")),
		mcp.WithString("id", mcp.Description("lock id (from locks_list); or name the checkout instead")),
		lkNameOpt(),
		mcp.WithString("entry", mcp.Description("entry id: the one to withdraw, or to show")),
		mcp.WithArray("entries", mcp.WithStringItems(), mcp.Description("entry ids to settle, all in your batch")),
		mcp.WithString("ref", mcp.Description("submit: the full ref holding the change, refs/heads/land/<task>; a "+
			"conversation that may not write the global scope submits only refs/heads/land/<task id> with that task")),
		mcp.WithString("tip", mcp.Description("submit: the full commit id the ref points at")),
		mcp.WithString("base", mcp.Description("submit: the full commit id the change was gated on")),
		mcp.WithString("task", mcp.Description("submit: the task the change is for (optional); one open entry per task")),
		mcp.WithNumber("max", mcp.Description(fmt.Sprintf("take: the most entries the batch holds (default and at most %d)",
			core.MaxRepoLockBatch))),
		mcp.WithString("outcome", mcp.Enum(store.RepoLockSettleOutcomes...), mcp.Description("settle: landed, ejected "+
			"or requeue")),
		mcp.WithString("landed_sha", mcp.Description("settle landed: the full commit id the entries landed as")),
		mcp.WithString("reason", mcp.Enum(core.RepoLockEjectReasons...), mcp.Description("settle ejected: why it did not "+
			"land: conflict, gate_failed, ref_missing, tip_moved or other")),
		mcp.WithNumber("settled", mcp.Description(fmt.Sprintf("show of a lock: how many settled entries follow the open "+
			"ones, the most recent first (default %d)", llDefaultSettled))),
		mcp.WithString("session", mcp.Description(actorSessionArgDesc)),
		mcp.WithString("session_id", mcp.Description(actorSessionIDArgDesc)),
	}
	return mcp.NewTool("locks_land", append(opts, lkIdentityOpts()...)...)
}

// llNamesLock reports whether a call names its lock itself: by id, or by a
// checkout or a name.
func llNamesLock(req mcp.CallToolRequest) bool {
	for _, k := range []string{"id", "name", "cwd", "repo_root", "main_worktree_root", "repo_origin"} {
		if argString(req, k) != "" {
			return true
		}
	}
	return false
}

// llEntry reads an entry the caller names, with its lock: an entry of a lock
// the caller may not reach is no entry at all, in the same words as an id that
// names none.
func (s *Server) llEntry(ctx context.Context, id string) (core.RepoLockEntry, core.RepoLock, error) {
	notFound := fmt.Errorf("%w: no entry with id %q", store.ErrRepoLockEntryNotFound, id)
	if id == "" {
		return core.RepoLockEntry{}, core.RepoLock{}, errors.New("name the entry: entry=<entry id>")
	}
	e, ok, err := store.RepoLockEntryByID(ctx, s.cfg.DB, id)
	if err != nil {
		return core.RepoLockEntry{}, core.RepoLock{}, err
	}
	if !ok {
		return core.RepoLockEntry{}, core.RepoLock{}, notFound
	}
	l, ok, err := store.RepoLockByID(ctx, s.cfg.DB, e.LockID)
	if err != nil {
		return core.RepoLockEntry{}, core.RepoLock{}, err
	}
	if !ok || !store.RepoLockReachable(ctx, l) {
		return core.RepoLockEntry{}, core.RepoLock{}, notFound
	}
	return e, l, nil
}

// llNamedEntry reads the entry a call names, with its lock; when the call
// names a lock too, the entry must be in that lock's queue.
func (s *Server) llNamedEntry(ctx context.Context, req mcp.CallToolRequest, id string) (core.RepoLockEntry, core.RepoLock, error) {
	e, l, err := s.llEntry(ctx, id)
	if err != nil || !llNamesLock(req) {
		return e, l, err
	}
	named, err := s.llLock(ctx, req, "")
	if err != nil {
		return core.RepoLockEntry{}, core.RepoLock{}, err
	}
	if named.ID != l.ID {
		return core.RepoLockEntry{}, core.RepoLock{}, fmt.Errorf("%w: no entry %q in the landing queue of %s",
			store.ErrRepoLockEntryNotFound, id, named.Title())
	}
	return e, l, nil
}

// llLock is the lock a call acts on: the one it names, else the lock of the
// entry it names (entryID), which must be the same when both are named.
func (s *Server) llLock(ctx context.Context, req mcp.CallToolRequest, entryID string) (core.RepoLock, error) {
	if !llNamesLock(req) && entryID != "" {
		_, l, err := s.llEntry(ctx, entryID)
		return l, err
	}
	if argString(req, "kind") == string(core.RepoLockKindHost) {
		return core.RepoLock{}, fmt.Errorf("%w: a host lock guards no refs", store.ErrRepoLockNoLanding)
	}
	l, _, err := s.lkTarget(ctx, req)
	return l, err
}

// llTaskShown reports whether the caller may read task id: it exists, and its
// project is one the caller may read across every fence.
func (v *lkSeer) llTaskShown(id string) (bool, error) {
	if id == "" {
		return false, nil
	}
	t, err := store.TaskByID(v.ctx, v.s.cfg.DB, id)
	if errors.Is(err, store.ErrTaskNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !access.Visible(v.ctx, t.ProjectSlug) {
		return false, nil
	}
	readable, seen := v.readable[t.ProjectSlug]
	if !seen {
		if !v.scoped {
			v.caller, v.scoped = v.s.callerScope(v.ctx), true
		}
		if readable, err = store.CanRead(v.ctx, v.s.cfg.DB, v.caller, t.ProjectSlug); err != nil {
			return false, err
		}
		v.readable[t.ProjectSlug] = readable
	}
	return readable, nil
}

// llEntryJSON renders an entry for an answer: its ref and commit ids always,
// its submitter, its taker and its task only where the caller may read them.
func (v *lkSeer) llEntryJSON(e core.RepoLockEntry) (map[string]any, error) {
	j := map[string]any{
		"id": e.ID, "lock": e.LockID, "state": string(e.State), "ref": e.Ref, "tip": e.Tip, "base": e.Base,
		"submitted_at": core.FormatTime(e.SubmittedAt), "queued_at": core.FormatTime(e.QueuedAt),
		// yours is this connection's own bound session (lkBound), as
		// held_by_caller is.
		"yours": e.Session == v.boundSession(),
	}
	if e.Position > 0 {
		j["position"] = e.Position
	}
	if e.LandedSHA != "" {
		j["landed_sha"] = e.LandedSHA
	}
	if e.Reason != "" {
		j["reason"] = e.Reason
	}
	if e.TakenAt != nil {
		j["taken_at"] = core.FormatTime(*e.TakenAt)
	}
	if e.SettledAt != nil {
		j["settled_at"] = core.FormatTime(*e.SettledAt)
	}
	who, err := v.session(e.Session)
	if err != nil {
		return nil, err
	}
	if who.shown {
		j["session"], j["submitter_session"] = e.Session, who.name
	}
	if e.TakenBy != "" {
		taker, err := v.session(e.TakenBy)
		if err != nil {
			return nil, err
		}
		if taker.shown {
			j["taken_by"], j["taken_by_session"] = e.TakenBy, taker.name
		}
		j["in_your_batch"] = e.State == core.RepoLockEntryInBatch && e.TakenBy == v.boundSession()
	}
	shown, err := v.llTaskShown(e.Task)
	if err != nil {
		return nil, err
	}
	if shown {
		j["task"] = e.Task
	}
	return j, nil
}

// llEntriesJSON renders entries in order.
func (v *lkSeer) llEntriesJSON(es []core.RepoLockEntry) ([]map[string]any, error) {
	out := make([]map[string]any, 0, len(es))
	for _, e := range es {
		j, err := v.llEntryJSON(e)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, nil
}

func (s *Server) llHandle(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var res *mcp.CallToolResult
	var err error
	switch action := argString(req, "action"); action {
	case llSubmit:
		res, err = s.llHandleSubmit(ctx, req)
	case llWithdraw:
		res, err = s.llHandleWithdraw(ctx, req)
	case llTake:
		res, err = s.llHandleTake(ctx, req)
	case llSettle:
		res, err = s.llHandleSettle(ctx, req)
	case llShow:
		onlyReads(ctx)
		res, err = s.llHandleShow(ctx, req)
	default:
		err = fmt.Errorf("action %q: valid values are %s", action, strings.Join(llActions, ", "))
	}
	if err != nil {
		return errResult("locks_land", err)
	}
	return res, nil
}

// llActor is the session a landing call acts as (lkActor), refusing a call
// with none.
func (s *Server) llActor(ctx context.Context, req mcp.CallToolRequest, what string) (string, error) {
	sessionID, ok, err := s.lkActor(ctx, req)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("no active session to " + what + " as: start a session (session_start), or name yourself " +
			"with session=<cc/... or cx/... or ULID>")
	}
	return sessionID, nil
}

// llAnswer is an answer with the lock as it now stands under "lock".
func (s *Server) llAnswer(ctx context.Context, seer *lkSeer, l core.RepoLock, out map[string]any) (*mcp.CallToolResult, error) {
	j, err := seer.lkJSON(l, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	out["lock"] = j
	return jsonResult(out)
}

func (s *Server) llHandleSubmit(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	target, err := s.llLock(ctx, req, "")
	if err != nil {
		return nil, err
	}
	sessionID, err := s.llActor(ctx, req, "submit")
	if err != nil {
		return nil, err
	}
	seer := s.lkSeer(ctx)
	sub := store.RepoLockSubmission{LockID: target.ID, Session: sessionID, Ref: argString(req, "ref"),
		Tip: argString(req, "tip"), Base: argString(req, "base"), Task: argString(req, "task")}
	if sub.Task != "" {
		shown, err := seer.llTaskShown(sub.Task)
		if err != nil {
			return nil, err
		}
		if !shown {
			return nil, fmt.Errorf("%w: no task with id %q", store.ErrTaskNotFound, sub.Task)
		}
	}
	if refusal := s.lkRegistryRefusal(ctx); refusal != nil && (sub.Task == "" || sub.Ref != llLandRef(sub.Task)) {
		return nil, fmt.Errorf("%w; from this conversation, submit only ref=refs/heads/land/<task id> with that task, "+
			"a ref of ids that names nothing", refusal)
	}
	now := time.Now().UTC()
	got, err := store.SubmitRepoLockEntry(ctx, s.cfg.DB, sub, now)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{"action": core.RepoLockActionSubmitted, "name": got.Lock.Name, "entry": got.Entry.ID}
	if got.Resubmitted {
		payload["resubmit"] = true
	}
	s.lkEvent(ctx, sessionID, got.Lock.ID, payload)
	e, err := seer.llEntryJSON(got.Entry)
	if err != nil {
		return nil, err
	}
	return s.llAnswer(ctx, seer, got.Lock, map[string]any{"entry": e, "resubmitted": got.Resubmitted})
}

func (s *Server) llHandleWithdraw(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id := argString(req, "entry")
	if _, _, err := s.llNamedEntry(ctx, req, id); err != nil {
		return nil, err
	}
	sessionID, err := s.llActor(ctx, req, "withdraw")
	if err != nil {
		return nil, err
	}
	got, l, err := store.WithdrawRepoLockEntry(ctx, s.cfg.DB, id, sessionID, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	s.lkEvent(ctx, sessionID, l.ID, map[string]any{"action": core.RepoLockActionWithdrawn, "name": l.Name, "entry": got.ID})
	seer := s.lkSeer(ctx)
	e, err := seer.llEntryJSON(got)
	if err != nil {
		return nil, err
	}
	return s.llAnswer(ctx, seer, l, map[string]any{"entry": e, "withdrawn": true})
}

func (s *Server) llHandleTake(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	target, err := s.llLock(ctx, req, "")
	if err != nil {
		return nil, err
	}
	sessionID, err := s.llActor(ctx, req, "take")
	if err != nil {
		return nil, err
	}
	max := argInt(req, "max", 0)
	if max < 0 || max > core.MaxRepoLockBatch {
		return nil, fmt.Errorf("invalid max %d: a batch holds 1 to %d entries", max, core.MaxRepoLockBatch)
	}
	got, err := store.TakeRepoLockEntries(ctx, s.cfg.DB, target.ID, sessionID, max, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if got.Taken > 0 {
		s.lkEvent(ctx, sessionID, got.Lock.ID, map[string]any{"action": core.RepoLockActionTaken, "name": got.Lock.Name,
			"entries": got.Taken})
	}
	seer := s.lkSeer(ctx)
	batch, err := seer.llEntriesJSON(got.Batch)
	if err != nil {
		return nil, err
	}
	return s.llAnswer(ctx, seer, got.Lock, map[string]any{"batch": batch, "taken": got.Taken})
}

func (s *Server) llHandleSettle(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ids := argStrings(req, "entries")
	if len(ids) == 0 {
		return nil, errors.New("name the entries to settle: entries=[<entry id>, ...]")
	}
	target, err := s.llLock(ctx, req, ids[0])
	if err != nil {
		return nil, err
	}
	sessionID, err := s.llActor(ctx, req, "settle")
	if err != nil {
		return nil, err
	}
	how := store.RepoLockSettlement{Outcome: argString(req, "outcome"), LandedSHA: argString(req, "landed_sha"),
		Reason: argString(req, "reason")}
	got, l, err := store.SettleRepoLockEntries(ctx, s.cfg.DB, target.ID, sessionID, ids, how, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	s.lkEvent(ctx, sessionID, l.ID, map[string]any{"action": core.RepoLockActionSettled, "name": l.Name,
		"outcome": how.Outcome, "entries": len(got)})
	seer := s.lkSeer(ctx)
	entries, err := seer.llEntriesJSON(got)
	if err != nil {
		return nil, err
	}
	return s.llAnswer(ctx, seer, l, map[string]any{"entries": entries})
}

func (s *Server) llHandleShow(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	seer := s.lkSeer(ctx)
	if id := argString(req, "entry"); id != "" {
		e, l, err := s.llNamedEntry(ctx, req, id)
		if err != nil {
			return nil, err
		}
		j, err := seer.llEntryJSON(e)
		if err != nil {
			return nil, err
		}
		return s.llAnswer(ctx, seer, l, map[string]any{"entry": j})
	}
	target, err := s.llLock(ctx, req, "")
	if err != nil {
		return nil, err
	}
	if target.IsHost() {
		return nil, fmt.Errorf("%w: %s guards no refs", store.ErrRepoLockNoLanding, target.Title())
	}
	settled := argInt(req, "settled", llDefaultSettled)
	if settled < 0 || settled > core.MaxRepoLockBatch {
		return nil, fmt.Errorf("invalid settled %d: 0 to %d", settled, core.MaxRepoLockBatch)
	}
	es, err := store.RepoLockEntries(ctx, s.cfg.DB, target.ID, settled)
	if err != nil {
		return nil, err
	}
	entries, err := seer.llEntriesJSON(es)
	if err != nil {
		return nil, err
	}
	return s.llAnswer(ctx, seer, target, map[string]any{"entries": entries})
}
