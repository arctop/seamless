package console

import (
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

// The instant shell's opt-in (swap.go) and the contract its page scripts
// keep (static/navigation.js, SeamConsole.page). The repository has no
// JavaScript runner: what a script holds is read off its text here, and what
// it does is walked in a browser (scripts/console-review/swap-walk.mjs).

var (
	swapActionRe = regexp.MustCompile(`\{\{-?\s*(define|block|if|with|range|end|template)\b[^}]*\}\}`)
	swapStaticRe = regexp.MustCompile(`\{\{static "([^"]+\.js)"\}\}`)
	swapNamedRe  = regexp.MustCompile(`"([^"]+)"`)
)

// swapDefined returns the body of {{define "name"}} in src, or "" and false.
func swapDefined(src, name string) (string, bool) {
	open := `{{define "` + name + `"}}`
	start := strings.Index(src, open)
	if start < 0 {
		return "", false
	}
	rest := src[start+len(open):]
	depth := 1
	for _, m := range swapActionRe.FindAllStringSubmatchIndex(rest, -1) {
		switch rest[m[2]:m[3]] {
		case "end":
			depth--
			if depth == 0 {
				return rest[:m[0]], true
			}
		case "template":
		default:
			depth++
		}
	}
	return "", false
}

// swapLinkedScripts are the script files a page's scripts block links: the
// ones every variant of the page links (always), and the ones behind a
// branch (sometimes), with the blocks of other templates it names read too.
func swapLinkedScripts(t *testing.T, page string) (always, sometimes []string) {
	t.Helper()
	sources := map[string]string{}
	entries, err := fs.ReadDir(templateFS, "templates")
	require.NoError(t, err)
	for _, e := range entries {
		b, err := templateFS.ReadFile("templates/" + e.Name())
		require.NoError(t, err)
		sources[e.Name()] = string(b)
	}
	own, ok := sources[page+".html"]
	require.True(t, ok, "page %q is drawn by templates/%s.html", page, page)
	var walk func(body string, branch bool, seen map[string]bool)
	walk = func(body string, branch bool, seen map[string]bool) {
		depth, at := 0, 0
		read := func(text string) {
			for _, m := range swapStaticRe.FindAllStringSubmatch(text, -1) {
				if branch || depth > 0 {
					sometimes = append(sometimes, m[1])
				} else {
					always = append(always, m[1])
				}
			}
		}
		for _, m := range swapActionRe.FindAllStringSubmatchIndex(body, -1) {
			read(body[at:m[0]])
			at = m[1]
			switch body[m[2]:m[3]] {
			case "end":
				depth--
			case "template":
				name := swapNamedRe.FindStringSubmatch(body[m[0]:m[1]])[1]
				if seen[name] {
					continue
				}
				seen[name] = true
				for _, src := range sources {
					if inner, ok := swapDefined(src, name); ok {
						walk(inner, branch || depth > 0, seen)
					}
				}
			default:
				depth++
			}
		}
		read(body[at:])
	}
	if block, ok := swapDefined(own, "scripts"); ok {
		walk(block, false, map[string]bool{})
	}
	// A script inside the content block never runs when its view is swapped in.
	if content, ok := swapDefined(own, "content"); ok {
		require.NotContains(t, content, "<script src=", "page %q links a script inside its content block", page)
	}
	return always, sometimes
}

// swapFaults is what keeps a script from having a life: what it holds
// without life, and a body that is more than SeamConsole.page calls.
func swapFaults(name, body string) []string {
	var faults []string
	bare := []struct{ what, re string }{
		{"a listener on document or window without life.on", `\b(document|window)\.addEventListener\(`},
		{"a timer without life.after, life.every or life.frame", `(^|[^.\w])(setTimeout|setInterval|requestAnimationFrame)\(`},
		{"an observer without life.hold", `(^|[^(\w])new (Mutation|Resize|Intersection|Performance)Observer\(`},
		{"a stream or a channel without life.hold", `(^|[^(\w])new (EventSource|BroadcastChannel|WebSocket)\(`},
		{"a key or a scope without life.key or life.scope", `\b(SeamKeys|K)\.(register|scope)\(`},
		{"a window name without life.set", `\bwindow\.[A-Za-z_$][\w$]*\s*=[^=]`},
	}
	for _, b := range bare {
		if m := regexp.MustCompile(b.re).FindString(body); m != "" {
			faults = append(faults, fmt.Sprintf("%s: %s (%q)", name, b.what, strings.TrimSpace(m)))
		}
	}
	registered := regexp.MustCompile(`SeamConsole\.page\('([^']*)'`).FindAllStringSubmatch(body, -1)
	if len(registered) == 0 {
		faults = append(faults, name+": no SeamConsole.page call")
	}
	for _, m := range registered {
		if m[1] != name {
			faults = append(faults, fmt.Sprintf("%s: registers as %q, not under its own file name", name, m[1]))
		}
	}
	comment := false
	for i, line := range strings.Split(body, "\n") {
		was := comment
		if strings.Contains(line, "/*") {
			comment = true
		}
		if strings.Contains(line, "*/") {
			comment = false
		}
		if was || line == "" || line[0] == ' ' || line[0] == '\t' || strings.HasPrefix(line, "/*") || strings.HasPrefix(line, "//") {
			continue
		}
		if !strings.HasPrefix(line, "SeamConsole.page('") && line != "});" {
			faults = append(faults, fmt.Sprintf("%s:%d: code outside a SeamConsole.page call: %q", name, i+1, line))
		}
	}
	return faults
}

// swapWholeVariants are the scripts without a life that an opted-in page
// links in a branch only. The variant of the page that links one is loaded
// whole (navigation.js refuses an answer that links a script without a life,
// and starts no swap from a document that loaded one), and every other
// variant is swapped. There is none now.
var swapWholeVariants = map[string][]string{}

// swapLibraries are the files that register only to say that they hold
// nothing for a view: a set of functions other scripts call.
var swapLibraries = map[string]bool{"passkey.js": true}

// Every script an opted-in page always links has a life: a page with one
// that has none could never be swapped, and cannot be listed. One linked in
// a branch only is named above.
func TestSwap_OptedInPagesLinkOnlyScriptsWithALife(t *testing.T) {
	require.NotEmpty(t, swapPages)
	for page := range swapPages {
		always, sometimes := swapLinkedScripts(t, page)
		for _, name := range always {
			require.Contains(t, swapScripts(), name, "page %q is opted in and links %s, which registers no SeamConsole.page: wrap it, or take the page out of swapPages", page, name)
		}
		var whole []string
		for _, name := range sometimes {
			if !slices.Contains(swapScripts(), name) {
				whole = append(whole, name)
			}
		}
		require.Equal(t, swapWholeVariants[page], whole, "page %q: the scripts without a life it links in a branch", page)
	}
	for page := range swapWholeVariants {
		require.True(t, swapPages[page], "%q is not opted in: take it out of swapWholeVariants", page)
	}
	// The helper reads what it should: Now's two files, one behind a branch,
	// and a block another template defines.
	always, sometimes := swapLinkedScripts(t, "now")
	require.Equal(t, []string{"page-now.js"}, always)
	require.Equal(t, []string{"page-now-arcade.js"}, sometimes)
	always, _ = swapLinkedScripts(t, "projectdetail")
	require.Equal(t, []string{"page-plan-steps.js", "page-track.js", "page-library.js", "page-projectdetail.js"}, always)
}

// A script with a life holds nothing bare: every listener, timer, observer,
// stream, key and window name goes through life, which gives it back.
func TestSwap_ScriptsWithALifeHoldNothingBare(t *testing.T) {
	require.NotEmpty(t, swapScripts())
	require.NotContains(t, swapScripts(), "navigation.js", "the loader is no page script")
	for _, name := range swapScripts() {
		body := string(staticFiles[name].body)
		if swapLibraries[name] {
			require.Contains(t, body, "window.SeamConsole.page('"+name+"', function () {});")
			require.NotRegexp(t, `addEventListener|setInterval|new EventSource|SeamKeys`, body, "%s is a library: it starts nothing", name)
			continue
		}
		require.Empty(t, swapFaults(name, body))
	}

	// The guard catches what it is for.
	good := "/* A page. */\nSeamConsole.page('x.js', function (main, life) {\n  life.on(document, 'click', go);\n  life.hold(new ResizeObserver(go)).observe(main);\n  var t = life.after(go, 10); clearTimeout(t);\n  if (window.SEAM_X === 1) life.set('SEAM_X', 2);\n});\n"
	require.Empty(t, swapFaults("x.js", good))
	for what, bad := range map[string]string{
		"a listener":       strings.Replace(good, "life.on(document, 'click', go);", "document.addEventListener('click', go);", 1),
		"a window one":     strings.Replace(good, "life.on(document, 'click', go);", "window.addEventListener('resize', go);", 1),
		"a timeout":        strings.Replace(good, "life.after(go, 10)", "setTimeout(go, 10)", 1),
		"an interval":      strings.Replace(good, "life.after(go, 10)", "setInterval(go, 10)", 1),
		"a frame":          strings.Replace(good, "life.after(go, 10)", "requestAnimationFrame(go)", 1),
		"an observer":      strings.Replace(good, "life.hold(new ResizeObserver(go))", "new ResizeObserver(go)", 1),
		"a stream":         strings.Replace(good, "life.on(document, 'click', go);", "var es = new EventSource('/x');", 1),
		"a key":            strings.Replace(good, "life.on(document, 'click', go);", "window.SeamKeys.register({ key: 'e' });", 1),
		"a scope":          strings.Replace(good, "life.on(document, 'click', go);", "K.scope({ name: 'x' });", 1),
		"a window name":    strings.Replace(good, "life.set('SEAM_X', 2)", "window.SEAM_X = 2", 1),
		"another name":     strings.Replace(good, "page('x.js'", "page('y.js'", 1),
		"no registration":  "(function () { var a = 1; })();\n",
		"code beside it":   good + "var left = 1;\n",
		"an IIFE beside":   good + "(function () {\n  var a = 1;\n})();\n",
		"a flag before it": "window.SEAM_X = true;\n" + good,
	} {
		require.NotEmpty(t, swapFaults("x.js", bad), "the guard misses %s", what)
	}
}

// What the layout says: the two lists in every page's head, the page's name
// where its view may be swapped, and the script links on a swap's patch
// alone. A page that is not in says nothing of itself.
func TestSwap_ServedPagesSayWhatMayBeSwapped(t *testing.T) {
	_, mux := newConsoleFeatures(t, config.Features{Diary: true})
	get := func(path string, headers ...string) (int, string) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+testKey)
		for _, h := range headers {
			req.Header.Set(h, "1")
		}
		rr := do(mux, req)
		return rr.Code, rr.Body.String()
	}
	on := pageData{Features: config.Features{Diary: true}}.SwapPaths()
	lists := `<meta name="seamless-swap" content="` + on + `" data-scripts="` + strings.Join(swapScripts(), " ") + `">`
	require.Contains(t, lists, "diary.js")
	named := func(page string) string { return `<meta name="seamless-page" content="` + page + `">` }

	// Every listed address that needs no item draws an opted-in page.
	want := map[string]string{homePath: "inbox", homeItemsPath: "inbox", "/console/now": "now", "/console/plans": "plans", "/console/tasks": "tasks",
		"/console/projects": "projects", "/console/diary": "diary", "/console/sessions": "sessions",
		homeItemsPath + "/*": "inbox", "/console/plans/*": "plans", "/console/tasks/*": "tasks",
		"/console/projects/*": "projectdetail", "/console/sessions/*": "session",
		"/console/gardener": "gardener", "/console/gardener/*": "gardener",
		"/console/library": "library", "/console/memories/*": "library", "/console/notes/*": "library"}
	require.Len(t, swapPaths, len(want), "every listed address says here which page draws it")
	drawn := map[string]bool{}
	for _, listed := range swapPaths {
		path := listed.Path
		page, ok := want[path]
		require.True(t, ok, "%s is listed: say here which page draws it", path)
		require.True(t, swapPages[page], "%s is drawn by %q, which is not opted in", path, page)
		drawn[page] = true
		if strings.HasSuffix(path, "/*") {
			continue // an item's page: walked in the browser (swap-walk.mjs), on a seeded instance
		}
		code, whole := get(path)
		require.Equal(t, http.StatusOK, code, path)
		require.Contains(t, whole, lists, path)
		require.Contains(t, whole, named(page), path)
		require.NotContains(t, whole, "data-swap", "the main element carries nothing of it")

		_, swap := get(path, partialHeader, swapHeader)
		require.Contains(t, swap, named(page), "%s: a patch names its page", path)
		require.NotContains(t, swap, "seamless-swap", "%s: the lists are the document's, once", path)
		for _, name := range swapLinkedScriptsServed(whole) {
			require.Contains(t, swap, `/console/static/`+name+`?v=`, "%s: a swap's patch links the view's script %s", path, name)
		}
		for _, header := range []string{partialHeader, liveHeader} {
			_, patch := get(path, header)
			require.Contains(t, patch, named(page), path)
			require.NotContains(t, patch, "<script", "%s: only a swap's patch carries script links", path)
		}
	}

	for page := range swapPages {
		require.True(t, drawn[page], "page %q is opted in and no listed address draws it", page)
	}

	// A page that is not in names no page, whole or as a patch, and so does
	// a page that stands in for another at its address: an error page.
	for _, path := range []string{"/console/settings", "/console/labs"} {
		code, whole := get(path)
		require.Equal(t, http.StatusOK, code, path)
		require.Contains(t, whole, lists, path)
		require.NotContains(t, whole, "seamless-page", path)
		_, patch := get(path, partialHeader, swapHeader)
		require.NotContains(t, patch, "seamless-page", path)
	}
	code, missing := get("/console/projects/no-such-project", partialHeader, swapHeader)
	require.NotEqual(t, http.StatusOK, code)
	require.NotContains(t, missing, "seamless-page", "an error page is no view to swap in")
}

