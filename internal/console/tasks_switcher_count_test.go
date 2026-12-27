package console

// plan:console-next G3, on the Tasks screen: the head's count and the project
// switcher's counts are one number, the Needs you gloss speaks the task
// vocabulary, and the link that opens the gate form reads as an action.

import (
	"context"
	"database/sql"
	"net/url"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// wkTask creates a task an hour old (or as old as it says), in its project.
func wkTask(t *testing.T, db *sql.DB, task core.Task) string {
	t.Helper()
	task.ID = mustID(t)
	if task.CreatedAt.IsZero() {
		task.CreatedAt = time.Now().UTC().Add(-time.Hour)
	}
	task.UpdatedAt = task.CreatedAt
	if task.Status == "" {
		task.Status = core.TaskOpen
	}
	task.CreatedBy = "test"
	require.NoError(t, store.CreateTask(context.Background(), db, task))
	return task.ID
}

// wkOpenByProject is the project menu's counts as the JSON carries them, and
// their sum: the switcher's All projects.
func wkOpenByProject(d tasksData) (map[string]int, int) {
	by, sum := map[string]int{}, 0
	for _, p := range d.Projects {
		by[p.Project] = p.Open
		sum += p.Open
	}
	return by, sum
}

// wkAllRe reads the switcher's All projects row and its count.
var wkAllRe = regexp.MustCompile(`id="sc-o-all"[^>]*>All projects<span class="n">(\d+)</span>`)

// wkHeadRe reads the head's N open.
var wkHeadRe = regexp.MustCompile(`<span class="mv2-count" aria-label="(\d+) open tasks">\s*<strong>(\d+)</strong>open`)

// The head's "N open" and the switcher's "All projects N" are one number,
// and a project's count is the head its choice opens. While the list keeps
// the plan steps out it still draws the steps that wait on the owner (a gate
// on the owner, a lapsed claim, a claimless start) and the proposed steps,
// and the head counts them: the switcher counted only the tasks outside a
// plan, so one load said 100 open beside All projects 97.
func TestWkTasks_HeadEqualsTheSwitcher(t *testing.T) {
	db, mux := newConsole(t)
	lapsed := time.Now().UTC().Add(-30 * time.Minute)
	gone := ndSession(t, db, "cc/wk-gone", "example-ops", false)

	// example-ops: two tasks outside a plan, and three plan steps that wait
	// on the owner.
	wkTask(t, db, core.Task{ProjectSlug: "example-ops", Title: "Rotate the keys"})
	wkTask(t, db, core.Task{ProjectSlug: "example-ops", Title: "Prune the backups"})
	wkTask(t, db, core.Task{ProjectSlug: "example-ops", PlanSlug: "ops-move", Title: "Approve the window",
		Kind: core.TaskKindGate, Gate: core.TaskGate{Who: "owner", What: "approve the window"}})
	wkTask(t, db, core.Task{ProjectSlug: "example-ops", PlanSlug: "ops-move", Title: "Move the exporter",
		Status: core.TaskInProgress, ClaimedBy: gone, LeaseExpiresAt: &lapsed})
	wkTask(t, db, core.Task{ProjectSlug: "example-ops", PlanSlug: "ops-move", Title: "Tidy the routes",
		Status: core.TaskInProgress})
	// A plan step nobody waits on stays out of the default list and of both
	// numbers; so does a gate on someone else.
	wkTask(t, db, core.Task{ProjectSlug: "example-ops", PlanSlug: "ops-move", Title: "Write the runbook"})
	wkTask(t, db, core.Task{ProjectSlug: "example-ops", PlanSlug: "ops-move", Title: "Vendor signs",
		Kind: core.TaskKindGate, Gate: core.TaskGate{Who: "reviewer:dana", What: "sign it"}})
	// example-api: one task outside a plan, one step whose own gate waits on
	// the owner, and a proposed step.
	wkTask(t, db, core.Task{ProjectSlug: "example-api", Title: "Bump the client"})
	wkTask(t, db, core.Task{ProjectSlug: "example-api", PlanSlug: "api-limits", Title: "Pick the limit",
		Gate: core.TaskGate{Who: "owner", What: "pick the limit"}})
	wkTask(t, db, core.Task{ProjectSlug: "example-api", PlanSlug: "api-limits", Title: "Proposed step",
		Approval: core.TaskApproval{State: core.TaskApprovalProposed}, Account: "_example_dispatch"})
	// example-web: nothing outside a plan, only a step that waits on the
	// owner: the switcher lists the project, because choosing it shows a row.
	wkTask(t, db, core.Task{ProjectSlug: "example-web", PlanSlug: "web-tokens", Title: "Sign off the palette",
		Gate: core.TaskGate{Who: "owner", What: "sign off"}})
	// The global scope: one task outside a plan.
	wkTask(t, db, core.Task{Title: "Read the release notes"})

	var all tasksData
	getJSON(t, mux, "/console/tasks?format=json", &all)
	by, sum := wkOpenByProject(all)
	require.Equal(t, 10, all.Counts.Open, "4 outside a plan, 5 steps that wait on the owner, 1 proposed step")
	require.Equal(t, all.Counts.Open, sum, "All projects is the head")
	require.Equal(t, map[string]int{"example-ops": 5, "example-api": 3, "example-web": 1, "": 1}, by)

	// The page draws the two numbers the JSON carries.
	body := getHTMLBody(t, mux, "/console/tasks")
	head := wkHeadRe.FindStringSubmatch(body)
	require.NotNil(t, head, "the head has a count")
	allRow := wkAllRe.FindStringSubmatch(body)
	require.NotNil(t, allRow, "the switcher has an All projects row")
	require.Equal(t, strconv.Itoa(sum), head[2])
	require.Equal(t, head[2], allRow[1], "the head and the switcher say one number")
	require.Equal(t, head[1], head[2])

	// Choosing a project shows its count, and the menu says the same there
	// as on every other page: under a project the steps of the others are
	// read again, not left out.
	for slug, n := range by {
		param := slug
		if slug == "" {
			param = "global"
		}
		var one tasksData
		getJSON(t, mux, "/console/tasks?project="+url.QueryEscape(param)+"&format=json", &one)
		require.Equal(t, n, one.Counts.Open, "the head under %s", param)
		oneBy, oneSum := wkOpenByProject(one)
		require.Equal(t, by, oneBy, "the menu under %s", param)
		require.Equal(t, sum, oneSum, "All projects under %s", param)
		page := getHTMLBody(t, mux, "/console/tasks?project="+url.QueryEscape(param))
		require.Equal(t, strconv.Itoa(n), wkHeadRe.FindStringSubmatch(page)[2])
		require.Equal(t, strconv.Itoa(sum), wkAllRe.FindStringSubmatch(page)[1])
	}

	// With the plan steps listed the filter itself holds every step: nothing
	// is added twice.
	var steps tasksData
	getJSON(t, mux, "/console/tasks?steps=1&format=json", &steps)
	_, stepsSum := wkOpenByProject(steps)
	require.Equal(t, 12, steps.Counts.Open, "every unfinished task and step")
	require.Equal(t, steps.Counts.Open, stepsSum)

	// A text filter narrows both alike.
	var found tasksData
	getJSON(t, mux, "/console/tasks?q=window&format=json", &found)
	foundBy, foundSum := wkOpenByProject(found)
	require.Equal(t, 1, found.Counts.Open, "the gate on the owner whose title holds the word")
	require.Equal(t, found.Counts.Open, foundSum)
	require.Equal(t, map[string]int{"example-ops": 1}, foundBy)
}

// The Needs you group's gloss says "a claim lapsed", the words every other
// task surface uses: it said a claim "went stale".
func TestWkTasks_NeedsYouGlossSaysClaimLapsed(t *testing.T) {
	db, mux := newConsole(t)
	lapsed := time.Now().UTC().Add(-30 * time.Minute)
	gone := ndSession(t, db, "cc/wk-gone", "example-ops", false)
	wkTask(t, db, core.Task{ProjectSlug: "example-ops", Title: "Move the exporter",
		Status: core.TaskInProgress, ClaimedBy: gone, LeaseExpiresAt: &lapsed})

	body := getHTMLBody(t, mux, "/console/tasks")
	require.Contains(t, body, `<h2 id="tl-gh-needs">Needs you</h2><p class="kit-gloss">a gate waits on you, or a claim lapsed; plan steps included</p>`)
	require.Contains(t, body, `data-pill="needs" title="a gate waits on you, or a claim lapsed; plan steps included"`)
	require.NotContains(t, body, "went stale")
	require.NotContains(t, body, "stale claim")
}

// On a task's own page the link that opens the gate form reads as an action,
// "Set a gate", never as a state: "Waits on someone" on a ready task read as
// its status, in the words a gate's state takes ("waits on <who>").
func TestWkTasks_TheGateFormLinkReadsAsAnAction(t *testing.T) {
	db, mux := newConsole(t)
	ready := wkTask(t, db, core.Task{ProjectSlug: "example-ops", Title: "Rotate the keys"})

	page := getHTMLBody(t, mux, "/console/tasks/"+ready)
	link := regexp.MustCompile(`<a class="ract" href="#item-wait" data-open-wait title="([^"]*)">(?:<svg.*?</svg>)?([^<]*)</a>`).FindStringSubmatch(page)
	require.NotNil(t, link, "a ready task's page offers the gate form")
	require.Equal(t, "Set a gate&hellip;", link[2])
	require.Equal(t, "Say who must act and what must happen", link[1])
	require.Contains(t, page, `id="item-wait"`, "the form the link opens is on the page")

	// A task whose own gate is open has a gate already: no link.
	gated := wkTask(t, db, core.Task{ProjectSlug: "example-ops", Title: "Pick the window",
		Gate: core.TaskGate{Who: "owner", What: "pick it"}})
	require.NotContains(t, getHTMLBody(t, mux, "/console/tasks/"+gated), "data-open-wait")
}
