package console

// The Mishaps screen (/console/mishaps): every mishap agents reported at
// session_end, in three tabs over one header (the window, the project, the
// owner's review):
//
//   - Overview (mishaps_analysis.go): the reports by severity -- hazard, a
//     fixed property of each type, or impact, what each one cost as an agent
//     rated it -- over time, by project and by type, and the memories the
//     reports named that are not preventing their mishap;
//   - Reports: the reports themselves, a compact list filtered by type,
//     hazard, impact, cause, project and text, a page at a time;
//   - Insights (mishaps_insights.go): the analyses agents saved with the
//     seam-mishaps skill -- the headline, the actions to take, the recurring
//     causes -- and how to run or schedule that skill.
//
// seam mishaps reads the page's JSON; the skill's routes are in
// mishaps_impact.go.

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/validate"
)

// mishapsPath is the screen's route.
const mishapsPath = "/console/mishaps"

// The screen's tabs.
const (
	mishapsTabOverview = "overview"
	mishapsTabReports  = "reports"
	mishapsTabInsights = "insights"
)

// mishapsTabKeys are the values ?tab= takes, in the order the tab bar draws them.
var mishapsTabKeys = []string{mishapsTabOverview, mishapsTabReports, mishapsTabInsights}

// The severity measures the Overview draws: hazard (by type) or impact (as rated).
const (
	mishapsMeasureHazard = "hazard"
	mishapsMeasureImpact = "impact"
)

var mishapsMeasureKeys = []string{mishapsMeasureHazard, mishapsMeasureImpact}

// mishapsPerDefault is the Reports list's page when the request names none,
// mishapsPerChoices the sizes it offers.
const mishapsPerDefault = 50

var mishapsPerChoices = []int{25, 50, 100, 200}

// mishapsDefaultWindow is the page's window when the request names none: all
// time, because mishaps are rare and a review counts them across weeks.
const mishapsDefaultWindow = "all"

// mishapsQueryMax bounds the Reports list's text search.
const mishapsQueryMax = 200

// mishapsData is the Mishaps page and its JSON answer.
type mishapsData struct {
	// Tab is the tab the page draws (its JSON answers every tab's data but
	// the Insights tab's).
	Tab string `json:"tab"`
	// Type is the ?type= filter: a core.MishapTypes slug, "untyped", or ""
	// for every report.
	Type string `json:"type,omitempty"`
	// Hazard is the ?hazard= filter: a core.MishapHazards level, "unrated",
	// or "" for every report.
	Hazard string `json:"hazard,omitempty"`
	// Impact is the ?impact= filter: a core.MishapImpacts level, "unrated"
	// (no agent has rated it), or "" for every report.
	Impact string `json:"impact,omitempty"`
	// Cause is the ?cause= filter: the recurring cause a rating grouped the
	// report under, "" for every report.
	Cause string `json:"cause,omitempty"`
	// Query is the ?q= filter: text the report holds.
	Query string `json:"q,omitempty"`
	// Project is the ?project= filter as the request named it ("global" for
	// the global scope's reports), "" for every scope.
	Project string `json:"project,omitempty"`
	// Window is the window's key (store.RetrievalWindowKeys), "" when ?days=
	// named one; Days is that count. Since is the window's lower bound (zero:
	// all time).
	Window      string    `json:"window,omitempty"`
	Days        int       `json:"days,omitempty"`
	WindowLabel string    `json:"windowLabel"`
	Since       time.Time `json:"since,omitzero"`
	// Total is every report in the scope and window, whatever its type.
	Total int `json:"total"`
	// Rated is how many of them an agent has rated.
	Rated int `json:"rated"`
	// Compared reports whether the window has a prior one of its length to
	// compare with (every window but all time); PriorTotal is that window's
	// Total, and each level's Prior its count.
	Compared   bool `json:"compared"`
	PriorTotal int  `json:"priorTotal,omitempty"`
	// Measure is the severity the Overview draws ("hazard" or "impact").
	Measure string `json:"measure"`
	// Hazards and Impacts count the scope and window by level, the most
	// severe first and then the reports no level rates, zeros included,
	// whatever the filters.
	Hazards []mishapLevelCount `json:"hazards"`
	Impacts []mishapLevelCount `json:"impacts"`
	// Bucket is the timeline's column ("hour", "day", "week" or "month") and
	// Timeline its columns, oldest first, by the Measure's levels. Both are
	// empty while the scope and window hold no report.
	Bucket   string         `json:"bucket,omitempty"`
	Timeline []mishapBucket `json:"timeline"`
	// Projects counts the window's reports in every scope the request reads,
	// the project filter aside, most first: where they happen.
	Projects []mishapProjectCount `json:"projects"`
	// Types counts the scope and window by type, every type in order and then
	// the untyped reports, zeros included.
	Types []mishapTypeCount `json:"types"`
	// Mishaps are a page of the reports the filters select, newest first;
	// Shown is how many the filters select in all. Page counts from 1, Per
	// is the page's size and Pages how many pages there are.
	Mishaps []mishapListRow `json:"mishaps"`
	Shown   int             `json:"shown"`
	Page    int             `json:"page"`
	Per     int             `json:"per"`
	Pages   int             `json:"pages"`
	// Memories are the memories the scope and window's reports named, most
	// named first, each with how often it surfaced and what that says.
	Memories []mishapMemoryCount `json:"memories"`
	// Latest is the newest saved analysis, in brief; nil before the first.
	Latest *mishapAnalysisBrief `json:"latest,omitempty"`
	// Locked names the locked projects this request does not read, whose
	// reports the page leaves out: names only. nil while nothing is locked.
	Locked []string `json:"locked,omitempty"`
	// Review is where the owner's review stands: when the reports were last
	// marked reviewed and how many came after, whatever the filters. nil
	// while no report exists at all.
	Review *mishapsReview `json:"review,omitempty"`

	Tabs         []mishapTab  `json:"-"`
	Windows      []mishapLink `json:"-"`
	Measures     []mishapLink `json:"-"`
	ClearProject string       `json:"-"`
	// TotalDelta compares Total with PriorTotal: absent while not Compared.
	TotalDelta delta `json:"-"`
	// Overview: the measure's tiles and bar, the charts and their tables.
	Overview *mishapsOverview `json:"-"`
	// Reports: the filter bar and the pager.
	Filters *mishapsFilters `json:"-"`
	Pager   *mishapsPager   `json:"-"`
	// Insights: the selected analysis, the earlier ones, and the run card.
	Insights *mishapsInsights `json:"-"`
}

