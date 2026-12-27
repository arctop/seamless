package console

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/store"
	"github.com/stretchr/testify/require"
)

// The Work board (plans_work.go): Plans, Tasks and a project's Plans & tasks
// tab under one frame, a scope and a lens, with what waits on the owner
// first.

// wkSeed is two projects with a plan each. example-ops waits on the owner
// twice: a gate with a question in its plan, and a claim that lapsed on a
// loose task. example-web's plan waits on the owner's gate too.
func wkSeed(t *testing.T) (f struct {
	mux                             *http.ServeMux
	gate, lapsed, webGate           string
	step, loose, afterGate, webStep string
}) {
	t.Helper()
	db, mux := newConsole(t)
	pvProject(t, db, "example-ops", "example-ops")
	pvProject(t, db, "example-web", "example-web")
	now := time.Now().UTC()
	at := func(m int) time.Time { return now.Add(time.Duration(m-120) * time.Minute) }
	f.mux = mux
	f.step = pvbStep(t, db, "example-ops", "rollout", "stage the rollout", at(0), nil)
	f.gate = pvbStep(t, db, "example-ops", "rollout", "choose the window", at(1), func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "choose the window", Decision: "Saturday or Sunday?"}
	})
	f.afterGate = pvbStep(t, db, "example-ops", "rollout", "run the rollout", at(2), func(k *core.Task) { k.DependsOn = []string{f.gate} })
	f.loose = opTask(t, db, "example-ops", "a loose task", nil)
	sess := mustID(t)
	require.NoError(t, store.CreateSession(t.Context(), db, core.Session{ID: sess, Name: "cc/wk-gone", ProjectSlug: "example-ops",
		Status: core.SessionActive, CreatedAt: at(0), UpdatedAt: at(0)}))
	f.lapsed = opTask(t, db, "example-ops", "the abandoned one", func(k *core.Task) {
		gone := at(30)
		k.Status, k.ClaimedBy, k.LeaseExpiresAt = core.TaskInProgress, sess, &gone
	})
	f.webStep = pvbStep(t, db, "example-web", "redesign", "draw the page", at(3), nil)
	f.webGate = pvbStep(t, db, "example-web", "redesign", "approve the palette", at(4), pgGate("approve the palette"))
	return f
}

// wkWaits is the ids of the rows that wait, in the page's order, and the
// section that holds them ("" when the page draws none).
func wkWaits(page string) (ids []string, section string) {
	at := strings.Index(page, `<section class="kit-sec is-list work-waits" id="work-waits"`)
	if at < 0 {
		return nil, ""
	}
	section = page[at:]
	section = section[:strings.Index(section, "</section>")]
	for _, m := range regexp.MustCompile(`<div class="kit-row is-list" id="(ww-[^"]+)" data-row tabindex="-1" data-work-wait="([a-z-]+)"`).FindAllStringSubmatch(section, -1) {
		ids = append(ids, m[1])
	}
	return ids, section
}

func wkLens(t *testing.T, page string) map[string]string {
	t.Helper()
	nav := ppBlock(t, page, `<nav class="work-lens"`, "</nav>")
	out := map[string]string{}
	for _, m := range regexp.MustCompile(`<a( class="on" aria-current="page")? href="([^"]+)" data-lens="([a-z]+)"`).FindAllStringSubmatch(nav, -1) {
		out[m[3]] = strings.ReplaceAll(m[2], "&amp;", "&")
		if m[1] != "" {
			out["on"] = m[3]
		}
	}
	return out
}

