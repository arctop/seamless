package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/harvest"
)

// nudgeEdit is a Claude Code Write outside the plans folder, as PostToolUse
// sends it: the plan pre-filter drops it.
const nudgeEdit = `{"session_id":"5f0e7a2c-0b1d-4c55-9a43-2f1e8a7b6c01","transcript_path":"/t/5f0e.jsonl",` +
	`"cwd":"/w","hook_event_name":"PostToolUse","tool_name":"Edit",` +
	`"tool_input":{"file_path":"/w/secret-plans.go","old_string":"a","new_string":"b"},"tool_response":{"filePath":"/w/secret-plans.go"}}`

// nudgeAt is when the tests' edits happen.
var nudgeAt = time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)

// A session's edit nudges at most once per interval, carrying its session,
// its transcript and the event, nothing of the edit. The marker holds when the
// next may go.
func TestUsageNudgeFor_OncePerInterval(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "usage-nudge")
	n, ok := usageNudgeFor("", []byte(nudgeEdit), dir, nudgeAt)
	require.True(t, ok)
	var body map[string]any
	require.NoError(t, json.Unmarshal(n.body, &body))
	require.Equal(t, map[string]any{"session_id": "5f0e7a2c-0b1d-4c55-9a43-2f1e8a7b6c01", "transcript_path": "/t/5f0e.jsonl",
		"hook_event_name": "PostToolUse"}, body, "no tool, no file, no content")
	require.Equal(t, filepath.Join(dir, "5f0e7a2c-0b1d-4c55-9a43-2f1e8a7b6c01"), n.marker)
	st, err := os.Stat(n.marker)
	require.NoError(t, err)
	require.True(t, st.ModTime().Equal(nudgeAt.Add(harvest.UsageNudgeInterval)), st.ModTime())
	if runtime.GOOS != "windows" { // Windows reports no POSIX mode
		dirSt, err := os.Stat(dir)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o700), dirSt.Mode().Perm())
	}

	_, ok = usageNudgeFor(hookClientClaudeCode, []byte(nudgeEdit), dir, nudgeAt.Add(harvest.UsageNudgeInterval-time.Second))
	require.False(t, ok, "within the interval")
	_, ok = usageNudgeFor(hookClientClaudeCode, []byte(nudgeEdit), dir, nudgeAt.Add(harvest.UsageNudgeInterval))
	require.True(t, ok, "the interval passed")

	// An answer that says off holds the next one back for the longer wait;
	// any other answer leaves the interval.
	n.answered("", nudgeAt)
	st, err = os.Stat(n.marker)
	require.NoError(t, err)
	require.True(t, st.ModTime().Equal(nudgeAt.Add(2*harvest.UsageNudgeInterval)), st.ModTime())
	n.answered(harvest.UsageLiveOff, nudgeAt)
	_, ok = usageNudgeFor("", []byte(nudgeEdit), dir, nudgeAt.Add(harvest.UsageNudgeOffInterval-time.Second))
	require.False(t, ok, "held back after off")
	_, ok = usageNudgeFor("", []byte(nudgeEdit), dir, nudgeAt.Add(harvest.UsageNudgeOffInterval))
	require.True(t, ok)
}

// What sends no nudge: another client, a tool that is not an edit, a payload
// naming no transcript or a session id that is not one, no cache folder, and
// a marker the hook cannot keep.
func TestUsageNudgeFor_WhatSendsNone(t *testing.T) {
	edit := func(mut func(m map[string]any)) []byte {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(nudgeEdit), &m))
		mut(m)
		raw, err := json.Marshal(m)
		require.NoError(t, err)
		return raw
	}
	for name, tc := range map[string]struct {
		client  string
		payload []byte
	}{
		"codex":             {hookClientCodex, []byte(nudgeEdit)},
		"not an edit":       {"", edit(func(m map[string]any) { m["tool_name"] = "Bash" })},
		"no transcript":     {"", edit(func(m map[string]any) { delete(m, "transcript_path") })},
		"no session":        {"", edit(func(m map[string]any) { delete(m, "session_id") })},
		"a path for an id":  {"", edit(func(m map[string]any) { m["session_id"] = "../escape" })},
		"a dot file for id": {"", edit(func(m map[string]any) { m["session_id"] = ".hidden" })},
		"not JSON":          {"", []byte(`[1]`)},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "usage-nudge")
			_, ok := usageNudgeFor(tc.client, tc.payload, dir, nudgeAt)
			require.False(t, ok)
			require.NoDirExists(t, dir, "nothing written")
		})
	}
	t.Run("no cache folder", func(t *testing.T) {
		_, ok := usageNudgeFor("", []byte(nudgeEdit), "", nudgeAt)
		require.False(t, ok)
	})
	t.Run("a marker that is not a file", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, "5f0e7a2c-0b1d-4c55-9a43-2f1e8a7b6c01"), 0o700))
		_, ok := usageNudgeFor("", []byte(nudgeEdit), dir, nudgeAt)
		require.False(t, ok)
	})
	t.Run("a folder the hook cannot make", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(file, nil, 0o600))
		_, ok := usageNudgeFor("", []byte(nudgeEdit), filepath.Join(file, "usage-nudge"), nudgeAt)
		require.False(t, ok, "no marker, no nudge: without it every edit would reach the daemon")
	})
}

