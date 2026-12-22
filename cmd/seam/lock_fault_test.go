//go:build !windows

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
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

// A lock wait across the daemon's faults: a 503, a connection that cannot be
// dialed, a tool error the daemon marks as its own. None is an answer, so none
// ends the wait, gives up its place, or lets the command run without its lock.

// lfRun is the run id each lock call carried in its _meta.
func lfRun(t *testing.T, c recordedCall) string {
	t.Helper()
	var p struct {
		Meta map[string]any `json:"_meta"`
	}
	require.NoError(t, json.Unmarshal(c.params, &p))
	return str(p.Meta[lockRunMetaKey])
}

// lfQueued is the gate held by another, this run second in its queue.
func lfQueued() string {
	return `{"lock":` + lrGateJSON(1, 3) + `,"acquired":false,"queued":true,"position":2}`
}

// A 503 at every step of a run, several in a row, is ridden out: the run asks
// again, never leaves the queue, says so once per outage, and runs its command
// once it holds the lock. Every acquire and the release name one run.
func TestLockRun_RidesOutA503AndKeepsItsPlace(t *testing.T) {
	lqFastRetry(t)
	fx := lrFixture(t, true, func(n int64) string {
		if n < 3 {
			return lfQueued()
		}
		return lrAcquired(n)
	})
	fx.fault = func(what string, n int) int {
		switch what {
		case "initialize", "locks_list", "locks_release":
			if n == 1 {
				return http.StatusServiceUnavailable
			}
		case "locks_acquire":
			if n >= 2 && n <= 5 {
				return http.StatusServiceUnavailable
			}
		}
		return 0
	}
	stdout, stderr, code := lrRun(t, fx, nil, "lock", "run", "--host-lock", "gate", "--timeout", "1m", "--", "echo", "ran")
	require.Equal(t, 0, code, stderr)
	require.Equal(t, "ran\n", stdout)
	require.Equal(t, 7, fx.askedFor("locks_acquire"), "queued, four faults, queued, held")
	require.Equal(t, 3, strings.Count(stderr, "seam lock run: seamlessd did not answer; asking again: "), "once an outage: %s", stderr)
	require.Equal(t, 3, strings.Count(stderr, "seam lock run: seamlessd answers again\n"), stderr)
	require.Equal(t, 1, strings.Count(stderr, "seam lock run: waiting for"), "one place throughout: %s", stderr)

	names := lrCallNames(fx)
	require.Equal(t, []string{"locks_release", "locks_release"}, names[len(names)-2:], "a release that met a fault is made again")
	require.NotContains(t, names[:len(names)-2], "locks_release", "the place is never given up")
	run := ""
	for _, c := range fx.lqCalls() {
		if c.name == "locks_list" {
			continue
		}
		if run == "" {
			run = lfRun(t, c)
			require.Len(t, run, 26, "a ULID")
		}
		require.Equal(t, run, lfRun(t, c), c.name)
	}
}

// A daemon that keeps failing ends the wait at --timeout: exit 75, what was
// wrong, and the command never runs -- whether the fault comes before the run
// has a place or after, and as a status or as a tool error the daemon marked.
func TestLockRun_AFaultThatLastsFailsClosedAtTheTimeout(t *testing.T) {
	lqFastRetry(t)
	marked := toolReply{text: "locks_acquire: the lock registry could not be read", isError: true,
		meta: map[string]any{retryableMetaKey: true}}
	for _, tc := range []struct {
		name  string
		fault func(what string, n int) int
		reply toolReply
		want  string
	}{
		{"no answer to the dial", func(string, int) int { return http.StatusBadGateway }, toolReply{},
			"timed out after 60ms waiting for the lock; the command did not run; seamlessd was not answering: "},
		{"no answer once queued", func(what string, n int) int {
			if what == "locks_acquire" && n > 1 {
				return http.StatusServiceUnavailable
			}
			return 0
		}, toolReply{text: lfQueued()}, "timed out after 60ms waiting for HOST example-host gate (number 2 in its queue): left the queue; " +
			"the command did not run; seamlessd was not answering: "},
		{"a fault the daemon marked", func(string, int) int { return 0 }, marked,
			"timed out after 60ms waiting for HOST example-host gate; the command did not run; seamlessd was not answering: " + marked.text},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newDaemonFixture(t, map[string]toolFunc{
				"locks_list":    fixedReply(`{"locks":[` + lrGateJSON(0, 0) + `],"caller_bound":true}`),
				"locks_acquire": func(map[string]any) toolReply { return tc.reply },
				"locks_release": fixedReply(`{"lock":` + lrGateJSON(0, 0) + `,"released":false,"left_queue":true}`),
			}, nil, "")
			fx.fault = tc.fault
			marker := filepath.Join(t.TempDir(), "ran")
			_, stderr, code := lrRun(t, fx, nil, "lock", "run", "--host-lock", "gate", "--timeout", "60ms", "--", "touch", marker)
			require.Equal(t, lrExitLock, code, stderr)
			require.Contains(t, stderr, "seam lock run: "+tc.want)
			require.NoFileExists(t, marker)
			if fx.askedFor("locks_acquire") > 0 {
				names := lrCallNames(fx)
				require.Equal(t, "locks_release", names[len(names)-1], "what an unanswered ask may have left is released")
			}
		})
	}
}