// swapLinkedScriptsServed are the page's own script files in a served page:
// what follows the shell's last script.
func swapLinkedScriptsServed(whole string) []string {
	tail := whole[strings.LastIndex(whole, "/console/static/page-layout.js"):]
	var names []string
	for _, m := range regexp.MustCompile(`<script src="/console/static/([a-z0-9-]+\.js)\?v=`).FindAllStringSubmatch(tail, -1) {
		if m[1] != "browserkey.js" {
			names = append(names, m[1])
		}
	}
	return names
}

// The lists are read off the files and the registry, sorted and whole.
func TestSwap_TheListsFollowTheFiles(t *testing.T) {
	names := swapScripts()
	require.True(t, slices.IsSorted(names))
	// An optional feature's script is named only while the feature is on.
	require.NotContains(t, pageData{}.SwapScripts(), "diary.js")
	require.Contains(t, pageData{Features: config.Features{Diary: true}}.SwapScripts(), "diary.js")
	for _, name := range []string{"inbox.js", "page-now.js", "page-plan-steps.js"} {
		require.Contains(t, names, name)
	}
	for name, f := range staticFiles {
		if strings.HasSuffix(name, ".js") && name != "navigation.js" {
			require.Equal(t, strings.Contains(string(f.body), swapMark), slices.Contains(names, name), name)
		}
	}
	// An optional feature's screen is named only while the feature is on.
	require.NotContains(t, pageData{}.SwapPaths(), "/console/diary")
	require.Contains(t, pageData{Features: config.Features{Diary: true}}.SwapPaths(), " /console/diary ")
	require.True(t, strings.HasPrefix(pageData{}.SwapPaths(), homePath+" "+homeItemsPath+" "+homeItemsPath+"/* /console/now "))
	require.Empty(t, pageData{Page: "settings"}.Swap())
	require.Equal(t, "now", pageData{Page: "now"}.Swap())
}

