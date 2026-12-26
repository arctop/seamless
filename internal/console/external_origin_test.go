package console

import (
	"encoding/json"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The console asks no other origin for anything. A page, its stylesheet, its
// scripts, its typefaces and its icons all come from the daemon that drew it,
// so the console paints the same with no network, and opening it tells no
// third party that it was opened.
//
// TestConsoleRequestsNoOtherOrigin holds that for the files the console is
// made of: every template and every file under static/. It reads bytes, not
// syntax, so a comment counts too, and nothing hides behind a construct the
// test would parse one way and a browser another. The rules:
//
//   - A URL of another origin is one with a scheme a browser fetches over the
//     network (http, https, ws, wss, ftp), or a protocol-relative //host/path
//     written in a string, in url() or as an attribute. Outside the three
//     places below it fails, whatever would fetch it: a stylesheet's @import
//     or url(), a src, a <link href>, a form's action, a ping, a meta
//     refresh, a fetch, an EventSource, a WebSocket, a beacon, a worker's
//     importScripts.
//   - A link the owner clicks is not a request the page makes. The href of
//     an <a> may name a site in originLinkedSites; another site fails until
//     it is listed there, so where the console sends the owner is a decision.
//     The click carries no Referer (security.go), and no hover loads such a
//     link ahead of the click: the speculation rules must keep every rule to
//     this origin's own paths, which the test holds too.
//   - An XML namespace is a name, never fetched. One of originNamespaces may
//     stand as an xmlns attribute's value, as a script's own variable or as
//     the namespace argument of a DOM call, and nowhere else.
//   - A URL a person only reads (the license notice's address) is listed in
//     originShownText, one at a time, with its reason.
//
// What it cannot see: a URL a script puts together from parts, and markup
// that comes from stored data instead of these files. The HTML rendered from
// an agent's markdown is held by internal/markdown's own tests instead
// (image_test.go: no <img>, and nothing that loads without a click).

// originLinkedSites are the sites an anchor may send the owner to: the
// documentation site.
var originLinkedSites = []string{"thereisnospoon.org"}

// originNamespaces are the XML namespaces the console's markup and scripts
// name.
var originNamespaces = []string{
	"http://www.w3.org/2000/svg",
	"http://www.w3.org/1999/xlink",
	"http://www.w3.org/1999/xhtml",
	"http://www.w3.org/XML/1998/namespace",
}

// originShownText lists the URLs a file only shows to a person, each with
// the reason nothing fetches it.
var originShownText = []struct{ file, url, why string }{
	{"static/fonts/OFL-NOTICE.txt", "https://openfontlicense.org", "where the typefaces' license is published; the notice is served as text/plain and nothing follows it"},
}

var (
	// originURLRe finds a URL with a network scheme. The slashes may be
	// escaped, as JSON and a script's string may write them.
	originURLRe = regexp.MustCompile(`(?i)(?:https?|wss?|ftp):(?:\\?/){2}[^\s"'<>()\x60\\]*`)
	// originBareRe finds a protocol-relative URL where one is written: at
	// the start of a string, inside url(), or as an unquoted attribute.
	originBareRe = regexp.MustCompile(`(?:["'\x60=]|url\(\s*["']?)//[A-Za-z0-9\[]`)
	// originAnchorRe finds an <a> whose href is a URL with a network
	// scheme: group 1 is the URL.
	originAnchorRe = regexp.MustCompile(`(?is)<a\s[^<>]*?\bhref\s*=\s*["']((?:https?|wss?|ftp)://[^"'\s<>]*)["'][^<>]*>`)
	// originNamespaceAtRe matches the text that leads up to a namespace in
	// a place where it is only a name, the opening quote included.
	originNamespaceAtRe = regexp.MustCompile(`(?:\bxmlns(?::[A-Za-z][\w.-]*)?\s*=\s*|\b(?:var|let|const)\s+[A-Za-z_$][\w$]*\s*=\s*|\b(?:createElementNS|setAttributeNS|getAttributeNS|hasAttributeNS|removeAttributeNS|createDocument)\(\s*)["']$`)
	// originSpeculationRe finds a speculation rules block: group 1 is its
	// JSON.
	originSpeculationRe = regexp.MustCompile(`(?is)<script\b[^>]*\btype\s*=\s*["']?speculationrules["']?[^>]*>(.*?)</script>`)
)

// originFiles returns the files the console is made of, by their path under
// internal/console: every template the binary embeds and every file under
// static/. A typeface is binary and holds nothing a browser follows, so it is
// checked by its signature and left out of the reading.
func originFiles(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, fs.WalkDir(templateFS, "templates", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(templateFS, p)
		if err != nil {
			return err
		}
		out[p] = string(b)
		return nil
	}))
	require.NoError(t, filepath.WalkDir("static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(p)
		switch path.Ext(name) {
		case ".woff2":
			require.True(t, strings.HasPrefix(string(b), "wOF2"), "%s is not a WOFF2 file", name)
			return nil
		case ".css", ".js", ".svg", ".txt":
		default:
			t.Errorf("%s: a new kind of static file. Say in originFiles whether a browser reads it.", name)
		}
		out[name] = string(b)
		return nil
	}))
	return out
}

