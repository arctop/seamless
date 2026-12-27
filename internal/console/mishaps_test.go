package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// msFleet seeds a session, a memory, and five mishaps: three typed (one
// naming the memory), and two from before types -- a description alone, and
// a description with item_ids -- plus one typed report nine days old in the
// global scope.
type msFleet struct {
	sess, memID                                     string
	trap, trapLinked, target, plain, linked, oldFab string
}

func seedMishapFleet(t *testing.T, db *sql.DB) msFleet {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	var f msFleet
	f.sess = mustID(t)
	require.NoError(t, store.CreateSession(ctx, db, core.Session{
		ID: f.sess, Name: "cc/mishap-review", ProjectSlug: "demo", Status: core.SessionCompleted,
		Ambient: true, Model: "claude-fable-5", CreatedAt: now, UpdatedAt: now,
	}))
	f.memID = mustID(t)
	insertMemoryRow(t, db, f.memID, "zsh-equals-expansion", "")
	rec := events.NewRecorder(db)
	at := func(d time.Duration) time.Time { return now.Add(-d) }
	record := func(project string, ts time.Time, payload map[string]any) string {
		id, err := rec.Record(ctx, core.Event{Kind: core.EventAgentMishap, SessionID: f.sess, ProjectSlug: project, TS: ts, Payload: payload})
		require.NoError(t, err)
		return id
	}
	f.trap = record("demo", at(time.Minute), map[string]any{"description": "shell-trap: a bare == in zsh died", "type": "shell-trap"})
	f.trapLinked = record("demo", at(2*time.Minute), map[string]any{"description": "shell-trap: zsh-equals-expansion bit again",
		"type": "shell-trap", "item_ids": []string{f.memID}})
	f.target = record("demo", at(3*time.Minute), map[string]any{"description": "wrong-target: edited the installed config", "type": "wrong-target"})
	f.plain = record("demo", at(4*time.Minute), map[string]any{"description": "pkill matched the live daemon"})
	f.linked = record("other", at(5*time.Minute), map[string]any{"description": "violated zsh-equals-expansion again",
		"item_ids": []string{f.memID}})
	f.oldFab = record("", at(9*24*time.Hour), map[string]any{"description": "fabricated: a flag that does not exist", "type": "fabricated"})
	return f
}

