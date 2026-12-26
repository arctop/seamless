package console

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The entrance has a budget (plan:console-next G10, decision D9): whatever a
// page plays as it loads is over within motionEntranceMS, delays included, and
// what waits on the owner is legible in the first frame. The page used to fade
// in from nothing over 0.6s, block after block, so the first page of a tab
// was readable at 0.7 to 1.0s with its content there at 0.2s.
const motionEntranceMS = 250.0

// motionOnEvent lists every rule whose motion outlasts the entrance's budget,
// and the event it answers: none of these plays because a page loaded. The one
// exception to that, the sky's stars, says so.
var motionOnEvent = map[string]string{
	"a.brand .dot.on.ping::after":                            "an event on the live stream",
	".nav a.landed::before":                                  "a spark reached its section",
	".nav a.landed .ico":                                     "a spark reached its section",
	`body:has(.main[aria-busy="true"]) .nav-progress`:        "a page is in flight",
	".nav .count.bump":                                       "a sidebar count changed",
	".ix-row.ix-located":                                     "the owner located a row",
	".ix-row.ix-located > summary":                           "the owner located a row",
	".step.flash > .step-row, .step:target > .step-row":      "the owner jumped to a step",
	".ov2-evt.mom-glint.live-in":                             "a moment arrived over the live stream",
	".rail-item.mom-settle.live-in":                          "a plan shipped while the page was open",
	".now-moment.new":                                        "a moment arrived over the live stream",
	".now-confetti i":                                        "a record fell while the page was open",
	"#live-toast.show":                                       "something is said in the toast",
	".live-dot.ping::after":                                  "an event on the live stream",
	".mv2-bar .mv2-controls[data-open]":                      "the owner opened the filters on a phone",
	".bd-msg:target .bd-bubble, .bd-act:target .bd-act-body": "the owner followed a link to a message",
	".st.warm .dot":                                          "the sky: today's stars twinkle twice while in view, then rest; decoration over a chart that is already whole",
}

// motionVarMS is the largest value, in milliseconds, the markup gives a delay
// or duration the stylesheet reads from a custom property, by the keyframes
// that read it.
var motionVarMS = map[string]map[string]float64{
	"seam-fade":     {"--d": 53 * 12},              // charts.go: a calendar's 54 week columns, wave ms apart
	"chart-ring-in": {"--d": 0, "--t": ringSweepT}, // charts_marks.go: --d and --t share one sweep, so their sum is it
	"chart-rise":    {"--d": 23 * rhythmRise},      // charts_marks.go: a day's 24 columns
	"sky-twinkle":   {"--d": 0},                    // constellation.go: negative, a head start
}

// motionMS reads one CSS time: "120ms", ".5s", a --dur token, a markup
// variable, or one of these divided inside calc().
func motionMS(t *testing.T, tok, keyframes string) (float64, bool) {
	t.Helper()
	if m := regexp.MustCompile(`^calc\((.*) / ([\d.]+)\)$`).FindStringSubmatch(tok); m != nil {
		v, ok := motionMS(t, m[1], keyframes)
		by, err := strconv.ParseFloat(m[2], 64)
		require.NoError(t, err)
		return v / by, ok
	}
	if m := regexp.MustCompile(`^var\((--dur-[a-z]+)\)$`).FindStringSubmatch(tok); m != nil {
		def := regexp.MustCompile(regexp.QuoteMeta(m[1]) + `:\s*([\d.]+m?s)`).FindStringSubmatch(string(consoleCSS))
		require.NotNil(t, def, "%s is not defined", m[1])
		return motionMS(t, def[1], keyframes)
	}
	if m := regexp.MustCompile(`^var\((--[dt]|--cd)[,)]`).FindStringSubmatch(tok); m != nil {
		if m[1] == "--cd" { // now.html: the confetti's fall, 0.6 to 1s
			return 1000, true
		}
		v, ok := motionVarMS[keyframes][m[1]]
		require.True(t, ok, "motionVarMS does not say how long %s gets for @keyframes %s", m[1], keyframes)
		return v, true
	}
	if m := regexp.MustCompile(`^(-?[\d.]+)(ms|s)$`).FindStringSubmatch(tok); m != nil {
		v, err := strconv.ParseFloat(m[1], 64)
		require.NoError(t, err)
		if m[2] == "s" {
			v *= 1000
		}
		return v, true
	}
	return 0, false
}