// originFindings returns everything in src that could make a browser contact
// another origin, one "name:line: why: the line" each.
func originFindings(name, src string) []string {
	var out []string
	add := func(off int, why string) {
		line := 1 + strings.Count(src[:off], "\n")
		from := strings.LastIndexByte(src[:off], '\n') + 1
		to := len(src)
		if i := strings.IndexByte(src[off:], '\n'); i >= 0 {
			to = off + i
		}
		text := strings.TrimSpace(src[from:to])
		if len(text) > 200 {
			text = text[:200] + "..."
		}
		out = append(out, name+":"+strconv.Itoa(line)+": "+why+": "+text)
	}
	anchors := map[int]bool{} // where an <a>'s href value starts
	for _, m := range originAnchorRe.FindAllStringSubmatchIndex(src, -1) {
		anchors[m[2]] = true
	}
	for _, m := range originURLRe.FindAllStringIndex(src, -1) {
		raw := src[m[0]:m[1]]
		shown := strings.TrimRight(raw, ".,;:!?")
		switch {
		case originNamespaceAt(src, m[0], m[1]):
		case anchors[m[0]]:
			if u, err := url.Parse(raw); err != nil || !slices.Contains(originLinkedSites, u.Hostname()) {
				add(m[0], "a link to a site the console does not link to (originLinkedSites)")
			}
		case slices.ContainsFunc(originShownText, func(s struct{ file, url, why string }) bool {
			return s.file == name && s.url == shown
		}):
		default:
			add(m[0], "a URL of another origin")
		}
	}
	for _, m := range originBareRe.FindAllStringIndex(src, -1) {
		add(m[0], "a protocol-relative URL")
	}
	for _, m := range originSpeculationRe.FindAllStringSubmatchIndex(src, -1) {
		for _, why := range originSpeculationFindings(src[m[2]:m[3]]) {
			add(m[2], why)
		}
	}
	return out
}

// originNamespaceAt reports whether src[start:end] is an XML namespace in a
// place where it is only a name: quoted whole, and led up to by an xmlns
// attribute, a variable of its own or a DOM call's namespace argument.
func originNamespaceAt(src string, start, end int) bool {
	if !slices.Contains(originNamespaces, src[start:end]) || start == 0 || end >= len(src) {
		return false
	}
	if q := src[end]; (q != '"' && q != '\'') || src[start-1] != q {
		return false
	}
	return originNamespaceAtRe.MatchString(src[max(0, start-160):start])
}

// originSpeculationFindings returns what in a speculation rules block could
// load a page of another origin before the owner clicks. A rule that lists
// URLs lists this origin's paths; a rule that matches the document's links
// is narrowed by an href_matches of this origin's paths, alone or inside an
// "and". Anything else matches a link to another site too, and a hover
// would fetch it.
func originSpeculationFindings(rules string) []string {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rules), &doc); err != nil {
		return []string{"speculation rules that are not plain JSON, so this test cannot read them"}
	}
	var out []string
	for _, action := range slices.Sorted(maps.Keys(doc)) {
		var list []struct {
			Source string          `json:"source"`
			URLs   []string        `json:"urls"`
			Where  json.RawMessage `json:"where"`
		}
		if err := json.Unmarshal(doc[action], &list); err != nil {
			continue // not a list of rules: a tag or another setting
		}
		for _, r := range list {
			for _, u := range r.URLs {
				if !originLocalPath(u) {
					out = append(out, "a speculation rule ("+action+") that lists "+strconv.Quote(u)+", which is not a path of this origin")
				}
			}
			if len(r.URLs) > 0 && len(r.Where) == 0 {
				continue
			}
			if !originWhereIsLocal(r.Where) {
				out = append(out, "a speculation rule ("+action+") over the document's links with no href_matches of this origin's paths: it would load a link to another site on hover")
			}
		}
	}
	return out
}

