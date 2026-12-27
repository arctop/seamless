package console

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// The Knowledge sky's page is the vitals over a window, the chart, and what
// reached agents most; each vital opens the screen that explains its number.
func TestSkyPage_VitalsDrillDownWithTheirWindow(t *testing.T) {
	_, mux := newConsole(t)
	body := getHTMLBody(t, mux, skyPath+"?w=7d")
	require.Contains(t, body, "<title>Knowledge sky")
	// The SSE refresher toggles `.topbar .live`; the titlebar carries both.
	require.Contains(t, body, `class="ov2-titlebar topbar"`)
	require.Contains(t, body, `class="live ov2-title-live"`)
	require.Contains(t, body, `class="active" aria-current="page" href="?w=7d"`)
	require.Contains(t, body, `class="ov2-observed"`)
	require.Contains(t, body, `<link rel="stylesheet" href="`+staticLink(t, "screen-sky.css")+`">`)
	for _, label := range []string{"Memory reach", "Knowledge kept", "Times reached", "Sessions reached"} {
		require.Contains(t, body, label)
	}
	// Reach opens Review's ledger, whose causes can be decided. Times
	// reached and sessions reached open Retrieval's charts, the fold under
	// it; continuity the sessions that kept nothing.
	for _, href := range []string{
		`<a class="ov2-vital" href="/console/gardener#ledger" title="What kept memories from agents, on Review">`,
		`<a class="ov2-vital" href="/console/gardener?charts=1&amp;w=7d#retrieval-delivery-title"`,
		`<a class="ov2-vital" href="/console/sessions?w=7d&amp;retained=no"`,
		`<a class="ov2-vital" href="/console/gardener?charts=1&amp;w=7d#rv-retrieval" title="Sessions reached in Retrieval">`,
	} {
		require.Contains(t, body, href)
	}
	// Each lands on a part its page has, also with nothing passed over.
	links := regexp.MustCompile(`<a class="ov2-vital" href="([^"#]*)#([^"]*)"`).FindAllStringSubmatch(body, -1)
	require.Len(t, links, 3)
	for _, m := range links {
		require.Contains(t, getHTMLBody(t, mux, html.UnescapeString(m[1])), `id="`+m[2]+`"`, m[0])
	}
	// What waits, what moves and which projects are other screens'.
	for _, gone := range []string{`class="ov2-attn`, "Work in motion", `class="ov2-live"`, `aria-label="Recent activity"`,
		`aria-label="Recently active projects"`, `id="home-health"`} {
		require.NotContains(t, body, gone)
	}
}

// Below Advanced, where Review does not offer the charts, no vital links to
// their fold.
func TestSkyPage_NoLinkToTheChartsBelowAdvanced(t *testing.T) {
	db, mux := newConsole(t)
	setLevel(t, db, "standard")
	body := getHTMLBody(t, mux, skyPath)
	require.Contains(t, body, "Times reached")
	require.Contains(t, body, `<a class="ov2-vital" href="/console/gardener#ledger"`)
	require.NotContains(t, body, "charts=1")
}

// A database with nothing in it says so in words: the vitals show n/a and keep
// their links (the destination explains why there is nothing), and Memories'
// own empty state stands where the chart would.
func TestSkyPage_EmptyDatabaseDrawsNoHollowPanel(t *testing.T) {
	_, mux := newConsole(t)
	body := getHTMLBody(t, mux, skyPath)
	require.NotContains(t, body, `class="delta"`, "no prior window and no data means no comparison chip")
	require.NotContains(t, body, `class="ov2-spark"`, "a metric with no series draws no sparkline")
	require.Contains(t, body, `class="ov2-vitals"`)
	require.Contains(t, body, "n/a")
	require.Contains(t, body, "no session in this window, so nothing could have reached an agent")
	require.Contains(t, body, `<a class="ov2-vital" href="/console/gardener?charts=1&amp;w=24h#rv-retrieval"`)
	require.NotContains(t, body, `id="sky"`)
	kitEmptyBlock(t, body, "memories")
	require.Equal(t, http.StatusNotFound, getPeek(t, mux, skyPath+"?part=chart").Code, "no memory, no chart to answer")
}

