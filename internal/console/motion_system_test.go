package console

import (
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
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
		require.Contains(t, text, `<span class="sys-nm">`+p.Label+`</span><span class="sys-line">`+p.HeroLine()+`</span><span class="sys-st">`+p.StateWord()+`</span></summary>`)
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
