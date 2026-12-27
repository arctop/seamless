package console

// plan:console-next G3, on a session's page: what the session was asked and
// what it reported going wrong, and a timeline that says the order it lists.

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
)

// wkMishap records a mishap report for sess at a time, as session_end does:
// the description as written, with the type and the attribution its prefix
// named beside it.
func wkMishap(t *testing.T, rec *events.Recorder, sess core.Session, at time.Time, payload map[string]any) string {
	t.Helper()
	id, err := rec.Record(context.Background(), core.Event{TS: at, Kind: core.EventAgentMishap, SessionID: sess.ID,
		ProjectSlug: sess.ProjectSlug, Payload: payload})
	require.NoError(t, err)
	return id
}

// A session's page shows the prompt its row in the Sessions list is titled
// by, and the mishaps it reported when it ended, each as the Mishaps screen
// reads a report. The page showed neither: the list said "draft the q3
// roadmap summary" and its page did not, and a session's reported mishap was
// only in its JSON.
func TestWkSession_PageShowsItsFirstPromptAndItsMishaps(t *testing.T) {
	db, mux := newConsole(t)
	rec := events.NewRecorder(db)
	now := time.Now().UTC()
	sess := snSession(t, db, "cc/wk-said", "example-ops", core.SessionCompleted, "", 10*time.Minute)
	snPrompt(t, rec, sess, "\n\n  Draft the **q3 roadmap** summary\nfrom the meeting notes")
	snPrompt(t, rec, sess, "a later prompt")
	first := wkMishap(t, rec, sess, now.Add(-3*time.Minute), map[string]any{
		"description": "stray-file (agent rg2): left a dump in the repo root",
		"type":        "stray-file", "attribution": "agent rg2"})
	second := wkMishap(t, rec, sess, now.Add(-2*time.Minute), map[string]any{
		"description": "Ran `make install` on the live host <twice>."})
	// A type outside the vocabulary reads as none, and so does its attribution.
	third := wkMishap(t, rec, sess, now.Add(-time.Minute), map[string]any{
		"description": "note (agent b): forgot the changelog", "type": "note", "attribution": "agent b"})
	other := snSession(t, db, "cc/wk-other", "example-ops", core.SessionCompleted, "Fixed it.", 20*time.Minute)
	snPrompt(t, rec, other, "fix the race in the watcher")
	elsewhere := wkMishap(t, rec, other, now.Add(-4*time.Minute), map[string]any{"description": "other: someone else's report", "type": "other"})
	quiet := snSession(t, db, "cc/wk-quiet", "example-ops", core.SessionCompleted, "", 30*time.Minute)

	// The list titles the row by the prompt's first line.
	var list sessionsData
	getJSON(t, mux, "/console/sessions?format=json", &list)
	headline := snRow(t, list.Sessions, sess.ID).Headline
	require.Equal(t, "Draft the q3 roadmap summary", headline)

	page := getHTMLBody(t, mux, "/console/sessions/"+sess.ID)
	require.Contains(t, page, `data-title-from="prompt">`+headline+`</h1>`, "the page is titled as its row is")
	require.Contains(t, page, `data-first-prompt tabindex="0">Draft the **q3 roadmap** summary
from the meeting notes</blockquote>`, "and shows the prompt whole")

	require.Contains(t, page, `<div class="session-work-section" id="session-mishaps">`)
	require.Contains(t, page, "<h3>3 mishaps reported</h3>")
	require.Contains(t, page, `<div id="mishap-`+first+`"><dt>stray-file</dt><dd>left a dump in the repo root <span class="faint">about agent rg2</span> <a class="faint" href="/console/events/`+first+`" data-peek>`)
	require.Contains(t, page, `<div id="mishap-`+second+`"><dt>untyped</dt><dd>Ran <code>make install</code> on the live host &lt;twice&gt;. <a class="faint" href="/console/events/`+second+`" data-peek>`)
	require.Contains(t, page, `<div id="mishap-`+third+`"><dt>untyped</dt><dd>note (agent b): forgot the changelog <a class="faint"`,
		"an unknown type reads as none: the text as written, and no attribution")
	require.Less(t, strings.Index(page, "mishap-"+first), strings.Index(page, "mishap-"+second), "in the order it reported them")
	require.Less(t, strings.Index(page, "mishap-"+second), strings.Index(page, "mishap-"+third))
	require.Less(t, strings.Index(page, `id="session-wrong"`), strings.Index(page, `id="session-mishaps"`), "under the question it answers")
	require.Contains(t, page, `<a href="/console/mishaps">All mishaps`)
	require.Contains(t, page, `<strong>3 mishaps (stray-file)</strong>`, "and the line under its title says it")
	require.NotContains(t, page, elsewhere, "another session's report is not this one's")
	require.Equal(t, 200, getPeek(t, mux, "/console/events/"+first).Code, "a report's link opens its event")

	// The JSON carries both.
	var d sessionDetail
	getJSON(t, mux, "/console/sessions/"+sess.ID+"?format=json", &d)
	require.Equal(t, headline, d.Prompt)
	require.Equal(t, []sessMishapVM{
		{ID: first, When: d.Mishaps[0].When, Type: "stray-file", Attribution: "agent rg2", Text: "left a dump in the repo root"},
		{ID: second, When: d.Mishaps[1].When, Text: "Ran `make install` on the live host <twice>."},
		{ID: third, When: d.Mishaps[2].When, Text: "note (agent b): forgot the changelog"},
	}, d.Mishaps)

	// A session that wrote findings shows its prompt too, with one report.
	otherPage := getHTMLBody(t, mux, "/console/sessions/"+other.ID)
	require.Contains(t, otherPage, `data-first-prompt tabindex="0">fix the race in the watcher</blockquote>`)
	require.Contains(t, otherPage, "<h3>1 mishap reported</h3>")
	require.Contains(t, otherPage, `<dt>other</dt><dd>someone else&#39;s report `)
	require.NotContains(t, otherPage, "mishap-"+first)

	// One with neither draws neither.
	quietPage := getHTMLBody(t, mux, "/console/sessions/"+quiet.ID)
	require.NotContains(t, quietPage, "data-first-prompt")
	require.NotContains(t, quietPage, `id="session-mishaps"`)
	var q sessionDetail
	getJSON(t, mux, "/console/sessions/"+quiet.ID+"?format=json", &q)
	require.Empty(t, q.Prompt)
	require.Empty(t, q.Mishaps)

	// The peek fragment is a summary: it lists neither, and says how the
	// session ended.
	peek := getPeek(t, mux, "/console/sessions/"+sess.ID+"?peek=1").Body.String()
	require.NotContains(t, peek, `id="session-mishaps"`)
	require.NotContains(t, peek, "data-first-prompt")
}

