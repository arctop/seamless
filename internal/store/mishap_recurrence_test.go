package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// mrEvent writes an event row with a chosen id, kind, project, item_id and
// payload.
func mrEvent(t *testing.T, db *sql.DB, id string, kind core.EventKind, project, itemID, payload string, ts time.Time) {
	t.Helper()
	_, err := db.ExecContext(context.Background(), `
		INSERT INTO events (id, ts, kind, session_id, project_slug, item_id, payload)
		VALUES (?, ?, ?, '', ?, ?, ?)`,
		id, core.FormatTime(ts), string(kind), project, itemID, payload)
	require.NoError(t, err)
}

// mrInjections seeds retrieval.injected events in every shape the counts
// read: an id in the item_id column, in the payload's item_ids, in both at
// once, twice in one list; the shapes that carry nothing (item_ids that is no
// list, a list's non-string element); an unreadable payload whose column
// still counts; another kind's event; and one ten days old.
func mrInjections(t *testing.T, db *sql.DB, now time.Time) {
	t.Helper()
	h := func(n int) time.Time { return now.Add(-time.Duration(n) * time.Hour) }
	inj := core.EventInjected
	mrEvent(t, db, "01MR0000000000000000000001", inj, "demo", "MEM1", `{}`, h(1))
	mrEvent(t, db, "01MR0000000000000000000002", inj, "demo", "", `{"hook":"session-start","content":"x","item_ids":["MEM1","MEM2"]}`, h(2))
	mrEvent(t, db, "01MR0000000000000000000003", inj, "demo", "MEM1", `{"item_ids":["MEM1"]}`, h(3))
	mrEvent(t, db, "01MR0000000000000000000004", inj, "", "", `{"source":"recall","item_ids":["MEM2","MEM2"]}`, h(4))
	mrEvent(t, db, "01MR0000000000000000000005", inj, "demo", "", `{"item_ids":"MEM3"}`, h(5))
	mrEvent(t, db, "01MR0000000000000000000006", inj, "demo", "MEM3", `not json`, h(6))
	mrEvent(t, db, "01MR0000000000000000000007", inj, "demo", "", `{"item_ids":[7,"MEM4"]}`, h(7))
	mrEvent(t, db, "01MR0000000000000000000008", core.EventMemoryRead, "demo", "MEM1", `{"item_ids":["MEM1"]}`, h(8))
	mrEvent(t, db, "01MR0000000000000000000009", inj, "demo", "", `{"item_ids":["MEM1","MEM5"]}`, now.AddDate(0, 0, -10))
}

func TestCountInjections_TheColumnAndThePayload(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	mrInjections(t, db, now)

	all, err := CountInjections(ctx, db, []string{"MEM1", "MEM2", "MEM3", "MEM4", "MEM5", "MEM6", ""}, time.Time{})
	require.NoError(t, err)
	require.Equal(t, map[string]int{"MEM1": 4, "MEM2": 2, "MEM3": 1, "MEM4": 1, "MEM5": 1}, all,
		"an event counts once per id it carried, column and list alike; never another kind's; MEM6 was never carried")

	week, err := CountInjections(ctx, db, []string{"MEM1", "MEM2", "MEM5"}, now.AddDate(0, 0, -7))
	require.NoError(t, err)
	require.Equal(t, map[string]int{"MEM1": 3, "MEM2": 2}, week, "the window leaves the ten-day-old event out")

	// The window's edge is inclusive, as the listing's is.
	edge, err := CountInjections(ctx, db, []string{"MEM1"}, now.Add(-3*time.Hour))
	require.NoError(t, err)
	require.Equal(t, map[string]int{"MEM1": 3}, edge)

	one, err := CountInjections(ctx, db, []string{"MEM2"}, time.Time{})
	require.NoError(t, err)
	require.Equal(t, map[string]int{"MEM2": 2}, one, "only the ids asked for")

	for _, ids := range [][]string{nil, {}, {""}} {
		got, err := CountInjections(ctx, db, ids, time.Time{})
		require.NoError(t, err)
		require.Empty(t, got)
	}
}

