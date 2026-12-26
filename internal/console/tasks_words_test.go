package console

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// The Tasks list's filter reads words, as Search, the palette and the
// Memories and Notes filters do: two orders of the same words draw the same
// rows with the same count, and the short id a row prints finds its row.
func TestTasksFilter_ReadsWords(t *testing.T) {
	db, mux := newConsole(t)
	title := wkTask(t, db, core.Task{ProjectSlug: "example-ops", Title: "Deploy the pipeline"})
	body := wkTask(t, db, core.Task{ProjectSlug: "example-ops", Title: "Pipeline cleanup", Body: "after the next deploy"})
	wkTask(t, db, core.Task{ProjectSlug: "example-ops", Title: "Deploy the docs"})

	list := func(q string) (rows []string, open int) {
		t.Helper()
		var data tasksData
		getJSON(t, mux, "/console/tasks?format=json&q="+url.QueryEscape(q), &data)
		page := getHTMLBody(t, mux, "/console/tasks?q="+url.QueryEscape(q))
		for _, r := range data.Ready {
			rows = append(rows, r.ID)
			require.Contains(t, page, `id="tl-`+r.ID+`"`, "%q draws the JSON's row", q)
		}
		return rows, data.Counts.Open
	}
	for _, q := range []string{"pipeline deploy", "deploy pipeline", "deploy the pipeline"} {
		rows, open := list(q)
		require.Equal(t, []string{title, body}, rows, q)
		require.Equal(t, 2, open, q)
	}
	rows, _ := list(shortID(body))
	require.Equal(t, []string{body}, rows, "a pasted short id finds its task")
}
