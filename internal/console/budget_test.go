package console

import (
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"
)

// The console's budgets. The stylesheet went from 92 KB to 802 KB in five
// months without anyone deciding it should, and Mishaps from 65 KB to 276 KB
// in 56 commits: each step added, and nothing could leave. These tests hold
// what the console weighs and how it is drawn to numbers, so growth is a
// decision a commit shows, never a side effect.
//
// Every number and every allowlist is in budget_ceilings_test.go, and only
// goes down. A test here measures, then holds the measure to its ceiling:
//
//   - over the ceiling fails: make the thing smaller, or raise the ceiling in
//     the same commit and say the amount and the reason in its message;
//   - a ceiling left well above what it holds fails too (budgetStale), so a
//     step that makes something smaller lowers the ceiling with it and the
//     room it made cannot be filled again.
//
// BUDGET_REPORT=1 prints every measured value, as lines to paste into
// budget_ceilings_test.go, before the ceilings are held:
//
//	BUDGET_REPORT=1 go test -run TestBudget -count=1 -v ./internal/console/
//
// The other budgets are held beside these: the motion allowlist
// (motion_test.go), the pages' bytes and elements (budget_pages_test.go), and
// no request to another origin (TestConsoleRequestsNoOtherOrigin).

// budgetHow closes every failure: where the ceilings are and how to measure.
const budgetHow = "The ceilings are in internal/console/budget_ceilings_test.go and only go down (AGENTS.md, \"Console budgets\").\n" +
	"\tTo print every measured value: BUDGET_REPORT=1 go test -run TestBudget -count=1 -v ./internal/console/"

// budgetReporting says this run prints what it measures: BUDGET_REPORT=1.
// Unset is an ordinary run, and any other value is refused.
func budgetReporting(t *testing.T) bool {
	t.Helper()
	switch v := os.Getenv("BUDGET_REPORT"); v {
	case "":
		return false
	case "1":
		return true
	default:
		t.Fatalf("BUDGET_REPORT=%q: the valid value is 1 (print every measured value); leave it unset otherwise", v)
		return false
	}
}

// budgetReport prints one block of measured values in a report run: lines of
// Go, each ready to replace its line in budget_ceilings_test.go.
func budgetReport(t *testing.T, title string, lines ...string) {
	t.Helper()
	if !budgetReporting(t) {
		return
	}
	t.Logf("BUDGET_REPORT %s (paste into budget_ceilings_test.go):\n%s", title, strings.Join(lines, "\n"))
}

// budgetGo writes n as a Go literal with its thousands apart: 802_330.
func budgetGo(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "_" + s[i:]
	}
	return s
}

// budgetStale is how far under its ceiling a measure may fall before the
// ceiling counts as stale: budgetStaleDivisor says the share.
func budgetStale(ceiling int) int { return ceiling / budgetStaleDivisor }

// budgetHold holds one measure to its ceiling, named by the constant or table
// row that carries it. It reports and goes on, so one run names every breach.
func budgetHold(t *testing.T, what string, measured, ceiling int, unit, name string) {
	t.Helper()
	switch {
	case measured > ceiling:
		t.Errorf("%s: %s %s, and its ceiling is %s: %s over.\n"+
			"\tMake it smaller. A step that must grow it raises %s to %s in the same commit,\n"+
			"\tand that commit's message names the amount and the reason, so the owner's review sees the increase.\n\t%s",
			what, budgetGo(measured), unit, budgetGo(ceiling), budgetGo(measured-ceiling), name, budgetGo(measured), budgetHow)
	case measured < ceiling-budgetStale(ceiling):
		t.Errorf("%s: %s %s, and its ceiling is still %s.\n"+
			"\tA ceiling only goes down, so it follows what it holds: lower %s to %s.\n\t%s",
			what, budgetGo(measured), unit, budgetGo(ceiling), name, budgetGo(measured), budgetHow)
	}
}

// ---------------------------------------------------------------------------
// Static weight
// ---------------------------------------------------------------------------

// The four kinds of file under static/. Fonts have a ceiling of their own:
// they are loaded once, when a face is first used, and counting them with the
// stylesheet would hide its growth behind a third of a megabyte that never
// changes.
const (
	budgetStylesheet = "stylesheet"
	budgetScript     = "script"
	budgetFont       = "font"
	budgetOther      = "other"
)

// budgetKind names a static file's kind by its extension.
func budgetKind(name string) string {
	switch path.Ext(name) {
	case ".css":
		return budgetStylesheet
	case ".js":
		return budgetScript
	case ".woff2", ".woff", ".ttf", ".otf":
		return budgetFont
	}
	return budgetOther
}

