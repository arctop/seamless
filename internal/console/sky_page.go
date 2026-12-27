package console

// The Knowledge sky's screen (plan:console-next I5): the page of the Library
// that says whether stored knowledge reaches the agents. The four vitals over
// a window, the star chart of every active memory (constellation.go), and
// which memories reached agents most. All of it was the lower half of the
// console's first screen, which is Home now (inbox.go): nothing here waits
// on the owner.
//
// The chart is a lazy section. It is most of the page's bytes and elements,
// and a page is wanted for its numbers first, so the page answers with the
// chart's frame alone: its head, the search, and the readout whose rows are
// the filters. static/sky.js asks for the chart (skyPart) once the page has
// painted and the frame comes near the viewport, or at once when the owner
// searches or filters, and never while this browser keeps it folded. What is
// typed or chosen before the chart arrives applies to it when it does. From
// then on a refresh carries only what changed (sky_live.go). A browser that
// runs no script follows the frame's own link, which draws the page whole
// (?chart=1).

import (
	"context"
	"database/sql"
	_ "embed" // the screen's stylesheet
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

const (
	// skyPath is where the screen lives.
	skyPath = "/console/sky"
	// skyScreenID is the screen's id in the registry.
	skyScreenID = "sky"
	// skyPart is the value of ?part= that answers the panel alone, its chart
	// drawn.
	skyPart = "chart"
)

// vital is one of the four judged cards: a headline number with its
// comparison, the denominator that makes it readable, the threshold it is judged
// against, and the shape behind it. Value is pre-rendered ("61%", "1,620") and
// empty means "not measurable yet" -- which renders an em dash and drops the
// chip, band, and sparkline rather than showing a confident zero. Href is the
// screen that explains the number, carrying the active window so the click is a
// drill-down into the same observation, not a navigation away from it; an
// empty-state card keeps its link because the destination states WHY there is
// nothing, which a dead card cannot.
type vital struct {
	Label     string
	Icon      string
	Value     string
	Delta     delta
	Sub       string
	Band      band
	Spark     spark
	Href      string
	HrefTitle string // tooltip naming what the click answers
	// Linked says whether this request's level offers Href as a link: a
	// vital whose screen the sidebar hides is a plain card (linkOffer).
	Linked bool `json:"-"`
}

// skyPageData is the pre-computed payload for the page, and its JSON: what
// the first screen's JSON said of the knowledge before Home took its address.
// What needs the owner, the work in motion, the projects, the mishaps and the
// recent events are each their own screen's.
type skyPageData struct {
	Memories         int
	MemByKind        []kindCount
	Notes            int
	SessTotal        int
	TasksOpen        int
	TasksInProg      int
	TasksDone        int
	Injections       int                 // item-level injection volume in the window
	InjectedTokens   int                 // estimated tokens of injected context in the window (reach's cost side)
	MemoriesSurfaced int                 // distinct active memories surfaced (reach numerator)
	ActiveMemories   int                 // total active memories (reach denominator)
	ReachRate        int                 // MemoriesSurfaced / ActiveMemories, %
	SessionsReached  int                 // distinct sessions that received an injection
	SessInWindow     int                 // sessions updated in the window, as the Sessions screen counts its view
	Window           string              // selected retrieval window key ("24h"|"7d"|"30d"|"all")
	WindowLabel      string              // human label for the selected window
	Windows          []windowOption      // the window selector entries
	Trend            []store.TrendBucket // injection trend over the window, for the area chart
	TopInjected      []store.NamedCount
	Pending          int
	Coverage         int                    // % of in-window sessions that retained knowledge
	Covered          int                    // in-window sessions with >=1 durable artifact
	CovTotal         int                    // in-window sessions (coverage denominator)
	CoverageRows     []coverageRow          // per-channel breakdown (findings/memories/notes/trials), in-window
	CoverageTrend    []store.CoverageBucket // windowed coverage-rate trend (nil = no in-window sessions)

	// Reach as the vital judges it (ledger_reach.go): over the memories that
	// could have reached an agent, those a session in the window could have
	// received.
	ReachSurfaced, ReachCould int

	Vitals      []vital
	StaleDays   int // the "going stale" horizon, in days, stated in the card
	StaleUnseen int // active memories with no update, injection, or read within it: Retrieval's stale list

	// Spotlight is the momentum memory-of-the-month panel: nil when its
	// read failed (no panel, no JSON key), non-nil with Found false as the
	// honest empty state.
	Spotlight *spotlightData `json:"spotlight,omitempty"`

	// Sky is the chart's panel (HTML only; nil for JSON callers and for a
	// fleet with no active memories).
	Sky *skyData `json:"-"`

	// VitalsLine is the vitals in one plain sentence or two (HTML only), at
	// the level that shows no vitals (help_vitals.go).
	VitalsLine *vitalsLine `json:"-"`

	// offer answers which links this request's level offers (Links).
	offer linkOffer
}

// Links reports whether the page offers href as a link: a screen the sidebar
// hides at this level is not linked to (linkOffer).
func (d skyPageData) Links(href string) bool { return d.offer.offers(href) }

// spotlightData is the memory-of-the-month panel payload: the winner (when
// one qualifies) and a pre-composed counts line backing the claim up.
type spotlightData struct {
	Found  bool                  `json:"found"`
	Memory store.SpotlightMemory `json:"memory"`
	Line   string                `json:"line,omitempty"` // "7 reads · 3 sessions · last 30 days"
}

// spotlightWindowDays is the fixed memory-of-the-month window. It deliberately
// ignores the page's ?w= selector: "of the month" is a claim about one
// stated window, not whichever the owner happens to be viewing.
const spotlightWindowDays = 30

// coverageRow is one retention channel in the "retained via"
// breakdown: how many sessions left this kind of artifact, and its share of all
// sessions (channels overlap, so the shares need not sum to 100%). Color is a
// server-controlled CSS token, safe to inline into the bar.
type coverageRow struct {
	Label string
	Count int
	Pct   int
	Color string
}

// coverageRows projects a SessionCoverage roll-up into the ordered channel rows
// the JSON answers, each bar sized as its share of all sessions. The Trials
// channel is a research surface: it is dropped while that feature is off rather
// than reported as a flat 0%, which would read as a retention failure instead of
// a channel the owner switched off.
func coverageRows(c store.SessionCoverage, research bool) []coverageRow {
	rows := []coverageRow{
		{"Findings", c.Findings, percent(c.Findings, c.Total), "var(--brand)"},
		{"Memories", c.Memories, percent(c.Memories, c.Total), "var(--ok)"},
		{"Notes", c.Notes, percent(c.Notes, c.Total), "var(--pop)"},
	}
	if research {
		rows = append(rows, coverageRow{"Trials", c.Trials, percent(c.Trials, c.Total), "var(--warn)"})
	}
	return rows
}

// skyPage is GET /console/sky. ?part=chart answers the chart's panel alone,
// for static/sky.js.
func (s *Service) skyPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	offer := s.linkOfferFor(ctx)
	if r.URL.Query().Get("part") == skyPart && !wantsJSON(r) {
		s.freshRetrievalStats(ctx)
		sky := s.knowledgeSky(ctx, time.Now(), r, offer, true)
		if sky == nil {
			s.notFound(w, r, "No active memory to draw.")
			return
		}
		s.renderReader(w, r, skyScreenID, "sky-panel", sky)
		return
	}
	// Freshen retrieval stats so the numbers match the live event log.
	s.freshRetrievalStats(ctx)
	// Only the counts: the summary's event-log aggregates (the all-time
	// funnel above all) appear nowhere on this page.
	sum, err := store.GetUsageCounts(ctx, s.db(ctx))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	now := time.Now()
	win := store.ResolveRetrievalWindow(r.URL.Query().Get("w"), now)
	// Basic carries the sky and one plain line; the vitals, their window and
	// the panels are drawn from Standard. Their queries run only when
	// something will show them -- but a JSON caller always gets the complete
	// answer, whatever the level (hidden, not different).
	analytics := wantsJSON(r) || s.consoleLevel(ctx).Level >= levelStandard
	staleDays := s.staleDays()
	data := skyPageData{
		Memories:    sum.Memories.Active,
		MemByKind:   orderKinds(sum.Memories.ByKind),
		Notes:       sum.Notes,
		SessTotal:   sumValues(sum.Sessions),
		TasksOpen:   sum.Tasks[string(core.TaskOpen)],
		TasksInProg: sum.Tasks[string(core.TaskInProgress)],
		TasksDone:   sum.Tasks[string(core.TaskDone)],
		Window:      win.Key,
		WindowLabel: win.Label,
		Windows:     windowOptions(win.Key),
		TopInjected: sum.Retrieval.TopInjected,
		Pending:     sumValues(sum.GardenerPending),
		StaleDays:   staleDays,
		offer:       offer,
	}
	if analytics {
		if err := s.skyVitalsOf(ctx, &data, win, now); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if wantsJSON(r) {
		// The one staleness set (Service.staleDays): exactly the rows
		// Retrieval lists. The page says it in the sky's readout.
		if data.StaleUnseen, err = store.CountStaleMemories(ctx, s.db(ctx), staleCutoff(now, staleDays)); err != nil {
			s.serverError(w, r, err)
			return
		}
	} else {
		data.Sky = s.knowledgeSky(ctx, now, r, offer, r.URL.Query().Get("chart") == "1")
		if !analytics {
			data.VitalsLine = s.vitalsLineFor(ctx, now)
		}
	}
	s.render(w, r, "sky", pageData{Title: "Knowledge sky", Active: skyScreenID, Data: data})
}

// skyVitalsOf fills in the numbers over the window: reach, what was kept,
// their trends, and the four cards that judge them.
func (s *Service) skyVitalsOf(ctx context.Context, data *skyPageData, win store.RetrievalWindow, now time.Time) error {
	report, err := s.retrievalReportFor(ctx, win, 5)
	if err != nil {
		return err
	}
	cov, err := remember(ctx, s, "coverage "+win.Key, func(ctx context.Context, db *sql.DB) (store.SessionCoverage, error) {
		return store.GetSessionCoverage(ctx, db, win.Since)
	})
	if err != nil {
		return err
	}
	// The window's sessions as the Sessions screen counts them (updated in
	// the window), which Sessions reached is a part of and names.
	inWindow, err := store.CountSessionsWhere(ctx, s.db(ctx), store.SessionFilter{Since: win.Since})
	if err != nil {
		return err
	}
	covTrend, err := remember(ctx, s, "coverage trend "+win.Key, func(ctx context.Context, db *sql.DB) ([]store.CoverageBucket, error) {
		return store.SessionCoverageBuckets(ctx, db, win, now)
	})
	if err != nil {
		return err
	}
	prior, hasPrior := s.priorVitals(ctx, win, now)
	data.Trend, data.CoverageTrend = report.Trend, covTrend
	data.Injections, data.InjectedTokens = report.Injected, report.InjectedTokens
	data.MemoriesSurfaced, data.ActiveMemories, data.ReachRate = report.MemoriesSurfaced, report.ActiveMemories, report.ReachRate
	data.ReachSurfaced, data.ReachCould = s.reachOver(ctx, report.ByProject, win)
	data.SessionsReached, data.SessInWindow = report.SessionsReached, inWindow
	data.Coverage, data.Covered, data.CovTotal = percent(cov.Covered, cov.Total), cov.Covered, cov.Total
	data.CoverageRows = coverageRows(cov, features.Enabled(s.effectiveFeatures(ctx), features.Research))
	data.Vitals = skyVitals(*data, report, covTrend, prior, hasPrior, win)
	for i := range data.Vitals {
		data.Vitals[i].Linked = data.offer.offers(data.Vitals[i].Href)
	}
	data.Spotlight = s.memorySpotlight(ctx, now)
	return nil
}

// knowledgeSky builds the chart's panel. It is decoration over data the page
// already states elsewhere, so a failed read degrades to no sky (with a
// warning) rather than failing the whole page. JSON callers never pay for it:
// the panel is HTML-only.
//
// It is the frame, with no chart, unless whole asks for the chart or the
// request comes from a page that says it holds one (heldSky): such a live or
// in-place fetch gets what changed since (sky_live.go). A page that holds the
// frame gets the frame.
//
// A scope's link opens its project: at a level whose sidebar hides that
// screen the readout names the scope without a link (linkOffer).
func (s *Service) knowledgeSky(ctx context.Context, now time.Time, r *http.Request, offer linkOffer, whole bool) *skyData {
	if wantsJSON(r) {
		return nil
	}
	mems, err := store.AllMemoriesIncludingInvalid(ctx, s.db(ctx))
	if err != nil {
		s.logger.Warn("console: knowledge sky: memories", "error", err)
		return nil
	}
	stats, err := store.AllRetrievalStats(ctx, s.db(ctx))
	if err != nil {
		s.logger.Warn("console: knowledge sky: retrieval stats", "error", err)
		return nil
	}
	held := heldSky(r)
	draw := whole || (held != "" && held != skyWaiting)
	var sky *skyData
	if draw {
		sky = buildSky(mems, stats, now, s.staleDays())
	} else {
		sky, _ = skyFrame(mems, stats, now, s.staleDays())
	}
	if sky == nil {
		return nil
	}
	for i := range sky.Scopes {
		if sky.Scopes[i].Href != "" && !offer.offers(sky.Scopes[i].Href) {
			sky.Scopes[i].Href = ""
		}
	}
	if !draw {
		// The answer to a page that holds the frame names it as its base:
		// when the chart arrived while this answer was on its way, it does
		// not apply, and the page asks again.
		if held == skyWaiting {
			sky.Base = skyWaiting
		}
		return sky
	}
	// The ledger is shared by every request. A chart drawn under a lease or a
	// console unlock holds a locked project's stars, and a delta from it names
	// the ones that left -- so it is neither remembered nor diffed against:
	// such a page gets the whole chart each time.
	if !broadened(ctx) {
		s.sky.answer(sky, held)
	}
	return sky
}

// memorySpotlight assembles the momentum memory-of-the-month panel: the
// honest empty state when no active memory earned query-gated utility in the
// window, and failure-soft -- a store error costs the panel (nil), never the
// page.
func (s *Service) memorySpotlight(ctx context.Context, now time.Time) *spotlightData {
	sp, err := remember(ctx, s, "memory spotlight", func(ctx context.Context, db *sql.DB) (spotlightData, error) {
		mem, found, err := store.MemorySpotlight(ctx, db, now.AddDate(0, 0, -spotlightWindowDays), now)
		return spotlightData{Found: found, Memory: mem}, err
	})
	if err != nil {
		s.logger.Warn("console: memory spotlight", "error", err)
		return nil
	}
	mem, found := sp.Memory, sp.Found
	if found {
		sp.Line = fmt.Sprintf("%s · %s · last %d days",
			plural(mem.Reads, "read", "reads"),
			plural(mem.Readers, "session", "sessions"), spotlightWindowDays)
	}
	return &sp
}

// skyVitals assembles the four judged cards. Each one answers a different
// question -- is knowledge reaching the work, is the work leaving knowledge
// behind, how much context is moving, and how far it spreads -- and each renders
// an em dash with no chip, band, or sparkline when its denominator is still
// empty, because a fresh install has no reach to report rather than 0% reach.
func skyVitals(d skyPageData, report store.RetrievalReport, covTrend []store.CoverageBucket,
	prior store.WindowVitals, hasPrior bool, win store.RetrievalWindow,
) []vital {
	note := noteBand(priorLabel(win, hasPrior))

	// Each card links to the screen that explains its number, carrying the
	// active window: three into Retrieval (whose hero and delivery funnel ARE
	// these numbers over the same report), and continuity into the Sessions
	// list filtered to the sessions that retained nothing -- the write-side
	// question Retrieval deliberately does not answer.
	reach := reachVital(d.ReachSurfaced, d.ReachCould, report, win)

	continuity := vital{Label: "Knowledge kept", Icon: "brain", Sub: "no session started in this window",
		Href: "/console/sessions?w=" + win.Key + "&retained=no", HrefTitle: "Sessions that kept nothing"}
	if d.CovTotal > 0 {
		continuity.Value = strconv.Itoa(d.Coverage) + "%"
		continuity.Delta = pointDelta(d.Coverage, prior.Coverage, hasPrior && prior.CovTotal > 0, riseGood)
		// Its sessions are the ones that started in the window, and it says
		// so: the card beside it counts the ones with activity in it.
		continuity.Sub = fmt.Sprintf("%s of the %s that started in this window kept knowledge", groupDigits(d.Covered), pluralDigits(d.CovTotal, "session", "sessions"))
		continuity.Band = floorBand(d.Coverage, continuityTargetPct, true)
		// A rate plots against 100, never against its own peak.
		continuity.Spark = spark{Points: coverageRateSeries(covTrend), Tone: "ok", Max: 100, Label: "Share of sessions that kept knowledge per period"}
	}

	injections := vital{Label: "Times reached", Icon: "arrow-down-to-line", Sub: "no memory reached an agent in this window",
		Href: retrievalFoldHref(win.Key, "retrieval-delivery-title"), HrefTitle: "Delivery path in Retrieval"}
	if d.Injections > 0 {
		injections.Value = compactNum(d.Injections)
		injections.Delta = volumeDelta(d.Injections, prior.Injections, hasPrior, noJudgment)
		injections.Sub = "~" + compactNum(d.InjectedTokens) + " est. tokens reached agents"
		injections.Band = note
		injections.Spark = spark{Points: report.Trend, Label: "Times a memory reached an agent per period"}
	}

	reached := vital{Label: "Sessions reached", Icon: "terminal", Sub: "no memory reached a session yet",
		Href: retrievalFoldHref(win.Key, retrievalFoldID), HrefTitle: "Sessions reached in Retrieval"}
	if d.SessionsReached > 0 {
		reached.Value = compactNum(d.SessionsReached)
		reached.Delta = volumeDelta(d.SessionsReached, prior.SessionsReached, hasPrior, noJudgment)
		// Its denominator is the window's sessions as Sessions counts them
		// (it said "of 3973 recorded", an all-time total beside a window's
		// count), and this is the one place the page says that count. A
		// session reached by an injection has activity then, so the part
		// never outgrows the whole; if it ever did, no denominator, and the
		// card says why its count can pass the sessions that started.
		reached.Sub = "got at least one memory, whenever they started"
		if d.SessInWindow >= d.SessionsReached {
			reached.Sub = fmt.Sprintf("of %s got at least one memory", pluralDigits(d.SessInWindow, "session with activity in this window", "sessions with activity in this window"))
		}
		reached.Band = note
		reached.Spark = spark{Points: report.SessionTrend, Label: "Distinct sessions reached per period"}
	}

	return []vital{reach, continuity, injections, reached}
}

// coverageRateSeries projects the coverage buckets onto a 0-100 rate series. A
// bucket with no sessions has no rate, and is carried at 0 for the same reason
// coverageTrend does: a quiet stretch is a dip in retention, not a ceiling.
func coverageRateSeries(buckets []store.CoverageBucket) []store.TrendBucket {
	out := make([]store.TrendBucket, 0, len(buckets))
	for _, b := range buckets {
		out = append(out, store.TrendBucket{Label: b.Label, Count: percent(b.Covered, b.Total)})
	}
	return out
}
