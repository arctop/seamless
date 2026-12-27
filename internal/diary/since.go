package diary

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// A span that is no calendar day (plan:console-next, step P4): what moved
// between a moment -- the owner's last-seen stamp -- and now. It is the day
// model's task and plan half alone, read with the same rules (a task's status
// at the moment is replayed from its transitions, a plan's progress counts
// its steps closed of all, shipping is derived from the steps): the usage
// ledger, the sessions and what was kept are not read, so the console can ask
// with the Diary feature off and show no usage figure. Every read takes the
// handle it is given, so a locked project's work is absent.
//
// Every sentence is composed here from events and task rows by code; no
// model writes one.

// gateOwner is the who of a gate that waits on the owner, as tasks_update
// and the console write it (the console's gateClearedByOwner).
const gateOwner = "owner"

// Changes is what moved from From (inclusive) to To (exclusive).
type Changes struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// Plans is every plan that moved: a step of it moved, or it was
	// captured, presented or approved. Most recent change first.
	Plans []PlanChange `json:"plans"`
	// Tasks is every task that moved, a plan's steps included, most recent
	// change first.
	Tasks []TaskChange `json:"tasks"`
}

// TaskChange is one task that moved in the span: it was created, its status
// at the span's end is not its status at the start, or its gate was set or
// cleared. A task the span changed and changed back (claimed and released), a
// claim that was only renewed, and an edit that moved no status are not moves.
type TaskChange struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Project string `json:"project"`
	// Plan is its plan's slug, "" outside any plan.
	Plan string `json:"plan,omitempty"`
	// From is its status at the span's start, "" when it was created in the
	// span; To its status now.
	From string `json:"from"`
	To   string `json:"to"`
	// At is when it last changed in the span.
	At time.Time `json:"at"`
	// Created says it did not exist at the start. Claimed, Closed (as done),
	// Dropped, Reopened and Released (in progress at the start, open now)
	// compare its status at the start with its status now.
	Created  bool `json:"created,omitempty"`
	Claimed  bool `json:"claimed,omitempty"`
	Closed   bool `json:"closed,omitempty"`
	Dropped  bool `json:"dropped,omitempty"`
	Reopened bool `json:"reopened,omitempty"`
	Released bool `json:"released,omitempty"`
	// Waits is who a gate set in the span, and still open, waits on; ""
	// for none. Answered says its gate was cleared in the span.
	Waits    string `json:"waits,omitempty"`
	Answered bool   `json:"answered,omitempty"`
	// ByOwner says its last move in the span was the owner's own, from the
	// console: an answer, a drop, a step marked done. News leaves it out.
	ByOwner bool `json:"byOwner,omitempty"`
}

// WaitsOnOwner reports a gate set in the span that waits on the owner.
func (c TaskChange) WaitsOnOwner() bool { return core.GateWhoMatches(c.Waits, gateOwner) }

// What says the change in a few words, the most telling fact first: "closed",
// "dropped", "reopened", "now waits on you", "created and claimed", "created",
// "claimed", "released", "gate cleared".
func (c TaskChange) What() string {
	switch {
	case c.Closed:
		return "closed"
	case c.Dropped:
		return "dropped"
	case c.Reopened:
		return "reopened"
	case c.WaitsOnOwner():
		return "now waits on you"
	case c.Waits != "":
		return "now waits on " + c.Waits
	case c.Created && c.Claimed:
		return "created and claimed"
	case c.Created:
		return "created"
	case c.Claimed:
		return "claimed"
	case c.Released:
		return "released"
	case c.Answered:
		return "gate cleared"
	}
	return "changed"
}

// PlanChange is one plan that moved in the span.
type PlanChange struct {
	Project string `json:"project"`
	Slug    string `json:"slug"`
	// Start and End are its steps closed of all at the span's start and now
	// (End as the tasks table holds them, so it equals the plan card's count).
	Start Count `json:"start"`
	End   Count `json:"end"`
	// Shipped says its last open step closed as done in the span, and every
	// step is still closed. New says it had no step at the start.
	Shipped bool `json:"shipped,omitempty"`
	New     bool `json:"new,omitempty"`
	// Drafted is the furthest the plan's capture got in the span: approved,
	// presented or captured; "" when none of the three was recorded.
	Drafted string `json:"drafted,omitempty"`
	// Steps is its steps that moved, in the order they last changed.
	Steps []TaskChange `json:"steps"`
	// At is when it last changed in the span.
	At time.Time `json:"at"`
	// Line is the change as one sentence (SinceLine).
	Line string `json:"line"`
}

