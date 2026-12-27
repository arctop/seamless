package console

// The graph pass on the console (plan:console-next, step P1). A plan's card,
// its page and its JSON read one computation over the plan's dependency
// edges (internal/plans/graph.go) instead of one edge at a time: what a gate
// holds and what a step unblocks are counted through the whole chain, and a
// plan's page says in its JSON what can start now, what follows, and which
// steps have no dependency between them.
//
// The reads are one statement for a plan (planGraphOf), one for every plan
// of a page (planGraphsOf) and one for a set of tasks (waitingBehind),
// through the request's handle: a locked project this request does not read
// is absent from the walk itself, so a blocker or a dependent there is never
// counted and never named. What the handle hides of a step's blockers still
// keeps the step from starting: the main handle says how many it has, by
// project only (lockedBlockersOf), and the pass reads that count and nothing
// else.

import (
	"context"
	"strconv"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
)

// planGraphRead is one plan's tasks as the graph pass needs them: steps, the
// plan's own steps newest created first (the order store.ListTasksForPlan
// yields), and tasks, everything the read reached, oldest first: the steps,
// and the tasks outside the plan their dependency edges lead to.
type planGraphRead struct {
	project, slug string
	steps         []core.Task
	tasks         []core.Task
}

// newPlanGraphRead splits what a graph read returned for a plan (oldest
// first) into the plan's own steps, newest first, and everything.
func newPlanGraphRead(project, slug string, tasks []core.Task) planGraphRead {
	read := planGraphRead{project: project, slug: slug, tasks: tasks}
	for i := len(tasks) - 1; i >= 0; i-- {
		if read.own(tasks[i]) {
			read.steps = append(read.steps, tasks[i])
		}
	}
	return read
}

// own reports a step of the plan: its project and its slug, both.
func (r planGraphRead) own(t core.Task) bool {
	return t.ProjectSlug == r.project && t.PlanSlug == r.slug
}

// planGraphs is the dependency graphs of the plans one page shows, read
// together through the request's handle. It is how a console surface gets
// the pass's facts: planGraphsOf for many plans (one statement for all of
// them), planGraphOf for one, then graph for each plan's plans.Graph.
type planGraphs struct {
	// reads is each plan's read, keyed as planKey keys a plan.
	reads map[string]planGraphRead
	// cache is every task the reads reached, by id: the plans' steps and the
	// tasks outside them. The dependency walk of a step row reads it, and
	// misses nothing.
	cache map[string]core.Task
	// lockedBy is each open task's blockers in locked projects the request
	// does not read, by project (lockedBlockersOf); nil while nothing is
	// locked. hidden is how many each has, which is all the pass is told.
	lockedBy map[string][]string
	hidden   map[string]int
}

// planGraphsOf reads the graphs of many plans, each named by its project
// and slug: one statement for all of them (store.PlanGraphs), and one more,
// on the main handle, only while a project is locked. A plan with no step
// has an empty read and an empty graph.
func (s *Service) planGraphsOf(ctx context.Context, refs []store.PlanRef) (*planGraphs, error) {
	tasks, err := store.PlanGraphs(ctx, s.db(ctx), refs)
	if err != nil {
		return nil, err
	}
	reads := make(map[string]planGraphRead, len(refs))
	for _, r := range refs {
		reads[planKey(r.Project, r.Slug)] = newPlanGraphRead(r.Project, r.Slug, tasks[r])
	}
	return s.newPlanGraphs(ctx, reads)
}

// planGraphOf is planGraphsOf for one plan: one statement (store.PlanGraph).
func (s *Service) planGraphOf(ctx context.Context, project, slug string) (*planGraphs, error) {
	tasks, err := store.PlanGraph(ctx, s.db(ctx), project, slug)
	if err != nil {
		return nil, err
	}
	return s.newPlanGraphs(ctx, map[string]planGraphRead{planKey(project, slug): newPlanGraphRead(project, slug, tasks)})
}

