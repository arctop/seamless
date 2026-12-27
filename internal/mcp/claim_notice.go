package mcp

// Claim notices at the MCP edge: a session that lost a claim -- another
// session took it once its lease lapsed, the owner released it, or the reaper
// released it after the lease lapsed (store.RecordClaimNotice) -- learns it in
// the next tool result credited to it, once (store.DeliverClaimNotices). The
// hooks deliver the same notices in a prompt's or a session start's injection
// (internal/hooks/claim_notice.go); whichever reaches the session first carries
// each one. The same rows carry notices that are not losses, delivered the
// same way: a gate someone else cleared on a step the session holds, a
// warrant's state, and a tell an earlier release recorded (the tell feature,
// retired for the message board). The message board's messages
// (board_deliver.go) follow them in the same result.

import (
	"context"

	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/store"
)

// SeamCLIClient is the client name the seam CLI initializes with, and says
// again in ClientHeader on every request (cmd/seam/main.go, dialWith; a test
// there pins its copy). The CLI prints a result's first text item and nothing
// after it.
const SeamCLIClient = "seam-cli"

// claimNoticeMiddleware appends the notices of the claims the call's session
// lost to its result, one text item each, after the handler's own. The session
// is the one the call identified (identifiedSession: a session the call started
// or ended, a session= handle, the binding; never the ambient fallback), and
// only when it is the caller's own (addNotices), which is why it runs just
// inside logMiddleware, whose slots that reads. The
// notices carry ids, a slug, times and at most a session name the caller may
// see (store.ClaimNoticeTexts), the kind of text the grant notices carry, so
// the tool.call event may keep them. A call from the seam CLI gets none: the
// CLI shows only a result's first text item, so a notice there would be spent
// unread, and the agent's next prompt or tool call carries it instead. It is
// told how many wait instead (markPendingNotices), which is how
// `seam task wait` wakes a session that has something waiting, and the result
// is marked as the CLI's (SeamCLIMetaKey). A call that may not act as the
// session it is bound to is handed nothing of that session's, and its notices
// wait for a call of its own (actsAsBound, result_notices.go). With none
// pending it costs one indexed read.
func (s *Server) claimNoticeMiddleware(next mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		res, err := next(ctx, req)
		if err != nil || res == nil || s.cfg.DB == nil {
			return res, err
		}
		if fromSeamCLI(ctx) {
			s.markPendingNotices(ctx, res)
			return res, err
		}
		if !s.actsAsBound(ctx, req.Params.Name, res) {
			return res, err
		}
		s.addNotices(ctx, res, func() []string { return s.takeClaimNotices(ctx) })
		// The board's messages (the message_board feature) follow the
		// notices, one <seam-message> block each (board_deliver.go).
		s.addNotices(ctx, res, func() []string { return s.deliverBoardToCall(ctx, req.Params.Name) })
		return res, err
	}
}

// takeClaimNotices takes the notices waiting for the session the call
// identified (identifiedSession, as the board's messages are: never the
// ambient fallback, which would hand one agent's notices to another client)
// and answers their texts.
func (s *Server) takeClaimNotices(ctx context.Context) []string {
	sessionID := s.identifiedSession(ctx)
	if sessionID == "" || access.ExecutorOf(ctx) != "" {
		return nil
	}
	notices, err := store.DeliverClaimNotices(ctx, s.cfg.DB, []string{sessionID}, s.now())
	if err != nil {
		// Nothing was claimed, so the next result carries them.
		s.logger.Warn("mcp: claim notices", "session", sessionID, "error", err)
		return nil
	}
	return store.ClaimNoticeTexts(ctx, s.cfg.DB, notices)
}

// ClientHeader names the seam CLI on every request its connection sends
// (cmd/seam's dial), beside the client name it gives at initialize. mcp-go
// keeps that name in memory, per MCP session, so a daemon restart forgets it
// while the session id, which is stateless, still works: a seam connection
// that outlives a restart (a seam task wait or board wait polling across an
// update) would pass for an agent's, be told no counts and be handed the
// notices it never shows. The header comes with every request, so a
// restarted daemon still knows the connection. Like the client name it is
// the caller's own word, and it can only cost the caller its notices: the
// counts it buys are the identified session's, as any call's notices are.
const ClientHeader = "X-Seamless-Client"

type seamCLIHeaderKey struct{}

