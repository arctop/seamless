package console

// The ready lane (plan:console-next, step P3): what an agent could start now,
// in an order of the console's own, each row saying why it stands there.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// ryAt places a fixture task under plan ("" for none), created and last
// moved so many days ago, waiting on deps.
func ryAt(plan string, created, moved int, deps ...string) func(*core.Task) {
	return func(k *core.Task) {
		now := time.Now().UTC()
		k.PlanSlug, k.DependsOn = plan, deps
		k.CreatedAt, k.UpdatedAt = now.AddDate(0, 0, -created), now.AddDate(0, 0, -moved)
	}
}

// ryShown is why, a row's reasons as ryWhy joins them, as its page draws
// them: "unblocks nothing" is no reason.
func ryShown(why string) string {
	return strings.ReplaceAll(strings.TrimSuffix(strings.TrimSuffix(why, whyNothing), ", "), ", ", " &middot; ")
}

// ryWhy is a row's reasons as it says them.
func ryWhy(why []readyWhy) string {
	words := make([]string, len(why))
	for i, y := range why {
		words[i] = y.Text
	}
	return strings.Join(words, ", ")
}

var ryTag = regexp.MustCompile(`<[^>]*>`)

// ryRow is the text of the row with this element id, up to its end tag.
func ryRow(t *testing.T, body, id, end string) string {
	t.Helper()
	at := strings.Index(body, `id="`+id+`"`)
	require.GreaterOrEqual(t, at, 0, "no row %s", id)
	row := body[at:]
	return strings.Join(strings.Fields(ryTag.ReplaceAllString(row[strings.Index(row, ">")+1:strings.Index(row, end)], " ")), " ")
}

