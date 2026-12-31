package mcp_test

import (
	"context"
	"fmt"
	"testing"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
)

// labList reads the lab names of a labs or similar_labs list.
func labList(v any) []string {
	out := []string{}
	rows, _ := v.([]any)
	for _, r := range rows {
		out = append(out, r.(map[string]any)["lab"].(string))
	}
	return out
}

// priorNames reads one group of a prior-work answer: a memory by its name, the
// rest by title.
func priorNames(t *testing.T, res map[string]any, group string) []string {
	t.Helper()
	prior, ok := res["prior"].(map[string]any)
	require.True(t, ok, "the answer carries prior: %v", res)
	require.NotContains(t, prior, "unavailable")
	out := []string{}
	rows, _ := prior[group].([]any)
	for _, r := range rows {
		out = append(out, r.(map[string]any)["title"].(string))
	}
	return out
}

func record(t *testing.T, ctx context.Context, cli *mcpclient.Client, lab, title string, more map[string]any) map[string]any {
	t.Helper()
	args := map[string]any{"lab": lab, "title": title}
	for k, v := range more {
		args[k] = v
	}
	return callJSON(t, ctx, cli, "trial_record", args)
}

// A goal given to lab_open outlives its connection: it rides on the next trial
// and answers whoever opens the lab later. A changed one replaces it.
func TestLabGoal_IsKeptWithTheLab(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	a := bindClient(t, ctx, db, url, "demo")

	opened := callJSON(t, ctx, a, "lab_open", map[string]any{"lab": "boot-race", "goal": "why the boot hangs"})
	require.Equal(t, "why the boot hangs", opened["goal"])
	require.Equal(t, true, opened["new"])
	again := callJSON(t, ctx, a, "lab_open", map[string]any{"lab": "boot-race"})
	require.Equal(t, "why the boot hangs", again["goal"], "known here before any trial carries it")

	first := record(t, ctx, a, "boot-race", "baseline", nil)
	require.Equal(t, "why the boot hangs", first["goal"])
	require.NotContains(t, record(t, ctx, a, "boot-race", "second", nil), "goal", "one trial carries it")

	b := dialClient(t, ctx, url, testKey)
	resumed := callJSON(t, ctx, b, "lab_open", map[string]any{"lab": "boot-race"})
	require.Equal(t, "why the boot hangs", resumed["goal"])
	require.NotContains(t, resumed, "new")

	moved := callJSON(t, ctx, b, "lab_open", map[string]any{"lab": "boot-race", "goal": "prove it is the clock"})
	require.Equal(t, "prove it is the clock", moved["goal"])
	require.Equal(t, "why the boot hangs", moved["previous_goal"])
	record(t, ctx, b, "boot-race", "third", map[string]any{"project": "demo"})
	require.Equal(t, "prove it is the clock", callJSON(t, ctx, a, "lab_open", map[string]any{"lab": "boot-race"})["goal"])

	record(t, ctx, a, "boot-race", "fourth", map[string]any{"goal": "measure the fix"})
	require.Equal(t, "measure the fix", callJSON(t, ctx, b, "lab_open", map[string]any{"lab": "boot-race"})["goal"])
}

// Every list says how much it leaves out.
func TestLabAnswers_CountWhatTheyLeaveOut(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	cli := bindClient(t, ctx, db, url, "demo")
	for i := range 25 {
		outcome := "PASS"
		if i == 0 {
			outcome = "fail"
		}
		tr := record(t, ctx, cli, "sweep", fmt.Sprintf("t%02d", i), map[string]any{
			"outcome": outcome, "changes": "c", "actual": "a", "metrics": map[string]any{"delay": i}})
		require.Contains(t, []any{"pass", "fail"}, tr["outcome"], "a conventional outcome is read in any case")
	}

	opened := callJSON(t, ctx, cli, "lab_open", map[string]any{"lab": "sweep"})
	require.EqualValues(t, 25, opened["trial_count"])
	require.Len(t, opened["recent_trials"], 10)
	require.Equal(t, map[string]any{"pass": 24.0, "fail": 1.0}, opened["outcomes"])
	require.Contains(t, opened["note"], "15 older trials")

	q := callJSON(t, ctx, cli, "trial_query", map[string]any{"lab": "sweep"})
	require.Len(t, q["trials"], 20)
	require.EqualValues(t, 25, q["total"])
	require.EqualValues(t, 5, q["more"])

	q = callJSON(t, ctx, cli, "trial_query", map[string]any{"lab": "sweep", "metrics_filter": map[string]any{"delay": 0}, "limit": 1})
	require.Len(t, q["trials"], 1, "a match behind every newer trial is found")
	require.NotContains(t, q, "more")

	q = callJSON(t, ctx, cli, "trial_query", map[string]any{"lab": "sweep", "outcome": "Fail"})
	require.EqualValues(t, 1, q["total"])

	q = callJSON(t, ctx, cli, "trial_query", map[string]any{"lab": "sweep", "brief": true, "limit": 200})
	require.Len(t, q["trials"], 25)
	row := q["trials"].([]any)[0].(map[string]any)
	require.NotContains(t, row, "changes")
	require.NotContains(t, row, "actual")
	require.Contains(t, row, "metrics")
}

