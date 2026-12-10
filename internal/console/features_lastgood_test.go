package console

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// A page whose features read fails keeps the request handle's last good
// override (store.LiveFeaturesConfig), so its gates and nav do not drop a
// feature the owner turned on here, and the Settings source chip still says
// an override is in force; a read that succeeds replaces it, and a save is
// kept at once.
func TestFeaturesConfig_AFailedReadKeepsTheLastOverride(t *testing.T) {
	db, svc := newTestService(t)
	ctx := context.Background()
	ended, cancel := context.WithCancel(ctx)
	cancel()
	require.NoError(t, store.SetSetting(ctx, db, store.SettingFeaturesConfig, `{"message_board":true}`))

	got, overridden := svc.featuresConfig(ended)
	require.False(t, overridden, "with nothing read yet, the file/env config")
	require.False(t, features.Enabled(got, features.MessageBoard))

	got, overridden = svc.featuresConfig(ctx)
	require.True(t, overridden)
	require.True(t, features.Enabled(got, features.MessageBoard), "on in the override, off in the file")
	got, overridden = svc.featuresConfig(ended)
	require.True(t, overridden, "the source chip keeps the override")
	require.True(t, features.Enabled(got, features.MessageBoard), "a failed read keeps the last override read")

	require.NoError(t, store.SetSetting(ctx, db, store.SettingFeaturesConfig, `{"message_board":false}`))
	require.False(t, features.Enabled(svc.effectiveFeatures(ctx), features.MessageBoard), "a read that succeeds replaces it")
	require.False(t, features.Enabled(svc.effectiveFeatures(ended), features.MessageBoard), "and is the one a failed read keeps")

	require.NoError(t, store.ClearFeaturesConfig(ctx, svc.writeDB()))
	got, overridden = svc.featuresConfig(ended)
	require.False(t, overridden, "a reset is kept at once")
	require.Equal(t, config.Features{}, got)
}