// Each old address opens its lens, and the lenses keep the scope.
func TestWork_EachAddressOpensItsLensAndKeepsTheScope(t *testing.T) {
	f := wkSeed(t)
	for path, want := range map[string]map[string]string{
		"/console/plans": {"on": workLensPlans, workLensPlans: "/console/plans", workLensTasks: "/console/tasks", workLensShipped: "/console/plans?lens=shipped"},
		"/console/tasks": {"on": workLensTasks, workLensPlans: "/console/plans", workLensTasks: "/console/tasks", workLensShipped: "/console/plans?lens=shipped"},
		"/console/plans?project=example-ops&w=7d&q=roll": {"on": workLensPlans, workLensPlans: "/console/plans?project=example-ops",
			workLensTasks: "/console/tasks?project=example-ops", workLensShipped: "/console/plans?lens=shipped&project=example-ops"},
		"/console/tasks?project=example-ops&sort=newest": {"on": workLensTasks, workLensPlans: "/console/plans?project=example-ops",
			workLensTasks: "/console/tasks?project=example-ops", workLensShipped: "/console/plans?lens=shipped&project=example-ops"},
		"/console/plans?lens=shipped&project=example-ops": {"on": workLensShipped, workLensPlans: "/console/plans?project=example-ops",
			workLensTasks: "/console/tasks?project=example-ops", workLensShipped: "/console/plans?lens=shipped&project=example-ops"},
		// A project's tab is the board with its scope fixed: no lens is the
		// tab's own, and each leads to the board with the project chosen.
		"/console/projects/example-ops?tab=tasks": {workLensPlans: "/console/plans?project=example-ops",
			workLensTasks: "/console/tasks?project=example-ops", workLensShipped: "/console/plans?lens=shipped&project=example-ops"},
	} {
		require.Equal(t, want, wkLens(t, getHTMLBody(t, f.mux, path)), path)
	}
	// The lens is read strictly, as every parameter of the board is.
	rr := getPeek(t, f.mux, "/console/plans?lens=queue")
	require.Equal(t, http.StatusBadRequest, rr.Code)
	require.Contains(t, rr.Body.String(), "invalid lens")
	require.Equal(t, http.StatusOK, getPeek(t, f.mux, "/console/plans?lens=plans").Code, "the default, named")
}

// The Shipped lens draws the shipped plans alone, open, under the window;
// the Plans lens keeps its fold, so an old address still lands on it. The
// JSON is the same under either lens.
func TestWork_ShippedLensDrawsTheShippedPlansAlone(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC()
	pvbStep(t, db, "example-ops", "live", "still open", now.Add(-time.Hour), nil)
	pvbStep(t, db, "example-ops", "landed", "the one step", now.Add(-2*time.Hour), func(k *core.Task) {
		closed := now.Add(-time.Hour)
		k.Status, k.ClosedAt = core.TaskDone, &closed
	})
	plans := getHTMLBody(t, mux, "/console/plans")
	require.Contains(t, plans, `id="plan-example-ops:live"`)
	require.Contains(t, plans, `<details class="plan-done-group plan-shipped" id="pg-shipped" data-group="shipped" open>`)
	require.Contains(t, plans, `data-lens="plans">`)

	shipped := getHTMLBody(t, mux, "/console/plans?lens=shipped")
	require.Contains(t, shipped, `id="plan-example-ops:landed" data-plan-state="shipped"`)
	require.NotContains(t, shipped, `id="plan-example-ops:live"`, "no active plan under the Shipped lens")
	require.NotContains(t, shipped, `<section class="plan-group"`)
	require.Contains(t, shipped, `<strong>1</strong>shipped`)
	require.Contains(t, shipped, `<input type="hidden" name="lens" value="shipped">`, "the text filter keeps the lens")
	_, err := store.EnsureProject(t.Context(), db, "example-ops", "example-ops")
	require.NoError(t, err)
	shipped = getHTMLBody(t, mux, "/console/plans?lens=shipped")
	require.Contains(t, shipped, `href="/console/projects/example-ops?tab=tasks"`)
	require.NotContains(t, shipped, "tab=tasks#plan-landed", "the project's tab draws no card for a shipped plan")

	var a, b plansData
	getJSON(t, mux, "/console/plans?format=json", &a)
	getJSON(t, mux, "/console/plans?format=json&lens=shipped", &b)
	require.Equal(t, a, b, "the lens is the page's: the JSON keeps its rows and its fields")
	require.Len(t, a.Rows, 2)
}

// The Shipped lens says that no plan has shipped only where none has: under a
// text filter it names the filter.
func TestWork_ShippedLensNamesTheFilterThatFoundNothing(t *testing.T) {
	db, mux := newConsole(t)
	none := getHTMLBody(t, mux, "/console/plans?lens=shipped")
	require.NotContains(t, none, "No plan matching")
	now := time.Now().UTC()
	pvbStep(t, db, "example-ops", "landed", "the one step", now.Add(-2*time.Hour), func(k *core.Task) {
		closed := now.Add(-time.Hour)
		k.Status, k.ClosedAt = core.TaskDone, &closed
	})
	pvbStep(t, db, "example-ops", "live", "still open", now.Add(-time.Hour), nil)
	page := getHTMLBody(t, mux, "/console/plans?lens=shipped&q=live")
	require.Contains(t, page, "No plan matching &ldquo;live&rdquo; has shipped.")
	require.NotContains(t, page, "has shipped yet")
	require.Contains(t, getHTMLBody(t, mux, "/console/plans?lens=shipped&project=example-ops&q=live"),
		"No plan matching &ldquo;live&rdquo; in example-ops has shipped.")
}

