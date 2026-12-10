package files

import (
	"strconv"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// triggerRows is what memory_triggers holds for m: one row per entry of its
// triggers, in list order. An entry that does not validate (core.
// ValidateTrigger: an unknown tool or key, a pattern that is empty, too long
// or not RE2) keeps its row with the problem, so doctor can name it, and the
// matcher never applies it; entries past core.MaxMemoryTriggers are skipped
// the same way. A triggers value that is not a list at all (kept in Extra) is
// one row at position -1. The memory itself is indexed whatever its triggers
// hold: a bad rule costs the rule, never the memory.
func triggerRows(m core.Memory) []store.TriggerRow {
	var rows []store.TriggerRow
	if TriggersKeptRaw(m) {
		rows = append(rows, store.TriggerRow{Position: -1,
			Problem: "triggers: not a list of entries (each a mapping with tool, command, an optional mode and an optional message)"})
	}
	for i, t := range m.Triggers {
		row := store.TriggerRow{Position: i, Tool: t.Tool, Command: t.Command, Mode: t.Mode, Message: t.Message}
		switch _, err := core.ValidateTrigger(i, t); {
		case i >= core.MaxMemoryTriggers:
			row.Problem = "triggers: more than " + strconv.Itoa(core.MaxMemoryTriggers) +
				" entries; this one is past the last applied"
		case err != nil:
			row.Problem = err.Error()
		default:
			row.Mode = t.EffectiveMode()
		}
		rows = append(rows, row)
	}
	return rows
}