// SeamCLIMetaKey marks a result the daemon answered as the seam CLI's: the
// counts are said (an absent one is zero) and no notice or message is in
// it. A wait cannot trust an unmarked answer to count -- a daemon older than
// the mark and ClientHeader knows the CLI only by its initialize, which a
// restart forgets -- so it dials afresh for its next poll (cmd/seam's
// waitConn).
const SeamCLIMetaKey = "seamless/seam_cli"

// PendingNoticesMetaKey is the _meta key under which a seam CLI call's result
// says how many notices wait for the session the call identified. Only a
// count travels -- never a notice's words, which only the agent's own prompt
// or tool call carries, once.
const PendingNoticesMetaKey = "seamless/pending_notices"

// NoticesWithheldMetaKey marks a seam CLI call's result whose counts are left
// out because the session the call identified is not the caller's own
// (ownCall): what waits there is not said, and an absent count is not zero. It
// is there, and true, only then. A wait ends on it instead of polling for a
// count that never comes (cmd/seam's waitConn).
const NoticesWithheldMetaKey = "seamless/notices_withheld"

// markPendingNotices puts the count of the notices waiting for the session a
// seam CLI call identified into the result's _meta, when there are any. The
// session must be one the call named or is bound to (a session= handle, a
// session the call started, the connection's or the agent process's
// binding): never the ambient fallback, which would wake a wait in one
// terminal for another agent's notices. With the message board on, the
// messages waiting for it count as notices, and are counted again on their
// own under PendingMessagesMetaKey. The count claims nothing. Every result
// it is given is marked as the CLI's (SeamCLIMetaKey), counts or none: an
// error carries none, nor does a call whose binding was refused, nor one
// that names a session that is not the caller's own (ownCall): a wait is
// woken for its own session's notices, and told nothing of another's but that
// it is not told (NoticesWithheldMetaKey).
func (s *Server) markPendingNotices(ctx context.Context, res *mcp.CallToolResult) {
	setMeta(res, SeamCLIMetaKey, true)
	sessionID := s.identifiedSession(ctx)
	if sessionID == "" || res.IsError || bindingRefused(ctx) {
		return
	}
	if !s.ownCall(ctx) {
		setMeta(res, NoticesWithheldMetaKey, true)
		return
	}
	n, err := store.PendingClaimNoticeCount(ctx, s.cfg.DB, sessionID)
	if err != nil {
		s.logger.Warn("mcp: pending notice count", "session", sessionID, "error", err)
		return
	}
	// The board's waiting messages count as notices too, so a notice wait
	// wakes on one, and on their own for seam board wait.
	messages := 0
	if s.boardOn(ctx) {
		if messages, err = store.PendingBoardCount(ctx, s.cfg.DB, sessionID); err != nil {
			s.logger.Warn("mcp: pending board count", "session", sessionID, "error", err)
			messages = 0
		}
	}
	if n+messages == 0 {
		return
	}
	setMeta(res, PendingNoticesMetaKey, n+messages)
	if messages > 0 {
		setMeta(res, PendingMessagesMetaKey, messages)
	}
}

// setMeta puts val under key in res's _meta.
func setMeta(res *mcp.CallToolResult, key string, val any) {
	if res.Meta == nil {
		res.Meta = &mcp.Meta{}
	}
	if res.Meta.AdditionalFields == nil {
		res.Meta.AdditionalFields = map[string]any{}
	}
	res.Meta.AdditionalFields[key] = val
}

// identifiedSession is the session a call is credited to by identification
// alone: the one its handler stashed, else its binding (a session= handle,
// session_start's, the agent process's), else its session's in a locked
// project. Unlike attribution it never falls back on the sole ambient session.
func (s *Server) identifiedSession(ctx context.Context) string {
	if slot, ok := ctx.Value(attributionSlotKey{}).(*attributionSlot); ok && slot.sessionID != "" {
		return slot.sessionID
	}
	if b, ok := s.getBinding(ctx); ok {
		return b.sessionID
	}
	if b, ok := s.lockedBinding(ctx); ok {
		return b.sessionID
	}
	return ""
}

// fromSeamCLI reports whether the call's connection is the seam CLI's: by the
// header its every request carries (ClientHeader), or by the name its client
// gave at initialize. A connection that says neither -- an older seam's that
// a daemon restart left without its initialize -- is not.
func fromSeamCLI(ctx context.Context) bool {
	if named, _ := ctx.Value(seamCLIHeaderKey{}).(bool); named {
		return true
	}
	info, ok := mcpserver.ClientSessionFromContext(ctx).(mcpserver.SessionWithClientInfo)
	return ok && info.GetClientInfo().Name == SeamCLIClient
}
