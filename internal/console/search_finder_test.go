package console

// One finder (plan:console-next S7): the review's failing queries, each on a
// fixture that shows it failing at the base, through the Search page, the
// palette's fast path and the Memories and Notes filters.
//
//	"deploy"           every name holding it came first, newest first, badged
//	"pipeline deploy"  lost the tasks, plans and sessions "deploy pipeline" found
//	"webhok"           a dead end
//	"gotcha"           no memory of that kind
//	"stripe replay"    nothing in the Memories filter, where the palette found it
//	a short task id    nothing

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// sfMemory inserts a memory of a kind, with tags, and its fts row.
func sfMemory(t *testing.T, db *sql.DB, id, kind, name, project, body, tagsJSON string, updated time.Time) {
	t.Helper()
	ctx := context.Background()
	stamp := core.FormatTime(updated.UTC())
	_, err := db.ExecContext(ctx, `
		INSERT INTO memories_index
		    (id, kind, name, description, project, file_path, tags, valid_from,
		     invalid_at, superseded_by, source_session, content_hash, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, '', 'h', ?, ?)`,
		id, kind, name, "about "+name, project, "memory/x/"+name+".md", tagsJSON, stamp, stamp, stamp)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `
		INSERT INTO fts (item_id, kind, project, title, name, description, body)
		VALUES (?, 'memory', ?, '', ?, ?, ?)`, id, project, name, "about "+name, body)
	require.NoError(t, err)
}

// sfTask creates a task through the queue's writer (so it has its FTS row).
func sfTask(t *testing.T, db *sql.DB, id, project, title, body, plan string, updated time.Time) {
	t.Helper()
	require.NoError(t, store.CreateTask(context.Background(), db, core.Task{
		ID: id, ProjectSlug: project, Title: title, Body: body, Status: core.TaskOpen, PlanSlug: plan,
		CreatedBy: "test", CreatedAt: updated, UpdatedAt: updated,
	}))
}

// sfSession creates a session with its findings and takes its FTS row away: a
// session a seed or an import created before CreateSession indexed it has none,
// and the finder still finds it.
func sfSession(t *testing.T, db *sql.DB, id, name, project, findings string, updated time.Time) {
	t.Helper()
	require.NoError(t, store.CreateSession(context.Background(), db, core.Session{
		ID: id, Name: name, ProjectSlug: project, Status: core.SessionCompleted, Findings: findings,
		CreatedAt: updated, UpdatedAt: updated,
	}))
	require.NoError(t, store.DeleteWorkFTS(context.Background(), db, id))
}

func sfSearch(t *testing.T, mux *http.ServeMux, q, extra string) searchData {
	t.Helper()
	var data searchData
	getJSON(t, mux, "/console/search?format=json&q="+url.QueryEscape(q)+extra, &data)
	return data
}

func sfGroupIDs(data searchData, kind string) []string {
	for _, g := range data.Groups {
		if g.Kind == kind {
			return sxIDs(g)
		}
	}
	return nil
}

// sfBoth runs check on the Search page's answer and on the palette's.
func sfBoth(t *testing.T, mux *http.ServeMux, q string, check func(t *testing.T, data searchData)) {
	t.Helper()
	for name, extra := range map[string]string{"search": "", "palette": "&fast=1"} {
		t.Run(name, func(t *testing.T) { check(t, sfSearch(t, mux, q, extra)) })
	}
}

