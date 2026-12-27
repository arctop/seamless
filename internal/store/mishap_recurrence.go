package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// The recurrence counts beside the mishap listing: how often the memories the
// reports named reached an agent's context (CountInjections over a window,
// InjectCounts over all time), and how many reports named one memory
// (CountMishapsNaming). A memory many reports name, surfaced often, is one
// agents saw and did not heed; one rarely surfaced is one that is not reaching
// them. Each reads the handle it is given, so on the console's filtered one a
// locked project's events, and its memories' statistics, are absent from the
// count. All are a review's numbers, with no target to judge them by, and none
// is an input to the utility score (the closed-loop utility signal counts
// query-gated demand only).

// idSet is ids without the empty ones, as the JSON array the counts read
// through json_each; ok is false when none is left.
func idSet(ids []string) (set string, ok bool, err error) {
	want := make([]string, 0, len(ids))
	for _, id := range ids {
		if id != "" {
			want = append(want, id)
		}
	}
	if len(want) == 0 {
		return "", false, nil
	}
	b, err := json.Marshal(want)
	if err != nil {
		return "", false, err
	}
	return string(b), true, nil
}

// CountInjections counts, for each of ids, the retrieval.injected events at or
// after since (zero: all time) that carried it: in the item_id column or in
// the payload's item_ids list, the match injectedItemIDs makes, read only
// where item_ids is a list of strings. An event carrying an id twice counts
// once. The match runs in SQL (json_each), never by decoding the payloads
// here: a hook injection's payload holds the context it injected, kilobytes of
// it. It still reads every injection in the window, about a second over a
// hundred thousand of them, so an all-time count reads InjectCounts instead.
// An id no event carried is absent from the map.
func CountInjections(ctx context.Context, db *sql.DB, ids []string, since time.Time) (map[string]int, error) {
	out := map[string]int{}
	set, ok, err := idSet(ids)
	if err != nil {
		return nil, fmt.Errorf("store.CountInjections: %w", err)
	}
	if !ok {
		return out, nil
	}
	from := ""
	if !since.IsZero() {
		from = core.FormatTime(since)
	}
	kind := string(core.EventInjected)
	rows, err := db.QueryContext(ctx, `WITH want(id) AS (SELECT DISTINCT value FROM json_each(?))
		SELECT x.id, COUNT(DISTINCT x.event) FROM (
			SELECT e.id AS event, e.item_id AS id FROM events e
			WHERE e.kind = ? AND e.ts >= ? AND e.item_id IN (SELECT id FROM want)
			UNION ALL
			SELECT e.id, j.value FROM events e,
				json_each(CASE WHEN json_valid(e.payload) AND json_type(e.payload, '$.item_ids') = 'array'
					THEN json_extract(e.payload, '$.item_ids') ELSE '[]' END) j
			WHERE e.kind = ? AND e.ts >= ? AND j.type = 'text' AND j.value IN (SELECT id FROM want)
		) x GROUP BY x.id`, set, kind, from, kind, from)
	if err != nil {
		return nil, fmt.Errorf("store.CountInjections: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			id string
			n  int
		)
		if err := rows.Scan(&id, &n); err != nil {
			return nil, fmt.Errorf("store.CountInjections: scan: %w", err)
		}
		out[id] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.CountInjections: %w", err)
	}
	return out, nil
}

// InjectCounts reads, for each of ids, how many times it surfaced to agents
// over all time as the retrieval statistics counted it at their last rebuild
// (retrieval_stats.inject_count, RebuildRetrievalStats): one lookup by primary
// key per id, where CountInjections would read every injection ever recorded.
// It is the count the memory pages show as surfaced to agents. An id with no
// row, or none injected, is absent from the map, so before the first rebuild
// every id is.
//
// The rebuild counts what CountInjections over all time counts but for one
// small difference: it counts an id once per entry injectedItemIDs returns, so
// an event carrying the id in its item_id column and again in its payload's
// item_ids, or twice in that list, counts it twice, where CountInjections
// counts each event once per id (and the rebuild reads none of a list that
// holds anything but strings, where CountInjections reads its strings).
//
// On the console's filtered handle the view hides retrieval_stats by item, so
// a hidden project's memories have no row. A visible memory's count is every
// injection the rebuild read, on the main handle: one surfaced in a hidden
// project's session counts there too, as on the memory pages.
func InjectCounts(ctx context.Context, db *sql.DB, ids []string) (map[string]int, error) {
	out := map[string]int{}
	set, ok, err := idSet(ids)
	if err != nil {
		return nil, fmt.Errorf("store.InjectCounts: %w", err)
	}
	if !ok {
		return out, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT item_id, inject_count FROM retrieval_stats
		WHERE item_id IN (SELECT value FROM json_each(?)) AND inject_count > 0`, set)
	if err != nil {
		return nil, fmt.Errorf("store.InjectCounts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			id string
			n  int
		)
		if err := rows.Scan(&id, &n); err != nil {
			return nil, fmt.Errorf("store.InjectCounts: scan: %w", err)
		}
		out[id] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.InjectCounts: %w", err)
	}
	return out, nil
}

// CountMishapsNaming counts the agent.mishap reports that named memoryID, all
// time: the id in the payload's item_ids, matched once at ingestion and read
// only where item_ids is a list, as ListMishaps and CountMishaps read it, so
// the count is the Mishaps listing's for the memory with no filter. A report
// naming the memory twice counts once.
func CountMishapsNaming(ctx context.Context, db *sql.DB, memoryID string) (int, error) {
	if memoryID == "" {
		return 0, nil
	}
	var n int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events e
		WHERE e.kind = ? AND instr(e.payload, ?) > 0 AND EXISTS (SELECT 1 FROM json_each(
			CASE WHEN json_valid(e.payload) AND json_type(e.payload, '$.item_ids') = 'array'
				THEN json_extract(e.payload, '$.item_ids') ELSE '[]' END) j
			WHERE j.type = 'text' AND j.value = ?)`,
		string(core.EventAgentMishap), spelledInJSON(memoryID), memoryID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store.CountMishapsNaming: %w", err)
	}
	return n, nil
}
