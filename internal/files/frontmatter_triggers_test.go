package files

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// Tool-time rules in frontmatter (triggers, the tool_rules feature): a key
// written only when a memory carries one, every entry round-trips as
// written, and a shape this release cannot read stays as it was.

func rulesTriggerSet() []core.MemoryTrigger {
	return []core.MemoryTrigger{
		{Tool: core.TriggerToolBash, Command: `(^|\s)==(\s|$)`, Mode: core.TriggerModeWarn},
		{Tool: core.TriggerToolBash, Command: `git\s+push\s+--force`, Mode: core.TriggerModeRefuse},
		{Tool: core.TriggerToolBash, Command: `rm -rf /`},
	}
}

func TestTriggers_FrontmatterRoundTrip(t *testing.T) {
	m := sampleMemory()
	m.Triggers = rulesTriggerSet()
	content, err := RenderMemory(m)
	require.NoError(t, err)
	require.Contains(t, content, "triggers:\n    - tool: Bash\n")
	require.Contains(t, content, "      mode: refuse\n")
	back, err := ParseMemory(content, MemoryRelPath(m.Project, m.Name))
	require.NoError(t, err)
	require.Equal(t, m.Triggers, back.Triggers)
	require.Empty(t, back.Extra, "a known key, never an unknown one")
	again, err := RenderMemory(back)
	require.NoError(t, err)
	require.Equal(t, content, again, "the rendering is stable")

	// No trigger, no key: a memory without one renders exactly as before.
	plain := sampleMemory()
	pc, err := RenderMemory(plain)
	require.NoError(t, err)
	require.NotContains(t, pc, "triggers")
}

// A pattern that YAML would read as a number or a bool, and a mode left out,
// read back as the text written.
func TestTriggers_ScalarsReadBackAsText(t *testing.T) {
	m := sampleMemory()
	m.Triggers = []core.MemoryTrigger{{Tool: "Bash", Command: "123"}, {Tool: "Bash", Command: "true", Mode: "warn"}}
	content, err := RenderMemory(m)
	require.NoError(t, err)
	back, err := ParseMemory(content, "memory/example-data/x.md")
	require.NoError(t, err)
	require.Equal(t, m.Triggers, back.Triggers)
	require.Equal(t, core.TriggerModeWarn, back.Triggers[0].EffectiveMode(), "no mode is warn")
}

// A file edited by hand: an unknown key in an entry, an unknown tool, a bad
// pattern -- each parses, the memory with it, and a rewrite keeps every key.
func TestTriggers_HandEditedEntriesParseAndRoundTrip(t *testing.T) {
	content := "---\nid: 01RULES\nkind: gotcha\nname: shell-equals\ndescription: d\nproject: example-data\n" +
		"created: 2026-12-05T08:00:00Z\nupdated: 2026-12-05T08:00:00Z\nvalid_from: 2026-12-05T08:00:00Z\n" +
		"invalid_at: null\nsuperseded_by: null\n" +
		"triggers:\n    - tool: Edit\n      command: x\n    - tool: Bash\n      command: '(unclosed'\n" +
		"    - tool: Bash\n      command: ok\n      path: src/**\n      mode: refuse\n" +
		"---\nbody\n"
	m, err := ParseMemory(content, "memory/example-data/shell-equals.md")
	require.NoError(t, err, "a bad trigger never costs the memory its parse")
	require.Len(t, m.Triggers, 3)
	require.Equal(t, "Edit", m.Triggers[0].Tool)
	require.Equal(t, "(unclosed", m.Triggers[1].Command)
	require.Equal(t, map[string]any{"path": "src/**"}, m.Triggers[2].Extra)
	require.Equal(t, core.TriggerModeRefuse, m.Triggers[2].Mode)

	out, err := RenderMemory(m)
	require.NoError(t, err)
	require.Contains(t, out, "      path: src/**\n", "an unknown entry key survives a rewrite")
	back, err := ParseMemory(out, m.FilePath)
	require.NoError(t, err)
	require.Equal(t, m.Triggers, back.Triggers)
}

// A triggers value that is not a list of mappings stays where the release
// before this key kept it -- in Extra -- and is written back as it was.
func TestTriggers_UnreadableShapeStaysInExtra(t *testing.T) {
	for name, value := range map[string]string{
		"scalar":         "triggers: Bash\n",
		"mapping":        "triggers:\n    tool: Bash\n",
		"list of lists":  "triggers:\n    - [Bash, x]\n",
		"nested command": "triggers:\n    - tool: Bash\n      command: [a, b]\n",
	} {
		t.Run(name, func(t *testing.T) {
			content := "---\nid: 01RULES\nkind: gotcha\nname: n\ndescription: d\n" +
				"created: 2026-12-05T08:00:00Z\nupdated: 2026-12-05T08:00:00Z\nvalid_from: 2026-12-05T08:00:00Z\n" +
				"invalid_at: null\nsuperseded_by: null\n" + value + "---\nbody\n"
			m, err := ParseMemory(content, "memory/_global/n.md")
			require.NoError(t, err)
			require.Empty(t, m.Triggers)
			require.True(t, TriggersKeptRaw(m))
			out, err := RenderMemory(m)
			require.NoError(t, err)
			require.Contains(t, out, "triggers:")
			back, err := ParseMemory(out, m.FilePath)
			require.NoError(t, err)
			require.Equal(t, m.Extra, back.Extra, "the value is written back as it was")
		})
	}
}