// motionTop splits s at sep outside parentheses.
func motionTop(s string, sep byte) []string {
	var out []string
	depth, from := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
		case sep:
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[from:i]))
				from = i + 1
			}
		}
	}
	return append(out, strings.TrimSpace(s[from:]))
}

// motionPlay is one animation as a rule declares it.
type motionPlay struct {
	selector, keyframes string
	dur, delay, times   float64
}

func (p motionPlay) end() float64 { return p.delay + p.dur*p.times }

// motionPlays reads every animation the stylesheet plays. A delay declared on
// its own belongs to its own rule's animation, else to the rule above it.
func motionPlays(t *testing.T) []motionPlay {
	t.Helper()
	var out []motionPlay
	for _, r := range cssRules(t) {
		own := false
		for _, decl := range motionTop(r.body, ';') {
			prop, val, _ := strings.Cut(decl, ":")
			val = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(val), "!important"))
			switch strings.TrimSpace(prop) {
			case "animation":
				if val == "none" {
					continue
				}
				own = true
				for _, one := range motionTop(val, ',') {
					words := motionTop(one, ' ')
					p := motionPlay{selector: r.selector, keyframes: words[0], times: 1}
					seen := 0
					for _, w := range words[1:] {
						if ms, ok := motionMS(t, w, p.keyframes); ok {
							if seen == 0 {
								p.dur = ms
							} else {
								p.delay = ms
							}
							seen++
						} else if n, err := strconv.ParseFloat(w, 64); err == nil {
							p.times = n
						}
					}
					require.NotZero(t, seen, "%s: no duration in %q", r.selector, one)
					out = append(out, p)
				}
			case "animation-delay":
				require.NotEmpty(t, out, "%s delays nothing", r.selector)
				p := out[len(out)-1]
				if own {
					out = out[:len(out)-1]
				}
				ms, ok := motionMS(t, val, p.keyframes)
				require.True(t, ok, "%s: %q is no time", r.selector, val)
				p.selector, p.delay = r.selector, ms
				out = append(out, p)
			}
		}
	}
	require.Greater(t, len(out), 40, "the stylesheet's animations were read")
	return out
}

// Whatever plays because a page loaded is over within the budget, its delay
// counted. Anything longer names the event it answers, and an entry that no
// longer needs its place goes.
func TestMotionEntrance_EverythingOnLoadEndsInTime(t *testing.T) {
	long := map[string]bool{}
	for _, p := range motionPlays(t) {
		if p.end() <= motionEntranceMS+0.5 {
			continue
		}
		long[p.selector] = true
		require.Contains(t, motionOnEvent, p.selector, "%s plays %s for %.0f ms: what plays as a page loads ends within %.0f, delay included.\n"+
			"\tShorten it; or, if only an event starts it, name the event in motionOnEvent.", p.selector, p.keyframes, p.end(), motionEntranceMS)
	}
	for selector := range motionOnEvent {
		require.True(t, long[selector], "%s no longer outlasts the entrance: drop it from motionOnEvent", selector)
	}
}

