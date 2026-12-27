package console

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/plans"
)

// ksLayer is what one cascade layer holds, over every stylesheet, comments
// left out.
func ksLayer(t *testing.T, layer string) string {
	t.Helper()
	var b strings.Builder
	for _, it := range kitTopLevel(t, regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(consoleCSS), "")) {
		if it.prelude == "@layer "+layer {
			b.WriteString(it.body)
		}
	}
	return b.String()
}

// ksTemplate is a template's source without its comments.
func ksTemplate(t *testing.T, name string) string {
	t.Helper()
	src, err := templateFS.ReadFile("templates/" + name)
	require.NoError(t, err)
	return regexp.MustCompile(`(?s)\{\{-?\s*/\*.*?\*/\s*-?\}\}`).ReplaceAllString(string(src), "")
}

// ksDead finds the private classes the kit's parts replaced, the plan card's
// head and Tasks' frame, where one is written as a class: in a class
// attribute, or in a selector. (tl-foot and plan-approve live on as an id
// and a form's name, which are no look.)
var ksDead = regexp.MustCompile(`(class="([^"]*\s)?|\.)(plan-(head|slug|proj|tok|narrative)|prog|ready-n|tl-(pills|group|fold|foot|pager|more|none))[^\w-]`)

// A plan's card is drawn from the kit's parts: its title, its marks as
// chips in each status's tone, the way to its narrative, and Approve as the
// kit's button; its own are its head's frame, its figure, its track and the
// quiet line with the plan's name to copy and its project. Each keeps the
// attribute a script, a key or a test finds it by.
func TestKitSlices_ThePlanCardsHeadIsDrawnFromTheKit(t *testing.T) {
	card := ksTemplate(t, "plan_shared.html")
	for _, part := range []string{
		`<header class="wk-plan-hd">`,
		`<h3 class="kit-title"><a href="{{.Href}}" data-no-panel>{{.TitleHTML}}</a></h3>`,
		`<button type="button" class="copy-btn id-chip" data-copy="plan:{{.Slug}}" title="Copies the plan's tag, the form an agent takes">{{if .HasNote}}<span class="mono">plan:{{.Slug}}</span>{{else}}<span>copy tag</span>{{end}}</button>`,
		`<a href="{{.ProjectHref}}" data-plan-project="{{.ProjectLabel}}">`,
		`<span data-plan-project="{{.ProjectLabel}}">`,
		`<span class="kit-sub" data-plan-tok title="`,
		`<span class="kit-chip is-{{kitTone (planTone $.Status)}} is-fill" data-plan-status="{{$.Status}}">`,
		`<span class="kit-chip is-plain is-fill" data-stalled title="`,
		`<a class="kit-chip is-plain is-fill" href="/console/gardener"`,
		`<a class="kit-link" href="/console/notes/{{.NoteID}}" data-plan-narrative`,
		`<button class="kit-btn is-24" data-row-key="a" aria-keyshortcuts="a" type="submit" data-confirm="Approve this plan?`,
		`<span class="wk-plan-num" data-plan-summary>`,
		`{{stepTrack .Track}}`,
		`<span class="kit-chip is-brand is-fill" title="Changed since you caught up">new</span>`,
	} {
		require.Contains(t, card, part)
	}
	// The plan's page and the shipped fold write the same parts.
	page := ksTemplate(t, "plans.html")
	for _, part := range []string{
		`<span class="kit-tag is-bare" title="The plan's tag, the form an agent takes: copy it">plan:{{.Row.Slug}}`,
		`<span class="kit-chip is-{{kitTone (planTone $.Plan.Card.Status)}} is-fill" data-plan-status="{{$.Plan.Card.Status}}">`,
		`<span class="kit-chip is-{{kitTone $.StateTone}} is-fill" data-plan-state="{{$.Plan.Card.State}}">`,
		`<button type="button" class="copy-btn id-chip" data-copy="plan:{{.Slug}}" title="Copies the plan's tag, the form an agent takes"><span class="mono">plan:{{.Slug}}</span></button>`,
		`<span class="kit-tag is-plain">{{icon "folder-tree"}}{{.Project}}</span>`,
	} {
		require.Contains(t, page, part)
	}
	// The off-plan card of a project's tab has the same head.
	require.Contains(t, ksTemplate(t, "projectdetail.html"), `<div class="kit-head is-item">
      {{icon "list-checks"}}<h2 class="kit-title">Off-plan tasks</h2>
      <span class="kit-sub" data-open-tally>`)
}

