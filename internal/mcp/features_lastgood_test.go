package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// A tool call whose features read fails keeps the handle's last good override
// (store.LiveFeaturesConfig) rather than the file/env config, so a feature the
// owner turned on only in the console keeps its tools; a read that succeeds
// replaces it, so the owner's off applies from the next call.
func TestEffectiveFeatures_AFailedReadKeepsTheLastOverride(t *testing.T) {
	s, db := newBindingsServer(t)
	ctx := context.Background()
	ended, cancel := context.WithCancel(ctx)
	cancel()
	require.NoError(t, store.SetSetting(ctx, db, store.SettingFeaturesConfig, `{"research":true}`))

	require.False(t, s.researchEnabled(ended), "with nothing read yet, the file/env config")
	require.True(t, s.researchEnabled(ctx), "on in the override, off in the file")
	require.True(t, s.researchEnabled(ended), "a failed read keeps the last override read")
	require.NotContains(t, features.HiddenTools(s.effectiveFeatures(ended)), "lab_open",
		"so the feature's tools stay listed")

	require.NoError(t, store.SetSetting(ctx, db, store.SettingFeaturesConfig, `{"research":false}`))
	require.False(t, s.researchEnabled(ctx), "a read that succeeds replaces it")
	require.False(t, s.researchEnabled(ended), "and is the one a failed read keeps")

	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{Research: true}))
	require.True(t, s.researchEnabled(ended), "a save is kept at once")
}