// msJSON is the page's answer as seam mishaps reads it.
type msJSON struct {
	Type        string `json:"type"`
	Project     string `json:"project"`
	Window      string `json:"window"`
	Days        int    `json:"days"`
	WindowLabel string `json:"windowLabel"`
	Total       int    `json:"total"`
	Shown       int    `json:"shown"`
	Types       []struct {
		Type    string `json:"type"`
		Meaning string `json:"meaning"`
		Count   int    `json:"count"`
	} `json:"types"`
	Mishaps []struct {
		ID          string `json:"id"`
		Type        string `json:"type"`
		Attribution string `json:"attribution"`
		Text        string `json:"text"`
		Description string `json:"description"`
		Project     string `json:"project"`
		SessionID   string `json:"sessionId"`
		Session     string `json:"session"`
		Memories    []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"memories"`
	} `json:"mishaps"`
	Memories []struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Count    int    `json:"count"`
		Surfaced *int   `json:"surfaced"`
	} `json:"memories"`
}

func (d msJSON) ids() []string {
	out := []string{}
	for _, m := range d.Mishaps {
		out = append(out, m.ID)
	}
	return out
}

func (d msJSON) counts() map[string]int {
	out := map[string]int{}
	for _, tc := range d.Types {
		out[tc.Type] = tc.Count
	}
	return out
}

func TestMishapsPage_JSONListsByType(t *testing.T) {
	db, mux := newConsole(t)
	f := seedMishapFleet(t, db)

	var all msJSON
	getJSON(t, mux, "/console/mishaps?format=json", &all)
	require.Equal(t, "all", all.Window, "all time unless a window is named")
	require.Equal(t, 6, all.Total)
	require.Equal(t, 6, all.Shown)
	require.Equal(t, []string{f.trap, f.trapLinked, f.target, f.plain, f.linked, f.oldFab}, all.ids(), "newest first")
	require.Equal(t, map[string]int{"shell-trap": 2, "wrong-target": 1, "live-state": 0, "ignored-warning": 0,
		"fabricated": 1, "stray-file": 0, "skipped-step": 0, "guard-refusal": 0, "other": 0, "untyped": 2}, all.counts(),
		"every type, zeros included, then the untyped")
	var order []string
	for _, tc := range all.Types {
		order = append(order, tc.Type)
		require.NotEmpty(t, tc.Meaning, tc.Type)
	}
	require.Equal(t, []string{"shell-trap", "wrong-target", "live-state", "ignored-warning", "fabricated",
		"stray-file", "skipped-step", "guard-refusal", "other", "untyped"}, order)

	// A typed report: the text without its prefix, the description as recorded.
	require.Equal(t, "shell-trap", all.Mishaps[0].Type)
	require.Equal(t, "a bare == in zsh died", all.Mishaps[0].Text)
	require.Equal(t, "shell-trap: a bare == in zsh died", all.Mishaps[0].Description)
	require.Equal(t, "cc/mishap-review", all.Mishaps[0].Session)
	// Old reports: untyped, their text unchanged, their links kept.
	require.Empty(t, all.Mishaps[3].Type)
	require.Equal(t, "pkill matched the live daemon", all.Mishaps[3].Text)
	require.Equal(t, all.Mishaps[3].Description, all.Mishaps[3].Text)
	require.Empty(t, all.Mishaps[4].Type)
	require.Equal(t, "violated zsh-equals-expansion again", all.Mishaps[4].Text)
	require.Len(t, all.Mishaps[4].Memories, 1)
	require.Equal(t, "zsh-equals-expansion", all.Mishaps[4].Memories[0].Name)
	// The memories block: how many reports named each memory, and how often
	// it surfaced (never, here: the key is there at zero).
	require.Len(t, all.Memories, 1)
	require.Equal(t, f.memID, all.Memories[0].ID)
	require.Equal(t, "zsh-equals-expansion", all.Memories[0].Name)
	require.Equal(t, 2, all.Memories[0].Count)
	require.NotNil(t, all.Memories[0].Surfaced, "the answer carries surfaced at zero")
	require.Zero(t, *all.Memories[0].Surfaced)
	require.Empty(t, all.Mishaps[0].Attribution, "a report naming no one carries no attribution")

	for _, tc := range []struct {
		path     string
		want     []string
		memories int
	}{
		{"/console/mishaps?format=json&type=shell-trap", []string{f.trap, f.trapLinked}, 1},
		{"/console/mishaps?format=json&type=untyped", []string{f.plain, f.linked}, 1},
		{"/console/mishaps?format=json&type=live-state", []string{}, 1},
		{"/console/mishaps?format=json&project=demo", []string{f.trap, f.trapLinked, f.target, f.plain}, 1},
		{"/console/mishaps?format=json&project=global", []string{f.oldFab}, 0},
		{"/console/mishaps?format=json&w=7d", []string{f.trap, f.trapLinked, f.target, f.plain, f.linked}, 1},
		{"/console/mishaps?format=json&days=10", []string{f.trap, f.trapLinked, f.target, f.plain, f.linked, f.oldFab}, 1},
		{"/console/mishaps?format=json&type=wrong-target&project=demo&w=24h", []string{f.target}, 1},
		{"/console/mishaps?format=json&type=&project=", []string{f.trap, f.trapLinked, f.target, f.plain, f.linked, f.oldFab}, 1},
	} {
		// The memories count the scope and window, whatever the filters.
		t.Run(tc.path, func(t *testing.T) {
			var got msJSON
			getJSON(t, mux, tc.path, &got)
			require.Equal(t, tc.want, got.ids())
			require.Len(t, got.Memories, tc.memories)
			require.Equal(t, len(tc.want), got.Shown)
		})
	}

	// The chips count the scope and window whatever type is selected.
	var trap msJSON
	getJSON(t, mux, "/console/mishaps?format=json&type=shell-trap&w=7d", &trap)
	require.Equal(t, 5, trap.Total)
	require.Equal(t, 2, trap.Shown)
	require.Equal(t, 0, trap.counts()["fabricated"], "the nine-day-old report is outside the window")
	require.Equal(t, 2, trap.counts()["untyped"])
	var days msJSON
	getJSON(t, mux, "/console/mishaps?format=json&days=3", &days)
	require.Equal(t, 3, days.Days)
	require.Empty(t, days.Window)
	require.Equal(t, "last 3 days", days.WindowLabel)
}

// A filter the page cannot read is a 400 naming what it takes, never a
// quiet default.
func TestMishapsPage_RefusesWhatItCannotRead(t *testing.T) {
	_, mux := newConsole(t)
	for path, want := range map[string]string{
		"/console/mishaps?type=bogus":       "valid values are shell-trap, wrong-target, live-state, ignored-warning, fabricated, stray-file, skipped-step, guard-refusal, other, untyped",
		"/console/mishaps?type=shell_trap":  `invalid type "shell_trap"`,
		"/console/mishaps?w=1y":             `invalid w "1y"`,
		"/console/mishaps?days=0":           `invalid days "0"`,
		"/console/mishaps?days=three":       `invalid days "three"`,
		"/console/mishaps?w=7d&days=3":      "name two windows",
		"/console/mishaps?project=all":      `invalid project "all"`,
		"/console/mishaps?project=..%2Fetc": `invalid project "../etc"`,
		"/console/mishaps?hazard=severe":    "valid values are low, moderate, high, critical, unrated",
		"/console/mishaps?hazard=High":      `invalid hazard "High"`,
		"/console/mishaps?impact=bad":       "valid values are near-miss, minor, major, severe, unrated",
		"/console/mishaps?tab=list":         "valid values are overview, reports, insights",
		"/console/mishaps?measure=cost":     "valid values are hazard, impact",
		"/console/mishaps?cause=Not_A_Key":  `invalid cause "Not_A_Key"`,
		"/console/mishaps?per=7":            "valid values are 25, 50, 100, 200",
		"/console/mishaps?page=0":           `invalid page "0"`,
		"/console/mishaps?analysis=nope":    `invalid analysis "nope"`,
	} {
		req := httptest.NewRequest(http.MethodGet, path+"&format=json", nil)
		req.Header.Set("Authorization", "Bearer "+testKey)
		rr := do(mux, req)
		require.Equal(t, http.StatusBadRequest, rr.Code, path)
		var answer struct {
			Error string `json:"error"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &answer), path)
		require.Contains(t, answer.Error, want, path)
		// A browser gets the styled error page, at the same status.
		page := getPeek(t, mux, path)
		require.Equal(t, http.StatusBadRequest, page.Code, path)
	}
}