// News is c without what the owner did: a task that stands where the owner
// put it is no news to the owner. A plan keeps the steps they closed, which are part of
// where it stands, and goes when nothing of it moved by anyone else's hand;
// its approval is the owner's too.
func (c Changes) News() Changes {
	out := Changes{From: c.From, To: c.To, Plans: []PlanChange{}, Tasks: []TaskChange{}}
	for _, t := range c.Tasks {
		if !t.ByOwner {
			out.Tasks = append(out.Tasks, t)
		}
	}
	for _, p := range c.Plans {
		steps := make([]TaskChange, 0, len(p.Steps))
		news := p.Drafted == DraftedCaptured || p.Drafted == DraftedPresented
		for _, st := range p.Steps {
			if !st.ByOwner || st.Closed {
				steps = append(steps, st)
			}
			news = news || !st.ByOwner
		}
		if !news {
			continue
		}
		if len(steps) != len(p.Steps) {
			p.Steps = steps
			if len(steps) > 0 && p.Drafted == "" {
				p.At = steps[len(steps)-1].At
			}
			p.Line = SinceLine(p)
		}
		out.Plans = append(out.Plans, p)
	}
	slices.SortStableFunc(out.Plans, func(a, b PlanChange) int { return b.At.Compare(a.At) })
	return out
}

// The values of PlanChange.Drafted.
const (
	DraftedCaptured  = "captured"
	DraftedPresented = "presented"
	DraftedApproved  = "approved"
)

// Since returns what moved from the moment from to now, read through db.
// Nothing moved, and nothing is read, unless from is before now.
func Since(ctx context.Context, db *sql.DB, from, now time.Time) (Changes, error) {
	return SinceIn(ctx, db, from, now, store.SinceScope{})
}

