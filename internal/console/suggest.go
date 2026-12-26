package console

import (
	"context"
	"strings"

	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/store"
)

// A waiting suggestion, shown on its subject (plan:console-next S5).
//
// A proposal about a memory, a task or a plan waits on Review, and the owner
// meets its subject elsewhere first: on the Plans board, in the Tasks list,
// on the memory's own page. So the subject's page says that a suggestion
// waits and why, and decides it in passing: Apply and Dismiss post to the
// proposal's own routes (POST /console/gardener/{id}/apply and /dismiss, the
// owner's hands while agents may not apply), with return= naming the page,
// and the answer lands back on it with the notice and its Undo.
//
// How a page draws it:
//
//	sugg := s.suggestionsFor(ctx, ids)        // once a page, for all its rows
//	row.Suggest = sugg[row.ID].At(back)       // nil when nothing waits
//	{{template "suggest-on" .Suggest}}        // proposals_shared.html
//
// ids are the subjects the page shows: a memory's, a note's or a task's id,
// and suggestPlanKey(project, slug) for a plan.

// suggestion is one waiting proposal as its subject's page shows it.
type suggestion struct {
	// ID is the proposal's, and Href its evidence on Review.
	ID   string
	Href string
	// Title says what is suggested ("Archive memory"), as the proposal's
	// row in the decision history reads; Why is why, in one sentence.
	Title string
	Why   string
	// Apply offers the decision here. It is false for a proposal that is
	// decided on Review alone: one whose apply cannot be undone, one that
	// takes a choice (which memory a merge keeps), and a move, whose fence
	// marks take a read this one statement does not make.
	Apply bool
	// CanAct mirrors the queue's: a daemon with no gardener offers nothing
	// to press.
	CanAct bool
	// Return is the page the decision lands back on (At).
	Return string
}

// At names the page a decision made on this suggestion returns to: the page
// that draws it, with its row's #anchor where it has one. A nil suggestion
// stays nil, so a caller need not ask first.
func (sg *suggestion) At(back string) *suggestion {
	if sg == nil {
		return nil
	}
	c := *sg
	c.Return = back
	return &c
}

// suggestPlanKey is a plan as suggestionsFor's ids name it: plans have no id
// of their own, and a slug is a plan in one project.
func suggestPlanKey(project, slug string) string {
	return "plan:" + project + "/" + slug
}

// suggestApplies are the kinds a subject's page may apply in passing: each
// can be undone, acts on its one subject, and asks for no choice.
var suggestApplies = map[string]bool{
	store.ProposalArchive:     true,
	store.ProposalStaleTask:   true,
	store.ProposalSettlePlan:  true,
	store.ProposalAbandonPlan: true,
	store.ProposalShipPlan:    true,
	store.ProposalMergePlans:  true,
	store.ProposalAddTrigger:  true,
}

// suggestSubjects names what a proposal is about, as suggestionsFor's ids
// name it. A kind with no subject of its own (a recurring error, a search
// that found nothing, a digest, a split) names none.
func suggestSubjects(p store.Proposal, c proposalCard) []string {
	var out []string
	add := func(ids ...string) {
		for _, id := range ids {
			if id != "" {
				out = append(out, id)
			}
		}
	}
	switch p.Kind {
	case store.ProposalArchive, store.ProposalReproject, store.ProposalRelocate, store.ProposalRekind, store.ProposalStaleTask:
		add(payloadStr(p.Payload, "id"))
	case store.ProposalMerge:
		if c.Keep != nil && c.Drop != nil {
			add(c.Keep.ID, c.Drop.ID)
		}
	case store.ProposalConsolidate:
		for _, src := range c.Sources {
			add(src.ID)
		}
	case store.ProposalAddTrigger:
		if c.AddTrigger != nil {
			add(c.AddTrigger.MemoryID)
		}
	case store.ProposalAbandonPlan, store.ProposalShipPlan, store.ProposalMergePlans:
		// A captured plan is its note, and a plan by its slug.
		add(payloadStr(p.Payload, "id"))
		if slug := payloadStr(p.Payload, "slug"); slug != "" {
			add(suggestPlanKey(payloadStr(p.Payload, "project"), slug))
		}
	case store.ProposalSettlePlan:
		add(payloadStr(p.Payload, "note"))
		if slug := payloadStr(p.Payload, "slug"); slug != "" {
			add(suggestPlanKey(payloadStr(p.Payload, "project"), slug))
		}
	}
	return out
}

// suggestionsFor reads the waiting suggestions about the subjects a page
// shows, by subject (ids: see the file's comment). It is one statement
// whatever the number of rows: the pending proposals, through the request's
// handle, so a locked project's proposal is absent as it is on Review. A
// subject two proposals name gets the newest. A failed read costs the
// suggestions, never the page.
func (s *Service) suggestionsFor(ctx context.Context, ids []string) map[string]*suggestion {
	if len(ids) == 0 {
		return nil
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	pending, err := store.PendingProposals(ctx, s.db(ctx), "")
	if err != nil {
		s.logger.Warn("console: suggestions on their subjects", "error", err)
		return nil
	}
	out := map[string]*suggestion{}
	for _, p := range pending { // newest first: the first one named wins
		var sg *suggestion
		card := proposalCardOf(p)
		for _, subject := range suggestSubjects(p, card) {
			if !want[subject] || out[subject] != nil {
				continue
			}
			if sg == nil {
				// Who filed it is named on Review; here "an agent" does,
				// with no read of the session (the one-statement rule).
				if gardener.IsAgentActor(payloadStr(p.Payload, gardener.PayloadProposedBy)) {
					card.FiledBy = "an agent"
				}
				card.summarize(p)
				sg = &suggestion{
					ID: p.ID, Href: "/console/gardener/" + p.ID, Title: card.RowTitle,
					Why:    strings.TrimSpace(card.Why),
					Apply:  suggestApplies[p.Kind] && card.CanUndoApply && p.Kind != store.ProposalSplit,
					CanAct: s.cfg.Gardener != nil,
				}
			}
			out[subject] = sg
		}
	}
	return out
}
