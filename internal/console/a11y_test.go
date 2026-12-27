package console

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/demokit"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
)

// What a screen reader is told (plan:console-next G12). The daily screens
// drew their state and never said it: the sidebar's current page was a class,
// a project's tabs were plain links, a project page had an h1 and nothing
// under it, and 25 plan cards had no heading at all. These tests read the
// pages the server renders as a tree and hold what the accessibility tree is
// built from: the landmarks and their names, one h1, a heading for every
// group and card with no level skipped, the page shown, and the tabs with
// their roles and the selected one. The repository has no JavaScript runner,
// so what the scripts do with these (the sheet and the drawer, the arrow
// keys, the spoken count) is pinned by structure here and was walked in a
// browser on the review instances.

// a11yConsole is a console over the review fixture, as budgetConsole's, with
// the service beside its mux: the stream's frames are read off the service.
func a11yConsole(t *testing.T) (*Service, *http.ServeMux) {
	t.Helper()
	dir := t.TempDir()
	seeder, err := demokit.New(dir)
	require.NoError(t, err)
	_, err = seeder.SeedReview()
	require.NoError(t, err, "seeding the review fixture")
	require.NoError(t, seeder.Close())
	db, err := store.Open(filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	svc, err := New(Config{
		DB: db, Files: mgr, Events: events.NewRecorder(db), DataDir: dir, APIKey: testKey,
		Retrieve: retrieve.New(db, nil, config.Defaults().Budgets, nil),
		Level:    "advanced",
		Features: config.Features{Research: true, Screening: true, RepoLocks: true, Diary: true, MessageBoard: true},
	})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	return svc, mux
}

// a11yParse reads a page as a tree.
func a11yParse(t *testing.T, page string) *html.Node {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(page))
	require.NoError(t, err)
	return doc
}

