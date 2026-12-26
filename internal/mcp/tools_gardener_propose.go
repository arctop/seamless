package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/oklog/ulid/v2"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/store"
)

// gardener_propose: an agent files a reorganization as exact operations.
//
// The calling agent is already a model that can read the memories (recall,
// memory_read), so it supplies the operations themselves and the daemon makes
// no model call: this tool works with no provider configured. It only ever
// proposes: the agents switch and automatic apply are not consulted, because
// nothing here resolves a proposal.
//
// The handler's own work is the boundary: the shape of each operation, the
// memory each reference names, and the fences. A memory an operation names
// must be one the caller may read AND write where it sits (fenceReadNoAsk and
// fenceWrite, as gardener_apply asks of every project a proposal spans): the
// proposal carries the caller's words -- a reason, a consolidated body --
// into that project's review queue, and applying it changes the memory. A
// destination (a move's project, a split's new projects) must be writable,
// and no more: moving knowledge into a confidential project from outside is
// how it gets there.

// proposeOpFields is what each operation takes, beside op. An operation that
// carries any other field is refused: a misspelled or misplaced field would
// otherwise be dropped in silence, and the proposal filed without it.
var proposeOpFields = map[string][]string{
	store.ProposalMerge:       {"keep", "drop", "reason"},
	store.ProposalArchive:     {"target", "reason"},
	store.ProposalReproject:   {"target", "to", "reason"},
	store.ProposalRekind:      {"target", "kind", "reason"},
	store.ProposalConsolidate: {"sources", "name", "kind", "description", "body", "reason"},
	store.ProposalSplit:       {"source", "children", "shared", "assignments"},
}

// The fields of a split's nested objects.
var (
	proposeProjectFields    = []string{"slug", "label"}
	proposeAssignmentFields = []string{"memory", "to", "reason"}
)

const gardenerProposeDesc = "File a reorganization of memory as exact operations: how an agent asks for a cleanup or a " +
	"project split. Read the memories first (recall, memory_read), decide the operations, and this tool checks them " +
	"and files each as a pending gardener proposal, like the ones the gardener's own passes raise. It NEVER changes a " +
	"memory or creates a project, and it calls no model: review what it filed with gardener_proposals and resolve each " +
	"with gardener_apply, or leave the decision to the owner on the console's Gardener screen. If the intended change " +
	"is ambiguous, ask the user first. " +
	"Operations: " +
	"merge {keep, drop} -- drop is superseded by keep, which stays as it is; " +
	"archive {target} -- retire a memory that no longer holds (it stays readable); " +
	"reproject {target, to} -- move a memory to a project that ALREADY exists; " +
	"rekind {target, kind} -- change a memory's kind in place; " +
	"consolidate {sources, name, kind, description, body} -- replace two or more memories with ONE new memory whose " +
	"body you write from theirs (once applied it cannot be undone); " +
	"split {source, children, shared, assignments} -- divide a project into two or more new child projects, with an " +
	"optional shared parent: it files one setup proposal plus one move per assignment, reviewed together as plan " +
	"split-<source> (the applied setup cannot be undone and retires the source, so assign every memory of it). " +
	"Every operation but split also takes reason, one line for the owner. " +
	"Name a memory by its id (the ULID recall and memory_read return) or by its name, looked up in project and then " +
	"in the global scope. " +
	"All or nothing: if any operation is refused -- an unknown memory, a project you may not reach, two operations " +
	"that contradict each other -- the answer names every refused operation and why, and nothing is filed. An " +
	"operation already proposed, or already decided, files nothing and is named under skipped, so repeating a call " +
	"is safe. " +
	"Example: {\"request\": \"tidy the deploy memories\", \"ops\": [{\"op\": \"merge\", \"keep\": \"deploy-runbook\", " +
	"\"drop\": \"deploy-steps-old\", \"reason\": \"the runbook has every step\"}, {\"op\": \"archive\", \"target\": " +
	"\"port-8080-note\", \"reason\": \"the service moved to 8081\"}]}."

func gardenerProposeTool() mcp.Tool {
	return mcp.NewTool("gardener_propose", hintSet(),
		mcp.WithDescription(gardenerProposeDesc),
		mcp.WithArray("ops", mcp.Required(), mcp.Items(proposeOpSchema()),
			mcp.Description("the operations to file: one object each, {op, ...} with the fields that op takes, as "+
				"the description lists them. A field the operation does not take is refused.")),
		mcp.WithString("request", mcp.Description(fmt.Sprintf("what was asked for, in one line of at most %d "+
			"characters: every proposal of the call shows it to the owner as where it came from", gardener.MaxOpTextRunes))),
		mcp.WithString("project", mcp.Description("where memory NAMES are looked up: a project slug (its memories, "+
			"then the global ones) or \"global\". Omit to use the session's project. A memory named by id needs none.")),
	)
}

