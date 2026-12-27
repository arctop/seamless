package console

// Home with nothing selected: the owner's briefing (plan:console-next, I3).
//
// The pane shows what moved since the owner last pressed Caught up, what has
// waited on them longest, what stalled, and who works now. It is drawn, not
// told: the plans that moved are Home's own rows (a bar with the part the
// span added, the count, the latest step: homeMovedRows), what waits longest
// is three rows that open in the pane, a stalled plan is a row with where it
// stands, and only what has no shape of its own is a line of words.
// internal/diary composes those lines, and the sentences a JSON caller is
// answered (diary.Briefing); this file hands it the facts, each from the
// model that already says it elsewhere, so the pane agrees with the screens
// around it:
//
//   - what moved, from the one since view (since.go): the same read as a
//     plan's "since you caught up" line, over the same span;
//   - what waits and what nobody is on, from the items the rail beside it
//     draws (homeRead.items);
//   - who works and what can start, from Now's model (nowWork), its ready
//     rows in its order;
//   - which plans stalled, by the board's rule (planStalled).
//
// Under the sentences: what can start now, with each task's id to copy, and,
// while the Diary is on, yesterday's four figures as that day's own line has
// them (diaryTook). With the Diary off nothing here is a usage figure.
//
// Everything reads through the request's handle, so what this reader may not
// see is absent. A read that fails costs its part, never the page.

import (
	"cmp"
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/diary"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/store"
)

const (
	// homeReadyShown is how many of the tasks that can start now the briefing
	// lists; the rest are counted, and all of them are on Tasks.
	homeReadyShown = 5
	// homeBriefMoved is how many plans that moved the briefing draws,
	// homeBriefWaits how many of the things that waited longest, and
	// homeBriefStalled how many plans that stalled.
	homeBriefMoved   = 5
	homeBriefWaits   = 3
	homeBriefStalled = 3
)

// homeBrief is the pane.
type homeBrief struct {
	// First is how the page fills, instead of everything below, while
	// nothing at all is recorded.
	First *emptyState
	// Span says what the sentences cover (the span constants of since.go),
	// Quiet that nothing at all was recorded in it.
	Span  string
	Quiet bool
	// At is the stamp, zero before the first press; Ago how long ago, and
	// Days the local days since.
	At   time.Time
	Ago  string
	Days int
	// Unread says what moved could not be read: the pane says so and tells
	// the rest.
	Unread bool
	// Says is the briefing as sentences, and More the line that counts the
	// plans they have no room for: what a JSON caller reads. The pane draws
	// the parts below instead, from the same facts.
	Says []homeSays
	More *homeSays
	// Moved is the plans that moved, as Home's rows; Waits what has waited on
	// the owner longest, the longest first, with WaitsMore the rest of what
	// waits; Stalled the plans that stopped moving in the span, with
	// StalledMore the rest of them; Lines the sentences that have no row: what
	// moved outside plans, or what else was recorded, and who works now.
	Moved       homeMoved       `json:"-"`
	Waits       []homeBriefWait `json:"-"`
	WaitsMore   int             `json:"-"`
	Stalled     []homeMovedPlan `json:"-"`
	StalledMore int             `json:"-"`
	Lines       []homeSays      `json:"-"`
	// Ready is what an agent could claim this instant, in Now's order, and
	// ReadyN how many there are in all. ReadyRead is false when neither read.
	Ready     []nowReadyVM
	ReadyN    int
	ReadyMore int
	ReadyRead bool
	// Yesterday is that day's line, nil while the Diary is off.
	Yesterday *homeYesterday
	// Home is where Caught up lands, Shown what the page is drawn through.
	Home, Shown string
}

// homeSays is a sentence as the pane draws it.
type homeSays struct {
	ID, About, Icon string
	Pieces          []homePiece
}

// homeBriefWait is one thing that has waited on the owner, as the briefing
// draws it: what it is, where, and since when. Its link opens it in the pane.
type homeBriefWait struct {
	Dom, Href    string
	Icon, Label  string
	Title, Where string
	Since        time.Time
}

