package console

// One "since you caught up" for the whole console (plan:console-next, step
// P4). The owner's last-seen stamp is the server's (store/last_seen.go), one
// for every browser and device, and it moves only when the owner presses
// Caught up: POST /console/since. From it come the Overview's line (the six
// counts, GET /console/since), a plan's change line on its card and its
// page, and the "new" mark on a plan's card and on a row of Tasks.
//
// What moved is internal/diary's span since a moment (diary.Since): task
// transitions and plan events replayed against the task rows, through the
// request's handle, so a locked project's work is absent. It reads no usage
// and checks no feature: the line and the marks are there with the Diary
// off. No model writes anything.
//
// A page reaches it as $.Since (pageData.Since, set for every page by
// withChrome). Nothing is read until a template asks: the stamp is one
// settings read, and what moved is read once per request, the first time a
// card or a row asks, however many ask after it.

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/diary"
	"github.com/arctop/seamless/internal/store"
)

// sinceMaxAge bounds "since you caught up": past it the span is no longer a
// useful frame, so a stamp older than it draws no counts, no line and no
// mark, and the Overview only offers Caught up again. A press from a page
// drawn longer ago than it is refused.
const sinceMaxAge = 90 * 24 * time.Hour

// sinceView is one request's read of the stamp and of what moved since it.
// Its methods answer on a nil view as on one with no stamp: no line and no
// mark.
type sinceView struct {
	now   time.Time
	stamp func() (time.Time, bool)
	read  func(from, now time.Time) (diary.Changes, bool)

	stamped bool
	at      time.Time
	found   bool

	loaded bool
	moved  diary.Changes
	plans  map[string]diary.PlanChange
	tasks  map[string]diary.TaskChange
}

// sinceFor is the request's since view. It reads nothing yet. A stamp or a
// span that does not read costs the line and the marks, never the page.
func (s *Service) sinceFor(ctx context.Context) *sinceView {
	return &sinceView{
		now: time.Now().UTC(),
		stamp: func() (time.Time, bool) {
			at, found, err := store.LastSeen(ctx, s.db(ctx))
			if err != nil {
				s.logger.Warn("console: last-seen stamp", "error", err)
				return time.Time{}, false
			}
			return at, found
		},
		read: func(from, now time.Time) (diary.Changes, bool) {
			c, err := diary.Since(ctx, s.db(ctx), from, now)
			if err != nil {
				s.logger.Warn("console: what moved since the stamp", "error", err)
				return diary.Changes{}, false
			}
			return c, true
		},
	}
}

// mark reads the stamp once.
func (v *sinceView) mark() (time.Time, bool) {
	if v == nil {
		return time.Time{}, false
	}
	if !v.stamped {
		v.stamped = true
		v.at, v.found = v.stamp()
	}
	return v.at, v.found
}

// Found reports whether the owner has ever pressed Caught up.
func (v *sinceView) Found() bool {
	_, ok := v.mark()
	return ok
}

// At is the stamp, zero before the first press.
func (v *sinceView) At() time.Time {
	at, _ := v.mark()
	return at
}

// Fresh reports a stamp the console counts from: set, and no older than
// sinceMaxAge.
func (v *sinceView) Fresh() bool {
	at, ok := v.mark()
	return ok && v.now.Sub(at) <= sinceMaxAge
}

// Ms is the stamp in Unix milliseconds, as the page names it for shell.js.
func (v *sinceView) Ms() int64 { return v.At().UnixMilli() }

// changes reads what moved since a fresh stamp, once.
func (v *sinceView) changes() {
	if v == nil || v.loaded {
		return
	}
	v.loaded = true
	if !v.Fresh() {
		return
	}
	c, ok := v.read(v.at, v.now)
	if !ok {
		return
	}
	v.moved = c
	v.plans = make(map[string]diary.PlanChange, len(c.Plans))
	for _, p := range c.Plans {
		v.plans[planKey(p.Project, p.Slug)] = p
	}
	v.tasks = make(map[string]diary.TaskChange, len(c.Tasks))
	for _, t := range c.Tasks {
		v.tasks[t.ID] = t
	}
}