// The SQL match is the Go one: over the shapes the recorder writes, each
// id's count is the number of events injectedItemIDs finds it in.
func TestCountInjections_AgreesWithInjectedItemIDs(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	mrInjections(t, db, now)

	want := mrGoCounts(t, db)
	got, err := CountInjections(ctx, db, []string{"MEM1", "MEM2", "MEM3", "MEM5"}, time.Time{})
	require.NoError(t, err)
	require.Equal(t, want, got)
}

// mrGoCounts counts, per id, the injection events injectedItemIDs finds it
// in, decoding each payload in Go as the utility rebuild does.
func mrGoCounts(t *testing.T, db *sql.DB) map[string]int {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), `SELECT id, item_id, payload FROM events WHERE kind = ?`, string(core.EventInjected))
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	want := map[string]int{}
	for rows.Next() {
		var id, itemID, payload string
		require.NoError(t, rows.Scan(&id, &itemID, &payload))
		if id == "01MR0000000000000000000007" {
			continue // a list with a non-string element: Go decodes none of it, SQL reads its strings
		}
		p, _ := decodeInjectedPayload(payload)
		seen := map[string]bool{}
		for _, item := range injectedItemIDs(itemID, p) {
			if !seen[item] {
				seen[item] = true
				want[item]++
			}
		}
	}
	require.NoError(t, rows.Err())
	return want
}

