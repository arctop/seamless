package core

// The landing queue (repo locks' second queue): changes waiting to land on the
// refs a repo lock guards. An agent whose change is gated submits an entry --
// the ref holding the change, its tip, and the base it was gated on -- to the
// lock; the lock's live holder (a lander) takes a batch of entries, stacks and
// gates them once, lands them, and settles each: landed with the commit it
// landed as, ejected with a reason code, or back to its place in the queue.
// Settling tells the submitter once (a claim notice). Seamless runs no code of
// the repository and pushes nothing: the lander does.
//
// An entry carries structured fields only, never free text: a lock, a ref,
// commit ids, a task id, a session and times, and a reason from a closed list.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// RepoLockEntryState is where a landing-queue entry stands.
type RepoLockEntryState string

const (
	// RepoLockEntryQueued waits in the lock's landing queue, in its place.
	RepoLockEntryQueued RepoLockEntryState = "queued"
	// RepoLockEntryInBatch is in the batch the lock's holder took: being
	// stacked, gated and landed.
	RepoLockEntryInBatch RepoLockEntryState = "in_batch"
	// RepoLockEntryLanded landed, as LandedSHA.
	RepoLockEntryLanded RepoLockEntryState = "landed"
	// RepoLockEntryEjected left the queue without landing, for Reason.
	RepoLockEntryEjected RepoLockEntryState = "ejected"
)

// RepoLockEntryStates are the states, in their order.
var RepoLockEntryStates = []RepoLockEntryState{RepoLockEntryQueued, RepoLockEntryInBatch, RepoLockEntryLanded, RepoLockEntryEjected}

// Open reports whether an entry in state s is still in the queue: queued or
// in a batch. A settled entry (landed, ejected) is history.
func (s RepoLockEntryState) Open() bool { return s == RepoLockEntryQueued || s == RepoLockEntryInBatch }

// The reasons an entry is ejected for. A settle names one of
// RepoLockEjectReasons; RepoLockEjectWithdrawn is its submitter's withdrawal,
// and only a withdrawal records it.
const (
	RepoLockEjectConflict   = "conflict"    // it does not apply on the batch below it
	RepoLockEjectGateFailed = "gate_failed" // the gate failed with it in the batch
	RepoLockEjectRefMissing = "ref_missing" // its ref is gone from the repository
	RepoLockEjectTipMoved   = "tip_moved"   // its ref no longer points at its tip
	RepoLockEjectOther      = "other"       // anything else; the lander says what elsewhere
	RepoLockEjectWithdrawn  = "withdrawn"   // its submitter withdrew it
)

// RepoLockEjectReasons are the reasons a settle may name.
var RepoLockEjectReasons = []string{RepoLockEjectConflict, RepoLockEjectGateFailed, RepoLockEjectRefMissing,
	RepoLockEjectTipMoved, RepoLockEjectOther}

// RepoLockEntry is one change in a lock's landing queue.
type RepoLockEntry struct {
	ID     string             `json:"id"`
	LockID string             `json:"lockId"`
	State  RepoLockEntryState `json:"state"`
	// Position is the entry's place among the lock's queued entries, 1 first;
	// 0 for an entry that is not queued.
	Position int `json:"position,omitempty"`
	// Ref is the ref holding the change (refs/heads/land/<task>), Tip the
	// commit it points at, Base the commit the change was gated on.
	Ref  string `json:"ref"`
	Tip  string `json:"tip"`
	Base string `json:"base"`
	// LandedSHA is the commit a landed entry landed as; Reason a settled
	// entry's eject reason.
	LandedSHA string `json:"landedSha,omitempty"`
	Reason    string `json:"reason,omitempty"`
	// Task is the task the change is for, "" for none; Session the session
	// that submitted it, told when it settles; TakenBy the session whose batch
	// holds it, while it is in one.
	Task    string `json:"task,omitempty"`
	Session string `json:"session"`
	TakenBy string `json:"takenBy,omitempty"`
	// SubmittedAt is when the entry was first submitted; QueuedAt orders the
	// queue (a requeue keeps it, so the entry goes back to its place).
	SubmittedAt time.Time  `json:"submittedAt"`
	QueuedAt    time.Time  `json:"queuedAt"`
	TakenAt     *time.Time `json:"takenAt,omitempty"`
	SettledAt   *time.Time `json:"settledAt,omitempty"`
}

// RepoLockLanding counts a lock's open landing-queue entries.
type RepoLockLanding struct {
	Queued  int `json:"queued"`
	InBatch int `json:"inBatch"`
}

// RepoLockEntryRetention is how long a settled entry stays readable (a late
// `seam lock wait-entry` still learns how it settled) before the daemon's
// upkeep deletes it.
const RepoLockEntryRetention = 7 * 24 * time.Hour

// MaxRepoLockBatch bounds one take: a batch is at most this many entries.
const MaxRepoLockBatch = 256

// ErrRepoLockEntry is an entry's field that cannot be stored as it is.
var ErrRepoLockEntry = errors.New("invalid landing entry")

// ValidLandingRef reports whether ref can hold a change to land: a full ref
// name under refs/, by the rules of a guarded ref (ValidRepoLockRef), and no
// pattern.
func ValidLandingRef(ref string) error {
	if strings.Contains(ref, "*") {
		return fmt.Errorf("%w: ref %q: a change's ref is one ref, never a pattern", ErrRepoLockEntry, ref)
	}
	if err := ValidRepoLockRef(ref); err != nil {
		return fmt.Errorf("%w: %w", ErrRepoLockEntry, err)
	}
	return nil
}

// ValidCommitID reports whether id is a full commit id as git prints it: 40
// (SHA-1) or 64 (SHA-256) lowercase hex digits. what names the field in the
// refusal.
func ValidCommitID(what, id string) error {
	if len(id) != 40 && len(id) != 64 {
		return fmt.Errorf("%w: %s %q: a full commit id, 40 or 64 hex digits (git rev-parse prints one)", ErrRepoLockEntry, what, id)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return fmt.Errorf("%w: %s %q: lowercase hex digits only", ErrRepoLockEntry, what, id)
		}
	}
	return nil
}

// ValidEjectReason reports whether reason is one a settle may name.
func ValidEjectReason(reason string) error {
	if !slices.Contains(RepoLockEjectReasons, reason) {
		return fmt.Errorf("%w: reason %q: valid values are %s", ErrRepoLockEntry, reason, strings.Join(RepoLockEjectReasons, ", "))
	}
	return nil
}
