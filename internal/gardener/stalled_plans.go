package gardener

// Stalled-plan pass: a composed plan nothing moved in for StalledPlanDays is
// proposed for settling (settle_plan). Two shapes qualify:
//
//   - stalled: unfinished steps, none held by a live claim, none waiting on
//     people (store.PlanWaitsOnPeople), none starred, and no step touched for
//     longer than the threshold (store.PlanStalled, the rule the console's
//     plan boards share with their own 7-day threshold). Applying drops each
//     open step, one transition each; a drop never mints plan.shipped.
//   - empty: a narrative note and no steps anywhere, and no note of the
//     composition updated inside the threshold. Applying tags the narrative
//     plan-status:abandoned, which takes the plan off the active board.
//
// A captured Claude Code plan still awaiting approval is the stale-plan
// pass's (abandon_plan, ship_plan, merge_plans), so neither shape takes one.
// The key pins the plan's last activity: any step or note touched since mints
// a new key, so a dismissal holds until the plan moves and stalls again, and
// the apply refuses a plan that moved (moot).

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
)

// stalledPlanMaxPerRun caps how many settle_plan proposals one pass raises,
// the longest idle first.
const stalledPlanMaxPerRun = 3

// The two plans a settle_plan proposal settles (payload "variant").
const (
	variantStalled = "stalled"
	variantEmpty   = "empty"
)

// planCandidate is one plan the pass would propose settling.
type planCandidate struct {
	key     string
	last    time.Time
	payload map[string]any
}

// settlePlanKey is a plan's proposal key: the plan and its last activity.
func settlePlanKey(project, slug string, last time.Time) string {
	return "settle_plan:" + project + ":" + slug + ":" + strconv.FormatInt(last.Unix(), 10)
}

// proposeStalledPlans proposes settling the stalled and the empty composed
// plans, longest idle first, at most stalledPlanMaxPerRun a run. 0 disables
// the pass.
func (s *Service) proposeStalledPlans(ctx context.Context, seen seenKeys) (int, error) {
	if s.cfg.StalledPlanDays <= 0 {
		return 0, nil
	}
	now := s.now().UTC()
	after := time.Duration(s.cfg.StalledPlanDays) * 24 * time.Hour
	stalled, err := s.stalledPlans(ctx, now, after)
	if err != nil {
		return 0, err
	}
	empty, err := s.emptyPlans(ctx, now, after)
	if err != nil {
		return 0, err
	}
	all := append(stalled, empty...)
	sort.SliceStable(all, func(i, j int) bool {
		if !all[i].last.Equal(all[j].last) {
			return all[i].last.Before(all[j].last)
		}
		return all[i].key < all[j].key
	})
	created := 0
	for _, c := range all {
		if seen.blocked(c.key) {
			continue
		}
		if _, err := s.createProposal(ctx, store.ProposalSettlePlan, c.key, c.payload, seen); err != nil {
			return created, err
		}
		created++
		if created == stalledPlanMaxPerRun {
			break
		}
	}
	return created, nil
}

