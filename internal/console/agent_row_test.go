package console

// plan:console-next S3: one agent, one row, drawn once; one word for each
// state; a feed that says a thing once; and a session's page that answers
// five questions in order.

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
)

// agRow cuts an agent's row out of a page: from its id to the next row's, or
// the end of its list.
func agRow(t *testing.T, page, id string) string {
	t.Helper()
	at := strings.Index(page, `id="ag-`+id+`"`)
	require.GreaterOrEqual(t, at, 0, "no row for %s", id)
	rest := page[at:]
	if end := strings.Index(rest[1:], `id="ag-`); end > 0 {
		rest = rest[:end]
	}
	if end := strings.Index(rest, "</section>"); end > 0 {
		rest = rest[:end]
	}
	return rest
}

// The same agent is the same row on Now and on Sessions: its title, its
// project, its name as a chip that copies, its claim with the time left, and
// what it last said on the board. The Board draws no row of its own and
// links to Now.
func TestAgentRow_IsTheSameOnEveryScreen(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	sess := snSession(t, db, "cc/7c31a9e2-abcdef", "example-ops", core.SessionActive, "", time.Minute)
	task := snTask(t, db, "example-ops", "Fix the watcher race")
	snClaim(t, db, task, sess)
	bdPost(t, db, store.BoardMessage{Sender: store.BoardSender{Session: sess.ID, Project: "example-ops"}, ToSession: sess.ID,
		Type: store.BoardStatus, Schema: "status/1",
		Body: `{"reason":"none","schema":"status/1","state":"working","task":"` + task.ID + `"}`}, 3)

	for _, path := range []string{"/console/now", "/console/sessions"} {
		row := agRow(t, lkGet(t, mux, path), sess.ID)
		require.Contains(t, row, `data-mark="live" data-state="live"`, path)
		require.Contains(t, row, `data-peek data-list-row data-from="task">Fix the watcher race</a>`, path)
		require.Contains(t, row, `<a class="kit-tag is-plain" href="/console/projects/example-ops" data-peek>example-ops</a>`, path)
		require.Contains(t, row, `data-copy="cc/7c31a9e2-abcdef"`, "%s: the chip copies the whole name", path)
		require.Contains(t, row, `id="cl-`+task.ID+`"`, path)
		require.Regexp(t, `<span class="lease" data-lease-exp="[^"]+"><svg.*?</svg><span class="v">\d+m left</span>`, row, path)
		require.Regexp(t, `<p class="agent-said" data-said="[a-z]+"><svg.*?</svg><span>says it is working on it &middot; <time`, row, "%s: the title says which task", path)
		require.Regexp(t, `<span class="kit-when">running \d+m &middot; <time[^>]*>seen 1m ago</time></span>`, row, path)
		require.Contains(t, row, `action="/console/favorites/session/`+sess.ID+`"`, path)
	}
	// The Board draws no roster of its own: who is live is Now's, a link away.
	board := lkGet(t, mux, "/console/board")
	require.NotContains(t, board, "agent-row")
	require.NotContains(t, board, `id="ag-`+sess.ID+`"`)
	require.Contains(t, board, `<a class="bd-now" href="/console/now">Live agents on Now`)
}

