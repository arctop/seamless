package update

// A client computer's relay follows its server by itself, as an opt-in
// (plan:client-updates, decision D-2): when the relay's own account owns the
// directory root's copy of seamlessd lives in (/opt/seamless/bin) and the
// binary in it -- the owner handed both over, chown -R, as an administrator --
// the relay asks the server which release it runs and, when that is newer than
// its own, verifies the release, swaps the binary in place and exits, so its
// service manager starts the new one. Anywhere else the relay only reports its
// build, and the owner updates root's copy with `seamlessd relay upgrade`.
//
// This file is the record and the pacing both halves of a swap read: the relay
// that swaps, and the new relay that confirms it reached the server, or puts
// the old binary back. The record lives beside the binaries it swaps, in the
// directory the opt-in handed over, 0644 so doctor run as the owner can say
// what happened; it names releases, times and the updater's own error text,
// never the server's address.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/arctop/seamless/internal/core"
)

const (
	// RelaySelfFirstCheck is how long after it starts the relay first asks
	// the server which release it runs: long enough that a new relay
	// confirming a swap has done so, and that a relay its service manager
	// restarts every few seconds never asks at all.
	RelaySelfFirstCheck = 2 * time.Minute
	// RelaySelfCheckInterval is how often the relay asks the server after
	// that: one small request to the server's /healthz, over the connection
	// the relay already holds. A failed ask waits for the next one; only an
	// attempt that downloads backs off (ClientBackoff).
	RelaySelfCheckInterval = time.Hour
	// RelaySelfConfirmWindow is how long a new relay has to reach the server
	// (/healthz answering 200 through its pinned client) before it puts the
	// old binary back. The swap happened moments after the old relay reached
	// it, so a new one that cannot is the new one's fault, or a network that
	// went away; either way the old binary is the safer one to run.
	RelaySelfConfirmWindow = 2 * time.Minute
	// RelaySelfConfirmPoll spaces the new relay's tries within the window.
	RelaySelfConfirmPoll = 5 * time.Second
	// RelaySelfMaxBoots is how many times the new binary may start without
	// confirming: a new relay that crashes before its confirmation is
	// started again by its service manager, and the start after these puts
	// the old binary back at once.
	RelaySelfMaxBoots = 3
)

// Names beside the binary in the relay's bin directory.
const (
	// RelaySelfRecordName is the record (RelaySelfRecord), 0644.
	RelaySelfRecordName = ".seamlessd.update.json"
	// RelaySelfLockName is the lock one relay holds for as long as it serves
	// from that directory, so no two relays swap one binary.
	RelaySelfLockName = ".seamlessd.update.lock"
	// RelaySelfRollbackName is the old binary while a swap waits to be
	// confirmed: a second name for it, made before the swap.
	RelaySelfRollbackName = ".seamlessd.rollback"
	// RelaySelfStagedName is the new binary while it is checked, before it
	// is renamed into place.
	RelaySelfStagedName = ".seamlessd.new"
)

// RelaySelfRecordPath is the record in the relay's bin directory dir.
func RelaySelfRecordPath(dir string) string { return filepath.Join(dir, RelaySelfRecordName) }

// RelaySelfRecord is the relay's last self-update, as the relay wrote it:
// started (StartedAt set), swapped (SwappedAt set: the new binary is in place
// and the old one kept as RelaySelfRollbackName), and finished, with its
// outcome. Only the relay holding RelaySelfLockName writes it.
type RelaySelfRecord struct {
	// From is the release the relay ran, To the server's release it installs.
	From Version `json:"from"`
	To   Version `json:"to"`
	// StartedAt is when the old relay began the attempt; SwappedAt when it
	// renamed the new binary into place, zero before that.
	StartedAt time.Time `json:"started_at"`
	SwappedAt time.Time `json:"swapped_at,omitzero"`
	// Boots counts the new binary's starts while the swap waits to be
	// confirmed.
	Boots int `json:"boots,omitempty"`
	// FinishedAt is zero while the attempt runs or waits to be confirmed.
	FinishedAt time.Time `json:"finished_at,omitzero"`
	// OK reports a swap the new relay confirmed by reaching the server.
	OK bool `json:"ok"`
	// RolledBack reports a swap undone: the old binary put back.
	RolledBack bool `json:"rolled_back,omitempty"`
	// Stage is where a failed attempt stopped: fetch, verify, install,
	// confirm or rollback.
	Stage Stage `json:"stage,omitempty"`
	// Error says why it failed, for the owner.
	Error string `json:"error,omitempty"`
	// Failures counts the failed attempts in a row, this one included once
	// it failed; a success is zero.
	Failures int `json:"failures,omitempty"`
	// NextTry is when the relay may try again for a release no newer than To.
	NextTry time.Time `json:"next_try,omitzero"`
}