func TestMishapsPage_RendersChipsRowsAndMemories(t *testing.T) {
	db, mux := newConsole(t)
	f := seedMishapFleet(t, db)

	body := getHTMLBody(t, mux, "/console/mishaps?tab=reports")
	require.Contains(t, body, `<h1>`)
	require.Contains(t, body, "Mishaps")
	// The filter bar: a GET form that submits on change and morphs in place,
	// each choice with its count in the scope and window.
	form := msSection(t, body, `<form class="ms-filters"`, `</form>`)
	require.Contains(t, form, `method="get" action="/console/mishaps" data-seam-query data-seam-auto-submit role="search"`)
	require.Contains(t, form, `<input type="hidden" name="tab" value="reports">`)
	require.Contains(t, form, `<option value="shell-trap">shell-trap (2)</option>`)
	require.Contains(t, form, `<option value="untyped">untyped (2)</option>`)
	require.Contains(t, form, `<option value="high">High (2)</option>`)
	require.Contains(t, form, `<option value="unrated">Not rated yet (6)</option>`)
	require.Contains(t, form, `<option value="50" selected>50 a page</option>`)
	require.NotContains(t, body, `<div class="ms-active"`, "no filter set, no pills")

	// Rows: impact, the type with its hazard's swatch, the text without its
	// prefix, the project, the age; a row opens in place to the rest.
	list := msSection(t, body, `<ol class="ms-list">`, "</ol>")
	require.Equal(t, 6, strings.Count(list, `<li class="ms-row`))
	trap := msSection(t, list, `<li class="ms-row" id="`+f.trap+`">`, "</li>")
	require.Contains(t, trap, `<span class="ms-impact is-none" title="Not rated yet"><span class="sr-only">not rated</span></span>`, "a report nobody rated leaves its cell blank, and still says so to a screen reader")
	require.Contains(t, trap, `<span class="ms-type" title="Low hazard. `+template.HTMLEscapeString(core.MishapShellTrap.Meaning())+
		`"><i class="chart-swatch sev-1" aria-hidden="true"></i>shell-trap</span>`)
	require.Contains(t, trap, `<span class="ms-text">a bare == in zsh died</span>`)
	require.Contains(t, trap, `<span class="ms-proj">demo</span>`)
	require.Contains(t, trap, `href="/console/sessions/`+f.sess+`" data-peek`)
	require.Contains(t, trap, `<a href="/console/events/`+f.trap+`" data-peek>`)
	require.Contains(t, trap, `<a href="/console/mishaps?project=demo&amp;tab=reports" data-seam-query title="Only this scope's reports">`)
	plain := msSection(t, list, `<li class="ms-row" id="`+f.plain+`">`, "</li>")
	require.Contains(t, plain, `<span class="ms-type" title="`+mishapUntypedMeaning+`"><span class="sr-only">untyped</span></span>`)
	require.Contains(t, plain, `<span class="ms-text">pkill matched the live daemon</span>`)
	linked := msSection(t, list, `<li class="ms-row" id="`+f.linked+`">`, "</li>")
	require.Contains(t, linked, `<a href="/console/memories/`+f.memID+`" data-peek title="A memory this report named">zsh-equals-expansion</a>`)
	global := msSection(t, list, `<li class="ms-row" id="`+f.oldFab+`">`, "</li>")
	require.Contains(t, global, `<span class="ms-proj">global</span>`)
	require.NotContains(t, body, `class="mishap-attribution"`, "no report here names whom it is about")
	require.NotContains(t, body, `<nav class="ms-pager"`, "one page needs no pager")

	// A filter: its pill clears it, the window links keep it, and the list
	// holds only its reports.
	typed := getHTMLBody(t, mux, "/console/mishaps?type=shell-trap&project=demo")
	require.Contains(t, typed, `data-tab="reports"`, "a filter with no tab opens Reports")
	require.Contains(t, typed, `<a class="ms-pill" href="/console/mishaps?project=demo&amp;tab=reports" title="Remove this filter">`)
	require.Contains(t, typed, `href="/console/mishaps?project=demo&amp;tab=reports&amp;type=shell-trap&amp;w=7d"`)
	require.Contains(t, typed, `<a href="/console/mishaps?tab=reports&amp;type=shell-trap" data-seam-query>Clear</a>`)
	require.NotContains(t, typed, f.plain, "the untyped reports are filtered out")
	require.Contains(t, typed, "2 reports match")

	// Words in the text narrow the list too.
	found := getHTMLBody(t, mux, "/console/mishaps?q=pkill")
	require.Contains(t, found, `id="`+f.plain+`"`)
	require.NotContains(t, found, `id="`+f.trap+`"`)

	// A page past the last shows the last.
	var paged msJSON
	getJSON(t, mux, "/console/mishaps?format=json&tab=reports&per=25&page=2", &paged)
	require.Len(t, paged.Mishaps, 6)

	empty := getHTMLBody(t, mux, "/console/mishaps?type=live-state")
	require.Contains(t, empty, "No report matches these filters.")
}

