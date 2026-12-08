package access

import (
	"slices"

	"github.com/arctop/seamless/internal/config"
)

// A warrant executor's clearance (plan family-fences-board-warrants R5, WR1
// Q3): whether a requested warrant may reach its executor before the owner
// signs it -- and run unsigned when its action is automatic -- is the
// clearance rule itself, not a check of its own. The executor is a
// destination, ExecutorDestination(name), that a warrant is written into
// (kind warrant), and the executor's configured cleared_for is the owner's
// standing approval of flows into it: a family label as that family's
// standing flow of kind warrant, a project slug as a flow out of that
// project. The conversation's label must be cleared into the destination,
// entry by entry, exactly as for any write (Grants.ClearedKind).

// ExecutorDestinationPrefix opens the clearance destination of the warrants
// addressed to an executor: "executor:<name>". A project slug never holds ':'
// (validate.Name), so it names no project, and no approval or standing flow
// the store holds names it.
const ExecutorDestinationPrefix = "executor:"

// ExecutorDestination is the clearance destination of the warrants addressed
// to executor name.
func ExecutorDestination(name string) string { return ExecutorDestinationPrefix + name }

// flowViaClearedFor is the Via of a flow ClearsExecutor reads out of an
// executor's cleared_for.
const flowViaClearedFor = "cleared_for"

// ClearsExecutor reports whether the conversation g judges may send executor
// name a warrant before a signature: the destination ExecutorDestination(name)
// is cleared for everything g holds, for a write of kind FlowKindWarrant, with
// clearedFor -- the executor's cleared_for entries -- read as standing flows
// into it (a family label as its family's, a project slug as a flow out of
// that project). An empty label is cleared for anything, as for any write; a
// plain member's content is its family's (its label entry is family:F), so
// only family:F clears it, and a compartment needs its own slug and its
// family's label.
//
// g must be a judged conversation (Judged; HeldGrants judges one from what is
// known of it): any other state clears nothing, failing closed, and so does a
// name that is no executor's.
func (g Grants) ClearsExecutor(name string, clearedFor []string) bool {
	if !g.judged || !config.ValidWarrantName(name) {
		return false
	}
	dest := ExecutorDestination(name)
	h := g
	h.topo = g.topo.clone()
	h.flows = slices.Clone(g.flows)
	for _, entry := range clearedFor {
		if family, ok := FamilyOfLabel(entry); ok {
			h.topo.Flows = append(h.topo.Flows, StandingFlow{Family: family, To: dest, Kinds: []string{FlowKindWarrant}})
			continue
		}
		if entry != "" {
			h.flows = append(h.flows, Flow{From: entry, To: dest, Via: flowViaClearedFor})
		}
	}
	slices.SortStableFunc(h.flows, compareFlows)
	h.flows = slices.CompactFunc(h.flows, func(a, b Flow) bool { return compareFlows(a, b) == 0 })
	return h.ClearedKind(dest, FlowKindWarrant)
}

// HeldGrants judges a conversation known only by the fenced projects it
// holds: held, normalized through topo, with no grant, no flow and no home.
// It is for a surface that applies the clearance rule to a conversation the
// request carries no judged state for -- isolation.requests off, a principal
// no process chain holds -- from what it does know of it: the warrant
// service, from the requesting session's own project.
func HeldGrants(held []string, topo Topology) Grants {
	return Grants{judged: true}.withConversation(Conversation{Label: held, Topology: topo})
}

// WithHeld returns g, a judged conversation, also holding the fenced
// projects held, normalized through its topology. Any other state comes back
// unchanged.
func (g Grants) WithHeld(held ...string) Grants {
	if !g.judged || len(held) == 0 {
		return g
	}
	out := g
	out.label = append(slices.Clone(g.label), g.topo.Normalize(held)...)
	slices.Sort(out.label)
	out.label = slices.Compact(out.label)
	return out
}
