package console

// plan:console-next G3, on Now: Up next names the scope it lists.

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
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

// An agent works on a task of another project than its own: under its own
// project's scope its row still lists what it is titled by, with what it last
// said on the board. The page answered 500 there, for a title read apart from
// its claims.
func TestWkNow_AScopedAgentListsWhatItIsTitledBy(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	agent := snSession(t, db, "cc/7c31a9aa", "example-web", core.SessionActive, "", time.Minute)
	task := snTask(t, db, "example-ops", "Rotate the keys")
	snClaim(t, db, task, agent)
	bdPost(t, db, bdStatus(store.BoardSender{Session: agent.ID, Project: "example-web"}, agent.ID), 1)
	for _, path := range []string{"/console/now", "/console/now?scope=example-web"} {
		page := getHTMLBody(t, mux, path)
		require.Contains(t, page, "Rotate the keys", path)
		require.NotContains(t, page, "holds no claim", path)
	}
	require.NotPanics(t, func() { agentRow{From: headlineTask, Said: &agentSaid{}}.Says() })
}
