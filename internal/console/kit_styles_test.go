package console

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// consoleCSS is what the stylesheet guards read: every stylesheet the console
// serves, as one text in load order (consoleStyles). The core alone is
// coreCSS; a guard that read only it would not see a rule in a screen's file.
var consoleCSS = consoleStyles()

// kitLayers is the cascade's order, as every stylesheet states it.
const kitLayers = "@layer tokens, legacy, kit, screen;"

// kitTopItem is one item at the top level of a stylesheet: a statement
// ("@layer a, b;") or a block, named by its prelude.
type kitTopItem struct {
	prelude, body string
	line          int
}

// kitTopLevel reads a stylesheet's top level: comments dropped, each block
// with its prelude and its body.
func kitTopLevel(t *testing.T, css string) []kitTopItem {
	t.Helper()
	var items []kitTopItem
	line, depth, start, bodyStart := 1, 0, 0, 0
	var prelude string
	for i := 0; i < len(css); i++ {
		switch c := css[i]; {
		case c == '\n':
			line++
		case c == '/' && i+1 < len(css) && css[i+1] == '*':
			end := strings.Index(css[i+2:], "*/")
			require.GreaterOrEqual(t, end, 0, "an open comment at line %d", line)
			line += strings.Count(css[i:i+2+end+2], "\n")
			if depth == 0 {
				// A comment between two items belongs to neither.
				css = css[:i] + strings.Repeat(" ", end+4) + css[i+end+4:]
			}
			i += end + 3
		case c == '"':
			end := strings.IndexByte(css[i+1:], '"')
			require.GreaterOrEqual(t, end, 0, "an open string at line %d", line)
			i += end + 1
		case c == ';' && depth == 0:
			items = append(items, kitTopItem{prelude: strings.TrimSpace(css[start:i]), line: line})
			start = i + 1
		case c == '{':
			if depth == 0 {
				prelude, bodyStart = strings.TrimSpace(css[start:i]), i+1
			}
			depth++
		case c == '}':
			depth--
			require.GreaterOrEqual(t, depth, 0, "a stray } at line %d", line)
			if depth == 0 {
				items = append(items, kitTopItem{prelude: prelude, body: css[bodyStart:i], line: line})
				start = i + 1
			}
		}
	}
	require.Zero(t, depth, "the stylesheet's blocks close")
	require.Empty(t, strings.TrimSpace(css[start:]), "nothing trails the last block")
	return items
}

// kitUnlayered names what stands outside the layers in css: every top-level
// item that is neither a layer block, the layers' order, nor one of the three
// at-rules layers do not order.
func kitUnlayered(t *testing.T, css string) []string {
	t.Helper()
	var out []string
	for _, it := range kitTopLevel(t, css) {
		word, _, _ := strings.Cut(it.prelude, " ")
		switch {
		case it.prelude+";" == kitLayers:
		case word == "@layer" && slices.Contains([]string{"tokens", "legacy", "kit", "screen"}, strings.TrimPrefix(it.prelude, "@layer ")):
		case word == "@font-face", word == "@property", word == "@view-transition":
		default:
			out = append(out, fmt.Sprintf("line %d: %s", it.line, it.prelude))
		}
	}
	return out
}

// Every rule of every stylesheet stands in one of the four layers. A rule
// outside them would beat all four whatever its selector weighs, which is
// the fight the layers end. @font-face, @property and @view-transition are
// not ordered by layers and stand outside the blocks: inside one, a browser
// may not take @view-transition at all.
func TestStyles_EveryRuleStandsInALayer(t *testing.T) {
	names := stylesheetNames(staticFiles)
	require.Equal(t, coreStylesheet, names[0], "the core loads first")
	require.Greater(t, len(names), 1, "the screens have stylesheets of their own")
	for _, name := range names {
		css := string(staticFiles[name].body)
		require.Equal(t, 1, strings.Count(css, kitLayers), "%s states the layers' order, once", name)
		first := kitTopLevel(t, css)[0]
		require.Equal(t, kitLayers, first.prelude+";", "%s: the order comes before any rule", name)
		require.Empty(t, kitUnlayered(t, css), "%s: these stand outside every layer", name)
		require.NotContains(t, css, "revert-layer", name)
	}

	// The guard sees a fault: a rule appended outside the layers, and a
	// layer nobody declared.
	planted := string(staticFiles["screen-now.css"].body) + "\n.now-planted { color: red; }\n@layer later { .x { color: red; } }\n"
	got := kitUnlayered(t, planted)
	require.Len(t, got, 2)
	require.Contains(t, got[0], ".now-planted")
	require.Contains(t, got[1], "@layer later")
}

