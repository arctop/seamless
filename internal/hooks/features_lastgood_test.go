package hooks

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// A features override read that fails keeps the last good override of the
// handle (store.LiveFeaturesConfig): a hook whose read ran out of time behind
// a long statement turned a feature the owner had on only in the console off,
// with the file's off. Only a handle with nothing read or saved yet falls back
// to the file/env config.
func TestEffectiveFeatures_AFailedReadKeepsTheLastOverride(t *testing.T) {
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	// A read that runs out of time: the request's context ended first.
	ended, cancel := context.WithCancel(ctx)
	cancel()
	// The row as a migration or another process leaves it: nothing saved
	// through this handle, so nothing is kept yet.
	require.NoError(t, store.SetSetting(ctx, db, store.SettingFeaturesConfig, `{"tool_rules":true}`))

	h := NewHandler(Config{DB: db, APIKey: testKey})
	require.False(t, h.featureOn(ended, features.ToolRules), "with nothing read yet, the file/env config")
	require.True(t, h.featureOn(ctx, features.ToolRules), "on in the override, off in the file")
	require.True(t, h.featureOn(ended, features.ToolRules), "a failed read keeps the last override read")
	require.True(t, NewHandler(Config{DB: db, APIKey: testKey}).featureOn(ended, features.ToolRules),
		"the last good is the handle's, so another handler on it keeps it too")

	// A row that cannot be decoded fails the read too.
	require.NoError(t, store.SetSetting(ctx, db, store.SettingFeaturesConfig, "{not json"))
	require.True(t, h.featureOn(ctx, features.ToolRules))

	// A read that succeeds replaces the last one: the owner's off applies at once.
	require.NoError(t, store.SetSetting(ctx, db, store.SettingFeaturesConfig, `{"tool_rules":false}`))
	require.False(t, h.featureOn(ctx, features.ToolRules))
	require.False(t, h.featureOn(ended, features.ToolRules), "and is the one a failed read keeps")

	// So does a save: the console's on is kept before any hook reads it.
	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{ToolRules: true}))
	require.True(t, h.featureOn(ended, features.ToolRules))
}