// planSince is a plan's change since the stamp as its card draws it: the
// line (diary.SinceLine) and when the plan last changed. ID keys the line's
// element, so a live morph puts it in and takes it out without rewriting the
// card around it.
type planSince struct {
	ID   string    `json:"-"`
	Line string    `json:"line"`
	At   time.Time `json:"at"`
}

// plan is the change of one plan, nil when it did not move.
func (v *sinceView) plan(project, slug string) *planSince {
	v.changes()
	if v == nil {
		return nil
	}
	p, ok := v.plans[planKey(project, slug)]
	if !ok || p.Line == "" {
		return nil
	}
	return &planSince{ID: "since-" + planAnchor(project, slug), Line: p.Line, At: p.At}
}

// planSinceCard is a plan's card with its change since the stamp. The
// templates that draw a card (plan_shared.html) ask every card for Since: a
// card handed over as it is answers nil (planTimelineVM.Since), one that went
// through Card answers its plan's change.
type planSinceCard struct {
	planTimelineVM
	since *planSince
}

// Since is the card's change since the stamp, nil when its plan did not move.
func (c planSinceCard) Since() *planSince { return c.since }

// Since is nil on a card nobody asked the since view about.
func (tl planTimelineVM) Since() *planSince { return nil }

// Card is tl with its plan's change since the stamp.
func (v *sinceView) Card(tl planTimelineVM) *planSinceCard {
	return &planSinceCard{planTimelineVM: tl, since: v.plan(tl.Project, tl.Slug)}
}

// plansMoved counts the cards whose plan moved since the stamp.
func (v *sinceView) plansMoved(cards []planTimelineVM) int {
	n := 0
	for _, tl := range cards {
		if v.plan(tl.Project, tl.Slug) != nil {
			n++
		}
	}
	return n
}

// projectSince is what one project did since the stamp, as its Plans & tasks
// tab draws it above its cards (plan_shared.html's project-since): each plan
// that moved with its line, most recent change first, then what its tasks
// outside a plan did.
type projectSince struct {
	Plans []projectSincePlan
	// More is how many plans moved past the ones listed.
	More int
	// Tasks is what the project's tasks outside a plan did
	// (diary.SinceTasksLine), "" when none moved.
	Tasks string
}

// projectSincePlan is one plan's line in a project's digest. Jump says the
// plan still has open steps, so its card is on the tab to jump to.
type projectSincePlan struct {
	Slug string
	Line string
	Jump bool
}

// projectSinceRows is how many plans a project's digest lists.
const projectSinceRows = 6

// Project is what the project slug did since the stamp, nil when nothing of
// it moved.
func (v *sinceView) Project(slug string) *projectSince {
	v.changes()
	if v == nil {
		return nil
	}
	var out projectSince
	for _, p := range v.moved.Plans {
		if p.Project != slug || p.Line == "" {
			continue
		}
		if len(out.Plans) == projectSinceRows {
			out.More++
			continue
		}
		out.Plans = append(out.Plans, projectSincePlan{Slug: p.Slug, Line: p.Line,
			Jump: p.End.Total > 0 && p.End.Closed < p.End.Total})
	}
	var loose []diary.TaskChange
	for _, t := range v.moved.Tasks {
		if t.Project == slug && t.Plan == "" {
			loose = append(loose, t)
		}
	}
	out.Tasks = diary.SinceTasksLine(loose)
	if len(out.Plans) == 0 && out.Tasks == "" {
		return nil
	}
	return &out
}

// taskSinceRow is a row of the Tasks list with its "new" mark. The row
// template asks every row for SinceNew: a row handed over as it is answers ""
// (taskListRow.SinceNew).
type taskSinceRow struct {
	taskListRow
	what string
}

// SinceNew is the mark's title: what the task did since the stamp ("Claimed
// since you caught up"), "" when it did not move.
func (r taskSinceRow) SinceNew() string { return r.what }

// SinceNew is "" on a row nobody asked the since view about.
func (r taskListRow) SinceNew() string { return "" }

// Task is row with its "new" mark.
func (v *sinceView) Task(row taskListRow) *taskSinceRow {
	return &taskSinceRow{taskListRow: row, what: v.taskWhat(row.ID)}
}