// proposeOpSchema is the JSON Schema of one operation. It is flat on purpose:
// every field is declared once with the operation that reads it, since a
// oneOf per operation is not something every client's tool schema carries.
// The enums are the canonical sets; readOp enforces the rest (the validator
// checks top-level arguments, never inside an array's elements). The tool's
// definition is sent with every session's tool list, so each line is short.
func proposeOpSchema() map[string]any {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	project := func(desc string) map[string]any {
		return map[string]any{
			"type": "object", "description": desc,
			"properties": map[string]any{
				"slug":  str("the project's slug, in kebab-case"),
				"label": str("its name for people; defaults to the slug"),
			},
			"required": []string{"slug"},
		}
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"op": map[string]any{
				"type": "string", "enum": gardener.OpNames,
				"description": "the operation; it decides which other fields are read",
			},
			"keep":   str("merge: the memory that stays (id or name)"),
			"drop":   str("merge: the memory superseded by keep (id or name)"),
			"target": str("archive, reproject, rekind: the memory (id or name)"),
			"to":     str("reproject: the slug of an existing project"),
			"kind": map[string]any{
				"type": "string", "enum": memoryKindNames(),
				"description": "rekind: the new kind. consolidate: the new memory's kind",
			},
			"reason": str(fmt.Sprintf("why, in one line of at most %d characters, for the owner; optional",
				gardener.MaxOpTextRunes)),
			"sources": map[string]any{
				"type": "array", "items": map[string]any{"type": "string"},
				"description": "consolidate: the two or more memories replaced (ids or names)",
			},
			"name": str("consolidate: the new memory's kebab-case name; not the name of an active memory in the " +
				"project it is written to (the first source's project that is not global)"),
			"description": str("consolidate: the new memory's one line, <=150 chars -- the only text shown in indexes"),
			"body":        str("consolidate: the new memory's markdown body, written from the sources"),
			"source":      str("split: the slug of the project to divide"),
			"children": map[string]any{
				"type": "array", "items": project("one child project"),
				"description": "split: the two or more projects the source is divided into",
			},
			"shared": project("split: the optional parent project, for memories that apply to every child"),
			"assignments": map[string]any{
				"type":        "array",
				"description": "split: where each memory of the source goes",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"memory": str("a memory of the source (id or name)"),
						"to":     str("the slug of a child, or of shared"),
						"reason": str("why, in one line; optional"),
					},
					"required": []string{"memory", "to"},
				},
			},
		},
		"required": []string{"op"},
	}
}

// memoryKindNames is core.MemoryKinds as the strings a nested schema's enum
// holds (enumOf does the same for a top-level argument).
func memoryKindNames() []string {
	out := make([]string, len(core.MemoryKinds))
	for i, k := range core.MemoryKinds {
		out[i] = string(k)
	}
	return out
}

func (s *Server) handleGardenerPropose(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	// The owner's curation, as gardener_apply is: a proposal carries no origin an apply could judge, so an owner's apply
	// would land a restricted account's rekind or consolidated body as a
	// binding memory that never met the held queue. Refused before any lookup,
	// so no answer can tell one project, or one memory, from another.
	if account := access.AccountOf(ctx); account != "" {
		return errResult("gardener_propose", ownerCurationRefusal(account,
			"filing gardener proposals is the owner's curation", gardenerCurationRemedy))
	}
	if s.cfg.Gardener == nil {
		return errResult("gardener_propose", errors.New("gardener is not configured on this server"))
	}
	// A session in a locked project is refused at the lock, as at
	// gardener_proposals, rather than judged as the global scope.
	if b, ok := s.lockedBinding(ctx); ok {
		return errResult("gardener_propose", s.lockedScopeRefusal(ctx, b.project))
	}
	raw := argObjects(req, "ops")
	if len(raw) == 0 {
		return errResult("gardener_propose", errors.New("ops is required: at least one operation {op, ...}"))
	}
	r := &proposeResolver{s: s, ctx: ctx, explicit: argString(req, "project"),
		reached: map[string]error{}, writable: map[string]error{}}
	// A project the call names is judged whether or not a name is ever looked
	// up in it: a typo, or a project the caller may not read, is an error
	// here, never a scope quietly unused.
	if r.explicit != "" {
		if _, err := r.nameScope(); err != nil {
			return errResult("gardener_propose", err)
		}
	}
	ops := make([]gardener.Op, len(raw))
	for i, m := range raw {
		op, err := r.op(i, m)
		if err != nil {
			return errResult("gardener_propose", err)
		}
		ops[i] = op
	}
	in := gardener.OpsInput{Ops: ops, Request: argString(req, "request"), Model: s.boundSessionModel(ctx), MayRead: s.mayReadQuiet}
	// Write screening, when on: a session marked as having read outside text
	// files proposals that say so, and an agent's apply of one is judged as
	// that session's own change would be (handleGardenerApply).
	if s.screeningOn(ctx) {
		in.OutsideText = s.sessionTainted(ctx, s.boundSession(ctx))
	}
	// Who files is recorded on each proposal and its event: this call's
	// session, by name.
	out, err := s.cfg.Gardener.ProposeOps(s.gardenerActor(ctx), in)
	if err != nil {
		return errResult("gardener_propose", err)
	}
	return jsonResult(out)
}

