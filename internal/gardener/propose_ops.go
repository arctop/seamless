package gardener

// Structured intake: a caller files a reorganization as exact operations.
//
// ProposeOps takes the operations themselves -- merge, archive, reproject,
// rekind, consolidate, split -- from a caller that already decided them (an
// agent that read the memories, or the owner's selection), and makes no model
// call. Their payloads and dedup keys are propose_payloads.go's. Like every
// pass it only ever writes pending gardener_proposals rows: it changes no
// memory, creates no project, and never applies anything, whatever the
// gardener's switches say.
//
// Two rules follow from the caller being able to fix its own input:
//
//   - A call is all or nothing. Every operation is validated first, and one
//     invalid operation refuses the whole call with every refused operation
//     named (OpsRefusal); nothing is filed.
//   - Nothing is defaulted. An unknown kind, a blank name or a duplicate
//     source is a refusal, never a quiet repair.
//
// The caller owns the isolation fence. A memory is named by its id, so the
// caller resolved it and judged whether it may read and write the memory's
// project (the MCP tool does: mcp.handleGardenerPropose). What ProposeOps itself
// refuses is what no caller may file: a split of an isolated project, and a
// proposal that would resolve to no project (ResolveProposalScope).

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/lifecycle"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/validate"
)

// OpNames names the operations ProposeOps files. Each is the kind of the
// proposal it files; a split files one split proposal and a reproject per
// assignment.
var OpNames = []string{
	store.ProposalMerge, store.ProposalArchive, store.ProposalReproject,
	store.ProposalRekind, store.ProposalConsolidate, store.ProposalSplit,
}

// MaxOpTextRunes bounds the two texts a caller writes for the owner to
// read on a proposal: the call's request and each operation's reason. They are
// one line each; a consolidate's body is a memory body and is not bounded here.
const MaxOpTextRunes = 500

// PayloadProposedBy is the payload key that names who filed a proposal through
// ProposeOps: ctx's actor (WithActor), so a session's name for an agent, as
// resolved_by names who decided it. A pass's own proposals carry none.
const PayloadProposedBy = "proposed_by"

// PayloadOutsideText is the payload key that marks a proposal filed by a
// session carrying write screening's outside-text mark (OpsInput.OutsideText).
// An agent's apply of it is judged as that session's own change would be.
const PayloadOutsideText = "outside_text"

// ErrNoOps is returned by ProposeOps for a call that names no operation.
var ErrNoOps = errors.New("gardener: no operations to file")

// Op is one operation of a ProposeOps call. Its Op field is one of OpNames
// and says which of the other fields are read. A memory is named by its id.
type Op struct {
	Op string
	// Refused is the caller's own refusal of this operation, found before it
	// could be handed over whole (an unknown memory, a project the caller may
	// not reach). ProposeOps reports it with its own refusals, so one answer
	// names every operation that has to change.
	Refused error

	// merge: Drop is superseded by Keep, which stays as it is.
	Keep, Drop string
	// archive, reproject, rekind: the memory acted on.
	Target string
	// reproject: the destination project's slug. It must exist already.
	To string
	// rekind: the kind to change to. consolidate: the new memory's kind.
	Kind string
	// Why, for the owner to read on the proposal. Optional.
	Reason string

	// consolidate: one new memory (Name, Kind, Description, Body) that
	// supersedes every one of Sources.
	Name, Description, Body string
	Sources                 []string

	// split: Source is divided into Children (two or more), with Shared the
	// optional parent for what applies to all of them; each of Assignments
	// moves one of Source's memories into one of those projects.
	Source      string
	Children    []OpProject
	Shared      OpProject
	Assignments []OpMove
}

// OpProject is a project a split creates: its slug and a label for
// people. A blank label reads as the slug.
type OpProject struct{ Slug, Label string }

// OpMove assigns one memory of a split's source to one of its targets.
type OpMove struct{ Memory, To, Reason string }

// OpsInput is one ProposeOps call.
type OpsInput struct {
	Ops []Op
	// Request is what was asked for, in words: the text every proposal of the
	// call shows as its origin (payload request_text). Optional.
	Request string
	// Model is the model that wrote a consolidate's body, as its provider
	// names it; the apply stamps it on the memory it writes. Optional.
	Model string
	// OutsideText says the filing session carries write screening's
	// outside-text mark (PayloadOutsideText). False wherever screening is off.
	OutsideText bool
	// MayRead says whether the caller may read a project, for a refusal that
	// would tell it something of a project it only writes into (nameFree). Nil
	// reads every project: the owner, who has no fence.
	MayRead func(ctx context.Context, project string) (bool, error)
}

