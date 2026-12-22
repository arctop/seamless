package main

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

// serve's live callers (write screening's and warrants' switches, the socket
// edge's requestsOn) keep the handle's last good override when a features
// read fails (liveFeatures), as the hooks and the MCP server do over the same
// handle; a read that succeeds replaces it, so the owner's off applies from
// the next request.
func TestLiveFeatures_AFailedReadKeepsTheLastOverride(t *testing.T) {
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	cfg := config.Defaults()
	ctx := context.Background()
	ended, cancel := context.WithCancel(ctx)
	cancel()
	screening := func(ctx context.Context) bool {
		return features.Enabled(liveFeatures(ctx, cfg, db, nil), features.Screening)
	}
	require.NoError(t, store.SetSetting(ctx, db, store.SettingFeaturesConfig,
		`{"screening":true,"warrants":true,"family_fences":true}`))

	require.False(t, screening(ended), "with nothing read yet, the file/env config")
	require.False(t, requestsOn(ended, cfg, db))
	require.True(t, screening(ctx), "on in the override, off in the file")
	require.True(t, screening(ended), "a failed read keeps the last override read")
	require.True(t, features.Enabled(liveFeatures(ended, cfg, db, nil), features.Warrants))
	require.True(t, requestsOn(ended, cfg, db), "access requests agree with the MCP server's and the hooks' reading")

	require.NoError(t, store.SetSetting(ctx, db, store.SettingFeaturesConfig,
		`{"screening":false,"warrants":false,"family_fences":false}`))
	require.False(t, requestsOn(ctx, cfg, db), "a read that succeeds replaces it")
	require.False(t, screening(ended), "and is the one a failed read keeps")
	require.False(t, requestsOn(ended, cfg, db))

	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{Screening: true}))
	require.True(t, screening(ended), "a save is kept at once")

	require.Equal(t, cfg.Features, liveFeatures(ctx, cfg, nil, nil), "no database, no override")
}

// peer_auth's family_fences check fails closed: a failed read is an error, on
// which the edge refuses the request, even when the handle's last good
// override, or the file, has it on, so a family-shaped restricted account
// never reaches a project on a remembered on. The other live callers keep the
// last good over the same failure.
func TestStoreLeases_FamilyFencesFailClosedOnAFailedRead(t *testing.T) {
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	cfg := config.Defaults()
	ctx := context.Background()
	ended, cancel := context.WithCancel(ctx)
	cancel()
	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{FamilyFences: true}))

	leases := storeLeasesWith(db, cfg.Features)
	on, err := leases.familyFences(ctx)
	require.NoError(t, err)
	require.True(t, on)
	on, err = leases.familyFences(ended)
	require.ErrorIs(t, err, context.Canceled, "a failed read is no answer")
	require.False(t, on, "and never opens a fence")
	require.True(t, requestsOn(ended, cfg, db), "where the other callers keep the last good")

	fileOn := cfg
	fileOn.Features.FamilyFences = true
	on, err = storeLeasesWith(db, fileOn.Features).familyFences(ended)
	require.Error(t, err)
	require.False(t, on, "not even with the file's on")
	require.False(t, familyFencesOn(ended, fileOn, db), "doctor reports it the same way")
	require.True(t, familyFencesOn(ctx, cfg, db))
}
