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

// mishapAt writes an agent.mishap row with a chosen id, session and time.
func mishapAt(t *testing.T, db *sql.DB, id, session, project, payload string, ts time.Time) {
	t.Helper()
	_, err := db.ExecContext(context.Background(), `
		INSERT INTO events (id, ts, kind, session_id, project_slug, item_id, payload)
		VALUES (?, ?, ?, ?, ?, '', ?)`,
		id, core.FormatTime(ts), string(core.EventAgentMishap), session, project, payload)
	require.NoError(t, err)
}

// mishapFleet seeds the listing's fixture: typed reports, reports from before
// types (a description alone, and one with item_ids), a prefix-shaped old
// report with no recorded type, a type outside the vocabulary, degenerate
// payloads, another kind's event, and a report outside a 7-day window.
func mishapFleet(t *testing.T, db *sql.DB, now time.Time) {
	t.Helper()
	h := func(n int) time.Time { return now.Add(-time.Duration(n) * time.Hour) }
	mishapAt(t, db, "01MS0000000000000000000001", "S1", "demo", `{"description":"shell-trap: a bare == died","type":"shell-trap","item_ids":["MEM1"]}`, h(1))
	mishapAt(t, db, "01MS0000000000000000000002", "S1", "demo", `{"description":"shell-trap: unquoted var","type":"shell-trap","item_ids":["MEM1","MEM1"]}`, h(2))
	mishapAt(t, db, "01MS0000000000000000000003", "S2", "demo", `{"description":"wrong target: the main clone","type":"wrong-target","item_ids":["MEM2"]}`, h(3))
	mishapAt(t, db, "01MS0000000000000000000004", "S2", "", `{"description":"live-state: restarted the daemon","type":"live-state"}`, h(4))
	// Old reports: only a description; a description with item_ids; one
	// whose text opens like a prefix but carries no recorded type.
	mishapAt(t, db, "01MS0000000000000000000005", "S3", "demo", `{"description":"pkill matched the live daemon"}`, h(5))
	mishapAt(t, db, "01MS0000000000000000000006", "S3", "demo", `{"description":"violated chroma-boot-race","item_ids":["MEM1"]}`, h(6))
	mishapAt(t, db, "01MS0000000000000000000007", "S3", "other", `{"description":"other: written before types"}`, h(7))
	// A type outside the vocabulary and a non-string one read as untyped.
	mishapAt(t, db, "01MS0000000000000000000008", "S4", "other", `{"description":"odd","type":"not-a-type"}`, h(8))
	mishapAt(t, db, "01MS0000000000000000000009", "S4", "other", `{"description":"odder","type":7,"item_ids":"MEM3"}`, h(9))
	mishapAt(t, db, "01MS0000000000000000000010", "S4", "other", `{}`, h(10))
	mishapAt(t, db, "01MS0000000000000000000011", "S4", "other", `not json`, h(11))
	// Outside a 7-day window.
	mishapAt(t, db, "01MS0000000000000000000012", "S5", "demo", `{"description":"fabricated: a made-up flag","type":"fabricated","item_ids":["MEM2"]}`, now.AddDate(0, 0, -8))
	// Another kind is never a mishap.
	_, err := db.ExecContext(context.Background(), `INSERT INTO events (id, ts, kind, session_id, project_slug, item_id, payload)
		VALUES ('01EV0000000000000000000001', ?, 'session.ended', 'S1', 'demo', '', '{"type":"shell-trap","item_ids":["MEM1"]}')`,
		core.FormatTime(h(1)))
	require.NoError(t, err)
}

func mishapIDs(rs []MishapReport) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.ID)
	}
	return out
}

