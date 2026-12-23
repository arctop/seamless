package hooks

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// Tool-time rules at Claude Code's PreToolUse hook (toolrules.go). The
// environment is lockHooks -- example-ops open, example-finance confidential
// and locked, requests carrying the owner's socket view -- with the files
// layer, so memories carry real triggers, and the tool_rules feature as each
// test asks.

const toolRulesAck = `{"continue":true,"suppressOutput":true}` + "\n"

type toolRulesEnv struct {
	*lockHooks
	mgr *files.Manager
}

func newToolRulesEnv(t *testing.T, on bool) *toolRulesEnv {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return newToolRulesEnvOn(t, db, on, nil)
}

// newToolRulesEnvOn is newToolRulesEnv on db, a migrated database with
// nothing in it yet, with configure, when non-nil, adjusting the handler's
// Config last.
func newToolRulesEnvOn(t *testing.T, db *sql.DB, on bool, configure func(cfg *Config)) *toolRulesEnv {
	t.Helper()
	e := &toolRulesEnv{}
	e.lockHooks = newLockHooksOn(t, db, true, func(db *sql.DB, cfg *Config) {
		mgr, err := files.NewManager(filepath.Join(t.TempDir(), "data"), db, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = mgr.Close() })
		cfg.Files = mgr
		cfg.Features.ToolRules = on
		cfg.Retrieve.SetBodyReader(mgr.Store())
		e.mgr = mgr
		if configure != nil {
			configure(cfg)
		}
	})
	return e
}

// remember writes a memory with triggers through the files layer, which
// mirrors them into memory_triggers.
func (e *toolRulesEnv) remember(project string, kind core.MemoryKind, name string, triggers ...core.MemoryTrigger) core.Memory {
	e.t.Helper()
	id, err := core.NewID()
	require.NoError(e.t, err)
	now := time.Now().UTC().Truncate(time.Second)
	m, err := e.mgr.WriteMemory(context.Background(), core.Memory{
		ID: id, Kind: kind, Name: name, Description: name + " applies here", Project: project,
		Body: "Why " + name + " matters.", Created: now, Updated: now, ValidFrom: now, Triggers: triggers,
	})
	require.NoError(e.t, err)
	return m
}

// confirm records the owner's confirmation of m's current content, as the
// console's release or mark safe does.
func (e *toolRulesEnv) confirm(m core.Memory) {
	e.t.Helper()
	require.NoError(e.t, store.UpsertOwnerConfirmation(context.Background(), e.db, m.ID, core.MemoryDigest(m),
		store.ConfirmedViaRelease, time.Now().UTC()))
}

// bash posts a PreToolUse Bash call from cwd and returns the raw answer.
func (e *toolRulesEnv) bash(client, session, cwd, command string) string {
	e.t.Helper()
	return e.call(client, map[string]any{
		"session_id": session, "cwd": cwd, "hook_event_name": "PreToolUse",
		"tool_name": "Bash", "tool_input": map[string]any{"command": command},
	})
}

func (e *toolRulesEnv) call(client string, body map[string]any) string {
	e.t.Helper()
	q := url.Values{"host": {localHostName}}
	if client != "" {
		q.Set("client", client)
	}
	b, err := json.Marshal(body)
	require.NoError(e.t, err)
	req, err := http.NewRequest(http.MethodPost, e.url+"/api/hooks/pre-tool-use?"+q.Encode(), strings.NewReader(string(b)))
	require.NoError(e.t, err)
	req.Header.Set("Authorization", "Bearer "+testKey)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(e.t, http.StatusOK, resp.StatusCode)
	raw, err := io.ReadAll(resp.Body)
	require.NoError(e.t, err)
	return string(raw)
}

