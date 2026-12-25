package store

// The finder's rule at the store (plan:console-next S7): the words of a query
// in any order, the identifier lane without name substrings, the short id, the
// per-word match of the work record, and the nearest indexed words for a typo.
// Each test builds the fixture its query failed on at the base.

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
)

// sfTask creates a task through the queue's own writer, so its FTS row
// exists as it does on a real instance.
func sfTask(t *testing.T, db *sql.DB, id, project, title, body, plan string, updated time.Time) {
	t.Helper()
	require.NoError(t, CreateTask(context.Background(), db, core.Task{
		ID: id, ProjectSlug: project, Title: title, Body: body, Status: core.TaskOpen, PlanSlug: plan,
		CreatedBy: "test", CreatedAt: updated, UpdatedAt: updated,
	}))
}

// sfSession inserts a session with its findings. indexed says whether the
// findings reach the FTS mirror: a session's own writers index them
// (UpdateSession); one created whole (CreateSession, as a seed or an import
// does) has no FTS row at all.
func sfSession(t *testing.T, db *sql.DB, id, name, project, findings string, updated time.Time, indexed bool) {
	t.Helper()
	ctx := context.Background()
	s := core.Session{ID: id, Name: name, ProjectSlug: project, Status: core.SessionCompleted,
		Findings: findings, CreatedAt: updated, UpdatedAt: updated}
	require.NoError(t, CreateSession(ctx, db, s))
	if indexed {
		require.NoError(t, IndexSessionFTS(ctx, db, s))
	}
}

func sfIDs[T any](rows []T, id func(T) string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = id(r)
	}
	return out
}

func sfTaskID(t core.Task) string       { return t.ID }
func sfSessionID(s core.Session) string { return s.ID }

func TestFinderWords(t *testing.T) {
	for _, tc := range []struct {
		q    string
		want []string
	}{
		{"deploy pipeline", []string{"deploy", "pipeline"}},
		{"Deploy-Pipeline", []string{"deploy", "pipeline"}},
		{"  pipeline   deploy ", []string{"pipeline", "deploy"}},
		{"cc/5c5ba261", []string{"cc", "5c5ba261"}},
		{"deploy deploy DEPLOY", []string{"deploy"}},
		{"c++ a b", []string(nil)},
		{`"gotcha"`, []string{"gotcha"}},
		{"", []string(nil)},
	} {
		got := SearchWords(tc.q)
		if len(tc.want) == 0 {
			require.Empty(t, got, tc.q)
			continue
		}
		require.Equal(t, tc.want, got, tc.q)
	}
	many := SearchWords(strings.Repeat("alpha beta gamma delta ", 4) + "w1 w2 w3 w4 w5 w6 w7 w8 w9 w10")
	require.Len(t, many, searchMaxWords, "a pasted paragraph is cut to a bounded number of words")
}

// A name that merely holds the words is no reference to the item: it is
// classified (so the search can boost it) and never promoted. At the base it
// shared the identifier lane with exact names and ids.
func TestFinderNaturalIdentifier_NameHitIsNotPromoted(t *testing.T) {
	require.Equal(t, IdentifierMatchExactIdentifier, NaturalIdentifierMatch("Deploy-Limits", "deploy-limits"))
	require.True(t, IdentifierMatchExactIdentifier.Promoted())

	for _, name := range []string{"deploy-limits", "redeploy-notes", "keep-deploy-pipeline-out-of-retry"} {
		m := NaturalIdentifierMatch("deploy", name)
		require.Equal(t, IdentifierMatchIdentifier, m, name)
		require.False(t, m.Promoted(), "%s: a name hit is not a reference", name)
		require.Equal(t, IdentifierMatchPriority(""), IdentifierMatchPriority(m),
			"a name hit shares the tier of an ordinary match")
	}
	// Words, in any order, hyphens and spaces alike.
	require.Equal(t, IdentifierMatchIdentifier, NaturalIdentifierMatch("replay stripe", "stripe-webhook-replay-window"))
	require.Equal(t, IdentifierMatchIdentifier, NaturalIdentifierMatch("replay-window", "stripe-webhook-replay-window"))
	require.Empty(t, NaturalIdentifierMatch("stripe refund", "stripe-webhook-replay-window"), "every word, not any")
	// A query with no word in it still matches as typed.
	require.Equal(t, IdentifierMatchIdentifier, NaturalIdentifierMatch("++", "c++-notes"))

	for _, k := range []IdentifierMatchKind{IdentifierMatchExactID, IdentifierMatchIDPrefix, IdentifierMatchIDSuffix} {
		require.True(t, k.Promoted(), string(k))
	}
}

