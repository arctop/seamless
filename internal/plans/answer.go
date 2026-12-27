package plans

// What a plan answers (plan:console-next, step P2): one short text computed
// from the graph pass, saying what can start now, what waits on the owner,
// what follows and how long the longest chain is. AnswerFor is its only
// author, so a plan's card, its page, its JSON and every later reader say the
// same thing about it in the same words. Pace is the other line a plan says
// of itself, and it states what happened: never a date, never an estimate.
//
// Every number counts steps of the plan, each step once, by the first of
// these that is true of it: it can start, a claim is live on it, a gate holds
// it, it is in progress with no live claim, it waits for the owner's
// approval, it waits on work in a locked project, it waits on work outside
// the plan, it follows. The one exception is said in words: what the owner's
// answer to a gate of this plan holds in other plans, which the gate's own
// row counts too.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// gateOnOwner is the who of a gate the owner answers (core.GateWhoMatches).
const gateOnOwner = "owner"

// AnswerInput is what the answer is computed from: one plan's graph, the
// tasks it was read from, and what its narrative note says of it.
type AnswerInput struct {
	// Project and Slug name the plan: the tasks of both are its steps.
	Project, Slug string
	// Graph is the pass over Tasks (GraphForPlan).
	Graph Graph
	// Tasks is everything the graph's read reached (store.PlanGraph): the
	// plan's steps, finished ones included, and the tasks outside it.
	Tasks []core.Task
	// Hidden is GraphForPlan's hidden: how many unfinished blockers each task
	// has in locked projects the reader does not read. Never which.
	Hidden map[string]int
	// Now is the moment a claim is judged live at.
	Now time.Time
	// Capture says the narrative note is a Claude Code plan-mode capture, and
	// Status is its lifecycle status: a plan with no step yet says whether it
	// still waits for the owner's approval.
	Capture bool
	Status  string
}

// Answer is what a plan says of itself. Lead is its first sentence, the one a
// card draws strong; Rest is the sentences after it, "" for none.
//
// Ahead is the same answer's sentences about the steps nobody can act on
// yet, "" for none: those waiting on other people, on work in a locked
// project, on work outside the plan or on a dependency cycle, what follows,
// and the longest chain left. A surface that lists the steps in hand, the
// ones that can start and what waits on the owner beside the answer draws
// Ahead alone, so it says no fact twice.
//
// Beside is Rest for a surface that lists only what waits on the owner beside
// it: Rest without those sentences. In both, a step that waits behind a gate
// of the owner's and is not itself what the owner is asked about counts among
// those that follow, since the list beside them names the gates alone: so
// what can start, what waits on the owner and what follows add up.
type Answer struct {
	Lead   string
	Rest   string
	Ahead  string
	Beside string
}

// String is the whole answer as one text.
func (a Answer) String() string {
	if a.Rest == "" {
		return a.Lead
	}
	return a.Lead + " " + a.Rest
}

// AnswerFor words a plan. It reads nothing but in: no clock, no database.
func AnswerFor(in AnswerInput) Answer {
	byID := make(map[string]core.Task, len(in.Tasks))
	var open, done, dropped int
	for _, t := range in.Tasks {
		byID[t.ID] = t
		switch {
		case !in.own(t):
		case t.Status == core.TaskDropped:
			dropped++
		case t.Status.Closed():
			done++
		default:
			open++
		}
	}
	switch {
	case open+done+dropped == 0:
		return in.noSteps()
	case open == 0:
		return finished(done, dropped)
	}

	c := in.count(byID)
	start := len(in.Graph.Start)
	var said, ahead, beside []string
	add := func(to *[]string, s string) {
		if s != "" {
			*to = append(*to, s)
		}
	}
	say := func(s string) {
		add(&said, s)
		add(&beside, s)
	}
	// later says a sentence about steps nobody can act on yet (Ahead).
	later := func(s string) {
		say(s)
		add(&ahead, s)
	}
	loose := counted(c.loose, "step in progress has no live claim: any agent can claim it.",
		"steps in progress have no live claim: any agent can claim them.")
	switch {
	case start > 0:
		say(counted(start, "step can start now.", "steps can start now."))
		say(in.Graph.betweenStarts())
		say(counted(c.held, "more is in hand.", "more are in hand."))
	case c.loose > 0: // an agent can take it, so "nothing can start" is not true
		say(loose)
		say(counted(c.held, "step is in hand.", "steps are in hand."))
	case c.held > 0:
		say("Nothing else can start: " + counted(c.held, "step is in hand.", "steps are in hand."))
	default:
		say("Nothing can start.")
	}
	add(&said, c.owner.onOwner())
	later(c.others.onOthers())
	if start > 0 {
		say(loose)
	}
	add(&said, counted(c.approval, "step waits for your approval.", "steps wait for your approval."))
	later(counted(c.locked, "step waits on work in a locked project.", "steps wait on work in a locked project."))
	later(counted(c.outside, "step waits on work outside the plan.", "steps wait on work outside the plan."))
	later(counted(c.cycle, "step waits on a dependency cycle.", "steps wait on a dependency cycle."))
	follow := func(n int) string {
		out := counted(n, "more follows.", "more follow.")
		if chain := len(in.Graph.LongestChain); n > 0 && chain > 1 {
			out += " Longest chain left: " + strconv.Itoa(chain) + "."
		}
		return out
	}
	add(&said, follow(c.follow))
	add(&beside, follow(c.follow+c.behind))
	add(&ahead, follow(c.follow+c.behind))
	return Answer{Lead: said[0], Rest: strings.Join(said[1:], " "), Ahead: strings.Join(ahead, " "), Beside: strings.Join(beside[1:], " ")}
}

