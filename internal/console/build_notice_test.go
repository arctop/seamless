package console

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The build notice (static.go, navigation.js, layout.html): a tab left open
// across an upgrade keeps its old stylesheet and scripts while the live
// refresh and the in-place loads draw the new daemon's markup into it. The
// daemon names its build on every page and patch, and the page offers the
// owner a reload when an answer came from another build. There is no JS
// harness here, so the browser half is pinned by its shape.

var buildMetaRe = regexp.MustCompile(`<meta name="seamless-build" content="([^"]*)">`)

// pageBuilds returns the build every seamless-build meta in body names.
func pageBuilds(body string) []string {
	var out []string
	for _, m := range buildMetaRe.FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	return out
}

// The build id is one digest over every static file's version and the
// service worker's, so a build that changes any file a page can load
// changes it, and only such a build does.
func TestBuild_IDCoversEveryFileAPageLoads(t *testing.T) {
	h := sha256.New()
	names := make([]string, 0, len(staticFiles))
	for name := range staticFiles {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		src, err := os.ReadFile("static/" + name)
		require.NoError(t, err)
		sum := sha256.Sum256(src)
		h.Write([]byte(name + " " + hex.EncodeToString(sum[:]) + "\n"))
	}
	sw, err := os.ReadFile("static/sw.js")
	require.NoError(t, err)
	sum := sha256.Sum256(sw)
	h.Write([]byte("sw.js " + hex.EncodeToString(sum[:]) + "\n"))
	require.Equal(t, hex.EncodeToString(h.Sum(nil)), consoleBuild)

	set := func(css string) staticSet {
		return staticSet{"console.css": newStaticFile(cssType, []byte(css)), "shell.js": newStaticFile(jsType, []byte("x"))}
	}
	worker := newStaticFile(jsType, []byte("w"))
	require.Equal(t, buildID(set(".a{}"), worker), buildID(set(".a{}"), worker), "the same files are the same build")
	require.NotEqual(t, buildID(set(".a{}"), worker), buildID(set(".b{}"), worker), "a changed stylesheet is another build")
	require.NotEqual(t, buildID(set(".a{}"), worker), buildID(set(".a{}"), newStaticFile(jsType, []byte("v"))), "so is a changed worker")
}

// Every page the console draws names its build twice -- in its head and in
// its X-Seam-Build header -- and so does every patch (the live refresh's and
// the in-place loads'), the one the morph reads. The page carries the build
// notice, its card hidden; a patch carries no notice, so a morph can never
// replace or hide it.
func TestBuild_PagesAndPatchesNameTheBuild(t *testing.T) {
	_, mux := newConsole(t)
	for _, path := range []string{"/console/", "/console/memories", "/console/sessions", "/console/settings", "/console/diary", "/console/settings?s=system"} {
		full := getPeek(t, mux, path)
		require.Equal(t, http.StatusOK, full.Code, path)
		require.Equal(t, consoleBuild, full.Header().Get(buildHeader), "%s: the page's header", path)
		require.Equal(t, []string{consoleBuild}, pageBuilds(full.Body.String()), "%s: the page's head", path)
		body := full.Body.String()
		require.Contains(t, body, `<div class="build-notice" id="build-notice" role="status" aria-live="polite">`, path)
		require.Contains(t, body, `<div class="build-notice-card" hidden>`, "%s: the notice starts hidden", path)

		for _, header := range []string{liveHeader, partialHeader} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Authorization", "Bearer "+testKey)
			req.Header.Set(header, "1")
			rr := do(mux, req)
			require.Equal(t, http.StatusOK, rr.Code, "%s %s", path, header)
			require.Equal(t, consoleBuild, rr.Header().Get(buildHeader), "%s %s: the patch's header", path, header)
			require.Equal(t, []string{consoleBuild}, pageBuilds(rr.Body.String()), "%s %s: the patch's head, which the live refresh is compared by", path, header)
			require.NotContains(t, rr.Body.String(), `id="build-notice"`, "%s %s: a patch carries no notice", path, header)
		}
	}
}

