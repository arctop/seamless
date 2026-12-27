package console

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// kitPart draws src, a template body that calls the kit's parts.
func kitPart(t *testing.T, src string) (string, error) {
	t.Helper()
	tmpl, err := ktKit(t).Parse(`{{define "kp"}}` + src + `{{end}}`)
	require.NoError(t, err)
	return ktExec(t, tmpl, "kp", nil)
}

// kitLayerCSS is what the kit layer holds, over every stylesheet.
func kitLayerCSS(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, it := range kitTopLevel(t, regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(consoleCSS), "")) {
		if it.prelude == "@layer kit" {
			b.WriteString(it.body)
		}
	}
	return b.String()
}

// Each part of the kit draws what its comment in kit_shared.html shows, and
// its text is escaped as any template's is.
func TestKitParts_EachDrawsItsExample(t *testing.T) {
	for src, want := range map[string]string{
		`{{template "kit-chip" (kitChip "wait" "Waiting")}}`:                        `<span class="kit-chip is-wait">Waiting</span>`,
		`{{template "kit-chip" (kitChip "plain" "<b>")}}`:                           `<span class="kit-chip is-plain">&lt;b&gt;</span>`,
		`{{template "kit-tag" (kitTag "plan:checkout" "/console/plans/checkout")}}`: `<a class="kit-tag" href="/console/plans/checkout">plan:checkout</a>`,
		`{{template "kit-tag" (kitTag "webshop" "")}}`:                              `<span class="kit-tag">webshop</span>`,
		`{{template "kit-count" 12}}`:                                               `<span class="kit-count">12</span>`,
		`{{template "kit-head" (kitHead "" "Ready" "")}}`:                           `<header class="kit-head"><h2>Ready</h2></header>`,
		`{{template "kit-head" (kitHead "" "Ready" "Nothing blocks these." 4)}}`:    `<header class="kit-head"><h2>Ready</h2><p class="kit-gloss">Nothing blocks these.</p><span class="kit-count">4</span></header>`,
		`{{template "kit-stat" (kitStat "Open tasks" 12 "")}}`:                      `<div class="kit-stat"><span class="kit-stat-label">Open tasks</span><span class="kit-stat-num">12</span></div>`,
		`{{template "kit-stat" (kitStat "Open tasks" 12 "3 more" "hero")}}`:         `<div class="kit-stat is-hero"><span class="kit-stat-label">Open tasks</span><span class="kit-stat-num">12</span><span class="kit-stat-delta">3 more</span></div>`,
		`{{template "kit-progress" (kitProgress 60 20 "")}}`:                        `<svg class="kit-progress" viewBox="0 0 100 4" preserveAspectRatio="none" aria-hidden="true"><rect class="kit-progress-done" width="60" height="4"/><rect class="kit-progress-doing" x="60" width="20" height="4"/></svg>`,
		`{{template "kit-progress" (kitProgress 90 40 "9 of 10 done")}}`:            `<svg class="kit-progress" viewBox="0 0 100 4" preserveAspectRatio="none" role="img" aria-label="9 of 10 done"><rect class="kit-progress-done" width="90" height="4"/><rect class="kit-progress-doing" x="90" width="10" height="4"/></svg>`,
		`{{template "kit-facts" (kitFacts "Project" "webshop" "Plan" "")}}`:         `<dl class="kit-facts"><dt>Project</dt><dd>webshop</dd></dl>`,
		`{{template "kit-facts" (kitFacts "Plan" "")}}`:                             ``,
	} {
		got, err := kitPart(t, src)
		require.NoError(t, err, src)
		require.Equal(t, want, got, src)
	}

	head, err := kitPart(t, `{{template "kit-head" (kitHead "list-checks" "Ready" "")}}`)
	require.NoError(t, err)
	require.Equal(t, `<header class="kit-head"><h2>`+string(icon("list-checks"))+`Ready</h2></header>`, head)

	for kind, role := range map[string]string{"info": "status", "attention": "status", "ok": "status", "danger": "alert"} {
		got, err := kitPart(t, `{{template "kit-notice" (kitNotice "`+kind+`" "The claim lapsed.")}}`)
		require.NoError(t, err)
		require.Equal(t, `<div class="kit-notice is-`+kind+`" role="`+role+`">`+string(icon(kitNoticeIcons[kind]))+`<p>The claim lapsed.</p></div>`, got)
	}
}

// A variant the kit does not have fails the render: nothing is drawn with a
// class nobody styled.
func TestKitParts_AnUnknownVariantFailsTheRender(t *testing.T) {
	for _, src := range []string{
		`{{template "kit-chip" (kitChip "amber" "Waiting")}}`,
		`{{template "kit-chip" (kitChip "" "Waiting")}}`,
		`{{template "kit-notice" (kitNotice "warn" "x")}}`,
		`{{template "kit-stat" (kitStat "a" 1 "" "huge")}}`,
		`{{template "kit-head" (kitHead "no-such-glyph" "a" "")}}`,
		`{{template "kit-facts" (kitFacts "a")}}`,
	} {
		_, err := kitPart(t, src)
		require.Error(t, err, src)
	}
}

