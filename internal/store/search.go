// Human-facing search over stable identifiers and structured entities: the
// console's finder. Every box of the console (the Search page, the palette, the
// list filters) reads a query through the same rule, and that rule lives here.
//
// Words. A query is its words (SearchWords): runs of letters and digits, so a
// hyphen, a slash and a space split alike and word order never matters.
//
// Identifiers. A whole id, the first or the last 8 or more characters of one
// (the console prints a row's last 8), and a whole name or slug are direct
// references: they are looked up here from the index mirrors and the typed
// tables, so an exact reference cannot be lost in tokenized FTS results, and
// they alone are promoted ahead of the relevance order.
//
// Names. A memory name or a note slug that holds every word is a name hit: a
// boost inside the relevance order (internal/retrieve fuses it with the text
// and semantic legs), never a lane of its own.
//
// Text. Memories and notes get their text candidates from FTSSearch: ranked,
// any word, best first, as recall ranks them. Tasks, sessions and trials match
// per word: through the FTS rows recall searches (store/index_work.go), and
// through LIKE over the same columns, so a row the mirror never held is found
// all the same and a word still being typed finds the title that holds it. A
// row must hold every word; when none does, the rows that hold some answer
// instead. Plans and projects have no FTS row of their own and match every
// word with LIKE over their slug and title or name.
//
// Every query takes the search text as a bound parameter escaped through
// escapeLikePrefix, so a literal % or _ matches itself rather than acting as a
// wildcard.
//
// The console's own calls go through the *Filtered forms, which take a
// SearchFilter: the time window, the project and the starred rule run inside
// each query, before its LIMIT, so a cap can never cut a starred match in
// favor of an unstarred one, and "starred only" never narrows a list that was
// already cut.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/core"
)

// IdentifierMatchKind describes how a search query matched an entity's stable
// identifier. The order is significant: lower priorities are stronger and are
// promoted ahead of ordinary text/semantic matches by the console search.
type IdentifierMatchKind string

const (
	IdentifierMatchExactID         IdentifierMatchKind = "exact_id"
	IdentifierMatchExactIdentifier IdentifierMatchKind = "exact_identifier"
	IdentifierMatchIDPrefix        IdentifierMatchKind = "id_prefix"
	// IdentifierMatchIDSuffix is the end of an id: the short id the console
	// prints on a row (its last 8 characters), or more of it.
	IdentifierMatchIDSuffix IdentifierMatchKind = "id_suffix"
	// IdentifierMatchIdentifier is a name hit: every word of the query is part
	// of the name or slug. It is no reference to the item, so it is never
	// promoted and never badged (Promoted): the console's search counts it as
	// a boost inside the relevance order.
	IdentifierMatchIdentifier IdentifierMatchKind = "identifier"
)

// Promoted reports a match that names the item itself: a whole id, the start
// or the end of one, or a whole name or slug. Only these rank ahead of the
// relevance order and wear the identifier badge.
func (k IdentifierMatchKind) Promoted() bool {
	switch k {
	case IdentifierMatchExactID, IdentifierMatchExactIdentifier, IdentifierMatchIDPrefix, IdentifierMatchIDSuffix:
		return true
	default:
		return false
	}
}

const minSearchIDPrefix = 8

// searchMaxWords bounds the words one query matches by. A query is at most a
// few hundred characters (the console cuts it at 200), and each word costs a
// predicate per row.
const searchMaxWords = 12

