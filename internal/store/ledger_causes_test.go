package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

func ledgerMemory(t *testing.T, db *sql.DB, id, kind, project string, created time.Time, invalid bool) {
	t.Helper()
	var inv any
	if invalid {
		inv = core.FormatTime(created)
	}
	ts := core.FormatTime(created)
	_, err := db.Exec(`INSERT INTO memories_index (id, kind, name, description, project, file_path, content_hash, created_at, updated_at, invalid_at)
		VALUES (?, ?, ?, 'd', ?, ?, 'h', ?, ?, ?)`, id, kind, "n-"+id, project, "/m/"+id+".md", ts, ts, inv)
	require.NoError(t, err)
}

func ledgerSession(t *testing.T, db *sql.DB, id, project string, started time.Time) {
	t.Helper()
	ts := core.FormatTime(started)
	_, err := db.Exec(`INSERT INTO sessions (id, name, project_slug, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		id, "cc/"+id, project, ts, ts)
	require.NoError(t, err)
}

func ledgerProject(t *testing.T, db *sql.DB, slug string) {
	t.Helper()
	ts := core.FormatTime(time.Now().UTC())
	_, err := db.Exec(`INSERT INTO projects (id, slug, name, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`, "P-"+slug, slug, slug, ts, ts)
	require.NoError(t, err)
}

func ledgerInjected(t *testing.T, db *sql.DB, id string, n int) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO retrieval_stats (item_id, inject_count) VALUES (?, ?)`, id, n)
	require.NoError(t, err)
}

// The tally sorts every active memory into reached, passed over or waiting,
// and a constraint or a stage passed over is counted apart.
func TestMemoryLedger_PassedOverWaitingAndReached(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	day := 24 * time.Hour
	for _, p := range []string{"ops", "quiet", "old"} {
		ledgerProject(t, db, p)
	}
	// ops: two sessions in the window, the newer one two days ago.
	ledgerSession(t, db, "S1", "ops", now.Add(-10*day))
	ledgerSession(t, db, "S2", "ops", now.Add(-2*day))
	// old: its only session started before the window, and was still being
	// updated inside it. Started is what counts: a briefing is made at the start.
	ledgerSession(t, db, "S3", "old", now.Add(-200*day))
	_, err := db.Exec(`UPDATE sessions SET updated_at = ? WHERE id = 'S3'`, core.FormatTime(now.Add(-day)))
	require.NoError(t, err)

	ledgerMemory(t, db, "A", "constraint", "ops", now.Add(-20*day), false) // passed over, promised
	ledgerMemory(t, db, "B", "gotcha", "ops", now.Add(-5*day), false)      // passed over
	ledgerMemory(t, db, "C", "gotcha", "ops", now.Add(-1*day), false)      // written after the last start: waits
	ledgerMemory(t, db, "D", "stage", "ops", now.Add(-20*day), false)      // reached
	ledgerInjected(t, db, "D", 3)
	ledgerMemory(t, db, "E", "stage", "ops", now.Add(-20*day), true)        // archived: not counted
	ledgerMemory(t, db, "F", "decision", "quiet", now.Add(-20*day), false)  // no session ever: waits
	ledgerMemory(t, db, "G", "constraint", "old", now.Add(-300*day), false) // its session is outside the window: waits
	ledgerMemory(t, db, "H", "reference", "", now.Add(-5*day), false)       // global: any project's session counts

	got, err := MemoryLedger(ctx, db, now.Add(-90*day), MemoryFlows{})
	require.NoError(t, err)
	require.Equal(t, 5, got.Could, "ops's four and the global one: old's session did not start in the window")
	require.Equal(t, 1, got.CouldReached)
	require.Equal(t, 7, got.Active)
	require.Equal(t, 1, got.Reached)
	require.Equal(t, 3, got.PassedOver, "A, B and the global H")
	require.Equal(t, 1, got.PassedPromised, "A alone is a constraint or a stage")
	require.Equal(t, 3, got.Waiting, "C, F and G")
	require.Equal(t, got.Active, got.Reached+got.PassedOver+got.Waiting, "every active memory is in exactly one")
	require.Len(t, got.Projects, 2)
	require.Equal(t, LedgerProject{Project: "ops", Active: 4, Reached: 1, PassedPromised: 1, PassedOther: 1, Sessions: 2}, got.Projects[0], "the promised lead")
	require.Equal(t, LedgerProject{Project: "", Active: 1, PassedOther: 1, Sessions: 2}, got.Projects[1])

	// The rows are the ones counted, promised first.
	rows, err := PassedOverMemories(ctx, db, now.Add(-90*day), MemoryFlows{}, 50)
	require.NoError(t, err)
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	require.Equal(t, []string{"A", "H", "B"}, ids)
	require.True(t, rows[0].Promised)
	require.Equal(t, 2, rows[0].Sessions)
	require.Len(t, rows, got.PassedOver, "the list is as long as its count")

	limited, err := PassedOverMemories(ctx, db, now.Add(-90*day), MemoryFlows{}, 1)
	require.NoError(t, err)
	require.Len(t, limited, 1)

	// A narrower window drops the sessions before it: nothing was passed over.
	narrow, err := MemoryLedger(ctx, db, now.Add(-day), MemoryFlows{})
	require.NoError(t, err)
	require.Zero(t, narrow.PassedOver)
	require.Equal(t, 6, narrow.Waiting)
}

// A memory could have reached an agent where a session ran that would have
// received it: its project's own, one its memories flow to, and for a global
// one any session but a sealed project's. A flow from a sibling carries no
// constraint and no stage.
func TestMemoryLedger_FollowsTheFlows(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	day := 24 * time.Hour
	for _, p := range []string{"suite", "web", "peer", "vault"} {
		ledgerProject(t, db, p)
	}
	ledgerSession(t, db, "S1", "web", now.Add(-2*day))
	ledgerSession(t, db, "S2", "vault", now.Add(-day))
	ledgerMemory(t, db, "A", "constraint", "suite", now.Add(-20*day), false) // web's parent: every kind
	ledgerMemory(t, db, "B", "gotcha", "suite", now.Add(-20*day), false)
	ledgerInjected(t, db, "B", 1)
	ledgerMemory(t, db, "C", "constraint", "peer", now.Add(-20*day), false) // web's sibling: no constraint
	ledgerMemory(t, db, "D", "gotcha", "peer", now.Add(-20*day), false)
	ledgerMemory(t, db, "E", "reference", "", now.Add(-36*time.Hour), false) // only vault started since, and it gets none

	alone, err := MemoryLedger(ctx, db, now.Add(-90*day), MemoryFlows{})
	require.NoError(t, err)
	require.Equal(t, 1, alone.PassedOver, "without the flows only the global one had a session")
	require.Equal(t, 3, alone.Waiting)

	flows := MemoryFlows{
		Edges:    []MemoryFlow{{From: "suite", To: "web", Rules: true}, {From: "peer", To: "web"}},
		NoGlobal: []string{"vault"},
	}
	got, err := MemoryLedger(ctx, db, now.Add(-90*day), flows)
	require.NoError(t, err)
	require.Equal(t, 5, got.Active)
	require.Equal(t, 1, got.Reached)
	require.Equal(t, 2, got.PassedOver, "A and D")
	require.Equal(t, 1, got.PassedPromised)
	require.Equal(t, 2, got.Waiting, "C and E")
	require.Equal(t, 4, got.Could, "suite's two, D, and the global one web's session could have had")
	require.Equal(t, 1, got.CouldReached)

	rows, err := PassedOverMemories(ctx, db, now.Add(-90*day), flows, 50)
	require.NoError(t, err)
	require.Len(t, rows, got.PassedOver, "the list is as long as its count")
	require.Equal(t, "A", rows[0].ID)
	require.Equal(t, 1, rows[0].Sessions)
	require.Equal(t, "D", rows[1].ID)

	scopes, err := ProjectsWithSessions(ctx, db, now.Add(-7*day), flows)
	require.NoError(t, err)
	require.True(t, scopes.Could("suite"))
	require.True(t, scopes.Could("peer"))
	surfaced, could := ReachOver([]ProjectReach{
		{Project: "suite", Surfaced: 1, Active: 2, Rules: 1},
		{Project: "peer", Surfaced: 2, Active: 5, Rules: 3, RulesSurfaced: 1},
		{Project: "", Surfaced: 0, Active: 1},
	}, scopes)
	require.Equal(t, 5, could, "suite's two, peer's two that are no rule, the global one")
	require.Equal(t, 2, surfaced)

	// Sealed projects alone at work: no global memory could have reached one.
	scopes, err = ProjectsWithSessions(ctx, db, now.Add(-36*time.Hour), flows)
	require.NoError(t, err)
	require.False(t, scopes.Any)
	require.False(t, scopes.Could("suite"))
}

func TestAskedAndMissing_GroupsBoundsAndCounts(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	insertMissEvent(t, db, core.EventRecallMiss, "S1", "ops", `{"query":"deploy runbook"}`, now.Add(-3*time.Hour))
	insertMissEvent(t, db, core.EventRecallMiss, "S2", "ops", `{"query":" Deploy Runbook "}`, now.Add(-2*time.Hour))
	insertMissEvent(t, db, core.EventRecallMiss, "S2", "ops", `{"query":"deploy runbook"}`, now.Add(-1*time.Hour))
	insertMissEvent(t, db, core.EventRecallMiss, "S3", "web", `{"query":"deploy runbook"}`, now.Add(-1*time.Hour)) // another project: its own row
	insertMissEvent(t, db, core.EventRecallMiss, "S4", "web", `{"query":"color tokens"}`, now.Add(-30*time.Minute))
	insertMissEvent(t, db, core.EventRecallMiss, "S5", "web", `{}`, now.Add(-time.Minute))                      // no words
	insertMissEvent(t, db, core.EventRecallMiss, "S6", "web", `not json`, now.Add(-time.Minute))                // unreadable
	insertMissEvent(t, db, core.EventRecallMiss, "S7", "web", `{"query":"too old"}`, now.Add(-40*24*time.Hour)) // before the window
	insertMissEvent(t, db, core.EventHookPrompt, "S8", "web", `{"query":"a prompt"}`, now.Add(-time.Minute))    // another kind
	insertMissEvent(t, db, core.EventHookPrompt, "S9", "web", `{}`, now.Add(-2*time.Minute))

	list, total, misses, err := AskedAndMissing(ctx, db, now.Add(-AskedWindow), 10)
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Equal(t, 5, misses)
	require.Len(t, list, 3)
	require.Equal(t, "ops", list[0].Project)
	require.Equal(t, "deploy runbook", list[0].Query, "the newest wording, trimmed")
	require.Equal(t, 3, list[0].Times)
	require.Equal(t, 2, list[0].Sessions)
	require.WithinDuration(t, now.Add(-time.Hour), list[0].Last, time.Second)

	// The limit bounds the rows, never the counts.
	one, total, misses, err := AskedAndMissing(ctx, db, now.Add(-AskedWindow), 1)
	require.NoError(t, err)
	require.Len(t, one, 1)
	require.Equal(t, 3, total)
	require.Equal(t, 5, misses)

	prompts, err := PromptMissesSince(ctx, db, now.Add(-AskedWindow))
	require.NoError(t, err)
	require.Equal(t, 2, prompts)
}

func TestMemoriesNamedInMishaps(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	day := 24 * time.Hour
	ledgerMemory(t, db, "A", "gotcha", "ops", now.Add(-50*day), false)
	ledgerMemory(t, db, "B", "gotcha", "ops", now.Add(-50*day), false)
	ledgerMemory(t, db, "Z", "gotcha", "ops", now.Add(-50*day), true) // archived
	insertMissEvent(t, db, core.EventAgentMishap, "S1", "ops", `{"item_ids":["A","A","B"]}`, now.Add(-3*day))
	insertMissEvent(t, db, core.EventAgentMishap, "S2", "ops", `{"item_ids":["A","Z","gone"]}`, now.Add(-2*day))
	insertMissEvent(t, db, core.EventAgentMishap, "S3", "ops", `{"item_ids":"A"}`, now.Add(-day))      // not a list
	insertMissEvent(t, db, core.EventAgentMishap, "S4", "ops", `{"item_ids":["B"]}`, now.Add(-60*day)) // before the window
	insertMissEvent(t, db, core.EventRecallMiss, "S5", "ops", `{"item_ids":["B"]}`, now.Add(-day))     // another kind

	list, total, err := MemoriesNamedInMishaps(ctx, db, now.Add(-MishapNamedWindow), 10)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, list, 2)
	require.Equal(t, "A", list[0].ID)
	require.Equal(t, 2, list[0].Reports, "a report naming it twice counts once")
	require.Equal(t, "B", list[1].ID)
	require.Equal(t, 1, list[1].Reports)

	// It is the Mishaps listing's count for the same window.
	tally, err := CountMishaps(ctx, db, MishapFilter{Since: now.Add(-MishapNamedWindow)})
	require.NoError(t, err)
	require.Equal(t, tally.ByMemory["A"], list[0].Reports)
	require.Equal(t, tally.ByMemory["B"], list[1].Reports)

	one, total, err := MemoriesNamedInMishaps(ctx, db, now.Add(-MishapNamedWindow), 1)
	require.NoError(t, err)
	require.Len(t, one, 1)
	require.Equal(t, 2, total)
}

