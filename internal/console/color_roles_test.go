package console

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// The console's status colors have one meaning each (console.css's STATUS
// ROLES): amber waits on the owner, coral counts what the owner acts on, green
// is good or live, red is broken, and the rest is neutral, or indigo while an
// agent is on it. These tests hold the table to the words the console draws,
// keep it the only place that decides, and check that each role can be read.

// crToneRole is the role a tone class stands for, in the stylesheet and in Go.
var crToneRole = map[string]string{
	"warn": "wait", "pop": "count", "ok": "good", "live": "good", "danger": "broken", "accent": "active", "": "plain",
}

// crTable is the stylesheet's table: each role's selectors, one by one.
func crTable(t *testing.T) map[string][]string {
	t.Helper()
	set := regexp.MustCompile(`^\s*--role: var\(--role-([a-z]+)\); --role-soft: var\(--role-([a-z]+)-soft\); --role-line: var\(--role-([a-z]+)-line\);\s*$`)
	table := map[string][]string{}
	for _, r := range cssRules(t) {
		m := set.FindStringSubmatch(r.body)
		if m == nil {
			continue
		}
		require.True(t, m[1] == m[2] && m[2] == m[3], "%s mixes the parts of two roles", r.selector)
		require.NotContains(t, table, m[1], "role %s has one row in the table", m[1])
		// ":is(.badge, .kind).brand" is one selector with a comma in it.
		for _, sel := range strings.Split(strings.ReplaceAll(r.selector, ":is(.badge, .kind)", ""), ",") {
			table[m[1]] = append(table[m[1]], strings.TrimSpace(sel))
		}
	}
	require.Len(t, table, 6, "one row a role: %v", table)
	return table
}

// crRoleOf is the role the table gives a selector, "" for none.
func crRoleOf(table map[string][]string, sel string) string {
	for role, sels := range table {
		if slices.Contains(sels, sel) {
			return role
		}
	}
	return ""
}

// crWord is a status word some Go code draws: its key, and the tone the code
// gives it, where both are written out.
type crWord struct{ key, tone, at string }

// crWords reads every taskWord and projectBit literal in the package.
func crWords(t *testing.T) []crWord {
	t.Helper()
	// A key that is not written out is one of a set the code names elsewhere.
	sets := map[string][]string{
		"string(sess.Status)": {string(core.SessionActive), string(core.SessionCompleted), string(core.SessionExpired)},
		"status":              {store.ProposalPending, store.ProposalApplied, store.ProposalDismissed, store.ProposalHidden},
		"b.key":               {wordInProgress, wordReady, wordBlocked, wordWaiting},
		"f.Status":            nil, // a status this build does not know reads as itself
		"string(m.Kind)":      nil, // a memory's kind is no state: memKind draws it
	}
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	parsed := map[string]*ast.File{}
	consts := map[string]string{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		require.NoError(t, err)
		parsed[path] = f
		ast.Inspect(f, func(n ast.Node) bool {
			if v, ok := n.(*ast.ValueSpec); ok {
				for i, name := range v.Names {
					if i < len(v.Values) {
						if lit, ok := v.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							consts[name.Name], _ = strconv.Unquote(lit.Value)
						}
					}
				}
			}
			return true
		})
	}
	src := func(e ast.Expr) string {
		switch e := e.(type) {
		case *ast.BasicLit:
			s, err := strconv.Unquote(e.Value)
			require.NoError(t, err)
			return s
		case *ast.Ident:
			return e.Name
		case *ast.SelectorExpr:
			if x, ok := e.X.(*ast.Ident); ok {
				return x.Name + "." + e.Sel.Name
			}
		case *ast.CallExpr:
			if fn, ok := e.Fun.(*ast.Ident); ok && len(e.Args) == 1 {
				if sel, ok := e.Args[0].(*ast.SelectorExpr); ok {
					return fn.Name + "(" + sel.X.(*ast.Ident).Name + "." + sel.Sel.Name + ")"
				}
			}
		}
		return "?"
	}
	var out []crWord
	for _, f := range parsed {
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			typ, ok := lit.Type.(*ast.Ident)
			if !ok || (typ.Name != "taskWord" && typ.Name != "projectBit") {
				return true
			}
			at := fset.Position(lit.Pos()).String()
			var key ast.Expr
			tone := ""
			for _, el := range lit.Elts {
				kv, ok := el.(*ast.KeyValueExpr)
				require.True(t, ok, "%s: name the fields", at)
				switch kv.Key.(*ast.Ident).Name {
				case "Key":
					key = kv.Value
				case "Tone":
					tone = src(kv.Value)
				}
			}
			if key == nil {
				return true
			}
			k := src(key)
			if _, isLit := key.(*ast.BasicLit); !isLit {
				if c, ok := consts[k]; ok {
					k = c
				} else {
					set, known := sets[k]
					require.True(t, known, "%s: %s names a word this test cannot read: write the key out, or add its values to sets", at, k)
					for _, v := range set {
						out = append(out, crWord{key: v, tone: "?", at: at})
					}
					return true
				}
			}
			out = append(out, crWord{key: k, tone: tone, at: at})
			return true
		})
	}
	require.Greater(t, len(out), 15, "the words were found")
	return out
}