// OpsResult is what one ProposeOps call filed.
type OpsResult struct {
	Created []string       `json:"created"` // proposal ids, in creation order
	ByKind  map[string]int `json:"byKind"`  // e.g. {"merge":2,"archive":1}
	Total   int            `json:"total"`
	// Skipped names what was not filed because the same proposal already
	// waits for review or was already decided.
	Skipped []string `json:"skipped"`
	Summary string   `json:"summary"`
	// Ops answers each operation of the call, in the call's order.
	Ops []OpOutcome `json:"ops"`
	// Notes are what the caller should know beyond the counts: a split that
	// leaves some of its source's memories with no move proposed.
	Notes []string `json:"notes,omitempty"`
}

// OpOutcome is what one operation of a call came to.
type OpOutcome struct {
	Op      string   `json:"op"`
	Created []string `json:"created"`           // the proposals it filed
	Skipped []string `json:"skipped,omitempty"` // and the ones that already existed
	Plan    string   `json:"plan,omitempty"`    // a split's plan slug
}

// OpRefusal is one refused operation: its index in the call, its op as the
// caller spelled it, and why.
type OpRefusal struct {
	Index int
	Op    string
	Err   error
}

func (r OpRefusal) Error() string {
	if r.Op == "" {
		return fmt.Sprintf("ops[%d]: %v", r.Index, r.Err)
	}
	return fmt.Sprintf("ops[%d] (%s): %v", r.Index, r.Op, r.Err)
}

// OpsRefusal is ProposeOps's answer to a call with an operation it cannot
// file: every refused operation, in the call's order. Nothing was filed.
type OpsRefusal struct {
	Ops     int // how many operations the call named
	Refused []OpRefusal
}

// maxListedRefusals bounds how many refused operations a OpsRefusal
// spells out: enough to fix a call in one pass, short enough to read.
const maxListedRefusals = 10

func (e *OpsRefusal) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "nothing was filed: %d of %d operation(s) refused -- ", len(e.Refused), e.Ops)
	for i, r := range e.Refused {
		if i == maxListedRefusals {
			fmt.Fprintf(&b, "; and %d more", len(e.Refused)-i)
			break
		}
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(r.Error())
	}
	return b.String()
}

// Unwrap exposes each refused operation's cause to errors.Is and errors.As.
func (e *OpsRefusal) Unwrap() []error {
	out := make([]error, 0, len(e.Refused))
	for _, r := range e.Refused {
		out = append(out, r.Err)
	}
	return out
}

// proposeDraft is one proposal an operation would file.
type proposeDraft struct {
	op      int
	kind    string
	key     string
	payload map[string]any
	what    string // the proposal in a skip note's words: "archive of port-note"
}

// skipNote says why d is not filed, as the words that follow its name in the
// answer, or "" when it is free. A move is judged by the moves filed before it
// (moveLog), every other kind by its dedup key.
func (d proposeDraft) skipNote(seen seenKeys, pending map[string]bool, moves moveLog) string {
	switch {
	case d.kind == store.ProposalReproject:
		return moves.skipNote(payloadString(d.payload, "id"), payloadString(d.payload, "to"))
	case !seen.blocked(d.key):
		return ""
	case pending[d.key]:
		return "is already proposed and waits for review"
	}
	return "was already decided (applied, dismissed or hidden), so it is not raised again"
}

// memoryUse is one operation's use of a memory, for the conflicts between the
// operations of one call (proposePlan.claim).
type memoryUse struct {
	op      int
	retires bool   // the operation leaves the memory inactive
	change  string // "moves" or "reclassifies": at most one of each per memory
}

// proposePlan is the state one call's validation builds up.
type proposePlan struct {
	text   string // the call's request, trimmed
	drafts []proposeDraft
	// uses is every memory the call names, by id, in operation order.
	uses map[string][]memoryUse
	// keys is each dedup key the call would file, and the operation filing it.
	keys map[string]int
	// splits are the call's split operations, for the result and its notes.
	splits map[int]string // op index -> source
	// names is each memory the call writes into a project (a consolidate's new
	// one, a moved one), by project and name, and the operation writing it.
	names map[[2]string]int
	// into is each project the call writes a memory into or a split makes, and
	// the first operation that does.
	into map[string]int
	// mayRead is OpsInput.MayRead, never nil.
	mayRead func(ctx context.Context, project string) (bool, error)
}