// Home's mishap line counts every report not yet reviewed, at its true
// count, names the latest report's type, and opens the Mishaps screen, where
// Mark reviewed clears it.
// The head says how many were reported, once: the Reports tab wears no count
// of its own, the review line does not repeat the total while nothing was
// marked, the measure's note counts the rated alone, and the list's heading
// counts only what a filter selects. A memory behind the toggle is one line,
// without the icon and the tooltips the first rows carry.
func TestMishapsPage_TheTotalIsSaidOnce(t *testing.T) {
	db, mux := newConsole(t)
	seedMishapFleet(t, db)

	body := getHTMLBody(t, mux, "/console/mishaps?measure=impact")
	require.Contains(t, body, `<span class="mv2-count" aria-label="6 mishaps reported, `)
	tabs := msSection(t, body, `<nav class="tabs ms-tabs"`, `</nav>`)
	require.NotContains(t, msSection(t, tabs, `data-tab="reports"`, `</a>`), `class="pill`, "the Reports tab does not count them again")
	require.Contains(t, body, `data-review-new="6"`)
	require.Contains(t, body, "<p>You have not marked any of them reviewed yet.</p>")
	require.NotContains(t, msSection(t, body, `<section class="ms-card ms-sev"`, `</section>`), " of 6 ")

	// A view that shows fewer than are new says how many are new.
	narrowed := getHTMLBody(t, mux, "/console/mishaps?type=shell-trap&tab=reports")
	require.Contains(t, narrowed, `<h2 id="ms-list-h">2 reports match</h2>`)
	require.Contains(t, getHTMLBody(t, mux, "/console/mishaps?tab=reports"), `<h2 id="ms-list-h">Every report</h2>`)
	scoped := getHTMLBody(t, mux, "/console/mishaps?project=nowhere&tab=reports")
	require.Contains(t, scoped, "<p><strong>6</strong> new reports not reviewed yet.</p>")

	svc, err := New(Config{DB: db, APIKey: testKey})
	require.NoError(t, err)
	var line strings.Builder
	require.NoError(t, svc.pages["mishaps"].ExecuteTemplate(&line, "ms-mem-line", mishapMemoryCount{
		mishapMemoryRef: mishapMemoryRef{ID: "01M9CCCCCCCCCCCCCCCCCCCCCC", Name: "never-force-push"},
		Count:           1234, Surfaced: 5678, Verdict: mishapMemoryNotHeeded, VerdictLabel: "Seen, not heeded",
		ReportsHref: "/console/mishaps?q=never-force-push&tab=reports",
	}))
	require.Equal(t, `<li class="ms-mem is-not-heeded"><a class="ms-mem-name" href="/console/memories/01M9CCCCCCCCCCCCCCCCCCCCCC" data-peek>never-force-push</a>`+
		`<span class="ms-verdict">Seen, not heeded</span><span class="ms-mem-figs"><a href="/console/mishaps?q=never-force-push&amp;tab=reports" data-seam-query>1234 reports</a>`+
		`<span>reached agents <strong>5,678</strong>&times;</span></span></li>`, strings.TrimSpace(line.String()))
}

func TestHome_MishapLineOpensTheMishapsScreen(t *testing.T) {
	db, mux := newConsole(t)
	seedMishapFleet(t, db)
	row := ndLine(t, ndRead(t, mux), needMishaps)
	require.Equal(t, "6 mishaps to review", row.Title, "every report, the nine-day-old one included")
	require.Contains(t, row.Sub, "latest shell-trap ")
	require.Equal(t, "danger", row.Sev)
	require.Equal(t, mishapsPath, ndPane(t, mux, row).Screen)

	var ms mishapsData
	getJSON(t, mux, mishapsPath+"?format=json", &ms)
	require.NotEmpty(t, ms.Mishaps)
	require.Equal(t, "shell-trap", ms.Mishaps[0].Type)
	require.Equal(t, "shell-trap: a bare == in zsh died", ms.Mishaps[0].Description, "the report keeps the text as recorded")
}

