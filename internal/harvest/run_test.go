package harvest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// The lines run_test.go builds transcripts from: Claude Code's shapes, with
// only the fields the readings take.

func runPrompt(ts, text string) string {
	return `{"type":"user","timestamp":"` + ts + `","message":{"role":"user","content":` + quote(text) + `}}`
}

// runAssistant is a model message with a usage block; tool names a tool_use
// block ("" for a text-only message) and stop its stop reason.
func runAssistant(id, ts, stop, tool, toolID string) string {
	content := `[{"type":"text","text":"x"}]`
	if tool != "" {
		content = `[{"type":"tool_use","id":"` + toolID + `","name":"` + tool + `","input":{}}]`
	}
	return `{"type":"assistant","timestamp":"` + ts + `","message":{"id":"` + id + `","role":"assistant","model":"claude-x",` +
		`"stop_reason":"` + stop + `","content":` + content + `,"usage":{"input_tokens":1,"output_tokens":1}}}`
}

// runResult is a tool's result; source is its permission decision's source
// ("" for none) and background the background task id it launched ("" for
// none).
func runResult(ts, toolID, source, background string) string {
	extra := ""
	if source != "" {
		extra += `,"permissionDecision":{"decision":"accept","source":"` + source + `"}`
	}
	if background != "" {
		extra += `,"toolUseResult":{"stdout":"","backgroundTaskId":"` + background + `"}`
	}
	return `{"type":"user","timestamp":"` + ts + `","message":{"role":"user","content":[{"type":"tool_result",` +
		`"tool_use_id":"` + toolID + `","content":"ok"}]}` + extra + `}`
}

func runSystem(ts, subtype string) string {
	return `{"type":"system","subtype":"` + subtype + `","timestamp":"` + ts + `"}`
}

func runNotification(ts, toolID, status string) string {
	return runPrompt(ts, "<task-notification>\n<task-id>b1</task-id>\n<tool-use-id>"+toolID+
		"</tool-use-id>\n<status>"+status+"</status>\n<summary>Background command done</summary>\n</task-notification>")
}

func quote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return `"` + r.Replace(s) + `"`
}

// runOf harvests the transcript lines and returns the run time it read.
func runOf(t *testing.T, lines ...string) []core.RunBucket {
	t.Helper()
	h, ok := ClaudeHarvest(writeUsageTranscript(t, lines...))
	require.True(t, ok)
	return h.Run
}