// "deploy": at the base every memory whose name holds the word came first,
// newest first, each badged "Identifier match", under "Best matches first".
// The order is now said by the Sort menu alone.
func TestFinderSearch_NameHitsWearNoBadgeAndRankByRelevance(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC()
	about := "deploy deploy deploy: how a deploy runs, what a deploy checks, when a deploy stops"
	sfMemory(t, db, "01NBBURIED", "gotcha", "cookie-drops-after-redeploy", "seam", "the session cookie is lost", `[]`, now)
	sfMemory(t, db, "01NBTEXT", "runbook", "release-checklist", "seam", about, `[]`, now.Add(-48*time.Hour))
	sfMemory(t, db, "01NBBOTH", "runbook", "deploy-limits", "seam", "the deploy has limits", `[]`, now.Add(-72*time.Hour))
	seedSearchNote(t, db, "01NBNOTE", "deploy-notes", "Deploy notes", "d", "seam", "how we deploy", now)
	sfTask(t, db, "01NBTASK", "seam", "Deploy the docs", "", "deploy-docs", now)

	sfBoth(t, mux, "deploy", func(t *testing.T, data searchData) {
		require.Equal(t, []string{"01NBBOTH", "01NBTEXT", "01NBBURIED"}, sfGroupIDs(data, "memories"),
			"the name with the text, then the text, then the name that only buries the word: not newest first")
		for _, g := range data.Groups {
			for _, row := range g.Rows {
				require.Empty(t, row.MatchKind, "%s %s: a name that holds the word is no identifier match", g.Kind, row.ID)
				require.Empty(t, row.MatchedID)
			}
		}
		require.Equal(t, "memories", data.Groups[0].Kind, "no group is lifted by a name hit")
	})
	page := getHTMLBody(t, mux, "/console/search?q=deploy")
	require.NotContains(t, page, "search-identifier-match")
	require.NotContains(t, page, "Identifier match")
	require.Contains(t, page, `<summary class="menu-btn" aria-label="Sort: Relevance">`, "the order is said once, by the control that changes it")
	require.NotContains(t, page, "Best matches first")

	// A reference still is one: the whole name, badged and first.
	data := sfSearch(t, mux, "release-checklist", "")
	row := sxGroup(t, data, "memories").Rows[0]
	require.Equal(t, "01NBTEXT", row.ID)
	require.Equal(t, store.IdentifierMatchExactIdentifier, row.MatchKind)
	page = getHTMLBody(t, mux, "/console/search?q=release-checklist")
	require.Contains(t, page, "Exact identifier")
	// The same for a plan's slug, and a slug that merely holds the word is not.
	data = sfSearch(t, mux, "deploy-docs", "&scope=plans")
	require.Equal(t, store.IdentifierMatchExactIdentifier, sxGroup(t, data, "plans").Rows[0].MatchKind)
	data = sfSearch(t, mux, "docs", "&scope=plans")
	require.Empty(t, sxGroup(t, data, "plans").Rows[0].MatchKind)
}

// "pipeline deploy": at the base the tasks, plans and sessions matched the
// phrase as typed, so turning the words lost every one of them.
func TestFinderSearch_WordOrderDoesNotMatter(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC().Truncate(time.Second)
	sfTask(t, db, "01WOTITLE", "seam", "Remove the old deploy pipeline", "", "", now.Add(-3*time.Hour))
	sfTask(t, db, "01WOBODY", "seam", "Clean up", "the deploy pipeline still writes the old state file", "", now.Add(-2*time.Hour))
	sfTask(t, db, "01WOONE", "seam", "Deploy checklist", "", "", now.Add(-time.Hour))
	sfTask(t, db, "01WOSTEP", "seam", "a step", "", "deploy-pipeline-cleanup", now)
	seedSearchNote(t, db, "01WONOTE", "plan-v2", "Plan: platform deploy pipeline v2", "d", "seam", "the narrative", now)
	_, err := db.ExecContext(context.Background(), `UPDATE notes_index SET tags = '["plan:platform-v2"]' WHERE id = '01WONOTE'`)
	require.NoError(t, err)
	sfSession(t, db, "01WOSESS", "cc/aaaa1111", "seam", "Measured the deploy pipeline: nothing to change yet.", now)

	for _, extra := range []string{"", "&fast=1"} {
		typed := sfSearch(t, mux, "deploy pipeline", extra)
		turned := sfSearch(t, mux, "pipeline deploy", extra)
		for _, kind := range []string{"tasks", "plans", "sessions"} {
			require.NotEmpty(t, sfGroupIDs(typed, kind), kind)
			require.Equal(t, sfGroupIDs(typed, kind), sfGroupIDs(turned, kind), "%s: word order changed the answer", kind)
		}
		require.Equal(t, []string{"01WOTITLE", "01WOSTEP", "01WOBODY"}, sfGroupIDs(turned, "tasks"),
			"both words in the title, then both elsewhere, newest first: a step of the plan named for them, then the body. The task with one word is no hit")
		require.ElementsMatch(t, []string{"deploy-pipeline-cleanup", "platform-v2"}, sfGroupIDs(turned, "plans"))
		require.Equal(t, []string{"01WOSESS"}, sfGroupIDs(turned, "sessions"))
		require.Equal(t, typed.Total, turned.Total)
	}
}

