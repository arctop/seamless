package hooks

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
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
	if reach := h.toolRulesReach(ctx, client, p.SessionID); reach == reachForeign {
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
	project := func() (string, error) { return store.ResolveProjectForCWD(ctx, h.db, host, p.CWD) }
	if home, also, ok := h.conversationScope(ctx, client, p.SessionID); ok {
		project = func() (string, error) { return home, nil }
		answer, err = h.retrieve.ProjectToolRules(ctx, home, also, call)
	} else {
		answer, err = h.retrieve.ToolRules(ctx, host, p.CWD, call)
	}
	if err != nil {
		h.recordHookError(ctx, "tool-rules", client, err)
		writeHookAck(w)
		return
	}
	// A family-shaped restricted account's match counts against its process
	// tree before its text is answered (tree.go).
	if len(answer.Hits) > 0 && h.shaped(ctx) {
		answer = h.treeAnswer(ctx, client, named, call.Tool, answer, project)
	}
	if len(answer.Hits) == 0 {
		writeHookAck(w)
		return
	}
	h.answerMatch(ctx, w, client, p.SessionID, p.ToolName, answer)
}

// toolRulesReach is sessionReachOf within the match's time. For a family-shaped
// restricted account that look-up writes a mark when no start recorded the
// conversation in the caller's process (speaksAs), and a store that takes no
// write would let it use up the time the match needs, so that the command ran
// unchecked: it gets half, and a session it could not judge is foreign.
func (h *Handler) toolRulesReach(ctx context.Context, client Client, externalID string) sessionReach {
	if h.shaped(ctx) {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, h.toolRulesTimeout/2)
		defer cancel()
	}
	reach, _ := h.sessionReachOf(ctx, client, externalID)
	return reach
}

// The line of its own that ends a refusal which could not be recorded against
// the caller's process tree: it stands beside the rule and never in its place.
// Neither says to try again, since the same command is refused again.
const (
	// unrecordedRuleLine: the rule is shown.
	unrecordedRuleLine = "Seamless could not record this answer against this agent's process tree in time. That changes " +
		"nothing about the refusal."
	// withheldRuleLine: a rule is named by its id alone.
	withheldRuleLine = "Seamless could not record this answer against this agent's process tree, so a rule above is named by its " +
		"id alone. memory_read shows it, and records that read itself."
)

// treeAnswer is what a family-shaped restricted account is answered for a
// match, in a call whose own project is project's. A rule of the global scope
// or of a project that is not fenced is no text to record, and is shown
// whatever the store does. For a fenced project's, the answer is recorded
// first (mayRead). When that fails -- one long write on the store's only
// writer is enough, since each hook is a process with a mark of its own to
// write -- a refusal still refuses, with a line of its own that says so:
//
//   - to an agent that holds the project already, all above it too
//     (approval.Marks.AgentHolds), with the rule's name and text: its label
//     counts them whatever is recorded now, and the mark of the processes
//     between is written behind the answer;
//   - to any other tree, with the rule's id alone.
//
// A warning that could not be recorded is only text, and is dropped.
func (h *Handler) treeAnswer(ctx context.Context, client Client, named, tool string, answer retrieve.ToolRulesAnswer, project func() (string, error)) retrieve.ToolRulesAnswer {
	const hook = "pre-tool-use"
	fenced := map[string]bool{}
	for _, hit := range answer.Hits {
		// A project that cannot be judged counts as fenced.
		if is, err := store.Fenced(ctx, h.db, hit.Project); is || err != nil {
			fenced[hit.Project] = true
		}
	}
	if len(fenced) == 0 {
		return answer
	}
	home, err := project()
	if err != nil {
		h.recordHookError(ctx, "tree-mark-project", client, err, "hook", hook)
	} else {
		// The write leaves a fifth of the match's time for the read below.
		wctx, cancel := context.WithTimeout(ctx, h.markBudget(ctx))
		recorded := h.mayRead(wctx, client, named, home, hook)
		cancel()
		if recorded {
			return answer
		}
		if answer.Refused && h.marks.AgentHolds(ctx, home) {
			h.recordBehind(ctx, func(ctx context.Context) {
				if _, err := h.marks.Read(ctx, home, conversationOf(client, named)); err != nil {
					h.recordHookError(ctx, "tree-mark-behind", client, err, "hook", hook)
				}
			})
			answer.Text += "\n" + unrecordedRuleLine
			return answer
		}
	}
	withheld := func(hit retrieve.ToolRuleHit) bool { return fenced[hit.Project] }
	byID := slices.ContainsFunc(answer.Hits, func(hit retrieve.ToolRuleHit) bool { return hit.Refuses && withheld(hit) })
	answer = answer.Withholding(tool, withheld)
	if byID {
		answer.Text += "\n" + withheldRuleLine
	}
	return answer
}

// markBudget is how long treeAnswer waits for its mark: what is left of ctx,
// less a fifth of the match's whole time.
func (h *Handler) markBudget(ctx context.Context) time.Duration {
	left := h.toolRulesTimeout
	if dl, ok := ctx.Deadline(); ok {
		left = time.Until(dl)
	}
	return left - h.toolRulesTimeout/5
}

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
