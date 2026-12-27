package console

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
)

// The type system (plan:console-next G8): eight sizes, four weights, three
// faces, one recipe for a label and one for a number. The stylesheet had 50
// sizes and 41 label recipes, and four words in ten were under 12px.

// typeScale is every size a rule may set, in the scale's order. Two pairs of
// tokens share a size (2xs with xs, md with lg) until a later step retires
// one name of each.
var typeScale = map[string]int{
	"--text-2xs": 12, "--text-xs": 12, "--text-sm": 13, "--text-base": 14,
	"--text-md": 16, "--text-lg": 16, "--text-xl": 22, "--text-2xl": 32,
	"--text-3xl": 36, "--text-4xl": 52,
}

// typeDecls is a rule's declarations as a map: the last one of a property
// wins, as in the browser. !important is dropped.
func typeDecls(r cssRule) map[string]string {
	out := map[string]string{}
	for _, d := range budgetSplit(r.body, ';') {
		prop, value, ok := strings.Cut(d, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(value), "!important"))
		out[strings.TrimSpace(prop)] = strings.Join(strings.Fields(value), " ")
	}
	return out
}

// typeFontRe reads the font shorthand as this stylesheet writes it: an
// optional weight, a size token, an optional line height, a family token.
var typeFontRe = regexp.MustCompile(`^(?:(\d+) )?(var\(--text-[a-z0-9]+\))(?:/[\d.]+)? (var\(--[a-z-]+\))$`)

// typeOf is what a rule says about its type: size, weight and family, each
// empty when the rule leaves it alone, the font shorthand's parts included.
func typeOf(t *testing.T, r cssRule) (size, weight, family string) {
	t.Helper()
	d := typeDecls(r)
	if f := d["font"]; f != "" && f != "inherit" {
		m := typeFontRe.FindStringSubmatch(f)
		require.NotNil(t, m, "%s writes font: %s, which this test cannot read: [weight] var(--text-*)[/line height] var(--font-*)", r.selector, f)
		weight, size, family = m[1], m[2], m[3]
		if weight == "" {
			weight = "400"
		}
	}
	for prop, to := range map[string]*string{"font-size": &size, "font-weight": &weight, "font-family": &family} {
		if v := d[prop]; v != "" {
			*to = v
		}
	}
	return size, weight, family
}

func TestType_EightSizes(t *testing.T) {
	sizes := map[int]bool{}
	scale := map[string]int{}
	for _, d := range budgetDecls(t) {
		if !budgetTokenDef(d) {
			continue
		}
		var px int
		if n, _ := fmt.Sscanf(d.value, "%dpx", &px); n == 1 && strings.HasPrefix(d.prop, "--text-") {
			scale[d.prop] = px
			sizes[px] = true
		}
	}
	require.Equal(t, typeScale, scale)
	require.Equal(t, []int{12, 13, 14, 16, 22, 32, 36, 52}, slices.Sorted(maps.Keys(sizes)))

	// A rule takes a size from the scale or keeps its parent's. 0 is the
	// character an icon replaces.
	for _, d := range budgetDecls(t) {
		size, ok := budgetFontSize(d)
		if !ok || size == "inherit" || size == "0" {
			continue
		}
		m := regexp.MustCompile(`^var\((--text-[a-z0-9]+)\)$`).FindStringSubmatch(size)
		require.NotNil(t, m, "%s sets %s: take a size from the scale", d.selector, size)
		require.Contains(t, typeScale, m[1], "%s", d.selector)
	}
}

// A tag no rule names takes the browser's size: <small> is five sixths of its
// parent (10px in a 12px line), a button or a field is 13.33px Arial. No
// count of declarations can see that, so the base gives each its size.
func TestType_BareTagsTakeTheScale(t *testing.T) {
	want := map[string]map[string]string{
		"small":                            {"font-size": "var(--text-xs)"},
		"b, strong":                        {"font-weight": "700"},
		"em, i, cite, dfn, var, address":   {"font-style": "normal"},
		"button, input, select, textarea":  {"font-family": "inherit", "font-size": "var(--text-sm)"},
		":is(h1, h2, h3) :is(code, .mono)": {"font-size": "inherit"},
	}
	found := map[string]map[string]string{}
	for _, r := range cssRules(t) {
		if _, ok := want[r.selector]; ok && found[r.selector] == nil {
			found[r.selector] = typeDecls(r)
		}
	}
	require.Equal(t, want, found)
}