// "webhok": at the base "Nothing matches" and nothing else, in Search and in
// the palette. The nearest indexed word is offered, and only when searching it
// finds something.
func TestFinderSearch_TypoOffersTheNearestIndexedWord(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC()
	sfMemory(t, db, "01TYMEM", "gotcha", "stripe-webhook-replay-window", "seam", "every webhook is retried twice", `[]`, now)
	sfTask(t, db, "01TYTASK", "seam", "Rotate the deploy token", "", "", now)

	sfBoth(t, mux, "webhok", func(t *testing.T, data searchData) {
		require.Zero(t, data.Total)
		require.Len(t, data.Suggestions, 1)
		require.Equal(t, "webhook", data.Suggestions[0].Query)
		var next searchData
		getJSON(t, mux, data.Suggestions[0].Href+"&format=json", &next)
		require.Positive(t, next.Total, "a suggestion is never a second dead end")
		require.Equal(t, []string{"01TYMEM"}, sfGroupIDs(next, "memories"))
	})
	page := getHTMLBody(t, mux, "/console/search?q=webhok")
	require.Contains(t, page, "Nothing matches")
	require.Contains(t, page, `Did you mean <a href="/console/search?scope=all&amp;w=all&amp;sort=relevance&amp;q=webhook">webhook</a>?`)

	// The rest of the query stays as typed, and the scope carries.
	data := sfSearch(t, mux, "Stripe-webhok", "&scope=memories")
	require.Positive(t, data.Total, "one known word still finds its rows: no suggestion is owed")
	require.Empty(t, data.Suggestions)
	data = sfSearch(t, mux, "depoy tokne", "&scope=tasks")
	require.Zero(t, data.Total)
	require.Len(t, data.Suggestions, 1, "several unknown words make one suggestion")
	require.Equal(t, "deploy token", data.Suggestions[0].Query)
	require.Contains(t, data.Suggestions[0].Href, "scope=tasks")

	// Where the corrected words find nothing either, nothing is offered: the
	// word is in a memory, and this search reads projects alone.
	data = sfSearch(t, mux, "webhok", "&scope=projects")
	require.Zero(t, data.Total)
	require.Empty(t, data.Suggestions)
	// A word with nothing near it stays a plain dead end.
	data = sfSearch(t, mux, "zzzzqqqq", "")
	require.Empty(t, data.Suggestions)
	require.NotContains(t, getHTMLBody(t, mux, "/console/search?q=zzzzqqqq"), "Did you mean")
}