// The page answers with the frame: its head, search, readout and legend, and
// no star. ?part=chart answers the panel with the chart in it and nothing of
// the page; ?chart=1 is the page with it, for a browser that runs no script.
func TestSkyPage_TheChartIsALazySection(t *testing.T) {
	for _, lvl := range config.ConsoleLevels {
		t.Run(lvl, func(t *testing.T) {
			c := ndNew(t, lvl, ndAllOn)
			m := writeMemory(t, c.mgr, core.KindGotcha, "example-ops", "sky-gotcha", "a gotcha")
			writeMemory(t, c.mgr, core.KindDecision, "", "sky-global", "a global decision")

			page := getHTMLBody(t, c.mux, skyPath)
			require.Contains(t, page, `<section class="ov2-panel sky-panel" id="sky" aria-label="Every memory" data-live-v="none">`)
			require.Contains(t, page, `<div class="sky-wait" id="sky-wait" data-live-skip><a class="btn small" href="/console/sky?chart=1" data-sky-load data-no-panel>`)
			require.NotContains(t, page, `class="sky-svg"`)
			require.NotContains(t, page, `id="s-`)
			require.NotContains(t, page, "a gotcha", "no star's words travel before the chart")
			for _, there := range []string{`data-sky-q`, `data-sky-band="0"`, `data-sky-scope="example-ops"`, `data-sky-kind="gotcha"`, `data-sky-fold`} {
				require.Contains(t, page, there, "the search and the filters are there before the chart")
			}
			require.Equal(t, strings.Contains(page, `class="ov2-vitals"`), lvl != "basic")

			part := getHTMLBody(t, c.mux, skyPath+"?part=chart")
			require.Regexp(t, `^\s*<section class="ov2-panel sky-panel" id="sky" aria-label="Every memory" data-live-v="[0-9a-f]{16}">`, part)
			require.Contains(t, part, `id="s-`+m.ID+`"`)
			require.NotContains(t, part, `id="sky-wait"`)
			for _, of := range []string{"<html", `class="sidebar"`, `class="ov2-vitals"`, "<script"} {
				require.NotContains(t, part, of, "the panel alone")
			}

			whole := getHTMLBody(t, c.mux, skyPath+"?chart=1")
			require.Contains(t, whole, `id="s-`+m.ID+`"`)
			require.NotContains(t, whole, `id="sky-wait"`)
			require.Contains(t, whole, `class="sidebar"`)
		})
	}
}

