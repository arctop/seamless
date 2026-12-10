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

// A features override read that fails keeps the last override read: a hook
// whose read ran out of time behind a long statement turned a feature the
// owner had on only in the console off, with the file's off. Only a hook with
// nothing read yet falls back to the file/env config.
func TestEffectiveFeatures_AFailedReadKeepsTheLastOverride(t *testing.T) {
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{ToolRules: true}))

	h := NewHandler(Config{DB: db, APIKey: testKey})
	require.True(t, h.featureOn(ctx, features.ToolRules), "on in the override, off in the file")

	// A read that runs out of time: the request's context ended first.
	ended, cancel := context.WithCancel(ctx)
	cancel()
	require.True(t, h.featureOn(ended, features.ToolRules), "a failed read keeps the last override read")
	require.False(t, NewHandler(Config{DB: db, APIKey: testKey}).featureOn(ended, features.ToolRules),
		"with nothing read yet, the file/env config")

	// A row that cannot be decoded fails the read too.
	require.NoError(t, store.SetSetting(ctx, db, store.SettingFeaturesConfig, "{not json"))
	require.True(t, h.featureOn(ctx, features.ToolRules))

	// A read that succeeds replaces the last one: the owner's off applies at once.
	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{}))
	require.False(t, h.featureOn(ctx, features.ToolRules))
	require.False(t, h.featureOn(ended, features.ToolRules), "and is the one a failed read keeps")
}