// newPlanGraphs indexes the reads' tasks and asks what the request's handle
// hides of their blockers.
func (s *Service) newPlanGraphs(ctx context.Context, reads map[string]planGraphRead) (*planGraphs, error) {
	pg := &planGraphs{reads: reads, cache: map[string]core.Task{}}
	for _, read := range reads {
		for _, t := range read.tasks {
			pg.cache[t.ID] = t
		}
	}
	var err error
	if pg.lockedBy, err = s.lockedBlockersOf(ctx, pg.cache); err != nil {
		return nil, err
	}
	if len(pg.lockedBy) > 0 {
		pg.hidden = make(map[string]int, len(pg.lockedBy))
		for id, by := range pg.lockedBy {
			pg.hidden[id] = len(by)
		}
	}
	return pg, nil
}

// read is one plan's read: empty for a plan with no step, and for one the
// graphs were not read for.
func (pg *planGraphs) read(project, slug string) planGraphRead {
	if read, ok := pg.reads[planKey(project, slug)]; ok {
		return read
	}
	return planGraphRead{project: project, slug: slug}
}

// graph runs the pass for one of the plans. The pass is told how many
// blockers the request's handle hides of each task, never which.
func (pg *planGraphs) graph(project, slug string) plans.Graph {
	return plans.GraphForPlan(project, slug, pg.read(project, slug).tasks, pg.hidden)
}

// stepCtx is the step context of one plan's card: planPageCtx's, with what
// waits on each of its steps (fillUnblocks). It carries the page's shared
// task cache and locked-blocker index, and the card's own rows as the ones a
// chip jumps to.
func (pg *planGraphs) stepCtx(read planGraphRead, g plans.Graph, in *planInputs, ret string) planStepCtx {
	pc := planPageCtx(read.steps, pg.cache, pg.lockedBy, in, ret)
	pg.fillUnblocks(pc, read.project, read.slug, g)
	return pc
}

// fillUnblocks puts in pc what waits on each unfinished step of a plan: every
// unfinished task behind it through the whole chain, wherever it is, nearest
// first. A step's row counts them as what closing it unblocks and a gate's
// as what it holds, the count Now and the plan page's JSON give too
// (plans.GraphFacts.Unblocks), so an open card needs no query per row.
func (pg *planGraphs) fillUnblocks(pc planStepCtx, project, slug string, g plans.Graph) {
	for _, t := range pg.read(project, slug).steps {
		if t.Status.Closed() {
			continue
		}
		var waiting []depChipVM
		for _, id := range g.Behind(t.ID) {
			if d, ok := pg.cache[id]; ok {
				waiting = append(waiting, depChip(d, pc.onPage[id]))
			}
		}
		if waiting != nil {
			pc.unblocks[t.ID] = waiting
		}
	}
}

// answer is what one of the plans says of itself (plans.AnswerFor, the only
// author of its words), read from its graph and, for a plan with no step yet,
// from its narrative note. now is the moment its claims are judged at.
func (pg *planGraphs) answer(e planEntry, g plans.Graph, now time.Time) plans.Answer {
	return plans.AnswerFor(plans.AnswerInput{Project: e.Project, Slug: e.Slug, Graph: g, Tasks: pg.read(e.Project, e.Slug).tasks,
		Hidden: pg.hidden, Now: now, Capture: e.capture(), Status: e.status()})
}

// planWait is one thing a plan waits on the owner for, as its page's head
// names it: what it is, a link to where it is acted on, and Note, what stands
// beside it (what a gate holds, a loose claim's word). Asks says the text is a
// question. The act itself stays where its form is (the title row's Approve,
// the proposals panel, a gate's answer and a claim's release on the step's own
// row), so the head draws no form. Jump says the place is on the page; a gate
// outside the plan opens its task.
type planWait struct {
	Href string
	Jump bool
	Asks bool
	Text string
	// Title is the gate's task: two gates that ask the same thing are told
	// apart by it. "" where Text is the title already.
	Title string
	Note  string
	// Kind says what waits (the plan wait kinds below). Home is its item on
	// Home, where it is read whole and answered; "" for what is decided on
	// the plan's own page alone (its approval, its proposed steps). Task is
	// the task that waits, "" for the plan's own approval and its proposals.
	Kind string
	Home string
	Task string
}

