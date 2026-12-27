package console

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
)

// rfDeclaredEventKinds reads every event kind the repository declares: the
// string constants typed EventKind (or core.EventKind) in internal/, tests
// aside. The kinds have no registry of their own, so the source is it.
func rfDeclaredEventKinds(t *testing.T) map[core.EventKind]bool {
	t.Helper()
	kinds := map[core.EventKind]bool{}
	fset := token.NewFileSet()
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Contains(src, []byte("EventKind")) {
			return nil
		}
		file, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || !rfIsEventKind(vs.Type) {
					continue
				}
				for _, v := range vs.Values {
					lit, ok := v.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					s, err := strconv.Unquote(lit.Value)
					if err != nil {
						return err
					}
					kinds[core.EventKind(s)] = true
				}
			}
		}
		return nil
	})
	require.NoError(t, err)
	require.Greater(t, len(kinds), 80, "the walk found the kinds core declares")
	require.True(t, kinds[core.EventFavoriteChanged])
	return kinds
}

// rfIsEventKind reports whether a constant's declared type is EventKind.
func rfIsEventKind(typ ast.Expr) bool {
	switch x := typ.(type) {
	case *ast.Ident:
		return x.Name == "EventKind"
	case *ast.SelectorExpr:
		return x.Sel.Name == "EventKind"
	}
	return false
}

// The table and the registry are one list: every screen a console path can
// belong to has an entry, and no entry is for a screen nobody knows.
func TestScreenEvents_EveryScreenHasAnEntryAndNoEntryIsUnknown(t *testing.T) {
	known := map[string]bool{}
	for _, sc := range knownScreens() {
		known[sc.ID] = true
		_, ok := screenEvents[sc.ID]
		require.True(t, ok, "screen %q has no entry in screenEvents (screen_events.go): say which events change it, or everyEvent", sc.ID)
	}
	for id := range screenEvents {
		require.True(t, known[id], "screenEvents has an entry for %q, which is no screen", id)
	}
	for id := range screenItemEvents {
		require.True(t, known[id], "screenItemEvents has an entry for %q, which is no screen", id)
	}
}

// The groups hold real event kinds, each kind in one group, under names of
// their own; the transport rows never draw a page, so no group holds them.
// An entry lists whole groups, and everyEvent stands alone.
func TestScreenEvents_GroupsHoldDeclaredKindsAndEntriesListGroups(t *testing.T) {
	declared := rfDeclaredEventKinds(t)
	names := map[string]bool{}
	owner := map[core.EventKind]string{}
	for _, g := range eventGroups {
		require.Regexp(t, `^[a-z]{3,8}$`, g.Name, "a group's name is short: every page carries a few")
		require.False(t, names[g.Name], "two groups are named %q", g.Name)
		names[g.Name] = true
		require.NotEmpty(t, g.Kinds, g.Name)
		for _, k := range g.Kinds {
			require.True(t, declared[k], "group %s holds %q, which is not an event kind the repository declares", g.Name, k)
			require.Empty(t, owner[k], "%q is in two groups", k)
			owner[k] = g.Name
			require.Equal(t, g.Name, eventGroupOf(k))
		}
	}
	require.NotContains(t, names, everyEvent[0].Name)
	for _, k := range []core.EventKind{core.EventToolCall, core.EventHookPrompt} {
		require.Empty(t, eventGroupOf(k), "%s is a transport row", k)
	}
	// A kind no group sorts has no group: it draws every screen.
	for _, k := range []core.EventKind{core.EventFeaturesChanged, core.EventMemoryHeld, core.EventAccessRequested, "a.kind.added.later"} {
		require.Empty(t, eventGroupOf(k), k)
	}

	for name, table := range map[string]map[string][]eventGroup{"screenEvents": screenEvents, "screenItemEvents": screenItemEvents} {
		for id, groups := range table {
			if isEveryEvent(groups) {
				continue
			}
			require.NotEmpty(t, groups, "%s[%q] lists nothing", name, id)
			for _, g := range groups {
				require.True(t, names[g.Name], "%s[%q] lists %q, which is no group", name, id, g.Name)
			}
		}
	}
}