// a11yAttr is an element's attribute; ok is false when it has none.
func a11yAttr(n *html.Node, key string) (value string, ok bool) {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

// a11yIs says n is a tag element carrying every class named (tag "" is any).
func a11yIs(n *html.Node, tag string, classes ...string) bool {
	if n.Type != html.ElementNode || (tag != "" && n.Data != tag) {
		return false
	}
	have, _ := a11yAttr(n, "class")
	for _, class := range classes {
		if !strings.Contains(" "+have+" ", " "+class+" ") {
			return false
		}
	}
	return true
}

// a11yAll is every element under root that match accepts, in document order.
func a11yAll(root *html.Node, match func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n != root && match(n) {
			out = append(out, n)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return out
}

// a11yOne is the one element under root that match accepts.
func a11yOne(t *testing.T, root *html.Node, what string, match func(*html.Node) bool) *html.Node {
	t.Helper()
	got := a11yAll(root, match)
	require.Len(t, got, 1, "exactly one %s", what)
	return got[0]
}

// a11yTag matches a tag carrying every class named.
func a11yTag(tag string, classes ...string) func(*html.Node) bool {
	return func(n *html.Node) bool { return a11yIs(n, tag, classes...) }
}

// a11yHas matches an element whose attribute key is value.
func a11yHas(key, value string) func(*html.Node) bool {
	return func(n *html.Node) bool {
		got, ok := a11yAttr(n, key)
		return ok && got == value
	}
}

// a11yByID is the element with that id, nil when the page has none.
func a11yByID(doc *html.Node, id string) *html.Node {
	if got := a11yAll(doc, a11yHas("id", id)); len(got) > 0 {
		return got[0]
	}
	return nil
}

// a11yText is the text under n, its whitespace collapsed.
func a11yText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

// a11yShown says nothing above n takes it out of the accessibility tree: no
// ancestor is hidden, and none is a closed details (whose summary alone is
// read).
func a11yShown(n *html.Node) bool {
	for at, child := n, (*html.Node)(nil); at != nil; at, child = at.Parent, at {
		if at.Type != html.ElementNode {
			continue
		}
		if _, hidden := a11yAttr(at, "hidden"); hidden {
			return false
		}
		if at.Data == "details" && child != nil && child.Data != "summary" {
			if _, open := a11yAttr(at, "open"); !open {
				return false
			}
		}
	}
	return true
}

// a11yLevel is a heading's level, 0 for any other element.
func a11yLevel(n *html.Node) int {
	if n.Type == html.ElementNode && len(n.Data) == 2 && n.Data[0] == 'h' && n.Data[1] >= '1' && n.Data[1] <= '6' {
		return int(n.Data[1] - '0')
	}
	return 0
}

// a11yHeadings is the headings under root that are read, in document order.
func a11yHeadings(root *html.Node) []*html.Node {
	return a11yAll(root, func(n *html.Node) bool { return a11yLevel(n) > 0 && a11yShown(n) })
}

// a11yName is an element's accessible name as its attributes give it: its
// aria-label, or the text of what aria-labelledby points at.
func a11yName(doc, n *html.Node) string {
	if label, ok := a11yAttr(n, "aria-label"); ok {
		return strings.TrimSpace(label)
	}
	if id, ok := a11yAttr(n, "aria-labelledby"); ok {
		if by := a11yByID(doc, id); by != nil {
			return a11yText(by)
		}
	}
	return ""
}

// a11yWithin says n has an ancestor of one of these tags.
func a11yWithin(n *html.Node, tags ...string) bool {
	for at := n.Parent; at != nil; at = at.Parent {
		for _, tag := range tags {
			if at.Type == html.ElementNode && at.Data == tag {
				return true
			}
		}
	}
	return false
}

// a11yHeaded is a kind of group or card on a screen: every element of that
// class is headed at that level, and the fixture shows at least min of them.
type a11yHeaded struct {
	class string
	level int
	min   int
}

// a11yDaily is the five screens the owner opens every day, with the sidebar
// link each one is the page of and the groups and cards it draws.
func a11yDaily() []struct {
	name, path, nav string
	headed          []a11yHeaded
} {
	// In a day's first minutes the Diary of today has nothing to group yet:
	// the day before has the fixture's work.
	diary := diaryPath
	if now := time.Now(); now.Hour() == 0 && now.Minute() < 10 {
		before := now.AddDate(0, 0, -1)
		diary = diaryHref(before, before)
	}
	return []struct {
		name, path, nav string
		headed          []a11yHeaded
	}{
		{"Home", homePath, homePath, []a11yHeaded{{"home-sec", 2, 3}, {"home-sheet", 2, 1}}},
		{"Home's queue", homeItemsPath, homePath, []a11yHeaded{{"rail-group", 2, 3}, {"home-sheet", 2, 1}}},
		{"the Knowledge sky", skyPath, skyPath, []a11yHeaded{{"ov2-panel", 2, 3}}},
		{"Plans", "/console/plans", "/console/plans", []a11yHeaded{{"plan-group", 2, 1}, {"plan-card", 3, 1}}},
		{"Tasks", "/console/tasks", "/console/tasks", []a11yHeaded{{"kit-group", 2, 1}}},
		{"a project page", "/console/projects/" + demokit.ReviewOps, "/console/projects",
			[]a11yHeaded{{"plan-card", 0, 2}, {"offplan-card", 2, 1}, {"offplan-group", 3, 1}}},
		{"the Diary", diary, "/console/diary", []a11yHeaded{{"dy-panel", 2, 1}, {"dy-card", 3, 0}}},
	}
}

// The daily screens, read as a tree on the review fixture.
func TestA11yDailyScreens(t *testing.T) {
	svc, mux := a11yConsole(t)

	// Landmarks, headings and the page shown.
	for _, screen := range a11yDaily() {
		t.Run(screen.name, func(t *testing.T) {
			doc := a11yParse(t, getHTMLBody(t, mux, screen.path))

			// Landmarks: one main, one banner, the sidebar and its nav, and a
			// name on every nav and aside, no two alike.
			main := a11yOne(t, doc, "main element", a11yTag("main"))
			require.Equal(t, "main", func() string { id, _ := a11yAttr(main, "id"); return id }(), "the skip link's target")
			_, live := a11yAttr(main, "aria-live")
			require.False(t, live, "a live refresh is not read out: the view is no live region")
			skip := a11yOne(t, doc, "skip link", a11yTag("a", "skip-link"))
			require.Equal(t, "#main", func() string { href, _ := a11yAttr(skip, "href"); return href }())
			banners := a11yAll(doc, func(n *html.Node) bool {
				return a11yIs(n, "header") && a11yShown(n) && !a11yWithin(n, "main", "article", "aside", "nav", "section")
			})
			require.Len(t, banners, 1, "one banner: the phone bar")
			sidebar := a11yOne(t, doc, "sidebar", a11yHas("id", "sidebar"))
			require.Equal(t, "aside", sidebar.Data)
			sections := a11yOne(t, sidebar, "nav in the sidebar", a11yTag("nav"))
			require.Equal(t, "Places", a11yName(doc, sections))
			for _, tag := range []string{"nav", "aside"} {
				seen := map[string]bool{}
				for _, n := range a11yAll(doc, a11yTag(tag)) {
					if !a11yShown(n) {
						continue
					}
					name := a11yName(doc, n)
					require.NotEmpty(t, name, "every %s is named: %.60s", tag, a11yText(n))
					require.False(t, seen[name], "two %s elements are both named %q", tag, name)
					seen[name] = true
				}
			}
			for _, n := range a11yAll(doc, func(n *html.Node) bool { _, ok := a11yAttr(n, "aria-labelledby"); return ok }) {
				id, _ := a11yAttr(n, "aria-labelledby")
				require.NotNil(t, a11yByID(doc, id), "aria-labelledby=%q names an element of the page", id)
			}
			for _, n := range a11yAll(doc, a11yHas("role", "dialog")) {
				require.NotEmpty(t, a11yName(doc, n), "every dialog is named")
			}

			// Headings: one h1, in the view; none outside it but the sheet's
			// own; and no level skipped on the way down.
			headings := a11yHeadings(main)
			require.NotEmpty(t, headings)
			require.Equal(t, 1, a11yLevel(headings[0]), "the view opens with its h1")
			h1 := 0
			for i, h := range headings {
				if a11yLevel(h) == 1 {
					h1++
				}
				require.NotEmpty(t, a11yText(h), "a heading says something")
				if i > 0 {
					require.LessOrEqual(t, a11yLevel(h), a11yLevel(headings[i-1])+1,
						"a heading level is skipped: %q (h%d) follows %q (h%d)", a11yText(h), a11yLevel(h), a11yText(headings[i-1]), a11yLevel(headings[i-1]))
				}
			}
			require.Equal(t, 1, h1, "one h1")
			require.Len(t, a11yAll(doc, a11yTag("h1")), 1, "and none outside the view")

			// A heading per group and per card.
			for _, kind := range screen.headed {
				boxes := a11yAll(main, a11yTag("", kind.class))
				require.GreaterOrEqual(t, len(boxes), kind.min, "the fixture shows .%s", kind.class)
				for _, box := range boxes {
					if !a11yShown(box) {
						continue
					}
					own := a11yHeadings(box)
					require.NotEmpty(t, own, ".%s has a heading: %.80s", kind.class, a11yText(box))
					want := kind.level
					if want == 0 { // a plan's card is an h3; the off-plan card, a group of its own, an h2
						want = 3
						if a11yIs(box, "", "offplan-card") {
							want = 2
						}
					}
					require.Equal(t, want, a11yLevel(own[0]), ".%s is headed at h%d: %q", kind.class, want, a11yText(own[0]))
				}
			}

			// The page shown: one sidebar link says so, the one drawn active.
			current := a11yAll(sections, func(n *html.Node) bool { _, ok := a11yAttr(n, "aria-current"); return ok })
			require.Len(t, current, 1, "one sidebar link is the current page")
			href, _ := a11yAttr(current[0], "href")
			value, _ := a11yAttr(current[0], "aria-current")
			require.Equal(t, screen.nav, href)
			require.Equal(t, "page", value)
			require.True(t, a11yIs(current[0], "a", "active"), "the link that says it is the link drawn as it")
			require.Len(t, a11yAll(sections, a11yTag("a", "active")), 1)

			// What waits is said in one polite region, outside the view, empty
			// until a number changes.
			say := a11yOne(t, doc, "announcement region", a11yHas("id", "live-say"))
			require.False(t, a11yWithin(say, "main"), "a morph never touches it")
			require.Equal(t, "status", func() string { role, _ := a11yAttr(say, "role"); return role }())
			require.Equal(t, "polite", func() string { v, _ := a11yAttr(say, "aria-live"); return v }())
			require.Empty(t, a11yText(say), "the server says nothing: only a change is announced")
		})
	}

	// A project's Plans & tasks reads as an outline: Plans, each plan, then
	// the off-plan tasks and their groups.
	t.Run("a project's outline", func(t *testing.T) {
		doc := a11yParse(t, getHTMLBody(t, mux, "/console/projects/"+demokit.ReviewOps))
		var outline []string
		for _, h := range a11yHeadings(a11yOne(t, doc, "main element", a11yTag("main"))) {
			if a11yLevel(h) <= 2 {
				outline = append(outline, h.Data+" "+a11yText(h))
			}
		}
		require.Len(t, outline, 4)
		require.True(t, strings.HasPrefix(outline[0], "h1 "), "the project's name")
		require.Equal(t, []string{"h2 Waits on you", "h2 Plans", "h2 Off-plan tasks"}, outline[1:], "what waits on the owner in the project comes first")
		plans := a11yOne(t, doc, "Plans heading", func(n *html.Node) bool { return a11yIs(n, "h2", "sr-only") })
		require.Equal(t, "Plans", a11yText(plans), "a heading for a screen reader alone: the cards need no title on screen")
		for _, card := range a11yAll(doc, a11yTag("div", "plan-card")) {
			if a11yIs(card, "", "offplan-card") {
				continue
			}
			head := a11yOne(t, card, "plan head", a11yTag("summary", "plan-line-sum"))
			title := a11yOne(t, head, "heading in a plan card's head", func(n *html.Node) bool { return a11yLevel(n) > 0 })
			require.Equal(t, "h3", title.Data)
			link := a11yOne(t, title, "link in a card's title", a11yTag("a"))
			require.NotEmpty(t, a11yText(link), "the card is named by its title")
		}
	})

	// A project's tabs are a tablist: every tab says whether it is the
	// selected one, the selected tab names the one panel on the page, and
	// that panel names its tab.
	t.Run("a project's tabs", func(t *testing.T) {
		for _, key := range projectTabKeys {
			doc := a11yParse(t, getHTMLBody(t, mux, "/console/projects/"+demokit.ReviewOps+"?tab="+key))
			list := a11yOne(t, doc, "tablist", a11yHas("role", "tablist"))
			require.NotEmpty(t, a11yName(doc, list), "the tablist is named")
			tabs := a11yAll(list, a11yHas("role", "tab"))
			require.Len(t, tabs, len(projectTabKeys), "%s: every tab of the bar is a tab", key)
			require.Len(t, a11yAll(list, a11yTag("a")), len(tabs), "%s: and the bar holds nothing else", key)
			panel := a11yOne(t, doc, "tabpanel", a11yHas("role", "tabpanel"))
			selected := 0
			for i, tab := range tabs {
				require.Equal(t, "a", tab.Data, "a tab is a link: it works with no script")
				href, _ := a11yAttr(tab, "href")
				require.True(t, strings.HasPrefix(href, "?tab="+projectTabKeys[i]), "%s: %s", key, href)
				id, _ := a11yAttr(tab, "id")
				require.Equal(t, "tab-"+projectTabKeys[i], id)
				state, ok := a11yAttr(tab, "aria-selected")
				require.True(t, ok, "%s: every tab says whether it is selected", id)
				controls, has := a11yAttr(tab, "aria-controls")
				if projectTabKeys[i] != key {
					require.Equal(t, "false", state, id)
					require.False(t, has, "%s controls no panel on this page", id)
					require.False(t, a11yIs(tab, "", "on"))
					continue
				}
				selected++
				require.Equal(t, "true", state, id)
				require.True(t, a11yIs(tab, "", "on"), "the tab that says it is the tab drawn as it")
				panelID, _ := a11yAttr(panel, "id")
				require.Equal(t, panelID, controls, "the selected tab names the panel")
				by, _ := a11yAttr(panel, "aria-labelledby")
				require.Equal(t, id, by, "and the panel names its tab")
				require.Equal(t, "tabpanel-"+key, panelID)
			}
			require.Equal(t, 1, selected, "%s: one tab is selected", key)
		}
		// The arrow keys a tablist has are the page's own script: focus moves,
		// and only Enter, Space or a click opens a tab.
		source, err := templateFS.ReadFile("templates/projectdetail.html")
		require.NoError(t, err)
		for _, want := range []string{`e.target.closest('#tabs [role="tab"]')`, "e.key === 'ArrowRight'", "e.key === 'ArrowLeft'",
			"e.key === 'Home'", "e.key === 'End'", "if (e.key === ' ') { e.preventDefault(); tab.click(); return; }", "to.focus();"} {
			require.Contains(t, cspInlined(t, string(source)), want)
		}
	})

	// The current page is right on every path a sidebar link is drawn by.
	t.Run("the current page on every path", func(t *testing.T) {
		const current = `<a href="/console/tasks" data-key="t" data-tip="Tasks" class="active" aria-current="page">`
		require.Contains(t, getHTMLBody(t, mux, "/console/tasks"), current, "a page")

		// The patch answer a live refresh and an in-place load morph from.
		req := httptest.NewRequest(http.MethodGet, "/console/tasks", nil)
		req.Header.Set("Authorization", "Bearer "+testKey)
		req.Header.Set(partialHeader, "1")
		rr := do(mux, req)
		require.Equal(t, http.StatusOK, rr.Code)
		patch := rr.Body.String()
		require.Contains(t, patch, current, "a patch answer")
		require.Equal(t, 1, strings.Count(sbNav(t, patch), "aria-current="), "and no other link")

		// The stream's counts frame draws the same links for their badges
		// alone: it is no page's, so none of its links is current, and the
		// script takes only the badges from it.
		raw, err := svc.navBadges(context.Background())
		require.NoError(t, err)
		var frame navBadgeFrame
		require.NoError(t, json.Unmarshal(raw, &frame))
		require.Contains(t, frame.Links, `<a href="/console/mishaps" data-key="f" data-tip="Mishaps" class="">`, "the same link, from the same template")
		require.NotContains(t, frame.Links, "aria-current")
		require.NotContains(t, frame.Links, `class="active"`)

		js := string(navigationJS)
		badges := lvBody(t, js, "function syncBadges(frame) {")
		require.Contains(t, badges, "syncCount(row, fresh);", "the stream's link gives its badge")
		require.NotContains(t, badges, "syncCurrent", "and never the current page")
		require.NotContains(t, badges, "syncAttrs(row")

		// A patch's nav does: a link set that stands is patched link by
		// link, the state with the active class; one that changed is morphed
		// whole, attributes and all. Only a change is written, or every live
		// refresh would count as having written something.
		nav := lvBody(t, js, "function syncNav(currentNav, freshNav) {")
		require.Contains(t, nav, "morphNode(currentNav, freshNav);")
		require.Contains(t, nav, "currentLinks[j].classList.toggle('active', freshLinks[j].classList.contains('active'));")
		require.Contains(t, nav, "syncCurrent(currentLinks[j], freshLinks[j]);")
		sync := lvBody(t, js, "function syncCurrent(link, freshLink) {")
		require.Contains(t, sync, "var current = freshLink.getAttribute('aria-current');")
		require.Contains(t, sync, "if (link.getAttribute('aria-current') === current) return;")
		require.Contains(t, sync, "if (current) link.setAttribute('aria-current', current);")
		require.Contains(t, sync, "else link.removeAttribute('aria-current');")

		// Search has no sidebar link: its page is said on the trigger that
		// carries its active mark.
		search := a11yParse(t, getHTMLBody(t, mux, "/console/search?q=deploy"))
		trigger := a11yOne(t, search, "search trigger", a11yTag("button", "side-search"))
		require.True(t, a11yIs(trigger, "", "active"))
		require.Equal(t, "page", func() string { v, _ := a11yAttr(trigger, "aria-current"); return v }())
		require.Empty(t, a11yAll(a11yOne(t, search, "nav in the sidebar", func(n *html.Node) bool {
			return a11yIs(n, "nav") && a11yName(search, n) == "Places"
		}), func(n *html.Node) bool { _, ok := a11yAttr(n, "aria-current"); return ok }))
	})
}

// a11yMainChildren is the elements directly under the view, as "tag#id" (or
// "tag.class" for one with no id), in order.
func a11yMainChildren(t *testing.T, page string) []string {
	t.Helper()
	main := a11yOne(t, a11yParse(t, page), "main element", a11yTag("main"))
	var out []string
	for c := main.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}
		if id, ok := a11yAttr(c, "id"); ok {
			out = append(out, c.Data+"#"+id)
			continue
		}
		class, _ := a11yAttr(c, "class")
		out = append(out, c.Data+"."+class)
	}
	return out
}

