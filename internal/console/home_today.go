package console

// Home, the page (templates/home_shared.html's home-today): what the owner
// reads in five seconds and acts on in one.
//
//   - a greeting, and one sentence from the record: who works now and what
//     closed since the owner last pressed Caught up, with today's closed
//     tasks drawn against a usual day;
//   - the deck (home_deck.go): one decision at a time;
//   - what moved since then: the plans that moved most, each with its bar and
//     the part the span added;
//   - who works now, one line an agent, and what can start, with each task's
//     id to copy.
//
// Every part is one of the models that say the same thing elsewhere: what
// moved is the since view's read (since.go), who works and what can start are
// Now's (nowWork), what waits is the needs model. This file reads two counts
// of its own, for the momentum line, and nothing else. A read that fails
// costs its part, never the page.

import (
	"cmp"
	"context"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/diary"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/store"
)

const (
	// homeMovedShown is how many plans What moved names, homeCrewShown how
	// many live agents Running now lists, and homeHandShown how many tasks
	// Hand out next offers.
	homeMovedShown = 4
	homeCrewShown  = 6
	homeHandShown  = 4
)

// homeToday is the page.
type homeToday struct {
	// Greeting is the hour's, by the server's clock; inbox.js says it again
	// by the browser's.
	Greeting string
	// Says is the one sentence under it.
	Says     []homePiece
	Momentum *homeMomentum
	Deck     homeDeck
	Moved    homeMoved
	// Crew and Hand are nil when Now's model did not read.
	Crew *homeRunning
	Hand *homeHand
	// Quiet is the lines nothing counts: the gates on someone else and the
	// owner's upkeep.
	Quiet []homeRow
	// First says nothing at all is recorded yet: nothing waits, nothing
	// moved, nobody works and nothing can start.
	First bool
}

// homeMomentum is today's closed tasks against a usual day.
type homeMomentum struct {
	Today, Usual int
	// Fill and Mark place today's count and the usual day's on one track, in
	// percent of its length.
	Fill, Mark int
	// Words compares the two, "" while the usual day is still being read.
	Words string
}

// homeMoved is what moved since the owner last looked.
type homeMoved struct {
	// Span says what the section covers (the span constants of since.go).
	Span string
	// At is the stamp, zero before the first press; Ago how long ago, and
	// Days the local days since.
	At   time.Time
	Ago  string
	Days int
	// Unread says what moved could not be read, Uncounted that Closed could
	// not, and Quiet that nothing moved.
	Unread, Uncounted, Quiet bool
	Plans                    []homeMovedPlan
	// More counts the plans that moved beyond the ones named, Closed the
	// tasks closed as done in the span, and Outside the tasks outside any plan
	// that moved.
	More, Closed, Outside int
	// PlansHref and TasksHref lead to the screens that mark what is new, ""
	// where the level does not offer them.
	PlansHref, TasksHref string
	// Home is where Caught up lands, Shown what the page is drawn through.
	Home, Shown string
}

// homeMovedPlan is one plan that moved.
type homeMovedPlan struct {
	Dom, Project, Slug, Href string
	Closed, Total            int
	// Before and Added are the bar: the steps closed before the span and the
	// ones it added, in percent of the plan's steps.
	Before, Added float64
	// Gain is the steps the span closed, Line what else changed.
	Gain    int
	Line    string
	Shipped bool
	// Stalled marks a plan the briefing draws because it stopped moving: At
	// is then when a step of it last changed.
	Stalled bool
	At      time.Time
}

// homeRunning is who works now.
type homeRunning struct {
	Live int
	Rows []homeAgent
	More int
	// Href is the screen that shows them all, "" where the level has none.
	Href string
}

// homeAgent is one live agent, in a line.
type homeAgent struct {
	ID, Dom, Title, Project, Plan, Dur string
	Beat                               time.Time
	// Quiet marks an agent whose last sign is not fresh.
	Quiet bool
	// Face is its avatar, the one it wears on every screen (agent_face.go).
	Face bdFace
}

// homeHand is what can start now.
type homeHand struct {
	Rows []nowReadyVM
	N    int
	More int
	// Href is the Tasks list of everything that can start.
	Href string
}

// homeGreeting is the hour's greeting.
func homeGreeting(now time.Time) string {
	switch h := now.Local().Hour(); {
	case h < 5:
		return "Up late"
	case h < 12:
		return "Good morning"
	case h < 18:
		return "Good afternoon"
	}
	return "Good evening"
}

