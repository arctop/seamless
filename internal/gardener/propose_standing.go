package gardener

// What stands in the way of an operation beyond the memories it names: a move
// or a split of the same thing that was proposed before (moveLog, priorSplit),
// a memory of the same name where the operation would write one (nameFree,
// proposePlan.claimName), another operation of the call that empties the
// project it writes into (proposePlan.claimProject), and the links a split's
// setup would make (checkSplitLinks, which applySplit asks again before its
// first write).

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// moveRow is one reproject ever filed, as far as a later move of the same
// memory is judged by it.
type moveRow struct{ to, status string }

// moveLog is every reproject ever filed, by the id of the memory it moves.
//
// A move is judged by its rows and not by the dedup key alone, for two
// reasons. A row filed before the key named the destination carries only
// "reproject:<id>", and one the owner retargeted on the console carries the
// key of where it was going before: the payload's "to" says what each of them
// really asked. And an applied move is no standing no: the memory went where
// it said, so asking for it again is possible only once the memory is
// somewhere else, which is a new question.
type moveLog map[string][]moveRow

func (s *Service) loadMoves(ctx context.Context) (moveLog, error) {
	rows, err := store.ProposalsOfKind(ctx, s.db, store.ProposalReproject)
	if err != nil {
		return nil, err
	}
	log := moveLog{}
	for _, p := range rows {
		log.add(payloadString(p.Payload, "id"), payloadString(p.Payload, "to"), p.Status)
	}
	return log, nil
}

func (l moveLog) add(id, to, status string) { l[id] = append(l[id], moveRow{to: to, status: status}) }

// skipNote says why a move of the memory id to project to is not filed, as
// the words that follow the move's name, or "" when it is free to be asked:
//
//   - a pending move of the memory holds, whatever its destination: a memory
//     has one open move at a time;
//   - a dismissed or hidden move holds for its own destination and no other;
//   - an applied move holds nothing. While the memory is still where it put
//     it, the same move is refused before this is asked ("is already in
//     project"), so reaching here means the memory was moved since.
func (l moveLog) skipNote(id, to string) string {
	note := ""
	for _, m := range l[id] {
		switch {
		case m.status == store.ProposalPending && m.to == to:
			return "is already proposed and waits for review"
		case m.status == store.ProposalPending:
			// The destination is not named: the caller may not be able to read
			// it (the note on ids in ProposeOps).
			note = "is not filed: another move of that memory waits for review, and a memory has one open move at a time"
		case m.to == to && m.status != store.ProposalApplied && note == "":
			note = "was already decided (dismissed or hidden), so it is not raised again"
		}
	}
	return note
}

// leaving reports whether a pending move takes the memory id out of project.
func (l moveLog) leaving(id, project string) bool {
	return slices.ContainsFunc(l[id], func(m moveRow) bool {
		return m.status == store.ProposalPending && m.to != project
	})
}

// claimName records that operation i writes a memory called name in project
// and refuses a second one of the same call: the first of two to be applied
// takes the name, and the other could not be applied any more.
func (p *proposePlan) claimName(i int, project, name string) error {
	key := [2]string{project, name}
	if first, dup := p.names[key]; dup {
		return fmt.Errorf("ops[%d] already writes a memory named %q in %s, and a project holds one memory of a name",
			first, name, projectLabel(project))
	}
	p.names[key] = i
	return nil
}

// claimProject records that operation i writes into project and refuses it
// when another operation of the call splits that project: the setup retires
// it, so what is written there would be left behind in it.
func (p *proposePlan) claimProject(i int, project string) error {
	for op, source := range p.splits {
		if source == project && op != i {
			return fmt.Errorf("ops[%d] splits %s, which retires it: write into one of the split's projects instead", op, project)
		}
	}
	if _, ok := p.into[project]; !ok {
		p.into[project] = i
	}
	return nil
}