// What waits on the owner is first in every scope and lens, from the model
// Home draws: the same items, in Home's order, under Home's names.
func TestWork_WhatWaitsIsFirstInEveryScopeAndLens(t *testing.T) {
	f := wkSeed(t)
	gate, lapsed, webGate := workWaitDom(needs.ItemID(needs.Gates, f.gate)), workWaitDom(needs.ItemID(needs.Lapsed, f.lapsed)),
		workWaitDom(needs.ItemID(needs.Gates, f.webGate))

	// Every project: the items about a task or a plan, oldest first, the
	// loose end after what waits (Home's lanes).
	plans := getHTMLBody(t, f.mux, "/console/plans")
	ids, section := wkWaits(plans)
	require.Equal(t, []string{gate, webGate, lapsed}, ids)
	require.Less(t, strings.Index(plans, `id="work-waits"`), strings.Index(plans, `<section class="plan-group"`), "above the first group")
	require.Contains(t, section, `<h2>Waits on you</h2>`)
	require.Contains(t, section, `<span class="kit-count">3</span>`)
	row := ppBlock(t, section, `id="`+gate+`"`, `id="`+webGate+`"`)
	require.Contains(t, row, `<a class="kit-title" href="`+homeItemHref(needs.ItemID(needs.Gates, f.gate))+`">choose the window</a>`, "the row leads to the item on Home")
	require.Contains(t, row, "Gate &middot; example-ops · plan:rollout · holds 1", "Home's words for where it is")
	require.Contains(t, row, " data-blocking ", "g then p lands on it (rows.js)")

	// One project: that project's items alone, on Plans, on its Shipped lens
	// and on the project's own tab.
	for _, path := range []string{"/console/plans?project=example-ops", "/console/plans?lens=shipped&project=example-ops", "/console/projects/example-ops?tab=tasks"} {
		page := getHTMLBody(t, f.mux, path)
		ids, section := wkWaits(page)
		require.Equal(t, []string{gate, lapsed}, ids, path)
		require.Contains(t, section, "In example-ops, from Home's queue", path)
	}
	tab := getHTMLBody(t, f.mux, "/console/projects/example-ops?tab=tasks")
	require.Less(t, strings.Index(tab, `id="work-waits"`), strings.Index(tab, `id="plan-rollout"`), "on the tab the rows that wait stand above the first plan")
	ids, _ = wkWaits(getHTMLBody(t, f.mux, "/console/plans?project=example-web"))
	require.Equal(t, []string{webGate}, ids)

	// Loose tasks: a task that waits is a row of the list's own first group,
	// decided there, so the frame draws no second row for it.
	tasks := getHTMLBody(t, f.mux, "/console/tasks")
	ids, _ = wkWaits(tasks)
	require.Empty(t, ids)
	require.ElementsMatch(t, []string{f.gate, f.webGate, f.lapsed}, tlGroupIDs(tasks, "needs"), "the list's Needs you holds the same tasks")
}