// "deploy" at the base: every name that contains it, newest first. Now the
// names come best-fitting first -- the word whole and the name short -- and a
// name that only buries it ("redeploy") comes last, whatever its date. A
// reference still leads.
func TestFinderKnowledgeIdentifiers_NamesRankByFitNotByDate(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	at := func(days int) string { return core.FormatTime(base.AddDate(0, 0, days)) }

	insertMemory(t, db, "01FITOLD", "runbook", "deploy-limits", "d", "seam", "b", at(0), "")
	insertMemory(t, db, "01FITLONG", "gotcha", "keep-deploy-pipeline-out-of-retry", "d", "seam", "b", at(5), "")
	insertMemory(t, db, "01FITBURIED", "gotcha", "session-cookie-drops-after-redeploy", "d", "seam", "b", at(9), "")
	insertMemory(t, db, "01FITEXACT", "gotcha", "deploy", "d", "seam", "b", at(-30), "")
	insertMemory(t, db, "01FITNONE", "gotcha", "release-checklist", "d", "seam", "deploy deploy deploy", at(10), "")

	hits, err := SearchKnowledgeIdentifiersSince(ctx, db, "deploy", []string{"memory"}, nil, time.Time{}, 20)
	require.NoError(t, err)
	got := make([]string, len(hits))
	for i, h := range hits {
		got[i] = h.ItemID + ":" + string(h.Match)
	}
	require.Equal(t, []string{
		"01FITEXACT:exact_identifier", // the reference, oldest of all
		"01FITOLD:identifier",         // the word whole, the shortest name
		"01FITLONG:identifier",        // the word whole, more of the name unsaid
		"01FITBURIED:identifier",      // the word inside another: last, though newest
	}, got)

	// The lane keeps its filters: a kind, and the notes leave with it.
	insertSearchNote(t, db, "01FITNOTE", "Deploy notes", "deploy-notes", "seam", `[]`, at(1))
	hits, err = SearchKnowledgeIdentifiersIn(ctx, db, "deploy", KnowledgeScope{MemKind: "runbook"}, 20)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, "01FITOLD", hits[0].ItemID)
}