// nameFree refuses a move of m into project to when another memory holds its
// name there: the apply writes one file per name, so it could only fail. An
// inactive memory holds its name too.
//
// The refusal says something about a memory the caller did not name, so it is
// made only to a caller that may read the destination. For any other the move
// is accepted as it stands -- a refusal in neutral words would be the same
// answer to whoever probes for names -- and the apply tells the owner.
func (s *Service) nameFree(ctx context.Context, plan *proposePlan, m core.Memory, to string) error {
	clash, found, err := store.MemoryByNameIncludingInvalid(ctx, s.db, to, m.Name)
	if err != nil {
		return faulted(err)
	}
	if !found || clash.ID == m.ID {
		return nil
	}
	if ok, rerr := plan.mayRead(ctx, to); rerr != nil {
		return faulted(rerr)
	} else if !ok {
		return nil
	}
	if clash.Active() {
		return fmt.Errorf("%s already has an active memory named %q (%s), so %s could not be moved there: merge the two "+
			"instead, or write it under another name first and move that one", to, m.Name, clash.ID, memoryLabel(m))
	}
	return fmt.Errorf("the name %q is still held by a superseded or archived memory in %s (%s), so %s could not be moved "+
		"there: write it under another name first and move that one", m.Name, to, clash.ID, memoryLabel(m))
}

// pendingConsolidateOf reports whether a consolidation other than key already
// waits to write a memory called name in project. Applying one of the two
// takes the name, and the other could not be applied any more.
func (s *Service) pendingConsolidateOf(ctx context.Context, project, name, key string) (bool, error) {
	pending, err := store.PendingProposals(ctx, s.db, store.ProposalConsolidate)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(pending, func(p store.Proposal) bool {
		return payloadString(p.Payload, "key") != key &&
			payloadString(p.Payload, "project") == project && payloadString(p.Payload, "name") == name
	}), nil
}

// priorSplit is the split setup that already stands for source: the one that
// waits, else the one that was applied, else the newest one that was decided
// against. found is false when source was never proposed for a split.
func (s *Service) priorSplit(ctx context.Context, source string) (prior store.Proposal, found bool, err error) {
	rows, err := store.ProposalsOfKind(ctx, s.db, store.ProposalSplit)
	if err != nil {
		return store.Proposal{}, false, err
	}
	rank := func(status string) int {
		switch status {
		case store.ProposalPending:
			return 2
		case store.ProposalApplied:
			return 1
		}
		return 0
	}
	for _, p := range rows { // newest first
		if payloadString(p.Payload, "source_project") != source {
			continue
		}
		if !found || rank(p.Status) > rank(prior.Status) {
			prior, found = p, true
		}
	}
	return prior, found, nil
}

// splitTopology is the projects a split's setup makes and how it links them.
type splitTopology struct {
	children []string // in the payload's order
	shared   string   // "" without a shared parent
	family   string
}

// splitTopologyOf reads a setup's payload. The family is named after the
// shared parent, or after the source when there is none.
func splitTopologyOf(payload map[string]any) splitTopology {
	t := splitTopology{
		shared: payloadString(payloadMap(payload, "shared"), "slug"),
		family: payloadString(payload, "family"),
	}
	for _, c := range payloadList(payload, "children") {
		if slug := payloadString(c, "slug"); slug != "" {
			t.children = append(t.children, slug)
		}
	}
	if t.family == "" {
		t.family = t.shared
	}
	if t.family == "" {
		t.family = payloadString(payload, "source_project") + "-split"
	}
	return t
}

// projects is every project the setup makes, the shared parent last.
func (t splitTopology) projects() []string {
	out := slices.Clone(t.children)
	if t.shared != "" {
		out = append(out, t.shared)
	}
	return out
}

// same reports whether two setups make the same projects in the same roles.
func (t splitTopology) same(o splitTopology) bool {
	a, b := slices.Clone(t.children), slices.Clone(o.children)
	slices.Sort(a)
	slices.Sort(b)
	return t.shared == o.shared && slices.Equal(a, b)
}

