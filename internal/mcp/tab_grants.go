package mcp

// Tab grants at the MCP edge (plan dispatcher-hub, DA-T3): one agent tab of a
// family-shaped restricted account whose entry lists projects under grantable
// (access.View.TabAsks) asks the owner for one of them, with access_request
// or by a session_start refused there for want of the grant. Both file through
// the read grants' one tab path (approval.Grants.RequestTab), which judges
// what may be asked and files nothing it refuses. No in-session dialog runs:
// the Touch ID approver's key lives in the owner's account, so the answer
// names the request and the owner's own proofs (a passkey, or seam approve in
// a terminal of the owner's own) at once.
//
// Every other restricted account is answered as before: it files no access
// request (restrictedAccessRequestRefusal).

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/store"
)

// tabAccessRequestDesc is access_request as a tab of an account that may ask
// for grantable projects reads it.
const tabAccessRequestDesc = "Ask the owner for one of the projects this account's entry lets its agents ask for " +
	"(its grantable list): a compartment of its family, or a standalone confidential project. An approval opens that " +
	"project to this agent alone -- read and write inside it -- until this agent's session ends or the time the owner " +
	"chose (10 hours at most by default), whichever comes first; nothing extends it, so asking again later files a new " +
	"request. While it lasts this agent writes only inside that project, and once it ends this agent can write " +
	"nowhere: start a fresh agent for other work. Only the owner approves it, with a passkey or with seam approve in a " +
	"terminal of their own (never `!` in an agent's session, which has no terminal); the in-session Touch ID dialog is " +
	"not offered. Any other project is refused and nothing is filed, and a sealed project is never granted. Asking " +
	"again finds the request already waiting rather than filing another, and a reason given then fills in one the " +
	"waiting request lacks. Once approved, start this agent's own session there with session_start project=<slug>. " +
	accessWithdrawDesc

// tabToolText is tools as a tab that may ask (access.TabAsks) lists them:
// access_request in its words.
func tabToolText(tools []mcp.Tool) []mcp.Tool {
	out := make([]mcp.Tool, len(tools))
	for i, t := range tools {
		if t.Name == AccessRequestTool {
			t.Description = tabAccessRequestDesc
		}
		out[i] = t
	}
	return out
}

// tabAccessRequest is access_request for a tab that may ask (access.TabAsks).
func (s *Server) tabAccessRequest(ctx context.Context, project, reason string) (*mcp.CallToolResult, error) {
	account := access.AccountOf(ctx)
	if s.cfg.Grants == nil {
		return errResult(AccessRequestTool, restrictedAccessRequestRefusal(ctx, account))
	}
	var asked approval.Asked
	a, err := s.cfg.Grants.RequestTab(approval.WithAsked(ctx, &asked), s.tabInput(ctx, project, reason, approval.ViaRequest))
	var live *approval.AccessLiveError
	if errors.As(err, &live) {
		out := s.liveAccessResult(ctx, live)
		out.Access = store.GrantAccessWrite
		out.Next += "; " + access.TabSpentLine(live.Project)
		return jsonResult(out)
	}
	if err != nil {
		return errResult(AccessRequestTool, tabRequestError(ctx, err))
	}
	ways := s.cfg.Grants.Ways(ctx, a.ID)
	out := accessRequestResult{
		ID: a.ID, ShortID: approval.ShortID(a.ID), Project: a.Project, Kind: a.Kind, From: a.FromProject,
		Access: store.GrantAccessWrite, Status: s.stateOf(a), Page: ways.Page,
	}
	out.Filed, out.Reason = asked.Outcome(a)
	if out.Status == store.ApprovalApproved {
		if until, _ := s.accessEnd(ctx, a); !until.IsZero() {
			out.Granted, out.OpenUntil = store.GrantAccessWrite, until.UTC().Format(time.RFC3339)
		}
	}
	out.Next = tabNext(a, ways, out.Status)
	return jsonResult(out)
}

// tabInput is a tab's ask for project from the call in ctx: the session it is
// bound to, else the one its agent process names.
func (s *Server) tabInput(ctx context.Context, project, reason, via string) approval.TabInput {
	return approval.TabInput{Project: project, SessionID: s.boundSession(ctx), AgentProcess: callerAgentProcess(ctx),
		Host: s.callerHost(ctx), Reason: reason, Via: via}
}

