package retrieve

// The finder at the fused search (plan:console-next S7): a name hit is a boost
// inside the relevance order, never the promoted lane; the short id is a
// reference; a kind, a tag and a project narrow before any cap; and none of it
// reaches Recall.

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// sfMem is a memory with a name, a body of its own and an updated time.
func sfMem(t *testing.T, db *sql.DB, id, kind, name, body, project string, updated time.Time) {
	t.Helper()
	stamp := core.FormatTime(updated.UTC())
	_, err := db.ExecContext(context.Background(), `
		INSERT INTO memories_index
		    (id, kind, name, description, project, file_path, tags, valid_from,
		     invalid_at, superseded_by, source_session, content_hash, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, '[]', ?, NULL, NULL, '', 'h', ?, ?)`,
		id, kind, name, "d", project, "memory/x/"+name+".md", stamp, stamp, stamp)
	require.NoError(t, err)
	_, err = db.ExecContext(context.Background(), `
		INSERT INTO fts (item_id, kind, project, title, name, description, body)
		VALUES (?, 'memory', ?, '', ?, 'd', ?)`, id, project, name, body)
	require.NoError(t, err)
}

func sfTag(t *testing.T, db *sql.DB, table, id, tagsJSON string) {
	t.Helper()
	_, err := db.ExecContext(context.Background(), `UPDATE `+table+` SET tags = ? WHERE id = ?`, tagsJSON, id)
	require.NoError(t, err)
}

// "deploy" at the base: every name that contains the word came first, newest
// first, as an identifier match, ahead of the memory that is about deploys
// from its first line to its last. A name hit is now one vote among the
// others: the name that fits and the text that answers lead, and a name that
// only buries the word (the newest item here) comes after the text matches.
func TestFinderSearch_NameHitIsABoostNotALane(t *testing.T) {
	db := setupDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	about := "deploy deploy deploy: how a deploy runs, what a deploy checks, when a deploy stops"

	sfMem(t, db, "01NBBURIED", "gotcha", "cookie-drops-after-redeploy", "the session cookie is lost", "seam", now)
	sfMem(t, db, "01NBTEXT", "runbook", "release-checklist", about, "seam", now.Add(-48*time.Hour))
	sfMem(t, db, "01NBBOTH", "runbook", "deploy-limits", "the deploy has limits", "seam", now.Add(-72*time.Hour))
	sfMem(t, db, "01NBWEAK", "gotcha", "unrelated-note", "one mention of a deploy in a long line of other words about something else entirely", "seam", now.Add(-time.Hour))

	svc := New(db, nil, budgets(), nil)
	hits, err := svc.Search(ctx, SearchInput{Query: "deploy", Limit: 20})
	require.NoError(t, err)
	require.Equal(t, []string{"01NBBOTH", "01NBTEXT", "01NBWEAK", "01NBBURIED"}, hitIDs(hits),
		"the name and the text together, then the text matches best first, then the name that only buries the word: never newest first")
	for _, h := range hits {
		require.False(t, h.IdentifierMatch.Promoted(), "%s: no name hit is a reference", h.ID)
		require.NotEqual(t, "identifier", h.Source, h.ID)
	}
	byID := map[string]Hit{}
	for _, h := range hits {
		byID[h.ID] = h
	}
	require.Equal(t, store.IdentifierMatchIdentifier, byID["01NBBOTH"].IdentifierMatch, "the caller can still tell the name holds the word")
	require.Equal(t, store.IdentifierMatchIdentifier, byID["01NBBURIED"].IdentifierMatch)
	require.Empty(t, byID["01NBTEXT"].IdentifierMatch)

	// The per-kind path (the console's) ranks the same way.
	perKind, err := svc.Search(ctx, SearchInput{Query: "deploy", PerKind: map[string]int{core.ItemKindMemory: 20}})
	require.NoError(t, err)
	require.Equal(t, hitIDs(hits), hitIDs(perKind))

	// A reference is still a lane of its own: the whole name leads, whatever
	// the text says.
	hits, err = svc.Search(ctx, SearchInput{Query: "release-checklist deploy", Limit: 20})
	require.NoError(t, err)
	require.NotEmpty(t, hits)
	hits, err = svc.Search(ctx, SearchInput{Query: "cookie-drops-after-redeploy", Limit: 20})
	require.NoError(t, err)
	require.Equal(t, "01NBBURIED", hits[0].ID)
	require.Equal(t, store.IdentifierMatchExactIdentifier, hits[0].IdentifierMatch)
	require.Equal(t, "identifier", hits[0].Source)
}