// A refusal is an answer: it ends the wait at once, whatever its wording.
func TestLockRun_ARefusalIsNoFault(t *testing.T) {
	lqFastRetry(t)
	fx := newDaemonFixture(t, map[string]toolFunc{
		"locks_list": fixedReply(`{"locks":[` + lrGateJSON(0, 0) + `],"caller_bound":true}`),
		"locks_acquire": func(map[string]any) toolReply {
			return toolReply{text: "locks_acquire: lock declared but not approved", isError: true}
		},
		"locks_release": func(map[string]any) toolReply { return toolReply{text: "locks_release: not held", isError: true} },
	}, nil, "")
	_, stderr, code := lrRun(t, fx, nil, "lock", "run", "--host-lock", "gate", "--", "true")
	require.Equal(t, lrExitLock, code)
	require.Equal(t, "seam lock run: locks_acquire: lock declared but not approved\n", stderr)
	require.Equal(t, []string{"locks_list", "locks_acquire", "locks_release"}, lrCallNames(fx))
}

// No daemon at all: the run dials until lrDialBudget is spent, then fails, long
// before its --timeout. One that comes up meanwhile is used.
func TestLockRun_DialsADaemonThatIsNotThere(t *testing.T) {
	lqFastRetry(t)
	prev := lrDialBudget
	t.Cleanup(func() { lrDialBudget = prev })
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}

	lrDialBudget = 20 * time.Millisecond
	e, _, errb := stubEnv()
	e.dial = func(context.Context) (*mcpclient.Client, config.Config, error) { return nil, config.Config{}, refused }
	code := dispatch(context.Background(), e, []string{"lock", "run", "--host-lock", "gate", "--timeout", "1h", "--", "true"})
	require.Equal(t, lrExitLock, code)
	require.Contains(t, errb.String(), "seam lock run: dial tcp: connection refused\n")

	lrDialBudget = time.Minute
	fx := lrFixture(t, true, lrAcquired)
	e, _, errb = fx.env()
	real, dials := e.dial, 0
	e.dial = func(ctx context.Context) (*mcpclient.Client, config.Config, error) {
		if dials++; dials < 4 {
			return nil, config.Config{}, refused
		}
		return real(ctx)
	}
	require.Equal(t, 0, dispatch(context.Background(), e, []string{"lock", "run", "--host-lock", "gate", "--", "true"}), errb.String())
	require.Equal(t, 4, dials)
}