func TestReachOver_OnlyWhereASessionRan(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	day := 24 * time.Hour
	ledgerProject(t, db, "ops")
	ledgerProject(t, db, "idle")
	ledgerSession(t, db, "S1", "ops", now.Add(-2*day))
	ledgerSession(t, db, "S2", "idle", now.Add(-40*day))
	rows := []ProjectReach{
		{Project: "ops", Surfaced: 3, Active: 10},
		{Project: "idle", Surfaced: 0, Active: 90},
		{Project: "", Surfaced: 1, Active: 4},
	}

	week, err := ProjectsWithSessions(ctx, db, now.Add(-7*day), MemoryFlows{})
	require.NoError(t, err)
	require.True(t, week.Could("ops"))
	require.False(t, week.Could("idle"))
	require.True(t, week.Could(""), "a global memory could reach any session")
	surfaced, could := ReachOver(rows, week)
	require.Equal(t, 4, surfaced)
	require.Equal(t, 14, could, "idle's 90 could not have reached anyone this week")

	// All time differs for a reason: idle had a session once.
	ever, err := ProjectsWithSessions(ctx, db, time.Time{}, MemoryFlows{})
	require.NoError(t, err)
	_, could = ReachOver(rows, ever)
	require.Equal(t, 104, could)

	none, err := ProjectsWithSessions(ctx, db, now.Add(time.Hour), MemoryFlows{})
	require.NoError(t, err)
	require.False(t, none.Any)
	_, could = ReachOver(rows, none)
	require.Zero(t, could)
}

