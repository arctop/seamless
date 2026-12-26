package console

// Tests of the sidebar's wayfinding (plan:console-ux-pass UX 14, the owner's
// decision of 2026-11-21; its groups gave way to the places, places_test.go):
// a Mishaps row whose size follows the reviewed stamp; and Projects, Plans and
// Tasks at Basic, with no level banner on their pages. Every navigation
// surface derives from the one registry and the one places table.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
)

// The Mishaps badge follows the reviewed stamp: nothing at zero, a report
// from before the stamp is not counted, one after it is, Mark reviewed clears
// it, and it always equals the size of Home's mishap line.
func TestWfMishapsBadge_FollowsTheReviewedStamp(t *testing.T) {
	c := ndNew(t, "basic", config.Features{})
	ctx := context.Background()
	now := time.Now().UTC()
	badge := func() sbBadge { return sbBadges(t, sbPage(t, c.mux, "/console/memories"))["/console/mishaps"] }
	item := func() int {
		for _, row := range ndOf(ndRead(t, c.mux), needMishaps) {
			size, _, _ := strings.Cut(row.Title, " ") // "2 mishaps to review"
			n, err := strconv.Atoi(size)
			require.NoError(t, err, row.Title)
			return n
		}
		return 0
	}

	page := sbPage(t, c.mux, "/console/memories")
	require.Contains(t, sbNav(t, page), `href="/console/mishaps"`, "the row is there with nothing to review")
	require.False(t, badge().Drawn, "zero draws nothing")
	require.NotContains(t, sbNav(t, page), "data-waiting")

	ndMishap(t, c.db, "example-ops", "shell-trap: a bare == died", now.Add(-3*time.Hour))
	require.Equal(t, sbBadge{Drawn: true, Kind: "tend", Count: 1}, badge(), "before the first review every report counts")
	_, err := store.MarkMishapsReviewed(ctx, c.db, now.Add(-2*time.Hour))
	require.NoError(t, err)
	require.False(t, badge().Drawn, "a report before the stamp is not counted")
	require.Zero(t, item())

	ndMishap(t, c.db, "example-ops", "wrong-target: the live config", now.Add(-time.Hour))
	ndMishap(t, c.db, "", "other: a global one", now.Add(-30*time.Minute))
	require.Equal(t, sbBadge{Drawn: true, Kind: "tend", Count: 2}, badge(), "the reports after the stamp")
	require.Equal(t, item(), badge().Count, "the badge is the size of Home's mishap line")
	page = sbPage(t, c.mux, "/console/memories")
	require.NotContains(t, sbNav(t, page), "data-waiting", "no agent waits on a review: reports to tend do not mark the nav")
	require.Regexp(t, `href="/console/mishaps"[^>]*>.*?<span class="count" data-badge="tend" title="Mishaps reported since you last marked them reviewed">2</span>`,
		sbNav(t, page))

	rr := ndPost(c.mux, "/console/mishaps/reviewed", url.Values{"through": {core.FormatTime(now)}}, false)
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	require.False(t, badge().Drawn, "Mark reviewed clears it")
	require.Zero(t, item())

	// A stamp that does not read counts every report: more, never fewer.
	require.NoError(t, store.SetSetting(ctx, c.db, store.SettingMishapsReviewed, "not a time"))
	require.Equal(t, 3, badge().Count)
	require.Equal(t, 3, item())
}

