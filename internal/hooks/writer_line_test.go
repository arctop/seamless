package hooks

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// wlRig is a handler registered as the daemon registers it, so a test sees
// what an answer waits for.
func wlRig(t *testing.T) (*Handler, http.Handler, func(hook string, body map[string]any) string) {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, store.SetSetting(context.Background(), db, store.SettingRepoProjectMap, `{"/work/demo":"demo"}`))
	insertMemory(t, db, "01A", "constraint", "no-force-push", "never force push to main", "demo")
	insertMemory(t, db, "01C", "decision", "ulid-over-uuid", "use ulid identifiers not uuid values", "demo")
	insertMemory(t, db, "01D", "reference", "sqlite-wal", "enable wal journal mode and busy timeout", "demo")
	insertMemory(t, db, "01B", "gotcha", "chroma-boot-race", "chroma container health check startup race", "demo")
	h := NewHandler(Config{DB: db, Retrieve: retrieve.New(db, nil, config.Budgets{MaxBriefingTokens: 1500, RecallBudgetTokens: 1000}, nil),
		Events: events.NewRecorder(db), APIKey: testKey})
	mux := http.NewServeMux()
	h.Register(mux)
	return h, mux, func(hook string, body map[string]any) string {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/hooks/"+hook+"?client=claude-code", strings.NewReader(string(raw)))
		req.Header.Set("Authorization", "Bearer "+testKey)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		require.Equal(t, http.StatusOK, rr.Code)
		return rr.Body.String()
	}
}

// With the store's writer held, as a stalled disk holds it, a prompt still gets
// the memories it matched and a turn still ends: their heartbeat, model and
// event are written behind the answer, and land once the writer is let go.
func TestPromptAndStop_AHeldWriterDoesNotHoldTheAnswer(t *testing.T) {
	h, _, call := wlRig(t)
	since := time.Now().UTC().Add(-time.Minute)
	body := map[string]any{"session_id": "wl-1", "cwd": "/work/demo", "source": "startup"}
	call("session-start", body)
	h.Wait()
	// A heartbeat is due, so both hooks have one to write.
	stale := time.Now().UTC().Add(-time.Hour)
	require.NoError(t, store.TouchAmbientSession(context.Background(), h.db, "claude-code", "wl-1", stale))

	release := heHoldStore(t, h.db)
	done := make(chan struct{})
	var out string
	go func() {
		defer close(done)
		out = call("user-prompt-submit", map[string]any{"session_id": "wl-1", "cwd": "/work/demo",
			"prompt": "why does the chroma container health check race at startup"})
		call("user-prompt-submit", map[string]any{"session_id": "wl-1", "cwd": "/work/demo", "prompt": "xylophone quartz zeppelin"})
		call("stop", map[string]any{"session_id": "wl-1", "cwd": "/work/demo"})
	}()
	heWithin(t, done, release, "the prompt's answer")
	require.Contains(t, out, "chroma-boot-race", "the prompt's memories go out while the writer is held")

	release()
	h.Wait()
	s, ok, err := store.AmbientSessionByExternalIdentity(context.Background(), h.db, "claude-code", "wl-1")
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, s.UpdatedAt.After(stale), "the heartbeat landed")
	injected := 0
	for _, e := range eventsOfKind(t, events.NewRecorder(h.db), core.EventInjected) {
		if e.Payload["hook"] == "user-prompt-submit" {
			injected++
		}
	}
	require.Equal(t, 1, injected, "and so did the prompt's record")
	require.Len(t, eventsOfKind(t, events.NewRecorder(h.db), core.EventHookPrompt), 1, "and that of the prompt that matched nothing")
	require.Empty(t, heHookErrors(t, h.db, since), "nothing failed")
}

// lateCtx has time left when it is first asked and none after that, as a
// hook's does that runs out during a look-up.
type lateCtx struct {
	context.Context
	asked atomic.Bool
}

func (c *lateCtx) Err() error {
	if c.asked.Swap(true) {
		return context.DeadlineExceeded
	}
	return nil
}

// A look-up the hook had no time for, or whose time ran out under it, is made
// again by the write behind the answer: what it found may be nothing.
func TestEventRefFor_ASpentLookupIsMadeAgain(t *testing.T) {
	h, _, call := wlRig(t)
	call("session-start", map[string]any{"session_id": "wl-late", "cwd": "/work/demo", "source": "startup"})
	h.Wait()
	sess := requireAmbientSession(t, h.db, ClientClaudeCode, "wl-late")
	spent, cancel := context.WithCancel(context.Background())
	cancel()
	for name, ctx := range map[string]context.Context{"no time left": spent, "ran out": &lateCtx{Context: spent}} {
		id, project, _ := h.eventRefFor(ctx, ClientClaudeCode, "wl-late")(context.Background())
		require.Equal(t, sess.ID, id, name)
		require.Equal(t, "demo", project, name)
	}
}

// The errors of one hook call name it, so a reader counts the call and not the
// steps it still made.
func TestHookErrors_NameTheirCall(t *testing.T) {
	h, _, _ := wlRig(t)
	one := func(hook string) {
		asCall(hook, func(_ http.ResponseWriter, r *http.Request) {
			h.recordHookError(r.Context(), "first", ClientClaudeCode, context.DeadlineExceeded)
			h.recordHookError(r.Context(), "second", ClientClaudeCode, context.DeadlineExceeded)
		})(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil))
	}
	one("user-prompt-submit")
	one("stop")
	h.Wait()
	f, err := store.HookFailuresSince(context.Background(), h.db, time.Now().Add(-time.Minute))
	require.NoError(t, err)
	require.Equal(t, 2, f.Calls)
	require.Equal(t, map[string]int{"user-prompt-submit": 1, "stop": 1}, f.ByHook)
}

// A prompt is filed where it was typed: its session and project are looked up
// before the answer, so a conversation that moves while the write waits for the
// store does not take the prompt along.
func TestPrompt_IsFiledWhereItWasTyped(t *testing.T) {
	h, _, call := wlRig(t)
	call("session-start", map[string]any{"session_id": "wl-move", "cwd": "/work/demo", "source": "startup"})
	h.Wait()
	sess := requireAmbientSession(t, h.db, ClientClaudeCode, "wl-move")
	require.Equal(t, "demo", sess.ProjectSlug)

	tx, err := h.db.BeginTx(context.Background(), nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	call("user-prompt-submit", map[string]any{"session_id": "wl-move", "cwd": "/work/demo", "prompt": "xylophone quartz zeppelin"})
	_, err = tx.Exec(`UPDATE sessions SET project_slug = 'elsewhere' WHERE id = ?`, sess.ID)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	h.Wait()

	var project string
	require.NoError(t, h.db.QueryRow(`SELECT project_slug FROM events WHERE kind = 'hook.prompt' AND session_id = ?`, sess.ID).Scan(&project))
	require.Equal(t, "demo", project)
}
