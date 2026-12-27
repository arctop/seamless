package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	seamlessmcp "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// seam task wait against the daemon's own MCP surface over a fresh database,
// from an unbound connection with the bearer key: the real tasks_list and
// tasks_ready answers, fences included.

const (
	twdOpen   = "example-open"
	twdVault  = "example-vault" // confidential: an unbound connection reads none of it
	twdOuter  = "01KTWD0000000000000000OUT1"
	twdFenced = "01KTWD0000000000000000VLT1"
)

// twdDaemon serves the MCP surface at /api/mcp and returns its database and
// a client config aimed at it, with the open project's task waiting on the
// confidential project's.
func twdDaemon(t *testing.T) (*sql.DB, config.Config) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	srv := seamlessmcp.New(seamlessmcp.Config{
		DB: db, Files: mgr, Events: events.NewRecorder(db), APIKey: "k", LocalHost: config.Hostname(),
		Retrieve: retrieve.New(db, nil, config.Budgets{MaxBriefingTokens: 1500, RecallBudgetTokens: 1000}, nil),
	})
	mux := http.NewServeMux()
	mux.Handle("/api/mcp", twdCounted(db, srv.Handler()))
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	for _, slug := range []string{twdOpen, twdVault} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	require.NoError(t, store.SetProjectIsolation(ctx, db, twdVault, core.IsolationConfidential))
	now := time.Now().UTC()
	for _, task := range []core.Task{
		{ID: twdFenced, ProjectSlug: twdVault, Title: "vault blocker: rotate the signing key", Status: core.TaskOpen},
		{ID: twdOuter, ProjectSlug: twdOpen, Title: "ship once the key rotates", Status: core.TaskOpen,
			Body: "the release notes", DependsOn: []string{twdFenced}},
	} {
		task.CreatedAt, task.UpdatedAt = now, now
		require.NoError(t, store.CreateTask(ctx, db, task))
	}

	cfg := config.Defaults()
	cfg.Addr = strings.TrimPrefix(ts.URL, "http://")
	cfg.MCP.APIKey = "k"
	return db, cfg
}

// twdWait runs seam task wait against cfg in the background and returns a
// channel that yields its exit code, stdout and stderr.
func twdWait(cfg config.Config, args ...string) <-chan [3]string {
	done := make(chan [3]string, 1)
	var out, errb bytes.Buffer
	e := &env{stdin: strings.NewReader(""), stdout: &out, stderr: &errb,
		dial: func(ctx context.Context) (*mcpclient.Client, config.Config, error) { return dialWith(ctx, cfg) }}
	go func() {
		code := dispatch(context.Background(), e, append([]string{"task", "wait"}, args...))
		done <- [3]string{strconv.Itoa(code), out.String(), errb.String()}
	}()
	return done
}

// twdAnswered counts the tool calls a test's daemon has answered, by its
// database and the tool: the event log counts a wait's repeats instead of
// logging each (internal/mcp's repeats.go).
var twdAnswered sync.Map // twdCall -> *atomic.Int64

type twdCall struct {
	db   *sql.DB
	tool string
}

// twdRows, after a tool's name, counts its calls that asked for tasks without
// their bodies.
const twdRows = " rows"

func twdCount(db *sql.DB, name string) {
	n, _ := twdAnswered.LoadOrStore(twdCall{db, name}, new(atomic.Int64))
	n.(*atomic.Int64).Add(1)
}

// twdCounted serves h and counts the tool calls it answers for db.
func twdCounted(db *sql.DB, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		h.ServeHTTP(w, r)
		var call struct {
			Method string `json:"method"`
			Params struct {
				Name string         `json:"name"`
				Meta map[string]any `json:"_meta"`
			} `json:"params"`
		}
		if json.Unmarshal(body, &call) == nil && call.Method == "tools/call" {
			name := call.Params.Name
			if call.Params.Meta[taskRowsMetaKey] == true {
				twdCount(db, name+twdRows)
			}
			twdCount(db, name)
		}
	})
}

// twdToolCalls is how many calls of tool the daemon has answered.
func twdToolCalls(t *testing.T, db *sql.DB, tool string) int {
	t.Helper()
	n, ok := twdAnswered.Load(twdCall{db, tool})
	if !ok {
		return 0
	}
	return int(n.(*atomic.Int64).Load())
}