// "pipeline deploy" at the base lost every task, plan and session that
// "deploy pipeline" found: they matched the phrase as typed. Both orders now
// answer alike, the rows with both words ahead of the rows with one.
func TestFinderWork_WordOrderDoesNotMatter(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	ago := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }

	sfTask(t, db, "01WOTITLE", "seam", "Remove the old deploy pipeline", "", "", ago(5))
	sfTask(t, db, "01WOBODY", "seam", "Clean up", "the deploy pipeline still writes the old state file", "", ago(4))
	sfTask(t, db, "01WOSPLIT", "seam", "Pipeline for the docs", "runs after every deploy", "", ago(3))
	sfTask(t, db, "01WOSTEM", "seam", "Pipelines", "each one deploys on its own", "", ago(2))
	sfTask(t, db, "01WOONE", "seam", "Deploy checklist", "", "", ago(1))
	sfTask(t, db, "01WONONE", "seam", "Unrelated chore", "", "", now)

	sfSession(t, db, "01WOSESSA", "cc/aaaa1111", "seam", "Measured the deploy pipeline: nothing to change yet.", ago(2), false)
	sfSession(t, db, "01WOSESSB", "cc/bbbb2222", "seam", "The pipeline was slow. Every deploy waits on it.", ago(1), true)
	sfSession(t, db, "01WOSESSC", "cc/cccc3333", "seam", "Wrote the deploy runbook.", now, true)

	insertSearchNote(t, db, "01WONOTE", "Plan: platform deploy pipeline v2", "plan-v2", "seam", `["plan:platform-v2"]`, core.FormatTime(now))
	insertSearchTask(t, db, "01WOSTEP", "seam", "a step", "deploy-pipeline-cleanup", core.FormatTime(now))
	insertSearchTask(t, db, "01WOSTEP2", "seam", "a step", "deploy-docs", core.FormatTime(now))

	typed, err := SearchTasks(ctx, db, "deploy pipeline", 20)
	require.NoError(t, err)
	turned, err := SearchTasks(ctx, db, "pipeline deploy", 20)
	require.NoError(t, err)
	require.Equal(t, sfIDs(typed, sfTaskID), sfIDs(turned, sfTaskID), "word order must not change the answer")
	require.Equal(t, []string{
		"01WOTITLE", // both words in the title
		"01WOSTEM",  // both, one through its stem (deploys): newest of the rest with both
		"01WOSPLIT", // both, title and body apart
		"01WOBODY",  // both, in the body
	}, sfIDs(typed, sfTaskID), "every word: the task with one of them is no hit while others hold both")
	hyphened, err := SearchTasks(ctx, db, "deploy-pipeline", 20)
	require.NoError(t, err)
	require.Equal(t, sfIDs(typed, sfTaskID), sfIDs(hyphened, sfTaskID), "a hyphen splits as a space does")

	sessTyped, err := SearchSessions(ctx, db, "deploy pipeline", 20)
	require.NoError(t, err)
	sessTurned, err := SearchSessions(ctx, db, "pipeline deploy", 20)
	require.NoError(t, err)
	require.Equal(t, sfIDs(sessTyped, sfSessionID), sfIDs(sessTurned, sfSessionID))
	require.Equal(t, []string{"01WOSESSB", "01WOSESSA"}, sfIDs(sessTyped, sfSessionID),
		"both words, newest first: the indexed session and the one the mirror never held")

	// A query one word too long is not a dead end: with no row that holds
	// every word, the rows that hold some answer, more of the words first.
	loose, err := SearchTasks(ctx, db, "deploy pipeline zebra", 20)
	require.NoError(t, err)
	require.Equal(t, []string{"01WOSTEM", "01WOSPLIT", "01WOBODY", "01WOTITLE", "01WOONE"}, sfIDs(loose, sfTaskID),
		"two of the three words, newest first (no title holds all three), then one of them")
	sessLoose, err := SearchSessions(ctx, db, "zebra deploy", 20)
	require.NoError(t, err)
	require.Equal(t, []string{"01WOSESSC", "01WOSESSB", "01WOSESSA"}, sfIDs(sessLoose, sfSessionID), "one word each: newest first")

	plansTyped, err := SearchPlans(ctx, db, "deploy pipeline", 20)
	require.NoError(t, err)
	plansTurned, err := SearchPlans(ctx, db, "pipeline deploy", 20)
	require.NoError(t, err)
	require.Equal(t, plansTyped, plansTurned)
	slugs := make([]string, len(plansTyped))
	for i, p := range plansTyped {
		slugs[i] = p.Slug
	}
	require.Equal(t, []string{"deploy-pipeline-cleanup", "platform-v2"}, slugs,
		"every word, in the slug or the title: the slug match first; deploy-docs has one word")
}

// A word still being typed finds the title that holds it (the palette asks
// per keystroke), and the word "plan" no longer matches every plan through
// its tag's prefix.
func TestFinderWork_PartialWordAndPlanPrefix(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	sfTask(t, db, "01PWTASK", "seam", "Rotate the webhook secret", "", "", now)
	insertSearchNote(t, db, "01PWNOTE", "Billing rework", "billing-rework", "seam", `["plan:billing"]`, core.FormatTime(now))
	insertSearchNote(t, db, "01PWNOTE2", "The plan for docs", "docs", "seam", `["plan:docs"]`, core.FormatTime(now))

	got, err := SearchTasks(ctx, db, "webh", 20)
	require.NoError(t, err)
	require.Equal(t, []string{"01PWTASK"}, sfIDs(got, sfTaskID))

	plans, err := SearchPlans(ctx, db, "plan", 20)
	require.NoError(t, err)
	require.Len(t, plans, 1, "only the plan whose title says plan")
	require.Equal(t, "docs", plans[0].Slug)
}