// ProposeOps validates every operation of in and, when all of them are valid,
// files their proposals as pending. One invalid operation refuses the call
// (OpsRefusal) and nothing is filed. An operation whose proposal already
// exists -- pending, or decided before -- files nothing and is named under
// Skipped: a call repeated word for word files nothing twice.
//
// Who files is ctx's actor (WithActor): it is recorded on each proposal
// (PayloadProposedBy) and on the propose event each proposal gets. The call
// itself records no event of its own: one would carry no project, session or
// proposal, so nothing would hide it from a caller who may not read the
// projects the call was about, and what a call filed is already told,
// proposal by proposal, by events that are hidden with them.
func (s *Service) ProposeOps(ctx context.Context, in OpsInput) (OpsResult, error) {
	if len(in.Ops) == 0 {
		return OpsResult{}, ErrNoOps
	}
	plan := &proposePlan{
		text: strings.TrimSpace(in.Request), uses: map[string][]memoryUse{},
		keys: map[string]int{}, splits: map[int]string{},
		names: map[[2]string]int{}, into: map[string]int{}, mayRead: in.MayRead,
	}
	if plan.mayRead == nil {
		plan.mayRead = func(context.Context, string) (bool, error) { return true, nil }
	}
	var refused []OpRefusal
	refuse := func(i int, err error) {
		refused = append(refused, OpRefusal{Index: i, Op: strings.TrimSpace(in.Ops[i].Op), Err: err})
	}
	if n := len([]rune(plan.text)); n > MaxOpTextRunes {
		return OpsResult{}, fmt.Errorf("gardener.ProposeOps: request is %d characters; it is one line for the owner, at most %d -- "+
			"put the detail in each operation's reason", n, MaxOpTextRunes)
	}

	// From here to the last insert no other caller files: what the operations
	// are judged against (the proposals that wait or were decided) is what
	// their proposals are filed beside. It is local database work throughout.
	s.filing.Lock()
	defer s.filing.Unlock()

	for i, op := range in.Ops {
		if op.Refused != nil {
			refuse(i, op.Refused)
			continue
		}
		drafts, err := s.draftOp(ctx, plan, i, op)
		if err != nil {
			var fault *proposeFault
			if errors.As(err, &fault) {
				return OpsResult{}, fmt.Errorf("gardener.ProposeOps: %w", fault.err)
			}
			refuse(i, err)
			continue
		}
		plan.drafts = append(plan.drafts, drafts...)
	}
	if len(refused) > 0 {
		slices.SortStableFunc(refused, func(a, b OpRefusal) int { return a.Index - b.Index })
		return OpsResult{}, &OpsRefusal{Ops: len(in.Ops), Refused: refused}
	}

	// Everything is valid: file it. Stamp who filed it first, so a proposal
	// that is created is created whole.
	by := ActorOf(ctx)
	for _, d := range plan.drafts {
		if by != "" {
			d.payload[PayloadProposedBy] = by
		}
		if in.OutsideText {
			d.payload[PayloadOutsideText] = true
		}
		if d.kind == store.ProposalConsolidate {
			// The body is the caller's text: the apply stamps the model that
			// wrote it, and the provenance stamps a write of it into this
			// project would carry (isolation.requests; none without it).
			if model := strings.TrimSpace(in.Model); model != "" {
				d.payload["model"] = model
			}
			if stamps := store.StampsOf(ctx, payloadString(d.payload, "project")); len(stamps) > 0 {
				d.payload[payloadStampsKey] = stamps
			}
		}
	}

	seen, err := loadSeen(ctx, s.db)
	if err != nil {
		return OpsResult{}, fmt.Errorf("gardener.ProposeOps: %w", err)
	}
	pending, err := s.pendingByKey(ctx)
	if err != nil {
		return OpsResult{}, fmt.Errorf("gardener.ProposeOps: %w", err)
	}
	moves, err := s.loadMoves(ctx)
	if err != nil {
		return OpsResult{}, fmt.Errorf("gardener.ProposeOps: %w", err)
	}
	res := OpsResult{ByKind: map[string]int{}, Created: []string{}, Skipped: []string{}, Ops: make([]OpOutcome, len(in.Ops))}
	for i, op := range in.Ops {
		res.Ops[i] = OpOutcome{Op: strings.TrimSpace(op.Op), Created: []string{}}
		if source, ok := plan.splits[i]; ok {
			res.Ops[i].Plan = splitPlanSlug(source)
		}
	}
	for _, d := range plan.drafts {
		if why := d.skipNote(seen, pending, moves); why != "" {
			// The note names no proposal id: the proposal that stands in the
			// way may span a project this caller cannot read (a pending move
			// of its memory into a fenced project), and gardener_proposals,
			// which fences by every project a proposal spans, is where a
			// caller finds the ones it may see.
			note := fmt.Sprintf("ops[%d]: %s %s", d.op, d.what, why)
			res.Skipped = append(res.Skipped, note)
			res.Ops[d.op].Skipped = append(res.Ops[d.op].Skipped, note)
			continue
		}
		id, cerr := s.fileProposal(ctx, d.kind, d.key, d.payload, seen)
		if cerr != nil {
			// The store failed part way. What was filed stays filed: calling
			// again skips it, by its key, and files the rest.
			return res, fmt.Errorf("gardener.ProposeOps: filed %d proposal(s), then the store failed -- call again with the same "+
				"operations: the ones already filed are skipped: %w", res.Total, cerr)
		}
		if d.kind == store.ProposalReproject {
			moves.add(payloadString(d.payload, "id"), payloadString(d.payload, "to"), store.ProposalPending)
		}
		res.Created = append(res.Created, id)
		res.Ops[d.op].Created = append(res.Ops[d.op].Created, id)
		res.ByKind[d.kind]++
		res.Total++
	}

	for i, source := range plan.splits {
		note, nerr := s.splitLeftover(ctx, source, moves)
		if nerr != nil {
			return res, fmt.Errorf("gardener.ProposeOps: %w", nerr)
		}
		if note != "" {
			res.Notes = append(res.Notes, fmt.Sprintf("ops[%d]: %s", i, note))
		}
	}
	slices.Sort(res.Notes)
	res.Summary = proposeSummary(res)
	return res, nil
}