// ShownLabel counts what the filters select ("3 reports"). Unfiltered, the
// list is every report and the head has said how many.
func (d mishapsData) ShownLabel() string { return pluralDigits(d.Shown, "report", "reports") }

// Filtered reports whether any of the Reports tab's filters is set.
func (d mishapsData) Filtered() bool {
	return d.Type != "" || d.Hazard != "" || d.Impact != "" || d.Cause != "" || d.Query != ""
}

// ComparedLabel names the window the deltas compare with ("the prior 7d"),
// "" while the page does not compare.
func (d mishapsData) ComparedLabel() string {
	switch {
	case !d.Compared:
		return ""
	case d.Days > 0:
		return "the " + plural(d.Days, "day", "days") + " before"
	}
	return "the prior " + strings.TrimPrefix(d.WindowLabel, "last ")
}

// RatedShare is the rated reports' share of the window's ("42%"), "" for none.
func (d mishapsData) RatedShare() string { return chartShare(int64(d.Rated), int64(d.Total)) }

// mishapTab is one tab of the tab bar.
type mishapTab struct {
	Key, Label, Icon, Href string
	Count                  int
	HasCount               bool
	Active                 bool
	// Dot marks a tab with something waiting: an Insights tab whose analysis
	// suggests open actions.
	Dot   bool
	Title string
}

// mishapsReview is the review strip: the stamp (nil before the first review),
// the reports recorded after it (every report before then), and, for the Mark
// reviewed form, the newest report's time and the page to come back to.
type mishapsReview struct {
	At      *time.Time `json:"at,omitempty"`
	New     int        `json:"new"`
	Through string     `json:"-"`
	Return  string     `json:"-"`
}

// mishapTypeCount is one type's count; Type "untyped" counts the reports that
// named no type.
type mishapTypeCount struct {
	Type    string `json:"type"`
	Meaning string `json:"meaning"`
	// Hazard is the type's hazard, "" for other and untyped.
	Hazard string `json:"hazard,omitempty"`
	Count  int    `json:"count"`
}

// mishapListRow is one report: its text with the type prefix taken off (Text)
// and as recorded (Description), its type, who it is about when the session
// relayed it for another agent (Attribution), where it was reported and by
// which session, the memories it named, and its rating once an agent rated it.
type mishapListRow struct {
	ID          string            `json:"id"`
	When        time.Time         `json:"ts"`
	Type        string            `json:"type,omitempty"`
	Hazard      string            `json:"hazard,omitempty"`
	Attribution string            `json:"attribution,omitempty"`
	Text        string            `json:"text"`
	Description string            `json:"description"`
	Project     string            `json:"project,omitempty"`
	SessionID   string            `json:"sessionId,omitempty"`
	Session     string            `json:"session,omitempty"`
	Face        *bdFace           `json:"-"` // the reporting session's face (agent_face.go)
	Harness     string            `json:"harness,omitempty"`
	Model       string            `json:"model,omitempty"`
	Memories    []mishapMemoryRef `json:"memories,omitempty"`
	Rating      *mishapRatingView `json:"rating,omitempty"`
	// New marks a report recorded after the owner last marked the reports
	// reviewed (never before the first review).
	New bool `json:"new,omitempty"`

	HazardTone  string `json:"-"`
	Meaning     string `json:"-"`
	ProjectHref string `json:"-"`
}

