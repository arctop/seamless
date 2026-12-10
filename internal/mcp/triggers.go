package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/store"
)

// Tool-time rules (the tool_rules optional feature): memory_write and
// memory_edit take a triggers argument, memory_edit a triggers_clear, and
// memory_read returns a memory's triggers, all only while the feature is on.
//
// Off, the arguments do not exist, and the switch is live like every feature
// toggle: exposedTools lists both tools without them (offerTriggers), and
// validateMiddleware judges a call against the same schema (liveToolSchema),
// so an argument sent anyway is refused as an unknown parameter, word for word
// as it was before triggers existed. Catalog keeps them, so the reference
// documents them and says when they are offered. A memory's triggers live in
// its file whether the feature is on or off: a rewrite carries them over
// (handleMemoryWrite), and turning the feature off deletes none.

// The arguments' names.
const (
	triggersParam      = "triggers"
	triggersClearParam = "triggers_clear"
)

// triggerParams are the arguments each tool takes only while tool-time rules
// are on.
var triggerParams = map[string][]string{
	"memory_write": {triggersParam},
	"memory_edit":  {triggersParam, triggersClearParam},
}

// triggersArgDesc documents the triggers argument on both tools.
var triggersArgDesc = fmt.Sprintf("Tool-time rules: patterns over the Bash commands agents run. When a Bash "+
	"command matches one, Claude Code shows the agent this memory (its name, kind, and the trigger's message, else "+
	"the memory's description) with what came of the command -- its result, or another hook's refusal -- or, for "+
	"mode refuse on a memory the owner confirmed, refuses the command before it runs; on any other memory refuse "+
	"acts as warn. Each is {tool: Bash, command: an RE2 regular expression of at most %d bytes, mode: warn|refuse "+
	"(default warn), message: one line of at most %d bytes saying what is wrong with the command and what to do "+
	"instead (optional)}; at most %d. Replaces every trigger the memory has; omit to leave them untouched (an empty "+
	"list reads as absent). Offered only while tool-time rules are on", core.MaxTriggerPatternBytes,
	core.MaxTriggerMessageBytes, core.MaxMemoryTriggers)

// triggersClearArgDesc documents memory_edit's triggers_clear argument.
const triggersClearArgDesc = "true removes every trigger the memory has: the only way to clear them, since an " +
	"empty triggers list reads as absent. Offered only while tool-time rules are on"

// triggersItemSchema is the JSON Schema of one trigger.
func triggersItemSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tool": map[string]any{
				"type": "string", "enum": core.TriggerTools,
				"description": "the agent tool the trigger watches; this release matches Bash only",
			},
			"command": map[string]any{
				"type":        "string",
				"description": "an RE2 regular expression matched against the Bash command, anywhere in it unless anchored",
			},
			"mode": map[string]any{
				"type": "string", "enum": core.TriggerModes,
				"description": "warn (the default) shows the memory beside the result; refuse refuses the command, on a memory the owner confirmed only",
			},
			"message": map[string]any{
				"type": "string",
				"description": fmt.Sprintf("optional: the one line, at most %d bytes, the agent is shown when this trigger "+
					"matches, in place of the memory's description: what is wrong with the command and what to do instead",
					core.MaxTriggerMessageBytes),
			},
		},
		"required": []string{"tool", "command"},
	}
}

// withTriggersParam declares the triggers argument.
func withTriggersParam() mcp.ToolOption {
	return mcp.WithArray(triggersParam, mcp.Items(triggersItemSchema()), mcp.Description(triggersArgDesc))
}

// withTriggersClearParam declares memory_edit's triggers_clear argument.
func withTriggersClearParam() mcp.ToolOption {
	return mcp.WithBoolean(triggersClearParam, mcp.Description(triggersClearArgDesc))
}

// toolRulesOn reports whether tool-time rules are on for this request.
func (s *Server) toolRulesOn(ctx context.Context) bool {
	return features.Enabled(s.effectiveFeatures(ctx), features.ToolRules)
}

// offerTriggers is the live tool list's half: while tool-time rules are off,
// memory_write and memory_edit are listed without their trigger arguments.
// Every other tool, and both while the feature is on, pass unchanged.
func (s *Server) offerTriggers(ctx context.Context, tools []mcp.Tool) []mcp.Tool {
	if !slices.ContainsFunc(tools, func(t mcp.Tool) bool { return triggerParams[t.Name] != nil }) || s.toolRulesOn(ctx) {
		return tools
	}
	out := make([]mcp.Tool, len(tools))
	for i, t := range tools {
		for _, p := range triggerParams[t.Name] {
			t = withoutParam(t, p)
		}
		out[i] = t
	}
	return out
}

// liveToolSchema is validateMiddleware's half: the schema a call is judged
// against, without the trigger arguments while tool-time rules are off.
func (s *Server) liveToolSchema(ctx context.Context, name string, schema mcp.ToolInputSchema) mcp.ToolInputSchema {
	params := triggerParams[name]
	if len(params) == 0 || s.toolRulesOn(ctx) {
		return schema
	}
	t := mcp.Tool{InputSchema: schema}
	for _, p := range params {
		t = withoutParam(t, p)
	}
	return t.InputSchema
}

