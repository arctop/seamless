package console

// Now's first zone is the fleet at a glance: a card for each agent on duty,
// in a place it keeps, that says how it stands, lists its last interactions
// and draws its hour.

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
)

// nfAct records one event of sess, ago before now, and answers its id.
func nfAct(t *testing.T, rec *events.Recorder, sess core.Session, ago time.Duration, kind core.EventKind, payload map[string]any) string {
	t.Helper()
	id, err := rec.Record(context.Background(), core.Event{TS: time.Now().UTC().Add(-ago), Kind: kind,
		SessionID: sess.ID, ProjectSlug: sess.ProjectSlug, Payload: payload})
	require.NoError(t, err)
	return id
}

// nfCall is a tool call's payload.
func nfCall(tool string, args map[string]any) map[string]any {
	return map[string]any{"tool": tool, "args": args, "result": "ok", "duration_ms": 12}
}

// nfAgents is Now's agents by their session ids, and their order.
func nfAgents(t *testing.T, mux *http.ServeMux) (map[string]nowAgentVM, []string, nowData) {
	t.Helper()
	var data nowData
	getJSON(t, mux, "/console/now?format=json", &data)
	byID := map[string]nowAgentVM{}
	var order []string
	for _, a := range data.Agents {
		byID[a.ID] = a
		order = append(order, a.ID)
	}
	return byID, order, data
}

// nfHeld creates a task sess has claimed, its lease live, changed by edit.
func nfHeld(t *testing.T, db *sql.DB, sess core.Session, title string, edit func(*core.Task)) core.Task {
	t.Helper()
	now := time.Now().UTC()
	exp := now.Add(time.Hour)
	task := core.Task{ID: mustID(t), ProjectSlug: sess.ProjectSlug, Title: title, Status: core.TaskInProgress,
		ClaimedBy: sess.ID, LeaseExpiresAt: &exp, CreatedBy: "test", CreatedAt: now.Add(-time.Hour), UpdatedAt: now}
	if edit != nil {
		edit(&task)
	}
	require.NoError(t, store.CreateTask(context.Background(), db, task))
	return task
}

// A card lists what its agent last did, newest first, as the Interactions feed
// would: the tool it called and what the call was about (a task by its title,
// not its id, shown as every title is while the JSON keeps it as written), a
// failure marked, the same call made again and again said once
// with how many times, and a recall's own echo left out. Each line opens its
// event.
func TestNowCard_ListsWhatItsAgentLastDid(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	rec := events.NewRecorder(db)
	sess := snSession(t, db, "cc/5ca1ab1e-busy", "example-ops", core.SessionActive, "", time.Minute)
	task := snTask(t, db, "example-ops", "Rotate the backup key -- tonight")

	nfAct(t, rec, sess, 30*time.Minute, core.EventToolCall, nfCall("memory_read", map[string]any{"name": "ops-restore-from-snapshot"}))
	recall := nfAct(t, rec, sess, 20*time.Minute, core.EventToolCall, nfCall("recall", map[string]any{"query": "key rotation order"}))
	nfAct(t, rec, sess, 20*time.Minute, core.EventInjected, map[string]any{"source": "recall", "query": "key rotation order", "item_ids": []any{"01A"}})
	failed := nfAct(t, rec, sess, 12*time.Minute, core.EventToolCall, map[string]any{"tool": "notes_update",
		"args": map[string]any{"slug": "ops-restore-runbook"}, "is_error": true, "error": "expect_hash does not match", "duration_ms": 9})
	for _, ago := range []time.Duration{8, 7, 6} {
		nfAct(t, rec, sess, ago*time.Minute, core.EventToolCall, nfCall("tasks_claim", map[string]any{"id": task.ID}))
	}
	claim := nfAct(t, rec, sess, 5*time.Minute, core.EventToolCall, nfCall("tasks_claim", map[string]any{"id": task.ID}))
	update := nfAct(t, rec, sess, 2*time.Minute, core.EventToolCall, nfCall("tasks_update", map[string]any{"id": task.ID, "body_append": "The new key is in place."}))

	agents, _, _ := nfAgents(t, mux)
	did := agents[sess.ID].Did
	require.Len(t, did, nowDidRows, "the last few, not the whole feed")
	type line struct {
		ID, What, About string
		Failed          bool
		Times           int
	}
	var got []line
	for _, d := range did {
		require.True(t, d.Tool)
		got = append(got, line{d.ID, d.What, d.About, d.Failed, d.Times})
	}
	require.Equal(t, []line{
		{update, "tasks_update", "Rotate the backup key -- tonight", false, 0},
		{claim, "tasks_claim", "Rotate the backup key -- tonight", false, 4},
		{failed, "notes_update", "ops-restore-runbook", true, 0},
		{recall, "recall", "key rotation order", false, 0},
	}, got)

	card := agRow(t, lkGet(t, mux, "/console/now"), sess.ID)
	require.Contains(t, card, `<ol class="agent-did" aria-label="Its last interactions">`)
	require.Regexp(t, `<a id="ai-`+update+`" href="/console/events/`+update+`"><time[^>]*>2m</time><svg.*?</svg><b class="mono">tasks_update</b><span>Rotate the backup key: tonight</span></a>`, card)
	require.Regexp(t, `<a id="ai-`+claim+`"[^>]*>.*?<b class="mono">tasks_claim</b><span>Rotate the backup key: tonight</span><small title="4 times in a row">&times;4</small></a>`, card)
	require.Regexp(t, `<a id="ai-`+failed+`" href="/console/events/`+failed+`" data-failed>.*?<b class="mono">notes_update</b><span>ops-restore-runbook</span><em>failed</em></a>`, card)
	require.NotContains(t, card, task.ID[:18], "a task is named by its title")
	require.Equal(t, 4, strings.Count(card, `<li><a id="ai-`))
}

