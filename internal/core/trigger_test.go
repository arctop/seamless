package core

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A trigger's message is optional: one line of text, at most
// MaxTriggerMessageBytes. A problem with it names triggers[i].message, and
// the unknown-key refusal lists message among the keys a trigger takes.
func TestValidateTrigger_Message(t *testing.T) {
	base := MemoryTrigger{Tool: TriggerToolBash, Command: `make\s+install`}
	for _, tc := range []struct {
		name, msg, err string
	}{
		{name: "none", msg: ""},
		{name: "one line", msg: "make install replaces the live daemon: run make build instead."},
		{name: "a tab", msg: "make install\treplaces it"},
		{name: "at the bound", msg: strings.Repeat("a", MaxTriggerMessageBytes)},
		{name: "past the bound", msg: strings.Repeat("a", MaxTriggerMessageBytes+1),
			err: "triggers[2].message: the message is 201 bytes; at most 200"},
		{name: "a newline", msg: "first line\nsecond line", err: "triggers[2].message: one line: no line break"},
		{name: "a carriage return", msg: "first line\rsecond", err: "triggers[2].message: one line: no line break"},
		{name: "a control character", msg: "bell\x07", err: "triggers[2].message: no control characters"},
		{name: "invalid UTF-8", msg: "caf\xe9", err: "triggers[2].message: not valid UTF-8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := base
			tr.Message = tc.msg
			_, err := ValidateTrigger(2, tr)
			if tc.err == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, tc.err)
			var te *TriggerError
			require.ErrorAs(t, err, &te)
			require.Equal(t, "triggers[2].message", te.Field)
		})
	}

	// A pattern problem is named before a message problem.
	_, err := ValidateTrigger(0, MemoryTrigger{Tool: TriggerToolBash, Command: "(", Message: "a\nb"})
	require.ErrorContains(t, err, "triggers[0].command")

	_, err = ValidateTrigger(0, MemoryTrigger{Tool: TriggerToolBash, Command: "x", Extra: map[string]any{"path": "src"}})
	require.EqualError(t, err, `triggers[0]: unknown key "path": a trigger takes tool, command, mode, message`)
}

// Seamless's MCP tool names, bare or with a client's server prefix; anything
// else, the seam CLI included, is not one.
func TestIsMCPToolName(t *testing.T) {
	for _, name := range []string{"tasks_update", "session_end", "notes_append", "warrant_catalog", "access_request",
		"mcp__seamless__tasks_update", "mcp__other__memory_write"} {
		require.True(t, IsMCPToolName(name), name)
	}
	for _, name := range []string{"", "seam", "git", "tasks_update.sh", "mcp__seamless__", "mcp__tasks_update",
		"mcp__seamless__git", "Tasks_Update"} {
		require.False(t, IsMCPToolName(name), name)
	}
}
