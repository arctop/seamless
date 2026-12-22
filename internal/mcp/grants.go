package mcp

// Read grants at the tool surface (access requests: isolation.requests, or the
// family_fences feature, read live per call; Config.Grants set; requests.go).
// Off, nothing here runs: no tool call carries grants, the fence refuses word
// for word as before, and recall's scope is the old one.
//
// On:
//
//   - every tool call carries the judged state of the conversation it speaks
//     for (grantsMiddleware, store.ConversationClearance): under peer_auth the
//     kernel-verified process chain of the owner's socket connection, else
//     the conversation the agent-process identity names (conversationRef --
//     identification, never ambient inference; a client that sends no
//     identity is held by its bound session, as before). The access layer
//     judges the rows (access.JudgeConversation) and store.CanRead / CanWrite
//     ask the state, so every fence inherits it: a live grant opens one
//     confidential project to the one project it was approved from, and every
//     write must be cleared for everything the conversation holds
//     (access.WriteCleared: its label, the flows the owner approved, its
//     home);
//   - a read refused at a confidential project's fence files a request
//     (grantRequestRefusal) when the caller is an identified session in an
//     open or confidential project, and the refusal names it; anything that
//     involves a sealed project files nothing;
//   - the first tool result after a grant lands says so, with what it allows
//     and the confinement it brings; from access.ExpiryWarning before it ends,
//     every result says when it ends;
//   - a granted project joins recall's scope while the grant lives (the
//     briefing is unchanged);
//   - session_end revokes the session's grants ("until the session ends").

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// Grants is what the MCP server needs of the daemon's read grants
// (*approval.Grants).
type Grants interface {
	RequestGrant(ctx context.Context, in approval.GrantInput) (store.AccessApproval, error)
	// RequestTab files a restricted account's tab request (DA-T3,
	// tab_grants.go).
	RequestTab(ctx context.Context, in approval.TabInput) (store.AccessApproval, error)
	// Withdraw takes back a request the calling agent filed
	// (access_request's withdraw).
	Withdraw(ctx context.Context, in approval.WithdrawInput) (store.AccessApproval, error)
	Page(id string) string
	Ways(ctx context.Context, id string) access.Ways
	RevokeSession(ctx context.Context, sessionID string) (int64, error)
	Advisory() bool
}

// grantsMiddleware plants the call's judged grants. It runs innermost, after
// the session= handle resolved, so the binding it reads is the call's own. The
// notices about them are grantNoticeMiddleware's, once the call has ended.
func (s *Server) grantsMiddleware(next mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		// A family-shaped restricted account is held to the clearance rule
		// whether or not isolation.requests is on (restricted_family.go).
		if access.FamilyShaped(ctx) {
			return s.familyClearance(ctx, req, next)
		}
		if !s.requestsOn(ctx) {
			return next(ctx, req)
		}
		g, c, err := s.loadGrants(ctx)
		if err != nil {
			// Fail closed both ways: without its grants a call could neither be
			// trusted to read nor to stay confined.
			s.logger.Warn("mcp: load read grants", "tool", req.Params.Name, "error", err)
			return errResult(req.Params.Name, errors.New("the read grants of this connection could not be checked: try again"))
		}
		ctx = withConversation(access.WithGrants(ctx, g), c)
		noteCallClearance(ctx, g)
		// The conversation speaks from its home: a session= handle, a
		// session_id= or an earlier session_start binding acts as a session
		// elsewhere only where the home may read and write (speakAs).
		// session_start is how a connection is handed back, so it is never
		// refused for its binding.
		s.noteMove(ctx, c)
		if req.Params.Name != "session_start" {
			var err error
			if c.identified {
				err = s.speakAs(ctx, c)
			}
			noteBindingJudged(ctx, err != nil)
			if err != nil {
				return errResult(req.Params.Name, err)
			}
		}
		noteGrantsRan(ctx, g)
		return next(ctx, req)
	}
}

// grantNoticeSlotKey keys the per-call slot grantNoticeMiddleware plants.
type grantNoticeSlotKey struct{}

// grantNoticeSlot carries out of a call what its grant notices are judged
// from: the grants grantsMiddleware let it run with (ran is false when it
// refused the call, or could not load them), and whether an approval dialog
// inside the call ended approved (settle).
type grantNoticeSlot struct {
	mu       sync.Mutex
	ran      bool
	start    access.Grants
	approved bool
}