// What a plan waits on the owner for (planWait.Kind).
const (
	planWaitApproval = "approval" // the captured plan itself
	planWaitGate     = "gate"     // a gate that names the owner
	planWaitProposed = "proposed" // steps held for the owner's approval
	planWaitClaim    = "claim"    // a step in progress nobody's live claim carries
)

// The places on a plan's page its head leads to: the title row's Approve
// form, and the proposed steps' panel.
const (
	planApproveID   = "plan-approve"
	planProposalsID = "proposals"
)

// waitsOnOwner is everything the plan waits on the owner for: a captured plan
// the owner can approve, the graph's gates whose who is the owner (in the
// graph's order, those outside the plan that hold a step of it included), the
// steps proposed for the owner's approval, and each step in progress whose
// claim nobody live carries (ownerneeds.Reason, the rule Home and the
// Tasks badge count by, so a step whose own gate is the owner's is said once,
// as the gate). It is the one list behind two statements: the page's "Waits
// on you" draws it, and the board puts the plan under Needs you when it is
// not empty (planStateOf). A gate that names somebody else is not in it.
func (pg *planGraphs) waitsOnOwner(e planEntry, g plans.Graph, pc planStepCtx) []planWait {
	var out []planWait
	if e.canApprove() {
		out = append(out, planApprovalWait(e.status()))
	}
	at := func(id string) (href string, jump bool) {
		if pc.onPage[id] {
			return "#" + id, true
		}
		return "/console/tasks/" + id, false
	}
	read := pg.read(e.Project, e.Slug)
	for _, gate := range g.Gates {
		t, ok := pg.cache[gate.ID]
		if !ok || !ownerneeds.GateOpen(t) {
			continue
		}
		w := planWait{Kind: planWaitGate, Task: t.ID, Home: homeItemHref(needs.ItemID(needs.Gates, t.ID)),
			Asks: t.Gate.Decision != "", Text: t.Gate.What, Title: shownTitle(t.Title), Note: pg.holds(read, gate)}
		if w.Asks {
			w.Text = t.Gate.Decision
		}
		w.Href, w.Jump = at(t.ID)
		out = append(out, w)
	}
	proposed := 0
	var loose []planWait
	for i := len(read.steps) - 1; i >= 0; i-- { // oldest first
		t := read.steps[i]
		if t.Status.Closed() {
			continue
		}
		if t.Approval.Proposed() { // what the proposals panel lists (store.ProposedTasksForPlan)
			proposed++
		}
		if why := ownerNeed(t, pc.now); why == ownerneeds.ReasonLapsed || why == ownerneeds.ReasonClaimless {
			kind := needs.Unclaimed
			if why == ownerneeds.ReasonLapsed {
				kind = needs.Lapsed
			}
			w := planWait{Kind: planWaitClaim, Task: t.ID, Home: homeItemHref(needs.ItemID(kind, t.ID)), Text: shownTitle(t.Title),
				Note: wordFor(taskFacts{Status: string(core.TaskInProgress), Holder: why == ownerneeds.ReasonLapsed}).Text}
			w.Href, w.Jump = at(t.ID)
			loose = append(loose, w)
		}
	}
	if proposed > 0 {
		out = append(out, planWait{Kind: planWaitProposed, Href: "#" + planProposalsID, Jump: true,
			Text: plural(proposed, "step waits", "steps wait") + " for your approval"})
	}
	return append(out, loose...)
}

// planApprovalWait is a captured plan's own approval as a thing that waits
// on the owner: its page's Approve.
func planApprovalWait(status string) planWait {
	w := planWait{Kind: planWaitApproval, Href: "#" + planApproveID, Jump: true, Text: "The plan waits for your approval"}
	if status == plans.StatusDraft {
		w.Text = "The plan is a draft you can approve"
	}
	return w
}

