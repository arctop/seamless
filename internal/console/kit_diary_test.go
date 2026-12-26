package console

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// kdDead finds the Diary's private classes the kit's parts replaced, where
// one is written as a class: in a class attribute, or in a selector.
var kdDead = regexp.MustCompile(`(class="([^"]*\s)?|\.)dy-(panel-head|panel-note|section-h|none|badge)[^\w-]`)

// The Diary's section heads are the kit's head in a card that has its own
// padding (is-inset), each with the id its panel is labeled by and its gloss
// at its end; the head over the work wears the serif title (is-title).
func TestKitDiary_TheHeadsAreTheKitsHead(t *testing.T) {
	diary := ksTemplate(t, "diary.html")
	for _, part := range []string{
		`<header class="kit-head is-inset"><h2 id="dy-rhythm-h">Day rhythm</h2><p class="kit-gloss">busy time by hour, by agent</p></header>`,
		`<header class="kit-head is-inset is-title"><h2>What was worked on</h2></header>`,
		`<header class="kit-head is-inset"><h2>Agents</h2><p class="kit-gloss">model tokens</p></header>`,
		`<header class="kit-head is-inset"><h2>Token mix</h2><p class="kit-gloss">cache reads count as model tokens</p></header>`,
		`<header class="kit-head is-inset"><h2>Projects</h2><p class="kit-gloss">by {{.RankedBy}}</p></header>`,
		`<header class="kit-head is-inset"><h2 id="dy-closed-h">Tasks closed</h2></header>`,
		`<header class="kit-head is-inset"><h2 id="dy-kept-h">Kept</h2>{{with .KeptSummary}}<p class="kit-gloss">{{.}}</p>{{end}}</header>`,
		`<header class="kit-head is-inset"><h2 id="dy-moments-h">Moments</h2></header>`,
	} {
		require.Contains(t, diary, part)
	}
	require.Equal(t, 8, strings.Count(diary, `class="kit-head is-inset`), "every head of the Diary")
	// A panel is still named by its head.
	for _, id := range []string{"dy-rhythm-h", "dy-closed-h", "dy-kept-h", "dy-moments-h"} {
		require.Contains(t, diary, `aria-labelledby="`+id+`"`)
		require.Equal(t, 1, strings.Count(diary, `<h2 id="`+id+`">`), id)
	}
}

// A panel with nothing in it, and a day whose work did not stand out, say so
// with the kit's empty line.
func TestKitDiary_TheEmptyLinesAreTheKitsEmptyLine(t *testing.T) {
	diary := ksTemplate(t, "diary.html")
	for _, part := range []string{
		`<p class="kit-empty is-inset">{{if .Also.Head}}Nothing stood out: the day's work is listed below.{{else if .Short.Count}}Only short sessions: they are folded below.{{else}}Nothing stood out.{{end}}</p>`,
		`<p class="kit-empty is-inset">No model tokens recorded for this day.</p>`,
		`<p class="kit-empty is-inset">No busy time or tokens recorded yet.</p>`,
		`<p class="kit-empty is-inset">No task was closed as done.</p>`,
		`<p class="kit-empty is-inset">Nothing was written down.</p>`,
	} {
		require.Contains(t, diary, part)
	}
	require.Equal(t, 5, strings.Count(diary, `class="kit-empty`))
}

