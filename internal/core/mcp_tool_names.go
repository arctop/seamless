package core

import (
	"slices"
	"strings"
)

// MCPToolNames are the names of every tool Seamless's MCP server can
// register: mcp.Catalog's, in its order, then the warrant tools
// (mcp.WarrantTools). A package the mcp package imports cannot call either,
// so this leaf list stands in for them there; a test in internal/mcp pins it
// to both. The gardener's mishap-trigger pass reads it to tell a Seamless
// tool call a mishap report quotes from a shell command: a Bash trigger never
// sees the former.
var MCPToolNames = []string{
	"session_start", "session_update", "session_end",
	"memory_write", "memory_append", "memory_edit", "memory_read", "memory_delete",
	"recall",
	"notes_create", "notes_read", "notes_update", "notes_edit", "notes_append", "notes_delete",
	"project_list", "project_create",
	"tasks_add", "tasks_update", "tasks_ready", "tasks_list", "tasks_claim", "tasks_release",
	"lab_open", "trial_record", "trial_query",
	"gardener_proposals", "gardener_request", "gardener_split", "gardener_propose", "gardener_apply",
	"capture_url", "usage_summary",
	"favorite_set",
	"locks_list", "locks_declare", "locks_acquire", "locks_release", "locks_land",
	"board_post", "board_read", "board_channel",
	"access_request",
	"warrant_request", "warrant_withdraw", "warrant_list", "warrant_claim", "warrant_receipt", "warrant_catalog",
}

// IsMCPToolName reports whether name names one of Seamless's MCP tools, bare
// (tasks_update) or as an MCP client prefixes it with its server's name
// (Claude Code's mcp__seamless__tasks_update).
func IsMCPToolName(name string) bool {
	if rest, ok := strings.CutPrefix(name, "mcp__"); ok {
		if _, tool, found := strings.Cut(rest, "__"); found {
			name = tool
		}
	}
	return slices.Contains(MCPToolNames, name)
}
