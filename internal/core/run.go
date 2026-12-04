package core

import "time"

// Run time (store: session_run): how long a session was working, by
// quarter-hour (UTC), the buckets of the usage ledger. A session is working
// while its model or one of its tools runs for it -- the agent's own turns,
// its subagents, and the background commands it started that ran to their
// end -- and not while it waits: on a person (a prompt, a permission, a
// question it asked) or on nothing at all (a session left open). A row holds
// a time and two counts, and no text.
//
// Run time is wall-clock and per session: a session's subagents at work beside
// it add none of their own, where agent time (UsageBucket.ActiveMinutes)
// counts each agent apart. Only a Claude Code transcript records it
// (harvest.ClaudeHarvest); a Codex session has none.

// RunBucketSeconds is how many seconds a bucket spans: the most run time a
// bucket can hold.
const RunBucketSeconds = int(UsageBucketWidth / time.Second)

// RunBucket is one quarter-hour of a session's run time.
type RunBucket struct {
	// Bucket is the quarter-hour's start, in UTC (UsageBucketStart).
	Bucket time.Time `json:"bucket"`
	// Seconds is how long the session was working in the bucket, 1 to
	// RunBucketSeconds.
	Seconds int `json:"seconds"`
	// Background is the part of Seconds when only background commands were
	// running: the session's own turns and its subagents were not, 0 to
	// Seconds.
	Background int `json:"background,omitempty"`
}

// Aligned reports whether Bucket is the start of a quarter-hour.
func (b RunBucket) Aligned() bool { return b.Bucket.Equal(UsageBucketStart(b.Bucket)) }

// Holds reports whether the counts can be a bucket's: some run time, no more
// than the bucket spans, and a background part within it.
func (b RunBucket) Holds() bool {
	return b.Seconds > 0 && b.Seconds <= RunBucketSeconds && b.Background >= 0 && b.Background <= b.Seconds
}

// RunTotal is a session's run time added up: all of it, and its background
// part.
type RunTotal struct {
	Seconds    int `json:"seconds"`
	Background int `json:"background,omitempty"`
}

// SumRun adds rows' run time up.
func SumRun(rows []RunBucket) RunTotal {
	var t RunTotal
	for _, r := range rows {
		t.Seconds += r.Seconds
		t.Background += r.Background
	}
	return t
}
