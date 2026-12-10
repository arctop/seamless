package retrieve

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/store"
)

// An assembly whose features read fails keeps the handle's last good override
// (store.LiveFeaturesConfig), so a briefing keeps the lock lines of repo locks
// the owner turned on only in the console; a read that succeeds replaces it,
// so the owner's off applies from the next assembly.
func TestEffectiveFeatures_AFailedReadKeepsTheLastOverride(t *testing.T) {
	db := setupDB(t)
	svc := New(db, nil, budgets(), nil)
	ctx := context.Background()
	ended, cancel := context.WithCancel(ctx)
	cancel()
	require.NoError(t, store.SetSetting(ctx, db, store.SettingFeaturesConfig, `{"repo_locks":true}`))

	require.False(t, repoLocksOn(svc.featuresOnce(ended)), "with nothing read yet, the file/env config")
	require.True(t, repoLocksOn(svc.featuresOnce(ctx)), "on in the override, off in the file")
	require.True(t, repoLocksOn(svc.featuresOnce(ended)), "a failed read keeps the last override read")

	require.NoError(t, store.SetSetting(ctx, db, store.SettingFeaturesConfig, `{"repo_locks":false}`))
	require.False(t, repoLocksOn(svc.featuresOnce(ctx)), "a read that succeeds replaces it")
	require.False(t, repoLocksOn(svc.featuresOnce(ended)), "and is the one a failed read keeps")

	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{RepoLocks: true}))
	require.True(t, repoLocksOn(svc.featuresOnce(ended)), "a save is kept at once")
}
