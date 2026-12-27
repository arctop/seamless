package console

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/stretchr/testify/require"
)

// The Tasks list as a table (tasks.go, templates/tasks.html): the same cells
// in the same places on every row, long groups cut and fetched, and no field
// the owner did not reach for.

// Every open group draws its first rows and says how many more there are;
// show them draws that group whole and no other, and the address is read
// strictly.
func TestWorkTasks_EveryLongGroupIsCutAndShownOnDemand(t *testing.T) {
	db, mux := newConsole(t)
	base := time.Now().UTC().Add(-3 * time.Hour)
	var gates, blocked []string
	head := tlTask(t, db, "example-ops", "", "wt the blocker", func(k *core.Task) { k.CreatedAt, k.UpdatedAt = base, base }).ID
	for i := range readyShown + 3 {
		at := base.Add(time.Duration(i+1) * time.Minute)
		gates = append(gates, tlTask(t, db, "example-ops", "", fmt.Sprintf("wt gate %02d", i), func(k *core.Task) {
			k.CreatedAt, k.UpdatedAt = at, at
			k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign"}
		}).ID)
		blocked = append(blocked, tlTask(t, db, "example-ops", "", fmt.Sprintf("wt blocked %02d", i), func(k *core.Task) {
			k.CreatedAt, k.UpdatedAt = at, at
			k.DependsOn = []string{head}
		}).ID)
	}
	page := getHTMLBody(t, mux, "/console/tasks")
	require.Equal(t, gates[:readyShown], tlGroupIDs(page, "needs"), "the first rows, in the list's order")
	require.Equal(t, blocked[:readyShown], tlGroupIDs(page, "blocked"))
	needs := tlGroup(page, "needs")
	require.Contains(t, needs, fmt.Sprintf(`<span class="kit-count">%d of %d</span>`, readyShown, readyShown+3))
	require.Contains(t, needs, `<p class="kit-foot tk-more"><span>3 more wait on you &middot; <a href="/console/tasks?show=needs#tl-`+gates[readyShown]+`" data-seam-query data-group-more>show them</a></span></p>`)
	require.Contains(t, tlGroup(page, "blocked"), `3 more blocked &middot; <a href="/console/tasks?show=blocked#tl-`+blocked[readyShown]+`" data-seam-query data-group-more>show them</a>`)
	require.Contains(t, page, fmt.Sprintf(`>%d tasks need you</a>`, readyShown+3), "the pill counts the whole group")

	shown := getHTMLBody(t, mux, "/console/tasks?show=needs")
	require.Equal(t, gates, tlGroupIDs(shown, "needs"), "the whole group")
	require.Equal(t, blocked[:readyShown], tlGroupIDs(shown, "blocked"), "and no other")
	require.Contains(t, tlGroup(shown, "needs"), `<a href="/console/tasks#tl-g-needs" data-seam-query data-group-less>show the first ones only</a>`)
	require.Contains(t, tlGroup(shown, "blocked"), `href="/console/tasks?show=needs%2Cblocked#tl-`+blocked[readyShown]+`"`, "a second group is added to the first")
	require.Contains(t, tlRow(t, shown, gates[0]), `href="/console/tasks/`+gates[0]+`?show=needs"`, "a row keeps the state")
	both := getHTMLBody(t, mux, "/console/tasks?show=needs,blocked")
	require.Equal(t, blocked, tlGroupIDs(both, "blocked"))

	code, body := bkGet(mux, "/console/tasks?show=closed", true)
	require.Equal(t, http.StatusBadRequest, code, "the closed tasks page with closed=all")
	require.Contains(t, bkError(t, body), `invalid show "closed"`)
	require.Equal(t, "needs", bkPage(t, mux, "/console/tasks?format=json&show=needs").Filter.Show)
	require.Len(t, bkPage(t, mux, "/console/tasks?format=json").NeedsYou, readyShown+3, "the JSON keeps every row")
}