// proposeFault is a failure of the store while an operation was validated: no
// verdict on the operation, so the call fails as a whole instead of naming
// the operation as refused.
type proposeFault struct{ err error }

func (f *proposeFault) Error() string { return f.err.Error() }
func (f *proposeFault) Unwrap() error { return f.err }

func faulted(err error) error { return &proposeFault{err: err} }

// draftOp validates one operation and returns the proposals it would file. An
// error is the operation's refusal, in words its caller can act on; a store
// failure comes back as a proposeFault.
func (s *Service) draftOp(ctx context.Context, plan *proposePlan, i int, op Op) ([]proposeDraft, error) {
	reason := strings.TrimSpace(op.Reason)
	if n := len([]rune(reason)); n > MaxOpTextRunes {
		return nil, fmt.Errorf("reason is %d characters; it is one line for the owner, at most %d", n, MaxOpTextRunes)
	}
	var drafts []proposeDraft
	var err error
	switch strings.TrimSpace(op.Op) {
	case store.ProposalMerge:
		drafts, err = s.draftMerge(ctx, plan, i, op, reason)
	case store.ProposalArchive:
		drafts, err = s.draftArchive(ctx, plan, i, op, reason)
	case store.ProposalReproject:
		drafts, err = s.draftReproject(ctx, plan, i, op, reason)
	case store.ProposalRekind:
		drafts, err = s.draftRekind(ctx, plan, i, op, reason)
	case store.ProposalConsolidate:
		drafts, err = s.draftConsolidate(ctx, plan, i, op, reason)
	case store.ProposalSplit:
		drafts, err = s.draftSplit(ctx, plan, i, op)
	case "":
		return nil, fmt.Errorf("op is required: one of %s", strings.Join(OpNames, ", "))
	default:
		return nil, fmt.Errorf("unknown op %q: valid values are %s", op.Op, strings.Join(OpNames, ", "))
	}
	if err != nil {
		return nil, err
	}
	for _, d := range drafts {
		// The same proposal twice in one call is a slip in the call, not a
		// request to file it once.
		if first, dup := plan.keys[d.key]; dup {
			if first == i {
				return nil, fmt.Errorf("%s is named twice", d.what)
			}
			return nil, fmt.Errorf("%s is what ops[%d] already files", d.what, first)
		}
		// Every proposal must resolve to a project, or no agent could ever
		// read or resolve it (ResolveProposalScope fails closed).
		scope, serr := ResolveProposalScope(ctx, s.db, store.Proposal{Kind: d.kind, Payload: d.payload})
		if serr != nil {
			return nil, faulted(serr)
		}
		if !scope.Resolved {
			return nil, fmt.Errorf("%s would resolve to no project, so nothing could review it", d.what)
		}
	}
	for _, d := range drafts {
		plan.keys[d.key] = i
	}
	return drafts, nil
}

// memory loads the active memory an operation names by id, as field.
func (s *Service) memory(ctx context.Context, field, id string) (core.Memory, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return core.Memory{}, fmt.Errorf("%s is required: the memory's id", field)
	}
	m, ok, err := store.MemoryByID(ctx, s.db, id)
	if err != nil {
		return core.Memory{}, faulted(err)
	}
	if !ok {
		return core.Memory{}, fmt.Errorf("%s: no memory with id %q", field, id)
	}
	if !m.Active() {
		return core.Memory{}, fmt.Errorf("%s: %s is no longer active (superseded or archived)", field, memoryLabel(m))
	}
	return m, nil
}

// memoryLabel names a memory in a refusal: project/name, or name for a global
// one.
func memoryLabel(m core.Memory) string { return lifecycle.MemoryRef(m.Project, m.Name) }