// One predicate says which agents are live, so no two screens disagree: with
// open sessions gone quiet beside live ones, Now, the sidebar's count, the
// Sessions list, Projects and the Board count the same live agents, and the
// quiet ones have a word of their own.
func TestAgentLive_EveryScreenCountsTheSame(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	var live []core.Session
	for i := range 3 {
		live = append(live, snSession(t, db, fmt.Sprintf("cc/live%d", i), "example-ops", core.SessionActive, "", time.Duration(i+1)*time.Minute))
	}
	var quiet []core.Session
	for i := range 5 {
		quiet = append(quiet, snSession(t, db, fmt.Sprintf("cc/quiet%d", i), "example-ops", core.SessionActive, "", 2*time.Hour))
	}
	// Each of them says on the board that it is working; five no longer are.
	for _, s := range append(append([]core.Session{}, live...), quiet...) {
		bdPost(t, db, store.BoardMessage{Sender: store.BoardSender{Session: s.ID, Project: "example-ops"}, ToSession: live[0].ID,
			Type: store.BoardStatus, Schema: "status/1", Body: `{"reason":"none","schema":"status/1","state":"working"}`}, 5)
	}

	var now nowData
	getJSON(t, mux, "/console/now?format=json", &now)
	require.Equal(t, 3, now.AgentsLive)
	var list sessionsData
	getJSON(t, mux, "/console/sessions?format=json", &list)
	require.Equal(t, 3, list.Active)
	require.Equal(t, 5, list.Idle)
	var board bdPageData
	getJSON(t, mux, "/console/board", &board)
	require.Equal(t, 3, board.Glance.Working, "a status of an agent that is no longer live is not work going on")
	require.Len(t, board.Glance.Agents, 3)

	page := lkGet(t, mux, "/console/sessions")
	require.Regexp(t, `<li data-state="live"><b>3</b> <span class="hint term"><button[^>]*>live<`, page)
	require.Regexp(t, `<li data-state="idle"><b>5</b> <span class="hint term"><button[^>]*>idle<`, page)
	require.Equal(t, 1, strings.Count(page, `>live</button>`), "the page says how many are live once")
	require.Contains(t, page, `<i data-state="live" style="flex-grow:3"></i><i data-state="idle" style="flex-grow:5"></i>`, "the bar draws the same counts")
	require.Contains(t, page, `data-state="idle"`)
	require.NotRegexp(t, `\d+ (sessions )?active\b`, page, "open is not active")
	row := agRow(t, page, quiet[0].ID)
	require.Contains(t, row, `<span class="kit-chip is-quiet">idle</span>`)
	require.NotContains(t, agRow(t, page, live[0].ID), ">idle<")
	require.Contains(t, lkGet(t, mux, "/console/projects"), "3 working")
	for _, status := range []string{"live", "idle"} {
		var kept sessionsData
		getJSON(t, mux, "/console/sessions?format=json&status="+status, &kept)
		require.Len(t, kept.Sessions, map[string]int{"live": 3, "idle": 5}[status])
		for _, s := range kept.Sessions {
			require.EqualValues(t, status, s.State)
		}
	}
}

// A feed says a sentence from one source once, with how many times it was
// said and since when; another source's same sentence, and another sentence,
// keep their own lines in their places.
func TestCollapseRepeats_SaysAThingOnce(t *testing.T) {
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	row := func(id, session, summary string, ago int) eventRow {
		return eventRow{ID: id, Kind: "task.transition", SessionID: session, Summary: summary, When: at.Add(-time.Duration(ago) * time.Minute)}
	}
	got := collapseRepeats([]eventRow{
		row("e1", "s1", "ran the gardener", 1), row("e2", "s2", "closed a task", 2), row("e3", "s1", "ran the gardener", 3),
		row("e4", "s2", "ran the gardener", 4), row("e5", "s1", "ran the gardener", 5),
	})
	require.Len(t, got, 3)
	require.Equal(t, []string{"e1", "e2", "e4"}, []string{got[0].ID, got[1].ID, got[2].ID}, "the newest of each, in place")
	require.Equal(t, 3, got[0].Times)
	require.Equal(t, at.Add(-5*time.Minute), got[0].Since)
	require.Zero(t, got[1].Times)
	require.Zero(t, got[2].Times)
	require.Empty(t, collapseRepeats(nil))
}