// SearchWords splits a query into the finder's words: runs of letters and
// digits, lower-cased, each once, in the order typed. A single character is
// no word (the FTS floor, ftsQuery), so "c/5c5ba261" is one word and
// "deploy-pipeline", "deploy pipeline" and "pipeline deploy" are the same
// two. At most searchMaxWords are kept.
func SearchWords(q string) []string {
	fields := strings.FieldsFunc(q, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	words := make([]string, 0, min(len(fields), searchMaxWords))
	for _, f := range fields {
		if utf8.RuneCountInString(f) < 2 {
			continue
		}
		w := strings.ToLower(f)
		if slices.Contains(words, w) {
			continue
		}
		words = append(words, w)
		if len(words) == searchMaxWords {
			break
		}
	}
	return words
}

// NameHasWords reports whether every word is part of name, in any case: the
// name hit. No words is no hit.
func NameHasWords(name string, words []string) bool {
	if len(words) == 0 || name == "" {
		return false
	}
	name = strings.ToLower(name)
	for _, w := range words {
		if !strings.Contains(name, w) {
			return false
		}
	}
	return true
}

// nameQuality orders name hits, lower first: how many of the words are whole
// words of the name (all of them is best), then how much of the name the
// query leaves unsaid. "deploy" ranks deploy-limits ahead of
// keep-deploy-pipeline-out-of-retry, and both ahead of redeploy-notes.
func nameQuality(name string, words []string) (partial, extra int) {
	have := SearchWords(name)
	for _, w := range words {
		if !slices.Contains(have, w) {
			partial++
		}
	}
	return partial, max(len(have)-len(words), 0)
}

// wordsLikeSQL renders "every word is in one of columns" over trusted column
// names: one parenthesized OR per word, joined by AND, with its arguments.
func wordsLikeSQL(columns, words []string) (string, []any) {
	var (
		b    strings.Builder
		args []any
	)
	for i, w := range words {
		if i > 0 {
			b.WriteString(" AND ")
		}
		b.WriteString("(")
		for j, c := range columns {
			if j > 0 {
				b.WriteString(" OR ")
			}
			b.WriteString(c + ` LIKE ? ESCAPE '\'`)
			args = append(args, likeContains(w))
		}
		b.WriteString(")")
	}
	return b.String(), args
}

// SearchStarred is how a console search treats starred rows. Every value is
// applied inside the query, before its LIMIT.
type SearchStarred int

const (
	// StarredAny keeps each query's own order: the plain and *Since forms.
	StarredAny SearchStarred = iota
	// StarredFirst orders starred rows ahead of the rest, then the query's own
	// order: the console's relevance rule, applied before the cap.
	StarredFirst
	// StarredOnly keeps starred rows alone (the page's "Starred only").
	StarredOnly
)

// SearchFilter narrows and orders the console's search queries. The zero
// value is all time, every project, any star.
type SearchFilter struct {
	Since   time.Time // zero = all time; otherwise updated (a trial: created) at or after
	Starred SearchStarred
	// Projects keeps the rows of these projects alone (nil = every project):
	// the console's project chip. Like the window, it runs before the LIMIT.
	Projects []string
}

// projectsSQL renders f.Projects over a trusted project column: the predicate
// appended to WHERE, with its arguments.
func (f SearchFilter) projectsSQL(column string) (string, []any) {
	if len(f.Projects) == 0 {
		return "", nil
	}
	args := make([]any, len(f.Projects))
	for i, p := range f.Projects {
		args[i] = p
	}
	return ` AND ` + column + ` IN (` + placeholders(len(args)) + `)`, args
}

// starredSQL renders f.Starred over a trusted favorite column: the predicate
// StarredOnly appends to WHERE, and the leading ORDER BY key StarredFirst
// puts before the query's own order (with its trailing comma).
func starredSQL(column string, starred SearchStarred) (predicate, order string) {
	switch starred {
	case StarredOnly:
		return ` AND ` + column + ` = 1`, ""
	case StarredFirst:
		return "", column + ` DESC, `
	default:
		return "", ""
	}
}

// IdentifierMatchPriority returns the promoted tier for a match kind. A name
// hit (IdentifierMatchIdentifier) and the empty value share the last tier:
// callers stable-sort ordinary search results after every promoted match.
func IdentifierMatchPriority(kind IdentifierMatchKind) int {
	switch kind {
	case IdentifierMatchExactID:
		return 0
	case IdentifierMatchExactIdentifier:
		return 1
	case IdentifierMatchIDPrefix:
		return 2
	case IdentifierMatchIDSuffix:
		return 3
	default:
		return 4
	}
}

// IDIdentifierMatch classifies a query against an entity id. Full ids match
// case-insensitively. A partial match is accepted only for 8 to 25 characters
// of the ULID alphabet: the start of an id (searchIDPrefix), or its end, which
// is the short id the console prints on a row. The floor prevents a query such
// as "01" from flooding search with nearly every recently-created entity.
func IDIdentifierMatch(query, id string) IdentifierMatchKind {
	query = strings.TrimSpace(query)
	if query == "" || id == "" {
		return ""
	}
	if strings.EqualFold(query, id) {
		return IdentifierMatchExactID
	}
	upper := strings.ToUpper(id)
	if prefix, ok := searchIDPrefix(query); ok && strings.HasPrefix(upper, prefix) {
		return IdentifierMatchIDPrefix
	}
	if part, ok := taskIDPart(query); ok && strings.HasSuffix(upper, part) {
		return IdentifierMatchIDSuffix
	}
	return ""
}

// NaturalIdentifierMatch classifies a query against a human-facing identifier
// such as a memory name, note slug, project slug, plan slug or session name:
// the whole of it (a reference, promoted), or a name hit -- every word of the
// query is part of it, or, for a query with no word in it, the query as typed
// is.
func NaturalIdentifierMatch(query, identifier string) IdentifierMatchKind {
	query = strings.TrimSpace(query)
	if query == "" || identifier == "" {
		return ""
	}
	if strings.EqualFold(query, identifier) {
		return IdentifierMatchExactIdentifier
	}
	if words := SearchWords(query); len(words) > 0 {
		if NameHasWords(identifier, words) {
			return IdentifierMatchIdentifier
		}
		return ""
	}
	if strings.Contains(strings.ToLower(identifier), strings.ToLower(query)) {
		return IdentifierMatchIdentifier
	}
	return ""
}

// searchIDPrefix returns an upper-case, validated partial ULID. Full 26-byte
// ids are exact matches and therefore intentionally return ok=false here.
func searchIDPrefix(query string) (string, bool) {
	prefix := strings.ToUpper(strings.TrimSpace(query))
	if len(prefix) < minSearchIDPrefix || len(prefix) >= 26 {
		return "", false
	}
	if prefix[0] < '0' || prefix[0] > '7' {
		return "", false
	}
	const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	for _, r := range prefix {
		if !strings.ContainsRune(crockford, r) {
			return "", false
		}
	}
	return prefix, true
}

// idSearchSQL returns the ID predicate and relevance-order expression for a
// trusted column name: the whole id, then its start (searchIDPrefix), then its
// end (taskIDPart, the short id a row prints). Arguments are split because
// WHERE placeholders occur before ORDER BY placeholders in the final query.
func idSearchSQL(column, query string) (predicate string, predicateArgs []any, order string, orderArgs []any) {
	exact := column + ` COLLATE NOCASE = ?`
	predicate = exact
	predicateArgs = append(predicateArgs, query)
	order = `CASE WHEN ` + exact + ` THEN 0`
	orderArgs = append(orderArgs, query)
	if prefix, ok := searchIDPrefix(query); ok {
		prefixPattern := escapeLikePrefix(prefix) + "%"
		prefixExpr := column + ` COLLATE NOCASE LIKE ? ESCAPE '\'`
		predicate += ` OR ` + prefixExpr
		predicateArgs = append(predicateArgs, prefixPattern)
		order += ` WHEN ` + prefixExpr + ` THEN 1`
		orderArgs = append(orderArgs, prefixPattern)
	}
	if part, ok := taskIDPart(query); ok {
		suffixPattern := "%" + escapeLikePrefix(part)
		suffixExpr := column + ` COLLATE NOCASE LIKE ? ESCAPE '\'`
		predicate += ` OR ` + suffixExpr
		predicateArgs = append(predicateArgs, suffixPattern)
		order += ` WHEN ` + suffixExpr + ` THEN 2`
		orderArgs = append(orderArgs, suffixPattern)
	}
	order += ` ELSE 3 END`
	return predicate, predicateArgs, order, orderArgs
}

// KnowledgeIdentifierHit is a memory/note candidate matched through its stable
// id or natural identifier rather than through FTS or an embedding.
type KnowledgeIdentifierHit struct {
	ItemID  string
	Kind    string
	Match   IdentifierMatchKind
	Updated time.Time
	// Identifier is the memory's name or the note's slug.
	Identifier string
}

// KnowledgeScope narrows a console search's reads of memories and notes. The
// zero value is every kind, every project, all time.
type KnowledgeScope struct {
	Kinds    []string // item kinds (memory, note); empty = both
	Projects []string // nil = every project
	// MemKind keeps the memories of that frontmatter kind alone. A note has
	// no such kind, so it leaves the notes out, as the FTS leg's does.
	MemKind string
	Since   time.Time
}

// searchNameScan is how many name hits of one kind are read before they are
// ordered by how well the name fits (nameQuality): more than any page shows,
// so the best-fitting names are not lost behind newer ones.
const searchNameScan = 400

// SearchKnowledgeIdentifiersSince searches the index mirrors for memory names,
// note slugs, and memory/note ids. Identifier predicates, project scope,
// validity, the caller's peer_auth reach, and the time window all run before
// the limit so an exact match cannot be crowded out by unrelated FTS
// candidates.
func SearchKnowledgeIdentifiersSince(ctx context.Context, db *sql.DB, query string, kinds, projects []string, since time.Time, limit int) ([]KnowledgeIdentifierHit, error) {
	return SearchKnowledgeIdentifiersIn(ctx, db, query, KnowledgeScope{Kinds: kinds, Projects: projects, Since: since}, limit)
}

// SearchKnowledgeIdentifiersIn is SearchKnowledgeIdentifiersSince under a
// KnowledgeScope. The promoted matches come first (a whole id, a whole name or
// slug, the start of an id, the end of one), newest first within a tier; the
// name hits follow, best-fitting name first (nameQuality), then newest.
func SearchKnowledgeIdentifiersIn(ctx context.Context, db *sql.DB, query string, scope KnowledgeScope, limit int) ([]KnowledgeIdentifierHit, error) {
	limit = searchLimit(limit)
	wants := func(kind string) bool {
		return len(scope.Kinds) == 0 || slices.Contains(scope.Kinds, kind)
	}

	f := SearchFilter{Since: scope.Since}
	scan := max(limit, searchNameScan)
	var hits []KnowledgeIdentifierHit
	if wants("memory") {
		rows, err := searchKnowledgeIdentifierTable(ctx, db, knowledgeIdentifierTable{
			table: "memories_index", kind: "memory", identifier: "name",
			validity: "invalid_at IS NULL", memKind: scope.MemKind,
		}, query, scope.Projects, f, scan)
		if err != nil {
			return nil, fmt.Errorf("store.SearchKnowledgeIdentifiersSince: memories: %w", err)
		}
		hits = append(hits, rows...)
	}
	if wants("note") && scope.MemKind == "" {
		rows, err := searchKnowledgeIdentifierTable(ctx, db, knowledgeIdentifierTable{
			table: "notes_index", kind: "note", identifier: "slug",
		}, query, scope.Projects, f, scan)
		if err != nil {
			return nil, fmt.Errorf("store.SearchKnowledgeIdentifiersSince: notes: %w", err)
		}
		hits = append(hits, rows...)
	}

	sortKnowledgeIdentifierHits(hits, SearchWords(query))
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

// sortKnowledgeIdentifierHits orders hits as SearchKnowledgeIdentifiersIn
// documents.
func sortKnowledgeIdentifierHits(hits []KnowledgeIdentifierHit, words []string) {
	type fit struct{ partial, extra int }
	fits := make(map[string]fit, len(hits))
	for _, h := range hits {
		if !h.Match.Promoted() {
			partial, extra := nameQuality(h.Identifier, words)
			fits[h.ItemID] = fit{partial, extra}
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		pi := IdentifierMatchPriority(hits[i].Match)
		pj := IdentifierMatchPriority(hits[j].Match)
		if pi != pj {
			return pi < pj
		}
		if fi, fj := fits[hits[i].ItemID], fits[hits[j].ItemID]; fi != fj {
			if fi.partial != fj.partial {
				return fi.partial < fj.partial
			}
			return fi.extra < fj.extra
		}
		if !hits[i].Updated.Equal(hits[j].Updated) {
			return hits[i].Updated.After(hits[j].Updated)
		}
		return hits[i].ItemID < hits[j].ItemID
	})
}

type knowledgeIdentifierTable struct {
	table      string
	kind       string
	identifier string
	validity   string
	// memKind keeps one frontmatter kind (memories_index alone has the column).
	memKind string
	// exact keeps only the two exact lanes (the full id, the whole name): the
	// retired-memory lookup that runs on every search.
	exact bool
}

func searchKnowledgeIdentifierTable(ctx context.Context, db *sql.DB, table knowledgeIdentifierTable, query string, projects []string, f SearchFilter, limit int) ([]KnowledgeIdentifierHit, error) {
	prefixExpr, prefixPattern := "", ""
	if prefix, ok := searchIDPrefix(query); ok && !table.exact {
		prefixExpr = `id COLLATE NOCASE LIKE ? ESCAPE '\'`
		prefixPattern = escapeLikePrefix(prefix) + "%"
	}
	suffixExpr, suffixPattern := "", ""
	if part, ok := taskIDPart(query); ok && !table.exact {
		suffixExpr = `id COLLATE NOCASE LIKE ? ESCAPE '\'`
		suffixPattern = "%" + escapeLikePrefix(part)
	}

	// The name arm: the whole name (exact), or every word of the query in it;
	// a query with no word in it (punctuation) matches as typed.
	nameExpr, nameArgs := table.identifier+` LIKE ? ESCAPE '\'`, []any{likeContains(query)}
	switch words := SearchWords(query); {
	case table.exact:
		nameExpr, nameArgs = table.identifier+` = ? COLLATE NOCASE`, []any{query}
	case len(words) > 0:
		nameExpr, nameArgs = wordsLikeSQL([]string{table.identifier}, words)
		nameExpr = `(` + nameExpr + `) OR ` + table.identifier + ` = ? COLLATE NOCASE`
		nameArgs = append(nameArgs, query)
	}
	sqlStr := `SELECT id, ` + table.identifier + `, updated_at FROM ` + table.table + ` WHERE (` +
		`id COLLATE NOCASE = ? OR ` + nameExpr
	args := append([]any{query}, nameArgs...)
	if prefixExpr != "" {
		sqlStr += ` OR ` + prefixExpr
		args = append(args, prefixPattern)
	}
	if suffixExpr != "" {
		sqlStr += ` OR ` + suffixExpr
		args = append(args, suffixPattern)
	}
	sqlStr += `)`
	if table.validity != "" {
		sqlStr += ` AND ` + table.validity
	}
	if table.memKind != "" {
		sqlStr += ` AND kind = ?`
		args = append(args, table.memKind)
	}
	if len(projects) > 0 {
		sqlStr += ` AND project IN (` + placeholders(len(projects)) + `)`
		for _, project := range projects {
			args = append(args, project)
		}
	}
	// The caller's peer_auth reach, before the LIMIT like every other
	// predicate here, so a locked project's matches cannot take the depth (the
	// fts leg filters the same way, accessFilter).
	if clause, extra := accessFilter(ctx, "project"); clause != "" {
		sqlStr += clause
		args = append(args, extra...)
	}
	starredWhere, starredOrder := starredSQL("favorite", f.Starred)
	sqlStr += starredWhere
	sqlStr, args = addSearchSince(sqlStr, args, "updated_at", f.Since)
	sqlStr += ` ORDER BY ` + starredOrder + `CASE WHEN id COLLATE NOCASE = ? THEN 0 WHEN ` +
		table.identifier + ` COLLATE NOCASE = ? THEN 1`
	args = append(args, query, query)
	if prefixExpr != "" {
		sqlStr += ` WHEN ` + prefixExpr + ` THEN 2`
		args = append(args, prefixPattern)
	}
	if suffixExpr != "" {
		sqlStr += ` WHEN ` + suffixExpr + ` THEN 3`
		args = append(args, suffixPattern)
	}
	sqlStr += ` ELSE 4 END, updated_at DESC, id`
	// Each kind is independently bounded before the final cross-kind merge.
	// The shared final limit still decides the externally visible result set.
	sqlStr += ` LIMIT ?`
	args = append(args, limit)

	rows, err := db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []KnowledgeIdentifierHit
	for rows.Next() {
		var id, identifier, updated string
		if err := rows.Scan(&id, &identifier, &updated); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		at, err := core.ParseTime(updated)
		if err != nil {
			return nil, fmt.Errorf("updated_at: %w", err)
		}
		match := IDIdentifierMatch(query, id)
		if match == "" {
			match = NaturalIdentifierMatch(query, identifier)
		}
		if match == "" || (table.exact && match != IdentifierMatchExactID && match != IdentifierMatchExactIdentifier) {
			continue
		}
		out = append(out, KnowledgeIdentifierHit{ItemID: id, Kind: table.kind, Match: match, Updated: at, Identifier: identifier})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// likeContains builds the bound argument for a case-insensitive "contains"
// LIKE, with the needle's metacharacters escaped so it matches literally under
// `ESCAPE '\'`.
func likeContains(s string) string {
	return "%" + escapeLikePrefix(s) + "%"
}

// searchLimit floors an unset/negative limit at a sane page size.
func searchLimit(limit int) int {
	if limit <= 0 {
		return 20
	}
	return limit
}

// addSearchSince appends an inclusive timestamp predicate for a trusted column
// name. Callers pass only schema constants from this file; user input remains a
// bound argument.
func addSearchSince(sqlStr string, args []any, column string, since time.Time) (string, []any) {
	if since.IsZero() {
		return sqlStr, args
	}
	return sqlStr + " AND " + column + " >= ?", append(args, core.FormatTime(since.UTC()))
}

// workSearch names one work-record table for searchWorkIDs: every identifier
// in it is a schema constant of this file.
type workSearch struct {
	table string   // tasks | sessions | trials
	kind  string   // the rows' fts.kind
	title []string // the label columns: a row with every word here ranks first
	text  []string // every column a word may be in: the ones its FTS row holds
	stamp string   // the timestamp the window filters and the order ends on
}

var (
	workSearchTasks    = workSearch{table: "tasks", kind: core.ItemKindTask, title: []string{"title"}, text: []string{"title", "body"}, stamp: "updated_at"}
	workSearchSessions = workSearch{table: "sessions", kind: core.ItemKindSession, title: []string{"name"}, text: []string{"name", "findings"}, stamp: "updated_at"}
	workSearchTrials   = workSearch{table: "trials", kind: core.ItemKindTrial, title: []string{"title", "lab"}, text: []string{"title", "lab", "changes", "expected", "actual"}, stamp: "created_at"}
)

// searchWorkIDs returns the ids of w's rows that match q, best first: the
// finder's rule for the work record.
//
// A row matches a word when its FTS row holds it (stemmed, the index recall
// searches; each word goes through ftsQuery, which quotes it) or one of its
// text columns contains it. The second arm is the same per-word rule over the
// row itself: it finds a row the mirror never held (a session written whole,
// findings and all, by a seed or an import) and a word still being typed.
//
// The hits are the rows that hold every word, in any order, so "pipeline
// deploy" and "deploy pipeline" answer alike. When no row holds them all, the
// rows that hold some are the hits instead, so a query one word too long is
// not a dead end. A row is also a hit when q names its id: the whole id, its
// start, or its end (idSearchSQL).
//
// The order is: starred first (StarredFirst), an id match, the rows whose
// label holds every word, then the rows that match more of the words, newest
// first within each.
//
// A query with no word in it (punctuation) matches as typed, in the text
// columns; an empty one lists the filter's rows, newest first. f's window,
// project and starred rule run before the LIMIT.
func searchWorkIDs(ctx context.Context, db *sql.DB, w workSearch, q string, f SearchFilter, limit int) ([]string, error) {
	q = strings.TrimSpace(q)
	words := SearchWords(q)
	if len(words) > 1 {
		ids, err := searchWorkPass(ctx, db, w, q, words, len(words), f, limit)
		if err != nil || len(ids) > 0 {
			return ids, err
		}
	}
	return searchWorkPass(ctx, db, w, q, words, 1, f, limit)
}

// searchWorkPass is one query of searchWorkIDs: the rows that match at least
// atLeast of words (or q's id), in searchWorkIDs' order.
func searchWorkPass(ctx context.Context, db *sql.DB, w workSearch, q string, words []string, atLeast int, f SearchFilter, limit int) ([]string, error) {
	prefix := func(cols []string) []string {
		out := make([]string, len(cols))
		for i, c := range cols {
			out[i] = "t." + c
		}
		return out
	}

	var (
		matched, titled string
		selectArgs      []any
	)
	switch {
	case q == "":
		matched, titled = "1", "0"
	case len(words) == 0:
		var args []any
		matched, args = wordsLikeSQL(prefix(w.text), []string{q})
		selectArgs = append(selectArgs, args...)
		titled, args = wordsLikeSQL(prefix(w.title), []string{q})
		selectArgs = append(selectArgs, args...)
	default:
		parts := make([]string, 0, len(words))
		for _, word := range words {
			like, args := wordsLikeSQL(prefix(w.text), []string{word})
			parts = append(parts, `(t.id IN (SELECT item_id FROM fts WHERE fts MATCH ? AND kind = ?) OR `+like+`)`)
			selectArgs = append(selectArgs, ftsQuery(word), w.kind)
			selectArgs = append(selectArgs, args...)
		}
		matched = strings.Join(parts, " + ")
		var args []any
		titled, args = wordsLikeSQL(prefix(w.title), words)
		selectArgs = append(selectArgs, args...)
	}

	starredWhere, starredOrder := starredSQL("t.favorite", f.Starred)
	inner := `SELECT t.id AS id, t.favorite AS favorite, t.` + w.stamp + ` AS stamp, (` + matched + `) AS matched, (` + titled + `) AS titled
		FROM ` + w.table + ` t WHERE 1 = 1` + starredWhere
	args := selectArgs
	inner, args = addSearchSince(inner, args, "t."+w.stamp, f.Since)
	if clause, extra := f.projectsSQL("t.project_slug"); clause != "" {
		inner += clause
		args = append(args, extra...)
	}

	idPredicate, idArgs, idOrder, idOrderArgs := idSearchSQL("id", q)
	sqlStr := `SELECT id FROM (` + inner + `) WHERE matched >= ?`
	args = append(args, atLeast)
	if q != "" {
		sqlStr += ` OR ` + idPredicate
		args = append(args, idArgs...)
	}
	sqlStr += ` ORDER BY ` + strings.ReplaceAll(starredOrder, "t.favorite", "favorite")
	if q != "" {
		sqlStr += idOrder + `, `
		args = append(args, idOrderArgs...)
	}
	sqlStr += `titled DESC, matched DESC, stamp DESC, id DESC LIMIT ?`
	args = append(args, searchLimit(limit))

	rows, err := db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

// SearchTasks returns the tasks that match q (searchWorkIDs): per word, in
// the title or the body, best first. An id also matches -- whole, or its
// first or last 8 or more characters -- so pasting a task id from a log, or
// the short id a row prints, finds its task.
//
// The body is searched because that is where a task's acceptance criteria and
// its record of what was already tried live; recall reaches that text through
// FTS (store/index_work.go), and a console section that saw only titles would
// quietly find less than the agent-facing tool on the same query.
func SearchTasks(ctx context.Context, db *sql.DB, q string, limit int) ([]core.Task, error) {
	return searchTasks(ctx, db, q, SearchFilter{}, limit, "store.SearchTasks")
}

// SearchTasksSince is SearchTasks restricted to tasks updated at or after
// since. A zero since keeps the all-time behavior.
func SearchTasksSince(ctx context.Context, db *sql.DB, q string, since time.Time, limit int) ([]core.Task, error) {
	return searchTasks(ctx, db, q, SearchFilter{Since: since}, limit, "store.SearchTasksSince")
}

// SearchTasksFiltered is SearchTasks under a console filter: the window, the
// project and the starred rule run before the LIMIT.
func SearchTasksFiltered(ctx context.Context, db *sql.DB, q string, f SearchFilter, limit int) ([]core.Task, error) {
	return searchTasks(ctx, db, q, f, limit, "store.SearchTasksFiltered")
}

func searchTasks(ctx context.Context, db *sql.DB, q string, f SearchFilter, limit int, op string) ([]core.Task, error) {
	ids, err := searchWorkIDs(ctx, db, workSearchTasks, q, f, limit)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := db.QueryContext(ctx, `SELECT `+taskCols+` FROM tasks WHERE id IN (`+placeholders(len(ids))+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	tasks, err := scanTasksWithDeps(ctx, db, rows)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return inSearchOrder(ids, tasks, func(t core.Task) string { return t.ID }), nil
}

// inSearchOrder returns rows in the order of ids (searchWorkIDs' answer),
// leaving out an id whose row went between the two reads.
func inSearchOrder[T any](ids []string, rows []T, id func(T) string) []T {
	byID := make(map[string]T, len(rows))
	for _, r := range rows {
		byID[id(r)] = r
	}
	out := make([]T, 0, len(ids))
	for _, key := range ids {
		if r, ok := byID[key]; ok {
			out = append(out, r)
		}
	}
	return out
}

// SearchSessions returns the sessions that match q (searchWorkIDs): per word,
// in the name or the findings, best first. An id also matches, whole or by
// its first or last 8 or more characters.
//
// Findings are the whole reason a session is worth searching -- the handoff
// prose the next agent inherits -- and recall now reaches them; matching on the
// name alone would leave the console able to find only sessions whose generated
// handle happened to contain the query.
func SearchSessions(ctx context.Context, db *sql.DB, q string, limit int) ([]core.Session, error) {
	return searchSessions(ctx, db, q, SearchFilter{}, limit, "store.SearchSessions")
}

// SearchSessionsSince is SearchSessions restricted to sessions updated at or
// after since. A zero since keeps the all-time behavior.
func SearchSessionsSince(ctx context.Context, db *sql.DB, q string, since time.Time, limit int) ([]core.Session, error) {
	return searchSessions(ctx, db, q, SearchFilter{Since: since}, limit, "store.SearchSessionsSince")
}

// SearchSessionsFiltered is SearchSessions under a console filter: the window,
// the project and the starred rule run before the LIMIT.
func SearchSessionsFiltered(ctx context.Context, db *sql.DB, q string, f SearchFilter, limit int) ([]core.Session, error) {
	return searchSessions(ctx, db, q, f, limit, "store.SearchSessionsFiltered")
}

func searchSessions(ctx context.Context, db *sql.DB, q string, f SearchFilter, limit int, op string) ([]core.Session, error) {
	ids, err := searchWorkIDs(ctx, db, workSearchSessions, q, f, limit)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	byID, err := SessionsByIDs(ctx, db, ids)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	out := make([]core.Session, 0, len(ids))
	for _, id := range ids {
		if sess, ok := byID[id]; ok {
			out = append(out, sess)
		}
	}
	return out, nil
}

// SearchProjects returns the projects whose slug or display name holds every
// word of q, the project q names first, then alphabetically by slug (projects
// are few and stable, so a name order reads better than a recency one). A
// project has no FTS row, so the words match with LIKE.
func SearchProjects(ctx context.Context, db *sql.DB, q string, limit int) ([]core.Project, error) {
	return searchProjects(ctx, db, q, SearchFilter{}, limit, "store.SearchProjects")
}

// SearchProjectsSince is SearchProjects restricted to projects updated at or
// after since. A zero since keeps the all-time behavior.
func SearchProjectsSince(ctx context.Context, db *sql.DB, q string, since time.Time, limit int) ([]core.Project, error) {
	return searchProjects(ctx, db, q, SearchFilter{Since: since}, limit, "store.SearchProjectsSince")
}

// SearchProjectsFiltered is SearchProjects under a console filter: the window
// and the starred rule run before the LIMIT, and f.Projects keeps those
// projects alone.
func SearchProjectsFiltered(ctx context.Context, db *sql.DB, q string, f SearchFilter, limit int) ([]core.Project, error) {
	return searchProjects(ctx, db, q, f, limit, "store.SearchProjectsFiltered")
}

func searchProjects(ctx context.Context, db *sql.DB, q string, f SearchFilter, limit int, op string) ([]core.Project, error) {
	q = strings.TrimSpace(q)
	match, args := "1 = 1", []any(nil)
	if q != "" {
		words := SearchWords(q)
		if len(words) == 0 {
			words = []string{q}
		}
		match, args = wordsLikeSQL([]string{"slug", "name"}, words)
	}
	starredWhere, starredOrder := starredSQL("favorite", f.Starred)
	sqlStr := `SELECT ` + projectCols + ` FROM projects
		WHERE (` + match + `)` + starredWhere
	sqlStr, args = addSearchSince(sqlStr, args, "updated_at", f.Since)
	if clause, extra := f.projectsSQL("slug"); clause != "" {
		sqlStr += clause
		args = append(args, extra...)
	}
	sqlStr += ` ORDER BY ` + starredOrder + `CASE WHEN slug COLLATE NOCASE = ? THEN 0 ELSE 1 END, slug LIMIT ?`
	args = append(args, q)
	args = append(args, searchLimit(limit))
	rows, err := db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	var out []core.Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: scan: %w", op, err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}

// SearchTrials returns the trials that match q (searchWorkIDs): per word, in
// the title, the lab, or the expected-vs-actual prose, best first. An id also
// matches, whole or by its first or last 8 or more characters, so pasting a
// trial id from a log finds its trial.
//
// The prose fields are searched for the same reason recall indexes them: a lab's
// value to a later reader is what was tried and what happened, and neither is in
// the title.
func SearchTrials(ctx context.Context, db *sql.DB, q string, limit int) ([]core.Trial, error) {
	return searchTrials(ctx, db, q, SearchFilter{}, limit, "store.SearchTrials")
}

// SearchTrialsSince is SearchTrials restricted to trials created at or after
// since. A zero since keeps the all-time behavior.
func SearchTrialsSince(ctx context.Context, db *sql.DB, q string, since time.Time, limit int) ([]core.Trial, error) {
	return searchTrials(ctx, db, q, SearchFilter{Since: since}, limit, "store.SearchTrialsSince")
}

// SearchTrialsFiltered is SearchTrials under a console filter: the window (on
// a trial's creation time), the project and the starred rule run before the
// LIMIT.
func SearchTrialsFiltered(ctx context.Context, db *sql.DB, q string, f SearchFilter, limit int) ([]core.Trial, error) {
	return searchTrials(ctx, db, q, f, limit, "store.SearchTrialsFiltered")
}

func searchTrials(ctx context.Context, db *sql.DB, q string, f SearchFilter, limit int, op string) ([]core.Trial, error) {
	ids, err := searchWorkIDs(ctx, db, workSearchTrials, q, f, limit)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	byID, err := TrialsByIDs(ctx, db, ids)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	out := make([]core.Trial, 0, len(ids))
	for _, id := range ids {
		if tr, ok := byID[id]; ok {
			out = append(out, tr)
		}
	}
	return out, nil
}

// PlanSearchRow is one plan hit. A plan is a composition, not a table, so a row
// is identified by (Project, Slug); Title is the best label found -- a matching
// note's title, or the slug itself when only tasks carry it.
type PlanSearchRow struct {
	Slug    string
	Project string
	Title   string
	// Favorite is true when any of the plan's tagged notes is favorited. The
	// authoritative flag lives on the plan's primary note, but this query cannot
	// cheaply identify the primary; the two only disagree after deliberate
	// hand-editing of a secondary note's frontmatter.
	Favorite bool
	Updated  time.Time
	// Account is the restricted local account (peer_auth.restricted) that
	// wrote the plan, "" for the owner: the account of the note whose title
	// labels it, or -- a plan only tasks carry -- of its tasks when one
	// account wrote them all.
	Account string
}

// SearchPlans returns the plans whose slug and narrative-note title together
// hold every word of q: the plan q names first, then the plans whose slug
// holds every word, then the rest, newest-updated first within each. A plan is
// a composition with no FTS row of its own, so the words match with LIKE.
//
// Plans are bi-sourced (a note tagged plan:<slug>, and tasks carrying
// plan_slug), and either source alone can carry a match: a plan whose steps
// exist but whose note does not, or vice versa. Both are queried and merged
// deduped by (project, slug), keeping the newer Updated and preferring a note's
// title over the slug fallback -- the same merge the Plans screen does, done
// here so a search hit cannot disagree with the page it links to.
func SearchPlans(ctx context.Context, db *sql.DB, q string, limit int) ([]PlanSearchRow, error) {
	return searchPlans(ctx, db, q, SearchFilter{}, limit, "store.SearchPlans")
}

// SearchPlansSince is SearchPlans restricted to matching plan sources updated
// at or after since. Plans are merged before the bound is applied, so either a
// matching narrative or matching task can keep the composition in-window.
func SearchPlansSince(ctx context.Context, db *sql.DB, q string, since time.Time, limit int) ([]PlanSearchRow, error) {
	return searchPlans(ctx, db, q, SearchFilter{Since: since}, limit, "store.SearchPlansSince")
}

// SearchPlansFiltered is SearchPlans under a console filter. A plan is merged
// from its sources before any bound, so the window, the starred rule (a plan
// is starred when any of its tagged notes is, PlanSearchRow.Favorite) and the
// LIMIT all apply to the merged row; f.Projects narrows both sources.
func SearchPlansFiltered(ctx context.Context, db *sql.DB, q string, f SearchFilter, limit int) ([]PlanSearchRow, error) {
	return searchPlans(ctx, db, q, f, limit, "store.SearchPlansFiltered")
}

func searchPlans(ctx context.Context, db *sql.DB, q string, f SearchFilter, limit int, op string) ([]PlanSearchRow, error) {
	since := f.Since
	lim := searchLimit(limit)
	q = strings.TrimSpace(q)
	// The words every plan must hold; a query with no word in it (punctuation)
	// matches as typed, an empty one lists the filter's plans.
	words := SearchWords(q)
	if len(words) == 0 && q != "" {
		words = []string{q}
	}
	noteMatch, noteArgs := "1 = 1", []any(nil)
	taskMatch, taskArgs := "1 = 1", []any(nil)
	if len(words) > 0 {
		// The tag's own slug suffix, never its "plan:" prefix: the word "plan"
		// must not match every plan.
		noteMatch, noteArgs = wordsLikeSQL([]string{"n.title", "substr(je.value, 6)"}, words)
		taskMatch, taskArgs = wordsLikeSQL([]string{"plan_slug"}, words)
	}
	noteProjects, noteProjectArgs := f.projectsSQL("n.project")
	taskProjects, taskProjectArgs := f.projectsSQL("project_slug")

	// Notes: a plan:<slug> tag, matched on the note's title or on the tag's own
	// slug suffix. json_each is the tag-array reader NotesByTagPrefix uses.
	//
	// Both this query and the tasks one below are drained inside a closure whose
	// defer closes them, so the note rows are released before the task query
	// opens. sqlclosecheck only recognizes a defer in the same function scope as
	// the query and reports both as leaks; a plain defer would instead hold the
	// note rows open across the second query, which is the thing worth avoiding.
	//nolint:sqlclosecheck // closed by the closure's defer, see above
	noteRows, err := db.QueryContext(ctx, `
		SELECT je.value, n.project, n.title, n.favorite, n.updated_at, n.account
		FROM notes_index n, json_each(n.tags) je
		WHERE je.value LIKE 'plan:%' ESCAPE '\'
		  AND (`+noteMatch+`)`+noteProjects+`
		ORDER BY n.updated_at DESC, n.id DESC`,
		append(noteArgs, noteProjectArgs...)...)
	if err != nil {
		return nil, fmt.Errorf("%s: notes: %w", op, err)
	}
	byKey := make(map[string]*PlanSearchRow)
	var order []string
	upsert := func(project, slug, title string, favorite bool, updated time.Time, account string) {
		if slug == "" {
			return
		}
		key := project + "\x00" + slug
		row, ok := byKey[key]
		if !ok {
			byKey[key] = &PlanSearchRow{Slug: slug, Project: project, Title: title, Favorite: favorite, Updated: updated,
				Account: account}
			order = append(order, key)
			return
		}
		if updated.After(row.Updated) {
			row.Updated = updated
		}
		row.Favorite = row.Favorite || favorite
		// A note title is a real label; the task path can only offer the slug.
		// The writer is the labeling note's.
		if row.Title == row.Slug && title != "" && title != slug {
			row.Title, row.Account = title, account
		}
	}
	err = func() error {
		defer func() { _ = noteRows.Close() }()
		for noteRows.Next() {
			var tag, project, title, updated, account string
			var favorite bool
			if err := noteRows.Scan(&tag, &project, &title, &favorite, &updated, &account); err != nil {
				return fmt.Errorf("scan: %w", err)
			}
			u, err := core.ParseTime(updated)
			if err != nil {
				return fmt.Errorf("updated_at: %w", err)
			}
			slug := planSlugFromTag(tag)
			if title == "" {
				title = slug
			}
			upsert(project, slug, title, favorite, u, account)
		}
		return noteRows.Err()
	}()
	if err != nil {
		return nil, fmt.Errorf("%s: notes: %w", op, err)
	}

	// Tasks: the plan_slug column itself.
	//nolint:sqlclosecheck // closed by the closure's defer, as above
	taskRows, err := db.QueryContext(ctx, `
		SELECT plan_slug, project_slug, MAX(updated_at),
		       CASE WHEN COUNT(DISTINCT account) = 1 THEN MAX(account) ELSE '' END
		FROM tasks
		WHERE plan_slug != '' AND (`+taskMatch+`)`+taskProjects+`
		GROUP BY plan_slug, project_slug`, append(taskArgs, taskProjectArgs...)...)
	if err != nil {
		return nil, fmt.Errorf("%s: tasks: %w", op, err)
	}
	err = func() error {
		defer func() { _ = taskRows.Close() }()
		for taskRows.Next() {
			var slug, project, updated, account string
			if err := taskRows.Scan(&slug, &project, &updated, &account); err != nil {
				return fmt.Errorf("scan: %w", err)
			}
			u, err := core.ParseTime(updated)
			if err != nil {
				return fmt.Errorf("updated_at: %w", err)
			}
			upsert(project, slug, slug, false, u, account)
		}
		return taskRows.Err()
	}()
	if err != nil {
		return nil, fmt.Errorf("%s: tasks: %w", op, err)
	}

	out := make([]PlanSearchRow, 0, len(order))
	for _, key := range order {
		row := *byKey[key]
		if !since.IsZero() && row.Updated.Before(since) {
			continue
		}
		if f.Starred == StarredOnly && !row.Favorite {
			continue
		}
		out = append(out, row)
	}
	sortPlanSearchRows(out, q, f.Starred == StarredFirst)
	if len(out) > lim {
		out = out[:lim]
	}
	return out, nil
}

// sortPlanSearchRows puts the plan the query names first (its whole slug),
// then the plans whose slug holds every word, then the title-only matches,
// each newest-updated first with a deterministic project/slug tiebreak. This
// ordering runs before LIMIT so an exact slug cannot be crowded out by newer
// notes whose titles merely contain the same text. starredFirst puts starred
// plans ahead of all of that (StarredFirst).
func sortPlanSearchRows(rows []PlanSearchRow, query string, starredFirst bool) {
	tier := func(slug string) int {
		switch NaturalIdentifierMatch(query, slug) {
		case IdentifierMatchExactIdentifier:
			return 0
		case IdentifierMatchIdentifier:
			return 1
		default:
			return 2
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if starredFirst && a.Favorite != b.Favorite {
			return a.Favorite
		}
		if ti, tj := tier(a.Slug), tier(b.Slug); ti != tj {
			return ti < tj
		}
		if !a.Updated.Equal(b.Updated) {
			return a.Updated.After(b.Updated)
		}
		if a.Project != b.Project {
			return a.Project < b.Project
		}
		return a.Slug < b.Slug
	})
}

// planSlugFromTag strips the "plan:" prefix from a tag value. It duplicates
// nothing from internal/plans on purpose: store must not import a package that
// imports store.
func planSlugFromTag(tag string) string {
	const prefix = "plan:"
	if len(tag) <= len(prefix) || tag[:len(prefix)] != prefix {
		return ""
	}
	return tag[len(prefix):]
}

// StarredItem is one memory or note a console search ranks from a list of its
// own -- the starred items, or the ones a chip narrows to: what the lane needs
// to place it without loading the item.
type StarredItem struct {
	ID         string
	Kind       string // core.ItemKindMemory | core.ItemKindNote
	Identifier string // the memory's name, the note's slug
	Project    string
	Updated    time.Time
}

// StarredKnowledge lists the starred items of one knowledge kind that a search
// may rank: active memories (or notes), in projects (nil = every project),
// within the caller's peer_auth reach, updated at or after since (zero = all
// time). The owner stars a handful of items, so the list is the whole starred
// set, not a top-K: console search ranks it on its own, which is how a starred
// match can never be cut by a cap (retrieve.SearchInput.Starred).
func StarredKnowledge(ctx context.Context, db *sql.DB, kind string, projects []string, since time.Time) ([]StarredItem, error) {
	items, err := ListKnowledge(ctx, db, kind, KnowledgeListing{
		KnowledgeScope: KnowledgeScope{Projects: projects, Since: since}, Starred: StarredOnly,
	}, 0)
	if err != nil {
		return nil, fmt.Errorf("store.StarredKnowledge: %w", err)
	}
	return items, nil
}

// KnowledgeListing names the memories or notes a console search reads as a
// list instead of through the candidate legs: the starred ones, the ones that
// carry a tag, or a kind or a project on its own, with no words to rank by.
type KnowledgeListing struct {
	KnowledgeScope // Projects, MemKind, Since; Kinds is unused (the kind is the argument)
	// Tag keeps the items that carry the tag, in any case ("" = any).
	Tag string
	// Starred is the starred rule: StarredOnly keeps the starred items,
	// StarredFirst lists them first.
	Starred SearchStarred
	// Exclude are projects left out, beside the caller's peer_auth reach.
	Exclude []string
}

// searchTagScan bounds a listing that has no limit of its own: the items one
// tag or one star set holds are ranked whole, and no owner's are this many.
const searchTagScan = 2000

// ListKnowledge lists the items of one knowledge kind that l names: active
// memories (or notes), within the caller's peer_auth reach, newest first
// (starred first under StarredFirst). limit <= 0 lists up to searchTagScan.
// A MemKind leaves the notes out: a note has no such kind.
func ListKnowledge(ctx context.Context, db *sql.DB, kind string, l KnowledgeListing, limit int) ([]StarredItem, error) {
	var table, identifier, validity string
	switch kind {
	case core.ItemKindMemory:
		table, identifier, validity = "memories_index", "name", " AND invalid_at IS NULL"
	case core.ItemKindNote:
		table, identifier = "notes_index", "slug"
		if l.MemKind != "" {
			return nil, nil
		}
	default:
		return nil, fmt.Errorf("store.ListKnowledge: unknown kind %q", kind)
	}
	if limit <= 0 {
		limit = searchTagScan
	}
	starredWhere, starredOrder := starredSQL("favorite", l.Starred)
	sqlStr := `SELECT id, ` + identifier + `, project, updated_at FROM ` + table + ` WHERE 1 = 1` + validity + starredWhere
	var args []any
	if l.MemKind != "" {
		sqlStr += ` AND kind = ?`
		args = append(args, l.MemKind)
	}
	if l.Tag != "" {
		sqlStr += ` AND EXISTS (SELECT 1 FROM json_each(` + table + `.tags) WHERE value = ? COLLATE NOCASE)`
		args = append(args, l.Tag)
	}
	if len(l.Projects) > 0 {
		sqlStr += ` AND project IN (` + placeholders(len(l.Projects)) + `)`
		for _, p := range l.Projects {
			args = append(args, p)
		}
	}
	if len(l.Exclude) > 0 {
		sqlStr += ` AND project NOT IN (` + placeholders(len(l.Exclude)) + `)`
		for _, p := range l.Exclude {
			args = append(args, p)
		}
	}
	if clause, extra := accessFilter(ctx, "project"); clause != "" {
		sqlStr += clause
		args = append(args, extra...)
	}
	sqlStr, args = addSearchSince(sqlStr, args, "updated_at", l.Since)
	sqlStr += ` ORDER BY ` + starredOrder + `updated_at DESC, id LIMIT ?`
	args = append(args, limit)
	rows, err := db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, fmt.Errorf("store.ListKnowledge: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []StarredItem
	for rows.Next() {
		var it StarredItem
		var updated string
		if err := rows.Scan(&it.ID, &it.Identifier, &it.Project, &updated); err != nil {
			return nil, fmt.Errorf("store.ListKnowledge: scan: %w", err)
		}
		if it.Updated, err = core.ParseTime(updated); err != nil {
			return nil, fmt.Errorf("store.ListKnowledge: updated_at: %w", err)
		}
		it.Kind = kind
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.ListKnowledge: %w", err)
	}
	return out, nil
}

// RankKnowledgeIdentifiers classifies query against each listed item's id and
// identifier and orders the matches as SearchKnowledgeIdentifiersIn does: the
// identifier lane over a list the caller already holds.
func RankKnowledgeIdentifiers(query string, items []StarredItem) []KnowledgeIdentifierHit {
	var hits []KnowledgeIdentifierHit
	for _, it := range items {
		m := IDIdentifierMatch(query, it.ID)
		if m == "" {
			m = NaturalIdentifierMatch(query, it.Identifier)
		}
		if m != "" {
			hits = append(hits, KnowledgeIdentifierHit{ItemID: it.ID, Kind: it.Kind, Match: m, Updated: it.Updated, Identifier: it.Identifier})
		}
	}
	sortKnowledgeIdentifierHits(hits, SearchWords(query))
	return hits
}

// KnowledgeTagsNamed returns which of words are tags, in any case, of an
// active memory or a note the caller may read (exclude left out), lower-cased:
// the words a console search may offer as a tag chip.
func KnowledgeTagsNamed(ctx context.Context, db *sql.DB, words, exclude []string) ([]string, error) {
	if len(words) == 0 {
		return nil, nil
	}
	found := map[string]bool{}
	for _, t := range []struct{ table, validity string }{
		{"memories_index", " AND m.invalid_at IS NULL"}, {"notes_index", ""},
	} {
		sqlStr := `SELECT DISTINCT lower(je.value) FROM ` + t.table + ` m, json_each(m.tags) je
			WHERE lower(je.value) IN (` + placeholders(len(words)) + `)` + t.validity
		args := make([]any, 0, len(words)+len(exclude))
		for _, w := range words {
			args = append(args, strings.ToLower(w))
		}
		if len(exclude) > 0 {
			sqlStr += ` AND m.project NOT IN (` + placeholders(len(exclude)) + `)`
			for _, p := range exclude {
				args = append(args, p)
			}
		}
		if clause, extra := accessFilter(ctx, "m.project"); clause != "" {
			sqlStr += clause
			args = append(args, extra...)
		}
		if err := func() error {
			rows, err := db.QueryContext(ctx, sqlStr, args...)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var tag string
				if err := rows.Scan(&tag); err != nil {
					return fmt.Errorf("scan: %w", err)
				}
				found[tag] = true
			}
			return rows.Err()
		}(); err != nil {
			return nil, fmt.Errorf("store.KnowledgeTagsNamed: %w", err)
		}
	}
	var out []string
	for _, w := range words {
		if lw := strings.ToLower(w); found[lw] && !slices.Contains(out, lw) {
			out = append(out, lw)
		}
	}
	return out, nil
}

// FTSSearchSnippetsWithin is FTSSearchSnippets over the given items alone,
// best-first, with every match among them: the starred lane's lexical leg.
// The caller has already judged each id (validity, scope, window, reach), so
// the query adds nothing but the match.
func FTSSearchSnippetsWithin(ctx context.Context, db *sql.DB, query string, ids []string) ([]SnippetHit, error) {
	match := ftsQuery(query)
	if match == "" || len(ids) == 0 {
		return nil, nil
	}
	args := []any{SnippetStartMark, SnippetEndMark, snippetTokens, match}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := db.QueryContext(ctx, `SELECT item_id, kind, bm25(fts) AS rank,
		    snippet(fts, -1, ?, ?, ' ... ', ?)
		FROM fts WHERE fts MATCH ? AND item_id IN (`+placeholders(len(ids))+`)
		ORDER BY rank, item_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("store.FTSSearchSnippetsWithin: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var hits []SnippetHit
	for rows.Next() {
		var h SnippetHit
		var rank float64
		if err := rows.Scan(&h.ItemID, &h.Kind, &rank, &h.Snippet); err != nil {
			return nil, fmt.Errorf("store.FTSSearchSnippetsWithin: scan: %w", err)
		}
		h.Score = -rank
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.FTSSearchSnippetsWithin: %w", err)
	}
	return hits, nil
}

// EmbeddingsFor returns the stored vectors of model for the given items, by
// id; an item with no vector (or a corrupt one) is absent. The starred lane's
// semantic leg scores these few directly instead of scanning the corpus.
func EmbeddingsFor(ctx context.Context, db *sql.DB, model string, ids []string) (map[string][]float32, error) {
	out := make(map[string][]float32, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	args := []any{model}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := db.QueryContext(ctx, `SELECT item_id, vec FROM embeddings
		WHERE model = ? AND item_id IN (`+placeholders(len(ids))+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("store.EmbeddingsFor: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		var blob []byte
		if err := rows.Scan(&id, &blob); err != nil {
			return nil, fmt.Errorf("store.EmbeddingsFor: scan: %w", err)
		}
		if vec := DecodeVector(blob); len(vec) > 0 {
			out[id] = vec
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.EmbeddingsFor: %w", err)
	}
	return out, nil
}

// RetiredMemoryHit is a superseded or archived memory console Search found.
type RetiredMemoryHit struct {
	Memory core.Memory
	// Match is how the query named the memory (its full id, its whole name,
	// the start or the end of its id, or a name that holds every word, which
	// is no reference: IdentifierMatchKind.Promoted); "" for a text match.
	Match IdentifierMatchKind
	// Snippet is a text match's FTS snippet, sentinel-marked like
	// SnippetHit.Snippet: raw item text, to escape before marking up.
	Snippet string
}

// SearchRetiredMemories finds the inactive memories -- superseded or archived
// -- that console Search shows apart from live knowledge. Every other search
// and recall query drops them by design (FTSSearch); this one exists only for
// the console, so the agent-facing candidate queries never loosen.
//
// exactOnly is the lookup that runs on every search: a memory whose full id
// or whole name is the query, because a direct reference to a retired item
// should find it, with its status. Otherwise ("Include archived") it also
// matches the start or the end of an id, a name that holds every word, and the
// text through FTS. Identifier and name matches come first, then text matches
// best-first; f's window, project and starred rule run in each query, before
// its LIMIT, and the merged list is cut at limit. db is the request's handle:
// a locked project's memories are not on it, so they are absent here as
// everywhere else.
func SearchRetiredMemories(ctx context.Context, db *sql.DB, q string, f SearchFilter, exactOnly bool, limit int) ([]RetiredMemoryHit, error) {
	limit = searchLimit(limit)
	idHits, err := searchKnowledgeIdentifierTable(ctx, db, knowledgeIdentifierTable{
		table: "memories_index", kind: core.ItemKindMemory, identifier: "name",
		validity: "invalid_at IS NOT NULL", exact: exactOnly,
	}, q, f.Projects, f, limit)
	if err != nil {
		return nil, fmt.Errorf("store.SearchRetiredMemories: identifiers: %w", err)
	}
	ids := make([]string, 0, len(idHits))
	match := make(map[string]IdentifierMatchKind, len(idHits))
	for _, h := range idHits {
		ids = append(ids, h.ItemID)
		match[h.ItemID] = h.Match
	}
	snippets := map[string]string{}
	if !exactOnly {
		text, err := searchRetiredText(ctx, db, q, f, limit)
		if err != nil {
			return nil, err
		}
		for _, h := range text {
			if _, seen := match[h.ItemID]; seen {
				continue
			}
			ids = append(ids, h.ItemID)
			snippets[h.ItemID] = h.Snippet
		}
	}
	mems, err := MemoriesByIDs(ctx, db, ids)
	if err != nil {
		return nil, fmt.Errorf("store.SearchRetiredMemories: %w", err)
	}
	out := make([]RetiredMemoryHit, 0, len(ids))
	for _, id := range ids {
		m, ok := mems[id]
		if !ok || m.Active() {
			continue // reactivated, or gone, between the two reads
		}
		out = append(out, RetiredMemoryHit{Memory: m, Match: match[id], Snippet: snippets[id]})
	}
	// Each lane already put its starred rows first; the merge keeps that across
	// the two lanes.
	if f.Starred == StarredFirst {
		sort.SliceStable(out, func(i, j int) bool { return out[i].Memory.Favorite && !out[j].Memory.Favorite })
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// searchRetiredText is the FTS leg of SearchRetiredMemories: the shared fts
// table keeps a full row for an inactive memory, and the join to
// memories_index (on the request's handle, the filtered view) keeps the
// inactive ones the caller may read.
func searchRetiredText(ctx context.Context, db *sql.DB, q string, f SearchFilter, limit int) ([]SnippetHit, error) {
	match := ftsQuery(q)
	if match == "" {
		return nil, nil
	}
	starredWhere, starredOrder := starredSQL("mi.favorite", f.Starred)
	sqlStr := `SELECT fts.item_id, bm25(fts) AS rank, snippet(fts, -1, ?, ?, ' ... ', ?)
		FROM fts JOIN memories_index mi ON mi.id = fts.item_id
		WHERE fts MATCH ? AND fts.kind = 'memory' AND mi.invalid_at IS NOT NULL` + starredWhere
	args := []any{SnippetStartMark, SnippetEndMark, snippetTokens, match}
	sqlStr, args = addSearchSince(sqlStr, args, "mi.updated_at", f.Since)
	if clause, extra := f.projectsSQL("mi.project"); clause != "" {
		sqlStr += clause
		args = append(args, extra...)
	}
	sqlStr += ` ORDER BY ` + starredOrder + `rank, fts.item_id LIMIT ?`
	args = append(args, limit)
	rows, err := db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, fmt.Errorf("store.SearchRetiredMemories: text: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var hits []SnippetHit
	for rows.Next() {
		var h SnippetHit
		var rank float64
		if err := rows.Scan(&h.ItemID, &rank, &h.Snippet); err != nil {
			return nil, fmt.Errorf("store.SearchRetiredMemories: text: scan: %w", err)
		}
		h.Kind, h.Score = core.ItemKindMemory, -rank
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.SearchRetiredMemories: text: %w", err)
	}
	return hits, nil
}

// ftsReach renders, over the fts table itself, what a console read of it may
// see: the caller's peer_auth reach (accessFilter), the projects in exclude
// left out, and a project-less session row only for a caller that may read
// one. The fts table has no view to hide behind (view.go), so every direct
// read of it here adds this.
func ftsReach(ctx context.Context, exclude []string) (string, []any) {
	clause, args := accessFilter(ctx, "fts.project")
	if len(exclude) > 0 {
		clause += ` AND fts.project NOT IN (` + placeholders(len(exclude)) + `)`
		for _, p := range exclude {
			args = append(args, p)
		}
	}
	if !ReadsUnboundSessions(ctx, "") {
		clause += ` AND NOT (fts.kind = ? AND fts.project = '')`
		args = append(args, core.ItemKindSession)
	}
	return clause, args
}

// SearchWordItems returns the ids of kind's items whose FTS row holds word
// (one of SearchWords' words; anything else matches nothing): the text half
// of a list filter's per-word rule. The ids are for a membership test against
// rows the caller already read through its own handle, so the set itself is
// not narrowed to the caller's reach and must never be shown.
func SearchWordItems(ctx context.Context, db *sql.DB, kind, word string) (map[string]bool, error) {
	out := map[string]bool{}
	if words := SearchWords(word); len(words) != 1 || words[0] != strings.ToLower(word) {
		return out, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT item_id FROM fts WHERE fts MATCH ? AND kind = ?`,
		ftsQuery(strings.ToLower(word)), kind)
	if err != nil {
		return nil, fmt.Errorf("store.SearchWordItems: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store.SearchWordItems: scan: %w", err)
		}
		out[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.SearchWordItems: %w", err)
	}
	return out, nil
}

// SearchWordIndexed reports whether an indexed row the caller may read holds
// word: a word the corpus knows, as opposed to a typo. A retired memory's
// text does not count: no search but the archived one finds it.
func SearchWordIndexed(ctx context.Context, db *sql.DB, word string, exclude []string) (bool, error) {
	spelling, err := indexedSpelling(ctx, db, strings.ToLower(word), exclude)
	if err != nil {
		return false, fmt.Errorf("store.SearchWordIndexed: %w", err)
	}
	return spelling != "", nil
}

// indexedSpelling returns term as a row the caller may read spells it -- the
// first matched word of the best-matching row, lower-cased -- or "" when no
// such row holds it. The FTS vocabulary is stemmed ("deploi"), so this is how
// a term becomes a word a person would type ("deploy"), and what keeps a term
// only a locked project holds from being named.
func indexedSpelling(ctx context.Context, db *sql.DB, term string, exclude []string) (string, error) {
	words := SearchWords(term)
	if len(words) != 1 || words[0] != term {
		return "", nil
	}
	reach, reachArgs := ftsReach(ctx, exclude)
	args := append([]any{SnippetStartMark, SnippetEndMark, ftsQuery(term)}, reachArgs...)
	var snippet string
	err := db.QueryRowContext(ctx, `SELECT snippet(fts, -1, ?, ?, '', 4) FROM fts
		LEFT JOIN memories_index mi ON mi.id = fts.item_id
		WHERE fts MATCH ? AND (mi.id IS NULL OR mi.invalid_at IS NULL)`+reach+`
		ORDER BY bm25(fts), fts.item_id LIMIT 1`, args...).Scan(&snippet)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	_, rest, ok := strings.Cut(snippet, SnippetStartMark)
	if !ok {
		return "", nil
	}
	word, _, ok := strings.Cut(rest, SnippetEndMark)
	if !ok {
		return "", nil
	}
	if spelled := SearchWords(word); len(spelled) == 1 {
		return spelled[0], nil
	}
	return "", nil
}

// searchTermsTable is the FTS vocabulary (fts5vocab), a temp virtual table
// each connection makes on first use: one row per indexed term. It lives in
// the temp schema because it is a view of the index, not data: no migration,
// and a read-only handle can make it.
const searchTermsTable = `temp.seam_search_terms`

// suggestCandidates bounds how many near terms one word is checked against
// the readable rows for: each costs one FTS lookup.
const suggestCandidates = 12

// suggestBudget is the edit distance a suggestion may be from a word of n
// characters: none under 4 (a short word is near everything), 1 up to 5, 2
// beyond.
func suggestBudget(n int) int {
	switch {
	case n < 4:
		return 0
	case n <= 5:
		return 1
	default:
		return 2
	}
}

// SuggestSearchWords returns up to limit indexed words near word, nearest
// first: what a search that found nothing offers for a word no row holds. It
// is computed, with no model: the FTS vocabulary proposes the terms within
// the edit budget (suggestBudget, plus one for what stemming took off), and a
// term is offered only as a row the caller may read spells it
// (indexedSpelling), and only when that spelling is itself within the budget.
// exclude are projects left out beside the caller's peer_auth reach.
func SuggestSearchWords(ctx context.Context, db *sql.DB, word string, exclude []string, limit int) ([]string, error) {
	word = strings.ToLower(strings.TrimSpace(word))
	if words := SearchWords(word); len(words) != 1 || words[0] != word {
		return nil, nil
	}
	typed := []rune(word)
	budget := suggestBudget(len(typed))
	if budget == 0 || limit <= 0 {
		return nil, nil
	}
	// The vocabulary counts every row, a locked project's too: only a caller
	// that reads them all may let the counts order the candidates.
	reach, _ := accessFilter(ctx, "fts.project")
	terms, err := nearIndexedTerms(ctx, db, typed, budget+1, reach == "" && len(exclude) == 0)
	if err != nil {
		return nil, fmt.Errorf("store.SuggestSearchWords: %w", err)
	}
	type suggestion struct {
		word     string
		distance int
	}
	var found []suggestion
	seen := map[string]bool{word: true}
	for _, term := range terms {
		spelling, err := indexedSpelling(ctx, db, term, exclude)
		if err != nil {
			return nil, fmt.Errorf("store.SuggestSearchWords: %w", err)
		}
		if spelling == "" || seen[spelling] {
			continue
		}
		seen[spelling] = true
		if d := editDistance(typed, []rune(spelling), budget); d <= budget {
			found = append(found, suggestion{spelling, d})
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].distance < found[j].distance })
	out := make([]string, 0, min(limit, len(found)))
	for _, s := range found {
		if len(out) == limit {
			break
		}
		out = append(out, s.word)
	}
	return out, nil
}

// nearIndexedTerms returns the indexed terms within reach edits of typed,
// nearest first, then (with counts) the term more rows hold, at most
// suggestCandidates. It reads the whole vocabulary, on one connection that it
// gives back before it returns: the main pool has a single one.
func nearIndexedTerms(ctx context.Context, db *sql.DB, typed []rune, reach int, counts bool) ([]string, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, `CREATE VIRTUAL TABLE IF NOT EXISTS `+searchTermsTable+` USING fts5vocab('main', 'fts', 'row')`); err != nil {
		return nil, fmt.Errorf("vocabulary: %w", err)
	}
	rows, err := conn.QueryContext(ctx, `SELECT term, doc FROM `+searchTermsTable+` WHERE length(term) BETWEEN ? AND ?`,
		len(typed)-reach, len(typed)+reach)
	if err != nil {
		return nil, fmt.Errorf("vocabulary: %w", err)
	}
	defer func() { _ = rows.Close() }()
	type near struct {
		term     string
		distance int
		docs     int
	}
	var terms []near
	for rows.Next() {
		var n near
		if err := rows.Scan(&n.term, &n.docs); err != nil {
			return nil, fmt.Errorf("vocabulary: scan: %w", err)
		}
		if n.distance = editDistance(typed, []rune(n.term), reach); n.distance <= reach && n.distance > 0 {
			terms = append(terms, n)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("vocabulary: %w", err)
	}
	sort.Slice(terms, func(i, j int) bool {
		if terms[i].distance != terms[j].distance {
			return terms[i].distance < terms[j].distance
		}
		if counts && terms[i].docs != terms[j].docs {
			return terms[i].docs > terms[j].docs
		}
		return terms[i].term < terms[j].term
	})
	out := make([]string, 0, min(len(terms), suggestCandidates))
	for _, n := range terms {
		if len(out) == suggestCandidates {
			break
		}
		out = append(out, n.term)
	}
	return out, nil
}

// editDistance is the optimal string alignment distance between a and b: the
// fewest insertions, deletions, substitutions and swaps of two neighbors that
// turn one into the other. Past limit the answer is only "more than limit"
// (limit+1), which lets a far pair stop early.
func editDistance(a, b []rune, limit int) int {
	if d := len(a) - len(b); d > limit || -d > limit {
		return limit + 1
	}
	prev2 := make([]int, len(b)+1)
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		best := cur[0]
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				cur[j] = min(cur[j], prev2[j-2]+1)
			}
			best = min(best, cur[j])
		}
		if best > limit {
			return limit + 1
		}
		prev2, prev, cur = prev, cur, prev2
	}
	return min(prev[len(b)], limit+1)
}