// typeMonoHeavy names the rules that set the mono face's one heavier weight
// on text another rule makes mono.
var typeMonoHeavy = []string{
	".workspace-project-title > .mono", ".mom-spot-name", ".now-scope.active", ".now-plan-top .nm", ".sky-kind b",
	".held-reason code", `.nav .count[data-badge="queue"]`, ".up-version", ".eng-model",
}

// Four weights: 400, 600 and 700, and Fraunces' one display weight. Plex Mono
// is bundled at 400 and 500, so 500 is its heavier weight and nobody else's.
func TestType_FourWeights(t *testing.T) {
	const serif, mono = "var(--font-serif)", "var(--font-mono)"
	for _, r := range cssRules(t) {
		if r.selector == "@font-face" {
			continue
		}
		_, weight, family := typeOf(t, r)
		switch weight {
		case "", "inherit", "400":
		case "600", "700":
			require.NotEqual(t, mono, family, "%s: Plex Mono has no weight over 500", r.selector)
			require.NotEqual(t, serif, family, "%s: Fraunces is set at 560", r.selector)
		case "500":
			require.True(t, family == mono || slices.Contains(typeMonoHeavy, r.selector), "%s: 500 is the mono face's weight", r.selector)
		case "560":
			require.True(t, family == serif || r.selector == ".login-hero-copy h1 em", "%s: 560 is Fraunces' weight", r.selector)
		default:
			t.Errorf("%s sets font-weight: %s: 400, 600 and 700, 560 on Fraunces, 500 on Plex Mono", r.selector, weight)
		}
	}

	// The bundled files carry them, so no weight is drawn by the browser.
	faces := map[string][]string{}
	for _, r := range cssRules(t) {
		if r.selector == "@font-face" {
			d := typeDecls(r)
			faces[d["font-family"]] = append(faces[d["font-family"]], d["font-weight"])
		}
	}
	require.Equal(t, []string{"400 700"}, faces[`"Instrument Sans"`])
	require.Equal(t, []string{"300 700", "300 700"}, faces[`"Fraunces"`])
	require.Contains(t, faces[`"IBM Plex Mono"`], "400")
	require.Contains(t, faces[`"IBM Plex Mono"`], "500 900")
}

// typeMonoItalic names the rules that slant text another rule makes mono.
var typeMonoItalic = []string{".pre-json .jnull", ".held-diff-fold"}

// An italic is drawn from a file, never slanted by the browser: Fraunces and
// Plex Mono carry one, Instrument Sans does not.
func TestType_AnItalicHasItsFile(t *testing.T) {
	var faces, slanted []string
	for _, r := range cssRules(t) {
		d := typeDecls(r)
		if d["font-style"] != "italic" {
			continue
		}
		if r.selector == "@font-face" {
			faces = append(faces, d["font-family"])
			continue
		}
		_, weight, family := typeOf(t, r)
		switch {
		case family == "var(--font-serif)", r.selector == ".login-hero-copy h1 em":
		case family == "var(--font-mono)", slices.Contains(typeMonoItalic, r.selector):
			require.Contains(t, []string{"", "400"}, weight, "%s: Plex Mono's italic is Regular", r.selector)
		default:
			slanted = append(slanted, r.selector)
		}
	}
	require.ElementsMatch(t, []string{`"Fraunces"`, `"IBM Plex Mono"`}, faces)
	require.Empty(t, slanted, "set these upright: their face has no italic file")
}