func TestColorRoles_EveryStatusWordHasOneRole(t *testing.T) {
	table := crTable(t)
	seen := map[string]string{}
	for role, sels := range table {
		for _, sel := range sels {
			require.Empty(t, seen[sel], "%s has two roles", sel)
			seen[sel] = role
		}
	}
	for tone, role := range crToneRole {
		if tone != "" {
			require.Equal(t, role, crRoleOf(table, "."+tone), "the tone class %q", tone)
		}
	}

	words := crWords(t)
	for _, key := range []string{wordReady, wordInProgress, wordLapsed, wordUnclaimed, wordBlocked, wordWaiting, wordDone, wordDropped, wordProposed, wordOpen} {
		require.True(t, slices.ContainsFunc(words, func(w crWord) bool { return w.key == key }), "no code draws %q", key)
	}
	drawn := map[string]bool{}
	for _, w := range words {
		drawn[w.key] = true
		sel := `[data-word="` + w.key + `"]`
		if w.key == wordWaiting {
			require.Equal(t, "plain", crRoleOf(table, sel+":not(.warn)"), "waiting on somebody else asks nothing of the owner")
			continue // its tone says whether the owner is one of the who
		}
		role := crRoleOf(table, sel)
		if role == "" && w.tone != "" && w.tone != "?" {
			role = crRoleOf(table, "."+w.tone) // a reason on a project's row, drawn by its tone class alone
		}
		require.NotEmpty(t, role, "%s: the status word %q has no color role: add it to STATUS ROLES in static/console.css, under what it means to the owner", w.at, w.key)
		if (strings.HasPrefix(w.at, "taskwords.go") || strings.HasPrefix(w.at, "projects.go")) && w.tone != "?" {
			require.Equal(t, role, crToneRole[w.tone], "%s: the code's tone for %q and the stylesheet's role disagree", w.at, w.key)
		}
	}
	word := regexp.MustCompile(`^\[data-word="([^"]+)"\]`)
	for sel := range seen {
		if m := word.FindStringSubmatch(sel); m != nil {
			require.True(t, drawn[m[1]], "the table gives %q a role, but no code draws it", m[1])
		}
	}
}

// The pills over a list say what the group they lead to is: the Plans page's
// and the Tasks page's "ready" are one color.
func TestColorRoles_EverySummaryPillHasARole(t *testing.T) {
	table := crTable(t)
	keys := []string{taskGroupNeeds, taskGroupInProgress, taskGroupReady, taskGroupBlocked, taskGroupWaiting, taskGroupClosed}
	// The Plans page draws a pill for each of its groups, from the groups.
	for _, g := range planGroupDefs {
		keys = append(keys, g.Pill)
	}
	pills := regexp.MustCompile(`(?s)class="lib-summary-pills[^"]*".*?</(?:div|nav)>`)
	found := 0
	require.NoError(t, fs.WalkDir(templateFS, "templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := templateFS.ReadFile(path)
		if err != nil {
			return err
		}
		require.NotRegexp(t, `class="status-(blocked|live|ready|gate)`, string(b), "%s: a pill's color comes from its data-pill", path)
		for _, m := range regexp.MustCompile(`data-pill="([^"{]+)"`).FindAllStringSubmatch(string(b), -1) {
			keys = append(keys, m[1])
		}
		for _, block := range pills.FindAllString(string(b), -1) {
			for _, a := range regexp.MustCompile(`<a[^>]*>`).FindAllString(block, -1) {
				found++
				require.Contains(t, a, "data-pill=", "%s: a summary pill names its group", path)
			}
		}
		return nil
	}))
	require.Greater(t, found, 2, "the pills were found: Tasks' and Plans' groups, each drawn in a loop, and Plans' shipped")
	for _, key := range keys {
		require.NotEmpty(t, crRoleOf(table, `[data-pill="`+key+`"]`), "the summary pill %q has no color role: add it to STATUS ROLES in static/console.css", key)
	}
	for _, k := range []string{"ready", "blocked", "waiting"} {
		require.Equal(t, "plain", crRoleOf(table, `[data-pill="`+k+`"]`), "%s is not the owner's to act on", k)
	}
}

