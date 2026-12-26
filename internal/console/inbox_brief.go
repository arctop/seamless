package console

// Home with nothing selected: the owner's briefing (plan:console-next, I3).
//
// The pane tells, in at most six sentences and one line more, what moved
// since the owner last pressed Caught up, what waits on them and for how
// long, what stalled, and who works now. internal/diary composes every
// sentence from the record (diary.Briefing); this file hands it the facts,
// each from the model that already says it elsewhere, so the pane agrees with
// the screens around it:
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
	"net/http"
	"time"

	"github.com/arctop/seamless/internal/diary"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/store"
)

// homeReadyShown is how many of the tasks that can start now the briefing
// lists; the rest are counted, and all of them are on Tasks.
const homeReadyShown = 5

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
	Says   []homeSays
	// More counts the plans the sentences have no room for.
	More *homeSays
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

// homePiece is a run of a sentence: words, a link, or an age whose hover
// tells the moment.
type homePiece struct {
	Text, Href string
	At         *time.Time
	Mono       bool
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

	work, err := s.nowWork(ctx, now, "")
	if err != nil {
		s.logger.Warn("console: home: the work in motion", "error", err)
	} else {
		b.ReadyRead, b.ReadyN = true, work.ReadyTotal
		b.Ready = work.UpNext[:min(homeReadyShown, len(work.UpNext))]
		b.ReadyMore = b.ReadyN - len(b.Ready)
		crew, claimed := homeCrew(work)
		news.Crew = &crew
		if rollups, err := store.AllPlanRollups(ctx, s.db(ctx)); err != nil {
			s.logger.Warn("console: home: how the plans stand", "error", err)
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
	b.Yesterday = s.homeYesterdayLine(r, now)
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
	entry, err := diary.Day(ctx, s.db(ctx), day)
	if err != nil {
		s.logger.Warn("console: home: yesterday", "error", err)
		return nil
	}
	if !features.Enabled(feats, features.Research) {
		withoutTrials(&entry)
	}
	return &homeYesterday{Day: day.Format("Mon Jan 2"), Href: diaryHref(day, dyMonthStart(day)),
		Quiet: entry.Character.Word == diary.WordQuiet, Figures: diaryTook(entry)}
}
