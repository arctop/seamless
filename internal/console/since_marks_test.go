package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/diary"
	"github.com/arctop/seamless/internal/store"
)

// snSetStamp sets the owner's stamp to at, as a press then did.
func snSetStamp(t *testing.T, db *sql.DB, at time.Time) {
	t.Helper()
	require.NoError(t, store.SetSetting(context.Background(), db, store.SettingLastSeen, core.FormatTime(at)))
}

// snTaskRow is a task's row on the Tasks list: from its id to the next row.
func snTaskRow(t *testing.T, page, id string) string {
	t.Helper()
	at := strings.Index(page, `id="tl-`+id+`"`)
	require.GreaterOrEqual(t, at, 0, "no row for %s", id)
	row := page[at:]
	if end := strings.Index(row[1:], `<div class="kit-row is-list`); end >= 0 {
		row = row[:end+1]
	}
	return row
}

// snFixture is a fleet with a stamp two hours old: a plan a step of which
// closed and another was claimed since, a plan nothing moved in, a task
// outside any plan that was claimed since and one that was not touched.
type snFixture struct {
	stamp                          time.Time
	closed, claimed, still         string // steps of plan rollout
	quiet                          string // the one step of plan parked
	looseClaimed, looseStill, done string // tasks outside a plan
}

func snSeed(t *testing.T, db *sql.DB) snFixture {
	t.Helper()
	now := time.Now().UTC()
	f := snFixture{stamp: now.Add(-2 * time.Hour)}
	before := now.Add(-48 * time.Hour)
	old := func(k *core.Task) { k.CreatedAt, k.UpdatedAt = before, before }
	for _, p := range []string{"example-ops", "example-web"} {
		_, err := store.EnsureProject(context.Background(), db, p, p)
		require.NoError(t, err)
	}
	f.closed = pvbStep(t, db, "example-ops", "rollout", "Write the migration", before, nil)
	f.claimed = pvbStep(t, db, "example-ops", "rollout", "Benchmark the replay", before.Add(time.Minute), nil)
	f.still = pvbStep(t, db, "example-ops", "rollout", "Ship the rollout", before.Add(2*time.Minute), nil)
	f.quiet = pvbStep(t, db, "example-ops", "parked", "Wait for the vendor", before, nil)
	f.looseClaimed = opTask(t, db, "example-ops", "Rotate the staging key", old)
	f.looseStill = opTask(t, db, "example-ops", "Tidy the fixtures", old)
	f.done = opTask(t, db, "example-web", "Fix the flaky test", old)
	// Before the stamp: nothing of this is news.
	snMove(t, db, f.done, "example-web", f.stamp.Add(-time.Hour), map[string]any{"to": "done", "from": "open"}, core.TaskDone)
	// Since the stamp.
	snMove(t, db, f.closed, "example-ops", f.stamp.Add(30*time.Minute), map[string]any{"to": "done", "from": "open"}, core.TaskDone)
	snMove(t, db, f.claimed, "example-ops", f.stamp.Add(40*time.Minute), map[string]any{"to": "in_progress", "claimed_by": "S1"}, core.TaskInProgress)
	snMove(t, db, f.looseClaimed, "example-ops", f.stamp.Add(50*time.Minute), map[string]any{"to": "in_progress", "claimed_by": "S1"}, core.TaskInProgress)
	snSetStamp(t, db, f.stamp)
	return f
}

const snRolloutLine = "Write the migration closed, 1 of 3 now; Benchmark the replay was claimed"