// At Basic the sidebar offers Projects, Plans and Tasks, what waits in them is
// counted on Home's row, and none of their pages, the list or an item's own,
// carries the level banner.
func TestWfBasicShowsTheWork(t *testing.T) {
	c := ndNew(t, "basic", config.Features{})
	ctx := context.Background()
	_, err := store.EnsureProject(ctx, c.db, "example-ops", "example-ops")
	require.NoError(t, err)
	gate := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Sign the renewal", Kind: core.TaskKindGate,
		Gate: core.TaskGate{Who: "owner", What: "sign the renewal"}})
	step := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Order the disks", PlanSlug: "ops-rollout"})
	ndCapture(t, c.mgr, "example-ops", "ops-rollout", plans.StatusPresented)

	page := sbPage(t, c.mux, "/console/memories")
	badges := sbBadges(t, page)
	for _, href := range []string{"/console/projects", "/console/plans", "/console/tasks"} {
		b, ok := badges[href]
		require.True(t, ok, "%s is in the Basic sidebar", href)
		require.False(t, b.Drawn, "%s carries no number of its own", href)
	}
	require.Equal(t, sbBadge{Drawn: true, Kind: "queue", Count: 2}, badges[homePath], "the gate on the owner and the presented capture")

	for _, path := range []string{"/console/projects", "/console/projects/example-ops", "/console/plans",
		"/console/plans/ops-rollout?project=example-ops", "/console/tasks", "/console/tasks/" + gate,
		"/console/tasks/" + step} {
		rr := getPeek(t, c.mux, path)
		require.Equal(t, http.StatusOK, rr.Code, path)
		require.NotContains(t, rr.Body.String(), "data-level-banner", "%s carries no level banner at Basic", path)
	}
	for _, id := range []string{"projects", "plans", "tasks"} {
		require.Nil(t, levelBannerFor(id, levelBasic), id)
		sc, ok := screenByID(id)
		require.True(t, ok)
		require.Equal(t, levelBasic, sc.Min, id)
	}
}

// The sidebar, the ? sheet, the g-chords, the palette's Jump to and the docs
// matrix all derive from the one registry, in the places' order: the scripts
// read the rendered links (no list of their own), the rendered links are the
// screens place by place with their keys, and the docs matrix is the
// registry's rows in the same order.
func TestWfNavSurfacesDeriveFromTheRegistry(t *testing.T) {
	shell, search := string(shellJS), string(searchJS)
	require.Contains(t, shell, "document.querySelectorAll('nav.nav a[data-key]')",
		"the ? sheet and the g-chords read the sidebar's links")
	require.Contains(t, search, "document.querySelectorAll('nav.nav a[href]')",
		"the palette's Jump to reads the sidebar's links and its hidden jump rows")

	_, mux := newConsoleLevel(t, featuresAll(true), "advanced")
	nav := sbNav(t, sbPage(t, mux, "/console/settings"))
	var got, want []string
	for _, l := range plNav(t, nav) {
		if !l.Row || l.Key != "" { // a place that is one screen has that screen's link
			got = append(got, strings.TrimSpace(l.Href+" "+l.Key)+" "+l.Label)
		}
	}
	for _, sc := range levelRegistry(featuresAll(true)) {
		if sc.NavRow {
			want = append(want, strings.TrimSpace(sc.Href+" "+sc.Key)+" "+sc.Label)
		}
	}
	require.Equal(t, want, got)
	require.Contains(t, got, "/console/mishaps f Mishaps")
	require.Contains(t, got, "/console/families z Families")
	require.Contains(t, got, "/console/context Context", "a row with no key: every letter is taken")

	var rows, labels []string
	for _, r := range LevelMatrix() {
		if r.Group == MatrixScreens {
			rows = append(rows, r.Name)
			switch r.Name {
			case "Mishaps", "Projects", "Plans", "Tasks":
				require.Equal(t, "basic", r.Min, r.Name)
				require.Empty(t, r.Note, "%s has a sidebar row", r.Name)
			}
		}
	}
	for _, sc := range visibleScreens(featuresAll(true), levelAdvanced) {
		labels = append(labels, sc.Label)
	}
	require.Equal(t, labels, rows, "the docs matrix lists the registry's screens place by place")
}

// A JSON caller is level-blind: the nav order and the Basic work screens
// change what the console draws, never what a JSON answer carries.
func TestWfJSONIsLevelBlind(t *testing.T) {
	db, mux := newConsoleLevel(t, config.Features{}, "basic")
	seedLevelFleet(t, db)
	for _, path := range []string{"/console/tasks?format=json", "/console/plans?format=json",
		"/console/projects?format=json", "/console/mishaps?format=json"} {
		var answers []map[string]any
		for _, lvl := range config.ConsoleLevels {
			setLevel(t, db, lvl)
			answers = append(answers, rawJSON(t, mux, path))
		}
		require.Equal(t, answers[0], answers[1], path)
		require.Equal(t, answers[0], answers[2], path)
	}
	req := httptest.NewRequest(http.MethodGet, "/console/tasks?format=json", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	require.NotContains(t, do(mux, req).Body.String(), "data-level-banner")
}