// The notice's words, and its one action: a plain link to the page, which
// only the owner's click follows. It is outside the view a morph replaces.
func TestBuild_NoticeIsAPoliteStatusWithAReloadLink(t *testing.T) {
	src, err := templateFS.ReadFile("templates/layout.html")
	require.NoError(t, err)
	layout := string(src)
	const notice = `<div class="build-notice" id="build-notice" role="status" aria-live="polite">
  <div class="build-notice-card" hidden>
    <p class="build-notice-copy">Seamless was updated. Reload this page to use the new version.</p>
    <a class="btn small primary" id="build-reload" href="" data-no-prefetch>Reload</a>
  </div>
</div>`
	require.Equal(t, 1, strings.Count(layout, notice))
	at := strings.Index(layout, notice)
	require.Greater(t, at, strings.Index(layout, `</main>{{end}}`), "the notice is outside the view a morph replaces")
	require.Less(t, at, strings.Index(layout, `{{define "patch"}}`), "and in the page, not the patch")

	for name, js := range map[string][]byte{
		"interactions.js": interactionsJS, "search.js": searchJS, "library.js": libraryJS, "scope.js": scopeJS, "charts.js": chartsJS,
		"navigation.js": navigationJS, "shell.js": shellJS, "panel.js": panelJS, "sky.js": skyJS, "diary.js": diaryJS, "backups.js": backupsJS,
		"board.js": boardJS, "build.js": buildJS,
	} {
		require.NotContains(t, string(js), "build-reload", "%s: no script acts on the Reload link; only the owner's click does", name)
	}

	css := string(consoleCSS)
	for _, rule := range []string{
		".build-notice {", ".build-notice-card {", ".build-notice-card[hidden] { display: none; }",
		"body:has(.build-notice-card:not([hidden])) #live-toast", "body:has(.build-notice-card:not([hidden])) .main { padding-bottom:",
	} {
		require.Contains(t, css, rule, "the notice's styles: %s", rule)
	}
}

// navigation.js compares every answer it applies with the page's build: the
// header for its own loads (query controls, mutations, popstate), the
// patch's head for a caller that hands over only the document (the live
// refresh, a page script's redraw), and the build every live stream opens
// with (sse.go), which the layout hands over. On a difference it reveals the
// notice and announces the build, once per build; it never reloads itself
// (build.js does, TestBuild_ReloadsOnceWhenNothingIsInProgress).
func TestBuild_NavigationComparesRevealsAndAnnounces(t *testing.T) {
	js := string(navigationJS)
	require.Contains(t, js, "var BUILD_HEADER = '"+buildHeader+"';")
	require.Contains(t, js, `doc.querySelector('meta[name="seamless-build"]')`)
	require.Contains(t, js, "var pageBuild = buildOf(document);", "the page's build is the one its head named when it loaded")
	require.Contains(t, js, "var build = response.headers.get(BUILD_HEADER);", "load reads the answer's header")
	require.Contains(t, js, "patchPage(doc, options.source || 'query', build)", "and hands it to the morph")
	require.Contains(t, js, "function patchPage(doc, source, build) {")
	require.Contains(t, js, "noticeBuild(build || buildOf(doc));", "every morph compares, by header or by the patch's head")
	require.Equal(t, 2, strings.Count(js, "noticeBuild("), "one definition, one call: in patchPage, which every morph goes through")

	require.Contains(t, js, "    noticeBuild: noticeBuild,\n", "the layout hands it the stream's build")

	layout, err := templateFS.ReadFile("templates/layout.html")
	require.NoError(t, err)
	require.Contains(t, cspInlined(t, string(layout)), "window.SeamConsole.patchPage(doc, 'live')", "the live refresh morphs through patchPage, so its patch's head is compared")
	require.Contains(t, cspInlined(t, string(layout)), `es.addEventListener('build', function (ev) {
      if (window.SeamConsole && window.SeamConsole.noticeBuild) window.SeamConsole.noticeBuild(ev.data);
    });`, "every stream the layout opens hands its build over, on every page")

	start := strings.Index(js, "  function noticeBuild(answerBuild) {")
	require.GreaterOrEqual(t, start, 0)
	end := strings.Index(js[start:], "\n  }\n")
	require.Greater(t, end, 0)
	body := js[start : start+end]
	require.Equal(t, `  function noticeBuild(answerBuild) {
    if (!pageBuild || !answerBuild || answerBuild === pageBuild) return;
    var card = document.querySelector('#build-notice .build-notice-card');
    if (card && card.hidden) card.hidden = false;
    if (answerBuild === announcedBuild) return;
    announcedBuild = answerBuild;
    document.dispatchEvent(new CustomEvent('seam:build-changed', { detail: { build: answerBuild } }));`, body,
		"an answer from another build reveals the notice and announces that build, once")

	for _, banned := range []string{"location.reload(", "location.href ="} {
		require.False(t, strings.Contains(js, banned), "navigation.js never reloads the document: %s", banned)
	}
	// A data update never navigates: the one navigation of the data paths is
	// to the login page, a sign-in. The instant shell (plan:console-next, step
	// S12) adds the navigation a link makes anyway (plainly: a swap that could
	// not land loads the whole page) and the next screen's own scripts, each in
	// one place; swap_test.go holds who may reach them.
	require.Equal(t, 2, strings.Count(js, "location.assign("), "the sign-in, and the plain navigation a pressed link falls back to")
	require.Equal(t, 1, strings.Count(js, "location.replace("), "the same plain navigation, onto the entry Back or Forward chose")
	require.Equal(t, 1, strings.Count(js, "createElement('script')"), "a swap loads the next screen's page scripts, and nothing else does")
}