// What a page skips: whole groups, exactly the ones its entry does not
// list, and nothing at all for everyEvent, for a screen with no entry, and
// for a page that belongs to no screen. The list is never nil: the live
// script reads it as an array.
func TestScreenEvents_QuietGroups(t *testing.T) {
	for _, sc := range knownScreens() {
		for _, item := range []bool{false, true} {
			quiet := quietGroups(sc.ID, item)
			require.NotNil(t, quiet, sc.ID)
			watched, _ := screenWatches(sc.ID, item)
			if isEveryEvent(watched) {
				require.Empty(t, quiet, "%s skips nothing", sc.ID)
				continue
			}
			for _, g := range eventGroups {
				listed := slices.ContainsFunc(watched, func(w eventGroup) bool { return w.Name == g.Name })
				require.Equal(t, !listed, slices.Contains(quiet, g.Name),
					"%s (item %v): %s is skipped exactly when the entry does not list it", sc.ID, item, g.Name)
			}
			require.Len(t, quiet, len(eventGroups)-len(watched), "%s: nothing but groups is skipped", sc.ID)
		}
	}
	require.Equal(t, []string{}, quietGroups("no-such-screen", false))
	require.Equal(t, []string{}, quietGroups("", false))
}

// The step's own cases (plan:console-next G6). Starring a memory used to
// make a tab on Sessions and one on Locks fetch their whole view: neither
// shows a star, so both skip it now, and so does every screen that shows
// none. A screen whose template draws a star, or sorts by them, hears it. A
// read changes a reach number and nothing on Tasks, Plans, Locks or Board.
func TestScreenEvents_AStarReachesOnlyScreensThatShowStars(t *testing.T) {
	star := eventGroupOf(core.EventFavoriteChanged)
	require.NotEmpty(t, star)
	for _, id := range []string{"locks", "board", "mishaps"} {
		require.Contains(t, quietGroups(id, false), star, "%s shows no star", id)
	}
	require.NotContains(t, quietGroups("sessions", true), star, "a session's own page has its star")

	for id, groups := range screenEvents {
		if isEveryEvent(groups) {
			continue
		}
		src, err := templateFS.ReadFile("templates/" + id + ".html")
		if err != nil {
			continue // a screen whose template has another name
		}
		page := string(src)
		if strings.Contains(page, `class="star-form"`) || strings.Contains(page, `"favorites"`) {
			require.NotContains(t, quietGroups(id, false), star, "templates/%s.html draws stars: the screen must hear favorite.changed", id)
		}
	}
	for _, id := range []string{"memories", "notes", "tasks", "plans", "labs", "sessions"} {
		require.NotContains(t, quietGroups(id, false), star, "%s shows stars", id)
	}

	reads := eventGroupOf(core.EventMemoryRead)
	for _, k := range []core.EventKind{core.EventNoteRead, core.EventRuleMatched, core.EventRecallMiss} {
		require.Equal(t, reads, eventGroupOf(k))
	}
	for _, id := range []string{"tasks", "plans", "locks", "board", "sessions", "mishaps"} {
		require.Contains(t, quietGroups(id, false), reads, "%s shows no reach number", id)
	}
	for _, id := range []string{"memories"} {
		require.NotContains(t, quietGroups(id, false), reads, "%s shows how often a memory was read", id)
	}
}

// A page says which screen it is and where it is: the screen's own address
// uses the screen's entry, an address below it the item entry (else the
// screen's), and any other address skips nothing. Screen wins over Active.
// The value is the main element's data-live-quiet: the names with a space
// between, and empty (no attribute) when nothing is quiet.
func TestScreenEvents_APageFindsItsEntryByScreenAndAddress(t *testing.T) {
	star := eventGroupOf(core.EventFavoriteChanged)
	list := pageData{Active: "sessions", ReturnPath: "/console/sessions?status=active&w=7d"}.LiveQuiet()
	require.Equal(t, strings.Join(quietGroups("sessions", false), " "), list)
	require.NotContains(t, strings.Fields(list), star, "a live row carries its star")
	require.Contains(t, strings.Fields(list), eventGroupOf(core.EventMemoryRead))

	require.Empty(t, pageData{Active: "sessions", ReturnPath: "/console/sessions/01M8000000000000000000SESS"}.LiveQuiet(),
		"a session's page watches every event")
	require.Equal(t, strings.Join(quietGroups("notes", false), " "),
		pageData{Active: "notes", ReturnPath: "/console/notes/01M8000000000000000000NOTE"}.LiveQuiet(),
		"a note's page has no item entry: the screen's")
	taskList, taskPage := strings.Fields(pageData{Active: "tasks", ReturnPath: "/console/tasks?plan=rollout"}.LiveQuiet()),
		strings.Fields(pageData{Active: "tasks", ReturnPath: "/console/tasks/01M8000000000000000000TASK"}.LiveQuiet())
	note := eventGroupOf(core.EventNoteWritten)
	require.Contains(t, taskList, note, "the list names a plan by its slug")
	require.NotContains(t, taskPage, note, "a task's page names it by its narrative note's title")
	require.ElementsMatch(t, taskList, append(taskPage, note), "and leaves alone all else the list does")
	require.Empty(t, pageData{Active: "settings", Screen: "system", ReturnPath: "/console/settings?s=system"}.LiveQuiet(),
		"a section with a page of its own skips nothing")
	require.Empty(t, pageData{Active: "tasks", ReturnPath: "/console/elsewhere"}.LiveQuiet(),
		"a page at another address skips nothing")
	require.Empty(t, pageData{ReturnPath: "/console/events/01M8000000000000000000EVNT"}.LiveQuiet(),
		"a page of no screen skips nothing")
	require.Empty(t, pageData{Active: homeScreenID, ReturnPath: homePath}.LiveQuiet())
}

