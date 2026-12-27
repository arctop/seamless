package store

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// What a hook asks before it answers, and what a lock's waiter asks every few
// seconds, does not stand in line for the store's one writer connection. Each
// test holds that connection, as a write on a stalled disk does.

func wlSession(t *testing.T, id, external string, updated time.Time) core.Session {
	t.Helper()
	return core.Session{ID: id, Name: "cc/" + id, Status: core.SessionActive, Ambient: true, ExternalClient: "claude-code",
		ExternalSessionID: external, Model: "claude-opus-5-6", CreatedAt: updated, UpdatedAt: updated}
}

// wlLock declares a repo lock, or a host lock with one slot, and returns its id.
func wlLock(t *testing.T, db *sql.DB, host bool, now time.Time) string {
	t.Helper()
	if !host {
		return lkTestDeclare(t, db, CWDIdentity{Host: "h", RepoRoot: "/work/app"}, "main").Lock.ID
	}
	d, err := DeclareHostLock(context.Background(), db, HostLockDeclaration{Host: "h", Name: "gate", Slots: 1, State: core.RepoLockActive}, now)
	require.NoError(t, err)
	return d.Lock.ID
}

func TestHookLookups_ReadBesideAHeldWriter(t *testing.T) {
	db := openTestDB(t)
	now := time.Now().UTC()
	require.NoError(t, CreateSession(context.Background(), db, wlSession(t, "01S1", "ext-1", now)))
	stallHoldWriter(t, db)
	ctx := stallBounded(t)
	for name, read := range map[string]func() error{
		"LinkedSessionsByExternalIdentity": func() error { _, err := LinkedSessionsByExternalIdentity(ctx, db, "claude-code", "ext-1"); return err },
		"FlaggedSessionsByExternalIdentity": func() error {
			_, err := FlaggedSessionsByExternalIdentity(ctx, db, "claude-code", "ext-1")
			return err
		},
		"DeliverClaimNotices, none waiting": func() error { _, err := DeliverClaimNotices(ctx, db, []string{"01S1"}, now); return err },
		"PendingTranscriptSessions":         func() error { _, err := PendingTranscriptSessions(ctx, db, "claude-code", ""); return err },
		"OwedUsagesFor":                     func() error { _, err := OwedUsagesFor(ctx, db, "claude-code", ""); return err },
		"RepoLocksFor": func() error {
			_, err := RepoLocksFor(ctx, db, []core.RepoLockAlias{{Kind: core.RepoLockAliasOrigin, Alias: "example.com/x"}})
			return err
		},
		"PendingBoardCount":      func() error { _, err := PendingBoardCount(ctx, db, "01S1"); return err },
		"PendingBoardDropCount":  func() error { _, err := PendingBoardDropCount(ctx, db, "01S1"); return err },
		"GetSetting":             func() error { _, _, err := GetSetting(ctx, db, "none"); return err },
		"DriftedItemIDs":         func() error { _, err := DriftedItemIDs(ctx, db); return err },
		"ActiveMemoriesForScope": func() error { _, err := ActiveMemoriesForScope(ctx, db, "", nil); return err },
		"NotesByTag":             func() error { _, err := NotesByTag(ctx, db, "", "x"); return err },
		"RecentFindings":         func() error { _, err := RecentFindings(ctx, db, "", 3); return err },
		"ReadyTasks":             func() error { _, err := ReadyTasks(ctx, db, ""); return err },
		"ActivePlans":            func() error { _, err := ActivePlans(ctx, db, ""); return err },
		"OwnerQueueTasks":        func() error { _, err := OwnerQueueTasks(ctx, db); return err },
		"CountPendingHolds":      func() error { _, err := CountPendingHolds(ctx, db); return err },
		"CountRepoLocks":         func() error { _, _, err := CountRepoLocks(ctx, db); return err },
		"PlaceCWD":               func() error { _, err := PlaceCWD(ctx, db, CWDIdentity{CWD: "/work/x"}, "example-host"); return err },
		"FenceOf":                func() error { _, err := FenceOf(ctx, db, "x"); return err },
		"ProjectBySlug":          func() error { _, _, err := ProjectBySlug(ctx, db, "x"); return err },
		"SiblingProjects":        func() error { _, err := SiblingProjects(ctx, db, "x"); return err },
		"UtilityScores":          func() error { _, err := UtilityScores(ctx, db); return err },
		"ProjectContentCounts":   func() error { _, err := ProjectContentCounts(ctx, db); return err },
		"ContentFingerprint":     func() error { _, err := ContentFingerprint(ctx, db); return err },
		"GetUsageSummary":        func() error { _, err := GetUsageSummary(ctx, db); return err },
		"HookFailuresSince":      func() error { _, err := HookFailuresSince(ctx, db, now.Add(-time.Hour)); return err },
	} {
		require.NoError(t, read(), "%s must not wait for the held writer", name)
	}
}