// A name hit is exempt from the semantic floor as it always was (the name
// holds the words), and a name that holds every word in another order or
// with other separators is found though the text leg has no row for it.
func TestFinderSearch_NameHitPerWord(t *testing.T) {
	db := setupDB(t)
	ctx := context.Background()
	// No FTS row at all: only the name lane can find it.
	insNote(t, db, "01PWNOTE", "stripe-webhook-replay-window", "Replay window", "seam", `[]`, time.Now())

	svc := New(db, fixedEmbedder{vec: []float32{1, 0}}, budgets(), nil)
	for _, q := range []string{"replay stripe", "stripe replay", "replay-window"} {
		hits, err := svc.Search(ctx, SearchInput{Query: q, Scope: "notes", Semantic: true, Limit: 20})
		require.NoError(t, err, q)
		require.Equal(t, []string{"01PWNOTE"}, hitIDs(hits), q)
		require.Equal(t, store.IdentifierMatchIdentifier, hits[0].IdentifierMatch, q)
	}
	hits, err := svc.Search(ctx, SearchInput{Query: "stripe refund", Scope: "notes", Limit: 20})
	require.NoError(t, err)
	require.Empty(t, hits, "every word must be in the name")
}

// The short id a row prints is a reference: promoted, like the start of an id.
func TestFinderSearch_ShortIDIsAReference(t *testing.T) {
	db := setupDB(t)
	ctx := context.Background()
	const id = "01M6CCCCCCCCCCCCCCR8T4V6WZ"
	sfMem(t, db, id, "gotcha", "a-memory", "nothing about ids", "seam", time.Now())
	sfMem(t, db, "01M6CCCCCCCCCCCCCCR8T4V6WY", "gotcha", "mentions-it", "the id ends r8t4v6wz, people say", "seam", time.Now())

	svc := New(db, nil, budgets(), nil)
	hits, err := svc.Search(ctx, SearchInput{Query: "r8t4v6wz", Limit: 20})
	require.NoError(t, err)
	require.Len(t, hits, 2)
	require.Equal(t, id, hits[0].ID, "the reference leads the text match")
	require.Equal(t, store.IdentifierMatchIDSuffix, hits[0].IdentifierMatch)
	require.Equal(t, "identifier", hits[0].Source)
	require.Empty(t, hits[1].IdentifierMatch)
}

