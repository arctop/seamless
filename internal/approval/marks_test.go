package approval

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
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
	require.Nil(t, unanchored)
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
	require.Len(t, got, 2)
	require.Equal(t, "example-fenced", got[0].Project)
	require.Equal(t, "example-other", got[1].Project)
	for range 3 {
		got, err = calls.Hold(from(job...), []string{"example-fenced"})
		require.NoError(t, err)
		require.Empty(t, got)
		again, err := hooks.Read(from(job...), "example-fenced", Conversation{})
		require.NoError(t, err)
		require.Nil(t, again, "the other edge knows")
	}
	alone, err := hooks.Read(from(), "example-fenced", Conversation{})
	require.NoError(t, err)
	require.NotNil(t, alone, "a process under nothing is a job of its own")
	both, err := hooks.ReadAll(from(), []string{"example-open", "example-other", "", "example-fenced", "example-other"}, Conversation{})
	require.NoError(t, err)
	require.Len(t, both, 2, "one for each fenced project the answer was drawn from")
	require.Equal(t, "example-other", both[0].Project)
	require.Equal(t, "example-fenced", both[1].Project)
	anchored, err := hooks.Read(from(tok(20), tok(60)), "example-fenced", Conversation{})
	require.NoError(t, err)
	require.Nil(t, anchored)

	// A memory that is full starts over: reported again, never dropped.
	for i := range jobsMaxKeys {
		jobs.first("_example_agent", strconv.Itoa(i), "example-fenced")
	}
	again, err := hooks.Read(from(job...), "example-fenced", Conversation{})
	require.NoError(t, err)
	require.NotNil(t, again)
}

// TestMarks_ALostReportIsMadeAgain: of a job's answers at one moment one is
// reported, and when its event could not be written, one of the next ones is:
// for that job and project alone, and also when the job's processes have ended
// meanwhile and the kernel names none of them.
func TestMarks_ALostReportIsMadeAgain(t *testing.T) {
	db, policy := marksFixture(t)
	var gone atomic.Bool
	m := Marks{DB: db, Jobs: &Jobs{}, Programs: func(tok access.ProcessToken) string {
		if gone.Load() {
			return ""
		}
		return map[int32]string{50: "tmux", 60: "make", 70: "make"}[tok.PID]
	}}
	tok := func(pid int32) access.ProcessToken {
		return access.ProcessToken{PID: pid, Version: uint64(pid) * 10, Boot: "boot-1"}
	}
	next := int32(1000)
	// reports are what eight calls of job at one moment have to record.
	reports := func(job int32, project string) (out []*Unanchored) {
		got := make([]*Unanchored, 8)
		errs := make([]error, len(got))
		var wg sync.WaitGroup
		for i := range got {
			next++
			v, ok := policy.PeerChainView(marksShaped, []access.ProcessToken{tok(next), tok(job), tok(50)})
			require.True(t, ok)
			ctx := access.WithView(t.Context(), v)
			wg.Go(func() { got[i], errs[i] = m.Read(ctx, project, Conversation{}) })
		}
		wg.Wait()
		for i, u := range got {
			require.NoError(t, errs[i])
			if u != nil {
				out = append(out, u)
			}
		}
		return out
	}
	first := reports(60, "example-fenced")
	require.Len(t, first, 1)
	require.Len(t, reports(60, "example-other"), 1)
	require.Len(t, reports(70, "example-fenced"), 1)
	require.Empty(t, reports(60, "example-fenced"))

	gone.Store(true)
	first[0].Lost()
	gone.Store(false)
	require.Empty(t, reports(60, "example-other"))
	require.Empty(t, reports(70, "example-fenced"))
	again := reports(60, "example-fenced")
	require.Len(t, again, 1)
	require.Equal(t, first[0].Event("mcp", "recall", "S1"), again[0].Event("mcp", "recall", "S1"))
	require.Equal(t, tok(60).AgentID(), again[0].Event("mcp", "recall", "S1").Payload["process"], "the process's own id, never the job's key")
	require.Empty(t, reports(60, "example-fenced"))

	// Without a memory every answer is reported, and there is nothing to
	// take back.
	m.Jobs = nil
	every := reports(60, "example-fenced")
	require.Len(t, every, 8)
	every[0].Lost()
}

