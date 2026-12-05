package gardener

// Stale-task pass: an open, ready step nobody has touched in StaleTaskDays is
// proposed for settling. Tasks are created faster than they are closed, and a
// ready one nobody picks up for two months sits on every agent's ready queue
// as if it were wanted. The proposal drops it by default; it marks it done
// instead only on evidence the work landed: commits recorded on the task
// (store.RecordedCommits, present only while commits.record is on), or a
// commit subject in one of this machine's mapped repos that holds the task's
// id (gitread.ReflogHEAD reads subject lines only). The payload lists that
// evidence, and the owner judges it at the review gate.
//
// The world the proposal judged is pinned by the task's updated_at, which
// every status or claim write bumps (only a favorite flip does not): the key
// carries it, so a dismissal holds until the task is touched and goes stale
// again, and the apply refuses a task touched since (moot).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/gitread"
	"github.com/arctop/seamless/internal/store"
)

// staleTaskMaxPerRun caps how many stale_task proposals one pass raises,
// oldest first, so a backlog of hundreds reaches the owner a handful at a
// time (toolErrorMaxPerRun is the precedent).
const staleTaskMaxPerRun = 5

// A stale task's two settlements (payload "settle", result "to").
const (
	settleDrop = "drop"
	settleDone = "done"
)

// errWentMoot is what an apply returns when the world it re-checks inside its
// write moved since the proposal was raised -- a task claimed or touched
// between the moot check and the drop. Apply settles the proposal as moot
// instead of leaving it pending with an error.
type errWentMoot struct{ reason string }

func (e errWentMoot) Error() string { return e.reason }

// staleTaskKey is a stale task's proposal key: the task and the instant it
// was last touched. A touch mints a new key, so a dismissal answers this
// stretch of idleness, not the next one.
func staleTaskKey(t core.Task) string {
	return "stale_task:" + t.ID + ":" + strconv.FormatInt(t.UpdatedAt.Unix(), 10)
}

// idleDays is how long ago last was as of now, in whole days.
func idleDays(last, now time.Time) int { return int(now.Sub(last) / (24 * time.Hour)) }

// proposeStaleTasks proposes settling the ready steps nobody touched in
// StaleTaskDays, oldest first, at most staleTaskMaxPerRun a run. A step of a
// plan a pending settle_plan proposal covers is left to that proposal (the
// stalled-plan pass runs first), so one step is asked about once. 0 disables
// the pass.
func (s *Service) proposeStaleTasks(ctx context.Context, seen seenKeys) (int, error) {
	if s.cfg.StaleTaskDays <= 0 {
		return 0, nil
	}
	now := s.now().UTC()
	cutoff := now.Add(-time.Duration(s.cfg.StaleTaskDays) * 24 * time.Hour)
	tasks, err := store.StaleTasks(ctx, s.db, cutoff)
	if err != nil || len(tasks) == 0 {
		return 0, err
	}
	settling, err := s.plansBeingSettled(ctx)
	if err != nil {
		return 0, err
	}
	ev := newTaskEvidence(s)
	created := 0
	for _, t := range tasks {
		if t.PlanSlug != "" && settling[store.PlanRef{Project: t.ProjectSlug, Slug: t.PlanSlug}] {
			continue
		}
		key := staleTaskKey(t)
		if seen.blocked(key) {
			continue
		}
		found, err := ev.of(ctx, t)
		if err != nil {
			return created, err
		}
		days := idleDays(t.UpdatedAt, now)
		payload := map[string]any{
			"id": t.ID, "title": t.Title, "project": t.ProjectSlug,
			"settle":     settleDrop,
			"updated_at": core.FormatTime(t.UpdatedAt),
			"created_at": core.FormatTime(t.CreatedAt),
			"idle_days":  days,
			"reason":     fmt.Sprintf("open and ready, untouched for %dd", days),
		}
		if t.PlanSlug != "" {
			// Not "plan": the console groups a request's batch by that key.
			payload["plan_slug"] = t.PlanSlug
		}
		if found.landed() {
			payload["settle"] = settleDone
			payload["reason"] = fmt.Sprintf("open and ready, untouched for %dd, but %d commit(s) name it", days, found.count())
			found.into(payload)
		}
		if _, err := s.createProposal(ctx, store.ProposalStaleTask, key, payload, seen); err != nil {
			return created, err
		}
		created++
		if created == staleTaskMaxPerRun {
			break
		}
	}
	return created, nil
}

// plansBeingSettled names the plans a pending settle_plan proposal covers,
// the ones this run raised included.
func (s *Service) plansBeingSettled(ctx context.Context) (map[store.PlanRef]bool, error) {
	pending, err := store.PendingProposals(ctx, s.db, store.ProposalSettlePlan)
	if err != nil {
		return nil, err
	}
	out := map[store.PlanRef]bool{}
	for _, p := range pending {
		out[store.PlanRef{Project: payloadString(p.Payload, "project"), Slug: payloadString(p.Payload, "slug")}] = true
	}
	return out, nil
}

