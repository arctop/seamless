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

// The stamp starts unset, moves forward only, says what it replaced, and a
// corrupt value is an error to read and is replaced by the next press.
func TestLastSeen_StampMovesForwardOnly(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := time.Now().UTC()

	_, found, err := LastSeen(ctx, db)
	require.NoError(t, err)
	require.False(t, found, "no stamp before the first press")

	first, err := MarkLastSeen(ctx, db, now.Add(-time.Hour))
	require.NoError(t, err)
	require.True(t, first.Moved)
	require.False(t, first.HadPrevious, "the first press replaces nothing")
	require.True(t, first.At.Equal(now.Add(-time.Hour)))
	got, found, err := LastSeen(ctx, db)
	require.NoError(t, err)
	require.True(t, found)
	require.True(t, got.Equal(now.Add(-time.Hour)), "the stamp reads back at full precision")

	older, err := MarkLastSeen(ctx, db, now.Add(-2*time.Hour))
	require.NoError(t, err)
	require.False(t, older.Moved, "a press from a page drawn before the stamp keeps the stamp")
	require.True(t, older.At.Equal(now.Add(-time.Hour)))
	same, err := MarkLastSeen(ctx, db, now.Add(-time.Hour))
	require.NoError(t, err)
	require.False(t, same.Moved, "the same moment twice moves nothing")

	later, err := MarkLastSeen(ctx, db, now)
	require.NoError(t, err)
	require.True(t, later.Moved)
	require.True(t, later.At.Equal(now))
	require.True(t, later.HadPrevious)
	require.True(t, later.Previous.Equal(now.Add(-time.Hour)), "the mark names the stamp it replaced")

	_, err = MarkLastSeen(ctx, db, time.Time{})
	require.ErrorContains(t, err, "no moment to mark")

	require.NoError(t, SetSetting(ctx, db, SettingLastSeen, "not a time"))
	_, _, err = LastSeen(ctx, db)
	require.ErrorContains(t, err, `"not a time"`)
	fixed, err := MarkLastSeen(ctx, db, now.Add(-3*time.Hour))
	require.NoError(t, err)
	require.True(t, fixed.Moved, "a corrupt stamp is replaced")
	require.False(t, fixed.HadPrevious)
	require.True(t, fixed.At.Equal(now.Add(-3*time.Hour)))

	require.NoError(t, SetSetting(ctx, db, SettingLastSeen, ""))
	_, _, err = LastSeen(ctx, db)
	require.Error(t, err, "an empty value is no time either, never a zero stamp")
}

// lastSeenGateTask inserts a task with the gate its row holds.
func lastSeenGateTask(t *testing.T, db *sql.DB, id, project, who string, cleared bool) {
	t.Helper()
	now := core.FormatTime(time.Now().UTC())
	var clearedAt any
	if cleared {
		clearedAt = now
	}
	_, err := db.ExecContext(context.Background(), `
		INSERT INTO tasks (id, project_slug, title, status, created_at, updated_at, gate_who, gate_what, gate_cleared_at)
		VALUES (?, ?, ?, 'open', ?, ?, ?, 'answer', ?)`, id, project, "task "+id, now, now, who, clearedAt)
	require.NoError(t, err)
}

// lastSeenTransition records a task.transition of a task at ts.
func lastSeenTransition(t *testing.T, db *sql.DB, task, project, payload string, ts time.Time) {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	_, err = db.ExecContext(context.Background(), `
		INSERT INTO events (id, ts, kind, session_id, project_slug, item_id, payload)
		VALUES (?, ?, ?, '', ?, ?, ?)`, id, core.FormatTime(ts), string(core.EventTaskTransition), project, task, payload)
	require.NoError(t, err)
}

// A task's gate move is its last one in the span, read with the gate its row
// holds now; a transition that names no gate, one outside the span and a
// gate field that is no text are not gate moves.
func TestGateMovesBetween_LastMoveInTheSpan(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := time.Now().UTC()
	h := func(n int) time.Time { return now.Add(-time.Duration(n) * time.Hour) }
	for _, p := range []string{"example-ops", "example-web"} {
		_, err := EnsureProject(ctx, db, p, p)
		require.NoError(t, err)
	}
	lastSeenGateTask(t, db, "t-set", "example-ops", "owner", false)
	lastSeenGateTask(t, db, "t-cleared", "example-ops", "reviewer:dana", true)
	lastSeenGateTask(t, db, "t-old", "example-web", "owner", false)
	lastSeenGateTask(t, db, "t-plain", "example-web", "", false)

	lastSeenTransition(t, db, "t-set", "example-ops", `{"to":"open","from":"open","gate":"set"}`, h(3))
	lastSeenTransition(t, db, "t-cleared", "example-ops", `{"to":"open","from":"open","gate":"set"}`, h(4))
	lastSeenTransition(t, db, "t-cleared", "example-ops", `{"to":"open","from":"open","gate":"cleared"}`, h(2))
	lastSeenTransition(t, db, "t-old", "example-web", `{"to":"open","created":true,"gate":"set"}`, h(30))
	lastSeenTransition(t, db, "t-plain", "example-web", `{"to":"in_progress","claimed_by":"S1"}`, h(1))
	lastSeenTransition(t, db, "t-plain", "example-web", `{"to":"in_progress","gate":7}`, h(1))
	lastSeenTransition(t, db, "t-gone", "example-web", `{"to":"open","gate":"set"}`, h(1))

	ids := []string{"t-set", "t-cleared", "t-old", "t-plain", "t-gone"}
	got, err := GateMovesBetween(ctx, db, ids, h(24), now)
	require.NoError(t, err)
	require.Equal(t, map[string]GateMove{
		"t-set":     {TaskID: "t-set", Move: GateMoveSet, Who: "owner", Open: true},
		"t-cleared": {TaskID: "t-cleared", Move: GateMoveCleared, Who: "reviewer:dana", Open: false},
	}, got, "the last move of each task in the span; a task with no row is left out")

	one, err := GateMovesBetween(ctx, db, []string{"t-cleared"}, h(24), now)
	require.NoError(t, err)
	require.Len(t, one, 1, "only the tasks asked about")
	all, err := GateMovesBetween(ctx, db, ids, h(48), now)
	require.NoError(t, err)
	require.Contains(t, all, "t-old")
	none, err := GateMovesBetween(ctx, db, ids, now, h(24))
	require.NoError(t, err)
	require.Empty(t, none, "an empty span reads nothing")
}

