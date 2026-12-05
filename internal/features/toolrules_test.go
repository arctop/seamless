package features

import (
	"slices"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

// Tool-time rules: an optional feature with a hook cost and no tool of its
// own, after the Diary in the Settings order.
func TestRegistry_ToolRulesEntry(t *testing.T) {
	f, ok := Get(ToolRules)
	require.True(t, ok)
	require.Equal(t, Key("tool_rules"), f.Key)
	require.Equal(t, "Tool-time rules", f.Label)
	require.NotEmpty(t, f.Blurb)
	require.LessOrEqual(t, utf8.RuneCountInString(f.Line), lineMax)
	require.Empty(t, f.Tools, "tool rules own no MCP tool: they add an argument to two")
	require.Empty(t, f.NavIDs, "no screen of their own")
	require.Empty(t, f.RoutePrefixes)
	require.Equal(t, []string{
		"the triggers argument of memory_write and memory_edit",
		"a memory's triggers and match count on its page",
	}, f.Surfaces, "each in-page surface registers its owner-facing phrase")
	require.Empty(t, f.Skill)
	require.False(t, f.Default, "optional features ship off")

	reg := Registry()
	diary := slices.IndexFunc(reg, func(f Feature) bool { return f.Key == Diary })
	rules := slices.IndexFunc(reg, func(f Feature) bool { return f.Key == ToolRules })
	require.Greater(t, rules, diary, "registered after the Diary")

	require.False(t, Enabled(config.Features{}, ToolRules))
	require.True(t, Enabled(config.Features{ToolRules: true}, ToolRules))
	require.Equal(t, HiddenTools(config.Features{}), HiddenTools(config.Features{ToolRules: true}),
		"turning tool rules on shows and hides no agent tool")
}