// The activity line shows a report's type; an untyped one reads as before.
func TestEventSummary_MishapType(t *testing.T) {
	require.Equal(t, "mishap (shell-trap): a bare == died", eventSummary(core.Event{Kind: core.EventAgentMishap,
		Payload: map[string]any{"description": "shell-trap: a bare == died", "type": "shell-trap"}}))
	require.Equal(t, "mishap: pkill matched the live daemon", eventSummary(core.Event{Kind: core.EventAgentMishap,
		Payload: map[string]any{"description": "pkill matched the live daemon"}}))
	require.Equal(t, "mishap: other: old", eventSummary(core.Event{Kind: core.EventAgentMishap,
		Payload: map[string]any{"description": "other: old"}}), "a prefix with no recorded type is plain text")
	require.Equal(t, "mishap: odd", eventSummary(core.Event{Kind: core.EventAgentMishap,
		Payload: map[string]any{"description": "odd", "type": "not-a-type"}}))
	// A report relayed for a subagent keeps who it is about beside its type.
	require.Equal(t, "mishap (skipped-step, for agent rg2): committed early", eventSummary(core.Event{Kind: core.EventAgentMishap,
		Payload: map[string]any{"description": "skipped-step (agent rg2): committed early", "type": "skipped-step",
			"attribution": "agent rg2"}}))
	require.Equal(t, "mishap: shell-trap (agent rg2): written before attributions", eventSummary(core.Event{Kind: core.EventAgentMishap,
		Payload: map[string]any{"description": "shell-trap (agent rg2): written before attributions"}}),
		"an old report recorded untyped reads as written")
}

// The screen is a sidebar row of Agents (plan:console-next S1), at
// Basic like the line that links to it, with a badge that is its own size
// and never a queue (plan:console-next H1): the palette reads it from the
// sidebar, so it is no longer a Jump to row of its own.
func TestMishapsScreen_Registered(t *testing.T) {
	sc, ok := screenByID("mishaps")
	require.True(t, ok)
	require.True(t, sc.NavRow)
	p, ok := screenPlace("mishaps")
	require.True(t, ok)
	require.Equal(t, "agents", p.ID)
	require.Equal(t, "f", sc.Key)
	require.Equal(t, levelBasic, sc.Min)
	require.Equal(t, mishapsPath, sc.Href)
	require.Empty(t, sc.Feature)
	require.Equal(t, "mishaps", sc.Badge)
	require.Equal(t, badgeTend, sc.BadgeKind)

	_, mux := newConsoleLevel(t, config.Features{}, "basic")
	page := getHTMLBody(t, mux, "/console/memories")
	require.Contains(t, page, `<a href="/console/mishaps" data-key="f" data-tip="Mishaps" class="">`)
	require.NotContains(t, page, `data-jump="Mishaps"`)
	mishaps := getHTMLBody(t, mux, "/console/mishaps")
	require.NotContains(t, mishaps, "data-level-banner", "a Basic screen carries no banner at Basic")
	require.Contains(t, mishaps, `<a href="/console/mishaps" data-key="f" data-tip="Mishaps" class="active" aria-current="page">`)
}

// The Diary's mishap moment wears its type chip, and its JSON carries the
// type beside the event; a report from before types carries none.
func TestDiary_MishapMomentShowsItsType(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{Diary: true})
	ctx := context.Background()
	noon := dyMidnight(time.Now()).AddDate(0, 0, -1).Add(12 * time.Hour)
	sess := mustID(t)
	require.NoError(t, store.CreateSession(ctx, db, core.Session{
		ID: sess, Name: "cc/diary-mishap", ProjectSlug: "demo", Status: core.SessionCompleted,
		Ambient: true, CreatedAt: noon.UTC(), UpdatedAt: noon.Add(time.Hour).UTC(),
	}))
	rec := events.NewRecorder(db)
	for i, p := range []map[string]any{
		{"description": "shell-trap: a bare == in zsh died", "type": "shell-trap"},
		{"description": "pkill matched the live daemon"},
	} {
		_, err := rec.Record(ctx, core.Event{Kind: core.EventAgentMishap, SessionID: sess, ProjectSlug: "demo",
			TS: noon.Add(time.Duration(i+1) * time.Minute).UTC(), Payload: p})
		require.NoError(t, err)
	}
	path := "/console/diary?day=" + noon.Format("2006-01-02")
	body := getHTMLBody(t, mux, path)
	require.Contains(t, body, `<span class="badge mishap-type" data-mishap-type="shell-trap">shell-trap</span>`)
	require.Equal(t, 1, strings.Count(body, `class="badge mishap-type"`), "the untyped report wears no chip")

	var day struct {
		Moments struct {
			Mishaps []struct {
				Type  string `json:"type"`
				Event struct {
					Title string `json:"title"`
				} `json:"event"`
			} `json:"mishaps"`
		} `json:"moments"`
	}
	getJSON(t, mux, path+"&format=json", &day)
	types := map[string]string{}
	for _, m := range day.Moments.Mishaps {
		types[m.Event.Title] = m.Type
	}
	require.Equal(t, map[string]string{"a bare == in zsh died": "shell-trap", "pkill matched the live daemon": ""}, types)
}

