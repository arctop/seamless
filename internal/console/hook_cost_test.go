package console

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
)

// What failed hook calls cost is said by hook: a briefing, a prompt's memories
// and a command's check are named, and a call that only keeps records is never
// said to have cost an agent anything.
func TestHookCost_SaysWhatAgentsWentWithout(t *testing.T) {
	for _, tc := range []struct {
		by   map[string]int
		want string
	}{
		{map[string]int{"stop": 2, "session-end": 1}, "No agent went without anything: only record-keeping at the end of a turn or a session was skipped"},
		{map[string]int{"session-start": 1}, "1 agent may have started without its briefing"},
		{map[string]int{"session-start": 1, "subagent-start": 1, "user-prompt-submit": 1, "pre-tool-use": 3, "stop": 4},
			"2 agents may have started without their briefing, 1 prompt may have missed the memories it needed, " +
				"3 commands may have run without their tool-time rules check, and 4 skipped only record-keeping"},
		{map[string]int{"": 88}, "88 are from before Seamless recorded which hook failed"},
	} {
		f := store.HookFailures{ByHook: tc.by}
		for _, n := range tc.by {
			f.Calls += n
		}
		require.Equal(t, tc.want, hookCost(f))
	}
}