// noteGrantsRan records g as the grants the call runs with. Outside
// grantNoticeMiddleware (no slot) it does nothing.
func noteGrantsRan(ctx context.Context, g access.Grants) {
	if slot, ok := ctx.Value(grantNoticeSlotKey{}).(*grantNoticeSlot); ok {
		slot.mu.Lock()
		defer slot.mu.Unlock()
		slot.ran, slot.start = true, g
	}
}

// noteDialogApproved records that a dialog inside the call ended with its
// request approved, which may have opened a grant or replaced one.
func noteDialogApproved(ctx context.Context) {
	if slot, ok := ctx.Value(grantNoticeSlotKey{}).(*grantNoticeSlot); ok {
		slot.mu.Lock()
		defer slot.mu.Unlock()
		slot.approved = true
	}
}

func (s *grantNoticeSlot) get() (start access.Grants, approved, ran bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.start, s.approved, s.ran
}

// grantNoticeMiddleware appends the grant notices to a call's result once the
// call has ended, its approval dialog included: the first result to see a
// grant announces it, and one ending soon is warned about. They are judged
// from the grants as they stand when the call ends, never as it began: a call
// whose dialog approves a grant, or replaces one (a refresh, or a read
// approved again as read and write), would otherwise announce the grant it
// had just replaced beside its own answer naming the new one, and the new one
// a call late (P13, 2026-11-14). Only a call with something to say, or one
// whose dialog approved, pays the second read. It runs outside the approval
// dialog and inside the session= handle, so the binding it reads is the
// call's own. The notices hold slugs and times only, never a granted
// project's content.
func (s *Server) grantNoticeMiddleware(next mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if !s.requestsOn(ctx) {
			return next(ctx, req)
		}
		slot := &grantNoticeSlot{}
		res, err := next(context.WithValue(ctx, grantNoticeSlotKey{}, slot), req)
		if err != nil || res == nil {
			return res, err
		}
		if req.Params.Name == "session_end" && !res.IsError {
			// Its grants were just revoked: nothing to announce or warn about.
			return res, err
		}
		start, approved, ran := slot.get()
		now := s.now()
		if !ran || (!approved && !s.grantNoticeDue(start, now)) {
			return res, err
		}
		g, _, lerr := s.loadGrants(ctx)
		if lerr != nil {
			// None sent: nothing was claimed, so the next result says it.
			s.logger.Warn("mcp: grant notices", "tool", req.Params.Name, "error", lerr)
			return res, err
		}
		s.addNotices(ctx, res, func() []string { return s.grantNotices(ctx, g, now) })
		return res, err
	}
}

// grantNoticeDue reports whether g, as a call began, had a notice to send: a
// live grant no result announced yet, or one ending within
// access.ExpiryWarning.
func (s *Server) grantNoticeDue(g access.Grants, now time.Time) bool {
	live := g.Live()
	s.grantMu.Lock()
	for _, l := range live {
		if _, seen := s.grantSeen[l.ID]; !seen {
			s.grantMu.Unlock()
			return true
		}
	}
	s.grantMu.Unlock()
	return access.ExpiryNotice(grantLeases(live), now) != ""
}

// grantNotices are the notices g's live grants call for: each one's news the
// first time a result sees it (claimGrant), then the expiry warning.
func (s *Server) grantNotices(ctx context.Context, g access.Grants, now time.Time) []string {
	live := g.Live()
	var notes []string
	for _, l := range live {
		if s.claimGrant(l, now) {
			notes = append(notes, s.grantNews(ctx, g, l))
		}
	}
	if text := access.ExpiryNotice(grantLeases(live), now); text != "" {
		notes = append(notes, text)
	}
	return notes
}

// grantLeases is live as the leases access.ExpiryNotice words.
func grantLeases(live []access.Grant) []access.Lease {
	ending := make([]access.Lease, len(live))
	for i, l := range live {
		ending[i] = access.Lease{ID: l.ID, Project: l.Project, Expires: l.Expires}
	}
	return ending
}

// loadGrants judges the conversation this call speaks for
// (store.ConversationClearance): the owner's socket process chain under
// peer_auth (a TCP request or a restricted account holds nothing), else the
// conversation conversationRef names. It also says whether the call speaks
// for an identified conversation, and from which home (conversation).
func (s *Server) loadGrants(ctx context.Context) (access.Grants, conversation, error) {
	ref, own, fromProcess, err := s.conversationRef(ctx)
	if err != nil {
		return access.Grants{}, conversation{}, err
	}
	g, err := store.ConversationClearance(ctx, s.cfg.DB, ref, s.now())
	if err != nil {
		return access.Grants{}, conversation{}, err
	}
	return g, identify(ctx, g, ref, own, fromProcess), nil
}