// SinceIn is Since over one page's scope: what Since says of the scope's
// tasks and plans, and nothing of the others, at the cost of the scope. A
// scope of tasks says what each of them did and no plan's change, since a
// plan's line needs all its steps.
//
// The read starts from the tasks that moved, not from the span's events: a
// task's status at the start is decided by one transition
// (store.TransitionsDeciding), so a stamp weeks old costs what moved since,
// not every transition the span recorded. The whole history is read only for
// a moved plan whose every step is closed, to tell whether it shipped.
func SinceIn(ctx context.Context, db *sql.DB, from, now time.Time, scope store.SinceScope) (Changes, error) {
	out := Changes{From: from, To: now, Plans: []PlanChange{}, Tasks: []TaskChange{}}
	if !from.Before(now) {
		return out, nil
	}
	moved, err := store.MovedTasksBetween(ctx, db, scope, from, now)
	if err != nil {
		return Changes{}, fmt.Errorf("diary: %w", err)
	}
	stages, err := store.PlanMovesBetween(ctx, db, scope, from, now)
	if err != nil {
		return Changes{}, fmt.Errorf("diary: %w", err)
	}
	if len(moved)+len(stages) == 0 {
		return out, nil
	}
	// In the order they last changed.
	slices.SortFunc(moved, func(a, b store.MovedTask) int {
		return cmp.Or(a.Last.Compare(b.Last), cmp.Compare(a.ID, b.ID))
	})
	s := &span{lo: from, hi: now, loc: time.Local, tasks: make(map[string]store.DiaryTask, len(moved)),
		history: make(map[string][]store.DiaryTransition, len(moved))}
	var before, gated []string
	for _, t := range moved {
		s.tasks[t.ID] = t.DiaryTask
		if t.Created.Before(from) { // one created in the span had no status at its start
			before = append(before, t.ID)
		}
		if t.Gate {
			gated = append(gated, t.ID)
		}
	}
	if err := s.decide(ctx, db, before); err != nil {
		return Changes{}, err
	}
	gates, err := store.GateMovesBetween(ctx, db, gated, from, now)
	if err != nil {
		return Changes{}, fmt.Errorf("diary: %w", err)
	}

	changes := make([]TaskChange, 0, len(moved))
	var settled []string // what the owner can do from the console, and an agent too
	for _, t := range moved {
		c, did := s.taskChange(t.ID, t.Last, gates[t.ID])
		if !did {
			continue
		}
		changes = append(changes, c)
		if !c.Created && !c.Claimed {
			settled = append(settled, c.ID)
		}
	}
	mine, err := store.LastMovedByOwner(ctx, db, settled, from, now)
	if err != nil {
		return Changes{}, fmt.Errorf("diary: %w", err)
	}

	plans := map[store.PlanRef]*PlanChange{}
	plan := func(p store.PlanRef) *PlanChange {
		pc, ok := plans[p]
		if !ok {
			pc = &PlanChange{Project: p.Project, Slug: p.Slug, Steps: []TaskChange{}}
			plans[p] = pc
		}
		return pc
	}
	for _, c := range changes {
		c.ByOwner = mine[c.ID]
		out.Tasks = append(out.Tasks, c)
		if c.Plan != "" && len(scope.Tasks) == 0 {
			pc := plan(store.PlanRef{Project: c.Project, Slug: c.Plan})
			pc.Steps = append(pc.Steps, c)
			pc.At = c.At
		}
	}
	for _, e := range stages {
		drafted := DraftedCaptured
		switch e.Kind {
		case core.EventPlanPresented:
			drafted = DraftedPresented
		case core.EventPlanApproved:
			drafted = DraftedApproved
		}
		pc := plan(e.Plan)
		if draftedRank(drafted) > draftedRank(pc.Drafted) {
			pc.Drafted = drafted
		}
		if e.At.After(pc.At) {
			pc.At = e.At
		}
	}
	if err := s.readSteps(ctx, db, slices.SortedFunc(maps.Keys(plans), comparePlans)); err != nil {
		return Changes{}, err
	}
	var complete []store.PlanRef
	for p, pc := range plans {
		if steps := s.steps[p]; len(steps) > 0 {
			pc.Start = s.progressAt(steps, from)
			if st := s.standing(steps); st != nil {
				pc.End = Count{Closed: st.Closed, Total: st.Total}
			}
			pc.New = pc.Start.Total == 0 && pc.End.Total > 0
			if pc.End.Total > 0 && pc.End.Closed == pc.End.Total {
				complete = append(complete, p)
			}
		}
	}
	if err := s.shipped(ctx, db, complete, func(p store.PlanRef) { plans[p].Shipped = true }); err != nil {
		return Changes{}, err
	}
	for _, pc := range plans {
		pc.Line = SinceLine(*pc)
		out.Plans = append(out.Plans, *pc)
	}
	slices.SortFunc(out.Plans, func(a, b PlanChange) int {
		return cmp.Or(b.At.Compare(a.At), cmp.Compare(a.Project, b.Project), cmp.Compare(a.Slug, b.Slug))
	})
	slices.Reverse(out.Tasks) // most recent change first
	return out, nil
}

// decide gives each of the tasks the one transition that says its status at
// the span's start, as its history: what statusBefore answers for that moment
// is what it answers from the whole of it.
func (s *span) decide(ctx context.Context, db *sql.DB, ids []string) error {
	deciding, err := store.TransitionsDeciding(ctx, db, ids, s.lo, s.hi)
	if err != nil {
		return fmt.Errorf("diary: %w", err)
	}
	for id, tr := range deciding {
		s.history[id] = []store.DiaryTransition{tr}
	}
	return nil
}

// readSteps reads every step of the plans. One not read yet did not move: no
// transition of it is in the span, so its row says its status at the span's
// start too (statusBefore with no history), and no event is read for it.
func (s *span) readSteps(ctx context.Context, db *sql.DB, plans []store.PlanRef) error {
	steps, err := store.DiaryPlanSteps(ctx, db, plans)
	if err != nil {
		return fmt.Errorf("diary: %w", err)
	}
	s.steps = make(map[store.PlanRef][]string, len(plans))
	for _, t := range steps {
		if _, read := s.tasks[t.ID]; !read {
			s.tasks[t.ID] = t
		}
		p := store.PlanRef{Project: t.Project, Slug: t.Plan}
		s.steps[p] = append(s.steps[p], t.ID)
	}
	return nil
}

