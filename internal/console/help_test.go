package console

import (
	"context"
	"database/sql"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// helpDocExists holds a registry entry's Doc to the guide: the page is
// embedded, and has the section.
func helpDocExists(t *testing.T, book *helpBook, who, doc string) {
	t.Helper()
	at, id, _ := strings.Cut(doc, "#")
	p, ok := book.Pages[at]
	require.True(t, ok, "%s: Help has no page %q", who, at)
	if id != "" {
		_, ok = p.at(id)
		require.True(t, ok, "%s: %s has no section #%s", who, at, id)
	}
}

// Every screen says what it is for in at most two sentences, the first of
// which can stand alone; and leads to a section of the guide that exists and
// is short enough to read in the panel. A Settings section has a section of
// its own there.
func TestHelpRegistry_EveryScreenHasAPurposeAndASection(t *testing.T) {
	book := helpBookFor(t)
	words, err := helpWords()
	require.NoError(t, err)
	most := 0
	for _, sc := range knownScreens() {
		require.NotEmpty(t, sc.Purpose, sc.ID)
		require.True(t, strings.HasSuffix(sc.Purpose, "."), "%s: %q ends its sentence", sc.ID, sc.Purpose)
		require.LessOrEqual(t, strings.Count(sc.Purpose, ". "), 1, "%s: two sentences at most, the guide has the rest: %q", sc.ID, sc.Purpose)
		require.LessOrEqual(t, len(sc.Purpose), 230, "%s: %q", sc.ID, sc.Purpose)
		require.LessOrEqual(t, len(brief(sc.Purpose)), 120, "%s: its first sentence is a line of the palette and of a level card", sc.ID)
		helpDocExists(t, book, sc.ID, sc.Doc)
		require.Contains(t, sc.Doc, "#", "%s names a section, never the whole page", sc.ID)
		at, id, _ := strings.Cut(sc.Doc, "#")
		p := book.Pages[at]
		i, _ := p.at(id)
		size := len(book.part(p, i, 3).HTML)
		most = max(most, size)
		require.LessOrEqual(t, size, 24<<10, "%s: Read more opens %d bytes", sc.ID, size)
		for _, name := range sc.Words {
			_, ok := helpWordNamed(words, name)
			require.True(t, ok, "%s names %q, which the glossary does not have", sc.ID, name)
		}
	}
	t.Logf("the longest section a Read more opens: %d bytes", most)
	for _, sec := range settingsSections {
		helpDocExists(t, book, "Settings > "+sec.Label, sec.Doc)
	}
}

// The (i) is the registry's: a template names a screen and writes no purpose of
// its own, but for the two pages that are not their screen's own.
func TestHelpAbout_IsTheRegistrys(t *testing.T) {
	call := regexp.MustCompile(`\{\{about "([^"]+)"( "[^"]+")?\}\}`)
	named, own := map[string]bool{}, []string{}
	entries, err := templateFS.ReadDir("templates")
	require.NoError(t, err)
	for _, e := range entries {
		body := lvTemplate(t, e.Name())
		found := call.FindAllStringSubmatch(body, -1)
		require.Len(t, found, strings.Count(body, "{{about "), "%s: {{about \"<screen id>\"}}", e.Name())
		for _, m := range found {
			named[m[1]] = true
			if m[2] != "" {
				own = append(own, m[1])
			}
		}
	}
	require.ElementsMatch(t, []string{"gardener", "held"}, own,
		"the decision history, and Held writes while it holds proposals alone; every other page says its screen's purpose")
	for _, sc := range knownScreens() {
		require.True(t, named[sc.ID], "%s draws the (i)", sc.ID)
	}

	about, err := pageAbout("mishaps")
	require.NoError(t, err)
	sc, _ := screenByID("mishaps")
	require.Contains(t, string(about), html.EscapeString(sc.Purpose))
	require.Contains(t, string(about), ` <a href="/console/help/reference/console?s=mishaps" aria-label="Read more about Mishaps">Read more</a></p></details>`)
	_, err = pageAbout("no-such-screen")
	require.Error(t, err, "a typo fails the page's render, never draws an (i) with nothing in it")
}

// A template or a page model that links the guide links a section that exists.
func TestHelpLinks_TheConsolesOwnAreGood(t *testing.T) {
	book := helpBookFor(t)
	link := regexp.MustCompile(`\{\{guide "([^"]+)"\}\}`)
	entries, err := templateFS.ReadDir("templates")
	require.NoError(t, err)
	n := 0
	for _, e := range entries {
		for _, m := range link.FindAllStringSubmatch(lvTemplate(t, e.Name()), -1) {
			n++
			helpDocExists(t, book, e.Name(), m[1])
		}
	}
	require.GreaterOrEqual(t, n, 5)
	for _, href := range []string{peerAuthGuide, docHref("guides/peer-auth#restricted-local-accounts"), docHref("guides/network-install")} {
		at := strings.ReplaceAll(strings.TrimPrefix(href, helpPath+"/"), "?s=", "#")
		helpDocExists(t, book, "privacy.go", at)
	}
}

// The guide's routes: the contents, a page, a section, each as a page and as
// the panel's fragment; what does not exist is a 404 that says what.
func TestHelpRoutes_Guide(t *testing.T) {
	_, mux := newConsoleLevel(t, config.Features{}, "basic")
	index := getHTMLBody(t, mux, "/console/help")
	for _, want := range []string{"Start here", "Quickstart", "How it works", "Guides", `href="/console/help/reference/console"`,
		"the guide of the version that is running", `href="https://thereisnospoon.org/docs/"`} {
		require.Contains(t, index, want)
	}
	require.Contains(t, index, staticFiles["help.css"].version)

	page := getHTMLBody(t, mux, "/console/help/reference/console")
	require.Contains(t, page, `<a href="/console/help/reference/console?s=mishaps">Mishaps</a>`)
	require.NotContains(t, page, `aria-label="On this page"`, "one list of its sections, not two")
	require.Less(t, len(page), 60<<10, "the console reference opens on its contents, not on its 300 KB")

	section := getHTMLBody(t, mux, "/console/help/reference/console?s=mishaps")
	require.Contains(t, section, `<h2 class="help-title">Mishaps</h2>`)
	require.Contains(t, section, `aria-label="On this page"`)
	require.Contains(t, section, `<a href="/console/help/reference/console?s=mishaps" aria-current="true">Mishaps</a>`)
	require.Contains(t, section, `href="https://thereisnospoon.org/docs/reference/console/#mishaps"`, "the website's own section")
	require.NotContains(t, section, "/console/messages")

	peek := getHTMLBody(t, mux, "/console/help/reference/console?s=mishaps&peek=1")
	require.True(t, strings.HasPrefix(strings.TrimSpace(peek), `<article class="peek-entity`), "the panel's fragment")
	require.Contains(t, peek, `<h2 class="peek-title">Mishaps</h2>`)
	require.NotContains(t, peek, "On this page")
	require.NotContains(t, peek, "data-no-panel", "a link in the panel goes a step deeper in the panel")
	require.Contains(t, page, "data-no-panel", "a link on the page is a page's")
	t.Logf("a section in the panel: mishaps %d bytes; the page with it: %d", len(peek), len(section))

	// A section of a section says the way up.
	deep := getHTMLBody(t, mux, "/console/help/reference/console?s=backups&peek=1")
	require.Contains(t, deep, `<a href="/console/help/reference/console?s=settings">Settings</a>`)

	var v helpView
	getJSON(t, mux, "/console/help/reference/console?s=mishaps&format=json", &v)
	require.Equal(t, "Mishaps", v.Name)
	require.NotEmpty(t, v.Text)

	for path, says := range map[string]string{
		"/console/help/changelog":                    "changelog",
		"/console/help/reference/console?s=no-such":  "no-such",
		"/console/help/reference/console?s=x&peek=1": "has no section",
	} {
		rr := getPeek(t, mux, path)
		require.Equal(t, http.StatusNotFound, rr.Code, path)
		require.Contains(t, rr.Body.String(), says, path)
	}
	require.Equal(t, http.StatusBadRequest, getPeek(t, mux, "/console/help/reference/console?s=a&s=b").Code)

	req, err := http.NewRequest(http.MethodGet, "/console/help", nil)
	require.NoError(t, err)
	require.NotEqual(t, http.StatusOK, do(mux, req).Code, "the guide is behind the sign-in like every page")
}

// The dialog speaks of the page it was opened on: its screen, or its Settings
// section; and on a page no screen owns it still opens.
func TestHelpSheet_ThisScreen(t *testing.T) {
	_, mux := newConsoleLevel(t, config.Features{}, "basic")
	sheet := func(at string) string {
		return getHTMLBody(t, mux, "/console/help/sheet?at="+url.QueryEscape(at))
	}
	m := sheet("/console/memories/01M7W4E7NMFYPK6RT63ZCBRRZC?sort=name")
	sc, _ := screenByID("memories")
	require.Contains(t, m, `</svg>Memories <small>in Library</small></h3>`)
	require.Contains(t, m, html.EscapeString(sc.Purpose))
	require.Contains(t, m, `<a class="btn small primary" href="/console/help/reference/console?s=memories">Read more about Memories</a>`)
	require.Contains(t, m, `data-help-word="Supersede"`)
	for _, tab := range []string{"screen", "words", "keys"} {
		require.Contains(t, m, `role="tab" id="help-tab-`+tab+`" data-help-tab="`+tab+`" aria-controls="help-`+tab+`"`)
		require.Contains(t, m, `id="help-`+tab+`" aria-labelledby="help-tab-`+tab+`"`)
	}
	t.Logf("the dialog: %d bytes", len(m))

	b := sheet("/console/settings?s=backups")
	require.Contains(t, b, "Settings \u203a Backups")
	require.Contains(t, b, `href="/console/help/reference/console?s=backups"`)
	require.Contains(t, sheet("/console/events/01M7W4E7NMFYPK6RT63ZCBRRZC"), "This page belongs to no screen")
	for _, bad := range []string{"", "https://example.com/console/", "/elsewhere"} {
		require.Equal(t, http.StatusBadRequest, getPeek(t, mux, "/console/help/sheet?at="+url.QueryEscape(bad)).Code, bad)
	}
}

// The Words tab is the glossary: every term the page defines, the console's
// own words, and the pairs it tells apart, each once.
func TestHelpWords_AreTheGlossary(t *testing.T) {
	words, err := helpWords()
	require.NoError(t, err)
	p := helpBookFor(t).Pages["reference/glossary"]
	defined := 0
	for _, part := range p.Parts {
		if strings.HasPrefix(part.ID, "word-") {
			defined++
			continue
		}
		defined += len(regexp.MustCompile(`(?m)^\*\*[^*]+\*\*`).FindAllString(part.Body, -1))
	}
	// "**only** text shown in any index" starts a line of the Description
	// entry, and "Locked project" is a term and a word of the console: one entry.
	require.Equal(t, defined-2, len(words), "every entry of the glossary is a word of Help")
	seen := map[string]bool{}
	for _, w := range words {
		require.False(t, seen[w.Name], "%s twice", w.Name)
		seen[w.Name] = true
		require.NotEmpty(t, w.Line, w.Name)
		require.NotContains(t, w.Line, "**", w.Name)
		require.NotEmpty(t, w.Text, w.Name)
	}
	for _, c := range Words() {
		_, ok := helpWordNamed(words, c.Say)
		require.True(t, ok, "the console says %q: Help explains it", c.Say)
	}
	lease, ok := helpWordNamed(words, "lease")
	require.True(t, ok)
	require.True(t, strings.HasPrefix(lease.Line, "A time limit on something held in Seamless"), lease.Line)
}

// helpFindFor is what the palette is told at a level.
func helpFindFor(t *testing.T, feats config.Features, lvl string) helpFind {
	t.Helper()
	_, mux := newConsoleLevel(t, feats, lvl)
	var f helpFind
	getJSON(t, mux, "/console/help/find", &f)
	return f
}

func (f helpFind) place(title string) *place {
	for i := range f.Places {
		if f.Places[i].Title == title {
			return &f.Places[i]
		}
	}
	return nil
}

// The palette has no dead ends: at Basic it names a screen, a Settings section
// and an optional feature that is off, each with where it lives; what the
// sidebar shows is not named again; and at Advanced with every feature on
// nothing is left to name.
func TestHelpFind_ThePaletteNamesWhatIsHidden(t *testing.T) {
	f := helpFindFor(t, config.Features{}, "basic")
	for title, want := range map[string]place{
		"Briefing":   {Where: "a Settings section at Standard", Href: "/console/settings?s=briefing"},
		"Privacy":    {Where: "a Standard screen", Href: "/console/privacy"},
		"Retrieval":  {Where: "an Advanced screen", Href: "/console/retrieval"},
		"Context":    {Where: "an Advanced screen", Href: "/console/context"},
		"Families":   {Where: "a Standard screen", Href: "/console/families"},
		"Diary":      {Where: "optional, off: switch it on in Settings \u203a Features", Href: "/console/settings?s=features#feature-diary"},
		"Labs":       {Where: "optional, off: switch on Research labs & trials in Settings \u203a Features", Href: "/console/settings?s=features#feature-research"},
		"Repo locks": {Where: "optional, off: switch it on in Settings \u203a Features", Href: "/console/settings?s=features#feature-repo_locks"},
	} {
		got := f.place(title)
		require.NotNil(t, got, title)
		require.Equal(t, want.Where, got.Where, title)
		require.Equal(t, want.Href, got.Href, title)
		require.NotEmpty(t, got.Line, title)
	}
	for _, shown := range []string{"Home", "Memories", "Settings", "Experience", "Backups"} {
		require.Nil(t, f.place(shown), "%s is in the sidebar", shown)
	}
	for _, never := range []string{"Access requests", "Approvers", "Devices"} {
		require.Nil(t, f.place(never), "%s exists only where a lock or a networked server does", never)
	}
	require.NotEmpty(t, f.Words)
	require.Contains(t, f.Screens["/console/tasks"], "The backlog")

	// A feature that is on is named by its level, and one screen once.
	f = helpFindFor(t, featuresAll(true), "basic")
	require.Equal(t, "a Standard screen", f.place("Labs").Where)
	require.Nil(t, f.place("Diary"))
	titles := map[string]int{}
	for _, p := range helpFindFor(t, config.Features{}, "basic").Places {
		titles[p.Title]++
	}
	for title, n := range titles {
		require.Equal(t, 1, n, title)
	}
	require.Empty(t, slices.DeleteFunc(helpFindFor(t, featuresAll(true), "advanced").Places,
		func(p place) bool { return p.Title == "Warrants" }), "Advanced with everything on hides nothing (Warrants needs peer_auth)")
}

// The palette draws them: a group of its own, ahead of the sidebar's rows when
// the name fits better, and it finds a row by a word of its line.
func TestHelpFind_ThePaletteReadsIt(t *testing.T) {
	js := string(searchJS)
	require.Contains(t, lvBody(t, js, "function open() {"), "askFind();")
	require.Contains(t, js, "label: 'Not in your sidebar'")
	require.Contains(t, lvBody(t, js, "function placeRow(p) {"), "title: p.title, desc: p.about, meta: p.where, href: p.href")
	require.Contains(t, lvBody(t, js, "function ranked(items, q, strict) {"), "starts(it.about, q)")
	require.Contains(t, lvBody(t, js, "function pages(q) {"), "if (a.hasAttribute('data-more')) return;")
	sec, _ := settingsSectionByID("setup")
	require.True(t, strings.HasPrefix(sec.Blurb, "Version"), "\"version\" finds Your setup by its line")
}

// The quiet row at the sidebar's foot counts the names the Experience cards
// list above the level in force, and Advanced has none.
func TestHelpMoreScreens_CountsWhatTheCardsList(t *testing.T) {
	row := regexp.MustCompile(`<a href="/console/settings\?s=experience" data-more data-tip="(\d+) more screens?" title="([^"]+)"`)
	for _, lvl := range []string{"basic", "standard"} {
		for _, feats := range []config.Features{{}, {Research: true, RepoLocks: true}} {
			_, mux := newConsoleLevel(t, feats, lvl)
			m := row.FindStringSubmatch(getHTMLBody(t, mux, "/console/notes"))
			require.NotNil(t, m, "%s: the row is there", lvl)
			page := getHTMLBody(t, mux, "/console/settings?s=experience")
			listed := strings.Count(page, `<div data-level-adds="`)
			require.Equal(t, m[1], strconv.Itoa(listed), "%s: the number is the names the row leads to", lvl)
			require.Contains(t, m[2], "Not shown at "+titleWord(lvl)+": ")
		}
	}
	_, mux := newConsoleLevel(t, config.Features{}, "advanced")
	require.NotContains(t, getHTMLBody(t, mux, "/console/notes"), "data-more")

	// It changes with the features and the level in place: the shape the morph
	// compares holds its words.
	require.Contains(t, lvBody(t, string(navigationJS), "function navShape(nav) {"), "link.hasAttribute('data-more') ? link.textContent : ''")
}

// helpSeed adds a project with two memories, one of which reached one of its
// two sessions an hour ago.
func helpSeed(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx, now := context.Background(), time.Now().UTC()
	require.NoError(t, store.CreateProject(ctx, db, core.Project{ID: mustID(t), Slug: "example-ops", Name: "Example ops", CreatedAt: now, UpdatedAt: now}))
	var first string
	for i, name := range []string{"cc/one", "cc/two"} {
		id := mustID(t)
		if i == 0 {
			first = id
		}
		require.NoError(t, store.CreateSession(ctx, db, core.Session{ID: id, Name: name, ProjectSlug: "example-ops",
			Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	}
	reached := mustID(t)
	insertMemoryRow(t, db, reached, "deploy-order", "example-ops")
	insertMemoryRow(t, db, mustID(t), "rollback-drill", "example-ops")
	_, err := events.NewRecorder(db).Record(ctx, core.Event{TS: now.Add(-time.Hour), Kind: core.EventInjected, SessionID: first,
		ProjectSlug: "example-ops", Payload: map[string]any{"item_ids": []any{reached}}})
	require.NoError(t, err)
}

// Every name on a card above the level says what it is for.
func TestHelpExperience_CardsSayWhatEachScreenIsFor(t *testing.T) {
	_, mux := newConsoleLevel(t, config.Features{}, "basic")
	page := html.UnescapeString(getHTMLBody(t, mux, "/console/settings?s=experience"))
	for _, name := range []string{"Now", "System", "Privacy", "Interactions", "Retrieval", "Context"} {
		sc, ok := screenByID(strings.ToLower(name))
		require.True(t, ok, name)
		require.Regexp(t, `<div data-level-adds="`+name+`"><dt[^>]*>`+name+`</dt><dd[^>]*>`+regexp.QuoteMeta(brief(sc.Purpose))+`</dd></div>`, page)
	}
	for _, sec := range settingsSections {
		if sec.Min > levelBasic {
			require.Contains(t, page, sec.Label+"</dt><dd style=\"margin:0\">"+sec.Blurb+"</dd>")
		}
	}
}

// No link leads into a screen or a Settings section the level hides without
// saying which level it is of. Every page a Basic or a Standard owner has is
// walked, over the review fixture, with an item's page of each kind.
func TestHelpLevels_NoUnlabeledLinkIntoAHiddenScreen(t *testing.T) {
	link := regexp.MustCompile(`(?s)<a\b([^>]*?)href="(/console[^"]*)"([^>]*)>(.*?)</a>`)
	nav := regexp.MustCompile(`(?s)<nav class="nav".*?</nav>`)
	item := regexp.MustCompile(`^/console/(memories|notes|tasks|plans|sessions|events|projects)/[^/?]+(\?project=[^&]+)?$`)
	mux, db := pnReview(t)
	feats := config.Features{Research: true}
	for _, name := range []string{"basic", "standard"} {
		setLevel(t, db, name)
		lvl, err := parseLevel(name)
		require.NoError(t, err)
		offer := linkOffer{visible: visibleScreens(feats, lvl), lvl: lvl}
		var pages []string
		for _, sc := range offer.visible {
			pages = append(pages, sc.Href)
		}
		for _, sec := range visibleSettingsSections(lvl) {
			pages = append(pages, sec.Href())
		}
		walked, kinds := 0, map[string]int{}
		for i := 0; i < len(pages); i++ {
			page := pages[i]
			body := nav.ReplaceAllString(getHTMLBody(t, mux, page), "")
			for _, m := range link.FindAllStringSubmatch(body, -1) {
				href := html.UnescapeString(m[2])
				walked++
				if it := item.FindStringSubmatch(href); it != nil && kinds[it[1]] < 6 && !slices.Contains(pages, href) {
					kinds[it[1]]++
					pages = append(pages, href)
				}
				above := aboveLevel(href, lvl)
				if sc, ok := screenForPath(knownScreens(), strings.SplitN(href, "?", 2)[0]); ok && sc.ID == "families" && lvl < familiesCoreScreen.Min {
					above = familiesCoreScreen.Min.Label()
				}
				if words := m[4] + m[1] + m[3]; above != "" && !strings.Contains(words, above) {
					t.Errorf("%s at %s links %s, which is hidden there, without its level: %.200s", page, name, href, words)
				}
			}
		}
		require.Greater(t, walked, 400)
		require.Len(t, kinds, 7, "a page of each kind was walked: %v", kinds)
	}
	require.Equal(t, "Advanced", aboveLevel("/console/settings?s=engine", levelBasic))
	require.Equal(t, "Standard", aboveLevel("/console/now", levelBasic))
	require.Empty(t, aboveLevel("/console/settings?s=engine", levelAdvanced))
	require.Empty(t, aboveLevel("/console/events/01M7W4E7NMFYPK6RT63ZCBRRZC", levelBasic), "an event page is no screen's")
	require.Contains(t, gardenerEmpty((&gardenerStatusView{Proposing: true, Line: []statusPiece{{Text: "dedup skipped: no embeddings"}}}).at(levelBasic), false).Link.Label, "Advanced")
}

// At Basic the Knowledge sky says in one line what agents got of the knowledge
// base; the numbers are the vitals' own, and a level with the vitals has no
// line beside them.
func TestHelpVitalsLine(t *testing.T) {
	db, mux := newConsoleLevel(t, config.Features{}, "basic")
	require.NotContains(t, getHTMLBody(t, mux, skyPath), "data-vitals-line", "nothing to say of an empty knowledge base")
	helpSeed(t, db)
	page := getHTMLBody(t, mux, skyPath)
	require.Contains(t, page, "<span>1 of 2 memories reached an agent in the last 24 hours. 1 of 2 sessions got at least one.</span>")
	setLevel(t, db, "standard")
	page = getHTMLBody(t, mux, skyPath)
	require.NotContains(t, page, "data-vitals-line")
	require.Contains(t, page, "1 of 2 active memories reached an agent", "the vitals say the same number")

	require.Equal(t, "None of 1 memory reached an agent in the last 24 hours.", vitalsLine{Memories: 1}.Text())
}

// A page carries the opener and nothing of Help: neither its script, its
// stylesheet nor a word of the guide.
func TestHelpShell_CarriesTheOpenerAlone(t *testing.T) {
	_, mux := newConsoleLevel(t, config.Features{}, "basic")
	page := getHTMLBody(t, mux, "/console/notes")
	js, err := staticFiles.url("help.js")
	require.NoError(t, err)
	css, err := staticFiles.url("help.css")
	require.NoError(t, err)
	require.Contains(t, page, `<div id="help" class="keys-overlay" data-js="`+js+`" data-css="`+css+`" hidden></div>`)
	require.NotContains(t, page, `<script src="`+js)
	require.NotContains(t, page, `href="`+css)
	require.NotContains(t, page, "help-tab")
	for _, name := range []string{"help.js", "help.css"} {
		rr := getPeek(t, mux, "/console/static/"+name)
		require.Equal(t, http.StatusOK, rr.Code, name)
	}

	shell := string(shellJS)
	require.Contains(t, shell, "K.register({ key: '?', scope: 'shell',")
	require.Contains(t, lvBody(t, shell, "function openHelp(tab, word) {"), "s.src = help.getAttribute('data-js');")
	require.Contains(t, page, `data-help-open aria-label="Help"`, "a mouse and a finger open it too")
	// A second ? closes it; typed into the filter it is a character (keys.js
	// asks a modal scope's key only while nothing is typed in).
	require.Contains(t, string(helpJS), "key: function (e, combo) { if (combo !== '?') return false; close(); }")
}

// help.css is Help's alone: its rules stand in the screen layer, they add no
// font size of their own, and every class it styles is Help's or sits under
// one of Help's.
func TestHelpCSS_StandsInItsLayer(t *testing.T) {
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(helpCSS), "")
	css, ordered := strings.CutPrefix(strings.TrimSpace(css), "@layer tokens, legacy, kit, screen;")
	require.True(t, ordered, "the file declares the layers' order, as every stylesheet does")
	css = strings.TrimSpace(css)
	require.True(t, strings.HasPrefix(css, "@layer screen {"), "every rule stands inside @layer screen")
	depth, closed := 0, 0
	for i, r := range css {
		switch r {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				closed++
				require.Equal(t, len(css)-1, i, "nothing follows the layer")
			}
		}
	}
	require.Equal(t, 1, closed)
	require.NotRegexp(t, `font-size:\s*[0-9.]`, css, "sizes come from the tokens")
	require.NotContains(t, css, "color-mix(")
	require.NotContains(t, css, "animation")
	for _, m := range regexp.MustCompile(`(?m)^\s*([^{}@]+?) \{`).FindAllStringSubmatch(css, -1) {
		for sel := range strings.SplitSeq(m[1], ",") {
			require.True(t, strings.HasPrefix(strings.TrimSpace(sel), ".help"), "%q styles something that is not Help's", sel)
		}
	}
}

// The off features the palette names are the registry's, and each address is
// the feature's own row in Settings.
func TestHelpFind_AnOffFeatureLeadsToItsSwitch(t *testing.T) {
	_, mux := newConsoleLevel(t, config.Features{}, "basic")
	page := getHTMLBody(t, mux, "/console/settings?s=features")
	for _, f := range features.Registry() {
		_, id, ok := strings.Cut(featureHref(f), "#")
		require.True(t, ok)
		require.Contains(t, page, `id="`+id+`"`, f.Label)
	}
}