// splitAgain judges a split of source against the setup that already stands
// for it (priorSplit). A setup is filed once per source, so a second call only
// adds moves, and those must go to projects the first setup makes: a move into
// any other would leave its memory in a project nothing creates, links or
// lists. It returns nil when the call's moves may be filed beside that setup.
func (s *Service) splitAgain(ctx context.Context, plan *proposePlan, source string, prior store.Proposal, want splitTopology) error {
	had := splitTopologyOf(prior.Payload)
	switch prior.Status {
	case store.ProposalPending:
		if had.same(want) {
			return nil
		}
		into, err := s.splitInto(ctx, plan, had)
		if err != nil {
			return err
		}
		return fmt.Errorf("a split of %s %s already waits for review: file this one with the same children and shared "+
			"project, or have that one decided first", source, into)
	case store.ProposalApplied:
		if had.same(want) {
			return nil
		}
		into, err := s.splitInto(ctx, plan, had)
		if err != nil {
			return err
		}
		return fmt.Errorf("%s was already split %s, and a project is split once: move the memories still in it with "+
			"reproject, into any project that exists (project_create makes a new one)", source, into)
	}
	return fmt.Errorf("a split of %s was already decided against (dismissed or hidden), so it is not raised again: make "+
		"the projects with project_create and move the memories with reproject, or ask the owner to put that split back "+
		"in the queue (Undo on the console's Gardener screen)", source)
}

// splitInto names the projects of a setup the caller did not file, for a
// refusal, or says "into other projects" when it may not read all of them.
func (s *Service) splitInto(ctx context.Context, plan *proposePlan, t splitTopology) (string, error) {
	for _, slug := range t.projects() {
		if ok, err := plan.mayRead(ctx, slug); err != nil {
			return "", faulted(err)
		} else if !ok {
			return "into other projects", nil
		}
	}
	into := "into " + strings.Join(t.children, ", ")
	if t.shared != "" {
		into += " (shared: " + t.shared + ")"
	}
	return into, nil
}

// checkSplitTarget refuses a split into slug when it is a project the split
// could not link or fill: a fenced one, which stands alone, or a retired one,
// which an earlier split emptied. A project that does not exist yet passes.
func (s *Service) checkSplitTarget(ctx context.Context, slug string) (core.Project, error) {
	fence, err := store.FenceOf(ctx, s.db, slug)
	if err != nil {
		return core.Project{}, faulted(err)
	}
	if fence.Family != "" || fence.Outer.FencesOutbound() {
		return core.Project{}, fmt.Errorf("%w: split target %s is fenced -- a split's projects are linked as a family, and an "+
			"isolated project stands alone", ErrIsolatedProject, slug)
	}
	p, _, err := store.ProjectBySlug(ctx, s.db, slug)
	if err != nil {
		return core.Project{}, faulted(err)
	}
	if p.Retired() {
		return core.Project{}, fmt.Errorf("split target %s is retired (an earlier split emptied it): choose another slug", slug)
	}
	return p, nil
}

// checkSplitLinks refuses a setup whose projects could not be linked as it
// says, or only by overwriting a link that is there: an applied split cannot
// be undone from the console. Both the filing and the apply ask it, the apply
// before its first write, so a setup is never half made. What an earlier,
// interrupted apply of the same setup already made passes.
func (s *Service) checkSplitLinks(ctx context.Context, t splitTopology) error {
	for _, slug := range t.projects() {
		p, err := s.checkSplitTarget(ctx, slug)
		if err != nil {
			return err
		}
		if t.shared != "" && slug != t.shared && p.ParentSlug != "" && p.ParentSlug != t.shared {
			return fmt.Errorf("split target %s already has a parent project, and the split would put it under %s instead: "+
				"choose another slug", slug, t.shared)
		}
	}
	if t.shared != "" {
		// Up the shared parent's own ancestors: one of the children there would
		// become its own ancestor.
		walked := map[string]bool{t.shared: true}
		for at := t.shared; at != ""; {
			p, _, err := store.ProjectBySlug(ctx, s.db, at)
			if err != nil {
				return faulted(err)
			}
			at = p.ParentSlug
			if slices.Contains(t.children, at) {
				return fmt.Errorf("shared project %s already sits under %s, so it cannot become its parent: choose another "+
					"shared project", t.shared, at)
			}
			if walked[at] {
				break
			}
			walked[at] = true
		}
	}
	// A fenced family's name is no secret (every fence's refusal names it), and
	// its membership changes on the family page alone.
	if _, fenced, err := store.FencedFamilyByName(ctx, s.db, t.family); err != nil {
		return faulted(err)
	} else if fenced {
		way := "choose another slug for the shared project"
		if t.shared == "" {
			way = "give the split a shared project, which its family is then named after"
		}
		return fmt.Errorf("%w: a fenced family is named %s, the name the split's projects would be linked under: %s",
			ErrIsolatedProject, t.family, way)
	}
	return nil
}
