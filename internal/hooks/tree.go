package hooks

// The process trees of a family-shaped restricted account at the hooks
// (approval.Marks, store migration 080). Such an account's label -- where its
// agent may still write -- is what its process tree read, so the hooks:
//
//   - record a fenced project's text against the tree the kernel's chain gives
//     before they answer it (mayRead), and answer none of it when that fails:
//     a briefing, a prompt's recall, a subagent's briefing, what a plan
//     capture recalls. That is every project the answer was drawn from, the
//     targets of a grant beside the home included. A tool-time rule that refuses is the one exception: to
//     an agent that holds the project already it is shown with the record
//     still to be written (treeAnswer, toolrules.go);
//   - carry what a conversation holds into the tree that starts, resumes or
//     speaks as it (markStart, speaksAs), whatever comes of its session, and
//     take nothing from the process that ran it before;
//   - let a hook act only in a session its own tree runs (familyReach). A
//     session whose process ended is taken over by a SessionStart alone, which
//     carries first; a SessionEnd that outlived its agent may end it, answers
//     nothing and replaces no findings;
//   - stamp a session with the process the daemon picked, never the one the
//     client named (stampTree); a name that differs is a refused claim
//     (access.refused, peer.claim).
//
// Every other request -- the owner's, a bare restricted account's, one with
// peer_auth off -- reads and writes nothing here.

