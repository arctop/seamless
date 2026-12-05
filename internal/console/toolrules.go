package console

// Tool-time rules (the tool_rules optional feature) in the console: the
// Settings row's data-kept line and chip, a memory's triggers and match count
// on its own page while the feature is on, and the rule.matched event's
// sentence (the Home welcome card's opt-in is welcomeOptInFeatures'). The triggers themselves are written
// by agents (memory_write, memory_edit) or by hand in the memory's file; the
// console only shows them.

import (
	"context"
	"fmt"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// toolRulesKept fills the tool rules row's data-kept line and chip from the
// triggers index. featureDataKept reads only the nav counts, and the triggers
// are counted here, on the Settings page alone.
func (s *Service) toolRulesKept(ctx context.Context, cards []featureCard) []featureCard {
	for i := range cards {
		if cards[i].Key != string(features.ToolRules) {
			continue
		}
		counts, err := store.CountMemoryTriggers(ctx, s.db(ctx))
		if err != nil {
			s.logger.Warn("console: settings trigger count", "error", err)
			return cards
		}
		c := &cards[i]
		c.DataKept, c.Kept = toolRulesDataKept(counts)
		c.Hint = featureHint(c.Blurb, c.WhenOff, c.Kept, c.DataKept)
		c.HintPlain = featureHint(c.Blurb, c.WhenOffPlain, c.Kept, c.DataKept)
	}
	return cards
}

// toolRulesDataKept is the row's data-kept line and chip for counts. Turning
// the feature off deletes no trigger: they stay in the memories' files.
func toolRulesDataKept(counts store.TriggerCounts) (line, chip string) {
	if counts.Triggers == 0 {
		return "No triggers yet.", ""
	}
	return fmt.Sprintf("Data kept: %s on %s; turning this off deletes none of them.",
			plural(counts.Triggers, "trigger", "triggers"), plural(counts.Memories, "memory", "memories")),
		plural(counts.Triggers, "trigger", "triggers") + " kept"
}

// memoryTriggerFact is one of a memory's triggers as its page shows it.
type memoryTriggerFact struct {
	// Label is the trigger in a few words: "Bash: make install (refuse)".
	Label string
	// Skipped is why the index does not apply it, "" when it does.
	Skipped string
}

// fillToolRules adds a memory's triggers and match count to its page while
// tool-time rules are on. Off, the page is what it was before triggers
// existed. A failed read leaves both out, with a warning.
func (s *Service) fillToolRules(ctx context.Context, item *memoryItem, id string) {
	if !features.Enabled(s.effectiveFeatures(ctx), features.ToolRules) {
		return
	}
	rows, err := store.MemoryTriggerRows(ctx, s.db(ctx), id)
	if err != nil {
		s.logger.Warn("console: memory triggers", "id", id, "error", err)
		return
	}
	for _, r := range rows {
		fact := memoryTriggerFact{Skipped: r.Problem}
		switch {
		case r.Position < 0:
			fact.Label = "triggers: unreadable"
		case r.Problem != "":
			fact.Label = fmt.Sprintf("trigger %d: skipped", r.Position+1)
		default:
			fact.Label = fmt.Sprintf("%s: %s (%s)", r.Tool, snippet(r.Command, 60), r.Mode)
		}
		item.Triggers = append(item.Triggers, fact)
	}
	n, err := store.RuleMatchCount(ctx, s.db(ctx), id)
	if err != nil {
		s.logger.Warn("console: memory rule matches", "id", id, "error", err)
		return
	}
	item.RuleMatches = n
}

// ruleMatchedSummary is a rule.matched event's sentence: what the rule did at
// the command. The event never carries the command, so neither does this.
func ruleMatchedSummary(p map[string]any) string {
	tool := payloadStr(p, "tool")
	if tool == "" {
		tool = "tool"
	}
	switch {
	case payloadStr(p, "outcome") == "refused":
		return "rule refused a " + tool + " command"
	case payloadStr(p, "mode") == core.TriggerModeRefuse:
		return "unconfirmed refuse rule warned at a " + tool + " command"
	default:
		return "rule warned at a " + tool + " command"
	}
}