func TestListMishaps_FiltersAndOrder(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	mishapFleet(t, db, now)
	id := func(n string) string { return "01MS00000000000000000000" + n }

	all, err := ListMishaps(ctx, db, MishapFilter{})
	require.NoError(t, err)
	require.Equal(t, []string{id("01"), id("02"), id("03"), id("04"), id("05"), id("06"), id("07"), id("08"), id("09"),
		id("10"), id("11"), id("12")}, mishapIDs(all), "every report, newest first, and no other kind")

	// Old reports read with no type and their text unchanged.
	byID := map[string]MishapReport{}
	for _, r := range all {
		byID[r.ID] = r
	}
	require.Equal(t, MishapReport{ID: id("05"), At: now.Add(-5 * time.Hour), SessionID: "S3", Project: "demo",
		Description: "pkill matched the live daemon"}, byID[id("05")])
	require.Equal(t, MishapReport{ID: id("06"), At: now.Add(-6 * time.Hour), SessionID: "S3", Project: "demo",
		Description: "violated chroma-boot-race", ItemIDs: []string{"MEM1"}}, byID[id("06")])
	require.Equal(t, core.MishapType(""), byID[id("07")].Type, "a prefix in the text is not a recorded type")
	require.Equal(t, "other: written before types", byID[id("07")].Description)
	require.Equal(t, core.MishapType(""), byID[id("08")].Type, "a type outside the vocabulary reads as none")
	require.Equal(t, core.MishapType(""), byID[id("09")].Type)
	require.Empty(t, byID[id("09")].ItemIDs, "item_ids that is no list names nothing")
	require.Equal(t, MishapReport{ID: id("11"), At: now.Add(-11 * time.Hour), SessionID: "S4", Project: "other"}, byID[id("11")],
		"an unreadable payload keeps its row, with no text")
	require.Equal(t, core.MishapShellTrap, byID[id("01")].Type)
	require.Equal(t, "shell-trap: a bare == died", byID[id("01")].Description, "the stored description keeps its prefix")

	for _, tc := range []struct {
		name string
		f    MishapFilter
		want []string
	}{
		{"one type", MishapFilter{Type: "shell-trap"}, []string{id("01"), id("02")}},
		{"untyped", MishapFilter{Type: core.MishapUntyped}, []string{id("05"), id("06"), id("07"), id("08"), id("09"), id("10"), id("11")}},
		{"a project", MishapFilter{Project: "demo", ByProject: true}, []string{id("01"), id("02"), id("03"), id("05"), id("06"), id("12")}},
		{"the global scope", MishapFilter{ByProject: true}, []string{id("04")}},
		{"a window", MishapFilter{Since: now.AddDate(0, 0, -7), Type: "fabricated"}, nil},
		{"a type, a project and a window", MishapFilter{Type: "wrong-target", Project: "demo", ByProject: true, Since: now.AddDate(0, 0, -7)},
			[]string{id("03")}},
		{"a limit", MishapFilter{Limit: 2}, []string{id("01"), id("02")}},
		{"no such project", MishapFilter{Project: "nowhere", ByProject: true}, nil},
		{"a hazard", MishapFilter{Hazard: "high"}, []string{id("03"), id("12")}},
		{"the critical hazard", MishapFilter{Hazard: "critical"}, []string{id("04")}},
		{"a hazard no report has", MishapFilter{Hazard: "moderate"}, nil},
		{"unrated", MishapFilter{Hazard: core.MishapUnrated}, []string{id("05"), id("06"), id("07"), id("08"), id("09"), id("10"), id("11")}},
		{"a hazard and its type", MishapFilter{Hazard: "low", Type: "shell-trap"}, []string{id("01"), id("02")}},
		{"a hazard and another's type", MishapFilter{Hazard: "high", Type: "shell-trap"}, nil},
		{"until, exclusive", MishapFilter{Since: now.Add(-6 * time.Hour), Until: now.Add(-4 * time.Hour)}, []string{id("05"), id("06")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ListMishaps(ctx, db, tc.f)
			require.NoError(t, err)
			require.Equal(t, tc.want, nilIfEmpty(mishapIDs(got)))
		})
	}

	_, err = ListMishaps(ctx, db, MishapFilter{Type: "shell_trap"})
	require.ErrorContains(t, err, `invalid mishap type "shell_trap"`, "a filter takes the slug, never a spelling of it")
	_, err = ListMishaps(ctx, db, MishapFilter{Hazard: "severe"})
	require.ErrorContains(t, err, `invalid mishap hazard "severe"`)
}

// The stamps are every report the filter selects, oldest first, past any
// limit, each with its scope and its type as the listing reads it.
func TestListMishapStamps(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	mishapFleet(t, db, now)

	got, err := ListMishapStamps(ctx, db, MishapFilter{Limit: 1})
	require.NoError(t, err)
	require.Len(t, got, 12, "the stamps ignore the limit")
	require.Equal(t, MishapStamp{ID: "01MS0000000000000000000012", At: now.AddDate(0, 0, -8), Project: "demo", Type: core.MishapFabricated}, got[0], "oldest first")
	require.Equal(t, MishapStamp{ID: "01MS0000000000000000000001", At: now.Add(-time.Hour), Project: "demo", Type: core.MishapShellTrap}, got[11])
	types := map[core.MishapType]int{}
	for _, st := range got {
		types[st.Type]++
	}
	require.Equal(t, map[core.MishapType]int{"shell-trap": 2, "wrong-target": 1, "live-state": 1, "fabricated": 1, "": 7}, types,
		"a type outside the vocabulary, a non-string one and none at all read as none")

	got, err = ListMishapStamps(ctx, db, MishapFilter{Hazard: "high", Since: now.AddDate(0, 0, -7)})
	require.NoError(t, err)
	require.Equal(t, []MishapStamp{{ID: "01MS0000000000000000000003", At: now.Add(-3 * time.Hour), Project: "demo", Type: core.MishapWrongTarget}}, got)

	_, err = ListMishapStamps(ctx, db, MishapFilter{Type: "bogus"})
	require.ErrorContains(t, err, "store.ListMishapStamps")
}