// homeTodayData reads and builds the page. since was taken before anything
// else was read (sinceShown).
func (s *Service) homeTodayData(r *http.Request, since *sinceView) (homeToday, homeData) {
	ctx := r.Context()
	now := time.Now().UTC()
	offer := s.linkOfferFor(ctx)
	day := homeToday{Greeting: homeGreeting(now)}

	// The parts that need nothing of each other are read side by side; all of
	// them are waited for below, whatever becomes of the page.
	workRead := soonErr(func() (nowData, error) { return s.nowWork(ctx, now, "") })
	rollupsRead := soonErr(func() ([]store.ProjectPlan, error) { return store.AllPlanRollups(ctx, s.db(ctx)) })
	movedRead := soon(func() homeMoved { return s.homeMovedOf(ctx, since, offer) })
	momentumRead := soon(func() *homeMomentum { return s.homeMomentumOf(r, now) })
	frameRead := soon(func() homeFrame { return s.homeFrameFor(ctx) })

	// Who works and what can start: Now's model, read once.
	live := map[string]bool{}
	work, werr := workRead()
	if werr != nil {
		s.logger.Warn("console: home: the work in motion", "error", werr)
	} else {
		for _, a := range work.Agents {
			live[a.ID] = true
		}
		day.Crew, day.Hand = homeRunningOf(work, offer), homeHandOf(work)
	}
	rollups, err := rollupsRead()
	if err != nil {
		s.logger.Warn("console: home: how the plans stand", "error", err)
	}

	// What waits, ranked, with the open card read in the same pass.
	later := homeLaterOf(r.URL.Query().Get(homeLaterParam))
	pick := strings.TrimSpace(r.URL.Query().Get(homeCardParam))
	var (
		deck  []homeRanked
		alive []string
	)
	q := s.homeQueueWith(r, func(items []needs.Item) string {
		rk := s.homeRankerFor(ctx, now, items, live, rollups)
		if !slices.ContainsFunc(items, func(it needs.Item) bool { return it.ID == pick }) {
			pick = ""
		}
		deck, alive = homeDeckOrder(items, rk, later, pick)
		if len(deck) == 0 {
			return ""
		}
		return deck[0].item.ID
	})
	q.now = now
	tend := s.homeTendCards(r, now, q.others)
	data := homeData{Home: homePath, Frame: frameRead()}
	s.homeLanes(&data, q, tend, "")
	day.Deck = homeDeckOf(q, deck, alive, pick, data.Count)
	data.Order = day.Deck.Order
	for _, c := range tend {
		// A line leads to the screen that tends it, or, where the level has
		// none, to its pane on the queue, which says so.
		row := homeTendRow(c)
		row.Dom = "ht-" + strings.TrimPrefix(row.Dom, "hq-")
		if offer.offers(c.Href) {
			row.Href = c.Href
		}
		day.Quiet = append(day.Quiet, row)
	}

	day.Moved, day.Momentum = movedRead(), momentumRead()
	day.Says = homeSaysOf(day)
	day.First = !since.recorded && day.Moved.Quiet && day.Deck.Cards == 0 &&
		(day.Crew == nil || day.Crew.Live == 0) && (day.Hand == nil || len(day.Hand.Rows) == 0)
	if day.First {
		// Nothing is recorded yet: the sentence says what this page is for.
		day.Says = []homePiece{{Text: "Your agents' work shows up here once the first one connects."}}
	}
	if day.First && len(day.Quiet) == 0 {
		data.Empty = homeRest() // the page is this alone, under the path while that shows
	}
	return day, data
}

// homeRunningOf is the live agents as lines, the freshest first (Now's order).
func homeRunningOf(work nowData, offer linkOffer) *homeRunning {
	out := &homeRunning{Live: len(work.Agents)}
	switch {
	case offer.offers(nowPath):
		out.Href = nowPath
	case offer.offers("/console/sessions"):
		out.Href = "/console/sessions"
	}
	for _, a := range work.Agents[:few(homeCrewShown, len(work.Agents))] {
		line := homeAgent{ID: a.ID, Dom: "hr-" + a.ID, Title: shownTitle(a.Title), Project: a.Project, Dur: a.Dur, Beat: a.Beat,
			Quiet: a.Fresh == "quiet", Face: a.face}
		for _, c := range a.Claims {
			if c.PlanSlug != "" {
				line.Plan = c.PlanSlug
				break
			}
		}
		out.Rows = append(out.Rows, line)
	}
	out.More = out.Live - len(out.Rows)
	return out
}

// homeHandOf is the first tasks an agent could claim this instant, in the
// ready lane's order (ready.go).
func homeHandOf(work nowData) *homeHand {
	rows := slices.Clone(work.UpNext[:few(homeHandShown, len(work.UpNext))])
	for i := range rows {
		rows[i].Why = homeHandWhy(rows[i].Why)
	}
	return &homeHand{Rows: rows, N: work.ReadyTotal, More: work.ReadyTotal - len(rows), Href: readyTasksHref("")}
}

