package console

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// cspPageScriptLink is a page script's tag, in a template's source
// ({{static "page-x.js"}}) or in a served page (/console/static/page-x.js?v=).
var cspPageScriptLink = regexp.MustCompile(`<script src="(?:\{\{static "|/console/static/)(page-[a-z0-9-]+\.js)[^>]*></script>`)

// cspInlined returns src, a template's source or a served page, with every
// page script it links written out in the tag's place. The repo has no
// JavaScript runner, so many tests pin a script's structure by reading it
// beside the markup it works on; since the scripts moved to files
// (csp_pages.go) such a test reads the page through this, and sees the
// markup and the code in the order the browser runs them.
func cspInlined(t testing.TB, src string) string {
	t.Helper()
	return cspPageScriptLink.ReplaceAllStringFunc(src, func(tag string) string {
		name := cspPageScriptLink.FindStringSubmatch(tag)[1]
		f, ok := staticFiles[name]
		require.True(t, ok, "%s is a page script of this build", name)
		return "<script>\n" + string(f.body) + "</script>"
	})
}

// The policy, word for word. A change to it is a decision: this test makes
// it one a reviewer sees.
func TestCSP_ThePolicyWordForWord(t *testing.T) {
	require.Equal(t, "default-src 'none'; script-src 'self' 'inline-speculation-rules'; style-src 'self'; "+
		"style-src-attr 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; worker-src 'self'; "+
		"form-action 'self'; frame-ancestors 'none'; base-uri 'none'; object-src 'none'", cspReportOnlyValue)
	require.Equal(t, "frame-ancestors 'none'; base-uri 'none'; object-src 'none'", cspEnforcedValue)
}

// What makes the policy strict, held apart from its wording: scripts and
// stylesheets come from the console's own files alone, nothing names a host
// or a scheme other than data: for images, no report leaves the page, and
// every directive says what it is for.
func TestCSP_ThePolicyIsStrict(t *testing.T) {
	seen := map[string]string{}
	for _, d := range cspPolicy {
		name, sources, _ := strings.Cut(d.text, " ")
		require.NotContains(t, seen, name, "one %s", name)
		seen[name] = sources
		require.NotEmpty(t, d.why, "%s says what it is for", name)
		for _, src := range strings.Fields(sources) {
			switch src {
			case "'self'", "'none'":
			case "'inline-speculation-rules'":
				require.Equal(t, "script-src", name)
			case "'unsafe-inline'":
				require.Equal(t, "style-src-attr", name, "inline is allowed for style attributes alone")
			case "data:":
				require.Equal(t, "img-src", name, "data: is allowed for images alone")
			default:
				t.Fatalf("%s allows %s: a host, a scheme, a nonce, a hash, eval and a wildcard are all refused here", name, src)
			}
		}
	}
	require.Equal(t, "'none'", seen["default-src"], "what is not named is refused")
	for _, name := range []string{"script-src", "style-src", "connect-src", "font-src", "worker-src", "form-action"} {
		require.Equal(t, "'self'", strings.TrimSuffix(seen[name], " 'inline-speculation-rules'"), name)
	}
	for _, gone := range []string{"report-uri", "report-to", "upgrade-insecure-requests", "block-all-mixed-content", "script-src-attr", "script-src-elem"} {
		require.NotContains(t, seen, gone)
	}
	// The enforced part is a part of the whole.
	for _, d := range cspEnforced {
		require.Contains(t, "; "+cspReportOnlyValue+";", "; "+d+";")
	}
}

