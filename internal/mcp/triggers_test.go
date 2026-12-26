package mcp_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
)

// Tool-time rules at the MCP surface (triggers.go): memory_write and
// memory_edit take triggers, memory_edit triggers_clear, and memory_read
// returns them -- only while the feature is on. Off, the arguments do not
// exist, and a memory's triggers stay in its file through every rewrite.

func toolRulesServer(t *testing.T, on bool) (string, func() string) {
	t.Helper()
	url, _, _, dir := newServerFiles(t, func(c *mcpserver.Config) {
		c.Features = config.Features{Research: true, RepoLocks: true, ToolRules: on}
	})
	file := func() string {
		raw, err := os.ReadFile(filepath.Join(dir, "memory", "demo", "no-make-install.md"))
		require.NoError(t, err)
		return string(raw)
	}
	return url, file
}

var refuseInstallArg = []any{
	map[string]any{"tool": "Bash", "command": `\bmake\s+install\b`, "mode": "refuse"},
	map[string]any{"tool": "Bash", "command": `make\s+check`},
}

// Off -- the default -- neither tool lists the arguments, a call that sends
// one is refused as any unknown parameter is, and memory_read says nothing of
// triggers.
func TestTriggers_OffTheArgumentsDoNotExist(t *testing.T) {
	ctx := context.Background()
	url, _ := toolRulesServer(t, false)
	cli := dialClient(t, ctx, url, testKey)
	callJSON(t, ctx, cli, "session_start", map[string]any{"cwd": "/work/demo"})

	for name, params := range map[string][]string{
		"memory_write": {"triggers"},
		"memory_edit":  {"triggers", "triggers_clear"},
	} {
		got := listedSchema(t, ctx, cli, name)
		full := catalogTool(t, name).InputSchema
		for _, p := range params {
			require.NotContains(t, got.Properties, p, "%s must not offer %s while tool-time rules are off", name, p)
			require.Contains(t, full.Properties, p, "the catalog documents it")
			delete(full.Properties, p)
		}
		want, err := json.Marshal(full)
		require.NoError(t, err)
		have, err := json.Marshal(got)
		require.NoError(t, err)
		require.JSONEq(t, string(want), string(have), "%s: the listed schema is the catalog's, the trigger arguments alone removed", name)
	}

	isErr, txt := callErr(t, ctx, cli, "memory_write", map[string]any{
		"name": "no-make-install", "kind": "constraint", "description": "d", "body": "b", "triggers": refuseInstallArg,
	})
	require.True(t, isErr)
	require.Contains(t, txt, `memory_write: unknown parameter "triggers": valid parameters are: `+
		"body, content, description, kind, name, project, session, supersedes, tags, text")

	callJSON(t, ctx, cli, "memory_write", map[string]any{
		"name": "no-make-install", "kind": "constraint", "description": "d", "body": "b",
	})
	isErr, txt = callErr(t, ctx, cli, "memory_edit", map[string]any{"name": "no-make-install", "triggers_clear": true})
	require.True(t, isErr)
	require.Contains(t, txt, `memory_edit: unknown parameter "triggers_clear"`)
	read := callJSON(t, ctx, cli, "memory_read", map[string]any{"name": "no-make-install"})
	require.NotContains(t, read, "triggers")
}

