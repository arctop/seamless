package console

import (
	"context"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
)

// System opens on its list (plan:console-next G10, decision D9): every part
// with its state, its figure and its details in the page, whole with scripts
// off. The 3D view is behind a button the page's own script shows.
func TestMotionSystem_TheListIsThePage(t *testing.T) {
	_, mux := newConsoleFeatures(t, config.Features{})
	page := getPeek(t, mux, "/console/settings?s=system").Body.String()
	d := systemJSON(t, mux)
	require.Less(t, strings.Index(page, `id="sys-stage"`), strings.Index(page, `class="sys-index"`), "a chosen view stands above the list, as it did")

	ids := map[string]bool{}
	for _, m := range regexp.MustCompile(` id="(part-[a-z0-9]+)"`).FindAllStringSubmatch(page, -1) {
		require.False(t, ids[m[1]], "%s is in the page twice", m[1])
		ids[m[1]] = true
	}
	require.Len(t, ids, len(d.Parts))
	for _, p := range d.Parts {
		at := strings.Index(page, `<li id="row-`+p.ID+`" data-state="`+p.Swatch()+`">`)
		require.NotEqual(t, -1, at, "%s has a row, keyed for the live morph", p.ID)
		row := page[at : at+strings.Index(page[at:], "</details></li>")]
		text := html.UnescapeString(row)
		require.Contains(t, text, `<span class="sys-nm">`+p.Label+`</span><span class="sys-line">`+p.HeroLine()+`</span><span class="sys-st" title="`+p.StateTitle()+`">`+p.StateWord()+`</span></summary>`)
		require.Contains(t, text, p.What, "%s: what it does", p.ID)
		for _, m := range p.Metrics {
			require.Contains(t, text, `<dt>`+m.Label+`</dt><dd>`+m.Value, p.ID)
		}
		for _, f := range p.Facts {
			require.Contains(t, text, `<dt>`+f.Label+`</dt><dd>`+f.Value+`</dd>`, p.ID)
		}
		if p.TurnOn != nil {
			require.Contains(t, text, "<h3>Turn it on</h3><p>"+p.TurnOn.Text+"</p>", p.ID)
		}
		if p.Href != "" {
			require.Contains(t, text, `<a class="sys-go" href="`+p.Href+`">`, p.ID)
		}
		for _, other := range p.Talks {
			require.Contains(t, row, `<a class="sys-chip" href="#part-`+other+`">`, "%s links what it works with", p.ID)
			require.True(t, ids["part-"+other], "%s links %s, which has no row", p.ID, other)
		}
	}
	require.Contains(t, page, `id="sys-3d" aria-pressed="false" aria-controls="sys-stage" hidden>`, "a button that needs a script is not offered without one")
}