// A banner has a place of its own that is always in the page and keyed, as a
// notice has. The level note was an unkeyed div ahead of the page's unkeyed
// root: when it went, the morph turned it into the root and built the whole
// page again, and with it every field the owner had typed in. The alerts,
// keyed, did the same by another road: a keyed element that goes leaves the
// root after it to be inserted fresh. Inside the slot a banner comes and
// goes by its own id, and what follows the slot never moves.
func TestA11yBanners_HaveAKeyedSlotThatIsAlwaysThere(t *testing.T) {
	// Now is a Standard screen: at Basic it wears the level note, at Standard
	// it does not. The view's children are the same either way.
	_, basic := newConsoleLevel(t, config.Features{}, "basic")
	_, standard := newConsoleLevel(t, config.Features{}, "standard")
	with, without := getHTMLBody(t, basic, "/console/now"), getHTMLBody(t, standard, "/console/now")
	require.Contains(t, with, `<div class="section notice level-banner" id="level-banner" role="note" data-level-banner="now">`)
	require.NotContains(t, without, "data-level-banner")
	children := a11yMainChildren(t, with)
	require.GreaterOrEqual(t, len(children), 3)
	require.Equal(t, []string{"div#banner-slot", "div#flash-slot"}, children[:2], "the two slots lead the view, keyed")
	require.Equal(t, children, a11yMainChildren(t, without), "a banner adds nothing beside its slot: the page's root stands where it stood")

	slot := func(page string) *html.Node {
		t.Helper()
		return a11yOne(t, a11yParse(t, page), "banner slot", a11yHas("id", "banner-slot"))
	}
	require.Len(t, a11yAll(slot(with), a11yTag("div", "level-banner")), 1, "the note is inside the slot")
	require.Empty(t, a11yAll(slot(without), a11yTag("div")), "an empty slot holds nothing")

	// The update and backup alerts are in it too, each under its own id.
	trouble := getHTMLBody(t, chTroubleConsole(t), "/console/memories")
	alerts := a11yAll(slot(trouble), func(n *html.Node) bool { return a11yIs(n, "div", "notice") })
	require.Len(t, alerts, 1)
	require.Equal(t, "update-backup-alert", func() string { id, _ := a11yAttr(alerts[0], "id"); return id }())
	require.Equal(t, []string{"div#banner-slot", "div#flash-slot"}, a11yMainChildren(t, trouble)[:2])
	for _, page := range []string{with, trouble} {
		for c := slot(page).FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				continue
			}
			_, keyed := a11yAttr(c, "id")
			require.True(t, keyed, "a banner is keyed: the morph matches it by id")
		}
	}

	// The answer a live refresh or an in-place load morphs from carries the
	// slot, with or without a banner in it.
	for _, mux := range []*http.ServeMux{basic, standard} {
		req := httptest.NewRequest(http.MethodGet, "/console/now", nil)
		req.Header.Set("Authorization", "Bearer "+testKey)
		req.Header.Set(partialHeader, "1")
		rr := do(mux, req)
		require.Equal(t, http.StatusOK, rr.Code)
		require.Equal(t, children, a11yMainChildren(t, rr.Body.String()), "the patch answer")
	}
	require.Contains(t, string(consoleCSS), "\n#banner-slot { display: contents; }\n", "an empty slot draws no box and takes no space")
	require.Contains(t, string(shellJS), "document.querySelectorAll(BANNER)", "the shell still finds a banner, inside its slot, to set it aside")
}