// Through the console's filtered handle the stamp reads as it is (it is the
// installation's, in no project), and a locked project's gate moves are
// absent.
func TestLastSeen_ThroughTheView(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now().UTC()
	for _, p := range []string{"example-finance", "example-ops"} {
		_, err := EnsureProject(ctx, db, p, p)
		require.NoError(t, err)
	}
	lastSeenGateTask(t, db, "t-shown", "example-ops", "owner", false)
	lastSeenGateTask(t, db, "t-hidden", "example-finance", "owner", false)
	lastSeenTransition(t, db, "t-shown", "example-ops", `{"to":"open","gate":"set"}`, now.Add(-time.Hour))
	lastSeenTransition(t, db, "t-hidden", "example-finance", `{"to":"open","gate":"set"}`, now.Add(-time.Hour))
	mark, err := MarkLastSeen(ctx, db, now.Add(-2*time.Hour))
	require.NoError(t, err)

	view, err := OpenView(path, []string{"example-finance"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	at, found, err := LastSeen(ctx, view)
	require.NoError(t, err)
	require.True(t, found)
	require.True(t, at.Equal(mark.At))
	moves, err := GateMovesBetween(ctx, view, []string{"t-shown", "t-hidden"}, now.Add(-24*time.Hour), now)
	require.NoError(t, err)
	require.Contains(t, moves, "t-shown")
	require.NotContains(t, moves, "t-hidden", "a locked project's task is absent from the read itself")
}

// The newest thing "since you caught up" counts, and the first one after a
// moment, over everything it counts: the events, a session's start, a
// proposal, and a close by the task's own closed_at, which its transition
// follows by an instant. What it does not count moves neither.
func TestCounted_NewestAndFirstAfter(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := time.Now().UTC()
	at := func(minutes int) time.Time { return now.Add(time.Duration(minutes-60) * time.Minute) }
	_, found, err := NewestCounted(ctx, db)
	require.NoError(t, err)
	require.False(t, found, "nothing recorded")
	_, found, err = FirstCountedAfter(ctx, db, time.Unix(0, 0), now)
	require.NoError(t, err)
	require.False(t, found)

	event := func(kind core.EventKind, item string, ts time.Time) {
		id, err := core.NewID()
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO events (id, ts, kind, session_id, project_slug, item_id, payload) VALUES (?, ?, ?, '', '', ?, '{}')`,
			id, core.FormatTime(ts), string(kind), item)
		require.NoError(t, err)
	}
	require.NoError(t, CreateSession(ctx, db, core.Session{ID: "01SESS", Name: "cc/one", Status: core.SessionActive, CreatedAt: at(1), UpdatedAt: at(1)}))
	for i, kind := range sinceCounted {
		event(kind, "01ITEM", at(2+i))
	}
	proposal, err := CreateProposal(ctx, db, ProposalArchive, map[string]any{"key": "k"})
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE gardener_proposals SET created_at = ? WHERE id = ?`, core.FormatTime(at(20)), proposal.ID)
	require.NoError(t, err)
	lastSeenGateTask(t, db, "t-closed", "", "", false)
	_, err = db.ExecContext(ctx, `UPDATE tasks SET status = 'done', closed_at = ? WHERE id = 't-closed'`, core.FormatTime(at(30)))
	require.NoError(t, err)
	event(core.EventTaskTransition, "t-closed", at(31))
	event(core.EventToolCall, "", at(40))
	event(core.EventMemoryRead, "01ITEM", at(41))

	newest, found, err := NewestCounted(ctx, db)
	require.NoError(t, err)
	require.True(t, found)
	require.True(t, newest.Equal(at(31)), "a tool call and a read are not counted: %s", newest)
	want := []time.Time{at(1)}
	for i := range sinceCounted {
		want = append(want, at(2+i))
	}
	want = append(want, at(20), at(30), at(31))
	after := time.Unix(0, 0)
	for _, w := range want {
		got, found, err := FirstCountedAfter(ctx, db, after, now)
		require.NoError(t, err)
		require.True(t, found)
		require.True(t, got.Equal(w), "after %s: %s, want %s", after, got, w)
		after = got
	}
	_, found, err = FirstCountedAfter(ctx, db, after, now)
	require.NoError(t, err)
	require.False(t, found, "nothing after the newest")
	_, found, err = FirstCountedAfter(ctx, db, at(20), at(25))
	require.NoError(t, err)
	require.False(t, found, "and nothing past now")
}
