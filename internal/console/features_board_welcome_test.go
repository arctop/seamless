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

// The message board's Settings row: off by default, its glyph, and the three
// agent tools turning it off hides. Tells are gone: no row.
func TestFeatureCards_MessageBoardRowAndNoTell(t *testing.T) {
	cards := featureCards(config.Features{}, navCounts{})
	require.Len(t, cards, 8)
	var board featureCard
	for _, c := range cards {
		require.NotEqual(t, "tell", c.Key, "the tell feature is retired")
		if c.Key == string(features.MessageBoard) {
			board = c
		}
	}
	require.Equal(t, "feature_message_board", board.Field)
	require.False(t, board.Enabled)
	require.Equal(t, []string{"board_post", "board_read", "board_channel"}, board.Tools)
	require.Equal(t, "share-2", board.Icon)
	for _, c := range featureCards(config.Features{MessageBoard: true}, navCounts{}) {
		if c.Key == string(features.MessageBoard) {
			require.True(t, c.Enabled)
		}
	}
}

// The Home welcome card offers the message board beside write screening and
// tool-time rules, unchecked: a level choice or a dismissal without the box
// leaves it off; ticked, it turns on through the same record as Settings ->
// Features, every other feature left as it was, and the card stops offering
// it. The card offers no tells.
func TestWelcomeCard_OffersMessageBoardUncheckedAndTurnsItOn(t *testing.T) {
	ctx := context.Background()
	f := newHeldConsole(t, config.Features{}, "basic")
	page := getPeek(t, f.mux, "/console/").Body.String()
	require.Contains(t, page, `data-welcome-optin="message_board"`)
	require.NotContains(t, page, `data-welcome-optin="tell"`)
	require.NotContains(t, page, "feature_tell")
	box := regexpFind(t, page, `<input type="checkbox" name="feature_message_board" value="1"[^>]*>`)
	require.NotContains(t, box, "checked", "the opt-in starts unchecked")
	require.Contains(t, page, "Also turn on the message board")

	rr := postForm(f.mux, "/console/settings/level", "level=standard&return=/console/")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	eff, _, err := store.FeaturesConfig(ctx, f.db, config.Features{})
	require.NoError(t, err)
	require.False(t, eff.MessageBoard, "a level choice without the box leaves the board off")
	require.Empty(t, featureEvents(t, f.db))

	// A present box with another value is refused, never read as off.
	rr = postForm(f.mux, "/console/settings/level/welcome", "return=/console/&feature_message_board=yes")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), "error=")

	// A retired tell box posted by a page rendered before the upgrade is no
	// box at all.
	rr = postForm(f.mux, "/console/settings/level/welcome", "return=/console/&feature_tell=1&feature_message_board=1")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.NotContains(t, rr.Header().Get("Location"), "error=")
	eff, overridden, err := store.FeaturesConfig(ctx, f.db, config.Features{})
	require.NoError(t, err)
	require.True(t, overridden, "stored as the same override row Settings -> Features writes")
	require.Equal(t, config.Features{MessageBoard: true}, eff, "every other feature is left as it was")
	evs := featureEvents(t, f.db)
	require.Len(t, evs, 1)
	states := evs[0].Payload["features"].(map[string]any)
	require.Equal(t, true, states["message_board"])
	require.NotContains(t, states, "tell")

	require.NoError(t, store.SetSetting(ctx, f.db, store.SettingConsoleLevel,
		`{"level":"standard","source":"chosen","welcomed":false}`))
	require.NotContains(t, getPeek(t, f.mux, "/console/").Body.String(), `data-welcome-optin="message_board"`,
		"once on, the card no longer offers it")
}
