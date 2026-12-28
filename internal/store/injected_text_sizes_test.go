package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
)

func TestInjectedTextOverride(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	got, found, err := InjectedTextOverride(ctx, db)
	require.NoError(t, err)
	require.False(t, found)
	require.Nil(t, got.Days)

	// 0 is a choice of its own: every text, whatever the config file says. No
	// days is one too, a reset that waits.
	at := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	for _, days := range []*int{new(0), new(config.MinInjectedTextDays), nil, new(365)} {
		want := config.InjectedTextOverride{Days: days, Was: 90, ChosenAt: at}
		require.NoError(t, SetInjectedTextOverride(ctx, db, want))
		got, found, err = InjectedTextOverride(ctx, db)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, want, got)
	}
	for _, bad := range []int{-1, 1, config.MinInjectedTextDays - 1, 1 << 40} {
		for _, o := range []config.InjectedTextOverride{{Days: new(bad), ChosenAt: at}, {Days: new(90), Was: bad, ChosenAt: at}} {
			require.ErrorContains(t, SetInjectedTextOverride(ctx, db, o), "gardener.injected_text_days")
		}
	}
	require.ErrorContains(t, SetInjectedTextOverride(ctx, db, config.InjectedTextOverride{Days: new(90)}), "when it was made")
	got, _, err = InjectedTextOverride(ctx, db)
	require.NoError(t, err)
	require.Equal(t, new(365), got.Days, "a refused one leaves the row as it was")

	// A row nobody here wrote is an error, never "no choice".
	for _, raw := range []string{`{"days":1,"was":0,"chosen_at":"2026-12-28T12:00:00Z"}`, `{"days":90}`, `{"days":90,"was":0,"chosen_at":"soon"}`,
		`{"days":"90","was":0,"chosen_at":"2026-12-28T12:00:00Z"}`, `{}`, `{`} {
		require.NoError(t, SetSetting(ctx, db, SettingInjectedTextConfig, raw))
		_, _, err = InjectedTextOverride(ctx, db)
		require.Error(t, err, raw)
	}
	require.NoError(t, ClearInjectedTextOverride(ctx, db))
	require.NoError(t, ClearInjectedTextOverride(ctx, db))
	_, found, err = InjectedTextOverride(ctx, db)
	require.NoError(t, err)
	require.False(t, found)
}

// putInjection records an injection at ts whose stored text is size bytes long,
// quotes included.
func putInjection(t *testing.T, db *sql.DB, id string, ts time.Time, size int, more string) {
	t.Helper()
	_, err := db.ExecContext(context.Background(), `INSERT INTO events (id, ts, kind, payload) VALUES (?, ?, ?, ?)`, id, core.FormatTime(ts),
		string(core.EventInjected), fmt.Sprintf(`{"hook":"session-start","content":%q,"item_ids":["M1"]%s}`, strings.Repeat("x", size-2), more))
	require.NoError(t, err)
}

func sizesOf(t *testing.T, db *sql.DB) InjectedTextSizes {
	t.Helper()
	z, found, err := ReadInjectedTextSizes(context.Background(), db)
	require.NoError(t, err)
	require.True(t, found)
	return z
}