// What is asked for on a view ends with it: one signal, which every request
// of a page that draws, or posts, after a wait takes.
func TestSwap_AnAnswerForAViewThatIsGoneIsDropped(t *testing.T) {
	js := string(navigationJS)
	require.Contains(t, js, "function view() { return shownView.signal; }")
	lvInOrder(t, lvBody(t, js, "function newView() {"), "shownView.abort();", "shownView = new AbortController();", "if (offered) offered.view = view();")
	require.Contains(t, lvBody(t, js, "function endView() {"), "newView();")
	require.Contains(t, js, "      view: view\n", "a page script asks its life for it")
	require.Contains(t, js, "    view: view,\n", "and the shell's scripts ask SeamConsole")
	require.Contains(t, string(libraryJS), "fetch(url, { credentials: 'same-origin', signal: view })")
	require.Contains(t, string(diaryJS), "headers: { 'X-Seam-Live': '1' }, signal: life.view() })")

	lvInOrder(t, string(staticFiles["page-layout.js"].body),
		"return fetch(peekURL(href), { signal: view })", "if (!b || !p || !s || mine !== asked) return;", "if (view.aborted || mine !== asked) return;")

	// A passkey is asked for on the page's signal, and its finish is not
	// posted once the page is gone.
	lvInOrder(t, string(staticFiles["page-proposals.js"].body),
		"var view = life.view();",
		"pk.post(form.getAttribute('data-passkey-begin'), params(), view)",
		"return pk.assert(begun, view);",
		"view.throwIfAborted();",
		"return pk.post(form.getAttribute('data-passkey-finish'),")
	require.Contains(t, string(staticFiles["passkey.js"].body), "navigator.credentials.get({ publicKey: requestOptions(begun.options.publicKey), signal: signal })")
}

