package store

// Run time (migration 060, core.RunBucket): how long a session was working,
// by quarter-hour. The Claude Code harvests that write the usage ledger read
// it in the same pass (harvest.ClaudeHarvest) and hand both to one write
// (ConversationRead): ReplaceConversationRead and RefreshConversationRead
// write the run rows in the ledger write's own transaction, split among a
// moved conversation's sessions by the ledger's own rule (usageOwner). A read
// with no run time (Run nil: a client from before run time) leaves what the
// conversation holds; Codex credits never write any.

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// ConversationRead is one read of a Claude Code conversation's transcripts,
// as a ledger write takes it: its usage ledger rows, and its run time. Run nil
// leaves the conversation's run time as it is: a client from before run time
// sends none, and its read must not erase what a newer one wrote. A Run that
// is set but empty says the conversation has none.
type ConversationRead struct {
	Rows []core.UsageBucket
	Run  []core.RunBucket
}

// RunRow is one session's run time in one quarter-hour.
type RunRow struct {
	SessionID string `json:"sessionId"`
	core.RunBucket
}

// runCols is every column a run read scans (scanRunRows), in order.
const runCols = `session_id, bucket, seconds, background`

// RunBetween returns the run rows whose quarter-hour starts in [from, to),
// ordered by bucket, then session id: UsageBetween's rule. On a filtered
// handle (OpenView) a hidden session's rows are not there. Nothing is
// returned unless from is before to.
func RunBetween(ctx context.Context, db *sql.DB, from, to time.Time) ([]RunRow, error) {
	if !from.Before(to) {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT `+runCols+` FROM session_run
		WHERE bucket >= ? AND bucket < ?
		ORDER BY bucket, session_id`, core.FormatTime(from), core.FormatTime(to))
	if err != nil {
		return nil, fmt.Errorf("store.RunBetween: %w", err)
	}
	out, err := scanRunRows(rows)
	if err != nil {
		return nil, fmt.Errorf("store.RunBetween: %w", err)
	}
	return out, nil
}

// SessionRun returns one session's run rows, ordered by bucket.
func SessionRun(ctx context.Context, db *sql.DB, sessionID string) ([]RunRow, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+runCols+` FROM session_run
		WHERE session_id = ? ORDER BY bucket`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("store.SessionRun: %w", err)
	}
	out, err := scanRunRows(rows)
	if err != nil {
		return nil, fmt.Errorf("store.SessionRun: %w", err)
	}
	return out, nil
}

// scanRunRows scans runCols rows, closing rows.
func scanRunRows(rows *sql.Rows) ([]RunRow, error) {
	defer func() { _ = rows.Close() }()
	var out []RunRow
	for rows.Next() {
		var (
			r      RunRow
			bucket string
		)
		if err := rows.Scan(&r.SessionID, &bucket, &r.Seconds, &r.Background); err != nil {
			return nil, err
		}
		at, err := core.ParseTime(bucket)
		if err != nil {
			return nil, fmt.Errorf("run bucket of session %s: %w", r.SessionID, err)
		}
		r.Bucket = at
		out = append(out, r)
	}
	return out, rows.Err()
}

// validRunRows checks the run rows a write is handed: each a quarter-hour's
// start holding counts it can (core.RunBucket.Holds), no bucket twice. A row
// that does not hold is ErrInvalidUsage, as a ledger row is.
func validRunRows(run []core.RunBucket) error {
	seen := make(map[int64]bool, len(run))
	for _, r := range run {
		switch {
		case !r.Aligned():
			return fmt.Errorf("%w: run bucket %s is not a quarter-hour's start", ErrInvalidUsage, core.FormatTime(r.Bucket))
		case !r.Holds():
			return fmt.Errorf("%w: run bucket %s holds %d seconds, %d of them background: a bucket holds 1 to %d, "+
				"its background part no more than that", ErrInvalidUsage, core.FormatTime(r.Bucket), r.Seconds, r.Background,
				core.RunBucketSeconds)
		case seen[r.Bucket.Unix()]:
			return fmt.Errorf("%w: two run rows for bucket %s", ErrInvalidUsage, core.FormatTime(r.Bucket))
		}
		seen[r.Bucket.Unix()] = true
	}
	return nil
}

// validRead checks both halves of a read.
func validRead(read ConversationRead) error {
	if err := validUsageRows(read.Rows); err != nil {
		return err
	}
	return validRunRows(read.Run)
}

// splitRun splits a conversation's run rows among its sessions (chain) as
// splitUsage splits its ledger rows: each to the session that owns its bucket.
// It is nil when run is: the read leaves run time as it is.
func splitRun(chain []usageSession, run []core.RunBucket) [][]core.RunBucket {
	if run == nil {
		return nil
	}
	owned := make([][]core.RunBucket, len(chain))
	for _, r := range run {
		i := usageOwner(chain, r.Bucket)
		owned[i] = append(owned[i], r)
	}
	return owned
}

// replaceRunTx gives each session of chain its owned run rows (splitRun) in
// place of the ones it holds. owned nil writes nothing.
func replaceRunTx(ctx context.Context, tx *sql.Tx, chain []usageSession, owned [][]core.RunBucket) error {
	if owned == nil {
		return nil
	}
	for i, s := range chain {
		if _, err := tx.ExecContext(ctx, `DELETE FROM session_run WHERE session_id = ?`, s.id); err != nil {
			return fmt.Errorf("clear the run time of session %s: %w", s.id, err)
		}
		for _, r := range owned[i] {
			if _, err := tx.ExecContext(ctx, `INSERT INTO session_run (`+runCols+`) VALUES (?, ?, ?, ?)`,
				s.id, core.FormatTime(r.Bucket), r.Seconds, r.Background); err != nil {
				return fmt.Errorf("a run row of session %s: %w", s.id, err)
			}
		}
	}
	return nil
}

// sessionRunTx is a session's run rows, ordered by bucket.
func sessionRunTx(ctx context.Context, tx *sql.Tx, sessionID string) ([]core.RunBucket, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+runCols+` FROM session_run WHERE session_id = ?`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("the run time of session %s: %w", sessionID, err)
	}
	read, err := scanRunRows(rows)
	if err != nil {
		return nil, fmt.Errorf("the run time of session %s: %w", sessionID, err)
	}
	out := make([]core.RunBucket, len(read))
	for i, r := range read {
		out[i] = r.RunBucket
	}
	slices.SortFunc(out, compareRunRows)
	return out, nil
}

// runHolds reports whether each session of chain already holds exactly its
// owned run rows; owned nil (a read with no run time) always does.
func runHolds(ctx context.Context, tx *sql.Tx, chain []usageSession, owned [][]core.RunBucket) (bool, error) {
	if owned == nil {
		return true, nil
	}
	for i, s := range chain {
		have, err := sessionRunTx(ctx, tx, s.id)
		if err != nil {
			return false, err
		}
		want := slices.Clone(owned[i])
		slices.SortFunc(want, compareRunRows)
		if !slices.EqualFunc(have, want, sameRunRow) {
			return false, nil
		}
	}
	return true, nil
}

// heldRun is the run time chain's sessions hold, in seconds; 0 without
// reading when want is false.
func heldRun(ctx context.Context, tx *sql.Tx, chain []usageSession, want bool) (int, error) {
	if !want {
		return 0, nil
	}
	n := 0
	for _, s := range chain {
		have, err := sessionRunTx(ctx, tx, s.id)
		if err != nil {
			return 0, err
		}
		n += core.SumRun(have).Seconds
	}
	return n, nil
}

// compareRunRows orders run rows by bucket.
func compareRunRows(a, b core.RunBucket) int { return a.Bucket.Compare(b.Bucket) }

// sameRunRow reports whether two run rows are one: the same bucket and counts.
func sameRunRow(a, b core.RunBucket) bool {
	return a.Bucket.Equal(b.Bucket) && a.Seconds == b.Seconds && a.Background == b.Background
}
