package retrieve

import (
	"context"
	"errors"

	"github.com/arctop/seamless/internal/core"
)

// PriorWork's group sizes: each is the best few of its kind, so that no kind
// crowds out another. Recall's one ranking would let memories, which both legs
// find, push every trial and task off the page.
const (
	priorGroupMax = 5
	// priorKnowledgeDepth is how deep each leg looks for memories and notes: a
	// decision outranked by everything else about its subject is still found.
	priorKnowledgeDepth = 100
	// priorTrialDepth is how deep the trials are read: the asking lab's own
	// usually match best, and another lab's must be found behind them.
	priorTrialDepth = 200
)

// PriorInput asks PriorWork what is already known about something an agent is
// about to try. Project and Also are its scope, as RecallInput's are.
type PriorInput struct {
	Query   string
	Project string
	Also    []string
	// Lab is the lab that asks: its own matching trials are a group apart from
	// the other labs'.
	Lab string
	// Shown are the ids of trials the caller already has in front of it, left
	// out here.
	Shown map[string]bool
}

// PriorHit is one item of prior work: a recall hit, and for a memory the kind
// that says how binding it is.
type PriorHit struct {
	Hit
	MemoryKind string `json:"memory_kind,omitempty"`
}

// PriorWork is what is already recorded about a subject, by what it is good
// for: what was settled, what was tried and what else is known.
type PriorWork struct {
	// Decisions are the memories that settle something: a decision, a belief
	// refuted, a constraint that binds.
	Decisions []PriorHit `json:"decisions,omitempty"`
	// ThisLab and OtherLabs are trials: the asking lab's own, and every other's.
	ThisLab   []PriorHit `json:"this_lab,omitempty"`
	OtherLabs []PriorHit `json:"other_labs,omitempty"`
	// Knowledge is the other memories, and the notes.
	Knowledge []PriorHit `json:"knowledge,omitempty"`
	// Work is tasks and sessions' findings.
	Work []PriorHit `json:"work,omitempty"`
}

// IDs lists every item shown, for the record of what was surfaced.
func (p PriorWork) IDs() []string {
	var ids []string
	for _, group := range [][]PriorHit{p.Decisions, p.ThisLab, p.OtherLabs, p.Knowledge, p.Work} {
		for _, h := range group {
			ids = append(ids, h.ID)
		}
	}
	return ids
}

// settles reports whether a memory of this kind settles a question, rather than
// informs one.
func settles(kind core.MemoryKind) bool {
	switch kind {
	case core.KindDecision, core.KindRefuted, core.KindConstraint:
		return true
	default:
		return false
	}
}

// PriorWork gathers what is already recorded about in.Query across the whole
// corpus: the check an experiment starts with. It is Recall's search -- its
// scope, its fences, its ranking and boosts -- asked once per half of the
// corpus and grouped, so it never shows an agent anything recall would not.
// Like Recall it applies no relevance floor: the nearest items are returned
// however far they are, each with its source, and the reader judges.
func (s *Service) PriorWork(ctx context.Context, in PriorInput) (PriorWork, error) {
	if in.Query == "" {
		return PriorWork{}, errors.New("retrieve.PriorWork: query is required")
	}
	base := RecallInput{Query: in.Query, Project: in.Project, Also: in.Also, unbudgeted: true}
	if _, _, err := s.recallArgs(ctx, base); err != nil {
		return PriorWork{}, err
	}
	search := func(kinds []string, lexical bool, depth int) ([]Hit, error) {
		in := base
		in.lexical, in.depth = lexical, depth
		// Both legs can fill the depth with different items.
		return s.recallSearch(ctx, in, kinds, 2*depth)
	}

	var out PriorWork
	add := func(group *[]PriorHit, h Hit) {
		if len(*group) < priorGroupMax {
			*group = append(*group, PriorHit{Hit: h, MemoryKind: string(h.memoryKind)})
		}
	}
	known, err := search(core.KnowledgeItemKinds, false, priorKnowledgeDepth)
	if err != nil {
		return PriorWork{}, err
	}
	for _, h := range known {
		if settles(h.memoryKind) {
			add(&out.Decisions, h)
		} else {
			add(&out.Knowledge, h)
		}
	}
	trials, err := search([]string{core.ItemKindTrial}, true, priorTrialDepth)
	if err != nil {
		return PriorWork{}, err
	}
	for _, h := range trials {
		switch {
		case in.Shown[h.ID]:
		case in.Lab != "" && h.Name == in.Lab:
			add(&out.ThisLab, h)
		default:
			add(&out.OtherLabs, h)
		}
	}
	work, err := search([]string{core.ItemKindTask, core.ItemKindSession}, true, recallSourceDepth)
	if err != nil {
		return PriorWork{}, err
	}
	for _, h := range work {
		add(&out.Work, h)
	}
	return out, nil
}