// On: written, read back with the effective mode, kept by a rewrite that
// names none, replaced by memory_edit, and cleared by triggers_clear. A
// refuse trigger written by an agent is answered with the note that it warns:
// with write screening off, as here, nothing can confirm the memory.
func TestTriggers_OnWriteReadEditClear(t *testing.T) {
	ctx := context.Background()
	url, file := toolRulesServer(t, true)
	cli := dialClient(t, ctx, url, testKey)
	callJSON(t, ctx, cli, "session_start", map[string]any{"cwd": "/work/demo"})

	w := callJSON(t, ctx, cli, "memory_write", map[string]any{
		"name": "no-make-install", "kind": "constraint", "description": "never make install here",
		"body": "Use make build.", "triggers": refuseInstallArg,
	})
	require.Contains(t, w["triggers_note"], "only write screening records a confirmation: it is off here, so this one warns")
	require.Contains(t, file(), "triggers:\n    - tool: Bash\n      command: \\bmake\\s+install\\b\n      mode: refuse\n")

	read := callJSON(t, ctx, cli, "memory_read", map[string]any{"name": "no-make-install"})
	require.Equal(t, []any{
		map[string]any{"tool": "Bash", "command": `\bmake\s+install\b`, "mode": "refuse"},
		map[string]any{"tool": "Bash", "command": `make\s+check`, "mode": "warn"},
	}, read["triggers"])
	require.NotContains(t, read, "triggers_skipped")

	// A rewrite without the argument keeps them.
	w = callJSON(t, ctx, cli, "memory_write", map[string]any{
		"name": "no-make-install", "kind": "constraint", "description": "never make install here", "body": "Use make build, always.",
	})
	require.Equal(t, true, w["updated"])
	require.Contains(t, file(), "mode: refuse")

	// memory_edit replaces them; a warn-only set needs no note.
	e := callJSON(t, ctx, cli, "memory_edit", map[string]any{
		"name": "no-make-install", "triggers": []any{map[string]any{"tool": "Bash", "command": `make\s+install`}},
	})
	require.NotContains(t, e, "triggers_note")
	require.NotContains(t, file(), "mode: refuse")
	require.Contains(t, file(), "command: make\\s+install\n")

	isErr, txt := callErr(t, ctx, cli, "memory_edit", map[string]any{
		"name": "no-make-install", "triggers_clear": true, "triggers": refuseInstallArg,
	})
	require.True(t, isErr)
	require.Contains(t, txt, "pass triggers or triggers_clear, not both")

	callJSON(t, ctx, cli, "memory_edit", map[string]any{"name": "no-make-install", "triggers_clear": true})
	require.NotContains(t, file(), "triggers")
	read = callJSON(t, ctx, cli, "memory_read", map[string]any{"name": "no-make-install"})
	require.NotContains(t, read, "triggers")
}

// An invalid trigger refuses the whole call, naming the field, and writes
// nothing.
func TestTriggers_InvalidTriggerNamesTheField(t *testing.T) {
	ctx := context.Background()
	url, _ := toolRulesServer(t, true)
	cli := dialClient(t, ctx, url, testKey)
	callJSON(t, ctx, cli, "session_start", map[string]any{"cwd": "/work/demo"})
	write := func(trigger map[string]any) string {
		t.Helper()
		isErr, txt := callErr(t, ctx, cli, "memory_write", map[string]any{
			"name": "bad-rule", "kind": "gotcha", "description": "d", "body": "b", "triggers": []any{trigger},
		})
		require.True(t, isErr)
		require.Contains(t, txt, "; nothing was written")
		return txt
	}
	require.Contains(t, write(map[string]any{"tool": "Bash", "command": "(unclosed"}),
		"invalid triggers: triggers[0].command: not a valid RE2 regular expression: ")
	require.Contains(t, write(map[string]any{"tool": "Edit", "command": "x"}),
		`triggers[0].tool: unknown tool "Edit": this release matches Bash only`)
	require.Contains(t, write(map[string]any{"tool": "Bash", "command": "x", "mode": "block"}),
		`triggers[0].mode: unknown mode "block": valid values are warn, refuse`)
	require.Contains(t, write(map[string]any{"tool": "Bash", "command": "x", "path": "src"}),
		`triggers[0]: unknown key "path": a trigger takes tool, command, mode, message`)
	require.Contains(t, write(map[string]any{"tool": "Bash", "command": strings.Repeat("a", 513)}),
		"triggers[0].command: the pattern is 513 bytes; at most 512")
	isErr, txt := callErr(t, ctx, cli, "memory_read", map[string]any{"name": "bad-rule"})
	require.True(t, isErr, "nothing was written: %s", txt)
}