import (
	"context"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// sessionUse is what a hook wants of the session it names (sessionReachFor).
type sessionUse uint8

const (
	// useAct: the hook speaks as the session's agent.
	useAct sessionUse = iota
	// useStart: a SessionStart, which may take over a session whose process
	// ended.
	useStart
	// useEnd: a SessionEnd, which may end one (reachEnded).
	useEnd
	// useSend: a detached sender's route -- a transcript, a usage push -- and
	// the answers that ask for one. Neither the sender's tree nor the
	// asker's holds the agent, so the session's tree is not asked; the route
	// writes only what its own agent's hooks asked for, into a session of the
	// same account and client, and answers no text.
	useSend
)

// conversationOf names a hook's conversation as its session row does; the
// zero value for a hook that names none.
func conversationOf(client Client, externalID string) approval.Conversation {
	if externalID == "" {
		return approval.Conversation{}
	}
	return approval.Conversation{Client: client.externalIdentity(), ID: externalID}
}

// mayRead reports whether the text of projects may be answered to this hook,
// once it is recorded against the caller's process tree
// (approval.Marks.ReadAll): true at once for every request but a family-shaped
// restricted account's, and for projects that are not fenced. projects are all
// the answer was drawn from, the granted ones read beside a home among them: a
// grant is in the label only while the process that holds it is in the
// caller's chain. hook names the event for the record of a tree with no agent
// program in it. A failure is a hook error, and false.
func (h *Handler) mayRead(ctx context.Context, client Client, externalID string, projects []string, hook string) bool {
	unanchored, err := h.marks.ReadAll(ctx, projects, conversationOf(client, externalID))
	if err != nil {
		h.recordHookError(ctx, "tree-mark", client, err, "hook", hook)
		return false
	}
	if len(unanchored) > 0 && h.events != nil {
		h.recordBehind(ctx, func(ctx context.Context) {
			for _, u := range unanchored {
				if _, err := h.events.Record(ctx, u.Event("hooks", hook, "")); err != nil {
					u.Lost()
					h.recordHookError(ctx, "record-unanchored", client, err)
				}
			}
		})
	}
	return true
}

// mayReadCWD is mayRead for the project cwd is in, looked up only for the one
// request mayRead records for. A cwd that cannot be placed answers nothing.
func (h *Handler) mayReadCWD(ctx context.Context, client Client, externalID, host, cwd, hook string) bool {
	if !h.shaped(ctx) {
		return true
	}
	project, err := store.ResolveProjectForCWD(ctx, h.db, host, cwd)
	if err != nil {
		h.recordHookError(ctx, "tree-mark-project", client, err, "hook", hook)
		return false
	}
	return h.mayRead(ctx, client, externalID, []string{project}, hook)
}

// shaped reports whether the request is a family-shaped restricted account's.
func (h *Handler) shaped(ctx context.Context) bool {
	_, ok := h.marks.Reader(ctx, "")
	return ok
}

// markStart records a SessionStart against the caller's tree before anything
// is answered to it (approval.Marks.Start), and a claim the kernel's chain does
// not bear out. false means nothing could be recorded: the start reads
// nothing and starts no session.
func (h *Handler) markStart(ctx context.Context, client Client, externalID, source, claim string) bool {
	r, shaped := h.marks.Reader(ctx, claim)
	if !shaped {
		return true
	}
	if err := h.marks.Start(ctx, conversationOf(client, externalID), source); err != nil {
		h.recordHookError(ctx, "tree-start", client, err)
		return false
	}
	if !r.Claimed(claim) {
		h.record(ctx, func(ctx context.Context) {
			h.screening.RecordRefused(ctx, screening.Refusal{Reason: screening.RefusedPeerClaim, Surface: "hooks",
				Tool: "session-start", Process: r.Agent.AgentID(), Claimed: claim})
		})
	}
	return true
}

// boundTo reports whether the agent's MCP connection, which names the process
// claim, binds to the session a start just stamped: any claim, as always, but
// for a family-shaped restricted account the one the daemon stamped.
func (h *Handler) boundTo(ctx context.Context, claim string) bool {
	r, shaped := h.marks.Reader(ctx, claim)
	return claim != "" && (!shaped || (r.OK && r.Claimed(claim)))
}

// untiedNotice is the SessionStart context for a restricted account whose
// start could not be recorded against its process tree.
func untiedNotice(account string) string {
	return "<seam-briefing>\nSeamless: account " + account + ": this session could not be tied to this agent's own " +
		"process tree, so what it reads would not count against where it writes. Nothing was read, and this session " +
		"is not recorded. Start the agent again; if it stays so, tell the owner.\n</seam-briefing>"
}

// familyReach is sessionReachFor's judgment of one session of a family-shaped
// restricted account in a project it writes: sess, or, for a session the
// conversation linked, the conversation's ambient row (ambient, its zero value
// when there is none), whose process decides for both.
//
//   - Its process is one of the caller's chain: the caller's own (reachOK).
//   - No process is recorded: foreign in a fenced project, and the account's
//     to act in elsewhere, as before.
//   - Its process still runs, or is not known to have ended: foreign.
//   - It ended: a start may take the session over, an end may end it
//     (reachEnded), and every other hook is foreign until a start did.
//
// The row's status decides nothing: a session is ended, by its agent or by the
// idle reaper, while its process still works. One that holds a lease or a
// grant is its own tree's alone, whatever became of its process.
func (h *Handler) familyReach(ctx context.Context, r approval.Reader, sess, ambient core.Session, use sessionUse) sessionReach {
	row := sess
	if !sess.Ambient && ambient.ID != "" {
		row = ambient
	}
	procs, err := store.SessionAgentProcesses(ctx, h.db, []string{row.ID})
	if err != nil {
		h.logger.Warn("hooks: a session's agent process", "session_id", row.ID, "error", err)
		return reachForeign
	}
	stamp := procs[row.ID].AgentProcess
	if r.InChain(stamp) {
		return reachOK
	}
	if h.holdsAccess(ctx, sess.ID) {
		return reachForeign
	}
	switch {
	case use == useSend:
		return reachOK
	case stamp == "":
		fenced, err := store.Fenced(ctx, h.db, sess.ProjectSlug)
		if err != nil {
			h.logger.Warn("hooks: a session's project", "session_id", sess.ID, "error", err)
		}
		if err != nil || fenced {
			return reachForeign
		}
		return reachOK
	case !h.marks.StampEnded(r, stamp):
		return reachForeign
	case use == useStart:
		return reachOK
	case use == useEnd:
		return reachEnded
	}
	return reachForeign
}

// speaksAs carries what the conversation a hook names holds into the caller's
// tree when the session is not that tree's own (approval.Marks.Speak): a
// process the client resumed and no SessionStart was recorded for holds the
// conversation's text all the same. false: it could not be recorded.
func (h *Handler) speaksAs(ctx context.Context, client Client, externalID string) bool {
	if err := h.marks.Speak(ctx, conversationOf(client, externalID)); err != nil {
		h.recordHookError(ctx, "tree-speak", client, err)
		return false
	}
	return true
}

// stampTree makes the ambient session id name the caller's own agent process
// (approval.Marks.Stamp). shaped is false, and nothing is done, for every
// request but a family-shaped restricted account's; ok is whether the session
// is the caller's now.
func (h *Handler) stampTree(ctx context.Context, client Client, id, externalID, claim string) (shaped, ok bool) {
	if !h.shaped(ctx) {
		return false, true
	}
	ok, err := h.marks.Stamp(ctx, id, conversationOf(client, externalID), claim)
	if err != nil {
		h.recordHookError(ctx, "ambient-agent-process", client, err)
		return true, false
	}
	return true, ok
}

// familySession reports whether a session named by id or name, not by its
// conversation, is the caller's own tree's: true for every request but a
// family-shaped restricted account's. A session no conversation holds is its
// tree's by the process it was started from.
func (h *Handler) familySession(ctx context.Context, sess core.Session) bool {
	r, shaped := h.marks.Reader(ctx, "")
	if !shaped {
		return true
	}
	var ambient core.Session
	if !sess.Ambient && sess.ExternalSessionID != "" {
		amb, found, err := store.AmbientSessionByExternalIdentity(ctx, h.db, sess.ExternalClient, sess.ExternalSessionID)
		if err != nil {
			h.logger.Warn("hooks: a session's conversation", "session_id", sess.ID, "error", err)
			return false
		}
		if found && access.SessionAccountOK(ctx, amb.Account) {
			ambient = amb
		}
	}
	if sess.ExternalSessionID == "" {
		tree, err := store.SessionTreeProcess(ctx, h.db, sess.ID)
		if err != nil {
			h.logger.Warn("hooks: a session's process tree", "session_id", sess.ID, "error", err)
			return false
		}
		if tree != "" {
			return r.KeyInChain(tree)
		}
	}
	return h.familyReach(ctx, r, sess, ambient, useAct) == reachOK
}
