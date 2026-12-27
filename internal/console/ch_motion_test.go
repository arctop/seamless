package console

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// chHeadScript is the layout's first inline script: the one that runs before
// first paint.
func chHeadScript(t *testing.T) string {
	t.Helper()
	return lvBetween(t, lvTemplate(t, "layout.html"), "(function(){var d=document.documentElement;", "})();")
}

// The entrance (the page settling in, its numbers counting up) plays once per
// browser tab, on the first page the tab shows (decision D6): html.reveal is
// set only when this tab's sessionStorage has no mark yet, and the mark is
// set first, so a tab whose storage refuses never plays it rather than
// playing it on every page. Every animation of it hangs off html.reveal, the
// count-up included, and reduced motion still stills it.
func TestChEntrancePlaysOncePerTab(t *testing.T) {
	head := chHeadScript(t)
	require.Contains(t, head, "d.classList.add('js');")
	require.Contains(t, head, "try{if(!sessionStorage.getItem('seamless-arrived')){sessionStorage.setItem('seamless-arrived','1');d.classList.add('reveal');}}catch(e){}")
	require.Equal(t, 1, strings.Count(lvTemplate(t, "layout.html"), "'reveal'"), "the head script alone sets it")
	// The theme, sidebar and sky still apply before paint, after it.
	require.Contains(t, head, "if(localStorage.getItem('seamless-sky')==='folded')d.setAttribute('data-sky','folded');")

	shell := string(shellJS)
	require.Contains(t, shell, "if (root.classList.contains('reveal')) countUp();", "the count-up plays with the entrance only")
	require.Contains(t, lvBody(t, shell, "function countUp() {"), "if (calm) return;", "reduced motion: numbers render at their value")
	// It is taken off once the entrance (250 ms at most, motion_entrance_test.go)
	// has played, counted from the first frame the page draws.
	require.Regexp(t, regexp.MustCompile(`requestAnimationFrame\(function \(\) \{\s*setTimeout\(function \(\) \{ root\.classList\.remove\('reveal'\); \}, 300\);\s*\}\);`), shell)
	require.Equal(t, 1, strings.Count(shell, "classList.remove('reveal')"), "one timer takes it off")
	require.NotContains(t, shell, "classList.add('reveal')", "shell.js only ever removes it")
	require.NotContains(t, string(navigationJS), "'reveal'", "an in-place load never replays it")

	// Every rule that plays the entrance on a page's view (the settling, the
	// sky's stars) hangs off html.reveal, and the global reduced-motion rule
	// still cuts every animation short. (The rise plays only where an owner
	// opens something, the phone filters and the settings save bar.)
	var rises int
	for _, r := range cssRules(t) {
		if !strings.Contains(r.body, "rise-in") && !strings.Contains(r.body, "settle-in") && !strings.Contains(r.body, "sky-rise") {
			continue
		}
		for _, sel := range strings.Split(r.selector, ",") {
			sel = strings.TrimSpace(sel)
			if strings.Contains(sel, ".main") || strings.Contains(sel, ".sky-stars") {
				rises++
				require.True(t, strings.HasPrefix(sel, ".reveal "), "%s plays the entrance outside html.reveal", sel)
			}
		}
	}
	require.Equal(t, 2, rises, "the page settles and the sky lights")
	require.Regexp(t, regexp.MustCompile(`@media \(prefers-reduced-motion: reduce\) \{\s*\*, \*::before, \*::after \{ animation-duration: 0\.001ms !important;`), string(consoleCSS))

	// The page as served: the mark is the browser's, never the server's.
	_, mux := newConsole(t)
	page := cspInlined(t, getPeek(t, mux, "/console/").Body.String())
	require.Contains(t, page, "sessionStorage.setItem('seamless-arrived','1');d.classList.add('reveal');")
	require.NotContains(t, page, `class="reveal`)
}

// An event's spark lands on the row of the screen that shows it. A route to an
// address that is no screen (one that became a part of another) has no row,
// and its sparks would all land on Now.
func TestChSparks_LandOnAScreen(t *testing.T) {
	js := string(shellJS)
	routes := regexp.MustCompile(`\[/\^.*/, (\S+), '[a-z]+'\]`).FindAllStringSubmatch(lvBetween(t, js, "  var ROUTES = [\n", "\n  ];"), -1)
	require.NotEmpty(t, routes)
	require.Equal(t, strings.Count(js, "    [/^"), len(routes), "each route is read")
	hrefs := map[string]bool{}
	for _, sc := range knownScreens() {
		hrefs["'"+sc.Href+"'"] = true
	}
	for _, m := range routes {
		require.True(t, hrefs[m[1]], "%s: the sidebar has no row at %s", m[0], m[1])
	}
}