// tabNext says what the tab does once its request is where status left it.
func tabNext(a store.AccessApproval, ways access.Ways, status string) string {
	short := approval.ShortID(a.ID)
	switch status {
	case store.ApprovalApproved:
		return "the owner approved it: start this agent's own session in " + a.Project + " with session_start project=" +
			a.Project + " and work there; " + access.TabSpentLine(a.Project)
	case store.ApprovalDenied:
		return "the owner denied it: keep to other projects, and " + access.AskAgain(a.Project, true)
	case stateExpired:
		return "it expired before the owner decided: ask again only if the work still needs " + a.Project
	}
	return "request " + short + " waits for the owner: " + ways.OwnerApproves(short) + "; " + access.NoTouchIDForTabs +
		". Tell the owner, then retry with session_start project=" + a.Project + " once it is approved; " +
		access.TabSpentLine(a.Project)
}

// tabStartRefusal is session_start's answer for a project the tab may ask for
// and holds no grant on (ok true): the request it filed or found, or why none
// was filed. ok is false for every other caller and project, which keep the
// refusal they always had.
func (s *Server) tabStartRefusal(ctx context.Context, project string) (error, bool) {
	if s.cfg.Grants == nil || !access.TabAsks(ctx) || !access.Grantable(ctx, project) {
		return nil, false
	}
	account := access.AccountOf(ctx)
	a, err := s.cfg.Grants.RequestTab(ctx, s.tabInput(ctx, project, "", approval.ViaRefusal))
	var denied *approval.DeniedError
	switch {
	case errors.As(err, &denied):
		return fmt.Errorf("project %s is not reachable from account %s without the owner's grant, and the owner denied this "+
			"agent's last request for it (%s): nothing new was filed -- %s", project, account,
			approval.ShortID(denied.Request.ID), access.AskAgain(project, true)), true
	case err != nil:
		return tabRequestError(ctx, err), true
	}
	ways := s.cfg.Grants.Ways(ctx, a.ID)
	// The tool, not seam access withdraw: the command goes through the
	// console, which answers no restricted account.
	return fmt.Errorf("project %s is not reachable from account %s without the owner's grant: %s. If you did not mean to "+
		"ask, withdraw it: access_request with withdraw=%s", project, account, tabNext(a, ways, s.stateOf(a)),
		approval.ShortID(a.ID)), true
}

// tabRequestError words a tab request's refusals for the agent.
func tabRequestError(ctx context.Context, err error) error {
	var anchor *approval.AnchorError
	switch {
	case errors.As(err, &anchor):
		return fmt.Errorf("%s.\nRemedy: %s", anchor.Rule(), anchor.Remedy())
	case errors.Is(err, approval.ErrNotATab), errors.Is(err, approval.ErrRestricted):
		return restrictedAccessRequestRefusal(ctx, access.AccountOf(ctx))
	case errors.Is(err, access.ErrNotReachable):
		// The access layer's own words (access.TabNotGrantable,
		// access.TabSealedRefusal), without the wrapping.
		var refusal *access.RefusalError
		if errors.As(err, &refusal) {
			return refusal
		}
		return err
	case errors.Is(err, approval.ErrNoProcess):
		return errors.New("this connection has no verified process: ask from an agent session whose seam dials the peer_auth socket")
	case errors.Is(err, approval.ErrNoSession), errors.Is(err, approval.ErrNoAnchor), errors.Is(err, approval.ErrAnchorNotInChain):
		return errors.New("no agent session names this connection's agent process: ask from the agent's own session, whose seam names the agent that started it")
	case errors.Is(err, approval.ErrNoProject):
		return errors.New("this agent's own session works in no project: start it in one of the projects project_list shows, then ask")
	case errors.Is(err, approval.ErrIsHome):
		return errors.New(strings.TrimPrefix(err.Error(), "approval.RequestTab: "))
	case errors.Is(err, store.ErrInvalidAccessRequest):
		return invalidAccessRequestError(err)
	}
	return err
}