// seam lock acquire --wait rides a fault out the same way, and says at its
// timeout that the daemon was not answering.
func TestLockWait_RidesOutA503(t *testing.T) {
	lqFastRetry(t)
	var n atomic.Int64
	fx := newDaemonFixture(t, map[string]toolFunc{
		"locks_acquire": func(map[string]any) toolReply {
			if n.Add(1) == 1 {
				return toolReply{text: lqQueuedJSON(2, 2)}
			}
			return toolReply{text: `{"lock":` + lkLockJSON + `,"acquired":true,"heartbeat":false,"reclaimed":false}`}
		},
		"locks_release": fixedReply(`{"lock":` + lkLockJSON + `,"released":false,"left_queue":true}`),
	}, nil, "")
	fx.fault = func(what string, n int) int {
		if what == "locks_acquire" && (n == 2 || n == 3) {
			return http.StatusServiceUnavailable
		}
		return 0
	}
	argv := []string{"lock", "acquire", "--id", "01KLOCKLOCKLOCKLOCKLOCKLOC", "--wait", "--session", "cc/example-agent"}
	stdout, stderr, code := fx.run(t, argv...)
	require.Equal(t, 0, code, stderr)
	require.Equal(t, "acquired LOCK app main until 2026-11-15T18:15:00Z\n", stdout)
	require.Contains(t, stderr, "seam lock acquire: seamlessd did not answer; asking again: ")
	for _, c := range fx.lqCalls() {
		require.Equal(t, "locks_acquire", c.name, "the place is never given up")
		require.Empty(t, lfRun(t, c), "the session's own hold is no run's")
	}

	fx.fault = func(what string, _ int) int {
		if what == "locks_acquire" {
			return http.StatusServiceUnavailable
		}
		return 0
	}
	_, stderr, code = fx.run(t, append(argv, "--timeout", "40ms")...)
	require.Equal(t, 1, code)
	require.Contains(t, stderr, "timed out after 40ms waiting for the lock; seamlessd was not answering: ")
}