// claim records that operation i uses m and refuses a use that contradicts an
// earlier operation of the same call: a memory one operation retires (an
// archive's target, a merge's drop, a consolidate's source) may be named by
// no other, and a memory is moved or reclassified by at most one.
func (p *proposePlan) claim(i int, m core.Memory, use memoryUse) error {
	use.op = i
	for _, prior := range p.uses[m.ID] {
		if prior.op == i {
			continue // the operation's own check names its duplicates
		}
		switch {
		case prior.retires:
			return fmt.Errorf("%s is retired by ops[%d], so no other operation of this call may name it", memoryLabel(m), prior.op)
		case use.retires:
			return fmt.Errorf("%s is named by ops[%d], so this call cannot also retire it", memoryLabel(m), prior.op)
		case use.change != "" && use.change == prior.change:
			return fmt.Errorf("ops[%d] already %s %s", prior.op, use.change, memoryLabel(m))
		}
	}
	p.uses[m.ID] = append(p.uses[m.ID], use)
	return nil
}

// withReason records an operation's reason on a payload that has no field of
// its own for one (a merge, a consolidate), under the key a move and a rekind
// use. Without a reason the payload has no such field.
func withReason(payload map[string]any, reason string) {
	if reason != "" {
		payload["rationale"] = reason
	}
}

func (s *Service) draftMerge(ctx context.Context, plan *proposePlan, i int, op Op, reason string) ([]proposeDraft, error) {
	keep, err := s.memory(ctx, "keep", op.Keep)
	if err != nil {
		return nil, err
	}
	drop, err := s.memory(ctx, "drop", op.Drop)
	if err != nil {
		return nil, err
	}
	if keep.ID == drop.ID {
		return nil, fmt.Errorf("keep and drop are the same memory (%s)", memoryLabel(keep))
	}
	if err := plan.claim(i, keep, memoryUse{}); err != nil {
		return nil, err
	}
	if err := plan.claim(i, drop, memoryUse{retires: true}); err != nil {
		return nil, err
	}
	kind, key, payload := mergeDraft(keep, drop, plan.text)
	withReason(payload, reason)
	return []proposeDraft{{op: i, kind: kind, key: key, payload: payload,
		what: fmt.Sprintf("the merge of %s into %s", memoryLabel(drop), memoryLabel(keep))}}, nil
}

func (s *Service) draftArchive(ctx context.Context, plan *proposePlan, i int, op Op, reason string) ([]proposeDraft, error) {
	target, err := s.memory(ctx, "target", op.Target)
	if err != nil {
		return nil, err
	}
	if err := plan.claim(i, target, memoryUse{retires: true}); err != nil {
		return nil, err
	}
	kind, key, payload := archiveDraft(target, reason, plan.text)
	return []proposeDraft{{op: i, kind: kind, key: key, payload: payload,
		what: "the archive of " + memoryLabel(target)}}, nil
}

func (s *Service) draftReproject(ctx context.Context, plan *proposePlan, i int, op Op, reason string) ([]proposeDraft, error) {
	target, err := s.memory(ctx, "target", op.Target)
	if err != nil {
		return nil, err
	}
	to, err := proposeProjectSlug("to", op.To)
	if err != nil {
		return nil, err
	}
	if target.Project == to {
		return nil, fmt.Errorf("%s is already in project %s", target.Name, to)
	}
	if err := s.existingProject(ctx, to); err != nil {
		return nil, err
	}
	if err := s.nameFree(ctx, plan, target, to); err != nil {
		return nil, err
	}
	if err := plan.claim(i, target, memoryUse{change: "moves"}); err != nil {
		return nil, err
	}
	if err := plan.claimProject(i, to); err != nil {
		return nil, err
	}
	if err := plan.claimName(i, to, target.Name); err != nil {
		return nil, err
	}
	kind, key, payload := reprojectDraft(target, to, reason, plan.text)
	return []proposeDraft{{op: i, kind: kind, key: key, payload: payload,
		what: fmt.Sprintf("the move of %s to %s", memoryLabel(target), to)}}, nil
}

func (s *Service) draftRekind(ctx context.Context, plan *proposePlan, i int, op Op, reason string) ([]proposeDraft, error) {
	target, err := s.memory(ctx, "target", op.Target)
	if err != nil {
		return nil, err
	}
	to, err := proposeKind(op.Kind)
	if err != nil {
		return nil, err
	}
	if target.Kind == to {
		return nil, fmt.Errorf("%s is already a %s", memoryLabel(target), to)
	}
	if err := plan.claim(i, target, memoryUse{change: "reclassifies"}); err != nil {
		return nil, err
	}
	kind, key, payload := rekindDraft(target, to, reason, plan.text)
	return []proposeDraft{{op: i, kind: kind, key: key, payload: payload,
		what: fmt.Sprintf("the rekind of %s to %s", memoryLabel(target), to)}}, nil
}