// stalledPlans finds the stalled composed plans as of now.
func (s *Service) stalledPlans(ctx context.Context, now time.Time, after time.Duration) ([]planCandidate, error) {
	rollups, err := store.AllPlanRollups(ctx, s.db)
	if err != nil {
		return nil, err
	}
	var out []planCandidate
	for _, r := range rollups {
		// The rollup alone rules most plans out: nothing open, a gate open,
		// or something moved inside the threshold.
		if stalled, _ := store.PlanStalled(r.LastActivity, now, r.Total-r.Done, 0, after); !stalled || r.GatesOpen > 0 {
			continue
		}
		open, _, why, err := s.openSteps(ctx, r.Project, r.Slug, now, after)
		if err != nil {
			return nil, err
		}
		if why != "" {
			continue
		}
		primary, hasNote, err := s.planNarrative(ctx, r.Project, r.Slug)
		if err != nil {
			return nil, err
		}
		if hasNote && awaitingApproval(primary) {
			continue // the stale-plan pass's
		}
		title := r.Slug
		if hasNote {
			title = primary.Title
		}
		days := idleDays(r.LastActivity, now)
		steps := make([]map[string]any, 0, len(open))
		for _, t := range open {
			steps = append(steps, map[string]any{
				"id": t.ID, "title": t.Title, "status": string(t.Status), "updated_at": core.FormatTime(t.UpdatedAt),
			})
		}
		payload := map[string]any{
			"variant": variantStalled, "project": r.Project, "slug": r.Slug, "title": title,
			"done": r.Done, "total": r.Total, "steps": steps,
			"last_activity": core.FormatTime(r.LastActivity), "idle_days": days,
			"reason": fmt.Sprintf("%d of %d steps closed and %d open, none claimed or waiting on people, nothing moved in %dd",
				r.Done, r.Total, len(open), days),
		}
		if hasNote {
			payload["note"] = primary.ID
		}
		out = append(out, planCandidate{key: settlePlanKey(r.Project, r.Slug, r.LastActivity), last: r.LastActivity, payload: payload})
	}
	return out, nil
}

// openSteps reads a plan's unfinished steps, oldest created first, and its
// last activity (the newest updated_at across every step, closed ones too:
// PlanRollup.LastActivity), and says why the plan is not stalled as of now
// ("" when it is): no step is open, a live claim holds one, one is starred (a
// star says someone still wants it, as for one stale task), something moved
// inside the threshold, or a step waits on people.
func (s *Service) openSteps(ctx context.Context, project, slug string, now time.Time, after time.Duration) ([]core.Task, time.Time, string, error) {
	steps, err := store.ListTasksForPlan(ctx, s.db, project, "", slug)
	if err != nil {
		return nil, time.Time{}, "", err
	}
	var (
		open    []core.Task
		held    int
		starred bool
		last    time.Time
	)
	for _, t := range steps {
		if t.UpdatedAt.After(last) {
			last = t.UpdatedAt
		}
		if t.Status.Closed() {
			continue
		}
		if t.ClaimLive(now) {
			held++
		}
		starred = starred || t.Favorite
		open = append(open, t)
	}
	switch stalled, _ := store.PlanStalled(last, now, len(open), held, after); {
	case len(open) == 0:
		return nil, last, "no step is open", nil
	case held > 0:
		return nil, last, "a step is claimed", nil
	case starred:
		return nil, last, "a step is starred", nil
	case !stalled:
		return nil, last, "something in it moved", nil
	}
	waits, err := store.PlanWaitsOnPeople(ctx, s.db, project, slug)
	if err != nil {
		return nil, last, "", err
	}
	if waits {
		return nil, last, "a step waits on people", nil
	}
	slices.Reverse(open) // ListTasksForPlan reads newest created first
	return open, last, "", nil
}

// emptyPlans finds the composed plans with a narrative and no steps, idle
// past the threshold as of now.
func (s *Service) emptyPlans(ctx context.Context, now time.Time, after time.Duration) ([]planCandidate, error) {
	notes, err := store.NotesByTagPrefix(ctx, s.db, "", plans.SlugTagPrefix())
	if err != nil {
		return nil, err
	}
	groups := map[store.PlanRef]bool{}
	var refs []store.PlanRef
	for _, n := range notes {
		ref := store.PlanRef{Project: n.Project, Slug: plans.SlugFromTags(n.Tags)}
		if ref.Slug == "" || groups[ref] {
			continue
		}
		groups[ref] = true
		refs = append(refs, ref)
	}
	var out []planCandidate
	for _, ref := range refs {
		c, ok, err := s.emptyPlan(ctx, ref, now, after)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, c)
		}
	}
	return out, nil
}