// mishapRatingView is a report's rating as the page and its JSON show it.
type mishapRatingView struct {
	Impact        string    `json:"impact"`
	Why           string    `json:"why"`
	Cause         string    `json:"cause,omitempty"`
	SuggestedType string    `json:"suggestedType,omitempty"`
	Model         string    `json:"model,omitempty"`
	RatedBy       string    `json:"ratedBy,omitempty"`
	RatedAt       time.Time `json:"ratedAt"`

	Label     string `json:"-"`
	Tone      string `json:"-"`
	CauseHref string `json:"-"`
}

// mishapMemoryRef is a memory a report named: its name and scope while the
// index holds it, Missing once it does not.
type mishapMemoryRef struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Kind    string `json:"kind,omitempty"`
	Project string `json:"project,omitempty"`
	Missing bool   `json:"missing,omitempty"`
}

// mishapLink is one choice: its label, its count where it has one, and the
// page with it applied. Tone is the class a severity swatch wears, "" for none.
type mishapLink struct {
	Key, Label, Title string
	Count             int
	Active            bool
	Href              string
	Tone              string
}

// mishapsQuery is the page's parsed parameters. project is the ?project=
// value as the page links it ("global" for the global scope); slug is the
// scope it names ("" for the global scope).
type mishapsQuery struct {
	tab, measure, analysis                       string
	typ, hazard, impact, cause, q, project, slug string
	window                                       string
	days, page, per                              int
}

// href is the page with these parameters, omitting each one at its default.
func (q mishapsQuery) href() string {
	v := url.Values{}
	if q.tab != "" && q.tab != mishapsTabOverview {
		v.Set("tab", q.tab)
	}
	if q.measure != "" {
		v.Set("measure", q.measure)
	}
	if q.analysis != "" {
		v.Set("analysis", q.analysis)
	}
	if q.typ != "" {
		v.Set("type", q.typ)
	}
	if q.hazard != "" {
		v.Set("hazard", q.hazard)
	}
	if q.impact != "" {
		v.Set("impact", q.impact)
	}
	if q.cause != "" {
		v.Set("cause", q.cause)
	}
	if q.q != "" {
		v.Set("q", q.q)
	}
	if q.project != "" {
		v.Set("project", q.project)
	}
	switch {
	case q.days > 0:
		v.Set("days", strconv.Itoa(q.days))
	case q.window != "" && q.window != mishapsDefaultWindow:
		v.Set("w", q.window)
	}
	if q.per != 0 && q.per != mishapsPerDefault {
		v.Set("per", strconv.Itoa(q.per))
	}
	if q.page > 1 {
		v.Set("page", strconv.Itoa(q.page))
	}
	if len(v) == 0 {
		return mishapsPath
	}
	return mishapsPath + "?" + v.Encode()
}

// scope is q's window and project alone, on tab: a link that keeps where the
// owner is looking and drops what they were filtering.
func (q mishapsQuery) scope(tab string) mishapsQuery {
	return mishapsQuery{tab: tab, project: q.project, slug: q.slug, window: q.window, days: q.days}
}

// reports is q's scope on the Reports tab with set applied.
func (q mishapsQuery) reports(set func(*mishapsQuery)) string {
	r := q.scope(mishapsTabReports)
	set(&r)
	return r.href()
}

// filter is the store filter for q's scope, window and filters.
func (q mishapsQuery) filter(since time.Time) store.MishapFilter {
	return store.MishapFilter{Type: q.typ, Hazard: q.hazard, Impact: q.impact, Cause: q.cause, Query: q.q,
		Project: q.slug, ByProject: q.project != "", Since: since}
}

// mishapHazardFilters are the values ?hazard= takes.
func mishapHazardFilters() []string {
	out := make([]string, 0, len(core.MishapHazards)+1)
	for _, h := range core.MishapHazards {
		out = append(out, string(h))
	}
	return append(out, core.MishapUnrated)
}

// mishapImpactFilters are the values ?impact= takes.
func mishapImpactFilters() []string {
	out := make([]string, 0, len(core.MishapImpacts)+1)
	for _, i := range core.MishapImpacts {
		out = append(out, string(i))
	}
	return append(out, core.MishapNotRated)
}

// mishapTypeFilters are the values ?type= takes.
func mishapTypeFilters() []string {
	out := make([]string, 0, len(core.MishapTypes)+1)
	for _, t := range core.MishapTypes {
		out = append(out, string(t))
	}
	return append(out, core.MishapUntyped)
}