// originWhereIsLocal reports whether a document rule's condition can match
// only links to this origin: it is an href_matches of local paths, or an
// "and" with such a clause.
func originWhereIsLocal(where json.RawMessage) bool {
	var w struct {
		And         []json.RawMessage `json:"and"`
		HrefMatches json.RawMessage   `json:"href_matches"`
	}
	if len(where) == 0 || json.Unmarshal(where, &w) != nil {
		return false
	}
	if len(w.HrefMatches) > 0 {
		var one string
		if json.Unmarshal(w.HrefMatches, &one) == nil {
			return originLocalPath(one)
		}
		var many []string
		if json.Unmarshal(w.HrefMatches, &many) != nil || len(many) == 0 {
			return false
		}
		return !slices.ContainsFunc(many, func(p string) bool { return !originLocalPath(p) })
	}
	return slices.ContainsFunc(w.And, originWhereIsLocal)
}

// originLocalPath reports whether p is a path of the page's own origin: it
// starts with one slash.
func originLocalPath(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.HasPrefix(p, `/\`)
}

func TestConsoleRequestsNoOtherOrigin(t *testing.T) {
	t.Run("templates and static files", func(t *testing.T) {
		files := originFiles(t)
		// The walk reads what the binary serves: the layout, the
		// stylesheet, the worker, and every file of the static set.
		for _, name := range []string{"templates/layout.html", "templates/login.html", "static/console.css", "static/sw.js"} {
			require.Contains(t, files, name)
		}
		for name := range staticFiles {
			if path.Ext(name) != ".woff2" {
				require.Contains(t, files, "static/"+name, "the walk reads every static file the console serves")
			}
		}
		var found []string
		for _, name := range slices.Sorted(maps.Keys(files)) {
			found = append(found, originFindings(name, files[name])...)
		}
		require.Empty(t, found, "the console asks no other origin for anything: serve the file from the binary (static.go), or link to it with an <a>. See the rules at the head of this file.\n%s", strings.Join(found, "\n"))
		for _, s := range originShownText {
			require.Contains(t, files[s.file], s.url, "originShownText lists a URL %s no longer shows", s.file)
		}
	})

	// Each way a page reaches another origin, planted in a file of its
	// kind: the reading above must find every one.
	t.Run("it finds every way a page reaches another origin", func(t *testing.T) {
		for _, c := range []struct{ name, file, src string }{
			{"a stylesheet import", "static/x.css", `@import url('https://fonts.googleapis.com/css2?family=Fraunces&display=swap');`},
			{"a protocol-relative import", "static/x.css", `@import "//fonts.example/a.css";`},
			{"a font face on a font host", "static/x.css", `@font-face { font-family: "X"; src: url(https://fonts.gstatic.com/s/x.woff2) format("woff2"); }`},
			{"a protocol-relative background", "static/x.css", `.a { background: url("//img.example/p.png"); }`},
			{"a plain http background", "static/x.css", `.a { background: url( 'http://img.example/p.png' ); }`},
			{"a namespace where a URL is fetched", "static/x.css", `.a { background: url('http://www.w3.org/2000/svg'); }`},
			{"a script", "templates/x.html", `<script src="https://cdn.example/lib.js"></script>`},
			{"a stylesheet link", "templates/x.html", `<link rel="stylesheet" href="https://cdn.example/x.css">`},
			{"a preconnect", "templates/x.html", `<link rel="preconnect" href="https://fonts.gstatic.com" crossorigin>`},
			{"a DNS prefetch", "templates/x.html", `<link rel="dns-prefetch" href="//fonts.gstatic.com">`},
			{"an image", "templates/x.html", `<img src="https://img.example/p.png" alt="">`},
			{"an unquoted protocol-relative image", "templates/x.html", `<img src=//img.example/p.png alt="">`},
			{"an image set", "templates/x.html", `<img srcset="https://img.example/p.png 2x" alt="">`},
			{"a frame", "templates/x.html", `<iframe src="https://example.com/"></iframe>`},
			{"a form that posts elsewhere", "templates/x.html", `<form method="post" action="https://example.com/post">`},
			{"a meta refresh", "templates/x.html", `<meta http-equiv="refresh" content="0; url=https://example.com/">`},
			{"an SVG image by namespace URL", "templates/x.html", `<image href="http://www.w3.org/2000/svg"/>`},
			{"a ping on a link", "templates/x.html", `<a href="https://thereisnospoon.org/docs/" ping="https://t.example/c">Docs</a>`},
			{"a link to a site not listed", "templates/x.html", `<a href="https://example.com/">Elsewhere</a>`},
			{"a link to a lookalike host", "templates/x.html", `<a href="https://thereisnospoon.org.example.com/">Docs</a>`},
			{"a link with the site as user name", "templates/x.html", `<a href="https://thereisnospoon.org@example.com/">Docs</a>`},
			{"a fetch", "static/x.js", `fetch('https://api.example/v1', { mode: 'cors' });`},
			{"an event stream", "static/x.js", `var es = new EventSource("https://events.example/stream");`},
			{"a web socket", "static/x.js", `var ws = new WebSocket('wss://ws.example/');`},
			{"a beacon with escaped slashes", "static/x.js", `navigator.sendBeacon("https:\/\/t.example\/b", data);`},
			{"a worker import", "static/x.js", `importScripts('https://cdn.example/sw-lib.js');`},
			{"a protocol-relative template string", "static/x.js", "var u = `//cdn.example/x.js`;"},
			{"a URL in a comment", "static/x.js", `/* see https://developer.example/docs */`},
			{"a URL in a text file that is not listed", "static/fonts/OTHER.txt", `Licensed under https://license.example/ofl`},
			{"speculation over every link", "templates/x.html", `<script type="speculationrules">{"prefetch":[{"source":"document","eagerness":"moderate"}]}</script>`},
			{"speculation narrowed by a selector alone", "templates/x.html", `<script type="speculationrules">{"prerender":[{"source":"document","where":{"selector_matches":"a.next"}}]}</script>`},
			{"speculation with an or", "templates/x.html", `<script type="speculationrules">{"prefetch":[{"where":{"or":[{"href_matches":"/console/*"},{"selector_matches":"a.ext"}]}}]}</script>`},
			{"speculation that excludes instead of naming", "templates/x.html", `<script type="speculationrules">{"prefetch":[{"where":{"not":{"href_matches":"/console/logout"}}}]}</script>`},
			{"speculation with an href_matches of any host", "templates/x.html", `<script type="speculationrules">{"prefetch":[{"where":{"href_matches":"*"}}]}</script>`},
			{"speculation over a listed URL elsewhere", "templates/x.html", `<script type="speculationrules">{"prefetch":[{"source":"list","urls":["/console/now","/\\example.com/next"]}]}</script>`},
			{"speculation this test cannot read", "templates/x.html", `<script type="speculationrules">{"prefetch":[{{.Rules}}]}</script>`},
		} {
			require.NotEmpty(t, originFindings(c.file, c.src), "%s is not found: %s", c.name, c.src)
		}
	})

	// What makes no request to another origin passes, so the reading stays
	// usable: a link the owner clicks, a namespace, the page's own paths.
	t.Run("it leaves alone what asks no other origin", func(t *testing.T) {
		for _, c := range []struct{ name, file, src string }{
			{"a link to the documentation", "templates/x.html", `<a class="login-brand" href="https://thereisnospoon.org/docs/quickstart/" target="_blank" rel="noopener">Quickstart</a>`},
			{"an SVG's namespace", "static/x.svg", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"></svg>`},
			{"two namespaces", "templates/x.html", `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"></svg>`},
			{"a namespace inside a data URL", "static/x.css", `.a { --glyph: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24'%3E%3C/svg%3E"); }`},
			{"a script's namespace variable", "static/x.js", `var NS = 'http://www.w3.org/2000/svg';`},
			{"a namespace argument", "static/x.js", `var p = document.createElementNS("http://www.w3.org/2000/svg", "path");`},
			{"a placeholder that is no URL", "templates/x.html", `Leave <code>scheme://host:port</code> in <code>server_url</code>.`},
			{"the page's own origin", "static/x.js", `var here = location.protocol + '//' + location.host; // this page's own`},
			{"a fetch of a console path", "static/x.js", `fetch('/console/since?t=' + last, { credentials: 'same-origin' });`},
			{"a typeface from the binary", "static/x.css", `@font-face { font-family: "X"; src: url("/console/static/fonts/x.woff2?v=abc") format("woff2"); }`},
			{"a preload from the binary", "templates/x.html", `<link rel="preload" href="{{static "fonts/x.woff2"}}" as="font" type="font/woff2" crossorigin>`},
			{"a regular expression and a division", "static/x.js", `s = s.replace(/^\/\//, ''); var half = a / b; // halves`},
			{"the license notice", "static/fonts/OFL-NOTICE.txt", `licensed under the SIL Open Font License 1.1 (https://openfontlicense.org) and served`},
			{"speculation over the console's own pages", "templates/x.html", `<script type="speculationrules">{"prefetch":[{"source":"document","where":{"and":[{"href_matches":"/console/*"},{"not":{"href_matches":"/console/events"}}]},"eagerness":"moderate"}]}</script>`},
			{"speculation over listed console pages", "templates/x.html", `<script type="speculationrules">{"prefetch":[{"source":"list","urls":["/console/now"]}],"tag":"console"}</script>`},
		} {
			require.Empty(t, originFindings(c.file, c.src), "%s: %s", c.name, c.src)
		}
	})
}
