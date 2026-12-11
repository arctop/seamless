package console

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
)

// msPending is the pending answer as the skill reads it.
type msPending struct {
	Window struct {
		Since, Until, Label string
	} `json:"window"`
	Reports, Rated, Unrated, Selected, Limit int
	EstimateTokens                           int `json:"estimateTokens"`
	Items                                    []struct {
		ID, Project, Type, Text, Session string
		Memories                         []string
		Rating                           *struct{ Impact, Cause string }
	} `json:"items"`
	Causes []struct {
		Key   string
		Count int
	} `json:"causes"`
	Actions []struct {
		Key, State, Analysis string
	} `json:"actions"`
	LastAnalysis *struct{ ID string } `json:"lastAnalysis"`
	Scale        []struct{ Impact, Meaning string }
	Kinds        []string `json:"actionKinds"`
}

// msPostDoc posts a JSON document as the seam CLI does: the doc form field.
func msPostDoc(t *testing.T, mux *http.ServeMux, path string, doc any) (int, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	rr := postForm(mux, path, url.Values{"doc": {string(raw)}}.Encode())
	var out map[string]any
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out), rr.Body.String())
	return rr.Code, out
}

func msRating(id, impact, cause string) map[string]any {
	return map[string]any{"id": id, "impact": impact, "why": "what it cost, in one line", "cause": cause}
}

// The pending answer: the window's unrated reports oldest first, the counts,
// the estimate, and the scale; a window it cannot read is a 400.
func TestMishapsPending_TheWindowsReportsAndTheirCost(t *testing.T) {
	db, mux := newConsole(t)
	f := seedMishapFleet(t, db)

	var week msPending
	getJSON(t, mux, "/console/mishaps/pending?since=7d", &week)
	require.Equal(t, "the last 7 days", week.Window.Label)
	require.NotEmpty(t, week.Window.Since)
	require.Equal(t, 5, week.Reports, "the nine-day-old report is outside")
	require.Equal(t, 5, week.Unrated)
	require.Equal(t, 5, week.Selected)
	require.Len(t, week.Items, 5)
	require.Equal(t, f.linked, week.Items[0].ID, "oldest first")
	require.Equal(t, f.trap, week.Items[4].ID)
	require.Equal(t, []string{"zsh-equals-expansion"}, week.Items[0].Memories)
	require.Equal(t, "cc/mishap-review", week.Items[0].Session)
	require.Positive(t, week.EstimateTokens)
	require.Len(t, week.Scale, 4)
	require.Equal(t, "severe", week.Scale[0].Impact)
	require.Contains(t, week.Kinds, "trigger")
	require.Nil(t, week.LastAnalysis)

	var two msPending
	getJSON(t, mux, "/console/mishaps/pending?since=all&limit=2&project=demo", &two)
	require.Equal(t, 4, two.Selected)
	require.Len(t, two.Items, 2)
	require.Equal(t, f.plain, two.Items[0].ID)
	require.Empty(t, two.Window.Since, "all time has no start")

	var last msPending
	getJSON(t, mux, "/console/mishaps/pending?since=last", &last)
	require.Equal(t, 6, last.Reports, "last, before any analysis, is all time")

	for path, want := range map[string]string{
		"/console/mishaps/pending?since=fortnight":  `since`,
		"/console/mishaps/pending?limit=500":        "invalid limit",
		"/console/mishaps/pending?all=yes":          "invalid all",
		"/console/mishaps/pending?project=..%2Fetc": "invalid project",
	} {
		rr := do(mux, authedReq(httpGet(path)))
		require.Equal(t, http.StatusBadRequest, rr.Code, path)
		require.Contains(t, rr.Body.String(), want, path)
	}
}

func httpGet(path string) *http.Request {
	req, _ := http.NewRequest(http.MethodGet, path, nil)
	return req
}