// parseMishapsQuery reads the page's parameters. A parameter absent (or
// empty, as a form sends it) is its default; one present that the page cannot
// read is an error naming the values it takes, never a quiet default. A
// request that filters the reports and names no tab is on the Reports tab,
// where the filters show.
func parseMishapsQuery(v url.Values) (mishapsQuery, error) {
	get := func(k string) string { return strings.TrimSpace(v.Get(k)) }
	q := mishapsQuery{tab: get("tab"), measure: get("measure"), analysis: get("analysis"), typ: get("type"),
		hazard: get("hazard"), impact: get("impact"), cause: get("cause"), q: get("q"), project: get("project")}
	if q.tab != "" && !slices.Contains(mishapsTabKeys, q.tab) {
		return q, fmt.Errorf("invalid tab %q: valid values are %s", q.tab, strings.Join(mishapsTabKeys, ", "))
	}
	if q.measure != "" && !slices.Contains(mishapsMeasureKeys, q.measure) {
		return q, fmt.Errorf("invalid measure %q: valid values are %s", q.measure, strings.Join(mishapsMeasureKeys, ", "))
	}
	if q.typ != "" && !slices.Contains(mishapTypeFilters(), q.typ) {
		return q, fmt.Errorf("invalid type %q: valid values are %s", q.typ, strings.Join(mishapTypeFilters(), ", "))
	}
	if q.hazard != "" && !slices.Contains(mishapHazardFilters(), q.hazard) {
		return q, fmt.Errorf("invalid hazard %q: valid values are %s", q.hazard, strings.Join(mishapHazardFilters(), ", "))
	}
	if q.impact != "" && !slices.Contains(mishapImpactFilters(), q.impact) {
		return q, fmt.Errorf("invalid impact %q: valid values are %s", q.impact, strings.Join(mishapImpactFilters(), ", "))
	}
	if q.cause != "" && !store.ValidMishapCause(q.cause) {
		return q, fmt.Errorf("invalid cause %q: a cause key (lowercase letters, digits and single hyphens)", q.cause)
	}
	if len(q.q) > mishapsQueryMax {
		return q, fmt.Errorf("q is %d bytes: at most %d", len(q.q), mishapsQueryMax)
	}
	if q.analysis != "" && !validMishapAnalysisID(q.analysis) {
		return q, fmt.Errorf("invalid analysis %q: an analysis id", q.analysis)
	}
	if q.project != "" {
		slug, err := validate.Project(q.project)
		if err != nil {
			return q, fmt.Errorf("invalid project %q: name a project's slug, or global for the global scope", q.project)
		}
		q.slug = slug
		if slug == "" {
			q.project = validate.GlobalProject
		}
	}
	q.window = get("w")
	if q.window != "" && !slices.Contains(store.RetrievalWindowKeys, q.window) {
		return q, fmt.Errorf("invalid w %q: valid values are %s", q.window, strings.Join(store.RetrievalWindowKeys, ", "))
	}
	if days := get("days"); days != "" {
		n, err := strconv.Atoi(days)
		if err != nil || n <= 0 {
			return q, fmt.Errorf("invalid days %q: a positive number of days", days)
		}
		if q.window != "" {
			return q, fmt.Errorf("w %q and days %q name two windows: pass one", q.window, days)
		}
		q.days = n
	}
	q.per = mishapsPerDefault
	if per := get("per"); per != "" {
		n, err := strconv.Atoi(per)
		if err != nil || !slices.Contains(mishapsPerChoices, n) {
			return q, fmt.Errorf("invalid per %q: valid values are %s", per, joinInts(mishapsPerChoices))
		}
		q.per = n
	}
	q.page = 1
	if page := get("page"); page != "" {
		n, err := strconv.Atoi(page)
		if err != nil || n < 1 {
			return q, fmt.Errorf("invalid page %q: a page number from 1", page)
		}
		q.page = n
	}
	if q.tab == "" && (q.typ != "" || q.hazard != "" || q.impact != "" || q.cause != "" || q.q != "" || q.page > 1) {
		q.tab = mishapsTabReports
	}
	if q.tab == "" {
		q.tab = mishapsTabOverview
	}
	return q, nil
}

// joinInts is ns as "25, 50, 100".
func joinInts(ns []int) string {
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = strconv.Itoa(n)
	}
	return strings.Join(out, ", ")
}

