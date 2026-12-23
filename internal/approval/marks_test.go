package approval

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

const marksShaped, marksBare = 550, 551 // the uids of marksFixture's accounts

// marksFixture is a store with two fenced projects and an open one, and a
// policy with a family-shaped account and a bare one.
func marksFixture(t *testing.T) (*sql.DB, *access.Policy) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for _, slug := range []string{"example-fenced", "example-other", "example-open"} {
		_, err := store.EnsureProject(t.Context(), db, slug, slug)
		require.NoError(t, err)
	}
	for _, slug := range []string{"example-fenced", "example-other"} {
		require.NoError(t, store.SetProjectIsolation(t.Context(), db, slug, core.IsolationConfidential))
	}
	policy, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: "_example_agent", Family: "example-fenced"}, {Account: "_example_bare"}}},
		func(name string) (access.Account, error) {
			return access.Account{UID: map[string]uint32{"owner": 501, "_example_agent": marksShaped, "_example_bare": marksBare}[name], Name: name}, nil
		})
	require.NoError(t, err)
	return db, policy
}

// TestMarks_WithNoTreeNothingIsAnswered: a family-shaped request whose
// connection gives no process to mark gets ErrNoTree from every method that
// comes before an answer, and nothing is recorded; every other request gets
// nil from each, whatever its chain.
func TestMarks_WithNoTreeNothingIsAnswered(t *testing.T) {
	db, policy := marksFixture(t)
	terminal := access.ProcessToken{PID: 50, Version: 500, Boot: "boot-1"}
	agent := access.ProcessToken{PID: 20, Version: 200, Boot: "boot-1"}
	m := Marks{DB: db, Programs: func(tok access.ProcessToken) string {
		return map[int32]string{50: "tmux", 20: "claude"}[tok.PID]
	}}
	conv := Conversation{Client: "claude-code", ID: "c-1"}
	asked := map[string]func(context.Context) error{
		"a read":  func(ctx context.Context) error { _, err := m.Read(ctx, "example-fenced", conv); return err },
		"a call":  func(ctx context.Context) error { _, err := m.Hold(ctx, []string{"example-fenced"}); return err },
		"a start": func(ctx context.Context) error { return m.Start(ctx, conv, "startup") },
		"a hook":  func(ctx context.Context) error { return m.Speak(ctx, conv) },
	}
	marks := func() (n int) {
		require.NoError(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM tree_marks`).Scan(&n))
		return n
	}
	for name, ask := range asked {
		for _, chain := range [][]access.ProcessToken{nil, {terminal}} {
			v, ok := policy.PeerChainView(marksShaped, chain)
			require.True(t, ok)
			require.ErrorIs(t, ask(access.WithView(t.Context(), v)), ErrNoTree, "%s, %d processes", name, len(chain))
			v, ok = policy.PeerChainView(marksBare, chain)
			require.True(t, ok)
			require.NoError(t, ask(access.WithView(t.Context(), v)), name)
		}
		require.NoError(t, ask(t.Context()), name)
		require.Zero(t, marks(), name)
	}

	v, ok := policy.PeerChainView(marksShaped, []access.ProcessToken{agent, terminal})
	require.True(t, ok)
	ctx := access.WithView(t.Context(), v)
	_, err := m.Read(ctx, "example-open", conv)
	require.NoError(t, err)
	require.Zero(t, marks(), "a project that is not fenced needs no mark")
	unanchored, err := m.Read(ctx, "example-fenced", conv)
	require.NoError(t, err)
	require.False(t, unanchored)
	require.Equal(t, 1, marks(), "the agent's process, and not the terminal above it")
}

// TestMarks_AJobIsReportedOnce: a job's first answer of a project is reported,
// at whichever edge, and no later one, whatever its marks said before; one that
// could not be marked is no answer.
func TestMarks_AJobIsReportedOnce(t *testing.T) {
	db, policy := marksFixture(t)
	jobs := &Jobs{}
	programs := func(tok access.ProcessToken) string {
		return map[int32]string{50: "tmux", 60: "make", 20: "claude"}[tok.PID]
	}
	hooks, calls := Marks{DB: db, Programs: programs, Jobs: jobs}, Marks{DB: db, Programs: programs, Jobs: jobs}
	tok := func(pid int32) access.ProcessToken {
		return access.ProcessToken{PID: pid, Version: uint64(pid) * 10, Boot: "boot-1"}
	}
	next := int32(1000)
	from := func(chain ...access.ProcessToken) context.Context {
		next++
		v, ok := policy.PeerChainView(marksShaped, append([]access.ProcessToken{tok(next)}, chain...))
		require.True(t, ok)
		return access.WithView(t.Context(), v)
	}
	job := []access.ProcessToken{tok(60), tok(50)}

	// What the job holds already, by a conversation it starts, was not
	// reported by that.
	require.NoError(t, store.MarkTree(t.Context(), db, store.TreeMark{Account: "_example_agent", Processes: []string{tok(60).Key()},
		Projects: []string{"example-fenced"}}, time.Now()))
	_, err := db.ExecContext(t.Context(), `CREATE TRIGGER no_marks BEFORE INSERT ON tree_marks BEGIN SELECT RAISE(ABORT, 'full'); END`)
	require.NoError(t, err)
	_, err = calls.Hold(from(job...), []string{"example-fenced"})
	require.Error(t, err)
	_, err = db.ExecContext(t.Context(), `DROP TRIGGER no_marks`)
	require.NoError(t, err)

	got, err := calls.Hold(from(job...), []string{"example-fenced", "example-other"})
	require.NoError(t, err)
	require.Equal(t, []string{"example-fenced", "example-other"}, got)
	for range 3 {
		got, err = calls.Hold(from(job...), []string{"example-fenced"})
		require.NoError(t, err)
		require.Empty(t, got)
		again, err := hooks.Read(from(job...), "example-fenced", Conversation{})
		require.NoError(t, err)
		require.False(t, again, "the other edge knows")
	}
	alone, err := hooks.Read(from(), "example-fenced", Conversation{})
	require.NoError(t, err)
	require.True(t, alone, "a process under nothing is a job of its own")
	anchored, err := hooks.Read(from(tok(20), tok(60)), "example-fenced", Conversation{})
	require.NoError(t, err)
	require.False(t, anchored)

	// A memory that is full starts over: reported again, never dropped.
	for i := range jobsMaxKeys {
		jobs.first("_example_agent", strconv.Itoa(i), "example-fenced")
	}
	again, err := hooks.Read(from(job...), "example-fenced", Conversation{})
	require.NoError(t, err)
	require.True(t, again)
}
