package files

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// The index mirrors each entry's message beside its pattern; an entry whose
// message is not valid keeps its row with the problem, so it is skipped and
// doctor names it, and the memory's other entries still apply.
func TestTriggerRows_Message(t *testing.T) {
	m := core.Memory{Triggers: []core.MemoryTrigger{
		{Tool: core.TriggerToolBash, Command: `make\s+install`, Message: "make install replaces the live daemon"},
		{Tool: core.TriggerToolBash, Command: `git\s+push`, Mode: core.TriggerModeRefuse},
		{Tool: core.TriggerToolBash, Command: `rm\s+-rf`, Message: strings.Repeat("x", core.MaxTriggerMessageBytes+1)},
	}}
	rows := triggerRows(m)
	require.Equal(t, []store.TriggerRow{
		{Position: 0, Tool: "Bash", Command: `make\s+install`, Mode: core.TriggerModeWarn,
			Message: "make install replaces the live daemon"},
		{Position: 1, Tool: "Bash", Command: `git\s+push`, Mode: core.TriggerModeRefuse},
		{Position: 2, Tool: "Bash", Command: `rm\s+-rf`, Message: strings.Repeat("x", core.MaxTriggerMessageBytes+1),
			Problem: "triggers[2].message: the message is 201 bytes; at most 200"},
	}, rows)
}