// build.js is the one reload the console makes on its own: on a new build
// (seam:build-changed), once nothing is in progress, at most once per build,
// and never on a page that keeps the notice alone. Every page loads it, after
// navigation.js. There is no JS harness here, so its shape is pinned.
func TestBuild_ReloadsOnceWhenNothingIsInProgress(t *testing.T) {
	js := string(buildJS)
	require.Equal(t, 1, strings.Count(js, "location.reload()"), "one reload")
	for _, banned := range []string{"location.assign(", "location.replace(", "location.href =", "fetch(", "createElement('script')"} {
		require.NotContains(t, js, banned, "build.js fetches nothing and goes nowhere else")
	}
	require.Contains(t, js, "document.addEventListener('seam:build-changed', function (e) {", "it acts on navigation.js's announcement alone")
	require.Contains(t, js, "if (!build || tried(build)) return;", "a build it already went for is not tried again")
	require.Contains(t, js, "try { return sessionStorage.getItem(KEY) === build; } catch (e) { return true; }", "without storage there is no guard, so no reload")

	attempt := js[strings.Index(js, "  function attempt() {"):]
	attempt = attempt[:strings.Index(attempt, "\n  }\n")]
	require.Equal(t, `  function attempt() {
    timer = null;
    if (!want || window.SEAM_NO_BUILD_RELOAD) return;
    if (busy()) { timer = setTimeout(attempt, WAIT_MS); return; }
    try { sessionStorage.setItem(KEY, want); } catch (e) { return; }
    location.reload();`, attempt, "it waits while anything is in progress, and records the build before it reloads")

	for _, held := range []string{
		"textField(document.activeElement)",                            // typing
		"s.type === 'Range' && String(s).trim()",                       // a selection
		"window.SeamPanel.isOpen()",                                    // the reading panel
		"window.SeamPasskey.busy()",                                    // a passkey ceremony
		"palette && !palette.hidden",                                   // the palette
		`.main[aria-busy="true"]`,                                      // a request in flight
		"button[data-armed]",                                           // a confirm armed
		"#live-toast:not([hidden]) button",                             // an Undo on offer
		".list-detail-split.detail-open",                               // a detail pane
		"document.querySelector('form.is-dirty')",                      // a Settings form unsaved
		"if (textField(f) && f.value !== f.defaultValue) return true;", // text left unsent
		"if (f.files && f.files.length) return true;",                  // a file chosen
	} {
		require.Contains(t, js, held, "a reload waits for: %s", held)
	}

	layout, err := templateFS.ReadFile("templates/layout.html")
	require.NoError(t, err)
	require.Contains(t, string(layout), `<script src="{{static "build.js"}}"></script>
<script src="{{static "keys.js"}}"></script>`, "every page loads it, ahead of the scripts whose order is load-bearing")
	require.NotContains(t, string(layout), "location.reload(", "the layout itself never reloads")

	// The pages whose state a reload would lose even while idle keep the
	// notice alone, and only they do.
	held := map[string]bool{"unlock.html": true, "approvers.html": true, "devices.html": true, "lock.html": true, "access_one.html": true, "gardener.html": true}
	entries, err := templateFS.ReadDir("templates")
	require.NoError(t, err)
	for _, e := range entries {
		src, err := templateFS.ReadFile("templates/" + e.Name())
		require.NoError(t, err)
		require.Equal(t, held[e.Name()], heldBuild(cspInlined(t, string(src))), e.Name())
	}
}