// Setting triggers replaces a value that parsing kept as written: one key,
// one value.
func TestTriggers_SetTriggersReplaceARawValue(t *testing.T) {
	m := sampleMemory()
	m.Extra = map[string]any{"triggers": "Bash", "aliases": []any{"x"}}
	m.Triggers = rulesTriggerSet()[:1]
	out, err := RenderMemory(m)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(out, "triggers:"))
	back, err := ParseMemory(out, "memory/x/y.md")
	require.NoError(t, err)
	require.Equal(t, m.Triggers, back.Triggers)
	require.Equal(t, map[string]any{"aliases": []any{"x"}}, back.Extra)
}

// The release before this key read a triggers list as an unknown key and
// wrote it back through Extra: what it wrote parses here as the rule it was.
func TestTriggers_PreviousReleaseRewriteReadsBack(t *testing.T) {
	m := sampleMemory()
	m.Extra = map[string]any{"triggers": []any{map[string]any{"tool": "Bash", "command": "make install", "mode": "refuse"}}}
	// Rendered as the previous release did: no Triggers, the list in Extra.
	out, err := RenderMemory(m)
	require.NoError(t, err)
	back, err := ParseMemory(out, "memory/x/y.md")
	require.NoError(t, err)
	require.Equal(t, []core.MemoryTrigger{{Tool: "Bash", Command: "make install", Mode: "refuse"}}, back.Triggers)
	require.False(t, TriggersKeptRaw(back))
}

// A trigger's message is written after its mode, and only when it has one;
// text YAML would read as something else (a colon and space, a #, quotes,
// backticks) reads back as written.
func TestTriggers_MessageRoundTrip(t *testing.T) {
	m := sampleMemory()
	m.Triggers = []core.MemoryTrigger{
		{Tool: core.TriggerToolBash, Command: `seam\s+lock\s+acquire[^|]*\|`, Mode: core.TriggerModeWarn,
			Message: "Piping `seam lock acquire` hides a failed acquire: run it bare # then check 'the list'"},
		{Tool: core.TriggerToolBash, Command: `make\s+install`},
		{Tool: core.TriggerToolBash, Command: `git\s+push`, Message: "- true"},
	}
	content, err := RenderMemory(m)
	require.NoError(t, err)
	require.Contains(t, content, "      mode: warn\n      message: ")
	require.Contains(t, content, "    - tool: Bash\n      command: make\\s+install\n    - tool: Bash\n",
		"an entry without a message has no message key")
	back, err := ParseMemory(content, MemoryRelPath(m.Project, m.Name))
	require.NoError(t, err)
	require.Equal(t, m.Triggers, back.Triggers)
	for _, tr := range back.Triggers {
		require.Empty(t, tr.Extra, "message is a known key")
	}
	again, err := RenderMemory(back)
	require.NoError(t, err)
	require.Equal(t, content, again, "the rendering is stable")
}

// A hand-written message reads tolerantly: null is none, and a value that is
// not text makes the whole value unreadable, as any other key's would, so it
// stays as written in Extra.
func TestTriggers_HandWrittenMessage(t *testing.T) {
	head := "---\nid: 01RULES\nkind: gotcha\nname: shell-equals\ndescription: d\nproject: example-data\n" +
		"created: 2026-12-05T08:00:00Z\nupdated: 2026-12-05T08:00:00Z\nvalid_from: 2026-12-05T08:00:00Z\n" +
		"invalid_at: null\nsuperseded_by: null\n"
	m, err := ParseMemory(head+"triggers:\n    - tool: Bash\n      command: x\n      message: null\n---\nbody\n",
		"memory/example-data/shell-equals.md")
	require.NoError(t, err)
	require.Equal(t, []core.MemoryTrigger{{Tool: "Bash", Command: "x"}}, m.Triggers)

	m, err = ParseMemory(head+"triggers:\n    - tool: Bash\n      command: x\n      message: [a, b]\n---\nbody\n",
		"memory/example-data/shell-equals.md")
	require.NoError(t, err, "the memory parses whatever its triggers hold")
	require.Empty(t, m.Triggers)
	require.True(t, TriggersKeptRaw(m))
}