// The Diary's mishap moment says whom a report relayed for a subagent is for,
// after the session that reported it, as the Mishaps page does, though its
// title loses the parenthetical with the prefix; its JSON carries the
// attribution beside the type, and a report without one renders as it did.
func TestDiary_MishapMomentSaysWhomItIsFor(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{Diary: true})
	ctx := context.Background()
	noon := dyMidnight(time.Now()).AddDate(0, 0, -1).Add(12 * time.Hour)
	sess := mustID(t)
	require.NoError(t, store.CreateSession(ctx, db, core.Session{
		ID: sess, Name: "cc/diary-relay", ProjectSlug: "demo", Status: core.SessionCompleted,
		Ambient: true, CreatedAt: noon.UTC(), UpdatedAt: noon.Add(time.Hour).UTC(),
	}))
	rec := events.NewRecorder(db)
	for i, p := range []map[string]any{
		{"description": "skipped-step (agent rg2): committed before the gate", "type": "skipped-step", "attribution": "agent rg2"},
		{"description": "shell-trap: a bare == in zsh died", "type": "shell-trap"},
	} {
		_, err := rec.Record(ctx, core.Event{Kind: core.EventAgentMishap, SessionID: sess, ProjectSlug: "demo",
			TS: noon.Add(time.Duration(i+1) * time.Minute).UTC(), Payload: p})
		require.NoError(t, err)
	}
	path := "/console/diary?day=" + noon.Format("2006-01-02")
	body := getHTMLBody(t, mux, path)
	require.Contains(t, body, `<span class="dy-item-sub">reported by cc/diary-relay <span class="mishap-attribution" title="Relayed for another agent: who the report named in parentheses before its colon">for agent rg2</span></span>`)
	require.Contains(t, body, `<span class="dy-item-sub">reported by cc/diary-relay</span>`, "a report without one renders as it did")
	require.Equal(t, 1, strings.Count(body, `class="mishap-attribution"`))
	require.Contains(t, body, `>committed before the gate</a>`, "the title without its prefix")

	var day struct {
		Moments struct {
			Mishaps []struct {
				Type        string `json:"type"`
				Attribution string `json:"attribution"`
				Event       struct {
					Title string `json:"title"`
				} `json:"event"`
			} `json:"mishaps"`
		} `json:"moments"`
	}
	getJSON(t, mux, path+"&format=json", &day)
	who := map[string]string{}
	for _, m := range day.Moments.Mishaps {
		who[m.Event.Title] = m.Type + "|" + m.Attribution
	}
	require.Equal(t, map[string]string{"committed before the gate": "skipped-step|agent rg2", "a bare == in zsh died": "shell-trap|"}, who)
}

// msRecord records one event with its time and payload.
func msRecord(t *testing.T, rec *events.Recorder, kind core.EventKind, session, project, item string, ts time.Time, payload map[string]any) string {
	t.Helper()
	id, err := rec.Record(context.Background(), core.Event{Kind: kind, SessionID: session, ProjectSlug: project, ItemID: item,
		TS: ts, Payload: payload})
	require.NoError(t, err)
	return id
}

// msSection is the stretch of body from the first occurrence of start to the
// first end after it.
func msSection(t *testing.T, body, start, end string) string {
	t.Helper()
	i := strings.Index(body, start)
	require.NotEqual(t, -1, i, "no %q", start)
	j := strings.Index(body[i:], end)
	require.NotEqual(t, -1, j, "no %q after %q", end, start)
	return body[i : i+j]
}