// homeMovedOf is what moved in the since view's span, as Home draws it: the
// rows (homeMovedRows) and how many tasks closed.
func (s *Service) homeMovedOf(ctx context.Context, since *sinceView, offer linkOffer) homeMoved {
	moved, ok := since.told()
	m := homeMovedRows(since, moved, ok, offer, homeMovedShown)
	if m.Unread {
		return m
	}
	// The count the sentence says is the momentum line's own read from the
	// span's start (closed as done), so the two never disagree about what
	// closed.
	from, _ := since.span()
	if n, err := store.CountDoneSince(ctx, s.db(ctx), from); err != nil {
		s.logger.Warn("console: home: tasks closed in the span", "error", err)
		m.Uncounted = true
	} else {
		m.Closed = n
	}
	return m
}

// homeMovedRows is the plans that moved most in the since view's span, at
// most shown of them: by the steps the span closed, then by how many of
// their steps moved, then the latest. Home's What moved and the queue's
// briefing draw the same rows from it. It reads nothing: moved is the since
// view's one answer (sinceView.told), and ok whether that read.
func homeMovedRows(since *sinceView, moved diary.Changes, ok bool, offer linkOffer, shown int) homeMoved {
	now := since.now
	_, kind := since.span()
	m := homeMoved{Span: kind, Home: homePath, Shown: since.Shown()}
	if at := since.At(); !at.IsZero() {
		m.At, m.Ago, m.Days = at, agoPhraseAt(at, now), diary.SpanDays(at, now, time.Local)
	}
	if offer.offers("/console/plans") {
		m.PlansHref = "/console/plans"
	}
	if offer.offers("/console/tasks") {
		m.TasksHref = "/console/tasks"
	}
	if !ok {
		m.Unread = true
		return m
	}
	for _, t := range moved.Tasks {
		if t.Plan == "" {
			m.Outside++
		}
	}
	plans := slices.Clone(moved.Plans)
	gain := func(p diary.PlanChange) int { return max(p.End.Closed-p.Start.Closed, 0) }
	slices.SortStableFunc(plans, func(a, b diary.PlanChange) int {
		return cmp.Or(cmp.Compare(gain(b), gain(a)), cmp.Compare(len(b.Steps), len(a.Steps)), b.At.Compare(a.At))
	})
	for _, p := range plans[:few(shown, len(plans))] {
		row := homeMovedPlan{Dom: "hm-" + planAnchor(p.Project, p.Slug), Project: p.Project, Slug: p.Slug,
			Closed: p.End.Closed, Total: p.End.Total, Gain: gain(p), Line: homeMovedLine(p), Shipped: p.Shipped, At: p.At}
		if href := planHref(p.Project, p.Slug); offer.offers(href) {
			row.Href = href
		}
		if p.End.Total > 0 {
			before := min(p.Start.Closed, p.End.Closed)
			row.Before = homePct(before, p.End.Total)
			row.Added = homePct(p.End.Closed-before, p.End.Total)
		}
		m.Plans = append(m.Plans, row)
	}
	m.More = len(plans) - len(m.Plans)
	m.Quiet = len(moved.Plans)+len(moved.Tasks) == 0
	return m
}

// homePct is n of total in percent, to one decimal place.
func homePct(n, total int) float64 {
	return math.Round(float64(n)*1000/float64(total)) / 10
}

// homeMovedLine says what changed in a plan, in a few words: what its steps
// did, counted, then the step that moved last.
func homeMovedLine(p diary.PlanChange) string {
	if p.Shipped {
		return "Shipped: its last step closed"
	}
	var claimed, added, dropped, reopened, waits, answered int
	for _, t := range p.Steps {
		switch {
		case t.Created:
			added++
		case t.Claimed:
			claimed++
		case t.Dropped:
			dropped++
		case t.Reopened:
			reopened++
		}
		if t.WaitsOnOwner() {
			waits++
		}
		if t.Answered {
			answered++
		}
	}
	var parts []string
	say := func(n int, words string) {
		if n > 0 {
			parts = append(parts, strconv.Itoa(n)+" "+words)
		}
	}
	say(claimed, "claimed")
	say(added, "added")
	say(dropped, "dropped")
	say(reopened, "reopened")
	say(answered, "answered")
	if waits > 0 {
		parts = append(parts, plural(waits, "step waits", "steps wait")+" on you")
	}
	switch p.Drafted {
	case diary.DraftedApproved:
		parts = append(parts, "approved")
	case diary.DraftedPresented:
		parts = append(parts, "presented for your approval")
	case diary.DraftedCaptured:
		parts = append(parts, "captured")
	}
	if p.New && len(parts) == 0 {
		parts = append(parts, "new plan")
	}
	line := strings.Join(parts, ", ")
	if n := len(p.Steps); n > 0 {
		last := shownTitle(p.Steps[n-1].Title)
		if line != "" {
			line += " · "
		}
		line += "latest: " + last
	}
	return line
}

