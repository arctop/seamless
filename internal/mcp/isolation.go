package mcp

import (
	"context"
	"errors"
	"fmt"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// Project isolation at the tool surface. The policy itself lives in
// internal/store (CanRead/CanWrite over core.Isolation) and is never restated
// here -- this file is only about WHERE the fence is applied and WHAT a refusal
// tells the agent. store.IsolationOf appears solely to pick the state word for
// the copy, never to make the decision.
//
// Refusals state the rule and the remedy and never echo content: an error that
// quoted the memory it was withholding would leak the very thing the fence
// exists to keep in. They also do not hide that the project EXISTS -- every
// scope error already lists the machine's projects, so pretending otherwise
// would buy nothing and cost the agent its next move.
//
// The same contract binds a PERMITTED write's success payload (withholdContent):
// a confidential project takes writes from outside, and several of those writes
// answer with the item they just touched, so the response was a read across the
// fence even though the mutation was sanctioned.

// callerScope is the project a fence judges this connection's call against: its
// bound session's project, else a single unambiguous ambient project, else the
// global scope.
//
// It never errors, and it never guesses into an isolated project (ambientFallback
// refuses those outright), so a connection whose scope cannot be pinned is judged
// as global -- which owns nothing an isolated project fences, making the unpinned
// case fail closed against isolated targets rather than inheriting their access.
//
// With isolation.requests on, a call that identifies its conversation is judged
// against the conversation's home (conversation.go), whatever its session=
// handle or an earlier session_start bound it to: the binding chooses where
// unscoped calls land, never what the fence lets through.
func (s *Server) callerScope(ctx context.Context) string {
	if c, ok := identifiedConversation(ctx); ok {
		return c.home
	}
	if b, ok := s.getBinding(ctx); ok {
		return b.project
	}
	if sess, ok, _, _ := s.ambientFallback(ctx); ok { //nolint:errcheck // a fenced refusal already forces ok=false, and "" is the fail-closed scope this returns anyway
		return sess.ProjectSlug
	}
	return ""
}

// fenceRead refuses a read that would cross an isolation fence. It backs the
// read funnel (an explicit project=) and the by-id post-load checks -- those
// resolve no scope at all, so without it any caller holding a ULID reads any
// project's item.
//
// With read grants on (isolation.requests), a refusal at a confidential
// project's fence also files an access request and names it on a second line
// (grantRequestRefusal); off, the refusal is exactly fenceReadQuiet's.
//
// For a call that identifies its conversation, the request is the kind its
// home and the target call for (askRefusal): a move from an open home or for a
// sealed project, a read grant between confidential projects.
func (s *Server) fenceRead(ctx context.Context, target string) error {
	err := s.fenceReadNoAsk(ctx, target)
	if s.requestsOn(ctx) {
		err = s.grantRequestRefusal(ctx, err, target)
	}
	return err
}

// fenceReadNoAsk is fenceRead without the access request: for a read that is
// one half of a move or a gardener apply, which a read grant could never let
// through -- the other half writes into the fenced project, and a read grant
// clears no write there (store.CanWrite; only a read-and-write grant does).
// Off (no read grants) it is fenceRead.
func (s *Server) fenceReadNoAsk(ctx context.Context, target string) error {
	err := s.fenceReadQuiet(ctx, target)
	s.noteRefusal(ctx, err, target)
	return err
}

// fenceReadQuiet is fenceRead without the access.refused event, for a caller
// that uses the fence as a filter (dropping what it may not show) rather than
// refusing the call. Such a caller also clears the lock requester from ctx
// (access.WithLockRequester(ctx, nil)): dropping a locked project's item is
// not asking for the project.
func (s *Server) fenceReadQuiet(ctx context.Context, target string) error {
	// peer_auth first: a project this connection's OS account may not reach is
	// refused with ITS rule and remedy. The isolation copy below would advise
	// binding to the project with session_start, which peer_auth refuses too.
	if !access.Visible(ctx, target) {
		return &fenceRefusal{reason: screening.RefusedPeerUnreach, err: access.Refusal(ctx, target)}
	}
	caller := s.callerScope(ctx)
	allowed, err := store.CanRead(ctx, s.cfg.DB, caller, target)
	if err != nil {
		return err
	}
	if allowed {
		return nil
	}
	// CanRead judges the target's outbound fence first, so the refusal names the
	// same side it refused on. Only a sealed caller can be the other side --
	// nothing else fences inbound. Each side is named by the level it presents
	// to the other (store.Fence.Facing), as the matrix judged it.
	cf, tf, err := s.fencesFor(ctx, caller, target)
	if err != nil {
		return err
	}
	if state := tf.Facing(cf); state.FencesOutbound() {
		if c, ok := identifiedConversation(ctx); ok {
			// Binding is no way in for a conversation: working in it, or the
			// owner's grant of it, is.
			who := "only a conversation working in it reads it"
			if s.offeredKind(ctx, c.home, target) == store.AccessKindGrant {
				who = "only a conversation working in it, or one the owner granted a read of it, reads it"
			}
			return &fenceRefusal{reason: screening.RefusedFenceRead,
				err: fmt.Errorf("%s: %s%s", fenceSubject(tf, state, cf), who, s.bindRemedyFor(ctx, target))}
		}
		return &fenceRefusal{reason: screening.RefusedFenceRead,
			err: fmt.Errorf("%s: reads require a session bound to it%s", fenceSubject(tf, state, cf), bindRemedy(target))}
	}
	return &fenceRefusal{reason: screening.RefusedFenceRead, err: fmt.Errorf("this session is bound to %s: reads outside it are disabled",
		fenceBound(cf, core.IsolationSealed))}
}

// fencesFor reads the caller's and the target's fences (store.FenceOf) for a
// refusal's copy. The decision is always the matrix's (CanRead, CanWrite);
// these only name the side it refused on, in the words of the fence it is.
func (s *Server) fencesFor(ctx context.Context, caller, target string) (store.Fence, store.Fence, error) {
	cf, err := store.FenceOf(ctx, s.cfg.DB, caller)
	if err != nil {
		return store.Fence{}, store.Fence{}, err
	}
	tf, err := store.FenceOf(ctx, s.cfg.DB, target)
	if err != nil {
		return store.Fence{}, store.Fence{}, err
	}
	return cf, tf, nil
}

// fenceSubject names a refused project's fence as it faces the caller, state
// being the level it presents to the caller's fence from: "project X is
// confidential" for a standalone project, exactly as before family fences;
// "project X is a confidential compartment of family F" seen from inside
// its family; "project X is a member of confidential family F" (a plain
// member) or "project X is confidential, a compartment of family F" seen from
// outside it. It names projects, families and levels, never content.
func fenceSubject(f store.Fence, state core.Isolation, from store.Fence) string {
	switch {
	case f.Family == "":
		return fmt.Sprintf("project %s is %s", f.Project, state)
	case f.Compartment && f.SameFamily(from):
		return fmt.Sprintf("project %s is a %s compartment of family %s", f.Project, state, f.Family)
	case f.Compartment:
		return fmt.Sprintf("project %s is %s, a compartment of family %s", f.Project, state, f.Family)
	}
	return fmt.Sprintf("project %s is a member of %s family %s", f.Project, state, f.Family)
}

// fenceBound names the caller's own fence for a refusal that says "this
// session is bound to <it>", state being the level it presents to the
// target: "confidential project X" for a standalone project, exactly as
// before family fences; "confidential project X, a compartment of family F";
// "project X, a member of confidential family F" for a plain member.
func fenceBound(f store.Fence, state core.Isolation) string {
	switch {
	case f.Family == "":
		return fmt.Sprintf("%s project %s", state, f.Project)
	case f.Compartment:
		return fmt.Sprintf("%s project %s, a compartment of family %s", state, f.Project, f.Family)
	}
	return fmt.Sprintf("project %s, a member of %s family %s", f.Project, state, f.Family)
}

// fenceWrite refuses a write that would cross an isolation fence. It backs the
// write funnel (a durable create's explicit project=) and every by-id or
// by-name MUTATION -- notes_update/append/delete, tasks_update/claim/release,
// favorite_set, the memory_append/delete/supersede targets. Those resolve no
// write scope at all, so without it any caller holding a ULID edits or deletes
// a fenced project's item.
//
// The outbound half is the interesting one: an agent-initiated write OUT of a
// fenced project is a leak in its own right, and project=global is the loudest
// form of it -- a global memory is injected into every project's briefing
// indefinitely.
//
// The inbound half is deliberately asymmetric, and the asymmetry is the point: a
// sealed target admits nothing from outside, while a confidential target stays
// writable from outside, because relocating knowledge INTO the fence is how it
// gets there. store.CanWrite owns that matrix; nothing here restates it.
//
// With isolation.requests on, a write refused to a call that identifies its
// conversation files the request the conversation's home and the target call
// for, asking for read and write (askRefusal): a read-and-write grant between
// confidential projects, a move for a sealed project or from an open home.
// Into an open project or the global scope nothing is filed: a conversation
// holding fenced content has no way back. Nor is anything for a compartment's
// write into a plain member of its own family, which presents open to it: no
// kind of request opens that (approval.KindFor), and the words promise none
// (noGrantWriteRefusal).
func (s *Server) fenceWrite(ctx context.Context, target string) error {
	return s.fenceWriteKind(ctx, target, "")
}

// fenceWriteKind is fenceWrite for a write of one item kind (core.ItemKind*):
// a fenced family's standing flow opens the fence only for the kinds it
// names (store.CanWriteKind). The write funnel passes its tool's kind.
func (s *Server) fenceWriteKind(ctx context.Context, target, kind string) error {
	err := s.fenceWriteQuietKind(ctx, target, kind)
	s.noteRefusal(ctx, err, target)
	var f *fenceRefusal
	if c, ok := identifiedConversation(ctx); ok && errors.As(err, &f) && f.reason == screening.RefusedFenceWrite {
		return s.askRefusal(ctx, c, f, target, true)
	}
	return err
}

// fenceWriteQuiet is fenceWrite without the access.refused event.
func (s *Server) fenceWriteQuiet(ctx context.Context, target string) error {
	return s.fenceWriteQuietKind(ctx, target, "")
}

// fenceWriteQuietKind is fenceWriteKind without the access.refused event.
func (s *Server) fenceWriteQuietKind(ctx context.Context, target, kind string) error {
	if !access.Writable(ctx, target) {
		return &fenceRefusal{reason: screening.RefusedPeerUnreach, err: access.Refusal(ctx, target)}
	}
	caller := s.callerScope(ctx)
	allowed, err := store.CanWriteKind(ctx, s.cfg.DB, caller, target, kind)
	if err != nil {
		return err
	}
	if allowed {
		return nil
	}
	// The clearance rule (isolation.requests) refuses before either fence:
	// its copy names the rule it is -- what the conversation holds, where it
	// may still write -- not a state the target is not in.
	if !access.WriteClearedKind(ctx, target, kind) {
		return &fenceRefusal{reason: screening.RefusedFenceWrite, err: s.clearanceRefusal(ctx, target)}
	}
	// CanWrite judges the caller's outbound fence first (the mirror of fenceRead),
	// and only a sealed target can be the other side. Each side is named by the
	// level it presents to the other (store.Fence.Facing).
	cf, tf, err := s.fencesFor(ctx, caller, target)
	if err != nil {
		return err
	}
	c, identified := identifiedConversation(ctx)
	if state := cf.Facing(tf); state.FencesOutbound() {
		if cf.Plain() {
			return &fenceRefusal{reason: screening.RefusedFenceWrite, err: s.familyWriteRefusal(ctx, c, identified, cf, state, target)}
		}
		bound := fenceBound(cf, state)
		if identified && state == core.IsolationConfidential && !tf.Facing(cf).FencesOutbound() {
			return &fenceRefusal{reason: screening.RefusedFenceWrite, err: noGrantWriteRefusal(bound, cf, tf)}
		}
		if identified && state == core.IsolationConfidential {
			return &fenceRefusal{reason: screening.RefusedFenceWrite, err: fmt.Errorf("this conversation works in %s: "+
				"it writes into another project only with the owner's read-and-write grant of it%s",
				bound, s.writeRemedyFor(ctx, c, target))}
		}
		if identified {
			return &fenceRefusal{reason: screening.RefusedFenceWrite, err: fmt.Errorf("this conversation works in %s: "+
				"writes outside it are disabled", bound)}
		}
		return &fenceRefusal{reason: screening.RefusedFenceWrite, err: fmt.Errorf("this session is bound to %s: writes outside it are disabled",
			bound)}
	}
	subject := fenceSubject(tf, core.IsolationSealed, cf)
	if identified {
		return &fenceRefusal{reason: screening.RefusedFenceWrite, err: fmt.Errorf("%s: only a conversation "+
			"working in it writes into it%s", subject, s.bindRemedyFor(ctx, target))}
	}
	return &fenceRefusal{reason: screening.RefusedFenceWrite, err: fmt.Errorf("%s: writes into it require a session bound to it%s",
		subject, bindRemedy(target))}
}

// noGrantWriteRefusal is the refusal of a write out of a confidential home
// (cf, named by bound) into a target (tf) that presents open to it. A grant
// opens only a project that faces the home fenced (approval.KindFor), so
// these words send the agent to no request: they say no grant opens the
// write and where to write instead. Into a plain member of the home's own
// family they add the way that works, from that member's side, which the
// family fences guide states too.
//
// The clearance rule refuses most of these writes first; this is the one
// left when an approval once cleared the home's content for the target, as a
// grant from before the target was made a plain member did.
func noGrantWriteRefusal(bound string, cf, tf store.Fence) error {
	where := fmt.Sprintf("this conversation works in %s: no grant opens its writes into %s -- write in %s",
		bound, projectWords(tf.Project), cf.Project)
	if !cf.SameFamily(tf) {
		return errors.New(where)
	}
	return fmt.Errorf("%s; a conversation working in %s can ask the owner for a read grant of %s and write there itself",
		where, tf.Project, cf.Project)
}

// familyWriteRefusal is the refusal of a write out of a plain member of a
// fenced family (cf), whose family presents state to the target: the family
// is one unit, so the rule is about leaving the family, and what opens it is
// the owner's read-and-write grant of the destination (a confidential
// family's member only) or a standing flow the owner approved, for the item
// kinds it names. It names projects, the family and its level, never content.
func (s *Server) familyWriteRefusal(ctx context.Context, c conversation, identified bool, cf store.Fence, state core.Isolation, target string) error {
	where := fmt.Sprintf("project %s, a member of %s family %s", cf.Project, state, cf.Family)
	const flows = "a standing flow the owner approved carries only the item kinds it names"
	switch {
	case identified && state == core.IsolationConfidential:
		return fmt.Errorf("this conversation works in %s: it writes outside the family only with the owner's "+
			"read-and-write grant of the destination (%s)%s", where, flows, s.writeRemedyFor(ctx, c, target))
	case identified:
		return fmt.Errorf("this conversation works in %s: writes outside the family are disabled (%s)", where, flows)
	}
	return fmt.Errorf("this session is bound to %s: writes outside the family are disabled (%s)", where, flows)
}

// writeRemedyFor completes the refusal of a write out of a confidential home
// with the request the kind rule offers for target: a read-and-write grant of
// a confidential project, a move into a sealed one.
func (s *Server) writeRemedyFor(ctx context.Context, c conversation, target string) string {
	switch s.offeredKind(ctx, c.home, target) {
	case store.AccessKindGrant:
		return " -- if your task needs to change " + target + ", ask the owner for one (session_start project=" + target +
			" asks); otherwise write in " + c.home
	case store.AccessKindMove:
		return " -- if your task is about " + target + ", ask the owner to move this conversation into it (session_start " +
			"project=" + target + " asks); otherwise write in " + c.home
	}
	return ""
}

// fenceRefusal is a fence's refusal: the error the agent reads, and the
// access.refused reason it records. It unwraps to the error it carries, so
// errors.Is on a peer_auth refusal still finds access.ErrNotReachable.
type fenceRefusal struct {
	reason string
	err    error
}

func (f *fenceRefusal) Error() string { return f.err.Error() }
func (f *fenceRefusal) Unwrap() error { return f.err }

// noteRefusal records access.refused for a fence refusal (write screening,
// when on): the reason, the tool, the target project and the caller's scope,
// never the call's arguments. Any other error -- a store failure -- is not a
// refusal and records nothing.
func (s *Server) noteRefusal(ctx context.Context, err error, target string) {
	var f *fenceRefusal
	if s.cfg.Screening == nil || !errors.As(err, &f) {
		return
	}
	tool, _ := ctx.Value(toolNameKey{}).(string)
	s.cfg.Screening.RecordRefused(ctx, screening.Refusal{
		Reason: f.reason, Surface: "mcp", Tool: tool, Target: target,
		SessionID: s.boundSession(ctx), Project: s.callerScope(ctx),
	})
}

// bindRemedy completes a fence refusal with the way through it and the reason
// not to take it lightly. The fence exists so that an agent working on one
// project does not wander into another's isolated knowledge; an agent whose task
// IS that project rebinds explicitly, which is a deliberate act the call log
// records. Before this, the refusal said only "a session bound to it", and agents
// guessed at session_start(project=...) -- which did not exist -- or gave up.
func bindRemedy(project string) string {
	return " -- if your task is about " + project + ", bind this connection to it with session_start project=" +
		project + "; otherwise leave it alone"
}

// fenceProposal refuses a gardener_apply that would resolve a proposal across an
// isolation fence -- in either direction, and for a dismissal as much as an
// apply: dismissing settles a fenced project's review queue, and the call's own
// success or refusal already reports whether the proposal exists.
//
// It asks BOTH halves of the matrix about every project the proposal spans. The
// read half covers the disclosure: the apply result echoes what it touched, so a
// permitted apply would be a read across the fence. The write half covers the
// mutation, and is what stops a session bound to a confidential project from
// reaching out and reorganizing an open one -- an agent-initiated write OUT of a
// fenced project is a leak in its own right. Neither restates the policy; both go
// through fenceRead/fenceWrite, so a refusal here is the same sentence, rule and
// remedy the rest of the surface uses, with no proposal content echoed.
//
// This is the MCP-side apply-time re-check for a proposal raised BEFORE its
// project was tightened: the scope is resolved and the fence consulted now, so a
// stale reproject can no longer carry a memory out of a project that has since
// become confidential. The owner's console path is deliberately NOT gated this
// way (see gardener.FencedProjects) -- the threat model is agent-to-agent
// leakage, not hiding from the owner.
//
// A proposal whose project cannot be resolved is refused too. Fail closed: an
// unattributable row cannot be checked against any fence, and the console is
// where it gets settled.
func (s *Server) fenceProposal(ctx context.Context, p store.Proposal) error {
	scope, err := gardener.ResolveProposalScope(ctx, s.cfg.DB, p)
	if err != nil {
		return err
	}
	if !scope.Resolved {
		return fmt.Errorf("proposal %s names no project to check an isolation fence against: resolve it from the console", p.ID)
	}
	for _, project := range scope.Projects {
		if err := s.fenceReadNoAsk(ctx, project); err != nil {
			return err
		}
		if err := s.fenceWrite(ctx, project); err != nil {
			return err
		}
	}
	// A move out of a compartment, or out of a fenced family, is a release:
	// the owner's alone, whatever the fences above let this caller read and
	// write (a grant may open both halves). The owner applies it from the
	// console.
	released, err := gardener.ReleasesFromFence(ctx, s.cfg.DB, p)
	if err != nil {
		return err
	}
	if released {
		return fmt.Errorf("proposal %s moves a memory out of a compartment or out of its fenced family: that is a release, "+
			"which only the owner applies, from the console", p.ID)
	}
	return nil
}

// withheldKey is the field a trimmed success payload carries. Its presence is
// the whole marker: a caller can tell "policy removed this" from "the item is
// empty", which an omitted field alone could never say.
const withheldKey = "withheld"

// withholdContent trims a SUCCESSFUL write's response when the caller may write
// the target project but may not READ it -- the confidential asymmetry seen from
// the response side. fenceWrite lets the write land (relocating knowledge INTO
// the fence is how it gets there); this is what stops the answer from becoming
// the read that same fence refuses. Without it a ULID is enough to pull a
// confidential task's body out through an edit the caller is entitled to make.
//
// The write is not undone and no error is raised: it genuinely happened, and
// reporting failure for work that landed would be a fake result. The payload is
// trimmed to identity and to the caller's own operational state instead.
//
// fields is a FIXED per-tool list, not the keys that happened to be populated:
// deleting only the present ones would make the marker's contents a probe for
// which fields are set, which is one bit of the content it exists to withhold.
// The reason says so, so an absent title never reads as an empty title.
func (s *Server) withholdContent(ctx context.Context, project string, payload map[string]any, fields []string) map[string]any {
	readable, err := store.CanRead(ctx, s.cfg.DB, s.callerScope(ctx), project)
	if err != nil {
		// The answer is unknown and the write already landed, so this fails CLOSED:
		// content this call cannot vouch for must not go back, and the caller is
		// told it was withheld rather than handed a silently thinner payload.
		s.logger.Warn("mcp: response fence state", "project", project, "error", err)
		readable = false
	}
	if readable {
		return payload
	}
	for _, f := range fields {
		delete(payload, f)
	}
	payload[withheldKey] = map[string]any{
		"fields": fields,
		"reason": s.withheldReason(ctx, project),
	}
	return payload
}

// withheldReason renders the copy for a trimmed payload: the rule, the fact that
// the write itself landed (so the agent does not retry a write that succeeded),
// and the remedy. It degrades to "isolated" on a lookup failure for the same
// reason ambientFenceErr does -- the trim is already decided, and a wrong state
// word would be a fake result.
func (s *Server) withheldReason(ctx context.Context, project string) string {
	word := "isolated"
	state, err := store.IsolationOf(ctx, s.cfg.DB, project)
	if err != nil {
		s.logger.Warn("mcp: withheld state", "project", project, "error", err)
	} else {
		word = string(state)
	}
	if _, ok := identifiedConversation(ctx); ok {
		return fmt.Sprintf("project %s is %s: the write landed, but this project's content is not returned "+
			"to a conversation that may not read it. The listed fields are omitted whether or not they are set.", project, word)
	}
	return fmt.Sprintf("project %s is %s: the write landed, but this project's content is not returned "+
		"to a session bound elsewhere. The listed fields are omitted whether or not they are set; "+
		"read them from a session bound to it.", project, word)
}

// canReadGlobal reports whether this connection's caller may read the global
// scope. Only a sealed caller may not, and the answer is CanRead's rather than a
// second rule.
//
// It gates the by-name global FALLBACK: memory_read/append/delete,
// notes_read slug=, and favorite_set all retry the global scope when the
// project scope misses. That retry resolves no scope of its own, so it is the
// implicit twin of the project=global the fence already refuses -- left open, a
// sealed session reads the global memories its fence exists to remove from its
// world through the back door.
func (s *Server) canReadGlobal(ctx context.Context) (bool, error) {
	return store.CanRead(ctx, s.cfg.DB, s.callerScope(ctx), "")
}

// ambientFenceErr renders ambientFallback's refusal to resolve an unbound
// connection into an isolated project. It names the one remedy that applies --
// an explicit binding -- rather than the scope errors' ambiguity help, which
// would tell an agent to pass project= for a project no argument can unlock.
//
// The state word degrades to "isolated" if the lookup fails: the refusal is
// already decided by then, and a wrong word would be a fake result, so it says
// less rather than something untrue.
func (s *Server) ambientFenceErr(ctx context.Context, project string) error {
	word := "isolated"
	state, err := store.IsolationOf(ctx, s.cfg.DB, project)
	if err != nil {
		s.logger.Warn("mcp: ambient fence state", "project", project, "error", err)
	} else {
		word = string(state)
	}
	return fmt.Errorf("project %s is %s: start a session bound to it%s", project, word, bindRemedy(project))
}

// trialReach lists the projects whose trials the caller may read, of those f's
// trials belong to. Trials were the one read that saw no project at all: the
// query is by lab, and a lab spans projects on purpose so parallel agents can
// share one investigation -- which is also why the fence is judged per project
// here rather than by pinning the query to the caller's own, which would cut
// the open projects the caller is entitled to see.
//
// It is judged before the query, so that the query's limit is spent on trials
// the caller can get and every count is of those: a total that included the
// rest would tell how many a fenced project holds. store.CanRead makes every
// decision; nothing here restates the policy.
func (s *Server) trialReach(ctx context.Context, f store.TrialFilter) ([]string, error) {
	if err := s.trialsLocked(ctx); err != nil {
		return nil, err
	}
	projects, err := store.TrialProjects(ctx, s.cfg.DB, f)
	if err != nil {
		return nil, err
	}
	caller := s.callerScope(ctx)
	// Never nil: nil is every project to the store.
	reach := make([]string, 0, len(projects))
	for _, project := range projects {
		ok, err := store.CanRead(ctx, s.cfg.DB, caller, project)
		if err != nil {
			return nil, err
		}
		if ok {
			reach = append(reach, project)
		}
	}
	return reach, nil
}

// trialsLocked refuses a call whose session is in a locked project at the lock,
// as every scoped read is: callerScope would judge it as global and answer an
// empty lab, a plausible result for a project the caller may not reach. It
// comes before anything else is judged of the call, so that the answer is the
// lock's, and files the request the owner approves.
func (s *Server) trialsLocked(ctx context.Context) error {
	if b, ok := s.lockedBinding(ctx); ok {
		return s.lockedScopeRefusal(ctx, b.project)
	}
	return nil
}

// trialsForCaller runs a trial query under the isolation fence (trialReach),
// with how many trials match in all.
func (s *Server) trialsForCaller(ctx context.Context, f store.TrialFilter) ([]core.Trial, int, error) {
	reach, err := s.trialReach(ctx, f)
	if err != nil {
		return nil, 0, err
	}
	f.Projects = reach
	return store.QueryTrialsCounted(ctx, s.cfg.DB, f)
}