// Ratings go in all or nothing: every problem answered at once, nothing
// written while one stands; a report rated again is replaced; the report
// itself never changes.
func TestMishapsRate_AllOrNothingAndRatedAgain(t *testing.T) {
	db, mux := newConsole(t)
	f := seedMishapFleet(t, db)

	code, out := msPostDoc(t, mux, "/console/mishaps/ratings", map[string]any{
		"session": "cc/mishap-review", "model": "claude-fable-5",
		"ratings": []any{msRating(f.trap, "minor", "shell-quoting"), msRating("01NOSUCHREPORT000000000000", "severe", "x"),
			map[string]any{"id": f.target, "impact": "catastrophic", "why": "w"}},
	})
	require.Equal(t, http.StatusBadRequest, code)
	require.Contains(t, out["error"], `"catastrophic"`)
	code, out = msPostDoc(t, mux, "/console/mishaps/ratings", map[string]any{
		"ratings": []any{msRating(f.trap, "minor", "shell-quoting"), msRating("01NOSUCHREPORT000000000000", "severe", "x")}})
	require.Equal(t, http.StatusBadRequest, code)
	require.Contains(t, out["error"], "01NOSUCHREPORT000000000000")
	var pending msPending
	getJSON(t, mux, "/console/mishaps/pending?since=all", &pending)
	require.Zero(t, pending.Rated, "nothing is written while one rating is wrong")

	code, out = msPostDoc(t, mux, "/console/mishaps/ratings", map[string]any{"ratings": []any{}, "extra": true})
	require.Equal(t, http.StatusBadRequest, code, "an unknown field is refused, never ignored")
	require.Contains(t, out["error"], "extra")

	code, out = msPostDoc(t, mux, "/console/mishaps/ratings", map[string]any{
		"session": "cc/mishap-review", "model": "claude-fable-5",
		"ratings": []any{msRating(f.trap, "minor", "shell-quoting"), msRating(f.target, "major", "wrong-target"),
			map[string]any{"id": f.plain, "impact": "severe", "why": "killed the live daemon", "cause": "wrong-target", "suggestedType": "live-state"}},
	})
	require.Equal(t, http.StatusOK, code, out)
	require.EqualValues(t, 3, out["rated"])
	require.EqualValues(t, 0, out["rerated"])

	code, out = msPostDoc(t, mux, "/console/mishaps/ratings", map[string]any{"ratings": []any{msRating(f.trap, "near-miss", "shell-quoting")}})
	require.Equal(t, http.StatusOK, code, out)
	require.EqualValues(t, 0, out["rated"])
	require.EqualValues(t, 1, out["rerated"])

	getJSON(t, mux, "/console/mishaps/pending?since=all", &pending)
	require.Equal(t, 3, pending.Rated)
	require.Equal(t, 3, pending.Unrated)
	require.Equal(t, "wrong-target", pending.Causes[0].Key)
	require.Equal(t, 2, pending.Causes[0].Count, "the most used cause first")

	var list msJSON
	getJSON(t, mux, "/console/mishaps?format=json&impact=severe", &list)
	require.Equal(t, []string{f.plain}, list.ids())
	require.Equal(t, "pkill matched the live daemon", list.Mishaps[0].Description, "the report is never rewritten")
	getJSON(t, mux, "/console/mishaps?format=json&impact=unrated", &list)
	require.Len(t, list.Mishaps, 3)

	evs, err := events.NewRecorder(db).ByKinds(context.Background(), []core.EventKind{store.EventMishapsRated}, "", "", 5)
	require.NoError(t, err)
	require.Len(t, evs, 2)

	// The Overview switches to impact once a report is rated.
	body := getHTMLBody(t, mux, "/console/mishaps")
	require.Contains(t, body, `<h2 id="ms-sev-h">By impact</h2>`)
	require.Contains(t, body, `<a class="ms-tile sev-4" href="/console/mishaps?impact=severe&amp;tab=reports"`)
	// A rated row says its impact, and opens to why.
	row := msSection(t, getHTMLBody(t, mux, "/console/mishaps?tab=reports"), `id="`+f.plain+`">`, "</li>")
	require.Contains(t, row, `<span class="ms-impact sev-4" title="Severe impact: killed the live daemon"><i class="chart-swatch" aria-hidden="true"></i>Severe</span>`)
	require.Contains(t, row, `<span class="ms-rating-why">killed the live daemon</span>`)
	require.Contains(t, row, `suggested type <span class="mono">live-state</span>`)
	require.Contains(t, row, `href="/console/mishaps?cause=wrong-target&amp;tab=reports"`)
}