// "gotcha": at the base a kind word found no memory of that kind (0 of 349 on
// the review fixture), though the Memories filter matched kinds. Alone in the
// box it now lists them, as a chip the owner can take off.
func TestFinderSearch_KindWordListsTheKind(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC()
	sfMemory(t, db, "01KWG1", "gotcha", "dedupe-window", "seam", "replays inside the window", `[]`, now.Add(-time.Hour))
	sfMemory(t, db, "01KWG2", "gotcha", "boot-race", "seam", "the daemon races its health check", `[]`, now)
	sfMemory(t, db, "01KWRUN", "runbook", "restore-runbook", "seam", "a gotcha: restore before you rotate", `[]`, now)
	sfSession(t, db, "01KWSESS", "cc/kw", "seam", "Wrote down the gotcha about boot order.", now)

	sfBoth(t, mux, "gotcha", func(t *testing.T, data searchData) {
		require.Equal(t, []string{"01KWG2", "01KWG1"}, sfGroupIDs(data, "memories"), "the memories of the kind, newest first")
		require.Equal(t, []string{"01KWSESS"}, sfGroupIDs(data, "sessions"), "every other kind still searches the word")
		require.Len(t, data.Filters, 1)
		require.Equal(t, searchFilter{Type: "kind", Value: "gotcha", Label: "Kind: gotcha",
			Href: "/console/search?scope=all&w=all&sort=relevance&q=%22gotcha%22"}, searchFilter{
			Type: data.Filters[0].Type, Value: data.Filters[0].Value, Label: data.Filters[0].Label, Href: data.Filters[0].Href})
		for _, row := range sxGroup(t, data, "memories").Rows {
			require.True(t, row.Listed, "a listed row matched no words")
			require.False(t, row.Lexical)
		}
		// The chip's link searches the word as a word: the answer changes.
		var plain searchData
		getJSON(t, mux, data.Filters[0].Href+"&format=json", &plain)
		require.Empty(t, plain.Filters)
		require.Equal(t, []string{"01KWRUN"}, sfGroupIDs(plain, "memories"), "the memory that says the word")
	})
	// The plural reads the same, and the scope still narrows.
	require.Equal(t, []string{"01KWG2", "01KWG1"}, sfGroupIDs(sfSearch(t, mux, "Gotchas", "&scope=memories"), "memories"))
	// Outside the memories the word is only a word.
	data := sfSearch(t, mux, "gotcha", "&scope=sessions")
	require.Empty(t, data.Filters)

	page := getHTMLBody(t, mux, "/console/search?q=gotcha")
	require.Contains(t, page, `data-search-filter="kind"`)
	require.Contains(t, page, "Kind: gotcha")
	require.Contains(t, page, `title="Search for the word gotcha instead"`)

	// A kind with no memory of it steps back: the word is searched as a word.
	sfMemory(t, db, "01KWTEXT", "runbook", "what-was-refuted", "seam", "the claim was refuted in March", `[]`, now)
	data = sfSearch(t, mux, "refuted", "")
	require.Empty(t, data.Filters, "a filter that would show nothing is not applied")
	require.Equal(t, []string{"01KWTEXT"}, sfGroupIDs(data, "memories"))
}

// A project's slug alone in the box lists the project; the operators narrow
// on purpose; and in a longer query a bare word stays a word, with the filter
// it could be offered as a chip.
func TestFinderSearch_ProjectWordOperatorsAndOffers(t *testing.T) {
	db, mux := newConsole(t)
	ctx := context.Background()
	now := time.Now().UTC()
	for _, slug := range []string{"example-ops", "example-web"} {
		_, err := store.EnsureProject(ctx, db, slug, strings.ToUpper(slug[len("example-"):])+" team")
		require.NoError(t, err)
	}
	sfMemory(t, db, "01POOPS1", "gotcha", "replay-window", "example-ops", "stripe replays inside the window", `["payments"]`, now)
	sfMemory(t, db, "01POOPS2", "decision", "pricing-rounding", "example-ops", "pricing rounds half up", `[]`, now.Add(-time.Hour))
	sfMemory(t, db, "01POWEB1", "gotcha", "stripe-redirect", "example-web", "stripe redirects twice; mentions example-ops once", `[]`, now)
	sfMemory(t, db, "01POWEB2", "runbook", "pricing-page", "example-web", "how the pricing decision reaches the page", `["Payments"]`, now)
	sfTask(t, db, "01POTASK", "example-ops", "Rotate keys", "", "", now)

	sfBoth(t, mux, "example-ops", func(t *testing.T, data searchData) {
		require.Len(t, data.Filters, 1)
		require.Equal(t, "project", data.Filters[0].Type)
		require.Equal(t, []string{"01POOPS1", "01POOPS2"}, sfGroupIDs(data, "memories"), "the project's memories, not the one that mentions it")
		require.Equal(t, []string{"01POTASK"}, sfGroupIDs(data, "tasks"))
		require.Equal(t, []string{"example-ops"}, sfGroupIDs(data, "projects"))
		require.Equal(t, "projects", data.Groups[0].Kind, "the project itself leads")
	})
	var plain searchData
	getJSON(t, mux, sfSearch(t, mux, "example-ops", "").Filters[0].Href+"&format=json", &plain)
	require.Equal(t, []string{"01POWEB1"}, sfGroupIDs(plain, "memories"), "without the chip: the memory that says the word")

	for _, tc := range []struct {
		q    string
		want []string
	}{
		{"kind:gotcha stripe", []string{"01POOPS1", "01POWEB1"}},
		{"stripe Kind:Gotcha project:example-web", []string{"01POWEB1"}},
		{"tag:payments", []string{"01POOPS1", "01POWEB2"}},
		{"tag:payments pricing", []string{"01POWEB2"}},
		{"project:example-ops pricing", []string{"01POOPS2"}},
		{"kind:decision", []string{"01POOPS2"}},
	} {
		data := sfSearch(t, mux, tc.q, "&scope=memories")
		require.ElementsMatch(t, tc.want, sfGroupIDs(data, "memories"), tc.q)
		require.NotEmpty(t, data.Filters, tc.q)
		for _, f := range data.Filters {
			var without searchData
			getJSON(t, mux, f.Href+"&format=json", &without)
			require.NotEqual(t, tc.q, without.Query, "%s: the chip's link takes the filter off", tc.q)
			require.Less(t, len(without.Filters), len(data.Filters), tc.q)
		}
	}
	// An operator that names nothing readable is text, never an error.
	data := sfSearch(t, mux, "kind:bogus project:nowhere tag:none", "")
	require.Empty(t, data.Filters)

	// A longer query: nothing is guessed, the filters are offered (page only).
	data = sfSearch(t, mux, "pricing decision", "")
	require.Empty(t, data.Filters)
	require.ElementsMatch(t, []string{"01POOPS2", "01POWEB2"}, sfGroupIDs(data, "memories"), "both memories that say the words")
	require.Len(t, data.Offers, 1)
	require.Equal(t, "kind", data.Offers[0].Type)
	require.Equal(t, "/console/search?scope=all&w=all&sort=relevance&q=pricing%20kind%3Adecision", data.Offers[0].Href)
	var narrowed searchData
	getJSON(t, mux, data.Offers[0].Href+"&format=json", &narrowed)
	require.Equal(t, []string{"01POOPS2"}, sfGroupIDs(narrowed, "memories"))
	require.Empty(t, sfSearch(t, mux, "pricing decision", "&fast=1").Offers, "the palette offers none")
	data = sfSearch(t, mux, "payments", "")
	require.Len(t, data.Offers, 1, "a tag is offered, never assumed")
	require.Equal(t, "tag", data.Offers[0].Type)
	data = sfSearch(t, mux, "stripe example-web payments", "")
	types := []string{}
	for _, o := range data.Offers {
		types = append(types, o.Type)
	}
	require.Equal(t, []string{"project", "tag"}, types)

	page := getHTMLBody(t, mux, "/console/search?q=pricing+decision")
	require.Contains(t, page, `data-search-offer="kind"`)
	// A quoted word is never read as a filter.
	data = sfSearch(t, mux, `"example-ops"`, "")
	require.Empty(t, data.Filters)
}