// One label: Instrument Sans at the smallest size, 600, upper case, one
// tracking. A rule that sets upper case sets nothing else than that.
func TestType_OneLabel(t *testing.T) {
	labels := 0
	for _, r := range cssRules(t) {
		d := typeDecls(r)
		if d["text-transform"] != "uppercase" {
			continue
		}
		labels++
		size, weight, family := typeOf(t, r)
		require.Contains(t, []string{"", "var(--text-xs)", "var(--text-2xs)"}, size, "%s", r.selector)
		require.Contains(t, []string{"", "600"}, weight, "%s", r.selector)
		require.Contains(t, []string{"", "var(--font-sans)"}, family, "%s", r.selector)
		require.Contains(t, []string{"", "var(--tracking-wide)"}, d["letter-spacing"], "%s", r.selector)
	}
	require.NotZero(t, labels)

	// A state, a kind or a control is a word, not a label: no capitals.
	for _, selector := range []string{
		".project-role, .project-state", ".registry-status", ".context-role", ".dy-tag", ".dy-kind", ".sys-pill", ".pv-mode", ".pv-here", ".ms-kind, .ms-again, .ms-state", ".ix-chip-k",
	} {
		seen := false
		for _, r := range cssRules(t) {
			if r.selector == selector {
				seen = true
				require.NotEqual(t, "uppercase", typeDecls(r)["text-transform"], "%s", selector)
			}
		}
		require.True(t, seen, "%s", selector)
	}
}

// One number: every headline figure takes its face, weight and figures from
// one rule, and no rule of its own says otherwise.
func TestType_OneNumeral(t *testing.T) {
	var numerals cssRule
	for _, r := range cssRules(t) {
		if strings.HasPrefix(r.selector, ".ov2-vital-num strong, .stat .value,") && typeDecls(r)["font-variation-settings"] != "" {
			numerals = r
		}
	}
	d := typeDecls(numerals)
	require.Equal(t, "var(--font-serif)", d["font-family"])
	require.Equal(t, "560", d["font-weight"])
	require.Equal(t, `"SOFT" 30, "opsz" 36`, d["font-variation-settings"], "the display cut (opsz 96) runs two 4s into each other at 22px")
	require.Equal(t, "lining-nums tabular-nums", d["font-variant-numeric"])

	figures := strings.Split(numerals.selector, ", ")
	for _, want := range []string{
		".mv2-count strong", ".metricbar .v", ".funnel .step .v", ".retrieval-flow strong", ".retrieval-loop-value strong",
		".chart-ring-core strong", ".ms-tile-fig strong", ".bd-tile strong", ".item-stat strong", ".sys-hero-num",
	} {
		require.Contains(t, figures, want)
	}
	after := false
	for _, r := range cssRules(t) {
		if r == numerals {
			after = true
			continue
		}
		if !after || !slices.Contains(figures, r.selector) {
			continue
		}
		_, weight, family := typeOf(t, r)
		require.Empty(t, weight+family, "%s sets its own weight or face after the numeral rule", r.selector)
	}
}

// Mono is for ids, slugs, paths, commands and counts. A session is named by a
// sentence in the text face, as every list row's title is; its cc/ name stands
// beside it, in mono.
func TestType_SessionTitlesAreSentences(t *testing.T) {
	require.NotContains(t, string(consoleCSS), "sess-headline", "a session's row has no title style of its own")
	require.Contains(t, lvTemplate(t, "agent_shared.html"), `<span class="mono">{{.Handle}}</span>`)

	for _, selector := range []string{".kind", ".search-kind", ".chart-legend-name", ".dy-day-date", ".pv-sub", ".session-entity-list a > small"} {
		for _, r := range cssRules(t) {
			if r.selector == selector {
				_, _, family := typeOf(t, r)
				require.NotEqual(t, "var(--font-mono)", family, "%s is words", selector)
			}
		}
	}
}

