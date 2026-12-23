package hooks

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/retrieve"
)

// Tool-time rules (the tool_rules optional feature): Claude Code's PreToolUse
// hook, on Bash and Monitor. Before a call that runs a shell line, `seam hook
// pre-tool-use` forwards it here, and the line is matched against the triggers
// of the memories in the session's scope (retrieve.ToolRules):
//
//   - off, a client other than Claude Code, a call that carries no shell line
//     (preToolPayload.shellLine), no trigger in scope, or no match: the plain
//     ack, so Claude Code runs the call as it would have;
//   - a warn: additionalContext with one <seam-rule> block per matched memory
//     (at most retrieve.ToolRulesMaxShown), which Claude Code hands the agent
//     with what came of the command: its result when it ran, or another
//     PreToolUse hook's refusal when one blocked it;
//   - a refuse on a memory the owner confirmed: permissionDecision
//     deny, the same blocks and what to do as the reason. A refuse wins over a
//     warn.
//
// Every failure answers the plain ack: a hook never blocks the agent's call
// for a fault of Seamless's own.

// ToolRulesHookTimeout bounds the daemon's own work for one call. It is
// half the seam hook's deadline for the event (cmd/seam hook.go
// hookToolDeadline, whose test pins the two): a call the matcher cannot answer
// this fast runs unchecked rather than late. It is the daemon's bound;
// Config.ToolRulesTimeout replaces it.
const ToolRulesHookTimeout = 500 * time.Millisecond

// preToolPayload is the tolerant shape of the PreToolUse request body: the
// fields the matcher reads.
type preToolPayload struct {
	SessionID string `json:"session_id"`
	CWD       string `json:"cwd"`
	ToolName  string `json:"tool_name"`
	ToolInput struct {
		Command string `json:"command"`
	} `json:"tool_input"`
}

// shellLine is the shell line the call carries, "" for none: its input's
// command, whichever of Claude Code's own tools runs it, so that one line gets
// one answer from them all. An MCP tool's command is its server's to read, so
// it is none; so is a command that is missing or no text.
func (p preToolPayload) shellLine() string {
	if strings.HasPrefix(p.ToolName, "mcp__") {
		return ""
	}
	return p.ToolInput.Command
}

// preToolUse answers PreToolUse (POST /api/hooks/pre-tool-use).
func (h *Handler) preToolUse(w http.ResponseWriter, r *http.Request) {
	if !verifyBearer(r, h.apiKey) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	client, ok := requireRequestClient(w, r)
	if !ok {
		return
	}
	body := readHookBody(w, r)
	ctx, cancel := context.WithTimeout(r.Context(), h.toolRulesTimeout)
	defer cancel()
	// Off, the plain ack, before anything else is read or written. Codex has
	// no PreToolUse hook in its pinned contract, and no installer wires one.
	if client != ClientClaudeCode || h.retrieve == nil || !h.featureOn(ctx, features.ToolRules) {
		writeHookAck(w)
		return
	}
	var p preToolPayload
	_ = json.Unmarshal(body, &p) //nolint:errcheck // tolerant: a decode error leaves p zero, which matches nothing
	p.SessionID = namespacedExternalID(r, p.SessionID)
	line := p.shellLine()
	if strings.TrimSpace(line) == "" {
		writeHookAck(w)
		return
	}
	// A session the caller may not act on is matched by its cwd alone, as a
	// prompt's recall is; a locked cwd matches nothing.
	named := p.SessionID
	if reach, _ := h.sessionReachOf(ctx, client, p.SessionID); reach == reachForeign {
		p.SessionID = ""
	}
	host := identityFromRequest(r).Host
	if amb, found := h.ambientRow(ctx, client, p.SessionID); found {
		host = amb.Host
	}
	// The triggers for tool Bash read every shell line; the event names the
	// tool that carried this one.
	call := retrieve.ToolCall{Tool: core.TriggerToolBash, Input: line}
	var (
		answer retrieve.ToolRulesAnswer
		err    error
	)
	readable := func() bool { return h.mayReadCWD(ctx, client, named, host, p.CWD, "pre-tool-use") }
	if home, also, ok := h.conversationScope(ctx, client, p.SessionID); ok {
		readable = func() bool { return h.mayRead(ctx, client, named, home, "pre-tool-use") }
		answer, err = h.retrieve.ProjectToolRules(ctx, home, also, call)
	} else {
		answer, err = h.retrieve.ToolRules(ctx, host, p.CWD, call)
	}
	if err != nil {
		h.recordHookError(ctx, "tool-rules", client, err)
		writeHookAck(w)
		return
	}
	if len(answer.Hits) == 0 {
		writeHookAck(w)
		return
	}
	// A family-shaped restricted account's match counts against its process
	// tree before its text is answered (tree.go). Unrecorded, a refusal still
	// refuses, without the text; a warning is only text, and is dropped.
	if !readable() {
		if !answer.Refused {
			writeHookAck(w)
			return
		}
		answer.Text = unreadRuleReason
	}
	h.answerMatch(ctx, w, client, p.SessionID, p.ToolName, answer)
}

