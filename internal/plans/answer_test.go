package plans

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// ansNow is the moment every case is read at.
var ansNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// ansTasks reads "a b:done c:gate=owner>a" as the tasks of plan p in project
// ops, oldest first: an id, its marks (joined with a plus sign), and after >
// the ids it waits on (joined with a comma). The marks: done, dropped,
// claimed (a live claim), lapsed, unclaimed (in progress with no claim),
// proposed, outside (a task of another plan), gate=<who> (a task of kind
// gate), own=<who> (a step's own gate), and asks (its gate asks a question).
func ansTasks(t *testing.T, spec string) []core.Task {
	t.Helper()
	var out []core.Task
	for i, f := range strings.Fields(spec) {
		head, deps, _ := strings.Cut(f, ">")
		id, marks, _ := strings.Cut(head, ":")
		k := core.Task{ID: id, ProjectSlug: "ops", PlanSlug: "p", Status: core.TaskOpen,
			CreatedAt: ansNow.Add(time.Duration(i)*time.Minute - 9*24*time.Hour), UpdatedAt: ansNow}
		if deps != "" {
			k.DependsOn = strings.Split(deps, ",")
		}
		for mark := range strings.SplitSeq(marks, "+") {
			name, who, _ := strings.Cut(mark, "=")
			live, gone := ansNow.Add(time.Hour), ansNow.Add(-time.Hour)
			switch name {
			case "":
			case "done":
				k.Status = core.TaskDone
			case "dropped":
				k.Status = core.TaskDropped
			case "claimed":
				k.Status, k.ClaimedBy, k.LeaseExpiresAt = core.TaskInProgress, "s", &live
			case "lapsed":
				k.Status, k.ClaimedBy, k.LeaseExpiresAt = core.TaskInProgress, "s", &gone
			case "unclaimed":
				k.Status = core.TaskInProgress
			case "proposed":
				k.Approval.State = core.TaskApprovalProposed
			case "outside":
				k.PlanSlug = "other"
			case "gate":
				k.Kind, k.Gate.Who, k.Gate.What = core.TaskKindGate, who, "act"
			case "own":
				k.Gate.Who, k.Gate.What = who, "act"
			case "asks":
				k.Gate.Decision = "which one?"
			default:
				t.Fatalf("unknown mark %q", mark)
			}
		}
		out = append(out, k)
	}
	return out
}