// taskEvidence gathers the evidence that a stale task's work landed, reading
// each mapped repo's reflog at most once a run.
type taskEvidence struct {
	s       *Service
	roots   map[string][]string // project -> this machine's mapped repo roots, loaded on first use
	reflogs map[string][]gitread.ReflogEntry
}

func newTaskEvidence(s *Service) *taskEvidence {
	return &taskEvidence{s: s, reflogs: map[string][]gitread.ReflogEntry{}}
}

// landedEvidence is what says one task's work landed: the commits recorded on
// it, and the commits in a mapped repo whose subject names it.
type landedEvidence struct {
	recorded []string // recorded commit ids, oldest record first
	repo     string   // the repo the reflog matches came from
	commits  []string // "sha subject" lines, capped at maxShipCommits
	matched  int      // every matching commit, past the cap too
	distinct int      // the commits both sources name, each once
}

func (e landedEvidence) landed() bool { return e.distinct > 0 }

// count is how many distinct commits the evidence names: a recorded commit
// the reflog also names is one commit, not two.
func (e landedEvidence) count() int { return e.distinct }

// into writes the evidence into a proposal payload.
func (e landedEvidence) into(payload map[string]any) {
	if len(e.recorded) > 0 {
		shown := make([]string, 0, min(len(e.recorded), maxShipCommits))
		for _, c := range e.recorded[:min(len(e.recorded), maxShipCommits)] {
			shown = append(shown, shortHash(c))
		}
		payload["recorded_commits"] = shown
		payload["recorded_count"] = len(e.recorded)
	}
	if e.matched > 0 {
		payload["repo"] = e.repo
		payload["commits"] = e.commits
		payload["matched_count"] = e.matched
	}
}

// of reads the evidence for one task. Best-effort on the repo side, as the
// stale-plan pass's ship evidence is: no mapping on this machine, no repo on
// disk or no reflog is no evidence, never an error.
func (e *taskEvidence) of(ctx context.Context, t core.Task) (landedEvidence, error) {
	var out landedEvidence
	recorded, err := store.RecordedCommits(ctx, e.s.db, store.CommitOwnerTask, []string{t.ID})
	if err != nil {
		return out, err
	}
	out.recorded = recorded[t.ID]
	if e.roots == nil {
		// Only THIS machine's mappings: a remote device's repo path either is
		// not here, or is a different repository at the same path.
		if e.roots, err = store.RepoRootsForProject(ctx, e.s.db, e.s.cfg.LocalHost); err != nil {
			return out, err
		}
	}
	roots := append([]string(nil), e.roots[t.ProjectSlug]...)
	sort.Strings(roots)
	id := strings.ToUpper(t.ID)
	out.distinct = len(out.recorded)
	for _, root := range roots {
		entries, ok := e.reflogs[root]
		if !ok {
			if _, err := os.Lstat(root); err == nil {
				entries = gitread.ReflogHEAD(root)
			}
			e.reflogs[root] = entries
		}
		seenCommit := map[string]struct{}{}
		for _, entry := range entries {
			if !landedCommit(entry.Message) || !strings.Contains(strings.ToUpper(entry.Message), id) {
				continue
			}
			if _, dup := seenCommit[entry.New]; dup {
				continue // a reset or checkout revisiting the same commit
			}
			seenCommit[entry.New] = struct{}{}
			out.matched++
			if len(out.commits) < maxShipCommits {
				out.commits = append(out.commits, shortHash(entry.New)+" "+entry.Message)
			}
			if !recordedAs(out.recorded, entry.New) {
				out.distinct++
			}
		}
		if out.matched > 0 {
			out.repo = root
			break
		}
	}
	return out, nil
}

// recordedAs reports whether a full commit hash is among the recorded ids,
// which may be abbreviated.
func recordedAs(recorded []string, full string) bool {
	full = strings.ToLower(full)
	for _, r := range recorded {
		if r = strings.ToLower(r); r != "" && strings.HasPrefix(full, r) {
			return true
		}
	}
	return false
}

// applyStaleTask settles the task as proposed: dropped, or done when the
// proposal carried evidence. The task must still be the one the proposal
// judged -- open, unclaimed, untouched -- or the proposal is moot.
func (s *Service) applyStaleTask(ctx context.Context, p store.Proposal, now time.Time) (map[string]any, error) {
	to := core.TaskDropped
	verb := "Dropped by the gardener"
	if payloadString(p.Payload, "settle") == settleDone {
		to, verb = core.TaskDone, "Marked done by the gardener"
	}
	id := payloadString(p.Payload, "id")
	touched := payloadString(p.Payload, "updated_at")
	line := fmt.Sprintf("%s (proposal %s): it sat open and ready, untouched since %s.", verb, p.ID, dayOf(touched))
	t, err := s.settleTask(ctx, p, id, core.TaskOpen, touched, to, line, now)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": t.ID, "title": t.Title, "project": t.ProjectSlug, "to": string(to)}, nil
}