// A trial says when, where and by whom it was recorded. A session is named only
// in its own project.
func TestTrialAnswers_SayWhenWhereAndWho(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	cli := bindClient(t, ctx, db, url, "demo")
	for _, tr := range []map[string]any{
		record(t, ctx, cli, "who", "mine", nil),
		callJSON(t, ctx, cli, "trial_query", map[string]any{"lab": "who"})["trials"].([]any)[0].(map[string]any),
	} {
		require.Equal(t, "demo", tr["project"])
		require.Equal(t, "sess/demo", tr["session"])
		_, err := core.ParseTime(tr["created_at"].(string))
		require.NoError(t, err)
	}
	away := record(t, ctx, cli, "who", "for everyone", map[string]any{"project": "global"})
	require.NotContains(t, away, "session")
	require.NotContains(t, away, "project")
}

// An empty lab names the ones it may be a misspelling of, and a call that names
// no lab where none is open says whose trials it answers.
func TestLabNames_AMissIsSaid(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	cli := bindClient(t, ctx, db, url, "demo")
	record(t, ctx, cli, "flash-timeout", "one", nil)
	record(t, ctx, cli, "unrelated", "two", nil)

	fresh := bindClient(t, ctx, db, url, "demo2")
	all := callJSON(t, ctx, fresh, "trial_query", map[string]any{})
	require.Equal(t, "", all["lab"])
	require.Contains(t, all["note"], "every lab")
	require.Equal(t, []string{"unrelated", "flash-timeout"}, labList(all["labs"]))

	opened := callJSON(t, ctx, fresh, "lab_open", map[string]any{"lab": "plan:flash_timeout"})
	require.Equal(t, []string{"flash-timeout"}, labList(opened["similar_labs"]))
	require.Contains(t, opened["note"], "similar_labs")
	opened = callJSON(t, ctx, fresh, "lab_open", map[string]any{"lab": "flash-timeout"})
	require.NotContains(t, opened, "similar_labs", "a lab with trials is itself")
}

// Two labs opened on one connection, as an agent and its subagent do, leave no
// lab to inherit: the trial would be filed in the wrong one for good.
func TestLabInheritance_RefusesToGuess(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	cli := bindClient(t, ctx, db, url, "demo")
	callJSON(t, ctx, cli, "lab_open", map[string]any{"lab": "first"})
	require.Equal(t, "first", callJSON(t, ctx, cli, "trial_record", map[string]any{"title": "t"})["lab"])
	callJSON(t, ctx, cli, "lab_open", map[string]any{"lab": "second"})
	for tool, args := range map[string]map[string]any{"trial_record": {"title": "t"}, "trial_query": {}} {
		isErr, text := callErr(t, ctx, cli, tool, args)
		require.True(t, isErr, tool)
		require.Contains(t, text, "ambiguous lab")
		require.Contains(t, text, "first, second")
	}
	require.Equal(t, "first", record(t, ctx, cli, "first", "named", nil)["lab"])
}