// A plan that moved since the stamp shows its line: on its card on Plans,
// on its own page and in its JSON, and in GET /console/since. A plan that
// did not move shows none, and the board counts the ones that did. The
// Diary feature is off throughout, and no usage figure rides along.
func TestSince_APlanThatMovedShowsItsLine(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{})
	snSeed(t, db)
	require.Equal(t, http.StatusForbidden, getPeek(t, mux, "/console/diary?format=json").Code, "the Diary is off")

	board := getHTMLBody(t, mux, "/console/plans")
	card := pvbCard(t, board, "example-ops", "rollout")
	require.Contains(t, card, `<div class="plan-since" id="since-plan-example-ops:rollout" data-since-line>`+
		`<span class="kit-chip is-brand is-fill" title="Changed since you caught up">new</span><span>`+snRolloutLine+`</span></div>`)
	require.Less(t, strings.Index(card, `class="wk-plan-meta"`), strings.Index(card, `data-since-line`), "the line sits on the card, under its track")
	require.Less(t, strings.Index(card, `data-since-line`), strings.Index(card, `data-plan-now`), "and over what can be done with the plan now")
	require.Contains(t, ppBlock(t, card, `<header class="wk-plan-hd">`, "</header>"), `data-since-mark`, "and the card's head carries the mark")
	require.Contains(t, card, `<b>1</b> of 3<span class="sr-only"> steps closed</span>`, "the line's \"1 of 3 now\" is the card's own count")
	require.NotContains(t, pvbCard(t, board, "example-ops", "parked"), "data-since-line", "a plan that did not move has no line")
	require.Contains(t, board, `<form class="plan-since plan-since-all" id="plans-since" method="post" action="/console/since">`)
	require.Regexp(t, `<span>1 plan moved since you caught up <time [^>]*>2h ago</time></span>`, board)
	require.Contains(t, board, `<input type="hidden" name="next" value="/console/plans">`)

	page := getHTMLBody(t, mux, "/console/plans/rollout?project=example-ops")
	require.Contains(t, page, `data-since-line><span class="kit-chip is-brand is-fill" title="Changed since you caught up">new</span><span>`+snRolloutLine+`</span>`)
	require.NotContains(t, getHTMLBody(t, mux, "/console/plans/parked?project=example-ops"), "data-since-line")

	var detail struct {
		Since *planSince `json:"since"`
	}
	getJSON(t, mux, "/console/plans/rollout?project=example-ops&format=json", &detail)
	require.NotNil(t, detail.Since)
	require.Equal(t, snRolloutLine, detail.Since.Line)

	var digest struct {
		Since    time.Time          `json:"since"`
		CaughtUp time.Time          `json:"caughtUp"`
		Plans    []diary.PlanChange `json:"plans"`
		store.ActivitySince
	}
	raw := getPeek(t, mux, "/console/since").Body.String()
	require.NoError(t, json.Unmarshal([]byte(raw), &digest))
	require.True(t, digest.Since.Equal(digest.CaughtUp), "with no t the span starts at the owner's stamp")
	require.Len(t, digest.Plans, 1)
	require.Equal(t, snRolloutLine, digest.Plans[0].Line)
	require.Equal(t, 1, digest.TasksClosed, "the six counts ride along: the step that closed since")
	for _, usage := range []string{"token", "minutes", "busy"} {
		require.NotContains(t, strings.ToLower(raw), usage, "no usage figure with the Diary off")
	}
}

// What the owner did from the console is no news to the owner: a step that
// stands where they put it carries no mark and its plan no line, until an
// agent moves it. A step they closed still counts in the line of a plan others moved, and
// GET /console/since says all of it.
func TestSince_WhatTheOwnerDidIsNoNews(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{})
	f := snSeed(t, db)
	mine := func(id string, after time.Duration, payload map[string]any, status core.TaskStatus) {
		payload["by"] = "console"
		snMove(t, db, id, "example-ops", f.stamp.Add(after), payload, status)
	}
	mine(f.quiet, 60*time.Minute, map[string]any{"to": "dropped", "from": "open"}, core.TaskDropped)
	mine(f.looseStill, 61*time.Minute, map[string]any{"to": "dropped", "from": "open"}, core.TaskDropped)
	mine(f.still, 62*time.Minute, map[string]any{"to": "done", "from": "open"}, core.TaskDone)

	require.NotContains(t, snTaskRow(t, getHTMLBody(t, mux, "/console/tasks?closed=all"), f.looseStill), "since you caught up")
	require.NotContains(t, getHTMLBody(t, mux, "/console/plans/parked?project=example-ops"), "data-since-line", "a plan only the owner moved")
	board := getHTMLBody(t, mux, "/console/plans")
	require.Contains(t, pvbCard(t, board, "example-ops", "rollout"), "2 steps closed, 2 of 3 now; Benchmark the replay was claimed")
	var digest struct {
		Plans []diary.PlanChange `json:"plans"`
	}
	getJSON(t, mux, "/console/since", &digest)
	require.Len(t, digest.Plans, 2, "the JSON says all of it, and whose it was")

	snMove(t, db, f.looseStill, "example-ops", f.stamp.Add(70*time.Minute), map[string]any{"to": "open", "from": "dropped"}, core.TaskOpen)
	snMove(t, db, f.looseStill, "example-ops", f.stamp.Add(71*time.Minute), map[string]any{"to": "in_progress", "claimed_by": "S1"}, core.TaskInProgress)
	require.Contains(t, snTaskRow(t, getHTMLBody(t, mux, "/console/tasks"), f.looseStill), "Claimed since you caught up")
}