// Tasks' frame is the kit's list frame: one card of groups, each under a
// group head with its gloss and its count, a line for an empty group, a foot
// when more wait, and the list's foot with its pager as the kit's buttons.
// The ids the pills, the keys and a live refresh land on are unchanged.
func TestKitSlices_TasksFrameIsDrawnFromTheKit(t *testing.T) {
	tasks := ksTemplate(t, "tasks.html")
	for _, part := range []string{
		`<section class="kit-sec is-list tl-list" id="tl-list" aria-label="Tasks" data-ml-list data-rows>`,
		`<details class="kit-group" id="tl-g-{{.Key}}" data-group="{{.Key}}"{{if .Open}} open{{end}}>`,
		`<summary class="kit-head is-group"><h2>{{.Label}}</h2><span class="kit-gloss">{{.Gloss}}</span><span class="kit-count">`,
		`<section class="kit-group" id="tl-g-{{.Key}}" data-group="{{.Key}}" aria-labelledby="tl-gh-{{.Key}}">`,
		`<header class="kit-head is-group"><h2 id="tl-gh-{{.Key}}">{{.Label}}</h2><p class="kit-gloss">{{.Gloss}}`,
		`</p><span class="kit-count">{{if .More}}{{len .Rows}} of {{end}}{{.Total}}</span></header>`,
		`<p class="kit-empty">Nothing ready to pick up`,
		`<p class="kit-foot tk-more"><span>{{.More}} {{.MoreWord}} &middot; <a href="{{.MoreHref}}" data-seam-query data-group-more{{if eq .Key "ready"}} data-ready-more{{end}}>show them</a></span></p>`,
		`<footer class="kit-foot is-bar" id="tl-foot">`,
		`<span class="kit-end" data-seam-query data-closed-pager>`,
		`<a class="kit-btn is-32" href="{{.}}" rel="next">Older{{icon "chevron-right"}}</a>`,
		`<span class="kit-chip is-brand is-fill" data-since-new title="{{.}}">new</span>`,
	} {
		require.Contains(t, tasks, part)
	}
}

// The private classes those parts replaced are gone from every template and
// from every stylesheet, their rules with them. The control: the search sees
// such a class where one stands.
func TestKitSlices_TheReplacedClassesAreGone(t *testing.T) {
	entries, err := templateFS.ReadDir("templates")
	require.NoError(t, err)
	require.Greater(t, len(entries), 40)
	for _, e := range entries {
		require.Empty(t, ksDead.FindAllString(ksTemplate(t, e.Name()), -1), e.Name())
	}
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(consoleCSS), "")
	require.Empty(t, ksDead.FindAllString(css, -1), "a rule for a class no template writes")
	for _, still := range []string{`<div class="plan-head">`, `<span class="x prog" data-plan-summary>`, `.plan-card .plan-head .prog {`, `<p class="tl-more">`, `.tl-fold > summary {`} {
		require.NotEmpty(t, ksDead.FindAllString(still, -1), still)
	}
	require.Empty(t, ksDead.FindAllString(`<footer class="kit-foot is-bar" id="tl-foot">`, -1), "an id is no class")
}