var rfMainRe = regexp.MustCompile(`<main class="main" id="main" tabindex="-1"( data-live-quiet="([a-z ]+)")?>`)

// The served page names its quiet groups on its main element, where a page
// differs from the next, and a patch answer carries the same element, so the
// list an in-place load leaves on the page is the new view's. The live script
// is part of the shell every page shares: it is the same, byte for byte, on a
// page with a list and on one without, and nothing in a page says when it
// was drawn.
func TestScreenEvents_ServedPagesNameTheirQuietGroupsOnMain(t *testing.T) {
	_, mux := newConsoleFeatures(t, config.Features{RepoLocks: true})
	get := func(path string, patch bool) string {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+testKey)
		if patch {
			req.Header.Set(liveHeader, "1")
		}
		rr := do(mux, req)
		require.Equal(t, http.StatusOK, rr.Code, path)
		return rr.Body.String()
	}
	quietOf := func(body string) []string {
		m := rfMainRe.FindStringSubmatch(body)
		require.NotNil(t, m, "the page has its main element")
		return strings.Fields(m[2])
	}

	lockQuiet := quietOf(get("/console/locks", false))
	require.Equal(t, quietGroups("locks", false), lockQuiet)
	require.Contains(t, lockQuiet, "stars")
	require.Contains(t, lockQuiet, "reads")
	require.NotContains(t, lockQuiet, "locks")
	require.NotContains(t, quietOf(get("/console/memories", false)), "stars")
	require.Contains(t, quietOf(get("/console/sessions", false)), "locks")
	for _, every := range []string{"/console/", "/console/settings"} {
		body := get(every, false)
		require.Empty(t, quietOf(body), "%s skips nothing", every)
		require.NotContains(t, body, "data-live-quiet", "%s: nothing quiet, no attribute", every)
	}
	require.Equal(t, lockQuiet, quietOf(get("/console/locks", true)), "a patch answer carries the list with the view")
	require.Empty(t, quietOf(get("/console/", true)))

	// The shell's script is the same on every page.
	script := func(body string) string {
		return lvBetween(t, cspInlined(t, body), "  var n = 0;", "if (pill) pill.onclick = function () { apply(true); };")
	}
	locks, home := get("/console/locks", false), get(homePath, false)
	require.Equal(t, script(home), script(locks), "the live script differs from page to page")
	require.Contains(t, script(locks), "var watch = window.SeamConsole && window.SeamConsole.watch();")
	require.NotContains(t, locks[strings.Index(locks, "</main>"):], "data-live-quiet", "nothing of the page's own follows its main element")
	require.Equal(t, locks, get("/console/locks", false), "nothing in the page says when it was drawn")
	require.NotContains(t, get("/console/locks", true), "<script")
}