// A report relayed for a subagent shows who it is about beside its session,
// its text without the prefix; each memory named says how many reports named
// it and how often it surfaced to agents in the page's window, whatever the
// type filter, with no band and no delta. All time is the retrieval
// statistics as of their last rebuild, which the page never runs; a window
// counts the event log.
func TestMishapsPage_AttributionAndSurfacedCounts(t *testing.T) {
	db, mux := newConsole(t)
	f := seedMishapFleet(t, db)
	rec := events.NewRecorder(db)
	now := time.Now().UTC()
	relayed := msRecord(t, rec, core.EventAgentMishap, f.sess, "demo", "", now.Add(-30*time.Second), map[string]any{
		"description": "skipped-step (agent rg2): committed before the gate", "type": "skipped-step",
		"attribution": "agent rg2", "item_ids": []string{f.memID}})
	// Two injections in the last day (by the item_id column, and in a list
	// beside another id), one nine days old, and a read, which is no injection.
	msRecord(t, rec, core.EventInjected, f.sess, "demo", f.memID, now.Add(-time.Hour), map[string]any{"hook": "session-start"})
	msRecord(t, rec, core.EventInjected, f.sess, "demo", "", now.Add(-2*time.Hour),
		map[string]any{"source": "recall", "item_ids": []string{f.memID, "01KOTHERMEMORY0000000000000"}})
	msRecord(t, rec, core.EventInjected, f.sess, "demo", "", now.AddDate(0, 0, -9),
		map[string]any{"hook": "user-prompt-submit", "item_ids": []string{f.memID}})
	msRecord(t, rec, core.EventMemoryRead, f.sess, "demo", f.memID, now.Add(-3*time.Hour), map[string]any{})

	var all msJSON
	getJSON(t, mux, "/console/mishaps?format=json", &all)
	require.Equal(t, relayed, all.Mishaps[0].ID)
	require.Equal(t, "skipped-step", all.Mishaps[0].Type)
	require.Equal(t, "agent rg2", all.Mishaps[0].Attribution)
	require.Equal(t, "committed before the gate", all.Mishaps[0].Text, "the attribution comes off with the prefix")
	require.Equal(t, "skipped-step (agent rg2): committed before the gate", all.Mishaps[0].Description)
	require.Len(t, all.Memories, 1)
	require.Equal(t, 3, all.Memories[0].Count)
	require.Equal(t, 0, *all.Memories[0].Surfaced, "no rebuild yet: the statistics hold nothing")
	require.NoError(t, store.RebuildRetrievalStats(context.Background(), db))
	var rebuilt msJSON
	getJSON(t, mux, "/console/mishaps?format=json", &rebuilt)
	require.Equal(t, 3, *rebuilt.Memories[0].Surfaced, "every injection of all time, as the rebuild counted it")

	var week msJSON
	getJSON(t, mux, "/console/mishaps?format=json&w=7d", &week)
	require.Equal(t, 3, week.Memories[0].Count)
	require.Equal(t, 2, *week.Memories[0].Surfaced, "the window's injections only")
	var typed msJSON
	getJSON(t, mux, "/console/mishaps?format=json&w=7d&type=skipped-step", &typed)
	require.Equal(t, 3, typed.Memories[0].Count, "the memories count the scope and window, whatever the filter")
	require.Equal(t, 2, *typed.Memories[0].Surfaced)
	require.Len(t, typed.Mishaps, 1, "the filter narrows the reports")

	body := getHTMLBody(t, mux, "/console/mishaps?w=7d&tab=reports")
	require.Contains(t, body, `<span class="mishap-attribution" title="Relayed for another agent">for agent rg2</span>`)
	require.Contains(t, msSection(t, body, `id="`+relayed+`">`, "</summary>"), `committed before the gate</span>`)
	require.Equal(t, 1, strings.Count(body, `class="mishap-attribution"`), "only the relayed report names whom it is about")
	mem := msSection(t, getHTMLBody(t, mux, "/console/mishaps?w=7d"), `<ol class="ms-mem-list">`, `</ol>`)
	require.Contains(t, mem, `<strong>3</strong> reports</a>`)
	require.Contains(t, mem, `reached agents <strong>2</strong>&times;`)
	require.NotContains(t, mem, `class="delta"`, "a count with no target carries no delta")
	require.Contains(t, mem, `<span class="ms-verdict">Not reaching agents</span>`, "surfaced fewer times than the reports that named it")
	allTime := msSection(t, getHTMLBody(t, mux, "/console/mishaps"), `<ol class="ms-mem-list">`, `</ol>`)
	require.Contains(t, allTime, `reached agents <strong>3</strong>&times;`, "all time: the retrieval statistics' count")

	// An injection recorded since the rebuild: the window counts it at once,
	// all time once the statistics are next rebuilt.
	msRecord(t, rec, core.EventInjected, f.sess, "demo", f.memID, time.Now().UTC(), map[string]any{"hook": "session-start"})
	var weekAfter, allAfter, allRebuilt msJSON
	getJSON(t, mux, "/console/mishaps?format=json&w=7d", &weekAfter)
	require.Equal(t, 3, *weekAfter.Memories[0].Surfaced)
	getJSON(t, mux, "/console/mishaps?format=json", &allAfter)
	require.Equal(t, 3, *allAfter.Memories[0].Surfaced, "as of the last rebuild")
	require.NoError(t, store.RebuildRetrievalStats(context.Background(), db))
	getJSON(t, mux, "/console/mishaps?format=json", &allRebuilt)
	require.Equal(t, 4, *allRebuilt.Memories[0].Surfaced)
}

