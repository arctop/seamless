package console

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strings"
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
	require.Equal(t, 2, high.timelineTotal(), "the timeline draws what the filters select")
	require.Len(t, high.Projects, 2, "demo's and the global scope's high-hazard reports")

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

	// Nothing selected, nothing drawn.
	var none msAnalysisJSON
	getJSON(t, mux, "/console/mishaps?format=json&hazard=critical", &none)
	require.Empty(t, none.Timeline)
	require.Empty(t, none.Bucket)
	require.Empty(t, none.Projects)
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
	require.NotContains(t, msSection(t, body, `<section class="mishap-hazards"`, `</section>`), `class="delta"`,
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
	strip := msSection(t, body, `<section class="mishap-hazards"`, `</section>`)
	require.Contains(t, strip, "change against the 5 days before")
	require.Contains(t, strip, `<span class="delta" data-good="no"><span aria-hidden="true">&uarr;</span>400%</span>`,
		"five against one is a rise, and a rise in mishaps is bad")
	require.Contains(t, strip, `<span class="delta" data-good="neutral">flat</span>`, "high: one against one")
	require.Contains(t, strip, `<span class="delta" data-good="no">new</span>`, "low: two against none")
}

// The page draws the strip as filters, the charts, and the reports in their
// hazard's tone; every filter link morphs in place.
func TestMishapsPage_RendersTheAnalysis(t *testing.T) {
	db, mux := newConsole(t)
	seedMishapFleet(t, db)

	body := getHTMLBody(t, mux, "/console/mishaps")
	strip := msSection(t, body, `<section class="mishap-hazards"`, `</section>`)
	require.Contains(t, strip, `<div class="chart-mix-bar chart-split-bar" role="img" aria-label="Mishaps by hazard: 6 in total. Critical 0%, High 33%, Moderate 0%, Low 33%, Unrated 33%.">`)
	require.Contains(t, strip, `<nav class="mishap-hazard-tiles" aria-label="Filter by hazard" data-seam-query>`)
	require.Contains(t, strip, `<a class="mishap-hazard-tile is-all on" href="/console/mishaps" data-hazard="" title="Every report, whatever its hazard" aria-current="true">`)
	require.Contains(t, strip, `<a class="mishap-hazard-tile hazard-3" href="/console/mishaps?hazard=high" data-hazard="high" title="`+
		core.HazardHigh.Meaning()+`"><span class="mishap-hazard-name"><i class="chart-swatch" aria-hidden="true"></i>High</span>`+
		`<span class="mishap-hazard-fig"><strong>2</strong><small>33%</small></span><span class="mishap-hazard-types">wrong-target, ignored-warning and fabricated</span></a>`)
	require.Contains(t, strip, `<a class="mishap-hazard-tile series-other" href="/console/mishaps?hazard=unrated" data-hazard="unrated"`)
	require.Contains(t, strip, "rated by type</span>", "all time compares with nothing")

	analysis := msSection(t, body, `<div class="mishap-analysis">`, `<div class="ops-list">`)
	require.Contains(t, analysis, `<strong id="mishaps-time-h">mishaps by day</strong>`)
	require.Contains(t, analysis, `<div class="chart chart-rhythm mishap-timeline"`)
	require.Contains(t, analysis, `class="chart-seg hazard-3"`)
	require.Contains(t, analysis, `<li class="series-other"><i class="chart-swatch" aria-hidden="true"></i>Unrated</li>`, "the key names each layer drawn")
	require.NotContains(t, analysis, `>Critical</li>`, "a layer with nothing in it is not drawn")
	require.Contains(t, analysis, `<div data-seam-query><div class="chart chart-rank"`)
	require.Contains(t, analysis, `<a class="chart-rank-name" href="/console/mishaps?project=demo" title="Only demo&#39;s mishaps">demo</a>`)
	require.Contains(t, analysis, `<a class="chart-rank-name" href="/console/mishaps?project=global" title="Only the global scope&#39;s mishaps">global</a>`)
	require.Contains(t, analysis, `<span class="chart-rank-bar is-split" style="width:100.00%"><i class="chart-rank-seg hazard-3"`)
	require.Equal(t, 2, strings.Count(analysis, `<summary>`), "each chart can be read as a table")

	// A selected hazard: its tile is on and clears it, the type chips leave
	// it, the reports' head names it, and the empty state says it.
	high := getHTMLBody(t, mux, "/console/mishaps?hazard=high&w=7d")
	require.Contains(t, high, `<a class="mishap-hazard-tile hazard-3 on" href="/console/mishaps?w=7d" data-hazard="high"`)
	require.Contains(t, high, `href="/console/mishaps?type=shell-trap&amp;w=7d" data-mishap-type="shell-trap"`, "a type chip replaces the hazard")
	require.Contains(t, high, `<span class="badge mishap-hazard hazard-3" data-hazard="high"><i class="chart-swatch" aria-hidden="true"></i>high hazard</span>`)
	require.Contains(t, high, `<strong id="mishaps-time-h">high-hazard mishaps by day</strong>`)
	empty := getHTMLBody(t, mux, "/console/mishaps?hazard=critical")
	require.Contains(t, empty, "No critical-hazard mishaps reported yet.")
	require.NotContains(t, empty, `<div class="mishap-analysis">`, "nothing selected draws no chart")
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
	require.False(t, tone.MatchString("hazard-5"))
}
