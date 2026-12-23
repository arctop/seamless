package mcp

import (
	"context"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/agentproc"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// Process binding: how a connection reaches the session its own agent's hook
// created, without a session_start call.
//
// A Claude Code or Codex session reaches the daemon on two channels that share
// nothing on the wire. The SessionStart hook creates the ambient session; the
// MCP connection carries the agent's tool calls under a transport id that names
// no client (memory mcp-session-id-opaque-and-restart-unstable). Until this
// binding existed every connection therefore started unbound, and any call that
// needed a project or a session had to infer one from whichever agents were
// active -- an inference that refuses, rightly, as soon as agents work in two
// repos at once. Most of the agents' tool errors were that refusal, and their
// attempts to cure it with session_start were most of the rest.
//
// What the two channels share is the process that spawned them. `seam hook`
// names it on session-start and the daemon stamps it on the ambient session;
// `seam mcp-proxy` / `seam mcp-headers` / the CLI dial name it on every request
// (see internal/agentproc). A request naming the process that exactly one live
// ambient session is stamped with belongs to that session.
//
// This is identification, not inference: nothing is chosen from circumstantial
// evidence such as recency, so it binds like session_start does -- the isolation
// fence judges the call against this session's project, and a confidential
// project's own agents can read it without a ritual. It is also durable in a way
// the in-memory binding is not: it lives in the session row and on every
// request, so it survives a daemon restart and a client re-initialize alike.

// AgentProcessHeader names the agent process (agentproc.Anchor) that launched
// the MCP client: Claude Code's headersHelper output, the mcp-proxy bridge and
// the seam CLI's dial all send it. A client that sends none -- an older seam, or
// any client Seamless did not launch -- binds only through session_start, as
// before.
const AgentProcessHeader = "X-Seamless-Agent-Process"

type agentProcessKey struct{}

// callerAgentProcess is the agent process this call comes from, or "": the one
// its connection named, and for a family-shaped restricted account the one the
// daemon picked (withAgentProcess).
func callerAgentProcess(ctx context.Context) string {
	proc, _ := ctx.Value(agentProcessKey{}).(string)
	return proc
}

// claimedProcessKey carries the agent process a client named when the daemon
// picked another.
type claimedProcessKey struct{}

// claimedProcess is the agent process the client named, when the one the
// daemon picked for this call is another; else "". It names a session only
// for a judgment (listedProcessSession), as session= does.
func claimedProcess(ctx context.Context) string {
	proc, _ := ctx.Value(claimedProcessKey{}).(string)
	return proc
}

// withAgentProcess is ctx with the agent process its request comes from. For
// everyone but a family-shaped restricted account that is claim, the one the
// client named, when it is well formed: anything else could only fail to
// match. For such an account the daemon picks it from the kernel's chain and
// program names, as the hooks do when they stamp a session (approval.Marks):
// claim only chooses among hops no program name tells apart, and a request
// with no chain to pick from comes from no process. A claim that names another
// process is kept apart (claimedProcess).
func (s *Server) withAgentProcess(ctx context.Context, claim string) context.Context {
	if !agentproc.Valid(claim) {
		claim = ""
	}
	proc := claim
	if r, shaped := s.marks.Reader(ctx, claim); shaped {
		proc = ""
		if r.OK {
			proc = r.Agent.AgentID()
			if !r.Claimed(claim) {
				ctx = context.WithValue(ctx, claimedProcessKey{}, claim)
			}
		}
	}
	if proc == "" {
		return ctx
	}
	return context.WithValue(ctx, agentProcessKey{}, proc)
}

// processSessionSlotKey keys the per-call memo logMiddleware plants.
type processSessionSlotKey struct{}

// processSessionSlot memoizes processSession for one tool call. Scope and
// isolation resolution consult the binding several times per call, and each
// lookup is a query; the answer cannot change within a call that has not
// changed it, so it is asked once. Same-goroutine hand-off, like
// attributionSlot, so no lock.
type processSessionSlot struct {
	done bool
	sess core.Session
	ok   bool
}

// processSession returns the live ambient session the calling agent process
// owns: exactly one active ambient session on the caller's host, started by the
// caller's own principal (ownProcessSessions), stamped with the identity this
// connection named -- or, when there is none, the one the idle reaper expired
// while the agent was away, revived (reviveProcessSession). No
// row (no identity sent, a session already ended, an older hook) and several
// rows (a process hosting more than one live session -- a Claude Code process
// runs one at a time and ends the previous one on /clear and /resume, so this is
// some other host whose calls cannot be pinned) both report false, and the
// caller falls back to everything that applied before. A lookup failure is
// logged and reports false for the same reason: the binding is an improvement on
// the fallback, never a new way to fail.
func (s *Server) processSession(ctx context.Context) (core.Session, bool) {
	sess, ok := s.listedProcessSession(ctx)
	if ok && !access.Visible(ctx, sess.ProjectSlug) {
		return core.Session{}, false
	}
	return sess, ok
}

// listedProcessSession is processSession before the lock: it also returns the
// caller's own session when it lies in a project the owner has locked
// and this connection holds no lease on. Such a session
// binds nothing (getBinding drops it); lockedBinding finds it, so a call that
// would resolve through it is refused at the lock rather than inferred into
// another project. With no lock it is processSession exactly.
func (s *Server) listedProcessSession(ctx context.Context) (core.Session, bool) {
	proc := callerAgentProcess(ctx)
	if proc == "" || s.cfg.DB == nil {
		return core.Session{}, false
	}
	slot, memo := ctx.Value(processSessionSlotKey{}).(*processSessionSlot)
	if memo && slot.done {
		return slot.sess, slot.ok
	}
	sess, ok := s.lookupProcessSession(ctx, proc)
	if claim := claimedProcess(ctx); !ok && claim != "" {
		// A family-shaped account's process with no session of its own, whose
		// client names another's: a seam lock run whose agent's shell ended
		// names that agent still. The call is bound to that session as one
		// that names it by session= is, and judged as one (familyBinding);
		// nothing takes it for the caller's own (ownSession, inferable).
		sess, ok = s.soleProcessSession(ctx, claim)
	}
	// The agent-process header is the client's own claim. Under peer_auth it may
	// name only a session this connection's OS account may reach: a forged
	// identity pointing at an agent elsewhere binds nothing. A locked project
	// is the owner's own, so the owner's session there is kept.
	if ok && !access.Visible(ctx, sess.ProjectSlug) && !access.Locked(ctx, sess.ProjectSlug) {
		sess, ok = core.Session{}, false
	}
	// Nor may it name a session another principal started in a project both
	// reach (access.SessionAccountOK): a restricted account's agent and the
	// owner's never bind to each other's sessions. The call proceeds unbound.
	if ok && !access.SessionAccountOK(ctx, sess.Account) {
		sess, ok = core.Session{}, false
	}
	if memo {
		slot.done, slot.sess, slot.ok = true, sess, ok
	}
	return sess, ok
}

func (s *Server) lookupProcessSession(ctx context.Context, proc string) (core.Session, bool) {
	host := s.callerHost(ctx)
	sessions, err := s.ownProcessSessions(ctx, host, proc)
	if err != nil {
		s.logger.Warn("mcp: process binding lookup", "error", err)
		return core.Session{}, false
	}
	switch len(sessions) {
	case 1:
		return sessions[0], true
	case 0:
		return s.reviveProcessSession(ctx, host, proc)
	default:
		return core.Session{}, false
	}
}

// soleProcessSession is lookupProcessSession for a process that is not the
// caller's: it reads, and revives nothing.
func (s *Server) soleProcessSession(ctx context.Context, proc string) (core.Session, bool) {
	sessions, err := s.ownProcessSessions(ctx, s.callerHost(ctx), proc)
	if err != nil {
		s.logger.Warn("mcp: claimed process lookup", "error", err)
		return core.Session{}, false
	}
	if len(sessions) != 1 {
		return core.Session{}, false
	}
	return sessions[0], true
}

// ownProcessSessions is store.ActiveAmbientByAgentProcess without the sessions
// another principal started (access.SessionAccountOK). A process runs as one OS
// account, so such a row is never this process's own second session: only a
// stamp the other principal's hook put there, from a header it may forge. Left
// in, it would make the caller's own session ambiguous (two rows bind
// neither) or, as the sole row, stand in for the caller's own expired session
// and stop its revival, before listedProcessSession dropped it anyway. With
// peer_auth off every session the owner's agents start carries no account and
// nothing is filtered.
func (s *Server) ownProcessSessions(ctx context.Context, host, proc string) ([]core.Session, error) {
	sessions, err := store.ActiveAmbientByAgentProcess(ctx, s.cfg.DB, host, proc)
	if err != nil {
		return nil, err
	}
	own := sessions[:0]
	for _, sess := range sessions {
		if access.SessionAccountOK(ctx, sess.Account) {
			own = append(own, sess)
		}
	}
	return own, nil
}

// reviveProcessSession is the process binding for an agent whose session the
// idle reaper expired while it was away: this call, from the same live process,
// is proof of life, so the session is reactivated and bound
// (store.ReviveExpiredAgentSession says which sessions qualify). The revival is
// recorded as the mirror of the reaper's session.ended, so the console's
// timeline shows the session coming back rather than a heartbeat from nowhere.
// If a concurrent call revived it first, the live row is simply read again.
//
// A restricted account's agent is revived exactly as the owner's is, and only
// ever in its own session. The agent-process header is the client's own claim
// and the revival is a write, so the store reopens only a session the caller's
// own principal started, in a project it may still place one in: a header
// naming the owner's agent, or another account's, reopens nothing, and
// neither does the owner's header naming an account's agent.
func (s *Server) reviveProcessSession(ctx context.Context, host, proc string) (core.Session, bool) {
	sess, ok, err := store.ReviveExpiredAgentSession(ctx, s.cfg.DB, host, proc, time.Now().UTC())
	if err != nil {
		s.logger.Warn("mcp: process binding revive", "error", err)
		return core.Session{}, false
	}
	if ok {
		s.record(ctx, core.EventSessionStarted, sess.ID, sess.ProjectSlug, "",
			map[string]any{"resumed": true, "revived": true, "agent_process": true})
		return sess, true
	}
	sessions, err := s.ownProcessSessions(ctx, host, proc)
	if err != nil || len(sessions) != 1 {
		return core.Session{}, false
	}
	return sessions[0], true
}
