package console

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// The Library's rail and shelves (library_rail.go): the left column that
// narrows the one list, and the few things to open over it while nothing
// narrows it.

// lrRail is the page's rail, from its opening tag to its end.
func lrRail(t *testing.T, body string) string {
	t.Helper()
	return itPart(t, body, `<aside class="lib-rail3 mv2-controls" id="mv2-controls" aria-label="Narrow the Library">`, "</aside>")
}

// lrRowRe reads a rail row: its link, whether it is the choice made, its
// label and its count.
var lrRowRe = regexp.MustCompile(`<a class="ml-chip( on)?" href="([^"]+)"[^>]*>(?:<i class="kdot" data-kind="[a-z]+"></i>)?([^<]+)<span class="n">(\d+)</span></a>`)

// lrRows are the rows of a stretch of the rail, in order, as "label count",
// the chosen one starred.
func lrRows(markup string) []string {
	var out []string
	for _, m := range lrRowRe.FindAllStringSubmatch(markup, -1) {
		row := m[3] + " " + m[4]
		if m[1] != "" {
			row += " *"
		}
		out = append(out, row)
	}
	return out
}

// Each row of the rail is a choice with what it would show: the whole
// Library, its two halves, the kinds under Memories, the plan narratives
// under Notes. The half the list leaves out is counted too, under the
// filters both halves know, so the rail reads the same whichever is open.
func TestLibRail_EveryRowCountsWhatItWouldShow(t *testing.T) {
	_, mgr, _, mux := itFixture(t, "advanced")
	at := time.Now().UTC().Add(-time.Hour)
	trap := libMemory(t, mgr, core.KindGotcha, "example-ops", "ops-trap", at)
	trap.Tags = []string{"research"}
	_, err := mgr.WriteMemory(t.Context(), trap)
	require.NoError(t, err)
	libMemory(t, mgr, core.KindGotcha, "example-web", "web-trap", at)
	libMemory(t, mgr, core.KindDecision, "", "shared-choice", at)
	libNote(t, mgr, "example-ops", "ops-plan", "Ops plan", at, []string{"plan:ops-v2"})
	libNote(t, mgr, "example-web", "web-survey", "Web survey", at, []string{"research"})
	libNote(t, mgr, "example-ops", "cc-agent-1", "A working copy", at, []string{"agent-cache"})

	what := func(path string) []string {
		return lrRows(itPart(t, lrRail(t, getHTMLBody(t, mux, path)), `<nav class="ml-kinds lf" aria-label="What to show"`, "</nav>"))
	}
	require.Equal(t, []string{"Everything 5 *", "Memories 3", "gotcha 2", "decision 1", "Notes 2", "Plan narratives 1"}, what(libraryPath),
		"the working copy is folded, and counted on its own line")
	require.Equal(t, []string{"Everything 5", "Memories 3 *", "gotcha 2", "decision 1", "Notes 2", "Plan narratives 1"}, what(libraryPath+"?type=memories"))
	require.Equal(t, []string{"Everything 5", "Memories 3", "gotcha 2 *", "decision 1", "Notes 2", "Plan narratives 1"}, what(libraryPath+"?kind=gotcha"),
		"a kind chosen marks the kind; Memories leads back to every kind")
	require.Equal(t, []string{"Everything 5", "Memories 3", "gotcha 2", "decision 1", "Notes 2 *", "Plan narratives 1"}, what(libraryPath+"?type=notes"),
		"beside the notes the memories are still counted, kind by kind")
	require.Equal(t, []string{"Everything 2", "Memories 1", "gotcha 1", "Notes 2 *", "Plan narratives 1"}, what(libraryPath+"?project=example-ops&type=notes&caches=1"),
		"under a project, with the working copies shown: Notes leads to them too, Everything folds them again")
	require.Equal(t, []string{"Everything 2 *", "Memories 1", "gotcha 1", "Notes 1"}, what(libraryPath+"?tag=research"),
		"under a tag: no plan narrative carries it, so that row is not drawn")
	require.Equal(t, []string{"Everything 2", "Memories 1", "gotcha 1", "Notes 1 *"}, what(libraryPath+"?q=web&type=notes"), "under the text")

	rail := lrRail(t, getHTMLBody(t, mux, libraryPath))
	require.Contains(t, rail, `<span class="nl-fold" data-nl-fold>1 agent working copy folded &middot; <a href="/console/library?caches=1"`)
	require.Equal(t, []string{"research 2"}, lrRows(nlTags(t, rail)), "a tag counts both halves")

	// The kinds link to the memories of that kind, keeping what narrows both.
	narrowed := lrRail(t, getHTMLBody(t, mux, libraryPath+"?project=example-ops&q=trap&type=notes"))
	require.Contains(t, narrowed, `href="/console/library?kind=gotcha&amp;project=example-ops&amp;q=trap&amp;type=memories"`)
	require.Contains(t, narrowed, `<a class="ml-chip" href="/console/library?project=example-ops&amp;q=trap">Everything<span class="n">1</span></a>`)
}

