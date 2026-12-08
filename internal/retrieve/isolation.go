package retrieve

import (
	"context"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// Project isolation as the retrieval surfaces see it. Every decision here
// routes through store.CanRead, whose matrix is tested once beside the store,
// so a fence added on this side cannot drift from the policy it enforces. What
// lives here is only the plumbing: which query a narrowed scope runs, which
// family members survive the fence, and the header line that tells an agent
// its briefing was assembled under one.

// globalReadable reports whether a session bound to project may read the
// global scope. Only a sealed project may not. Every retrieval surface that
// unions project+global asks here first, so the inbound fence cannot hold in
// recall while leaking through the briefing, the prompt corpus, link
// expansion, or a dedup hint.
func (s *Service) globalReadable(ctx context.Context, project string) (bool, error) {
	return store.CanRead(ctx, s.db, project, "")
}

// scopedActiveMemories loads the active memories an agent bound to project may
// see: its own, global, and any extra slugs the caller widened the scope with
// (a shared parent). A sealed project reads nothing outside itself, so the
// global scope drops out and the query narrows to the named projects alone. It
// backs the briefing index, recall's browse mode, and the prompt matcher's
// corpus, so none of them can pick up knowledge the others refuse.
func (s *Service) scopedActiveMemories(ctx context.Context, project string, extra []string) ([]core.Memory, error) {
	global, err := s.globalReadable(ctx, project)
	if err != nil {
		return nil, err
	}
	if global {
		return store.ActiveMemoriesForScope(ctx, s.db, project, extra)
	}
	return store.ActiveMemoriesForProjects(ctx, s.db, append([]string{project}, extra...))
}

// familyPeers filters a project's family members (its shared parent, its
// siblings) down to those it may exchange briefing content with.
//
// In an open family, cross-over is bidirectional -- a member both contributes
// findings and memories and receives them -- so it requires the read fence
// open BOTH ways: an isolated member never leaks into this briefing, and an
// isolated caller receives nothing from its family either. Isolation outside
// a fenced family requires a standalone project, so in practice this fires
// only on topology rows that outlived a tighten; it is the defense in depth
// the design asks for, not the primary guard.
//
// Inside one fenced family it is pull-only (FF1 section 6, row 4): the
// siblings store.SiblingProjects names there are the family's plain members,
// so nothing of a compartment is ever offered to anyone, and a compartment's
// briefing takes its plain siblings' findings whenever it may read them -- a
// sealed compartment reads none (store.CanRead). Requiring the push side too
// would starve every compartment of its family for no fence: what it receives
// is the family's own content, which the family lets into its compartments.
func (s *Service) familyPeers(ctx context.Context, project string, peers []string) ([]string, error) {
	self, err := store.FenceOf(ctx, s.db, project)
	if err != nil {
		return nil, err
	}
	kept := make([]string, 0, len(peers))
	for _, peer := range peers {
		// pull: the peer's knowledge entering this briefing.
		pull, err := store.CanRead(ctx, s.db, project, peer)
		if err != nil {
			return nil, err
		}
		if !pull {
			continue
		}
		if self.Family != "" {
			pf, err := store.FenceOf(ctx, s.db, peer)
			if err != nil {
				return nil, err
			}
			if self.SameFamily(pf) && pf.Plain() {
				kept = append(kept, peer)
				continue
			}
		}
		// push: this project's knowledge reaching a briefing assembled for the
		// peer. A confidential caller passes the pull check (its inbound side is
		// open) and must still be dropped here.
		push, err := store.CanRead(ctx, s.db, peer, project)
		if err != nil {
			return nil, err
		}
		if push {
			kept = append(kept, peer)
		}
	}
	if len(kept) == 0 {
		return nil, nil
	}
	return kept, nil
}

// reachable keeps the items whose scope the request in ctx may read
// (access.Visible of scope(item)). Every briefing section is fenced where it is
// loaded -- the bound project is checked before anything is read, the global
// scope and each family member through store.CanRead -- so this normally keeps
// everything; it is the per-item check no section's query can skip, so a
// restricted account (or any other peer_auth view) never reads an item of a
// project outside its reach through a section that forgot to ask. With no
// View (peer_auth off, background work) it returns items untouched.
func reachable[T any](ctx context.Context, items []T, scope func(T) string) []T {
	if _, ok := access.FromContext(ctx); !ok || len(items) == 0 {
		return items
	}
	kept := make([]T, 0, len(items))
	for _, it := range items {
		if access.Visible(ctx, scope(it)) {
			kept = append(kept, it)
		}
	}
	return kept
}

// reachableSessions is reachable for session rows, which the request's View
// judges with access.SessionVisible instead: a project-less session is no
// global item, and a restricted account keeps none.
func reachableSessions(ctx context.Context, sessions []core.Session) []core.Session {
	if _, ok := access.FromContext(ctx); !ok || len(sessions) == 0 {
		return sessions
	}
	kept := make([]core.Session, 0, len(sessions))
	for _, sess := range sessions {
		if access.SessionVisible(ctx, sess.ProjectSlug) {
			kept = append(kept, sess)
		}
	}
	return kept
}

func memoryProject(m core.Memory) string { return m.Project }
func noteProject(n core.Note) string     { return n.Project }
func taskProject(t core.Task) string     { return t.ProjectSlug }

// isolationLine renders the isolation header for a fenced project. Both
// assemblers write it directly under their header line -- a subagent is an
// agent inside the fence too, and its scope is narrowed before it renders.
// An agent inside a sealed project must know its briefing is deliberately
// missing the global memories and family sections it would otherwise carry,
// and one inside a confidential project must know a write aimed at another
// scope will be refused. An open project gets no line -- the default state is
// not news.
//
// Neither sanitizer applies: the line interpolates no stored text at all. The
// state is a fixed enum rendered as a literal, and the project slug already
// renders verbatim through sanitizeName in the header line above it
// (briefing-scrub-prose-only-names-verbatim: the scrub is for prose, never for
// identifiers).
func isolationLine(iso core.Isolation) string {
	switch iso {
	case core.IsolationSealed:
		return "Isolation: sealed -- this briefing contains only this project's knowledge (no global memories, no family)\n"
	case core.IsolationConfidential:
		return "Isolation: confidential -- writes outside this project are disabled\n"
	}
	// Open, and any state store.CanRead also reads as open: no line rather than
	// a promise the fences are not making.
	return ""
}

// fenceLine is isolationLine for a project's whole fence (store.FenceOf): a
// standalone project's line is isolationLine's, word for word; a fenced
// family's member says which family it belongs to and what that changes,
// since the standalone lines would be wrong about it -- a plain member's
// briefing carries its family's findings, and it writes freely inside the
// family. Like isolationLine it interpolates no stored text: the family name
// is a validated identifier, rendered verbatim as every name is
// (briefing-scrub-prose-only-names-verbatim).
func fenceLine(f store.Fence) string {
	switch {
	case f.Family == "":
		return isolationLine(f.Outer)
	case f.Plain() && f.Outer == core.IsolationSealed:
		return "Isolation: sealed family " + f.Family + " -- this briefing contains only the family's knowledge (no global memories)\n"
	case f.Plain():
		return "Isolation: confidential family " + f.Family + " -- writes outside the family are disabled\n"
	case f.Inner == core.IsolationSealed:
		return "Isolation: sealed compartment of family " + f.Family +
			" -- this briefing contains only this project's knowledge (no global memories, no family)\n"
	case f.Outer == core.IsolationSealed:
		return "Isolation: confidential compartment of sealed family " + f.Family +
			" -- writes outside this project are disabled (no global memories)\n"
	}
	return "Isolation: confidential compartment of family " + f.Family + " -- writes outside this project are disabled\n"
}
