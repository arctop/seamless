package hooks

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// A hook's event writes outlive its deadline (record.go). The most common
// hook failure is the hook's context ending -- a store held past the budget,
// or `seam hook` giving up -- and the hook.error that says so, the
// rule.matched events and the injection of a match the budget ran out on,
// are still recorded. The answer never waits for them past its own deadline.
//
// The store is held the way a long write elsewhere in the daemon would hold
// it: the test takes the one connection, so every read and write waits until
// it lets go. Nothing here sleeps; the waits are on the hook's own deadline
// and on Wait.

// heHoldStore takes the store's one connection until release: every read and
// write waits for it meanwhile.
func heHoldStore(t *testing.T, db *sql.DB) (release func()) {
	t.Helper()
	conn, err := db.Conn(context.Background())
	require.NoError(t, err)
	var once sync.Once
	release = func() { once.Do(func() { _ = conn.Close() }) }
	t.Cleanup(release)
	return release
}

// heFixView gives every request the owner's socket view as it reads now, so
// the rig itself reads nothing from the store while a test holds it.
func (e *lockHooks) heFixView() access.View {
	e.t.Helper()
	v, ok := e.socketView()
	require.True(e.t, ok)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.view = func() (access.View, bool) { return v, true }
	return v
}

// heHookErrors returns the hook.error events since the test began, as the
// gardener's tool-error pass reads them.
func heHookErrors(t *testing.T, db *sql.DB, since time.Time) []store.AgentError {
	t.Helper()
	errs, err := store.HookErrorsSince(context.Background(), db, since)
	require.NoError(t, err)
	return errs
}

// heWithin fails the test when done is not closed in time: the answer waited
// for a write the store held.
func heWithin(t *testing.T, done <-chan struct{}, release func(), what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		release()
		t.Fatal(what + " waited for its event writes")
	}
}

// A hook error whose context has ended -- canceled by a client that gave up,
// or past its deadline -- is still recorded, with the payload it always had,
// and the request's values kept: a restricted account's is named.
func TestRecordHookError_OutlivesItsContext(t *testing.T) {
	policy, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: config.BareRestricted("_example_agent")},
		func(name string) (access.Account, error) {
			switch name {
			case "owner":
				return access.Account{UID: 501, Name: "owner"}, nil
			case "_example_agent":
				return access.Account{UID: 502, Name: "_example_agent"}, nil
			}
			return access.Account{}, fmt.Errorf("no account %s", name)
		})
	require.NoError(t, err)
	restricted, ok := policy.PeerView(502)
	require.True(t, ok)

	for _, tc := range []struct {
		name    string
		ctx     func() (context.Context, context.CancelFunc)
		account string
	}{
		{"canceled", func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, cancel
		}, ""},
		{"past its deadline", func() (context.Context, context.CancelFunc) {
			return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		}, ""},
		{"a restricted account's, past its deadline", func() (context.Context, context.CancelFunc) {
			return context.WithDeadline(access.WithView(context.Background(), restricted), time.Now().Add(-time.Second))
		}, "_example_agent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newLockHooks(t, false)
			since := time.Now().UTC().Add(-time.Minute)
			ctx, cancel := tc.ctx()
			defer cancel()
			require.Error(t, ctx.Err())

			e.h.recordHookError(ctx, "tool-rules", ClientClaudeCode, fmt.Errorf("store: repo map: %w", ctx.Err()))
			e.h.Wait()

			errs := heHookErrors(t, e.db, since)
			require.Len(t, errs, 1)
			require.Equal(t, "tool-rules", errs[0].Key)
			require.Equal(t, "store: repo map: "+ctx.Err().Error(), errs[0].Error)
			var raw string
			require.NoError(t, e.db.QueryRow(`SELECT payload FROM events WHERE kind = ?`, string(core.EventHookError)).Scan(&raw))
			var payload map[string]any
			require.NoError(t, json.Unmarshal([]byte(raw), &payload))
			want := map[string]any{"stage": "tool-rules", "error": "store: repo map: " + ctx.Err().Error(), "client": "claude-code"}
			if tc.account != "" {
				want[events.PayloadAccount] = tc.account
			}
			require.Equal(t, want, payload)
		})
	}
}

// A write that starts late gets the hook's bound from when it starts, or the
// hook's own deadline when that is later: never less time than it had.
func TestEventWriteDeadline(t *testing.T) {
	h := NewHandler(Config{Timeout: 2 * time.Second})
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	at := func(deadline time.Time) context.Context {
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		t.Cleanup(cancel)
		return ctx
	}
	require.Equal(t, now.Add(eventWriteBound), h.eventWriteDeadline(context.Background(), now), "no deadline")
	require.Equal(t, now.Add(eventWriteBound), h.eventWriteDeadline(at(now.Add(-time.Second)), now), "past")
	require.Equal(t, now.Add(eventWriteBound), h.eventWriteDeadline(at(now.Add(time.Second)), now), "sooner")
	require.Equal(t, now.Add(20*time.Second), h.eventWriteDeadline(at(now.Add(20*time.Second)), now), "later: the hook's own")
	slow := NewHandler(Config{Timeout: time.Minute})
	require.Equal(t, now.Add(time.Minute), slow.eventWriteDeadline(context.Background(), now), "a longer hook bound")
}

