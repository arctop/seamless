package ownerapi

// The Work board, a plan, the tasks, a task and the Diary's day. Each is the
// model the console draws, read through the phone's reach by the backend
// (internal/console/phone_read*.go): a count or an order here is the desk's.
// The handler checks the parameters, refuses a locked project by its name
// alone, and pages the lists.

import (
	"context"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/validate"
)

const (
	// workPage and workPageMax bound a page of plans or of tasks.
	workPage, workPageMax = 50, 200
	// The lenses of the plans board, and the windows of its shipped lens.
	lensPlans, lensShipped = "plans", "shipped"
	// firstDayBudget is how long a day's answer waits for the first recorded
	// day. With a locked project closed the read passes over every row of it
	// that is older than what the phone is shown, on every day the phone
	// turns to: past the budget the day is answered without it.
	firstDayBudget = 200 * time.Millisecond
)

// windows are the windows the shipped lens takes, the default first.
var windows = []string{"7d", "24h", "30d", "all"}

// scope reads a query's project: "" for every project, "global" for the
// global scope, else a name a project can have. It refuses a locked project
// this phone has not opened by its name alone, before anything of it is read.
func (h *Handler) scope(q *request, rc approval.PhoneReach, raw string, required bool) (string, bool) {
	switch {
	case raw == "" && required:
		refuseInput(q.w, bad(`"project" names the plan's project: global for the global scope`))
		return "", false
	case raw == "" || raw == validate.GlobalProject:
		return raw, true
	case !named(raw) || raw == validate.AllProjects:
		refuseInput(q.w, bad(`"project" must be a project's name, or global for the global scope`))
		return "", false
	case slices.Contains(rc.Locked, raw):
		refuseWith(q.w, wordLocked, Problem{Project: raw})
		return "", false
	}
	return raw, true
}

// servePlans is GET plans.
func (h *Handler) servePlans(q *request) {
	params, err := query(q.r, "project", "lens", "window", "limit", "after")
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	pg, err := paging(params, workPage, workPageMax)
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	lens, window := params["lens"], params["window"]
	if lens == "" {
		lens = lensPlans
	}
	if lens != lensPlans && lens != lensShipped {
		refuseInput(q.w, bad(`"lens" must be plans or shipped`))
		return
	}
	if window == "" {
		window = windows[0]
	}
	if !slices.Contains(windows, window) || (lens == lensPlans && params["window"] != "") {
		refuseInput(q.w, bad(`"window" is for the shipped lens: 24h, 7d, 30d or all`))
		return
	}
	rc, ok := h.reach(q)
	if !ok {
		return
	}
	project, ok := h.scope(q, rc, params["project"], false)
	if !ok {
		return
	}
	out, err := h.cfg.Backend.PhonePlans(q.ctx, project, lens, window)
	if err != nil {
		h.failed(q, "plans", err)
		return
	}
	rows, next, err := cut(out.Plans, pg, func(p PlanRow) string { return p.Project + "\x00" + p.Plan })
	if err != nil {
		refuse(q.w, wordCursor, "")
		return
	}
	out.Plans, out.Next = list(rows), next
	out.Projects, out.Locked, out.Unlocked = list(out.Projects), list(rc.Locked), list(rc.Open)
	if out.Counts == nil {
		out.Counts = map[string]int{}
	}
	answer(q.w, 200, out)
}

// servePlan is GET plan.
func (h *Handler) servePlan(q *request) {
	params, err := query(q.r, "project", "plan")
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	if !named(params["plan"]) {
		refuseInput(q.w, bad(`"plan" names the plan by its slug`))
		return
	}
	rc, ok := h.reach(q)
	if !ok {
		return
	}
	project, ok := h.scope(q, rc, params["project"], true)
	if !ok {
		return
	}
	out, err := h.cfg.Backend.PhonePlan(q.ctx, project, params["plan"])
	if err != nil {
		h.failed(q, "plan", err)
		return
	}
	out.Columns, out.Unlocked = list(out.Columns), list(rc.Open)
	boundPlan(&out)
	answer(q.w, 200, out)
}

// serveTasks is GET tasks.
func (h *Handler) serveTasks(q *request) {
	params, err := query(q.r, "project", "limit", "after")
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	pg, err := paging(params, workPage, workPageMax)
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	rc, ok := h.reach(q)
	if !ok {
		return
	}
	project, ok := h.scope(q, rc, params["project"], false)
	if !ok {
		return
	}
	out, err := h.cfg.Backend.PhoneTasks(q.ctx, project)
	if err != nil {
		h.failed(q, "tasks", err)
		return
	}
	// A task stands once in the list, so its id names its row.
	rows, next, err := cut(out.Tasks, pg, func(t TaskRow) string { return t.ID })
	if err != nil {
		refuse(q.w, wordCursor, "")
		return
	}
	out.Tasks, out.Next = list(rows), next
	out.Projects, out.Locked, out.Unlocked = list(out.Projects), list(rc.Locked), list(rc.Open)
	if out.Counts == nil {
		out.Counts = map[string]int{}
	}
	answer(q.w, 200, out)
}

// serveTask is GET task.
func (h *Handler) serveTask(q *request) {
	params, err := query(q.r, "id")
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	if !ulidForm.MatchString(params["id"]) {
		refuseInput(q.w, bad(`"id" must be a task's id`))
		return
	}
	rc, ok := h.reach(q)
	if !ok {
		return
	}
	out, err := h.cfg.Backend.PhoneTask(q.ctx, params["id"])
	if err != nil {
		h.failed(q, "task", err)
		return
	}
	boundTask(&out)
	out.Unlocked = list(rc.Open)
	answer(q.w, 200, out)
}

// serveDiary is GET diary.
func (h *Handler) serveDiary(q *request) {
	params, err := query(q.r, "day")
	if err != nil {
		refuseInput(q.w, err)
		return
	}
	day := params["day"]
	if day != "" && !dayForm.MatchString(day) {
		refuseInput(q.w, bad(`"day" must be a day as YYYY-MM-DD`))
		return
	}
	rc, ok := h.reach(q)
	if !ok {
		return
	}
	entry, err := h.cfg.Backend.PhoneDiary(q.ctx, day)
	if err != nil {
		h.failed(q, "diary", err)
		return
	}
	out := diaryOf(entry)
	boundDay(&out)
	// Where going back ends. The day is whole without it, so it costs no
	// answer, and no more time than firstDayBudget: a phone that is not told
	// goes on by the calendar.
	within, cancel := context.WithTimeout(q.ctx, firstDayBudget)
	first, err := h.cfg.Backend.PhoneDiaryFirst(within)
	late := within.Err() != nil
	cancel()
	switch {
	case err != nil && late:
		h.cfg.Logger.Debug("ownerapi: the first recorded day took too long", "error", err)
	case err != nil:
		h.cfg.Logger.Warn("ownerapi: the first recorded day", "error", err)
	default:
		out.First = Day(first)
	}
	out.Locked, out.Unlocked = list(rc.Locked), list(rc.Open)
	answer(q.w, 200, out)
}