// homePiece is a run of a sentence: words, a link, or an age whose hover
// tells the moment. Strong marks a figure (Home's greeting).
type homePiece struct {
	Text, Href string
	At         *time.Time
	Mono       bool
	Strong     bool `json:"-"`
}

// homeYesterday is yesterday as the Diary counts it.
type homeYesterday struct {
	Day, Href string
	Quiet     bool
	Figures   []dyFigure
}

// homeSaysIcons is a sentence's glyph by what it is about.
var homeSaysIcons = map[string]string{
	diary.SaysWaits: "flag", diary.SaysMoved: "map", diary.SaysShipped: "check", diary.SaysStalled: "timer",
	diary.SaysOutside: "list-checks", diary.SaysOther: "history", diary.SaysAgents: "terminal", diary.SaysMore: "map",
}

// homeBriefing reads and composes the briefing. since was taken before q was
// read (sinceShown), and its moment is the one every age is told from.
func (s *Service) homeBriefing(r *http.Request, q homeRead, since *sinceView) *homeBrief {
	ctx := r.Context()
	now := since.now
	from, kind := since.span()
	// Read side by side: none needs another, and all are waited for below.
	workRead := soonErr(func() (nowData, error) { return s.nowWork(ctx, now, "") })
	rollupsRead := soonErr(func() ([]store.ProjectPlan, error) { return store.AllPlanRollups(ctx, s.db(ctx)) })
	yesterdayRead := soon(func() *homeYesterday { return s.homeYesterdayLine(r, now) })
	b := &homeBrief{Span: kind, Home: homePath, Shown: since.Shown()}
	if at := since.At(); !at.IsZero() {
		b.At, b.Ago, b.Days = at, agoPhraseAt(at, now), diary.SpanDays(at, now, time.Local)
	}
	moved, ok := since.told()
	if !ok {
		b.Unread, moved = true, diary.Changes{From: from, To: now}
	}
	news := diary.News{Moved: moved}
	if ok && len(moved.Plans)+len(moved.Tasks) == 0 {
		if act, err := store.GetActivitySince(ctx, s.db(ctx), from, now); err != nil {
			s.logger.Warn("console: home: what else was recorded", "error", err)
		} else {
			news.Other = &act
		}
	}
	news.Waits, news.Loose = homeWaits(q.items)

	work, err := workRead()
	rollups, rollupsErr := rollupsRead()
	if err != nil {
		s.logger.Warn("console: home: the work in motion", "error", err)
	} else {
		b.ReadyRead, b.ReadyN = true, work.ReadyTotal
		b.Ready = work.UpNext[:min(homeReadyShown, len(work.UpNext))]
		b.ReadyMore = b.ReadyN - len(b.Ready)
		crew, claimed := homeCrew(work)
		news.Crew = &crew
		if rollupsErr != nil {
			s.logger.Warn("console: home: how the plans stand", "error", rollupsErr)
		} else {
			news.Plans = homeStands(rollups, claimed, now)
		}
	}

	brief := diary.Briefing(news)
	b.Quiet = brief.Quiet && ok
	for _, said := range brief.Sentences {
		b.Says = append(b.Says, homeSentence(said, now, q.offer))
	}
	if brief.More != nil {
		more := homeSentence(*brief.More, now, q.offer)
		b.More = &more
	}
	// What the pane draws. The lines are the sentences that are about no one
	// plan and no one item, which diary.Briefing always has room for.
	b.Moved = homeMovedRows(since, moved, ok, q.offer, homeBriefMoved)
	b.Waits, b.WaitsMore = homeBriefWaitsOf(q.items)
	b.Stalled, b.StalledMore = homeBriefStalledOf(news, q.offer)
	for _, said := range b.Says {
		switch said.About {
		case diary.SaysOutside, diary.SaysOther, diary.SaysAgents:
			b.Lines = append(b.Lines, said)
		}
	}
	b.Yesterday = yesterdayRead()
	if !since.recorded && b.Quiet && len(b.Ready) == 0 {
		b.First = homeRest()
	}
	return b
}