func (s *Service) draftConsolidate(ctx context.Context, plan *proposePlan, i int, op Op, reason string) ([]proposeDraft, error) {
	name := strings.TrimSpace(op.Name)
	if name == "" {
		return nil, errors.New("name is required: the new memory's kebab-case name")
	}
	if err := validate.Name(name); err != nil || name != core.Slugify(name) {
		return nil, fmt.Errorf("name %q is not a memory name: use a kebab-case identifier such as %q", name, core.Slugify(name))
	}
	kind, err := proposeKind(op.Kind)
	if err != nil {
		return nil, err
	}
	description := strings.TrimSpace(op.Description)
	if description == "" {
		return nil, errors.New("description is required: the one line indexes show for the new memory")
	}
	body := strings.TrimSpace(op.Body)
	if body == "" {
		return nil, errors.New("body is required: the new memory's full markdown body, written from the sources")
	}
	if len(op.Sources) < 2 {
		return nil, fmt.Errorf("sources needs two or more memories to consolidate (got %d): to replace one memory, write "+
			"its replacement with memory_write supersedes", len(op.Sources))
	}
	sources := make([]core.Memory, 0, len(op.Sources))
	seen := map[string]bool{}
	for n, id := range op.Sources {
		m, err := s.memory(ctx, fmt.Sprintf("sources[%d]", n), id)
		if err != nil {
			return nil, err
		}
		if seen[m.ID] {
			return nil, fmt.Errorf("sources[%d]: %s is listed twice", n, memoryLabel(m))
		}
		seen[m.ID] = true
		sources = append(sources, m)
	}
	// The apply writes the new memory only when its name is free: it refuses
	// to fold the sources into another active memory of that name, which
	// would drop the body written here (applyConsolidate), and a name a
	// superseded or archived memory still holds cannot be written at all
	// (files.ErrPathOccupied).
	project := consolidateProject(sources)
	if clash, found, err := store.MemoryByNameIncludingInvalid(ctx, s.db, project, name); err != nil {
		return nil, faulted(err)
	} else if found && clash.Active() {
		return nil, fmt.Errorf("name %q is already an active memory in %s (%s), so the new memory could not be written: "+
			"choose a new name, or merge the sources into that memory instead",
			name, projectLabel(project), clash.ID)
	} else if found {
		return nil, fmt.Errorf("name %q is still held by a superseded or archived memory in %s (%s), so the new memory could "+
			"not be written -- choose a new name", name, projectLabel(project), clash.ID)
	}
	pkind, key, payload := consolidateDraft(name, string(kind), description, body, sources, plan.text)
	if taken, err := s.pendingConsolidateOf(ctx, project, name, key); err != nil {
		return nil, faulted(err)
	} else if taken {
		return nil, fmt.Errorf("name %q is what another consolidation that waits for review would write in %s: choose a new "+
			"name, or have that one decided first", name, projectLabel(project))
	}
	for _, m := range sources {
		if err := plan.claim(i, m, memoryUse{retires: true}); err != nil {
			return nil, err
		}
	}
	if err := plan.claimProject(i, project); err != nil {
		return nil, err
	}
	if err := plan.claimName(i, project, name); err != nil {
		return nil, err
	}
	withReason(payload, reason)
	return []proposeDraft{{op: i, kind: pkind, key: key, payload: payload,
		what: fmt.Sprintf("the consolidation of %d memories into %s", len(sources), lifecycle.MemoryRef(project, name))}}, nil
}