// What needs the owner leads the list: each part marked as needing attention
// says why and offers the link that mends or explains it, above the rings.
// The parts that are off fold under each ring's running ones, named on the
// fold; each keeps its row and its id inside it, so a link to it still lands.
func TestMotionSystem_WhatNeedsYouLeadsAndOffFolds(t *testing.T) {
	mux, svc := sfService(t, Config{})
	quiet := getPeek(t, mux, "/console/settings?s=system").Body.String()
	require.NotContains(t, quiet, `id="sys-attention"`, "nothing needs the owner: no band")

	id, err := svc.cfg.Events.Record(context.Background(), core.Event{Kind: core.EventHookError, Payload: map[string]any{"error": "x", "hook": "session-start", "call": "c1"}})
	require.NoError(t, err)
	page := getPeek(t, mux, "/console/settings?s=system").Body.String()
	band := lvBetween(t, page, `<section class="sys-attn" id="sys-attention"`, `</section>`)
	require.Contains(t, band, `>1 part needs you</h2>`)
	require.Contains(t, band, `<li id="attn-hooks"><a class="sys-attn-nm" href="#part-hooks">Hooks</a>`+
		`<span class="sys-attn-why">1 hook call failed in the last 24 hours, the latest just now. 1 agent may have started without its briefing.</span>`+
		`<a class="sys-attn-fix" href="/console/events/`+id+`">Read the latest<svg`)
	require.Less(t, strings.Index(page, `id="sys-attention"`), strings.Index(page, `class="sys-index"`), "before the list")
	require.Contains(t, page, `<p class="sys-why">1 hook call failed in the last 24 hours`, "and the part's own row says it too, where its details are")

	d := systemJSON(t, mux)
	folded := 0
	for _, ring := range d.Rings() {
		at := strings.Index(page, `<section class="sys-ring" id="ring-`+ring+`">`)
		require.NotEqual(t, -1, at, ring)
		sec := page[at : at+strings.Index(page[at:], "</section>")]
		fold := strings.Index(sec, `<details class="sys-offs">`)
		off := d.RingOff(ring)
		require.Equal(t, len(off) > 0, fold != -1, "%s: a fold only where a part is off", ring)
		if fold != -1 {
			require.Contains(t, html.UnescapeString(sec[fold:]), `</span>`+plural(len(off), "off", "off")+`: `+d.OffNames(ring)+`</summary>`, "%s: the fold names what it holds", ring)
		}
		for _, p := range d.RingParts(ring) {
			row := strings.Index(sec, `<li id="row-`+p.ID+`" `)
			require.NotEqual(t, -1, row, p.ID)
			if p.State == partOff || p.State == partAbsent {
				require.Greater(t, row, fold, "%s is off: inside the fold", p.ID)
				folded++
			} else {
				require.True(t, fold == -1 || row < fold, "%s runs: above the fold", p.ID)
			}
		}
	}
	require.Positive(t, folded, "the fixture has parts that are off")
}

// The choice is this browser's (localStorage), and the scene's script and data
// are asked for only while the view is on: on a visit that opens with it on,
// or when it is turned on.
func TestMotionSystem_TheSceneIsAChoice(t *testing.T) {
	tpl := lvTemplate(t, "system.html")
	require.Equal(t, 1, strings.Count(tpl, `{{static "orrery.js"}}`), "named once, in data-scene")
	require.NotContains(t, tpl, `<script src=`, "the page's own scripts aside, which lvTemplate reads in place")
	require.Contains(t, tpl, "<script>\ntry { if (localStorage.getItem('seamless-system-view') === '3d') document.getElementById('sys-stage').hidden = false; } catch (e) {}\n</script>",
		"a kept choice opens before the page is painted")
	require.Contains(t, tpl, "var KEY = 'seamless-system-view';")

	ask := lvBody(t, tpl, "function ask() {")
	lvInOrder(t, ask, "if (asked || stage.hidden) return;", "asked = true;", "code.src = stage.getAttribute('data-scene');",
		"fetch('/console/system?format=json'", "window.SeamlessScene.mount(got[0])", ".catch(failed)")
	require.Equal(t, 1, strings.Count(tpl, "data-scene')"), "only ask names the script")
	require.Equal(t, 1, strings.Count(tpl, "fetch("), "only ask reads the data")
	lvInOrder(t, tpl, "stage.hidden = !stage.hidden;", "localStorage.setItem(KEY, stage.hidden ? 'list' : '3d')", "ask();")

	src, err := os.ReadFile(filepath.Join("static", "orrery.js"))
	require.NoError(t, err)
	js := string(src)
	require.Contains(t, js, "window.SeamlessScene.mount = function (data) {", "loading the script starts nothing by itself")
	require.Contains(t, js, "if (!w || !h) return; // the view is put away")
	require.Contains(t, js, "if (!b || stage.hidden || b.parentNode.open) return;", "a row drives the view only while it shows, and closing a row only closes it")
}

// Coral counts what the owner acts on now, so the deck's doors do not wear it.
func TestMotionSystem_TheDoorsAreNotCoral(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("static", "orrery.js"))
	require.NoError(t, err)
	require.NotRegexp(t, regexp.MustCompile(`--pop\b|'pop'|pal\.pop|\bpop:`), string(src))
	require.Equal(t, 6, strings.Count(string(src), "ring: 'doors', a: "), "the doors")
	require.Equal(t, 6, strings.Count(string(src), "hue: 'ink'"), "every door in ink")
	require.Contains(t, string(src), "var HUE = { doors: 'var(--ink-2)',")
}