func TestClaudeHarvest_RunTime(t *testing.T) {
	q := func(hhmmss string) string { return "2026-11-20T" + hhmmss + "Z" }
	b := func(hhmm string) core.RunBucket { return core.RunBucket{Bucket: utc(q(hhmm + ":00"))} }
	with := func(r core.RunBucket, secs, bg int) core.RunBucket { r.Seconds, r.Background = secs, bg; return r }

	tests := []struct {
		name  string
		lines []string
		want  []core.RunBucket
	}{
		{
			name: "a turn counts from its prompt to its last line, and the idle before the next prompt does not",
			lines: []string{
				runPrompt(q("09:00:00"), "look"),
				runAssistant("m1", q("09:00:20"), "tool_use", "Bash", "t1"),
				runResult(q("09:00:50"), "t1", "", ""),
				runAssistant("m2", q("09:01:00"), "end_turn", "", ""),
				runSystem(q("09:01:01"), "stop_hook_summary"),
				runSystem(q("09:01:01"), "turn_duration"),
				// An hour open with nothing going on.
				runPrompt(q("10:02:00"), "again"),
				runAssistant("m3", q("10:02:30"), "end_turn", "", ""),
			},
			want: []core.RunBucket{with(b("09:00"), 60, 0), with(b("10:00"), 30, 0)},
		},
		{
			name: "a long tool run counts: its result is the evidence",
			lines: []string{
				runPrompt(q("09:00:00"), "test"),
				runAssistant("m1", q("09:00:10"), "tool_use", "Bash", "t1"),
				runResult(q("09:08:10"), "t1", "config", ""),
				runAssistant("m2", q("09:08:20"), "end_turn", "", ""),
			},
			want: []core.RunBucket{with(b("09:00"), 500, 0)},
		},
		{
			name: "the wait on a person's permission does not count, with the tool's run after it",
			lines: []string{
				runPrompt(q("09:00:00"), "push"),
				runAssistant("m1", q("09:00:10"), "tool_use", "Bash", "t1"),
				runResult(q("09:10:10"), "t1", "user_temporary", ""),
				runAssistant("m2", q("09:10:20"), "end_turn", "", ""),
			},
			want: []core.RunBucket{with(b("09:00"), 20, 0)},
		},
		{
			name: "a question the agent asks the person is a wait too",
			lines: []string{
				runPrompt(q("09:00:00"), "plan it"),
				runAssistant("m1", q("09:00:10"), "tool_use", "AskUserQuestion", "q1"),
				runResult(q("09:30:00"), "q1", "", ""),
				runAssistant("m2", q("09:30:05"), "end_turn", "", ""),
			},
			want: []core.RunBucket{with(b("09:00"), 10, 0), with(b("09:30"), 5, 0)},
		},
		{
			name: "an interruption closes the turn",
			lines: []string{
				runPrompt(q("09:00:00"), "go"),
				runAssistant("m1", q("09:00:30"), "tool_use", "Bash", "t1"),
				runResult(q("09:01:00"), "t1", "", ""),
				runPrompt(q("09:01:05"), "[Request interrupted by user]"),
				// No prompt: nothing reopened it, so this reply's wait is not work.
				runAssistant("m2", q("09:40:00"), "end_turn", "", ""),
			},
			want: []core.RunBucket{with(b("09:00"), 60, 0)},
		},
		{
			name: "a synthetic message closes the turn",
			lines: []string{
				runPrompt(q("09:00:00"), "go"),
				runAssistant("m1", q("09:00:30"), "tool_use", "Bash", "t1"),
				`{"type":"assistant","timestamp":"` + q("09:00:40") + `","message":{"id":"e1","model":"<synthetic>","content":[{"type":"text","text":"API Error"}]}}`,
				runResult(q("09:20:00"), "t1", "", ""),
			},
			want: []core.RunBucket{with(b("09:00"), 30, 0)},
		},
		{
			name: "a message's later lines count after its first one ended the turn",
			lines: []string{
				runPrompt(q("09:00:00"), "go"),
				runAssistant("m1", q("09:00:10"), "end_turn", "", ""),
				runAssistant("m1", q("09:00:12"), "end_turn", "", ""),
			},
			want: []core.RunBucket{with(b("09:00"), 12, 0)},
		},
		{
			name: "a turn split by a quarter-hour lands in both",
			lines: []string{
				runPrompt(q("09:14:00"), "go"),
				runAssistant("m1", q("09:16:30"), "end_turn", "", ""),
			},
			want: []core.RunBucket{with(b("09:00"), 60, 0), with(b("09:15"), 90, 0)},
		},
		{
			name: "a background command counts until it completed, apart from the turns",
			lines: []string{
				runPrompt(q("09:00:00"), "check"),
				runAssistant("m1", q("09:00:10"), "tool_use", "Bash", "t1"),
				runResult(q("09:00:11"), "t1", "", "b1"),
				runAssistant("m2", q("09:00:20"), "end_turn", "", ""),
				runNotification(q("09:05:11"), "t1", "completed"),
				runAssistant("m3", q("09:05:21"), "end_turn", "", ""),
			},
			// Turns: 09:00:00-09:00:20 and 09:05:11-09:05:21. Background:
			// 09:00:11-09:05:11, of which 09:00:20-09:05:11 is its alone.
			want: []core.RunBucket{with(b("09:00"), 321, 291)},
		},
		{
			name: "one that failed counts too",
			lines: []string{
				runPrompt(q("09:00:00"), "check"),
				runAssistant("m1", q("09:00:10"), "tool_use", "Bash", "t1"),
				runResult(q("09:00:10"), "t1", "", "b1"),
				runAssistant("m2", q("09:00:20"), "end_turn", "", ""),
				runNotification(q("09:01:10"), "t1", "failed"),
			},
			want: []core.RunBucket{with(b("09:00"), 70, 50)},
		},
		{
			name: "a killed one never counts: a server left running is no work",
			lines: []string{
				runPrompt(q("09:00:00"), "serve"),
				runAssistant("m1", q("09:00:10"), "tool_use", "Bash", "t1"),
				runResult(q("09:00:10"), "t1", "", "b1"),
				runAssistant("m2", q("09:00:20"), "end_turn", "", ""),
				runNotification(q("11:00:00"), "t1", "killed"),
			},
			want: []core.RunBucket{with(b("09:00"), 20, 0)},
		},
		{
			name: "sidechain lines in the session's transcript are passed over",
			lines: []string{
				runPrompt(q("09:00:00"), "go"),
				runAssistant("m1", q("09:00:10"), "end_turn", "", ""),
				`{"type":"user","isSidechain":true,"timestamp":"` + q("09:30:00") + `","message":{"role":"user","content":"sub"}}`,
				`{"type":"assistant","isSidechain":true,"timestamp":"` + q("09:31:00") + `","message":{"id":"s1","model":"claude-x","stop_reason":"end_turn","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}`,
			},
			want: []core.RunBucket{with(b("09:00"), 10, 0)},
		},
		{
			name: "a compaction is work",
			lines: []string{
				runPrompt(q("09:00:00"), "/compact"),
				runSystem(q("09:01:30"), "compact_boundary"),
				runPrompt(q("09:01:31"), "This session is being continued from a previous conversation."),
				runAssistant("m1", q("09:01:40"), "end_turn", "", ""),
			},
			want: []core.RunBucket{with(b("09:00"), 99, 0)},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, runOf(t, tc.lines...))
		})
	}
}