// Help and the phone drawer are modal: the page behind is inert while
// one is open, and Tab stays inside. Tab used to walk out of the ? sheet onto
// the page under its overlay, and the drawer had no dialog role over a page
// that stayed reachable.
func TestA11yLayers_ThePageBehindIsInert(t *testing.T) {
	js := string(shellJS)
	hold := lvBody(t, js, "function hold(layer, behind) {")
	require.Contains(t, hold, "if (el.inert || el.contains(layer)) return;", "what is already inert is another layer's to release")
	require.Contains(t, hold, "el.inert = true;")
	require.Contains(t, hold, "held.forEach(function (el) { el.inert = false; });")

	lvInOrder(t, lvBody(t, string(helpJS), "function show(html, tab, word) {"),
		"behind = S.hold(box, '.skip-link, .shell, #read-panel');", // inert first,
		"select(tab, word);") // then focus
	lvInOrder(t, lvBody(t, string(helpJS), "function close() {"),
		"behind();", "back.focus();") // released before focus goes back to the page

	drawer := lvBody(t, js, "function openDrawer() {")
	require.Contains(t, drawer, "sidebar.setAttribute('role', 'dialog');")
	require.Contains(t, drawer, "sidebar.setAttribute('aria-modal', 'true');")
	require.Contains(t, drawer, "drawerBehind = hold(sidebar, '.skip-link, .mobile-bar, .main, #read-panel');")
	require.NotContains(t, drawer, "drawer-scrim", "the scrim stays live: a tap on it closes the drawer")
	require.Contains(t, drawer, `sidebar.querySelector('.nav .count[data-badge="queue"]')`, "it opens on Home while something waits there")
	closed := lvBody(t, js, "function closeDrawer(restore) {")
	require.Contains(t, closed, "sidebar.removeAttribute('role');")
	require.Contains(t, closed, "sidebar.removeAttribute('aria-modal');")
	require.Less(t, strings.Index(closed, "drawerBehind();"), strings.Index(closed, "opener.focus();"))
	// The drawer sits above Help's layer, so Help closes it before it opens,
	// and what Help gives the focus back to is the drawer's button.
	lvInOrder(t, lvBody(t, js, "function openHelp(tab, word) {"),
		"closeDrawer(true);",
		"window.SeamHelp(tab, word);")

	// Tab goes round inside the open layer.
	// (keys.js: Tab stays inside the layer of the top scope that names one.)
	require.Contains(t, string(helpJS), "name: 'sheet', rank: 80, kind: 'modal', isOpen: isOpen, close: close, layer: function () { return box; },")
	require.Contains(t, js, "K.scope({ name: 'drawer', rank: 45, kind: 'esc', isOpen: drawerOpen, close: function () { closeDrawer(true); }, layer: function () { return sidebar; } });")
	trap := lvBody(t, string(keysJS), "function trap(e, layer) {")
	require.Contains(t, trap, "var edge = stops[e.shiftKey ? 0 : stops.length - 1];")
	require.Contains(t, trap, "var to = stops[e.shiftKey ? stops.length - 1 : 0];")

	// A morph leaves inert alone, as it leaves a details open: it is the
	// shell's state, never the server's.
	attrs := lvBody(t, string(navigationJS), "function syncAttrs(from, to) {")
	require.Contains(t, attrs, "if (attr.name === 'inert') continue;")

	// Both layers are dialogs with names, and Help says it is modal.
	_, mux := newConsoleLevel(t, config.Features{}, "basic")
	doc := a11yParse(t, getHTMLBody(t, mux, "/console/"))
	helpDoc := a11yParse(t, getHTMLBody(t, mux, "/console/help/sheet?at=/console/"))
	sheet := a11yOne(t, helpDoc, "Help's dialog", a11yHas("role", "dialog"))
	require.Equal(t, "true", func() string { v, _ := a11yAttr(sheet, "aria-modal"); return v }())
	require.Equal(t, "Help", a11yName(helpDoc, sheet))
	require.Equal(t, "Console", a11yName(doc, a11yByID(doc, "sidebar")), "the drawer is named before it is a dialog")
}

