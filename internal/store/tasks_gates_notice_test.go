package store

import (
	"context"
	"database/sql"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// gnHeldGatedStep is a step in project demo that holder claimed at now for
// lease, whose gate the holder then set: the one way a held step gets an open
// gate, since a claim refuses a step whose gate is already open.
func gnHeldGatedStep(t *testing.T, db *sql.DB, holder string, lease time.Duration, now time.Time) string {
	t.Helper()
	id := clClaim(t, db, "demo", holder, lease, now)
	who, what := "owner", "approve the copy"
	_, err := UpdateTask(context.Background(), db, id, TaskPatch{Gate: &TaskGatePatch{Who: &who, What: &what}}, holder, now)
	require.NoError(t, err)
	return id
}

// gnPending is session's pending notices.
func gnPending(t *testing.T, db *sql.DB, session string) []ClaimNotice {
	t.Helper()
	got, err := PendingClaimNotices(context.Background(), db, session)
	require.NoError(t, err)
	return got
}

// Clearing the open gate of a step another session holds passes the holder's
// live claim -- the gate waits on a person, not on the holder -- leaves the
// claim as it was, and tells the holder once: the owner's clear (no session)
// and another session's alike.
func TestGateClear_PassesTheHolderLockAndTellsTheHolderOnce(t *testing.T) {
	for _, actor := range []string{"", "sessB"} {
		t.Run("actor="+actor, func(t *testing.T) {
			ctx := context.Background()
			db := newTaskDB(t)
			now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
			id := gnHeldGatedStep(t, db, "sessA", 15*time.Minute, now)
			before, err := TaskByID(ctx, db, id)
			require.NoError(t, err)
			require.True(t, before.ClaimLive(now.Add(time.Minute)))

			at := now.Add(time.Minute)
			res, err := UpdateTaskDetailed(ctx, db, id, TaskPatch{ClearGate: &TaskGateClear{By: "owner", Note: "approved"}}, actor, at)
			require.NoError(t, err, "clearing a held step's gate passes the holder lock")
			require.False(t, res.Task.Gate.Open())
			require.Equal(t, "approved", res.Task.Gate.Note)
			require.Equal(t, core.TaskInProgress, res.Task.Status, "the claim is left as it was")
			require.Equal(t, "sessA", res.Task.ClaimedBy)
			require.Equal(t, before.LeaseExpiresAt, res.Task.LeaseExpiresAt)

			got := gnPending(t, db, "sessA")
			require.Len(t, got, 1)
			n := got[0]
			require.Equal(t, ClaimGateCleared, n.Reason)
			require.Equal(t, ClaimResourceTask, n.Kind)
			require.Equal(t, id, n.ResourceID)
			require.Equal(t, "demo", n.Project)
			require.Empty(t, n.NewHolder)
			require.Nil(t, n.LeaseExpiresAt)
			require.True(t, at.Equal(n.LostAt))
			require.Equal(t, "Gate cleared: the gate on task "+id+" in project demo was cleared at "+access.Clock(at)+
				". Read it with tasks_list id="+id+".", n.Text(""))
			require.NotContains(t, n.Text(""), "approved", "never the gate's note")
			require.Empty(t, gnPending(t, db, "sessB"), "the clearer is told nothing")

			delivered, err := DeliverClaimNotices(ctx, db, []string{"sessA"}, at)
			require.NoError(t, err)
			require.Len(t, delivered, 1)
			again, err := DeliverClaimNotices(ctx, db, []string{"sessA"}, at)
			require.NoError(t, err)
			require.Empty(t, again, "once")
		})
	}
}

// The holder clearing its own gate, a step nobody holds, and a step whose
// claim was released are told nothing; a lapsed lease still names its holder,
// which is told.
func TestGateClear_WhoIsTold(t *testing.T) {
	ctx := context.Background()
	db := newTaskDB(t)
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	clear := TaskPatch{ClearGate: &TaskGateClear{By: "cc/x"}}

	own := gnHeldGatedStep(t, db, "sessA", 15*time.Minute, now)
	_, err := UpdateTask(ctx, db, own, clear, "sessA", now.Add(time.Minute))
	require.NoError(t, err)
	require.Empty(t, gnPending(t, db, "sessA"), "the holder cleared its own gate: it knows")

	unheld := addGated(t, db, "", "unheld", 1, core.TaskKindStep, "owner", "decide")
	_, err = UpdateTask(ctx, db, unheld, clear, "sessB", now)
	require.NoError(t, err)
	var rows int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM claim_notices`).Scan(&rows))
	require.Zero(t, rows, "an unheld task records none")

	lapsed := gnHeldGatedStep(t, db, "sessC", time.Minute, now)
	_, err = UpdateTask(ctx, db, lapsed, clear, "sessB", now.Add(time.Hour))
	require.NoError(t, err)
	got := gnPending(t, db, "sessC")
	require.Len(t, got, 1, "a lapsed lease still names its holder")
	require.Equal(t, lapsed, got[0].ResourceID)
}

// The exception is exactly a clearing of a step's open gate. A non-holder's
// patch that carries the clearing beside any other change is refused at the
// live claim, writes nothing and tells no one; so is a clearing of a
// gate-kind task a claim holds.
func TestGateClear_AnythingMoreKeepsTheHolderLock(t *testing.T) {
	ctx := context.Background()
	db := newTaskDB(t)
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	other := addTask(t, db, "demo", "other", 1)
	held := gnHeldGatedStep(t, db, "sessA", time.Hour, now)
	blocker := addTask(t, db, "demo", "blocker", 2)
	_, err := UpdateTask(ctx, db, held, TaskPatch{AddDependsOn: []string{blocker}}, "sessA", now)
	require.NoError(t, err)

	str := func(s string) *string { return &s }
	done, gateKind := core.TaskDone, core.TaskKindGate
	commit := "0123456789abcdef0123456789abcdef01234567"
	for _, tc := range []struct {
		name string
		with func(*TaskPatch)
	}{
		{"status", func(p *TaskPatch) { p.Status = &done }},
		{"title", func(p *TaskPatch) { p.Title = str("t") }},
		{"body", func(p *TaskPatch) { p.Body = str("b") }},
		{"append", func(p *TaskPatch) { p.AppendBody = str("b") }},
		{"project", func(p *TaskPatch) { p.ProjectSlug = str("elsewhere") }},
		{"add a blocker", func(p *TaskPatch) { p.AddDependsOn = []string{other} }},
		{"remove a blocker", func(p *TaskPatch) { p.RemoveDependsOn = []string{blocker} }},
		{"commits", func(p *TaskPatch) { p.AddCommits = []string{commit} }},
		{"kind", func(p *TaskPatch) { p.Kind = &gateKind }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := TaskPatch{ClearGate: &TaskGateClear{By: "owner"}}
			tc.with(&p)
			_, err := UpdateTask(ctx, db, held, p, "sessB", now.Add(time.Minute))
			require.ErrorIs(t, err, ErrTaskClaimConflict)
		})
	}
	// A gate edit beside the clearing is refused before the lock, as from anyone.
	_, err = UpdateTask(ctx, db, held, TaskPatch{ClearGate: &TaskGateClear{}, Gate: &TaskGatePatch{What: str("x")}}, "sessB", now)
	require.ErrorIs(t, err, ErrTaskGate)

	got, err := TaskByID(ctx, db, held)
	require.NoError(t, err)
	require.True(t, got.Gate.Open(), "nothing was written")
	require.Equal(t, "held work", got.Title)
	require.Equal(t, []string{blocker}, got.DependsOn)
	require.Empty(t, gnPending(t, db, "sessA"))

	// A gate-kind task a claim holds keeps the lock: the holder turned its
	// step into a gate, and only the step's exception passes.
	gate := gnHeldGatedStep(t, db, "sessD", time.Hour, now)
	_, err = UpdateTask(ctx, db, gate, TaskPatch{Kind: &gateKind}, "sessD", now)
	require.NoError(t, err)
	_, err = UpdateTask(ctx, db, gate, TaskPatch{ClearGate: &TaskGateClear{By: "owner"}}, "sessB", now.Add(time.Minute))
	require.ErrorIs(t, err, ErrTaskClaimConflict)
	require.Empty(t, gnPending(t, db, "sessD"))
}

// passesHolderLock: a step, an open gate, and a patch that only clears it
// (IfClaimedBy is a precondition, not a change).
func TestPassesHolderLock(t *testing.T) {
	open := core.TaskGate{Who: "owner", What: "decide"}
	at := time.Now()
	cleared := open
	cleared.ClearedAt = &at
	step := core.Task{Kind: core.TaskKindStep, Gate: open}
	clearOnly := TaskPatch{ClearGate: &TaskGateClear{Note: "ok"}}
	holder := "sessA"
	withPrecondition := clearOnly
	withPrecondition.IfClaimedBy = &holder
	title := "t"
	withTitle := clearOnly
	withTitle.Title = &title

	require.True(t, passesHolderLock(step, clearOnly))
	require.True(t, passesHolderLock(step, withPrecondition))
	require.False(t, passesHolderLock(step, withTitle))
	require.False(t, passesHolderLock(step, TaskPatch{}))
	require.False(t, passesHolderLock(core.Task{Kind: core.TaskKindGate, Gate: open}, clearOnly), "a gate-kind task")
	require.False(t, passesHolderLock(core.Task{Kind: core.TaskKindStep, Gate: cleared}, clearOnly), "no open gate")
	require.False(t, passesHolderLock(core.Task{Kind: core.TaskKindStep}, clearOnly), "no gate")
}

// gateClearOnly judges every TaskPatch field: one added later counts as a
// change here until gateClearOnly names it, so it never rides a gate clear
// through a live claim unseen.
func TestGateClearOnly_JudgesEveryPatchField(t *testing.T) {
	typ := reflect.TypeFor[TaskPatch]()
	for i := range typ.NumField() {
		f := typ.Field(i)
		if f.Name == "ClearGate" || f.Name == "IfClaimedBy" {
			continue // the change itself, and a precondition
		}
		p := TaskPatch{ClearGate: &TaskGateClear{}}
		v := reflect.ValueOf(&p).Elem().Field(i)
		switch f.Type.Kind() {
		case reflect.Pointer:
			v.Set(reflect.New(f.Type.Elem()))
		case reflect.Slice:
			v.Set(reflect.MakeSlice(f.Type, 1, 1))
		default:
			t.Fatalf("TaskPatch.%s is a %s: judge it in gateClearOnly, then here", f.Name, f.Type.Kind())
		}
		require.False(t, p.gateClearOnly(), "a gate clear that also sets TaskPatch.%s keeps the holder lock", f.Name)
	}
}