// The rail lists the scopes that hold most, most first, at most railProjects
// of them; the one chosen leads and gives every project back. The switcher
// under them holds every project, whatever the rail lists.
func TestLibRail_ProjectsBusiestFirst(t *testing.T) {
	_, mgr, _, mux := itFixture(t, "advanced")
	at := time.Now().UTC().Add(-time.Hour)
	for i := range railProjects + 2 {
		project := fmt.Sprintf("example-p%02d", i)
		for j := range i + 1 {
			libMemory(t, mgr, core.KindGotcha, project, fmt.Sprintf("m-%02d-%02d", i, j), at)
		}
	}
	libNote(t, mgr, fmt.Sprintf("example-p%02d", railProjects+1), "one-note", "One note", at, nil)

	projects := func(path string) []string {
		return lrRows(itPart(t, lrRail(t, getHTMLBody(t, mux, path)), `<nav class="ml-kinds lf-list" aria-label="Project"`, "</nav>"))
	}
	listed := projects(libraryPath)
	require.Len(t, listed, railProjects)
	last := railProjects + 1
	require.Equal(t, []string{
		fmt.Sprintf("example-p%02d %d", last, last+2), // its memories and its note
		fmt.Sprintf("example-p%02d %d", last-1, last),
		fmt.Sprintf("example-p%02d %d", last-2, last-1),
	}, listed[:3], "memories and notes together, most first")
	require.NotContains(t, strings.Join(listed, " "), "example-p00", "the quietest wait in the switcher")
	rail := lrRail(t, getHTMLBody(t, mux, libraryPath))
	require.Contains(t, rail, `data-lf-projects aria-label="2 more projects" title="Every project is in the list above (p)">2 more</button>`)
	require.Less(t, strings.Index(rail, `<details class="menu scope"`), strings.Index(rail, `aria-label="Project" data-seam-query>`), "the switcher leads its group")

	chosen := getHTMLBody(t, mux, libraryPath+"?project=example-p00")
	require.Equal(t, "example-p00 1 *", projects(libraryPath + "?project=example-p00")[0], "the one chosen leads, whatever it holds")
	require.Contains(t, lrRail(t, chosen), `<a class="ml-chip on" href="/console/library" title="Show every project again" aria-current="true">example-p00`)
	v := scParse(t, chosen)
	require.Equal(t, "example-p00", v.Current)
	require.Len(t, append(append([]scRow{}, v.Active...), v.Quiet...), railProjects+2, "the switcher holds them all")
}

// The rail is the way out of a half or a project that holds nothing, so it
// stays while the Library holds anything: the list's place says what is
// missing. A Library that holds nothing at all draws no rail.
func TestLibRail_StaysWhileTheLibraryHoldsAnything(t *testing.T) {
	_, mgr, _, mux := itFixture(t, "advanced")
	libMemory(t, mgr, core.KindGotcha, "example-ops", "ops-trap", time.Now().UTC().Add(-time.Hour))

	notes := libMain(t, getHTMLBody(t, mux, libraryPath+"?type=notes"))
	require.Contains(t, notes, `data-empty="`, "no note yet: the page says so")
	require.NotContains(t, notes, `data-ml-list`)
	require.Equal(t, []string{"Everything 1", "Memories 1", "gotcha 1", "Notes 0 *"},
		lrRows(itPart(t, lrRail(t, notes), `<nav class="ml-kinds lf" aria-label="What to show"`, "</nav>")), "and the rail leads back")
	require.Contains(t, lrRail(t, notes), `<details class="menu scope"`, "with the project switcher")

	_, _, _, bare := itFixture(t, "advanced")
	for _, path := range []string{libraryPath, libraryPath + "?type=memories", libraryPath + "?type=notes"} {
		page := libMain(t, getHTMLBody(t, bare, path))
		require.Contains(t, page, `data-empty="`, path)
		require.NotContains(t, page, `class="lib-rail3`, path)
		require.NotContains(t, page, `class="lib-cols"`, path)
	}
}