// budgetStaticFiles is every file under static/, by its path there, read from
// the source tree the build embeds (a test runs in its package's folder).
// Files a go:embed of a folder leaves out (a leading dot or underscore) are
// left out here too.
func budgetStaticFiles(t *testing.T) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	root := os.DirFS("static")
	require.NoError(t, fs.WalkDir(root, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if base := path.Base(name); name != "." && (strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_")) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		body, err := fs.ReadFile(root, name)
		if err != nil {
			return err
		}
		files[name] = body
		return nil
	}))
	require.NotEmpty(t, files, "static/ holds the console's files")
	return files
}

// budgetShell is what the layout makes every page load: the bytes of the
// stylesheets and scripts it links, and of the scripts it carries inline.
type budgetShell struct {
	stylesheets, scripts, inline int
	links                        []string
}

// budgetStaticPath is the path the console serves static/ under.
const budgetStaticPath = "/console/static/"

// budgetMeasureShell reads the shell off the page that is nothing else: the
// not-found page of a console with no data.
func budgetMeasureShell(t *testing.T) budgetShell {
	t.Helper()
	_, mux := newConsole(t)
	rr := getPeek(t, mux, "/console/budget-no-such-page")
	require.Equal(t, http.StatusNotFound, rr.Code, "the bare shell is the not-found page")

	var shell budgetShell
	load := func(link string) int {
		require.True(t, strings.HasPrefix(link, budgetStaticPath), "the shell links %s: a file every page loads is served under %s", link, budgetStaticPath)
		got := httptest.NewRecorder()
		mux.ServeHTTP(got, httptest.NewRequest(http.MethodGet, link, nil))
		require.Equal(t, http.StatusOK, got.Code, "GET %s", link)
		name, _, _ := strings.Cut(strings.TrimPrefix(link, budgetStaticPath), "?")
		shell.links = append(shell.links, fmt.Sprintf("%s %s", name, budgetGo(got.Body.Len())))
		return got.Body.Len()
	}
	z := html.NewTokenizer(strings.NewReader(rr.Body.String()))
	for {
		switch z.Next() {
		case html.ErrorToken:
			require.Positive(t, shell.stylesheets, "the shell links its stylesheet")
			require.Positive(t, shell.scripts, "the shell links its scripts")
			require.Positive(t, shell.inline, "the shell carries its inline scripts")
			return shell
		case html.StartTagToken, html.SelfClosingTagToken:
			tok := z.Token()
			attr := func(key string) string {
				for _, a := range tok.Attr {
					if a.Key == key {
						return a.Val
					}
				}
				return ""
			}
			switch tok.Data {
			case "link":
				if attr("rel") == "stylesheet" {
					shell.stylesheets += load(attr("href"))
				}
			case "script":
				if src := attr("src"); src != "" {
					shell.scripts += load(src)
				} else if z.Next() == html.TextToken {
					// A script's text is one raw token, up to its end tag.
					shell.inline += len(z.Raw())
				}
			}
		}
	}
}

// The fixed cost of the console: what every page loads before it can paint
// (the stylesheet, nine scripts, the layout's inline scripts), and everything
// under static/ by kind. No agent can read an 800 KB stylesheet whole, so each
// new screen appended its own block; the ceilings make that a choice.
func TestBudgetStaticWeight(t *testing.T) {
	files := budgetStaticFiles(t)
	total := map[string]int{}
	var listing []string
	for _, name := range slices.Sorted(maps.Keys(files)) {
		total[budgetKind(name)] += len(files[name])
		listing = append(listing, fmt.Sprintf("//   %-9s %9s  %s", budgetKind(name), budgetGo(len(files[name])), name))
	}
	shell := budgetMeasureShell(t)

	held := []struct {
		what, name, unit  string
		measured, ceiling int
	}{
		{"the stylesheets every page loads", "budgetShellStylesheetBytes", "bytes", shell.stylesheets, budgetShellStylesheetBytes},
		{"the scripts every page loads", "budgetShellScriptBytes", "bytes", shell.scripts, budgetShellScriptBytes},
		{"the layout's inline scripts", "budgetShellInlineScriptBytes", "bytes", shell.inline, budgetShellInlineScriptBytes},
		{"every stylesheet under static/", "budgetStylesheetBytes", "bytes", total[budgetStylesheet], budgetStylesheetBytes},
		{"every script under static/", "budgetScriptBytes", "bytes", total[budgetScript], budgetScriptBytes},
		{"the font files under static/", "budgetFontBytes", "bytes", total[budgetFont], budgetFontBytes},
		{"the other files under static/", "budgetOtherStaticBytes", "bytes", total[budgetOther], budgetOtherStaticBytes},
	}
	lines := make([]string, 0, len(held)+len(listing)+len(shell.links)+2)
	for _, h := range held {
		lines = append(lines, fmt.Sprintf("\t%s = %s", h.name, budgetGo(h.measured)))
	}
	lines = append(lines, "// the files, for the reader (not pasted):")
	lines = append(lines, listing...)
	lines = append(lines, "// every page loads: "+strings.Join(shell.links, ", "))
	budgetReport(t, "static weight", lines...)

	for _, h := range held {
		budgetHold(t, h.what, h.measured, h.ceiling, h.unit, h.name)
	}
}