// The three at-rules that stand outside the layers are the core's alone: a
// screen's file registers no property and declares no typeface.
func TestStyles_OnlyTheCoreDeclaresFacesAndProperties(t *testing.T) {
	for _, name := range stylesheetNames(staticFiles)[1:] {
		for _, it := range kitTopLevel(t, string(staticFiles[name].body)) {
			require.Truef(t, strings.HasPrefix(it.prelude, "@layer"), "%s line %d: %s belongs in %s", name, it.line, it.prelude, coreStylesheet)
		}
	}
}

// !important turns the layers' order round: legacy's beats the kit's and a
// screen's. So it stays where it was, in the legacy layer, and the count of
// declarations that carry it only goes down.
func TestStyles_ImportantStaysInTheLegacyLayer(t *testing.T) {
	const ceiling = 17 // declarations with !important, all in @layer legacy
	total := 0
	for _, name := range stylesheetNames(staticFiles) {
		for _, it := range kitTopLevel(t, string(staticFiles[name].body)) {
			n := strings.Count(regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(it.body, ""), "!important")
			if n == 0 {
				continue
			}
			require.Equal(t, "@layer legacy", it.prelude, "%s line %d: !important outside the legacy layer loses to (or beats) rules it did not before", name, it.line)
			total += n
		}
	}
	require.LessOrEqual(t, total, ceiling, "a new !important: the layers make it unnecessary (a kit or screen rule already wins)")
	require.Equal(t, ceiling, total, "fewer !important than the ceiling: lower it")
}

// The stylesheet guards read every file. consoleCSS is each stylesheet's
// whole text, the core first, and a rule that is only in a screen's file is
// among the rules the motion, type, color and theme tests walk.
func TestStyles_TheGuardsReadEveryStylesheet(t *testing.T) {
	css := string(consoleCSS)
	at := 0
	for _, name := range stylesheetNames(staticFiles) {
		i := strings.Index(css[at:], string(staticFiles[name].body))
		require.GreaterOrEqual(t, i, 0, "%s is part of the text the guards read, after the files before it", name)
		at += i + len(staticFiles[name].body)
	}
	src, err := os.ReadFile("static/screen-now.css")
	require.NoError(t, err)
	require.Contains(t, string(src), ".now-loose-list", "a rule the core no longer has")
	require.NotContains(t, string(coreCSS), ".now-loose-list")
	var seen bool
	for _, r := range cssRules(t) {
		seen = seen || strings.Contains(r.selector, ".now-loose-list")
	}
	require.True(t, seen, "cssRules walks a screen's rules")
	var counted bool
	for _, d := range budgetDecls(t) {
		counted = counted || strings.Contains(d.selector, ".now-loose-list")
	}
	require.True(t, counted, "budgetDecls walks a screen's rules")

	// No file under static/ is a stylesheet the set does not serve: a file
	// nobody embedded would be read by no guard and linked by no page.
	onDisk := 0
	for name := range budgetStaticFiles(t) {
		if strings.HasSuffix(name, ".css") {
			onDisk++
			require.Contains(t, staticFiles, name, "static/%s is not embedded (kit_styles.go embeds screen-*.css)", name)
		}
	}
	require.Equal(t, len(stylesheetNames(staticFiles)), onDisk)
}

// kitStyleLinks is the stylesheets html links in its head, by file name.
func kitStyleLinks(html string) []string {
	head, _, _ := strings.Cut(html, "</head>")
	var out []string
	for _, m := range regexp.MustCompile(`<link rel="stylesheet" href="/console/static/([^"?]+)\?v=[0-9a-f]{64}">`).FindAllStringSubmatch(head, -1) {
		out = append(out, m[1])
	}
	return out
}

