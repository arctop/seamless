package store

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// The Tasks list's filter reads a query as the finder does: its words, in any
// order, each one in the title or the body. One word is matched as typed, a
// phrase still finds what it is written in, and an id still finds its task.
func TestTaskFilterWords_AnyOrderAnyField(t *testing.T) {
	ctx := context.Background()
	db := newTaskDB(t)
	both := bkTask(t, db, "example-ops", "", "Deploy the PIPELINE", 1, nil)
	bkTask(t, db, "example-ops", "", "Pipeline cleanup", 2, func(k *core.Task) { k.Body = "after the next deploy" })
	bkTask(t, db, "example-ops", "", "Deploy the docs", 3, nil)
	bkTask(t, db, "example-ops", "", "Pin the client to v1.2", 4, nil)
	bkTask(t, db, "example-ops", "", "Pin the server to v1.3", 5, nil)
	bkTask(t, db, "example-ops", "", "Über den Plan", 6, nil)
	bkTask(t, db, "example-ops", "", "Keep 10% of the traces", 7, nil)
	bkTask(t, db, "example-ops", "", "Keep 10 of the builds", 8, nil)

	for _, tc := range []struct {
		q    string
		want []string
	}{
		{"deploy pipeline", []string{"Deploy the PIPELINE", "Pipeline cleanup"}},
		{"pipeline deploy", []string{"Deploy the PIPELINE", "Pipeline cleanup"}},
		{"  Pipeline,  DEPLOY ", []string{"Deploy the PIPELINE", "Pipeline cleanup"}},
		{"pipeline-deploy", []string{"Deploy the PIPELINE", "Pipeline cleanup"}},
		{"deploy pipeline docs", []string{}}, // every word, never some of them
		{"deploy the pipeline", []string{"Deploy the PIPELINE", "Pipeline cleanup"}},
		{"deploy a", []string{"Deploy the PIPELINE", "Pipeline cleanup", "Deploy the docs"}}, // a letter alone is no word
		// One word, as typed: a part of a word, and the characters that are
		// no part of one.
		{"pipe", []string{"Deploy the PIPELINE", "Pipeline cleanup"}},
		{"v1.2", []string{"Pin the client to v1.2"}},
		{"10%", []string{"Keep 10% of the traces"}},
		{"10_", []string{}},
		{"%", []string{"Keep 10% of the traces"}},
		// LIKE folds only ASCII's case: the phrase as typed still matches.
		{"Über den", []string{"Über den Plan"}},
		{both, []string{"Deploy the PIPELINE"}},
		{both[len(both)-8:], []string{"Deploy the PIPELINE"}},
		{strings.ToLower(both[:10]), nil}, // the start of an id: its task is among them (ids share a time)
	} {
		got, err := FilteredReadyTasks(ctx, db, TaskFilter{Query: tc.q})
		require.NoError(t, err, tc.q)
		if tc.want == nil {
			require.True(t, slices.ContainsFunc(got, func(k core.Task) bool { return k.ID == both }), tc.q)
			continue
		}
		require.Equal(t, tc.want, bkTitles(got), "%q", tc.q)
	}
}

// Every read of the list takes the words, its counts and a task's place in it
// included, so the page's numbers and "N of M" stay the rows it draws.
func TestTaskFilterWords_EveryReadOfTheList(t *testing.T) {
	ctx := context.Background()
	db := newTaskDB(t)
	bkTask(t, db, "example-ops", "", "pipeline first, then deploy", 1, nil)
	second := bkTask(t, db, "example-ops", "", "deploy first, then pipeline", 2, nil)
	bkTask(t, db, "example-ops", "", "deploy alone", 3, nil)
	closed := bkBase.Add(time.Hour)
	bkTask(t, db, "example-ops", "", "the deploy pipeline, done", 4, func(k *core.Task) { k.Status, k.ClosedAt = core.TaskDone, &closed })

	for _, q := range []string{"deploy pipeline", "pipeline deploy"} {
		f := TaskFilter{Query: q}
		counts, err := OpenTaskCountsByProject(ctx, db, f)
		require.NoError(t, err)
		require.Equal(t, map[string]int{"example-ops": 2}, counts, q)
		_, total, err := FilteredClosedTasks(ctx, db, f, 25, 0)
		require.NoError(t, err)
		require.Equal(t, 1, total, q)
		place, ok, err := TaskPlace(ctx, db, TaskList{Filter: f}, bkBase.Add(2*time.Hour), second)
		require.NoError(t, err)
		require.True(t, ok, q)
		require.Equal(t, 2, place.Pos, q)
		require.Equal(t, 3, place.Total, q)
	}
}