// own reports a step of the plan.
func (in AnswerInput) own(t core.Task) bool {
	return t.ProjectSlug == in.Project && t.PlanSlug == in.Slug
}

// noSteps is the answer of a plan that is only its narrative so far.
func (in AnswerInput) noSteps() Answer {
	switch {
	case in.Capture && (in.Status == StatusDraft || in.Status == StatusPresented):
		return Answer{Lead: "No steps yet.", Rest: "Approving the plan creates its tracking task."}
	case in.Capture && in.Status == StatusApproved:
		return Answer{Lead: "Approved. No steps yet."}
	}
	return Answer{Lead: "No steps yet."}
}

// finished is the answer of a plan whose every step closed.
func finished(done, dropped int) Answer {
	n := done + dropped
	switch {
	case n == 1 && dropped == 0:
		return Answer{Lead: "Its one step is done."}
	case n == 1:
		return Answer{Lead: "Its one step was dropped."}
	case dropped == 0:
		return Answer{Lead: fmt.Sprintf("All %d steps are done.", n)}
	case done == 0:
		return Answer{Lead: fmt.Sprintf("All %d steps were dropped.", n)}
	}
	return Answer{Lead: fmt.Sprintf("All %d steps are closed: %d done, %d dropped.", n, done, dropped)}
}

// answerCounts is the plan's unfinished steps, each in one count.
type answerCounts struct {
	held, loose, approval, locked, outside, cycle, follow int
	// behind is the steps only the owner's gates hold that carry no open gate
	// of their own: what follows the owner's answer.
	behind        int
	owner, others heldByPeople
}

// count puts each unfinished step of the plan that cannot start in the first
// count that is true of it, and reads what the gates hold.
func (in AnswerInput) count(byID map[string]core.Task) answerCounts {
	c := answerCounts{owner: in.heldBy(byID, true), others: in.heldBy(byID, false)}
	behindOutside := map[string]bool{}
	for _, f := range in.Graph.Steps {
		if t := byID[f.ID]; f.Outside && !t.IsGate() {
			for _, id := range in.Graph.Behind(f.ID) {
				behindOutside[id] = true
			}
		}
	}
	for _, f := range in.Graph.Steps {
		t := byID[f.ID]
		switch {
		case f.Outside, f.Ready, t.IsGate(): // Start says the ready ones, the gates' counts the gates
		case t.ClaimLive(in.Now):
			c.held++
		case len(f.HeldBy) > 0:
			if !t.Gate.Open() && !slices.ContainsFunc(f.HeldBy, func(id string) bool {
				return !core.GateWhoMatches(byID[id].Gate.Who, gateOnOwner)
			}) {
				c.behind++
			}
		case t.Status == core.TaskInProgress:
			c.loose++
		case t.Approval.Proposed():
			c.approval++
		case in.Hidden[f.ID] > 0:
			c.locked++
		case behindOutside[f.ID]:
			c.outside++
		case f.Layer < 0:
			c.cycle++
		default:
			c.follow++
		}
	}
	return c
}

// heldByPeople is what a set of gates holds: how many gates, whether each
// asks a question, who they wait on, the plan's steps behind them, and (for a
// gate that is itself a step of the plan) the tasks behind them elsewhere.
type heldByPeople struct {
	gates, steps, elsewhere int
	asks                    bool
	who                     []string
}

