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

// The waits against the daemon's own MCP surface with the message board on: a
// sender and a recipient session in one project, and a task to wait on.

const (
	bwdSender    = "01KBWD0000000000000000SND1"
	bwdRecipient = "01KBWD0000000000000000RCP1"
	bwdTask      = "01KBWD0000000000000000TSK1"
)

// bwdDaemon serves the MCP surface with feats and returns its database and a
// client config aimed at it.
func bwdDaemon(t *testing.T, feats config.Features) (*sql.DB, config.Config) {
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
		DB: db, Files: mgr, Events: events.NewRecorder(db), APIKey: "k", LocalHost: config.Hostname(), Features: feats,
		Retrieve: retrieve.New(db, nil, config.Budgets{MaxBriefingTokens: 1500, RecallBudgetTokens: 1000}, nil),
	})
	mux := http.NewServeMux()
	mux.Handle("/api/mcp", twdCounted(db, srv.Handler()))
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	_, err = store.EnsureProject(ctx, db, "example-ops", "example-ops")
	require.NoError(t, err)
	now := time.Now().UTC()
	for id, name := range map[string]string{bwdSender: "sess/sender", bwdRecipient: "sess/recipient"} {
		require.NoError(t, store.CreateSession(ctx, db, core.Session{ID: id, Name: name, ProjectSlug: "example-ops",
			Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	}
	require.NoError(t, store.CreateTask(ctx, db, core.Task{ID: bwdTask, ProjectSlug: "example-ops",
		Title: "the work", Status: core.TaskOpen, CreatedAt: now, UpdatedAt: now}))

	cfg := config.Defaults()
	cfg.Addr = strings.TrimPrefix(ts.URL, "http://")
	cfg.MCP.APIKey = "k"
	return db, cfg
}

// bwdRun runs a seam command against cfg in the background and returns a
// channel that yields its exit code, stdout and stderr.
func bwdRun(cfg config.Config, args ...string) <-chan [3]string {
	done := make(chan [3]string, 1)
	var out, errb bytes.Buffer
	e := &env{stdin: strings.NewReader(""), stdout: &out, stderr: &errb,
		dial: func(ctx context.Context) (*mcpclient.Client, config.Config, error) { return dialWith(ctx, cfg) }}
	go func() {
		code := dispatch(context.Background(), e, args)
		done <- [3]string{strconv.Itoa(code), out.String(), errb.String()}
	}()
	return done
}

// bwdPost writes a message from the sender to the recipient.
func bwdPost(t *testing.T, db *sql.DB, text string) {
	t.Helper()
	_, err := store.PostBoardMessage(context.Background(), db, store.BoardMessage{CreatedAt: time.Now().UTC(),
		Sender: store.BoardSender{Session: bwdSender, Project: "example-ops"}, ToKind: store.BoardToSession,
		ToSession: bwdRecipient, Type: store.BoardText, Body: text})
	require.NoError(t, err)
}

// seam board wait polls until a message waits for its session, then exits 0
// naming how many -- and leaves them waiting for the agent's next call.
func TestBoardWait_WakesOnMessage(t *testing.T) {
	twFastPolls(t)
	db, cfg := bwdDaemon(t, config.Features{MessageBoard: true})
	done := bwdRun(cfg, "board", "wait", "--session", "sess/recipient", "--interval", "5ms", "--timeout", "1m")

	require.Eventually(t, func() bool { return twdToolCalls(t, db, "board_read") >= 2 }, 30*time.Second, 5*time.Millisecond)
	select {
	case r := <-done:
		t.Fatalf("woke with nothing waiting: %v", r)
	default:
	}
	bwdPost(t, db, "the build is green")
	r := <-done
	require.Equal(t, "0", r[0], r[2])
	require.True(t, strings.HasPrefix(r[1], "seam board wait: 1 message waiting; "), r[1])
	require.NotContains(t, r[1]+r[2], "the build is green", "the wait names no message")
	n, err := store.PendingBoardCount(context.Background(), db, bwdRecipient)
	require.NoError(t, err)
	require.Equal(t, 1, n, "the wait takes nothing")
}

// seam task wait's notice wake takes a board message for a notice.
func TestTaskWait_NoticeWakesOnMessage(t *testing.T) {
	twFastPolls(t)
	db, cfg := bwdDaemon(t, config.Features{MessageBoard: true})
	done := bwdRun(cfg, "task", "wait", bwdTask, "--until", "notice", "--session", "sess/recipient",
		"--interval", "5ms", "--timeout", "1m")
	require.Eventually(t, func() bool { return twdToolCalls(t, db, "tasks_list") >= 2 }, 30*time.Second, 5*time.Millisecond)
	bwdPost(t, db, "pause")
	r := <-done
	require.Equal(t, "0", r[0], r[2])
	require.True(t, strings.HasPrefix(r[1], "seam task wait: task "+bwdTask+": notice; status open; "), r[1])
}

// Off on the server, the wait says so and ends at once; with nothing ever
// waiting it times out with 124.
func TestBoardWait_OffAndTimeout(t *testing.T) {
	twFastPolls(t)
	_, off := bwdDaemon(t, config.Features{})
	r := <-bwdRun(off, "board", "wait", "--session", "sess/recipient", "--interval", "5ms")
	require.Equal(t, "1", r[0])
	require.Contains(t, r[2], "does not offer the message board")

	_, on := bwdDaemon(t, config.Features{MessageBoard: true})
	r = <-bwdRun(on, "board", "wait", "--session", "sess/recipient", "--interval", "5ms", "--timeout", "200ms")
	require.Equal(t, "124", r[0], r[2])
	require.True(t, strings.HasPrefix(r[1], "seam board wait: timeout; "), r[1])
}

// A session the daemon does not know for the caller's own: it says that it
// leaves the count out, and the wait ends at once with the reason instead of
// polling for a count that never comes. A daemon that does not say so, an
// older one, is waited on as before.
func TestBoardWait_WithheldEndsAtOnce(t *testing.T) {
	twFastPolls(t)
	for name, tc := range map[string]struct {
		meta   map[string]any
		code   int
		stderr string
	}{
		"withheld": {map[string]any{seamCLIMetaKey: true, noticesWithheldMetaKey: true}, 1,
			"seam board wait would never wake for what waits for session cc/other"},
		"an older daemon": {map[string]any{seamCLIMetaKey: true}, 124, "timed out"},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newDaemonFixture(t, map[string]toolFunc{"board_read": func(map[string]any) toolReply {
				return toolReply{text: `{"messages":[]}`, meta: tc.meta}
			}}, nil, "")
			stdout, stderr, code := fx.run(t, "board", "wait", "--session", "cc/other", "--interval", "1ms", "--timeout", "200ms")
			require.Equal(t, tc.code, code, stderr)
			require.Contains(t, stderr, tc.stderr)
			if tc.code == 1 {
				require.Empty(t, stdout)
				require.Equal(t, 1, fx.callCount(), "one ask is enough")
				require.Contains(t, stderr, "session_start")
				require.Contains(t, stderr, "board_read")
			} else {
				require.Greater(t, fx.callCount(), 1)
			}
		})
	}
}
