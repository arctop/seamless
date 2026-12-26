package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// frStore seeds the event log and the rows the first-run facts read.
type frStore struct {
	t   *testing.T
	db  *sql.DB
	now time.Time
}

func newFRStore(t *testing.T) frStore {
	t.Helper()
	return frStore{t: t, db: openTestDB(t), now: time.Now().UTC().Truncate(time.Second)}
}

func (f frStore) session(id, name, client, project string, ago time.Duration) {
	f.t.Helper()
	require.NoError(f.t, CreateSession(context.Background(), f.db, core.Session{ID: id, Name: name, ExternalClient: client,
		ProjectSlug: project, Status: core.SessionActive, CreatedAt: f.now.Add(-ago), UpdatedAt: f.now.Add(-ago)}))
}

func (f frStore) event(id, kind, session, item, payload string, ago time.Duration) {
	f.t.Helper()
	_, err := f.db.Exec(`INSERT INTO events (id, ts, kind, session_id, item_id, payload) VALUES (?, ?, ?, ?, ?, ?)`,
		id, core.FormatTime(f.now.Add(-ago)), kind, session, item, payload)
	require.NoError(f.t, err)
}

func (f frStore) memory(id, name, writer string, ago time.Duration) {
	f.t.Helper()
	at := core.FormatTime(f.now.Add(-ago))
	_, err := f.db.Exec(`INSERT INTO memories_index (id, kind, name, file_path, source_session, content_hash, created_at, updated_at)
		VALUES (?, 'constraint', ?, ?, ?, 'h', ?, ?)`, id, name, "memory/x/"+id+".md", writer, at, at)
	require.NoError(f.t, err)
}

// The first session is the first one an agent client started: a session that
// names no client is not one, and the hook's own start is told from one begun
// over MCP.
func TestFirstAgentSession(t *testing.T) {
	f := newFRStore(t)
	ctx := context.Background()
	got, err := FirstAgentSession(ctx, f.db)
	require.NoError(t, err)
	require.Nil(t, got, "nothing is invented")

	f.session("01S1", "sess/named", "", "", 5*time.Hour)
	f.event("01E1", "session.started", "01S1", "", `{}`, 5*time.Hour)
	got, err = FirstAgentSession(ctx, f.db)
	require.NoError(t, err)
	require.Nil(t, got, "a session that names no client is no agent's")

	f.session("01S2", "cx/first", "codex", "example-app", 2*time.Hour)
	f.event("01E2", "session.started", "01S2", "", `{"ambient":true}`, 2*time.Hour)
	f.session("01S3", "cc/later", "", "", time.Hour)
	f.event("01E3", "session.started", "01S3", "", `{}`, time.Hour)
	got, err = FirstAgentSession(ctx, f.db)
	require.NoError(t, err)
	require.Equal(t, &FirstSession{ID: "01S2", Name: "cx/first", Client: "codex", Project: "example-app", Hooked: true,
		At: f.now.Add(-2 * time.Hour)}, got)

	// With no client column the ambient name says it, as in GetHealthFacts.
	g := newFRStore(t)
	g.session("01S3", "cc/later", "", "", time.Hour)
	g.event("01E3", "session.started", "01S3", "", `{}`, time.Hour)
	got, err = FirstAgentSession(ctx, g.db)
	require.NoError(t, err)
	require.Equal(t, "claude-code", got.Client)
	require.False(t, got.Hooked)
}

// The first memory is one an agent wrote and that is still there to open.
func TestFirstAgentMemory(t *testing.T) {
	f := newFRStore(t)
	ctx := context.Background()
	got, err := FirstAgentMemory(ctx, f.db)
	require.NoError(t, err)
	require.Nil(t, got)

	f.memory("01M1", "merged", "", 3*time.Hour)
	f.event("01E1", "memory.written", "", "01M1", `{"name":"merged","by":"gardener"}`, 3*time.Hour)
	f.event("01E2", "memory.written", "01S1", "01GONE", `{"name":"deleted"}`, 2*time.Hour)
	got, err = FirstAgentMemory(ctx, f.db)
	require.NoError(t, err)
	require.Nil(t, got, "the gardener's is not an agent's, and a deleted one has no page")

	f.memory("01M2", "run-tests-first", "01S1", time.Hour)
	f.event("01E3", "memory.written", "01S1", "01M2", `{"name":"an-older-name"}`, time.Hour)
	got, err = FirstAgentMemory(ctx, f.db)
	require.NoError(t, err)
	require.Equal(t, &FirstMemory{ID: "01M2", Name: "run-tests-first", At: f.now.Add(-time.Hour)}, got)
}

