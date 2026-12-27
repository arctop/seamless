package console

// One "since you caught up" for the whole console (plan:console-next, step
// P4). The owner's last-seen stamp is the server's (store/last_seen.go), one
// for every browser and device, and it moves only when the owner presses
// Caught up: POST /console/since. From it come Home's line (the six
// counts, GET /console/since), a plan's change line on its card and its
// page, and the "new" mark on a plan's card and on a row of Tasks.
//
// What moved is internal/diary's span since a moment (diary.Since): task
// transitions and plan events replayed against the task rows, through the
// request's handle, so a locked project's work is absent. It reads no usage
// and checks no feature: the line and the marks are there with the Diary
// off. No model writes anything. What the owner moved last, from the console,
// is left out of the lines and the marks (diary.Changes.News).
//
// A page reaches it as $.Since (pageData.Since, set by withChrome for every
// page whose handler did not). Nothing is read until a template asks: the
// stamp is one settings read, and what moved is read once per request, the
// first time a card or a row asks, however many ask after it, and over what
// the page shows alone (over: the board's plans, a plan, a project, the
// listed tasks).
//
// A page with a Caught up button posts at, the newest thing it had drawn
// (shows), and a press marks as seen what the page showed: a page that holds
// its updates back, while the owner types in it, keeps the at it was drawn
// with, and what it did not show stays new.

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
// mark, and Home only offers Caught up again. A press from a page
// drawn longer ago than it is refused.
const sinceMaxAge = 90 * 24 * time.Hour

// sinceRecent is the span told where there is no stamp to count from, and
// sinceLongDays the longest one called "since you caught up": a longer one is
// named by its length (span).
const (
	sinceRecent   = 24 * time.Hour
	sinceLongDays = 14
)

// sinceView is one request's read of the stamp and of what moved since it.
// Its methods answer on a nil view as on one with no stamp: no line and no
// mark.
type sinceView struct {
	now   time.Time
	stamp func() (time.Time, bool)
	read  func(from, now time.Time, scope store.SinceScope) (diary.Changes, bool)

	// scope is what the page asks about (over); nothing says the page shows
	// none of it, so there is nothing to read.
	scope   store.SinceScope
	nothing bool
	// shown is what the page's Caught up posts as at (shows); recorded says
	// anything at all is recorded that it could name.
	shown    string
	recorded bool

	stamped bool
	at      time.Time
	found   bool

	loaded bool
	failed bool // what moved did not read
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
		read: func(from, now time.Time, scope store.SinceScope) (diary.Changes, bool) {
			c, err := diary.SinceIn(ctx, s.db(ctx), from, now, scope)
			if err != nil {
				s.logger.Warn("console: what moved since the stamp", "error", err)
				return diary.Changes{}, false
			}
			return c.News(), true // what the owner did here is no news to the owner
		},
	}
}

// sinceShown is sinceFor for a page that has a Caught up button: it also
// reads the moment the page is drawn through, so the handler calls it before
// it reads anything the page shows. That moment is the newest counted
// record's, not the clock's: a refresh that brings nothing new writes the
// same bytes, and a live morph then touches nothing. Where nothing is
// recorded yet it is the epoch, and where it does not read, the moment of
// the request.
func (s *Service) sinceShown(ctx context.Context) *sinceView {
	v := s.sinceFor(ctx)
	at, found, err := store.NewestCounted(ctx, s.db(ctx))
	v.recorded = found || err != nil
	switch {
	case err != nil:
		s.logger.Warn("console: what the page is drawn through", "error", err)
		at = v.now
	case !found:
		at = time.Unix(0, 0)
	case at.After(v.now): // a clock set back: never later than the page
		at = v.now
	}
	v.shown = core.FormatTime(at)
	return v
}

// Shown is the at a Caught up form posts, "" on a page that never said what
// it is drawn through (sinceShown).
func (v *sinceView) Shown() string {
	if v == nil {
		return ""
	}
	return v.shown
}