// A plan shipped since the stamp carries the mark in the Shipped fold, with
// its line as the mark's title.
func TestSince_AShippedPlanIsMarkedInItsFold(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC()
	last := pvbStep(t, db, "example-ops", "wrapup", "The last step", now.Add(-24*time.Hour), nil)
	snMove(t, db, last, "example-ops", now.Add(-time.Hour), map[string]any{"to": "done", "from": "open"}, core.TaskDone)
	snSetStamp(t, db, now.Add(-2*time.Hour))

	board := getHTMLBody(t, mux, "/console/plans")
	require.Contains(t, board, `<span class="kit-chip is-brand is-fill" data-since-line title="Shipped: The last step closed, 1 of 1 now">new</span>`)
	require.Regexp(t, `<span>1 plan moved since you caught up`, board)
}

// A row of Tasks that moved since the stamp carries the "new" mark, with
// what it did as the mark's title; a row that did not move, and one that
// moved before the stamp, carry none. With no stamp, and with one older
// than the console counts from, nothing is marked.
func TestSince_TasksRowsCarryTheNewMark(t *testing.T) {
	db, mux := newConsole(t)
	f := snSeed(t, db)

	list := getHTMLBody(t, mux, "/console/tasks?closed=all")
	require.Contains(t, snTaskRow(t, list, f.looseClaimed),
		`<span class="kit-chip is-brand is-fill" data-since-new title="Claimed since you caught up">new</span>`)
	require.NotContains(t, snTaskRow(t, list, f.looseStill), "data-since-new")
	require.NotContains(t, snTaskRow(t, list, f.done), "data-since-new", "closed before the stamp: not news")
	require.Contains(t, snTaskRow(t, list, f.claimed), `data-since-new title="Claimed since you caught up"`,
		"a plan's step that waits on the owner is on the default list, and marked there too")
	require.Equal(t, 2, strings.Count(list, "data-since-new"))

	// Plan steps too, when the list shows them.
	steps := getHTMLBody(t, mux, "/console/tasks?steps=1&closed=all")
	require.Contains(t, snTaskRow(t, steps, f.closed), `data-since-new title="Closed since you caught up"`)
	require.Contains(t, snTaskRow(t, steps, f.claimed), `data-since-new title="Claimed since you caught up"`)
	require.NotContains(t, snTaskRow(t, steps, f.still), "data-since-new")

	snSetStamp(t, db, time.Now().UTC().Add(-91*24*time.Hour))
	require.NotContains(t, getHTMLBody(t, mux, "/console/tasks?steps=1&closed=all"), "data-since-new",
		"a stamp older than 90 days is no frame: nothing is marked")
	require.NotContains(t, getHTMLBody(t, mux, "/console/plans"), "data-since-line")
	require.NoError(t, store.DeleteSetting(context.Background(), db, store.SettingLastSeen))
	require.NotContains(t, getHTMLBody(t, mux, "/console/tasks?steps=1&closed=all"), "data-since-new", "no stamp: nothing is marked")
}