// Finished reports whether the attempt the record describes has ended.
func (r RelaySelfRecord) Finished() bool { return !r.FinishedAt.IsZero() }

// Pending reports a swap that waits for the new relay to confirm it.
func (r RelaySelfRecord) Pending() bool { return !r.SwappedAt.IsZero() && !r.Finished() }

// Running reports an attempt that began and neither swapped nor finished:
// on a relay's start, one that died before it swapped anything.
func (r RelaySelfRecord) Running() bool {
	return !r.StartedAt.IsZero() && r.SwappedAt.IsZero() && !r.Finished()
}

// FailuresBefore is how many attempts in a row had failed before a new one:
// the record's count once it failed, and none after a success or with no
// record.
func (r RelaySelfRecord) FailuresBefore() int {
	if r.StartedAt.IsZero() || r.OK {
		return 0
	}
	return r.Failures
}

// Fail ends the record at stage, at now, with err's text, one more failure in
// a row, and the next try ClientBackoff after it.
func (r *RelaySelfRecord) Fail(stage Stage, err error, now time.Time) {
	r.FinishedAt, r.OK, r.Stage = now.UTC(), false, stage
	r.Error = fmt.Sprintf("%s: %v", stage, err)
	r.Failures++
	r.NextTry = r.FinishedAt.Add(ClientBackoff(r.Failures))
}

// RelaySelfWait says why the relay must not try target now, "" when it may:
// the last attempt for a release no newer than target failed, and its NextTry
// has not come. A server that moved past that release gets one try at once.
// A success, or a record still running, holds nothing back: the relay that
// reads it is the only writer.
func RelaySelfWait(r RelaySelfRecord, target Version, now time.Time) string {
	switch {
	case r.StartedAt.IsZero(), r.OK, !r.Finished():
		return ""
	case target.Compare(r.To) > 0 || !now.Before(r.NextTry):
		return ""
	}
	return fmt.Sprintf("the update to v%s failed %d in a row; the next try is after %s", r.To, r.Failures,
		r.NextTry.UTC().Format(time.RFC3339))
}

// ErrRelaySelfRecordCorrupt is a record that was read but does not decode.
// The relay replaces it, so it holds nothing back.
var ErrRelaySelfRecordCorrupt = errors.New("the relay's update record does not decode")

// maxRelaySelfRecordBytes bounds what is read of the record.
const maxRelaySelfRecordBytes = 64 << 10

// ReadRelaySelfRecord reads the record in the bin directory dir; a missing
// one is the zero record. One that is not a regular file, is larger than any
// record, or does not decode is an error wrapping ErrRelaySelfRecordCorrupt.
func ReadRelaySelfRecord(dir string) (RelaySelfRecord, error) {
	path := RelaySelfRecordPath(dir)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return RelaySelfRecord{}, nil
	}
	if err != nil {
		return RelaySelfRecord{}, fmt.Errorf("update.ReadRelaySelfRecord: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxRelaySelfRecordBytes {
		return RelaySelfRecord{}, fmt.Errorf("update.ReadRelaySelfRecord: %w: %s is not a regular file of a record's size", ErrRelaySelfRecordCorrupt, path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return RelaySelfRecord{}, fmt.Errorf("update.ReadRelaySelfRecord: %w", err)
	}
	var r RelaySelfRecord
	if err := json.Unmarshal(raw, &r); err != nil {
		return RelaySelfRecord{}, fmt.Errorf("update.ReadRelaySelfRecord: %w: %s: %w", ErrRelaySelfRecordCorrupt, path, err)
	}
	return r, nil
}

// WriteRelaySelfRecord replaces the record in dir with r, atomically (temp
// file, fsync, rename), 0644, its Error capped as an attempt's is.
func WriteRelaySelfRecord(dir string, r RelaySelfRecord) error {
	r.Error = core.TruncateWords(r.Error, attemptErrorMax)
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("update.WriteRelaySelfRecord: %w", err)
	}
	if err := writeFileAtomic(RelaySelfRecordPath(dir), append(raw, '\n'), 0o644); err != nil {
		return fmt.Errorf("update.WriteRelaySelfRecord: %w", err)
	}
	return nil
}