// msAnalysisDoc is a valid analysis of the fleet's rated reports.
func msAnalysisDoc(until time.Time) map[string]any {
	return map[string]any{
		"session": "cc/mishap-review", "model": "claude-fable-5", "since": "", "until": until.UTC().Format(time.RFC3339Nano),
		"headline": "Wrong targets cost the most",
		"summary":  "Two of three rated reports hit the wrong target.",
		"causes": []any{
			map[string]any{"key": "wrong-target", "title": "Commands aimed at the wrong target", "explanation": "The target came from context.",
				"prevention": "Name it.", "memories": []string{"zsh-equals-expansion"}},
			map[string]any{"key": "shell-quoting", "title": "Quoting traps", "explanation": "zsh is not bash."},
		},
		"actions": []any{
			map[string]any{"key": "name-the-target", "kind": "process", "title": "Name the target", "why": "Both came from context.",
				"causes": []string{"wrong-target"}, "instruction": "Write a convention: name the host."},
			map[string]any{"key": "warn-on-pkill", "kind": "trigger", "title": "Warn on pkill", "why": "It matched the live daemon.",
				"causes": []string{"wrong-target"}, "memory": "zsh-equals-expansion",
				"trigger":     map[string]any{"tool": "Bash", "command": `pkill\s`, "mode": "warn", "message": "Name the pid."},
				"instruction": "Add the trigger."},
		},
		"memories": []any{map[string]any{"name": "zsh-equals-expansion", "verdict": "not-reaching", "note": "It never surfaced."}},
	}
}

