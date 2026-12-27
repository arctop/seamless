package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/arctop/seamless/internal/core"
)

// ItemLink is one item whose text names another: what an item's page lists
// under Linked from.
type ItemLink struct {
	ID, Kind string // Kind is an item kind (core.ItemKind*)
	Title    string // a memory's name, a note's or a task's title
	Project  string
}

// LinksTo lists the active memories, the notes and the tasks whose body names
// the item id: a memory by its [[name]] (name; "" for an item no such link
// can name) or any item by its id, newest first, up to limit.
//
// It is one statement and it scans no body. The name's words, as a phrase,
// and the id are looked up in the full-text index over the body column, so
// only the rows that hold them are read; of those the [[...]] itself is
// checked (core.WikiLinkName's forms: a project before the name, an alias or
// an anchor after it), so prose that only uses the words is no link.
//
// A [[name]] means what it means where it was written (markdown's wiki
// links): the memory of that name in the writer's own project, else the
// global one. So a link to a project's memory counts from that project alone,
// and one to a global memory from every scope with no active memory of that
// name.
//
// db is the caller's handle: every hit is joined to its own table, which a
// request's handle filters, and accessFilter says the same of the full-text
// rows, so an item of a project the caller may not read is absent.
func LinksTo(ctx context.Context, db *sql.DB, id, project, name string, limit int) ([]ItemLink, error) {
	query, args := linksToQuery(ctx, id, project, name, limit)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store.LinksTo: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []ItemLink
	for rows.Next() {
		var l ItemLink
		if err := rows.Scan(&l.ID, &l.Kind, &l.Project, &l.Title); err != nil {
			return nil, fmt.Errorf("store.LinksTo: scan: %w", err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.LinksTo: %w", err)
	}
	return out, nil
}

// linksToQuery is LinksTo's one statement.
func linksToQuery(ctx context.Context, id, project, name string, limit int) (string, []any) {
	quote := func(s string) string { return `body : "` + strings.ReplaceAll(s, `"`, " ") + `"` }
	match := quote(id)
	named, nameArgs := `0`, []any{}
	if name != "" {
		match += ` OR ` + quote(name)
		var forms []string
		for _, open := range []string{"[[", "/"} {
			for _, end := range []string{"]]", "|", "#"} {
				forms = append(forms, `instr(fts.body, ?) > 0`)
				nameArgs = append(nameArgs, open+name+end)
			}
		}
		named = `(` + strings.Join(forms, ` OR `) + `)`
		if project != "" {
			named += ` AND fts.project = ?`
			nameArgs = append(nameArgs, project)
		} else {
			named += ` AND (fts.project = '' OR NOT EXISTS (SELECT 1 FROM memories_index own
				WHERE own.project = fts.project AND own.name = ? AND own.invalid_at IS NULL))`
			nameArgs = append(nameArgs, name)
		}
	}
	args := []any{match, id, id}
	args = append(args, nameArgs...)
	query := `SELECT fts.item_id, fts.kind, fts.project, COALESCE(m.name, n.title, t.title)
		FROM fts
		LEFT JOIN memories_index m ON fts.kind = '` + core.ItemKindMemory + `' AND m.id = fts.item_id AND m.invalid_at IS NULL
		LEFT JOIN notes_index n ON fts.kind = '` + core.ItemKindNote + `' AND n.id = fts.item_id
		LEFT JOIN tasks t ON fts.kind = '` + core.ItemKindTask + `' AND t.id = fts.item_id
		WHERE fts MATCH ? AND fts.item_id <> ?
			AND COALESCE(m.id, n.id, t.id) IS NOT NULL
			AND (instr(fts.body, ?) > 0 OR (` + named + `))`
	if clause, extra := accessFilter(ctx, "fts.project"); clause != "" {
		query += clause
		args = append(args, extra...)
	}
	query += ` ORDER BY COALESCE(m.updated_at, n.updated_at, t.updated_at) DESC, fts.item_id DESC LIMIT ?`
	return query, append(args, limit)
}
