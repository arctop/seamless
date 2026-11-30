package update

// A client computer's binaries follow its server (plan:client-updates,
// decisions D-1 and D-3): when the daemon's answer to a session start names a
// newer release than the seam the hooks run (ServerBuildHeader), the hook
// starts `seamlessd update --follow-server X.Y.Z` beside it, which runs that
// release's verified installer over the install as it is. This file is the
// contract the two halves share: where the follower keeps its record, what
// the record says, and when the hook must not start another follower.
//
// A client keeps no data dir, so the record lives in the user's cache
// directory (os.UserCacheDir: ~/Library/Caches on macOS, $XDG_CACHE_HOME or
// ~/.cache on Linux, %LocalAppData% on Windows), under seamless/client-update.
// That directory exists on every OS without inventing a location, it is the
// account's own, and losing it costs one early retry at most. The data dir
// (~/.seamless) would make a client look like a computer that serves.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
)

const (
	// ClientBackoffBase is the wait after a client update's first failure in
	// a row. It doubles with each further failure, up to ClientBackoffMax.
	// The hook asks on every session start, many times an hour, and each try
	// downloads from GitHub, whose anonymous limit the computer shares; a
	// server's release changes every few days. Six hours is the daemon's own
	// update check interval (config.DefaultUpdateCheckInterval), and the cap
	// of a day means a failure that cleared by itself (the network, GitHub,
	// a laptop asleep) is retried at least daily.
	ClientBackoffBase = 6 * time.Hour
	// ClientBackoffMax caps the wait between failed client updates.
	ClientBackoffMax = 24 * time.Hour
	// ClientSuccessHold is how long the hook waits after a client update
	// that succeeded before it starts another for the same release. A
	// success replaces the seam the hooks run, so the next session start
	// runs the new one and has nothing to do; the hold only keeps an install
	// whose hooks still run an older seam from installing on every session
	// start.
	ClientSuccessHold = 6 * time.Hour
	// ClientRunWindow is how long a started client update counts as running
	// for the hook: the installer's own bound (fifteen minutes) and the
	// downloads around it, with room to spare. A follower that died without
	// finishing stops holding the next one back once it has passed.
	ClientRunWindow = 30 * time.Minute
)

// ClientStateDir is where a client computer's follower keeps its record and
// lock, under cacheDir (os.UserCacheDir).
func ClientStateDir(cacheDir string) string {
	return filepath.Join(cacheDir, "seamless", "client-update")
}

// UserClientStateDir is ClientStateDir for this account.
func UserClientStateDir() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("update.UserClientStateDir: %w", err)
	}
	return ClientStateDir(cache), nil
}

// ClientLockPath is the follower's lock in dir: one follower at a time.
func ClientLockPath(dir string) string { return filepath.Join(dir, "update.lock") }

// ClientRecordPath is the follower's record in dir, follow.json.
func ClientRecordPath(dir string) string { return filepath.Join(dir, "follow.json") }

// ClientLogPath is the last follower's log in dir: its steps and the
// installer's output.
func ClientLogPath(dir string) string { return filepath.Join(dir, "follow.log") }

// ClientRecord is the last client update, as the follower wrote it: begun
// (StartedAt set, FinishedAt zero) while it runs, and its outcome once done.
// Only the holder of ClientLockPath writes it.
type ClientRecord struct {
	// From is the release this computer ran, To the server's release it
	// installs.
	From Version `json:"from"`
	To   Version `json:"to"`
	// StartedAt and FinishedAt bound the run; FinishedAt is zero while it
	// runs (or when it died running).
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at,omitzero"`
	// OK reports a run that installed To and found the new seamlessd
	// reporting it.
	OK bool `json:"ok"`
	// Stage is where a failed run stopped: gates, fetch, verify, install or
	// confirm.
	Stage Stage `json:"stage,omitempty"`
	// Error says why it failed, for the owner.
	Error string `json:"error,omitempty"`
	// Failures counts the failed runs in a row: a failed run's count
	// includes itself, a running one's counts those before it, and a success
	// is zero.
	Failures int `json:"failures,omitempty"`
	// NextTry is when the hook may start another follower for a release no
	// newer than To (ClientBackoff after a failure, ClientSuccessHold after a
	// success).
	NextTry time.Time `json:"next_try,omitzero"`
}