// A heartbeat younger than touchEvery, and a model already on the row, write
// nothing, so neither waits; the one that has something to write does.
func TestHeartbeatAndModel_WriteOnlyWhatIsDue(t *testing.T) {
	db := openTestDB(t)
	bg := context.Background()
	beat := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, CreateSession(bg, db, wlSession(t, "01S1", "ext-1", beat)))
	at := func() time.Time {
		s, ok, err := SessionByID(bg, db, "01S1")
		require.NoError(t, err)
		require.True(t, ok)
		return s.UpdatedAt
	}
	release := stallHoldWriter(t, db)
	young := beat.Add(touchEvery - time.Second)
	require.NoError(t, TouchSession(stallBounded(t), db, "01S1", young))
	require.NoError(t, TouchAmbientSession(stallBounded(t), db, "claude-code", "ext-1", young))
	require.NoError(t, SetSessionModel(stallBounded(t), db, "01S1", "claude-opus-5-6"))
	require.NoError(t, SetAmbientSessionModel(stallBounded(t), db, "claude-code", "ext-1", "claude-opus-5-6"))
	short, cancel := context.WithTimeout(bg, 200*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, TouchSession(short, db, "01S1", beat.Add(touchEvery)), context.DeadlineExceeded, "a due heartbeat is a write")
	release()

	require.True(t, beat.Equal(at()))
	require.NoError(t, TouchSession(bg, db, "01S1", beat.Add(touchEvery)))
	require.True(t, beat.Add(touchEvery).Equal(at()), "due once it is touchEvery old")
	require.NoError(t, TouchAmbientSession(bg, db, "claude-code", "ext-1", beat.Add(-time.Hour)))
	require.True(t, beat.Add(-time.Hour).Equal(at()), "a row stamped later than now is put right")
	require.NoError(t, SetAmbientSessionModel(bg, db, "claude-code", "ext-1", "claude-fable-5-2"))
	s, _, err := SessionByID(bg, db, "01S1")
	require.NoError(t, err)
	require.Equal(t, "claude-fable-5-2", s.Model)
}