// Text has three levels under the title in both themes, and the quietest one
// still reads on every ground it stands on. Before, the third and fourth were
// 0.2 apart in the light theme and 11px in both.
func TestType_ThreeLevelsOfText(t *testing.T) {
	css := string(consoleCSS)
	block := func(opener string) map[string]string {
		at := strings.Index(css, opener)
		require.NotEqual(t, -1, at, "%s", opener)
		end := strings.Index(css[at:], "\n}")
		require.Positive(t, end)
		return a11yTokens(css[at : at+end])
	}
	light := block("\n:root {")
	dark := maps.Clone(light)
	maps.Copy(dark, block("\n[data-theme=\"dark\"] {"))
	require.Equal(t, "#a9afcb", dark["--muted"])
	for name, theme := range map[string]map[string]string{"light": light, "dark": dark} {
		for _, ground := range []string{"--surface-2", "--surface-3"} {
			require.Regexp(t, `^#`, theme[ground], "%s %s", name, ground)
			ratio := func(token string) float64 { return a11yContrast(a11yRGB(t, theme[token]), a11yRGB(t, theme[ground])) }
			second, third, fourth := ratio("--ink-2"), ratio("--muted"), ratio("--faint")
			require.GreaterOrEqual(t, fourth, 4.5, "%s: --faint on %s", name, ground)
			require.GreaterOrEqual(t, third, 1.2*fourth, "%s: --muted beside --faint on %s", name, ground)
			require.GreaterOrEqual(t, second, 1.2*third, "%s: --ink-2 beside --muted on %s", name, ground)
		}
	}
}

// Words a row repeats are hidden from the eye and kept for a screen reader:
// "established" on every project, and a gate's kind and state beside the
// line that says who it waits on. A Review row says nothing of where it came
// from: its group does.
func TestType_SaidOnceIsStillRead(t *testing.T) {
	var hidden cssRule
	for _, r := range cssRules(t) {
		if strings.Contains(r.selector, ".sr-only, ") {
			hidden = r
		}
	}
	require.Equal(t, "absolute", typeDecls(hidden)["position"], "clipped, not display: none")
	for _, selector := range []string{
		`.project-row .mom-stage[data-stage="established"]`,
		`.step-row:has([data-gate-who]) :is(.gate-kind, .kind[data-word="waiting"])`,
	} {
		require.Contains(t, hidden.selector, selector)
	}

	ctx := context.Background()
	db, mux := newConsole(t)
	now := time.Now().UTC()
	require.NoError(t, store.CreateProject(ctx, db, core.Project{ID: mustID(t), Slug: "example-ops", Name: "Example ops", CreatedAt: now, UpdatedAt: now}))
	_, err := store.CreateProposal(ctx, db, store.ProposalDigest, map[string]any{
		"key": "digest:example-ops:2026-11", "project": "example-ops", "month": "2026-11", "title": "A month", "body": "x",
	})
	require.NoError(t, err)
	gate := tlTask(t, db, "example-ops", "type-plan", "type approve the window", func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "approve the window"}
	})
	review := getPage(t, mux, "/console/gardener")
	require.Contains(t, review, `id="rg-before"`, "a digest waits under From before")
	require.NotContains(t, review, "gardener-src-chip")
	plans := getPage(t, mux, "/console/plans")
	at := strings.Index(plans, `id="`+gate.ID+`"`)
	require.NotEqual(t, -1, at)
	row := plans[at:]
	row = row[:strings.Index(row, "</details>")]
	require.Contains(t, row, `class="step-row"`)
	require.Contains(t, row, "Gate</span>")
	require.Contains(t, row, `data-word="waiting"`)
	require.Contains(t, row, `data-gate-who="owner"`)
}

// A heading has no second heading over it. The eyebrows of Session, Sessions
// and Retrieval said the title again in capitals; what one of them alone said
// (Capture calendar, Window reach) stays.
func TestType_NoEyebrowOverATitle(t *testing.T) {
	gone := map[string][]string{
		"templates/session.html":   {"Agent session", "Session outcome", "At a glance", "Trace<", "Outputs<", "Provenance<", "Consumption<", "session-detail-eyebrow"},
		"templates/sessions.html":  {">Session map<"},
		"templates/retrieval.html": {"retrieval-zone-kicker", "Delivery path<", "Windowed behavior", "Memory mix", "When memories reached agents", "retrieval-coverage"},
	}
	for name, words := range gone {
		body, err := fs.ReadFile(templateFS, name)
		require.NoError(t, err)
		for _, word := range words {
			require.False(t, strings.Contains(string(body), word), "%s says %q again", name, word)
		}
	}
	for _, dead := range []string{".retrieval-zone-kicker", ".retrieval-coverage", ".session-detail-eyebrow"} {
		require.False(t, strings.Contains(string(consoleCSS), dead), "%s styles nothing any more", dead)
	}
}