// Finished reports whether the run the record describes has ended.
func (r ClientRecord) Finished() bool { return !r.FinishedAt.IsZero() }

// ClientBackoff is the wait after failures failed client updates in a row:
// ClientBackoffBase, doubled for each failure after the first, at most
// ClientBackoffMax.
func ClientBackoff(failures int) time.Duration {
	d := ClientBackoffBase
	for i := 1; i < failures && d < ClientBackoffMax; i++ {
		d *= 2
	}
	return min(d, ClientBackoffMax)
}

// ClientWait says why the hook must not start a follower for target now, ""
// when it may: one is running (started within ClientRunWindow and not
// finished), or the last one finished before its NextTry for a release no
// newer than target. A server that moved past the last run's release gets
// one try at once: what failed for one release may not fail for the next.
func ClientWait(r ClientRecord, target Version, now time.Time) string {
	switch {
	case r.StartedAt.IsZero():
		return ""
	case !r.Finished():
		if now.Before(r.StartedAt.Add(ClientRunWindow)) {
			return fmt.Sprintf("a client update to v%s is running", r.To)
		}
		return ""
	case target.Compare(r.To) > 0 || !now.Before(r.NextTry):
		return ""
	case r.OK:
		return fmt.Sprintf("v%s was installed at %s; the next try is after %s", r.To,
			r.FinishedAt.UTC().Format(time.RFC3339), r.NextTry.UTC().Format(time.RFC3339))
	default:
		return fmt.Sprintf("the update to v%s failed %d in a row; the next try is after %s", r.To, r.Failures,
			r.NextTry.UTC().Format(time.RFC3339))
	}
}

// ClientFollows reports whether a client's config lets it follow its server
// unattended: on unless update.auto is false (D-3: the client's own false is
// final), and off whenever update.check is false, which means no update
// traffic at all. It is the daemon's own rule (Effective) with no console
// override, since a client has none, for a release build.
func ClientFollows(u config.Update) bool {
	return Effective(u, config.UpdateOverride{}, true).Auto
}

// ClientTarget is the release a client follows to: the server's build token
// (ServerBuildHeader) when it names a release newer than own, ok false
// otherwise. A client never moves back: a server that went back to an older
// release than the client's leaves the client where it is.
func ClientTarget(serverBuild string, own Version) (Version, bool) {
	v, ok := ParseBuild(serverBuild)
	if !ok || v.Compare(own) <= 0 {
		return Version{}, false
	}
	return v, true
}

// ErrClientRecordCorrupt is a record that was read but does not decode: a
// hand edit, or a file system that lost the write. The next follower
// replaces it, so it holds nothing back.
var ErrClientRecordCorrupt = errors.New("the client update record does not decode")

// ReadClientRecord reads dir's record; a missing one is the zero record. One
// that does not decode is an error wrapping ErrClientRecordCorrupt; any other
// error is the file's (a permission, an I/O failure).
func ReadClientRecord(dir string) (ClientRecord, error) {
	path := ClientRecordPath(dir)
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ClientRecord{}, nil
	}
	if err != nil {
		return ClientRecord{}, fmt.Errorf("update.ReadClientRecord: %w", err)
	}
	var r ClientRecord
	if err := json.Unmarshal(raw, &r); err != nil {
		return ClientRecord{}, fmt.Errorf("update.ReadClientRecord: %w: %s: %w", ErrClientRecordCorrupt, path, err)
	}
	return r, nil
}

// WriteClientRecord replaces dir's record with r, atomically (temp file,
// fsync, rename), 0600 in a 0700 dir, its Error capped as an attempt's is
// (the whole story is in ClientLogPath). The caller holds ClientLockPath.
func WriteClientRecord(dir string, r ClientRecord) error {
	r.Error = core.TruncateWords(r.Error, attemptErrorMax)
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("update.WriteClientRecord: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("update.WriteClientRecord: %w", err)
	}
	if err := writeFileAtomic(ClientRecordPath(dir), append(raw, '\n'), 0o600); err != nil {
		return fmt.Errorf("update.WriteClientRecord: %w", err)
	}
	return nil
}