// A waiter that asks again while nothing changed is answered with no write.
// Its place is refreshed once lqKeepEvery of the lease is spent, and the head
// of a lock that came free takes it at its next ask.
func TestRepoLockQueue_AskingAgainWritesOnlyWhatIsDue(t *testing.T) {
	db := openTestDB(t)
	bg, now := context.Background(), lqNow()
	for _, host := range []bool{false, true} {
		name := map[bool]string{false: "repo", true: "host"}[host]
		t.Run(name, func(t *testing.T) {
			l := wlLock(t, db, host, now)
			a := lqSession(t, db, name+"-a", core.SessionActive, now)
			b := lqSession(t, db, name+"-b", core.SessionActive, now)
			_, err := AcquireRepoLock(bg, db, l, a, 10*time.Minute, now)
			require.NoError(t, err)
			first, err := AcquireRepoLockWaiting(bg, db, l, b, time.Minute, now, true)
			require.NoError(t, err)
			require.True(t, first.Queued)

			release := stallHoldWriter(t, db)
			again, err := AcquireRepoLockWaiting(stallBounded(t), db, l, b, time.Minute, now.Add(lqKeepEvery-time.Second), true)
			require.NoError(t, err, "an ask that changes nothing must not wait for the held writer")
			require.True(t, again.Queued)
			require.Equal(t, 1, again.Position)
			require.Equal(t, *first.PlaceUntil, *again.PlaceUntil, "the place ends when it did")
			release()

			later := now.Add(lqKeepEvery + time.Second)
			kept, err := AcquireRepoLockWaiting(bg, db, l, b, time.Minute, later, true)
			require.NoError(t, err)
			require.Equal(t, later.Add(core.RepoLockWaitLease), *kept.PlaceUntil, "refreshed once part of its lease is spent")

			_, err = ReleaseRepoLock(bg, db, l, a, later)
			require.NoError(t, err)
			got, err := AcquireRepoLockWaiting(bg, db, l, b, time.Minute, later.Add(time.Second), true)
			require.NoError(t, err)
			require.False(t, got.Queued, "the head takes a free lock at its next ask")
		})
	}
}

// One call that runs out of time fails at every step it still makes, and is one
// failed call. A step left out on purpose for a remote agent is none.
func TestHookFailuresSince_CountsCallsNotSteps(t *testing.T) {
	db := openTestDB(t)
	now := time.Now().UTC()
	at := now.Add(-time.Hour)
	for i, p := range []string{
		`{"stage":"claim-notice","error":"x","hook":"user-prompt-submit","call":"c1"}`,
		`{"stage":"repo-lock-notice","error":"x","hook":"user-prompt-submit","call":"c1"}`,
		`{"stage":"tool-rules","error":"x","hook":"pre-tool-use","call":"c2"}`,
		`{"stage":"tool-rules","error":"x"}`,
		`{"stage":"remote-host-skip","what":"plan"}`,
	} {
		insertEvent(t, db, core.EventHookError, "", p, at.Add(time.Duration(i)*time.Second))
	}
	insertEvent(t, db, core.EventHookError, "", `{"stage":"tool-rules","error":"x","hook":"stop","call":"c0"}`, now.Add(-48*time.Hour))
	f, err := HookFailuresSince(context.Background(), db, now.Add(-24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 3, f.Calls)
	require.Equal(t, map[string]int{"user-prompt-submit": 1, "pre-tool-use": 1, "": 1}, f.ByHook)
	require.True(t, at.Add(3*time.Second).Equal(f.LatestAt), "the skip is not the latest failure")
	require.NotEmpty(t, f.LatestID)
}

// The head of a queue takes a lock whose holder never released it at its first
// ask after the lease ran out, not when its own place is due for a refresh.
func TestLockWait_TheHeadTakesALapsedLockAtItsNextAsk(t *testing.T) {
	for _, host := range []bool{false, true} {
		db := openTestDB(t)
		ctx := context.Background()
		now := time.Now().UTC()
		id := wlLock(t, db, host, now)
		a, b := core.RepoLockActor{Session: "01S1"}, core.RepoLockActor{Session: "01S2"}
		for _, s := range []core.Session{wlSession(t, "01S1", "ext-1", now), wlSession(t, "01S2", "ext-2", now)} {
			require.NoError(t, CreateSession(ctx, db, s))
		}
		_, err := AcquireRepoLockAs(ctx, db, id, a, 10*time.Second, now, true)
		require.NoError(t, err)
		got, err := AcquireRepoLockAs(ctx, db, id, b, time.Minute, now.Add(7*time.Second), true)
		require.NoError(t, err)
		require.True(t, got.Queued)
		got, err = AcquireRepoLockAs(ctx, db, id, b, time.Minute, now.Add(9*time.Second), true)
		require.NoError(t, err)
		require.True(t, got.Queued, "the lease is live")
		got, err = AcquireRepoLockAs(ctx, db, id, b, time.Minute, now.Add(11*time.Second), true)
		require.NoError(t, err)
		require.False(t, got.Queued, "host lock: %v", host)
	}
}