// mayReadQuiet is OpsInput.MayRead for the calling session: whether it may
// read a project it only writes into. It is a filter on what an answer says,
// so it refuses nothing, records no refusal and files no access request.
func (s *Server) mayReadQuiet(ctx context.Context, project string) (bool, error) {
	err := s.fenceReadQuiet(access.WithLockRequester(ctx, nil), project)
	var f *fenceRefusal
	if errors.As(err, &f) {
		return false, nil
	}
	return err == nil, err
}

// proposeResolver reads one gardener_propose call's operations: it turns each
// memory reference into a memory the caller may read and write, and judges
// each destination project. Fence verdicts are kept per project, so a call
// naming forty memories of one project asks, records and (for a locked
// project) files a request once.
type proposeResolver struct {
	s        *Server
	ctx      context.Context
	explicit string // the call's project argument, "" when it sent none

	scoped   bool   // the name scope was resolved (or failed) already
	scope    string // where names are looked up
	scopeErr error

	reached  map[string]error // project -> may the caller read and write it
	writable map[string]error // project -> may the caller write into it
}

// errProposeRefused marks an error as one operation's refusal -- what
// gardener.Op.Refused carries -- as opposed to a failure of the store, which
// fails the call.
type errProposeRefused struct{ err error }

func (e *errProposeRefused) Error() string { return e.err.Error() }
func (e *errProposeRefused) Unwrap() error { return e.err }

func proposeRefusedf(format string, args ...any) error {
	return &errProposeRefused{err: fmt.Errorf(format, args...)}
}

// op reads the operation at index i. A refusal comes back inside the
// operation (Refused), so ProposeOps answers with every refused operation at
// once; the error is a failure of the store.
func (r *proposeResolver) op(i int, m map[string]any) (gardener.Op, error) {
	op, err := r.readOp(m)
	if err == nil {
		return op, nil
	}
	var refused *errProposeRefused
	if !errors.As(err, &refused) {
		return gardener.Op{}, fmt.Errorf("ops[%d]: %w", i, err)
	}
	name, _ := m["op"].(string)
	return gardener.Op{Op: name, Refused: refused.err}, nil
}