// "stripe replay": at the base the Memories filter found nothing, where the
// palette found the memory. The list filters now read the same words.
func TestFinderLists_TheSameWordsFindTheSameItems(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC()
	sfMemory(t, db, "01LFTARGET", "gotcha", "stripe-webhook-replay-window", "example-ops", "events older than five minutes are refused", `["payments"]`, now)
	sfMemory(t, db, "01LFOTHER", "runbook", "stripe-refunds", "example-ops", "how a refund is issued", `[]`, now)
	sfMemory(t, db, "01LFBODY", "decision", "dedupe-store", "example-site", "we keep a replay ledger for stripe events", `[]`, now)
	seedSearchNote(t, db, "01LFNOTE", "replay-measurements", "Replay window measurements", "d", "example-ops", "stripe sends late events", now)
	seedSearchNote(t, db, "01LFNOTE2", "other", "Other note", "d", "example-ops", "nothing here", now)

	palette := sfSearch(t, mux, "stripe replay", "&fast=1")
	require.Contains(t, sfGroupIDs(palette, "memories"), "01LFTARGET")

	memories := func(q string) (int, string) {
		var data memoriesData
		getJSON(t, mux, "/console/memories?format=json&q="+url.QueryEscape(q), &data)
		raw, err := json.Marshal(data)
		require.NoError(t, err)
		return data.ActiveCount, string(raw)
	}
	for _, q := range []string{"stripe replay", "replay stripe", "Stripe-Replay", "replay-window stripe"} {
		n, body := memories(q)
		require.Contains(t, body, "01LFTARGET", q)
		require.NotContains(t, body, "01LFOTHER", "%s: every word, not any", q)
		if q == "replay-window stripe" {
			require.Equal(t, 1, n, q)
			continue
		}
		require.Equal(t, 2, n, "%s: the name that holds both, and the body that says both", q)
		require.Contains(t, body, "01LFBODY", q)
	}
	// What the filter always matched still matches, word by word: a kind, a
	// tag, a project, a part of a name.
	for q, want := range map[string]string{"gotcha": "01LFTARGET", "payments stripe": "01LFTARGET", "example-site": "01LFBODY", "refu": "01LFOTHER"} {
		n, body := memories(q)
		require.Equal(t, 1, n, q)
		require.Contains(t, body, want, q)
	}
	n, _ := memories("stripe nothing-like-it")
	require.Zero(t, n)

	var notes notesData
	getJSON(t, mux, "/console/notes?format=json&q="+url.QueryEscape("stripe replay"), &notes)
	require.Equal(t, 1, notes.Count, "the title holds one word, the body the other")
	getJSON(t, mux, "/console/notes?format=json&q="+url.QueryEscape("window replay"), &notes)
	require.Equal(t, 1, notes.Count)
	page := getHTMLBody(t, mux, "/console/library?q=stripe+replay&type=memories")
	require.Contains(t, page, "stripe-webhook-replay-window")
}