// A screen's stylesheet is linked by the templates that draw the screen, in
// the "styles" block, after the core; no other page loads it; and every
// screen's file is linked by a template. The pages that are Settings sections
// have the frame's file before their own (settings_frame_shared.html).
func TestStyles_APageLoadsTheCoreAndItsOwnScreen(t *testing.T) {
	linked := map[string][]string{}
	entries, err := templateFS.ReadDir("templates")
	require.NoError(t, err)
	foldStyle := regexp.MustCompile(`<link rel="stylesheet" href="\{\{static "(screen-[a-z-]+\.css)"\}\}">\{\{template "[a-z-]+-fold" \.\}\}`)
	define := regexp.MustCompile(`(?m)^\{\{define "(?:settings-frame-)?styles"\}\}(?:\{\{template "settings-frame-styles"\}\})?<link rel="stylesheet" href="\{\{static "(screen-[a-z-]+\.css)"\}\}">\{\{end\}\}$`)
	for _, e := range entries {
		src, err := templateFS.ReadFile("templates/" + e.Name())
		require.NoError(t, err)
		if !strings.Contains(string(src), "screen-") {
			continue
		}
		m := define.FindAllStringSubmatch(string(src), -1)
		require.Len(t, m, 1, "%s links its screen's stylesheet in one styles block, through the static func", e.Name())
		require.Contains(t, staticFiles, m[0][1], e.Name())
		linked[m[0][1]] = append(linked[m[0][1]], e.Name())
		// A fold's stylesheet is linked where the fold is drawn, so it loads
		// only when the fold is open: Retrieval's charts, under Review's
		// ledger (templates/gardener.html, plan:console-next S6).
		for _, fold := range foldStyle.FindAllStringSubmatch(string(src), -1) {
			require.Contains(t, staticFiles, fold[1], e.Name())
			linked[fold[1]] = append(linked[fold[1]], e.Name())
		}
	}
	for _, name := range stylesheetNames(staticFiles)[1:] {
		if strings.HasPrefix(name, "screen-") {
			require.NotEmpty(t, linked[name], "%s is linked by no template: delete it or link it", name)
		}
	}

	_, mux := newConsole(t)
	require.Equal(t, []string{coreStylesheet, "screen-work.css"}, kitStyleLinks(getPage(t, mux, "/console/tasks")), "Tasks loads the core and the work screens' rules")
	require.Equal(t, []string{coreStylesheet, "screen-now.css"}, kitStyleLinks(getPage(t, mux, "/console/now")))
	require.Equal(t, []string{coreStylesheet, "screen-settings-frame.css", "screen-settings.css"}, kitStyleLinks(getPage(t, mux, "/console/settings")))
	require.Equal(t, []string{coreStylesheet, "screen-settings-frame.css", "screen-system.css"}, kitStyleLinks(getPage(t, mux, "/console/settings?s=system")),
		"a section loads the frame's rules and its own, never another section's")

	// The answer to the console's own fetch (the patch layout) carries the
	// screen's link and not the core's: navigation.js adds what the open
	// document lacks before it draws the view.
	req := httptest.NewRequest(http.MethodGet, "/console/now", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set(partialHeader, "1")
	rr := do(mux, req)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, []string{"screen-now.css"}, kitStyleLinks(rr.Body.String()))

	nav := string(staticFiles["navigation.js"].body)
	patch := lvBetween(t, nav, "  function patchPage(doc, source, build) {", "\n  }\n")
	require.Contains(t, patch, "adoptStyles(doc);", "an in-place load adds the stylesheets the answer links")
	require.Less(t, strings.Index(patch, "adoptStyles(doc);"), strings.Index(patch, "morphNode(currentMain, freshMain)"), "before the view is drawn")
}

