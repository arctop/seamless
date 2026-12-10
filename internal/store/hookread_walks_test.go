package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// The long reads over the event log and the index read beside the writer
// (readHandle): each answers while the writer's one connection is held, where
// on the writer it would wait for the whole hold.
func TestLongWalks_ReadBesideAHeldWriter(t *testing.T) {
	db := openTestDB(t)
	now := time.Now().UTC()
	hour := now.Add(-time.Hour)
	insertProjectEvent(t, db, core.EventInjected, "s1", "alpha", "", `{"item_ids":["M1"],"source":"recall","query":"backup"}`, hour)
	insertProjectEvent(t, db, core.EventInjected, "s2", "alpha", "", `{"item_ids":["M2"],"hook":"session-start"}`, hour)
	insertProjectEvent(t, db, core.EventMemoryRead, "s1", "alpha", "M1", "{}", hour)
	insertMishapEvent(t, db, "alpha", `{"item_ids":["M3"]}`, hour)
	stallHoldWriter(t, db)

	ctx := stallBounded(t)
	since := now.Add(-24 * time.Hour)
	reads := map[string]func() error{
		"UtilityDemandByProject": func() error {
			d, err := UtilityDemandByProject(ctx, db, now, 30*24*time.Hour)
			if err == nil {
				require.Equal(t, 2, d["alpha"].RecentEvents)
			}
			return err
		},
		"RecentMishapItemIDs": func() error {
			got, err := RecentMishapItemIDs(ctx, db, "alpha", 30*24*time.Hour)
			if err == nil {
				require.Contains(t, got, "M3")
			}
			return err
		},
		"DemandItemIDsSince": func() error {
			got, err := DemandItemIDsSince(ctx, db, since)
			if err == nil {
				require.Contains(t, got, "M1")
			}
			return err
		},
		"BriefingExposureSince": func() error {
			got, err := BriefingExposureSince(ctx, db, since)
			if err == nil {
				require.Equal(t, 1, got["M2"])
			}
			return err
		},
		"RecallMissesSince":     func() error { _, err := RecallMissesSince(ctx, db, since); return err },
		"ToolErrorsSince":       func() error { _, err := ToolErrorsSince(ctx, db, since); return err },
		"HookErrorsSince":       func() error { _, err := HookErrorsSince(ctx, db, since); return err },
		"RecallHitQueriesSince": func() error { _, err := RecallHitQueriesSince(ctx, db, since); return err },
		"BuildRetrievalReport": func() error {
			_, err := BuildRetrievalReport(ctx, db, ResolveRetrievalWindow("7d", now), 0)
			return err
		},
		"ProjectRetrievalTrend": func() error {
			_, err := ProjectRetrievalTrend(ctx, db, ResolveRetrievalWindow("7d", now), "alpha")
			return err
		},
	}
	for name, read := range reads {
		require.NoError(t, read(), "%s must not wait for the held writer", name)
	}
}

// The stats rebuild walks the event log beside the writer and takes the writer
// only for the swap: with the writer held, it gets past the walk and waits at
// the swap.
func TestRebuildRetrievalStats_WalksBesideAHeldWriter(t *testing.T) {
	db := openTestDB(t)
	insertEvent(t, db, core.EventInjected, "", `{"item_ids":["M1"],"source":"recall"}`, time.Now().UTC().Add(-time.Hour))
	release := stallHoldWriter(t, db)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := RebuildRetrievalStats(ctx, db)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "begin", "the walk ran; only the swap waited for the writer")

	release()
	require.NoError(t, RebuildRetrievalStats(context.Background(), db))
	s, found, err := GetRetrievalStat(context.Background(), db, "M1")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, 1, s.InjectCount)
}

// A project's mishaps are read on the kind index: the project index would walk
// every event of the project in the window to find the few mishaps.
func TestRecentMishapItemIDs_ReadsTheKindIndex(t *testing.T) {
	db := openTestDB(t)
	rows, err := db.Query(`EXPLAIN QUERY PLAN `+recentMishapsSQL,
		string(core.EventAgentMishap), "alpha", core.FormatTime(time.Now().UTC()))
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
		plan = append(plan, detail)
	}
	require.NoError(t, rows.Err())
	joined := strings.Join(plan, "; ")
	require.Contains(t, joined, "idx_events_kind", "plan: %s", joined)
	require.NotContains(t, joined, "idx_events_project", "plan: %s", joined)
}