// The answer, case by case: every sentence a card, a plan's page or a later
// reader can say about a plan is a row here.
func TestAnswerFor_Cases(t *testing.T) {
	for _, tc := range []struct {
		name    string
		tasks   string
		hidden  map[string]int
		capture bool
		status  string
		lead    string
		rest    string
		// ahead is the part of the answer about steps nobody can act on yet
		// (Answer.Ahead): sentences of rest, in its order, but that a step
		// behind the owner's gate counts among those that follow.
		ahead string
	}{
		// Something can start.
		{name: "one step, nothing after it", tasks: "a", lead: "1 step can start now."},
		{name: "one step, a chain after it", tasks: "a b>a c>b",
			lead: "1 step can start now.", rest: "2 more follow. Longest chain left: 3.",
			ahead: "2 more follow. Longest chain left: 3."},
		{name: "two steps with no dependency between them", tasks: "a b c>a d>b",
			lead: "2 steps can start now.", rest: "No dependency between them. 2 more follow. Longest chain left: 2.",
			ahead: "2 more follow. Longest chain left: 2."},
		{name: "two steps, one behind the other through a finished step", tasks: "a x:done>a b>x",
			lead: "2 steps can start now.", rest: "They are linked through finished steps."},
		{name: "three steps, two of them linked", tasks: "a x:done>a b>x c",
			lead: "3 steps can start now.", rest: "No dependency between 2 of them."},
		{name: "one can start beside one in hand", tasks: "a b:claimed c>a,b",
			lead: "1 step can start now.", rest: "1 more is in hand. 1 more follows. Longest chain left: 2.",
			ahead: "1 more follows. Longest chain left: 2."},
		{name: "one can start while an answer holds the rest", tasks: "a g:gate=owner+asks b>g c>b",
			lead: "1 step can start now.", rest: "Your answer holds 2 steps.",
			ahead: "2 more follow. Longest chain left: 3."},
		{name: "one can start beside a claim that lapsed", tasks: "a b:lapsed",
			lead: "1 step can start now.", rest: "1 step in progress has no live claim: any agent can claim it."},

		// Nothing can start because a person has to act.
		{name: "a gate asks the owner", tasks: "a:done g:gate=owner+asks>a b>g c>b",
			lead: "Nothing can start.", rest: "Your answer holds 2 steps.",
			ahead: "2 more follow. Longest chain left: 3."},
		{name: "a gate the owner only marks as handled", tasks: "g:gate=owner b>g c>b",
			lead: "Nothing can start.", rest: "2 steps wait on you.",
			ahead: "2 more follow. Longest chain left: 3."},
		{name: "a step's own question holds the step too", tasks: "a:own=owner+asks b>a",
			lead: "Nothing can start.", rest: "Your answer holds 2 steps.",
			ahead: "1 more follows. Longest chain left: 2."},
		{name: "two gates that ask, a step behind both counted once", tasks: "g:gate=owner+asks h:gate=Owner+asks b>g,h c>h",
			lead: "Nothing can start.", rest: "Your 2 answers hold 2 steps.",
			ahead: "2 more follow. Longest chain left: 2."},
		{name: "a gate nothing waits for", tasks: "g:gate=owner+asks",
			lead: "Nothing can start.", rest: "1 gate waits on you."},
		{name: "a gate that holds work of another plan too", tasks: "g:gate=owner+asks b>g x:outside>g",
			lead: "Nothing can start.", rest: "Your answer holds 1 step here and 1 outside the plan.",
			ahead: "1 more follows. Longest chain left: 2."},
		{name: "a gate that holds only another plan's work", tasks: "g:gate=owner x:outside>g",
			lead: "Nothing can start.", rest: "1 task outside the plan waits on you."},
		{name: "another plan's gate: only this plan's steps count", tasks: "g:gate=owner+asks+outside b>g x:outside>g",
			lead: "Nothing can start.", rest: "Your answer holds 1 step.",
			ahead: "1 more follows. Longest chain left: 2."},
		{name: "a gate on hardware", tasks: "g:gate=hardware b>g",
			lead: "Nothing can start.", rest: "1 step waits on hardware.",
			ahead: "1 step waits on hardware."},
		{name: "gates on the owner and on two others", tasks: "g:gate=owner+asks h:gate=hardware r:gate=reviewer:sam b>g c>h,r d>c",
			lead: "Nothing can start.", rest: "Your answer holds 1 step. 2 steps wait on hardware and reviewer:sam.",
			ahead: "2 steps wait on hardware and reviewer:sam. 1 more follows. Longest chain left: 3."},
		{name: "a step held for approval", tasks: "a:proposed b>a",
			lead: "Nothing can start.", rest: "1 step waits for your approval. 1 more follows. Longest chain left: 2.",
			ahead: "1 more follows. Longest chain left: 2."},

		// Nothing else can start because all of it is in hand.
		{name: "all in hand", tasks: "a:claimed b:claimed",
			lead: "Nothing else can start: 2 steps are in hand."},
		{name: "in hand, a chain after it", tasks: "a:claimed b>a c>b",
			lead: "Nothing else can start: 1 step is in hand.", rest: "2 more follow. Longest chain left: 3.",
			ahead: "2 more follow. Longest chain left: 3."},
		{name: "in hand, and the owner's answer holds the rest", tasks: "a:claimed g:gate=owner+asks b>a,g c>b",
			lead: "Nothing else can start: 1 step is in hand.", rest: "Your answer holds 2 steps.",
			ahead: "2 more follow. Longest chain left: 3."},
		{name: "a claim lapsed: an agent can take it, so something can start", tasks: "a:lapsed b>a",
			lead: "1 step in progress has no live claim: any agent can claim it.", rest: "1 more follows. Longest chain left: 2.",
			ahead: "1 more follows. Longest chain left: 2."},
		{name: "one lapsed, one never claimed, one in hand", tasks: "a:lapsed b:unclaimed c:claimed",
			lead: "2 steps in progress have no live claim: any agent can claim them.", rest: "1 step is in hand."},

		// Nothing can start because of work the plan does not hold.
		{name: "a blocker in a locked project, never named and never counted", tasks: "a b>a", hidden: map[string]int{"a": 3},
			lead: "Nothing can start.", rest: "1 step waits on work in a locked project. 1 more follows. Longest chain left: 2.",
			ahead: "1 step waits on work in a locked project. 1 more follows. Longest chain left: 2."},
		{name: "a blocker outside the plan", tasks: "x:outside a>x b>a",
			lead: "Nothing can start.", rest: "2 steps wait on work outside the plan.",
			ahead: "2 steps wait on work outside the plan."},
		{name: "a cycle the store would have refused", tasks: "a>b b>a",
			lead: "Nothing can start.", rest: "2 steps wait on a dependency cycle.",
			ahead: "2 steps wait on a dependency cycle."},

		// No step left, and no step yet.
		{name: "finished", tasks: "a:done b:done>a", lead: "All 2 steps are done."},
		{name: "finished, one of them dropped", tasks: "a:done b:done c:dropped", lead: "All 3 steps are closed: 2 done, 1 dropped."},
		{name: "every step dropped", tasks: "a:dropped b:dropped", lead: "All 2 steps were dropped."},
		{name: "one step, done", tasks: "a:done", lead: "Its one step is done."},
		{name: "one step, dropped", tasks: "a:dropped", lead: "Its one step was dropped."},
		{name: "a narrative and no step", lead: "No steps yet."},
		{name: "a capture that waits for the owner's approval", capture: true, status: StatusPresented,
			lead: "No steps yet.", rest: "Approving the plan creates its tracking task."},
		{name: "a capture still a draft", capture: true, status: StatusDraft,
			lead: "No steps yet.", rest: "Approving the plan creates its tracking task."},
		{name: "a capture approved and not started", capture: true, status: StatusApproved, lead: "Approved. No steps yet."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tasks := ansTasks(t, tc.tasks)
			got := AnswerFor(AnswerInput{Project: "ops", Slug: "p", Graph: GraphForPlan("ops", "p", tasks, tc.hidden),
				Tasks: tasks, Hidden: tc.hidden, Now: ansNow, Capture: tc.capture, Status: tc.status})
			require.Equal(t, []string{tc.lead, tc.rest, tc.ahead}, []string{got.Lead, got.Rest, got.Ahead})
			// Beside what waits on the owner: the same answer without it.
			require.True(t, strings.HasSuffix(got.Beside, got.Ahead), got.Beside)
			require.NotRegexp(t, `on you|Your|your approval`, got.Beside)
			for _, said := range strings.SplitAfter(strings.TrimSuffix(got.Beside, got.Ahead), ". ") {
				require.Contains(t, tc.rest, strings.TrimSpace(said), "in the answer's own words")
			}
			require.Equal(t, strings.TrimSpace(tc.lead+" "+tc.rest), got.String())
		})
	}
}

