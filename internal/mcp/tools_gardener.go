package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/store"
)

func gardenerProposalsTool() mcp.Tool {
	return mcp.NewTool("gardener_proposals", hintRead(),
		mcp.WithDescription("List pending gardener proposals (merge/consolidate duplicate memories, archive stale memories, write a monthly session digest, reproject a memory to another project, rekind a memory to a different kind, set up a project split, abandon a never-approved captured plan, fold a stranded captured plan into the composition that carries its steps, write a memory agents keep searching for in vain, fix an error agents keep hitting, settle a ready task nobody has touched in months, settle a composed plan that stalled or never got steps, or add a warn trigger to a memory agents' mishap reports keep naming). Review, then apply, dismiss or hide each with gardener_apply. Read-only."),
		mcp.WithString("kind", enumOf(store.ProposalKinds), mcp.Description("filter by proposal kind (default: all pending)")),
	)
}

func (s *Server) handleGardenerProposals(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	kind := argString(req, "kind")
	// A session in a locked project is refused at the lock rather than judged
	// as global (callerScope) and handed a filtered, plausible listing.
	if b, ok := s.lockedBinding(ctx); ok {
		return errResult("gardener_proposals", s.lockedScopeRefusal(ctx, b.project))
	}
	proposals, err := store.PendingProposals(ctx, s.cfg.DB, kind)
	if err != nil {
		return errResult("gardener_proposals", err)
	}
	// The listing is the leak surface: a proposal row has no project column, but
	// its payload carries names, descriptions and similarity scores out of every
	// project it touches. Drop what this caller may not read -- silently, since a
	// withheld count would itself report how much a fenced project has going on.
	visible, err := gardener.NewProposalFence(s.cfg.DB, s.callerScope(ctx)).Filter(ctx, proposals)
	if err != nil {
		return errResult("gardener_proposals", err)
	}
	for _, p := range visible {
		s.showProposalStamps(ctx, p)
	}
	out := map[string]any{"proposals": visible, "count": len(visible)}
	// With the owner's switch off, the listing says so, so an agent reviews
	// and reports rather than offering to apply what gardener_apply refuses.
	// On (the default) the answer is exactly what it was before the switch.
	if barred, _ := s.gardenerAgentsBarred(ctx); barred {
		out["agentsMayApply"] = false
		out["note"] = gardenerProposalsBarredNote
	}
	return jsonResult(out)
}

// showProposalStamps narrows the provenance stamps a listed proposal's payload
// records to the ones the caller may be told about, as memory_read does for a
// memory's own (putStamps): a stamp names another project, and the listing's
// fence judges only the projects the proposal is about. A value that does not
// read as stamps is left out whole.
func (s *Server) showProposalStamps(ctx context.Context, p store.Proposal) {
	if _, stamped := p.Payload[mayContainKey]; !stamped {
		return
	}
	stamps, err := gardener.ProposalStamps(p)
	if err != nil {
		s.logger.Warn("mcp: gardener_proposals: a proposal's provenance stamps are unreadable; left out", "id", p.ID, "error", err)
	}
	delete(p.Payload, mayContainKey)
	putStamps(ctx, p.Payload, stamps, payloadText(p.Payload, "project"))
}

