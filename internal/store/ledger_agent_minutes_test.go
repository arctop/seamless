package store

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// Migration 058: the ledger's rows from before it keep their counts and read
// an agent time of their mask's minutes, the previous release's insert (which
// names its columns) keeps working on the new schema, a negative count is
// refused by the table itself, and a database whose migration record was cut
// back below 058 migrates forward again rather than failing on a duplicate
// column.
func TestMigration058_AgentMinutes(t *testing.T) {
	ctx := context.Background()
	db := openPartialDB(t, 58)
	v, err := SchemaVersion(db)
	require.NoError(t, err)
	require.Equal(t, 57, v, "the fixture is the previous release's schema")
	const previousInsert = `INSERT INTO session_usage (session_id, bucket, model, thread, input_tokens,
		cached_input_tokens, cache_creation_tokens, output_tokens, messages, minute_mask)
		VALUES (?, ?, 'claude-x', 'subagent', 10, 0, 0, 5, 4, ?)`
	day := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	_, err = db.ExecContext(ctx, previousInsert, "01MAGENTMINOLDAAAAAAAAAAAA", core.FormatTime(day), 0b111)
	require.NoError(t, err)

	require.NoError(t, migrate(db, migrationList()))
	rows, err := SessionUsage(ctx, db, "01MAGENTMINOLDAAAAAAAAAAAA")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, 0, rows[0].AgentMinutes, "a row from before the count says only its mask")
	require.Equal(t, 3, rows[0].ActiveMinutes(), "and its agent time is the mask's minutes, as before")
	require.Equal(t, 4, rows[0].Messages)

	_, err = db.ExecContext(ctx, previousInsert, "01MAGENTMINPREVAAAAAAAAAAA", core.FormatTime(day), 1)
	require.NoError(t, err, "the previous release's insert, on the new schema")
	rows, err = SessionUsage(ctx, db, "01MAGENTMINPREVAAAAAAAAAAA")
	require.NoError(t, err)
	require.Equal(t, 0, rows[0].AgentMinutes)
	_, err = db.ExecContext(ctx, `UPDATE session_usage SET agent_minutes = -1 WHERE session_id = ?`, "01MAGENTMINPREVAAAAAAAAAAA")
	require.Error(t, err, "the table refuses a negative count")

	_, err = db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version >= 58`)
	require.NoError(t, err)
	require.NoError(t, migrate(db, migrationList()), "a cut-back record migrates forward again")
	v, err = SchemaVersion(db)
	require.NoError(t, err)
	require.Equal(t, LatestSchemaVersion(), v)
}

// A row's agent minutes are written and read back by every ledger write and
// read, and a row that cannot have them is refused. A conversation whose
// ledger predates the count (its rows say only their masks) differs from its
// transcript's read: the backfill's check says so, and a refresh with the same
// messages writes it rather than calling it behind. A Codex credit leaves the
// count as it is, so its row reads its mask's minutes.
func TestUsage_AgentMinutesAreKeptAndAnOlderLedgerIsRewritten(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	day := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	s := ledgerAmbient(t, db, "01LEDGERAGENTMIN0000000000", "claude-code", "led-agents", "example-ops", day)

	older := []core.UsageBucket{ // in the ledger's order: bucket, model, thread
		ledgerRow(day, "claude-small", core.UsageThreadSubagent, 40, 4, 6, 0b110),
		ledgerRow(day, "claude-x", core.UsageThreadMain, 100, 10, 2, 0b11),
	}
	read := []core.UsageBucket{older[0], older[1]}
	read[0].AgentMinutes = 5 // three subagents in those two minutes
	read[1].AgentMinutes = 2 // one agent: the mask's minutes

	ok, err := ReplaceConversationUsage(ctx, db, "claude-code", "led-agents", older, day.Add(time.Hour))
	require.NoError(t, err)
	require.True(t, ok)
	held, found, err := ConversationUsageOf(ctx, db, "claude-code", "led-agents", read)
	require.NoError(t, err)
	require.True(t, found)
	require.False(t, held.Holds, "the transcript's read counts agent minutes the ledger does not hold")
	require.Equal(t, core.SumUsage(read), held.Totals, "though its tokens are the same")

	require.Equal(t, RefreshWritten, mustRefresh(t, db, "led-agents", read, day.Add(2*time.Hour)),
		"the same messages, counted anew: written, not behind")
	got, err := SessionUsage(ctx, db, s.ID)
	require.NoError(t, err)
	require.Equal(t, read, ledgerBuckets(got))
	requireTotalsAreTheLedger(t, db, s.ID)
	between, err := UsageBetween(ctx, db, day, day.Add(time.Hour))
	require.NoError(t, err)
	minutes := 0
	for _, r := range between {
		minutes += r.ActiveMinutes()
	}
	require.Equal(t, 2+5, minutes)
	held, _, err = ConversationUsageOf(ctx, db, "claude-code", "led-agents", read)
	require.NoError(t, err)
	require.True(t, held.Holds, "a second backfill writes nothing")

	for name, bad := range map[string]core.UsageBucket{
		"below the mask's":  {Bucket: day, Model: "claude-x", Thread: core.UsageThreadMain, Messages: 2, MinuteMask: 0b11, AgentMinutes: 1},
		"past the messages": {Bucket: day, Model: "claude-x", Thread: core.UsageThreadMain, Messages: 2, MinuteMask: 0b11, AgentMinutes: 3},
		"negative":          {Bucket: day, Model: "claude-x", Thread: core.UsageThreadMain, Messages: 2, AgentMinutes: -1},
	} {
		_, err := ReplaceConversationUsage(ctx, db, "claude-code", "led-agents", []core.UsageBucket{bad}, day)
		require.ErrorIs(t, err, ErrInvalidUsage, name)
		_, err = RefreshConversationUsage(ctx, db, "claude-code", "led-agents", []core.UsageBucket{bad}, day)
		require.ErrorIs(t, err, ErrInvalidUsage, name)
	}

	cx := ledgerAmbient(t, db, "01LEDGERAGENTMINCODEX00000", "codex", "cx-agents", "example-ops", day)
	for i, cum := range []int{10, 25} {
		wrote, err := CreditConversationUsage(ctx, db, "codex", "cx-agents", UsageCredit{
			Cumulative: core.TokenUsage{Input: cum, Total: cum}, At: day.Add(time.Duration(i+1) * time.Minute), Turn: true})
		require.NoError(t, err)
		require.True(t, wrote)
	}
	rows, err := SessionUsage(ctx, db, cx.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, 0, rows[0].AgentMinutes, "a credit says only its minute")
	require.Equal(t, 2, rows[0].ActiveMinutes(), "two turns, one agent: the mask's two minutes")
}

// mustRefresh runs RefreshConversationUsage for a claude-code conversation.
func mustRefresh(t *testing.T, db *sql.DB, ext string, rows []core.UsageBucket, now time.Time) UsageRefresh {
	t.Helper()
	got, err := RefreshConversationUsage(context.Background(), db, "claude-code", ext, rows, now)
	require.NoError(t, err)
	return got
}
