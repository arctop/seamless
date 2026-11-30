package update

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var relaySelfT0 = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// The record's states: started, swapped (pending), finished; and what a
// failure leaves for the next try.
func TestRelaySelfRecord_States(t *testing.T) {
	var r RelaySelfRecord
	require.False(t, r.Running())
	require.False(t, r.Pending())
	require.False(t, r.Finished())
	require.Zero(t, r.FailuresBefore())

	r = RelaySelfRecord{From: Version{0, 7, 2}, To: Version{0, 7, 3}, StartedAt: relaySelfT0, Failures: 1}
	require.True(t, r.Running())
	require.False(t, r.Pending())
	r.SwappedAt = relaySelfT0.Add(time.Minute)
	require.False(t, r.Running())
	require.True(t, r.Pending())

	r.Fail(StageRollback, os.ErrDeadlineExceeded, relaySelfT0.Add(2*time.Minute))
	require.True(t, r.Finished())
	require.False(t, r.Pending())
	require.Equal(t, 2, r.Failures, "a failure counts itself")
	require.Equal(t, 2, r.FailuresBefore())
	require.Equal(t, StageRollback, r.Stage)
	require.True(t, strings.HasPrefix(r.Error, "rollback: "), r.Error)
	require.Equal(t, relaySelfT0.Add(2*time.Minute).Add(ClientBackoff(2)), r.NextTry, "twelve hours after a second failure")

	r.OK = true
	require.Zero(t, r.FailuresBefore(), "a success starts the count again")
}

// What holds a try back: only a failed attempt for a release no newer than
// the target, until its next try. A newer release gets one try at once.
func TestRelaySelfWait(t *testing.T) {
	failed := RelaySelfRecord{From: Version{0, 7, 2}, To: Version{0, 7, 3}, StartedAt: relaySelfT0, FinishedAt: relaySelfT0,
		Failures: 1, NextTry: relaySelfT0.Add(6 * time.Hour)}
	for _, tt := range []struct {
		name   string
		r      RelaySelfRecord
		target Version
		now    time.Time
		waits  bool
	}{
		{"no record", RelaySelfRecord{}, Version{0, 7, 3}, relaySelfT0, false},
		{"failed, same release, before the next try", failed, Version{0, 7, 3}, relaySelfT0.Add(time.Hour), true},
		{"failed, an older release", failed, Version{0, 7, 1}, relaySelfT0.Add(time.Hour), true},
		{"failed, at the next try", failed, Version{0, 7, 3}, relaySelfT0.Add(6 * time.Hour), false},
		{"failed, a newer release", failed, Version{0, 7, 4}, relaySelfT0.Add(time.Hour), false},
		{"succeeded", RelaySelfRecord{To: Version{0, 7, 3}, StartedAt: relaySelfT0, FinishedAt: relaySelfT0, OK: true},
			Version{0, 7, 3}, relaySelfT0, false},
		{"still running", RelaySelfRecord{To: Version{0, 7, 3}, StartedAt: relaySelfT0}, Version{0, 7, 3}, relaySelfT0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			why := RelaySelfWait(tt.r, tt.target, tt.now)
			if !tt.waits {
				require.Empty(t, why)
				return
			}
			require.Contains(t, why, "the update to v0.7.3 failed 1 in a row; the next try is after 2026-11-30T18:00:00Z")
		})
	}
}

// The pacing the relay is held to: a first look after it settles, then
// hourly, a confirmation window, and a bounded number of starts.
func TestRelaySelfPacing(t *testing.T) {
	require.Equal(t, 2*time.Minute, RelaySelfFirstCheck)
	require.Equal(t, time.Hour, RelaySelfCheckInterval)
	require.Equal(t, 2*time.Minute, RelaySelfConfirmWindow)
	require.Less(t, RelaySelfConfirmPoll, RelaySelfConfirmWindow)
	require.Equal(t, 3, RelaySelfMaxBoots)
	require.Equal(t, ".seamlessd.rollback", RelaySelfRollbackName, "the system updater's kept name (rollbackName)")
	require.Equal(t, ".seamlessd.new", RelaySelfStagedName, "the system updater's staged name, and the root step's")
}

// The record round-trips, 0644 for doctor run as another account, its error
// capped; a missing one is the zero record; one that does not decode, or is
// not a regular file, wraps ErrRelaySelfRecordCorrupt.
func TestRelaySelfRecord_ReadWrite(t *testing.T) {
	dir := t.TempDir()
	r, err := ReadRelaySelfRecord(dir)
	require.NoError(t, err)
	require.Zero(t, r)

	want := RelaySelfRecord{From: Version{0, 7, 2}, To: Version{0, 7, 3}, StartedAt: relaySelfT0, SwappedAt: relaySelfT0.Add(time.Minute),
		Boots: 2, Error: strings.Repeat("word ", 1000)}
	require.NoError(t, WriteRelaySelfRecord(dir, want))
	got, err := ReadRelaySelfRecord(dir)
	require.NoError(t, err)
	require.LessOrEqual(t, len([]rune(got.Error)), attemptErrorMax)
	got.Error, want.Error = "", ""
	require.Equal(t, want, got)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(RelaySelfRecordPath(dir))
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o644), info.Mode().Perm())
	}

	require.NoError(t, os.WriteFile(RelaySelfRecordPath(dir), []byte("{not json"), 0o644))
	_, err = ReadRelaySelfRecord(dir)
	require.ErrorIs(t, err, ErrRelaySelfRecordCorrupt)

	if runtime.GOOS != "windows" {
		require.NoError(t, os.Remove(RelaySelfRecordPath(dir)))
		require.NoError(t, os.Symlink(filepath.Join(dir, "elsewhere"), RelaySelfRecordPath(dir)))
		_, err = ReadRelaySelfRecord(dir)
		require.ErrorIs(t, err, ErrRelaySelfRecordCorrupt, "a symlink is not the relay's record")
	}
}