func (s *Service) draftSplit(ctx context.Context, plan *proposePlan, i int, op Op) ([]proposeDraft, error) {
	source, err := proposeProjectSlug("source", op.Source)
	if err != nil {
		return nil, err
	}
	if _, dup := plan.keys[splitSetupKey(source)]; dup {
		return nil, fmt.Errorf("the split of %s is what ops[%d] already files", source, plan.keys[splitSetupKey(source)])
	}
	if first, hit := plan.into[source]; hit {
		return nil, fmt.Errorf("ops[%d] writes into %s, which this split retires: have that decided first, or leave it out "+
			"of this call", first, source)
	}
	if err := s.splitSourceFence(ctx, source); err != nil {
		if errors.Is(err, ErrIsolatedProject) {
			return nil, err
		}
		return nil, faulted(err)
	}
	own, err := s.ownActiveMemories(ctx, source)
	if err != nil {
		return nil, faulted(err)
	}
	if _, registered, err := store.ProjectBySlug(ctx, s.db, source); err != nil {
		return nil, faulted(err)
	} else if !registered && len(own) == 0 {
		return nil, fmt.Errorf("source %q is not an existing project", source)
	}

	// The targets, checked here for what validateSplitTargets would drop in
	// silence (a blank or repeated slug), then normalized by it.
	if len(op.Children) < 2 {
		return nil, fmt.Errorf("children needs two or more projects to split %s into (got %d)", source, len(op.Children))
	}
	sp := splitPlan{Shared: splitTarget{slug: op.Shared.Slug, label: op.Shared.Label}}
	slugs := map[string]string{}
	for n, c := range op.Children {
		slug, err := proposeTargetSlug(fmt.Sprintf("children[%d].slug", n), c.Slug)
		if err != nil {
			return nil, err
		}
		if prior, dup := slugs[slug]; dup {
			return nil, fmt.Errorf("children[%d].slug: %s is also %s", n, slug, prior)
		}
		slugs[slug] = fmt.Sprintf("children[%d]", n)
		sp.Children = append(sp.Children, splitTarget{slug: slug, label: c.Label})
	}
	if strings.TrimSpace(op.Shared.Slug) == "" {
		if strings.TrimSpace(op.Shared.Label) != "" {
			return nil, errors.New("shared.slug is required when shared is given: the shared parent's slug")
		}
	} else {
		slug, err := proposeTargetSlug("shared.slug", op.Shared.Slug)
		if err != nil {
			return nil, err
		}
		if slug == source {
			return nil, fmt.Errorf("shared.slug: %s is the project being split", slug)
		}
		if prior, dup := slugs[slug]; dup {
			return nil, fmt.Errorf("shared.slug: %s is also %s", slug, prior)
		}
		sp.Shared.slug = slug
	}
	children, shared, targets, err := validateSplitTargets(sp, source)
	if err != nil {
		return nil, err
	}
	planSlug := splitPlanSlug(source)
	setup := splitSetupPayload(source, children, shared, planSlug, plan.text)
	topology := splitTopologyOf(setup)
	prior, again, err := s.priorSplit(ctx, source)
	if err != nil {
		return nil, faulted(err)
	}
	if again {
		if err := s.splitAgain(ctx, plan, source, prior, topology); err != nil {
			return nil, err
		}
	}
	if again && prior.Status == store.ProposalApplied {
		// The links are made; what is left is moves, which need the projects.
		for _, slug := range topology.projects() {
			if _, err := s.checkSplitTarget(ctx, slug); err != nil {
				return nil, err
			}
		}
	} else if err := s.checkSplitLinks(ctx, topology); err != nil {
		return nil, err
	}

	drafts := []proposeDraft{{
		op: i, kind: store.ProposalSplit, key: splitSetupKey(source), payload: setup,
		what: "the split setup of " + source,
	}}
	assigned := map[string]bool{}
	for n, a := range op.Assignments {
		field := fmt.Sprintf("assignments[%d]", n)
		mem, err := s.memory(ctx, field+".memory", a.Memory)
		if err != nil {
			return nil, err
		}
		if mem.Project != source {
			return nil, fmt.Errorf("%s.memory: %s is not in %s, the project being split", field, memoryLabel(mem), source)
		}
		if assigned[mem.ID] {
			return nil, fmt.Errorf("%s.memory: %s is assigned twice", field, memoryLabel(mem))
		}
		assigned[mem.ID] = true
		to, err := proposeProjectSlug(field+".to", a.To)
		if err != nil {
			return nil, err
		}
		if !targets[to] {
			return nil, fmt.Errorf("%s.to: %s is not one of this split's projects (%s)", field, to, strings.Join(sortedKeys(targets), ", "))
		}
		reason := strings.TrimSpace(a.Reason)
		if n := len([]rune(reason)); n > MaxOpTextRunes {
			return nil, fmt.Errorf("%s.reason is %d characters; it is one line for the owner, at most %d", field, n, MaxOpTextRunes)
		}
		if err := s.nameFree(ctx, plan, mem, to); err != nil {
			return nil, fmt.Errorf("%s: %w", field, err)
		}
		if err := plan.claim(i, mem, memoryUse{change: "moves"}); err != nil {
			return nil, err
		}
		if err := plan.claimName(i, to, mem.Name); err != nil {
			return nil, err
		}
		drafts = append(drafts, proposeDraft{
			op: i, kind: store.ProposalReproject, key: ReprojectKey(mem.ID, to),
			payload: splitMovePayload(mem, source, to, reason, planSlug, plan.text),
			what:    fmt.Sprintf("the move of %s to %s", memoryLabel(mem), to),
		})
	}
	for _, slug := range topology.projects() {
		if err := plan.claimProject(i, slug); err != nil {
			return nil, err
		}
	}
	plan.splits[i] = source
	return drafts, nil
}

// proposeProjectSlug reads a project slug an operation names as field: a
// project's own, so never blank and never the global scope, and read exactly
// as given. It is not slugified: a project's slug need not be kebab-case
// (project_create takes any safe name), and a slug rewritten on the way in
// would name another project, or none.
func proposeProjectSlug(field, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("%s is required: a project slug", field)
	}
	slug, err := validate.Project(raw)
	if err != nil {
		return "", fmt.Errorf("%s: %w", field, err)
	}
	if slug == "" {
		return "", fmt.Errorf("%s: the global scope is not a project (a memory is moved into a project, and a project is split)", field)
	}
	return slug, nil
}

