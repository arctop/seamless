package console

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// knStemSession writes a completed session and its row in the index, as
// session_end does: the index is what finds a session by a stem of its words.
func knStemSession(t *testing.T, db *sql.DB, id, name, findings string, updated time.Time) {
	t.Helper()
	sess := core.Session{
		ID: id, Name: name, ProjectSlug: "seam", Status: core.SessionCompleted, Findings: findings,
		CreatedAt: updated, UpdatedAt: updated,
	}
	require.NoError(t, store.CreateSession(context.Background(), db, sess))
	require.NoError(t, store.IndexSessionFTS(context.Background(), db, sess))
}

// A session the index finds through a stem of the word typed has no line that
// holds the word itself. Its row showed a name and "completed" and nothing of
// why it was there; it now shows the index's own snippet, marked.
func TestSearchStem_SessionFoundByAStemShowsItsText(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC()
	knStemSession(t, db, "01KNSTEM", "cc/aa11bb22",
		"## Done\n- Rewrote the importer.\n- Measured the deploy <b>pipeline</b> twice.", now)
	// Found by its name alone: the index's snippet would be the name again.
	knStemSession(t, db, "01KNNAME", "deploys", "Nothing of the word here, only the handoff.", now.Add(-time.Hour))

	sfBoth(t, mux, "deploys", func(t *testing.T, data searchData) {
		rows := sxGroup(t, data, "sessions").Rows
		require.Len(t, rows, 2)
		byID := map[string]searchRow{}
		for _, r := range rows {
			byID[r.ID] = r
		}
		stem := string(byID["01KNSTEM"].SnippetHTML)
		require.Contains(t, stem, "<mark>deploy</mark>", "the stem that matched is marked")
		require.Contains(t, stem, "&lt;b&gt;", "the item's own markup stays inert")
		require.NotContains(t, stem, "<b>")
		require.Equal(t, "completed", byID["01KNSTEM"].Description, "the status stays in the answer")
		require.Empty(t, byID["01KNNAME"].SnippetHTML, "a snippet that is only the name again is not drawn")
	})

	page := getHTMLBody(t, mux, "/console/search?q=deploys&scope=sessions")
	require.Contains(t, page, "<mark>deploy</mark>")

	// The word as typed still shows the whole line, as before.
	row := sxGroup(t, sfSearch(t, mux, "pipeline", ""), "sessions").Rows[0]
	require.Equal(t, `Measured the deploy &lt;b&gt;<mark>pipeline</mark>&lt;/b&gt; twice.`, string(row.SnippetHTML))
}