// passkey.js counts its ceremony steps under way -- the posts and the
// authenticator -- so build.js never reloads in the middle of one.
func TestBuild_PasskeyCeremoniesHoldTheReload(t *testing.T) {
	js := string(passkeyJS)
	require.Contains(t, js, "function busy() { return inFlight > 0; }")
	require.Contains(t, js, "return tracked(navigator.credentials.get(")
	require.Contains(t, js, "return tracked(navigator.credentials.create(")
	require.Contains(t, js, "return tracked(fetch(path, {")
	require.Contains(t, js, "promise.then(done, done);", "a step that fails ends too")
	require.Contains(t, js, "assert: assert, busy: busy,")
}

// Settings turns the general live refresh off, so Settings > Updates follows
// an update itself: on update.* events, when the stream opens again after the
// restart, and while the section shows one under way. It redraws in place
// with the answer's build, so a new build is announced and build.js reloads.
func TestBuild_UpdatesSectionFollowsTheUpdate(t *testing.T) {
	src, err := templateFS.ReadFile("templates/settings.html")
	require.NoError(t, err)
	page := cspInlined(t, string(src))
	for _, want := range []string{
		"function applying() { return !!document.querySelector('#updates [data-update-applying]'); }",
		"return window.SeamConsole.patchPage(doc, 'updates', res.headers.get('X-Seam-Build'));",
		"if (typeof kind === 'string' && kind.indexOf('update.') === 0 && section()) schedule(600);",
		"document.addEventListener('seam:stream-resumed', function () { if (section()) schedule(600); });",
		"if (document.hidden || document.querySelector('.settings-page form.is-dirty')) { schedule(2000); return; }",
		"redraw().then(function () { if (section() && applying() && !timer) schedule(3000); });",
	} {
		require.Contains(t, page, want)
	}
	require.NotContains(t, page, "location.reload(", "it redraws in place; the reload is build.js's")
}

// The login and Add a passkey pages are standalone: they load no
// navigation.js and are never morphed (a fetch that lands on the login page
// is a document navigation, navigation.js and the live refresh), so there is
// no build there to compare.
func TestBuild_StandalonePagesHaveNothingToCompare(t *testing.T) {
	_, mux := newConsole(t)
	login := do(mux, httptest.NewRequest(http.MethodGet, "/console/login", nil))
	require.Equal(t, http.StatusOK, login.Code)
	require.NotContains(t, login.Body.String(), "navigation.js")

	sc := signinNewConsole(t, nil)
	browser := signinNewBrowser(t)
	for _, target := range []string{"/console/login", "/console/passkeys/add"} {
		rr := sc.do(browser, browser.request(t, http.MethodGet, target, nil))
		require.Equal(t, http.StatusOK, rr.Code, target)
		require.NotContains(t, rr.Body.String(), "navigation.js", target)
	}
	js := string(navigationJS)
	require.Contains(t, js, "if (finalURL.pathname === '/console/login') {\n        location.assign(finalURL.href);", "a load that lands on the login page navigates to it")
}

// heldBuild reports whether a page's scripts hold the reload a new build asks
// for, by hand or through the script's life.
func heldBuild(body string) bool {
	return strings.Contains(body, "window.SEAM_NO_BUILD_RELOAD = true;") || strings.Contains(body, "life.set('SEAM_NO_BUILD_RELOAD', true);")
}
