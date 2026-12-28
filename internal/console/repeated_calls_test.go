package console

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
)

// A line of repeats reads as what it counts, on the Interactions feed and
// among a session's events, and System's calls in 24 hours count every call it
// stands for.
func TestRepeatedCalls_ReadAsWhatTheyCount(t *testing.T) {
	since := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	e := core.Event{Kind: core.EventToolRepeated, Payload: map[string]any{"tool": "tasks_list", "repeats": float64(20),
		"args": map[string]any{"id": "T1"}, "since": core.FormatTime(since), "until": core.FormatTime(since.Add(10 * time.Minute))}}
	require.True(t, isInteraction(e))
	require.Contains(t, interactionKinds, core.EventToolRepeated)
	row := toInteractionRow(e, nil)
	require.Equal(t, "tasks_list", row.Label)
	require.Equal(t, "asked 20 more times, same answer, over 10 minutes", row.Summary)
	require.Contains(t, row.Request, "T1")
	require.Equal(t, "tool", volCategory(string(e.Kind)))
	require.Equal(t, "asked 1 more time, same answer", repeatedWords(map[string]any{"repeats": float64(1)}))
	// A live row's event was never stored, so its numbers are Go's own.
	require.Equal(t, "asked 3 more times, same answer", repeatedWords(map[string]any{"repeats": 3}))
	require.EqualValues(t, 12, toInteractionRow(core.Event{Kind: core.EventToolCall, Payload: map[string]any{"tool": "recall",
		"duration_ms": int64(12)}}, nil).DurationMS)
	require.Equal(t, "captured plan p (iter 2)", eventSummary(core.Event{Kind: core.EventPlanCaptured, Payload: map[string]any{"basename": "p", "iteration": 2}}))
	require.Equal(t, "new record: calls (40)", eventSummary(core.Event{Kind: core.EventRecordBroken, Payload: map[string]any{"label": "calls", "n": 40}}))

	db, svc := newTestService(t)
	ctx := context.Background()
	rec := events.NewRecorder(db)
	now := time.Now().UTC()
	for _, ev := range []core.Event{
		{TS: now, Kind: core.EventToolCall, Payload: map[string]any{"tool": "tasks_list"}},
		{TS: now, Kind: core.EventToolRepeated, Payload: map[string]any{"tool": "tasks_list", "repeats": 118}},
		{TS: now.Add(-25 * time.Hour), Kind: core.EventToolRepeated, Payload: map[string]any{"tool": "tasks_list", "repeats": 50}},
	} {
		_, err := rec.Record(ctx, ev)
		require.NoError(t, err)
	}
	for _, p := range svc.systemData(ctx, now.Add(time.Second)).Parts {
		if p.ID == "mcp" {
			require.Equal(t, "119", p.Hero.Value)
			return
		}
	}
	require.Fail(t, "System has no MCP part")
}