// emptyPlan judges one composition as an empty plan.
func (s *Service) emptyPlan(ctx context.Context, ref store.PlanRef, now time.Time, after time.Duration) (planCandidate, bool, error) {
	st, err := s.compositionState(ctx, ref)
	if err != nil || !st.ok || st.why != "" {
		return planCandidate{}, false, err
	}
	if now.Sub(st.last) <= after {
		return planCandidate{}, false, nil // a note of it changed inside the threshold
	}
	days := idleDays(st.last, now)
	payload := map[string]any{
		"variant": variantEmpty, "project": ref.Project, "slug": ref.Slug, "title": st.primary.Title,
		"note": st.primary.ID, "note_slug": st.primary.Slug, "plan_status": plans.StatusFromTags(st.primary.Tags),
		"notes": st.notes, "done": 0, "total": 0,
		"last_activity": core.FormatTime(st.last), "idle_days": days,
		"reason": fmt.Sprintf("a plan note and no steps, no note of the plan updated in %dd", days),
	}
	return planCandidate{key: settlePlanKey(ref.Project, ref.Slug, st.last), last: st.last, payload: payload}, true, nil
}

// compositionState is what the empty-plan rule reads of one composition:
// its narrative (ok false when it has none: agent caches alone), how many
// notes it has, the newest Updated among them, and why it is not an empty
// plan ("" when it is): a captured plan is in it, the narrative is already
// settled, or the slug has steps (in any project: a narrative whose steps sit
// in another project is not one nothing came of).
type compositionState struct {
	primary core.Note
	ok      bool
	notes   int
	last    time.Time
	why     string
}

func (s *Service) compositionState(ctx context.Context, ref store.PlanRef) (compositionState, error) {
	primary, others, ok, err := plans.CompositionIn(ctx, s.db, ref.Project, ref.Slug)
	if err != nil || !ok {
		return compositionState{}, err
	}
	st := compositionState{primary: primary, ok: true, notes: 1 + len(others), last: primary.Updated}
	for _, n := range others {
		if n.Updated.After(st.last) {
			st.last = n.Updated
		}
	}
	switch {
	case slices.Contains(primary.Tags, plans.TagPlan):
		st.why = "it is a captured plan"
	case settledStatus(plans.StatusFromTags(primary.Tags)):
		st.why = "its plan note is settled"
	default:
		steps, err := store.PlanStepProjects(ctx, s.db, ref.Slug)
		if err != nil {
			return compositionState{}, err
		}
		if len(steps) > 0 {
			st.why = "it has steps"
		}
	}
	return st, nil
}

// planNarrative is a plan's narrative note in its own project, if it has one.
func (s *Service) planNarrative(ctx context.Context, project, slug string) (core.Note, bool, error) {
	primary, _, ok, err := plans.CompositionIn(ctx, s.db, project, slug)
	return primary, ok, err
}

// awaitingApproval reports whether a plan's narrative is a capture nobody
// approved yet: the stale-plan pass's to settle.
func awaitingApproval(n core.Note) bool {
	if !slices.Contains(n.Tags, plans.TagPlan) {
		return false
	}
	switch plans.StatusFromTags(n.Tags) {
	case plans.StatusDraft, plans.StatusPresented:
		return true
	}
	return false
}

// settledStatus reports whether a plan status is terminal.
func settledStatus(status string) bool {
	switch status {
	case plans.StatusAbandoned, plans.StatusShipped, plans.StatusMerged:
		return true
	}
	return false
}

// applySettlePlanProposal settles the plan as proposed: a stalled plan's open
// steps dropped, an empty plan's narrative tagged abandoned.
func (s *Service) applySettlePlanProposal(ctx context.Context, p store.Proposal, now time.Time) (map[string]any, error) {
	if payloadString(p.Payload, "variant") == variantEmpty {
		return s.applyEmptyPlan(ctx, p, now)
	}
	return s.applyStalledPlan(ctx, p, now)
}