// One source that says one thing for ever does not empty the wire: Now reads
// deeper, and what came before still has its line.
func TestNowWire_LooksPastOneBusySource(t *testing.T) {
	db, mux := newConsole(t)
	rec := events.NewRecorder(db)
	now := time.Now().UTC()
	record := func(kind core.EventKind, ago time.Duration, session string, payload map[string]any) {
		_, err := rec.Record(context.Background(), core.Event{Kind: kind, TS: now.Add(-ago), SessionID: session, ProjectSlug: "example-ops", Payload: payload})
		require.NoError(t, err)
	}
	quiet := snSession(t, db, "cc/earlier", "example-ops", core.SessionActive, "", time.Minute)
	record(core.EventSessionStarted, time.Hour, quiet.ID, nil)
	for i := range nowWireScans[0] + 30 {
		record(core.EventGardenerAction, time.Duration(i+1)*time.Second, "", map[string]any{"kind": "staleness"})
	}
	var data nowData
	getJSON(t, mux, "/console/now?format=json", &data)
	require.Len(t, data.Wire, 2)
	require.Equal(t, nowWireScans[0]+30, data.Wire[0].Times)
	require.Equal(t, quiet.ID, data.Wire[1].SessionID)
	require.Contains(t, getHTMLBody(t, mux, "/console/now"), fmt.Sprintf(`&times;%d</span>`, nowWireScans[0]+30))
}

// A session's page answers five questions, in this order: what it was asked,
// what it did, what it was given, what it cost, whether it went wrong. The
// timeline follows them, folded; asking for its latest events opens it. What
// the agent wrote is text: escaped, bounded, its hidden characters spelled out.
func TestSessionPage_AnswersFiveQuestionsInOrder(t *testing.T) {
	db, mux := newConsole(t)
	ctx := context.Background()
	rec := events.NewRecorder(db)
	sess := snSession(t, db, "cc/7c31a9e2", "example-ops", core.SessionCompleted, "The **disk** was full.", 10*time.Minute)
	snPrompt(t, rec, sess, "why is the <b>nightly</b> job slow?\u202e\n\nlook at the host first\n"+strings.Repeat("x", sessionAskedMax))
	require.NoError(t, store.CreateSession(ctx, db, core.Session{ID: mustID(t), Name: "cc/other", Status: core.SessionActive,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}))
	_, err := rec.Record(ctx, core.Event{Kind: core.EventToolCall, SessionID: sess.ID, Payload: map[string]any{"tool": "recall", "error": "no such project"}})
	require.NoError(t, err)
	wkMishap(t, rec, sess, time.Now().UTC(), map[string]any{"description": "shell-trap: an unquoted glob", "type": "shell-trap"})

	page := getHTMLBody(t, mux, "/console/sessions/"+sess.ID)
	at := -1
	for _, part := range []string{`data-title-from="prompt">why is the nightly job slow?`, `<p class="session-end" data-wrong>`,
		`id="session-asked"`, `id="session-did"`, `id="session-given"`, `id="session-cost"`, `id="session-wrong"`, `id="session-mishaps"`, `id="session-timeline"`} {
		next := strings.Index(page, part)
		require.Greater(t, next, at, "%s is missing or out of order", part)
		at = next
	}
	require.Contains(t, page, `tabindex="0">why is the &lt;b&gt;nightly&lt;/b&gt; job slow?`, "escaped")
	require.Contains(t, page, "look at the host first", "the prompt whole, past its first line")
	require.NotContains(t, page[strings.Index(page, `id="session-asked"`):strings.Index(page, `id="session-did"`)], "\u202e", "a hidden character is spelled out")
	require.Contains(t, page, "the start of it: the timeline has it whole", "and cut where it is long, saying so")
	require.Regexp(t, `ended with findings &middot; <strong>1 mishap \(shell-trap\)</strong>`, page)
	require.Regexp(t, `<details class="card session-timeline-card" id="session-timeline" data-live-skip>`, page, "folded")
	require.Regexp(t, `id="session-timeline" data-live-skip open>`, getHTMLBody(t, mux, "/console/sessions/"+sess.ID+"?timeline=latest"))
	require.Contains(t, page, `data-copy="cc/7c31a9e2"`, "the name is a chip that copies")

	// The panel is titled the same, and says how it ended.
	peek := getPeek(t, mux, "/console/sessions/"+sess.ID+"?peek=1")
	require.Equal(t, http.StatusOK, peek.Code)
	require.Contains(t, peek.Body.String(), `<h2 class="peek-title">why is the nightly job slow?`)
	require.Contains(t, peek.Body.String(), "1 mishap (shell-trap)")

	// One that went well says that nothing says otherwise.
	fine := snSession(t, db, "cc/fine", "example-ops", core.SessionCompleted, "Done.", time.Minute)
	page = getHTMLBody(t, mux, "/console/sessions/"+fine.ID)
	require.Contains(t, page, "ended with findings &middot; no mishap reported &middot; no claim left behind</p>")
	require.Contains(t, page, "Nothing says so: no mishap, no failed call, no claim left behind.")
	require.NotContains(t, page, "data-wrong")
}