// What an agent was asked is a line of its card: the prompt's first line, a
// secret in it redacted, with how many memories reached the agent beside it.
// A session's start says the briefing reached it. An agent nothing was
// recorded for says so.
func TestNowCard_SaysWhatItsAgentWasAsked(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	rec := events.NewRecorder(db)
	asked := snSession(t, db, "cc/a5ced001-asked", "example-ops", core.SessionActive, "", time.Minute)
	fresh := snSession(t, db, "cc/f7e5h000-fresh", "example-ops", core.SessionActive, "", time.Minute)
	token := "ghp_" + strings.Repeat("a1B2", 9)

	nfAct(t, rec, asked, 9*time.Minute, core.EventInjected, map[string]any{"hook": nowHookStart, "content": "<seam-briefing>…</seam-briefing>"})
	nfAct(t, rec, asked, 6*time.Minute, core.EventInjected, map[string]any{"hook": "user-prompt-submit",
		"prompt": "Rotate the key " + token + " tonight.\nThen verify one restore.", "content": "<seam-recall>…</seam-recall>", "item_ids": []any{"01A", "01B"}})
	nfAct(t, rec, asked, 3*time.Minute, core.EventHookPrompt, map[string]any{"hook": "user-prompt-submit", "prompt": "And the staging pool?", "matched": false})

	agents, _, _ := nfAgents(t, mux)
	did := agents[asked.ID].Did
	require.Len(t, did, 3)
	require.Equal(t, "Prompt", did[0].What)
	require.Equal(t, "And the staging pool?", did[0].About)
	require.Zero(t, did[0].Items)
	require.Equal(t, "Prompt", did[1].What)
	require.True(t, strings.HasPrefix(did[1].About, "Rotate the key "), did[1].About)
	require.NotContains(t, did[1].About, "Then verify", "its first line")
	require.Equal(t, 2, did[1].Items)
	require.Equal(t, "Briefing", did[2].What)
	require.Empty(t, did[2].About)
	require.Empty(t, agents[fresh.ID].Did)

	page := lkGet(t, mux, "/console/now")
	require.NotContains(t, page, token, "a secret in a prompt never reaches the card")
	card := agRow(t, page, asked.ID)
	require.Regexp(t, `<b>Prompt</b><span>Rotate the key [^<]* tonight\.</span><small title="2 memories reached it">2 memories</small>`, card)
	require.Contains(t, card, `<b>Briefing</b></a>`)
	require.Contains(t, agRow(t, page, fresh.ID), `<p class="agent-did is-none">No interaction recorded yet.</p>`)
}