// unreadRuleReason refuses a command whose matching rule may not be shown.
const unreadRuleReason = "Seamless: a rule of this project refuses this command. Its text could not be recorded against " +
	"this agent's process tree, so it is not shown: try again, or tell the owner."

// answerMatch answers a matched call, then records it: a rule.matched event
// for each memory named, and the injection. The answer goes out first, so the
// warning or the refusal reaches the agent at once, whatever the store's
// writer is doing; the records are written behind it (recordBehind), on a
// context detached from ctx's end, so they still land when the match spent
// the budget or `seam hook` gave up on the call, and a write that fails is a
// hook.error. They are writes under way that serve waits for before the
// database closes.
func (h *Handler) answerMatch(ctx context.Context, w http.ResponseWriter, client Client, externalSessionID, tool string, answer retrieve.ToolRulesAnswer) {
	prepared := prepareHookContext(client, answer.Text)
	writeToolRulesResponse(w, prepared, answer.Refused)
	if h.events == nil {
		return
	}
	h.recordBehind(ctx, func(ctx context.Context) {
		sessionID, project, bare := h.eventRef(ctx, client, externalSessionID)
		h.recordRuleMatches(ctx, client, tool, answer, sessionID, project)
		// The text reaches the agent either way -- beside the result, or as
		// the refusal's reason -- so it is recorded as an injection like every
		// other surface's: injected-token totals stay true. Hook pre-tool-use
		// carries no utility weight (closed-loop-utility-signal-contract): a
		// rule shown at a command is exposure, not a query.
		h.recordInjectionAt(ctx, "pre-tool-use", client, externalSessionID, "", prepared, ruleHitIDs(answer.Hits),
			sessionID, project, bare)
	})
}

// writeToolRulesResponse writes a matched call's answer: the blocks as
// additionalContext for a warn, or a deny with them as its reason.
func writeToolRulesResponse(w http.ResponseWriter, prepared preparedHookContext, refused bool) {
	out := &hookSpecificOutput{HookEventName: "PreToolUse", AdditionalContext: prepared.content}
	if refused {
		out.AdditionalContext = ""
		out.PermissionDecision = "deny"
		out.PermissionDecisionReason = prepared.content
	}
	w.Header().Set("Content-Type", "application/json")
	//nolint:errcheck // see writePreparedHookResponse: the response is already committed.
	_ = json.NewEncoder(w).Encode(hookResponse{Continue: true, SuppressOutput: true, HookSpecificOutput: out})
}

// recordRuleMatches records one rule.matched event per memory the answer
// named, filed under sessionID and project: the tool, the trigger's mode, and
// what came of it. Never the command: it can hold a secret. It runs inside
// answerMatch's write, on that write's context.
func (h *Handler) recordRuleMatches(ctx context.Context, client Client, tool string, answer retrieve.ToolRulesAnswer, sessionID, project string) {
	for _, hit := range answer.Hits {
		outcome := "warned"
		if answer.Refused && hit.Refuses {
			outcome = "refused"
		}
		if _, err := h.events.Record(ctx, core.Event{
			Kind: core.EventRuleMatched, SessionID: sessionID, ProjectSlug: project, ItemID: hit.MemoryID,
			Payload: map[string]any{
				"item_ids": []string{hit.MemoryID}, "tool": strings.ToLower(tool),
				"mode": hit.Mode, "outcome": outcome,
			},
		}); err != nil {
			h.recordHookError(ctx, "record-rule-matched", client, err)
		}
	}
}

// ruleHitIDs are the named memories' ids, in the answer's order.
func ruleHitIDs(hits []retrieve.ToolRuleHit) []string {
	ids := make([]string, len(hits))
	for i, hit := range hits {
		ids[i] = hit.MemoryID
	}
	return ids
}
