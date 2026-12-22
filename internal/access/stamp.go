package access

import "context"

// Stamp is one provenance stamp a write carries (plan fenced-sessions P6):
// the item may contain content from Project, which the conversation holds,
// cleared into the item's project by Via Ref -- the flow's record as the
// store named it (an approval's kind and id, or the conversation's own
// session for a fenced home's native flow). It names a project and an
// approval, never content, and it judges nothing.
type Stamp struct {
	Project, Via, Ref string
}

// ViaStandingFlow is the Via of a stamp a fenced family's standing flow
// clears (core.StampViaFlow, the same word): its Ref is the flow's id.
const ViaStandingFlow = "flow"

// Stamps returns the stamps a write into dest carries: one for every label
// entry other than dest, named by the flow that clears it into dest. A write
// into dest is cleared only when each of them is cleared (Cleared), so for a
// write that lands the list is complete. An entry the family rule clears
// (dest is a member of that family, fences.go) gets none: a write inside one
// family carries no stamp. A family's entry with no approved flow into dest
// was cleared by the family's open standing flow into it, which names it
// (ViaStandingFlow): the one way family content leaves without an approval.
// Nil for an empty label, the global scope, a legacy judged state and the
// zero value: with isolation.requests off nothing is stamped.
func (g Grants) Stamps(dest string) []Stamp {
	if !g.judged || dest == "" || len(g.label) == 0 {
		return nil
	}
	var out []Stamp
	for _, p := range g.label {
		// The family rule first: a compartment's grant into its own family
		// lists a flow for the family's label too, which needed none.
		if p == dest || g.topo.familyClears(p, dest) {
			continue
		}
		if i, found := g.flowIndex(p, dest); found {
			f := g.flows[i]
			out = append(out, Stamp{Project: p, Via: f.Via, Ref: f.Ref})
			continue
		}
		if family, ok := FamilyOfLabel(p); ok {
			if id, found := g.topo.standingFlowInto(family, dest); found {
				out = append(out, Stamp{Project: p, Via: ViaStandingFlow, Ref: id})
			}
		}
	}
	return out
}

// StampsFor is Grants.Stamps for the state ctx carries: nil when it carries
// none (isolation.requests off, or a request no conversation identifies).
func StampsFor(ctx context.Context, dest string) []Stamp {
	g, ok := GrantsFrom(ctx)
	if !ok {
		return nil
	}
	return g.Stamps(dest)
}