// conversationRef names the conversation this call speaks for: the client and
// session id of the agent's own session, found from the agent-process
// identity the connection named (listedProcessSession) -- never the
// connection's binding, so neither session_start, session= nor a move changes
// it. Under peer_auth that is all (the store holds it to the kernel's chain).
// Without peer_auth, a call whose process names no such session falls back to
// the session it is bound to (getBinding): that session's conversation when
// its row carries one, else the session itself -- a client that sends no
// agent-process identity, today's holder and the documented limit.
//
// own is the agent's own session when the agent-process identity found it
// (fromProcess): the conversation's ambient row, its home session.
func (s *Server) conversationRef(ctx context.Context) (ref store.ConversationRef, own core.Session, fromProcess bool, err error) {
	if own, ok := s.listedProcessSession(ctx); ok && own.ExternalClient != "" && own.ExternalSessionID != "" {
		return store.ConversationRef{Client: own.ExternalClient, ExternalID: own.ExternalSessionID}, own, true, nil
	}
	if _, hasView := access.FromContext(ctx); hasView {
		return store.ConversationRef{}, core.Session{}, false, nil
	}
	b, ok := s.getBinding(ctx)
	if !ok || b.sessionID == "" {
		return store.ConversationRef{}, core.Session{}, false, nil
	}
	sess, found, err := store.SessionByID(ctx, s.cfg.DB, b.sessionID)
	if err != nil {
		return store.ConversationRef{}, core.Session{}, false, err
	}
	if found && sess.ExternalClient != "" && sess.ExternalSessionID != "" {
		return store.ConversationRef{Client: sess.ExternalClient, ExternalID: sess.ExternalSessionID}, core.Session{}, false, nil
	}
	return store.ConversationRef{SessionID: b.sessionID}, core.Session{}, false, nil
}

// grantRequestRefusal turns a read refused at a confidential project's fence
// into the same refusal naming the access request it filed: the rule on its
// first line, word for word as before, and the remedy on the next. It files
// only for an identified session (a binding, never ambient inference) bound to
// a project, and only what approval.Grants.RequestGrant accepts -- a
// confidential target, asked from a project that is not sealed. Anything else
// -- a sealed project on either side, a peer_auth refusal, a store failure --
// comes back unchanged and files nothing.
//
// A call that identifies its conversation asks for the kind its home and the
// target call for instead (askRefusal): a move from an open home or for a
// sealed project, a read grant between confidential projects -- filed for the
// conversation's own ambient row, whatever the call is bound to.
func (s *Server) grantRequestRefusal(ctx context.Context, err error, target string) error {
	var f *fenceRefusal
	if !s.requestsOn(ctx) || !errors.As(err, &f) || f.reason != screening.RefusedFenceRead {
		return err
	}
	if c, ok := identifiedConversation(ctx); ok {
		return s.askRefusal(ctx, c, f, target, false)
	}
	b, ok := s.getBinding(ctx)
	if !ok || b.sessionID == "" || b.project == "" {
		return err
	}
	a, rerr := s.cfg.Grants.RequestGrant(access.WithLockRequester(ctx, nil), approval.GrantInput{
		Project: target, From: b.project, SessionID: b.sessionID,
		AgentProcess: callerAgentProcess(ctx), Host: s.callerHost(ctx), Via: approval.ViaRefusal,
	})
	if rerr != nil {
		s.logger.Debug("read grant request not filed", "project", target, "error", rerr)
		// A process no approval may name (approval.AnchorError): the fence's
		// refusal, then why nothing was filed and what to do instead.
		var anchor *approval.AnchorError
		if errors.As(rerr, &anchor) {
			return &fenceRefusal{reason: f.reason, err: fmt.Errorf("%w; %s.\nRemedy: %s", f.err,
				strings.Replace(anchor.Rule(), "no access request", "no read request", 1), anchor.Remedy())}
		}
		// The owner denied this asker's last read request for the pair: the
		// fence's refusal, then the denial and how to ask again; nothing new
		// filed, no dialog.
		var denied *approval.DeniedError
		if errors.As(rerr, &denied) {
			return &fenceRefusal{reason: f.reason, err: fmt.Errorf("%w\nRemedy: %s", f.err,
				access.DeniedRemedy(denied.What()+" "+approval.ShortID(denied.Request.ID), denied.At(), target, s.offersAccessRequest(ctx)))}
		}
		return err
	}
	// The refusal names this request: the approval dialog may offer it
	// (elicit.go; only ever on the peer_auth socket).
	noteDialogTarget(ctx, targetOf(a))
	if a.Kind == store.AccessKindMove {
		// A session bound by name to a conversation's own row asks as that
		// conversation (approval.Grants.RequestGrant): from an open home, a
		// move.
		return &fenceRefusal{reason: f.reason, err: fmt.Errorf("%w\nRemedy: %s", f.err, s.moveRemedy(ctx, a, s.requestWays(ctx, a)))}
	}
	fromFenced := false
	if iso, ierr := store.IsolationOf(ctx, s.cfg.DB, b.project); ierr == nil && iso.FencesOutbound() {
		fromFenced = true
	}
	g, _ := access.GrantsFrom(ctx)
	after := g.WithRead(a.Project, a.FromProject, fromFenced)
	return &fenceRefusal{reason: f.reason, err: s.grantRefusal(f.err, a, after, callWays(ctx, s.cfg.Grants.Ways(ctx, a.ID)))}
}