// The console prints a row's last 8 characters. At the base only the Tasks
// list's own filter found a task by them.
func TestFinderShortID(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	const (
		task    = "01M3612N5RWK1NAWCANA13HH8A"
		other   = "01M3612N5RWK1NAWCANA13HH8B"
		session = "01M4AAAAAAAAAAAAAAGZ5RBJBH"
		trial   = "01M5BBBBBBBBBBBBBB7QK2M9XT"
		memory  = "01M6CCCCCCCCCCCCCCR8T4V6WZ"
		note    = "01M7DDDDDDDDDDDDDDH3J5N7PS"
	)
	sfTask(t, db, task, "seam", "Remove the old state file", "", "", now)
	sfTask(t, db, other, "seam", "Another task", "", "", now)
	sfSession(t, db, session, "cc/short", "seam", "", now, false)
	require.NoError(t, CreateTrial(ctx, db, core.Trial{ID: trial, Lab: "boot", Title: "a trial", ProjectSlug: "seam", CreatedAt: now}))
	insertMemory(t, db, memory, "gotcha", "a-memory", "d", "seam", "b", core.FormatTime(now), "")
	insertSearchNote(t, db, note, "A note", "a-note", "seam", `[]`, core.FormatTime(now))

	for _, q := range []string{"NA13HH8A", "na13hh8a", "CANA13HH8A"} {
		got, err := SearchTasks(ctx, db, q, 20)
		require.NoError(t, err)
		require.Equal(t, []string{task}, sfIDs(got, sfTaskID), q)
		require.Equal(t, IdentifierMatchIDSuffix, IDIdentifierMatch(q, task), q)
	}
	got, err := SearchTasks(ctx, db, "A13HH8A", 20)
	require.NoError(t, err)
	require.Empty(t, got, "7 characters are no short id: too many ids would end so")
	require.Empty(t, IDIdentifierMatch("A13HH8A", task))
	require.Equal(t, IdentifierMatchIDPrefix, IDIdentifierMatch("01M3612N", task), "the start of an id is still a prefix match")

	sessions, err := SearchSessions(ctx, db, "gz5rbjbh", 20)
	require.NoError(t, err)
	require.Equal(t, []string{session}, sfIDs(sessions, sfSessionID))
	trials, err := SearchTrials(ctx, db, "7QK2M9XT", 20)
	require.NoError(t, err)
	require.Len(t, trials, 1)
	require.Equal(t, trial, trials[0].ID)

	hits, err := SearchKnowledgeIdentifiersSince(ctx, db, "r8t4v6wz", nil, nil, time.Time{}, 20)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, memory, hits[0].ItemID)
	require.Equal(t, IdentifierMatchIDSuffix, hits[0].Match)
	hits, err = SearchKnowledgeIdentifiersSince(ctx, db, "H3J5N7PS", nil, nil, time.Time{}, 20)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, note, hits[0].ItemID)

	// An id match leads the rows the words found.
	sfTask(t, db, "01M3612N5RWK1NAWCANA13HH9Z", "seam", "mentions na13hh8a in its title", "", "", now.Add(time.Hour))
	got, err = SearchTasks(ctx, db, "na13hh8a", 20)
	require.NoError(t, err)
	require.Equal(t, []string{task, "01M3612N5RWK1NAWCANA13HH9Z"}, sfIDs(got, sfTaskID))
}