// The toggles stand in the rail, each with its count at the row's end: the
// starred of both halves, and what only a memory has, which leads to the
// memories it keeps.
func TestLibRail_Toggles(t *testing.T) {
	_, mgr, _, mux := itFixture(t, "advanced")
	at := time.Now().UTC().Add(-time.Hour)
	m := libMemory(t, mgr, core.KindGotcha, "example-ops", "ops-trap", at)
	gone := libMemory(t, mgr, core.KindGotcha, "example-ops", "ops-old", at)
	n := libNote(t, mgr, "example-ops", "ops-note", "Ops note", at, nil)
	require.Equal(t, http.StatusSeeOther, postForm(mux, "/console/memories/"+gone.ID+"/archive", "").Code)
	for kind, id := range map[string]string{"memory": m.ID, "note": n.ID} {
		require.Equal(t, http.StatusSeeOther, postFavorite(mux, kind, id, url.Values{"favorite": {"1"}}).Code)
	}

	rail := lrRail(t, getHTMLBody(t, mux, libraryPath))
	flags := itPart(t, rail, `<div class="lib-flags" data-seam-query>`, "</div>")
	require.Regexp(t, `<a class="lib-flag" href="/console/library\?fav=1" title="Show only starred items">.*?Starred<span class="n">2</span></a>`, flags)
	require.Regexp(t, `<a class="lib-flag" href="/console/library\?surfaced=never"[^>]*>.*?Never reached<span class="n">1</span></a>`, flags)
	require.Regexp(t, `<a class="lib-flag" href="/console/library\?status=inactive"[^>]*>.*?Archived and superseded<span class="n">1</span></a>`, flags)
	require.Equal(t, 3, strings.Count(flags, `<a class="lib-flag`))

	// Never reached is a Standard fact: a Basic console draws the others.
	_, mgr2, _, basic := itFixture(t, "basic")
	libMemory(t, mgr2, core.KindGotcha, "example-ops", "ops-trap", at)
	flags = itPart(t, lrRail(t, getHTMLBody(t, basic, libraryPath)), `<div class="lib-flags" data-seam-query>`, "</div>")
	require.NotContains(t, flags, "Never reached")
	require.Contains(t, flags, "Starred")
}