func TestMotionSystem_HeroLine(t *testing.T) {
	for _, c := range []struct {
		state string
		hero  systemStat
		want  string
	}{
		{partOn, systemStat{Value: "100", Label: "tool calls in the last 24 hours"}, "100 tool calls in the last 24 hours"},
		{partWarn, systemStat{Value: "1", Label: "writes held for you"}, "1 write held for you"},
		{partIdle, systemStat{Value: "1", Label: "memories retired in the last 24 hours"}, "1 memory retired in the last 24 hours"},
		{partOn, systemStat{Value: "1", Label: "events in the last 24 hours"}, "1 event in the last 24 hours"},
		{partIdle, systemStat{Value: "0", Label: "requests waiting for you"}, "0 requests waiting for you"},
		{partOn, systemStat{Value: "98.5", Unit: "%", Label: "of memories and notes have a vector"}, "98.5% of memories and notes have a vector"},
		{partOn, systemStat{Value: "18.8 MB", Label: "seam.db on disk, with its write-ahead log"}, "18.8 MB seam.db on disk, with its write-ahead log"},
		{partWarn, systemStat{Value: "v0.9.1", Label: "is available"}, "v0.9.1 is available"},
		{partOff, systemStat{Value: "Off", Label: "peer_auth is not configured"}, "peer_auth is not configured"},
		{partIdle, systemStat{Value: "Ready", Label: "answers at /api/a2a"}, "Ready: answers at /api/a2a"},
		{partOn, systemStat{Label: "nothing to say"}, "nothing to say"},
	} {
		require.Equal(t, c.want, systemPart{State: c.state, Hero: c.hero}.HeroLine())
	}
	require.Equal(t, partOff, systemPart{State: partAbsent}.Swatch())
	require.Equal(t, partWarn, systemPart{State: partWarn}.Swatch())
}

// A part that is on and still says for how long, never a bare "Quiet" beside
// a figure of the whole day: the minute of its newest event in the spark's
// window, or the whole window and more. Its tooltip says what the word means.
func TestSystem_AnIdlePartSaysForHowLong(t *testing.T) {
	spark := func(agos ...int) *partActivity {
		a := &partActivity{spark: make([]int, systemSparkMinutes)}
		for _, ago := range agos {
			a.spark[len(a.spark)-1-ago]++
		}
		return a
	}
	require.Equal(t, "3 min", spark(3, 17).idleFor(), "the newest event counts")
	require.Equal(t, "1 min", spark(0).idleFor(), "never zero minutes")
	require.Equal(t, fmt.Sprintf("%d min", systemSparkMinutes-1), spark(systemSparkMinutes-1).idleFor())
	require.Equal(t, fmt.Sprintf("%d+ min", systemSparkMinutes), spark().idleFor(), "nothing in the window")
	require.Equal(t, fmt.Sprintf("%d+ min", systemSparkMinutes), (*partActivity)(nil).idleFor())

	idle := systemPart{State: partIdle, IdleFor: "3 min"}
	require.Equal(t, "Idle 3 min", idle.StateWord())
	require.Equal(t, "On. Nothing has come through it for 3 minutes; its figure counts the whole day", idle.StateTitle())
	require.Contains(t, systemPart{State: partIdle, IdleFor: "1 min"}.StateTitle(), "for a minute;")
	require.Equal(t, "Idle", systemPart{State: partIdle}.StateWord(), "a part no event times says only that it waits")
	require.Equal(t, "On, and waiting to be used", systemPart{State: partIdle}.StateTitle())
	require.Equal(t, "Running", systemPart{State: partOn, IdleFor: "3 min"}.StateWord())
	require.Equal(t, "Needs you", systemPart{State: partWarn}.StateWord(), "the console's words for what waits on the owner")
	for _, state := range []string{partOn, partIdle, partWarn, partOff, partAbsent} {
		p := systemPart{State: state}
		require.NotContains(t, p.StateWord()+p.StateTitle(), "Quiet", state)
		require.NotEmpty(t, p.StateTitle(), state)
	}

	// A figure below ten thousand is grouped as every other count is.
	require.Equal(t, "999", countWord(999))
	require.Equal(t, "2,207", countWord(2207))
	require.Equal(t, compactNum(43000), countWord(43000))
}
