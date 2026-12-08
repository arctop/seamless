package main

import (
	"bytes"
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// seam task append on an approved task, against the daemon's own MCP surface
// (plan family-fences-board-warrants, FF5's F4): a line from a seam command
// that names no session returns the task to proposed -- the owner's account
// runs ordinary agents, and no session says nothing about who wrote it -- and
// a line from a session homed in the task's project keeps the approval.

const taaTask = "01KTAA0000000000000000APP1"

func taaAppend(t *testing.T, cfg config.Config, args ...string) {
	t.Helper()
	var out, errb bytes.Buffer
	e := &env{stdin: strings.NewReader(""), stdout: &out, stderr: &errb,
		dial: func(ctx context.Context) (*mcpclient.Client, config.Config, error) { return dialWith(ctx, cfg) }}
	code := dispatch(context.Background(), e, append([]string{"task", "append", taaTask}, args...))
	require.Equal(t, 0, code, errb.String())
	require.Contains(t, out.String(), "line added to the body")
}

func taaApprove(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := context.Background()
	previews, err := store.PreviewTaskApprovals(ctx, db, []string{taaTask})
	require.NoError(t, err)
	_, err = store.ApproveTasks(store.AsOwnerConsole(ctx), db, []string{taaTask},
		store.TaskApprovalDecision{Hashes: map[string]string{taaTask: previews[0].Hash}}, time.Now())
	require.NoError(t, err)
}

func taaState(t *testing.T, db *sql.DB) core.TaskApprovalState {
	t.Helper()
	got, err := store.TaskByID(context.Background(), db, taaTask)
	require.NoError(t, err)
	return got.Approval.State
}

func TestTaskAppend_ApprovalAgainstTheDaemon(t *testing.T) {
	ctx := context.Background()
	db, cfg := twdDaemon(t)
	now := time.Now().UTC()
	require.NoError(t, store.CreateTask(ctx, db, core.Task{ID: taaTask, ProjectSlug: twdOpen, Title: "tidy the changelog",
		Status: core.TaskOpen, Approval: core.TaskApproval{State: core.TaskApprovalProposed}, CreatedAt: now, UpdatedAt: now}))
	taaApprove(t, db)

	taaAppend(t, cfg, "a line from a command with no session")
	require.Equal(t, core.TaskApprovalProposed, taaState(t, db), "no session demotes")

	taaApprove(t, db)
	sess := core.Session{ID: "01KTAA00000000000000SESS01", Name: "cc/example-home", ProjectSlug: twdOpen,
		Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, store.CreateSession(ctx, db, sess))
	taaAppend(t, cfg, "--session", sess.Name, "a line from a session homed here")
	require.Equal(t, core.TaskApprovalApproved, taaState(t, db), "a session homed in the project keeps it")
}