func (s *Service) mishapsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q, err := parseMishapsQuery(r.URL.Query())
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	now := time.Now()
	data := mishapsData{Tab: q.tab, Type: q.typ, Hazard: q.hazard, Impact: q.impact, Cause: q.cause, Query: q.q,
		Project: q.project, Locked: lockedProjects(ctx)}
	if q.days > 0 {
		data.Days, data.Since = q.days, now.AddDate(0, 0, -q.days)
		data.WindowLabel = "last " + plural(q.days, "day", "days")
	} else {
		win := store.ResolveRetrievalWindow(cmp.Or(q.window, mishapsDefaultWindow), now)
		data.Window, data.Since = win.Key, win.Since
		data.WindowLabel = win.Label
		if win.Key != "all" {
			data.WindowLabel = "last " + win.Label
		}
	}
	db := s.db(ctx)
	scope := store.MishapFilter{Project: q.slug, ByProject: q.project != "", Since: data.Since}
	byType, err := store.CountMishapTypes(ctx, db, scope)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	byImpact, err := store.CountMishapImpacts(ctx, db, scope)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	data.Types, data.Total = mishapTypeCounts(byType)
	data.Rated = data.Total - byImpact[""]
	data.Measure = q.measure
	if data.Measure == "" {
		// Impact once any report here is rated: it is what the reports cost;
		// hazard until then, which rates every typed report from the start.
		data.Measure = mishapsMeasureHazard
		if data.Rated > 0 {
			data.Measure = mishapsMeasureImpact
		}
	}
	if data.Review, err = s.mishapsReviewOf(ctx, r); err != nil {
		s.serverError(w, r, err)
		return
	}
	analyses, err := store.ListMishapAnalyses(ctx, db, mishapsAnalysesListed)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	decisions, err := store.MishapActionDecisions(ctx, db)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if len(analyses) > 0 {
		brief, err := briefOf(analyses[0], decisions)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		data.Latest = &brief
	}

	asJSON := wantsJSON(r)
	if asJSON || q.tab == mishapsTabOverview {
		if err := s.mishapsOverview(ctx, q, &data, byType, byImpact, now); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if asJSON || q.tab == mishapsTabReports {
		if err := s.mishapsReports(ctx, q, &data, byType, byImpact); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if !asJSON && q.tab == mishapsTabInsights {
		if err := s.mishapsInsights(ctx, q, &data, analyses, decisions, now); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	data.Tabs = mishapTabs(q, data)
	data.Windows = mishapWindows(q)
	if q.project != "" {
		c := q
		c.project, c.slug, c.page = "", "", 1
		data.ClearProject = c.href()
	}
	s.render(w, r, "mishaps", pageData{Title: "Mishaps", Active: "mishaps", Data: data})
}

// mishapTabs is the tab bar: each tab keeps the window and the project, and
// the Reports tab keeps its filters.
func mishapTabs(q mishapsQuery, d mishapsData) []mishapTab {
	reports := q
	reports.tab = mishapsTabReports
	if q.tab != mishapsTabReports {
		reports = q.scope(mishapsTabReports)
	}
	tabs := []mishapTab{
		{Key: mishapsTabOverview, Label: "Overview", Icon: "chart-column", Href: q.scope(mishapsTabOverview).href(),
			Title: "What the reports cost, over time, where and of what kind"},
		// No count: the head says how many were reported, once.
		{Key: mishapsTabReports, Label: "Reports", Icon: "list", Href: reports.href(),
			Title: "Every report, filtered and a page at a time"},
		{Key: mishapsTabInsights, Label: "Insights", Icon: "lightbulb", Href: q.scope(mishapsTabInsights).href(),
			Title: "What agents found when they rated the reports: what to fix first"},
	}
	if d.Latest != nil && d.Latest.Open > 0 {
		tabs[2].Count, tabs[2].HasCount, tabs[2].Dot = d.Latest.Open, true, true
		tabs[2].Title = plural(d.Latest.Open, "suggested action is", "suggested actions are") + " open"
	}
	for i := range tabs {
		tabs[i].Active = tabs[i].Key == q.tab
	}
	return tabs
}

// mishapsReports fills the Reports tab: a page of the reports the filters
// select, the filter bar's choices with their counts, and the pager.
func (s *Service) mishapsReports(ctx context.Context, q mishapsQuery, data *mishapsData,
	byType map[core.MishapType]int, byImpact map[core.MishapImpact]int) error {
	db := s.db(ctx)
	f := q.filter(data.Since)
	shown, err := store.CountMishapsSelected(ctx, db, f)
	if err != nil {
		return err
	}
	data.Shown, data.Per = shown, q.per
	data.Pages = max(1, (shown+q.per-1)/q.per)
	data.Page = min(q.page, data.Pages)
	f.Limit, f.Offset = q.per, (data.Page-1)*q.per
	reports, err := store.ListMishaps(ctx, db, f)
	if err != nil {
		return err
	}
	mems, err := s.mishapMemories(ctx, reports, nil)
	if err != nil {
		return err
	}
	review := data.Review
	sessOf := s.sourceSessionResolver(ctx)
	data.Mishaps = make([]mishapListRow, 0, len(reports))
	for _, rep := range reports {
		in := q
		in.project, in.page = cmp.Or(rep.Project, validate.GlobalProject), 1
		in.tab = mishapsTabReports
		row := mishapListRow{
			ID: rep.ID, When: rep.At, Type: string(rep.Type), Hazard: string(rep.Type.Hazard()),
			HazardTone: hazardTone(rep.Type.Hazard()), Meaning: cmp.Or(rep.Type.Meaning(), mishapUntypedMeaning),
			Attribution: rep.Attribution, Text: core.MishapText(rep.Description, rep.Type),
			Description: rep.Description, Project: rep.Project, SessionID: rep.SessionID,
			ProjectHref: in.href(),
		}
		if rep.SessionID != "" {
			sess := sessOf(rep.SessionID)
			row.Session, row.Harness, row.Model, row.Face = sess.Name, harnessOf(sess), sess.Model, faceIn(sess)
		}
		for _, id := range uniqueIDs(rep.ItemIDs) {
			row.Memories = append(row.Memories, mems[id])
		}
		if rt := rep.Rating; rt != nil {
			row.Rating = &mishapRatingView{Impact: string(rt.Impact), Why: rt.Why, Cause: rt.Cause,
				SuggestedType: string(rt.SuggestedType), Model: rt.Model, RatedAt: rt.RatedAt,
				Label: rt.Impact.Label(), Tone: impactTone(rt.Impact)}
			if rt.RatedBy != "" {
				row.Rating.RatedBy = cmp.Or(sessOf(rt.RatedBy).Name, rt.RatedBy)
			}
			if rt.Cause != "" {
				cause := rt.Cause
				row.Rating.CauseHref = q.reports(func(r *mishapsQuery) { r.cause = cause })
			}
		}
		row.New = review != nil && review.At != nil && rep.At.After(*review.At)
		data.Mishaps = append(data.Mishaps, row)
	}
	data.Filters = mishapFilterBar(q, data, byType, byImpact)
	data.Pager = mishapPager(q, data)
	return nil
}

// mishapsFilters is the Reports tab's filter bar: a select per filter with
// its counts over the scope and window, the text search, the page size, and
// a removable pill per filter set.
type mishapsFilters struct {
	Types, Hazards, Impacts, Pers []mishapOption
	Active                        []mishapLink
	Clear                         string
	// Hidden are the parameters the form carries unchanged (tab, window,
	// project, cause), as name and value.
	Hidden [][2]string
}

// mishapOption is one choice of a filter's select.
type mishapOption struct {
	Value, Label string
	Selected     bool
}

func mishapFilterBar(q mishapsQuery, d *mishapsData, byType map[core.MishapType]int, byImpact map[core.MishapImpact]int) *mishapsFilters {
	f := &mishapsFilters{}
	opt := func(value, label string, n int, sel string) mishapOption {
		return mishapOption{Value: value, Label: label + " (" + strconv.Itoa(n) + ")", Selected: value == sel}
	}
	for _, tc := range d.Types {
		f.Types = append(f.Types, opt(tc.Type, tc.Type, tc.Count, q.typ))
	}
	hazards := map[string]int{}
	for t, n := range byType {
		hazards[hazardKey(t)] += n
	}
	for _, key := range mishapHazardKeys() {
		label := hazardName(key)
		if key == core.MishapUnrated {
			label = "Unrated (other, untyped)"
		}
		f.Hazards = append(f.Hazards, opt(key, label, hazards[key], q.hazard))
	}
	for i := len(core.MishapImpacts) - 1; i >= 0; i-- {
		lvl := core.MishapImpacts[i]
		f.Impacts = append(f.Impacts, opt(string(lvl), lvl.Label(), byImpact[lvl], q.impact))
	}
	f.Impacts = append(f.Impacts, opt(core.MishapNotRated, "Not rated yet", byImpact[""], q.impact))
	for _, n := range mishapsPerChoices {
		f.Pers = append(f.Pers, mishapOption{Value: strconv.Itoa(n), Label: strconv.Itoa(n) + " a page", Selected: n == q.per})
	}
	f.Hidden = append(f.Hidden, [2]string{"tab", mishapsTabReports})
	if q.project != "" {
		f.Hidden = append(f.Hidden, [2]string{"project", q.project})
	}
	if q.days > 0 {
		f.Hidden = append(f.Hidden, [2]string{"days", strconv.Itoa(q.days)})
	} else if q.window != "" {
		f.Hidden = append(f.Hidden, [2]string{"w", q.window})
	}
	if q.cause != "" {
		f.Hidden = append(f.Hidden, [2]string{"cause", q.cause})
	}
	drop := func(label, tone string, clear func(*mishapsQuery)) {
		c := q
		c.page = 1
		clear(&c)
		f.Active = append(f.Active, mishapLink{Label: label, Href: c.href(), Tone: tone})
	}
	if q.q != "" {
		drop("“"+q.q+"”", "", func(c *mishapsQuery) { c.q = "" })
	}
	if q.typ != "" {
		drop("type "+q.typ, hazardTone(core.MishapType(q.typ).Hazard()), func(c *mishapsQuery) { c.typ = "" })
	}
	if q.hazard != "" {
		drop(hazardName(q.hazard)+" hazard", hazardTone(core.MishapHazard(q.hazard)), func(c *mishapsQuery) { c.hazard = "" })
	}
	if q.impact != "" {
		label := core.MishapImpact(q.impact).Label() + " impact"
		if q.impact == core.MishapNotRated {
			label = "not rated yet"
		}
		drop(label, impactTone(core.MishapImpact(q.impact)), func(c *mishapsQuery) { c.impact = "" })
	}
	if q.cause != "" {
		drop("cause "+q.cause, "", func(c *mishapsQuery) { c.cause = "" })
	}
	if len(f.Active) > 0 {
		c := q.scope(mishapsTabReports)
		c.per = q.per
		f.Clear = c.href()
	}
	return f
}

// mishapsPager is the Reports tab's pager: where this page sits in the list,
// the pages either side (with gaps), and the previous and next pages.
type mishapsPager struct {
	From, To   int
	Prev, Next string
	Pages      []mishapPageLink
}

// mishapPageLink is one page number, or a gap where Gap is set.
type mishapPageLink struct {
	Label  string
	Href   string
	Active bool
	Gap    bool
}

func mishapPager(q mishapsQuery, d *mishapsData) *mishapsPager {
	p := &mishapsPager{}
	if d.Shown == 0 {
		return p
	}
	p.From = (d.Page-1)*d.Per + 1
	p.To = min(d.Page*d.Per, d.Shown)
	at := func(n int) string {
		c := q
		c.tab, c.page = mishapsTabReports, n
		return c.href()
	}
	if d.Page > 1 {
		p.Prev = at(d.Page - 1)
	}
	if d.Page < d.Pages {
		p.Next = at(d.Page + 1)
	}
	if d.Pages <= 1 {
		return p
	}
	last := 0
	for n := 1; n <= d.Pages; n++ {
		if n != 1 && n != d.Pages && (n < d.Page-2 || n > d.Page+2) {
			continue
		}
		if last != 0 && n > last+1 {
			p.Pages = append(p.Pages, mishapPageLink{Label: "…", Gap: true})
		}
		p.Pages = append(p.Pages, mishapPageLink{Label: strconv.Itoa(n), Href: at(n), Active: n == d.Page})
		last = n
	}
	return p
}

// unreviewedMishaps counts the agent-reported mishaps recorded after the
// owner last marked them reviewed (every report before the first review),
// through db, the request's handle, so a locked project's reports are absent
// from the count itself. It is the one definition of "mishaps to review": Home's
// mishap line, the Mishaps screen's review line, its Mark reviewed
// and the sidebar's Mishaps badge all read it. A stamp that does not read
// counts every report: more, never fewer. at and reviewed are the stamp.
func (s *Service) unreviewedMishaps(ctx context.Context, db *sql.DB) (n int, at time.Time, reviewed bool, err error) {
	at, reviewed, serr := store.MishapsReviewedAt(ctx, db)
	if serr != nil {
		s.logger.Warn("console: mishaps reviewed stamp", "error", serr)
		at, reviewed = time.Time{}, false
	}
	n, err = store.CountMishapsAfter(ctx, db, at)
	return n, at, reviewed, err
}

// mishapsReviewOf reads where the review stands, through the request's
// handle, whatever the page's filters: the stamp, the reports after it, and
// the newest report, which a Mark reviewed marks the reports reviewed through.
// nil when no report exists.
func (s *Service) mishapsReviewOf(ctx context.Context, r *http.Request) (*mishapsReview, error) {
	db := s.db(ctx)
	newest, err := store.ListMishaps(ctx, db, store.MishapFilter{Limit: 1})
	if err != nil || len(newest) == 0 {
		return nil, err
	}
	rv := &mishapsReview{Through: core.FormatTime(newest[0].At), Return: returnPath(r)}
	n, at, reviewed, err := s.unreviewedMishaps(ctx, db)
	if err != nil {
		return nil, err
	}
	if reviewed {
		rv.At = &at
	}
	rv.New = n
	return rv, nil
}

// markMishapsReviewed is the mark itself: the stamp moved to through (never
// back: the store keeps a later one), how many reports the mark covered and
// how many are still after it, and whether the stamp moved; a mark that moved
// it records mishaps.reviewed. The route and a paired phone's signed decision
// (phone_apply.go) both end here.
func (s *Service) markMishapsReviewed(ctx context.Context, through time.Time) (stamp time.Time, covered, after int, moved bool, err error) {
	db := s.db(ctx)
	before, prev, _, err := s.unreviewedMishaps(ctx, db)
	if err != nil {
		return time.Time{}, 0, 0, false, err
	}
	if stamp, err = store.MarkMishapsReviewed(ctx, s.writeDB(), through); err != nil {
		return time.Time{}, 0, 0, false, err
	}
	if after, err = store.CountMishapsAfter(ctx, db, stamp); err != nil {
		return time.Time{}, 0, 0, false, err
	}
	covered = max(before-after, 0)
	moved = !stamp.Equal(prev)
	if moved && s.cfg.Events != nil {
		if _, err := s.eventLog(ctx).Record(ctx, core.Event{
			Kind:    store.EventMishapsReviewed,
			Payload: decidedBy(ctx, map[string]any{"through": core.FormatTime(stamp), "reports": covered, "by": "console"}),
		}); err != nil {
			s.logger.Warn("console: record mishaps reviewed", "error", err)
		}
	}
	return stamp, covered, after, moved, nil
}

// mishapsReviewed is POST /console/mishaps/reviewed: the owner marks the
// reports reviewed through the newest one the page showed (through, its time
// as the page sent it; now when absent, and never later than now), and
// Home's mishap line counts only the reports after it. The stamp never
// moves back: a mark through an older report than the stamp writes nothing
// and says so. Records mishaps.reviewed with the stamp, how many reports the
// mark covered, and by: console. Wrapped in ownerHands in Register: clearing
// the owner's queue is the owner's acknowledgement, so an agent's process
// cannot hide its own reports from the owner.
func (s *Service) mishapsReviewed(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := time.Now().UTC()
	through := now
	if raw := strings.TrimSpace(r.PostFormValue("through")); raw != "" {
		t, err := core.ParseTime(raw)
		if err != nil {
			s.formError(w, r, http.StatusBadRequest, "through must be a report's time, as the Mishaps page sends it")
			return
		}
		if t.Before(now) {
			through = t
		}
	}
	stamp, covered, after, moved, err := s.markMishapsReviewed(ctx, through)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, map[string]any{"reviewedAt": stamp, "reviewed": covered, "new": after})
		return
	}
	msg := "Marked " + plural(covered, "report", "reports") + " reviewed."
	if !moved {
		msg = "Already reviewed through that report."
	}
	http.Redirect(w, r, mishapsBack(r, msg), http.StatusSeeOther)
}