func (r *proposeResolver) readOp(m map[string]any) (gardener.Op, error) {
	name, err := proposeString(m, "", "op")
	if err != nil {
		return gardener.Op{}, err
	}
	fields, ok := proposeOpFields[name]
	if !ok {
		if name == "" {
			return gardener.Op{}, proposeRefusedf("op is required: one of %s", strings.Join(gardener.OpNames, ", "))
		}
		return gardener.Op{}, proposeRefusedf("unknown op %q: valid values are %s", name, strings.Join(gardener.OpNames, ", "))
	}
	if err := proposeKnownFields(m, append([]string{"op"}, fields...), name); err != nil {
		return gardener.Op{}, err
	}
	op := gardener.Op{Op: name}
	// The plain strings first, so a wrong type is named before any lookup.
	for _, f := range []struct {
		key string
		dst *string
	}{
		{"to", &op.To}, {"kind", &op.Kind}, {"reason", &op.Reason}, {"name", &op.Name},
		{"description", &op.Description}, {"body", &op.Body}, {"source", &op.Source},
	} {
		if !slices.Contains(fields, f.key) {
			continue
		}
		if *f.dst, err = proposeString(m, "", f.key); err != nil {
			return gardener.Op{}, err
		}
	}
	switch name {
	case store.ProposalMerge:
		if op.Keep, err = r.memoryField(m, "keep"); err != nil {
			return gardener.Op{}, err
		}
		if op.Drop, err = r.memoryField(m, "drop"); err != nil {
			return gardener.Op{}, err
		}
	case store.ProposalArchive, store.ProposalRekind:
		if op.Target, err = r.memoryField(m, "target"); err != nil {
			return gardener.Op{}, err
		}
	case store.ProposalReproject:
		if op.Target, err = r.memoryField(m, "target"); err != nil {
			return gardener.Op{}, err
		}
		if err := r.destination("to", op.To); err != nil {
			return gardener.Op{}, err
		}
	case store.ProposalConsolidate:
		// The new memory is named and described as memory_write would: the
		// name slugified, the description cut on a word boundary.
		if op.Name != "" {
			if op.Name, err = memoryName(op.Name); err != nil {
				return gardener.Op{}, &errProposeRefused{err: err}
			}
		}
		op.Description = core.TruncateWords(op.Description, maxDescriptionRunes)
		refs, err := proposeStrings(m, "sources")
		if err != nil {
			return gardener.Op{}, err
		}
		for n, ref := range refs {
			mem, err := r.memory(fmt.Sprintf("sources[%d]", n), ref, nil)
			if err != nil {
				return gardener.Op{}, err
			}
			op.Sources = append(op.Sources, mem.ID)
		}
	case store.ProposalSplit:
		if err := r.readSplit(m, &op); err != nil {
			return gardener.Op{}, err
		}
	}
	return op, nil
}

// readSplit reads a split's projects and assignments. The source is read and
// written by the split (its memories are named, and it is retired), so the
// caller must reach it both ways; each project the split creates is written.
func (r *proposeResolver) readSplit(m map[string]any, op *gardener.Op) error {
	if op.Source == "" {
		return proposeRefusedf("source is required: the slug of the project to split")
	}
	source, err := validateProjectArg(op.Source)
	if err != nil {
		return proposeRefusedf("source: %w", err)
	}
	if source == "" {
		// Refused here, before any assignment is looked up in it.
		return proposeRefusedf("source: the global scope is not a project, so it cannot be split")
	}
	if err := r.reach(source); err != nil {
		return proposeFenced("source", err)
	}
	children, err := proposeObjects(m, "children")
	if err != nil {
		return err
	}
	for n, c := range children {
		field := fmt.Sprintf("children[%d]", n)
		p, err := r.project(field, c)
		if err != nil {
			return err
		}
		op.Children = append(op.Children, p)
	}
	if shared, present, err := proposeObject(m, "shared"); err != nil {
		return err
	} else if present {
		if op.Shared, err = r.project("shared", shared); err != nil {
			return err
		}
	}
	assignments, err := proposeObjects(m, "assignments")
	if err != nil {
		return err
	}
	for n, a := range assignments {
		field := fmt.Sprintf("assignments[%d]", n)
		if err := proposeKnownFields(a, proposeAssignmentFields, field); err != nil {
			return err
		}
		move := gardener.OpMove{}
		if move.To, err = proposeString(a, field+".", "to"); err != nil {
			return err
		}
		if move.Reason, err = proposeString(a, field+".", "reason"); err != nil {
			return err
		}
		ref, err := proposeString(a, field+".", "memory")
		if err != nil {
			return err
		}
		if ref == "" {
			return proposeRefusedf("%s.memory is required: a memory of the source, by id or name", field)
		}
		// A name here is a memory of the source: a split moves the source's
		// own memories, whatever project the call's other names are read in.
		mem, err := r.memory(field+".memory", ref, &source)
		if err != nil {
			return err
		}
		move.Memory = mem.ID
		op.Assignments = append(op.Assignments, move)
	}
	return nil
}

// project reads one {slug, label} of a split and judges the slug as a
// destination. A blank slug is left for ProposeOps to refuse, in its words.
func (r *proposeResolver) project(field string, m map[string]any) (gardener.OpProject, error) {
	if err := proposeKnownFields(m, proposeProjectFields, field); err != nil {
		return gardener.OpProject{}, err
	}
	var p gardener.OpProject
	var err error
	if p.Slug, err = proposeString(m, field+".", "slug"); err != nil {
		return gardener.OpProject{}, err
	}
	if p.Label, err = proposeString(m, field+".", "label"); err != nil {
		return gardener.OpProject{}, err
	}
	if err := r.destination(field+".slug", p.Slug); err != nil {
		return gardener.OpProject{}, err
	}
	return p, nil
}

