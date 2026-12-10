package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// insertRecallHit writes one recall hit on memory item in project, by
// session, at ts: a demand event the utility walk counts.
func insertRecallHit(t *testing.T, db *sql.DB, session, project, item string, ts time.Time) {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	_, err = db.ExecContext(context.Background(), `INSERT INTO events (id, ts, kind, session_id, project_slug, item_id, payload)
		VALUES (?, ?, ?, ?, ?, '', ?)`, id, core.FormatTime(ts), string(core.EventInjected), session, project,
		`{"item_ids":["`+item+`"],"source":"recall"}`)
	require.NoError(t, err)
}

// utilityRow is the Settings payload's row for project, nil when it has none.
func utilityRow(data settingsData, project string) *utilityProjectRow {
	for i := range data.UtilityRows {
		if data.UtilityRows[i].Project == project {
			return &data.UtilityRows[i]
		}
	}
	return nil
}

// The Settings page shows each scope's demand as the gardener last counted it
// (store.GetUtilityDemand), and walks the event log itself only while there
// is no count: a walk per request took over a second on a database of about
// 190,000 events, and past seam's 5 seconds with a few requests at once.
func TestSettingsUtility_ShowsTheGardenersCount(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = store.EnsureProject(ctx, db, "seamless", "seamless")
	require.NoError(t, err)
	svc, err := New(Config{DB: db, APIKey: testKey, BriefingCfg: config.Defaults().Briefing})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)

	now := time.Now().UTC()
	for i, sess := range []string{"s1", "s2", "s3"} {
		insertRecallHit(t, db, sess, "seamless", "M"+string(rune('0'+i)), now.Add(-time.Hour))
	}

	// No count yet: the page counts the events itself, and names no pass.
	var data settingsData
	getJSON(t, mux, "/console/settings?format=json", &data)
	row := utilityRow(data, "seamless")
	require.NotNil(t, row)
	require.Equal(t, 3, row.RecentEvents)
	require.Equal(t, 3, row.RecentMemories)
	require.Nil(t, data.UtilityCountedAt)

	// The gardener's count wins, whatever the event log says since.
	counted := now.Add(-time.Hour).Truncate(time.Second)
	require.NoError(t, store.SetUtilityDemand(ctx, db, store.UtilityDemandCount{CountedAt: counted,
		Projects: map[string]store.UtilityProjectDemand{
			"seamless": {Earliest: now.Add(-20 * 24 * time.Hour), RecentEvents: 25, RecentMemories: 12},
			"":         {Earliest: now.Add(-2 * 24 * time.Hour), RecentEvents: 1, RecentMemories: 1},
		}}))
	insertRecallHit(t, db, "s4", "seamless", "M9", now)
	data = settingsData{}
	getJSON(t, mux, "/console/settings?format=json", &data)
	row = utilityRow(data, "seamless")
	require.NotNil(t, row)
	require.Equal(t, 25, row.RecentEvents, "the count, not the four events in the log")
	require.Equal(t, 12, row.RecentMemories)
	require.Equal(t, 20, row.AgeDays)
	require.Equal(t, "armed", row.Status, "ready by the count, not latched yet")
	global := utilityRow(data, "")
	require.NotNil(t, global)
	require.Equal(t, 1, global.RecentEvents)
	require.NotNil(t, data.UtilityCountedAt)
	require.True(t, counted.Equal(*data.UtilityCountedAt))

	// The Ranking card says when the gardener counted.
	req := httptest.NewRequest(http.MethodGet, "/console/settings?s=engine", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	page := do(mux, req)
	require.Equal(t, http.StatusOK, page.Code)
	require.Contains(t, page.Body.String(), "The gardener counted these uses at its last pass, 1h ago.")
}

// A locked project's demand is in the gardener's count, which is over the
// whole event log, but a request that does not read the project shows its
// row without it, as a walk through that request's handle would; a browser
// the project is unlocked for reads it.
func TestSettingsUtility_ALockedProjectsCountStaysLocked(t *testing.T) {
	lc := newLockedConsole(t)
	ctx := context.Background()
	now := time.Now().UTC()
	counted := now.Add(-time.Minute).Truncate(time.Second)
	require.NoError(t, store.SetUtilityDemand(ctx, lc.db, store.UtilityDemandCount{CountedAt: counted,
		Projects: map[string]store.UtilityProjectDemand{
			lockedSlug: {Earliest: now.Add(-30 * 24 * time.Hour), RecentEvents: 41, RecentMemories: 17},
			openSlug:   {Earliest: now.Add(-3 * 24 * time.Hour), RecentEvents: 7, RecentMemories: 3},
		}}))
	// Latched, so the locked project has a row (its activation state) whatever
	// the request reads.
	require.NoError(t, store.SetUtilityActivation(ctx, lc.db, store.UtilityActivation{
		Projects: map[string]store.UtilityProjectState{lockedSlug: {ReadyAt: &counted}}}))

	var data settingsData
	getJSONVia(t, lc, "/console/settings?format=json", &data)
	locked := utilityRow(data, lockedSlug)
	require.NotNil(t, locked)
	require.Equal(t, "active", locked.Status)
	require.Zero(t, locked.RecentEvents, "the key reads the base handle: the locked project's demand is not there")
	require.Zero(t, locked.RecentMemories)
	require.Zero(t, locked.AgeDays)
	open := utilityRow(data, openSlug)
	require.NotNil(t, open)
	require.Equal(t, 7, open.RecentEvents)

	cookie := lc.unlockByTerminal(t)
	code, body := lc.get(t, "/console/settings?format=json", cookie)
	require.Equal(t, http.StatusOK, code)
	data = settingsData{}
	require.NoError(t, json.Unmarshal([]byte(body), &data))
	locked = utilityRow(data, lockedSlug)
	require.NotNil(t, locked)
	require.Equal(t, 41, locked.RecentEvents, "unlocked, the browser reads the count")
	require.Equal(t, 17, locked.RecentMemories)
}