// The first report is the scope's oldest, whatever the window and kind.
func TestFirstMishapAt(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	_, ok, err := FirstMishapAt(ctx, db, MishapFilter{})
	require.NoError(t, err)
	require.False(t, ok, "no report, no first one")

	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	mishapFleet(t, db, now)
	for _, tc := range []struct {
		name string
		f    MishapFilter
		want time.Time
	}{
		{"every scope", MishapFilter{}, now.AddDate(0, 0, -8)},
		{"the window and kind aside", MishapFilter{Since: now.Add(-time.Hour), Type: "shell-trap", Hazard: "low"}, now.AddDate(0, 0, -8)},
		{"one project", MishapFilter{Project: "other", ByProject: true}, now.Add(-11 * time.Hour)},
		{"the global scope", MishapFilter{ByProject: true}, now.Add(-4 * time.Hour)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok, err := FirstMishapAt(ctx, db, tc.f)
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, tc.want, got)
		})
	}
	_, ok, err = FirstMishapAt(ctx, db, MishapFilter{Project: "nowhere", ByProject: true})
	require.NoError(t, err)
	require.False(t, ok)
}

func TestCountMishaps_ByTypeAndByMemory(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	mishapFleet(t, db, now)

	got, err := CountMishaps(ctx, db, MishapFilter{})
	require.NoError(t, err)
	require.Equal(t, map[core.MishapType]int{"shell-trap": 2, "wrong-target": 1, "live-state": 1, "fabricated": 1, "": 7}, got.ByType)
	require.Equal(t, map[string]int{"MEM1": 3, "MEM2": 2}, got.ByMemory,
		"a report naming a memory twice counts once; another kind's item_ids never count")

	// The type filter narrows the memories block, never the chips.
	got, err = CountMishaps(ctx, db, MishapFilter{Type: "shell-trap", Since: now.AddDate(0, 0, -7)})
	require.NoError(t, err)
	require.Equal(t, map[core.MishapType]int{"shell-trap": 2, "wrong-target": 1, "live-state": 1, "": 7}, got.ByType)
	require.Equal(t, map[string]int{"MEM1": 2}, got.ByMemory)

	got, err = CountMishaps(ctx, db, MishapFilter{Type: core.MishapUntyped})
	require.NoError(t, err)
	require.Equal(t, map[string]int{"MEM1": 1}, got.ByMemory, "the old report's item_ids still link")

	got, err = CountMishaps(ctx, db, MishapFilter{Project: "nowhere", ByProject: true})
	require.NoError(t, err)
	require.Empty(t, got.ByType)
	require.Empty(t, got.ByMemory)

	_, err = CountMishaps(ctx, db, MishapFilter{Type: "bogus"})
	require.Error(t, err)

	// The hazard filter narrows the memories block, never the chips, as the
	// type filter does.
	got, err = CountMishaps(ctx, db, MishapFilter{Hazard: "high"})
	require.NoError(t, err)
	require.Equal(t, map[core.MishapType]int{"shell-trap": 2, "wrong-target": 1, "live-state": 1, "fabricated": 1, "": 7}, got.ByType)
	require.Equal(t, map[string]int{"MEM2": 2}, got.ByMemory)

	// A prior window: Since and Until together, the kind filters aside.
	byType, err := CountMishapTypes(ctx, db, MishapFilter{Since: now.AddDate(0, 0, -14), Until: now.AddDate(0, 0, -7), Type: "shell-trap"})
	require.NoError(t, err)
	require.Equal(t, map[core.MishapType]int{"fabricated": 1}, byType)
}