// homeWaits is the rail's items as the briefing takes them: what waits on the
// owner (the Waiting lane, whether a badge counts it or not), and the loose
// ends.
func homeWaits(items []needs.Item) (waits []diary.Waiting, loose []diary.LooseEnd) {
	for _, it := range items {
		plan := it.Value("plan")
		if homeKinds[it.Kind].Lane == homeLaneLoose {
			loose = append(loose, diary.LooseEnd{What: homeTitle(it), Project: it.Project, Plan: plan,
				Lapsed: it.Kind == needs.Lapsed, Since: it.Since})
			continue
		}
		what := homeTitle(it)
		if it.Kind == needs.Plans {
			what = "your approval of it" // the item is the plan itself
		}
		waits = append(waits, diary.Waiting{ID: it.ID, What: what, Project: it.Project, Plan: plan, Since: it.Since})
	}
	return waits, loose
}

// homeBriefWaitsOf is what has waited on the owner longest, the longest
// first: the Waiting lane's items (homeWaits' own rule), whether a badge
// counts them or not. more is how many others wait.
func homeBriefWaitsOf(items []needs.Item) (rows []homeBriefWait, more int) {
	var waits []needs.Item
	for _, it := range items {
		if homeKinds[it.Kind].Lane != homeLaneLoose {
			waits = append(waits, it)
		}
	}
	slices.SortStableFunc(waits, func(a, b needs.Item) int { return cmp.Or(a.Since.Compare(b.Since), cmp.Compare(a.ID, b.ID)) })
	for _, it := range waits[:few(homeBriefWaits, len(waits))] {
		k := homeKinds[it.Kind]
		rows = append(rows, homeBriefWait{Dom: "hb-w-" + strings.TrimPrefix(homeDom(it.ID), "hq-"), Href: homeItemHref(it.ID),
			Icon: k.Icon, Label: k.Label, Title: homeTitle(it), Where: homeWhere(it), Since: it.Since})
	}
	return rows, len(waits) - len(rows)
}

// homeBriefStalledOf is the plans that began to count as stalled in the span
// and did nothing else in it, the latest first: the plans diary.Briefing
// tells as stalled (a plan that moved, or that waits on the owner, is said
// where that is said). Each is a row of Home's own kind, with where the plan
// stands and since when nothing has moved.
func homeBriefStalledOf(news diary.News, offer linkOffer) (rows []homeMovedPlan, more int) {
	busy := map[store.PlanRef]bool{}
	for _, c := range news.Moved.Plans {
		busy[store.PlanRef{Project: c.Project, Slug: c.Slug}] = true
	}
	for _, w := range news.Waits {
		if w.Plan != "" {
			busy[store.PlanRef{Project: w.Project, Slug: w.Plan}] = true
		}
	}
	var stalled []diary.PlanStands
	for _, st := range news.Plans {
		if st.StalledAt.IsZero() || st.StalledAt.Before(news.Moved.From) || busy[st.Plan] {
			continue
		}
		stalled = append(stalled, st)
	}
	slices.SortStableFunc(stalled, func(a, b diary.PlanStands) int {
		return cmp.Or(b.StalledAt.Compare(a.StalledAt), cmp.Compare(a.Plan.Project, b.Plan.Project), cmp.Compare(a.Plan.Slug, b.Plan.Slug))
	})
	for _, st := range stalled[:few(homeBriefStalled, len(stalled))] {
		row := homeMovedPlan{Dom: "hb-s-" + planAnchor(st.Plan.Project, st.Plan.Slug), Project: st.Plan.Project, Slug: st.Plan.Slug,
			Closed: st.Steps.Closed, Total: st.Steps.Total, At: st.Last, Stalled: true}
		if href := planHref(st.Plan.Project, st.Plan.Slug); offer.offers(href) {
			row.Href = href
		}
		if st.Steps.Total > 0 {
			row.Before = homePct(st.Steps.Closed, st.Steps.Total)
		}
		rows = append(rows, row)
	}
	return rows, len(stalled) - len(rows)
}