// The loader's own rules, pinned in its text: a swap starts from a view that
// is in, lands only on an answer that is, and anything else is a plain
// navigation, once.
func TestSwap_TheLoaderFallsBackToAPlainNavigation(t *testing.T) {
	js := string(staticFiles["navigation.js"].body)
	swap := lvBody(t, js, "function swapTo(target, options) {")
	lvInOrder(t, swap,
		"function whole() { plainly(back || pushed ? location.href : target.href, back || pushed); }",
		"if (!got.ok || finalURL.origin !== location.origin || finalURL.pathname === '/console/login') throw",
		"if (pageBuild && got.build && got.build !== pageBuild) throw",
		"!pageOf(doc) || fresh.querySelector('script[src]')",
		"return Promise.all([adoptStyles(doc), adoptScripts(doc)])",
		"endView();",
		"if (!patchPage(doc, 'swap', got.build)) throw",
		"beginView(names);",
		"new CustomEvent('seam:view'",
		"if ((error && error.name === 'AbortError') || seq !== requestSeq) return false;",
		"whole();",
	)
	// The plain navigation is a link's, a key's or Back's, and never a data
	// update's (console-data-updates-never-reload-document): the in-place
	// load and the morph, their failure paths included, do not reach it, and
	// the document is never reloaded.
	require.NotContains(t, js, "location.reload(")
	plain := lvBody(t, js, "function plainly(href, replace) {")
	require.Equal(t, "\n    if (replace) location.replace(href);\n    else location.assign(href);\n  ", plain)
	require.Equal(t, 5, strings.Count(js, "plainly("), "its definition, swapTo's fallback, go's two, and Back's")
	for _, fn := range []string{"function swapTo(target, options) {", "function go(href) {", "function returnTo(state, from) {"} {
		require.Contains(t, lvBody(t, js, fn), "plainly(", fn)
	}
	for _, fn := range []string{"function load(rawURL, options) {", "function patchPage(doc, source, build) {", "function replaceView(main, fresh) {", "function morphNode(from, to) {"} {
		body := lvBody(t, js, fn)
		require.NotContains(t, body, "plainly(", fn)
		require.NotContains(t, body, "whole()", fn)
		require.NotContains(t, body, "location.replace(", fn)
	}
	require.Equal(t, 1, strings.Count(lvBody(t, js, "function load(rawURL, options) {"), "location.assign("), "load's one navigation is the sign-in")
	// A page of another build is never drawn over this build's scripts and
	// stylesheet: the swap stops before it parses the answer.
	lvInOrder(t, swap, "got.build !== pageBuild) throw", "new DOMParser()", "patchPage(doc, 'swap', got.build)")
	// The view shown must be the one whose scripts run.
	require.Contains(t, lvBody(t, js, "function canSwap() {"), "shownPage === viewPage")
	// A swapped view is drawn from new nodes.
	require.Contains(t, lvBody(t, js, "function patchPage(doc, source, build) {"), "if (source === 'swap') replaceView(currentMain, freshMain);")
	// A press on the link of the screen already shown adds no entry.
	require.Contains(t, swap, "history[again ? 'replaceState' : 'pushState']({ seamView: 'swap', seamKey: newKey() }, '', finalURL.href);")
	// A file on its way is waited for by every press that needs it.
	lvInOrder(t, lvBody(t, js, "function adoptScripts(doc) {"),
		"if (adopting[name]) { waits.push(adopting[name]); return; }", "if (held[name]) return;", "waits.push(adopting[name] = new Promise(")
	// A decision that lands on another page ends this page's lives and begins
	// that page's, on new nodes.
	lvInOrder(t, lvBody(t, js, "function load(rawURL, options) {"),
		"if (sound) headers['"+swapHeader+"'] = '1';",
		"next = names;",
		"return Promise.all([adoptStyles(doc), next && adoptScripts(doc)])",
		"if (next) { endView(); document.querySelector('.main').replaceChildren(); }",
		"if (!patchPage(doc, options.source || 'query', build)) throw",
		"if (next) beginView(next);")
	// The click is read after every other listener: on the window.
	require.Contains(t, js, "window.addEventListener('click', function (event) {\n    if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;")
	// One stream: the loader opens none.
	require.NotContains(t, js, "new EventSource(")
}