// The table decides and nothing else does: no other rule colors a status word,
// a pill or a tone chip, except by the role it was given.
func TestColorRoles_TheTableIsTheOnlyPlace(t *testing.T) {
	status := regexp.MustCompile(`\[data-(word|pill)[=~\]]|:is\(\.badge, \.kind\)\.|\.(badge|kind|project-state)\.(ok|warn|danger|accent|brand|pop|live)\b`)
	paints := regexp.MustCompile(`(?:^|;)\s*(color|background|background-color|border-color)\s*:\s*([^;]+)`)
	for _, r := range cssRules(t) {
		if !status.MatchString(r.selector) || strings.Contains(r.selector, ":not([data-word=") || strings.Contains(r.selector, ":has(") {
			continue
		}
		for _, m := range paints.FindAllStringSubmatch(r.body, -1) {
			require.Regexp(t, `^var\(--role(-soft|-line)?\)$`, strings.TrimSpace(m[2]), "%s paints a status itself: give the word a role in STATUS ROLES", r.selector)
		}
	}
	require.NotContains(t, string(consoleCSS), "--lib-accent", "one accent on every page")
	require.NotContains(t, string(consoleCSS), "--lib-item-accent", "a kind is a dot, not a page's accent")
}

// crAmber is every place besides the table that wears amber, by the start of
// its selector, with what waits on the owner there. Amber anywhere else is the
// color of something the owner has nothing to do about, which is how it stopped
// meaning anything (plan:console-next, G9).
var crAmber = map[string]string{
	".home-wait":                                         "a line of the briefing's list of what has waited on the owner longest: its mark and its age",
	".agent-ask.is-yours":                                "an agent's status that needs the owner, and whose gate is still open",
	".home-ask":                                          "the question the open item asks the owner",
	".home-new":                                          "what came to wait on the owner while Home's rail was held",
	".home-whys li[data-tone=\"wait\"]":                  "the open card's reason: an agent waits on the owner's answer right now",
	".home-peek-why[data-tone=\"wait\"]":                 "the same reason on a card under the open one",
	".item-main > .reader-links[data-gate":               "the gate a task's own page asks the owner to answer",
	".work-gate[data":                                    "an owner's gate, over the task",
	".step .step-why .edge[data-gate-who":                "an owner's gate, on the line under its step",
	".kit-chip.is-wait":                                  "the kit's chip for a thing that waits on the owner",
	".now-beats [data-beat=\"waits\"]":                   "On duty's count of the agents a step of whose waits on the owner",
	".agent-card[data-beat=\"waits\"]":                   "the card of such an agent on Now: the mark on its face and its top edge",
	".kit-notice.is-attention":                           "the kit's notice of what the owner must attend to",
	".kit-row[data-mark=\"gate\"]":                       "a task row's owner's gate",
	".kit-row[data-mark=\"proposed\"]":                   "a task held for the owner's approval",
	".kit-row.is-list .kit-sub[data-tone=\"warn\"]":      "a task row's line about an owner's gate",
	".ov-health-fact":                                    "a health fact with something for the owner to do: an update, a backup",
	".project-meta-warn":                                 "what a project needs from the owner",
	".project-group-signals":                             "the same, on a group",
	".project-row.attention":                             "a project that needs the owner",
	".project-mix rect[data-mix=\"yours\"]":              "the part of a project's open tasks that waits on the owner",
	".lib-active-filter.project-attn":                    "the filter that lists those projects",
	".context-":                                          "a mapping the owner must repair",
	".workspace-":                                        "a checkout or a parent only the owner can map",
	".registry-status.referenced":                        "a project named somewhere but never registered: the owner's to do",
	".is-dirty":                                          "settings changed and not saved",
	".iso-confirm":                                       "a change of level the owner must confirm",
	".tl-list .kit-row[data-mark=\"gate\"]":              "a gate that waits on the owner, on Tasks",
	".tl-list .kit-row[data-mark=\"proposed\"]":          "a proposed task that waits for the owner's approval",
	".wk-wait-row[data-mark=\"gate\"]":                   "one of the things a project waits on the owner for",
	".trk-w":                                             "a step that waits on the owner, as a cell of its plan's track",
	".mix-w":                                             "the steps that wait on the owner, as their share of the bar of every step",
	".wk-dot[data-trk=\"w\"]":                            "the same state as a mark: a step, a legend, a line of a card",
	".wk-wait":                                           "what a plan or a project waits on the owner for: the card's one line, its count, the list on a project's tab and the panel on a plan's page",
	".retrieval-memory-copy > span a.retrieval-proposal": "a gardener proposal waiting for the owner",
	".mishap-review":                                     "a mishap analysis the owner has not read",
	".ms-due.warn":                                       "an impact review the owner has not run",
	".ms-new":                                            "a mishap the owner has not read",
	".ms-row.is-new":                                     "a mishap the owner has not read",
	".held-lockdown":                                     "writes stay held until the owner lifts the lockdown",
	".rv-held":                                           "a write held until the owner releases or discards it, at the head of Review",
	".rv-lockdown":                                       "the lockdown the owner lifts, as its line on Review",
	".lk-requests":                                       "a lock a restricted account declared, which nobody holds until the owner approves it",
	".update-alert":                                      "an update the owner decides",
	".up-":                                               "an update the owner decides",
	".bk-":                                               "a backup the owner must look at",
	".eng-":                                              "a setting that waits for the owner's restart",
	".sys-":                                              "a part of the server that needs the owner",
	".orr-label":                                         "the same part in the System map",
	".pv-page":                                           "the owner's gates in the privacy plan",
	".pv-mk.gate":                                        "an owner's gate in the privacy plan",
	".pv-step":                                           "a privacy step still to do",
	".ax-":                                               "a warning on an access request the owner decides",
	".ap-notice":                                         "an approver the owner must enroll",
	".door-notice":                                       "what the owner must do before the lock opens",
	".wr-":                                               "a warning on a warrant the owner is asked to sign",
	".fam-preview":                                       "a family change the owner is asked to confirm",
	".fam-lines":                                         "what that change would release",
	".fam-proposals":                                     "family changes proposed to the owner",
}

