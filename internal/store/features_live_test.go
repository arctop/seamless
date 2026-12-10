package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"weak"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

// endedCtx is a request that ended before its read: the read fails, as one
// that ran out of a hook's time does.
func endedCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// A live read that fails keeps the handle's last good override instead of the
// file/env base, and a read that succeeds replaces it, so the owner's off
// applies at once. Only a handle with nothing read yet answers the base.
func TestLiveFeaturesConfig_AFailedReadKeepsTheLastGoodOverride(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ended := endedCtx(t)
	// Written as a row, not saved through the handle, so nothing is kept yet.
	require.NoError(t, SetSetting(ctx, db, SettingFeaturesConfig, `{"tool_rules":true}`))

	got, overridden, err := LiveFeaturesConfig(ended, db, config.Features{})
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "file/env")
	require.False(t, overridden)
	require.Equal(t, config.Features{}, got, "nothing read yet: the file/env base")

	got, overridden, err = LiveFeaturesConfig(ctx, db, config.Features{})
	require.NoError(t, err)
	require.True(t, overridden)
	require.True(t, got.ToolRules, "on in the override, off in the file")

	got, overridden, err = LiveFeaturesConfig(ended, db, config.Features{})
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "kept the last good override")
	require.True(t, overridden)
	require.True(t, got.ToolRules, "a failed read keeps the last good override")

	// A row that does not decode fails the read too.
	require.NoError(t, SetSetting(ctx, db, SettingFeaturesConfig, `{not json`))
	got, _, err = LiveFeaturesConfig(ctx, db, config.Features{})
	require.Error(t, err)
	require.True(t, got.ToolRules)

	// A read that succeeds replaces it: the owner's off applies at once.
	require.NoError(t, SetSetting(ctx, db, SettingFeaturesConfig, `{"tool_rules":false}`))
	got, _, err = LiveFeaturesConfig(ctx, db, config.Features{})
	require.NoError(t, err)
	require.False(t, got.ToolRules)
	got, _, err = LiveFeaturesConfig(ended, db, config.Features{})
	require.Error(t, err)
	require.False(t, got.ToolRules, "and is the one a failed read keeps")

	// FeaturesConfig, the strict read, answers the base on a failure, and its
	// reads that succeed are kept too.
	require.NoError(t, SetSetting(ctx, db, SettingFeaturesConfig, `{"research":true}`))
	got, _, err = FeaturesConfig(ended, db, config.Features{})
	require.Error(t, err)
	require.False(t, got.Research, "the strict read never answers a remembered row")
	_, _, err = FeaturesConfig(ctx, db, config.Features{})
	require.NoError(t, err)
	got, _, err = LiveFeaturesConfig(ended, db, config.Features{})
	require.Error(t, err)
	require.True(t, got.Research)
}

// A save through the handle is its last good at once: a request whose read
// fails right after the owner turns a feature off reads it off.
func TestLiveFeaturesConfig_ASaveIsTheLastGood(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ended := endedCtx(t)

	require.NoError(t, SetFeaturesConfig(ctx, db, config.Features{Screening: true}))
	got, overridden, err := LiveFeaturesConfig(ended, db, config.Features{})
	require.Error(t, err)
	require.True(t, overridden)
	require.True(t, got.Screening, "saved on, with no read since")

	require.NoError(t, SetFeaturesConfig(ctx, db, config.Features{}))
	got, _, err = LiveFeaturesConfig(ended, db, config.Features{})
	require.Error(t, err)
	require.False(t, got.Screening, "saved off: off at once")

	require.NoError(t, SetFeaturesConfig(ctx, db, config.Features{Screening: true}))
	require.NoError(t, ClearFeaturesConfig(ctx, db))
	got, overridden, err = LiveFeaturesConfig(ended, db, config.Features{Research: true})
	require.Error(t, err)
	require.False(t, overridden, "a reset is no row")
	require.Equal(t, config.Features{Research: true}, got, "a reset hands the features back to the base")
}

// What is kept is the row, not an answer: each caller lays it over its own
// base, so a field the row does not hold keeps that caller's base value.
func TestLiveFeaturesConfig_KeepsTheRowNotTheAnswer(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	require.NoError(t, SetSetting(ctx, db, SettingFeaturesConfig, `{"research":true}`))
	_, _, err := LiveFeaturesConfig(ctx, db, config.Features{})
	require.NoError(t, err)

	got, _, err := LiveFeaturesConfig(endedCtx(t), db, config.Features{RepoLocks: true})
	require.Error(t, err)
	require.Equal(t, config.Features{Research: true, RepoLocks: true}, got)
}

// The last good is the handle's: another handle on the same file keeps its
// own, and has nothing to keep until it reads.
func TestLiveFeaturesConfig_PerHandle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	a, err := OpenFresh(t, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Close() })
	b, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.Close() })
	ctx := context.Background()

	require.NoError(t, SetFeaturesConfig(ctx, a, config.Features{Warrants: true}))
	got, _, err := LiveFeaturesConfig(endedCtx(t), b, config.Features{})
	require.Error(t, err)
	require.False(t, got.Warrants, "b has read nothing")

	_, _, err = LiveFeaturesConfig(ctx, b, config.Features{})
	require.NoError(t, err)
	got, _, err = LiveFeaturesConfig(endedCtx(t), b, config.Features{})
	require.Error(t, err)
	require.True(t, got.Warrants)
}

// A read that began before a save and ends after it never puts back the row
// the save replaced: the owner's off stays off.
func TestFeaturesMemo_AReadInFlightNeverUndoesASave(t *testing.T) {
	var m featuresMemo
	on := featuresRow{found: true, raw: `{"tool_rules":true}`}
	off := featuresRow{found: true, raw: `{"tool_rules":false}`}

	m.read(m.begin(), on)
	gen := m.begin() // a read starts, and finds the row still on
	m.saved(off)     // the owner's save lands while it runs
	m.read(gen, on)  // the read ends
	row, ok := m.last()
	require.True(t, ok)
	require.Equal(t, off, row)

	m.read(m.begin(), on) // a read that began after the save is kept
	row, _ = m.last()
	require.Equal(t, on, row)
}

// A handle's entry goes with the handle: the handles a test suite opens are
// not kept for the life of the process.
func TestFeaturesMemo_GoesWithItsHandle(t *testing.T) {
	// The handle lives only inside this func, so nothing holds it after.
	key := func() weak.Pointer[sql.DB] {
		db, err := sql.Open("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
		require.NoError(t, err)
		memoOf(db).saved(featuresRow{})
		require.NoError(t, db.Close())
		return weak.Make(db)
	}()
	require.True(t, hasMemo(key))

	deadline := time.Now().Add(10 * time.Second)
	for hasMemo(key) {
		require.True(t, time.Now().Before(deadline), "the entry outlived its handle")
		runtime.GC()
		runtime.Gosched()
	}
}

func hasMemo(key weak.Pointer[sql.DB]) bool {
	featuresMemos.mu.Lock()
	defer featuresMemos.mu.Unlock()
	_, ok := featuresMemos.m[key]
	return ok
}
