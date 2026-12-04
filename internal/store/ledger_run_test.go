package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

func runBuckets(t *testing.T, db *sql.DB, sessionID string) []core.RunBucket {
	t.Helper()
	rows, err := SessionRun(context.Background(), db, sessionID)
	require.NoError(t, err)
	out := make([]core.RunBucket, len(rows))
	for i, r := range rows {
		out[i] = r.RunBucket
	}
	return out
}

// A whole read writes the run time with the rows, in the same write; a read
// with none (an older client's) leaves it as it is, and one with an empty run
// time says the conversation has none.
func TestReplaceConversationRead_WritesTheRunTime(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	day := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	s := ledgerAmbient(t, db, "01LEDGERRUN000000000000000", "claude-code", "run-1", "example-ops", day)
	rows := []core.UsageBucket{ledgerRow(day, "claude-x", core.UsageThreadMain, 10, 1, 1, 1)}
	run := []core.RunBucket{{Bucket: day, Seconds: 600, Background: 60}, {Bucket: day.Add(15 * time.Minute), Seconds: 30}}

	ok, err := ReplaceConversationRead(ctx, db, "claude-code", "run-1", ConversationRead{Rows: rows, Run: run}, day)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, run, runBuckets(t, db, s.ID))
	requireTotalsAreTheLedger(t, db, s.ID)

	ok, err = ReplaceConversationUsage(ctx, db, "claude-code", "run-1", rows, day)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, run, runBuckets(t, db, s.ID), "a read with no run time leaves it")

	ok, err = ReplaceConversationRead(ctx, db, "claude-code", "run-1", ConversationRead{Rows: rows, Run: []core.RunBucket{}}, day)
	require.NoError(t, err)
	require.True(t, ok)
	require.Empty(t, runBuckets(t, db, s.ID), "an empty run time says it has none")
}

// A moved conversation's run time is split as its ledger rows are: a bucket
// that ended by the move stays with the session the move ended.
func TestReplaceConversationRead_AMoveSplitsTheRunTime(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	start := time.Date(2026, 11, 20, 9, 30, 0, 0, time.UTC)
	move := time.Date(2026, 11, 20, 10, 7, 0, 0, time.UTC)
	parent := core.Session{ID: "01LEDGERRUNPARENT000000000", Name: "cc/run-move", ProjectSlug: "example-ops",
		Status: core.SessionCompleted, ExternalClient: "claude-code", ExternalSessionID: "run-move",
		CreatedAt: start, UpdatedAt: move}
	require.NoError(t, CreateSession(ctx, db, parent))
	child := core.Session{ID: "01LEDGERRUNCHILD0000000000", Name: "cc/run-move@example-finance", ProjectSlug: "example-finance",
		Status: core.SessionActive, Ambient: true, ExternalClient: "claude-code", ExternalSessionID: "run-move",
		ParentSessionID: parent.ID, CreatedAt: move, UpdatedAt: move}
	require.NoError(t, CreateSession(ctx, db, child))

	rows := []core.UsageBucket{ledgerRow(start, "claude-x", core.UsageThreadMain, 10, 1, 1, 1)}
	before := []core.RunBucket{{Bucket: start, Seconds: 900}, {Bucket: start.Add(15 * time.Minute), Seconds: 300}}
	after := []core.RunBucket{{Bucket: move.Truncate(15 * time.Minute), Seconds: 420, Background: 400}}
	ok, err := ReplaceConversationRead(ctx, db, "claude-code", "run-move",
		ConversationRead{Rows: rows, Run: append(append([]core.RunBucket{}, before...), after...)}, move.Add(time.Hour))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, before, runBuckets(t, db, parent.ID))
	require.Equal(t, after, runBuckets(t, db, child.ID))
}

// A refresh writes run time that grew with no new model message (a tool still
// running), never moves it back (as many messages and less run time is a read
// a later one overtook), and reports a read it holds already as unchanged.
func TestRefreshConversationRead_RunTimeGrowsAndNeverMovesBack(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	day := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	s := ledgerAmbient(t, db, "01LEDGERRUNREFRESH00000000", "claude-code", "run-r", "example-ops", day)
	rows := []core.UsageBucket{ledgerRow(day, "claude-x", core.UsageThreadMain, 10, 1, 1, 1)}
	read := func(secs int) ConversationRead {
		return ConversationRead{Rows: rows, Run: []core.RunBucket{{Bucket: day, Seconds: secs}}}
	}

	got, err := RefreshConversationRead(ctx, db, "claude-code", "run-r", read(60), day)
	require.NoError(t, err)
	require.Equal(t, RefreshWritten, got)
	got, err = RefreshConversationRead(ctx, db, "claude-code", "run-r", read(60), day)
	require.NoError(t, err)
	require.Equal(t, RefreshUnchanged, got)
	got, err = RefreshConversationRead(ctx, db, "claude-code", "run-r", read(400), day)
	require.NoError(t, err)
	require.Equal(t, RefreshWritten, got, "the same rows, and a tool ran on")
	require.Equal(t, 400, runBuckets(t, db, s.ID)[0].Seconds)
	got, err = RefreshConversationRead(ctx, db, "claude-code", "run-r", read(200), day)
	require.NoError(t, err)
	require.Equal(t, RefreshBehind, got)
	require.Equal(t, 400, runBuckets(t, db, s.ID)[0].Seconds, "never back")
	got, err = RefreshConversationUsage(ctx, db, "claude-code", "run-r", rows, day)
	require.NoError(t, err)
	require.Equal(t, RefreshUnchanged, got, "a read with no run time asks nothing of it")
	require.Equal(t, 400, runBuckets(t, db, s.ID)[0].Seconds)

	more := append(append([]core.UsageBucket{}, rows...), ledgerRow(day.Add(15*time.Minute), "claude-x", core.UsageThreadMain, 1, 1, 1, 1))
	got, err = RefreshConversationRead(ctx, db, "claude-code", "run-r",
		ConversationRead{Rows: more, Run: []core.RunBucket{{Bucket: day, Seconds: 100}}}, day)
	require.NoError(t, err)
	require.Equal(t, RefreshWritten, got, "more messages: a later read, whatever its run time")
	require.Equal(t, []core.RunBucket{{Bucket: day, Seconds: 100}}, runBuckets(t, db, s.ID))
}