// What reached a session is named, the items it opened first, and a claim
// that lapsed in its hands is said twice: in the line under its title and
// where the page says whether it went wrong.
func TestSessionPage_SaysWhatReachedItAndWhatItLeftBehind(t *testing.T) {
	db, mgr, mux := newConsoleWithFiles(t)
	ctx := context.Background()
	rec := events.NewRecorder(db)
	sess := snSession(t, db, "cc/reached", "example-ops", core.SessionActive, "", 2*time.Hour)
	seen := writeMemory(t, mgr, core.KindGotcha, "example-ops", "pool-boot-race", "a fact")
	opened := writeMemory(t, mgr, core.KindDecision, "example-ops", "one-pool", "another")
	id, err := rec.Record(ctx, core.Event{Kind: core.EventInjected, SessionID: sess.ID, ProjectSlug: "example-ops",
		Payload: map[string]any{"hook": "SessionStart", "content": "briefing", "item_ids": []string{seen.ID, opened.ID}}})
	require.NoError(t, err)
	_, err = rec.Record(ctx, core.Event{Kind: core.EventMemoryRead, SessionID: sess.ID, ItemID: opened.ID})
	require.NoError(t, err)
	task := snTask(t, db, "example-ops", "Move the exporter")
	_, err = store.ClaimTask(ctx, db, task.ID, sess.ID, time.Minute, time.Now().UTC().Add(-time.Hour))
	require.NoError(t, err)

	page := getHTMLBody(t, mux, "/console/sessions/"+sess.ID)
	given := page[strings.Index(page, `id="session-given"`):strings.Index(page, `id="session-cost"`)]
	require.Contains(t, given, "it opened 1 of 2 (50%)")
	require.Contains(t, given, `href="/console/events/`+id+`"`)
	names := regexp.MustCompile(`id="given-([0-9A-Z]{26})"`).FindAllStringSubmatch(given, -1)
	require.Len(t, names, 2)
	require.Equal(t, opened.ID, names[0][1], "the ones it opened first")
	require.Contains(t, given, "<small>opened &middot; decision</small>")
	require.Contains(t, page, "<strong>let 1 claim lapse</strong>")
	require.Contains(t, page[strings.Index(page, `id="session-wrong"`):], `id="left-`+task.ID+`"`)
}

// The second line joins what there is of it, with one dot between two parts
// and none before the first.
func TestAgentRow_TheSecondLineJoinsItsParts(t *testing.T) {
	svc, err := New(Config{APIKey: testKey})
	require.NoError(t, err)
	today := &nowContribVM{Closed: 2}
	for want, r := range map[string]agentRow{
		"holds no claim":                                                      {},
		"holds no claim &middot; read the logs":                               {Line: "read the logs"},
		"holds no claim &middot; today 2 tasks closed":                        {Today: today},
		"holds no claim &middot; read the logs &middot; today 2 tasks closed": {Line: "read the logs", Today: today},
		"today 2 tasks closed":                                                {Today: today, Claims: []nowClaimVM{{ID: "01T", Title: "A task"}}},
	} {
		r.ID, r.Name, r.State = "01S", "cc/7c31a9e2", store.SessionStateLive
		var b strings.Builder
		require.NoError(t, svc.pages["now"].ExecuteTemplate(&b, "agent-row", r))
		require.Contains(t, b.String(), `<span class="kit-sub">`+want+`</span>`)
	}
}