// The check an experiment starts with: lab_open runs it for the goal, about
// runs it for one trial, and trial_record says when none came before it.
func TestPriorWork_ComesBeforeTheExperiment(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	cli := bindClient(t, ctx, db, url, "demo")
	callJSON(t, ctx, cli, "memory_write", map[string]any{
		"name": "debounce-is-fixed", "kind": "decision", "description": "the debounce stays at 40 ms", "body": "decided\n"})
	callJSON(t, ctx, cli, "tasks_add", map[string]any{"title": "try a longer debounce"})
	record(t, ctx, cli, "button-lab", "debounce at 80 ms", map[string]any{"actual": "debounce felt slow", "outcome": "fail"})
	record(t, ctx, cli, "keys", "debounce at 20 ms", map[string]any{"outcome": "fail"})

	opened := callJSON(t, ctx, cli, "lab_open", map[string]any{"lab": "keys", "goal": "pick the debounce"})
	require.Equal(t, []string{"debounce-is-fixed"}, priorNames(t, opened, "decisions"))
	require.Equal(t, []string{"debounce at 80 ms"}, priorNames(t, opened, "other_labs"))
	require.Equal(t, []string{"try a longer debounce"}, priorNames(t, opened, "work"))
	require.Empty(t, priorNames(t, opened, "this_lab"), "its own trials are in recent_trials")
	decision := opened["prior"].(map[string]any)["decisions"].([]any)[0].(map[string]any)
	require.Equal(t, "decision", decision["memory_kind"])

	require.NotContains(t, record(t, ctx, cli, "keys", "debounce at 40 ms", nil), "note", "lab_open made the check")
	unchecked := record(t, ctx, cli, "keys", "debounce at 60 ms", nil)
	require.Contains(t, unchecked["note"], "trial_query lab=keys about=")

	q := callJSON(t, ctx, cli, "trial_query", map[string]any{"lab": "keys", "brief": true, "about": "raise the debounce to 80 ms"})
	require.Equal(t, []string{"debounce-is-fixed"}, priorNames(t, q, "decisions"))
	require.Equal(t, []string{"debounce at 80 ms"}, priorNames(t, q, "other_labs"))
	require.Len(t, priorNames(t, q, "this_lab"), 3)
	require.NotContains(t, record(t, ctx, cli, "keys", "debounce at 80 ms", nil), "note")

	q = callJSON(t, ctx, cli, "trial_query", map[string]any{"lab": "keys", "about": "zzqq"})
	require.Equal(t, "nothing recorded matches", q["prior"].(map[string]any)["note"])
	require.NotContains(t, callJSON(t, ctx, cli, "trial_query", map[string]any{"lab": "keys"}), "prior")

	// What it surfaced is on record as exposure, never as a recall's demand.
	evs, err := events.NewRecorder(db).RecentExcluding(ctx, 200)
	require.NoError(t, err)
	checks := 0
	for _, e := range evs {
		if e.Kind == core.EventInjected {
			require.Equal(t, "lab-prior", e.Payload["source"])
			require.NotEmpty(t, e.Payload["item_ids"])
			checks++
		}
	}
	require.Equal(t, 2, checks, "an empty check surfaces nothing")
}

// A fenced project's lab, goal, counts and prior work are its own: no list,
// total or name of an outside caller's answers tells of them.
func TestLabAnswers_KeepTheFence(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	isolate(t, ctx, db, "secret", core.IsolationConfidential)
	inside := bindClient(t, ctx, db, url, "secret")
	for i := range 3 {
		record(t, ctx, inside, "shared-lab", fmt.Sprintf("hidden valve %d", i), map[string]any{
			"goal": "the hidden valve", "outcome": "fail", "metrics": map[string]any{"k": 1}})
	}
	record(t, ctx, inside, "valve-lab", "hidden valve alone", map[string]any{"goal": "the hidden valve"})
	callJSON(t, ctx, inside, "memory_write", map[string]any{
		"name": "hidden-valve", "kind": "decision", "description": "the hidden valve stays shut", "body": "b\n"})

	outside := bindClient(t, ctx, db, url, "demo")
	record(t, ctx, outside, "shared-lab", "open valve", map[string]any{"outcome": "pass", "metrics": map[string]any{"k": 1}})

	opened := callJSON(t, ctx, outside, "lab_open", map[string]any{"lab": "shared-lab"})
	require.EqualValues(t, 1, opened["trial_count"])
	require.Equal(t, map[string]any{"pass": 1.0}, opened["outcomes"])
	require.NotContains(t, opened, "goal")
	require.NotContains(t, fmt.Sprint(opened), "hidden")

	q := callJSON(t, ctx, outside, "trial_query", map[string]any{
		"lab": "shared-lab", "limit": 1, "metrics_filter": map[string]any{"k": 1}, "about": "the hidden valve"})
	require.EqualValues(t, 1, q["total"])
	require.Len(t, q["trials"], 1, "the limit is spent on trials the caller may read")
	require.NotContains(t, fmt.Sprint(q["trials"], q["prior"].(map[string]any)["decisions"], q["prior"].(map[string]any)["other_labs"]), "hidden")

	typo := callJSON(t, ctx, outside, "lab_open", map[string]any{"lab": "valve_lab"})
	require.NotContains(t, typo, "similar_labs")
	fresh := bindClient(t, ctx, db, url, "demo3")
	require.Equal(t, []string{"shared-lab"}, labList(callJSON(t, ctx, fresh, "trial_query", map[string]any{})["labs"]))

	own := callJSON(t, ctx, inside, "lab_open", map[string]any{"lab": "shared-lab"})
	require.EqualValues(t, 4, own["trial_count"])
	require.Equal(t, "the hidden valve", own["goal"])
}