// Every console answer carries the two policy headers beside the other
// three, whatever it is: a page, a file, the worker, a redirect, a refusal,
// JSON, a patch, a not-found.
func TestCSP_OnEveryConsoleAnswer(t *testing.T) {
	mux := newTestMux(t)
	signed := func(method, target string, set ...string) *http.Request {
		r := httptest.NewRequest(method, target, nil)
		r.Header.Set("Authorization", "Bearer "+testKey)
		for i := 0; i+1 < len(set); i += 2 {
			r.Header.Set(set[i], set[i+1])
		}
		return r
	}
	for _, tc := range []struct {
		name string
		req  *http.Request
		code int
	}{
		{"the sign-in page", httptest.NewRequest(http.MethodGet, "/console/login", nil), http.StatusOK},
		{"a redirect to it", httptest.NewRequest(http.MethodGet, "/console/", nil), http.StatusSeeOther},
		{"a page", signed(http.MethodGet, "/console/"), http.StatusOK},
		{"a patch of a page", signed(http.MethodGet, "/console/", liveHeader, "1"), http.StatusOK},
		{"JSON", signed(http.MethodGet, "/console/system?format=json"), http.StatusOK},
		{"a page that is not there", signed(http.MethodGet, "/console/memories/no-such-memory"), http.StatusNotFound},
		{"the stylesheet", httptest.NewRequest(http.MethodGet, "/console/static/console.css", nil), http.StatusOK},
		{"a page script", httptest.NewRequest(http.MethodGet, "/console/static/page-layout.js", nil), http.StatusOK},
		{"the service worker, which runs under the policy it is served with", httptest.NewRequest(http.MethodGet, "/console/sw.js", nil), http.StatusOK},
		{"a write refused for its origin", func() *http.Request {
			r := httptest.NewRequest(http.MethodPost, "/console/settings/briefing/reset", nil)
			r.AddCookie(consoleCookie())
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			return r
		}(), http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := do(mux, tc.req)
			require.Equal(t, tc.code, rr.Code)
			h := rr.Header()
			require.Equal(t, []string{cspReportOnlyValue}, h.Values("Content-Security-Policy-Report-Only"), "the whole policy, once, report-only")
			require.Equal(t, []string{cspEnforcedValue}, h.Values("Content-Security-Policy"), "the enforced part, once")
			require.Equal(t, "nosniff", h.Get("X-Content-Type-Options"))
			require.Equal(t, "DENY", h.Get("X-Frame-Options"))
			require.Equal(t, "no-referrer", h.Get("Referrer-Policy"))
		})
	}

	// "Every" is a property of registration: Register hands each route to
	// the mux through one helper, which wraps it in secured.
	src, err := os.ReadFile("console.go")
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(src), "mux.Handle"), "one place registers a console route")
	require.Contains(t, string(src), "handle := func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, secured(serverTimed(h))) }")
}

// cspScriptTag is a <script> start tag.
var cspScriptTag = regexp.MustCompile(`(?i)<script\b[^>]*>`)

// cspTagProblem says why a script tag of a template or a served page breaks
// the policy, or "" when it does not. Three tags do not: a file of the static
// set, a JSON block (data, never run), and the layout's speculation rules.
func cspTagProblem(tag string, served bool) string {
	switch {
	case strings.Contains(tag, `type="application/json"`):
		return ""
	case tag == `<script type="speculationrules">`:
		return ""
	case served && regexp.MustCompile(`^<script src="/console/static/[a-z0-9-]+\.js\?v=[0-9a-f]{64}"( data-[a-z-]+="[^"<>]*")?>$`).MatchString(tag):
		return ""
	case !served && regexp.MustCompile(`^<script src="\{\{static "[a-z0-9-]+\.js"\}\}"( data-[a-z-]+="\{\{static "[a-z0-9-]+\.js"\}\}")?>$`).MatchString(tag):
		return ""
	}
	return "an inline script, or a script that is no file of the static set: " + tag
}

// cspMarkupProblems lists what in a template's source or a served page the
// policy would refuse, or what only the enforced part forbids.
func cspMarkupProblems(name, src string, served bool) []string {
	var out []string
	add := func(format string, args ...any) { out = append(out, name+": "+fmt.Sprintf(format, args...)) }
	// Template comments talk about markup; they are not markup.
	src = regexp.MustCompile(`(?s)\{\{-? ?/\*.*?\*/ ?-?\}\}`).ReplaceAllString(src, "")
	for _, tag := range cspScriptTag.FindAllString(src, -1) {
		if why := cspTagProblem(tag, served); why != "" {
			add("%s", why)
		}
	}
	if strings.Count(src, `<script type="speculationrules">`) > 0 && !served && name != "templates/layout.html" {
		add("speculation rules outside the layout")
	}
	for _, re := range []struct{ re, what string }{
		{`(?i)<style\b`, "a <style> block (style-src 'self')"},
		{`(?i)<(base|object|embed|iframe|frame|applet)\b`, "an element the enforced part forbids or default-src refuses"},
		{`(?i)<[a-z][^<>]*\son[a-z]+\s*=`, "an inline event handler"},
		{`(?i)(href|src|action|formaction)\s*=\s*["']?\s*javascript:`, "a javascript: URL"},
		{`(?i)<meta[^>]+http-equiv`, "a meta http-equiv (the policy is a header)"},
		{`(?i)<link[^>]+rel="manifest"`, "a manifest (default-src 'none')"},
	} {
		if m := regexp.MustCompile(re.re).FindString(src); m != "" {
			add("%s: %s", re.what, m)
		}
	}
	return out
}