// triggersArg reads the triggers argument: present reports whether it was
// sent, and a list that fails core.ValidateTriggers is an error naming the
// field, before anything is written.
func (s *Server) triggersArg(ctx context.Context, req mcp.CallToolRequest) (triggers []core.MemoryTrigger, present bool, err error) {
	if !argPresent(req, triggersParam) {
		return nil, false, nil
	}
	if !s.toolRulesOn(ctx) {
		// Unreachable: validateMiddleware judged the call against the schema
		// without the argument. Kept so a handler never writes one anyway.
		return nil, false, fmt.Errorf("unknown parameter %q: tool-time rules are off", triggersParam)
	}
	raw := argObjects(req, triggersParam)
	out := make([]core.MemoryTrigger, 0, len(raw))
	for i, m := range raw {
		var t core.MemoryTrigger
		for key, v := range m {
			str, ok := v.(string)
			switch key {
			case "tool", "command", "mode", "message":
				if !ok {
					return nil, true, fmt.Errorf("invalid triggers: triggers[%d].%s: expected a string, got %s; nothing was written",
						i, key, jsonTypeName(v))
				}
			}
			switch key {
			case "tool":
				t.Tool = str
			case "command":
				t.Command = str
			case "mode":
				t.Mode = str
			case "message":
				t.Message = str
			default:
				if t.Extra == nil {
					t.Extra = map[string]any{}
				}
				t.Extra[key] = v
			}
		}
		out = append(out, t)
	}
	if err := core.ValidateTriggers(out); err != nil {
		return nil, true, fmt.Errorf("invalid triggers: %w; nothing was written", err)
	}
	return out, true, nil
}

// triggersClearArg reads memory_edit's triggers_clear.
func (s *Server) triggersClearArg(ctx context.Context, req mcp.CallToolRequest) (bool, error) {
	if !argPresent(req, triggersClearParam) {
		return false, nil
	}
	if !s.toolRulesOn(ctx) {
		return false, fmt.Errorf("unknown parameter %q: tool-time rules are off", triggersClearParam)
	}
	return argBool(req, triggersClearParam, false), nil
}

// errTriggersAndClear refuses a memory_edit that both sets and clears.
var errTriggersAndClear = errors.New("pass triggers or triggers_clear, not both: triggers replaces every trigger, triggers_clear removes them all")

// triggersNote is the write's answer about a refuse trigger on the memory it
// landed: one takes effect only on content the owner confirmed, which this
// memory's is not, so the refuse warns. Only write screening records a
// confirmation: on, an agent's write that leaves a refuse trigger is held and
// the owner's release confirms it (judgeMemoryWrite), so a write that lands
// unconfirmed here changed nothing a confirmation covers, and the owner
// confirms the memory on its console page; off, nothing can confirm it. ""
// when the memory carries no refuse trigger, or the owner's confirmation of
// exactly this content stands.
func (s *Server) triggersNote(ctx context.Context, mem core.Memory) string {
	if !core.HasRefuseTrigger(mem.Triggers) || !s.toolRulesOn(ctx) {
		return ""
	}
	if s.cfg.Retrieve != nil && s.cfg.Retrieve.MemoryProvenance(ctx, []core.Memory{mem})[mem.ID].OwnerConfirmed {
		return ""
	}
	if !s.screeningOn(ctx) {
		return "a refuse trigger takes effect only on content the owner confirmed, and only write screening " +
			"records a confirmation: it is off here, so this one warns"
	}
	return "a refuse trigger takes effect only on content the owner confirmed, and this memory's is not: it warns " +
		"until the owner confirms it with Confirm this content on its console page"
}

// putTriggers adds a memory's triggers to memory_read's answer while
// tool-time rules are on: the list as the file holds it (an entry's message
// when it has one), and each entry the index skipped with why.
func (s *Server) putTriggers(ctx context.Context, out map[string]any, mem core.Memory) {
	// No triggers in the file, so none in the index either: nothing to say,
	// and nothing to look up.
	if len(mem.Triggers) == 0 && !files.TriggersKeptRaw(mem) {
		return
	}
	if !s.toolRulesOn(ctx) {
		return
	}
	if len(mem.Triggers) > 0 {
		list := make([]map[string]any, 0, len(mem.Triggers))
		for _, t := range mem.Triggers {
			entry := map[string]any{"tool": t.Tool, "command": t.Command, "mode": t.EffectiveMode()}
			if t.Message != "" {
				entry["message"] = t.Message
			}
			list = append(list, entry)
		}
		out[triggersParam] = list
	}
	rows, err := store.MemoryTriggerRows(ctx, s.cfg.DB, mem.ID)
	if err != nil {
		s.logger.Warn("mcp: memory_read trigger problems", "id", mem.ID, "error", err)
		return
	}
	var skipped []string
	for _, r := range rows {
		if r.Problem != "" {
			skipped = append(skipped, r.Problem)
		}
	}
	if len(skipped) > 0 {
		out["triggers_skipped"] = skipped
	}
}