// applyStalledPlan drops each open step the proposal listed, as a stale
// task's apply drops one: each must still be the step the proposal judged.
// A step that moved on makes the whole proposal moot, and the steps this
// apply already dropped are reopened first, so a refused apply leaves the
// plan as it found it.
func (s *Service) applyStalledPlan(ctx context.Context, p store.Proposal, now time.Time) (map[string]any, error) {
	slug, project := payloadString(p.Payload, "slug"), payloadString(p.Payload, "project")
	steps := payloadObjects(p.Payload, "steps")
	if len(steps) == 0 {
		return nil, errors.New("settle_plan proposal lists no steps to drop")
	}
	var dropped []core.Task
	for _, st := range steps {
		id, touched := payloadString(st, "id"), payloadString(st, "updated_at")
		line := fmt.Sprintf("Dropped by the gardener with plan %s (proposal %s): nothing in the plan moved since %s.",
			slug, p.ID, dayOf(payloadString(p.Payload, "last_activity")))
		t, err := s.settleTask(ctx, p, id, core.TaskStatus(payloadString(st, "status")), touched, core.TaskDropped, line, now)
		if err != nil {
			for _, d := range dropped {
				if rerr := s.reopenTask(ctx, p, d, now); rerr != nil {
					s.logger.Warn("gardener: reopen a step after a refused plan settlement", "task", d.ID, "error", rerr)
				}
			}
			return nil, err
		}
		dropped = append(dropped, t)
	}
	ids := make([]string, 0, len(dropped))
	for _, t := range dropped {
		ids = append(ids, t.ID)
	}
	return map[string]any{"variant": variantStalled, "project": project, "slug": slug, "dropped": ids}, nil
}

