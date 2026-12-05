package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/hooks"
)

// pre-tool-use, the tool rules hook (the tool_rules feature): Claude Code runs
// it before every Bash call while the feature is on, and the call waits on it.
// Whatever the daemon does, the hook fails open fast -- nothing on stdout,
// exit 0, never 2 -- and a deny the daemon sends reaches Claude Code whole.
// On the real clock: the bounds are what an agent's command waits.

const preToolPayload = `{"session_id":"s","cwd":"/w","hook_event_name":"PreToolUse",` +
	`"tool_name":"Bash","tool_input":{"command":"make install"}}`

// A daemon that is down costs a Bash call one refused dial: no retry, and the
// hook is done well inside the 300ms the feature allows a down daemon.
func TestHookPreToolUse_DaemonDownFailsOpenAtOnce(t *testing.T) {
	t.Parallel()
	e, out, errb := hookEnvAt(deadAddr(t))
	e.stdin = strings.NewReader(preToolPayload)
	start := time.Now()
	code := dispatch(context.Background(), e, []string{"hook", "pre-tool-use"})
	took := time.Since(start)
	require.Equal(t, 0, code, "a hook fails open at 0, never 2")
	require.Empty(t, out.String())
	require.Contains(t, errb.String(), "seam hook: request not sent: ")
	require.NotContains(t, errb.String(), "attempts", "it dials once")
	require.Less(t, took, 300*time.Millisecond)
}

// A daemon that accepts and never answers holds the hook to its 1s deadline,
// and not a moment past the 3s Claude Code gives it.
func TestHookPreToolUse_GivesUpAtItsDeadline(t *testing.T) {
	t.Parallel()
	kill, err := hooks.CommandHookTimeouts(hooks.ClientClaudeCode)
	require.NoError(t, err)
	require.Equal(t, 3*time.Second, kill["pre-tool-use"])

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	e, out, errb := hookEnvAt(strings.TrimPrefix(srv.URL, "http://"))
	e.stdin = strings.NewReader(preToolPayload)

	start := time.Now()
	code := dispatch(context.Background(), e, []string{"hook", "pre-tool-use"})
	took := time.Since(start)
	require.Equal(t, 0, code)
	require.GreaterOrEqual(t, took, hookToolDeadline)
	require.Less(t, took, kill["pre-tool-use"]-hookDeadlineMargin)
	require.Empty(t, out.String())
	require.Contains(t, errb.String(), "seam hook: pre-tool-use gave up at its 1s deadline: ")
}

// The daemon's answer reaches stdout byte for byte -- a deny included -- and
// the payload reaches the daemon as Claude Code wrote it, at the tool rules
// endpoint, with no client parameter (Claude Code is the absent one).
func TestHookPreToolUse_RelaysTheAnswerWhole(t *testing.T) {
	const deny = `{"continue":true,"suppressOutput":true,"hookSpecificOutput":{"hookEventName":"PreToolUse",` +
		`"permissionDecision":"deny","permissionDecisionReason":"<seam-rule>x</seam-rule>"}}` + "\n"
	var path, body string
	var query map[string][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		path, body, query = r.URL.Path, string(b), r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, deny)
	}))
	t.Cleanup(srv.Close)
	e, out, errb := hookEnvAt(strings.TrimPrefix(srv.URL, "http://"))
	e.stdin = strings.NewReader(preToolPayload)

	require.Equal(t, 0, dispatch(context.Background(), e, []string{"hook", "pre-tool-use"}))
	require.Equal(t, deny, out.String())
	require.Empty(t, errb.String())
	require.Equal(t, "/api/hooks/pre-tool-use", path)
	require.Equal(t, preToolPayload, body)
	require.NotContains(t, query, "client")
}
