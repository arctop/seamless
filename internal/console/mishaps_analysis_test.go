package console

import (
	"context"
	"html/template"
	"os"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
)

// msAnalysisJSON is the analysis half of the page's answer.
type msAnalysisJSON struct {
	Hazard     string `json:"hazard"`
	Total      int    `json:"total"`
	Shown      int    `json:"shown"`
	Compared   bool   `json:"compared"`
	PriorTotal int    `json:"priorTotal"`
	Hazards    []struct {
		Hazard  string   `json:"hazard"`
		Meaning string   `json:"meaning"`
		Types   []string `json:"types"`
		Count   int      `json:"count"`
		Prior   *int     `json:"prior"`
	} `json:"hazards"`
	Types []struct {
		Type   string `json:"type"`
		Hazard string `json:"hazard"`
	} `json:"types"`
	Bucket   string `json:"bucket"`
	Timeline []struct {
		Start  time.Time      `json:"start"`
		Total  int            `json:"total"`
		Counts map[string]int `json:"counts"`
	} `json:"timeline"`
	Projects []struct {
		Project string         `json:"project"`
		Count   int            `json:"count"`
		Counts  map[string]int `json:"counts"`
	} `json:"projects"`
	Mishaps []struct {
		ID     string `json:"id"`
		Hazard string `json:"hazard"`
	} `json:"mishaps"`
}

func (d msAnalysisJSON) hazards() (order []string, counts map[string]int) {
	counts = map[string]int{}
	for _, h := range d.Hazards {
		order = append(order, h.Hazard)
		counts[h.Hazard] = h.Count
	}
	return order, counts
}

func (d msAnalysisJSON) timelineTotal() (n int) {
	for _, b := range d.Timeline {
		n += b.Total
	}
	return n
}

// The answer counts the scope and window by hazard, most hazardous first,
// whatever the filters; draws the filtered reports over time; and counts
// where they happen across every scope, the project filter aside.
func TestMishapsPage_AnalysisByHazardOverTimeAndProject(t *testing.T) {
	db, mux := newConsole(t)
	f := seedMishapFleet(t, db)

	var all msAnalysisJSON
	getJSON(t, mux, "/console/mishaps?format=json", &all)
	order, counts := all.hazards()
	require.Equal(t, []string{"critical", "high", "moderate", "low", "unrated"}, order)
	require.Equal(t, map[string]int{"critical": 0, "high": 2, "moderate": 0, "low": 2, "unrated": 2}, counts)
	require.Equal(t, []string{"wrong-target", "ignored-warning", "fabricated"}, all.Hazards[1].Types)
	require.Equal(t, []string{"other", "untyped"}, all.Hazards[4].Types)
	for _, h := range all.Hazards {
		require.NotEmpty(t, h.Meaning, h.Hazard)
		require.Nil(t, h.Prior, "all time compares with nothing")
	}
	require.False(t, all.Compared)
	require.Equal(t, "fabricated", all.Types[4].Type)
	require.Equal(t, "high", all.Types[4].Hazard, "each type names its hazard")
	require.Empty(t, all.Types[8].Hazard, "other is unrated")
	require.Equal(t, "low", all.Mishaps[0].Hazard)
	require.Empty(t, all.Mishaps[3].Hazard, "an untyped report is unrated")

	// All time starts at the oldest report, nine days back: a column a day,
	// every report in one, oldest first.
	require.Equal(t, "day", all.Bucket)
	require.GreaterOrEqual(t, len(all.Timeline), 10)
	require.LessOrEqual(t, len(all.Timeline), 11)
	require.Equal(t, 6, all.timelineTotal())
	require.Equal(t, map[string]int{"high": 1}, all.Timeline[0].Counts, "the oldest column holds the fabricated report")
	require.True(t, all.Timeline[0].Start.Before(all.Timeline[1].Start))
	require.Equal(t, "demo", all.Projects[0].Project)
	require.Equal(t, 4, all.Projects[0].Count)
	require.Equal(t, map[string]int{"low": 2, "high": 1, "unrated": 1}, all.Projects[0].Counts)
	require.Len(t, all.Projects, 3)

	// A hazard filter selects its types' reports; the strip still counts all.
	var high msAnalysisJSON
	getJSON(t, mux, "/console/mishaps?format=json&hazard=high", &high)
	require.Equal(t, "high", high.Hazard)
	require.Equal(t, 6, high.Total)
	require.Equal(t, 2, high.Shown)
	_, counts = high.hazards()
	require.Equal(t, 2, counts["unrated"])
	require.Equal(t, []string{f.target, f.oldFab}, func() []string {
		var ids []string
		for _, m := range high.Mishaps {
			ids = append(ids, m.ID)
		}
		return ids
	}())
	require.Equal(t, 6, high.timelineTotal(), "the Overview's charts count the scope and window; a filter narrows the reports")
	require.Len(t, high.Projects, 3)

	var unrated msAnalysisJSON
	getJSON(t, mux, "/console/mishaps?format=json&hazard=unrated", &unrated)
	require.Equal(t, 2, unrated.Shown)

	// A project filter narrows the timeline, never the project bars.
	var demo msAnalysisJSON
	getJSON(t, mux, "/console/mishaps?format=json&project=demo", &demo)
	require.Equal(t, 4, demo.timelineTotal())
	require.Len(t, demo.Projects, 3)

	// A day's window draws hours.
	var day msAnalysisJSON
	getJSON(t, mux, "/console/mishaps?format=json&w=24h", &day)
	require.Equal(t, "hour", day.Bucket)
	require.Equal(t, 5, day.timelineTotal())

	// A filter that selects nothing empties the list, not the charts.
	var none msAnalysisJSON
	getJSON(t, mux, "/console/mishaps?format=json&hazard=critical", &none)
	require.Zero(t, none.Shown)
	require.Empty(t, none.Mishaps)
	require.Equal(t, 6, none.timelineTotal())

	// No report in the scope, nothing drawn.
	var empty msAnalysisJSON
	getJSON(t, mux, "/console/mishaps?format=json&project=nowhere", &empty)
	require.Empty(t, empty.Timeline)
	require.Empty(t, empty.Bucket)
}