// A session's first marker clears the ones a day past their time; the rest,
// and anything not a marker, stay.
func TestUsageNudgeFor_PrunesStaleMarkers(t *testing.T) {
	dir := t.TempDir()
	touch := func(name string, at time.Time) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, nil, 0o600))
		require.NoError(t, os.Chtimes(p, at, at))
		return p
	}
	stale := touch("old-session", nudgeAt.Add(-usageNudgeStale-time.Minute))
	fresh := touch("recent-session", nudgeAt.Add(-time.Hour))
	other := touch(".not-a-marker", nudgeAt.Add(-48*time.Hour))
	_, ok := usageNudgeFor("", []byte(nudgeEdit), dir, nudgeAt)
	require.True(t, ok)
	require.NoFileExists(t, stale)
	require.FileExists(t, fresh)
	require.FileExists(t, other)
}

// runHook sends a non-plan edit's nudge -- the nudge's body and nothing of
// the edit -- once per interval, dialing once, and an answer that says off
// holds the next back.
func TestRunHook_AnEditNudges(t *testing.T) {
	var hits atomic.Int32
	var got []byte
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		got, _ = io.ReadAll(r.Body)
		path = r.URL.Path
		w.Header().Set(harvest.UsageLiveHeader, harvest.UsageLiveOff)
		_, _ = w.Write([]byte(hookReply))
	}))
	t.Cleanup(srv.Close)
	dir := filepath.Join(t.TempDir(), "usage-nudge")
	run := func() (string, string) {
		e, out, errb := stubEnv()
		e.stdin = strings.NewReader(nudgeEdit)
		e.loadConfig = func() (config.Config, error) {
			cfg := config.Defaults()
			cfg.Addr = strings.TrimPrefix(srv.URL, "http://")
			cfg.MCP.APIKey = "k"
			return cfg, nil
		}
		require.NoError(t, runHook(context.Background(), e, &hookOpts{nudgeDir: func() string { return dir }}, []string{"post-tool-use"}))
		return out.String(), errb.String()
	}
	out, errs := run()
	require.Empty(t, errs)
	require.Equal(t, hookReply, out)
	require.Equal(t, int32(1), hits.Load())
	require.Equal(t, "/api/hooks/post-tool-use", path)
	require.NotContains(t, string(got), "secret-plans", "nothing of the edit leaves the computer")
	require.NotContains(t, string(got), "tool_name")
	st, err := os.Stat(filepath.Join(dir, "5f0e7a2c-0b1d-4c55-9a43-2f1e8a7b6c01"))
	require.NoError(t, err)
	require.Greater(t, time.Until(st.ModTime()), harvest.UsageNudgeOffInterval-time.Minute, "off holds the next back")

	_, _ = run()
	require.Equal(t, int32(1), hits.Load(), "the next edit sends nothing")
}

// A nudge to a daemon that cannot be dialed is one attempt, never the
// event's retry budget: an edit waits for no restart.
func TestRunHook_ANudgeDialsOnce(t *testing.T) {
	clk := &fakeClock{}
	e, out, errb := hookEnvAt(deadAddr(t))
	e.stdin = strings.NewReader(nudgeEdit)
	dir := filepath.Join(t.TempDir(), "usage-nudge")
	o := &hookOpts{retry: clk.policy, nudgeDir: func() string { return dir }}
	require.NoError(t, runHook(context.Background(), e, o, []string{"post-tool-use"}))
	require.Empty(t, clk.recorded(), "no retry wait")
	require.Empty(t, out.String())
	require.Contains(t, errb.String(), "seam hook: request not sent")
}
