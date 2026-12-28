package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// injectedTextConsole is a console over an install whose config file keeps the
// text for days, 0 for no age.
func injectedTextConsole(t *testing.T, days int) (*sql.DB, *http.ServeMux) {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	svc, err := New(Config{DB: db, Events: events.NewRecorder(db), APIKey: testKey, Level: "basic",
		GardenerCfg: config.Gardener{IntervalMinutes: 60, InjectedTextDays: days}})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	return db, mux
}

// countedText stores a count of days closed days with perDay bytes each.
func countedText(t *testing.T, db *sql.DB, days int, perDay int64) {
	t.Helper()
	z := store.InjectedTextSizes{Through: time.Now().UTC().Truncate(24 * time.Hour), Days: map[string]int64{}}
	for i := 1; i <= days; i++ {
		z.Days[z.Through.AddDate(0, 0, -i).Format(time.DateOnly)] = perDay
	}
	raw, err := json.Marshal(z)
	require.NoError(t, err)
	require.NoError(t, store.SetSetting(context.Background(), db, store.SettingInjectedTextSizes, string(raw)))
}

// injectedTextCard is the card as text and, by the row's days, each row's.
func injectedTextCard(t *testing.T, mux *http.ServeMux) (card string, rows map[string]string) {
	t.Helper()
	page := html.UnescapeString(getPeek(t, mux, "/console/settings?s=backups").Body.String())
	card = regexp.MustCompile(`(?s)<article class="card bk-card" id="injected-text".*?</article>`).FindString(page)
	require.NotEmpty(t, card, "the card renders, also with no backup service")
	rows = map[string]string{}
	for _, m := range regexp.MustCompile(`(?s)<li class="bk-row[^"]*" data-injected-days="(\d+)">(.*?)</li>`).FindAllStringSubmatch(card, -1) {
		rows[m[1]] = m[2]
	}
	return card, rows
}

// Each choice says what it deletes now and saves in a year, from the install's
// own count; the one in force says so, and one that deletes asks first.
func TestInjectedTextCard_EstimatesFromTheInstallsOwnCount(t *testing.T) {
	db, mux := injectedTextConsole(t, 0)

	card, rows := injectedTextCard(t, mux)
	require.Contains(t, card, "Seamless counts this text within the hour")
	require.Len(t, rows, 5)
	require.Contains(t, rows["0"], ">In use<", "nothing is deleted until the owner chooses")
	require.NotContains(t, card, "<span>deletes ", "no number is made up before there is a count")
	require.Contains(t, rows["90"], `data-confirm="Delete text older than 90 days? For a day you can take it back; after that only a backup can.`)
	require.Contains(t, card, `<span class="src-chip is-file">`)

	countedText(t, db, 3, 1<<20)
	card, rows = injectedTextCard(t, mux)
	require.Contains(t, card, "3.0 MB now")
	require.Contains(t, card, "There is not yet a week to estimate a year from.")
	require.NotContains(t, card, "in a year</span>")
	require.Contains(t, rows["30"], "deletes nothing yet")

	countedText(t, db, 200, 1<<20)
	card, rows = injectedTextCard(t, mux)
	require.Contains(t, card, "200.0 MB now")
	require.Contains(t, card, "About 1.0 MB a day comes in here, which makes about 565.0 MB in a year")
	for days, want := range map[string][2]string{
		"30": {"about 170.0 MB", "about 535.0 MB"}, "90": {"about 110.0 MB", "about 475.0 MB"},
		"180": {"about 20.0 MB", "about 385.0 MB"}, "365": {"nothing yet", "about 200.0 MB"}, "0": {"nothing", "nothing"},
	} {
		require.Contains(t, rows[days], "<span>deletes "+want[0]+"</span><span>saves "+want[1]+" in a year</span>", days)
		require.Equal(t, strings.HasPrefix(want[0], "about"), strings.Contains(rows[days], "data-confirm="), "%s: it asks when it deletes", days)
	}
	require.Contains(t, rows["90"], `data-confirm="Delete about 110.0 MB of text older than 90 days? For a day you can take it back; after that only a backup can.`)
	require.Equal(t, 1, strings.Count(card, ">In use<"))
}

// injectedTextPost posts to one of the card's two routes and answers what the
// page then says.
func injectedTextPost(t *testing.T, mux *http.ServeMux, path, body string) (notice, failed string) {
	t.Helper()
	rr := postForm(mux, "/console/settings/injected-text"+path, body)
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	u, err := url.Parse(rr.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "backups", u.Query().Get("s"))
	require.Equal(t, "injected-text", u.Fragment, "back at the card")
	return u.Query().Get("notice"), u.Query().Get("error")
}