// lfDaemon is a real lock daemon over a fresh database, behind a handler that
// answers 503 while down is set, with a one-slot host lock declared and two
// sessions. It returns an env maker for a seam that dials it.
func lfDaemon(t *testing.T) (db *sql.DB, lock core.RepoLock, down *atomic.Bool, mk func() *env) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	h := seamlessmcp.New(seamlessmcp.Config{
		DB: db, Files: mgr, Events: events.NewRecorder(db), APIKey: "k", LocalHost: config.Hostname(),
		Features: config.Features{RepoLocks: true},
		Retrieve: retrieve.New(db, nil, config.Budgets{MaxBriefingTokens: 1500, RecallBudgetTokens: 1000}, nil),
	}).Handler()
	down = new(atomic.Bool)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/mcp", func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "service unavailable: the project list could not be read; ask again", http.StatusServiceUnavailable)
			return
		}
		h.ServeHTTP(w, r)
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	_, err = store.EnsureProject(ctx, db, "example-ops", "example-ops")
	require.NoError(t, err)
	now := time.Now().UTC()
	for _, name := range []string{"sess/one", "sess/two"} {
		id, err := core.NewID()
		require.NoError(t, err)
		require.NoError(t, store.CreateSession(ctx, db, core.Session{ID: id, Name: name, ProjectSlug: "example-ops",
			Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	}
	declared, err := store.DeclareHostLock(ctx, db, store.HostLockDeclaration{Name: "gate", Host: config.Hostname(),
		State: core.RepoLockActive}, now)
	require.NoError(t, err)
	cfg := config.Defaults()
	cfg.Addr = strings.TrimPrefix(ts.URL, "http://")
	cfg.MCP.APIKey = "k"
	return db, declared.Lock, down, func() *env {
		e, _, _ := stubEnv()
		e.getenv = func(string) string { return "" }
		e.loadConfig = func() (config.Config, error) { return cfg, nil }
		e.dial = func(ctx context.Context) (*mcpclient.Client, config.Config, error) { return dialWith(ctx, cfg) }
		return e
	}
}

// lfGatedScript fails when another runs beside it (the folder busy is there
// already), notes its name $2 in the file order, and ends once the file $3
// exists. Its wait has an end of its own, about two minutes, for a test binary
// killed before its cleanups ran.
const lfGatedScript = `echo $$ > "$1/$2.pid"
mkdir "$1/busy" || exit 9
echo "$2" >> "$1/order"
n=0
until [ -e "$3" ]; do
	n=$((n + 1))
	[ "$n" -le 2400 ] && [ -d "$1" ] && sleep 0.05 || exit 8
done
rmdir "$1/busy"`

// lfRunGated starts a run of session under the gate, whose command is
// lfGatedScript in dir, and returns its exit status. The run and its command
// end with the test, passed or failed.
func lfRunGated(t *testing.T, e *env, session, dir, name, goFile string) <-chan int {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done, ended := make(chan int, 1), make(chan struct{})
	argv := []string{"lock", "run", "--host-lock", "gate", "--session", session, "--timeout", "1m", "--",
		"sh", "-c", lfGatedScript, "sh", dir, name, filepath.Join(dir, goFile)}
	go func() {
		defer close(ended)
		done <- dispatch(ctx, e, argv)
	}()
	t.Cleanup(func() {
		cancel() // ends a run still waiting for the lock; one that has it waits for its command
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		limit := time.NewTimer(30 * time.Second)
		defer limit.Stop()
		for {
			select {
			case <-ended:
				return
			case <-limit.C:
				t.Errorf("the run of %s did not end with the test", name)
				return
			case <-tick.C:
				lfKillGroup(filepath.Join(dir, name+".pid"))
			}
		}
	})
	return done
}

// lfKillGroup kills the process group whose leader wrote its pid to file, if it
// has: a run's command leads a group of its own (lrOwnGroup).
func lfKillGroup(file string) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return // not started
	}
	if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && pid > 1 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

// lfState waits until the lock has holds live holds and waiting places, and
// returns it.
func lfState(t *testing.T, db *sql.DB, id string, holds, waiting int) core.RepoLock {
	t.Helper()
	var l core.RepoLock
	require.Eventually(t, func() bool {
		cur, ok, err := store.RepoLockByID(context.Background(), db, id)
		l = cur
		return err == nil && ok && len(cur.LiveHolds(time.Now())) == holds && len(cur.Waiters) == waiting
	}, 30*time.Second, 5*time.Millisecond, "%d holds and %d waiting", holds, waiting)
	return l
}

func lfTouch(t *testing.T, dir, name string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
}

// Two runs one session starts side by side run one after the other in a
// one-slot lock.
func TestLockRun_TwoRunsOfOneSessionTakeTurns(t *testing.T) {
	lqFastRetry(t)
	db, lock, _, mk := lfDaemon(t)
	dir := t.TempDir()
	first := lfRunGated(t, mk(), "sess/one", dir, "first", "go")
	lfState(t, db, lock.ID, 1, 0)
	second := lfRunGated(t, mk(), "sess/one", dir, "second", "go")
	l := lfState(t, db, lock.ID, 1, 1)
	require.Equal(t, l.Holds[0].Session, l.Waiters[0].Session)
	require.NotEqual(t, l.Holds[0].Run, l.Waiters[0].Run)
	lfTouch(t, dir, "go")
	require.Equal(t, 0, <-first, "9: the other ran beside it")
	require.Equal(t, 0, <-second, "9: the other ran beside it")
	order, err := os.ReadFile(filepath.Join(dir, "order"))
	require.NoError(t, err)
	require.Equal(t, "first\nsecond\n", string(order))
	lfState(t, db, lock.ID, 0, 0)
}

// A waiter keeps its place across a daemon that answers 503 for a while: the
// session behind it does not overtake it, and nothing runs meanwhile.
func TestLockRun_KeepsItsOrderAcrossAnOutage(t *testing.T) {
	lqFastRetry(t)
	db, lock, down, mk := lfDaemon(t)
	dir := t.TempDir()
	holder := lfRunGated(t, mk(), "sess/one", dir, "holder", "go-holder")
	lfState(t, db, lock.ID, 1, 0)
	first := lfRunGated(t, mk(), "sess/two", dir, "first", "go")
	lfState(t, db, lock.ID, 1, 1)
	second := lfRunGated(t, mk(), "sess/one", dir, "second", "go")
	before := lfState(t, db, lock.ID, 1, 2).Waiters

	down.Store(true)
	lfTouch(t, dir, "go-holder") // the holder's command ends into the outage
	time.AfterFunc(300*time.Millisecond, func() { down.Store(false) })
	require.Equal(t, 0, <-holder, "its release is made again until the daemon answers")
	lfTouch(t, dir, "go")
	require.Equal(t, 0, <-first)
	require.Equal(t, 0, <-second)
	order, err := os.ReadFile(filepath.Join(dir, "order"))
	require.NoError(t, err)
	require.Equal(t, "holder\nfirst\nsecond\n", string(order), "queued as %v", before)
}