// What waits is said aloud when it changes, and only then: one short line in
// one polite region, from Home's badge as the sidebar draws it.
func TestA11yAnnouncement_SaysWhatWaitsOnlyWhenItChanges(t *testing.T) {
	js := string(navigationJS)
	now := lvBody(t, js, "function waitingNow() {")
	require.Contains(t, now, `document.querySelector('nav.nav .count[data-badge="queue"]')`, "Home's count, never a tend or the pulse")
	say := lvBody(t, js, "function sayWaiting() {")
	require.Contains(t, say, "if (now === waiting) return;", "nothing is said while the number stands")
	require.Contains(t, say, "document.getElementById('live-say')")
	require.Contains(t, say, "now ? needWords() + '.' : 'Nothing waits on you.'")
	require.Contains(t, js, "return now + (now === 1 ? ' needs you' : ' need you');", "in the words of Home's head")
	require.Equal(t, 1, strings.Count(js, "getElementById('live-say')"), "one writer")
	require.Contains(t, lvBody(t, js, "function syncBadges(frame) {"), "sayWaiting();", "the stream's counts frame")
	require.Regexp(t, `syncNav\(currentNav, freshNav\);\s*sayWaiting\(\);`, js, "a patch's nav")
	require.Contains(t, js, "var waiting = waitingNow();", "the page as it arrived is what is known: its first frame says nothing")

	layout := lvTemplate(t, "layout.html")
	require.Equal(t, 1, strings.Count(layout, `id="live-say"`))
	require.Contains(t, layout, `<div class="sr-only" id="live-say" role="status" aria-live="polite"></div>`)
	require.NotContains(t, string(shellJS), "live-say")
}

