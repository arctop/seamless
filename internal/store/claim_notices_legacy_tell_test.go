package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// A cleared gate is the notice that is not a loss, on a task only. A tell's
// kind and reason (note, message) are an earlier release's: nothing records
// one now, on any kind.
func TestRecordClaimNotice_ReasonsFitTheirKinds(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		kind, reason string
		ok           bool
	}{
		{ClaimResourceTask, ClaimGateCleared, true},
		{ClaimResourceLock, ClaimGateCleared, false},
		{legacyTellKind, legacyTellReason, false},
		{legacyTellKind, ClaimLostReclaimed, false},
		{ClaimResourceTask, legacyTellReason, false},
		{ClaimResourceLock, legacyTellReason, false},
	} {
		n := clNotice("sessA", now)
		n.Kind, n.Reason, n.NewHolder, n.LeaseExpiresAt = tc.kind, tc.reason, "", nil
		err := RecordClaimNotice(ctx, db, n)
		if tc.ok {
			require.NoError(t, err, "%s on %s", tc.reason, tc.kind)
			continue
		}
		require.ErrorIs(t, err, ErrInvalidClaimNotice, "%s on %s", tc.reason, tc.kind)
	}
	require.Len(t, gnPending(t, db, "sessA"), 1)
}

// A cleared gate's words: which step, where and when, and how to read it.
func TestClaimNoticeText_GateCleared(t *testing.T) {
	at := time.Date(2026, 12, 5, 9, 20, 0, 0, time.UTC)
	gate := ClaimNotice{SessionID: "sessA", Kind: ClaimResourceTask, ResourceID: "01TASKAAAAAAAAAAAAAAAAAAAA",
		Reason: ClaimGateCleared, LostAt: at}
	require.Equal(t, "Gate cleared: the gate on task 01TASKAAAAAAAAAAAAAAAAAAAA in the global scope was cleared at "+
		access.Clock(at)+". Read it with tasks_list id=01TASKAAAAAAAAAAAAAAAAAAAA.", gate.Text("cc/b"))
}

// A tell an earlier release recorded and never delivered is still carried
// once, in its own words: the sender named only to a reader that may see it,
// the note's id and project, never its text. It counts as a waiting notice
// until then, so a notice wait it woke is answered by the next delivery.
func TestClaimNotices_LegacyTellIsDeliveredOnce(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := time.Now().UTC()
	acct := restrictedCtx(t, "example-open")
	sender := clSession(t, db, "cc/sender", "example-open", core.SessionActive, now)
	// The row as the tell feature's store wrote it, before it was retired.
	_, err := db.ExecContext(ctx, `INSERT INTO claim_notices (`+claimNoticeInsertCols+`)
		VALUES (?, ?, 'note', ?, '', 'example-open', ?, 'message', NULL, ?)`,
		"01KLEGACYTELL0000000000001", "sessA", "01NOTEAAAAAAAAAAAAAAAAAAAA", sender, core.FormatTime(now))
	require.NoError(t, err)

	n, err := PendingClaimNoticeCount(ctx, db, "sessA")
	require.NoError(t, err)
	require.Equal(t, 1, n, "a notice wait wakes on it")
	pending := gnPending(t, db, "sessA")
	require.Len(t, pending, 1)
	tail := " in note 01NOTEAAAAAAAAAAAAAAAAAAAA (project example-open) at " + access.Clock(now) +
		". Read it with notes_read id=01NOTEAAAAAAAAAAAAAAAAAAAA, act on it, and answer in that note."
	require.Equal(t, "Message: session cc/sender left a message for you"+tail, ClaimNoticeTexts(ctx, db, pending)[0])
	require.Equal(t, "Message: another session left a message for you"+tail, ClaimNoticeTexts(acct, db, pending)[0],
		"a restricted account does not see the owner's session")
	none := pending[0]
	none.NewHolder, none.Project = "", ""
	require.Equal(t, "Message: a message was left for you in note 01NOTEAAAAAAAAAAAAAAAAAAAA (the global scope) at "+
		access.Clock(now)+". Read it with notes_read id=01NOTEAAAAAAAAAAAAAAAAAAAA, act on it, and answer in that note.",
		none.Text(""))

	got, err := DeliverClaimNotices(ctx, db, []string{"sessA"}, now)
	require.NoError(t, err)
	require.Len(t, got, 1)
	again, err := DeliverClaimNotices(ctx, db, []string{"sessA"}, now)
	require.NoError(t, err)
	require.Empty(t, again, "once")
}