// holds words what one gate of a plan holds, as the plan's answer counts it
// (plans.AnswerFor): the plan's own steps and the tasks elsewhere apart, and
// no gate, since a gate is never what a gate holds. A gate outside the plan
// is worded by the steps of the plan alone.
func (pg *planGraphs) holds(read planGraphRead, gate plans.GraphGate) string {
	steps, elsewhere := 0, 0
	for _, id := range gate.Holds {
		switch t := pg.cache[id]; {
		case t.IsGate():
		case read.own(t):
			steps++
		case read.own(pg.cache[gate.ID]):
			elsewhere++
		}
	}
	return holdsWords(steps, elsewhere)
}

// holdsWords is what a plan's gate holds: "holds 2 steps", "holds 2 steps
// here and 1 outside the plan", "holds 1 task outside the plan", and "" when
// it holds nothing. The parts are plans.AnswerFor's.
func holdsWords(steps, elsewhere int) string {
	switch {
	case steps+elsewhere == 0:
		return ""
	case steps == 0:
		return "holds " + plural(elsewhere, "task", "tasks") + " outside the plan"
	case elsewhere > 0:
		return "holds " + plural(steps, "step", "steps") + " here and " + strconv.Itoa(elsewhere) + " outside the plan"
	}
	return "holds " + plural(steps, "step", "steps")
}

// planGraphJSON is a plan's dependency facts in its page's JSON: the pass's
// result (its edges, layers, what can start, the steps with no dependency
// between them, each unfinished task's facts, the gates and what they hold,
// the longest chain left), and Outside, the tasks it names that are no step
// of the plan, which the page's tasks do not list.
type planGraphJSON struct {
	plans.Graph
	Outside []planGraphTask `json:"outside,omitempty"`
}

// planGraphTask is a task outside the plan that its graph names: a blocker
// of one of its steps, or a task that waits on one. Its word is the one
// every task surface prints (taskwords.go).
type planGraphTask struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Project string   `json:"project,omitempty"`
	Plan    string   `json:"plan,omitempty"`
	Status  string   `json:"status"`
	Word    taskWord `json:"word"`
}

// planGraphOut projects a plan's graph for its page's JSON.
func planGraphOut(read planGraphRead, g plans.Graph, pc planStepCtx, now time.Time) *planGraphJSON {
	out := &planGraphJSON{Graph: g}
	for _, t := range read.tasks {
		if read.own(t) {
			continue
		}
		out.Outside = append(out.Outside, planGraphTask{
			ID: t.ID, Title: t.Title, Project: t.ProjectSlug, Plan: t.PlanSlug, Status: string(t.Status),
			Word: wordFor(factsOf(t, pc.lookup, len(pc.lockedBy[t.ID]), now)),
		})
	}
	return out
}

// waitingBehind answers, for each task among ids, the unfinished tasks that
// wait on it through the whole chain, nearest first: what closing it
// unblocks in the end, and what a gate holds. One batched read through the
// request's handle (store.TaskGraph) and one pass, however many ids: a task
// in a locked project this request does not read is absent from the walk, so
// it is never counted. A task nothing waits on is absent from the answer.
func (s *Service) waitingBehind(ctx context.Context, ids []string) (map[string][]core.Task, error) {
	out := make(map[string][]core.Task)
	if len(ids) == 0 {
		return out, nil
	}
	tasks, err := store.TaskGraph(ctx, s.db(ctx), ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]core.Task, len(tasks))
	for _, t := range tasks {
		byID[t.ID] = t
	}
	g := plans.GraphForTasks(ids, tasks, nil)
	for _, id := range ids {
		if _, done := out[id]; done {
			continue // an id named twice
		}
		for _, behind := range g.Behind(id) {
			out[id] = append(out[id], byID[behind])
		}
	}
	return out, nil
}