// a11yRule is the declarations of the one rule whose selector is this, inside
// block (the whole stylesheet, or one at-rule's body).
func a11yRule(t *testing.T, block, selector string) string {
	t.Helper()
	at := strings.Index(block, selector+" {")
	require.GreaterOrEqual(t, at, 0, "no %s rule", selector)
	end := strings.Index(block[at:], "}")
	require.Greater(t, end, 0)
	return block[at+len(selector)+2 : at+end]
}

// The stylesheet's part: an outline where box-shadows are not drawn, a
// finger's target and a field that does not zoom under a coarse pointer, an
// opaque drawer that leads with what waits, and a chart's table that scrolls
// in its own box.
func TestA11yCSS_ForcedColorsTouchAndTheDrawer(t *testing.T) {
	css := string(consoleCSS)

	// Every focus ring in the file is a box-shadow over an outline set to
	// none, and forced colors draw no box-shadow.
	forced := lvBody(t, css, "@media (forced-colors: active) {")
	require.Contains(t, forced, ":focus-visible:not(main)")
	require.Contains(t, forced, "outline: 2px solid Highlight !important;", "whatever the element's own rule says")
	require.Equal(t, 1, strings.Count(css, "forced-colors"))

	// Touch: the core's floor, which every page has. A screen may add its own.
	touch := lvBody(t, string(coreCSS), "@media (pointer: coarse) {")
	require.Contains(t, touch, "input, select, textarea { min-width: 0; font-size: var(--text-lg) !important; }", "a field's text is 16px or more: a size token, never a literal")
	require.Regexp(t, `--text-lg:\s*16px`, css)
	floor := touch[strings.Index(touch, ".btn,"):]
	floor = floor[:strings.Index(floor, "}")]
	for _, control := range []string{".btn", ".ract", ".menu-btn", ".seg a", ".seg button", ".tabs a", ".nav a", ".side-search", ".mobile-act",
		".side-toggle", ".account-act", `input:not([type="checkbox"], [type="radio"])`, "select"} {
		require.Contains(t, floor, control, "%s has a finger's height", control)
	}
	require.Contains(t, floor, "{ min-height: 44px !important;")
	require.Contains(t, touch, ".mobile-act, .side-toggle, .account-act, .keys-close, .page-about > summary { min-width: 44px !important; }", "an icon button is as wide")
	require.NotContains(t, touch, "px;", "no size written out but the floor itself")

	// The phone drawer.
	phone := css[strings.Index(css, "/* Narrow -- the sidebar becomes a drawer."):]
	phone = lvBody(t, phone[:strings.Index(phone, "@media (max-width: 460px)")], "@media (max-width: 720px) {")
	require.Contains(t, a11yRule(t, phone, "\n  .sidebar"), "background: var(--surface-solid);", "opaque: it lies over the page")
	require.NotContains(t, css, "order: -1; }", "Home leads the list already: the drawer draws its rows in the order they are read")
	require.NotContains(t, css, ".nav-scroll::before")
	require.Contains(t, css, ".nav-list:not([hidden]) { grid-template-columns: 1fr 1fr; }", "the open place's screens stand two in a line")
	require.Contains(t, css, ".nav-list a.active::after { display: none; }", "with no edge bar between the two")

	// A chart's table.
	require.Contains(t, a11yRule(t, css, "\n.chart-tables"), "overflow-x: auto;", "the details is the table's scroll box")
	require.Contains(t, css, ".chart-tables > summary { position: sticky; left: 0; }")

	// The rail between a phone and a wide desktop: one query, before paint
	// and after.
	const rail = "(min-width: 721px) and (max-width: 1100px)"
	head := chHeadScript(t)
	require.Contains(t, head, "s==='collapsed'||(s!=='expanded'&&window.matchMedia&&matchMedia('"+rail+"').matches)")
	shell := string(shellJS)
	require.Contains(t, shell, "window.matchMedia('"+rail+"')")
	require.Contains(t, shell, "store('seamless-sidebar', on === !!(RAIL && RAIL.matches) ? null : on ? 'collapsed' : 'expanded');",
		"a choice the width would have made anyway is no choice")
	require.Contains(t, shell, "if (!read('seamless-sidebar')) showCollapsed(RAIL.matches);", "with no choice stored the sidebar follows the window")
}