// heldBy reads the open gates that wait on the owner, or on anyone else. A
// task behind two of them counts once, and a gate is never what a gate holds.
func (in AnswerInput) heldBy(byID map[string]core.Task, owner bool) heldByPeople {
	h := heldByPeople{asks: true}
	seen := map[string]bool{}
	for _, g := range in.Graph.Gates {
		gate := byID[g.ID]
		if core.GateWhoMatches(gate.Gate.Who, gateOnOwner) != owner {
			continue
		}
		h.gates++
		h.asks = h.asks && strings.TrimSpace(gate.Gate.Decision) != ""
		if who := strings.TrimSpace(gate.Gate.Who); who != "" && !slices.Contains(h.who, who) {
			h.who = append(h.who, who)
		}
		for _, id := range g.Holds {
			t := byID[id]
			switch {
			case seen[id], t.IsGate():
			case in.own(t):
				seen[id] = true
				h.steps++
			case in.own(gate):
				seen[id] = true
				h.elsewhere++
			}
		}
	}
	return h
}

// onOwner says what the owner holds: "Your answer holds 2 steps." when every
// gate asks a question, "2 steps wait on you." when one asks only to be
// marked as handled.
func (h heldByPeople) onOwner() string {
	if h.gates == 0 {
		return ""
	}
	if h.steps+h.elsewhere == 0 {
		return counted(h.gates, "gate waits on you.", "gates wait on you.")
	}
	held := counted(h.steps, "step", "steps")
	switch {
	case h.steps == 0:
		held = counted(h.elsewhere, "task outside the plan", "tasks outside the plan")
	case h.elsewhere > 0:
		held += " here and " + strconv.Itoa(h.elsewhere) + " outside the plan"
	}
	switch {
	case h.asks && h.gates == 1:
		return "Your answer holds " + held + "."
	case h.asks:
		return "Your " + strconv.Itoa(h.gates) + " answers hold " + held + "."
	case h.steps+h.elsewhere == 1:
		return held + " waits on you."
	}
	return held + " wait on you."
}

// onOthers says what waits on people who are not the owner, by who.
func (h heldByPeople) onOthers() string {
	if h.gates == 0 {
		return ""
	}
	who := "people"
	if n := len(h.who); n > 0 {
		who = h.who[n-1]
		if n > 1 {
			who = strings.Join(h.who[:n-1], ", ") + " and " + who
		}
	}
	if h.steps == 0 {
		return counted(h.gates, "gate waits on "+who+".", "gates wait on "+who+".")
	}
	return counted(h.steps, "step waits on "+who+".", "steps wait on "+who+".")
}

// betweenStarts says whether the steps that can start depend on one another,
// "" for one step. It says "no dependency", never "safe to run together": a
// task does not record the files it touches.
func (g Graph) betweenStarts() string {
	switch start, apart := len(g.Start), len(g.NoDependencyBetween); {
	case start < 2:
		return ""
	case apart == start:
		return "No dependency between them."
	case apart > 1:
		return fmt.Sprintf("No dependency between %d of them.", apart)
	}
	return "They are linked through finished steps."
}

// counted is n with the words for one or for many, "" for none.
func counted(n int, one, many string) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// Pace states how many of a plan's steps closed, and in how long: "3 steps
// closed in 9 days", from the first step's creation to now, or to the last
// close once every step closed. It is what happened and nothing more. A plan
// younger than a day with nothing closed says nothing.
func Pace(steps []core.Task, now time.Time) string {
	if len(steps) == 0 {
		return ""
	}
	var closed int
	var last time.Time
	first := steps[0].CreatedAt
	for _, t := range steps {
		if t.CreatedAt.Before(first) {
			first = t.CreatedAt
		}
		if !t.Status.Closed() {
			continue
		}
		closed++
		at := t.UpdatedAt
		if t.ClosedAt != nil {
			at = *t.ClosedAt
		}
		if at.After(last) {
			last = at
		}
	}
	end := now
	if closed == len(steps) {
		end = last
	}
	span := end.Sub(first)
	if closed == 0 {
		if span < 24*time.Hour {
			return ""
		}
		return "no step closed in " + spanWords(span)
	}
	return counted(closed, "step", "steps") + " closed in " + spanWords(span)
}

// spanWords is a span in whole days, in hours under two days, and "under an
// hour" below that.
func spanWords(d time.Duration) string {
	switch hours := int(d.Hours()); {
	case hours < 1:
		return "under an hour"
	case hours < 48:
		return counted(hours, "hour", "hours")
	default:
		return counted(hours/24, "day", "days")
	}
}