// undoStaleTask reopens the task when it still has the status the apply gave
// it; one moved on since stays as it is, and the undo says why.
func (s *Service) undoStaleTask(ctx context.Context, p store.Proposal, now time.Time) error {
	to := core.TaskStatus(payloadString(p.Result, "to"))
	if to != core.TaskDropped && to != core.TaskDone {
		return errors.New("this settlement recorded no status to take back -- reopen the task by hand")
	}
	id := payloadString(p.Result, "id")
	t, err := store.TaskByID(ctx, s.db, id)
	if err != nil {
		return err
	}
	if t.Status != to {
		return fmt.Errorf("task %q is now %s, not the %s this proposal set", t.Title, t.Status, to)
	}
	return s.reopenTask(ctx, p, t, now)
}

// settleTask closes one task as a proposal's apply, re-checking under the
// task's own update that it is still the task the proposal judged: status as
// recorded, no live claim, updated_at unchanged. A task that moved on is moot
// (errWentMoot), and so is one a live claim took between the check and the
// write (the store's holder lock). The close appends one body line and
// records the task.transition by the gardener, with no session: a gardener
// close attributes no session to a plan (plan-token-attribution-contract).
func (s *Service) settleTask(ctx context.Context, p store.Proposal, id string, wantStatus core.TaskStatus, touched string,
	to core.TaskStatus, line string, now time.Time,
) (core.Task, error) {
	t, err := store.TaskByID(ctx, s.db, id)
	if errors.Is(err, store.ErrTaskNotFound) {
		return core.Task{}, errWentMoot{"the task no longer exists"}
	}
	if err != nil {
		return core.Task{}, err
	}
	if why := taskMovedOn(t, wantStatus, touched, now); why != "" {
		return core.Task{}, errWentMoot{why}
	}
	res, err := store.UpdateTaskDetailed(ctx, s.db, id, store.TaskPatch{Status: &to, AppendBody: &line}, ByGardener, now)
	switch {
	case errors.Is(err, store.ErrTaskClaimConflict):
		return core.Task{}, errWentMoot{fmt.Sprintf("task %q was claimed since this was proposed", t.Title)}
	case err != nil:
		return core.Task{}, err
	}
	s.recordTransition(ctx, res.Task, res.From, p.Kind, "settled")
	return res.Task, nil
}

// reopenTask is settleTask's inverse for an undo: back to open, with one body
// line naming the proposal, and its task.transition.
func (s *Service) reopenTask(ctx context.Context, p store.Proposal, t core.Task, now time.Time) error {
	open := core.TaskOpen
	line := fmt.Sprintf("Reopened: the gardener's proposal %s was undone.", p.ID)
	res, err := store.UpdateTaskDetailed(ctx, s.db, t.ID, store.TaskPatch{Status: &open, AppendBody: &line}, undoActor, now)
	if err != nil {
		return err
	}
	s.recordTransition(ctx, res.Task, res.From, p.Kind, "restored")
	return nil
}

// recordTransition records a gardener's task.transition: from, to, by
// gardener, and which proposal kind settled or restored it (how). The
// recorder mints plan.shipped from a done that closes a plan's last step, as
// for any other close; a drop never mints it.
func (s *Service) recordTransition(ctx context.Context, t core.Task, from core.TaskStatus, kind, how string) {
	if s.events == nil {
		return
	}
	if _, err := s.events.Record(ctx, core.Event{
		Kind: core.EventTaskTransition, ProjectSlug: t.ProjectSlug, ItemID: t.ID,
		Payload: map[string]any{"to": string(t.Status), "from": string(from), "by": ByGardener, how: kind},
	}); err != nil {
		s.logger.Warn("gardener: record task event", "task", t.ID, "error", err)
	}
}

// taskMovedOn says why a task is no longer the one a proposal judged, or ""
// when it still is: the status it had, no live claim, and the updated_at it
// had (every status or claim write bumps it; a favorite flip does not, so a
// star is asked about on its own).
func taskMovedOn(t core.Task, wantStatus core.TaskStatus, touched string, now time.Time) string {
	switch {
	case t.Status != wantStatus:
		return fmt.Sprintf("task %q is %s now", t.Title, t.Status)
	case t.ClaimLive(now):
		return fmt.Sprintf("task %q was claimed since this was proposed", t.Title)
	case core.FormatTime(t.UpdatedAt) != touched:
		return fmt.Sprintf("task %q was touched since this was proposed", t.Title)
	case t.Favorite:
		return fmt.Sprintf("task %q was starred since this was proposed", t.Title)
	}
	return ""
}

// staleTaskMoot is the stale_task share of mootReason.
func (s *Service) staleTaskMoot(ctx context.Context, p store.Proposal) (string, error) {
	t, err := store.TaskByID(ctx, s.db, payloadString(p.Payload, "id"))
	if errors.Is(err, store.ErrTaskNotFound) {
		return "the task no longer exists", nil
	}
	if err != nil {
		return "", err
	}
	return taskMovedOn(t, core.TaskOpen, payloadString(p.Payload, "updated_at"), s.now().UTC()), nil
}

// dayOf renders a canonical timestamp as its UTC date, "" kept as "an unknown
// day" so a body line never reads "since ."
func dayOf(ts string) string {
	at, err := core.ParseTime(ts)
	if err != nil || at.IsZero() {
		return "an unknown day"
	}
	return at.UTC().Format("2006-01-02")
}