// The count holds each closed day once, only what the retention may remove, and
// goes on from where it stopped.
func TestCountInjectedText_ByDay(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	noon := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	_, found, err := ReadInjectedTextSizes(ctx, db)
	require.NoError(t, err)
	require.False(t, found, "nothing counted yet")

	putInjection(t, db, "01A", noon.AddDate(0, 0, -3), 100, "")
	putInjection(t, db, "01B", noon.AddDate(0, 0, -3).Add(time.Hour), 50, "")
	putInjection(t, db, "01C", noon.AddDate(0, 0, -1), 10, "")
	putInjection(t, db, "01D", noon.Add(-time.Hour), 1000, "")
	putInjection(t, db, "01E", noon.AddDate(0, 0, -1), 5000, `,"item_ids_exact":false`) // cut short: it stays, so it is not counted
	require.NoError(t, CountInjectedText(ctx, db, noon, time.Time{}))
	want := InjectedTextSizes{Through: noon.Truncate(24 * time.Hour), Days: map[string]int64{"2026-12-25": 150, "2026-12-27": 10}}
	require.Equal(t, want, sizesOf(t, db), "a day still running is not in it")

	// Within the day it reads nothing again.
	putInjection(t, db, "01F", noon.AddDate(0, 0, -1), 7, "")
	require.NoError(t, CountInjectedText(ctx, db, noon.Add(time.Hour), time.Time{}))
	require.Equal(t, want, sizesOf(t, db))

	// The next day adds the one that closed.
	next := noon.AddDate(0, 0, 1)
	require.NoError(t, CountInjectedText(ctx, db, next, time.Time{}))
	want.Through = next.Truncate(24 * time.Hour)
	want.Days["2026-12-28"] = 1000
	require.Equal(t, want, sizesOf(t, db))

	// Text removed up to the middle of a day: the days before it are gone and
	// that day is counted again.
	_, err = db.ExecContext(ctx, `UPDATE events SET payload = json_remove(payload, '$.content') WHERE id IN ('01A', '01C')`)
	require.NoError(t, err)
	require.NoError(t, CountInjectedText(ctx, db, next, noon.AddDate(0, 0, -1).Add(time.Minute)))
	require.Equal(t, map[string]int64{"2026-12-27": 7, "2026-12-28": 1000}, sizesOf(t, db).Days)

	// A row that does not decode is none, and the next count replaces it.
	require.NoError(t, SetSetting(ctx, db, SettingInjectedTextSizes, "{"))
	_, found, err = ReadInjectedTextSizes(ctx, db)
	require.NoError(t, err)
	require.False(t, found)
	require.NoError(t, CountInjectedText(ctx, db, next, time.Time{}))
	require.Equal(t, map[string]int64{"2026-12-25": 50, "2026-12-27": 7, "2026-12-28": 1000}, sizesOf(t, db).Days)
}

// steady is a count of days closed days with perDay bytes each.
func steady(days int, perDay int64) InjectedTextSizes {
	z := InjectedTextSizes{Through: time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC), Days: map[string]int64{}}
	for i := 1; i <= days; i++ {
		z.Days[z.Through.AddDate(0, 0, -i).Format(time.DateOnly)] = perDay
	}
	return z
}

func TestInjectedTextSizes_Estimate(t *testing.T) {
	for _, tc := range []struct {
		name string
		z    InjectedTextSizes
		days int
		want InjectedTextEstimate
	}{
		{"everything kept", steady(200, 10), 0, InjectedTextEstimate{Now: 2000}},
		// In a year: 2000 + 3650 with everything kept, and 90 days' worth with 90.
		{"older than the age goes", steady(200, 10), 90, InjectedTextEstimate{Now: 2000, Deletes: 1100, Saves: 4750}},
		{"nothing is that old yet", steady(200, 10), 365, InjectedTextEstimate{Now: 2000, Saves: 2000}},
		// Of today's text, 135 days' worth is still under 500 days old in a year.
		{"longer than a year", steady(200, 10), 500, InjectedTextEstimate{Now: 2000, Saves: 650}},
		{"longer than there is any", steady(200, 10), 1000, InjectedTextEstimate{Now: 2000}},
		{"under a week: what goes, and no pace", steady(6, 10), 30, InjectedTextEstimate{Now: 60}},
		{"nothing at all", InjectedTextSizes{Through: time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)}, 30, InjectedTextEstimate{}},
	} {
		t.Run(tc.name, func(t *testing.T) { require.Equal(t, tc.want, tc.z.Estimate(tc.days)) })
	}
}

// The pace is that of the last 30 closed days, quiet ones included, and there
// is none before a week has closed.
func TestInjectedTextSizes_PerDay(t *testing.T) {
	_, known := steady(6, 10).PerDay()
	require.False(t, known)
	n, known := steady(7, 10).PerDay()
	require.True(t, known)
	require.Equal(t, int64(10), n)
	z := steady(200, 10)
	for i := 31; i <= 200; i++ {
		z.Days[z.Through.AddDate(0, 0, -i).Format(time.DateOnly)] = 100_000
	}
	n, _ = z.PerDay()
	require.Equal(t, int64(10), n, "what came before the last 30 days does not count")
	for i := 1; i <= 15; i++ {
		delete(z.Days, z.Through.AddDate(0, 0, -i).Format(time.DateOnly))
	}
	n, _ = z.PerDay()
	require.Equal(t, int64(5), n, "a quiet day is a day")
	raw, err := json.Marshal(steady(400, 1<<40))
	require.NoError(t, err)
	require.Less(t, len(raw), 16<<10, "a year of a busy log is a small row")
}
