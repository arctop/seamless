package mcp

// A family-shaped restricted account (peer_auth.restricted's family,
// compartments, control, open; FF1 section 4.1) is held to the clearance
// rule: its conversation -- its kernel-verified process tree -- may hold a
// compartment's content and a plain member's, so a write's destination must
// be cleared for everything its tree read (access.WriteClearedKind, inside
// store.CanWriteKind). Its label is the projects of its tree's sessions
// (store.ConversationClearance's restricted case), which is exact only while
// it reads a fenced family member's content from a session its tree started
// there. So:
//
//   - its clearance is loaded for every call, whatever isolation.requests
//     says (familyClearance);
//   - a call bound -- by a session= handle, an earlier session_start, or the
//     agent-process identity -- to a fenced family's member its label does
//     not already hold is refused (familyBindingCovered), and so is one that
//     names a session there with session_id= to act as it: a session another
//     tree started, a resumed session pinned elsewhere, or a session
//     session_start could not link to the tree would read without the label
//     growing. A session session_start names is judged so before it is resumed
//     (mayResume), by the project it is in. One call goes through all the
//     same, and reads nothing: a `seam lock run` whose agent's shell has ended
//     releasing its own hold (lkReleaseOrphanedRun);
//   - the agent process its calls come from is the one the daemon picks from
//     the kernel's chain, never the one the client names (withAgentProcess),
//     so a call binds to, links to and is recorded against its own tree's
//     sessions alone. A session_start whose client named another is recorded
//     (access.refused, peer.claim);
//   - a session session_start creates is recorded before its answer carries
//     the project's text: every process of the caller's tree is marked with
//     the project (approval.Marks.Read), and one no conversation holds names
//     the agent of that tree (treeProcess, store.SetSessionTreeProcess). A
//     tree nothing can be recorded against starts no session there;
//   - session_start is judged after it binds, against the clearance read
//     again: the session it bound (sessionStartSlot, on a connection that
//     keeps no MCP session too) must be covered, or its answer (which carries
//     the project's briefing) is replaced by the refusal and the call is
//     undone -- a session it created is expired at once, and one it resumed
//     or adopted is put back as it was. Only a session it created is marked
//     for before that judgment: one that was there must be the tree's already;
//   - every call that passes marks its whole tree with what its clearance
//     holds before it runs (holdForCall): a call is answered by what any
//     process above it holds, so a process that outlives the one above it
//     keeps what it was answered. Text answered to a tree with no agent
//     program in it is recorded, once a job (access.unanchored, approval.Jobs).
//
// Every other restricted account -- bare, exclude, only -- carries no
// clearance, as before: B-D3's invariant keeps its reach to one unit.