// applyEmptyPlan tags the narrative note plan-status:abandoned, under the
// note's lock, with the composition re-read inside it: a plan that gained a
// step, a capture or a settled status since is moot.
func (s *Service) applyEmptyPlan(ctx context.Context, p store.Proposal, now time.Time) (map[string]any, error) {
	project, slug := payloadString(p.Payload, "project"), payloadString(p.Payload, "slug")
	id := payloadString(p.Payload, "note")
	idx, ok, err := store.NoteByID(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errWentMoot{"the plan note no longer exists"}
	}
	prior := payloadString(p.Payload, "plan_status")
	written, err := s.files.MutateNote(ctx, idx.FilePath, func(ctx context.Context, note core.Note) (core.Note, error) {
		if why, err := s.emptyPlanMovedOn(ctx, p, note); err != nil || why != "" {
			if err == nil {
				err = errWentMoot{why}
			}
			return core.Note{}, err
		}
		note.Tags = plans.SetStatusTag(note.Tags, plans.StatusAbandoned)
		note.Updated = now
		return note, nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"variant": variantEmpty, "project": project, "slug": slug,
		"note": written.ID, "prior_status": prior, "abandoned": written.Slug,
	}, nil
}

// emptyPlanMovedOn says why an empty-plan proposal no longer stands, or "":
// the note is the plan's narrative still, with the status the proposal saw,
// and the composition is still an empty plan nothing touched since.
func (s *Service) emptyPlanMovedOn(ctx context.Context, p store.Proposal, note core.Note) (string, error) {
	ref := store.PlanRef{Project: payloadString(p.Payload, "project"), Slug: payloadString(p.Payload, "slug")}
	if note.Project != ref.Project || plans.SlugFromTags(note.Tags) != ref.Slug {
		return "the plan note left the plan", nil
	}
	if status := plans.StatusFromTags(note.Tags); status != payloadString(p.Payload, "plan_status") {
		return fmt.Sprintf("the plan note is %s now", statusWord(status)), nil
	}
	st, err := s.compositionState(ctx, ref)
	if err != nil {
		return "", err
	}
	switch {
	case !st.ok || st.primary.ID != note.ID:
		return "the plan has another narrative now", nil
	case st.why != "":
		return "the plan changed: " + st.why, nil
	case core.FormatTime(st.last) != payloadString(p.Payload, "last_activity"):
		return "a note of the plan was updated since this was proposed", nil
	}
	return "", nil
}

// statusWord names a plan status in a sentence, none as "unmarked".
func statusWord(status string) string {
	if status == "" {
		return "unmarked"
	}
	return status
}

// settlePlanMoot is the settle_plan share of mootReason.
func (s *Service) settlePlanMoot(ctx context.Context, p store.Proposal) (string, error) {
	if payloadString(p.Payload, "variant") == variantEmpty {
		idx, ok, err := store.NoteByID(ctx, s.db, payloadString(p.Payload, "note"))
		if err != nil {
			return "", err
		}
		if !ok {
			return "the plan note no longer exists", nil
		}
		return s.emptyPlanMovedOn(ctx, p, idx)
	}
	return s.stalledPlanMovedOn(ctx, p)
}

// stalledPlanMovedOn says why a stalled-plan proposal no longer stands, or "":
// the plan's unfinished steps are the ones it listed, and the plan is still
// stalled with the same last activity.
func (s *Service) stalledPlanMovedOn(ctx context.Context, p store.Proposal) (string, error) {
	project, slug := payloadString(p.Payload, "project"), payloadString(p.Payload, "slug")
	// No threshold here: the proposal already judged the plan idle, and any
	// move since shows as a new last activity below.
	open, last, why, err := s.openSteps(ctx, project, slug, s.now().UTC(), 0)
	if err != nil {
		return "", err
	}
	if why != "" {
		return "the plan changed: " + why, nil
	}
	if core.FormatTime(last) != payloadString(p.Payload, "last_activity") {
		return "something in the plan moved since this was proposed", nil
	}
	listed := map[string]bool{}
	for _, st := range payloadObjects(p.Payload, "steps") {
		listed[payloadString(st, "id")] = true
	}
	if len(open) != len(listed) {
		return "the plan's open steps changed since this was proposed", nil
	}
	for _, t := range open {
		if !listed[t.ID] {
			return "the plan's open steps changed since this was proposed", nil
		}
	}
	return "", nil
}

// undoSettlePlanProposal takes a plan settlement back: the steps the apply
// dropped that are still dropped reopen, or the narrative's prior status is
// restored. An undo that would restore nothing is refused.
func (s *Service) undoSettlePlanProposal(ctx context.Context, p store.Proposal, now time.Time) error {
	if payloadString(p.Result, "variant") == variantEmpty {
		return s.undoEmptyPlan(ctx, p, now)
	}
	var still []core.Task
	for _, id := range payloadStrings(p.Result, "dropped") {
		t, err := store.TaskByID(ctx, s.db, id)
		if errors.Is(err, store.ErrTaskNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if t.Status == core.TaskDropped {
			still = append(still, t)
		}
	}
	if len(still) == 0 {
		return errors.New("none of the steps this settlement dropped is still dropped -- nothing to reopen")
	}
	for _, t := range still {
		if err := s.reopenTask(ctx, p, t, now); err != nil {
			return err
		}
	}
	return nil
}

// undoEmptyPlan restores the narrative's prior status when it still carries
// the abandoned tag the apply set.
func (s *Service) undoEmptyPlan(ctx context.Context, p store.Proposal, now time.Time) error {
	id := payloadString(p.Result, "note")
	idx, ok, err := store.NoteByID(ctx, s.db, id)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("the plan note no longer exists")
	}
	prior := payloadString(p.Result, "prior_status")
	_, err = s.files.MutateNote(ctx, idx.FilePath, func(_ context.Context, note core.Note) (core.Note, error) {
		if current := plans.StatusFromTags(note.Tags); current != plans.StatusAbandoned {
			return core.Note{}, fmt.Errorf("plan %q is now %s, not the abandoned this proposal set", note.Slug, statusWord(current))
		}
		if prior == "" {
			note.Tags = withoutPlanStatus(note.Tags)
		} else {
			note.Tags = plans.SetStatusTag(note.Tags, prior)
		}
		note.Updated = now
		return note, nil
	})
	return err
}

// withoutPlanStatus is tags with no plan-status:<v> tag. SetStatusTag strips
// every one and appends the new one last, so dropping that last tag leaves the
// rest in their order, and the prefix stays the plans package's to spell.
func withoutPlanStatus(tags []string) []string {
	out := plans.SetStatusTag(tags, "")
	return out[:len(out)-1]
}