func gardenerApplyTool() mcp.Tool {
	return mcp.NewTool("gardener_apply", hintOverwrite(),
		mcp.WithDescription("Resolve a gardener proposal. action=apply carries out the effect (archive -> retire the memory; merge -> supersede the older by the newer; consolidate -> write a unified memory superseding its sources; digest -> save the summary as a note; reproject -> move the memory to another project; rekind -> reclassify the memory's kind in place; split -> create the child/shared projects, link the family, parent the children, retire the source; memory_wanted -> open a task to write the missing memory; tool_error -> open a task to fix the recurring error; merge_plans -> retag a stranded captured plan's notes onto the plan that holds the steps and settle the capture as merged; stale_task -> drop the task, or mark it done when commits name it; settle_plan -> drop a stalled plan's open steps, or mark an empty plan's note abandoned; add_trigger -> add the drafted warn trigger to the memory). A proposal whose memory has gone inactive or gained a trigger, or whose task or plan was claimed, touched or closed, since it was raised is settled as dismissed instead, with the reason under settled. Rejecting has two strengths: action=dismiss discards this proposal and the evidence behind it, so a pattern that keeps recurring is raised again later; action=hide blocks the pattern permanently, so no recurrence re-raises it. Prefer dismiss unless the suggestion is wrong in principle rather than wrong for now. Both are reversible by the owner from the console. The owner can switch agents' applying off (gardener.agents_may_apply): gardener_proposals then says so, and this tool refuses apply, dismiss and hide alike, leaving every decision to the owner on the console."),
		mcp.WithString("id", mcp.Required(), mcp.Description("proposal id (ULID)")),
		mcp.WithString("action", enumOf(gardener.Decisions), mcp.Description("apply (default), dismiss (until it recurs), or hide (forever)")),
	)
}

func (s *Server) handleGardenerApply(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	// The gardener's queue is the owner's curation: applying, dismissing or
	// hiding a proposal changes what every session is briefed with. A
	// restricted account reviews (gardener_proposals) and is refused here
	// before the proposal is loaded, so the answer says nothing about the id
	// it named.
	if account := access.AccountOf(ctx); account != "" {
		return errResult("gardener_apply", ownerCurationRefusal(account,
			"resolving a gardener proposal (apply, dismiss or hide) is the owner's curation", gardenerCurationRemedy))
	}
	// The owner's switch, read now, so a change on Settings applies without a
	// restart. Refused before the proposal is loaded, like the account rule,
	// so the answer says nothing about the id it named.
	if barred, why := s.gardenerAgentsBarred(ctx); barred {
		return errResult("gardener_apply", errors.New(why))
	}
	id := argString(req, "id")
	if id == "" {
		return errResult("gardener_apply", errors.New("id is required"))
	}
	if s.cfg.Gardener == nil {
		return errResult("gardener_apply", errors.New("gardener is not configured on this server"))
	}
	// The proposal is loaded here rather than left to Apply/Dismiss because the
	// fence needs the payload to know which projects the row is about at all.
	p, ok, err := store.ProposalByID(ctx, s.cfg.DB, id)
	if err != nil {
		return errResult("gardener_apply", err)
	}
	if !ok {
		return errResult("gardener_apply", fmt.Errorf("no proposal with id %q", id))
	}
	if err := s.fenceProposal(ctx, p); err != nil {
		return errResult("gardener_apply", err)
	}
	// Who decides is recorded with the decision (resolved_by) and on its
	// event: this call's session, by name.
	ctx = s.gardenerActor(ctx)
	action := argString(req, "action")
	if action == "" {
		action = gardener.DecisionApply
	}
	switch action {
	case gardener.DecisionApply:
		// Write screening, when on: an agent's apply that retires a constraint,
		// changes a briefing-injected kind from a session marked as having read
		// outside text, lands text that fails a screen, or (tool-time rules on
		// too) changes a memory that carries a refuse trigger is held, and the
		// proposal stays pending until the owner releases it. The owner applying
		// it on the console's Gardener screen is the other way through.
		var jd judged
		var screened bool
		var session string
		if s.screeningOn(ctx) && p.Status == store.ProposalPending {
			session = s.boundSession(ctx)
			// A proposal filed through gardener_propose by a session that
			// carried the outside-text mark is that session's change, whoever
			// applies it: the mark rides on the proposal (handleGardenerPropose).
			marked, _ := p.Payload[gardener.PayloadOutsideText].(bool)
			hold, j, sc, herr := s.judgeGardenerApply(ctx, p, session, marked || s.sessionTainted(ctx, session))
			if herr != nil {
				return errResult("gardener_apply", herr)
			}
			jd, screened = j, sc
			if hold != nil {
				if screened {
					s.recordScreened(ctx, "gardener_apply", hold.ItemKind, firstNonEmpty(hold.ItemID, p.ID), hold.Project,
						session, hold.MemoryKind, jd)
				}
				return heldResult(*hold, map[string]any{"id": id, "kind": p.Kind})
			}
		}
		result, err := s.cfg.Gardener.Apply(ctx, id)
		if err != nil {
			return errResult("gardener_apply", err)
		}
		if screened {
			s.recordScreened(ctx, "gardener_apply", gardenerItemKind(p.Kind), p.ID, payloadText(p.Payload, "project"),
				session, core.MemoryKind(payloadText(p.Payload, "kind")), jd)
		}
		return jsonResult(result)
	case gardener.DecisionDismiss:
		if err := s.cfg.Gardener.Dismiss(ctx, id); err != nil {
			return errResult("gardener_apply", err)
		}
		return jsonResult(map[string]any{"id": id, "status": store.ProposalDismissed})
	case gardener.DecisionHide:
		if err := s.cfg.Gardener.Hide(ctx, id); err != nil {
			return errResult("gardener_apply", err)
		}
		return jsonResult(map[string]any{"id": id, "status": store.ProposalHidden})
	default:
		return errResult("gardener_apply", fmt.Errorf("invalid action %q: valid values are %s",
			action, strings.Join(gardener.Decisions, ", ")))
	}
}