// The lane's whole order, on a fixture that holds a row of every kind: the
// last step of a plan, a stalled plan's step, what unblocks most through the
// whole chain, the oldest. Now and the Overview list the same rows in it, and
// each row says why. The agents' queue keeps its own order, oldest first.
func TestReadyLane_OrderAndWhy(t *testing.T) {
	db, mux := newConsole(t)
	const ops = "example-ops"
	chain := func(plan, head string, n, moved int) {
		for i := range n {
			head = opTask(t, db, ops, fmt.Sprintf("%s then %d", plan, i), ryAt(plan, 1, moved, head))
		}
	}
	closed := func(plan string, moved int) {
		opTask(t, db, ops, plan+" done", func(k *core.Task) {
			ryAt(plan, 40, moved)(k)
			k.Status, k.ClosedAt = core.TaskDone, &k.UpdatedAt
		})
	}
	oldest := opTask(t, db, ops, "loose, three months old", ryAt("", 90, 90))
	newest := opTask(t, db, ops, "loose, today's", ryAt("", 0, 0))
	loose := opTask(t, db, ops, "loose, two behind it", ryAt("", 2, 2))
	chain("", loose, 2, 1)

	closed("finishing", 1)
	last := opTask(t, db, ops, "finishing's last step", ryAt("finishing", 30, 1))
	only := opTask(t, db, ops, "one-step's only step", ryAt("one-step", 1, 1))
	closed("finishing-old", 12)
	lastStalled := opTask(t, db, ops, "finishing-old's last step", ryAt("finishing-old", 5, 12))

	stalledOne := opTask(t, db, ops, "stalled, one behind it", ryAt("stalled-one", 50, 20))
	chain("stalled-one", stalledOne, 1, 20)
	stalledTwo := opTask(t, db, ops, "stalled, two behind it", ryAt("stalled-two", 10, 9))
	chain("stalled-two", stalledTwo, 2, 9)

	moving := opTask(t, db, ops, "moving, three behind it", ryAt("moving", 3, 1))
	chain("moving", moving, 3, 1)
	// Nothing moved in this plan for ten days, and a live claim holds one of
	// its steps: the board does not call it stalled, so neither does the lane.
	held := opTask(t, db, ops, "held, one behind it", ryAt("held", 11, 10))
	chain("held", held, 1, 10)
	opTask(t, db, ops, "held, in progress", func(k *core.Task) {
		ryAt("held", 11, 10)(k)
		lease := time.Now().UTC().Add(time.Hour)
		k.Status, k.ClaimedBy, k.LeaseExpiresAt = core.TaskInProgress, mustID(t), &lease
	})

	want := []struct{ id, why string }{
		{lastStalled, "last step of plan:finishing-old, stalled 12d, unblocks nothing"},
		{last, "last step of plan:finishing, unblocks nothing"},
		{only, "only step of plan:one-step, unblocks nothing"},
		{stalledTwo, "stalled 9d, unblocks 2"},
		{stalledOne, "stalled 20d, unblocks 1"},
		{moving, "unblocks 3"},
		{loose, "unblocks 2"},
		{held, "unblocks 1"},
		{oldest, "unblocks nothing"},
		{newest, "unblocks nothing"},
	}
	var now nowData
	getJSON(t, mux, "/console/now?format=json", &now)
	require.Equal(t, len(want), now.ReadyTotal)
	require.Len(t, now.UpNext, len(want))
	page := getHTMLBody(t, mux, "/console/now")
	require.Contains(t, page, readyOrderNote)
	at := 0
	for i, w := range want {
		row := now.UpNext[i]
		require.Equal(t, w.id, row.ID, "row %d is %q", i, row.Title)
		require.Equal(t, w.why, ryWhy(row.Why), row.Title)
		text := ryRow(t, page, "up-"+w.id, "</div>")
		require.Contains(t, text, ryShown(w.why), row.Title)
		require.NotContains(t, text, whyNothing, "no reason is not said as one")
		require.Contains(t, text, shortID(w.id), "each row has its id chip")
		require.LessOrEqual(t, strings.Count(text, "plan:"), 1, "a plan is named once: %s", text)
		next := strings.Index(page, `id="up-`+w.id+`"`)
		require.Greater(t, next, at, "the page draws them in the JSON's order")
		at = next
	}

	// The queue's briefing says every reason; Home's Hand out next says the
	// one that is a reason (the last step of a plan alone, and never that a
	// task unblocks nothing).
	brief := getHTMLBody(t, mux, homeItemsPath)
	require.Contains(t, brief, readyOrderNote)
	for i := range homeReadyShown {
		text := ryRow(t, brief, "hb-rd-"+want[i].id, "</li>")
		require.Contains(t, text, ryShown(want[i].why))
		require.Contains(t, text, shortID(want[i].id), "each row has its id chip")
		require.LessOrEqual(t, strings.Count(text, "plan:"), 1, "a plan is named once: %s", text)
	}
	home := getHTMLBody(t, mux, homePath)
	require.Contains(t, home, readyOrderNote)
	for i := range homeHandShown {
		text := ryRow(t, home, "hb-rd-"+want[i].id, "</li>")
		lead, _, _ := strings.Cut(want[i].why, ", ")
		if strings.HasPrefix(lead, "last step of ") || strings.HasPrefix(lead, "only step of ") {
			require.Contains(t, text, lead)
			require.NotContains(t, text, "stalled", "the last step of a plan is the reason alone: %s", text)
		}
		require.NotContains(t, text, "unblocks nothing", text)
		require.Contains(t, text, shortID(want[i].id), "each row has its id chip")
		require.LessOrEqual(t, strings.Count(text, "plan:"), 1, "a plan is named once: %s", text)
	}
	require.NotContains(t, home, "hb-rd-"+want[homeReadyShown].id, "the first five alone")

	queue, err := store.AllReadyTasks(context.Background(), db)
	require.NoError(t, err)
	require.Equal(t, oldest, queue[0].ID, "the agents' queue starts with the oldest")
	for i := 1; i < len(queue); i++ {
		require.False(t, queue[i].CreatedAt.Before(queue[i-1].CreatedAt), "the agents' queue is oldest first")
	}
}

// The lane ranks every ready task, not the rows it shows, and what they
// unblock is one read for all of them: thirty more ready tasks, half of them
// steps of plans of their own, cost neither page a statement.
func TestReadyLane_OneReadHoweverManyAreReady(t *testing.T) {
	db, mux, log := pgCountedConsole(t)
	opTask(t, db, "example-ops", "the first ready task", ryAt("ry-first", 100, 0))
	paths := []string{"/console/now", "/console/"}
	before := map[string]int{}
	for _, path := range paths {
		statements := pgStatements(t, mux, log, path)
		require.Equal(t, 1, pgWalks(statements), "%s: one read of what the ready tasks unblock", path)
		before[path] = len(statements)
	}
	for i := range 30 {
		plan := ""
		if i%2 == 0 {
			plan = fmt.Sprintf("ry-plan-%d", i)
		}
		head := opTask(t, db, "example-web", fmt.Sprintf("ready %d", i), ryAt(plan, 30-i, 0))
		opTask(t, db, "example-web", fmt.Sprintf("after ready %d", i), ryAt(plan, 1, 0, head))
	}
	most := opTask(t, db, "example-web", "the newest, and the most behind it", ryAt("", 0, 0))
	for i := range 3 {
		opTask(t, db, "example-web", fmt.Sprintf("behind the newest %d", i), ryAt("", 0, 0, most))
	}
	for _, path := range paths {
		statements := pgStatements(t, mux, log, path)
		require.Equal(t, 1, pgWalks(statements), path)
		require.Len(t, statements, before[path], "%s: no statement per ready task", path)
	}
	var now nowData
	getJSON(t, mux, "/console/now?format=json", &now)
	require.Equal(t, 32, now.ReadyTotal)
	require.Equal(t, "only step of plan:ry-first, unblocks nothing", ryWhy(now.UpNext[0].Why))
	require.Equal(t, most, now.UpNext[1].ID, "the newest of all, past the twelve the oldest-first order would have listed")
}