// shipped calls did for each of the plans, all of whose steps are closed now,
// that shipped in the span (shippedOn): it needs every transition of their
// steps, and no other plan's.
func (s *span) shipped(ctx context.Context, db *sql.DB, plans []store.PlanRef, did func(store.PlanRef)) error {
	var ids []string
	for _, p := range plans {
		ids = append(ids, s.steps[p]...)
	}
	history, err := store.DiaryTransitions(ctx, db, ids, s.hi)
	if err != nil {
		return fmt.Errorf("diary: %w", err)
	}
	for _, id := range ids {
		s.history[id] = nil
	}
	var events []store.DiaryEvent
	for _, t := range history {
		s.history[t.TaskID] = append(s.history[t.TaskID], t)
		if !t.At.Before(s.lo) {
			events = append(events, store.DiaryEvent{Kind: core.EventTaskTransition, ItemID: t.TaskID, At: t.At, To: t.To})
		}
	}
	for _, p := range plans {
		if s.shippedOn(p, events, s.lo) {
			did(p)
		}
	}
	return nil
}

// draftedRank orders a capture's stages: approved past presented past
// captured.
func draftedRank(d string) int {
	switch d {
	case DraftedApproved:
		return 3
	case DraftedPresented:
		return 2
	case DraftedCaptured:
		return 1
	}
	return 0
}

// taskChange is what the span did to task id, whose last transition in it
// was at at: its status at the start (replayed, status.go) against its row
// now, and its last gate change. moved is false for a task the handle no
// longer holds, and for one that is where it was.
func (s *span) taskChange(id string, at time.Time, gate store.GateMove) (TaskChange, bool) {
	t, ok := s.tasks[id]
	if !ok {
		return TaskChange{}, false
	}
	from, to := statusBefore(t, s.history[id], s.lo), string(t.Status)
	c := TaskChange{ID: id, Title: t.Title, Project: t.Project, Plan: t.Plan, From: from, To: to, At: at}
	c.Created = from == ""
	if from != to {
		c.Closed = to == string(core.TaskDone)
		c.Dropped = to == string(core.TaskDropped)
		c.Claimed = to == string(core.TaskInProgress)
		c.Reopened = !c.Created && closed(from) && !closed(to)
		c.Released = from == string(core.TaskInProgress) && to == string(core.TaskOpen)
	}
	switch gate.Move {
	case store.GateMoveSet:
		if gate.Open && !closed(to) {
			c.Waits = gate.Who
		}
	case store.GateMoveCleared:
		c.Answered = !closed(to)
	}
	return c, c.Created || from != to || c.Waits != "" || c.Answered
}

// sinceLineClauses is how many clauses a plan's line holds before it counts
// the rest.
const sinceLineClauses = 4

// sinceTitleRunes is how much of a step's title a plan's line quotes.
const sinceTitleRunes = 48

// SinceLine is a plan's change as one sentence, composed from its facts:
// what closed and where the plan stands now, then what was dropped,
// reopened, claimed, gated, added and released, each as a count, or by the
// step's title when it was one step; "nothing closed" when steps moved and
// none closed. It reads as a sentence: "3 of 7", never "3/7". Examples:
//
//	Schema for provider events closed, 3 of 5 now
//	2 steps closed, 5 of 7 now; 1 step claimed
//	Benchmark the replay was claimed; nothing closed
//	Shipped: 2 steps closed, 7 of 7 now
//	New plan: 5 steps; Draft the schema was claimed
//	Approved; no step moved
func SinceLine(c PlanChange) string {
	return upperFirst(sinceText(c, sinceForm{noun: "step", plan: true}))
}

// SinceTasksLine is what tasks outside any plan did, worded as a plan's line
// words its steps, with no plan to stand anywhere: "Rotate the staging key
// closed; 2 tasks claimed". "" for no task.
func SinceTasksLine(tasks []TaskChange) string {
	if len(tasks) == 0 {
		return ""
	}
	return upperFirst(sinceText(PlanChange{Steps: tasks}, sinceForm{noun: "task"}))
}

// sinceForm is how sinceText words a change.
type sinceForm struct {
	// noun is what a step is called: a step of a plan, a task outside one.
	noun string
	// plan adds what only a plan has: its capture's stage, where it stands
	// now, shipping, and the closing "nothing closed".
	plan bool
	// span says where the plan stood at the span's start too ("2 of 5 to 3
	// of 5"), as a briefing tells it (briefing.go).
	span bool
	// waitsApart leaves out the steps that now wait on the owner: the
	// sentence around this one says them, with how long.
	waitsApart bool
}