// Levels hide, they do not change: Basic draws the chart and one plain line
// where Standard has the vitals and the panels, and the JSON is complete at
// both, with no chart in it.
func TestSkyPage_JSONIsCompleteAtEveryLevel(t *testing.T) {
	var shapes []map[string]any
	for _, lvl := range []string{"basic", "advanced"} {
		c := ndNew(t, lvl, config.Features{})
		writeMemory(t, c.mgr, core.KindGotcha, "example-ops", "sky-gotcha", "a gotcha")
		now := time.Now().UTC()
		require.NoError(t, store.CreateSession(context.Background(), c.db, core.Session{ID: mustID(t), Name: "cc/one", ProjectSlug: "example-ops",
			Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
		var data map[string]any
		getJSON(t, c.mux, skyPath+"?format=json&w=7d", &data)
		require.Len(t, data["Vitals"], 4)
		require.EqualValues(t, 1, data["SessInWindow"])
		require.EqualValues(t, 1, data["ActiveMemories"])
		require.Equal(t, "7d", data["Window"])
		for _, gone := range []string{"Sky", "Attention", "Live", "Projects", "Recent", "Mishaps", "Motion"} {
			require.NotContains(t, data, gone)
		}
		shapes = append(shapes, data)
	}
	for key := range shapes[1] {
		require.Contains(t, shapes[0], key, "basic's JSON has every key")
	}
}

// What a page that holds the frame, a chart or nothing is answered with on a
// live refresh. The frame is answered with the frame, drawn against it, so an
// answer that meets a chart which arrived meanwhile does not apply; a page
// that says it lost what it held gets the chart whole; a page that names
// nothing gets the frame and asks for the chart itself.
func TestSkyPage_RefreshOfAFrameStaysAFrame(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	writeMemory(t, c.mgr, core.KindGotcha, "example-ops", "sky-gotcha", "a gotcha")
	const panel = `<section class="ov2-panel sky-panel" id="sky" aria-label="Every memory" data-live-v="`

	held := liveGet(t, c.mux, skyPath, skyWaiting).Body.String()
	require.Contains(t, held, panel+`none" data-live-base="none">`)
	require.Contains(t, held, `id="sky-wait"`)
	require.NotContains(t, held, `class="sky-svg"`)

	silent := liveGet(t, c.mux, skyPath, "").Body.String()
	require.Contains(t, silent, panel+`none">`)

	lost := liveGet(t, c.mux, skyPath, "lost").Body.String()
	require.Regexp(t, panel+`[0-9a-f]{16}">`, lost)
	require.Contains(t, lost, `class="sky-svg"`)

	// The browser's half: a page whose view an answer did not fit names a
	// version no server knows (navigation.js), so it is answered whole.
	require.Contains(t, lvBody(t, string(navigationJS), "function forgetHeldViews() {"), "el.setAttribute('data-live-v', 'lost');")
}

// A chart drawn while a locked project is open in this browser is never
// remembered or diffed against: the ledger is every request's.
func TestSkyPage_AnUnlockedChartIsNotRemembered(t *testing.T) {
	lc := newLockedConsole(t)
	writeMemory(t, lc.mgr, core.KindGotcha, openSlug, "open-one", "d")
	hidden := writeMemory(t, lc.mgr, core.KindGotcha, lockedSlug, "locked-one", "d")
	cookie := lc.unlockByTerminal(t)
	_, open := lc.get(t, skyPath+"?part=chart", cookie)
	require.Contains(t, open, `id="s-`+hidden.ID+`"`, "the unlocked browser sees the project's star")
	held := skyVersion(t, open)
	req := lc.browser(http.MethodGet, skyPath, "", nil)
	req.Header.Set(liveHeader, "1")
	req.Header.Set(skyHeader, held)
	rr := httptest.NewRecorder()
	lc.mux.ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)
	body := rr.Body.String()
	require.NotContains(t, body, "data-live-base", "that chart was never remembered: the answer is whole")
	require.NotContains(t, body, hidden.ID, "not even as a star that left")
}

// The script's side of the lazy section: it asks after the first paint, when
// the panel comes near the viewport, never while the sky is folded; a search
// or a filter asks at once; and what lands does not replace a chart a refresh
// brought meanwhile.
func TestSkyScript_AsksForTheChartWhenItIsWanted(t *testing.T) {
	js := string(skyJS)
	require.Contains(t, js, "requestAnimationFrame(function () { setTimeout(arm, 0); });")
	require.Equal(t, 1, strings.Count(js, "fetch("), "one place asks")
	arm := lvBody(t, js, "function arm() {")
	lvInOrder(t, arm, "if (!place || asking || failed || folded()) return;", "new IntersectionObserver(", "ask();", "rootMargin: NEAR", "nearing.observe(place);")
	ask := lvBody(t, js, "function ask() {")
	lvInOrder(t, ask, "if (asking || !waiting() || folded()) return;", "fetch('/console/sky?part=chart'",
		"if (waiting()) {", "window.SeamConsole.morph(sky(), fresh);", "classList.toggle('is-failed', failed)", "refresh(true);")
	require.Contains(t, lvBody(t, js, "function commit() {"), "if (filtering(state) && !failed) ask();")
	require.Contains(t, lvBody(t, js, "document.addEventListener('seam:content-updated', function () {"), "arm();")
	// The fold is this browser's, read from the root before the first paint
	// (page-head.js), and unfolding asks.
	require.Contains(t, js, "page.getAttribute('data-sky') === 'folded'")
	head, err := pageScriptFS.ReadFile("static/page-head.js")
	require.NoError(t, err)
	require.Contains(t, string(head), "seamless-sky")
	require.NotContains(t, string(staticFiles["screen-sky.css"].body), "@import")
}
