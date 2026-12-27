package console

// The ready lane (plan:console-next, step P3): what an agent could start now,
// as Home's Can start now and Now's Up next list it. The owner reads it
// to decide what to hand out, so it is ordered by stored facts instead of by
// age alone:
//
//  1. the last open step of a plan: closing it finishes the plan;
//  2. a step of a stalled plan (planStalled, the board's own mark);
//  3. what unblocks the most unfinished tasks through the whole chain
//     (waitingBehind, the graph pass's count);
//  4. the oldest.
//
// Tasks have no priority, and this adds none: each row says which of the
// facts put it there (readyWhy). The order is this lane's alone. The agents'
// queue (store.ReadyTasks behind tasks_ready and the briefing) and the Tasks
// list stay oldest first, and the lane says so (readyOrderNote).
//
// The reads are one statement for the ready tasks and one for the tasks
// behind all of them, however many are ready, beside the plan rollups the
// page has already read. All go through the request's handle.

import (
	"cmp"
	"context"
	"fmt"
	"html/template"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// readyOrderNote is the lane's line about its own order, on both pages.
const readyOrderNote = "Last steps first, then stalled plans, then what unblocks most, then age. " +
	"Agents claim in their own order, oldest first."

// readyWhy is one of the facts that put a row where it stands in the ready
// lane, in a few words.
type readyWhy struct {
	// Key names the fact: one of the why keys below.
	Key string `json:"key"`
	// Text is what the row says ("unblocks 3").
	Text string `json:"text"`
	// tone is the color its words take in the row, "" for the row's own, and
	// title says it in full (workWhy).
	tone, title string
}

// The why keys.
const (
	whyLastStep = "last-step"
	whyStalled  = "stalled"
	whyUnblocks = "unblocks"
)

// readyPlan is what the lane reads of a ready step's plan.
type readyPlan struct {
	last        bool // one step is unfinished, so a ready one is the last
	only        bool // and the plan never had another
	stalledDays int  // how long the plan has stalled, 0 for one that has not
}

// readyPlansOf judges each unfinished plan as of now, by nowPlanKey: started
// is every task in progress, whose live claims are what keeps a plan from
// being stalled.
func readyPlansOf(rollups []store.ProjectPlan, started []core.Task, now time.Time) map[string]readyPlan {
	held := map[string]int{}
	for _, t := range started {
		if t.PlanSlug != "" && t.ClaimLive(now) {
			held[nowPlanKey(t.ProjectSlug, t.PlanSlug)]++
		}
	}
	out := make(map[string]readyPlan, len(rollups))
	for _, p := range rollups {
		key, open := nowPlanKey(p.Project, p.Slug), p.StepsLeft()
		_, days := planStalled(p.LastActivity, now, open, held[key])
		out[key] = readyPlan{last: open == 1, only: p.Total == 1, stalledDays: days}
	}
	return out
}

// readyBefore is the lane's order over rows that come oldest first: a stable
// sort by it leaves the oldest first among equals.
func readyBefore(a, b nowReadyVM) int {
	first := func(a, b bool) int {
		switch {
		case a == b:
			return 0
		case a:
			return -1
		}
		return 1
	}
	return cmp.Or(first(a.LastStep, b.LastStep), first(a.StalledDays > 0, b.StalledDays > 0),
		cmp.Compare(b.Unblocks, a.Unblocks))
}

// readyLane is the tasks of scope an agent could start now, in the lane's
// order: the first limit of them, each with why it is there, and how many
// there are in all. A task that only a locked project's work blocks reads as
// ready on the request's handle, which hides the blocker; it is left out, as
// the Tasks list counts it as blocked.
//
// What each row unblocks is counted for every ready task, since the count
// orders them. A read that fails costs the lane that count, in its order and
// on its rows, and nothing else.
func (s *Service) readyLane(ctx context.Context, now time.Time, scope string, rollups []store.ProjectPlan, started []core.Task, limit int) ([]nowReadyVM, int, error) {
	ready, err := store.AllReadyTasks(ctx, s.db(ctx))
	if err != nil {
		return nil, 0, fmt.Errorf("ready tasks: %w", err)
	}
	lockedBlocked, err := s.lockedBlockedIDs(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("ready tasks a locked project blocks: %w", err)
	}
	judged := readyPlansOf(rollups, started, now)
	var (
		rows []nowReadyVM
		ids  []string
	)
	for _, t := range ready {
		if !nowInScope(scope, t.ProjectSlug) || slices.Contains(lockedBlocked, t.ID) {
			continue
		}
		row := nowReadyVM{ID: t.ID, Title: t.Title, Project: t.ProjectSlug, PlanSlug: t.PlanSlug, Created: t.CreatedAt}
		if t.PlanSlug != "" {
			plan := judged[nowPlanKey(t.ProjectSlug, t.PlanSlug)]
			row.LastStep, row.onlyStep, row.StalledDays = plan.last, plan.only, plan.stalledDays
		}
		rows, ids = append(rows, row), append(ids, t.ID)
	}
	behind, err := s.waitingBehind(ctx, ids)
	if err != nil {
		s.logger.Warn("console: what the ready tasks unblock", "error", err)
	}
	for i := range rows {
		rows[i].Unblocks = len(behind[rows[i].ID])
	}
	slices.SortStableFunc(rows, readyBefore)
	total := len(rows)
	rows = rows[:min(limit, total)]
	for i := range rows {
		rows[i].Why = rows[i].why(err == nil)
	}
	return rows, total, nil
}

// why is the row's facts in the order the lane sorts by them. counted says
// what it unblocks was read: an unread count is not "nothing".
func (r nowReadyVM) why(counted bool) []readyWhy {
	var out []readyWhy
	switch {
	case r.onlyStep: // an approved plan's tracking task, before its steps are filed
		out = append(out, readyWhy{Key: whyLastStep, Text: "only step of plan:" + r.PlanSlug, tone: "ok",
			title: "The plan has no other step: closing this one finishes it"})
	case r.LastStep:
		out = append(out, readyWhy{Key: whyLastStep, Text: "last step of plan:" + r.PlanSlug, tone: "ok",
			title: "Every other step of the plan is closed: closing this one finishes it"})
	}
	if r.StalledDays > 0 {
		out = append(out, readyWhy{Key: whyStalled, Text: fmt.Sprintf("stalled %dd", r.StalledDays),
			title: fmt.Sprintf("Its plan has open steps, none in progress, and nothing moved for %d days", r.StalledDays)})
	}
	switch {
	case !counted:
	case r.Unblocks > 0:
		out = append(out, readyWhy{Key: whyUnblocks, Text: fmt.Sprintf("unblocks %d", r.Unblocks), tone: "ok",
			title: plural(r.Unblocks, "unfinished task waits", "unfinished tasks wait") + " on this one, through the whole chain"})
	default:
		out = append(out, readyWhy{Key: whyUnblocks, Text: whyNothing,
			title: "No unfinished task this page can read waits on this one"})
	}
	return out
}

// whyNothing is the fact that is no reason: the JSON says it, a row does not.
const whyNothing = "unblocks nothing"

// workWhy draws why a work row stands where it does (workRow.Why) as one run
// of words, each fact's in full on hover; nothing for a row of a list that is
// not ordered by it.
func workWhy(w workRow) template.HTML {
	why := slices.DeleteFunc(slices.Clone(w.Why), func(y readyWhy) bool { return y.Text == whyNothing })
	if len(why) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<span class="row-why">`)
	for i, y := range why {
		if i > 0 {
			b.WriteString(" &middot; ")
		}
		b.WriteString(`<span data-why="` + y.Key + `"`)
		if y.tone != "" {
			b.WriteString(` class="` + y.tone + `"`)
		}
		b.WriteString(` title="` + template.HTMLEscapeString(y.title) + `">` + template.HTMLEscapeString(y.Text) + `</span>`)
	}
	b.WriteString(`</span>`)
	return template.HTML(b.String())
}