// ---------------------------------------------------------------------------
// The stylesheet, read as declarations
// ---------------------------------------------------------------------------

// budgetDecl is one declaration of the stylesheets: the selector of the
// innermost rule it stands in (whitespace collapsed), its property and value.
type budgetDecl struct{ selector, prop, value string }

// budgetSplit cuts s at each sep that stands outside parentheses and quotes.
func budgetSplit(s string, sep byte) []string {
	var parts []string
	depth, quote, start := 0, byte(0), 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == sep && depth == 0:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
}

var (
	budgetCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	budgetRuleRe    = regexp.MustCompile(`([^{}]*)\{([^{}]*)\}`)
)

// budgetDecls reads every stylesheet under static/ as declarations, once for
// the tests of a run (they only read them). Rules inside @media come out as
// themselves, as cssRules gives them; a statement before a rule (@import
// ...;) is not part of its selector.
func budgetDecls(t *testing.T) []budgetDecl {
	t.Helper()
	files := budgetStaticFiles(t)
	budgetDeclsOnce.Do(func() {
		for _, name := range slices.Sorted(maps.Keys(files)) {
			if budgetKind(name) != budgetStylesheet {
				continue
			}
			css := budgetCommentRe.ReplaceAllString(string(files[name]), "")
			for _, m := range budgetRuleRe.FindAllStringSubmatch(css, -1) {
				statements := budgetSplit(m[1], ';')
				selector := strings.Join(strings.Fields(statements[len(statements)-1]), " ")
				for _, d := range budgetSplit(m[2], ';') {
					prop, value, ok := strings.Cut(d, ":")
					if !ok {
						continue
					}
					budgetDeclsRead = append(budgetDeclsRead, budgetDecl{selector, strings.TrimSpace(prop), strings.Join(strings.Fields(value), " ")})
				}
			}
		}
	})
	require.NotEmpty(t, budgetDeclsRead, "the stylesheets declare something")
	return budgetDeclsRead
}

var (
	budgetDeclsOnce sync.Once
	budgetDeclsRead []budgetDecl
)

// budgetThemeRoot says a selector names only the document's root or a theme:
// the rules where the stylesheet defines its tokens.
func budgetThemeRoot(selector string) bool {
	for _, part := range budgetSplit(selector, ',') {
		part = strings.TrimSpace(part)
		if !strings.HasPrefix(part, ":root") && !strings.HasPrefix(part, "[data-theme") {
			return false
		}
	}
	return selector != ""
}

// budgetTokenDef says d defines a token: a custom property on the root or a
// theme. A custom property a component sets on itself is a local name for one
// more one-off value, and is held like any other declaration.
func budgetTokenDef(d budgetDecl) bool {
	return strings.HasPrefix(d.prop, "--") && budgetThemeRoot(d.selector)
}

// ---------------------------------------------------------------------------
// Type size
// ---------------------------------------------------------------------------

var (
	budgetSizeTokenRe = regexp.MustCompile(`var\(\s*(--text-[\w-]+)\s*\)`)
	budgetPxRe        = regexp.MustCompile(`(\d*\.?\d+)px\b`)
	budgetWholePxRe   = regexp.MustCompile(`^(\d*\.?\d+)px$`)
	budgetLengthRe    = regexp.MustCompile(`\d(?:px|em|rem|pt|pc|ch|ex|vw|vh|vmin|vmax|cqw|cqi|%)`)
	budgetFontSizeRe  = regexp.MustCompile(`^(?:\d*\.?\d+(?:px|em|rem|pt|%)|var\(\s*--text-[\w-]+\s*\)|(?:clamp|calc|min|max)\(.*\))$`)
)

