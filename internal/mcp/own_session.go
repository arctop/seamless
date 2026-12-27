package mcp

// The caller's own session. What waits for a session -- its claim notices,
// its board messages, and the once-only lease, grant and move notices that
// ride on the same result -- is handed only to a call of that session's own:
// taking one is what marks it delivered, and a notice that waits is late
// while one handed to another caller is lost. A session is the caller's own
// when it is
//
//   - one this connection bound with session_start, or another connection of
//     the same agent process did (agentBound): the agent works in it, and a
//     seam command from its shell is a connection of its own;
//   - the session of the agent's own process: the one its conversation's row
//     is stamped with, or, for a session no conversation holds, the process
//     tree it was recorded against;
//   - one with the conversation's identity, where the call identified one.
//
// Every project is held to it, open or fenced. Acting as a session by name is
// a different matter and is judged where it always was (familyBinding,
// speakAs): a call that names a peer's session still acts as it where that is
// allowed, and is answered with its own result and nothing that waited.
//
// The same judge keeps a call that names no session from being inferred into
// another agent's (inferable): the ambient fallback and session_start's
// same-directory adoption see only sessions the caller could own.

import (
	"context"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// callerProcessKnown reports whether anything says which agent process the
// call comes from: a family-shaped restricted account is always judged by its
// connection's kernel-verified chain, everyone else by the agent process the
// request named, when it named one.
func callerProcessKnown(ctx context.Context) bool {
	return access.FamilyShaped(ctx) || callerAgentProcess(ctx) != ""
}

// callerIsProcess reports whether the call comes from the agent process a
// session is tied to: stamp is the agent process stamped on the session's
// conversation row, tree the process tree a session no conversation holds
// was recorded against (store.SetSessionTreeProcess); either may be "". It
// is the one place the own-session rule asks which process a call comes
// from. A family-shaped restricted account is answered from the kernel's
// chain for its connection, a hop named stamp or keyed tree; everyone else
// from the agent process the request named.
func callerIsProcess(ctx context.Context, stamp, tree string) bool {
	if !access.FamilyShaped(ctx) {
		return stamp != "" && stamp == callerAgentProcess(ctx)
	}
	v, ok := access.FromContext(ctx)
	return ok && v.ChainHolds() && (approval.InChain(v.Principal(), stamp) || approval.KeyInChain(v.Principal(), tree))
}

// sessionProcesses answers the processes sess is tied to: the agent process
// stamped on its conversation's own row (its ambient session, else sess
// itself), and the process tree it was recorded against. Each is "" when
// none was.
func (s *Server) sessionProcesses(ctx context.Context, sess core.Session) (stamp, tree string, err error) {
	row := sess.ID
	if sess.ExternalClient != "" && sess.ExternalSessionID != "" {
		amb, found, err := store.AmbientSessionByExternalIdentity(ctx, s.cfg.DB, sess.ExternalClient, sess.ExternalSessionID)
		if err != nil {
			return "", "", err
		}
		if found {
			row = amb.ID
		}
	}
	procs, err := store.SessionAgentProcesses(ctx, s.cfg.DB, []string{row})
	if err != nil {
		return "", "", err
	}
	if tree, err = store.SessionTreeProcess(ctx, s.cfg.DB, sess.ID); err != nil {
		return "", "", err
	}
	return procs[row].AgentProcess, tree, nil
}

// ownSession reports whether sess is the caller's own session, as the rule
// above has it. A caller nothing identifies -- a client that names no agent
// process, outside a family-shaped account -- cannot be told from the
// session's own, and is answered as before, and so is one that names a session
// no process is recorded for, outside such an account: a client without hooks
// started it, and its own later connections (seam board wait beside it) name
// it the same way. A session that cannot be read is nobody's: what waits for
// it still waits.
func (s *Server) ownSession(ctx context.Context, sess core.Session) bool {
	if !access.SessionAccountOK(ctx, sess.Account) {
		return false
	}
	if b, ok := s.rawBinding(ctx); ok && b.sessionID == sess.ID && b.account == access.AccountOf(ctx) {
		return true
	}
	if !callerProcessKnown(ctx) {
		return true
	}
	if s.agentBound(ctx, sess.ID) {
		return true
	}
	if c, ok := identifiedConversation(ctx); ok && !access.FamilyShaped(ctx) {
		if sess.ID == c.homeSession.ID || (c.ref.SessionID != "" && sess.ID == c.ref.SessionID) {
			return true
		}
		if c.ref.Client != "" && sess.ExternalClient == c.ref.Client && sess.ExternalSessionID == c.ref.ExternalID {
			return true
		}
	}
	stamp, tree, err := s.sessionProcesses(ctx, sess)
	if err != nil {
		s.logger.Warn("mcp: own session", "session", sess.ID, "error", err)
		return false
	}
	if stamp == "" && tree == "" && !access.FamilyShaped(ctx) {
		return true
	}
	return callerIsProcess(ctx, stamp, tree)
}

// ownCall reports whether the session the call is credited to by
// identification (identifiedSession) is the caller's own. A call credited to
// none is: nothing that waits for a session is found for it, and the lease,
// grant and move notices it may carry are its own chain's and conversation's.
// The answer is kept for the call (bindingVerdict), so the layers outside
// logMiddleware, whose context lacks the call's slots, read the one
// logMiddleware judged after the handler ran.
func (s *Server) ownCall(ctx context.Context) bool {
	v, planted := ctx.Value(bindingVerdictKey{}).(*bindingVerdict)
	if planted && v.ownJudged {
		return v.own
	}
	own := s.ownSessionID(ctx, s.identifiedSession(ctx))
	if planted {
		v.ownJudged, v.own = true, own
	}
	return own
}

// ownSessionID is ownSession for the session with id, "" being no session.
// The agent's own process binding -- one made by the process the call comes
// from, not by another its client claimed -- and a caller nothing identifies
// are answered without a read.
func (s *Server) ownSessionID(ctx context.Context, id string) bool {
	if id == "" || s.cfg.DB == nil {
		return true
	}
	if b, how, ok := s.bindingFrom(ctx); ok && how == boundByProcess && b.sessionID == id && claimedProcess(ctx) == "" {
		return true
	}
	if !callerProcessKnown(ctx) {
		// Nothing to tell the caller by: answered as before, without a read.
		// No binding names another principal's session (getBinding).
		return true
	}
	sess, found, err := store.SessionByID(ctx, s.cfg.DB, id)
	if err != nil || !found {
		return false
	}
	return s.ownSession(ctx, sess)
}

// inferable reports whether a call that names no session may be inferred
// into sess: never another principal's, and for a family-shaped restricted
// account only a session of the caller's own process tree, in every project.
// Whether its project is covered (familyCovers) does not answer that: an
// open project is always covered, and a fenced one is as soon as the tree
// has any session there, while the session inferred may be another tree's.
func (s *Server) inferable(ctx context.Context, sess core.Session) bool {
	if !access.SessionAccountOK(ctx, sess.Account) {
		return false
	}
	if !access.FamilyShaped(ctx) {
		return true
	}
	stamp, tree, err := s.sessionProcesses(ctx, sess)
	if err != nil {
		s.logger.Warn("mcp: session inference", "session", sess.ID, "error", err)
		return false
	}
	return callerIsProcess(ctx, stamp, tree)
}