// The page settles; it does not appear. Every word is there in the first
// frame: the entrance moves and never fades, no block waits for another, and
// the title, Needs you and the lists it leads stay where they are.
func TestMotionEntrance_NothingWaitsOrFades(t *testing.T) {
	var rules []cssRule
	for _, r := range cssRules(t) {
		if strings.Contains(r.selector, ".reveal") && strings.Contains(r.selector, ".main") {
			rules = append(rules, r)
		}
	}
	require.Len(t, rules, 1, "one rule moves the page, so no block has a delay of its own")
	require.Equal(t, ".reveal .main > div > :nth-child(n+2):not(a, button, .ov2-attn, .plan-board, .tl-list)", rules[0].selector)
	require.Equal(t, "animation: settle-in var(--dur-med) var(--ease-out);", strings.TrimSpace(rules[0].body))
	props := regexp.MustCompile(`([\w-]+)\s*:`).FindAllStringSubmatch(keyframesBody(t, "settle-in"), -1)
	require.Len(t, props, 1)
	require.Equal(t, "transform", props[0][1], "the entrance never fades a word")

	// The three blocks the rule leaves alone are the pages' own.
	for name, block := range map[string]string{
		"overview.html": `<section class="ov2-attn" id="needs"`,
		"plans.html":    `class="plan-board"`,
		"tasks.html":    `class="ml-list tl-list"`,
	} {
		require.Contains(t, lvTemplate(t, name), block, "what waits on the owner on %s", name)
	}
	// The check-in line is on every Overview: it is there, it does not arrive.
	for _, r := range cssRules(t) {
		if strings.HasPrefix(r.selector, ".checkin") || strings.HasPrefix(r.selector, ".login-") {
			require.NotContains(t, r.body, "animation", "%s", r.selector)
		}
	}

	// The count-up is part of the entrance and ends with it, and a title's own
	// count is written as it is.
	shell := string(shellJS)
	require.Contains(t, lvBody(t, shell, "function countUp() {"), "Math.min(1, (t - t0) / 200)")
	counted := regexp.MustCompile(`var COUNTED = '([^']+)';`).FindStringSubmatch(shell)
	require.NotNil(t, counted)
	for _, title := range []string{"mv2-count", "h1", "ov2-attn"} {
		require.NotContains(t, counted[1], title)
	}
}

// From page to page the content crosses over within 120 ms: the page behind
// the transition is ready, and cannot be pressed until it ends. It ends with
// its longest part, so the first rule sets every part's pace, those the
// browser fades by itself for 250 ms included. One rule says each part, so
// none is overridden further down.
func TestMotionTransition_IsShort(t *testing.T) {
	got := map[string][]string{}
	for _, r := range cssRules(t) {
		if strings.Contains(r.selector, "::view-transition") && !strings.Contains(r.body, "none") {
			got[r.selector] = append(got[r.selector], strings.TrimSpace(r.body))
		}
	}
	require.Equal(t, map[string][]string{
		"::view-transition-group(*)":  {"animation-duration: 120ms; animation-timing-function: var(--ease-out);"},
		"::view-transition-old(main)": {"animation: vt-out 60ms var(--ease-in-out) both;"},
		"::view-transition-new(main)": {"animation: vt-in 100ms var(--ease-out) both;"},
	}, got)
	require.Equal(t, 1, strings.Count(string(consoleCSS), "@keyframes vt-in"))
}

