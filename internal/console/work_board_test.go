package console

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/stretchr/testify/require"
)

// The Plans board (plans.go) and the Tasks list (tasks.go) at the owner's
// size: what a long page draws at once, and what it fetches when asked.

// wbPills is the board's state pills: each state's address, its words, and
// which one is on.
func wbPills(t *testing.T, page string) (href, text map[string]string, on string) {
	t.Helper()
	nav := ppBlock(t, page, `<nav class="lib-summary-pills wk-states" aria-label="Filter the plans by state">`, "</nav>")
	href, text = map[string]string{}, map[string]string{}
	for _, m := range regexp.MustCompile(`<a data-pill="[a-z]+" href="([^"]+)" data-state="([a-z_]+)"( class="on" aria-current="true")? title="[^"]*">(?:<span class="live-dot"></span>)?([^<]+)</a>`).FindAllStringSubmatch(nav, -1) {
		href[m[2]], text[m[2]] = strings.ReplaceAll(m[1], "&amp;", "&"), m[4]
		if m[3] != "" {
			on = m[2]
		}
	}
	return href, text, on
}

// The state pills are filters: a press narrows the board to its group, and
// the pill that is on leads back to every state. A long group draws its
// first cards and lists the rest as lines, so every plan stays on the page.
func TestWorkBoard_StatePillsFilterAndALongGroupIsIndexed(t *testing.T) {
	db, mux := newConsole(t)
	pvProject(t, db, "example-ops", "example-ops")
	now := time.Now().UTC()
	const ready = planCardsShown + 2
	for i := range ready {
		pvbStep(t, db, "example-ops", fmt.Sprintf("ready-%d", i), "a step", now.Add(time.Duration(-i-1)*time.Minute), nil)
	}
	pvbStep(t, db, "example-ops", "asking", "the question", now, pgGate("answer it"))

	page := getHTMLBody(t, mux, "/console/plans")
	href, text, on := wbPills(t, page)
	require.Empty(t, on, "no state is chosen")
	require.Equal(t, map[string]string{planStateNeeds: "/console/plans?state=needs_you", planStateReady: "/console/plans?state=ready"}, href,
		"a pill for each state that holds a plan")
	require.Equal(t, "1 plan needs you", text[planStateNeeds])
	require.Equal(t, fmt.Sprintf("%d ready", ready), text[planStateReady])

	group := ppBlock(t, page, `<section class="plan-group" id="pg-ready" data-group="ready">`, "</section>")
	require.Contains(t, group, fmt.Sprintf(`Ready <span class="n">%d</span>`, ready), "the heading counts every plan of the group")
	require.Equal(t, planCardsShown, strings.Count(group, `<article class="plan-card wk-plan"`), "the first of them as cards")
	require.Contains(t, group, `<p class="wk-idx-hd">2 more, by what moved last <a href="/console/plans?state=ready" data-seam-query data-group-all>show them as cards</a></p>`)
	lines := regexp.MustCompile(`<li class="wk-idx-row" id="(plan-example-ops:ready-\d)" data-row tabindex="-1" data-plan-state="ready">`).FindAllStringSubmatch(group, -1)
	require.Len(t, lines, 2, "the rest as lines")
	require.Equal(t, []string{"plan-example-ops:ready-6", "plan-example-ops:ready-7"}, []string{lines[0][1], lines[1][1]}, "the ones that moved longest ago")
	line := ppBlock(t, group, `id="plan-example-ops:ready-7"`, "</li>")
	require.Contains(t, line, `<a class="wk-idx-t" href="/console/plans/ready-7?project=example-ops" data-no-panel>ready-7</a>`, "a line opens its plan")
	require.Contains(t, line, `<span class="wk-idx-n" data-plan-summary><b>0</b> of 1</span>`)
	for i := range ready {
		require.Equal(t, 1, strings.Count(page, fmt.Sprintf(`id="plan-example-ops:ready-%d"`, i)), "every plan is on the page once")
	}

	// One state: every plan of it as a card, and nothing of another.
	only := getHTMLBody(t, mux, "/console/plans?state=ready")
	href, _, on = wbPills(t, only)
	require.Equal(t, planStateReady, on)
	require.Equal(t, "/console/plans", href[planStateReady], "the pill that is on leads back to every state")
	require.Equal(t, "/console/plans?state=needs_you", href[planStateNeeds], "another pill changes the state")
	require.Equal(t, ready, strings.Count(only, `<article class="plan-card wk-plan"`))
	require.NotContains(t, only, `data-plan-index`)
	require.NotContains(t, only, `id="pg-needs"`)
	require.Contains(t, only, `<a class="lib-clear" href="/console/plans"`, "Clear shows every state again")
	require.Contains(t, getHTMLBody(t, mux, "/console/plans?state=stalled"), "is in that state now.", "a state with no plan says so")

	rr := getPeek(t, mux, "/console/plans?state=done")
	require.Equal(t, http.StatusBadRequest, rr.Code, "the state is read strictly")
	require.Contains(t, rr.Body.String(), "invalid state")
	var all, one plansData
	getJSON(t, mux, "/console/plans?format=json", &all)
	getJSON(t, mux, "/console/plans?format=json&state=ready", &one)
	require.Len(t, all.Rows, ready+1)
	require.Len(t, one.Rows, ready, "the JSON follows the filter")
}

