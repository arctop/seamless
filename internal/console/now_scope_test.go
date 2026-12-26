package console

// plan:console-next G3, on Now: Up next names the scope it lists.

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// Up next says whose ready work it lists: any project while Now shows every
// scope, the project (or the global scope) the page is narrowed to under
// ?scope=. It said "any project" under a project too, over that project's
// rows alone.
func TestWkNow_UpNextNamesItsScope(t *testing.T) {
	db, mux := newConsole(t)
	ops := wkTask(t, db, core.Task{ProjectSlug: "example-ops", Title: "Rotate the keys"})
	api := wkTask(t, db, core.Task{ProjectSlug: "example-api", Title: "Bump the client"})
	global := wkTask(t, db, core.Task{Title: "Read the release notes"})

	const note = `<span class="now-zone-note">claimable this instant, `
	cases := []struct {
		path, words string
		rows        []string
	}{
		{"/console/now", "any project", []string{ops, api, global}},
		{"/console/now?scope=example-ops", "in example-ops", []string{ops}},
		{"/console/now?scope=example-api", "in example-api", []string{api}},
		{"/console/now?scope=global", "in the global scope", []string{global}},
	}
	for _, c := range cases {
		body := getHTMLBody(t, mux, c.path)
		require.Contains(t, body, note+c.words+"</span>", c.path)
		for _, id := range []string{ops, api, global} {
			row := `id="up-` + id + `"`
			if slices.Contains(c.rows, id) {
				require.Contains(t, body, row, "%s lists its scope's ready task", c.path)
			} else {
				require.NotContains(t, body, row, "%s lists no other scope's task", c.path)
			}
		}
		if c.words != "any project" {
			require.NotContains(t, body, "any project", "%s is narrowed", c.path)
		}
	}
}