// crCoral is the same for coral: a count the owner acts on.
var crCoral = map[string]string{
	".nav .count[data-badge=\"queue\"]":               "a sidebar queue's count",
	".nav a.active .count[data-badge":                 "the same on the open screen",
	".ms-due":                                         "mishap actions the owner has to take",
	".ms-page .tabs a .pill.is-due":                   "the same, on the tab",
	":root[data-sidebar=\"collapsed\"] .nav a .count": "the same, collapsed to a dot",
	".shell:has(nav.nav[data-waiting])":               "the same, on the phone's menu button",
}

func TestColorRoles_AmberAndCoralNameWhatWaits(t *testing.T) {
	used := map[string]bool{}
	allowed := func(list map[string]string, sel string) bool {
		for _, one := range strings.Split(sel, ", ") {
			ok := false
			for prefix := range list {
				if strings.HasPrefix(strings.TrimPrefix(one, "a."), strings.TrimPrefix(prefix, ".")) || strings.HasPrefix(one, prefix) {
					used[prefix], ok = true, true
				}
			}
			if !ok {
				return false
			}
		}
		return true
	}
	palette := regexp.MustCompile(`var\(--(warn|pop)[a-z-]*[,)]`)
	for _, r := range cssRules(t) {
		if r.selector == ":root" || strings.HasPrefix(strings.TrimSpace(r.body), "--role: ") {
			continue // the tokens and the table
		}
		// The gardener's request box goes with its own step, and the pulse a
		// sidebar count makes when it changes is a motion's, for one moment.
		if strings.HasPrefix(r.selector, ".gardener-split-") || strings.HasPrefix(r.selector, ".gardener-followup-") || r.selector == "30%" {
			continue
		}
		require.NotRegexp(t, palette, r.body, "%s takes amber or coral from the palette: a color with a meaning comes from its role (--role-wait, --role-count)", r.selector)
		if strings.Contains(r.body, "var(--role-wait") {
			require.True(t, allowed(crAmber, r.selector), "%s is amber, which says it waits on the owner: if it does, say what waits in crAmber; if not, it is neutral", r.selector)
		}
		if strings.Contains(r.body, "var(--role-count") {
			require.True(t, allowed(crCoral, r.selector), "%s is coral, which counts what the owner acts on: say what it counts in crCoral, or use --brand", r.selector)
		}
	}
	for _, list := range []map[string]string{crAmber, crCoral} {
		for prefix := range list {
			require.True(t, used[prefix], "no rule under %s wears the color any more: drop the entry", prefix)
		}
	}
}