// heBash posts a PreToolUse Bash call as toolRulesEnv.bash does, for a
// goroutine: it returns what went wrong rather than failing the test.
func heBash(base, session, cwd, command string) (string, error) {
	b, err := json.Marshal(map[string]any{
		"session_id": session, "cwd": cwd, "hook_event_name": "PreToolUse",
		"tool_name": "Bash", "tool_input": map[string]any{"command": command},
	})
	if err != nil {
		return "", err
	}
	q := url.Values{"host": {localHostName}}
	req, err := http.NewRequest(http.MethodPost, base+"/api/hooks/pre-tool-use?"+q.Encode(), strings.NewReader(string(b)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+testKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("status %d: %s", resp.StatusCode, raw)
	}
	return string(raw), nil
}

// heNoPoolStore is a migrated database opened as store.OpenExisting opens
// one: with no read pool beside its one connection, so every read waits for
// that connection, as every read did before the pool. A test that needs the
// matcher itself to wait out a held store runs on it.
func heNoPoolStore(t *testing.T) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "seam.db")
	fresh, err := storetest.OpenFresh(t, path)
	require.NoError(t, err)
	require.NoError(t, fresh.Close())
	db, err := store.OpenExisting(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// A store held past pre-tool-use's budget, on a handle whose reads all wait
// for its one connection (heNoPoolStore): the call gets the plain ack when
// the budget ends, and the matcher's failure -- "store: repo map: context
// deadline exceeded", once logged and never recorded -- is a hook.error once
// the store lets go. The daemon's own store reads beside a held writer
// (TestPreToolUse_AHeldWriterDoesNotHoldTheMatch). The daemon's budget, not
// the one TestMain gives this package's rigs.
func TestPreToolUse_AStoreHeldPastTheBudgetIsAHookError(t *testing.T) {
	e := newToolRulesEnvOn(t, heNoPoolStore(t), true, func(cfg *Config) { cfg.ToolRulesTimeout = ToolRulesHookTimeout })
	e.remember(lkOps, core.KindGotcha, "ops-push-force", warnPushForce)
	e.heFixView()
	since := time.Now().UTC().Add(-time.Minute)

	release := heHoldStore(t, e.db)
	done := make(chan struct{})
	var (
		out  string
		perr error
	)
	go func() {
		defer close(done)
		out, perr = heBash(e.url, "ops-1", "/work/ops", "git push --force origin main")
	}()
	heWithin(t, done, release, "the pre-tool-use answer")
	require.NoError(t, perr)
	require.Equal(t, toolRulesAck, out, "fail-open: the call runs unchecked")

	release()
	e.h.Wait()
	var stages []string
	for _, ae := range heHookErrors(t, e.db, since) {
		stages = append(stages, ae.Key)
		if ae.Key == "tool-rules" {
			require.Contains(t, ae.Error, context.DeadlineExceeded.Error())
		}
	}
	require.Contains(t, stages, "tool-rules", "the matcher's failure is recorded")
	require.Empty(t, e.matchedEvents(), "nothing matched")
}

// The daemon's store with its writer held, as a long write holds it: every
// read pre-tool-use makes goes through the read pool -- the sessions the
// hook's id names and what they hold, with access requests on the
// conversation's clearance, the rule set, the matched memories, their
// triggers and a refuse's confirmation -- so the call still gets its warning
// and a confirmed refuse still refuses. Only the records wait for the writer,
// and they land once it lets go. The rig's view reads the leases on its chain
// per request, as the peer_auth edge does, through the pool too.
func TestPreToolUse_AHeldWriterDoesNotHoldTheMatch(t *testing.T) {
	for _, requests := range []bool{false, true} {
		t.Run(fmt.Sprintf("access requests %v", requests), func(t *testing.T) {
			db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			e := newToolRulesEnvOn(t, db, true, func(cfg *Config) { cfg.ReadGrants = requests })
			warn := e.remember(lkOps, core.KindGotcha, "ops-push-force", warnPushForce)
			refuse := e.remember(lkOps, core.KindConstraint, "no-make-install", refuseInstall)
			e.confirm(refuse)
			e.hook("session-start", "", map[string]any{"session_id": "ops-1", "cwd": "/work/ops", "source": "startup"})
			e.h.Wait()
			e.h.recordsFirst = false // the daemon's: what the answer waits for is what this measures

			release := heHoldStore(t, e.db)
			ask := func(command string) hookSpecificOutput {
				t.Helper()
				done := make(chan struct{})
				var (
					out  string
					perr error
				)
				go func() {
					defer close(done)
					out, perr = heBash(e.url, "ops-1", "/work/ops", command)
				}()
				heWithin(t, done, release, "the pre-tool-use answer")
				require.NoError(t, perr)
				return decision(t, out)
			}
			out := ask("git push --force origin main")
			require.Contains(t, out.AdditionalContext, "ops-push-force", "the warning goes out while the writer is held")
			require.Empty(t, out.PermissionDecision)
			out = ask("make install")
			require.Equal(t, "deny", out.PermissionDecision, "a confirmed refuse still refuses")
			require.Contains(t, out.PermissionDecisionReason, "no-make-install")

			release()
			e.h.Wait()
			evs := e.matchedEvents()
			require.Len(t, evs, 2, "the records waited for the writer, and landed")
			// Both calls' records waited behind their answers for the one
			// connection, so either may have landed first.
			outcomes := map[any]any{}
			for _, ev := range evs {
				outcomes[ev["_item_id"]] = ev["outcome"]
			}
			require.Equal(t, map[any]any{warn.ID: "warned", refuse.ID: "refused"}, outcomes)
			require.Equal(t, 2, e.preToolInjections())
			require.Empty(t, heHookErrors(t, e.db, time.Time{}), "no read failed")
		})
	}
}

// A match whose budget ends right after matching -- spent, or the call given
// up by `seam hook` -- still records its rule.matched event and the
// injection, filed under the conversation's session, and the answer does not
// wait for them: it goes out while the store is still held. Nor does it wait
// while its budget lasts: it goes out first, and the records follow it.
func TestPreToolUse_AMatchPastItsBudgetIsStillRecorded(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(context.Context) (context.Context, context.CancelFunc)
	}{
		{"the budget spent", func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithDeadline(ctx, time.Now().Add(-time.Millisecond))
		}},
		{"the call given up", func(ctx context.Context) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(ctx)
			cancel()
			return ctx, cancel
		}},
		{"the budget ending while the records wait", func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, 50*time.Millisecond)
		}},
		{"a budget that outlasts the held store", func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, time.Hour)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newToolRulesEnv(t, true)
			e.h.recordsFirst = false // the daemon's: what the answer waits for is what this measures
			m := e.remember(lkOps, core.KindGotcha, "ops-push-force", warnPushForce)
			e.hook("session-start", "", map[string]any{"session_id": "ops-1", "cwd": "/work/ops", "source": "startup"})
			ctx := access.WithView(context.Background(), e.heFixView())
			sid := access.QualifySessionName(ctx, "ops-1")
			amb, found, err := store.AmbientSessionByExternalIdentity(context.Background(), e.db, ClientClaudeCode.externalIdentity(), sid)
			require.NoError(t, err)
			require.True(t, found)

			answer, err := e.h.retrieve.ToolRules(ctx, localHostName, "/work/ops",
				retrieve.ToolCall{Tool: core.TriggerToolBash, Input: "git push --force origin main"})
			require.NoError(t, err)
			require.Len(t, answer.Hits, 1)

			release := heHoldStore(t, e.db)
			ended, cancel := tc.end(ctx)
			defer cancel()
			w := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				defer close(done)
				e.h.answerMatch(ended, w, ClientClaudeCode, sid, core.TriggerToolBash, answer)
			}()
			heWithin(t, done, release, "the matched call's answer")
			require.Contains(t, decision(t, w.Body.String()).AdditionalContext, "ops-push-force", "the warning goes out")

			release()
			e.h.Wait()
			evs := e.matchedEvents()
			require.Len(t, evs, 1, "recorded once")
			require.Equal(t, m.ID, evs[0]["_item_id"])
			require.Equal(t, "warned", evs[0]["outcome"])
			var matchedIn, matchedProject string
			require.NoError(t, e.db.QueryRow(`SELECT session_id, project_slug FROM events WHERE kind = ?`,
				string(core.EventRuleMatched)).Scan(&matchedIn, &matchedProject))
			require.Equal(t, amb.ID, matchedIn, "filed under the conversation's session")
			require.Equal(t, lkOps, matchedProject)

			require.Equal(t, 1, e.preToolInjections())
			var injectedIn, raw string
			require.NoError(t, e.db.QueryRow(`SELECT session_id, payload FROM events WHERE kind = ? AND json_extract(payload, '$.hook') = 'pre-tool-use'`,
				string(core.EventInjected)).Scan(&injectedIn, &raw))
			require.Equal(t, amb.ID, injectedIn)
			var injected struct {
				ItemIDs []string `json:"item_ids"`
				Content string   `json:"content"`
			}
			require.NoError(t, json.Unmarshal([]byte(raw), &injected))
			require.Equal(t, []string{m.ID}, injected.ItemIDs)
			require.Contains(t, injected.Content, "ops-push-force")
			require.Empty(t, heHookErrors(t, e.db, time.Time{}), "no write failed")
		})
	}
}