// No template carries code or anything else the policy refuses: every script
// is a file of the static set (csp_pages.go says how a page gets one).
func TestCSP_NoTemplateCarriesWhatThePolicyRefuses(t *testing.T) {
	entries, err := templateFS.ReadDir("templates")
	require.NoError(t, err)
	require.NotEmpty(t, entries)
	var found []string
	for _, e := range entries {
		src, err := templateFS.ReadFile("templates/" + e.Name())
		require.NoError(t, err)
		found = append(found, cspMarkupProblems("templates/"+e.Name(), string(src), false)...)
	}
	require.Empty(t, found, "the console's policy (security.go) runs script files of the static set alone. Move the code to static/page-<name>.js and link it with {{static}}; hand it values in data- attributes or a <script type=\"application/json\"> block (csp_pages.go).\n%s", strings.Join(found, "\n"))

	// Each way a page breaks the policy, planted: the reading finds it.
	for _, c := range []struct{ name, src string }{
		{"an inline script", `<script>go()</script>`},
		{"an inline script with a nonce", `<script nonce="{{.Nonce}}">go()</script>`},
		{"an inline module", `<script type="module">go()</script>`},
		{"a script of another path", `<script src="/console/other.js"></script>`},
		{"a script whose link a value draws", `<script src="{{.Src}}"></script>`},
		{"a style block", `<style>.a { color: red }</style>`},
		{"an event handler", `<button type="button" onclick="go()">Go</button>`},
		{"a javascript: link", `<a href="javascript:go()">Go</a>`},
		{"a base", `<base href="/elsewhere/">`},
		{"an object", `<object data="/x"></object>`},
		{"a frame", `<iframe src="/console/"></iframe>`},
		{"a policy in the markup", `<meta http-equiv="Content-Security-Policy" content="default-src *">`},
	} {
		require.NotEmpty(t, cspMarkupProblems("templates/x.html", c.src, false), c.name)
	}
	for _, ok := range []string{
		`<script src="{{static "page-x.js"}}"></script>`,
		`<script src="{{static "page-attend.js"}}" data-attention="{{static "attention.js"}}"></script>`,
		`<script type="application/json" id="x">{{.}}</script>`,
		`{{/* a page calls it inside its own <script> or <style> */}}<p>`,
		`<input name="q" autocomplete="off"><span data-once="1" style="width:3%"></span>`,
	} {
		require.Empty(t, cspMarkupProblems("templates/x.html", ok, false), ok)
	}
}

// The pages as served say the same: what a handler or a template func writes
// into a page (charts, icons, agent text drawn as HTML) is held too.
func TestCSP_ServedPagesCarryNoInlineScript(t *testing.T) {
	_, mux := newConsole(t)
	pages := 0
	for _, p := range consoleGETRoutes(t) {
		if strings.Contains(p, "{") && !strings.HasSuffix(p, "{$}") {
			continue // an item's page needs an id; the templates' reading covers its markup
		}
		p = strings.TrimSuffix(p, "{$}")
		if p == "/console/events" || p == "/console/logout" || strings.HasPrefix(p, staticPrefix) || p == "/console/sw.js" {
			continue
		}
		rr := getPeek(t, mux, p)
		at := rr.Header().Get("Location")
		if rr.Code == http.StatusFound && strings.HasPrefix(at, settingsPath) || p == retrievalPath && rr.Code == http.StatusSeeOther {
			rr = getPeek(t, mux, at) // a screen that is a section now, or Retrieval's charts on Review
		}
		if rr.Code != http.StatusOK || !strings.HasPrefix(rr.Header().Get("Content-Type"), "text/html") {
			continue
		}
		pages++
		require.Empty(t, cspMarkupProblems(p, rr.Body.String(), true), p)
	}
	require.Greater(t, pages, 25, "the walk reads the console's pages")
	rr := do(mux, httptest.NewRequest(http.MethodGet, "/console/login", nil))
	require.Equal(t, http.StatusOK, rr.Code)
	require.Empty(t, cspMarkupProblems("/console/login", rr.Body.String(), true))
}

