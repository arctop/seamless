package console

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// WR6: the warrants switch where a new owner makes choices.

// wr6Features reads the effective features, the stored override over none.
func wr6Features(t *testing.T, r *wrtRig) config.Features {
	t.Helper()
	eff, _, err := store.FeaturesConfig(context.Background(), r.db, config.Features{})
	require.NoError(t, err)
	return eff
}

// wr6Switch saves Settings -> Features with warrants on or off (every other
// feature off), as the switch's own autosave posts it.
func wr6Switch(t *testing.T, r *wrtRig, on bool) {
	t.Helper()
	form := url.Values{}
	if on {
		form.Set(featureField(features.Warrants), "1")
	}
	rr := r.do(wrtBearer(http.MethodPost, "/console/settings/features", form))
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	require.Equal(t, on, wr6Features(t, r).Warrants)
}

// The end of the getting-started path offers warrants unchecked, after
// tool-time rules, on a daemon whose peer_auth is on: a level choice without
// the box leaves them off; ticked, they turn on through the same record as
// Settings -> Features, and they are offered no more. Without peer_auth the box
// would turn on nothing, so the line says what they need instead.
func TestWr6WelcomeCard_OffersWarrantsUnderPeerAuth(t *testing.T) {
	r := newWRT(t, func(s *wrtSetup) { s.features = config.Features{} })
	page := r.page("/console/")
	require.Contains(t, page, `data-welcome-optin="warrants"`)
	box := regexpFind(t, page, `<input type="checkbox" name="feature_warrants" value="1"[^>]*>`)
	require.NotContains(t, box, "checked", "the opt-in starts unchecked")
	require.Contains(t, page, "<strong>Warrants:</strong>")
	require.Contains(t, page, "Turning a feature off deletes nothing.")
	require.Less(t, strings.Index(page, `data-welcome-optin="tool_rules"`), strings.Index(page, `data-welcome-optin="warrants"`),
		"the registry's order")

	rr := r.do(wrtBearer(http.MethodPost, "/console/settings/level", url.Values{"level": {"standard"}, "return": {"/console/"}}))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.False(t, wr6Features(t, r).Warrants, "a level choice without the box leaves them off")
	require.Empty(t, featureEvents(t, r.db))

	rr = r.do(wrtBearer(http.MethodPost, "/console/settings/level/welcome",
		url.Values{"return": {"/console/"}, "feature_warrants": {"on"}}))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), "error=", "a present box with another value is refused, never read as off")

	rr = r.do(wrtBearer(http.MethodPost, "/console/settings/level",
		url.Values{"level": {"standard"}, "return": {"/console/"}, "feature_warrants": {"1"}}))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Equal(t, config.Features{Warrants: true}, wr6Features(t, r), "every other feature is left as it was")
	evs := featureEvents(t, r.db)
	require.Len(t, evs, 1)
	require.Equal(t, true, evs[0].Payload["features"].(map[string]any)["warrants"])

	require.NoError(t, store.SetSetting(context.Background(), r.db, store.SettingConsoleLevel,
		`{"level":"standard","source":"chosen","welcomed":false}`))
	page = r.page("/console/")
	require.Contains(t, page, `id="first-run"`)
	require.NotContains(t, page, `data-welcome-optin="warrants"`, "once on, they are offered no more")

	off := newWRT(t, func(s *wrtSetup) { s.features, s.noService = config.Features{}, true })
	page = off.page("/console/")
	require.Contains(t, page, `id="first-run"`)
	require.Contains(t, page, `data-welcome-optin="tool_rules"`)
	require.NotContains(t, page, `data-welcome-optin="warrants"`, "without peer_auth the box would turn on nothing")
	require.Contains(t, page, "<em>"+needsOwnAccount+".</em>", "and the line says why")
}

// Settings -> Features lists warrants at every install and, while peer_auth
// is off, says that nothing registers until it is on. Under peer_auth the
// switch toggles cleanly both ways: on, the Warrants screen, its badge and
// its routes appear; off, they go, and the routes answer the switched-off
// page -- with every warrant kept, and back as it was when switched on again.
func TestWr6Feature_TogglesCleanlyBothWays(t *testing.T) {
	off := newWRT(t, func(s *wrtSetup) { s.features, s.noService = config.Features{}, true })
	require.Contains(t, wr6Row(t, off), `<p class="feature-row-needs">`+featureNeedsOwnAccount+` <a href="`+peerAuthGuide+`">`)
	wr6Switch(t, off, true)
	require.NotContains(t, off.page("/console/"), `href="/console/warrants"`, "on without peer_auth: still nothing registers")
	require.Equal(t, http.StatusNotFound, off.do(wrtBrowser(http.MethodGet, warrantsPath, nil)).Code)

	r := newWRT(t, func(s *wrtSetup) { s.features = config.Features{} })
	require.NotContains(t, wr6Row(t, r), "feature-row-needs", "under peer_auth there is nothing to explain")
	res := r.request(wrtMergeChange())
	require.NotContains(t, r.page("/console/"), `href="/console/warrants"`)
	require.Contains(t, r.page(warrantsPath), `data-feature-off="warrants"`)

	wr6Switch(t, r, true)
	page := r.page("/console/")
	require.Contains(t, page, `href="/console/warrants"`)
	require.Equal(t, 1, sbBadges(t, page)["/console/warrants"].Count)
	require.Contains(t, r.page(warrantsPath), `href="/console/warrants/`+res.ID+`"`)

	wr6Switch(t, r, false)
	page = r.page("/console/")
	require.NotContains(t, page, `href="/console/warrants"`)
	require.Empty(t, ndOf(wr6Home(t, r), needWarrantSignature))
	require.Contains(t, r.page(warrantsPath), `data-feature-off="warrants"`)
	require.Equal(t, store.WarrantRequested, r.warrant(res.ID).State, "turning it off deletes and decides nothing")

	wr6Switch(t, r, true)
	require.Contains(t, r.page(warrantsPath), `href="/console/warrants/`+res.ID+`"`)
	require.Len(t, ndOf(wr6Home(t, r), needWarrantSignature), 1)
}

// wr6Row is the warrants row of Settings -> Features, up to its switch.
func wr6Row(t *testing.T, r *wrtRig) string {
	t.Helper()
	page := r.page("/console/settings?s=features")
	at := strings.Index(page, `data-feature="warrants"`)
	require.GreaterOrEqual(t, at, 0, "Settings -> Features lists warrants")
	row := page[at:]
	end := strings.Index(row, `name="feature_warrants"`)
	require.Greater(t, end, 0)
	return row[:end]
}