// A session reports its mishaps as it ends, past the first events a long
// session's timeline holds: the page reads them on their own, so the cap
// never hides one.
func TestWkSession_MishapsOutliveTheTimelineCap(t *testing.T) {
	db, mux := newConsole(t)
	rec := events.NewRecorder(db)
	now := time.Now().UTC()
	sess := snSession(t, db, "cc/wk-long", "example-ops", core.SessionCompleted, "", time.Minute)
	for i := range sessionTimelineCap + 5 {
		_, err := rec.Record(context.Background(), core.Event{TS: now.Add(-time.Hour).Add(time.Duration(i) * time.Second),
			Kind: core.EventMemoryRead, SessionID: sess.ID, ItemID: "01ABC"})
		require.NoError(t, err)
	}
	report := wkMishap(t, rec, sess, now.Add(-time.Minute), map[string]any{
		"description": "live-state: restarted the wrong daemon", "type": "live-state"})

	var d sessionDetail
	getJSON(t, mux, "/console/sessions/"+sess.ID+"?format=json", &d)
	require.Len(t, d.Timeline, sessionTimelineCap)
	for _, e := range d.Timeline {
		require.NotEqual(t, report, e.ID, "the timeline's first events end before the report")
	}
	require.Len(t, d.Mishaps, 1)
	require.Equal(t, report, d.Mishaps[0].ID)
	require.Contains(t, getHTMLBody(t, mux, "/console/sessions/"+sess.ID),
		`<div id="mishap-`+report+`"><dt>live-state</dt><dd>restarted the wrong daemon `)
}

// The activity timeline says the order it lists its rows in, newest first.
// It said "in execution order" over rows listed newest first.
func TestWkSession_TimelineSaysNewestFirst(t *testing.T) {
	db, mux := newConsole(t)
	rec := events.NewRecorder(db)
	now := time.Now().UTC()
	sess := snSession(t, db, "cc/wk-order", "example-ops", core.SessionCompleted, "", time.Minute)
	var ids []string
	for i, tool := range []string{"memory_read", "recall", "tasks_claim"} {
		id, err := rec.Record(context.Background(), core.Event{TS: now.Add(-time.Hour).Add(time.Duration(i) * time.Minute),
			Kind: core.EventToolCall, SessionID: sess.ID, Payload: map[string]any{"tool": tool, "result": "ok"}})
		require.NoError(t, err)
		ids = append(ids, id)
	}

	page := getHTMLBody(t, mux, "/console/sessions/"+sess.ID)
	require.Contains(t, page, "<h2>Activity timeline</h2><span class=\"faint\">Every call, what reached the agent, plans and errors, newest first.</span>")
	require.NotContains(t, page, "execution order")
	feed := getHTMLBody(t, mux, "/console/sessions/"+sess.ID+"?part=timeline")
	feed = feed[strings.Index(feed, `id="ix-sfeed"`):]
	var drawn []string
	for _, m := range regexp.MustCompile(`<details class="ix-row[^"]*" data-sev="[a-z]*" data-id="([0-9A-Z]{26})"`).FindAllStringSubmatch(feed, -1) {
		drawn = append(drawn, m[1])
	}
	require.Equal(t, []string{ids[2], ids[1], ids[0]}, drawn, "the rows are newest first, as the heading says")
}