// The page's note (the (i) beside a title) spans its title bar on a phone, as
// the scope's popover does. Hung from the (i) it ran off the side of the page
// on every screen that has one (a 320px page scrolled to 371 to 516px). The
// bar is its positioned ancestor there, so every note stands in one.
func TestA11yPageNote_SpansItsTitleBarOnAPhone(t *testing.T) {
	css := string(consoleCSS)
	at := strings.Index(css, "\n.page-about-pop {")
	require.Greater(t, at, 0)
	note := css[at:]
	note = lvBody(t, note[:strings.Index(note, "/* A compact menu")], "@media (max-width: 720px) {")
	require.Contains(t, note, ".page-about { position: static; }", "the note is placed by the bar, not by the (i)")
	require.Contains(t, note, ".page-about-pop { left: 0; right: 0; top: auto; width: auto; margin-top: 8px; }")
	require.Contains(t, a11yRule(t, css, "\n.mv2-bar, .ov2-titlebar, .now-titlebar"), "position: relative;")
	require.Contains(t, a11yRule(t, css, "\n.dy-head"), "position: relative;")

	_, mux := a11yConsole(t)
	home := a11yParse(t, getHTMLBody(t, mux, homePath))
	sections := a11yOne(t, a11yOne(t, home, "sidebar", a11yHas("id", "sidebar")), "nav in the sidebar", a11yTag("nav"))
	notes := 0
	for _, link := range a11yAll(sections, a11yTag("a")) {
		href, _ := a11yAttr(link, "href")
		for _, about := range a11yAll(a11yParse(t, getHTMLBody(t, mux, href)), a11yTag("details", "page-about")) {
			notes++
			// The bar itself, or the one row inside it (the Diary's).
			bar := about.Parent
			if !a11yTitleBar(bar) {
				bar = bar.Parent
			}
			require.True(t, a11yTitleBar(bar), "%s: the note stands in a title bar: %s", href, about.Parent.Data)
		}
	}
	require.GreaterOrEqual(t, notes, 15, "the screens have their notes")
}

