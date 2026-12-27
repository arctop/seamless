package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

func stID(t *testing.T) string {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	return id
}

// The one predicate (SessionStateAt) and its statements answer alike: the
// filter's four states part the sessions, LiveSessions lists what
// LiveSessionCount counts, with no cap, and the tally counts each state. An
// open session that is not live is idle, never live.
func TestSessionState_TheStatementsAndTheRuleAgree(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := time.Now().UTC()
	const idle = 45 * time.Minute
	want := map[string]SessionState{}
	add := func(name string, status core.SessionStatus, ago time.Duration, state SessionState) string {
		id := clSession(t, db, name, "example-ops", status, now.Add(-ago))
		want[id] = state
		return id
	}
	add("cc/fresh", core.SessionActive, time.Minute, SessionStateLive)
	add("cc/quiet", core.SessionActive, 2*time.Hour, SessionStateIdle)
	holder := add("cc/holder", core.SessionActive, 3*time.Hour, SessionStateLive)
	clClaim(t, db, "example-ops", holder, time.Hour, now)
	lapser := add("cc/lapser", core.SessionActive, 4*time.Hour, SessionStateIdle)
	clClaim(t, db, "example-ops", lapser, time.Minute, now.Add(-time.Hour))
	add("cc/done", core.SessionCompleted, time.Minute, SessionStateCompleted)
	add("cc/gone", core.SessionExpired, time.Minute, SessionStateExpired)
	for range 205 { // more than any page lists
		add("cc/many-"+stID(t), core.SessionActive, time.Minute, SessionStateLive)
	}

	all, err := ListSessions(ctx, db, "", time.Time{}, 500)
	require.NoError(t, err)
	require.Equal(t, len(want), len(all))
	for _, s := range all {
		require.Equal(t, want[s.ID], SessionStateAt(s, now, idle), s.Name)
	}
	counts := map[SessionState]int{}
	for _, state := range want {
		counts[state]++
	}
	for _, state := range SessionStates {
		got, err := ListSessionsWhere(ctx, db, SessionFilter{State: state, Idle: idle, Limit: 500})
		require.NoError(t, err)
		require.Equal(t, counts[state], len(got), string(state))
		for _, s := range got {
			require.Equal(t, state, want[s.ID], s.Name)
		}
	}
	tally, err := TallySessions(ctx, db, SessionFilter{Idle: idle, Limit: 10})
	require.NoError(t, err)
	require.Equal(t, SessionTally{Total: len(want), Live: counts[SessionStateLive], Idle: 2, Completed: 1, Expired: 1}, tally,
		"every session is in one state, whatever the list's limit")

	live, err := LiveSessions(ctx, db, now, idle)
	require.NoError(t, err)
	n, err := LiveSessionCount(ctx, db, now.Add(-idle))
	require.NoError(t, err)
	require.Equal(t, n, len(live))
	require.Equal(t, counts[SessionStateLive], n)
	for i, s := range live {
		require.Equal(t, SessionStateLive, want[s.ID], s.Name)
		if i > 0 {
			require.False(t, s.UpdatedAt.After(live[i-1].UpdatedAt), "the last heard from first")
		}
	}

	none, err := ListSessionsWhere(ctx, db, SessionFilter{State: "working", Idle: idle})
	require.NoError(t, err)
	require.Empty(t, none, "a word that is no state keeps nothing")
}

// A session closed what its own transitions moved to done, the last first; an
// edit of a closed task, another session's and a deleted task's do not count.
func TestSessionsClosedTasks(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := time.Now().UTC()
	a := clSession(t, db, "cc/a", "example-ops", core.SessionCompleted, now)
	b := clSession(t, db, "cc/b", "example-ops", core.SessionCompleted, now)
	event := func(session, task, from, to string, at time.Time) {
		_, err := db.ExecContext(ctx, `INSERT INTO events (id, ts, kind, session_id, project_slug, item_id, payload) VALUES (?, ?, ?, ?, '', ?, ?)`,
			stID(t), core.FormatTime(at), string(core.EventTaskTransition), session, task, `{"from":"`+from+`","to":"`+to+`"}`)
		require.NoError(t, err)
	}
	task := func(title string) string {
		id := stID(t)
		require.NoError(t, CreateTask(ctx, db, core.Task{ID: id, ProjectSlug: "example-ops", Title: title, Status: core.TaskOpen, CreatedAt: now, UpdatedAt: now}))
		return id
	}
	first, last, edited := task("First"), task("Last"), task("Edited")
	event(a, first, "in_progress", "done", now.Add(-2*time.Hour))
	event(a, last, "in_progress", "done", now.Add(-time.Hour))
	event(a, first, "open", "done", now.Add(-90*time.Minute)) // reopened and closed again: one task
	event(a, edited, "done", "done", now)
	event(a, edited, "open", "dropped", now)
	event(a, stID(t), "open", "done", now)
	event(b, edited, "open", "done", now)
	got, err := SessionsClosedTasks(ctx, db, []string{a, b, "", a})
	require.NoError(t, err)
	require.Equal(t, map[string][]ClosedTask{a: {{last, "Last"}, {first, "First"}}, b: {{edited, "Edited"}}}, got)
}
