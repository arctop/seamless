package store

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// trEvent records a memory.written event about item at at from session,
// with payload as given.
func trEvent(t *testing.T, ctx context.Context, db *sql.DB, id, item, session string, at time.Time, payload string) {
	t.Helper()
	_, err := db.ExecContext(ctx, `INSERT INTO events (id, ts, kind, session_id, item_id, payload) VALUES (?, ?, ?, ?, ?, ?)`,
		id, core.FormatTime(at), string(core.EventMemoryWritten), session, item, payload)
	require.NoError(t, err)
}

// A removal is the newest memory.written event about the memory whose
// payload marks one: memory_edit's triggers_clear or the gardener's undo.
// An unmarked write, a false mark, another kind, another memory and a
// payload that is not JSON are no removal.
func TestTriggerRemovals_TheNewestMarkedWrite(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	at := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	trEvent(t, ctx, db, "01EVA", "01MEM", "01S1", at, `{"name":"rule","triggers_cleared":true}`)
	trEvent(t, ctx, db, "01EVB", "01MEM", "", at.Add(2*time.Hour), `{"name":"rule","trigger_removed":true,"by":"gardener"}`)
	trEvent(t, ctx, db, "01EVC", "01MEM", "01S3", at.Add(3*time.Hour), `{"name":"rule","edited":true}`)
	trEvent(t, ctx, db, "01EVD", "01MEM", "01S4", at.Add(4*time.Hour), `{"name":"rule","triggers_cleared":false}`)
	trEvent(t, ctx, db, "01EVE", "01MEM", "01S5", at.Add(5*time.Hour), `not json`)
	trEvent(t, ctx, db, "01EVF", "01TWO", "01S6", at.Add(time.Hour), `{"triggers_cleared":true}`)
	_, err := db.ExecContext(ctx, `INSERT INTO events (id, ts, kind, item_id, payload) VALUES ('01EVG', ?, ?, '01MEM', '{"triggers_cleared":true}')`,
		core.FormatTime(at.Add(6*time.Hour)), string(core.EventMemoryRead))
	require.NoError(t, err)

	got, err := TriggerRemovals(ctx, db, []string{"01MEM", "01TWO", "01NONE"})
	require.NoError(t, err)
	require.Equal(t, map[string]TriggerRemoval{
		"01MEM": {At: at.Add(2 * time.Hour)},
		"01TWO": {At: at.Add(time.Hour), SessionID: "01S6"},
	}, got)

	none, err := TriggerRemovals(ctx, db, nil)
	require.NoError(t, err)
	require.Empty(t, none)
}

// A key whose rows hold an applied proposal and none pending or hidden
// reads with its newest apply; a dismissal beside it changes nothing, and a
// pending or hidden row, or another kind, leaves the key out.
func TestAppliedOnlyProposalKeys(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	at := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	row := func(id, kind, key, status string, resolved *time.Time) {
		t.Helper()
		var r any
		if resolved != nil {
			r = core.FormatTime(*resolved)
		}
		_, err := db.ExecContext(ctx, `INSERT INTO gardener_proposals (id, kind, payload, status, created_at, resolved_at)
			VALUES (?, ?, ?, ?, ?, ?)`, id, kind, `{"key":"`+key+`"}`, status, core.FormatTime(at), r)
		require.NoError(t, err)
	}
	t1, t2 := at.Add(time.Hour), at.Add(2*time.Hour)
	row("01P1", ProposalAddTrigger, "add_trigger:A", ProposalApplied, &t1)
	row("01P2", ProposalAddTrigger, "add_trigger:A", ProposalApplied, &t2)
	row("01P3", ProposalAddTrigger, "add_trigger:A", ProposalDismissed, &t2)
	row("01P4", ProposalAddTrigger, "add_trigger:B", ProposalApplied, &t1)
	row("01P5", ProposalAddTrigger, "add_trigger:B", ProposalPending, nil)
	row("01P6", ProposalAddTrigger, "add_trigger:C", ProposalApplied, &t1)
	row("01P7", ProposalAddTrigger, "add_trigger:C", ProposalHidden, &t2)
	row("01P8", ProposalAddTrigger, "add_trigger:D", ProposalDismissed, &t1)
	row("01P9", ProposalArchive, "archive:E", ProposalApplied, &t1)

	got, err := AppliedOnlyProposalKeys(ctx, db, ProposalAddTrigger)
	require.NoError(t, err)
	require.Equal(t, map[string]time.Time{"add_trigger:A": t2}, got)
}