// destination judges a project an operation writes into, named as field: its
// slug is safe as a path segment, and the caller may write into it. A blank
// slug and the global scope pass here and are refused by ProposeOps, which
// says what the field needs.
func (r *proposeResolver) destination(field, raw string) error {
	if raw == "" {
		return nil
	}
	slug, err := validateProjectArg(raw)
	if err != nil {
		return proposeRefusedf("%s: %w", field, err)
	}
	if slug == "" {
		return nil
	}
	verdict, judged := r.writable[slug]
	if !judged {
		verdict = r.s.fenceWrite(r.ctx, slug)
		r.writable[slug] = verdict
	}
	if verdict != nil {
		return proposeFenced(field, verdict)
	}
	return nil
}

// reach judges a project whose memories an operation names: the caller must
// be able to read it and to write it. The read is asked without an access
// request, as at gardener_apply: a read grant could never let the operation
// through, since the write half needs more.
func (r *proposeResolver) reach(project string) error {
	if verdict, judged := r.reached[project]; judged {
		return verdict
	}
	verdict := r.s.fenceReadNoAsk(r.ctx, project)
	if verdict == nil {
		verdict = r.s.fenceWrite(r.ctx, project)
	}
	r.reached[project] = verdict
	return verdict
}

// proposeFenced turns a fence's answer about field's project into the
// operation's refusal; any other error is the store's and fails the call.
func proposeFenced(field string, err error) error {
	var f *fenceRefusal
	if errors.As(err, &f) {
		return proposeRefusedf("%s: %w", field, err)
	}
	return err
}

// memoryField reads the memory an operation names under key. An absent one
// is left for ProposeOps to refuse, which says what the operation needs.
func (r *proposeResolver) memoryField(m map[string]any, key string) (string, error) {
	ref, err := proposeString(m, "", key)
	if err != nil || ref == "" {
		return "", err
	}
	mem, err := r.memory(key, ref, nil)
	if err != nil {
		return "", err
	}
	return mem.ID, nil
}

// memory resolves one reference -- a ULID, or a name -- to an active memory
// the caller may read and write. A name is looked up in the call's project
// and then the global scope, as memory_read looks one up; with in set, in
// that project alone (a split's assignments name its source's memories).
// Refusals name the reference as the caller sent it and the project's fence,
// never anything of the memory the caller did not send.
func (r *proposeResolver) memory(field, ref string, in *string) (core.Memory, error) {
	if _, err := ulid.ParseStrict(ref); err == nil {
		m, found, err := store.MemoryByID(r.ctx, r.s.cfg.DB, ref)
		if err != nil {
			return core.Memory{}, err
		}
		if !found || hiddenByID(r.ctx, m.Project) {
			return core.Memory{}, proposeRefusedf("%s: no memory with id %q", field, ref)
		}
		// A ULID resolves no scope, so the fence is asked of the project the
		// row names, before anything else of the row is told.
		if err := r.reach(m.Project); err != nil {
			return core.Memory{}, proposeFenced(field, err)
		}
		if !m.Active() {
			return core.Memory{}, proposeRefusedf("%s: memory %q is no longer active (superseded or archived)", field, ref)
		}
		return m, nil
	}
	name, err := memoryName(ref)
	if err != nil {
		return core.Memory{}, proposeRefusedf("%s: %w", field, err)
	}
	if in != nil {
		// One project, which the caller already reaches (readSplit asked).
		m, found, err := store.MemoryByName(r.ctx, r.s.cfg.DB, *in, name)
		if err != nil {
			return core.Memory{}, err
		}
		if !found {
			return core.Memory{}, proposeRefusedf("%s: no active memory named %q in project %s; name it by its id", field, name, *in)
		}
		return m, nil
	}
	project, err := r.nameScope()
	if err != nil {
		return core.Memory{}, proposeRefusedf("%s: the name %q cannot be looked up (%w); name the memory by its id", field, ref, err)
	}
	m, found, err := r.s.resolveMemory(r.ctx, project, name, true)
	if err != nil {
		return core.Memory{}, err
	}
	if !found {
		if _, retired, err := r.s.resolveSupersededMemory(r.ctx, project, name); err != nil {
			return core.Memory{}, err
		} else if retired {
			return core.Memory{}, proposeRefusedf("%s: memory %q is no longer active (superseded or archived)", field, ref)
		}
		return core.Memory{}, proposeRefusedf("%s: no active memory named %q in %s; name it by its id, or pass "+
			"project=<slug> to look names up in another project", field, name, scopeWords(project))
	}
	// A name that is two memories -- a restricted account's project memory
	// and the global rule it would shadow -- must say which it means, as
	// every by-name write must.
	if err := r.s.refuseShadowedWrite(r.ctx, m, r.explicit != ""); err != nil {
		return core.Memory{}, proposeRefusedf("%s: %w", field, err)
	}
	if err := r.reach(m.Project); err != nil {
		return core.Memory{}, proposeFenced(field, err)
	}
	return m, nil
}