// The live script acts on them: an event of a quiet group is not counted and
// schedules nothing; the stream's two page frames are read in navigation.js,
// which tells the script how many kinds of news the document missed; and a
// document that catches up is level. The repository has no JavaScript
// runner, so the scripts' structure is pinned here and their behavior is
// checked rendered.
func TestScreenEvents_TheLiveScriptSkipsQuietGroups(t *testing.T) {
	js := lvLiveScript(t)
	require.Contains(t, js, "  var watch = window.SeamConsole && window.SeamConsole.watch();\n")
	layout := lvTemplate(t, "layout.html")
	require.NotContains(t, layout[strings.Index(layout, "</main>"):], "LiveQuiet", "what differs from page to page stays out of the shell's shared tail")
	require.Contains(t, layout, `<main class="main" id="main" tabindex="-1"{{with .LiveQuiet}} data-live-quiet="{{.}}"{{end}}>`)

	onmessage := lvBody(t, js, "es.onmessage = function (ev) {")
	lvInOrder(t, onmessage,
		"var d = JSON.parse(ev.data), k = d.kind;",
		"document.dispatchEvent(new CustomEvent('seam:event', { detail: d }));", // every event still reaches the ambient layer
		"if (Object.prototype.hasOwnProperty.call(ASKS, k)) tell(ASKS[k]);",     // and its toast
		"if (window.SEAM_NO_LIVE_REFRESH) return;",
		"if (watch && !watch.shows(d)) return;",
		"n++; schedule();")

	// The frames: late kinds count as events just heard and wait for a safe
	// moment like any live refresh; a page that caught up after a gap is
	// level.
	require.Contains(t, lvBody(t, js, "function connect() {"), "if (watch) watch.join(es, function (late) { n += late; schedule(); });")
	require.Contains(t, lvBody(t, js, "function catchUp() {"), "if (watch) watch.caughtUp();")

	nav := string(navigationJS)
	require.Contains(t, nav, "syncBadges: syncBadges,")
	require.Contains(t, nav, "watch: watch")
	// The list is read from the view shown, each time: it counts only while
	// the address is that view's and the view is whole.
	lvInOrder(t, lvBody(t, nav, "function quietGroups() {"),
		"if (torn || location.pathname !== currentViewURL.pathname) return null;",
		"var main = document.querySelector('.main');",
		"var list = main && main.getAttribute('data-live-quiet');",
		"return list ? list.split(' ') : [];")
	lvInOrder(t, lvBody(t, nav, "function patchPage(doc, source, build) {"),
		"told = new WeakMap();",
		"torn = true;", // a morph that stopped part way
		"tracking = lean = false;",
		"torn = false;") // the next answer that lands whole
	watch := lvBody(t, nav, "function watch() {")
	lvInOrder(t, watch,
		"var quiet = quietGroups();",
		"return !quiet || !row || quiet.indexOf(row.group) < 0;",
		"caughtUp: function () { level = true; },",
		"stream.addEventListener('counts', function (ev) {",
		"syncBadges(JSON.parse(ev.data));",
		"stream.addEventListener('recent', function (ev) {",
		"if (level) return;", // the first stream of a document only
		"level = true;",
		"if (window.SEAM_NO_LIVE_REFRESH) return;",
		"missed = lateCount(JSON.parse(ev.data), shows);",
		"if (missed) late(missed);")

	// How late: counted back from the server's own clock by the document's
	// age on this browser's, so the two clocks are never compared; a
	// prefetched document's age is its link's first hover, noted by the
	// page before it; an age that cannot be told counts as late.
	lvInOrder(t, lvBody(t, nav, "function lateCount(frame, shows) {"),
		"var ago = drawnAgo();",
		"if (ago < 0) return 1;",
		"var since = frame.now - ago - 50;",
		"if (frame.from && since < frame.from) return 1;",
		"var late = frame.other >= since ? 1 : 0;",
		"if (frame.groups[group] >= since && shows({ group: group })) late++;")
	lvInOrder(t, lvBody(t, nav, "function drawnAgo() {"),
		"if (entry.deliveryType === 'navigational-prefetch') {",
		"var at = hovered()[address(location.href)];",
		"if (entry.deliveryType === 'cache' || !(entry.requestStart > 0)) return -1;",
		"return performance.now() - entry.requestStart;")
	require.Contains(t, nav, "document.addEventListener('pointerover', noteLink, { passive: true });")

	badges := lvBody(t, nav, "function syncBadges(frame) {")
	lvInOrder(t, badges,
		"holder.innerHTML = frame.links;",
		"syncCount(row, fresh);",
		"nav.toggleAttribute('data-waiting', !!frame.waiting);")
	for _, kind := range []string{"queue", "pulse", "data-badge", "data-zero"} {
		require.NotContains(t, badges, kind, "the script applies a badge as it is drawn and names no kind")
	}
}