// taskWhat is the mark's title for the task id, "" when it did not move.
func (v *sinceView) taskWhat(id string) string {
	v.changes()
	if v == nil {
		return ""
	}
	c, ok := v.tasks[id]
	if !ok {
		return ""
	}
	return sinceUpper(c.What()) + " since you caught up"
}

// sinceUpper is s with its first letter in upper case.
func sinceUpper(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if size == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[size:]
}

// sinceJSON is GET /console/since's answer. Since is the span's start: t
// when the request named one, else the owner's stamp. It is absent, with the
// counts and the plans, when there is no span to report: no stamp yet, or
// one older than sinceMaxAge. CaughtUp is the stamp whatever the span.
type sinceJSON struct {
	Since    *time.Time `json:"since,omitempty"`
	CaughtUp *time.Time `json:"caughtUp,omitempty"`
	*store.ActivitySince
	// Plans is every plan that moved in the span, most recent change first,
	// each with its line.
	Plans []diary.PlanChange `json:"plans,omitempty"`
}

// sinceDigest answers GET /console/since: what the fleet recorded since the
// owner last pressed Caught up, as the Overview's six counts and each moved
// plan's change line. JSON only: the page renders it. ?t=<unix ms> asks for
// another span's start instead; a present t that is malformed, in the future
// or older than sinceMaxAge is a 400 naming the problem, never a silently
// substituted default.
func (s *Service) sinceDigest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := s.sinceFor(ctx)
	now := v.now
	var out sinceJSON
	if at, ok := v.mark(); ok {
		out.CaughtUp = &at
	}
	var since time.Time
	if asked, named := r.URL.Query()["t"]; named {
		ms, err := strconv.ParseInt(asked[0], 10, 64)
		if err != nil || ms <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "t must be a unix time in milliseconds"})
			return
		}
		since = time.UnixMilli(ms).UTC()
		if since.After(now) || now.Sub(since) > sinceMaxAge {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "t must be in the past 90 days"})
			return
		}
	} else if v.Fresh() {
		since = v.at
	} else {
		writeJSON(w, http.StatusOK, out)
		return
	}
	db := s.db(ctx)
	act, err := store.GetActivitySince(ctx, db, since, now)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	moved, err := diary.Since(ctx, db, since, now)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	out.Since, out.ActivitySince, out.Plans = &since, &act, moved.Plans
	writeJSON(w, http.StatusOK, out)
}

// sinceCaughtUp is POST /console/since: the owner presses Caught up, and
// the stamp moves to now. The console's own forms name no other moment: a
// page that is open is live, and a hidden field holding the time it was
// drawn would change with every render, so every live refresh would write.
// A caller that showed the owner an older state says so with at (a time, as
// core.FormatTime or RFC 3339 writes it): the stamp then moves to at, never
// later than now. The stamp never moves back: a press for a moment before
// the stamp writes nothing and says so. An at that is no time, or older than
// sinceMaxAge, is refused. Wrapped in ownerHands in Register: what the owner
// has seen is the owner's to say, so an agent's process cannot mark its own
// work as seen.
func (s *Service) sinceCaughtUp(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	through := now
	if raw := strings.TrimSpace(r.PostFormValue("at")); raw != "" {
		t, err := core.ParseTime(raw)
		if err != nil || t.IsZero() {
			s.formError(w, r, http.StatusBadRequest, "at must be a time: the moment the owner has seen the console through")
			return
		}
		if now.Sub(t) > sinceMaxAge {
			s.formError(w, r, http.StatusBadRequest, "at must be in the past 90 days")
			return
		}
		if t.Before(now) {
			through = t
		}
	}
	mark, err := store.MarkLastSeen(r.Context(), s.writeDB(), through)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if wantsJSON(r) {
		out := map[string]any{"caughtUp": mark.At, "moved": mark.Moved}
		if mark.HadPrevious {
			out["previous"] = mark.Previous
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	msg := "Caught up."
	if !mark.Moved {
		msg = "Already caught up through a later moment."
	}
	http.Redirect(w, r, ownerNext(r.PostFormValue("next"), "/console/?notice="+url.QueryEscape(msg), "notice", msg), http.StatusSeeOther)
}