import (
	"context"
	"errors"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// familyClearance runs next for a family-shaped restricted request with its
// clearance planted (access.WithGrants), refusing a call whose binding the
// clearance does not cover. A clearance that cannot be read refuses the call:
// without it the call could not be kept apart.
func (s *Server) familyClearance(ctx context.Context, req mcp.CallToolRequest, next mcpserver.ToolHandlerFunc) (*mcp.CallToolResult, error) {
	tool := req.Params.Name
	if s.cfg.DB == nil {
		return next(ctx, req)
	}
	g, err := s.restrictedClearance(ctx, tool)
	if err != nil {
		return errResult(tool, err)
	}
	ctx = access.WithGrants(ctx, g)
	noteCallClearance(ctx, g)
	if tool != "session_start" {
		if err := s.familyBindingCovered(ctx, g); err != nil {
			if res, ok, rerr := s.lkReleaseOrphanedRun(ctx, req); ok {
				return res, rerr
			}
			return errResult(tool, err)
		}
		if err := s.holdForCall(ctx, tool, g); err != nil {
			return errResult(tool, err)
		}
		return next(ctx, req)
	}
	s.recordClaim(ctx, tool)
	start := &sessionStartSlot{}
	ctx = context.WithValue(ctx, sessionStartSlotKey{}, start)
	res, err := next(ctx, req)
	if err != nil || res == nil || res.IsError {
		return res, err
	}
	after, err := s.judgeStart(ctx, tool, start)
	noteBindingJudged(ctx, err != nil)
	if err != nil {
		s.clearBinding(ctx)
		s.undoSessionStart(ctx, start)
		return errResult(tool, err)
	}
	// It stands: what it held back from a session that was already there is
	// written now (onceStartStands).
	for _, do := range start.stands {
		do()
	}
	noteCallClearance(ctx, after)
	return res, nil
}

// judgeStart records and judges what session_start bound (start), and returns
// the clearance it stands on. A session it created is its tree's own once the
// tree is marked with its project, so the mark comes before the clearance is
// read again; a session that was already there gets none, and must be covered
// by what the tree held.
func (s *Server) judgeStart(ctx context.Context, tool string, start *sessionStartSlot) (access.Grants, error) {
	if start.created != nil {
		unanchored, err := s.marks.Read(ctx, start.project, approval.Conversation{})
		if errors.Is(err, approval.ErrNoTree) {
			return access.Grants{}, untiedStartRefusal(ctx, start.project)
		}
		if err != nil {
			return access.Grants{}, s.unmarkedRefusal(tool, err)
		}
		s.recordUnanchored(ctx, tool, start.created.ID, unanchored)
	}
	g, err := s.restrictedClearance(ctx, tool)
	if err != nil {
		return access.Grants{}, err
	}
	if err := s.sessionStartCovered(ctx, g, start); err != nil {
		return access.Grants{}, err
	}
	return g, s.holdForCall(ctx, tool, g)
}

// holdForCall marks the caller's process tree with every fenced project its
// clearance g holds (approval.Marks.Hold), before the call is answered any of
// their text. A call it cannot record is refused, and what waits for its
// session does not ride on the refusal (noteBindingJudged).
func (s *Server) holdForCall(ctx context.Context, tool string, g access.Grants) error {
	unanchored, err := s.marks.Hold(ctx, g.Held())
	if err != nil {
		noteBindingJudged(ctx, true)
		return s.unmarkedRefusal(tool, err)
	}
	if len(unanchored) > 0 {
		s.recordUnanchored(ctx, tool, s.boundSession(ctx), unanchored...)
	}
	return nil
}

// unmarkedRefusal refuses a call whose process tree could not be marked.
func (s *Server) unmarkedRefusal(tool string, err error) error {
	if errors.Is(err, approval.ErrNoTree) {
		return fmt.Errorf("%w, so what this call reads would not count against where this agent writes: call seam "+
			"from the agent's own process, or tell the owner", err)
	}
	s.logger.Warn("mcp: mark a restricted account's process tree", "tool", tool, "error", err)
	return errors.New("this agent's process tree could not be recorded: try again")
}

// recordUnanchored records the first answers of fenced projects' text to a job
// with no agent program in its process tree (nil: none). An event that is not
// written is given back, so the job's next call records it.
func (s *Server) recordUnanchored(ctx context.Context, tool, sessionID string, unanchored ...*approval.Unanchored) {
	for _, u := range unanchored {
		if u == nil || s.cfg.Events == nil {
			continue
		}
		if _, err := s.cfg.Events.Record(ctx, u.Event("mcp", tool, sessionID)); err != nil {
			u.Lost()
			s.logger.Warn("mcp: record event", "kind", core.EventAccessUnanchored, "error", err)
		}
	}
}

// recordClaim records a call whose client named an agent process other than
// the one the daemon picked.
func (s *Server) recordClaim(ctx context.Context, tool string) {
	if claim := claimedProcess(ctx); claim != "" && s.cfg.Screening != nil {
		s.cfg.Screening.RecordRefused(ctx, screening.Refusal{Reason: screening.RefusedPeerClaim, Surface: "mcp",
			Tool: tool, Process: callerAgentProcess(ctx), Claimed: claim})
	}
}

// sessionStartSlotKey keys the slot familyClearance plants for session_start.
type sessionStartSlotKey struct{}

// sessionStartSlot is what session_start bound, for familyClearance's judgment
// after it: the project it bound, and how to put back what it changed. It is
// read from here rather than from the connection's binding, which a
// connection that keeps no MCP session never records (setBinding). Filled
// in place by the handler (noteSessionStart); same-goroutine, so no lock.
type sessionStartSlot struct {
	bound   bool
	project string
	// created is the session session_start created, when it created one.
	created *core.Session
	// prior is the row as it stood before session_start resumed or adopted
	// it, when it changed it.
	prior *core.Session
	// stands is what session_start leaves undone on a session that was
	// already there until the judgment after it passes (onceStartStands): a
	// refused call then leaves that session as it was.
	stands []func()
}

// noteSessionStart records what session_start bound in the slot
// familyClearance planted; a no-op for every other caller. created is the
// session it just created, prior the row it changed before the change; each
// nil when none.
func noteSessionStart(ctx context.Context, project string, created, prior *core.Session) {
	if slot, ok := ctx.Value(sessionStartSlotKey{}).(*sessionStartSlot); ok {
		slot.bound, slot.project, slot.created, slot.prior = true, project, created, prior
	}
}

// onceStartStands runs do once the call's session_start is known to stand:
// at once for a caller nothing judges after it binds, and for a family-shaped
// account's only after that judgment passes (familyClearance). session_start
// writes to a session that was already there -- its model, its
// session.started event -- through it, so a call refused after it bound
// leaves nothing on the session it named.
func onceStartStands(ctx context.Context, do func()) {
	if slot, ok := ctx.Value(sessionStartSlotKey{}).(*sessionStartSlot); ok {
		slot.stands = append(slot.stands, do)
		return
	}
	do()
}

// sessionStartCovered is familyBindingCovered for the session session_start
// just bound (start), with the refusal that fits it: a session it created
// could not be tied to the caller's tree, so starting another the same way
// would fail too.
func (s *Server) sessionStartCovered(ctx context.Context, g access.Grants, start *sessionStartSlot) error {
	if !start.bound {
		return s.familyBindingCovered(ctx, g)
	}
	if familyCovers(ctx, g, start.project) {
		return nil
	}
	if start.created != nil {
		return untiedStartRefusal(ctx, start.project)
	}
	return familyBindingRefusal(ctx, start.project)
}

// untiedStartRefusal refuses a session_start whose new session in project
// nothing ties to the caller's process tree.
func untiedStartRefusal(ctx context.Context, project string) error {
	return fmt.Errorf("account %s: session_start could not tie a session in project %s to this agent's own process "+
		"tree, so what it read there would not count against where it writes, and nothing was started -- call "+
		"it through seam on the computer the agent runs on, so the connection names its processes, or work in the "+
		"projects its sessions are in", access.AccountOf(ctx), project)
}

// undoSessionStart puts back what a refused session_start changed (start): a
// session it created is expired, so no active row outlives the refusal, and a
// row it resumed or adopted gets its status, project and recency back. Best
// effort: the refusal stands whatever this manages, and the idle reaper
// expires what it could not.
func (s *Server) undoSessionStart(ctx context.Context, start *sessionStartSlot) {
	switch {
	case start.created != nil:
		sess := *start.created
		sess.Status = core.SessionExpired
		if err := store.UpdateSession(ctx, s.cfg.DB, sess); err != nil {
			s.logger.Warn("session_start: expire a refused session", "session", sess.ID, "error", err)
			return
		}
		s.record(ctx, core.EventSessionEnded, sess.ID, sess.ProjectSlug, "", map[string]any{"reason": "refused"})
	case start.prior != nil:
		if err := store.UpdateSession(ctx, s.cfg.DB, *start.prior); err != nil {
			s.logger.Warn("session_start: restore a refused session", "session", start.prior.ID, "error", err)
		}
	}
}

// restrictedClearance loads the clearance of the restricted request in ctx.
func (s *Server) restrictedClearance(ctx context.Context, tool string) (access.Grants, error) {
	g, err := store.ConversationClearance(ctx, s.cfg.DB, store.ConversationRef{}, s.now())
	if err != nil {
		s.logger.Warn("mcp: load a restricted account's clearance", "tool", tool, "error", err)
		return access.Grants{}, errors.New("this agent's clearance could not be checked: try again")
	}
	return g, nil
}

// familyBindingCovered refuses a call whose binding is a fenced family's
// member the clearance g does not already hold: every label entry the
// project contributes (access.Topology.LabelEntries) must be in g's label. A
// binding to anything else -- an open project, the global scope, none -- is
// the View's and the matrix's to judge, as before. The verdict is recorded for
// what the call's result may carry (noteBindingJudged).
func (s *Server) familyBindingCovered(ctx context.Context, g access.Grants) error {
	err := s.familyBinding(ctx, g)
	noteBindingJudged(ctx, err != nil)
	return err
}

// familyBinding judges the sessions the call is bound to and acts as: its
// binding, by the project recorded with it and by the bound session's own
// (boundInto), and the session its session_id= names (namedActor), which is
// judged whatever the binding is, since it is the one the handler acts as. It
// is nil when the clearance g covers each (familyCovers), and for a call bound
// to nothing that names nothing; else the refusal.
func (s *Server) familyBinding(ctx context.Context, g access.Grants) error {
	if b, how, ok := s.bindingFrom(ctx); ok {
		if !familyCovers(ctx, g, b.project) {
			return familyBindingRefusal(ctx, b.project)
		}
		own, differs, err := s.boundInto(ctx, b, how)
		if err != nil {
			return err
		}
		if differs && !familyCovers(ctx, g, own.project) {
			return familyBindingRefusal(ctx, own.project)
		}
	}
	if b, ok := namedActor(ctx); ok && !familyCovers(ctx, g, b.project) {
		return familyBindingRefusal(ctx, b.project)
	}
	return nil
}

// familyCovers reports whether a binding to project is covered by the
// clearance g: project is no fenced family's member reachable from ctx, or g's
// label holds every entry it contributes (labelHolds).
func familyCovers(ctx context.Context, g access.Grants, project string) bool {
	if project == "" || !access.Visible(ctx, project) {
		return true
	}
	if _, member := g.Topology().PathOf(project); !member {
		return true
	}
	return labelHolds(g, project)
}

// familyBindingRefusal refuses a call bound to a session in project that the
// caller's tree did not start there.
func familyBindingRefusal(ctx context.Context, project string) error {
	return fmt.Errorf("account %s: this call is bound to a session in project %s that this agent's own process "+
		"tree did not start there, so what it reads would not count against where it writes -- start this "+
		"agent's own session there with session_start (no name), or work in the projects its sessions are in",
		access.AccountOf(ctx), project)
}

// treeProcess is the process a session session_start creates with no
// conversation to link it to is recorded against
// (store.SetSessionTreeProcess), or "" for none: for a family-shaped
// restricted account, the agent process the daemon picked for the call
// (callerAgentProcess). It is that hop's whole key (access.ProcessToken.Key:
// boot, pid, start time, and the relay that reported it), so no later process
// -- a reused pid, or one of another boot whose start time, counted from that
// boot, happens to match -- ever names it.
func treeProcess(ctx context.Context) string {
	v, ok := access.FromContext(ctx)
	if !ok || !v.ChainHolds() || v.Principal().Kind != access.KindRestricted {
		return ""
	}
	return approval.StampKey(v.Principal(), callerAgentProcess(ctx))
}

// restrictedClearanceRefusal is clearanceRefusal for a restricted account: the
// projects its conversation's writes are cleared for that it reaches, and
// nothing it holds (access.RestrictedClearanceRefusal).
func restrictedClearanceRefusal(ctx context.Context, account, target string, g access.Grants) error {
	var writable []string
	for _, p := range g.ClearedProjects() {
		if access.Writable(ctx, p) {
			writable = append(writable, p)
		}
	}
	return access.RestrictedClearanceRefusal(account, target, writable)
}