// The filter's project and window run before the LIMIT, and a query with no
// words lists the filter's rows: the console's project chip.
func TestFinderWork_ProjectFilterBeforeLimitAndListing(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	sfTask(t, db, "01PFOLD", "example-ops", "deploy the ops box", "", "", now.Add(-48*time.Hour))
	sfTask(t, db, "01PFNEW", "example-web", "deploy the web app", "", "", now)
	sfTask(t, db, "01PFOTHER", "example-ops", "rotate keys", "", "", now.Add(-time.Hour))

	got, err := SearchTasksFiltered(ctx, db, "deploy", SearchFilter{Projects: []string{"example-ops"}}, 1)
	require.NoError(t, err)
	require.Equal(t, []string{"01PFOLD"}, sfIDs(got, sfTaskID), "the newer match in another project must not take the slot")

	got, err = SearchTasksFiltered(ctx, db, "", SearchFilter{Projects: []string{"example-ops"}}, 20)
	require.NoError(t, err)
	require.Equal(t, []string{"01PFOTHER", "01PFOLD"}, sfIDs(got, sfTaskID), "no words: the project's tasks, newest first")

	_, err = EnsureProject(ctx, db, "example-ops", "Operations")
	require.NoError(t, err)
	_, err = EnsureProject(ctx, db, "example-web", "Web")
	require.NoError(t, err)
	projects, err := SearchProjectsFiltered(ctx, db, "", SearchFilter{Projects: []string{"example-web"}}, 20)
	require.NoError(t, err)
	require.Len(t, projects, 1)
	require.Equal(t, "example-web", projects[0].Slug)
	projects, err = SearchProjects(ctx, db, "ops example", 20)
	require.NoError(t, err)
	require.Len(t, projects, 1, "every word, in any order, in the slug or the name")
}

// "webhok" at the base was a dead end. The nearest indexed words come from
// the FTS vocabulary and edit distance, spelled as a row spells them.
func TestFinderSuggestions_NearestIndexedWords(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := core.FormatTime(time.Now().UTC())
	insertMemory(t, db, "01SGA", "gotcha", "stripe-webhook-replay-window", "Webhooks replay", "seam",
		"The deploy pipeline retries every webhook twice.", now, "")
	sfTask(t, db, "01SGTASK", "seam", "Check idempotency of the deployment", "", "", time.Now().UTC())

	for _, tc := range []struct {
		typed string
		want  []string
	}{
		{"webhok", []string{"webhook"}},  // a dropped letter
		{"wbehook", []string{"webhook"}}, // two letters swapped: one edit
		{"depoy", []string{"deploy"}},    // the vocabulary holds the stem "deploi": the word comes from the row
		{"pipelnie", []string{"pipeline"}},
		{"idempotancy", nil}, // the stemmer folds it onto an indexed term: SearchWordIndexed, not a typo
		{"zzzzqqq", nil},
		{"web", nil}, // under 4 characters nothing is near enough to say
	} {
		got, err := SuggestSearchWords(ctx, db, tc.typed, nil, 3)
		require.NoError(t, err, tc.typed)
		if tc.want == nil {
			if tc.typed == "idempotancy" {
				known, err := SearchWordIndexed(ctx, db, tc.typed, nil)
				require.NoError(t, err)
				require.True(t, known, "the stem of idempotancy is indexed, so it is no typo")
				continue
			}
			require.Empty(t, got, tc.typed)
			continue
		}
		require.Equal(t, tc.want, got, tc.typed)
		known, err := SearchWordIndexed(ctx, db, tc.typed, nil)
		require.NoError(t, err)
		require.False(t, known, tc.typed)
	}
	known, err := SearchWordIndexed(ctx, db, "webhooks", nil)
	require.NoError(t, err)
	require.True(t, known)
}