// budgetFontSize is the size a declaration sets, as written: font-size's
// value, or the size inside the font shorthand ("600 10px/1 var(--font-mono)"
// sets 10px). ok is false for a declaration that sets no size.
func budgetFontSize(d budgetDecl) (size string, ok bool) {
	value := strings.TrimSpace(strings.TrimSuffix(d.value, "!important"))
	switch d.prop {
	case "font-size":
		return value, true
	case "font":
		for _, part := range budgetSplit(value, ' ') {
			part, _, _ = strings.Cut(part, "/") // 10px/1.3: the size, then the line height
			if budgetFontSizeRe.MatchString(part) {
				return part, true
			}
		}
	}
	return "", false
}

// budgetSmallestPx is the smallest pixel size a value can come to, with the
// size tokens it names resolved; ok is false when it names no pixel size (a
// relative size, inherit, 0).
func budgetSmallestPx(size string, tokens map[string]float64) (px float64, ok bool) {
	consider := func(v float64) {
		if !ok || v < px {
			px, ok = v, true
		}
	}
	for _, m := range budgetSizeTokenRe.FindAllStringSubmatch(size, -1) {
		if v, known := tokens[m[1]]; known {
			consider(v)
		}
	}
	for _, m := range budgetPxRe.FindAllStringSubmatch(budgetSizeTokenRe.ReplaceAllString(size, ""), -1) {
		v, err := strconv.ParseFloat(m[1], 64)
		if err == nil {
			consider(v)
		}
	}
	return px, ok
}

// Text has a floor, and sizes come from the scale. Half of the console's text
// was drawn at 11px or smaller, through one token under the floor and sixty
// literals under that, and 50 distinct sizes were declared where the scale
// has ten. The sizes under the floor are counted per value, and each count
// only goes down; a size written out instead of taken from the scale is
// counted too. New text is var(--text-xs) or larger.
func TestBudgetTypeSizes(t *testing.T) {
	decls := budgetDecls(t)

	// The scale: the --text-* tokens the root gives a pixel size (--text-xs:
	// 12px). The text colors share the prefix (--text-primary) and are not
	// sizes.
	tokens := map[string]float64{}
	for _, d := range decls {
		if !budgetTokenDef(d) || !strings.HasPrefix(d.prop, "--text-") {
			continue
		}
		m := budgetWholePxRe.FindStringSubmatch(d.value)
		if m == nil {
			continue
		}
		v, err := strconv.ParseFloat(m[1], 64)
		require.NoError(t, err)
		tokens[d.prop] = v
	}
	require.NotEmpty(t, tokens, "the stylesheet defines its type scale as --text-* tokens")

	small := map[string]int{}          // size as written -> declarations under the floor
	where := map[string][]string{}     // size as written -> the selectors that set it
	literal, literals := 0, []string{} // sizes written out instead of taken from the scale
	for _, d := range decls {
		size, ok := budgetFontSize(d)
		if !ok {
			continue
		}
		if budgetLengthRe.MatchString(budgetSizeTokenRe.ReplaceAllString(size, "")) {
			literal++
			literals = append(literals, size+" on "+d.selector)
		}
		if px, ok := budgetSmallestPx(size, tokens); ok && px < budgetTypeFloorPx {
			small[size]++
			where[size] = append(where[size], d.selector)
		}
	}
	// A token under the floor is in the table even when nothing uses it yet.
	for name, px := range tokens {
		if key := "var(" + name + ")"; px < budgetTypeFloorPx && small[key] == 0 {
			small[key] = 0
		}
	}

	lines := []string{fmt.Sprintf("\tbudgetFontSizeLiterals = %s", budgetGo(literal)), "var budgetSmallType = map[string]int{"}
	for _, size := range slices.Sorted(maps.Keys(small)) {
		lines = append(lines, fmt.Sprintf("\t%q: %s,", size, budgetGo(small[size])))
	}
	budgetReport(t, "type sizes", append(lines, "}")...)

	budgetHold(t, "font sizes written out instead of taken from the type scale (var(--text-*))", literal, budgetFontSizeLiterals, "declarations", "budgetFontSizeLiterals")
	if literal > budgetFontSizeLiterals {
		t.Logf("every size written out, in the stylesheet's order (the new one is among them):\n\t%s", strings.Join(literals, "\n\t"))
	}
	for _, size := range slices.Sorted(maps.Keys(small)) {
		ceiling, known := budgetSmallType[size]
		if !known {
			on := "a size token nothing uses yet"
			if len(where[size]) > 0 {
				on = "on " + strings.Join(where[size], "; ")
			}
			t.Errorf("a new font size under the %dpx floor: %s, %s.\n"+
				"\tNew text is %dpx or larger: use var(--text-xs) or a larger size token. budgetSmallType lists the sizes under\n"+
				"\tthe floor that were there before the floor was, and takes no new row.\n\t%s",
				budgetTypeFloorPx, size, on, budgetTypeFloorPx, budgetHow)
			continue
		}
		budgetHold(t, fmt.Sprintf("text under the %dpx floor at %s (new text is %dpx or larger: var(--text-xs) and up)", budgetTypeFloorPx, size, budgetTypeFloorPx),
			small[size], ceiling, "declarations", fmt.Sprintf("budgetSmallType[%q]", size))
		if small[size] > ceiling {
			t.Logf("%s is set on (the new one is among them):\n\t%s", size, strings.Join(where[size], "\n\t"))
		}
	}
	for size := range budgetSmallType {
		if _, found := small[size]; !found {
			t.Errorf("nothing sets %s any more: drop its row from budgetSmallType.\n\t%s", size, budgetHow)
		}
	}

	// The stylesheet alone sets sizes: a size in a template's style attribute
	// or a script would pass under the floor unseen.
	outside := 0
	sets := regexp.MustCompile(`font-size|fontSize|[^-\w]font\s*[:=]`)
	for name, body := range budgetStaticFiles(t) {
		if budgetKind(name) == budgetScript {
			if n := len(sets.FindAll(body, -1)); n > 0 {
				outside += n
				t.Logf("static/%s sets a font size %d times", name, n)
			}
		}
	}
	templates, err := fs.Glob(templateFS, "templates/*.html")
	require.NoError(t, err)
	require.NotEmpty(t, templates)
	for _, name := range templates {
		body, err := templateFS.ReadFile(name)
		require.NoError(t, err)
		if n := len(sets.FindAll(body, -1)); n > 0 {
			outside += n
			t.Logf("%s sets a font size %d times", name, n)
		}
	}
	budgetReport(t, "type sizes outside the stylesheet", fmt.Sprintf("\tbudgetFontSizesOutsideStylesheet = %s", budgetGo(outside)))
	budgetHold(t, "font sizes set outside the stylesheet (a template's style attribute, a script)", outside, budgetFontSizesOutsideStylesheet, "places", "budgetFontSizesOutsideStylesheet")
}

