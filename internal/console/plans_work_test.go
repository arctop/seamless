package console

import (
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

// The work screens (plans.go, tasks.go, project_tabs.go): Plans, Tasks and a
// project's Plans & tasks tab. The plans come first on each: what waits on
// the owner is answered on Home, a plan's card says it in one line, and a
// project's tab lists the first of it above its plans.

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

// wkLens is the lenses a Plans page offers: each label's address, and which
// one is on.
func wkLens(t *testing.T, page string) map[string]string {
	t.Helper()
	seg := ppBlock(t, page, `<div class="seg wk-lens" data-seam-query aria-label="Lens">`, "</div>")
	out := map[string]string{}
	for _, m := range regexp.MustCompile(`<a class="(on)?" href="([^"]+)"(?: aria-current="true")? title="[^"]+">([^<]+)</a>`).FindAllStringSubmatch(seg, -1) {
		out[m[3]] = strings.ReplaceAll(m[2], "&amp;", "&")
		if m[1] != "" {
			out["on"] = m[3]
		}
	}
	return out
}

// wkWaitLine is what a plan's card says of what waits on the owner: where
// the line leads, how many things wait, its count in words and the first of
// them ("" for each when the card draws no line).
func wkWaitLine(card string) (href, n, text, lead string) {
	m := regexp.MustCompile(`(?s)<li class="wk-wait-line" data-now="waits">\s*<a class="wk-waits" href="([^"]+)" data-no-panel data-plan-waits="(\d+)">.*?<b>([^<]+)</b>(?:<span class="wk-waits-lead">(.*?)</span>)?</a>`).FindStringSubmatch(card)
	if m == nil {
		return "", "", "", ""
	}
	return strings.ReplaceAll(m[1], "&amp;", "&"), m[2], m[3], m[4]
}

// wkTabWaits is the rows a project's tab lists under Waits on you, in the
// page's order: the first ones, then the ones behind its fold.
func wkTabWaits(t *testing.T, page string) (shown, folded []string, section string) {
	t.Helper()
	at := strings.Index(page, `<section class="wk-wait-list" id="work-waits" aria-labelledby="work-waits-h">`)
	if at < 0 {
		return nil, nil, ""
	}
	section = page[at:]
	section = section[:strings.Index(section, "</section>")]
	row := regexp.MustCompile(`<li class="wk-wait-row" id="(ww-[^"]+)" data-row tabindex="-1" data-work-wait="[a-z-]+" data-mark="[a-z]+">`)
	first, rest, _ := strings.Cut(section, `<details class="wk-wait-more" id="work-waits-more">`)
	for _, m := range row.FindAllStringSubmatch(first, -1) {
		shown = append(shown, m[1])
	}
	for _, m := range row.FindAllStringSubmatch(rest, -1) {
		folded = append(folded, m[1])
	}
	return shown, folded, section
}

// Plans has two lenses, and each keeps the project; the address is read
// strictly, as every parameter of the board is.
func TestWork_PlansLensesKeepTheScope(t *testing.T) {
	f := wkSeed(t)
	for path, want := range map[string]map[string]string{
		"/console/plans": {"on": "Open", "Open": "/console/plans", "Shipped": "/console/plans?lens=shipped"},
		"/console/plans?project=example-ops&w=7d": {"on": "Open", "Open": "/console/plans?project=example-ops&w=7d",
			"Shipped": "/console/plans?lens=shipped&project=example-ops&w=7d"},
		"/console/plans?lens=shipped&project=example-ops": {"on": "Shipped", "Open": "/console/plans?project=example-ops",
			"Shipped": "/console/plans?lens=shipped&project=example-ops"},
	} {
		require.Equal(t, want, wkLens(t, getHTMLBody(t, f.mux, path)), path)
	}
	rr := getPeek(t, f.mux, "/console/plans?lens=queue")
	require.Equal(t, http.StatusBadRequest, rr.Code)
	require.Contains(t, rr.Body.String(), "invalid lens")
	require.Equal(t, http.StatusOK, getPeek(t, f.mux, "/console/plans?lens="+workLensPlans).Code, "the default, named")
	require.Equal(t, http.StatusOK, getPeek(t, f.mux, "/console/plans?lens="+workLensShipped).Code)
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
	require.Contains(t, plans, ` data-lens="plans">`)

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

// No form stands above the plans: what waits on the owner is answered on
// Home. A plan's card says it in one line, which leads to the item on Home
// when one thing waits; the Tasks list keeps it as its own first group.
func TestWork_APlanSaysWhatWaitsInOneLine(t *testing.T) {
	f := wkSeed(t)
	plans := getHTMLBody(t, f.mux, "/console/plans")
	require.NotContains(t, plans, `id="work-waits"`, "Plans draws no list of what waits above its plans")
	board := plans[strings.Index(plans, `<div class="plan-board"`):]
	require.NotContains(t, board[:strings.Index(board, `<details class="plan-fold"`)], "<form", "no form before the first plan's fold")

	href, n, text, lead := wkWaitLine(pvbCard(t, plans, "example-ops", "rollout"))
	require.Equal(t, homeItemHref(needs.ItemID(needs.Gates, f.gate)), href, "one thing waits: the line leads to it on Home")
	require.Equal(t, "1", n)
	require.Equal(t, "1 question waits on you", text)
	require.Equal(t, "<q>Saturday or Sunday?</q>", lead, "the agent's question, in the agent's words")
	_, _, text, lead = wkWaitLine(pvbCard(t, plans, "example-web", "redesign"))
	require.Equal(t, "1 thing waits on you", text)
	require.Equal(t, "approve the palette", lead)
	require.Equal(t, planStateNeeds, pvbGroupOf(t, plans, "example-ops", "rollout"))
	require.NotContains(t, pvbCard(t, plans, "example-ops", "rollout"), `action="/console/tasks/`+f.gate+`/gate/clear"`,
		"the shut card takes no answer: the step's row does, once the card is opened")

	tasks := getHTMLBody(t, f.mux, "/console/tasks")
	require.NotContains(t, tasks, `id="work-waits"`)
	require.ElementsMatch(t, []string{f.gate, f.webGate, f.lapsed}, tlGroupIDs(tasks, "needs"), "the list's Needs you holds the tasks that wait")
}

// Two things that wait on one plan lead to the plan's page, at the panel
// that lists them.
func TestWork_SeveralWaitsLeadToThePlansPage(t *testing.T) {
	db, mux := newConsole(t)
	pvProject(t, db, "example-ops", "example-ops")
	now := time.Now().UTC()
	pvbStep(t, db, "example-ops", "rollout", "choose the window", now.Add(-2*time.Hour), pgGate("choose the window"))
	pvbStep(t, db, "example-ops", "rollout", "sign the form", now.Add(-time.Hour), pgGate("sign the form"))
	href, n, text, lead := wkWaitLine(pvbCard(t, getHTMLBody(t, mux, "/console/plans"), "example-ops", "rollout"))
	require.Equal(t, planHref("example-ops", "rollout")+"#"+planWaitsID, href)
	require.Equal(t, "2", n)
	require.Equal(t, "2 things wait on you", text)
	require.Equal(t, "choose the window", lead, "the first of them, oldest first")
	page := getHTMLBody(t, mux, planHref("example-ops", "rollout"))
	require.Contains(t, page, `<div id="`+planWaitsID+`" class="wk-wait-box is-wait" data-plan-line="waits"><dt>Waits on you <span class="n">2</span></dt>`)
}

// A project's tab lists what waits on the owner there above its plans, from
// the model Home draws: the same items in Home's order, each a link to its
// item on Home and no form. It draws the first three and folds the rest.
func TestWork_AProjectsTabListsTheFirstOfWhatWaits(t *testing.T) {
	f := wkSeed(t)
	gate, lapsed := "ww-"+strings.TrimPrefix(homeDom(needs.ItemID(needs.Gates, f.gate)), "hq-"),
		"ww-"+strings.TrimPrefix(homeDom(needs.ItemID(needs.Lapsed, f.lapsed)), "hq-")
	tab := getHTMLBody(t, f.mux, "/console/projects/example-ops?tab=tasks")
	shown, folded, section := wkTabWaits(t, tab)
	require.Equal(t, []string{gate, lapsed}, shown, "what waits first, then the loose end (Home's lanes)")
	require.Empty(t, folded)
	require.Contains(t, section, `<header class="wk-wait-hd"><h2 id="work-waits-h">Waits on you</h2><span class="n" data-waits-total>2</span><a href="`+homeItemHref(needs.ItemID(needs.Gates, f.gate))+`" data-no-panel data-waits-home title="Opens the first of them in the queue">Answer on Home</a></header>`, "it opens the first of them")
	require.Contains(t, section, `<a href="`+homeItemHref(needs.ItemID(needs.Gates, f.gate))+`" data-no-panel>choose the window</a>`, "the row leads to the item on Home")
	require.NotContains(t, section, "<form", "it is answered on Home")
	require.NotContains(t, section, "<details", "two rows need no fold")
	require.Less(t, strings.Index(tab, `id="work-waits"`), strings.Index(tab, `id="plan-rollout"`), "above the first plan")
	_, _, section = wkTabWaits(t, getHTMLBody(t, f.mux, "/console/projects/example-web?tab=tasks"))
	require.Contains(t, section, "approve the palette")
	require.NotContains(t, section, "choose the window", "another project's gate is not this one's")

	// Five gates: three rows, and one line for the other two.
	db, mux := newConsole(t)
	pvProject(t, db, "example-ops", "example-ops")
	now := time.Now().UTC()
	for i, what := range []string{"one", "two", "three", "four", "five"} {
		pvbStep(t, db, "example-ops", "rollout", "gate "+what, now.Add(time.Duration(i-10)*time.Hour), pgGate("decide "+what))
	}
	shown, folded, section = wkTabWaits(t, getHTMLBody(t, mux, "/console/projects/example-ops?tab=tasks"))
	require.Len(t, shown, projectWaitsShown)
	require.Len(t, folded, 2)
	require.Contains(t, section, `<span class="n" data-waits-total>5</span>`)
	require.Contains(t, section, `<summary>2 more</summary>`)
	require.Regexp(t, `(?s)gate one.*gate two.*gate three.*<details.*gate four.*gate five`, section, "oldest first, the fold after the first three")
}

// Plan steps live on Plans: the list holds the loose tasks until With plan
// steps is chosen, a search finds a step too, and the step says which plan
// it is in, in plain words, and leads to that plan's card.
func TestWork_ASearchFindsAStepAndLeadsToItsPlan(t *testing.T) {
	f := wkSeed(t)
	list := getHTMLBody(t, f.mux, "/console/tasks")
	require.NotContains(t, list, "stage the rollout", "a plan's step is not a loose task")
	lenses := regexp.MustCompile(`<a class="(on)?" href="([^"]+)"(?: aria-current="true")? title="[^"]+" data-task-lens>([^<]+)</a>`).FindAllStringSubmatch(list, -1)
	require.Len(t, lenses, 2)
	require.Equal(t, []string{"on", "/console/tasks", "Loose tasks"}, lenses[0][1:])
	require.Equal(t, []string{"", "/console/tasks?steps=1", "With plan steps"}, lenses[1][1:])
	require.Contains(t, getHTMLBody(t, f.mux, "/console/tasks?steps=1"), "stage the rollout", "the other lens puts the steps beside the loose tasks")

	found := getHTMLBody(t, f.mux, "/console/tasks?q=stage+the")
	row := tlRow(t, found, f.step)
	require.Contains(t, row, `<span class="tk-proj">example-ops</span><a class="tk-plan" href="/console/plans?project=example-ops#plan-example-ops:rollout" data-plan="rollout" title="A step of plan:rollout: open the plan on Plans">rollout</a>`)
	require.Equal(t, "/console/plans?project=example-ops#plan-example-ops:rollout", planLineHref("example-ops", "rollout"))
	require.Equal(t, "/console/plans?project=global#plan-global:notes", planLineHref("", "notes"))

	var data tasksData
	getJSON(t, f.mux, "/console/tasks?format=json&q=stage+the", &data)
	require.Equal(t, []string{f.step}, []string{data.Ready[0].ID})
	require.False(t, data.Filter.Steps, "the filter says what the address says")
}

// Every plan's card is shut on the board, its steps fetched when it is
// opened; what can be done with it now stands on the card: the step in hand
// and who holds it, the step that can start, what waits on the owner.
func TestWork_ACardSaysWhatCanBeDoneNow(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC()
	sess := mustID(t)
	require.NoError(t, store.CreateSession(t.Context(), db, core.Session{ID: sess, Name: "cc/wk-live", ProjectSlug: "example-ops",
		Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	held := pvbStep(t, db, "example-ops", "moving", "the held step", now.Add(-2*time.Minute), nil)
	_, err := store.ClaimTask(t.Context(), db, held, sess, 15*time.Minute, now)
	require.NoError(t, err)
	free := pvbStep(t, db, "example-ops", "moving", "the free step", now.Add(-time.Minute), nil)
	after := pvbStep(t, db, "example-ops", "moving", "the step after", now, func(k *core.Task) { k.DependsOn = []string{free} })
	pvbStep(t, db, "example-ops", "asking", "the question", now.Add(-time.Minute), pgGate("answer it"))

	page := getHTMLBody(t, mux, "/console/plans")
	require.Equal(t, planStateInProgress, pvbGroupOf(t, page, "example-ops", "moving"))
	moving := pvbCard(t, page, "example-ops", "moving")
	require.Contains(t, moving, `<details class="plan-fold" id="fold-plan-example-ops:moving">`, "shut")
	require.Contains(t, moving, ` data-live-skip data-plan-steps="`, "its steps load when the card is opened")
	require.NotContains(t, moving, `class="step`, "no step row is in the page")
	require.Regexp(t, `<li class="wk-now-row" id="now-`+held+`" data-row tabindex="-1" data-work-row data-now="hand"><span class="wk-dot" data-trk="l"></span><a class="wk-now-t" href="/console/tasks/`+held+`">the held step</a><span class="wk-now-sub">`+afIn+`<a href="/console/sessions/`+sess+`" title="cc/wk-live">cc/wk-live</a>`, moving)
	require.Regexp(t, `<li class="wk-now-row" id="now-`+free+`" data-row tabindex="-1" data-work-row data-now="next"><span class="wk-dot" data-trk="r"></span><a class="wk-now-t" href="/console/tasks/`+free+`">the free step</a><span class="wk-now-sub"><span data-unblocks>unblocks 1</span></span>`, moving)
	require.Contains(t, moving, `data-copy="`+free+`" data-work-id data-claim="open"`, "the step that can start has its id to copy")
	require.NotContains(t, moving, `id="now-`+after+`"`, "a step that waits for another is not offered")
	require.Contains(t, moving, `<span class="wk-fold-lbl">3 open steps</span>`)

	asking := pvbCard(t, page, "example-ops", "asking")
	require.Contains(t, asking, `<details class="plan-fold" id="fold-plan-example-ops:asking">`, "a plan that waits is shut too: its line says so")
	_, n, _, lead := wkWaitLine(asking)
	require.Equal(t, "1", n)
	require.Equal(t, "answer it", lead)
}

// A card says no fact twice: under the lines that say what is in hand, what
// can start and what waits, its foot draws only the rest of the plan's
// answer (plans.Answer's Ahead). A card with no such line says the answer
// whole. Either way the words are AnswerFor's.
func TestWork_ACardsFootSaysOnlyWhatItsLinesDidNot(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC()
	a := pvbStep(t, db, "example-ops", "chain", "first", now.Add(-3*time.Minute), nil)
	b := pvbStep(t, db, "example-ops", "chain", "second", now.Add(-2*time.Minute), func(k *core.Task) { k.DependsOn = []string{a} })
	pvbStep(t, db, "example-ops", "chain", "third", now.Add(-time.Minute), func(k *core.Task) { k.DependsOn = []string{b} })
	pvbStep(t, db, "example-ops", "pair", "left", now.Add(-2*time.Minute), nil)
	pvbStep(t, db, "example-ops", "pair", "right", now.Add(-time.Minute), nil)
	pvbStep(t, db, "example-ops", "held", "wait for the lab", now.Add(-time.Minute), func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "hardware", What: "the lab is free"}
	})
	page := getHTMLBody(t, mux, "/console/plans")

	chain := pvbCard(t, page, "example-ops", "chain")
	require.Contains(t, chain, `<span class="plan-answer" data-plan-answer="ahead">2 more follow. Longest chain left: 3.</span>`)
	require.NotContains(t, chain, "can start now", "the row above says it")
	pair := pvbCard(t, page, "example-ops", "pair")
	require.Contains(t, pair, `<span class="plan-answer" data-plan-answer="ahead"></span>`, "both steps are rows: nothing is left to say")
	require.Contains(t, pair, `<li class="wk-now-more" data-now="next-more"><button type="button" class="copy-btn id-chip" data-copy="`, "their ids are copied in one press, under them")
	require.Contains(t, pair, ">Copy both ids</button>")
	held := pvbCard(t, page, "example-ops", "held")
	require.NotContains(t, held, `data-plan-now`, "nothing can be done with it now")
	require.Contains(t, held, `<span class="plan-answer" data-plan-answer><b>Nothing can start.</b> 1 gate waits on hardware.</span>`, "so its foot says the whole answer")
}

// The Gardener's waiting suggestion stands on its subject: a quiet mark on a
// plan's card and on a task's row, and the suggestion itself, to decide,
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
	line := ppBlock(t, card, `<header class="wk-plan-hd">`, "</header>")
	require.Contains(t, line, `data-suggest-mark="`+settle.ID+`"`, "the card's head carries a quiet mark")
	require.NotContains(t, card, `data-suggestion=`, "the shut card holds the mark alone")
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
// words from the same facts. On the tab that lists what waits on the owner,
// right under the head, the head leaves that count to the list.
func TestWork_AProjectsHeadSaysWhatItsRowSays(t *testing.T) {
	f := wkSeed(t)
	head := ppBlock(t, getHTMLBody(t, f.mux, "/console/projects/example-ops?tab=overview"), `id="project-summary" data-project-summary>`, "</div>")
	row := ppBlock(t, getHTMLBody(t, f.mux, "/console/projects?group=flat"), `<article id="p-example-ops"`, "</article>")
	bits := regexp.MustCompile(`<span (?:class="project-state [a-z]+" data-need|data-word)="[a-z-]+" title="[^"]*">[^<]+</span>`)
	inHead, inRow := bits.FindAllString(head, -1), bits.FindAllString(row, -1)
	require.NotEmpty(t, inHead)
	require.ElementsMatch(t, inRow, inHead, "the head's line is the row's needs and its work line")
	require.Contains(t, head, ">1 plan moving</span>")
	require.Contains(t, head, `data-need="`+wordLapsed+`"`)
	tasks := getHTMLBody(t, f.mux, "/console/projects/example-ops?tab=tasks")
	listed := ppBlock(t, tasks, `id="project-summary" data-project-summary>`, "</div>")
	require.Contains(t, tasks, `id="work-waits"`)
	require.NotContains(t, listed, "data-need=", "what waits is the list's to count")
	require.Contains(t, listed, ">1 plan moving</span>")

	// A project with no open work says so, as its row does.
	idle := ppBlock(t, getHTMLBody(t, f.mux, "/console/projects/example-web?tab=memories"), `id="project-summary" data-project-summary>`, "</div>")
	require.NotContains(t, idle, "No open work", "example-web has a plan")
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