// A task outside the fence that waits on a fenced one becomes ready when the
// fenced one closes, and the wait wakes then: tasks_list withholds the
// blocker's id (a count), tasks_ready lists the task once it may be worked,
// and nothing the wait prints names the fenced task or its words.
func TestTaskWait_ReadyAcrossAFenceAgainstTheDaemon(t *testing.T) {
	twFastPolls(t)
	db, cfg := twdDaemon(t)
	done := twdWait(cfg, twdOuter, "--until", "ready", "--interval", "5ms", "--timeout", "1m")

	// It asks the queue while the fenced blocker is open...
	require.Eventually(t, func() bool { return twdToolCalls(t, db, "tasks_ready") >= 2 }, 30*time.Second, 5*time.Millisecond)
	select {
	case r := <-done:
		t.Fatalf("woke while its blocker was open: %v", r)
	default:
	}
	// ...and wakes once it closes.
	closed := core.TaskDone
	_, err := store.UpdateTask(context.Background(), db, twdFenced, store.TaskPatch{Status: &closed}, "", time.Now().UTC())
	require.NoError(t, err)
	r := <-done
	require.Equal(t, "0", r[0], r[2])
	require.True(t, strings.HasPrefix(r[1], "seam task wait: task "+twdOuter+": ready; status open; "), r[1])
	for _, s := range []string{twdFenced, "vault", "rotate", "ship once", "release notes"} {
		require.NotContains(t, r[1]+r[2], s)
	}
}

// The fence applies as it does to seam task list --id: a task this
// connection may not read is refused by the first call, once.
func TestTaskWait_AFencedTaskIsRefusedOnceAgainstTheDaemon(t *testing.T) {
	db, cfg := twdDaemon(t)
	r := <-twdWait(cfg, twdFenced)
	require.Equal(t, "1", r[0])
	require.Empty(t, r[1])
	require.NotContains(t, r[2], "rotate the signing key")
	require.Equal(t, 1, twdToolCalls(t, db, "tasks_list"), "asked once")
}

// A notice waiting for the session a wait acts as wakes it: the daemon counts
// the notices in each answer's _meta and the wait takes none of them, so the
// agent's next tool call still carries it. A wait that names no session is
// woken by no one's notice, never the sole live session's.
func TestTaskWait_ANoticeWakesItsSessionAgainstTheDaemon(t *testing.T) {
	twFastPolls(t)
	ctx := context.Background()
	db, cfg := twdDaemon(t)
	now := time.Now().UTC()
	// An ambient session, the sole live one: the one an unbound call's ambient
	// fallback would credit, which the count must never read.
	sess := core.Session{ID: "01KTWD00000000000000SESS02", Name: "cc/example-waiter", ProjectSlug: twdOpen,
		Status: core.SessionActive, Ambient: true, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, store.CreateSession(ctx, db, sess))
	// A gate someone else cleared on a step the session holds.
	require.NoError(t, store.RecordClaimNotice(ctx, db, store.ClaimNotice{SessionID: sess.ID, Kind: store.ClaimResourceTask,
		ResourceID: "01KTWD0000000000000GATE01", Project: twdOpen, Reason: store.ClaimGateCleared, LostAt: now}))

	r := <-twdWait(cfg, twdOuter, "--interval", "5ms", "--timeout", "300ms")
	require.Equal(t, strconv.Itoa(twExitTimeout), r[0], "an unnamed session is woken by no notice: %s", r[2])

	r = <-twdWait(cfg, twdOuter, "--session", sess.Name, "--interval", "5ms", "--timeout", "1m")
	require.Equal(t, "0", r[0], r[2])
	// The wait runs on the real clock against a real daemon, so its elapsed
	// seconds are whatever the machine took: 2s under make check's race load.
	require.Regexp(t, `^`+regexp.QuoteMeta("seam task wait: task "+twdOuter+": notice; status open; ")+`\d+s\n$`, r[1])
	require.NotContains(t, r[1]+r[2], "01KTWD0000000000000GATE01", "the wake names no notice")
	pending, err := store.PendingClaimNoticeCount(ctx, db, sess.ID)
	require.NoError(t, err)
	require.Equal(t, 1, pending, "the wait took nothing: the agent's next tool call carries the notice")
}