// A gate colors what it holds one step deep. The gate and the step right behind
// it wait on the owner; a step further down the chain waits on that step, work
// an agent does, so it reads "blocked" and stays neutral: clearing the gate does
// not free it.
func TestColorRoles_AGatesAmberReachesTheStepBehindIt(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	gate := core.Task{ID: "g", Kind: core.TaskKindGate, Status: core.TaskOpen, Gate: core.TaskGate{Who: "owner", What: "sign"}}
	next := core.Task{ID: "n", Status: core.TaskOpen, DependsOn: []string{"g"}}
	last := core.Task{ID: "l", Status: core.TaskOpen, DependsOn: []string{"n"}}
	all := map[string]core.Task{"g": gate, "n": next, "l": last}
	word := func(id string) taskWord {
		return wordFor(factsOf(all[id], func(id string) (core.Task, bool) { b, ok := all[id]; return b, ok }, 0, now))
	}
	require.Equal(t, []string{"waiting on you", "warn"}, []string{word("g").Text, word("g").Tone})
	require.Equal(t, []string{"waiting on you", "warn"}, []string{word("n").Text, word("n").Tone})
	require.Equal(t, []string{"blocked", ""}, []string{word("l").Text, word("l").Tone})

	gate.Gate.Who = "reviewer:dana"
	all["g"] = gate
	require.Equal(t, []string{"waiting on reviewer:dana", ""}, []string{word("n").Text, word("n").Tone}, "somebody else's gate asks nothing of the owner")
}

// --- Contrast ----------------------------------------------------------------

// crColor is a color in sRGB, 0 to 1, with its alpha.
type crColor struct{ r, g, b, a float64 }

func (c crColor) over(bg crColor) crColor {
	mix := func(f, b float64) float64 { return f*c.a + b*(1-c.a) }
	return crColor{mix(c.r, bg.r), mix(c.g, bg.g), mix(c.b, bg.b), 1}
}