// A gate is answered on its row, a lapsed claim released there: the route
// and the words are Home's, and the answer lands back on the board.
func TestWork_AGateIsAnsweredAndAClaimReleasedInPlace(t *testing.T) {
	f := wkSeed(t)
	const board = "/console/plans?project=example-ops"
	page := getHTMLBody(t, f.mux, board)
	_, section := wkWaits(page)
	gateDom, lapsedDom := workWaitDom(needs.ItemID(needs.Gates, f.gate)), workWaitDom(needs.ItemID(needs.Lapsed, f.lapsed))

	form := between(t, section, `action="/console/tasks/`+f.gate+`/gate/clear"`, "<form", "</form>")
	require.Contains(t, section, `<q class="work-gate-q" data-gate-decision>Saturday or Sunday?</q>`, "the agent's question, in the agent's words")
	require.Contains(t, form, `name="next" value="`+board+`#`+gateDom+`"`)
	require.NotContains(t, form, homeItemField, "the board's own form names no item of Home: the route answers to this page")
	mark := regexp.MustCompile(`name="mark" value="([0-9a-f]{12})"`).FindStringSubmatch(form)
	require.NotNil(t, mark, "the answer is bound to the question it was given to")
	field := regexp.MustCompile(`<input class="gate-handle-note work-wait-note"[^>]*>`).FindString(form)
	require.Contains(t, field, ` id="ww-note-`+gateDom+`-`+mark[1]+`" `, "the field's id names its item and its question")
	require.Contains(t, field, " data-live-skip ", "a live refresh leaves a typed answer alone")
	require.Contains(t, field, ` name="note" `, "an empty answer gets the caret first (rows.js)")
	require.Contains(t, form, `data-row-key="a"`)
	require.Contains(t, form, "Answer and clear", "Home's word for it")

	body := url.Values{"next": {board + "#" + gateDom}, "mark": {mark[1]}, "note": {"Sunday"}}
	path, notice, errMsg := hmLanded(t, dcFollow(f.mux, "/console/tasks/"+f.gate+"/gate/clear", body.Encode()))
	require.Empty(t, errMsg)
	require.Equal(t, "/console/plans", path, "back on the board")
	require.NotEmpty(t, notice)
	ids, section := wkWaits(getHTMLBody(t, f.mux, board))
	require.Equal(t, []string{lapsedDom}, ids, "the gate no longer waits")

	release := between(t, section, `action="/console/tasks/`+f.lapsed+`/release"`, "<form", "</form>")
	require.Contains(t, release, `name="next" value="`+board+`#`+lapsedDom+`"`)
	require.Contains(t, release, `data-confirm="Release the claim on this task? It reopens for any agent to claim."`)
	require.Contains(t, release, "Release claim")
	path, notice, errMsg = hmLanded(t, dcFollow(f.mux, "/console/tasks/"+f.lapsed+"/release", url.Values{"next": {board + "#" + lapsedDom}}.Encode()))
	require.Empty(t, errMsg)
	require.Equal(t, "/console/plans", path)
	require.Equal(t, "Released the claim.", notice)
	ids, _ = wkWaits(getHTMLBody(t, f.mux, board))
	require.Empty(t, ids, "nothing waits: the frame draws no section")
}

// Every decision the board takes in place is one the needs model offers on
// a route this console posts it to; nothing else is decided from a row.
func TestWork_InPlaceDecisionsAreTheModels(t *testing.T) {
	for key := range workInPlace {
		kind, decision, ok := strings.Cut(key, " ")
		require.True(t, ok, key)
		require.True(t, workKinds[kind], "%s: decided in place only for a kind about a task or a plan", key)
		_, drawn := homeKinds[kind]
		require.True(t, drawn, key)
		it := needs.Item{Kind: kind, Thing: "01THING", Project: "example-ops"}
		require.NotEmpty(t, needPost(it, decision), "%s: Home posts it to a route", key)
	}
	for kind := range workTaskKinds {
		require.True(t, workKinds[kind], kind)
	}
}

// Plan steps live in the Plans lens: the list of loose tasks has no switch
// for them, a search finds a step too, and the step says which plan it is in
// and leads to that plan's line.
func TestWork_ASearchFindsAStepAndLeadsToItsPlan(t *testing.T) {
	f := wkSeed(t)
	list := getHTMLBody(t, f.mux, "/console/tasks")
	require.NotContains(t, list, "stage the rollout", "a plan's step is not a loose task")
	require.NotContains(t, list, "data-task-steps")

	found := getHTMLBody(t, f.mux, "/console/tasks?q=stage+the")
	row := tlRow(t, found, f.step)
	require.Contains(t, row, `href="/console/plans?project=example-ops#plan-example-ops:rollout" data-plan="rollout"`)
	require.Equal(t, "/console/plans?project=example-ops#plan-example-ops:rollout", planLineHref("example-ops", "rollout"))
	require.Equal(t, "/console/plans?project=global#plan-global:notes", planLineHref("", "notes"))

	var data tasksData
	getJSON(t, f.mux, "/console/tasks?format=json&q=stage+the", &data)
	require.Equal(t, []string{f.step}, []string{data.Ready[0].ID})
	require.False(t, data.Filter.Steps, "the filter says what the address says")
}