// over narrows what the view reads to what its page shows. A scope that names
// nothing (a list with no row) leaves nothing to read.
func (v *sinceView) over(scope store.SinceScope) *sinceView {
	v.scope = scope
	v.nothing = len(scope.Tasks)+len(scope.Plans)+len(scope.Projects) == 0
	return v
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
	if v.nothing || !v.Fresh() {
		return
	}
	c, ok := v.read(v.at, v.now, v.scope)
	if !ok {
		v.failed = true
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

// The spans sinceView.span tells.
const (
	spanCaughtUp = "caught-up" // since the stamp
	spanLong     = "long"      // since the stamp, more than sinceLongDays ago
	spanNever    = "never"     // the last day: the owner never pressed Caught up
	spanTooOld   = "too-old"   // the last day: the stamp is older than sinceMaxAge
)

// span is what a page that tells a whole span tells (Home's briefing): from
// the stamp while the console counts from it, so its sentences and every
// other page's lines say the same of a plan, and the last day otherwise. kind
// says which, in the span constants.
func (v *sinceView) span() (from time.Time, kind string) {
	at, found := v.mark()
	switch {
	case !found:
		return v.now.Add(-sinceRecent), spanNever
	case !v.Fresh():
		return v.now.Add(-sinceRecent), spanTooOld
	case diary.SpanDays(at, v.now, time.Local) > sinceLongDays:
		return at, spanLong
	}
	return at, spanCaughtUp
}

// told is everything that moved in span, ok false when it did not read. From
// the stamp it is the read every line and mark of the page shares.
func (v *sinceView) told() (moved diary.Changes, ok bool) {
	from, kind := v.span()
	if kind == spanCaughtUp || kind == spanLong {
		v.changes()
		return v.moved, !v.failed
	}
	return v.read(from, v.now, store.SinceScope{})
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
// it moved. A view nobody has read yet reads that project alone.
func (v *sinceView) Project(slug string) *projectSince {
	if v == nil {
		return nil
	}
	if !v.loaded {
		v.over(store.SinceScope{Projects: []string{slug}})
	}
	v.changes()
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
// owner last pressed Caught up, as Home's six counts and each moved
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
// what the page showed is seen. at is the moment that page showed everything
// through (a time, as core.FormatTime or RFC 3339 writes it; the console's
// forms post sinceView.Shown). The stamp moves to now when nothing counted
// was recorded after at, and else to the first thing that was, which so
// stays new, with all that followed: what the stamp counts is what the page
// had not shown, and the line says when the owner pressed whenever the page
// was up to date. Without an at the stamp moves to now (a caller that shows
// no page, or a page drawn before its form posted one). An at that is no
// time, or in the future, is refused, and so is one that would leave a stamp
// older than sinceMaxAge. The stamp never moves back: a press that would
// writes nothing and says so. Wrapped in ownerHands in Register: what the
// owner has seen is the owner's to say, so an agent's process cannot mark its
// own work as seen.
func (s *Service) sinceCaughtUp(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := time.Now().UTC()
	through, unseen := now, false
	if raw := strings.TrimSpace(r.PostFormValue("at")); raw != "" {
		t, err := core.ParseTime(raw)
		if err != nil || t.IsZero() {
			s.formError(w, r, http.StatusBadRequest, "at must be a time: the moment the owner has seen the console through")
			return
		}
		if t.After(now) {
			s.formError(w, r, http.StatusBadRequest, "at must be in the past: the moment the owner has seen the console through")
			return
		}
		next, found, err := store.FirstCountedAfter(ctx, s.db(ctx), t, now)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if found {
			through, unseen = next, true
		}
		if now.Sub(through) > sinceMaxAge {
			s.formError(w, r, http.StatusBadRequest, "at must be in the past 90 days: more than that was recorded after it")
			return
		}
	}
	mark, err := store.MarkLastSeen(ctx, s.writeDB(), through)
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
	switch {
	case !mark.Moved:
		msg = "Already caught up through a later moment."
	case unseen:
		msg = "Caught up with what this page showed. What came after it is still new."
	}
	http.Redirect(w, r, ownerNext(r.PostFormValue("next"), homePath+"?notice="+url.QueryEscape(msg), "notice", msg), http.StatusSeeOther)
}
