package mcp

// Access requests, live (owner decision F10; plan family-fences-board-warrants,
// FF7b). Access requests are on while the config's isolation.requests is
// (Config.IsolationRequests), or while the family_fences feature is on
// (features.RequestsOn), and the feature is a console toggle: so serve wires
// the read grants always (Config.Grants), and every check asks the switch as
// it stands for the request, never as it stood at startup. Off, the read
// grants sit unused and every surface is exactly as a server without them:
// no tool call carries grants, no refusal files a request, and tools/list
// shows the tools and words it always showed.
//
// The tool list follows the switch through the tool filter (offerRequests),
// as an optional feature's tools do: access_request, tasks_update's receipt
// reference and session_start's words about a conversation's home are
// registered whenever the switch could turn on, and listed (and accepted)
// only while it is on.

import (
	"context"

	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/arctop/seamless/internal/features"
)

// requestsKey keys the switch as a tool call resolved it (requestsMiddleware).
type requestsKey struct{}

// requestsOn reports whether access requests are on for the request in ctx:
// the read grants are wired (Config.Grants), and isolation.requests or the
// family_fences feature is on, read live (features.RequestsOn over
// effectiveFeatures). A tool call resolves it once, as it enters
// (requestsMiddleware), so every check in one call agrees; the tool filter,
// the initialize hook and the hooks' board delivery, which run outside the
// tool chain, resolve it themselves.
func (s *Server) requestsOn(ctx context.Context) bool {
	if s.cfg.Grants == nil {
		return false
	}
	if on, ok := ctx.Value(requestsKey{}).(bool); ok {
		return on
	}
	return features.RequestsOn(s.cfg.IsolationRequests, s.effectiveFeatures(ctx))
}

// requestsMiddleware resolves the switch once for the call, just inside auth:
// a toggle in the console applies from the next call, never halfway through
// one. A server without read grants passes the call through untouched.
func (s *Server) requestsMiddleware(next mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if s.cfg.Grants != nil {
			ctx = context.WithValue(ctx, requestsKey{}, s.requestsOn(ctx))
		}
		return next(ctx, req)
	}
}

// registersAccessRequest reports whether this server registers access_request:
// while a project is locked (Config.OfferAccessRequest), and in the advisory
// tier, whose access requests family_fences may turn on at any time
// (RegistersAccessRequest says the same of serve's config).
func (s *Server) registersAccessRequest() bool {
	return s.cfg.OfferAccessRequest || s.advisoryTier()
}

// offersAccessRequest reports whether the request in ctx is offered
// access_request -- listed, accepted, and named by a refusal's remedy: while
// a project is locked, and in the advisory tier while access requests are on.
func (s *Server) offersAccessRequest(ctx context.Context) bool {
	return s.cfg.OfferAccessRequest || (s.advisoryTier() && s.requestsOn(ctx))
}

// sessionStartRequestsWords is what session_start's description adds while
// access requests are on: what they change for a conversation its
// agent-process identity names (sessionStartReach).
const sessionStartRequestsWords = " With access requests on (isolation.requests, or the family_fences feature), as on " +
	"this server, a Claude Code or Codex agent's conversation keeps " +
	"one home, the project its own session is in: session_start into a confidential or sealed project binds nothing " +
	"and asks the owner instead -- to move this conversation into it for good (from an open project, or into a " +
	"sealed one), or for a grant of it (from a confidential project) -- and the refusal names the request; into an " +
	"open project or the global scope it is refused once the conversation holds a fenced project's content."

// offerRequests is exposedTools' part for access requests, judged from the
// switch as it stands for this request:
//
//   - access_request is listed while it is offered (offersAccessRequest), in
//     the words the switch calls for (accessRequestToolFor), and dropped
//     otherwise;
//   - tasks_update keeps its receipt reference only while requests are on;
//   - session_start says what requests change for a conversation only while
//     they are on.
//
// A server without read grants registers none of them in a form the switch
// changes, so its list passes untouched.
func (s *Server) offerRequests(ctx context.Context, tools []mcp.Tool) []mcp.Tool {
	if s.cfg.Grants == nil {
		return tools
	}
	on := s.requestsOn(ctx)
	offered := s.cfg.OfferAccessRequest || (s.advisoryTier() && on)
	out := make([]mcp.Tool, 0, len(tools))
	for _, t := range tools {
		switch t.Name {
		case AccessRequestTool:
			if !offered {
				continue
			}
			t = withSessionHandle(s.accessRequestToolFor(on))
		case "tasks_update":
			if !on {
				t = withoutParam(t, receiptRefParam)
			}
		case "session_start":
			if on {
				t.Description += sessionStartRequestsWords
			}
		}
		out = append(out, t)
	}
	return out
}

// liveReceiptSchema is validateMiddleware's half of offerRequests: the schema
// a tasks_update call is judged against, without the receipt reference while
// access requests are off, so a call that sends one is refused as tools/list
// would have it.
func (s *Server) liveReceiptSchema(ctx context.Context, name string, schema mcp.ToolInputSchema) mcp.ToolInputSchema {
	if name != "tasks_update" || s.cfg.Grants == nil || s.requestsOn(ctx) {
		return schema
	}
	return withoutParam(mcp.Tool{InputSchema: schema}, receiptRefParam).InputSchema
}