// A short task id: the 8 characters every task row prints. At the base only
// the full id found the task from Search or the palette.
func TestFinderSearch_ShortTaskID(t *testing.T) {
	db, mux := newConsole(t)
	const id = "01M3612N5RWK1NAWCANA13HH8A"
	sfTask(t, db, id, "seam", "Remove the old state file", "", "", time.Now().UTC())
	sfTask(t, db, "01M3612N5RWK1NAWCANA13HH9B", "seam", "Another task", "", "", time.Now().UTC())
	// The form a task row prints at the base (render.go's shortID): the last
	// 8 characters. Written out here, so the test measures the finder and not
	// whatever a row prints after another change.
	short := id[len(id)-8:]

	for _, q := range []string{short, strings.ToLower(short)} {
		sfBoth(t, mux, q, func(t *testing.T, data searchData) {
			require.Equal(t, 1, data.Total)
			row := sxGroup(t, data, "tasks").Rows[0]
			require.Equal(t, id, row.ID)
			require.Equal(t, store.IdentifierMatchIDSuffix, row.MatchKind)
			require.Equal(t, id, row.MatchedID)
		})
	}
	page := getHTMLBody(t, mux, "/console/search?q="+short)
	require.Contains(t, page, "Short ID")
	require.Contains(t, page, "/console/tasks/"+id)
	require.Zero(t, sfSearch(t, mux, id[len(id)-7:], "").Total, "fewer than 8 characters are no id")
}

// With no embedder every match is by keyword. At the base every row said so
// ("Text match · Keyword"); the page now says it once, under the box.
func TestFinderSearch_KeywordOnlyIsSaidOnce(t *testing.T) {
	db, mux := newConsole(t)
	seedSearchMemory(t, db, "01KOA", "boot-race", "daemon health", "seam", "chroma body")
	seedSearchMemory(t, db, "01KOB", "boot-order", "daemon order", "seam", "chroma again")
	seedSearchTask(t, db, "01KOTASK", "seam", "fix the chroma boot", "")

	page := getHTMLBody(t, mux, "/console/search?q=chroma")
	require.Equal(t, 1, strings.Count(page, "Keyword search only"))
	require.Contains(t, page, "Matching by meaning needs an embeddings key.")
	require.NotContains(t, page, "Text match")
	require.NotContains(t, page, "search-text-match")
	require.NotContains(t, page, `class="search-match"`, "a row with nothing to say has no match column")
	require.Equal(t, 1, strings.Count(getHTMLBody(t, mux, "/console/search"), "Keyword search only"), "before any query too")
	data := sfSearch(t, mux, "chroma", "")
	require.True(t, data.KeywordOnly)
	require.True(t, sxGroup(t, data, "memories").Rows[0].Lexical, "the JSON row is unchanged")

	// With the semantic leg on nothing is said, and a keyword hit keeps its badge.
	sdb, smux := newSemanticConsole(t, []float32{1, 0, 0})
	seedSearchMemory(t, sdb, "01KOC", "boot-race", "daemon health", "seam", "chroma body")
	page = getHTMLBody(t, smux, "/console/search?q=chroma")
	require.NotContains(t, page, "Keyword search only")
	require.Contains(t, page, "Text match")
	require.False(t, sfSearch(t, smux, "chroma", "").KeywordOnly)
}