// Whatever the plan, the answer never promises what a task does not record:
// it says no dependency, never safe, and it names no day.
func TestAnswerFor_SaysNothingItCannotKnow(t *testing.T) {
	for _, spec := range []string{"a b c", "a b:claimed c>a", "g:gate=owner b>g", "a:done b"} {
		tasks := ansTasks(t, spec)
		said := strings.ToLower(AnswerFor(AnswerInput{Project: "ops", Slug: "p", Graph: GraphForPlan("ops", "p", tasks, nil),
			Tasks: tasks, Now: ansNow}).String())
		for _, word := range []string{"safe", "together", "parallel", "day", "will", "expect"} {
			require.NotContains(t, said, word, spec)
		}
	}
}

// A lease that runs out at the moment it is read is not live, as
// core.Task.ClaimLive has it: the answer moves from "in hand" to "any agent
// can claim it" at the same boundary.
func TestAnswerFor_ClaimBoundary(t *testing.T) {
	tasks := ansTasks(t, "a:claimed")
	said := func(now time.Time) string {
		return AnswerFor(AnswerInput{Project: "ops", Slug: "p", Graph: GraphForPlan("ops", "p", tasks, nil), Tasks: tasks, Now: now}).Lead
	}
	end := *tasks[0].LeaseExpiresAt
	require.Equal(t, "Nothing else can start: 1 step is in hand.", said(end.Add(-time.Second)))
	require.Equal(t, "1 step in progress has no live claim: any agent can claim it.", said(end))
}