// The morph compares the server's markup with what the server said last
// time, each element's twin: only a live refresh skips on it, every patch
// records it, the page as it arrived is the first twin, a morph that stopped
// part way forgets them all, and a live refresh that wrote nothing sends no
// seam:content-updated.
func TestScreenEvents_TheMorphLeavesAloneWhatTheServerDidNotChange(t *testing.T) {
	nav := string(navigationJS)
	morph := lvBody(t, nav, "function morphNode(from, to) {")
	lvInOrder(t, morph,
		"if (from.hasAttribute('data-live-skip')) return;",
		// An answer drawn against a view the page no longer holds never
		// applies, equal to its twin or not.
		"if (to.hasAttribute('data-live-base') && to.getAttribute('data-live-base') !== from.getAttribute('data-live-v')) throw new StaleView();",
		"var before = lean ? told.get(from) : null;",
		"if (before && before.isEqualNode(to)) {",
		"to.replaceWith(before);", // the twin moves into the answer, so the answer before it goes
		"return;",
		"if (tracking) told.set(from, to);",
		"else told.delete(from);",
		"if (!before || !sameAttrs(before, to)) syncAttrs(from, to);",
		"morphChildren(from, to);",
		"syncControl(from, to);")

	patch := lvBody(t, nav, "function patchPage(doc, source, build) {")
	lvInOrder(t, patch,
		"tracking = true;",
		"lean = source === 'live';",
		"var watched = lean && writes;",
		"morphNode(currentMain, freshMain);",
		"} catch (error) {",
		"tracking = lean = false;",
		"told = new WeakMap();",
		"tracking = lean = false;",
		"syncNav(currentNav, freshNav);",
		"var wrote = writes.takeRecords().length > 0;",
		"writes.disconnect();",
		"if (!wrote) return true;",
		"document.dispatchEvent(new CustomEvent('seam:content-updated', {")
	require.Equal(t, 1, strings.Count(nav, "lean = source === 'live';"), "only a live refresh skips on the twins")
	lvInOrder(t, lvBody(t, nav, "function remember(root) {"),
		"var arrived = window.SeamArrived;", // a page that noted itself before any script ran
		"twin(root, root.cloneNode(true));", // else the page as this script finds it
		"told.set(root, arrived.copy);")
	// A fold the owner opened stays open when the answer draws it closed
	// (the Diary's folds never render open): syncAttrs keeps that, and an
	// element whose attributes the server did not change is not synced at all.
	require.Contains(t, lvBody(t, nav, "function syncAttrs(from, to) {"), "if (attr.name === 'open' && from.nodeName === 'DETAILS') continue;")
	require.Contains(t, nav, "  remember(document.querySelector('.main'));\n", "the page as it arrived is the first twin")
	require.Contains(t, lvBody(t, nav, "function inserted(node) {"), "if (tracking) twin(copy, node);", "a node copied in from the answer is the server's markup")
	// The held-view patch walks the answer's children while the morph may
	// move a twin into one's place: the next one is read first.
	lvInOrder(t, lvBody(t, nav, "function patchChildren(from, to) {"),
		"for (var fresh = to.firstElementChild; fresh; fresh = next) {",
		"next = fresh.nextElementSibling;",
		"morphNode(current, fresh);")
	lvInOrder(t, lvBody(t, nav, "function morphChildren(from, to) {"), "var nextNew = newChild.nextSibling;", "morphNode(match, newChild);")
}

// The hover prefetch leaves alone an item's own page: the reading panel takes
// a plain click on a link to one and reads its fragment in place, so the page
// was fetched for nothing. The kinds are panel.js's own list.
func TestScreenEvents_ThePanelsLinksAreNotPrefetched(t *testing.T) {
	item := regexp.MustCompile(`var ITEM = /\^\\/console\\/\(\(([a-z|]+)\)\\/\[\^/\]\+\|help\(\\/\.\+\)\?\)\$/;`).FindStringSubmatch(string(panelJS))
	require.NotNil(t, item, "panel.js names the item kinds it reads")

	rules := lvBetween(t, lvTemplate(t, "layout.html"), `<script type="speculationrules">`, "</script>")
	require.Contains(t, rules, `{"not":{"href_matches":"/console/(`+item[1]+`)/:item"}}`, "an item's page is not prefetched")
	require.Contains(t, rules, `{"not":{"href_matches":"/console/help/*"}}`, "nor is the guide's, which every (i) links")
	require.Contains(t, rules, `{"not":{"href_matches":"/console/events"}}`, "the stream is never prefetched")
	require.Contains(t, rules, `{"href_matches":"/console/*"}`, "every other console page still is")
}