// An analysis is checked whole, saved with the server's counts, drawn on
// Insights, and its actions are decided by key.
func TestMishapsAnalyze_SavedDrawnAndDecided(t *testing.T) {
	db, mux := newConsole(t)
	f := seedMishapFleet(t, db)
	code, out := msPostDoc(t, mux, "/console/mishaps/ratings", map[string]any{"ratings": []any{
		msRating(f.trap, "minor", "shell-quoting"), msRating(f.target, "major", "wrong-target"), msRating(f.plain, "severe", "wrong-target")}})
	require.Equal(t, http.StatusOK, code, out)

	// Every problem at once, nothing saved.
	bad := msAnalysisDoc(time.Now())
	bad["headline"] = ""
	bad["actions"] = []any{map[string]any{"key": "Bad Key", "kind": "wish", "title": "t", "why": "w", "causes": []string{"nope"}, "instruction": "i"}}
	code, out = msPostDoc(t, mux, "/console/mishaps/analyses", bad)
	require.Equal(t, http.StatusBadRequest, code)
	problems := out["problems"].([]any)
	require.GreaterOrEqual(t, len(problems), 4)
	joined := out["error"].(string)
	for _, want := range []string{"headline is required", `actions[0].key "Bad Key"`, `actions[0].kind "wish"`, `causes names "nope"`} {
		require.Contains(t, joined, want)
	}
	empty := msAnalysisDoc(time.Now())
	empty["since"] = time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)
	code, out = msPostDoc(t, mux, "/console/mishaps/analyses", empty)
	require.Equal(t, http.StatusBadRequest, code)
	require.Contains(t, out["error"], "the window holds no report")

	code, out = msPostDoc(t, mux, "/console/mishaps/analyses", msAnalysisDoc(time.Now()))
	require.Equal(t, http.StatusOK, code, out)
	id := out["id"].(string)
	require.EqualValues(t, 6, out["reports"])
	require.EqualValues(t, 3, out["rated"])
	require.Equal(t, "/console/mishaps?tab=insights&analysis="+id, out["href"])

	a, err := store.MishapAnalysisByID(context.Background(), db, id)
	require.NoError(t, err)
	p, err := store.DecodeMishapPayload(a.Payload)
	require.NoError(t, err)
	require.Equal(t, 2, p.Stats.Causes["wrong-target"].Count)
	require.Equal(t, map[string]int{"major": 1, "severe": 1}, p.Stats.Causes["wrong-target"].Impacts)
	require.Equal(t, f.plain, p.Stats.Causes["wrong-target"].Examples[0], "the costliest example first")
	require.Equal(t, 2, p.Stats.Actions["warn-on-pkill"].Count)
	require.NotEmpty(t, p.Stats.Memories["zsh-equals-expansion"], "the memory's name resolved to its id")
	require.Equal(t, []string{"demo", "other"}, p.Projects)

	// Insights: the headline, the actions costliest first with their copy
	// text, the causes, the verdicts, and the run card.
	body := getHTMLBody(t, mux, "/console/mishaps?tab=insights")
	require.Contains(t, body, `<h2 id="ms-hero-h" class="ms-headline">Wrong targets cost the most</h2>`)
	actions := msSection(t, body, `<ol class="ms-actions">`, "</ol>")
	require.Equal(t, 2, strings.Count(actions, `<li class="ms-action is-open`))
	require.Contains(t, actions, `id="action-name-the-target"`)
	require.Contains(t, actions, `<code class="ms-regex">pkill\s</code>`)
	require.Contains(t, actions, `seam mishaps action name-the-target done --analysis `+id)
	require.Contains(t, actions, `<span class="ms-ev-n"><a href="/console/mishaps?cause=wrong-target&amp;tab=reports" data-seam-query>2 reports</a></span>`)
	require.Contains(t, body, `<span class="ms-cause-title">Commands aimed at the wrong target</span>`)
	require.Contains(t, body, `<span class="ms-verdict">Not reaching agents</span>`)
	run := msSection(t, body, `<section class="ms-sec ms-run" id="mishap-run"`, "</section>")
	require.Contains(t, run, "Use the seam-mishaps skill")
	require.Contains(t, run, `id="ms-run-c-weekly" value="weekly" checked`)
	require.Contains(t, run, "seam mishaps pending --since last")
	overview := getHTMLBody(t, mux, "/console/mishaps")
	require.Contains(t, overview, `<a class="ms-teaser has-analysis" href="/console/mishaps?tab=insights&amp;analysis=`+id+`" data-seam-query>`)
	require.Contains(t, overview, `<span class="ms-due">2 actions to take</span>`)

	// Decide one: done leaves the list for Handled; a key the analysis does
	// not suggest, or a state outside the three, is refused.
	rr := postForm(mux, "/console/mishaps/actions?format=json", url.Values{"key": {"name-the-target"}, "state": {"done"}, "analysis": {id}}.Encode())
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	rr = postForm(mux, "/console/mishaps/actions?format=json", url.Values{"key": {"nope"}, "state": {"done"}, "analysis": {id}}.Encode())
	require.Equal(t, http.StatusNotFound, rr.Code)
	rr = postForm(mux, "/console/mishaps/actions?format=json", url.Values{"key": {"name-the-target"}, "state": {"finished"}, "analysis": {id}}.Encode())
	require.Equal(t, http.StatusBadRequest, rr.Code)
	body = getHTMLBody(t, mux, "/console/mishaps?tab=insights")
	require.Equal(t, 1, strings.Count(msSection(t, body, `<ol class="ms-actions">`, "</ol>"), `<li class="ms-action`))
	handled := msSection(t, body, `<ol class="ms-actions is-handled">`, "</ol>")
	require.Contains(t, handled, `<li class="ms-action is-done" id="action-name-the-target">`)
	require.Contains(t, handled, "Since you marked it done:")

	// A later analysis suggesting it again marks it back after done, and the
	// pending answer carries the decision for the next review.
	code, out = msPostDoc(t, mux, "/console/mishaps/analyses", msAnalysisDoc(time.Now()))
	require.Equal(t, http.StatusOK, code, out)
	body = getHTMLBody(t, mux, "/console/mishaps?tab=insights")
	require.Contains(t, body, `<li class="ms-action is-done is-again" id="action-name-the-target">`)
	require.Contains(t, body, "Back after done")
	require.Contains(t, body, `<h2 id="ms-hist-h">`, "two analyses: the history lists them")
	var pending msPending
	getJSON(t, mux, "/console/mishaps/pending?since=last", &pending)
	require.NotNil(t, pending.LastAnalysis)
	require.Equal(t, out["id"], pending.LastAnalysis.ID)
	states := map[string]string{}
	for _, a := range pending.Actions {
		states[a.Key] = a.State
	}
	require.Equal(t, map[string]string{"name-the-target": "done", "warn-on-pkill": "open"}, states)

	evs, err := events.NewRecorder(db).ByKinds(context.Background(), []core.EventKind{store.EventMishapsAnalyzed}, "", "", 5)
	require.NoError(t, err)
	require.Len(t, evs, 2)
}