// A call names a task by its title only where the request may read the task:
// one in a locked project stays an id's tail, on the page and in the JSON.
func TestNowCard_ALockedProjectsTaskKeepsItsTitle(t *testing.T) {
	lc := newLockedConsole(t)
	now := time.Now().UTC()
	open := core.Session{ID: mustID(t), Name: "cc/0b5e1ab1-ops", ProjectSlug: openSlug, Status: core.SessionActive,
		CreatedAt: now.Add(-time.Hour), UpdatedAt: now}
	require.NoError(t, store.CreateSession(context.Background(), lc.db, open))
	nfAct(t, events.NewRecorder(lc.db), open, time.Minute, core.EventToolCall, nfCall("tasks_update", map[string]any{"id": lc.taskID}))

	for _, accept := range []string{"text/html", "application/json"} {
		req := httptest.NewRequest(http.MethodGet, "/console/now", nil)
		req.Header.Set("Authorization", "Bearer "+testKey)
		req.Header.Set("Accept", accept)
		rr := lc.do(req)
		require.Equal(t, http.StatusOK, rr.Code)
		body := rr.Body.String()
		require.Contains(t, body, open.ID, accept)
		require.Contains(t, body, "tasks_update", accept)
		require.Contains(t, body, shortID(lc.taskID), "%s: the call is still said, by the id's tail", accept)
		require.NotContains(t, body, lockedSecret, accept)
		require.NotContains(t, body, "reconcile", accept)
	}
}

