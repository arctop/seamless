package mcp

// What a tool result carries after the call's own answer. Five layers add to
// one, each in its own middleware:
//
//   - the read grants' notices (grants.go, grantNoticeMiddleware);
//   - the claim notices: a lost claim, a cleared gate, a warrant's state
//     (claim_notice.go, claimNoticeMiddleware);
//   - the message board's messages and its lines about what still waits or was
//     dropped (board_deliver.go, from the same middleware);
//   - the move notice, with the new home's briefing (conversation.go,
//     moveNoticeMiddleware);
//   - the lease notices, with a locked project's briefing (locked.go,
//     leaseNoticeMiddleware).
//
// Most are handed out once: taking one is what marks it delivered. So a call
// refused for its binding -- it would act as a session its own process tree
// did not start (familyBindingCovered, sessionStartCovered, mayResume), or as
// one its conversation's home may not act as (speakAs, mayResume) -- is
// answered with the refusal and nothing else, and takes nothing: what waits for
// that session is not the caller's to read, and what waits for the caller
// itself comes with its next call of its own. A call that went through as a
// session that is not the caller's own (own_session.go) is answered with its
// own result and nothing that waited, in every project: it all waits for a
// call of that session's own. So is a call from the seam CLI, which shows
// none of it. addNotices is the one way a layer adds to a result, and asks
// all of that first, so a layer added later is held to it too
// (TestResultNotices_OneWayToAdd).
//
// A call refused for any other reason carries what it always did, with one
// limit: some are refused before their binding is judged at all (arguments the
// schema refuses, a session= that names nothing, a session_start refused
// before it binds), and what is addressed to the bound session -- claim
// notices and board messages -- then goes only to a caller the judgment would
// have let act as it (actsAsBound).

import (
	"context"

	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/arctop/seamless/internal/access"
)

// bindingVerdictKey keys the per-call slot bindingVerdictMiddleware plants.
type bindingVerdictKey struct{}

// bindingVerdict is how the call's binding was judged: judged once a check
// has answered, refused when it refused the call. Filled in place further in,
// the same-goroutine hand-off attributionSlot is.
type bindingVerdict struct {
	judged  bool
	refused bool
	// own is whether the session the call is credited to is the caller's
	// own (ownCall), once ownJudged.
	ownJudged bool
	own       bool
}

// bindingVerdictMiddleware plants the slot, outside every layer that reads it.
func (s *Server) bindingVerdictMiddleware(next mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return next(context.WithValue(ctx, bindingVerdictKey{}, &bindingVerdict{}), req)
	}
}

// noteBindingJudged records the verdict on the call's binding. A check that
// could not be made refuses the call, and is recorded as refusing it. No-op
// outside the middleware chain.
func noteBindingJudged(ctx context.Context, refused bool) {
	if v, ok := ctx.Value(bindingVerdictKey{}).(*bindingVerdict); ok {
		v.judged, v.refused = true, refused
	}
}

// bindingRefused reports whether the call was refused for its binding.
func bindingRefused(ctx context.Context) bool {
	v, ok := ctx.Value(bindingVerdictKey{}).(*bindingVerdict)
	return ok && v.refused
}

// addNotices appends the texts take answers to res, one text item each after
// what it holds. take is where a layer claims what it hands out, and runs only
// for a call that may be handed it, so every other call uses nothing up: not
// one whose binding was refused, not one credited to a session that is not
// the caller's own (ownCall, own_session.go), and not the seam CLI's, which
// shows a result's first text item and nothing after it.
func (s *Server) addNotices(ctx context.Context, res *mcp.CallToolResult, take func() []string) {
	if bindingRefused(ctx) || fromSeamCLI(ctx) || !s.ownCall(ctx) {
		return
	}
	for _, text := range take() {
		res.Content = append(res.Content, mcp.NewTextContent(text))
	}
}

// actsAsBound reports whether the call that ended with res may be handed what
// waits for the session it is bound to. A call whose binding was judged was
// answered there, and one that went through needs no judgment here; an error
// that came before it is judged now, by the check the call never reached. One
// that cannot be judged is handed nothing: it all still waits.
func (s *Server) actsAsBound(ctx context.Context, tool string, res *mcp.CallToolResult) bool {
	if v, ok := ctx.Value(bindingVerdictKey{}).(*bindingVerdict); ok && v.judged {
		return !v.refused
	}
	if !res.IsError {
		return true
	}
	switch {
	case access.FamilyShaped(ctx):
		g, err := s.restrictedClearance(ctx, tool)
		if err != nil {
			return false
		}
		return s.familyBinding(ctx, g) == nil
	case s.requestsOn(ctx):
		g, c, err := s.loadGrants(ctx)
		if err != nil {
			s.logger.Warn("mcp: notices: load read grants", "tool", tool, "error", err)
			return false
		}
		return !c.identified || s.speakAs(withConversation(access.WithGrants(ctx, g), c), c) == nil
	}
	return true
}