// What each loop said is said by a still mark now, which reads in a
// screenshot, with reduced motion and at a glance.
func TestMotionStill_MarksSayWhatTheLoopsSaid(t *testing.T) {
	marks := map[string][]string{
		// the step in progress: a heavier ring with a halo
		".step.doing .dot": {"border-color: var(--brand)", "box-shadow: 0 0 0 3px var(--brand-soft), inset 0 0 0 2px var(--brand)"},
		// today: a ring that stands off the cell, so it shows on any fill
		".mom-cal-cell.today": {"outline: 1px solid var(--brand)", "outline-offset: 1px"},
		// a live session: the green dot in its ring
		".sess-state.live": {"background: var(--ok)", "box-shadow: 0 0 0 4px var(--ok-soft)"},
		// the newest point: a halo around it
		".area-head-halo": {"transform: scale(2.4)", "opacity: .22"},
		// an agent mid-flight, and one that has cooled: a lit corner, green or gray
		`.now-agent[data-fresh="hot"]::before, .now-agent[data-fresh="warm"]::before`: {"conic-gradient(from 270deg,", "var(--orbit-c, var(--ok))"},
		`.now-agent[data-fresh="warm"]::before`:                                       {"--orbit-c: var(--muted)"},
		// a hot ten minutes and a streak: the flame, in the lit chip
		".now-hot.on":    {"color: var(--flow)", "background: var(--flow-soft)"},
		".mom-cal-ember": {"color: var(--brand)", "background: var(--brand-soft)"},
		// an empty stream that listens: two rings around the icon
		".ix-empty .empty-ico::before, .ix-empty .empty-ico::after": {"border: 1px solid", "opacity: .6"},
		".ls-star": {"opacity: .55"},
	}
	seen := map[string]bool{}
	for _, r := range cssRules(t) {
		want, ok := marks[r.selector]
		if !ok {
			continue
		}
		require.NotContains(t, r.body, "animation", "%s holds still", r.selector)
		if !strings.Contains(r.body, strings.SplitN(want[0], ":", 2)[0]) {
			continue // another rule of the same selector
		}
		for _, w := range want {
			require.Contains(t, r.body, w, "%s", r.selector)
		}
		seen[r.selector] = true
	}
	for selector := range marks {
		require.True(t, seen[selector], "%s has no still mark", selector)
	}
}

// A page in flight shows a bar that fills once and holds short of the end, so
// a slow answer still looks unfinished. Reduced motion cuts the filling short
// and keeps its last frame (the fill is both), so the bar shows there as well.
// The palette's icon dims until its answer lands.
func TestMotionLoading_SaysItIsNotDone(t *testing.T) {
	var bar, icon string
	for _, r := range cssRules(t) {
		switch r.selector {
		case `body:has(.main[aria-busy="true"]) .nav-progress`:
			bar = r.body
		case ".cmdk.loading .cmdk-input-row svg":
			icon = r.body
		}
	}
	require.Contains(t, bar, "opacity: 1;")
	require.Contains(t, bar, "animation: nav-progress 6s var(--ease-out) both;")
	ends := regexp.MustCompile(`to \{ transform: scaleX\((\.\d+)\); \}`).FindStringSubmatch(keyframesBody(t, "nav-progress"))
	require.NotNil(t, ends)
	short, err := strconv.ParseFloat(ends[1], 64)
	require.NoError(t, err)
	require.Less(t, short, 0.95, "a bar at its end reads as done")
	require.Contains(t, icon, "opacity: 0.35;")
	require.NotContains(t, icon, "animation")
}

// Everything the console moves with stays on the compositor, a changed count's
// beat included: it grows and wears no color, since coral counts what the
// owner acts on now.
func TestMotionEntrance_StaysOnTheCompositor(t *testing.T) {
	for _, name := range []string{"settle-in", "rise-in", "vt-in", "vt-out", "nav-progress", "live-bump", "live-in", "sky-rise"} {
		for _, m := range regexp.MustCompile(`([\w-]+)\s*:`).FindAllStringSubmatch(keyframesBody(t, name), -1) {
			require.Contains(t, []string{"transform", "opacity"}, m[1], "@keyframes %s animates %s", name, m[1])
		}
	}
}

// The stylesheet is not the only place a loop can start: no script, no
// template and not the tab's icon, which Firefox animates, starts one either.
func TestMotion_NoScriptOrTemplateLoops(t *testing.T) {
	loop := regexp.MustCompile(`repeatCount\s*=|iterations\s*:|animation[^;"']*\binfinite\b|animation-iteration-count`)
	read := 0
	for _, dir := range []string{"templates", "static"} {
		require.NoError(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !(strings.HasSuffix(path, ".html") || strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".svg")) {
				return err
			}
			read++
			src, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Empty(t, loop.FindString(string(src)), "%s starts motion that may not end", path)
			return nil
		}))
	}
	require.Greater(t, read, 40)
}