// The console's chips: a kind, a tag and a project narrow inside the search,
// before the cap, and with no words left the items are listed newest first.
func TestFinderSearch_KindTagAndProjectNarrowBeforeTheCap(t *testing.T) {
	db := setupDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	// Thirty runbooks that match better than the one gotcha: a kind filter
	// applied after the cap would never see it.
	for i := range 30 {
		sfMem(t, db, fmt.Sprintf("01KTRUN%03d", i), "runbook", fmt.Sprintf("replay-runbook-%02d", i), "replay replay replay", "seam", now)
	}
	sfMem(t, db, "01KTGOTCHA", "gotcha", "dedupe-window", "one replay", "seam", now.Add(-time.Hour))
	sfMem(t, db, "01KTGOTCHB", "gotcha", "other-gotcha", "nothing to match", "other", now)
	sfMem(t, db, "01KTGOTCHC", "gotcha", "older-gotcha", "nothing to match", "seam", now.Add(-2*time.Hour))
	insSearchNote(t, db, "01KTNOTE", "replay-notes", "replay notes", "seam")
	sfTag(t, db, "memories_index", "01KTGOTCHA", `["payments"]`)
	sfTag(t, db, "memories_index", "01KTRUN007", `["Payments"]`)
	sfTag(t, db, "notes_index", "01KTNOTE", `["payments"]`)
	starSearchItem(t, db, "memories_index", "01KTGOTCHC")

	svc := New(db, nil, budgets(), nil)
	perKind := map[string]int{core.ItemKindMemory: 3, core.ItemKindNote: 3}

	hits, err := svc.Search(ctx, SearchInput{Query: "replay", MemKind: "gotcha", PerKind: perKind})
	require.NoError(t, err)
	require.Equal(t, []string{"01KTGOTCHA"}, hitIDs(hits), "the kind is in the candidate queries, and a note has none")

	hits, err = svc.Search(ctx, SearchInput{MemKind: "gotcha", PerKind: perKind, Starred: store.StarredFirst})
	require.NoError(t, err)
	require.Equal(t, []string{"01KTGOTCHC", "01KTGOTCHB", "01KTGOTCHA"}, hitIDs(hits), "no words: the kind, starred first, then newest")
	for _, h := range hits {
		require.Equal(t, "browse", h.Source)
		require.Empty(t, h.Snippet)
	}
	hits, err = svc.Search(ctx, SearchInput{MemKind: "gotcha", PerKind: map[string]int{core.ItemKindMemory: 2}})
	require.NoError(t, err)
	require.Equal(t, []string{"01KTGOTCHB", "01KTGOTCHA"}, hitIDs(hits), "newest first, cut at the cap")
	hits, err = svc.Search(ctx, SearchInput{MemKind: "gotcha", PerKind: perKind, Starred: store.StarredOnly})
	require.NoError(t, err)
	require.Equal(t, []string{"01KTGOTCHC"}, hitIDs(hits))

	hits, err = svc.Search(ctx, SearchInput{Query: "replay", Tag: "payments", PerKind: perKind})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"01KTRUN007", "01KTGOTCHA", "01KTNOTE"}, hitIDs(hits), "the tagged items alone, any case, ranked whole")
	require.Equal(t, core.ItemKindNote, hits[len(hits)-1].Kind, "memories first, as every per-kind search groups")
	hits, err = svc.Search(ctx, SearchInput{Tag: "payments", PerKind: perKind})
	require.NoError(t, err)
	require.Len(t, hits, 3, "a tag with no words lists its items")
	hits, err = svc.Search(ctx, SearchInput{Query: "replay", Tag: "payments", MemKind: "gotcha", PerKind: perKind})
	require.NoError(t, err)
	require.Equal(t, []string{"01KTGOTCHA"}, hitIDs(hits))

	hits, err = svc.Search(ctx, SearchInput{Projects: []string{"other"}, PerKind: perKind})
	require.NoError(t, err)
	require.Equal(t, []string{"01KTGOTCHB"}, hitIDs(hits), "a project with no words lists the project")
	hits, err = svc.Search(ctx, SearchInput{Projects: []string{"seam"}, PerKind: perKind, Exclude: []string{"seam"}})
	require.NoError(t, err)
	require.Empty(t, hits, "an excluded project is left out of a listing too")

	// What an empty query always answered: nothing, with no error.
	hits, err = svc.Search(ctx, SearchInput{PerKind: perKind})
	require.NoError(t, err)
	require.Empty(t, hits)
	_, err = svc.Search(ctx, SearchInput{Query: "replay", Tag: "payments"})
	require.Error(t, err, "a tag is ranked per kind")
}

// None of it reaches the agents' tool: Recall has no identifier lane and no
// name vote, sets no IdentifierMatch, and ranks as it did.
func TestFinderRecall_HasNoNameVoteAndNoIdentifierLane(t *testing.T) {
	db := setupDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	about := "deploy deploy deploy: how a deploy runs, what a deploy checks, when a deploy stops"
	sfMem(t, db, "01RCBURIED", "gotcha", "cookie-drops-after-redeploy", "the session cookie is lost", "seam", now)
	sfMem(t, db, "01RCTEXT", "runbook", "release-checklist", about, "seam", now)
	sfMem(t, db, "01RCNAMED", "runbook", "deploy-limits", "limits of the thing", "seam", now)
	const short = "01M6CCCCCCCCCCCCCCR8T4V6WZ"
	sfMem(t, db, short, "gotcha", "a-memory", "nothing about ids", "seam", now)

	svc := New(db, nil, budgets(), nil)
	hits, err := svc.Recall(ctx, RecallInput{Query: "deploy", Project: "seam", Limit: 20})
	require.NoError(t, err)
	require.Equal(t, []string{"01RCTEXT", "01RCNAMED"}, hitIDs(hits),
		"the text order alone: the name gives no vote, and a name that only buries the word is not found")
	for _, h := range hits {
		require.Empty(t, h.IdentifierMatch)
		require.Equal(t, "fts", h.Source)
	}
	hits, err = svc.Recall(ctx, RecallInput{Query: "r8t4v6wz", Project: "seam", Limit: 20})
	require.NoError(t, err)
	require.Empty(t, hits, "a short id is the console's reference, not recall's")

	require.False(t, svc.Semantic())
	require.True(t, New(db, fixedEmbedder{vec: []float32{1, 0}}, budgets(), nil).Semantic())
}