// The shelf: the memories agents asked for most lately, the ones going stale,
// and what is starred, taken in turn from the rows the list read, each card
// saying why it is there. What two reasons name is one card. What was written
// today is no reason: the list under the shelf opens with it.
func TestLibShelf_PicksFromTheRowsTheListHolds(t *testing.T) {
	now := time.Date(2026, 11, 18, 15, 0, 0, 0, time.UTC)
	ago := func(days int) time.Time { return now.AddDate(0, 0, -days) }
	mems := []memoryRow{
		{ID: "M1", Kind: "gotcha", Name: "a-trap", Description: "A trap.", Utility: 0.42, Injects: 9, Updated: ago(1)},
		{ID: "M2", Kind: "constraint", Name: "a-rule", Description: "A rule.", Project: "example-ops", Utility: 0.96, Injects: 3, Updated: ago(2), Favorite: true},
		{ID: "M3", Kind: "decision", Name: "no-words", Utility: 0, Updated: ago(90), quiet: true, seen: ago(90)},
		{ID: "M4", Kind: "runbook", Name: "a-run", Description: "A run.", Utility: 0.004, Updated: ago(120), quiet: true, seen: ago(45)},
		{ID: "M5", Kind: "stage", Name: "s1", Description: "One.", Utility: 0.3},
	}
	notes := []noteRow{
		{ID: "N1", Title: "Starred note", Updated: ago(0), Favorite: true},
		{ID: "N2", Title: "Plain note", Updated: ago(0)},
	}

	shelf := shelfOf(mems, notes, now, 30, true)
	require.Equal(t, []libCard{
		{Href: "/console/memories/M2", Title: "A rule.", Reason: "asked", Why: "Asked for lately", Kind: "constraint", Scope: "example-ops", Reach: 3},
		{Href: "/console/memories/M3", Title: "no-words", Reason: "stale", Why: "Quiet for 90 days", Kind: "decision", Scope: "Shared globally"},
		{Href: "/console/notes/N1", Title: "Starred note", Reason: "starred", Why: "Starred", Scope: "Global inbox"},
		{Href: "/console/memories/M1", Title: "A trap.", Reason: "asked", Why: "Asked for lately", Kind: "gotcha", Scope: "Shared globally", Reach: 9},
	}, shelf.Cards, "one of each reason, then the second of each; a memory with no description is read by its name")
	require.Len(t, shelf.Doors, 3)
	require.Equal(t, "/console/library?sort=utility&type=memories", shelf.Doors[0].Href)
	require.Equal(t, "/console/library?stale=1", shelf.Doors[1].Href)
	require.Equal(t, "2 going stale", shelf.Doors[1].Label)
	require.Contains(t, shelf.Doors[1].Gloss, "30 days")
	require.Equal(t, "/console/library?fav=1", shelf.Doors[2].Href)
	require.Equal(t, "2 starred", shelf.Doors[2].Label)

	// A level that hides the Asked for sort has no card or door of it. What is
	// starred and going stale is drawn once.
	mems[2].Favorite = true
	basic := shelfOf(mems, notes, now, 30, false)
	require.Len(t, basic.Doors, 2)
	require.Equal(t, []string{"/console/memories/M3", "/console/notes/N1", "/console/memories/M4", "/console/memories/M2"},
		[]string{basic.Cards[0].Href, basic.Cards[1].Href, basic.Cards[2].Href, basic.Cards[3].Href})
	require.Zero(t, shelfOf([]memoryRow{{ID: "M9", Name: "plain"}}, notes[1:], now, 30, true), "nothing worth a card: no shelf")
}

// The shelf stands on the front page alone: anything that narrows the list,
// orders it another way or asks for more rows leaves it out. A card is a link
// to the item, read in place as a row of the list is.
func TestLibShelf_OnTheFrontPageOnly(t *testing.T) {
	_, mgr, _, mux := itFixture(t, "advanced")
	at := time.Now().UTC().Add(-time.Hour)
	m := libMemory(t, mgr, core.KindGotcha, "example-ops", "ops-trap", at)
	n := libNote(t, mgr, "example-ops", "ops-note", "Ops note", at, []string{"research"})
	const open = `<section class="lib-shelf" aria-labelledby="ls-hd">`
	require.NotContains(t, getHTMLBody(t, mux, libraryPath), open, "nothing to put on the shelf yet")
	for kind, id := range map[string]string{"memory": m.ID, "note": n.ID} {
		require.Equal(t, http.StatusSeeOther, postFavorite(mux, kind, id, url.Values{"favorite": {"1"}}).Code)
	}

	front := getHTMLBody(t, mux, libraryPath)
	shelf := itPart(t, front, open, "</section>")
	require.Contains(t, shelf, `<h2 id="ls-hd">Worth opening</h2><a href="/console/library?fav=1" title="What you starred." data-seam-query>2 starred`)
	require.Contains(t, shelf, `<a class="ls-card" href="/console/memories/`+m.ID+`" data-reason="starred" data-memory-kind="gotcha"><span class="ls-why">Starred</span><span class="ls-t">about ops-trap</span>`)
	require.Contains(t, shelf, `<a class="ls-card" href="/console/notes/`+n.ID+`" data-reason="starred"><span class="ls-why">Starred</span><span class="ls-t">Ops note</span>`)
	require.Less(t, strings.Index(front, open), strings.Index(front, `<section class="ml-list"`), "over the list")
	require.Equal(t, 1, strings.Count(front, "<h1>"), "one h1; the shelf's name is an h2")

	for _, narrowed := range []string{"?type=memories", "?type=notes", "?q=ops", "?project=example-ops", "?project=global", "?tag=research",
		"?fav=1", "?sort=name", "?show=100", "?kind=gotcha", "?status=inactive", "?plans=1", "?caches=1", "?surfaced=never"} {
		require.NotContains(t, getHTMLBody(t, mux, libraryPath+narrowed), open, narrowed)
	}
	require.True(t, frontPage(libTypeAll, libQuery{Sort: libDefaultSort}, memoryView{}, noteView{}))
	require.False(t, frontPage(libTypeAll, libQuery{Sort: libDefaultSort}, memoryView{Stale: true}, noteView{}))

	// A project's tab is the list, never the front page.
	require.NotContains(t, getHTMLBody(t, mux, "/console/library?type=memories&project=example-ops"), "lib-shelf")
}