// A window compares with the one before it only when the scope's reports
// reach back over all of it; the deltas then judge a rise as bad.
func TestMishapsPage_ComparesWithThePriorWindow(t *testing.T) {
	db, mux := newConsole(t)
	f := seedMishapFleet(t, db)

	// The oldest report is nine days old: seven days back compares with the
	// seven before them, which reach past it, so it does not compare.
	var week msAnalysisJSON
	getJSON(t, mux, "/console/mishaps?format=json&w=7d", &week)
	require.False(t, week.Compared)
	body := getHTMLBody(t, mux, "/console/mishaps?w=7d")
	require.NotContains(t, msSection(t, body, `<section class="ms-card ms-sev"`, `</section>`), `class="delta"`,
		"no comparison renders no delta")

	// A report thirty days old makes the five days before the last five
	// comparable: the nine-day-old fabricated report is in them.
	rec := events.NewRecorder(db)
	_, err := rec.Record(context.Background(), core.Event{Kind: core.EventAgentMishap, SessionID: f.sess, ProjectSlug: "demo",
		TS: time.Now().UTC().AddDate(0, 0, -30), Payload: map[string]any{"description": "other: long ago", "type": "other"}})
	require.NoError(t, err)
	var five msAnalysisJSON
	getJSON(t, mux, "/console/mishaps?format=json&days=5", &five)
	require.True(t, five.Compared)
	require.Equal(t, 5, five.Total)
	require.Equal(t, 1, five.PriorTotal)
	for _, h := range five.Hazards {
		require.NotNil(t, h.Prior, h.Hazard)
		want := 0
		if h.Hazard == "high" {
			want = 1
		}
		require.Equal(t, want, *h.Prior, h.Hazard)
	}
	body = getHTMLBody(t, mux, "/console/mishaps?days=5")
	strip := msSection(t, body, `<section class="ms-card ms-sev"`, `</section>`)
	require.Contains(t, strip, "change against the 5 days before")
	require.Contains(t, msSection(t, body, `<span class="mv2-count"`, `</header>`), `<span class="delta" data-good="no"><span aria-hidden="true">&uarr;</span>400%</span>`,
		"the header's total: five against one is a rise, and a rise in mishaps is bad")
	require.Contains(t, strip, `<span class="delta" data-good="neutral">flat</span>`, "high: one against one")
	require.Contains(t, strip, `<span class="delta" data-good="no">new</span>`, "low: two against none")
}