// grantRefusal is the fence's refusal with its remedy line: the request, how
// the owner approves it (only the paths ways holds), and what an approval
// brings with it -- judged from after, the conversation as it would stand
// once the read is approved (access.Grants.WithRead).
func (s *Server) grantRefusal(rule error, a store.AccessApproval, after access.Grants, ways access.Ways) error {
	return fmt.Errorf("%w\nRemedy: %s", rule, s.grantRemedy(a, after, ways))
}

// grantRemedy is a read grant request's remedy: the request, how the owner
// approves it, and what an approval brings (grantRefusal).
func (s *Server) grantRemedy(a store.AccessApproval, after access.Grants, ways access.Ways) string {
	short := approval.ShortID(a.ID)
	how := s.ownerApproves(short, ways)
	brings := "An approved read is read-only, and nothing read from " + a.Project + " may be written anywhere but " + a.FromProject +
		". " + approval.CiteByReferenceLine(a.Project, a.FromProject)
	if after.Judged() && !after.Cleared(a.FromProject) {
		// Once the read is held, the asking project is not cleared for it: an
		// open project never is, a fenced one when the conversation holds what
		// no approval let into it.
		brings = fmt.Sprintf("An approved read is read-only, and confines this %s's writes to %s for the rest of its life",
			s.holderWord(), confinedTo(after.ClearedProjects()))
		if !labelHolds(after, a.FromProject) {
			brings += fmt.Sprintf(": once it holds %s's content, it writes into no open project, %s included, and not into "+
				"the global scope", a.Project, a.FromProject)
		}
		brings += "."
	}
	return fmt.Sprintf("read request %s is waiting -- %s; retry once it is approved. %s %s", short, how,
		access.WithdrawHint(short), brings)
}

// labelHolds reports whether g's label holds project as the topology it was
// judged by normalizes it (access.Topology.LabelEntries): a standalone fenced
// project as itself, a plain member of a fenced family as its family's label,
// a compartment as itself and its family's label. An open project holds no
// label entry of its own, so it is never held.
func labelHolds(g access.Grants, project string) bool {
	if project == "" {
		return false
	}
	label := g.Label()
	for _, entry := range g.Topology().LabelEntries(project) {
		if !slices.Contains(label, entry) {
			return false
		}
	}
	return true
}

// confinedTo names the projects a conversation may still write into, for a
// sentence ending "writes ... to <this>".
func confinedTo(cleared []string) string {
	if len(cleared) == 0 {
		return "no project"
	}
	return strings.Join(cleared, ", ")
}

// holderWord names what holds a grant: a session without peer_auth, the agent
// (its whole process tree) under it.
func (s *Server) holderWord() string {
	if s.cfg.Grants != nil && !s.cfg.Grants.Advisory() {
		return "agent"
	}
	return "session"
}

// grantNews is what a result says about a grant the first time this server
// sees it: what was approved, until when, and where the conversation may now
// write (g, the judged state that holds the grant).
func (s *Server) grantNews(ctx context.Context, g access.Grants, l access.Grant) string {
	what := "Read access to %s was approved until %s, read-only."
	if l.Write {
		what = "Read and write access to %s was approved until %s."
	}
	head := fmt.Sprintf(what, l.Project, access.Clock(l.Expires))
	if g.Judged() && !g.Cleared(l.From) {
		// Its asking project is not cleared for what it now holds (an open
		// project): it writes only where it may, and documents nothing there.
		return head + fmt.Sprintf(" This %s now writes only into %s, for the rest of its life: a write to another project "+
			"or the global scope is refused.", s.holderWord(), confinedTo(g.ClearedProjects()))
	}
	if l.Write {
		return head + fmt.Sprintf(" This %s now writes only into %s. %s", s.holderWord(), confinedTo(g.ClearedProjects()),
			approval.CiteByReferenceLine(l.Project, l.From))
	}
	head += fmt.Sprintf(" Nothing read from %s may be written anywhere but %s. %s", l.Project, l.From,
		approval.CiteByReferenceLine(l.Project, l.From))
	if g.Judged() {
		return head
	}
	iso, err := store.IsolationOf(ctx, s.cfg.DB, l.From)
	if err != nil || iso != core.IsolationOpen {
		return head
	}
	return head + fmt.Sprintf(" This %s now writes only into %s, for the rest of its life: a write to another project "+
		"or the global scope is refused.", s.holderWord(), l.From)
}