// A rule in a screen's file reaches only that screen: no page that does not
// link the file draws everything one of its selectors asks for. What :not()
// names is asked away, not asked for, so ".vitals:not(.dy-tiles)" is a rule of
// every page with vitals, and never the Diary's.
func TestStyles_AScreensRulesAreOnNoOtherPage(t *testing.T) {
	word := regexp.MustCompile(`[A-Za-z][\w-]*`)
	pages := map[string]map[string]bool{} // the templates of whole pages, by the words in each
	source := map[string]string{}
	entries, err := templateFS.ReadDir("templates")
	require.NoError(t, err)
	for _, e := range entries {
		src, err := templateFS.ReadFile("templates/" + e.Name())
		require.NoError(t, err)
		if !strings.Contains(string(src), `{{define "content"}}`) {
			continue
		}
		words := map[string]bool{}
		for _, w := range word.FindAllString(string(src), -1) {
			words[w] = true
		}
		pages[e.Name()], source[e.Name()] = words, strings.ReplaceAll(string(src), `{{template "settings-frame-styles"}}`, "screen-settings-frame.css")
	}
	require.Greater(t, len(pages), 20)

	comment, not := regexp.MustCompile(`(?s)/\*.*?\*/`), regexp.MustCompile(`:not\([^()]*\)`)
	prelude, class := regexp.MustCompile(`([^{};]*)\{`), regexp.MustCompile(`\.([A-Za-z][\w-]*)`)
	reached := func(name, css string) []string {
		var out []string
		for _, m := range prelude.FindAllStringSubmatch(comment.ReplaceAllString(css, ""), -1) {
			selector := strings.Join(strings.Fields(m[1]), " ")
			if selector == "" || strings.HasPrefix(selector, "@") {
				continue
			}
			for _, one := range strings.Split(not.ReplaceAllString(selector, ""), ",") {
				asked := class.FindAllStringSubmatch(one, -1)
				if len(asked) == 0 {
					continue // a keyframe's step, or a bare element inside a media block
				}
				for page, words := range pages {
					all := !strings.Contains(source[page], name)
					for _, c := range asked {
						all = all && words[c[1]]
					}
					if all {
						out = append(out, fmt.Sprintf("%s: %s (%s)", page, selector, name))
					}
				}
			}
		}
		slices.Sort(out)
		return out
	}
	for name := range staticFiles {
		if strings.HasPrefix(name, "screen-") && strings.HasSuffix(name, ".css") {
			require.Empty(t, reached(name, string(staticFiles[name].body)), "these pages need the rule and do not link its file: it belongs to the core")
		}
	}
	// The reading itself: the rule that slipped through once is caught.
	require.NotEmpty(t, reached("screen-diary.css", ".ov2-vitals:not(.dy-tiles) .ov2-vital { padding: 0; }"))
	require.Empty(t, reached("screen-diary.css", ".dy-tiles .ov2-vital { padding: 0; }"))
}

// A screen's file holds only what that screen draws: keyframes it defines
// are played by its own rules, and every animation it plays is defined in it
// or in the core.
func TestStyles_AScreensKeyframesAreItsOwn(t *testing.T) {
	keyframes := regexp.MustCompile(`@keyframes ([A-Za-z0-9_-]+)`)
	defined := func(css string) map[string]bool {
		out := map[string]bool{}
		for _, m := range keyframes.FindAllStringSubmatch(css, -1) {
			out[m[1]] = true
		}
		return out
	}
	core, any := defined(string(coreCSS)), defined(string(consoleCSS))
	uses := regexp.MustCompile(`animation(?:-name)?\s*:\s*([^;}]+)`)
	word := regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_-]*`)
	for _, name := range stylesheetNames(staticFiles)[1:] {
		css := string(staticFiles[name].body)
		own := defined(css)
		for k := range own {
			require.False(t, core[k], "%s and the core both define @keyframes %s", name, k)
			for _, m := range uses.FindAllStringSubmatch(string(coreCSS), -1) {
				require.NotContains(t, word.FindAllString(m[1], -1), k, "the core plays %s, which only %s defines", k, name)
			}
		}
		for _, m := range uses.FindAllStringSubmatch(css, -1) {
			for _, w := range word.FindAllString(m[1], -1) {
				// A word some stylesheet defines as keyframes is an animation's
				// name: this file or the core must be the one that defines it.
				if any[w] {
					require.True(t, own[w] || core[w], "%s plays %s, which another screen's file defines", name, w)
				}
			}
		}
	}
}

// Every page is as wide as every other, so its title stands at the same left
// edge: only the token says how wide, and no screen sets its own.
func TestStyles_OnePageWidth(t *testing.T) {
	css := string(consoleCSS)
	require.Equal(t, 1, strings.Count(css, "--content-max:"), "the page's width is one token, set once")
	require.Equal(t, 1, strings.Count(css, "var(--content-max)"), "and only .main reads it")
}
