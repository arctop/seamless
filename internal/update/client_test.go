package update

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

func clientFollowVersion(t *testing.T, s string) Version {
	t.Helper()
	v, ok := Parse(s)
	require.True(t, ok, s)
	return v
}

func TestClientFollowBackoff_DoublesFromSixHoursToADay(t *testing.T) {
	require.Equal(t, 6*time.Hour, ClientBackoff(1))
	require.Equal(t, 12*time.Hour, ClientBackoff(2))
	require.Equal(t, 24*time.Hour, ClientBackoff(3))
	require.Equal(t, 24*time.Hour, ClientBackoff(4))
	require.Equal(t, 24*time.Hour, ClientBackoff(1000))
}

// A client only ever moves forward, to a release the server's header names
// in BuildToken's one spelling.
func TestClientFollowTarget(t *testing.T) {
	own := clientFollowVersion(t, "0.11.3")
	for _, tc := range []struct {
		header string
		want   string // "" for no target
	}{
		{"0.11.4", "0.11.4"},
		{"0.12.0", "0.12.0"},
		{"0.11.3", ""},         // the same release
		{"0.11.2", ""},         // a server that went back: the client stays
		{"", ""},               // no header: an older server
		{"0.11.4+source", ""},  // a source build serves
		{"v0.11.4", ""},        // not BuildToken's spelling
		{" 0.11.4-rc1", ""},    // a candidate
		{"0.11.4, 0.12.0", ""}, // garbage
		{"999999.0.0", "999999.0.0"},
	} {
		got, ok := ClientTarget(tc.header, own)
		if tc.want == "" {
			require.False(t, ok, tc.header)
			continue
		}
		require.True(t, ok, tc.header)
		require.Equal(t, tc.want, got.String())
	}
}

// update.auto: false in the client's own config is final, and update.check:
// false (no update traffic at all) turns following off too; unset follows.
func TestClientFollows_TheClientsOwnConfigDecides(t *testing.T) {
	on, off := true, false
	require.True(t, ClientFollows(config.Defaults().Update), "the default follows (D-3)")
	require.True(t, ClientFollows(config.Update{Auto: &on}))
	require.True(t, ClientFollows(config.Update{Check: &on}))
	require.False(t, ClientFollows(config.Update{Auto: &off}))
	require.False(t, ClientFollows(config.Update{Check: &off}))
	require.False(t, ClientFollows(config.Update{Check: &off, Auto: &on}))
}

func TestClientFollowWait(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	v := func(s string) Version { return clientFollowVersion(t, s) }
	failed := ClientRecord{From: v("0.11.3"), To: v("0.11.4"), StartedAt: now.Add(-2 * time.Hour), FinishedAt: now.Add(-2 * time.Hour),
		Stage: StageFetch, Error: "fetch: no network", Failures: 2, NextTry: now.Add(10 * time.Hour)}
	succeeded := ClientRecord{From: v("0.11.3"), To: v("0.11.4"), StartedAt: now.Add(-time.Hour), FinishedAt: now.Add(-time.Hour),
		OK: true, NextTry: now.Add(5 * time.Hour)}
	running := ClientRecord{From: v("0.11.3"), To: v("0.11.4"), StartedAt: now.Add(-5 * time.Minute)}

	require.Empty(t, ClientWait(ClientRecord{}, v("0.11.4"), now), "nothing recorded")
	require.Contains(t, ClientWait(running, v("0.11.4"), now), "is running")
	require.Contains(t, ClientWait(running, v("0.12.0"), now), "is running", "one follower at a time, whatever it installs")
	stale := running
	stale.StartedAt = now.Add(-ClientRunWindow)
	require.Empty(t, ClientWait(stale, v("0.11.4"), now), "a follower that died running stops holding the next back")

	require.Contains(t, ClientWait(failed, v("0.11.4"), now), "failed 2 in a row")
	require.Empty(t, ClientWait(failed, v("0.11.5"), now), "a newer release than the one that failed gets a try at once")
	require.Empty(t, ClientWait(failed, v("0.11.4"), failed.NextTry), "the backoff ends at NextTry")

	require.Contains(t, ClientWait(succeeded, v("0.11.4"), now), "was installed")
	require.Empty(t, ClientWait(succeeded, v("0.12.0"), now))
	require.Empty(t, ClientWait(succeeded, v("0.11.4"), succeeded.NextTry))
}

func TestClientFollowRecord_RoundTripsPrivately(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "seamless", "client-update")
	got, err := ReadClientRecord(dir)
	require.NoError(t, err)
	require.Equal(t, ClientRecord{}, got, "no record yet")

	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	rec := ClientRecord{From: clientFollowVersion(t, "0.11.3"), To: clientFollowVersion(t, "0.11.4"), StartedAt: now,
		FinishedAt: now.Add(time.Minute), Stage: StageVerify, Error: "verify: bad bundle", Failures: 1, NextTry: now.Add(6 * time.Hour)}
	require.NoError(t, WriteClientRecord(dir, rec))
	got, err = ReadClientRecord(dir)
	require.NoError(t, err)
	require.Equal(t, rec, got)

	begun := ClientRecord{From: rec.From, To: rec.To, StartedAt: now}
	require.NoError(t, WriteClientRecord(dir, begun))
	raw, err := os.ReadFile(ClientRecordPath(dir))
	require.NoError(t, err)
	require.NotContains(t, string(raw), "finished_at", "a running follower has no finish")
	require.NotContains(t, string(raw), "next_try")
	got, err = ReadClientRecord(dir)
	require.NoError(t, err)
	require.False(t, got.Finished())

	if runtime.GOOS != "windows" {
		info, err := os.Stat(ClientRecordPath(dir))
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		info, err = os.Stat(dir)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	}

	require.NoError(t, os.WriteFile(ClientRecordPath(dir), []byte(`{"to":"not a version"}`), 0o600))
	_, err = ReadClientRecord(dir)
	require.ErrorIs(t, err, ErrClientRecordCorrupt, "a record that does not parse is an error, never a zero record")
}

func TestClientFollowStateDir_IsTheCachesSeamlessFolder(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "cache")
	dir := ClientStateDir(cache)
	require.Equal(t, filepath.Join(cache, "seamless", "client-update"), dir)
	require.Equal(t, filepath.Join(dir, "update.lock"), ClientLockPath(dir))
	require.Equal(t, filepath.Join(dir, "follow.json"), ClientRecordPath(dir))
	require.Equal(t, filepath.Join(dir, "follow.log"), ClientLogPath(dir))
}