// a11yTitleBar says n is one of the title bars the stylesheet positions.
func a11yTitleBar(n *html.Node) bool {
	for _, class := range []string{"mv2-bar", "ov2-titlebar", "now-titlebar", "dy-head", "home-hello-line"} {
		if a11yIs(n, "", class) {
			return true
		}
	}
	return false
}

// a11yTokens reads the color tokens a theme block defines as hex, by name.
func a11yTokens(block string) map[string]string {
	out := map[string]string{}
	for _, m := range regexp.MustCompile(`(--[a-z0-9-]+):\s*(#[0-9a-fA-F]{6}|var\(--[a-z0-9-]+\))\s*;`).FindAllStringSubmatch(block, -1) {
		out[m[1]] = m[2]
	}
	for name, value := range out {
		if strings.HasPrefix(value, "var(") {
			out[name] = out[strings.TrimSuffix(strings.TrimPrefix(value, "var("), ")")]
		}
	}
	return out
}

// a11yLinear is an sRGB channel (0 to 255) as linear light.
func a11yLinear(v float64) float64 {
	v /= 255
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

// a11yRGB reads "#rrggbb" as linear light.
func a11yRGB(t *testing.T, hex string) [3]float64 {
	t.Helper()
	require.Len(t, hex, 7, "a hex color: %q", hex)
	var out [3]float64
	for i := range out {
		var v int
		for _, c := range strings.ToLower(hex[1+2*i : 3+2*i]) {
			v = v*16 + strings.IndexRune("0123456789abcdef", c)
		}
		out[i] = a11yLinear(float64(v))
	}
	return out
}

// a11yContrast is the WCAG contrast ratio of two colors in linear light.
func a11yContrast(a, b [3]float64) float64 {
	lum := func(c [3]float64) float64 { return 0.2126*c[0] + 0.7152*c[1] + 0.0722*c[2] }
	hi, lo := lum(a), lum(b)
	if hi < lo {
		hi, lo = lo, hi
	}
	return (hi + 0.05) / (lo + 0.05)
}

// A kind's name written as text takes the text's own color, never the kind's
// hue: in the light theme "gotcha" in its hue read at 3.9:1 on the Memories
// list, and five of the nine kinds were under 4.5:1. The hue is the dot beside
// the word (color_roles_test.go holds that). The word's color is held to 4.5:1
// here on every surface of both themes.
func TestA11yInk_KindWordsReadOnEverySurface(t *testing.T) {
	css := string(consoleCSS)
	light := a11yTokens(lvBody(t, css, "\n:root {"))
	dark := a11yTokens(lvBody(t, css, "\n[data-theme=\"dark\"] {"))
	require.Contains(t, a11yRule(t, css, "\n.mem-kind"), "color: var(--ink-2);", "the word is text")
	require.NotRegexp(t, `--k-[a-z]+-ink`, css, "so no kind needs an ink of its own")
	for _, theme := range []struct {
		name     string
		tokens   map[string]string
		surfaces []string
	}{
		{"light", light, []string{"--surface", "--paper", "--surface-2", "--surface-3"}},
		{"dark", dark, []string{"--surface-solid", "--paper", "--surface-2", "--surface-3"}},
	} {
		for _, surface := range theme.surfaces {
			ratio := a11yContrast(a11yRGB(t, theme.tokens["--ink-2"]), a11yRGB(t, theme.tokens[surface]))
			require.GreaterOrEqual(t, ratio, 4.5, "a kind's word on %s, %s theme: %.2f:1", surface, theme.name, ratio)
		}
	}
	// The hue itself fails where the text's color passes: this is what the dot is for.
	require.Less(t, a11yContrast(a11yRGB(t, light["--k-gotcha"]), a11yRGB(t, light["--surface"])), 4.5)
}