// A session result at the base was a hex name and "completed". It now shows
// the line of its findings that holds the words, marked, and keeps its status.
func TestFinderSearch_SessionRowShowsTheLineThatMatched(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC()
	findings := "## Done\n- Rewrote the importer.\n- Measured the deploy <b>pipeline</b>: nothing to change yet.\n- Filed two follow-ups."
	sfSession(t, db, "01SLSESS", "cc/5c5ba261", "seam", findings, now)
	sfSession(t, db, "01SLNAME", "cc/pipeline-run", "seam", "", now.Add(-time.Hour))

	sfBoth(t, mux, "pipeline deploy", func(t *testing.T, data searchData) {
		row := sxGroup(t, data, "sessions").Rows[0]
		require.Equal(t, "01SLSESS", row.ID)
		require.Equal(t, `Measured the <mark>deploy</mark> &lt;b&gt;<mark>pipeline</mark>&lt;/b&gt;: nothing to change yet.`,
			string(row.SnippetHTML), "the one line, its words marked, the item's own markup inert")
		require.Equal(t, "completed", row.Description, "the status stays in the answer")
	})
	data := sfSearch(t, mux, "pipeline", "")
	rows := sxGroup(t, data, "sessions").Rows
	require.Len(t, rows, 2)
	require.Equal(t, "01SLNAME", rows[0].ID, "the name that holds the word leads")
	require.Empty(t, rows[0].SnippetHTML, "found by its name: no line to show")

	page := getHTMLBody(t, mux, "/console/search?q=pipeline+deploy&scope=sessions")
	require.Contains(t, page, `<mark>pipeline</mark>`)
	require.Contains(t, page, `<span class="search-state">completed</span>`)
	require.NotContains(t, page, "<b>pipeline</b>")

	// A session's own name is a reference, and lifts its group.
	sfMemory(t, db, "01SLMEM", "gotcha", "session-names", "seam", "a name like cc/5c5ba261 is a handle", `[]`, now)
	data = sfSearch(t, mux, "cc/5c5ba261", "&fast=1")
	require.Equal(t, "sessions", data.Groups[0].Kind)
	require.Equal(t, store.IdentifierMatchExactIdentifier, data.Groups[0].Rows[0].MatchKind)
}

// A locked project stays out of everything the finder adds: its words are
// never suggested, its memories never listed by a chip, its slug and its tags
// never read as a filter.
func TestFinderSearch_LockedProjectStaysOutOfChipsAndSuggestions(t *testing.T) {
	lc := newLockedConsole(t)
	answer := func(q string) searchData {
		code, body := lc.get(t, "/console/search?format=json&q="+url.QueryEscape(q), "")
		require.Equal(t, http.StatusOK, code, q)
		var data searchData
		require.NoError(t, json.Unmarshal([]byte(body), &data), q)
		return data
	}
	// "ledger" is a word only the locked project holds; "runbook" is the open one's.
	data := answer("ledgre")
	require.Zero(t, data.Total)
	require.Empty(t, data.Suggestions, "a locked project's word is not offered")
	data = answer("runbok")
	require.Len(t, data.Suggestions, 1)
	require.Equal(t, "runbook", data.Suggestions[0].Query)

	// Both projects hold one gotcha: the chip lists the open one's alone.
	data = answer("gotcha")
	rows := sxGroup(t, data, "memories").Rows
	require.Len(t, rows, 1)
	require.Equal(t, openSlug, rows[0].Project)

	// The locked project's slug is no project to this request.
	data = answer(lockedSlug)
	require.Empty(t, data.Filters)
	require.Empty(t, data.Groups)
	data = answer("project:" + lockedSlug)
	require.Empty(t, data.Filters)
	data = answer(openSlug)
	require.Len(t, data.Filters, 1)

	code, page := lc.get(t, "/console/memories?format=json&q="+url.QueryEscape(lockedSecret), "")
	require.Equal(t, http.StatusOK, code)
	require.NotContains(t, page, lc.memID, "the list filter's index lookup shows nothing the handle hides")
}

