package console

// A task's own page (itempage.go has the frame every item page shares).

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/validate"
)

// --- tasks ------------------------------------------------------------------

// taskItem is a task's own page: the detail the reader shows (its actions
// returning to this page), and its plan as a mini card.
type taskItem struct {
	*taskDetail
	Plan *itemPlanCard
	// Approval is a proposed task's approval panel (proposals.go), nil for
	// every other task.
	Approval *proposalsPanel
	// Suggest is the Gardener's waiting suggestion about the task
	// (suggest.go), decided here; nil for none.
	Suggest *suggestion
}

// taskItemPage answers a task's own URL in HTML: the item page, its place in
// the Tasks list the URL names (q; listed when it names one), else in its
// plan's steps, else in its project's tasks.
func (s *Service) taskItemPage(w http.ResponseWriter, r *http.Request, t core.Task, d taskDetail, q taskQuery) {
	ctx := r.Context()
	now := time.Now().UTC()
	listed := q.QS() != ""
	d.Next = q.listNext(d.ID)
	self := "/console/tasks/" + d.ID + q.QS()
	page := &itemPage{
		Kind: "task", ID: d.ID, Title: taskPageTitle(t),
		Star: itemStar{Action: "/console/favorites/task/" + d.ID, Next: self, On: d.Favorite, Noun: "task"},
	}
	item := &taskItem{taskDetail: &d}
	if !core.TaskStatus(d.Status).Closed() { // a closed task is settled, whatever was suggested before
		item.Suggest = s.suggestionsFor(ctx, []string{d.ID})[d.ID].At(self)
	}
	if t.PlanSlug != "" {
		card, err := s.taskPlanCard(ctx, t, now)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		item.Plan = card
	}
	lockedBlocked, err := s.lockedBlockedIDs(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if listed {
		place, found, err := store.TaskPlace(ctx, s.db(ctx), q.placeList(now, lockedBlocked), now, d.ID)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if found {
			page.Place = placeOf(place, func(n int) string { return taskListWords(q, n) }, "/console/tasks", q.QS())
		} else {
			listed = false
		}
	}
	switch {
	case page.Place != nil:
	case item.Plan != nil && item.Plan.current >= 0:
		page.Place = item.Plan.place()
	case t.PlanSlug == "":
		// The task's project's list, as its way back names it.
		project := taskQuery{Project: scopeParam(t.ProjectSlug), Sort: taskSortOldest, Page: 1}
		place, found, err := store.TaskPlace(ctx, s.db(ctx), project.placeList(now, lockedBlocked), now, d.ID)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if found {
			words := func(n int) string {
				return nounOf(n, "task", "tasks") + scopeWords(t.ProjectSlug, true, "in the global scope")
			}
			page.Place = placeOf(place, words, "/console/tasks", "")
		}
	}

	project := scopeParam(t.ProjectSlug)
	tasksHere := "/console/tasks?project=" + url.QueryEscape(project)
	switch {
	case listed:
		page.Back = frameLink{Label: taskListBack(q), Href: q.href("/console/tasks")}
	case t.PlanSlug != "":
		page.Back = frameLink{Label: "plan:" + t.PlanSlug, Href: planHref(t.ProjectSlug, t.PlanSlug), Mono: true}
	case t.ProjectSlug == "":
		page.Back = frameLink{Label: "Tasks in the global scope", Href: tasksHere}
	default:
		page.Back = frameLink{Label: t.ProjectSlug + "’s tasks", Href: tasksHere}
	}
	if t.PlanSlug != "" {
		page.Crumbs = []frameLink{
			s.projectCrumb(ctx, t.ProjectSlug, tasksHere, "global"),
			{Label: "Plans", Href: "/console/plans?project=" + url.QueryEscape(project)},
			{Label: "plan:" + t.PlanSlug, Href: planHref(t.ProjectSlug, t.PlanSlug), Mono: true},
		}
	} else {
		page.Crumbs = []frameLink{s.projectCrumb(ctx, t.ProjectSlug, tasksHere, "global"), {Label: "Tasks", Href: tasksHere}}
	}
	if t.Approval.Proposed() && !t.Status.Closed() {
		var err error
		if item.Approval, err = s.proposalsPanelFor(r, []core.Task{t}, self+"#proposals"); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	page.Task = item
	s.render(w, r, "tasks", pageData{Title: taskPageTitle(t), Active: "tasks", Data: tasksData{Item: page}})
}

// taskListWords names a Tasks list of n: "tasks in example-ops", "steps of
// plan:x matching "y"".
func taskListWords(q taskQuery, n int) string {
	var b strings.Builder
	switch {
	case q.Plan != "":
		b.WriteString(nounOf(n, "step", "steps") + " of plan:" + q.Plan)
	case q.Steps:
		b.WriteString(nounOf(n, "task and step", "tasks and steps"))
	default:
		b.WriteString(nounOf(n, "task", "tasks"))
	}
	switch q.Project {
	case "":
	case validate.GlobalProject:
		b.WriteString(" in the global scope")
	default:
		b.WriteString(" in " + q.Project)
	}
	b.WriteString(queryWords(q.Q))
	return b.String()
}

// taskListBack is the way back to the Tasks list q names.
func taskListBack(q taskQuery) string {
	switch {
	case q.Plan != "":
		return "Steps of plan:" + q.Plan
	case q.Project == validate.GlobalProject:
		return "Tasks in the global scope"
	case q.Project != "":
		return q.Project + "’s tasks"
	default:
		return "Tasks"
	}
}

// taskPlanCard reads t's plan for its mini card, through the request's
// handle: the plan's steps in its project worded as the plan card words them
// (planStep), the head's counts, and the narrative note's title.
func (s *Service) taskPlanCard(ctx context.Context, t core.Task, now time.Time) (*itemPlanCard, error) {
	db := s.db(ctx)
	// The plan's graph read brings the blockers outside the plan too, so
	// wording a step never reads one by itself.
	graphs, err := s.planGraphOf(ctx, t.ProjectSlug, t.PlanSlug)
	if err != nil {
		return nil, err
	}
	steps := graphs.read(t.ProjectSlug, t.PlanSlug).steps
	card := &itemPlanCard{Slug: t.PlanSlug, Title: t.PlanSlug, Href: planHref(t.ProjectSlug, t.PlanSlug), current: -1}
	primary, _, ok, err := plans.CompositionIn(ctx, db, t.ProjectSlug, t.PlanSlug)
	if err != nil {
		return nil, err
	}
	if ok && strings.TrimSpace(primary.Title) != "" {
		card.Title = primary.Title
	}
	pc := planPageCtx(steps, graphs.cache, graphs.lockedBy, &planInputs{namer: s.sessionNamer(ctx), now: now}, card.Href)
	rows := make([]planStepVM, 0, len(steps))
	inFlight := 0
	for _, st := range steps {
		row := s.planStep(ctx, st, pc)
		rows = append(rows, row)
		switch {
		case st.Status.Closed():
			card.Done++
		case st.Status == core.TaskInProgress:
			inFlight++
		}
	}
	card.Total = len(rows)
	card.DonePct, card.DoingPct = percent(card.Done, card.Total), percent(inFlight, card.Total)
	card.Counts = planCounts(rows)
	// The plan as it went: its closed steps in the order they closed, then
	// the unfinished ones in the plan card's dependency order (groupSteps).
	live, done := groupSteps(rows)
	slices.Reverse(done)
	for _, st := range slices.Concat(done, live) {
		if st.ID == t.ID {
			card.current = len(card.Steps)
		}
		card.Steps = append(card.Steps, itemPlanStep{ID: st.ID, Title: st.Title, Word: st.Word, Current: st.ID == t.ID})
	}
	return card, nil
}