// nameScope is where the call's memory names are looked up: its project
// argument, else the session's project. It is resolved once, and only when
// a name (or the argument itself) asks for it, so a call that names every
// memory by id needs no session to infer a project from.
func (r *proposeResolver) nameScope() (string, error) {
	if r.scoped {
		return r.scope, r.scopeErr
	}
	r.scoped = true
	// A lookup is a read: resolveReadScope, which fences a project the call
	// names and refuses to guess between ambient projects.
	project, err := r.s.resolveReadScope(r.ctx, r.explicit)
	if err == nil && r.explicit != "" && project != "" {
		// Existence, for a slug the caller named: a typo would otherwise read
		// as "no memory of that name".
		_, found, perr := store.ProjectBySlug(r.ctx, r.s.cfg.DB, project)
		switch {
		case perr != nil:
			err = perr
		case !found:
			err = fmt.Errorf("unknown project %q", project)
		}
	}
	r.scope, r.scopeErr = project, err
	return r.scope, r.scopeErr
}

// scopeWords names a lookup scope in a refusal.
func scopeWords(project string) string {
	if project == "" {
		return "the global scope"
	}
	return "project " + project + " or the global scope"
}

// proposeKnownFields refuses a field the object does not take, naming the
// ones it does.
func proposeKnownFields(m map[string]any, known []string, what string) error {
	var unknown []string
	for key := range m {
		if !slices.Contains(known, key) {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	slices.Sort(unknown)
	fields := slices.DeleteFunc(slices.Clone(known), func(k string) bool { return k == "op" })
	return proposeRefusedf("unknown field %q: %s takes %s", unknown[0], what, strings.Join(fields, ", "))
}

// proposeString reads the string field key of an operation, or of an object
// inside one (path names that object, "children[0]." for one), trimmed; ""
// when absent. Anything but a string is refused: the validator coerces
// top-level arguments, never the fields of an array's elements.
func proposeString(m map[string]any, path, key string) (string, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", proposeRefusedf("%s%s: expected a string, got %s", path, key, jsonTypeName(v))
	}
	return strings.TrimSpace(s), nil
}

// proposeStrings reads an array-of-strings field; nil when absent.
func proposeStrings(m map[string]any, key string) ([]string, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, proposeRefusedf("%s: expected an array of strings, got %s", key, jsonTypeName(v))
	}
	out := make([]string, 0, len(list))
	for i, e := range list {
		s, ok := e.(string)
		if !ok {
			return nil, proposeRefusedf("%s[%d]: expected a string, got %s", key, i, jsonTypeName(e))
		}
		if s = strings.TrimSpace(s); s == "" {
			return nil, proposeRefusedf("%s[%d] is empty: a memory's id or name", key, i)
		}
		out = append(out, s)
	}
	return out, nil
}

// proposeObjects reads an array-of-objects field; nil when absent.
func proposeObjects(m map[string]any, key string) ([]map[string]any, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, proposeRefusedf("%s: expected an array of objects, got %s", key, jsonTypeName(v))
	}
	out := make([]map[string]any, 0, len(list))
	for i, e := range list {
		obj, ok := e.(map[string]any)
		if !ok {
			return nil, proposeRefusedf("%s[%d]: expected an object, got %s", key, i, jsonTypeName(e))
		}
		out = append(out, obj)
	}
	return out, nil
}

// proposeObject reads an object field, and whether it was sent. An empty
// object reads as absent: {} is how a caller says "none".
func proposeObject(m map[string]any, key string) (map[string]any, bool, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, false, nil
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, false, proposeRefusedf("%s: expected an object, got %s", key, jsonTypeName(v))
	}
	return obj, len(obj) > 0, nil
}