// proposeTargetSlug reads the slug of a project a split creates. Those are
// kebab-case (validateSplitTargets slugifies them), so a slug that would be
// rewritten is refused with what it would become, and the caller's
// assignments name the project the setup really creates.
func proposeTargetSlug(field, raw string) (string, error) {
	slug, err := proposeProjectSlug(field, raw)
	if err != nil {
		return "", err
	}
	if want := core.Slugify(slug); slug != want {
		return "", fmt.Errorf("%s: %q is not a slug a split can create: its projects are named in kebab-case, such as %q", field, raw, want)
	}
	return slug, nil
}

// proposeKind reads a memory kind an operation names. There is no default: a
// kind is the whole point of a rekind, and a consolidated memory of a guessed
// kind would be briefed, or not, by accident.
func proposeKind(raw string) (core.MemoryKind, error) {
	kind := core.MemoryKind(strings.TrimSpace(raw))
	if kind == "" {
		return "", fmt.Errorf("kind is required: one of %s", requestKindList())
	}
	if !slices.Contains(core.MemoryKinds, kind) {
		return "", fmt.Errorf("unknown kind %q: valid values are %s", raw, requestKindList())
	}
	return kind, nil
}

// existingProject refuses a move into a project that does not exist, or that
// a split retired. A project exists when it is registered or already holds an
// active memory: a move never creates one (that is a split).
func (s *Service) existingProject(ctx context.Context, slug string) error {
	p, registered, err := store.ProjectBySlug(ctx, s.db, slug)
	if err != nil {
		return faulted(err)
	}
	if registered {
		if p.Retired() {
			return fmt.Errorf("to: project %s is retired (a split emptied it): move the memory into one of its children", slug)
		}
		return nil
	}
	own, err := s.ownActiveMemories(ctx, slug)
	if err != nil {
		return faulted(err)
	}
	if len(own) == 0 {
		return fmt.Errorf("to: %q is not an existing project -- create it first with project_create, or file a split of the "+
			"memory's project", slug)
	}
	return nil
}

// ownActiveMemories is project's own active memories, without the globals
// store.ActiveMemories folds in.
func (s *Service) ownActiveMemories(ctx context.Context, project string) ([]core.Memory, error) {
	mems, err := store.ActiveMemories(ctx, s.db, project)
	if err != nil {
		return nil, err
	}
	own := make([]core.Memory, 0, len(mems))
	for _, m := range mems {
		if m.Project == project {
			own = append(own, m)
		}
	}
	return own, nil
}

// pendingByKey is the dedup keys of the pending proposals, so a skipped
// operation can say whether its proposal still waits or was decided.
func (s *Service) pendingByKey(ctx context.Context) (map[string]bool, error) {
	pending, err := store.PendingProposals(ctx, s.db, "")
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(pending))
	for _, p := range pending {
		if key := payloadString(p.Payload, "key"); key != "" {
			out[key] = true
		}
	}
	return out, nil
}

// splitLeftover says how many of a split source's active memories have no
// move waiting, now that the call's moves are filed: the setup retires the
// source, so a memory left in it is one the split forgot. Only a pending move
// counts. A memory an earlier, applied move brought here has none, and one
// whose move was dismissed stays in the retired source, which the caller is
// to know too. "" when every memory is leaving.
func (s *Service) splitLeftover(ctx context.Context, source string, moves moveLog) (string, error) {
	own, err := s.ownActiveMemories(ctx, source)
	if err != nil {
		return "", err
	}
	left := 0
	for _, m := range own {
		if !moves.leaving(m.ID, source) {
			left++
		}
	}
	if left == 0 {
		return "", nil
	}
	return fmt.Sprintf("%d of %s's %d active memories have no move waiting, and the setup retires %s: file a split of %s "+
		"again with the same projects and with assignments for the rest (the setup and the moves already filed are "+
		"skipped, and a dismissed move is not raised again: assign that memory to another of them)",
		left, source, len(own), source, source), nil
}

// proposeSummary renders a call's outcome in one line.
func proposeSummary(res OpsResult) string {
	if res.Total == 0 {
		if len(res.Skipped) > 0 {
			return fmt.Sprintf("nothing new to file: all %d proposal(s) already exist or were decided", len(res.Skipped))
		}
		return "nothing to file"
	}
	parts := make([]string, 0, len(OpNames))
	for _, kind := range OpNames {
		if n := res.ByKind[kind]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, kind))
		}
	}
	out := fmt.Sprintf("filed %d pending proposal(s): %s", res.Total, strings.Join(parts, ", "))
	if n := len(res.Skipped); n > 0 {
		out += fmt.Sprintf("; %d already existed or were decided", n)
	}
	return out
}

// sortedKeys is a map's keys in order, for answers that must not depend on
// map iteration.
func sortedKeys[K ~int | ~string, V any](m map[K]V) []K {
	out := make([]K, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