// A word only a locked project holds is never offered: the vocabulary spans
// every row, so each candidate must be spelled by a row the caller may read.
func TestFinderSuggestions_NeverFromAProjectOutOfReach(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := core.FormatTime(time.Now().UTC())
	insertMemory(t, db, "01SRLOCKED", "gotcha", "ledger-note", "d", "example-locked", "the quarterly zephyrine ledger", now, "")
	insertMemory(t, db, "01SROPEN", "gotcha", "open-note", "d", "example-open", "the webhook retries", now, "")

	bare := context.Background()
	got, err := SuggestSearchWords(bare, db, "zephirine", nil, 3)
	require.NoError(t, err)
	require.Equal(t, []string{"zephyrine"}, got, "with no View, the word is found")

	p, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", ForceLocked: []string{"example-locked"}},
		func(name string) (access.Account, error) { return access.Account{UID: 501, Name: name}, nil })
	require.NoError(t, err)
	locked := access.WithView(bare, p.OwnerView())
	for name, run := range map[string]func() ([]string, error){
		"the caller's View": func() ([]string, error) { return SuggestSearchWords(locked, db, "zephirine", nil, 3) },
		"an excluded project": func() ([]string, error) {
			return SuggestSearchWords(bare, db, "zephirine", []string{"example-locked"}, 3)
		},
	} {
		got, err := run()
		require.NoError(t, err, name)
		require.Empty(t, got, name)
	}
	known, err := SearchWordIndexed(locked, db, "zephyrine", nil)
	require.NoError(t, err)
	require.False(t, known, "a locked project's word is not a known word either")
	got, err = SuggestSearchWords(locked, db, "webhok", nil, 3)
	require.NoError(t, err)
	require.Equal(t, []string{"webhook"}, got, "the open project's words still are")

	// The read-only handle the console reads through can make the vocabulary
	// table too (it lives in the temp schema), and a locked project's tasks
	// are absent from the work-record search on it.
	sfTask(t, db, "01SRTASKL", "example-locked", "zephyrine close", "", "", time.Now().UTC())
	sfTask(t, db, "01SRTASKO", "example-open", "webhook close", "", "", time.Now().UTC())
	view, err := OpenView(path, []string{"example-locked"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	got, err = SuggestSearchWords(locked, view, "webhok", nil, 3)
	require.NoError(t, err)
	require.Equal(t, []string{"webhook"}, got)
	tasks, err := SearchTasks(locked, view, "close", 20)
	require.NoError(t, err)
	require.Equal(t, []string{"01SRTASKO"}, sfIDs(tasks, sfTaskID), "the view hides the locked project's task, its FTS row notwithstanding")
	tasks, err = SearchTasks(locked, view, "zephyrine", 20)
	require.NoError(t, err)
	require.Empty(t, tasks)
}

func TestFinderEditDistance(t *testing.T) {
	for _, tc := range []struct {
		a, b  string
		limit int
		want  int
	}{
		{"webhok", "webhook", 2, 1},
		{"wbehook", "webhook", 2, 1}, // a swap of two neighbors is one edit
		{"depoy", "deploi", 2, 2},
		{"deploy", "deploy", 2, 0},
		{"abc", "xyz", 2, 3},      // past the limit: limit+1
		{"short", "longer", 1, 2}, // limit+1, not the true distance
		{"", "ab", 2, 2},
	} {
		require.Equal(t, tc.want, editDistance([]rune(tc.a), []rune(tc.b), tc.limit), "%s -> %s", tc.a, tc.b)
	}
}

// A list filter's text half: the ids of one kind whose indexed text holds a
// word, retired memories included (the Memories list shows them too).
func TestFinderWordItems(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := core.FormatTime(time.Now().UTC())
	insertMemory(t, db, "01WIA", "gotcha", "stripe-webhook-replay-window", "d", "seam", "replayed events are deduped", now, "")
	insertMemory(t, db, "01WIRET", "gotcha", "old-replay", "d", "seam", "replays were dropped", now, now)
	insertMemory(t, db, "01WIB", "gotcha", "other", "d", "seam", "nothing here", now, "")
	insertSearchNote(t, db, "01WINOTE", "Replay notes", "replay-notes", "seam", `[]`, now)

	got, err := SearchWordItems(ctx, db, core.ItemKindMemory, "replay")
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"01WIA": true, "01WIRET": true}, got, "stemmed, and of the one kind")
	got, err = SearchWordItems(ctx, db, core.ItemKindMemory, "re play")
	require.NoError(t, err)
	require.Empty(t, got, "one word at a time: anything else matches nothing")
}