// Each reader is windowed over an index: no statement scans the sessions or
// the events table. The plans are logged (go test -v) for the record.
func TestLedgerCauses_QueryPlans(t *testing.T) {
	db := openTestDB(t)
	since := core.FormatTime(time.Now().UTC().Add(-90 * 24 * time.Hour))
	plan := func(name, q string, args ...any) string {
		t.Helper()
		rows, err := db.Query("EXPLAIN QUERY PLAN "+q, args...)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		var b strings.Builder
		for rows.Next() {
			var id, parent, notused int
			var detail string
			require.NoError(t, rows.Scan(&id, &parent, &notused, &detail))
			b.WriteString(detail + "\n")
		}
		require.NoError(t, rows.Err())
		t.Logf("%s:\n%s", name, b.String())
		return b.String()
	}
	sessionsByIndex := func(p string) {
		t.Helper()
		require.Contains(t, p, "INDEX idx_sessions_project (project_slug=? AND updated_at>?)")
		require.NotContains(t, p, "SCAN s\n")
		require.NotContains(t, p, "SCAN s ")
	}
	eventsByIndex := func(p, alias string) {
		t.Helper()
		require.Contains(t, p, "USING INDEX idx_events_kind (kind=? AND ts>?)")
		require.NotContains(t, p, "SCAN "+alias+"\n")
	}

	edges, noGlobal, err := MemoryFlows{Edges: []MemoryFlow{{From: "ops", To: "web", Rules: true}}, NoGlobal: []string{"vault"}}.args()
	require.NoError(t, err)
	tally := plan("MemoryLedger", ledgerCouldCTE+`
		SELECT m.project, COUNT(*), COALESCE(MAX(c.sessions), 0) FROM memories_index m
		LEFT JOIN retrieval_stats rs ON rs.item_id = m.id
		LEFT JOIN could c ON c.project = m.project AND c.rule = `+ledgerRule+`
		WHERE m.invalid_at IS NULL GROUP BY m.project`, since, edges, noGlobal)
	sessionsByIndex(tally)
	require.Contains(t, tally, "INDEX sqlite_autoindex_retrieval_stats_1 (item_id=?)")

	rows := plan("PassedOverMemories", ledgerCouldCTE+`
		SELECT m.id FROM could c JOIN memories_index m ON m.project = c.project AND c.rule = `+ledgerRule+`
		LEFT JOIN retrieval_stats rs ON rs.item_id = m.id
		WHERE m.invalid_at IS NULL AND m.created_at < c.last_start AND COALESCE(rs.inject_count, 0) = 0
		ORDER BY m.project, m.name LIMIT ?4`, since, edges, noGlobal, 50)
	sessionsByIndex(rows)
	require.Contains(t, rows, "SEARCH m USING INDEX idx_memories_", "the memories are read by an index, never scanned")

	asked := plan("AskedAndMissing", `
		SELECT project_slug, q, COUNT(*) FROM (
			SELECT project_slug, session_id, ts, TRIM(CASE WHEN json_valid(payload) THEN json_extract(payload, '$.query') END) AS q
			FROM events WHERE kind = ?1 AND ts >= ?2 ORDER BY ts)
		WHERE q IS NOT NULL AND q <> '' GROUP BY project_slug, LOWER(q) LIMIT ?3`, "recall.miss", since, 50)
	eventsByIndex(asked, "events")

	named := plan("MemoriesNamedInMishaps", `
		SELECT m.id, COUNT(DISTINCT e.id) FROM events e
		CROSS JOIN json_each(CASE WHEN json_valid(e.payload) AND json_type(e.payload, '$.item_ids') = 'array'
			THEN json_extract(e.payload, '$.item_ids') ELSE '[]' END) j
		CROSS JOIN memories_index m
		WHERE e.kind = ?1 AND e.ts >= ?2 AND j.type = 'text' AND m.id = j.value AND m.invalid_at IS NULL GROUP BY m.id LIMIT ?3`, "agent.mishap", since, 50)
	eventsByIndex(named, "e")
	require.Contains(t, named, "INDEX sqlite_autoindex_memories_index_1 (id=?)")

	scopes := plan("ProjectsWithSessions", `
		WITH scopes(slug) AS (SELECT slug FROM projects UNION SELECT project FROM memories_index WHERE invalid_at IS NULL UNION SELECT '')
		SELECT sc.slug FROM scopes sc
		WHERE EXISTS (SELECT 1 FROM sessions s WHERE s.project_slug = sc.slug AND s.updated_at >= ?1)`, since)
	sessionsByIndex(scopes)
}
