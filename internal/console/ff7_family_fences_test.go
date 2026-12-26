package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// FF7: the family_fences switch. Home's getting-started path offers it beside
// the level choice, and it toggles cleanly both ways: on, then off, is today's
// behavior again, and a fence made while it was on keeps holding with it off,
// shown read-only.

// The end of the getting-started path offers family fences unchecked, after
// tool-time rules: a level choice or a dismissal without the box leaves them
// off; ticked, they turn on through the same record as Settings -> Features,
// every other feature left as it was, and they are offered no more.
func TestFF7WelcomeCard_OffersFamilyFencesUncheckedAndTurnsThemOn(t *testing.T) {
	ctx := context.Background()
	f := newHeldConsole(t, config.Features{}, "basic")
	page := getPeek(t, f.mux, "/console/").Body.String()
	require.Contains(t, page, `data-welcome-optin="family_fences"`)
	box := regexpFind(t, page, `<input type="checkbox" name="feature_family_fences" value="1"[^>]*>`)
	require.NotContains(t, box, "checked", "the opt-in starts unchecked")
	require.Contains(t, page, "<strong>Family fences:</strong>")
	require.Contains(t, page, "Turning a feature off deletes nothing.")
	require.Less(t, strings.Index(page, `data-welcome-optin="tool_rules"`), strings.Index(page, `data-welcome-optin="family_fences"`),
		"the registry's order")

	rr := postForm(f.mux, "/console/settings/level", "level=standard&return=/console/")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	eff, _, err := store.FeaturesConfig(ctx, f.db, config.Features{})
	require.NoError(t, err)
	require.False(t, eff.FamilyFences, "a level choice without the box leaves them off")
	require.Empty(t, featureEvents(t, f.db))

	// A present box with another value is refused, never read as off.
	rr = postForm(f.mux, "/console/settings/level/welcome", "return=/console/&feature_family_fences=on")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), "error=")

	rr = postForm(f.mux, "/console/settings/level", "level=standard&return=/console/&feature_family_fences=1")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	eff, overridden, err := store.FeaturesConfig(ctx, f.db, config.Features{})
	require.NoError(t, err)
	require.True(t, overridden, "stored as the same override row Settings -> Features writes")
	require.Equal(t, config.Features{FamilyFences: true}, eff, "every other feature is left as it was")
	evs := featureEvents(t, f.db)
	require.Len(t, evs, 1)
	require.Equal(t, true, evs[0].Payload["features"].(map[string]any)["family_fences"])

	require.NoError(t, store.SetSetting(ctx, f.db, store.SettingConsoleLevel,
		`{"level":"standard","source":"chosen","welcomed":false}`))
	require.NotContains(t, getPeek(t, f.mux, "/console/").Body.String(), `data-welcome-optin="family_fences"`,
		"once on, the card no longer offers them")
}

// ff7Matrix is the store's answers for the pairs the round trip watches: an
// outsider reading a member, a plain sibling reading another, a plain member
// reading the compartment, and a member writing outside.
type ff7Matrix struct {
	OutsiderReadsMember, SiblingReadsSibling, PlainReadsCompartment, MemberWritesOut bool
}

func ff7MatrixOf(t *testing.T, db *sql.DB) ff7Matrix {
	t.Helper()
	ctx := context.Background()
	var m ff7Matrix
	var err error
	m.OutsiderReadsMember, err = store.CanRead(ctx, db, ffOutTo, ffAlpha)
	require.NoError(t, err)
	m.SiblingReadsSibling, err = store.CanRead(ctx, db, ffGamma, ffAlpha)
	require.NoError(t, err)
	m.PlainReadsCompartment, err = store.CanRead(ctx, db, ffAlpha, ffBeta)
	require.NoError(t, err)
	m.MemberWritesOut, err = store.CanWrite(ctx, db, ffAlpha, ffOutTo)
	require.NoError(t, err)
	return m
}

// ff7Switch saves Settings -> Features with family fences on or off (every
// other feature off), as the switch's own autosave posts it.
func ff7Switch(t *testing.T, mux *http.ServeMux, db *sql.DB, on bool) {
	t.Helper()
	body := ""
	if on {
		body = url.Values{"feature_family_fences": {"1"}}.Encode()
	}
	rr := postForm(mux, "/console/settings/features", body)
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	eff, _, err := store.FeaturesConfig(context.Background(), db, config.Features{})
	require.NoError(t, err)
	require.Equal(t, on, eff.FamilyFences)
}

// ff7Apply previews change on the family page and applies it with the
// preview's hash and the confirm, as the bearer key (no peer_auth: a release
// takes the confirm too).
func ff7Apply(t *testing.T, mux *http.ServeMux, change url.Values) {
	t.Helper()
	p := ffPreview(t, mux, change)
	rr := ffPost(t, mux, ffChangePath, ffApplyForm(change, p.Hash), nil)
	require.Equal(t, http.StatusOK, rr.Code, "%s: %s", change.Get("kind"), rr.Body.String())
}

// ff7FamilyRoutes reads the family page as JSON: its status, and its data
// when it answers.
func ff7FamilyRoutes(t *testing.T, mux *http.ServeMux) (int, familiesData) {
	t.Helper()
	req := authedReq(httptest.NewRequest(http.MethodGet, "/console/families?format=json", nil))
	req.Header.Set("Accept", "application/json")
	rr := do(mux, req)
	var data familiesData
	if rr.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &data))
	}
	return rr.Code, data
}