// The switch is live: turned on in the console, the arguments appear at the
// next call; turned off, they are gone again.
func TestTriggers_TheSwitchIsLive(t *testing.T) {
	ctx := context.Background()
	url, db, _, _ := newServerFiles(t, func(c *mcpserver.Config) { c.Features = config.Features{} })
	cli := dialClient(t, ctx, url, testKey)
	require.NotContains(t, listedSchema(t, ctx, cli, "memory_write").Properties, "triggers")
	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{ToolRules: true}))
	require.Contains(t, listedSchema(t, ctx, cli, "memory_write").Properties, "triggers")
	require.Contains(t, listedSchema(t, ctx, cli, "memory_edit").Properties, "triggers_clear")
	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{}))
	require.NotContains(t, listedSchema(t, ctx, cli, "memory_write").Properties, "triggers")
}

// Off, a memory's triggers stay in its file: a rewrite through memory_write
// carries them over, as it carries tags and unknown keys.
func TestTriggers_ARewriteKeepsThemWhileOff(t *testing.T) {
	ctx := context.Background()
	url, _, mgr, dir := newServerFiles(t, func(c *mcpserver.Config) { c.Features = config.Features{} })
	id, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	_, err = mgr.WriteMemory(ctx, core.Memory{ID: id, Kind: core.KindGotcha, Name: "push-rule", Description: "d",
		Project: "demo", Body: "b\n", Created: now, Updated: now, ValidFrom: now,
		Triggers: []core.MemoryTrigger{{Tool: "Bash", Command: `git\s+push`}}})
	require.NoError(t, err)

	cli := dialClient(t, ctx, url, testKey)
	callJSON(t, ctx, cli, "session_start", map[string]any{"cwd": "/work/demo"})
	callJSON(t, ctx, cli, "memory_write", map[string]any{
		"name": "push-rule", "kind": "gotcha", "description": "d2", "body": "b2",
	})
	raw, err := os.ReadFile(filepath.Join(dir, "memory", "demo", "push-rule.md"))
	require.NoError(t, err)
	require.Contains(t, string(raw), "triggers:\n    - tool: Bash\n      command: git\\s+push\n")
	require.Contains(t, string(raw), "description: d2")
}

// A hand-edited trigger the index skipped is named on memory_read while the
// feature is on; the memory reads as ever.
func TestTriggers_ReadNamesASkippedTrigger(t *testing.T) {
	ctx := context.Background()
	url, _, mgr, _ := newServerFiles(t, func(c *mcpserver.Config) { c.Features = config.Features{ToolRules: true} })
	id, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	_, err = mgr.WriteMemory(ctx, core.Memory{ID: id, Kind: core.KindGotcha, Name: "odd-rule", Description: "d",
		Project: "demo", Body: "b\n", Created: now, Updated: now, ValidFrom: now,
		Triggers: []core.MemoryTrigger{{Tool: "Bash", Command: `(unclosed`}}})
	require.NoError(t, err)
	cli := dialClient(t, ctx, url, testKey)
	callJSON(t, ctx, cli, "session_start", map[string]any{"cwd": "/work/demo"})
	read := callJSON(t, ctx, cli, "memory_read", map[string]any{"name": "odd-rule"})
	require.Equal(t, "b\n", read["body"])
	skipped, ok := read["triggers_skipped"].([]any)
	require.True(t, ok, "%v", read)
	require.Len(t, skipped, 1)
	require.Contains(t, skipped[0], "triggers[0].command: not a valid RE2 regular expression")
}