// mishapsBack is where a Mishaps form returns: its return field (the page it
// was posted from), the Mishaps screen when it names none, with msg as the
// page's notice.
func mishapsBack(r *http.Request, msg string) string {
	dest, ok := nextAddress(r.PostFormValue("return"))
	if !ok {
		dest = mishapsPath
	}
	target, err := url.Parse(dest)
	if err != nil {
		target = &url.URL{Path: mishapsPath}
	}
	return withNotice(target, msg)
}

// mishapMemories resolves every memory the reports and byMemory name, by
// id, through the request's handle. One the index no longer holds is kept,
// marked Missing.
func (s *Service) mishapMemories(ctx context.Context, reports []store.MishapReport, byMemory map[string]int) (map[string]mishapMemoryRef, error) {
	var ids []string
	for _, rep := range reports {
		ids = append(ids, rep.ItemIDs...)
	}
	ids = append(ids, slices.Collect(maps.Keys(byMemory))...)
	ids = uniqueIDs(ids)
	found, err := store.MemoriesByIDs(ctx, s.db(ctx), ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]mishapMemoryRef, len(ids))
	for _, id := range ids {
		if m, ok := found[id]; ok {
			out[id] = mishapMemoryRef{ID: id, Name: m.Name, Kind: string(m.Kind), Project: m.Project}
			continue
		}
		out[id] = mishapMemoryRef{ID: id, Missing: true}
	}
	return out, nil
}