// What a backfill reads before it writes asks about the run time too: a read
// whose rows the ledger holds and whose run time it does not would change it.
func TestConversationReadOf_HoldsAsksAboutTheRunTime(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	day := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	ledgerAmbient(t, db, "01LEDGERRUNBACKFILL0000000", "claude-code", "run-b", "example-ops", day)
	rows := []core.UsageBucket{ledgerRow(day, "claude-x", core.UsageThreadMain, 10, 1, 1, 1)}
	_, err := ReplaceConversationUsage(ctx, db, "claude-code", "run-b", rows, day)
	require.NoError(t, err)

	held, found, err := ConversationReadOf(ctx, db, "claude-code", "run-b", ConversationRead{Rows: rows})
	require.NoError(t, err)
	require.True(t, found)
	require.True(t, held.Holds, "no run time asked about")
	run := []core.RunBucket{{Bucket: day, Seconds: 90, Background: 30}}
	held, _, err = ConversationReadOf(ctx, db, "claude-code", "run-b", ConversationRead{Rows: rows, Run: run})
	require.NoError(t, err)
	require.False(t, held.Holds, "the run time is not there yet")
	require.Zero(t, held.Run.Seconds)

	_, err = ReplaceConversationRead(ctx, db, "claude-code", "run-b", ConversationRead{Rows: rows, Run: run}, day)
	require.NoError(t, err)
	held, _, err = ConversationReadOf(ctx, db, "claude-code", "run-b", ConversationRead{Rows: rows, Run: run})
	require.NoError(t, err)
	require.True(t, held.Holds)
	require.Equal(t, core.RunTotal{Seconds: 90, Background: 30}, held.Run)
}

// Run rows that do not hold are refused whole, with the ledger rows beside
// them: nothing is written.
func TestReplaceConversationRead_RefusesRunRowsThatDoNotHold(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	day := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	s := ledgerAmbient(t, db, "01LEDGERRUNINVALID00000000", "claude-code", "run-x", "example-ops", day)
	rows := []core.UsageBucket{ledgerRow(day, "claude-x", core.UsageThreadMain, 10, 1, 1, 1)}
	for name, run := range map[string][]core.RunBucket{
		"unaligned":          {{Bucket: day.Add(time.Second), Seconds: 1}},
		"no seconds":         {{Bucket: day}},
		"past the bucket":    {{Bucket: day, Seconds: 901}},
		"background past it": {{Bucket: day, Seconds: 10, Background: 11}},
		"a bucket twice":     {{Bucket: day, Seconds: 10}, {Bucket: day, Seconds: 20}},
	} {
		_, err := ReplaceConversationRead(ctx, db, "claude-code", "run-x", ConversationRead{Rows: rows, Run: run}, day)
		require.ErrorIs(t, err, ErrInvalidUsage, name)
		_, err = RefreshConversationRead(ctx, db, "claude-code", "run-x", ConversationRead{Rows: rows, Run: run}, day)
		require.ErrorIs(t, err, ErrInvalidUsage, name)
	}
	got, err := SessionUsage(ctx, db, s.ID)
	require.NoError(t, err)
	require.Empty(t, got)
	require.Empty(t, runBuckets(t, db, s.ID))
}

// RunBetween reads a range as UsageBetween does, and the console's filtered
// handle hides a locked project's sessions' run time with them.
func TestRunBetween_RangeAndTheView(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	day := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	ledgerAmbient(t, db, "01LEDGERRUNFIN000000000000", "claude-code", "run-fin", "example-finance", day)
	ops := ledgerAmbient(t, db, "01LEDGERRUNOPS000000000000", "claude-code", "run-ops", "example-ops", day)
	rows := []core.UsageBucket{ledgerRow(day, "claude-x", core.UsageThreadMain, 10, 1, 1, 1)}
	for _, ext := range []string{"run-fin", "run-ops"} {
		_, err := ReplaceConversationRead(ctx, db, "claude-code", ext, ConversationRead{Rows: rows, Run: []core.RunBucket{
			{Bucket: day.Add(-15 * time.Minute), Seconds: 5}, {Bucket: day, Seconds: 50}, {Bucket: day.Add(time.Hour), Seconds: 9},
		}}, day)
		require.NoError(t, err)
	}
	all, err := RunBetween(ctx, db, day, day.Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, all, 2, "the hour's bucket of each; the one before it and the one at its end are not")
	none, err := RunBetween(ctx, db, day, day)
	require.NoError(t, err)
	require.Empty(t, none)

	view, err := OpenView(path, []string{"example-finance"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	seen, err := RunBetween(ctx, view, day, day.Add(time.Hour))
	require.NoError(t, err)
	require.Len(t, seen, 1)
	require.Equal(t, ops.ID, seen[0].SessionID, "only the open project's session's run time")
}