// A row has the same cells in the same order whatever its state, under one
// line of column names (the one for what it unblocks only when it unblocks
// anything: the stylesheet gives every cell its column); Needs you puts the
// question under What holds it and its one action in the last cell.
func TestWorkTasks_EveryRowHasTheSameCells(t *testing.T) {
	db, mux := newConsole(t)
	old := time.Now().UTC().Add(-45 * 24 * time.Hour)
	stale := tlTask(t, db, "example-ops", "", "wt nobody wants this", func(k *core.Task) { k.CreatedAt, k.UpdatedAt = old, old }).ID
	asks := tlTask(t, db, "example-ops", "", "wt asks", func(k *core.Task) {
		k.Gate = core.TaskGate{Who: "owner", What: "choose the window", Decision: "Saturday or Sunday?"}
	}).ID
	plain := tlTask(t, db, "example-ops", "", "wt plain gate", func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign the form"}
	}).ID
	unblocked := tlTask(t, db, "example-ops", "", "wt after the stale one", func(k *core.Task) { k.DependsOn = []string{stale} }).ID

	page := getHTMLBody(t, mux, "/console/tasks")
	require.Contains(t, page, `<div class="tk-cols" aria-hidden="true"><span>Task</span><span>What holds it</span><span>Unblocks</span><span>Where</span><span class="is-end">In its state</span><span class="is-end">Id</span><span></span></div>`)
	cells := regexp.MustCompile(`<span class="(kit-mark|kit-main|kit-sub tk-line|tk-next|tk-where|tk-age|work-id|kit-end)"`)
	for _, id := range []string{stale, asks, plain, unblocked} {
		var got []string
		for _, m := range cells.FindAllStringSubmatch(tlRow(t, page, id), -1) {
			got = append(got, m[1])
		}
		want := []string{"kit-mark", "kit-main", "kit-sub tk-line", "tk-next", "tk-where", "tk-age", "work-id", "kit-end"}
		if id != stale {
			want = slices.DeleteFunc(want, func(c string) bool { return c == "tk-next" })
		}
		require.Equal(t, want, got, "the row of %s", id)
	}

	// A gate that asks a question: what it waits for on the row's line, the
	// question after the cells, and its field behind Answer.
	row := tlRow(t, page, asks) + "</div>"
	require.Contains(t, row, ` data-need="gate" `)
	require.Contains(t, row, `data-tone="warn" data-word="waiting">waits on you: choose the window</span>`)
	require.Contains(t, row, `<span class="kit-end"></span>`, "its action is Answer, which the stylesheet stands in this cell")
	ask := rowsAsk(page, asks)
	require.Contains(t, ask, `<q class="work-gate-q" data-gate-decision title="Saturday or Sunday?">Saturday or Sunday?</q>`)
	fold := ppBlock(t, page[strings.Index(page, `id="ask-`+asks+`"`):], `<details class="work-answer" id="ans-`+asks+`-`, "</details>")
	require.NotContains(t, fold, " open", "no field is shown that the owner did not reach for")
	require.Regexp(t, `<summary><svg [^>]*><use [^>]*/></svg>Answer</summary>\s*<form class="gate-handle work-gate-form" method="post" action="/console/tasks/`+asks+`/gate/clear" data-gate-answer>`, fold)
	require.Contains(t, fold, `data-row-key="a"`, "a presses it once the field is open")
	// A gate that asks nothing: one click, in the action cell, and no fold.
	row = tlRow(t, page, plain)
	require.Contains(t, row, `<span class="kit-end"><form class="gate-handle work-gate-form" method="post" action="/console/tasks/`+plain+`/gate/clear" data-gate-answer>`)
	require.NotContains(t, row, "work-answer")

	// What closing a task unblocks, and a sweep's two actions on stale work.
	row = tlRow(t, page, stale)
	require.Contains(t, row, ` data-stale `)
	require.Contains(t, row, `<span class="tk-next" data-unblocks title="unblocks wt after the stale one">unblocks 1</span>`)
	require.Regexp(t, `<span class="tk-age"><time [^>]*>untouched 1mo</time></span>`, row)
	require.Contains(t, row, `data-row-key="a" aria-keyshortcuts="a" type="submit" data-task-act="done"`)
	drop := between(t, row, `name="to" value="dropped"`, "<form", "</form>")
	require.Contains(t, drop, `class="ract danger tk-drop" data-row-key="x" aria-keyshortcuts="x" type="submit" data-task-act="drop" data-confirm="Drop this task? It closes without being done, and the tasks waiting on it go ahead." data-confirm-label="Drop it"`,
		"Drop asks first: no single key drops a task")
	require.Contains(t, drop, `<span class="sr-only">Drop</span>`, "the small button has its name")
	require.Contains(t, tlGroup(page, "ready"), `<span data-stale-count>1 untouched for a month or more</span>`)
	require.NotContains(t, tlRow(t, page, unblocked), "tk-drop", "a blocked task offers no action on its row")
	require.NotContains(t, tlRow(t, page, asks), "tk-drop", "nor does a row of Needs you: a stray key there must not drop")
}

// The mark of a restricted account never squeezes where a task belongs: it
// is a small mark after the project and the plan, and its words stay in the
// page for a reader who cannot see it.
func TestWorkTasks_TheAccountMarkKeepsItsWords(t *testing.T) {
	require.Contains(t, lvTemplate(t, "task_shared.html"), `{{define "acct-mark"}}{{with .}}<span class="tk-acct" title="Written by account {{.}}, a restricted local account">{{icon "users"}}<span class="kind faint" data-account="{{.}}" title="Written by a restricted local account (peer_auth.restricted)">written by account {{.}}</span></span>{{end}}{{end}}`)
	require.Contains(t, lvTemplate(t, "tasks.html"), `{{- template "acct-mark" .Account}}</span>`, "after the project and the plan, in the Where cell")
	require.Equal(t, 3, strings.Count(lvTemplate(t, "plan_shared.html"), `{{template "acct-mark" .Account}}`), "and on each line of a plan's card that names a step")
	css := string(staticFiles["screen-work.css"].body)
	require.Regexp(t, `\n\.tk-acct > \.kind \{ position: absolute; width: 1px; height: 1px;[^}]*clip-path: inset\(50%\);`, css, "out of sight, still read")
	require.Regexp(t, `\n\.tk-acct \{ flex: none;`, css, "it keeps its own place")
	require.Regexp(t, `\n\.tk-proj \{ flex: 0 1 auto; min-width: 5ch;`, css, "the project is not what is cut")
}