// uniqueIDs returns ids without repeats or blanks, in first-seen order.
func uniqueIDs(ids []string) []string {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// mishapTypeCounts lays the counts by type out in vocabulary order, then the
// untyped reports, and totals them.
func mishapTypeCounts(byType map[core.MishapType]int) ([]mishapTypeCount, int) {
	out := make([]mishapTypeCount, 0, len(core.MishapTypes)+1)
	total := 0
	for _, t := range core.MishapTypes {
		out = append(out, mishapTypeCount{Type: string(t), Meaning: t.Meaning(), Hazard: string(t.Hazard()), Count: byType[t]})
		total += byType[t]
	}
	out = append(out, mishapTypeCount{Type: core.MishapUntyped, Meaning: mishapUntypedMeaning, Count: byType[""]})
	return out, total + byType[""]
}

// mishapUntypedMeaning is the untyped reports' meaning.
const mishapUntypedMeaning = "Reports that named no type, among them every report written before types existed."

// mishapWindows are the window choices, keeping the tab, the filters and the
// project (a page of the list does not survive a new window). A ?days=
// window marks none of them.
func mishapWindows(q mishapsQuery) []mishapLink {
	active := cmp.Or(q.window, mishapsDefaultWindow)
	out := make([]mishapLink, 0, len(store.RetrievalWindowKeys))
	for _, key := range store.RetrievalWindowKeys {
		sel := q
		sel.window, sel.days, sel.page = key, 0, 1
		out = append(out, mishapLink{Key: key, Label: windowLabels[key], Active: q.days == 0 && key == active, Href: sel.href()})
	}
	return out
}