// Every class a part writes, and every variant its model allows, has a rule
// in the kit layer, where a screen's own layer can still set it apart and a
// legacy rule cannot. The control: a class the kit lacks is seen as lacking.
func TestKitParts_EveryClassIsStyledInTheKitLayer(t *testing.T) {
	kit := kitLayerCSS(t)
	styled := func(class string) bool {
		return regexp.MustCompile(`(^|[\s,>+~}])[a-z]*` + regexp.QuoteMeta(class) + `[^\w-]`).MatchString(kit)
	}
	src, err := templateFS.ReadFile("templates/kit_shared.html")
	require.NoError(t, err)
	parts := string(src)[strings.Index(string(src), `{{define "kit-chip"}}`):]
	classes := map[string]bool{}
	for _, m := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(regexp.MustCompile(`\{\{[^}]*\}\}`).ReplaceAllString(parts, " "), -1) {
		for _, c := range strings.Fields(m[1]) {
			if strings.HasPrefix(c, "kit-") {
				classes["."+c] = true
			}
		}
	}
	require.GreaterOrEqual(t, len(classes), 12, "the parts' classes were read")
	for tone := range kitTones {
		require.Regexp(t, `\.kit-chip:is\([^)]*\.is-`+tone+`[,)]`, kit, "the state chip's look reaches the tone %s", tone)
	}
	for kind := range kitNoticeIcons {
		classes[".kit-notice.is-"+kind] = true
	}
	for _, c := range []string{".kit-stat.is-hero", ".kit-row.is-list", ".kit-mark", ".kit-btn", ".kit-btn.is-24", ".kit-btn.is-32",
		".kit-btn.is-primary", ".kit-btn.is-ghost", ".kit-btn.is-danger", ".kit-btn.is-icon"} {
		classes[c] = true
	}
	for c := range classes {
		require.True(t, styled(c), "%s has no rule in the kit layer", c)
	}
	require.False(t, styled(".kit-chip.is-amber"))
	require.False(t, styled(".tl-row"))
}

// Tasks is drawn from the kit's list row: the mark, the title, its line and
// the action are the kit's (the row's project and plan are plain words,
// tk-where), and the private classes they replaced are gone from the
// templates and from every stylesheet. A plan's steps are its track
// (stepTrack), no bar sized by a style attribute; the kit keeps its progress
// bar and holds its two shares to a hundred.
func TestKitParts_TasksAndThePlanCardAreDrawnFromTheKit(t *testing.T) {
	tasks, err := templateFS.ReadFile("templates/tasks.html")
	require.NoError(t, err)
	for _, part := range []string{`<div class="kit-row is-list row-link" id="tl-{{.ID}}"`, `<span class="kit-mark" aria-hidden="true"></span>`,
		`<span class="kit-main">`, `<a class="kit-title" id="tl-a-{{.ID}}"`, `<span class="kit-sub tk-line"{{with .Tone}} data-tone="{{.}}"{{end}}`,
		`<a class="tk-plan" href="{{$.PlanHref}}"`, `<span class="kit-end">`} {
		require.Contains(t, string(tasks), part)
	}
	entries, err := templateFS.ReadDir("templates")
	require.NoError(t, err)
	dead := regexp.MustCompile(`[".\s](tl-(row|mark|main|title|line|plan|act|proj)|plan-bar)[^\w-]`)
	for _, e := range entries {
		src, err := templateFS.ReadFile("templates/" + e.Name())
		require.NoError(t, err)
		require.Empty(t, dead.FindAllString(regexp.MustCompile(`(?s)\{\{/\*.*?\*/\}\}`).ReplaceAllString(string(src), ""), -1), e.Name())
	}
	require.Empty(t, dead.FindAllString(regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(consoleCSS), ""), -1), "a rule for a class no template writes")

	for name, track := range map[string]string{"plan_shared.html": `{{stepTrack .Track}}`, "plans.html": `{{stepTrack .PageTrack}}`} {
		src, err := templateFS.ReadFile("templates/" + name)
		require.NoError(t, err)
		require.Contains(t, string(src), track, name)
		require.NotContains(t, string(src), `style="width:{{.DonePct}}%"`, name)
	}
	require.Equal(t, kitProgressModel{Done: 100}, kitProgress(140, 30, ""), "the two shares are held to a hundred")
	require.Equal(t, kitProgressModel{}, kitProgress(-5, -1, ""))
}