// A memory came back once it reached a session other than its writer's: not
// its writer again, not before anything was written, and, when the memory
// names no writer, only a session that started after it.
func TestFirstMemoryReturn(t *testing.T) {
	f := newFRStore(t)
	ctx := context.Background()
	since := f.now.Add(-2 * time.Hour)
	read := func() *MemoryReturn {
		t.Helper()
		got, err := FirstMemoryReturn(ctx, f.db, since)
		require.NoError(t, err)
		return got
	}
	f.session("01S1", "cc/writer", "claude-code", "example-app", 3*time.Hour)
	f.session("01S2", "cc/second", "claude-code", "example-app", 30*time.Minute)
	f.memory("01M1", "run-tests-first", "01S1", 2*time.Hour)
	f.memory("01M2", "no-writer", "", 90*time.Minute)
	f.memory("01M3", "by-name", "cc/second", 80*time.Minute) // a v1 import names its writer by name
	f.event("01E0", "retrieval.injected", "01S2", "", `{"hook":"session-start","item_ids":["01M1"]}`, 150*time.Minute)
	f.event("01E1", "retrieval.injected", "01S1", "", `{"hook":"user-prompt-submit","item_ids":["01M1"]}`, 100*time.Minute)
	f.event("01E2", "retrieval.injected", "01S1", "", `{"hook":"user-prompt-submit","item_ids":["01M2"]}`, 70*time.Minute)
	f.event("01E3", "retrieval.injected", "01S2", "", `{"hook":"session-start"}`, 30*time.Minute)
	f.event("01E4", "retrieval.injected", "01S2", "", `{"hook":"session-start","item_ids":["01M3","01GONE"]}`, 29*time.Minute)
	require.Nil(t, read(), "its writer's own session, one that was open already, an empty briefing and an unknown memory are no return")

	f.event("01E5", "retrieval.injected", "01S2", "", `{"hook":"session-start","item_ids":["01M3","01M1"]}`, 20*time.Minute)
	f.event("01E6", "retrieval.injected", "01S2", "", `{"hook":"user-prompt-submit","item_ids":["01M2"]}`, 10*time.Minute)
	require.Equal(t, &MemoryReturn{EventID: "01E5", Briefing: true, Memory: "run-tests-first", Session: "cc/second",
		At: f.now.Add(-20 * time.Minute)}, read(), "the first of them")

	_, err := f.db.Exec(`DELETE FROM events WHERE id = '01E5'`)
	require.NoError(t, err)
	got := read()
	require.Equal(t, "no-writer", got.Memory, "a session that started after a memory with no writer is another one")
	require.False(t, got.Briefing)
}

// Each fact walks its one kind of event along the (kind, ts) index and looks
// the rest up by primary key: no table is scanned and nothing is sorted.
func TestFirstRunFacts_AreIndexedReads(t *testing.T) {
	f := newFRStore(t)
	for q, args := range map[string][]any{
		firstAgentSessionSQL: {string(core.EventSessionStarted)},
		firstAgentMemorySQL:  {string(core.EventMemoryWritten)},
		firstMemoryReturnSQL: {string(core.EventInjected), "2026"},
	} {
		plan := f.queryPlan(q, args)
		all := strings.Join(plan, "\n")
		require.Contains(t, plan[0], "USING INDEX idx_events_kind (kind=?", "%s:\n%s", q, all)
		require.NotContains(t, all, "TEMP B-TREE", "%s:\n%s", q, all)
		for _, line := range plan {
			if strings.HasPrefix(line, "SCAN") {
				require.Contains(t, line, "VIRTUAL TABLE", "%s scans a table:\n%s", q, all) // json_each, one event's ids
			}
		}
	}
}

// queryPlan is SQLite's plan for q, a line each.
func (f frStore) queryPlan(q string, args []any) (plan []string) {
	f.t.Helper()
	rows, err := f.db.Query(`EXPLAIN QUERY PLAN `+q, args...)
	require.NoError(f.t, err)
	defer func() { require.NoError(f.t, rows.Close()) }()
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		require.NoError(f.t, rows.Scan(&id, &parent, &notUsed, &detail))
		plan = append(plan, detail)
	}
	require.NoError(f.t, rows.Err())
	return plan
}

// A level picked while the path is under way leaves the path alone; every
// other write of the row keeps its meaning.
func TestChooseConsoleLevel_LeavesTheWelcomeFlag(t *testing.T) {
	f := newFRStore(t)
	ctx := context.Background()
	require.ErrorContains(t, ChooseConsoleLevel(ctx, f.db, "expert"), "valid values are basic, standard, advanced")
	for _, welcomed := range []bool{false, true} {
		if welcomed {
			require.NoError(t, MarkConsoleWelcomed(ctx, f.db))
		}
		require.NoError(t, ChooseConsoleLevel(ctx, f.db, "standard"))
		level, overridden, source, got, err := ConsoleLevel(ctx, f.db, "basic")
		require.NoError(t, err)
		require.Equal(t, "standard", level)
		require.True(t, overridden)
		require.Equal(t, ConsoleLevelChosen, source)
		require.Equal(t, welcomed, got)
	}
}