// The scripts keep to the policy as well: no eval in any of its forms, no
// <style> or <script> element built with text, no inline handler written
// into markup.
func TestCSP_ScriptsUseNothingThePolicyRefuses(t *testing.T) {
	find := func(src string) []string {
		var out []string
		for _, re := range []struct{ re, what string }{
			{`\beval\s*\(`, "eval"},
			{`\bnew\s+Function\b`, "new Function"},
			{`\bset(Timeout|Interval)\s*\(\s*['"` + "`" + `]`, "a timer handed a string"},
			{`createElement\(\s*['"]style['"]`, "a <style> element (build rules with a constructed sheet, as sky.js does)"},
			{`<style[\s>]`, "a <style> block in markup"},
			{`<script[\s>]`, "a <script> in markup"},
			{`javascript:`, "a javascript: URL"},
			{`<[a-zA-Z][^<>]*\son[a-z]+\s*=\s*\\?["']`, "an inline event handler in markup"},
			{`new\s+(Shared)?Worker\b`, "a worker other than the service worker"},
			{`\b(blob|filesystem):`, "a blob: or filesystem: URL written out"},
		} {
			if m := regexp.MustCompile(re.re).FindString(src); m != "" {
				out = append(out, re.what+": "+m)
			}
		}
		return out
	}
	names := []string{"sw.js"}
	for name := range staticFiles {
		if strings.HasSuffix(name, ".js") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	require.Greater(t, len(names), 40)
	for _, name := range names {
		src, err := os.ReadFile("static/" + name)
		require.NoError(t, err)
		require.Empty(t, find(string(src)), "static/%s", name)
	}
	for _, c := range []string{`eval("x")`, `new Function("x")`, `setTimeout("go()", 5)`, `document.createElement('style')`,
		`el.innerHTML = '<style>a{}</style>'`, `a.href = 'javascript:void 0'`, `h += '<a onclick="go()">'`, `new Worker('/x.js')`} {
		require.NotEmpty(t, find(c), c)
	}
	require.Empty(t, find(`setTimeout(function () { go(); }, 5); el.style.setProperty('--x', '1'); var once = "x"; s.onerror = function () {};`))
}

// The enforced part forbids only what the console has none of, in its
// templates and in the Go that writes markup: so enforcing it breaks nothing.
func TestCSP_EnforcedPartForbidsOnlyWhatIsAbsent(t *testing.T) {
	absent := regexp.MustCompile(`(?i)<(base|object|embed|iframe|frame|applet)\b`)
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		require.NoError(t, err)
		// Comments talk about markup; they write none.
		src := regexp.MustCompile(`(?m)^\s*//.*$`).ReplaceAllString(string(raw), "")
		require.Empty(t, absent.FindString(src), name)
		require.NotContains(t, src, "<script", "%s: Go writes no script tag; a page links a file (csp_pages.go)", name)
		require.NotContains(t, src, "<style", name)
	}
	for _, name := range []string{"sw.js"} {
		src, err := os.ReadFile("static/" + name)
		require.NoError(t, err)
		require.Empty(t, absent.FindString(string(src)), name)
	}
	for name := range staticFiles {
		if strings.HasSuffix(name, ".js") {
			src, err := os.ReadFile("static/" + name)
			require.NoError(t, err)
			require.Empty(t, absent.FindString(string(src)), name)
		}
	}
}

// The page scripts: each is linked by a template (no dead file), each link
// names a file, and a file holds no template syntax, which nothing would
// run for it.
func TestCSP_PageScripts(t *testing.T) {
	linked := map[string]bool{}
	entries, err := templateFS.ReadDir("templates")
	require.NoError(t, err)
	link := regexp.MustCompile(`\{\{static "(page-[^"]+)"\}\}`)
	for _, e := range entries {
		src, err := templateFS.ReadFile("templates/" + e.Name())
		require.NoError(t, err)
		for _, m := range link.FindAllStringSubmatch(string(src), -1) {
			require.Contains(t, staticFiles, m[1], "%s links a page script that is no file", e.Name())
			linked[m[1]] = true
		}
	}
	files, err := filepath.Glob("static/page-*.js")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		name := filepath.Base(f)
		require.True(t, linked[name], "%s: no template links it", name)
		require.Contains(t, staticFiles, name)
		require.Equal(t, jsType, staticFiles[name].contentType)
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		require.Equal(t, string(src), string(staticFiles[name].body), "%s: the embedded bytes", name)
		require.NotContains(t, string(src), "{{", "%s: a file is served as it is; a value comes in a data- attribute", name)
	}
	require.Len(t, pageScripts(), len(files))

	// The values the two data-carrying scripts read are markup, not code.
	_, mux := newConsole(t)
	page := getHTMLBody(t, mux, "/console/")
	require.Contains(t, page, `<script src="`+staticLink(t, "page-attend.js")+`" data-attention="`+staticLink(t, "attention.js")+`"></script>`)
	require.Contains(t, page, `<script src="`+staticLink(t, "page-head.js")+`"></script>`+"\n")
	require.Less(t, strings.Index(page, staticLink(t, "page-head.js")), strings.Index(page, "<body"), "the first-paint script stays in the head, ahead of the body")
	require.Less(t, strings.Index(page, staticLink(t, "page-arrived.js")), strings.Index(page, staticLink(t, "build.js")), "the arrival note runs before the scripts that change the page")
}

// No answer names a nonce or differs from the next: a document's HTML is
// used again after it was served (the in-place loads, the live refresh, the
// back-forward cache), so nothing in the policy may belong to one answer.
func TestCSP_ThePolicyIsTheSameOnEveryAnswer(t *testing.T) {
	_, mux := newConsole(t)
	first, second := getPeek(t, mux, "/console/"), getPeek(t, mux, "/console/")
	require.Equal(t, first.Header().Get("Content-Security-Policy-Report-Only"), second.Header().Get("Content-Security-Policy-Report-Only"))
	require.NotContains(t, cspReportOnlyValue, "nonce-")
	require.NotContains(t, cspReportOnlyValue, "sha256-")
	require.NotContains(t, first.Body.String(), "nonce=")
}
