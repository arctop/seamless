package console

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/demokit"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
)

// The pages' budgets: what each screen sends for a first response, in bytes
// and in elements, over a seeded fixture.
//
// Two fixtures, two sets of numbers (budgetPages holds both):
//
//   - review (the default, and what every run of the suite holds): the review
//     fixture, `demoseed -review`. It seeds in about ten seconds, twice that
//     under the race detector.
//   - scale (BUDGET_FIXTURE=scale, run by hand): the same fixture grown to the
//     owner's size, `demoseed -review -scale`: about 1,500 memories, 700 notes
//     and 55 projects. It is the one whose numbers the owner feels (the
//     first screen once sent 737 KB and 4,958 elements), and it takes about forty seconds
//     to seed, more under the race detector, which is why the suite does not
//     run it. Run it when a step claims a win at scale, and before a release:
//
//	BUDGET_FIXTURE=scale go test -run TestBudgetPages -count=1 ./internal/console/
//
// A fixture is anchored at the moment it is seeded, so a page's size moves a
// little with the clock (which day a session falls on, how a time reads).
// budgetPageDriftPct is the room a page has over its recorded measure for
// that, and budgetPageDrift the pages that need more; it is not room to grow
// into.
//
// A row never measures a list over a rolling window: what a fixture's last 24
// hours hold moves with the hour by far more than any drift (the Sessions row
// in budget_ceilings_test.go says how much). Such a page is measured on a
// view that lists a fixed number of rows.

// The fixtures a run can measure.
const (
	budgetFixtureReview = "review"
	budgetFixtureScale  = "scale"
)

// budgetDays is how many whole local days a {day} row is the mean of. The
// Diary shows one local day, and what a day holds turns on where midnight
// falls among the fixture's sessions and on which weekday the fixture's
// history starts: one day a week back came out anywhere from 121 KB to 145 KB
// (20%; its elements 24%) over the seven weekdays and three time zones, and
// the mean of the last fourteen days within 3.0% (elements 3.2%). Two whole
// weeks hold each weekday twice whatever today is.
const budgetDays = 14

// budgetPage is one screen's row: its path (which may name an item of the
// fixture: {task}, {project}, {day}), and its measure on each fixture.
type budgetPage struct {
	name, path                  string
	reviewBytes, reviewElements int
	scaleBytes, scaleElements   int
}

// budgetFixtureName reads BUDGET_FIXTURE: unset is the review fixture, and a
// value that names no fixture is refused.
func budgetFixtureName(t *testing.T) string {
	t.Helper()
	switch v := os.Getenv("BUDGET_FIXTURE"); v {
	case "", budgetFixtureReview:
		return budgetFixtureReview
	case budgetFixtureScale:
		return budgetFixtureScale
	default:
		t.Fatalf("BUDGET_FIXTURE=%q names no fixture: valid values are %s and %s", v, budgetFixtureReview, budgetFixtureScale)
		return ""
	}
}

// budgetConsole is a console over the fixture, seeded into the test's own
// folder, at the Advanced level with the optional features the fixture has
// data for turned on: the fullest shell an owner sees.
func budgetConsole(t *testing.T, fixture string) (*http.ServeMux, demokit.ReviewFixture) {
	t.Helper()
	dir := t.TempDir()
	seeder, err := demokit.New(dir)
	require.NoError(t, err)
	var fx demokit.ReviewFixture
	if fixture == budgetFixtureScale {
		fx, _, err = seeder.SeedReviewScale()
	} else {
		fx, err = seeder.SeedReview()
	}
	require.NoError(t, err, "seeding the %s fixture", fixture)
	require.NoError(t, seeder.Close())
	db, err := store.Open(filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	svc, err := New(Config{
		DB: db, Files: mgr, Events: events.NewRecorder(db), DataDir: dir, APIKey: testKey,
		Retrieve: retrieve.New(db, nil, config.Defaults().Budgets, nil),
		Level:    "advanced",
		Features: config.Features{Research: true, Screening: true, RepoLocks: true, Diary: true, MessageBoard: true},
	})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	return mux, fx
}

// budgetHead is the start of a body, for a failure's message.
func budgetHead(body string) string {
	if len(body) > 400 {
		return body[:400]
	}
	return body
}

// budgetElements counts a document's elements in one tokenizer pass: every
// start tag, an svg's shapes and a script included, as the browser's
// document.querySelectorAll('*') would.
func budgetElements(page string) int {
	n := 0
	z := html.NewTokenizer(strings.NewReader(page))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return n
		case html.StartTagToken, html.SelfClosingTagToken:
			n++
		}
	}
}