// homeSaysOf is the sentence under the greeting: who works now, and what
// closed in the span.
func homeSaysOf(day homeToday) []homePiece {
	var out []homePiece
	if c := day.Crew; c != nil {
		switch c.Live {
		case 0:
			out = append(out, homePiece{Text: "No agent is at work"})
		case 1:
			out = append(out, homePiece{Text: "1 agent", Href: c.Href, Strong: true}, homePiece{Text: " is at work"})
		default:
			out = append(out, homePiece{Text: strconv.Itoa(c.Live) + " agents", Href: c.Href, Strong: true}, homePiece{Text: " are at work"})
		}
	}
	if n := day.Deck.Now; n > 0 && len(out) > 0 {
		words := " decisions hold an agent up right now"
		if n == 1 {
			words = " decision holds an agent up right now"
		}
		out = append(out, homePiece{Text: ", and "}, homePiece{Text: strconv.Itoa(n), Strong: true}, homePiece{Text: words})
	}
	if len(out) > 0 {
		out = append(out, homePiece{Text: "."})
	}
	// What closed is said for the span since Caught up alone: the day's own
	// count is the meter beside the sentence, and the two are never one span
	// said twice.
	m := day.Moved
	if m.Unread || m.Uncounted {
		return out
	}
	if m.Span != spanCaughtUp && m.Span != spanLong {
		return out
	}
	if len(out) > 0 {
		out = append(out, homePiece{Text: " "})
	}
	if m.Closed > 0 {
		out = append(out, homePiece{Text: plural(m.Closed, "task", "tasks"), Strong: true}, homePiece{Text: " closed since you caught up "})
	} else {
		out = append(out, homePiece{Text: "Nothing closed since you caught up "})
	}
	return append(out, homePiece{Text: m.Ago, At: &m.At}, homePiece{Text: "."})
}

// homeMomentumOf is today's closed tasks against a usual day, both as the
// Diary counts them (closed as done; the median of the days before, with
// something in them), so the two screens never say two numbers. Nil when they
// do not read or there is nothing to draw. The usual day is a figure of the
// past: when none is at hand yet the page does not wait for it, and compares
// today with nothing rather than say there is none.
func (s *Service) homeMomentumOf(r *http.Request, now time.Time) *homeMomentum {
	ctx := r.Context()
	today, err := store.CountDoneSince(ctx, s.db(ctx), localMidnight(now))
	if err != nil {
		s.logger.Warn("console: home: tasks closed today", "error", err)
		return nil
	}
	before, known, err := s.usualDaySoon(ctx, dyMidnight(now))
	if err != nil {
		s.logger.Warn("console: home: tasks closed on a usual day", "error", err)
		return nil
	}
	usual := 0
	if before.Has {
		usual = before.TasksClosed
	}
	if today == 0 && usual == 0 {
		return nil
	}
	m := &homeMomentum{Today: today, Usual: usual}
	// The track is a quarter longer than the larger of the two, so the usual
	// day's mark has room on both sides.
	scale := float64(max(today, usual)) * 1.25
	m.Fill = int(math.Round(float64(today) * 100 / scale))
	m.Mark = int(math.Round(float64(usual) * 100 / scale))
	switch {
	case !known:
		m.Fill = 0
	case usual == 0:
		m.Words = "No usual day to compare with yet"
	case today > usual:
		m.Words = "Past a usual day's " + strconv.Itoa(usual)
	case today == usual:
		m.Words = "A usual day's " + strconv.Itoa(usual) + ", reached"
	default:
		m.Words = "A usual day closes " + strconv.Itoa(usual)
	}
	return m
}

// homeHandWhy is why a task is worth handing out, in the words that say
// something: the last step of a plan is reason enough alone, and "unblocks
// nothing" is no reason at all.
func homeHandWhy(why []readyWhy) []readyWhy {
	var out []readyWhy
	for _, y := range why {
		if y.Key == whyLastStep {
			return []readyWhy{y}
		}
		if y.Key == whyUnblocks && y.Text == whyNothing {
			continue
		}
		out = append(out, y)
	}
	return out
}
