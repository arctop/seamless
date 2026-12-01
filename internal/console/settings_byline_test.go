package console

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/store"
)

const (
	bylineShown  = `<div class="brand-by">by <span>Arctop</span></div>`
	bylineHidden = `<div class="brand-by" hidden>by <span>Arctop</span></div>`
	brandTitled  = `<a class="brand" href="/console/" title="Seamless by Arctop">`
	brandPlain   = `<a class="brand" href="/console/" title="Seamless">`
	bylineSwitch = `name="byline" value="on" id="experience-byline-switch" aria-labelledby="experience-byline-text"`
)

// getPatch fetches path as the in-place client does: the patch layout.
func getPatch(t *testing.T, mux *http.ServeMux, path string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set(partialHeader, "1")
	rr := do(mux, req)
	require.Equal(t, http.StatusOK, rr.Code)
	return rr.Body.String()
}

// The "by Arctop" line under the sidebar's Seamless name shows by default, and
// Settings > Experience's Sidebar byline switch hides it in every page and
// every browser (it is stored, not kept per browser), the brand's title
// included; turning the switch back on shows it again and clears the row. A
// patch carries both, so the in-place save shows the change at once.
func TestSidebarByline_HideAndShow(t *testing.T) {
	db, mux := newConsoleLevel(t, config.Features{}, "basic")
	ctx := context.Background()

	page := getPage(t, mux, "/console/")
	require.Contains(t, page, bylineShown)
	require.Contains(t, page, brandTitled)
	exp := getPage(t, mux, "/console/settings?s=experience")
	require.Contains(t, exp, `<form class="experience-row" id="experience-byline" method="post" action="/console/settings/byline" data-autosave`)
	require.Contains(t, exp, `<input type="hidden" name="byline_set" value="1">`)
	require.Contains(t, exp, bylineSwitch+` checked>`)
	require.Contains(t, exp, `Show &ldquo;by Arctop&rdquo; under the Seamless name`,
		"the switch quotes the line it hides, so nobody mistakes it for a memory's provenance")
	require.Contains(t, exp, `>Sidebar byline<`)
	var data settingsData
	getJSON(t, mux, "/console/settings?format=json", &data)
	require.False(t, data.BylineHidden)

	// The switch turned off posts byline_set=1 alone.
	rr := postForm(mux, "/console/settings/byline", "byline_set=1")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	loc := rr.Header().Get("Location")
	require.True(t, strings.HasPrefix(loc, "/console/settings?s=experience&notice="), loc)
	require.True(t, strings.HasSuffix(loc, "#"+bylineFormID), "the save lands on its row: %q", loc)
	require.Contains(t, loc, url.QueryEscape("The “by Arctop” line is hidden from the sidebar, in every browser."))
	hidden, err := store.ConsoleBylineHidden(ctx, db)
	require.NoError(t, err)
	require.True(t, hidden)

	for _, path := range []string{"/console/", "/console/settings?s=experience", "/console/tasks"} {
		page = getPage(t, mux, path)
		require.Contains(t, page, bylineHidden, path)
		require.Contains(t, page, brandPlain, path)
		require.NotContains(t, page, "Seamless by Arctop", path)
		require.NotContains(t, page, bylineShown, path)
	}
	exp = getPage(t, mux, "/console/settings?s=experience")
	require.Contains(t, exp, bylineSwitch+`>`)
	require.NotContains(t, exp, bylineSwitch+` checked>`)
	getJSON(t, mux, "/console/settings?format=json", &data)
	require.True(t, data.BylineHidden)

	// The in-place client's answer carries the brand and the byline, so a
	// save in Settings reaches the sidebar without a reload.
	patch := getPatch(t, mux, "/console/settings?s=experience")
	require.Contains(t, patch, `<div class="side-head">`+brandPlain)
	require.Contains(t, patch, bylineHidden)

	// The switch turned back on: the line returns and the row goes.
	rr = postForm(mux, "/console/settings/byline", "byline_set=1&byline=on")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), url.QueryEscape("The “by Arctop” line shows under the Seamless name again, in every browser."))
	_, found, err := store.GetSetting(ctx, db, store.SettingConsoleByline)
	require.NoError(t, err)
	require.False(t, found, "showing the line clears the stored row")
	page = getPage(t, mux, "/console/")
	require.Contains(t, page, bylineShown)
	require.Contains(t, page, brandTitled)
	patch = getPatch(t, mux, "/console/")
	require.Contains(t, patch, `<div class="side-head">`+brandTitled)
	require.Contains(t, patch, bylineShown)

	// An explicit off, as a terminal or a script would send it, hides it too.
	rr = postForm(mux, "/console/settings/byline", "byline=off")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), "notice=")
	hidden, err = store.ConsoleBylineHidden(ctx, db)
	require.NoError(t, err)
	require.True(t, hidden)
}

// A malformed save is refused with a flash naming what is wrong, and stores
// nothing: an empty form never reads as "hide it".
func TestSidebarByline_RefusesMalformedSaves(t *testing.T) {
	db, mux := newConsoleLevel(t, config.Features{}, "basic")
	ctx := context.Background()
	for _, tc := range []struct{ body, says string }{
		{"", "nothing to save"},
		{"byline=maybe", `byline invalid "maybe": valid values are on, off`},
		{"byline=on&byline=off", "byline must be given exactly once"},
		{"byline_set=2", "byline_set must be given exactly once, as 1"},
		{"byline_set=1&byline_set=1", "byline_set must be given exactly once, as 1"},
	} {
		rr := postForm(mux, "/console/settings/byline", tc.body)
		require.Equal(t, http.StatusSeeOther, rr.Code, tc.body)
		loc := rr.Header().Get("Location")
		require.True(t, strings.HasPrefix(loc, "/console/settings?s=experience&error="), "%s: %q", tc.body, loc)
		require.Contains(t, loc, url.QueryEscape(tc.says), tc.body)
		_, found, err := store.GetSetting(ctx, db, store.SettingConsoleByline)
		require.NoError(t, err)
		require.False(t, found, "%s: a refused save never reaches the row", tc.body)
	}
}

// The in-place client syncs the brand and the byline from a patch, and the
// save rides the console's write guard like every other POST.
func TestSidebarByline_InPlaceAndSameOrigin(t *testing.T) {
	js := string(navigationJS)
	require.Contains(t, js, `['.side-head .brand', '.sidebar .brand-by'].forEach(`)
	require.Contains(t, js, "if (fresh && current) syncAttrs(current, fresh);")

	_, mux := newConsoleLevel(t, config.Features{}, "basic")
	req := httptest.NewRequest(http.MethodPost, "/console/settings/byline", strings.NewReader("byline_set=1"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(consoleCookie())
	req.Header.Set("Sec-Fetch-Site", "same-site")
	require.Equal(t, http.StatusForbidden, do(mux, req).Code)
}
