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
//     not already hold is refused (familyBindingCovered): a session another
//     tree started, a resumed session pinned elsewhere, or a session
//     session_start could not link to the tree would read without the label
//     growing;
//   - a session session_start creates with no conversation to link it to --
//     a job that runs seam with no hook, one `seam call` per tool call -- is
//     recorded against the process the connection names, once that process
//     is a hop of the connection's kernel-verified chain (treeProcess,
//     store.SetSessionTreeProcess), so it is a session the tree started: the
//     label of every later call from that process's tree counts it, and no
//     other tree's does;
//   - session_start is judged after it binds, against the clearance read
//     again, and its answer (which carries the project's briefing) is
//     replaced by the refusal when the new binding is not covered.
//
// Every other restricted account -- bare, exclude, only -- carries no
// clearance, as before: B-D3's invariant keeps its reach to one unit.

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/arctop/seamless/internal/access"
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
	if tool != "session_start" {
		if err := s.familyBindingCovered(ctx, g); err != nil {
			return errResult(tool, err)
		}
		return next(ctx, req)
	}
	res, err := next(ctx, req)
	if err != nil || res == nil || res.IsError {
		return res, err
	}
	after, err := s.restrictedClearance(ctx, tool)
	if err == nil {
		err = s.familyBindingCovered(ctx, after)
	}
	if err != nil {
		s.clearBinding(ctx)
		return errResult(tool, err)
	}
	return res, nil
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
// the View's and the matrix's to judge, as before.
func (s *Server) familyBindingCovered(ctx context.Context, g access.Grants) error {
	b, _, ok := s.bindingFrom(ctx)
	if !ok || b.project == "" || !access.Visible(ctx, b.project) {
		return nil
	}
	topo := g.Topology()
	if _, member := topo.PathOf(b.project); !member {
		return nil
	}
	label := g.Label()
	for _, entry := range topo.LabelEntries(b.project) {
		if !slices.Contains(label, entry) {
			return fmt.Errorf("account %s: this call is bound to a session in project %s that this agent's own process "+
				"tree did not start there, so what it reads would not count against where it writes -- start this "+
				"agent's own session there with session_start (no name), or work in the projects its sessions are in",
				access.AccountOf(ctx), b.project)
		}
	}
	return nil
}

// treeProcess is the process a session session_start creates with no
// conversation to link it to is recorded against
// (store.SetSessionTreeProcess), or "" for none: the agent process the
// connection named (callerAgentProcess), for a family-shaped restricted
// account, and only when the kernel's chain for this connection has that
// process as one of its hops. The header is the client's own claim; the chain
// is the kernel's, so a process named from outside its own tree records
// nothing, and the post-bind check refuses the session as before.
func treeProcess(ctx context.Context) string {
	proc := callerAgentProcess(ctx)
	if proc == "" {
		return ""
	}
	v, ok := access.FromContext(ctx)
	if !ok || !v.ChainHolds() {
		return ""
	}
	p := v.Principal()
	if p.Kind != access.KindRestricted {
		return ""
	}
	for _, t := range p.Chain {
		if t.AgentID() == proc {
			return proc
		}
	}
	return ""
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
