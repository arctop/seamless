package store

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// The two notices that are not losses take their own reasons on their own
// kinds: a message on a note and only there, a cleared gate on a task.
func TestRecordClaimNotice_ReasonsFitTheirKinds(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		kind, reason string
		ok           bool
	}{
		{ClaimResourceNote, ClaimTellMessage, true},
		{ClaimResourceTask, ClaimGateCleared, true},
		{ClaimResourceNote, ClaimLostReclaimed, false},
		{ClaimResourceNote, ClaimGateCleared, false},
		{ClaimResourceTask, ClaimTellMessage, false},
		{ClaimResourceLock, ClaimTellMessage, false},
		{ClaimResourceLock, ClaimGateCleared, false},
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
	require.Len(t, gnPending(t, db, "sessA"), 2)
}

// A tell's words: who left it (named, another session, or none), the note
// and its project, when, and what to do. Never the note's text. A cleared
// gate in the global scope says so.
func TestClaimNoticeText_TellAndGateCleared(t *testing.T) {
	at := time.Date(2026, 12, 5, 9, 20, 0, 0, time.UTC)
	tell := ClaimNotice{SessionID: "sessA", Kind: ClaimResourceNote, ResourceID: "01NOTEAAAAAAAAAAAAAAAAAAAA",
		Project: "example-ops", NewHolder: "01SESSIONBBBBBBBBBBBBBBBBB", Reason: ClaimTellMessage, LostAt: at}
	tail := " in note 01NOTEAAAAAAAAAAAAAAAAAAAA (project example-ops) at " + access.Clock(at) +
		". Read it with notes_read id=01NOTEAAAAAAAAAAAAAAAAAAAA, act on it, and answer in that note."
	require.Equal(t, "Message: session cc/b left a message for you"+tail, tell.Text("cc/b"))
	require.Equal(t, "Message: another session left a message for you"+tail, tell.Text(""))
	none := tell
	none.NewHolder = ""
	require.Equal(t, "Message: a message was left for you"+tail, none.Text(""))
	global := tell
	global.Project = ""
	require.Contains(t, global.Text(""), " (the global scope) ")

	gate := ClaimNotice{SessionID: "sessA", Kind: ClaimResourceTask, ResourceID: "01TASKAAAAAAAAAAAAAAAAAAAA",
		Reason: ClaimGateCleared, LostAt: at}
	require.Equal(t, "Gate cleared: the gate on task 01TASKAAAAAAAAAAAAAAAAAAAA in the global scope was cleared at "+
		access.Clock(at)+". Read it with tasks_list id=01TASKAAAAAAAAAAAAAAAAAAAA.", gate.Text("cc/b"))
}

// A tell is a pending notice for its recipient, carried once; the sender is
// named only to a reader that may see it.
func TestRecordTell_DeliveredOnceAndNamesTheSenderOnlyWhereVisible(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := time.Now().UTC()
	acct := restrictedCtx(t, "example-open")
	sender := clSession(t, db, "cc/sender", "example-open", core.SessionActive, now)

	n, err := RecordTell(ctx, db, Tell{To: "sessA", From: sender, NoteID: "01NOTEAAAAAAAAAAAAAAAAAAAA", Project: "example-open", At: now})
	require.NoError(t, err)
	require.NotEmpty(t, n.ID)
	require.Equal(t, ClaimResourceNote, n.Kind)
	require.Equal(t, ClaimTellMessage, n.Reason)

	pending := gnPending(t, db, "sessA")
	require.Len(t, pending, 1)
	require.Contains(t, ClaimNoticeTexts(ctx, db, pending)[0], "session cc/sender left a message for you")
	require.Contains(t, ClaimNoticeTexts(acct, db, pending)[0], "another session left a message for you",
		"a restricted account does not see the owner's session")

	got, err := DeliverClaimNotices(ctx, db, []string{"sessA"}, now)
	require.NoError(t, err)
	require.Len(t, got, 1)
	again, err := DeliverClaimNotices(ctx, db, []string{"sessA"}, now)
	require.NoError(t, err)
	require.Empty(t, again)

	_, err = RecordTell(ctx, db, Tell{To: "sessA", NoteID: "01NOTEAAAAAAAAAAAAAAAAAAAA"})
	require.ErrorIs(t, err, ErrInvalidClaimNotice, "a tell needs its time")
	_, err = RecordTell(ctx, db, Tell{NoteID: "01NOTEAAAAAAAAAAAAAAAAAAAA", At: now})
	require.ErrorIs(t, err, ErrInvalidClaimNotice, "and its recipient")
}

// At most TellCap tells wait for one session, against concurrent senders
// too; a delivered tell, another session's, and a claim notice count for
// nothing.
func TestRecordTell_Cap(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	tell := func(to string) error {
		_, err := RecordTell(ctx, db, Tell{To: to, From: "sessS", NoteID: "01NOTEAAAAAAAAAAAAAAAAAAAA", At: now})
		return err
	}
	require.NoError(t, RecordClaimNotice(ctx, db, clNotice("sessA", now)), "a claim notice is no tell")
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for range TellCap + 5 {
		wg.Go(func() {
			err := tell("sessA")
			mu.Lock()
			defer mu.Unlock()
			errs = append(errs, err)
		})
	}
	wg.Wait()
	accepted := 0
	for _, err := range errs {
		if err == nil {
			accepted++
			continue
		}
		require.ErrorIs(t, err, ErrTellCap)
	}
	require.Equal(t, TellCap, accepted)
	require.Len(t, errs, TellCap+5)
	require.NoError(t, tell("sessB"), "another session's tells are its own")

	_, err := DeliverClaimNotices(ctx, db, []string{"sessA"}, now)
	require.NoError(t, err)
	require.NoError(t, tell("sessA"), "delivered tells wait no longer")
}