// Retrieval says its numbers once under the title: how often memories reached
// agents was on five places of one page, the share of the base on three.
func TestType_RetrievalSaysANumberOnce(t *testing.T) {
	ctx := context.Background()
	db, mgr, mux := newConsoleWithFiles(t)
	m := writeMemory(t, mgr, core.KindGotcha, "example-ops", "type-fact", "a fact")
	for range 37 {
		_, err := events.NewRecorder(db).Record(ctx, core.Event{
			Kind: core.EventInjected, SessionID: "type-reader", Payload: map[string]any{"item_ids": []any{m.ID}},
		})
		require.NoError(t, err)
	}
	ledgerSessionAt(t, db, "type-reader", "example-ops", time.Now().UTC())
	page := getPage(t, mux, "/console/gardener?charts=1")
	at, end := strings.Index(page, `class="retrieval-instrument"`), strings.Index(page, `id="retrieval-pattern-title"`)
	require.True(t, at > 0 && end > at)
	require.Equal(t, 1, strings.Count(page[:at], "<strong>37</strong>"), "the title's count")
	path := page[at:end]
	require.Equal(t, 1, strings.Count(path, "<strong>37</strong>"), "the delivery path's first step")
	require.Equal(t, 1, strings.Count(path, "<strong>1</strong>")-strings.Count(path, "<h3>Distinct memories</h3>"), "the sessions, once")
	require.Equal(t, 1, strings.Count(path, "<strong>100%</strong>"), "the share, in the ring")
	require.Contains(t, path, "of 1 active memories")
}

// A page's title is 32px, and 22px on a phone, whatever the page.
func TestType_TitlesShareASize(t *testing.T) {
	css := string(consoleCSS)
	require.Contains(t, css, ".mv2-bar h1, .ov2-titlebar h1, .now-titlebar h1 { font-size: var(--text-2xl);")
	require.Contains(t, css, "  :is(.mv2-bar, .ov2-titlebar, .now-titlebar, .title-row) h1, .item-page h1.item-title { font-size: var(--text-xl); }")
}

// A drawing is lettered in its own units, so its scale shrinks its text where
// no declaration shows it. The Privacy page's two drawings are never drawn
// under their own size (a narrow page scrolls them), and the Knowledge sky
// letters its rings larger the smaller it is drawn.
func TestType_DrawingsKeepTheirLettering(t *testing.T) {
	page, err := templateFS.ReadFile("templates/privacy.html")
	require.NoError(t, err)
	require.Contains(t, string(page), `id="pv-plan" viewBox="0 0 960 440"`)
	require.Contains(t, string(page), `id="pv-flowmap" viewBox="0 0 960 520"`)
	want := map[string][2]string{
		".pv-plan":              {"min-width", "960px"},
		".pv-plan-wrap":         {"overflow-x", "auto"},
		".pv-flow-map svg":      {"min-width", "960px"},
		".pv-flow-map":          {"overflow-x", "auto"},
		".sky-core-n":           {"font-size", "var(--text-xl)"},
		".sky-tick":             {"font-size", "var(--text-xs)"},
		".chart-ring-core span": {"font-size", "var(--text-xs)"},
	}
	for _, r := range cssRules(t) {
		if w, ok := want[r.selector]; ok {
			require.Equal(t, w[1], typeDecls(r)[w[0]], "%s", r.selector)
			delete(want, r.selector)
		}
	}
	require.Empty(t, want, "a drawing's rule is gone")

	css := string(consoleCSS)
	require.Contains(t, css, "@container sky (max-width: 1040px) { .sky-tick, .sky-label, .sky-core-l { font-size: var(--text-base); } }")
	at := strings.Index(css, "@container sky (max-width: 545px) {")
	require.NotEqual(t, -1, at)
	phone := css[at : at+strings.Index(css[at:], "\n}")]
	require.Contains(t, phone, "  .sky-tick { font-size: var(--text-xl); }")
	require.Contains(t, phone, "  .sky-core-l { display: none; }", "the legend's first line says it")
}