// decision decodes an answer's hookSpecificOutput.
func decision(t *testing.T, raw string) hookSpecificOutput {
	t.Helper()
	var resp struct {
		Continue bool               `json:"continue"`
		Out      hookSpecificOutput `json:"hookSpecificOutput"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &resp))
	require.True(t, resp.Continue, "a hook never stops Claude Code")
	require.Equal(t, "PreToolUse", resp.Out.HookEventName)
	return resp.Out
}

// matchedEvents returns the rule.matched events' item ids and payloads,
// once the writes under way have landed: a matched call answers first and
// records behind its answer (answerMatch).
func (e *toolRulesEnv) matchedEvents() []map[string]any {
	e.t.Helper()
	e.h.Wait()
	rows, err := e.db.Query(`SELECT item_id, payload FROM events WHERE kind = ? ORDER BY id`, string(core.EventRuleMatched))
	require.NoError(e.t, err)
	defer func() { _ = rows.Close() }()
	var out []map[string]any
	for rows.Next() {
		var item, payload string
		require.NoError(e.t, rows.Scan(&item, &payload))
		var p map[string]any
		require.NoError(e.t, json.Unmarshal([]byte(payload), &p))
		p["_item_id"] = item
		p["_raw"] = payload
		out = append(out, p)
	}
	require.NoError(e.t, rows.Err())
	return out
}

func (e *toolRulesEnv) preToolInjections() int {
	e.t.Helper()
	e.h.Wait()
	var n int
	require.NoError(e.t, e.db.QueryRow(`SELECT COUNT(*) FROM events WHERE kind = ? AND json_extract(payload, '$.hook') = 'pre-tool-use'`,
		string(core.EventInjected)).Scan(&n))
	return n
}

var (
	warnPushForce = core.MemoryTrigger{Tool: core.TriggerToolBash, Command: `git\s+push\s+(-f|--force)\b`}
	refuseInstall = core.MemoryTrigger{Tool: core.TriggerToolBash, Command: `\bmake\s+install\b`, Mode: core.TriggerModeRefuse}
)

// Off, the endpoint answers the plain ack whatever the call, and records
// nothing.
func TestPreToolUse_OffIsThePlainAck(t *testing.T) {
	e := newToolRulesEnv(t, false)
	e.remember(lkOps, core.KindGotcha, "ops-push-force", warnPushForce)
	require.Equal(t, toolRulesAck, e.bash("", "ops-1", "/work/ops", "git push --force origin main"))
	require.Empty(t, e.matchedEvents())
	require.Zero(t, e.preToolInjections())
}

// A warn names the memory beside the command's result; a call that matches
// nothing is the plain ack. The event names the memory, the tool and the
// mode, never the command.
func TestPreToolUse_WarnNamesTheMemory(t *testing.T) {
	e := newToolRulesEnv(t, true)
	m := e.remember(lkOps, core.KindGotcha, "ops-push-force", warnPushForce)

	out := decision(t, e.bash("", "ops-1", "/work/ops", "git push --force origin main"))
	require.Equal(t, "<seam-rule>This Bash command matched ops-push-force (gotcha): ops-push-force applies here"+
		" -- memory_read name=ops-push-force</seam-rule>"+
		"\nIf the command ran, check its result against the rule above before you go on; if it was blocked, rewrite it with the rule in mind.", out.AdditionalContext)
	require.Empty(t, out.PermissionDecision)
	require.Empty(t, out.PermissionDecisionReason)

	evs := e.matchedEvents()
	require.Len(t, evs, 1)
	require.Equal(t, m.ID, evs[0]["_item_id"])
	require.Equal(t, []any{m.ID}, evs[0]["item_ids"])
	require.Equal(t, "bash", evs[0]["tool"])
	require.Equal(t, "warn", evs[0]["mode"])
	require.Equal(t, "warned", evs[0]["outcome"])
	require.NotContains(t, evs[0]["_raw"], "origin main", "the command can hold a secret")
	require.Equal(t, 1, e.preToolInjections())

	require.Equal(t, toolRulesAck, e.bash("", "ops-1", "/work/ops", "git push origin main"), "no match")
	require.Equal(t, toolRulesAck, e.call("", map[string]any{"session_id": "ops-1", "cwd": "/work/ops",
		"tool_name": "Write", "tool_input": map[string]any{"file_path": "/work/ops/push.sh", "content": "git push --force"}}),
		"a file's text is no shell line")
	require.Len(t, e.matchedEvents(), 1)
}

// One line gets one answer from every tool of Claude Code's own that runs it,
// for a warn and for a refusal, and at the event Claude Code has for a line a
// skill runs as it loads, which carries the same input and takes the same
// answer. Only the event's tool tells them apart. The same word in an MCP
// tool's command is its server's, and matches nothing.
func TestPreToolUse_OneAnswerWhicheverToolRunsTheLine(t *testing.T) {
	e := newToolRulesEnv(t, true)
	e.remember(lkOps, core.KindGotcha, "ops-push-force", warnPushForce)
	e.confirm(e.remember(lkOps, core.KindConstraint, "no-make-install", refuseInstall))
	calls := []struct{ event, tool string }{
		{"PreToolUse", "Bash"}, {"PreToolUse", "Monitor"},
		{"PreSkillShellCommand", "Bash"}, {"PreSkillShellCommand", "PowerShell"},
	}
	post := func(event, tool, command string) string {
		return e.call("", map[string]any{"session_id": "ops-1", "cwd": "/work/ops", "hook_event_name": event,
			"tool_name": tool, "tool_input": map[string]any{"command": command, "description": "d", "timeout_ms": 300000}})
	}
	for _, tc := range []struct{ line, outcome, decision string }{
		{"git push --force origin main", "warned", ""},
		{"make install", "refused", "deny"},
	} {
		want := e.bash("", "ops-1", "/work/ops", tc.line)
		require.Equal(t, tc.decision, decision(t, want).PermissionDecision)
		for _, c := range calls {
			before := len(e.matchedEvents())
			require.Equal(t, want, post(c.event, c.tool, tc.line), "%s %s: %s", c.event, c.tool, tc.line)
			evs := e.matchedEvents()
			require.Len(t, evs, before+1)
			require.Equal(t, strings.ToLower(c.tool), evs[before]["tool"])
			require.Equal(t, tc.outcome, evs[before]["outcome"])
		}
		require.Equal(t, toolRulesAck, post("PreToolUse", "mcp__example__run", tc.line))
	}
	require.Equal(t, toolRulesAck, post("PreToolUse", "Monitor", "tail -f build.log"), "no match")
}

// A call whose command is missing, empty or no text carries no line: the
// plain ack, and nothing recorded, from each tool alike.
func TestPreToolUse_NoLineIsThePlainAck(t *testing.T) {
	e := newToolRulesEnv(t, true)
	e.confirm(e.remember(lkOps, core.KindConstraint, "no-make-install", refuseInstall))
	for _, tool := range []string{"Bash", "Monitor"} {
		require.Equal(t, "deny", decision(t, e.call("", map[string]any{"session_id": "ops-1", "cwd": "/work/ops",
			"tool_name": tool, "tool_input": map[string]any{"command": "make install"}})).PermissionDecision, tool)
		before := len(e.matchedEvents())
		for _, input := range []any{
			nil, "make install", []any{"make install"}, map[string]any{},
			map[string]any{"ws": map[string]any{"url": "wss://example.test/make install"}},
			map[string]any{"command": nil}, map[string]any{"command": " \n"}, map[string]any{"command": 7},
			map[string]any{"command": []any{"make install"}}, map[string]any{"command": map[string]any{"line": "make install"}},
		} {
			require.Equal(t, toolRulesAck, e.call("", map[string]any{"session_id": "ops-1", "cwd": "/work/ops",
				"tool_name": tool, "tool_input": input}), "%s: %v", tool, input)
		}
		require.Len(t, e.matchedEvents(), before)
	}
}

// A refuse trigger takes effect only on a memory the owner confirmed: on an
// agent-written one it warns, and the block says why. Confirmed, the call is
// denied with the same block and what to do; a later change to the memory
// lapses the confirmation, and the refuse warns again.
func TestPreToolUse_RefuseOnlyOnAnOwnerConfirmedMemory(t *testing.T) {
	e := newToolRulesEnv(t, true)
	m := e.remember(lkOps, core.KindConstraint, "no-make-install", refuseInstall)

	out := decision(t, e.bash("", "ops-1", "/work/ops", "make install"))
	require.Empty(t, out.PermissionDecision, "an agent-written refuse never refuses")
	require.Contains(t, out.AdditionalContext, "[a refuse rule the owner has not confirmed, so it warns]")
	evs := e.matchedEvents()
	require.Equal(t, "refuse", evs[0]["mode"])
	require.Equal(t, "warned", evs[0]["outcome"])

	e.confirm(m)
	out = decision(t, e.bash("", "ops-1", "/work/ops", "make install"))
	require.Equal(t, "deny", out.PermissionDecision)
	require.Empty(t, out.AdditionalContext)
	require.Equal(t, "<seam-rule>This Bash command matched no-make-install (constraint): no-make-install applies here"+
		" -- memory_read name=no-make-install</seam-rule>\n"+
		"Refused by a rule the owner confirmed: rewrite the command, or tell the owner if the rule is wrong here.",
		out.PermissionDecisionReason)
	evs = e.matchedEvents()
	require.Equal(t, "refused", evs[1]["outcome"])

	// An agent's edit of the triggers is not what the owner confirmed.
	m.Triggers = []core.MemoryTrigger{refuseInstall, warnPushForce}
	_, err := e.mgr.WriteMemory(context.Background(), m)
	require.NoError(t, err)
	out = decision(t, e.bash("", "ops-1", "/work/ops", "make install"))
	require.Empty(t, out.PermissionDecision)
	require.Contains(t, out.AdditionalContext, "so it warns")
}

// A refuse wins: with a warn and a confirmed refuse both matching, the call
// is denied, the refusing memory named first. At most two memories are
// named.
func TestPreToolUse_RefuseWinsAndTheAnswerIsCapped(t *testing.T) {
	e := newToolRulesEnv(t, true)
	e.remember(lkOps, core.KindGotcha, "a-any-make", core.MemoryTrigger{Tool: "Bash", Command: `\bmake\b`})
	e.remember(lkOps, core.KindGotcha, "b-any-install", core.MemoryTrigger{Tool: "Bash", Command: `install`})
	e.confirm(e.remember(lkOps, core.KindConstraint, "z-no-make-install", refuseInstall))

	out := decision(t, e.bash("", "ops-1", "/work/ops", "make install"))
	require.Equal(t, "deny", out.PermissionDecision)
	reason := out.PermissionDecisionReason
	require.Equal(t, 2, strings.Count(reason, "<seam-rule>"), reason)
	require.Less(t, strings.Index(reason, "z-no-make-install"), strings.Index(reason, "a-any-make"))
	require.NotContains(t, reason, "b-any-install")
	require.Len(t, e.matchedEvents(), 2, "one event per memory named")
}

// The fences: a session's rules are its own project's and the global scope's.
// A confidential project's rule never reaches a session in another project,
// a locked project's cwd matches nothing until the owner approves a lease,
// and an archived or superseded memory's trigger stops applying at once.
func TestPreToolUse_ScopeFences(t *testing.T) {
	e := newToolRulesEnv(t, true)
	finPush := core.MemoryTrigger{Tool: "Bash", Command: `deploy-finance`}
	e.remember(lkFin, core.KindConstraint, "fin-deploy-rule", finPush)
	global := e.remember("", core.KindGotcha, "global-rm-rule", core.MemoryTrigger{Tool: "Bash", Command: `rm\s+-rf`})
	old := e.remember(lkOps, core.KindGotcha, "ops-old-rule", core.MemoryTrigger{Tool: "Bash", Command: `old-tool`})

	// The global scope reaches a project session (the positive control).
	require.Contains(t, decision(t, e.bash("", "ops-1", "/work/ops", "rm -rf build")).AdditionalContext, "global-rm-rule")

	// A locked cwd without a lease: nothing, not even the global rule.
	require.Equal(t, toolRulesAck, e.bash("", "fin-1", "/work/finance", "./deploy-finance"))
	require.Equal(t, toolRulesAck, e.bash("", "fin-1", "/work/finance", "rm -rf build"))

	// With a lease the project's own rule applies there...
	e.grant("", lkFin, time.Hour)
	require.Contains(t, decision(t, e.bash("", "fin-2", "/work/finance", "./deploy-finance")).AdditionalContext, "fin-deploy-rule")
	// ...and still never in another project.
	require.Equal(t, toolRulesAck, e.bash("", "ops-2", "/work/ops", "./deploy-finance"))

	// Archived: gone at once, though the scope's rule set is cached.
	now := time.Now().UTC()
	global.InvalidAt = &now
	_, err := e.mgr.WriteMemory(context.Background(), global)
	require.NoError(t, err)
	require.Equal(t, toolRulesAck, e.bash("", "ops-1", "/work/ops", "rm -rf build"))

	// Superseded: the same.
	require.Contains(t, decision(t, e.bash("", "ops-3", "/work/ops", "old-tool run")).AdditionalContext, "ops-old-rule")
	old.InvalidAt, old.SupersededBy = &now, global.ID
	_, err = e.mgr.WriteMemory(context.Background(), old)
	require.NoError(t, err)
	require.Equal(t, toolRulesAck, e.bash("", "ops-3", "/work/ops", "old-tool run"))
}

// Codex wires no PreToolUse hook; a call that claims to be one is the plain
// ack.
func TestPreToolUse_CodexIsThePlainAck(t *testing.T) {
	e := newToolRulesEnv(t, true)
	e.remember(lkOps, core.KindGotcha, "ops-push-force", warnPushForce)
	require.Equal(t, toolRulesAck, e.bash(string(ClientCodex), "cx-1", "/work/ops", "git push --force"))
	require.Empty(t, e.matchedEvents())
}

// A trigger the index could not apply never matches: the memory is indexed,
// its problem kept for doctor.
func TestPreToolUse_ABadTriggerNeverMatches(t *testing.T) {
	e := newToolRulesEnv(t, true)
	m := e.remember(lkOps, core.KindGotcha, "ops-bad-rule",
		core.MemoryTrigger{Tool: "Bash", Command: `(unclosed`},
		core.MemoryTrigger{Tool: "Edit", Command: `unclosed`})
	require.Equal(t, toolRulesAck, e.bash("", "ops-1", "/work/ops", "(unclosed"))
	_, found, err := store.MemoryByID(context.Background(), e.db, m.ID)
	require.NoError(t, err)
	require.True(t, found, "a bad trigger never costs the memory its index row")
	problems, err := store.MemoryTriggerProblems(context.Background(), e.db)
	require.NoError(t, err)
	require.Len(t, problems, 2)
	require.Contains(t, problems[0].Problem, "triggers[0].command: not a valid RE2 regular expression")
	require.Contains(t, problems[1].Problem, `triggers[1].tool: unknown tool "Edit"`)
}
