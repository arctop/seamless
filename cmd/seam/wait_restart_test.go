package main

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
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

// A wait across a daemon restart that no poll lands in: the connection's
// session id is stateless, so the next poll is answered as usual, by a daemon
// that never saw the connection's initialize.

// wrdDaemon is bwdDaemon's daemon, message board on, behind a handler that
// the returned restart swaps for a fresh server over the same database. With
// old set, the daemon ignores the CLI's header, as one that predates it.
func wrdDaemon(t *testing.T, old bool) (*sql.DB, config.Config, func()) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	serve := func() http.Handler {
		h := seamlessmcp.New(seamlessmcp.Config{
			DB: db, Files: mgr, Events: events.NewRecorder(db), APIKey: "k", LocalHost: config.Hostname(),
			Features: config.Features{MessageBoard: true},
			Retrieve: retrieve.New(db, nil, config.Budgets{MaxBriefingTokens: 1500, RecallBudgetTokens: 1000}, nil),
		}).Handler()
		if !old {
			return h
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Del(seamlessmcp.ClientHeader)
			h.ServeHTTP(w, r)
		})
	}
	var cur atomic.Value
	cur.Store(serve())
	mux := http.NewServeMux()
	mux.Handle("/api/mcp", twdCounted(db, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur.Load().(http.Handler).ServeHTTP(w, r)
	})))
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	_, err = store.EnsureProject(ctx, db, "example-ops", "example-ops")
	require.NoError(t, err)
	now := time.Now().UTC()
	for id, name := range map[string]string{bwdSender: "sess/sender", bwdRecipient: "sess/recipient"} {
		require.NoError(t, store.CreateSession(ctx, db, core.Session{ID: id, Name: name, ProjectSlug: "example-ops",
			Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	}

	cfg := config.Defaults()
	cfg.Addr = strings.TrimPrefix(ts.URL, "http://")
	cfg.MCP.APIKey = "k"
	return db, cfg, func() { cur.Store(serve()) }
}

// wrdRun is bwdRun counting the wait's dials.
func wrdRun(cfg config.Config, dials *atomic.Int32, args ...string) <-chan [3]string {
	done := make(chan [3]string, 1)
	var out, errb bytes.Buffer
	e := &env{stdin: strings.NewReader(""), stdout: &out, stderr: &errb,
		dial: func(ctx context.Context) (*mcpclient.Client, config.Config, error) {
			dials.Add(1)
			return dialWith(ctx, cfg)
		}}
	go func() {
		code := dispatch(context.Background(), e, args)
		done <- [3]string{strconv.Itoa(code), out.String(), errb.String()}
	}()
	return done
}

// wrdPolled waits until the daemon has logged n more board_read calls than
// it had, with the wait still waiting.
func wrdPolled(t *testing.T, db *sql.DB, done <-chan [3]string, n int) {
	t.Helper()
	from := twdToolCalls(t, db, "board_read")
	require.Eventually(t, func() bool { return twdToolCalls(t, db, "board_read") >= from+n }, 30*time.Second, 5*time.Millisecond)
	select {
	case r := <-done:
		t.Fatalf("woke with nothing waiting: %v", r)
	default:
	}
}

// The restarted daemon still knows the wait for the CLI's, by the header on
// its every request: it counts for it, so a message wakes it, and hands it
// none of the session's notices, which the wait would spend unread. One
// connection serves the whole wait.
func TestBoardWait_HearsAcrossADaemonRestart(t *testing.T) {
	twFastPolls(t)
	ctx := context.Background()
	db, cfg, restart := wrdDaemon(t, false)
	var dials atomic.Int32
	done := wrdRun(cfg, &dials, "board", "wait", "--session", "sess/recipient", "--interval", "5ms", "--timeout", "1m")
	wrdPolled(t, db, done, 2)

	restart()
	// A gate someone else cleared on a step the recipient holds.
	require.NoError(t, store.RecordClaimNotice(ctx, db, store.ClaimNotice{SessionID: bwdRecipient, Kind: store.ClaimResourceTask,
		ResourceID: "01KWRD0000000000000GATE01", Project: "example-ops", Reason: store.ClaimGateCleared, LostAt: time.Now().UTC()}))
	wrdPolled(t, db, done, 3)
	pending, err := store.PendingClaimNoticeCount(ctx, db, bwdRecipient)
	require.NoError(t, err)
	require.Equal(t, 1, pending, "the wait was handed no notice: the agent's next call carries it")

	bwdPost(t, db, "the build is green")
	r := <-done
	require.Equal(t, "0", r[0], r[2])
	require.True(t, strings.HasPrefix(r[1], "seam board wait: 1 message waiting; "), r[1])
	require.Equal(t, int32(1), dials.Load(), "no poll needed a fresh dial")
}

// A restarted daemon too old to read the header knows the connection by no
// name and answers unmarked; the wait drops it, and the poll after dials
// afresh, whose initialize names the CLI again, so a message still wakes it.
func TestBoardWait_DialsAfreshWhenARestartedDaemonForgetsIt(t *testing.T) {
	twFastPolls(t)
	db, cfg, restart := wrdDaemon(t, true)
	var dials atomic.Int32
	done := wrdRun(cfg, &dials, "board", "wait", "--session", "sess/recipient", "--interval", "5ms", "--timeout", "1m")
	wrdPolled(t, db, done, 2)
	require.Equal(t, int32(1), dials.Load())

	restart()
	require.Eventually(t, func() bool { return dials.Load() >= 2 }, 30*time.Second, 5*time.Millisecond)
	wrdPolled(t, db, done, 2)
	require.Equal(t, int32(2), dials.Load(), "a marked answer keeps the fresh connection")

	bwdPost(t, db, "the build is green")
	r := <-done
	require.Equal(t, "0", r[0], r[2])
	require.True(t, strings.HasPrefix(r[1], "seam board wait: 1 message waiting; "), r[1])
}
