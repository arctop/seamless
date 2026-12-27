package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arctop/seamless/internal/access"
	"github.com/stretchr/testify/require"
)

// linkIDs are the ids LinksTo answers.
func linkIDs(t *testing.T, got []ItemLink, err error) []string {
	t.Helper()
	require.NoError(t, err)
	out := []string{}
	for _, l := range got {
		out = append(out, l.ID)
	}
	return out
}

// A memory is linked from every item whose text names it: by its [[name]] in
// any of the link's forms, or by its id. Words that only read like the name
// are no link, an archived memory links nothing, and a [[name]] means the
// memory of the writer's own project before the global one.
func TestLinksTo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	mem := func(id, project, name, body, at, invalid string) {
		insertMemory(t, db, id, "gotcha", name, "", project, body, at, invalid)
	}
	note := func(id, project, body, at string) {
		_, err := db.Exec(`INSERT INTO notes_index (id, title, slug, project, file_path, content_hash, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 'h', ?, ?)`, id, "note "+id, id, project, "notes/"+id+".md", at, at)
		require.NoError(t, err)
		insertFTSRow(t, db, id, "note", project, "note "+id, "", "", body)
	}
	mem("01RULE", "", "dns-ttl", "the rule", "2026-01-01", "")
	mem("01OWN", "example-web", "dns-ttl", "this project's own", "2026-01-01", "")
	mem("01PLAIN", "example-ops", "a", "as [[dns-ttl]] says", "2026-01-02", "")
	mem("01ALIAS", "example-ops", "b", "see [[dns-ttl|the rule]]", "2026-01-03", "")
	mem("01SCOPE", "example-ops", "c", "see [[global/dns-ttl]]", "2026-01-04", "")
	mem("01WORDS", "example-ops", "d", "the dns ttl is short; dns-ttl is a name", "2026-01-05", "")
	mem("01GONE", "example-ops", "e", "[[dns-ttl]]", "2026-01-06", "2026-01-07")
	mem("01WEB", "example-web", "f", "[[dns-ttl]] here", "2026-01-08", "")
	note("01NOTE", "example-ops", "[[dns-ttl#why]]", "2026-01-09")
	note("01BYID", "example-web", "memory 01RULE holds it", "2026-01-10")
	insertFTSRow(t, db, "01ORPHAN", "note", "example-ops", "", "", "", "[[dns-ttl]]") // its index row is gone

	got, err := LinksTo(ctx, db, "01RULE", "", "dns-ttl", 20)
	require.Equal(t, []string{"01BYID", "01NOTE", "01SCOPE", "01ALIAS", "01PLAIN"}, linkIDs(t, got, err), "newest first")
	require.Equal(t, ItemLink{ID: "01NOTE", Kind: "note", Title: "note 01NOTE", Project: "example-ops"}, got[1])
	got, err = LinksTo(ctx, db, "01OWN", "example-web", "dns-ttl", 20)
	require.Equal(t, []string{"01WEB"}, linkIDs(t, got, err), "the project's own memory is what its [[name]] means")
	got, err = LinksTo(ctx, db, "01RULE", "", "dns-ttl", 2)
	require.Len(t, linkIDs(t, got, err), 2, "the limit")
	got, err = LinksTo(ctx, db, "01NOTE", "example-ops", "", 20)
	require.Empty(t, linkIDs(t, got, err), "nothing names the note")

	// An item of a project this handle may not read is absent.
	view, err := OpenView(path, []string{"example-ops"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	got, err = LinksTo(ctx, view, "01RULE", "", "dns-ttl", 20)
	require.Equal(t, []string{"01BYID"}, linkIDs(t, got, err))
	got, err = LinksTo(access.WithView(ctx, testPeerAgent(t, testPeerPolicy(t), "example-ops")), db, "01RULE", "", "dns-ttl", 20)
	require.NotContains(t, linkIDs(t, got, err), "01WEB")
}

// The read is one statement that starts at the full-text index and reaches
// each index row by its key: no body and no table is scanned.
func TestLinksTo_ReadsThroughTheIndexes(t *testing.T) {
	db := openTestDB(t)
	for _, scope := range []string{"", "example-ops"} {
		query, args := linksToQuery(context.Background(), "01RULE", scope, "dns-ttl", 9)
		require.Equal(t, 1, strings.Count(query, "MATCH"))
		scans := 0
		for _, line := range migration039Plan(t, db, query, args...) {
			if strings.HasPrefix(line, "SCAN") {
				scans++
				require.Contains(t, line, "SCAN fts VIRTUAL TABLE INDEX", "the only scan is the match itself")
			}
		}
		require.Equal(t, 1, scans)
	}
}