func crLinear(v float64) float64 {
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func crGamma(v float64) float64 {
	v = min(max(v, 0), 1)
	if v <= 0.0031308 {
		return v * 12.92
	}
	return 1.055*math.Pow(v, 1/2.4) - 0.055
}

func (c crColor) oklab() [3]float64 {
	r, g, b := crLinear(c.r), crLinear(c.g), crLinear(c.b)
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	return [3]float64{0.2104542553*l + 0.7936177850*m - 0.0040720468*s, 1.9779984951*l - 2.4285922050*m + 0.4505937099*s, 0.0259040371*l + 0.7827717662*m - 0.8086757660*s}
}

// crMix is color-mix(in oklab, x p, y): premultiplied, as the browser does it.
func crMix(x crColor, p float64, y crColor) crColor {
	a := x.a*p + y.a*(1-p)
	if a == 0 {
		return crColor{}
	}
	lx, ly := x.oklab(), y.oklab()
	var lab [3]float64
	for i := range lab {
		lab[i] = (lx[i]*x.a*p + ly[i]*y.a*(1-p)) / a
	}
	cube := func(v float64) float64 { return v * v * v }
	l := cube(lab[0] + 0.3963377774*lab[1] + 0.2158037573*lab[2])
	m := cube(lab[0] - 0.1055613458*lab[1] - 0.0638541728*lab[2])
	s := cube(lab[0] - 0.0894841775*lab[1] - 1.2914855480*lab[2])
	return crColor{crGamma(4.0767416621*l - 3.3077115913*m + 0.2309699292*s), crGamma(-1.2684380046*l + 2.6097574011*m - 0.3413193965*s), crGamma(-0.0041960863*l - 0.7034186147*m + 1.7076147010*s), a}
}

// crContrast is the WCAG ratio of a text color on an opaque ground.
func crContrast(fg, bg crColor) float64 {
	lum := func(c crColor) float64 { return 0.2126*crLinear(c.r) + 0.7152*crLinear(c.g) + 0.0722*crLinear(c.b) }
	a, b := lum(fg), lum(bg)
	return (max(a, b) + 0.05) / (min(a, b) + 0.05)
}

// crTheme resolves the stylesheet's tokens in one theme.
type crTheme struct {
	t      *testing.T
	tokens map[string]string
}

func crThemes(t *testing.T) map[string]crTheme {
	t.Helper()
	read := func(sel string, into map[string]string) {
		n := 0
		for _, r := range cssRules(t) {
			if r.selector != sel {
				continue
			}
			for _, m := range regexp.MustCompile(`(--[\w-]+)\s*:\s*([^;]+)`).FindAllStringSubmatch(r.body, -1) {
				into[m[1]] = strings.TrimSpace(m[2])
				n++
			}
		}
		require.Greater(t, n, 30, "the tokens of %s", sel)
	}
	light, dark := map[string]string{}, map[string]string{}
	read(":root", light)
	read(":root", dark)
	read(`[data-theme="dark"]`, dark)
	return map[string]crTheme{"light": {t, light}, "dark": {t, dark}}
}

func (th crTheme) color(v string) crColor {
	th.t.Helper()
	v = strings.TrimSpace(v)
	switch {
	case v == "transparent":
		return crColor{}
	case strings.HasPrefix(v, "--"):
		def, ok := th.tokens[v]
		require.True(th.t, ok, "no token %s", v)
		return th.color(def)
	case strings.HasPrefix(v, "var("):
		return th.color(strings.TrimSuffix(strings.TrimPrefix(v, "var("), ")"))
	case strings.HasPrefix(v, "#"):
		n, err := strconv.ParseUint(v[1:], 16, 32)
		require.NoError(th.t, err)
		return crColor{float64(n>>16) / 255, float64(n>>8&255) / 255, float64(n&255) / 255, 1}
	case strings.HasPrefix(v, "rgba("):
		var c [4]float64
		for i, p := range strings.Split(strings.TrimSuffix(v[5:], ")"), ",") {
			f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
			require.NoError(th.t, err)
			c[i] = f
		}
		return crColor{c[0] / 255, c[1] / 255, c[2] / 255, c[3]}
	}
	m := regexp.MustCompile(`^color-mix\(in oklab, (var\([^)]+\)|#\w+) ([\d.]+)%, (var\([^)]+\)|transparent|#\w+)\)$`).FindStringSubmatch(v)
	require.NotNil(th.t, m, "a color this test cannot read: %q", v)
	p, err := strconv.ParseFloat(m[2], 64)
	require.NoError(th.t, err)
	return crMix(th.color(m[1]), p/100, th.color(m[3]))
}

// Every role's words read on every ground a status is drawn on, on their own
// fill and beside it, in both themes: 4.5 to 1, the WCAG AA line for text this
// size. So do the words that gave their color to a dot.
func TestColorRoles_TheWordsCanBeRead(t *testing.T) {
	grounds := []string{"--paper", "--surface", "--surface-solid", "--surface-2"}
	type pair struct{ text, fill string }
	pairs := []pair{}
	for _, role := range []string{"wait", "count", "good", "broken", "active", "plain"} {
		pairs = append(pairs, pair{"--role-" + role, "--role-" + role + "-soft"}, pair{"--role-" + role, "transparent"})
	}
	pairs = append(pairs,
		pair{"--ink-2", "transparent"},        // a kind's word
		pair{"--ink-2", "--role-plain-soft"},  // a neutral fact, a search result's kind
		pair{"--violet-ink", "--violet-soft"}, // sealed
		pair{"--flow", "--flow-soft"},         // what an agent is on right now
	)
	for name, th := range crThemes(t) {
		paper := th.color("--paper")
		for _, g := range grounds {
			ground := th.color(g).over(paper)
			for _, p := range pairs {
				fill := th.color(p.fill).over(ground)
				require.GreaterOrEqual(t, crContrast(th.color(p.text).over(fill), fill), 4.5, "%s theme: %s on %s over %s", name, p.text, p.fill, g)
			}
			for _, kind := range []string{"memory", "note", "task", "plan", "trial", "project", "session"} {
				m := regexp.MustCompile(`\[data-search-kind="` + kind + `"\]\s*\{ --search-accent: (var\([^)]+\)); \}`).FindStringSubmatch(string(consoleCSS))
				require.NotNil(t, m, "search's %s has an accent", kind)
				fill := crMix(th.color(m[1]), 0.11, th.color("--surface")).over(ground)
				require.GreaterOrEqual(t, crContrast(th.color("--ink-2"), fill), 4.5, "%s theme: a %s chip's words on Search", name, kind)
			}
		}
	}
}