// TestMarks_AgentHolds: an agent holds a project once its own process and all
// of the tree above it are marked, whatever the processes below it are; a tree
// with no agent in it, and a request with no tree, never do. It writes nothing.
func TestMarks_AgentHolds(t *testing.T) {
	db, policy := marksFixture(t)
	tok := func(pid int32) access.ProcessToken {
		return access.ProcessToken{PID: pid, Version: uint64(pid), Boot: "boot-1"}
	}
	hook, shell, inner, outer, terminal := tok(90), tok(80), tok(30), tok(20), tok(10)
	m := Marks{DB: db, Programs: func(t access.ProcessToken) string {
		return map[int32]string{90: "seam", 80: "bash", 30: "claude", 20: "claude", 10: "tmux"}[t.PID]
	}}
	as := func(uid uint32, chain ...access.ProcessToken) context.Context {
		v, ok := policy.PeerChainView(uid, chain)
		require.True(t, ok)
		return access.WithView(t.Context(), v)
	}
	mark := func(project string, procs ...access.ProcessToken) {
		keys := make([]string, len(procs))
		for i, p := range procs {
			keys[i] = p.Key()
		}
		require.NoError(t, store.MarkTree(t.Context(), db, store.TreeMark{Account: "_example_agent", Processes: keys,
			Projects: []string{project}}, time.Now()))
	}
	nested := as(marksShaped, hook, shell, inner, outer, terminal)
	alone := as(marksShaped, hook, shell, outer, terminal)

	require.False(t, m.AgentHolds(alone, "example-fenced"), "nothing is marked")
	mark("example-fenced", inner)
	require.False(t, m.AgentHolds(nested, "example-fenced"), "the agent above it does not hold the project")
	mark("example-fenced", outer)
	require.True(t, m.AgentHolds(nested, "example-fenced"), "neither the shell nor the hook is asked about")
	require.True(t, m.AgentHolds(alone, "example-fenced"))
	require.False(t, m.AgentHolds(alone, "example-other"), "another project")
	require.False(t, m.AgentHolds(alone, "example-fenced", "example-other"), "each of them is asked for")
	require.False(t, m.AgentHolds(alone, ""))
	require.False(t, m.AgentHolds(alone), "no project")

	mark("example-fenced", shell)
	require.False(t, m.AgentHolds(as(marksShaped, hook, shell, terminal), "example-fenced"), "no agent in the tree, whatever its shell holds")
	require.False(t, m.AgentHolds(as(marksShaped), "example-fenced"), "no tree")
	require.False(t, m.AgentHolds(as(marksBare, hook, outer), "example-fenced"), "an account nothing is recorded for")
	require.False(t, m.AgentHolds(t.Context(), "example-fenced"))
	ended, cancel := context.WithCancel(alone)
	cancel()
	require.False(t, m.AgentHolds(ended, "example-fenced"), "marks that could not be read")

	var n int
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM tree_marks`).Scan(&n))
	require.Equal(t, 3, n, "only the ones made here")
}

// TestMarks_AProjectThatCannotBeJudgedIsNotAnswered: a fence that cannot be
// read is an error, never a project passed over.
func TestMarks_AProjectThatCannotBeJudgedIsNotAnswered(t *testing.T) {
	db, policy := marksFixture(t)
	v, ok := policy.PeerChainView(marksShaped, []access.ProcessToken{{PID: 20, Version: 200, Boot: "boot-1"}})
	require.True(t, ok)
	m := Marks{DB: db, Jobs: &Jobs{}, Programs: func(access.ProcessToken) string { return "claude" }}
	_, err := db.ExecContext(t.Context(), `ALTER TABLE projects RENAME TO projects_away`)
	require.NoError(t, err)
	_, err = m.ReadAll(access.WithView(t.Context(), v), []string{"example-fenced"}, Conversation{})
	require.Error(t, err)
}