// homeCrew is who works now, and how many steps of each plan a live claim
// holds.
func homeCrew(work nowData) (crew diary.Crew, claimed map[store.PlanRef]int) {
	claimed = map[store.PlanRef]int{}
	crew.Live = len(work.Agents)
	for _, a := range work.Agents {
		onPlan := false
		for _, c := range a.Claims {
			if c.PlanSlug != "" {
				onPlan = true
				claimed[store.PlanRef{Project: c.Project, Slug: c.PlanSlug}]++
			}
		}
		if onPlan {
			crew.OnPlans++
		}
	}
	for _, l := range work.Loose {
		if l.PlanSlug != "" && l.Word.Key == wordInProgress { // a quiet holder's live claim
			claimed[store.PlanRef{Project: l.Project, Slug: l.PlanSlug}]++
		}
	}
	return crew, claimed
}

// homeStands is how each unfinished plan stands, and since when it counts as
// stalled by the board's rule.
func homeStands(rollups []store.ProjectPlan, claimed map[store.PlanRef]int, now time.Time) []diary.PlanStands {
	var out []diary.PlanStands
	for _, p := range rollups {
		if p.Done >= p.Total {
			continue
		}
		ref := store.PlanRef{Project: p.Project, Slug: p.Slug}
		st := diary.PlanStands{Plan: ref, Steps: diary.Count{Closed: p.Done, Total: p.Total}, Last: p.LastActivity}
		if stalled, _ := planStalled(p.LastActivity, now, p.Total-p.Done, claimed[ref]); stalled {
			st.StalledAt = p.LastActivity.Add(planStalledAfter)
		}
		out = append(out, st)
	}
	return out
}

// homeSentence is said with its link's address and its ages in words. A
// screen this level does not show is named without a link.
func homeSentence(said diary.Sentence, now time.Time, offer linkOffer) homeSays {
	out := homeSays{ID: "hb-" + said.About, About: said.About, Icon: homeSaysIcons[said.About]}
	href := ""
	switch {
	case said.Plan != nil:
		out.ID = "hb-" + planAnchor(said.Plan.Project, said.Plan.Slug)
		href = planHref(said.Plan.Project, said.Plan.Slug)
	case said.Item != "":
		href = homeItemHref(said.Item)
	case said.About == diary.SaysOutside:
		href = "/console/tasks"
	case said.About == diary.SaysMore:
		href = "/console/plans"
	case said.About == diary.SaysAgents && offer.offers(nowPath):
		href = nowPath
	default:
		href = "/console/sessions"
	}
	if !offer.offers(href) {
		href = ""
	}
	for _, p := range said.Pieces {
		piece := homePiece{Text: p.Text}
		switch {
		case !p.At.IsZero():
			at := p.At
			piece.At, piece.Text = &at, homeAge(at, p.Ago, now)
		case p.Link:
			piece.Href, piece.Mono = href, said.Plan != nil
		}
		out.Pieces = append(out.Pieces, piece)
	}
	return out
}

// homeAge is an age in the console's words: "25m ago", or how long since
// ("8d"), whose first minute is "under a minute".
func homeAge(at time.Time, ago bool, now time.Time) string {
	if ago {
		return agoPhraseAt(at, now)
	}
	if now.Sub(at) < time.Minute {
		return "under a minute"
	}
	return agoAt(at, now)
}

// homeYesterdayLine is yesterday's four figures, the ones that day's own line
// in the Diary has; nil while the Diary is off, or when the day did not read.
func (s *Service) homeYesterdayLine(r *http.Request, now time.Time) *homeYesterday {
	ctx := r.Context()
	feats := s.effectiveFeatures(ctx)
	if !features.Enabled(feats, features.Diary) {
		return nil
	}
	day := dyMidnight(now).AddDate(0, 0, -1)
	trials := features.Enabled(feats, features.Research)
	line, err := remember(ctx, s, "yesterday "+day.Format(time.DateOnly)+" trials "+strconv.FormatBool(trials),
		func(ctx context.Context, db *sql.DB) (homeYesterday, error) {
			entry, err := diary.Day(ctx, db, day)
			if err != nil {
				return homeYesterday{}, err
			}
			if !trials {
				withoutTrials(&entry)
			}
			return homeYesterday{Day: day.Format("Mon Jan 2"), Href: diaryHref(day, dyMonthStart(day)),
				Quiet: entry.Character.Word == diary.WordQuiet, Figures: diaryTook(entry)}, nil
		})
	if err != nil {
		s.logger.Warn("console: home: yesterday", "error", err)
		return nil
	}
	return &line
}