// The page's script (static/page-library.js): the filter asks as the owner
// types, through the console's one loader, and the field over the opened
// tags finds one among them with no request.
func TestLibScript_FilterAsYouTypeAndFindATag(t *testing.T) {
	js := string(staticFiles["page-library.js"].body)
	for _, want := range []string{
		"SeamConsole.page('page-library.js', function (main, life) {",
		// Typing: after a pause, through load, one history entry a visit.
		"pause = life.after(130, function () { ask(input.form); });",
		"window.SeamConsole.load(url.href, { history: typed ? 'replace' : 'push', source: 'query' });",
		"if (!input.matches || !input.matches(QUERY) || e.isComposing) return;",
		"input.setAttribute('data-live-skip', '');",
		// An empty filter is no parameter: the address is the list's own.
		"if (typeof value === 'string' && !(key === 'q' && !value.trim())) url.searchParams.append(key, value);",
		// Enter asks once: the console's own submit handler is not reached.
		"e.preventDefault();\n    life.clear(pause);\n    ask(form);",
		// More under the projects opens the switcher that holds them all.
		"var pick = main.querySelector('.lib-rail3 details[data-scope] > summary');\n      if (pick) pick.click();",
		// The tags: found among the ones the opened group drew, put back
		// after a live refresh; Enter is the field's own submit, so the page
		// reads no key of its own.
		"if (!e.target.querySelector('[data-lf-find]').value.trim()) e.preventDefault();\n    else if (first) { e.preventDefault(); first.click(); }",
		"chip.hidden = !!q && label.toLowerCase().indexOf(q) < 0;",
		"life.on(document, 'seam:content-updated', function () {\n    drawTags();",
	} {
		require.Contains(t, js, want)
	}
	for _, never := range []string{"fetch(", "XMLHttpRequest", "location.reload", "location.assign", "setTimeout(", "setInterval(", "addEventListener(", "'keydown'"} {
		require.NotContains(t, js, never, "the page's script asks through the loader and lives through its life")
	}

	// The markup the script reads is the template's.
	src, err := templateFS.ReadFile("templates/library_shared.html")
	require.NoError(t, err)
	for _, hook := range []string{`<form class="search lib-query" method="get" action="{{.Base}}" data-seam-query>`, `data-lf-tags>`, `data-lf-find>`,
		`data-lf-none hidden>`, `<a class="lf-all" href="{{.TagsHref}}" data-seam-query data-lf-all aria-label="Fewer tags">Fewer</a>`, `data-lf-projects `} {
		require.Contains(t, string(src), hook)
	}
	// Without script the tags open as a page of their own, and the field
	// filters the list by what was typed; the projects' More, which opens
	// the switcher, is not drawn.
	require.Contains(t, string(src), `<form class="lf-find" role="search" method="get" action="{{$.Base}}" data-seam-query data-lf-form data-live-skip>`)
	css := string(staticFiles["screen-library.css"].body)
	require.Contains(t, css, "\nhtml:not(.js) button.lf-all { display: none; }\n")
	require.Contains(t, css, "\n.lf-list .ml-chip[hidden] { display: none; }\n")
}

// The reader docks beside the list on a wide screen, by the stylesheet alone:
// the panel's script and markup are the ones every page has.
func TestLibDock_IsTheStylesheets(t *testing.T) {
	css := string(staticFiles["screen-library.css"].body)
	for _, want := range []string{
		"@media (min-width: 1360px) {\n  :root:has(.lib-front) { --lib-dock: clamp(540px, 37vw, 720px); }",
		":root:has(.lib-front) .read-scrim { display: none; }",
		":root:has(.lib-front):has(.read-panel:not([hidden])) .main { padding-right: calc(var(--lib-dock) + 32px); }",
	} {
		require.Contains(t, css, want)
	}
	require.NotContains(t, string(staticFiles["panel.js"].body), "lib-front", "the panel knows no page")
}