// sinceText composes the line of c's steps, before its first letter is
// raised. Every line and every briefing's sentence about a plan is this
// function's, so no two pages say different things of one plan.
func sinceText(c PlanChange, f sinceForm) string {
	var closedN, droppedN, reopened, claimed, owner, others, added, released, answered []TaskChange
	for _, st := range c.Steps {
		switch {
		case st.Closed:
			closedN = append(closedN, st)
		case st.Dropped:
			droppedN = append(droppedN, st)
		case st.Reopened:
			reopened = append(reopened, st)
		}
		if st.Claimed {
			claimed = append(claimed, st)
		}
		switch {
		case st.WaitsOnOwner():
			if !f.waitsApart {
				owner = append(owner, st)
			}
		case st.Waits != "":
			others = append(others, st)
		}
		// A step created in the span is news of its own only while nothing
		// else says more of it; a new plan counts all its steps at once.
		if st.Created && !c.New && !st.Closed && !st.Dropped && !st.Claimed && st.Waits == "" {
			added = append(added, st)
		}
		if st.Released {
			released = append(released, st)
		}
		if st.Answered && st.Waits == "" {
			answered = append(answered, st)
		}
	}
	var parts []string
	add := func(steps []TaskChange, one, many string) {
		switch len(steps) {
		case 0:
		case 1:
			parts = append(parts, sinceTitle(steps[0].Title)+" "+one)
		default:
			parts = append(parts, fmt.Sprintf("%d %ss %s", len(steps), f.noun, many))
		}
	}
	switch c.Drafted {
	case DraftedApproved:
		parts = append(parts, "approved")
	case DraftedPresented:
		parts = append(parts, "presented for your approval")
	case DraftedCaptured:
		parts = append(parts, "captured")
	}
	if c.New {
		parts = append(parts, "new plan: "+plural(c.End.Total, "step"))
	}
	add(closedN, "closed", "closed")
	if len(closedN) > 0 && c.End.Total > 0 {
		if f.span && c.Start.Total > 0 {
			parts[len(parts)-1] += fmt.Sprintf(", %d of %d to %d of %d", c.Start.Closed, c.Start.Total, c.End.Closed, c.End.Total)
		} else {
			parts[len(parts)-1] += fmt.Sprintf(", %d of %d now", c.End.Closed, c.End.Total)
		}
		if c.Shipped {
			parts[len(parts)-1] = "shipped: " + parts[len(parts)-1]
		}
	}
	add(droppedN, "was dropped", "dropped")
	add(reopened, "was reopened", "reopened")
	add(claimed, "was claimed", "claimed")
	add(owner, "now waits on you", "now wait on you")
	switch len(others) {
	case 0:
	case 1:
		parts = append(parts, sinceTitle(others[0].Title)+" now waits on "+others[0].Waits)
	default:
		parts = append(parts, fmt.Sprintf("%d %ss now wait on other people", len(others), f.noun))
	}
	add(added, "was added", "added")
	add(released, "was released", "released")
	switch len(answered) {
	case 0:
	case 1:
		parts = append(parts, "the gate on "+sinceTitle(answered[0].Title)+" was cleared")
	default:
		parts = append(parts, fmt.Sprintf("%d gates cleared", len(answered)))
	}
	if len(parts) > sinceLineClauses {
		more := len(parts) - sinceLineClauses + 1
		parts = append(parts[:sinceLineClauses-1], fmt.Sprintf("%d more changes", more))
	}
	switch {
	case !f.plan:
	case len(c.Steps) == 0 && c.End.Total > 0:
		parts = append(parts, "no step moved")
	case len(c.Steps) > 0 && len(closedN) == 0 && !c.New:
		parts = append(parts, "nothing closed")
	}
	return strings.Join(parts, "; ")
}

// sinceTitle is a step's title as a plan's line quotes it: the " -- " an
// agent wrote as a dash shown as the console shows it, and a long title cut
// at sinceTitleRunes.
func sinceTitle(title string) string {
	title = strings.TrimSpace(strings.ReplaceAll(title, " -- ", ": "))
	if utf8.RuneCountInString(title) <= sinceTitleRunes {
		return title
	}
	r := []rune(title)
	return strings.TrimSpace(string(r[:sinceTitleRunes-1])) + "…"
}

// upperFirst is s with its first letter in upper case.
func upperFirst(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if size == 0 || !unicode.IsLower(r) {
		return s
	}
	return string(unicode.ToUpper(r)) + s[size:]
}