// What a screen sends for a first response. The first screen sent 737 KB and
// 4,958 elements at the owner's scale, and Mishaps went from 65 KB to 276 KB
// in 56 commits, with nothing to say so. Each screen's bytes and elements are
// recorded in budgetPages and held there: a page may not grow past its record
// (plus the clock's drift), and a page made smaller lowers its record.
func TestBudgetPages(t *testing.T) {
	fixture := budgetFixtureName(t)
	mux, fx := budgetConsole(t, fixture)

	item := func(state demokit.ReviewState) string {
		it, ok := fx.Item(state)
		require.True(t, ok, "the fixture seeds %s", state)
		require.NotEmpty(t, it.IDs, "%s names its item", state)
		return it.IDs[0]
	}
	fill := strings.NewReplacer("{task}", item(demokit.ReviewTaskGated), "{project}", demokit.ReviewOps)
	today := time.Now()

	// measure is a row's first response: its bytes and elements. A row whose
	// path names {day} is the mean over the budgetDays whole local days
	// before today (the Diary's row).
	measure := func(p budgetPage) (bytes, elements int) {
		paths := []string{fill.Replace(p.path)}
		if strings.Contains(p.path, "{day}") {
			paths = paths[:0]
			for back := 1; back <= budgetDays; back++ {
				paths = append(paths, strings.ReplaceAll(fill.Replace(p.path), "{day}", today.AddDate(0, 0, -back).Format("2006-01-02")))
			}
		}
		want := http.StatusOK
		if p.path == budgetBareShell {
			want = http.StatusNotFound
		}
		for _, path := range paths {
			rr := getPeek(t, mux, path)
			if at := rr.Header().Get("Location"); rr.Code == http.StatusFound && strings.HasPrefix(at, settingsPath) {
				rr = getPeek(t, mux, at) // the address of a screen that is a section now
			}
			require.Equal(t, want, rr.Code, "%s (%s) on the %s fixture: %s", p.name, path, fixture, budgetHead(rr.Body.String()))
			page := rr.Body.String()
			bytes += len(page)
			elements += budgetElements(page)
		}
		return bytes / len(paths), elements / len(paths)
	}

	type measured struct{ bytes, elements int }
	got := make([]measured, len(budgetPages))
	lines := make([]string, 0, len(budgetPages)+2)
	lines = append(lines, "var budgetPages = []budgetPage{")
	for i, p := range budgetPages {
		got[i].bytes, got[i].elements = measure(p)

		// The row as it would stand after this run: this fixture's columns
		// measured, the other fixture's as the table has them.
		row := p
		if fixture == budgetFixtureScale {
			row.scaleBytes, row.scaleElements = got[i].bytes, got[i].elements
		} else {
			row.reviewBytes, row.reviewElements = got[i].bytes, got[i].elements
		}
		path := strconv.Quote(row.path)
		if row.path == budgetBareShell {
			path = "budgetBareShell"
		}
		lines = append(lines, fmt.Sprintf("\t{%q, %s, %s, %s, %s, %s},", row.name, path,
			budgetGo(row.reviewBytes), budgetGo(row.reviewElements), budgetGo(row.scaleBytes), budgetGo(row.scaleElements)))
	}
	budgetReport(t, "pages on the "+fixture+" fixture (the other fixture's columns are the table's own)", append(lines, "}")...)

	// Every breach is one line, and the way out is said once.
	var over, stale []string
	for i, p := range budgetPages {
		recBytes, recElements := p.reviewBytes, p.reviewElements
		if fixture == budgetFixtureScale {
			recBytes, recElements = p.scaleBytes, p.scaleElements
		}
		for _, m := range []struct {
			unit               string
			measured, recorded int
		}{{"bytes", got[i].bytes, recBytes}, {"elements", got[i].elements, recElements}} {
			ceiling, floor, drift := budgetPageBounds(p.name, m.recorded)
			switch {
			case m.measured > ceiling:
				over = append(over, fmt.Sprintf("%s: %s %s, and its ceiling is %s (the %s recorded in budgetPages, plus %d%% for the fixture's clock): %s over",
					p.name, budgetGo(m.measured), m.unit, budgetGo(ceiling), budgetGo(m.recorded), drift, budgetGo(m.measured-ceiling)))
			case m.measured < floor:
				stale = append(stale, fmt.Sprintf("%s: %s %s, and budgetPages still records %s",
					p.name, budgetGo(m.measured), m.unit, budgetGo(m.recorded)))
			}
		}
	}
	rerun := "BUDGET_REPORT=1 go test -run TestBudgetPages -count=1 -v ./internal/console/"
	if fixture == budgetFixtureScale {
		rerun = "BUDGET_FIXTURE=scale " + rerun
	}
	if len(over) > 0 {
		t.Errorf("on the %s fixture, %d page measures are over their ceilings:\n\t%s\n"+
			"\tMake the page smaller. A step that must grow it records the new measure in budgetPages in the same commit,\n"+
			"\tand that commit's message names the amount and the reason, so the owner's review sees the increase.\n"+
			"\tThe rows to paste: %s\n\t%s",
			fixture, len(over), strings.Join(over, "\n\t"), rerun, budgetHow)
	}
	if len(stale) > 0 {
		t.Errorf("on the %s fixture, %d page measures are well under what budgetPages records:\n\t%s\n"+
			"\tA ceiling only goes down, so it follows what it holds: record the new measures.\n"+
			"\tThe rows to paste: %s\n\t%s",
			fixture, len(stale), strings.Join(stale, "\n\t"), rerun, budgetHow)
	}
}

// budgetPageBounds is where a page's measure may stand around its record in
// budgetPages: no more than the record plus the page's drift, and no less
// than the record minus twice the drift, below which the record is stale.
func budgetPageBounds(page string, recorded int) (ceiling, floor, drift int) {
	drift = budgetPageDriftPct
	if own, ok := budgetPageDrift[page]; ok {
		drift = own
	}
	return recorded + recorded*drift/100, recorded - recorded*2*drift/100, drift
}