// msItemConsoles builds two consoles over one store with the files layer:
// one reading the whole store, and one reading it through a view that hides
// the locked project, as peer_auth's lock does.
func msItemConsoles(t *testing.T, locked string) (db *sql.DB, mgr *files.Manager, open, view *http.ServeMux) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "seam.db")
	db, err := storetest.OpenFresh(t, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	dataDir := filepath.Join(dir, "data")
	mgr, err = files.NewManager(dataDir, db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	hidden, err := store.OpenView(path, []string{locked})
	require.NoError(t, err)
	t.Cleanup(func() { _ = hidden.Close() })
	console := func(read *sql.DB) *http.ServeMux {
		svc, err := New(Config{DB: read, WriteDB: db, Events: events.NewRecorder(db).ReadingFrom(read), Files: mgr,
			DataDir: dataDir, APIKey: testKey, Level: "advanced"})
		require.NoError(t, err)
		mux := http.NewServeMux()
		svc.Register(mux)
		return mux
	}
	return db, mgr, console(db), console(hidden)
}

// A memory's own page opens its In use card with how many mishap reports
// named it, the Mishaps page's count for it, only when there are some. A
// locked project's reports are absent from the count. On the Mishaps page a
// locked project's memory has no statistics on the locked console, all time
// or in a window, even when a visible report names it; a visible memory's
// all-time count is its own page's, every injection the statistics counted,
// while a window counts the visible events alone.
func TestMishapsItemPage_NamedInMishapReports(t *testing.T) {
	db, mgr, open, locked := msItemConsoles(t, "example-locked")
	rec := events.NewRecorder(db)
	now := time.Now().UTC()
	shared := libMemory(t, mgr, core.KindConstraint, "", "no-migrations-during-backups", now.Add(-time.Hour))
	once := libMemory(t, mgr, core.KindGotcha, "example-open", "router-reload-drops-silences", now.Add(-time.Hour))
	never := libMemory(t, mgr, core.KindGotcha, "example-open", "cache-purge-lag", now.Add(-time.Hour))
	sealed := libMemory(t, mgr, core.KindGotcha, "example-locked", "ledger-export-path", now.Add(-time.Hour))
	report := func(project string, ts time.Time, ids ...string) {
		msRecord(t, rec, core.EventAgentMishap, "", project, "", ts, map[string]any{
			"description": "ignored-warning: named " + strings.Join(ids, " "), "type": "ignored-warning", "item_ids": ids})
	}
	// The first report is visible on both consoles and names the locked
	// project's memory, so its id reaches the locked console's reads.
	report("example-open", now.Add(-6*time.Minute), sealed.ID)
	report("example-open", now.Add(-5*time.Minute), shared.ID)
	report("example-open", now.Add(-4*time.Minute), shared.ID, shared.ID, once.ID)
	report("example-locked", now.Add(-3*time.Minute), shared.ID, sealed.ID)
	// Another kind's item_ids name nothing; an injection is no report.
	msRecord(t, rec, core.EventSessionEnded, "", "example-open", "", now.Add(-2*time.Minute), map[string]any{"item_ids": []string{never.ID}})
	msRecord(t, rec, core.EventInjected, "", "example-open", "", now.Add(-time.Minute), map[string]any{"item_ids": []string{shared.ID, never.ID}})
	msRecord(t, rec, core.EventInjected, "", "example-locked", "", now.Add(-time.Minute), map[string]any{"item_ids": []string{shared.ID, sealed.ID}})

	card := func(mux *http.ServeMux, m core.Memory) string {
		t.Helper()
		return msSection(t, itFrame(t, getHTMLBody(t, mux, "/console/memories/"+m.ID)),
			`<section class="item-card" data-item-card="in-use">`, `</section>`)
	}
	line := func(m core.Memory, n, noun string) string {
		return `<h2 class="item-card-hd">Reached agents</h2>
        <p class="item-card-sub item-in-use-mishaps" data-in-use="mishaps"><a href="/console/mishaps?tab=reports&amp;q=` + m.Name +
			`" title="The mishap reports that named this memory by its exact name: one many reports name is not preventing its mishap">named in ` +
			n + ` mishap ` + noun + `</a></p>`
	}
	require.Contains(t, card(open, shared), line(shared, "3", "reports"), "first in the card, a report naming it twice counted once; it opens those reports")
	require.Contains(t, card(locked, shared), line(shared, "2", "reports"), "the locked project's report is absent")
	require.Contains(t, card(open, once), line(once, "1", "report"))
	require.NotContains(t, card(open, never), `data-in-use="mishaps"`, "a memory never named shows nothing")
	require.NotContains(t, card(open, shared), `class="delta"`)
	require.NotContains(t, card(open, shared), `class="band`)

	// The memory's own page counts every injection the statistics read, the
	// locked project's too, on either console.
	require.Contains(t, card(locked, shared), `<strong>2&times;</strong><span class="hint term">`)

	// The page's count is the Mishaps page's, and so is the lock's absence:
	// [named in, surfaced] per memory, all time and in a window. The memory
	// pages above rebuilt the statistics; rebuilt again here so nothing leans
	// on that.
	require.NoError(t, store.RebuildRetrievalStats(context.Background(), db))
	for _, tc := range []struct {
		name                string
		mux                 *http.ServeMux
		window              string
		shared, sealedCount [2]int
	}{
		{"open, all time", open, "", [2]int{3, 2}, [2]int{2, 1}},
		{"locked, all time", locked, "", [2]int{2, 2}, [2]int{1, 0}},
		{"open, 7d", open, "&w=7d", [2]int{3, 2}, [2]int{2, 1}},
		{"locked, 7d", locked, "&w=7d", [2]int{2, 1}, [2]int{1, 0}},
	} {
		var page msJSON
		getJSON(t, tc.mux, "/console/mishaps?format=json"+tc.window, &page)
		counts := map[string][2]int{}
		for _, m := range page.Memories {
			counts[m.ID] = [2]int{m.Count, *m.Surfaced}
		}
		require.Equal(t, tc.shared, counts[shared.ID], tc.name)
		require.Equal(t, tc.sealedCount, counts[sealed.ID], tc.name+": the locked project's memory surfaces nowhere on the locked console")
		require.Equal(t, [2]int{1, 0}, counts[once.ID], tc.name)
		require.NotContains(t, counts, never.ID, tc.name)
	}
}