// The lane follows the request's view. A locked project's steps are not in
// it, and what waits on a row there is neither counted nor named. A task a
// locked project blocks reads as ready on the request's handle, which hides
// the blocker: no agent can claim it, so the lane leaves it out, and its
// count is the Tasks list's. A browser that unlocked the project sees it all.
func TestReadyLane_LockedProjects(t *testing.T) {
	lc := newLockedConsole(t)
	free := opTask(t, lc.db, openSlug, "ops free", ryAt("", 5, 5))
	blocked := opTask(t, lc.db, openSlug, "ops waits on ledger", ryAt("", 9, 9, lc.taskID))
	opTask(t, lc.db, lockedSlug, "ledger waits on ops "+lockedSecret, ryAt("", 1, 1, free))
	step := opTask(t, lc.db, lockedSlug, "ledger last step "+lockedSecret, ryAt(lc.plan, 3, 3))

	read := func(t *testing.T, path, cookie string) string {
		t.Helper()
		req := lc.browser(http.MethodGet, path, cookie, nil)
		if strings.Contains(path, "format=json") {
			req.Header.Set("Accept", "application/json")
		}
		rr := lc.do(req)
		require.Equal(t, http.StatusOK, rr.Code, path)
		return rr.Body.String()
	}
	lane := func(t *testing.T, cookie string) nowData {
		t.Helper()
		var now nowData
		require.NoError(t, json.Unmarshal([]byte(read(t, "/console/now?format=json", cookie)), &now))
		return now
	}
	now := lane(t, "")
	require.Len(t, now.UpNext, 1, "neither the locked step nor the task the locked project blocks")
	require.Equal(t, 1, now.ReadyTotal)
	require.Equal(t, free, now.UpNext[0].ID)
	require.Equal(t, "unblocks nothing", ryWhy(now.UpNext[0].Why))
	for _, path := range []string{"/console/now", "/console/"} {
		body := read(t, path, "")
		require.NotContains(t, body, lockedSecret, path)
		require.NotContains(t, body, "plan:"+lc.plan, path)
		require.NotContains(t, body, blocked, path)
	}
	var tasks struct {
		Ready []struct {
			ID string `json:"id"`
		} `json:"ready"`
	}
	require.NoError(t, json.Unmarshal([]byte(read(t, "/console/tasks?format=json&ready=all&steps=1", "")), &tasks))
	require.Len(t, tasks.Ready, now.ReadyTotal, "the Tasks list, where the lane's \"more\" leads, counts the same")

	open := lane(t, lc.unlockByTerminal(t))
	got := map[string]string{}
	for _, r := range open.UpNext {
		got[r.ID] = ryWhy(r.Why)
	}
	require.Equal(t, map[string]string{
		step: "only step of plan:" + lc.plan + ", unblocks nothing", free: "unblocks 1", lc.taskID: "unblocks 1",
	}, got)
	require.Equal(t, step, open.UpNext[0].ID)
}

// A row never says "unblocks nothing" of a count nobody read.
func TestReadyLane_AnUnreadCountIsNotNothing(t *testing.T) {
	r := nowReadyVM{PlanSlug: "p", LastStep: true, StalledDays: 8}
	require.Equal(t, "last step of plan:p, stalled 8d, unblocks nothing", ryWhy(r.why(true)))
	require.Equal(t, "last step of plan:p, stalled 8d", ryWhy(r.why(false)))
	require.Empty(t, nowReadyVM{}.why(false))
	require.Empty(t, workWhy(workRow{ID: "x"}), "a row of another list draws nothing")
}
