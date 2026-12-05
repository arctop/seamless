package console

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// The tell feature's Settings row: off by default, its glyph, and a hint that
// names the one agent tool turning it off hides.
func TestFeatureCards_TellRow(t *testing.T) {
	cards := featureCards(config.Features{}, navCounts{})
	tell := cards[4]
	require.Equal(t, string(features.Tell), tell.Key)
	require.Equal(t, "feature_tell", tell.Field)
	require.False(t, tell.Enabled)
	require.Equal(t, []string{"session_tell"}, tell.Tools)
	require.Equal(t, "Turning this off hides 1 agent tool (session_tell).", tell.WhenOff)
	require.Equal(t, "message-square", tell.Icon)
	require.Empty(t, tell.Kept, "a tell keeps no data of its own")
	require.True(t, featureCards(config.Features{Tell: true}, navCounts{})[4].Enabled)
}

// The Home welcome card offers tells beside write screening, unchecked: a
// level choice or a dismissal without the box leaves them off; ticked, they
// turn on through the same record as Settings -> Features, every other
// feature left as it was, and the card stops offering them.
func TestWelcomeCard_OffersTellUncheckedAndTurnsItOn(t *testing.T) {
	ctx := context.Background()
	f := newHeldConsole(t, config.Features{}, "basic")
	page := getPeek(t, f.mux, "/console/").Body.String()
	require.Contains(t, page, `data-welcome-optin="tell"`)
	box := regexpFind(t, page, `<input type="checkbox" name="feature_tell" value="1"[^>]*>`)
	require.NotContains(t, box, "checked", "the opt-in starts unchecked")
	require.Contains(t, page, "Also turn on tells")

	rr := postForm(f.mux, "/console/settings/level", "level=standard&return=/console/")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	eff, _, err := store.FeaturesConfig(ctx, f.db, config.Features{})
	require.NoError(t, err)
	require.False(t, eff.Tell, "a level choice without the box leaves tells off")
	require.Empty(t, featureEvents(t, f.db))

	// A present box with another value is refused, never read as off.
	rr = postForm(f.mux, "/console/settings/level/welcome", "return=/console/&feature_tell=yes")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), "error=")

	rr = postForm(f.mux, "/console/settings/level/welcome", "return=/console/&feature_tell=1")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	eff, overridden, err := store.FeaturesConfig(ctx, f.db, config.Features{})
	require.NoError(t, err)
	require.True(t, overridden, "stored as the same override row Settings -> Features writes")
	require.Equal(t, config.Features{Tell: true}, eff, "every other feature is left as it was")
	evs := featureEvents(t, f.db)
	require.Len(t, evs, 1)
	require.Equal(t, true, evs[0].Payload["features"].(map[string]any)["tell"])

	require.NoError(t, store.SetSetting(ctx, f.db, store.SettingConsoleLevel,
		`{"level":"standard","source":"chosen","welcomed":false}`))
	require.NotContains(t, getPeek(t, f.mux, "/console/").Body.String(), `data-welcome-optin="tell"`,
		"once on, the card no longer offers it")
}