// gardenerAgentsBarred reports whether the owner's switch keeps agents from
// resolving proposals now (gardener.agents_may_apply, effective), and why, in
// the owner-curation words a restricted account is refused in. Switches that
// cannot be read bar them: deciding nothing is the safe answer. Without a
// gardener there is nothing to resolve, and nothing to bar.
func (s *Server) gardenerAgentsBarred(ctx context.Context) (bool, string) {
	if s.cfg.Gardener == nil {
		return false, ""
	}
	sw, err := s.cfg.Gardener.Switches(ctx)
	if err != nil {
		s.logger.Warn("mcp: the gardener switches could not be read; refusing agents' decisions", "error", err)
		return true, gardenerAgentsRefusal("whether agents may resolve gardener proposals could not be read, so none is resolved here")
	}
	if sw.AgentsMayApply {
		return false, ""
	}
	return true, gardenerAgentsRefusal("the owner has switched agents' applying off (gardener.agents_may_apply), " +
		"so resolving a gardener proposal (apply, dismiss or hide) is the owner's curation")
}

// gardenerProposalsBarredNote is what gardener_proposals adds while agents
// may not resolve proposals.
const gardenerProposalsBarredNote = "The owner has switched agents' applying off (gardener.agents_may_apply): " +
	"gardener_apply refuses apply, dismiss and hide. Review these and tell the owner what you would decide; " +
	"the owner resolves them on the console's Gardener screen."

// gardenerAgentsRefusal is the switch's refusal, in ownerCurationRefusal's
// shape: who it is not open to, the rule, and what is left.
func gardenerAgentsRefusal(rule string) string {
	return "not open to agents: " + rule + " -- " + gardenerCurationRemedy
}

// gardenerActor names this call's session as the one deciding
// (gardener.AgentActor): the bound session's name, the single ambient one's
// when no binding names it (the same best-effort attribution a memory's
// source_session gets), or "agent" when neither does.
func (s *Server) gardenerActor(ctx context.Context) context.Context {
	return gardener.WithActor(ctx, gardener.AgentActor(s.boundSessionName(ctx)))
}

// gardenerItemKind is the corpus kind a content-landing proposal writes.
func gardenerItemKind(kind string) string {
	if kind == store.ProposalDigest {
		return core.ItemKindNote
	}
	return core.ItemKindMemory
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
