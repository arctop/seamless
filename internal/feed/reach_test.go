package feed

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// A restricted entry's converse, control or grantable list that changed in
// the config (access.reach_changed) reaches a monitor as the entry's account,
// the list, its projects before and after as keyed hashes (never a slug,
// whatever the project's isolation), counts and what was added and removed;
// a widening reads high, the first start's record low. A converse
// conversation's frames carry reach.
func TestFrames_ReachChanged(t *testing.T) {
	m := testMapper()
	ts := time.Date(2026, 12, 15, 7, 0, 0, 0, time.UTC)
	frame := func(p map[string]any) Frame {
		t.Helper()
		f := m.frame(core.Event{TS: ts, Kind: core.EventAccessReachChanged, Payload: p}, session{})
		require.NoError(t, f.validate())
		raw, err := json.Marshal(f)
		require.NoError(t, err)
		for _, slug := range []string{"example-safe", "example-co-ledger", "example-tracker"} {
			require.NotContains(t, string(raw), slug, "no slug in the clear")
		}
		return f
	}

	f := frame(map[string]any{"entry_account": "_example_dispatch", "list": "converse",
		"old": []any{"example-safe"}, "new": []any{"example-co-ledger", "example-safe", "example-tracker"}})
	require.Equal(t, "config", f.Class)
	require.Equal(t, "access_reach_changed", f.Activity)
	require.Equal(t, "high", f.Severity, "a widening")
	require.Equal(t, "_example_dispatch", f.Fields["entry_account"])
	require.Equal(t, "converse", f.Fields["list"])
	require.Equal(t, 1, f.Fields["old_count"])
	require.Equal(t, 3, f.Fields["new_count"])
	require.Equal(t, 2, f.Fields["added"])
	require.Equal(t, 0, f.Fields["removed"])
	safe := m.keyedRef("example-safe")
	require.Equal(t, safe, f.Fields["old_projects"])
	newRefs := strings.Split(f.Fields["new_projects"].(string), ",")
	require.Len(t, newRefs, 3)
	require.Contains(t, newRefs, safe, "the same project, the same hash")
	require.Contains(t, newRefs, m.keyedRef("example-tracker"), "an open project's slug is hashed here too")

	f = frame(map[string]any{"entry_account": "_example_dispatch", "list": "control",
		"old": []any{"example-co-ledger"}, "new": []any{}})
	require.Equal(t, "medium", f.Severity, "a narrowing")
	require.Equal(t, "", f.Fields["new_projects"])
	require.Equal(t, 1, f.Fields["removed"])

	f = frame(map[string]any{"entry_account": "dispatch@example-laptop", "list": "grantable",
		"old": []any{}, "new": []any{"example-safe"}, "baseline": true})
	require.Equal(t, "low", f.Severity, "the first start's record")
	require.Equal(t, true, f.Fields["baseline"])
	require.True(t, strings.HasPrefix(f.Fields["entry_account"].(string), "h:"), "a relay account's name is hashed")

	// A list too long for one field leaves its counts.
	long := make([]any, 60)
	for i := range long {
		long[i] = "example-project-" + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	f = frame(map[string]any{"entry_account": "_example_dispatch", "list": "converse", "old": []any{}, "new": long})
	require.Equal(t, 60, f.Fields["new_count"])
	require.NotContains(t, f.Fields, "new_projects")
	require.Equal(t, true, f.Fields["truncated"])

	conv := m.frame(core.Event{TS: ts, Kind: core.EventBoardConversationOpened, ProjectSlug: "example-safe",
		Payload: map[string]any{"project": "example-safe", "reach": "converse", "release": false}}, session{})
	require.NoError(t, conv.validate())
	require.Equal(t, "converse", conv.Fields["reach"])
}