// Each variant these slices added has its rule in the kit layer, the chip
// has a ground for every tone that has one, and the tag keeps its pill under
// its old name. What a screen says over a kit part stands in the screen
// layer: the off-plan card's quiet glyph was a legacy rule, which no weight
// would let win over the kit's.
func TestKitSlices_TheNewVariantsAreStyledInTheKitLayer(t *testing.T) {
	kit := ksLayer(t, "kit")
	for _, sel := range []string{".kit-head.is-item {", ".kit-head.is-item .kit-title {", ".kit-head.is-group {", ".kit-sec.is-list {",
		".kit-group + .kit-group {", "details.kit-group > summary {", ".kit-group > .kit-empty {", ".kit-group > .kit-foot {", ".kit-foot.is-bar {",
		".kit-chip.is-fill {", ".kit-tag.is-plain {", ".kit-tag.is-bare {", ".kit-link {"} {
		require.Contains(t, kit, "\n"+sel, "%s has no rule in the kit layer", sel)
	}
	for tone, soft := range map[string]string{"ok": "good", "wait": "wait", "danger": "broken", "brand": "active"} {
		require.Contains(t, kit, ".kit-chip.is-"+tone+".is-fill { background: var(--role-"+soft+"-soft); }")
	}
	require.Contains(t, kit, ".kit-chip.is-fill { background: var(--role-plain-soft); }")
	require.Regexp(t, `\.kit-tag:not\(\.is-bare\) \{[^}]*border-radius: var\(--radius-pill\);[^}]*color: var\(--brand-strong\);`, kit)

	glyph := ".offplan-card > .kit-head > .ico { color: var(--muted); }"
	require.Contains(t, ksLayer(t, "screen"), glyph)
	require.NotContains(t, ksLayer(t, "legacy"), ".offplan-card > .kit-head")
	require.NotContains(t, kit, ".offplan-card")
}

// Under a coarse pointer the kit's button is 44 px tall, as the button it
// replaces is: Approve on a plan's card is pressed with a finger too. The
// floor is the Touch block's, whose !important a later layer cannot undo.
func TestKitSlices_TheKitButtonKeepsTheTouchFloor(t *testing.T) {
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(coreCSS), "")
	touch := regexp.MustCompile(`(?s)@media \(pointer: coarse\) \{.*?\n\}`).FindString(css)
	require.NotEmpty(t, touch)
	floor := regexp.MustCompile(`(?s)([^{}]*)\{ min-height: 44px !important; \}`).FindStringSubmatch(touch)
	require.NotNil(t, floor)
	names := map[string]bool{}
	for _, sel := range strings.Split(floor[1], ",") {
		names[strings.TrimSpace(sel)] = true
	}
	require.True(t, names[".btn"], "the search reads the floor's list")
	require.True(t, names[".kit-btn"], "the kit's button is not under the touch floor")
	require.False(t, names[".kit-chip"])
	require.Contains(t, ksLayer(t, "legacy"), ".btn, .kit-btn, .ract,", "the floor stands in legacy, where its !important wins over the kit's own height")
}

// kitTone gives the chip's tone for each tone word the views still name, and
// a word it does not know fails the render.
func TestKitSlices_KitToneMapsTheOlderToneWords(t *testing.T) {
	for word, tone := range kitToneOf {
		require.True(t, kitTones[tone], "%q maps to %q, which is no tone of the chip", word, tone)
	}
	for _, status := range []string{plans.StatusApproved, plans.StatusShipped, plans.StatusPresented, plans.StatusDraft, plans.StatusAbandoned, ""} {
		_, err := kitTone(planTone(status))
		require.NoError(t, err, "a plan that is %q", status)
	}
	for _, state := range []string{planStateNeeds, planStateInProgress, planStateReady, planStateShipped, ""} {
		_, word := planStateWords(state)
		_, err := kitTone(word)
		require.NoError(t, err, "a plan whose state is %q", state)
	}
	for word, want := range map[string]string{"": "plain", "ok": "ok", "warn": "wait", "danger": "danger", "brand": "brand", "accent": "brand", "faint": "quiet"} {
		got, err := kitTone(word)
		require.NoError(t, err)
		require.Equal(t, want, got, word)
	}
	got, err := kitPart(t, `<span class="kit-chip is-{{kitTone "warn"}} is-fill">awaiting approval</span>`)
	require.NoError(t, err)
	require.Equal(t, `<span class="kit-chip is-wait is-fill">awaiting approval</span>`, got)
	_, err = kitPart(t, `<span class="kit-chip is-{{kitTone "amber"}}">x</span>`)
	require.Error(t, err)
}