// clearanceRefusal is the refusal of a write the clearance rule refuses
// (access.WriteCleared): what the conversation holds, and where it may still
// write. It names projects only, never anything they hold.
func (s *Server) clearanceRefusal(ctx context.Context, target string) error {
	g, _ := access.GrantsFrom(ctx)
	if account := access.AccountOf(ctx); account != "" {
		return restrictedClearanceRefusal(ctx, account, target, g)
	}
	where := "project " + target
	if target == "" {
		where = "the global scope"
	}
	if !g.Judged() {
		confined, _ := g.Confined()
		return fmt.Errorf("this %s was granted a read of another project, so it writes only into %s for the rest of its life: "+
			"a write into %s is refused", s.holderWord(), strings.Join(confined, ", "), where)
	}
	cleared := g.ClearedProjects()
	if len(cleared) == 0 {
		return fmt.Errorf("this %s holds content from %s, and no project is cleared for all of it: a write into %s is refused",
			s.holderWord(), strings.Join(g.Label(), ", "), where)
	}
	writable := s.writableOf(ctx, cleared)
	if len(writable) == 0 {
		return fmt.Errorf("this %s holds content from %s, and no project it may write into is cleared for all of it: "+
			"a write into %s is refused", s.holderWord(), strings.Join(g.Label(), ", "), where)
	}
	return fmt.Errorf("this %s holds content from %s, so it writes only into %s: a write into %s is refused",
		s.holderWord(), strings.Join(g.Label(), ", "), strings.Join(writable, ", "), where)
}

// writableOf keeps the projects of cleared that the caller's own fences let it
// write into (store.CanWrite). The clearance rule clears content for a project,
// but a sealed compartment still takes writes only from a conversation working
// in it, so a refusal never offers a project that would refuse the write too.
// A fence that cannot be read keeps its project: the refusal stays the
// clearance rule's own, and the write itself is judged again when it is made.
func (s *Server) writableOf(ctx context.Context, cleared []string) []string {
	caller := s.callerScope(ctx)
	out := make([]string, 0, len(cleared))
	for _, p := range cleared {
		if ok, err := store.CanWrite(ctx, s.cfg.DB, caller, p); err != nil || ok {
			out = append(out, p)
		}
	}
	return out
}

// claimGrant records a grant as announced and reports whether this call is
// the first to see it. The set is in memory: a daemon restart announces a
// live grant once more, a harmless repeat.
func (s *Server) claimGrant(l access.Grant, now time.Time) bool {
	s.grantMu.Lock()
	defer s.grantMu.Unlock()
	if _, seen := s.grantSeen[l.ID]; seen {
		return false
	}
	for id, expires := range s.grantSeen {
		if !expires.After(now) {
			delete(s.grantSeen, id)
		}
	}
	s.grantSeen[l.ID] = l.Expires
	return true
}

// grantedScope is the projects a recall in project also searches: the
// targets of the live grants approved from it, each still readable from the
// caller's own scope. A recall naming another project gets none.
func (s *Server) grantedScope(ctx context.Context, project string) ([]string, error) {
	if !s.requestsOn(ctx) || project == "" || project != s.callerScope(ctx) {
		return nil, nil
	}
	var out []string
	for _, target := range access.GrantedTargets(ctx, project) {
		ok, err := store.CanRead(ctx, s.cfg.DB, project, target)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, target)
		}
	}
	return out, nil
}

// revokeSessionGrants ends a finished session's read grants. A failure is
// logged, never the session_end's. It runs whenever the read grants are
// wired, whatever the switch says now: a grant given while access requests
// were on ends at its session's end, as it always did.
func (s *Server) revokeSessionGrants(ctx context.Context, sessionID string) {
	if s.cfg.Grants == nil || sessionID == "" {
		return
	}
	if _, err := s.cfg.Grants.RevokeSession(ctx, sessionID); err != nil {
		s.logger.Warn("session_end: revoke the session's read grants", "session_id", sessionID, "error", err)
	}
}