// A project's Plans & tasks tab opens with what the project did since the
// stamp: each plan that moved with its line, a link to its card while it
// has one, then its tasks outside a plan. A project nothing moved in shows
// no such block.
func TestSince_AProjectsTabSaysWhatMoved(t *testing.T) {
	db, mux := newConsole(t)
	snSeed(t, db)

	panel := tabPanel(t, getHTMLBody(t, mux, "/console/projects/example-ops?tab=tasks"), "tasks")
	require.Contains(t, panel, `<div class="plan-since-all" id="project-since">`)
	require.Contains(t, panel, `<div class="plan-since" id="since-plan-rollout" data-since-line><span class="kit-chip is-brand is-fill" title="Changed since you caught up">new</span>`+
		`<a class="mono" href="#plan-rollout" data-jump>plan:rollout</a><span>`+snRolloutLine+`</span></div>`)
	require.Contains(t, panel, `id="plan-rollout"`, "the card the link jumps to is on the tab")
	require.Contains(t, panel, `<span>Outside a plan: Rotate the staging key was claimed</span>`)
	require.NotContains(t, panel, "since-plan-parked")
	require.Less(t, strings.Index(panel, `id="project-since"`), strings.Index(panel, `class="plan-card`), "above the cards")

	other := tabPanel(t, getHTMLBody(t, mux, "/console/projects/example-web?tab=tasks"), "tasks")
	require.NotContains(t, other, "project-since", "its one task closed before the stamp")
}

// A stamp that does not read is no stamp: the briefing offers to start one,
// never an error page.
func TestSince_AnUnreadableStampIsNoStamp(t *testing.T) {
	db, mux := newConsole(t)
	opSession(t, db, "example-ops", "cc/first")
	require.NoError(t, store.SetSetting(context.Background(), db, store.SettingLastSeen, "not a time"))
	body := getHTMLBody(t, mux, homePath)
	require.Equal(t, "never", snBriefSpan(body))
	require.Contains(t, body, "Press Caught up once")
}

// GET /console/since with no t and no stamp, or a stamp too old to count
// from, reports no span: the stamp alone, or nothing.
func TestSinceDigest_NoSpanWithoutAFreshStamp(t *testing.T) {
	db, mux := newConsole(t)
	require.JSONEq(t, `{}`, getPeek(t, mux, "/console/since").Body.String())
	old := time.Now().UTC().Add(-120 * 24 * time.Hour)
	snSetStamp(t, db, old)
	var got map[string]any
	getJSON(t, mux, "/console/since", &got)
	require.Len(t, got, 1, "the stamp, and no counts: %v", got)
	at, err := time.Parse(time.RFC3339Nano, got["caughtUp"].(string))
	require.NoError(t, err)
	require.True(t, at.Equal(old))
}

// A live refresh that changed nothing must write nothing: the board's line, a card's line and Home's briefing are the same bytes on
// two renders.
func TestSince_TwoRendersAreTheSameBytes(t *testing.T) {
	db, mux := newConsole(t)
	snSeed(t, db)
	opSession(t, db, "example-ops", "cc/first")
	_, err := db.ExecContext(context.Background(), `UPDATE sessions SET created_at = ?`, core.FormatTime(time.Now().UTC().Add(-3*time.Hour)))
	require.NoError(t, err)
	section := func(path, open, end string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+testKey)
		req.Header.Set(liveHeader, "1")
		body := do(mux, req).Body.String()
		at := strings.Index(body, open)
		require.GreaterOrEqual(t, at, 0, "%s has no %s", path, open)
		return body[at : at+strings.Index(body[at:], end)]
	}
	for _, c := range []struct{ path, open, end string }{
		{homePath, `<section class="home-sec home-moved"`, `</section>`},
		{homeItemsPath, `<article class="reader-sheet home-sheet home-brief"`, `</article>`},
		{"/console/plans", `<form class="plan-since plan-since-all"`, `</form>`},
		{"/console/plans", `<div class="plan-since" id="since-plan-example-ops:rollout"`, `</div>`},
	} {
		first := section(c.path, c.open, c.end)
		require.NotContains(t, first, core.FormatTime(time.Now())[:16], "%s: no moment of the render in the markup: a press names the newest thing shown", c.path)
		require.Equal(t, first, section(c.path, c.open, c.end), "%s: %s", c.path, c.open)
	}
}