// The board's first figure is counted from the rows its cards draw: the
// steps still to go, every step by state, and what closed this week.
func TestWorkBoard_TheSummaryCountsWhatTheCardsDraw(t *testing.T) {
	db, mux := newConsole(t)
	pvProject(t, db, "example-ops", "example-ops")
	now := time.Now().UTC()
	closed := func(ago time.Duration) func(*core.Task) {
		return func(k *core.Task) {
			at := now.Add(-ago)
			k.Status, k.ClosedAt = core.TaskDone, &at
		}
	}
	pvbStep(t, db, "example-ops", "one", "closed lately", now.Add(-3*time.Hour), closed(time.Hour))
	pvbStep(t, db, "example-ops", "one", "closed long ago", now.Add(-30*24*time.Hour), closed(20*24*time.Hour))
	pvbStep(t, db, "example-ops", "one", "open", now.Add(-2*time.Hour), nil)
	pvbStep(t, db, "example-ops", "two", "asks", now.Add(-time.Hour), pgGate("answer it"))
	pvbStep(t, db, "example-ops", "landed", "the one step", now.Add(-3*time.Hour), closed(2*time.Hour))

	page := getHTMLBody(t, mux, "/console/plans")
	sum := ppBlock(t, page, `<section class="wk-sum" aria-label="Where the open plans stand" data-plan-sum>`, "</section>")
	require.Contains(t, sum, `<strong data-sum-left>2</strong><span>steps to go<small>in 2 open plans &middot; 2 of 4 closed</small></span>`,
		"the open plans' steps: a shipped plan's are not among them")
	legend := regexp.MustCompile(`<li data-mix="([a-z])"><span class="wk-dot" data-trk="[a-z]"></span><b>(\d+)</b> ([a-z ]+)</li>`).FindAllStringSubmatch(sum, -1)
	var said []string
	for _, m := range legend {
		said = append(said, m[2]+" "+m[3])
	}
	require.Equal(t, []string{"2 done", "1 waiting on you", "1 ready"}, said)
	require.Contains(t, sum, `<li data-sum-week><b>1</b> step closed in the last 7 days</li>`)
	require.Contains(t, sum, `<li class="wk-sum-ship" data-shipped-lately>`, "what shipped lately, by name")
	require.Contains(t, sum, `>landed</a>`)
	require.Contains(t, pvbCard(t, page, "example-ops", "one"), `data-plan-week title="Steps closed in the last 7 days">+1 this week</span><b>2</b> of 3`)
	require.Equal(t, 1, strings.Count(page, "<h1"), "one heading names the page")

	// Under the Shipped lens the summary of open plans is not drawn.
	require.NotContains(t, getHTMLBody(t, mux, "/console/plans?lens=shipped"), `<section class="wk-sum`)
}

// A long run of closed steps is not in the page: its fold fetches the newest
// of them when it opens, and says where the older ones are.
func TestWorkBoard_ALongDoneRunIsFetched(t *testing.T) {
	db, mux := newConsole(t)
	pvProject(t, db, "example-ops", "example-ops")
	now := time.Now().UTC()
	const done = doneFetchOver + 2
	for i := range done {
		pvbStep(t, db, "example-ops", "long", fmt.Sprintf("closed %d", i), now.Add(time.Duration(i-200)*time.Minute), func(k *core.Task) {
			at := now.Add(time.Duration(i-100) * time.Minute)
			k.Status, k.ClosedAt = core.TaskDone, &at
		})
	}
	pvbStep(t, db, "example-ops", "long", "still open", now.Add(-time.Minute), nil)

	const page = "/console/plans/long?project=example-ops"
	for _, path := range []string{page, page + "&steps=1", "/console/projects/example-ops?tab=tasks"} {
		body := getHTMLBody(t, mux, path)
		col := paColumn(t, body, "done")
		require.Empty(t, paRows(col), "%s: no closed step is in the page", path)
		require.Regexp(t, `<div class="plan-lazy-box" id="donebox-[^"]+" data-live-skip data-plan-steps="/console/plans/long\?project=example-ops&amp;steps=done">`, col, path)
		require.Contains(t, col, fmt.Sprintf("%d completed steps", done), path)
	}
	rows := paRows(getHTMLBody(t, mux, page+"&steps=done"))
	require.Len(t, rows, done, "the fold's fetch draws them")
	rr := getPeek(t, mux, page+"&steps=all")
	require.Equal(t, http.StatusBadRequest, rr.Code)
	require.Contains(t, rr.Body.String(), "invalid steps")
}