// Each state is read from the row the daemon answers: a claim, its lapse, a
// release and the close, through the store as the agents' own calls make them.
func TestTaskWait_StatesAgainstTheDaemon(t *testing.T) {
	twFastPolls(t)
	ctx := context.Background()
	db, cfg := twdDaemon(t)
	id := "01KTWD0000000000000000STP1"
	now := time.Now().UTC()
	require.NoError(t, store.CreateTask(ctx, db, core.Task{ID: id, ProjectSlug: twdOpen, Title: "a step",
		Status: core.TaskOpen, CreatedAt: now, UpdatedAt: now}))
	sess := core.Session{ID: "01KTWD00000000000000SESS01", Name: "cc/example-holder", ProjectSlug: twdOpen,
		Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, store.CreateSession(ctx, db, sess))

	// wait starts a wait for want and returns once its baseline read is in,
	// so the change the test makes next is one the wait sees happen.
	wait := func(want string) <-chan [3]string {
		before := twdToolCalls(t, db, "tasks_list")
		ch := twdWait(cfg, id, "--interval", "5ms", "--timeout", "1m", "--until", want)
		require.Eventually(t, func() bool { return twdToolCalls(t, db, "tasks_list") > before }, 30*time.Second, time.Millisecond)
		return ch
	}
	settle := func(ch <-chan [3]string, wake string) {
		t.Helper()
		r := <-ch
		require.Equal(t, "0", r[0], r[2])
		require.Contains(t, r[1], ": "+wake+"; ", r[1])
	}

	ch := wait("claimed")
	_, err := store.ClaimTask(ctx, db, id, sess.ID, time.Hour, time.Now().UTC())
	require.NoError(t, err)
	settle(ch, "claimed")

	ch = wait("released")
	_, err = store.ReleaseTask(ctx, db, id, sess.ID, time.Now().UTC())
	require.NoError(t, err)
	settle(ch, "released")

	_, err = store.ClaimTask(ctx, db, id, sess.ID, 50*time.Millisecond, time.Now().UTC())
	require.NoError(t, err)
	settle(wait("lapsed"), "lapsed")

	ch = wait("done")
	finished := core.TaskDone
	_, err = store.UpdateTask(ctx, db, id, store.TaskPatch{Status: &finished}, sess.ID, time.Now().UTC())
	require.NoError(t, err)
	settle(ch, "done")
}

// A wait reads where its task stands and a listing prints titles: neither asks
// for a body, which can be the largest thing the daemon keeps. --json prints
// the tool's own answer, so it asks for all of it.
func TestTaskCommands_AskForNoBodyTheyDoNotPrint(t *testing.T) {
	db, cfg := twdDaemon(t)
	now := time.Now().UTC()
	require.NoError(t, store.CreateTask(context.Background(), db, core.Task{ID: "01KTWD0000000000000000DNE1", ProjectSlug: twdOpen,
		Title: "a done step", Status: core.TaskDone, CreatedAt: now, UpdatedAt: now}))
	for _, c := range []struct {
		tool string
		rows int
		args []string
	}{
		{"tasks_list", 1, []string{"task", "list", "--project", twdOpen}},
		{"tasks_list", 1, []string{"task", "wait", "01KTWD0000000000000000DNE1", "--timeout", "1m"}},
		{"tasks_ready", 1, []string{"ready", "--project", twdOpen}},
		{"tasks_list", 0, []string{"task", "list", "--project", twdOpen, "--json"}},
		{"tasks_ready", 0, []string{"ready", "--project", twdOpen, "--json"}},
	} {
		calls, rows := twdToolCalls(t, db, c.tool), twdToolCalls(t, db, c.tool+twdRows)
		r := <-bwdRun(cfg, c.args...)
		require.Equal(t, "0", r[0], "%v: %s", c.args, r[2])
		require.Equal(t, calls+1, twdToolCalls(t, db, c.tool), "%v", c.args)
		require.Equal(t, rows+c.rows, twdToolCalls(t, db, c.tool+twdRows), "%v", c.args)
	}
}
