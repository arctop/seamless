package console

import (
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// An icon is an <svg> that uses its glyph from the sprite: it carries no
// path and no drawing attribute, and names the sprite by its short version.
func TestIcon_UsesTheSprite(t *testing.T) {
	got := string(icon("lock"))
	require.Equal(t, `<svg class="ico ico-lock" aria-hidden="true"><use href="`+iconHref+`#lock"/></svg>`, got)
	require.Regexp(t, `^/console/static/icons\.svg\?v=[0-9a-f]{12}$`, iconHref)
	require.True(t, strings.HasPrefix(staticFiles[iconSpriteName].version, strings.TrimPrefix(iconHref, "/console/static/icons.svg?v=")), "the short version is the head of the file's own")
	require.Empty(t, icon("no-such-glyph"), "an unknown name draws nothing")
	require.Less(t, len(got), 130, "an icon costs less than the smallest glyph's paths did with their attributes")
}

// The sprite is served like every static file: kept for good under the
// address the icons name, revalidated under any other.
func TestIcon_TheSpriteIsKeptForGood(t *testing.T) {
	_, mux := newConsole(t)
	rr := staticGET(mux, iconHref, "")
	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, "image/svg+xml", rr.Header().Get("Content-Type"))
	require.Equal(t, immutableCC, rr.Header().Get("Cache-Control"), "the short version names the file's bytes")
	require.Equal(t, immutableCC, staticGET(mux, staticLink(t, iconSpriteName), "").Header().Get("Cache-Control"), "and so does the whole one")
	for _, other := range []string{"", "?v=000000000000", "?v=" + staticFiles[iconSpriteName].version[:11], "?v=" + staticFiles[iconSpriteName].version[:13]} {
		require.Equal(t, "no-cache", staticGET(mux, "/console/static/icons.svg"+other, "").Header().Get("Cache-Control"), "icons.svg%s is checked before each use", other)
	}
	// A tab that outlived an update names the old sprite: it is answered the
	// current one, so every glyph both builds have still draws.
	stale := staticGET(mux, "/console/static/icons.svg?v=0123456789ab", "")
	require.Equal(t, http.StatusOK, stale.Code)
	require.Equal(t, string(iconSprite), stale.Body.String())
}

// The sprite's symbols: one per glyph, each 24x24 and named, with nothing a
// symbol must not carry (a script, a style, a link out, an id of its own
// inside), and none of the drawing attributes: those are the .ico rule's.
func TestIcon_TheSpriteHoldsOnlyGlyphs(t *testing.T) {
	require.Greater(t, len(lucidePaths), 100)
	for name, paths := range lucidePaths {
		for _, bad := range []string{"<script", "<style", "href", "http", " id=", "stroke=", "fill=", "style=", "class=", "on"} {
			if bad == "on" {
				require.NotRegexp(t, `\son[a-z]+=`, paths, name)
				continue
			}
			// A filled dot keeps its own fill, in the icon's color.
			require.NotContains(t, strings.ReplaceAll(paths, ` fill="currentColor"`, ""), bad, "symbol %s", name)
		}
		require.Regexp(t, `^(<(path|circle|line|rect|polyline|polygon|ellipse) [^<>]*/>)+$`, paths, "symbol %s is plain shapes", name)
	}
	require.Panics(t, func() { readSprite([]byte("<svg xmlns=\"http://www.w3.org/2000/svg\">\n<g/>\n</svg>\n")) }, "a line that is no symbol stops the start")
	twice := "<svg xmlns=\"http://www.w3.org/2000/svg\">\n" + strings.Repeat("<symbol id=\"a\" viewBox=\"0 0 24 24\"><path d=\"M0 0\"/></symbol>\n", 2) + "</svg>\n"
	require.Panics(t, func() { readSprite([]byte(twice)) }, "two symbols of one name stop the start")
}

// Every icon a template names is a glyph of the sprite: icon draws nothing
// for a name it does not know, so a typo would be a hole in a page.
func TestIcon_EveryNamedGlyphExists(t *testing.T) {
	named := regexp.MustCompile(`\{\{-? ?icon "([^"]+)"`)
	n := 0
	require.NoError(t, fs.WalkDir(templateFS, "templates", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		src, err := fs.ReadFile(templateFS, p)
		if err != nil {
			return err
		}
		for _, m := range named.FindAllStringSubmatch(string(src), -1) {
			n++
			require.Contains(t, lucidePaths, m[1], "%s draws {{icon %q}}", p, m[1])
		}
		return nil
	}))
	require.Greater(t, n, 300)
}

// What a <use> changes. The glyph's shapes are in the sprite's tree, so no
// selector of the page reaches them: no rule may try (it would silently do
// nothing). The stroke every icon used to carry as attributes is one rule
// with no weight in the first layer, so every rule that restyled an icon
// still does.
func TestIcon_NoRuleReachesInsideAnIcon(t *testing.T) {
	inside := regexp.MustCompile(`\.ico(-[a-z0-9-]+)?\b[^,{]*[\s>](path|circle|line|rect|polyline|polygon|ellipse|use|symbol|g)\b`)
	for _, r := range cssRules(t) {
		for _, sel := range strings.Split(r.selector, ",") {
			require.NotRegexp(t, inside, sel, "%q styles the shapes inside an icon, which a <use> hides: style the .ico", r.selector)
		}
	}
	require.Regexp(t, inside, ".fav .ico path", "the guard sees a rule that reaches inside")
	require.Regexp(t, inside, ".ico-star > use", "the guard sees a rule on the use")
	require.NotRegexp(t, inside, ".session-outcome-empty .ico, .session-timeline-empty .ico")

	const rule = ":where(.ico) { fill: none; stroke: currentColor; stroke-width: 1.75; stroke-linecap: round; stroke-linejoin: round; }"
	core := string(coreCSS)
	require.Equal(t, 1, strings.Count(core, rule), "the icons' stroke is one rule")
	var tokens string
	for _, it := range kitTopLevel(t, core) {
		if it.prelude == "@layer tokens" {
			tokens += it.body
		}
	}
	require.Contains(t, tokens, rule, "in the first layer, where every later rule overrides it as it overrode the attributes")
}

// The scripts that draw an icon themselves keep their own markup (the
// Interactions client), and the ones that copy a drawn icon copy the <use>
// with it: none reads a glyph's shapes out of the page.
func TestIcon_NoScriptReadsAGlyphsShapes(t *testing.T) {
	reads := regexp.MustCompile(`\.ico[^'"]*['"]\s*\)\s*\.\s*(innerHTML|querySelector(All)?\(\s*['"](path|circle|line))`)
	for name, f := range staticFiles {
		if f.contentType != jsType {
			continue
		}
		require.NotRegexp(t, reads, string(f.body), "%s reads the shapes inside an icon, which the page no longer holds", name)
	}
}