// ---------------------------------------------------------------------------
// Color
// ---------------------------------------------------------------------------

// budgetColorMixes is every color-mix() expression in value, whole (a mix
// inside a mix comes out twice: with its outer one, and on its own), with
// the space around its commas and parentheses removed.
func budgetColorMixes(value string) []string {
	var mixes []string
	const head = "color-mix("
	for from := 0; ; {
		i := strings.Index(value[from:], head)
		if i < 0 {
			return mixes
		}
		start := from + i
		from = start + len(head)
		depth := 0
	scan:
		for j := start + len(head) - 1; j < len(value); j++ {
			switch value[j] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					mixes = append(mixes, budgetMixSpace.ReplaceAllString(strings.Join(strings.Fields(value[start:j+1]), " "), "$1$2$3"))
					break scan
				}
			}
		}
	}
}

// budgetMixSpace matches the space that says nothing: after an opening
// parenthesis, before a closing one, and around a comma.
var budgetMixSpace = regexp.MustCompile(`(\() | (\))| ?(,) ?`)

// A color is a token. Outside the token definitions the stylesheet mixed its
// own colors in place several hundred times, the brand at forty different
// strengths, so no two screens agreed on what "a faint brand tint" is and a
// theme could not change it. Both counts only go down: a rule takes a color
// token, and a mix that is needed is defined once, as a token on the root.
func TestBudgetColorMix(t *testing.T) {
	uses, distinct := 0, map[string]bool{}
	for _, d := range budgetDecls(t) {
		if budgetTokenDef(d) {
			continue
		}
		for _, mix := range budgetColorMixes(d.value) {
			uses++
			distinct[mix] = true
		}
	}
	budgetReport(t, "color-mix() outside the token definitions",
		fmt.Sprintf("\tbudgetColorMixExpressions = %s", budgetGo(len(distinct))),
		fmt.Sprintf("\tbudgetColorMixUses = %s", budgetGo(uses)))

	const advice = "distinct color-mix() expressions outside the token definitions (use a color token: var(--...); a mix that is needed is defined once, on :root)"
	budgetHold(t, advice, len(distinct), budgetColorMixExpressions, "expressions", "budgetColorMixExpressions")
	budgetHold(t, "color-mix() uses outside the token definitions (use a color token: var(--...))", uses, budgetColorMixUses, "uses", "budgetColorMixUses")
}