func TestFinderMatchedLine(t *testing.T) {
	mark := func(s string) string {
		return strings.NewReplacer("[", store.SnippetStartMark, "]", store.SnippetEndMark).Replace(s)
	}
	for _, tc := range []struct {
		name, text string
		words      []string
		want       string
	}{
		{"the line with the most words", "deploy only\nthe pipeline and the deploy\npipeline only", []string{"deploy", "pipeline"}, "the [pipeline] and the [deploy]"},
		{"the first on a tie", "alpha deploy\nbeta deploy", []string{"deploy"}, "alpha [deploy]"},
		{"any case, inside a word", "Redeploying NOW", []string{"deploy"}, "Re[deploy]ing NOW"},
		{"a list marker is dropped", "  - fixed the deploy", []string{"deploy"}, "fixed the [deploy]"},
		{"no line holds a word", "nothing here", []string{"deploy"}, ""},
		{"no words", "deploy", nil, ""},
		{"the item's own marks are not ours", "a \x01deploy\x02 line", []string{"deploy"}, "a [deploy] line"},
		{"the longer word wins where two start together", "deployment", []string{"deploy", "deployment"}, "[deployment]"},
	} {
		require.Equal(t, mark(tc.want), matchedLine(tc.text, tc.words), tc.name)
	}
	long := strings.Repeat("word ", 60) + "the deploy " + strings.Repeat("tail ", 60)
	got := matchedLine(long, []string{"deploy"})
	require.True(t, strings.HasPrefix(got, "... "), "a long line is cut to a window around the match")
	require.True(t, strings.HasSuffix(got, " ..."))
	require.Contains(t, got, store.SnippetStartMark+"deploy"+store.SnippetEndMark)
	require.LessOrEqual(t, len([]rune(got)), searchLineMax+12)
}

func TestFinderReplaceSearchWord(t *testing.T) {
	require.Equal(t, "webhook", replaceSearchWord("webhok", "webhok", "webhook"))
	require.Equal(t, "Stripe-webhook retries", replaceSearchWord("Stripe-WebHok retries", "webhok", "webhook"))
	require.Equal(t, `kind:gotcha "webhook"`, replaceSearchWord(`kind:gotcha "webhok"`, "webhok", "webhook"))
	require.Equal(t, "webhoks stay", replaceSearchWord("webhoks stay", "webhok", "webhook"), "whole words only")
}

// What the page's match column shows: a reference its badge, a semantic hit
// its score, a keyword hit "Text match" only while the semantic leg is on.
func TestFinderRowBadge(t *testing.T) {
	for _, tc := range []struct {
		name        string
		row         searchRow
		keywordOnly bool
		want        string
	}{
		{"a reference, with or without embeddings", searchRow{MatchKind: store.IdentifierMatchIDSuffix, Lexical: true}, true, "identifier"},
		{"a semantic hit", searchRow{Similarity: 61}, false, "score"},
		{"a keyword hit beside semantic ones", searchRow{Lexical: true}, false, "text"},
		{"a keyword hit when every hit is one", searchRow{Lexical: true}, true, ""},
		{"a row a chip listed", searchRow{Listed: true}, false, ""},
		{"neither: related", searchRow{}, false, "related"},
	} {
		require.Equal(t, tc.want, rowBadge(tc.row, tc.keywordOnly), tc.name)
	}
}

// The palette mirrors what the route adds, and the stylesheet styles it.
func TestFinderSearchJS_MirrorsFiltersLinesAndSuggestions(t *testing.T) {
	js := searchJS
	for _, want := range []string{
		"remote.filters", "'cmdk-note'", "data.suggestions", "'Did you mean'",
		"r.kind === 'session' && r.snippetHtml && r.description", "if (!row.keep) close();",
		"'Best match'", "window.SeamConsole.copy(id",
	} {
		require.Contains(t, string(js), want)
	}
	css := consoleCSS
	for _, class := range []string{".search-reading", ".search-chip-offer", ".search-keyword-note", ".search-state", ".search-suggest", ".cmdk-note"} {
		require.Contains(t, string(css), "\n"+class+" {", fmt.Sprintf("%s has no rule", class))
	}
}