// A choice that keeps longer holds at once; one that deletes more waits a day,
// says so, and can be taken back with one click. Each is on record with the
// ages before and after it.
func TestInjectedTextCard_ChooseTakeBackAndReset(t *testing.T) {
	db, mux := injectedTextConsole(t, 45)
	ctx := context.Background()
	inForce := func() gardener.InjectedTextDays {
		c, err := gardener.ReadInjectedTextDays(ctx, db, 45, time.Now())
		require.NoError(t, err)
		return c
	}
	file := gardener.InjectedTextDays{Days: 45, Source: gardener.SourceConfig, Next: 45}

	// An age of the config file's own is listed among the others, in force.
	_, rows := injectedTextCard(t, mux)
	require.Len(t, rows, 6)
	require.Contains(t, rows["45"], ">In use<")

	for _, body := range []string{"", "days=", "days=29", "days=-1", "days=soon", "days=30&days=90", "days=99999999999"} {
		notice, failed := injectedTextPost(t, mux, "", body)
		require.Empty(t, notice, body)
		require.Contains(t, failed, "nothing was changed", body)
	}
	require.Equal(t, file, inForce())

	notice, failed := injectedTextPost(t, mux, "", "days=0")
	require.Empty(t, failed)
	require.Equal(t, "Saved. The text given to agents is kept for good.", notice)
	require.Equal(t, gardener.InjectedTextDays{Source: gardener.SourceConsole}, inForce())
	card, rows := injectedTextCard(t, mux)
	require.Contains(t, rows["0"], ">In use<")
	require.NotContains(t, rows["0"], "<form")
	require.NotContains(t, rows, "45")
	require.NotContains(t, card, "Holds from")
	require.Contains(t, card, `action="/console/settings/injected-text/reset"`)

	notice, _ = injectedTextPost(t, mux, "", "days=180")
	require.Equal(t, "Saved. In 24 hours, text given to agents that is older than 6 months is deleted. Until then you can take it back here.", notice)
	d := inForce()
	require.Equal(t, 0, d.Days, "nothing is deleted yet")
	require.Equal(t, 180, d.Next)
	require.WithinDuration(t, time.Now().Add(24*time.Hour), d.From, time.Minute)
	_, rows = injectedTextCard(t, mux)
	require.Contains(t, rows["180"], ">Waiting<")
	require.Contains(t, rows["180"], "Holds from <time")
	require.Contains(t, rows["180"], `<input type="hidden" name="days" value="0"><button class="btn small" type="submit">Take it back</button>`,
		"it posts the age in use")
	require.Contains(t, rows["0"], ">In use<")
	require.NotContains(t, rows["0"], "<form")
	require.Contains(t, rows["90"], ">Choose</button>")
	injectedTextPost(t, mux, "", "days=0")
	require.Equal(t, gardener.InjectedTextDays{Source: gardener.SourceConsole}, inForce())

	// The config file's 45 days delete more than everything kept: the reset
	// waits as well, and the age it goes to is listed.
	notice, _ = injectedTextPost(t, mux, "/reset", "")
	require.Equal(t, "The config file decides again. In 24 hours, text given to agents that is older than 45 days is deleted. Until then you can take it back here.", notice)
	require.Equal(t, 0, inForce().Days)
	_, rows = injectedTextCard(t, mux)
	require.Contains(t, rows["45"], ">Waiting<")
	require.Contains(t, rows["45"], ">Take it back</button>")

	// Every choice is on record, and reads as what it is.
	es, err := events.NewRecorder(db).ByKinds(ctx, []core.EventKind{core.EventInjectedTextDays}, "", "", 10)
	require.NoError(t, err)
	var said []string
	for _, e := range es {
		require.Equal(t, "console", e.Payload["by"])
		holds, err := time.Parse(time.RFC3339Nano, e.Payload["holds_from"].(string))
		require.NoError(t, err)
		wait := time.Duration(0)
		if e.Payload["deletes_more"].(bool) {
			wait = 24 * time.Hour
		}
		require.WithinDuration(t, e.TS.Add(wait), holds, time.Minute)
		said = append(said, fmt.Sprintf("%v %v: %s", e.Payload["deletes_more"], e.Payload["source"], eventSummary(e)))
	}
	require.ElementsMatch(t, []string{
		"false console: text given to agents kept for good, before for 45 days",
		"true console: text given to agents kept for 6 months, before for good",
		"false console: text given to agents kept for good, before for good",
		"true config: text given to agents kept for 45 days, before for good",
	}, said)
}

// A stored choice that cannot be read deletes nothing, and the card says so
// with every choice still open; the next one waits, since nothing was being
// deleted.
func TestInjectedTextCard_UnreadableChoice(t *testing.T) {
	db, mux := injectedTextConsole(t, 90)
	require.NoError(t, store.SetSetting(context.Background(), db, store.SettingInjectedTextConfig, `{"days":1}`))
	card, rows := injectedTextCard(t, mux)
	require.Contains(t, card, "The stored choice cannot be read, so nothing is deleted.")
	require.NotContains(t, card, ">In use<")
	require.Len(t, rows, 5)
	require.Equal(t, 5, strings.Count(card, "Choose</button>"))
	injectedTextPost(t, mux, "", "days=90")
	card, rows = injectedTextCard(t, mux)
	require.NotContains(t, card, "cannot be read")
	require.Contains(t, rows["90"], ">Waiting<")
	require.Contains(t, rows["0"], ">In use<")
}