// A subagent's time joins its session's as a union: one working inside the
// agent's own turn adds nothing, one working while the agent waits adds its
// time, which is no background command's.
func TestClaudeHarvest_RunTimeJoinsTheSubagents(t *testing.T) {
	q := func(hhmmss string) string { return "2026-11-20T" + hhmmss + "Z" }
	path := writeUsageTranscript(t,
		runPrompt(q("09:00:00"), "fan out"),
		runAssistant("m1", q("09:00:10"), "tool_use", "Agent", "a1"),
		runResult(q("09:02:10"), "a1", "", ""),
		runAssistant("m2", q("09:02:20"), "end_turn", "", ""),
	)
	dir := filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	write := func(name string, lines ...string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(strings.Join(lines, "\n")+"\n"), 0o600))
	}
	// Inside the agent's own wait on it: 09:00:15-09:02:05.
	write("agent-a1.jsonl",
		runPrompt(q("09:00:15"), "look"),
		runAssistant("s1", q("09:02:05"), "end_turn", "", ""),
	)
	// In the background, after the agent's turn ended: 09:03:00-09:06:00.
	write("agent-a2.jsonl",
		runPrompt(q("09:03:00"), "keep looking"),
		runAssistant("s2", q("09:04:00"), "tool_use", "Bash", "t9"),
		runResult(q("09:05:50"), "t9", "", ""),
		runAssistant("s3", q("09:06:00"), "end_turn", "", ""),
	)
	h, ok := ClaudeHarvest(path)
	require.True(t, ok)
	require.Equal(t, []core.RunBucket{{Bucket: utc(q("09:00:00")), Seconds: 140 + 180}}, h.Run)
	require.Equal(t, core.RunTotal{Seconds: 320}, core.SumRun(h.Run))
}

// Run time never stands in for usage: a transcript with no model usage
// harvests nothing, ClaudeUsage's rule.
func TestClaudeHarvest_NoUsageIsNoHarvest(t *testing.T) {
	_, ok := ClaudeHarvest(writeUsageTranscript(t, runPrompt("2026-11-20T09:00:00Z", "hi")))
	require.False(t, ok)
	_, ok = ClaudeHarvest("")
	require.False(t, ok)
}