// A trigger's message is written to the file after its mode, read back by
// memory_read, and refused naming its field when it is not one line within
// the bound or not text; nothing is written then.
func TestTriggers_AMessageIsWrittenAndRead(t *testing.T) {
	ctx := context.Background()
	url, file := toolRulesServer(t, true)
	cli := dialClient(t, ctx, url, testKey)
	callJSON(t, ctx, cli, "session_start", map[string]any{"cwd": "/work/demo"})

	msg := "make install replaces the live daemon: run make build instead."
	callJSON(t, ctx, cli, "memory_write", map[string]any{
		"name": "no-make-install", "kind": "gotcha", "description": "never make install here", "body": "Use make build.",
		"triggers": []any{
			map[string]any{"tool": "Bash", "command": `make\s+install`, "message": msg},
			map[string]any{"tool": "Bash", "command": `make\s+check`},
		},
	})
	require.Contains(t, file(), "      command: make\\s+install\n      message: '"+msg+"'\n")
	read := callJSON(t, ctx, cli, "memory_read", map[string]any{"name": "no-make-install"})
	require.Equal(t, []any{
		map[string]any{"tool": "Bash", "command": `make\s+install`, "mode": "warn", "message": msg},
		map[string]any{"tool": "Bash", "command": `make\s+check`, "mode": "warn"},
	}, read["triggers"], "a trigger without a message reads as before")

	for _, tc := range []struct {
		message any
		want    string
	}{
		{strings.Repeat("a", core.MaxTriggerMessageBytes+1), "invalid triggers: triggers[0].message: the message is 201 bytes; at most 200"},
		{"one\ntwo", "invalid triggers: triggers[0].message: one line: no line break"},
		{42, "invalid triggers: triggers[0].message: expected a string, got number"},
	} {
		isErr, txt := callErr(t, ctx, cli, "memory_edit", map[string]any{"name": "no-make-install",
			"triggers": []any{map[string]any{"tool": "Bash", "command": "x", "message": tc.message}}})
		require.True(t, isErr)
		require.Contains(t, txt, tc.want)
		require.Contains(t, txt, "nothing was written")
	}
	require.Contains(t, file(), "message: '"+msg+"'", "the refused edits wrote nothing")
}

// A triggers_clear that removed triggers says so in its memory.written
// event (store.PayloadTriggersCleared), with the clearing session.
// A clear on a memory with no trigger removed nothing and says nothing.
func TestTriggers_AClearIsRecorded(t *testing.T) {
	ctx := context.Background()
	url, db, _, _ := newServerFiles(t, func(c *mcpserver.Config) { c.Features = config.Features{ToolRules: true} })
	cli := dialClient(t, ctx, url, testKey)
	sess := callJSON(t, ctx, cli, "session_start", map[string]any{"cwd": "/work/demo"})
	w := callJSON(t, ctx, cli, "memory_write", map[string]any{
		"name": "no-make-install", "kind": "gotcha", "description": "d", "body": "b", "triggers": refuseInstallArg,
	})
	id, _ := w["id"].(string)
	callJSON(t, ctx, cli, "memory_write", map[string]any{"name": "plain-rule", "kind": "gotcha", "description": "d", "body": "b"})

	// cleared is each write marked as a clear: its memory, and its session.
	cleared := func() map[string]string {
		t.Helper()
		rows, err := db.QueryContext(ctx, `SELECT item_id, session_id FROM events WHERE kind = ? AND json_extract(payload, ?) IS 1`,
			string(core.EventMemoryWritten), "$."+store.PayloadTriggersCleared)
		require.NoError(t, err)
		defer func() { require.NoError(t, rows.Close()) }()
		out := map[string]string{}
		for rows.Next() {
			var item, session string
			require.NoError(t, rows.Scan(&item, &session))
			out[item] = session
		}
		require.NoError(t, rows.Err())
		return out
	}
	require.Empty(t, cleared(), "writing triggers clears none")

	callJSON(t, ctx, cli, "memory_edit", map[string]any{"name": "no-make-install", "triggers_clear": true})
	callJSON(t, ctx, cli, "memory_edit", map[string]any{"name": "plain-rule", "triggers_clear": true})
	require.Equal(t, map[string]string{id: sess["session_id"].(string)}, cleared(), "the plain memory had nothing to remove")
}