// What moved is read once per page, however many rows and cards ask: a page
// with twelve moved tasks costs the statements of a page with one.
func TestSince_OneReadAndNonePerRow(t *testing.T) {
	db, mux, log := pgCountedConsole(t)
	now := time.Now().UTC()
	_, err := store.EnsureProject(context.Background(), db, "example-ops", "example-ops")
	require.NoError(t, err)
	snSetStamp(t, db, now.Add(-2*time.Hour))
	move := func(i int) {
		id := pvbStep(t, db, "example-ops", fmt.Sprintf("plan-%d", i%3), fmt.Sprintf("step %d", i), now.Add(-24*time.Hour), nil)
		snMove(t, db, id, "example-ops", now.Add(-time.Hour), map[string]any{"to": "in_progress", "claimed_by": "S1"}, core.TaskInProgress)
		loose := opTask(t, db, "example-ops", fmt.Sprintf("loose %d", i), func(k *core.Task) { k.CreatedAt = now.Add(-24 * time.Hour) })
		snMove(t, db, loose, "example-ops", now.Add(-time.Hour), map[string]any{"to": "in_progress", "claimed_by": "S1"}, core.TaskInProgress)
	}
	for i := range 3 {
		move(i)
	}
	pages := []string{"/console/tasks?steps=1", "/console/plans", "/console/projects/example-ops?tab=tasks"}
	few := map[string]int{}
	for _, p := range pages {
		few[p] = len(pgStatements(t, mux, log, p))
	}
	for i := 3; i < 15; i++ {
		move(i)
	}
	for _, p := range pages {
		many := pgStatements(t, mux, log, p)
		require.Len(t, many, few[p], "%s: twelve more moved steps and tasks cost no statement", p)
	}
	require.Equal(t, readyShown, strings.Count(getHTMLBody(t, mux, "/console/tasks?steps=1"), "data-since-new"), "each row the list draws is marked")
	require.Equal(t, 30, strings.Count(getHTMLBody(t, mux, "/console/tasks?steps=1&show=needs,inprogress"), "data-since-new"),
		"and every one of the fifteen steps and fifteen tasks, with their group shown whole")
}

// Through the request's handle a locked project's plan is absent from what
// moved: no line on Plans, nothing in the JSON.
func TestSince_LockedProjectIsAbsent(t *testing.T) {
	lc := newLockedConsole(t)
	now := time.Now().UTC()
	hidden := pvbStep(t, lc.db, lockedSlug, lc.plan, "reconcile the ledger", now.Add(-24*time.Hour), nil)
	shown := pvbStep(t, lc.db, openSlug, "rollout", "the open step", now.Add(-24*time.Hour), nil)
	snMove(t, lc.db, hidden, lockedSlug, now.Add(-time.Hour), map[string]any{"to": "done", "from": "open"}, core.TaskDone)
	snMove(t, lc.db, shown, openSlug, now.Add(-time.Hour), map[string]any{"to": "in_progress", "claimed_by": "S1"}, core.TaskInProgress)
	snSetStamp(t, lc.db, now.Add(-2*time.Hour))

	code, board := lc.get(t, "/console/plans", "")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, board, "The open step was claimed; nothing closed")
	require.NotContains(t, board, "reconcile the ledger")
	require.Regexp(t, `<span>1 plan moved since you caught up`, board)

	code, raw := lc.get(t, "/console/since", "")
	require.Equal(t, http.StatusOK, code)
	var digest struct {
		Plans []diary.PlanChange `json:"plans"`
		store.ActivitySince
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &digest))
	require.Len(t, digest.Plans, 1)
	require.Equal(t, "rollout", digest.Plans[0].Slug)
	require.NotContains(t, raw, lc.plan)
	require.NotContains(t, raw, "reconcile")
	require.Zero(t, digest.TasksClosed, "the locked project's close is not counted")
}

// The stamp is the server's: the shared script keeps none of its own and
// re-stamps on no page leave.
func TestSince_TheBrowserKeepsNoStamp(t *testing.T) {
	js := string(shellJS)
	for _, gone := range []string{"seamless-last-seen", "pagehide", "markSeen", "checkin"} {
		require.NotContains(t, js, gone)
	}
	require.NotRegexp(t, regexp.MustCompile(`localStorage[^;\n]*since`), js)
	for _, tmpl := range []string{"inbox.html", "plans.html", "plan_shared.html"} {
		raw, err := templateFS.ReadFile("templates/" + tmpl)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "checkin", tmpl)
		require.Equal(t, strings.Count(string(raw), `action="/console/since"`),
			strings.Count(string(raw), "{{- with .Shown}}")*strings.Count(string(raw), `name="at" value="{{.}}">{{end}}`),
			"%s: a Caught up form says what its page shows, and no other moment", tmpl)
	}
}