// Pace states what happened: how many steps closed, in how long.
func TestPace(t *testing.T) {
	at := func(d time.Duration) time.Time { return ansNow.Add(-d) }
	const day = 24 * time.Hour
	step := func(created time.Duration, closed ...time.Duration) core.Task {
		k := core.Task{Status: core.TaskOpen, CreatedAt: at(created), UpdatedAt: at(created)}
		if len(closed) > 0 {
			c := at(closed[0])
			k.Status, k.ClosedAt = core.TaskDone, &c
		}
		return k
	}
	dropped := step(9*day, 2*day)
	dropped.Status = core.TaskDropped
	imported := step(6 * day)
	imported.Status, imported.UpdatedAt = core.TaskDone, at(day) // closed before closed_at was kept
	for _, tc := range []struct {
		name  string
		steps []core.Task
		want  string
	}{
		{"no step", nil, ""},
		{"three of four, to now", []core.Task{step(8*day, 5*day), step(9*day, 7*day), step(9*day, day), step(day)}, "3 steps closed in 9 days"},
		{"a dropped step closed too", []core.Task{dropped, step(9 * day)}, "1 step closed in 9 days"},
		{"finished: to the last close, not to now", []core.Task{step(40*day, 38*day), step(40*day, 35*day)}, "2 steps closed in 5 days"},
		{"no close time: when the step last moved", []core.Task{imported}, "1 step closed in 5 days"},
		{"nothing closed in a while", []core.Task{step(9 * day), step(3 * day)}, "no step closed in 9 days"},
		{"nothing closed yet today", []core.Task{step(5 * time.Hour)}, ""},
		{"hours under two days", []core.Task{step(30*time.Hour, time.Hour), step(day)}, "1 step closed in 30 hours"},
		{"one hour", []core.Task{step(90*time.Minute, time.Minute), step(time.Minute)}, "1 step closed in 1 hour"},
		{"minutes", []core.Task{step(20*time.Minute, 10*time.Minute), step(time.Minute)}, "1 step closed in under an hour"},
	} {
		t.Run(tc.name, func(t *testing.T) { require.Equal(t, tc.want, Pace(tc.steps, ansNow)) })
	}
}

// The column a board draws each unfinished task in: how many columns past
// Now it is, counted from its blockers' columns.
func TestBuildGraph_Columns(t *testing.T) {
	for _, tc := range []struct{ name, steps, edges, now, next, then string }{
		{"a chain: one each, the rest in Then", "a b c d", "b>a c>b d>c", "a", "b", "c d"},
		{"a diamond", "a b c d", "b>a c>a d>b d>c", "a", "b c", "d"},
		{"a finished step is in none", "a:closed b c", "b>a c>b", "b", "c", ""},
		{"a gate is Now, what it holds is Next", "g:gate b c", "b>g c>b", "g", "b", "c"},
		{"a started step is Now, whatever is before it, and what waits on it is Next", "a b:started c", "b>a c>b", "a b", "c", ""},
		{"a hidden blocker keeps a step out of Now, and what follows it out of Next", "a:hidden b", "b>a", "", "a", "b"},
		{"started with a hidden blocker is still Now", "a:hidden+started", "", "a", "", ""},
		{"a task outside the plan has its own place", "x:outside a b", "a>x b>a", "x", "a", "b"},
		{"a cycle is later than anything with an order", "a b c d", "b>c c>b d>c", "a", "", "b c d"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := BuildGraph(gtSteps(t, tc.steps), gtEdges(tc.edges))
			got := map[string][]string{}
			for _, f := range g.Steps {
				got[f.Column] = append(got[f.Column], f.ID)
			}
			require.Equal(t, tc.now, strings.Join(got[ColumnNow], " "), "now")
			require.Equal(t, tc.next, strings.Join(got[ColumnNext], " "), "next")
			require.Equal(t, tc.then, strings.Join(got[ColumnThen], " "), "then")
		})
	}
}