// The Overview draws the severity strip as tiles that open each level's
// reports, the charts over the scope and window, and, before any analysis,
// the invitation to run one; the tabs and the measure switch morph in place.
func TestMishapsPage_RendersTheAnalysis(t *testing.T) {
	db, mux := newConsole(t)
	seedMishapFleet(t, db)

	body := getHTMLBody(t, mux, "/console/mishaps")
	tabs := msSection(t, body, `<nav class="tabs ms-tabs"`, `</nav>`)
	require.Contains(t, tabs, `data-seam-query`)
	require.Contains(t, tabs, `<a data-tab="overview" href="/console/mishaps" class="on"`)
	require.Contains(t, tabs, `<a data-tab="reports" href="/console/mishaps?tab=reports" class=""`)
	require.Contains(t, tabs, `<a data-tab="insights" href="/console/mishaps?tab=insights" class=""`)
	require.Contains(t, body, `<a class="ms-teaser" href="/console/mishaps?tab=insights#mishap-run" data-seam-query>`, "no analysis yet: the invitation")

	strip := msSection(t, body, `<section class="ms-card ms-sev"`, `</section>`)
	require.Contains(t, strip, `<h2 id="ms-sev-h">By hazard</h2>`, "nothing rated: hazard is the measure")
	require.Contains(t, strip, `<a class="on" href="/console/mishaps?measure=hazard"`)
	require.Contains(t, strip, `<a class="" href="/console/mishaps?measure=impact"`)
	require.Contains(t, strip, `<div class="chart-mix-bar chart-split-bar" role="img" aria-label="Mishaps by hazard: 6 in total. Critical 0%, High 33%, Moderate 0%, Low 33%, Unrated 33%.">`)
	require.Contains(t, strip, `<a class="ms-tile sev-3" href="/console/mishaps?hazard=high&amp;tab=reports" title="`+template.HTMLEscapeString(core.HazardHigh.Meaning())+`">`)
	require.Contains(t, strip, `<span class="ms-tile-fig"><strong>2</strong><small>33%</small></span>`)
	require.Contains(t, strip, `<span class="ms-tile-sub">wrong-target, ignored-warning and fabricated</span>`)
	require.Contains(t, strip, `<a class="ms-tile sev-4 is-zero" href="/console/mishaps?hazard=critical&amp;tab=reports"`)
	require.Contains(t, strip, `<a class="ms-tile series-other" href="/console/mishaps?hazard=unrated&amp;tab=reports"`)
	require.NotContains(t, strip, `class="delta"`, "all time compares with nothing")

	time := msSection(t, body, `<section class="ms-card ms-time"`, `</section>`)
	require.Contains(t, time, `<div class="chart chart-rhythm mishap-timeline"`)
	require.Contains(t, time, `class="chart-seg sev-3"`)
	require.Contains(t, time, `<li class="series-other"><i class="chart-swatch" aria-hidden="true"></i>Unrated</li>`, "the key names each layer drawn")
	require.NotContains(t, time, `>Critical</li>`, "a layer with nothing in it is not drawn")
	where := msSection(t, body, `<section class="ms-card ms-where"`, `</section>`)
	require.Contains(t, where, `<a class="chart-rank-name" href="/console/mishaps?project=demo" title="Only demo&#39;s mishaps">demo</a>`)
	require.Contains(t, where, `<span class="chart-rank-bar is-split" style="width:100.00%"><i class="chart-rank-seg sev-3"`)
	kinds := msSection(t, body, `<section class="ms-card ms-kinds"`, `</section>`)
	require.Contains(t, kinds, `href="/console/mishaps?tab=reports&amp;type=shell-trap"`, "a type's bar opens its reports")

	// The impact measure, before any rating: every report is not rated, and
	// the strip asks for the review.
	impact := msSection(t, getHTMLBody(t, mux, "/console/mishaps?measure=impact"), `<section class="ms-card ms-sev"`, `</section>`)
	require.Contains(t, impact, `<h2 id="ms-sev-h">By impact</h2>`)
	require.Contains(t, impact, `<a class="ms-tile series-other" href="/console/mishaps?impact=unrated&amp;tab=reports"`)
	require.Contains(t, impact, `<p class="ms-ask">`)
	require.Contains(t, impact, `<strong>6</strong> of 6 reports are not rated yet.`)

	// A scope with no report draws no chart.
	empty := getHTMLBody(t, mux, "/console/mishaps?project=nowhere")
	require.Contains(t, empty, "No mishaps reported in nowhere yet.")
	require.NotContains(t, empty, `<section class="ms-card ms-time"`)
}

// Every tone a chart's readout rows carry is one charts.js lets through to
// the readout's key: a hazard's step or the neutral, as the server writes them.
func TestMishapsCharts_ReadoutKeysTakeTheHazardTones(t *testing.T) {
	src, err := os.ReadFile("static/charts.js")
	require.NoError(t, err)
	m := regexp.MustCompile(`var TONE = /(.+)/;`).FindSubmatch(src)
	require.NotNil(t, m, "charts.js declares its tone allow-list")
	tone := regexp.MustCompile(string(m[1]))
	for _, h := range append(slices.Clone(core.MishapHazards), "") {
		require.True(t, tone.MatchString(hazardTone(h)), "%q: %s", h, hazardTone(h))
	}
	for _, i := range append(slices.Clone(core.MishapImpacts), "") {
		require.True(t, tone.MatchString(impactTone(i)), "%q: %s", i, impactTone(i))
	}
	require.Equal(t, hazardTone(core.HazardCritical), impactTone(core.ImpactSevere), "both measures share the four hues")
	require.False(t, tone.MatchString("sev-5"))
	require.False(t, tone.MatchString("hazard-1"), "the ramp's old names are gone")
}