// ff7FencePreview is the status a new fence's preview answers.
func ff7FencePreview(t *testing.T, mux *http.ServeMux) int {
	t.Helper()
	req := authedReq(httptest.NewRequest(http.MethodGet,
		ffPreviewPath(url.Values{"kind": {"fence"}, "level": {"confidential"}, "members": {ffAlpha}}), nil))
	req.Header.Set("Accept", "application/json")
	return do(mux, req).Code
}

// The switch toggles cleanly both ways. On then off with no fence made is
// today's behavior exactly: the family routes answer the switched-off page and
// the matrix is the open one. A fence made while it is on keeps holding with
// it off -- the matrix still refuses what the fence refuses -- and shows
// read-only, its changes refused; on again, it can be changed, and once it is
// unfenced and its projects opened, off is today's behavior again.
func TestFF7FamilyFences_TogglesCleanlyBothWays(t *testing.T) {
	ctx := context.Background()
	db, mux := newConsoleFeatures(t, config.Features{})
	ffProjects(t, db)
	require.NoError(t, store.SetProjectIsolation(ctx, db, ffBeta, core.IsolationConfidential))
	today := ff7MatrixOf(t, db)
	require.Equal(t, ff7Matrix{OutsiderReadsMember: true, SiblingReadsSibling: true, PlainReadsCompartment: false,
		MemberWritesOut: true}, today, "the matrix before any fence: only beta's own fence holds")

	code, data := ff7FamilyRoutes(t, mux)
	require.Equal(t, http.StatusOK, code, "the open families' screen answers whatever the switch says")
	require.False(t, data.On)
	require.Equal(t, http.StatusForbidden, ff7FencePreview(t, mux), "off with no fence: no fence previews")

	// On, then off, with no fence made: nothing of it is left.
	ff7Switch(t, mux, db, true)
	code, data = ff7FamilyRoutes(t, mux)
	require.Equal(t, http.StatusOK, code)
	require.True(t, data.On)
	require.Equal(t, http.StatusOK, ff7FencePreview(t, mux))
	ff7Switch(t, mux, db, false)
	code, data = ff7FamilyRoutes(t, mux)
	require.Equal(t, http.StatusOK, code)
	require.False(t, data.On)
	require.Empty(t, data.Families)
	require.Equal(t, http.StatusForbidden, ff7FencePreview(t, mux))
	require.Equal(t, today, ff7MatrixOf(t, db))
	require.Empty(t, ffEvents(t, db), "no family change was recorded")

	// On: fence a confidential family of alpha, gamma (plain) and beta (a
	// compartment at its own level).
	ff7Switch(t, mux, db, true)
	ff7Apply(t, mux, url.Values{"kind": {"fence"}, "level": {"confidential"}, "members": {ffAlpha, ffBeta, ffGamma}})
	fenced := ff7Matrix{OutsiderReadsMember: false, SiblingReadsSibling: true, PlainReadsCompartment: false,
		MemberWritesOut: false}
	require.Equal(t, fenced, ff7MatrixOf(t, db))

	// Off: the fence keeps holding, shown read-only; no change applies.
	ff7Switch(t, mux, db, false)
	require.Equal(t, fenced, ff7MatrixOf(t, db), "enforcement never reads the switch")
	code, data = ff7FamilyRoutes(t, mux)
	require.Equal(t, http.StatusOK, code)
	require.False(t, data.On)
	require.True(t, data.ReadOnly)
	require.Len(t, data.Families, 1)
	level := url.Values{"kind": {"level"}, "level": {"sealed"}}
	p := ffPreview(t, mux, level)
	rr := ffPost(t, mux, ffChangePath, ffApplyForm(level, p.Hash), nil)
	require.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "disabled")
	require.Len(t, ffEvents(t, db), 1, "only the fence")

	// On again: unfence. Its members leave at the level they presented, never
	// open (a release), so opening them is today's loosen, per project.
	ff7Switch(t, mux, db, true)
	ff7Apply(t, mux, url.Values{"kind": {"unfence"}})
	families, err := store.FencedFamilies(ctx, db)
	require.NoError(t, err)
	require.Empty(t, families)
	for _, slug := range []string{ffAlpha, ffGamma} {
		iso, err := store.IsolationOf(ctx, db, slug)
		require.NoError(t, err)
		require.Equal(t, core.IsolationConfidential, iso, "%s left at its family's level", slug)
		require.NoError(t, store.SetProjectIsolation(ctx, db, slug, core.IsolationOpen))
	}

	// Off again: today's behavior, as it was before the switch was ever on.
	ff7Switch(t, mux, db, false)
	code, data = ff7FamilyRoutes(t, mux)
	require.Equal(t, http.StatusOK, code)
	require.Empty(t, data.Families)
	require.Equal(t, http.StatusForbidden, ff7FencePreview(t, mux))
	require.Equal(t, today, ff7MatrixOf(t, db))
	settings := getHTMLBody(t, mux, "/console/settings?s=workspaces")
	require.NotContains(t, settings, "workspace-tag fenced", "no fence left to name")
}