// The plan the board lists that waits on the owner starts open, with its
// steps in the page; a plan in progress is one shut line.
func TestWork_OnlyAPlanThatWaitsStartsOpen(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC()
	sess := mustID(t)
	require.NoError(t, store.CreateSession(t.Context(), db, core.Session{ID: sess, Name: "cc/wk-live", ProjectSlug: "example-ops",
		Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	held := pvbStep(t, db, "example-ops", "moving", "the held step", now.Add(-time.Minute), nil)
	_, err := store.ClaimTask(t.Context(), db, held, sess, 15*time.Minute, now)
	require.NoError(t, err)
	pvbStep(t, db, "example-ops", "asking", "the question", now.Add(-time.Minute), pgGate("answer it"))

	page := getHTMLBody(t, mux, "/console/plans")
	require.Equal(t, planStateInProgress, pvbGroupOf(t, page, "example-ops", "moving"))
	moving := pvbCard(t, page, "example-ops", "moving")
	require.Contains(t, moving, `<details class="plan-fold" id="fold-plan-example-ops:moving">`)
	require.NotContains(t, moving, "the held step", "its steps load when the line is opened")
	require.Contains(t, moving, `data-count="in-progress"`)
	asking := pvbCard(t, page, "example-ops", "asking")
	require.Contains(t, asking, `<details class="plan-fold" id="fold-plan-example-ops:asking" open>`)
	require.Contains(t, asking, "the question", "its steps are in the page")
}

// The Gardener's waiting suggestion stands on its subject: a quiet mark on a
// plan's shut line and on a task's row, and the suggestion itself, to decide,
// in the opened plan and on the task's own page.
func TestWork_ASuggestionMarksItsPlanAndItsTask(t *testing.T) {
	f := gtConsole(t)
	pvProject(t, f.db, "example-ops", "example-ops")
	old := time.Now().UTC().AddDate(0, 0, -40)
	pvbStep(t, f.db, "example-ops", "rollout", "the last step", old, nil)
	pvbStep(t, f.db, "example-ops", "quiet", "nothing is suggested here", old, nil)
	loose := opTask(t, f.db, "example-ops", "Rotate the old keys", nil)
	mk := func(kind string, payload map[string]any) store.Proposal {
		p, err := store.CreateProposal(f.ctx, f.db, kind, payload)
		require.NoError(t, err)
		return p
	}
	settle := mk(store.ProposalSettlePlan, map[string]any{
		"key": "settle_plan:example-ops:rollout:1", "variant": "stalled", "project": "example-ops", "slug": "rollout",
		"title": "Roll out the export", "done": 0.0, "total": 1.0, "idle_days": 40.0,
		"reason": "1 open step, none claimed or waiting on people, nothing moved in 40d",
	})
	drop := mk(store.ProposalStaleTask, map[string]any{
		"key": "stale_task:T1:1", "id": loose, "title": "Rotate the old keys", "project": "example-ops",
		"settle": "drop", "updated_at": "2026-09-01T10:00:00.000000000Z", "idle_days": 91.0,
		"reason": "open and ready, untouched for 91d",
	})

	board := getHTMLBody(t, f.mux, "/console/plans")
	card := pvbCard(t, board, "example-ops", "rollout")
	line := ppBlock(t, card, `<summary class="plan-line-sum">`, "</summary>")
	require.Contains(t, line, `data-suggest-mark="`+settle.ID+`"`, "the shut line carries a quiet mark")
	require.NotContains(t, card, `data-suggestion=`, "the shut line holds its summary alone")
	opened := getPeek(t, f.mux, "/console/plans/rollout?project=example-ops&steps=1&next="+url.QueryEscape("/console/plans")).Body.String()
	require.Contains(t, opened, `id="sg-`+settle.ID+`" data-suggestion="`+settle.ID+`"`, "the opened plan has the suggestion itself")
	require.Contains(t, opened, `name="return" value="/console/plans#plan-example-ops:rollout"`, "a decision lands back on the plan's line")
	elsewhere := getPeek(t, f.mux, "/console/plans/rollout?project=example-ops&steps=1&next="+url.QueryEscape("https://example.invalid/")).Body.String()
	require.NotContains(t, elsewhere, "example.invalid", "an address outside the console is never where an action returns")
	require.NotContains(t, pvbCard(t, board, "example-ops", "quiet"), "data-suggest", "nothing waits about the other plan")

	tab := getHTMLBody(t, f.mux, "/console/projects/example-ops?tab=tasks")
	require.Contains(t, pcCard(t, tab, "rollout"), `name="return" value="/console/projects/example-ops?tab=tasks#plan-rollout"`,
		"on the project's tab the decision lands back on the tab")

	row := tlRow(t, getHTMLBody(t, f.mux, "/console/tasks"), loose)
	require.Contains(t, row, `href="/console/tasks/`+loose+`#sg-`+drop.ID+`" data-suggest-mark="`+drop.ID+`"`, "a task's row carries the mark, and leads to where it is decided")
	page := getHTMLBody(t, f.mux, "/console/tasks/"+loose)
	require.Contains(t, page, `id="sg-`+drop.ID+`" data-suggestion="`+drop.ID+`"`)
	require.Contains(t, page, `name="return" value="/console/tasks/`+loose+`"`)
}

// A project's head says in one line what its row on Projects says: the same
// words from the same facts.
func TestWork_AProjectsHeadSaysWhatItsRowSays(t *testing.T) {
	f := wkSeed(t)
	head := ppBlock(t, getHTMLBody(t, f.mux, "/console/projects/example-ops?tab=tasks"), `id="project-summary" data-project-summary>`, "</div>")
	row := ppBlock(t, getHTMLBody(t, f.mux, "/console/projects?group=flat"), `<article id="p-example-ops"`, "</article>")
	bits := regexp.MustCompile(`<span (?:class="project-state [a-z]+" data-need|data-word)="[a-z-]+" title="[^"]*">[^<]+</span>`)
	inHead, inRow := bits.FindAllString(head, -1), bits.FindAllString(row, -1)
	require.NotEmpty(t, inHead)
	require.ElementsMatch(t, inRow, inHead, "the head's line is the row's needs and its work line")
	require.Contains(t, head, ">1 plan moving</span>")
	require.Contains(t, head, `data-need="`+wordLapsed+`"`)

	// A project with no open work says so, as its row does.
	idle := ppBlock(t, getHTMLBody(t, f.mux, "/console/projects/example-web?tab=memories"), `id="project-summary" data-project-summary>`, "</div>")
	require.NotContains(t, idle, "No open work", "example-web has a plan")
}

// A row that clears a gate says what the owner clears: what must happen, with
// or without a question, and an empty answer asks once more, as on Home.
func TestWork_AGateRowSaysWhatItClears(t *testing.T) {
	f := wkSeed(t)
	for _, page := range []string{"/console/plans", "/console/projects/example-web?tab=tasks"} {
		_, section := wkWaits(getHTMLBody(t, f.mux, page))
		row := ppBlock(t, section, `id="`+workWaitDom(needs.ItemID(needs.Gates, f.webGate))+`"`, "</form>")
		require.Contains(t, row, "waits on you: approve the palette", page)
		require.NotContains(t, row, "data-gate-decision", "it asks no question")
		require.Regexp(t, `<button [^>]*data-confirm="([^"]+)" data-empty-confirm="[^"]+" data-confirm-label="Clear with no answer"`, row, page)
	}
	_, section := wkWaits(getHTMLBody(t, f.mux, "/console/plans"))
	asked := ppBlock(t, section, `id="`+workWaitDom(needs.ItemID(needs.Gates, f.gate))+`"`, "</form>")
	require.Contains(t, asked, "waits on you: choose the window")
	require.Contains(t, asked, "Saturday or Sunday?")
}

// The global scope holds what belongs to no project by choice, never what has
// none to name: a lock's declaration is on Home alone.
func TestWork_TheGlobalScopeIsNoCatchAll(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	ndFixture(t, c)
	kinds := map[string]bool{}
	var list needsListJSON
	require.NoError(t, json.Unmarshal([]byte(sbPage(t, c.mux, "/console/needs?format=json")), &list))
	for _, it := range list.Items {
		if it.Project == "" {
			kinds[it.Kind] = true
		}
	}
	require.True(t, kinds[needs.Locks], "the fixture declares a lock")
	_, section := wkWaits(sbPage(t, c.mux, "/console/plans?project=global"))
	require.NotContains(t, section, `data-work-wait="`+needs.Locks+`"`)
	require.NotContains(t, section, `data-work-wait="`+needs.Device+`"`)
}

// A closed step's plan may have shipped, and has no line on Plans then: its
// chip opens the plan's own page. An open step's opens the line.
func TestWork_AClosedStepsPlanChipOpensThePlansPage(t *testing.T) {
	db, mux := newConsole(t)
	pvProject(t, db, "example-ops", "example-ops")
	at := time.Now().UTC().Add(-40 * 24 * time.Hour)
	done := pvbStep(t, db, "example-ops", "migration", "move the database", at, func(k *core.Task) {
		k.Status, k.ClosedAt = core.TaskDone, &at
	})
	row := tlRow(t, getHTMLBody(t, mux, "/console/tasks?q=move+the&closed=all"), done)
	require.Contains(t, row, `href="`+planHref("example-ops", "migration")+`" data-plan="migration"`)
	getHTMLBody(t, mux, planHref("example-ops", "migration"))
}