// A state on the Diary is the kit's chip in the tone of its word: a thread
// that shipped or is flagged, a task's end state, an item's mark, a moment's
// verdict, a session in more than one thread. The three chips that stay are
// other screens' parts, drawn here as there: the account label, a mishap's
// type and (built in diary.go) a session's flag.
func TestKitDiary_TheChipsAreTheKitsChip(t *testing.T) {
	diary := ksTemplate(t, "diary.html")
	for _, part := range []string{
		`{{- if .Shipped}}<span class="kit-chip is-ok is-fill">{{icon "flag"}}shipped</span>{{end}}`,
		`{{- if .Pinned}}<span class="kit-chip is-plain is-fill" title="A flagged session keeps this in the spotlight">{{icon "flag"}}flagged</span>{{end}}`,
		`<span class="kit-chip is-{{kitTone .Tone}} is-fill">{{.To}}</span>`,
		`{{with .Mark}}<span class="kit-chip is-{{kitTone $.Tone}} is-fill">{{.}}</span>{{end}}`,
		`{{.Link}}<span class="kit-chip is-ok is-fill">shipped</span>`,
		`{{.Link}}<span class="kit-chip is-{{kitTone .Tone}} is-fill">{{.Mark}}</span>`,
		`<span class="kit-chip is-quiet" title="This session is in more than one thread and counts in full in each">shared</span>`,
	} {
		require.Contains(t, diary, part)
	}
	older := regexp.MustCompile(`class="(badge|kind)[ "][^>]*>`).FindAllString(diary, -1)
	require.Equal(t, []string{
		`class="badge mishap-type" data-mishap-type="{{.}}">`,
		`class="kind faint" data-account="{{.}}" title="Written by a restricted local account (peer_auth.restricted)">`,
	}, older, "an older chip the Diary's template still writes")

	// Every tone word a Diary view can name has a chip tone, so no day fails
	// to render: a task's end state, a trial's outcome, a flag's verdict.
	for _, status := range []string{string(core.TaskOpen), string(core.TaskInProgress), string(core.TaskDone), string(core.TaskDropped), "proposed", ""} {
		_, err := kitTone(taskTone(status))
		require.NoError(t, err, "a task that ended the day %q", status)
	}
	for _, outcome := range []core.TrialOutcome{core.OutcomePass, core.OutcomeFail, core.OutcomePartial, core.OutcomeInconclusive, "free-form"} {
		_, err := kitTone(outcomeTone(string(outcome)))
		require.NoError(t, err, "a trial that ended %q", outcome)
	}
	for _, verdict := range []core.SessionVerdict{core.VerdictGood, core.VerdictBad, core.VerdictNotable, core.VerdictNone} {
		_, err := kitTone(verdictTone(verdict))
		require.NoError(t, err, "a session flagged %q", verdict)
	}
}

// The private classes those parts replaced are gone from every template and
// from every stylesheet, their rules with them. The control: the search sees
// such a class where one stands, and not a class that only begins like one.
func TestKitDiary_TheReplacedClassesAreGone(t *testing.T) {
	entries, err := templateFS.ReadDir("templates")
	require.NoError(t, err)
	require.Greater(t, len(entries), 40)
	for _, e := range entries {
		require.Empty(t, kdDead.FindAllString(ksTemplate(t, e.Name()), -1), e.Name())
	}
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(consoleCSS), "")
	require.Empty(t, kdDead.FindAllString(css, -1), "a rule for a class no template writes")
	for _, still := range []string{`<header class="dy-panel-head">`, `<span class="dy-panel-note">`, `<p class="dy-none">`, `<h2 class="dy-section-h">`,
		`<span class="badge ok dy-badge">`, `.dy-panel-head h2, .dy-also h3 {`, `.dy-badge .ico {`, "\n.dy-none {"} {
		require.NotEmpty(t, kdDead.FindAllString(still, -1), still)
	}
	for _, kept := range []string{`<section class="dy-panel dy-moments" aria-labelledby="dy-moments-h">`, `<p class="dy-panel-foot">`, "\n.dy-panel {", ".dy-panel-foot > .ico {"} {
		require.Empty(t, kdDead.FindAllString(kept, -1), kept)
	}
}

// The inset variant has its rules in the kit layer of the core, where a
// second screen finds them; the Diary's own file only places a kit part, in
// its screen layer, and redraws none.
func TestKitDiary_TheInsetVariantIsStyledInTheKitLayer(t *testing.T) {
	kit := ksLayer(t, "kit")
	for _, sel := range []string{".kit-head.is-inset {", ".kit-head.is-inset > .kit-gloss {", ".kit-head.is-title h2 {", ".kit-empty.is-inset {"} {
		require.Contains(t, kit, "\n"+sel, "%s has no rule in the kit layer", sel)
		require.NotContains(t, ksLayer(t, "legacy"), sel)
		require.NotContains(t, ksLayer(t, "screen"), sel)
	}
	require.Regexp(t, `\.kit-head\.is-inset \{[^}]*padding: 0;[^}]*border: 0;[^}]*background: none; \}`, kit, "no band and no rule")
	require.Contains(t, kit, ".kit-empty.is-inset { padding: 0; }")

	own := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(staticFiles["screen-diary.css"].body), "")
	var placed []string
	for _, it := range kitTopLevel(t, own) {
		for _, line := range strings.Split(it.body, "\n") {
			if strings.Contains(line, ".kit-") {
				require.Equal(t, "@layer screen", it.prelude, "a rule over a kit part stands in the screen layer: %s", line)
				placed = append(placed, strings.TrimSpace(line))
			}
		}
	}
	require.Equal(t, []string{".dy-spot > .kit-head { margin: 2px 0 -2px; }", ".dy-item-main > .kit-chip { margin-left: 7px; }"}, placed,
		"the Diary places a kit part (a margin) and draws none")
}