// An agent stands one way, what asks for the owner first: a step it has
// claimed waits on the owner, or its own status asked for the owner and still
// waits; else its last status says it is blocked; else it was heard from in
// the last five minutes, or was not. The head counts the fleet the same way,
// and only the ways some agent stands.
func TestNow_EveryAgentStandsOneWay(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	live := func(name string, ago time.Duration) core.Session {
		return snSession(t, db, name, "example-ops", core.SessionActive, "", ago)
	}
	working := live("cc/00000001-working", time.Minute)
	quiet := live("cc/00000002-quiet", 12*time.Minute)
	gated := live("cc/00000003-gated", time.Minute)
	asking := live("cc/00000004-asking", 12*time.Minute)
	blocked := live("cc/00000005-blocked", time.Minute)
	elsewhere := live("cc/00000006-elsewhere", time.Minute)

	ownerGate := func(tk *core.Task) { tk.Gate = core.TaskGate{Who: "owner", What: "pick the change window"} }
	nfHeld(t, db, gated, "Move the exporter to its new port", ownerGate)
	nfHeld(t, db, elsewhere, "Sign the vendor contract", func(tk *core.Task) { tk.Gate = core.TaskGate{Who: "legal", What: "countersign"} })
	asked := core.Task{ID: mustID(t), ProjectSlug: "example-ops", Title: "Choose the staging data source", Status: core.TaskOpen,
		CreatedBy: "test", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	ownerGate(&asked)
	require.NoError(t, store.CreateTask(context.Background(), db, asked))
	status := func(sess core.Session, body string, needsOwner bool) {
		bdPost(t, db, store.BoardMessage{Sender: store.BoardSender{Session: sess.ID, Project: "example-ops"}, ToSession: working.ID,
			Type: store.BoardStatus, Schema: "status/1", Body: body, NeedsOwner: needsOwner}, 3)
	}
	status(asking, `{"reason":"needs_decision","schema":"status/1","state":"blocked","task":"`+asked.ID+`"}`, true)
	status(blocked, `{"reason":"test_failure","schema":"status/1","state":"blocked"}`, false)

	agents, _, data := nfAgents(t, mux)
	for id, want := range map[string]string{
		working.ID: nowBeatWorking, quiet.ID: nowBeatQuiet, gated.ID: nowBeatWaits, asking.ID: nowBeatWaits,
		blocked.ID: nowBeatBlocked, elsewhere.ID: nowBeatWorking,
	} {
		require.Equal(t, want, agents[id].State, agents[id].Name)
	}
	require.Equal(t, []nowBeatVM{{Key: nowBeatWaits, N: 2}, {Key: nowBeatBlocked, N: 1}, {Key: nowBeatWorking, N: 2}, {Key: nowBeatQuiet, N: 1}}, data.Beats)

	page := lkGet(t, mux, "/console/now")
	require.Regexp(t, `<ul class="now-beats" aria-label="How they stand"><li data-beat="waits" title="[^"]+"><i aria-hidden="true"></i><strong>2</strong> wait on you</li><li data-beat="blocked" title="[^"]+"><i aria-hidden="true"></i><strong>1</strong> blocked</li><li data-beat="working"[^>]*><i aria-hidden="true"></i><strong>2</strong> working</li><li data-beat="quiet"[^>]*><i aria-hidden="true"></i><strong>1</strong> quiet</li></ul>`, page)
	for id, chip := range map[string]string{
		working.ID: `data-beat="working"`, quiet.ID: `data-beat="quiet"`, gated.ID: `data-beat="waits"`, blocked.ID: `data-beat="blocked"`,
	} {
		require.Contains(t, agRow(t, page, id), chip)
	}
	require.Contains(t, agRow(t, page, gated.ID), `<span class="kit-chip is-wait is-fill">waits on you</span>`)
	require.Contains(t, agRow(t, page, blocked.ID), `<span class="kit-chip is-danger is-fill">blocked</span>`)
	require.Contains(t, agRow(t, page, working.ID), `<span class="kit-chip is-brand is-fill">working</span>`)
	require.Contains(t, agRow(t, page, quiet.ID), `<span class="kit-chip is-plain is-fill">quiet</span>`)

	// A fleet that all stands one way counts one way.
	db2, mux2 := newConsoleFeatures(t, bdOn)
	snSession(t, db2, "cc/00000007-alone", "example-ops", core.SessionActive, "", time.Minute)
	_, _, alone := nfAgents(t, mux2)
	require.Equal(t, []nowBeatVM{{Key: nowBeatWorking, N: 1}}, alone.Beats)
	require.Contains(t, lkGet(t, mux2, "/console/now"), `<strong>1</strong> working</li></ul>`)
}

// The cards keep their places: by project, then in the order the sessions
// began, whichever agent was heard from last. So the eye finds an agent where
// it was a moment ago.
func TestNow_CardsKeepTheirPlaces(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	now := time.Now().UTC()
	session := func(name, project string, began, seen time.Duration) string {
		id := mustID(t)
		require.NoError(t, store.CreateSession(context.Background(), db, core.Session{ID: id, Name: name, ProjectSlug: project,
			Status: core.SessionActive, CreatedAt: now.Add(-began), UpdatedAt: now.Add(-seen)}))
		return id
	}
	webOld := session("cc/00000011-web-old", "example-web", 50*time.Minute, 9*time.Minute)
	opsNew := session("cc/00000012-ops-new", "example-ops", 10*time.Minute, time.Minute)
	opsOld := session("cc/00000013-ops-old", "example-ops", 40*time.Minute, 8*time.Minute)
	webNew := session("cc/00000014-web-new", "example-web", 5*time.Minute, 2*time.Minute)

	want := []string{opsOld, opsNew, webOld, webNew}
	_, order, _ := nfAgents(t, mux)
	require.Equal(t, want, order)

	// The quietest of them reports in: nothing moves.
	require.NoError(t, store.TouchSession(context.Background(), db, webOld, time.Now().UTC()))
	_, order, _ = nfAgents(t, mux)
	require.Equal(t, want, order)

	page := lkGet(t, mux, "/console/now")
	at := -1
	for _, id := range want {
		next := strings.Index(page, `id="ag-`+id+`"`)
		require.Greater(t, next, at, "the page draws them in that order")
		at = next
	}
}

// A card draws its agent's hour: twelve five-minute cells, oldest first, of
// every event the agent left, against the busiest cell of any agent on the
// page, with the figures in words for a reader that sees no bars.
func TestNow_ACardDrawsItsAgentsHour(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	rec := events.NewRecorder(db)
	busy := snSession(t, db, "cc/00000021-busy", "example-ops", core.SessionActive, "", time.Minute)
	calm := snSession(t, db, "cc/00000022-calm", "example-ops", core.SessionActive, "", time.Minute)
	for _, ago := range []time.Duration{58, 31, 4, 3, 2} {
		nfAct(t, rec, busy, ago*time.Minute, core.EventToolCall, nfCall("recall", map[string]any{"query": "q"}))
	}
	nfAct(t, rec, busy, 90*time.Minute, core.EventToolCall, nfCall("recall", map[string]any{"query": "before the hour"}))
	nfAct(t, rec, calm, 33*time.Minute, core.EventMemoryWritten, map[string]any{"name": "x"})

	agents, _, _ := nfAgents(t, mux)
	require.Equal(t, []int{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 3}, agents[busy.ID].Pace.Cells)
	require.Equal(t, 5, agents[busy.ID].Pace.Total)
	require.Equal(t, []int{0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0}, agents[calm.ID].Pace.Cells, "every kind counts, not only the interactions")
	require.Equal(t, 1, agents[calm.ID].Pace.Total)

	page := lkGet(t, mux, "/console/now")
	card := agRow(t, page, busy.ID)
	require.Contains(t, card, `<svg class="pace" viewBox="0 0 118 20" role="img" aria-label="5 events in the last hour, 3 of them in the last five minutes">`)
	require.Contains(t, card, `<strong>5</strong> events/h`)
	require.Contains(t, agRow(t, page, calm.ID), `aria-label="1 event in the last hour, 0 of them in the last five minutes"`)

	// One scale for every card: the same count is the same height on two
	// cards, and a taller peak elsewhere lowers both.
	alone := string(paceStrip(nowPaceVM{Cells: []int{0, 2, 0}, Total: 2, Peak: 2}))
	beside := string(paceStrip(nowPaceVM{Cells: []int{0, 2, 0}, Total: 2, Peak: 8}))
	require.NotEqual(t, alone, beside)
	require.Contains(t, alone, `<path class="pace-last" d=""></path>`, "the last cell is empty: nothing is drawn in the accent")
	require.Contains(t, string(paceStrip(nowPaceVM{Cells: []int{0, 0, 1}, Total: 1, Peak: 1})), `<path class="pace-past" d=""></path>`)
	require.Empty(t, paceStrip(nowPaceVM{}))
}

// The loose end an agent let lapse, and the plan an agent is in, wear that
// agent's face: the same one its card does.
func TestNow_AHolderIsDrawnWithItsFace(t *testing.T) {
	f := nwSeedFleet(t)
	page := getPeek(t, f.mux, "/console/now").Body.String()
	tile, src, _ := strings.Cut(afIdent(t, agRow(t, page, f.holder), "the holder's card"), " ")
	small := `<span class="bd-avatar is-sm ` + tile + `" aria-hidden="true" title="cc/nwholder"><img src="` + src + `" alt="" loading="lazy"></span>`

	plan := page[strings.Index(page, `<span class="nm" title="plan:`+f.notedPlan+`"`):]
	plan = plan[:strings.Index(plan, "</a>")]
	require.Contains(t, plan, small, "the plan it works in")
	require.Contains(t, page, `<span class="now-holder">`+small+`claimed by <a href="/console/sessions/`+f.holder+`">`,
		"the claim it let lapse, in Loose ends")
}