// Through the console's filtered handle a hidden project's injections are
// absent from the count.
func TestCountInjections_ReadsThroughTheView(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now().UTC()
	mrEvent(t, db, "01MR0000000000000000000001", core.EventInjected, "example-ops", "", `{"item_ids":["MEM1"]}`, now.Add(-time.Hour))
	mrEvent(t, db, "01MR0000000000000000000002", core.EventInjected, "example-finance", "", `{"item_ids":["MEM1"]}`, now.Add(-time.Hour))

	all, err := CountInjections(ctx, db, []string{"MEM1"}, time.Time{})
	require.NoError(t, err)
	require.Equal(t, map[string]int{"MEM1": 2}, all)
	view, err := OpenView(path, []string{"example-finance"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	seen, err := CountInjections(ctx, view, []string{"MEM1"}, time.Time{})
	require.NoError(t, err)
	require.Equal(t, map[string]int{"MEM1": 1}, seen)
}

// The all-time count is the retrieval statistics' as of their last rebuild:
// none before one, the rebuild's inject_count after, and an injection recorded
// since waits for the next. Over the shapes the recorder writes it is
// CountInjections' all-time count but for the rebuild's one difference.
func TestInjectCounts_TheRetrievalStatistics(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	mrInjections(t, db, now)
	ids := []string{"MEM1", "MEM2", "MEM3", "MEM4", "MEM5", "MEM6", ""}

	before, err := InjectCounts(ctx, db, ids)
	require.NoError(t, err)
	require.Empty(t, before, "no rebuild yet: the statistics hold nothing")

	require.NoError(t, rebuildRetrievalStats(ctx, db, now))
	got, err := InjectCounts(ctx, db, ids)
	require.NoError(t, err)
	require.Equal(t, map[string]int{"MEM1": 5, "MEM2": 3, "MEM3": 1, "MEM5": 1}, got)
	stats, err := AllRetrievalStats(ctx, db)
	require.NoError(t, err)
	for id, n := range got {
		require.Equal(t, stats[id].InjectCount, n, "the memory pages' surfaced count for %s", id)
	}

	// The event log's count, and the difference: event 3 carries MEM1 in its
	// item_id column and in its list (5, not 4), event 4 lists MEM2 twice (3,
	// not 2), and event 7's list holds a number, so the rebuild reads none of
	// it (MEM4 absent, not 1).
	logged, err := CountInjections(ctx, db, ids, time.Time{})
	require.NoError(t, err)
	require.Equal(t, map[string]int{"MEM1": 4, "MEM2": 2, "MEM3": 1, "MEM4": 1, "MEM5": 1}, logged)

	mrEvent(t, db, "01MR0000000000000000000010", core.EventInjected, "demo", "MEM6", `{}`, now)
	since, err := InjectCounts(ctx, db, ids)
	require.NoError(t, err)
	require.Equal(t, got, since, "an injection recorded since the rebuild waits for the next one")

	for _, ids := range [][]string{nil, {}, {""}} {
		none, err := InjectCounts(ctx, db, ids)
		require.NoError(t, err)
		require.Empty(t, none)
	}
}

// Through the console's filtered handle a hidden project's memory has no
// statistics, even asked for by id, while a visible memory's count is every
// injection the rebuild read, one in a hidden project's session included, as
// the memory pages show it. A window counts the visible events alone.
func TestInjectCounts_ReadsThroughTheView(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now().UTC()
	seedMemoryRowProject(t, db, "MEMOPEN", "open-memory", "example-ops", now.Add(-time.Hour))
	seedMemoryRowProject(t, db, "MEMSEALED", "sealed-memory", "example-finance", now.Add(-time.Hour))
	seedMemoryRow(t, db, "MEMGLOBAL", "global-memory", now.Add(-time.Hour))
	mrEvent(t, db, "01MR0000000000000000000001", core.EventInjected, "example-ops", "", `{"item_ids":["MEMOPEN","MEMGLOBAL"]}`, now.Add(-2*time.Hour))
	mrEvent(t, db, "01MR0000000000000000000002", core.EventInjected, "example-finance", "", `{"item_ids":["MEMSEALED","MEMGLOBAL"]}`, now.Add(-time.Hour))
	require.NoError(t, RebuildRetrievalStats(ctx, db))
	ids := []string{"MEMOPEN", "MEMSEALED", "MEMGLOBAL"}

	all, err := InjectCounts(ctx, db, ids)
	require.NoError(t, err)
	require.Equal(t, map[string]int{"MEMOPEN": 1, "MEMSEALED": 1, "MEMGLOBAL": 2}, all)
	view, err := OpenView(path, []string{"example-finance"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	seen, err := InjectCounts(ctx, view, ids)
	require.NoError(t, err)
	require.Equal(t, map[string]int{"MEMOPEN": 1, "MEMGLOBAL": 2}, seen,
		"the hidden project's memory has no row; a visible one counts every injection the rebuild read")
	windowed, err := CountInjections(ctx, view, ids, now.Add(-24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, map[string]int{"MEMOPEN": 1, "MEMGLOBAL": 1}, windowed)
}

// The memory page's count of reports naming a memory is the Mishaps
// listing's with no filter: item_ids read only where it is a list, a report
// naming a memory twice counted once, another kind's item_ids never.
func TestCountMishapsNaming_IsTheListingsCount(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	mishapFleet(t, db, now)

	tally, err := CountMishaps(ctx, db, MishapFilter{})
	require.NoError(t, err)
	for _, id := range []string{"MEM1", "MEM2", "MEM3", "MEM9"} {
		n, err := CountMishapsNaming(ctx, db, id)
		require.NoError(t, err)
		require.Equal(t, tally.ByMemory[id], n, id)
	}
	n, err := CountMishapsNaming(ctx, db, "MEM1")
	require.NoError(t, err)
	require.Equal(t, 3, n)
	n, err = CountMishapsNaming(ctx, db, "MEM3")
	require.NoError(t, err)
	require.Zero(t, n, "item_ids that is no list names nothing")
	n, err = CountMishapsNaming(ctx, db, "")
	require.NoError(t, err)
	require.Zero(t, n)
}

// Through the console's filtered handle a hidden project's reports are absent
// from the count.
func TestCountMishapsNaming_ReadsThroughTheView(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now().UTC()
	mishapAt(t, db, "01MS0000000000000000000001", "S1", "example-ops", `{"description":"shell-trap: x","type":"shell-trap","item_ids":["MEM1"]}`, now.Add(-time.Hour))
	mishapAt(t, db, "01MS0000000000000000000002", "S2", "example-finance", `{"description":"live-state: y","type":"live-state","item_ids":["MEM1"]}`, now.Add(-time.Hour))

	n, err := CountMishapsNaming(ctx, db, "MEM1")
	require.NoError(t, err)
	require.Equal(t, 2, n)
	view, err := OpenView(path, []string{"example-finance"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	n, err = CountMishapsNaming(ctx, view, "MEM1")
	require.NoError(t, err)
	require.Equal(t, 1, n)
}
