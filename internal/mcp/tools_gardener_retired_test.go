package mcp_test

import (
	"context"
	"encoding/json"
	"regexp"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	mcpserver "github.com/arctop/seamless/internal/mcp"
)

// retiredGardenerTools asked a chat model for proposals; gardener_propose files
// the same ones from exact operations.
var retiredGardenerTools = []string{"gardener_request", "gardener_split"}

// Both are gone with no tombstone: tools/list and the catalog have
// neither, whatever features are on, and a session whose client still holds
// the old list gets "not found", as for any tool that does not exist.
func TestRetiredGardenerTools_AreNotThere(t *testing.T) {
	ctx := context.Background()
	url, _ := newServerCfg(t, func(c *mcpserver.Config) {
		c.Features = config.Features{Research: true, RepoLocks: true, MessageBoard: true}
	})
	cli := dialClient(t, ctx, url, testKey)
	listed := listedTools(t, ctx, cli)
	require.Len(t, listed, mcpserver.ToolCount)
	require.Contains(t, listed, "gardener_propose")

	catalog := map[string]bool{}
	for _, tool := range mcpserver.Catalog() {
		catalog[tool.Name] = true
	}
	for _, name := range retiredGardenerTools {
		require.NotContains(t, listed, name)
		require.False(t, catalog[name], name)
		_, err := cli.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{
			Name: name, Arguments: map[string]any{"request": "tidy", "source": "demo"},
		}})
		require.ErrorContains(t, err, "not found", name)
	}
}

// No tool's text sends an agent to a tool that is not there: every gardener_*
// word in a name, a description or a schema is a tool of the catalog, in the
// owner's words and in a restricted account's.
func TestToolText_NamesNoMissingGardenerTool(t *testing.T) {
	known := map[string]bool{}
	for _, tool := range mcpserver.Catalog() {
		known[tool.Name] = true
	}
	word := regexp.MustCompile(`\bgardener_[a-z]+\b`)
	check := func(who string, tools []mcp.Tool) {
		seen := 0
		for _, tool := range tools {
			raw, err := json.Marshal(tool)
			require.NoError(t, err)
			for _, name := range word.FindAllString(string(raw), -1) {
				seen++
				require.True(t, known[name], "%s, %s: its text names %s, which is no tool", who, tool.Name, name)
			}
		}
		require.NotZero(t, seen, who)
	}
	check("the catalog", mcpserver.Catalog())

	r := newKARig(t, kaOpts{})
	for who, cli := range map[string]interface {
		ListTools(context.Context, mcp.ListToolsRequest) (*mcp.ListToolsResult, error)
	}{"the owner": r.owner, "a restricted account": r.agent} {
		res, err := cli.ListTools(r.ctx, mcp.ListToolsRequest{})
		require.NoError(t, err)
		check(who, res.Tools)
	}
}

// "all" names every project to no tool: each one that takes a project refuses
// the word, and the refused writes register no project of that name.
func TestAllIsNoProjectAnywhere(t *testing.T) {
	ctx := context.Background()
	url, _ := newServerCfg(t, func(c *mcpserver.Config) { c.Features = config.Features{Research: true} })
	cli := dialClient(t, ctx, url, testKey)
	for tool, args := range map[string]map[string]any{
		"memory_write":     {"name": "x", "kind": "reference", "description": "d", "body": "b"},
		"memory_read":      {"name": "x"},
		"notes_create":     {"title": "x", "body": "b"},
		"tasks_add":        {"title": "x"},
		"tasks_ready":      {},
		"tasks_list":       {},
		"trial_record":     {"lab": "x", "title": "x"},
		"recall":           {"query": "x"},
		"capture_url":      {"url": "https://example.com/"},
		"session_start":    {},
		"gardener_propose": {"ops": []any{map[string]any{"op": "archive", "target": "x"}}},
	} {
		args["project"] = "all"
		isErr, text := callErr(t, ctx, cli, tool, args)
		require.True(t, isErr, tool)
		require.Contains(t, text, `"all" is reserved`, tool)
	}
	require.Empty(t, projectSlugs(callJSON(t, ctx, cli, "project_list", nil)))
}