// The lists a filter chip reads: a kind, a tag, a project, the starred rule,
// the caller's reach, each before the limit.
func TestFinderListKnowledge(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Second)
	at := func(h int) string { return core.FormatTime(base.Add(-time.Duration(h) * time.Hour)) }
	insertMemory(t, db, "01LKG1", "gotcha", "g-one", "d", "seam", "b", at(3), "")
	insertMemory(t, db, "01LKG2", "gotcha", "g-two", "d", "other", "b", at(2), "")
	insertMemory(t, db, "01LKGDEAD", "gotcha", "g-dead", "d", "seam", "b", at(1), at(1))
	insertMemory(t, db, "01LKR1", "runbook", "r-one", "d", "seam", "b", at(0), "")
	_, err := db.ExecContext(ctx, `UPDATE memories_index SET tags = '["Deploy","ops"]' WHERE id IN ('01LKG1','01LKR1')`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE memories_index SET favorite = 1 WHERE id = '01LKG1'`)
	require.NoError(t, err)
	insertSearchNote(t, db, "01LKN1", "Deploy note", "deploy-note", "seam", `["deploy"]`, at(4))

	ids := func(items []StarredItem) []string {
		return sfIDs(items, func(it StarredItem) string { return it.ID })
	}
	got, err := ListKnowledge(ctx, db, core.ItemKindMemory, KnowledgeListing{KnowledgeScope: KnowledgeScope{MemKind: "gotcha"}}, 0)
	require.NoError(t, err)
	require.Equal(t, []string{"01LKG2", "01LKG1"}, ids(got), "the active memories of the kind, newest first")
	got, err = ListKnowledge(ctx, db, core.ItemKindMemory, KnowledgeListing{KnowledgeScope: KnowledgeScope{MemKind: "gotcha"}, Starred: StarredFirst}, 1)
	require.NoError(t, err)
	require.Equal(t, []string{"01LKG1"}, ids(got), "starred first, before the limit")
	got, err = ListKnowledge(ctx, db, core.ItemKindMemory, KnowledgeListing{Tag: "deploy"}, 0)
	require.NoError(t, err)
	require.Equal(t, []string{"01LKR1", "01LKG1"}, ids(got), "a tag, in any case")
	got, err = ListKnowledge(ctx, db, core.ItemKindMemory, KnowledgeListing{Tag: "deploy", Exclude: []string{"seam"}}, 0)
	require.NoError(t, err)
	require.Empty(t, got)
	got, err = ListKnowledge(ctx, db, core.ItemKindNote, KnowledgeListing{Tag: "deploy"}, 0)
	require.NoError(t, err)
	require.Equal(t, []string{"01LKN1"}, ids(got))
	got, err = ListKnowledge(ctx, db, core.ItemKindNote, KnowledgeListing{KnowledgeScope: KnowledgeScope{MemKind: "gotcha"}}, 0)
	require.NoError(t, err)
	require.Empty(t, got, "a note has no memory kind")
	_, err = ListKnowledge(ctx, db, "task", KnowledgeListing{}, 0)
	require.Error(t, err)

	tags, err := KnowledgeTagsNamed(ctx, db, []string{"Deploy", "nothing", "ops"}, nil)
	require.NoError(t, err)
	require.Equal(t, []string{"deploy", "ops"}, tags)
	tags, err = KnowledgeTagsNamed(ctx, db, []string{"deploy"}, []string{"seam"})
	require.NoError(t, err)
	require.Empty(t, tags, "a tag only an excluded project carries is not offered")

	hits := RankKnowledgeIdentifiers("one", []StarredItem{
		{ID: "01LKG1", Kind: "memory", Identifier: "g-one"}, {ID: "01LKR1", Kind: "memory", Identifier: "one"},
		{ID: "01LKG2", Kind: "memory", Identifier: "g-two"},
	})
	require.Len(t, hits, 2)
	require.Equal(t, "01LKR1", hits[0].ItemID, "the reference leads the name hit")
	require.Equal(t, IdentifierMatchExactIdentifier, hits[0].Match)
	require.Equal(t, IdentifierMatchIdentifier, hits[1].Match)
}