// Through the console's filtered handle a hidden project's reports are simply
// absent, from the rows and from every count.
func TestMishaps_ReadThroughTheView(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now().UTC()
	mishapAt(t, db, "01MS0000000000000000000001", "S1", "example-ops", `{"description":"shell-trap: x","type":"shell-trap","item_ids":["MEM1"]}`, now.Add(-time.Hour))
	mishapAt(t, db, "01MS0000000000000000000002", "S2", "example-finance", `{"description":"live-state: y","type":"live-state","item_ids":["MEM2"]}`, now.Add(-time.Hour))

	view, err := OpenView(path, []string{"example-finance"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	rows, err := ListMishaps(ctx, view, MishapFilter{})
	require.NoError(t, err)
	require.Equal(t, []string{"01MS0000000000000000000001"}, mishapIDs(rows))
	rows, err = ListMishaps(ctx, view, MishapFilter{Project: "example-finance", ByProject: true})
	require.NoError(t, err)
	require.Empty(t, rows)
	tally, err := CountMishaps(ctx, view, MishapFilter{})
	require.NoError(t, err)
	require.Equal(t, map[core.MishapType]int{"shell-trap": 1}, tally.ByType)
	require.Equal(t, map[string]int{"MEM1": 1}, tally.ByMemory)
}

// A typed report reads the attribution recorded beside its type. A report
// read as untyped reads none, its text keeping the parenthetical, and a
// report recorded before attributions existed is not re-read from its text.
func TestListMishaps_ReadsTheAttribution(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	id := func(n string) string { return "01MS00000000000000000000" + n }
	mishapAt(t, db, id("01"), "S1", "demo", `{"description":"skipped-step (agent rg2): committed early","type":"skipped-step","attribution":"agent rg2"}`, now.Add(-time.Hour))
	mishapAt(t, db, id("02"), "S1", "demo", `{"description":"future-type (agent rg2): x","type":"future-type","attribution":"agent rg2"}`, now.Add(-2*time.Hour))
	mishapAt(t, db, id("03"), "S1", "demo", `{"description":"stray-file: odd","type":"stray-file","attribution":7}`, now.Add(-3*time.Hour))
	mishapAt(t, db, id("04"), "S1", "demo", `{"description":"shell-trap (agent rg2): written before attributions"}`, now.Add(-4*time.Hour))

	rows, err := ListMishaps(ctx, db, MishapFilter{})
	require.NoError(t, err)
	require.Equal(t, []string{id("01"), id("02"), id("03"), id("04")}, mishapIDs(rows))
	require.Equal(t, core.MishapSkippedStep, rows[0].Type)
	require.Equal(t, "agent rg2", rows[0].Attribution)
	require.Equal(t, "skipped-step (agent rg2): committed early", rows[0].Description, "the description keeps its prefix")
	require.Empty(t, rows[1].Type, "a type outside the vocabulary reads as none")
	require.Empty(t, rows[1].Attribution, "and so does the attribution its prefix carried")
	require.Equal(t, "future-type (agent rg2): x", rows[1].Description)
	require.Equal(t, core.MishapStrayFile, rows[2].Type)
	require.Empty(t, rows[2].Attribution, "an attribution that is no string names no one")
	require.Empty(t, rows[3].Type, "no backfill: an old report stays untyped")
	require.Empty(t, rows[3].Attribution)
}

// A reader whose vocabulary lacks a type, as a release from before it does,
// counts a report of that type as untyped: in its rows, its chips and its
// untyped filter. The stored word never makes a type; the vocabulary does.
func TestMishaps_AReaderWithoutATypeCountsItUntyped(t *testing.T) {
	saved := core.MishapTypes
	t.Cleanup(func() { core.MishapTypes = saved })
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	mishapAt(t, db, "01MS0000000000000000000001", "S1", "demo",
		`{"description":"stray-file (agent rg2): left a dump","type":"stray-file","attribution":"agent rg2"}`, now.Add(-time.Hour))
	mishapAt(t, db, "01MS0000000000000000000002", "S1", "demo", `{"description":"shell-trap: quoting","type":"shell-trap"}`, now.Add(-2*time.Hour))

	core.MishapTypes = []core.MishapType{core.MishapShellTrap, core.MishapWrongTarget, core.MishapLiveState,
		core.MishapIgnoredWarning, core.MishapFabricated, core.MishapOther}
	rows, err := ListMishaps(ctx, db, MishapFilter{})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Empty(t, rows[0].Type)
	require.Empty(t, rows[0].Attribution)
	require.Equal(t, "stray-file (agent rg2): left a dump", rows[0].Description)
	tally, err := CountMishaps(ctx, db, MishapFilter{})
	require.NoError(t, err)
	require.Equal(t, map[core.MishapType]int{"shell-trap": 1, "": 1}, tally.ByType)
	untyped, err := ListMishaps(ctx, db, MishapFilter{Type: core.MishapUntyped})
	require.NoError(t, err)
	require.Equal(t, []string{"01MS0000000000000000000001"}, mishapIDs(untyped))
	_, err = ListMishaps(ctx, db, MishapFilter{Type: "stray-file"})
	require.ErrorContains(t, err, `invalid mishap type "stray-file"`, "a filter word it does not know is refused")

	// This release knows the type.
	core.MishapTypes = saved
	rows, err = ListMishaps(ctx, db, MishapFilter{})
	require.NoError(t, err)
	require.Equal(t, core.MishapStrayFile, rows[0].Type)
	require.Equal(t, "agent rg2", rows[0].Attribution)
}
