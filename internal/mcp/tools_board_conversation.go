package mcp

// Board conversations (plan dispatcher-hub, DA-T4): board_conversation asks
// the owner for a conversation with a session working in another project,
// lists this session's conversations, and closes one early; board_post
// to=conversation:<id> posts into an open one. The rules are the store's
// and the approval service's (store/board_conversations.go,
// approval/conversation.go); the edge is store.BoardEdge's conversation leg.
//
// Registration. The tool exists only under peer_auth (Config.Conversations,
// the approval service), and is listed and callable only while the message
// board is on (offerBoardConversation). It is outside Catalog and ToolCount,
// as the warrant tools are (PeerAuthCatalog documents it): every install
// without peer_auth, and every one with the board off, sees exactly the tool
// list it saw before.
//
// What a delivery adds. A message delivered out of a conversation adds the
// label its sender's conversation held when it posted to the recipient's
// label, as a read of the sender's projects would (store.RecordHeldDelivery,
// read back by the clearance): under peer_auth on the recipient's agent
// process, its conversation and its session. With the owner's release, it
// also clears what the requester heard of the conversation's own project into
// its home's unit, stamped with the conversation, while the conversation is
// live (store.HolderHeldFlows); anything else its counterpart held still
// confines it. A delivery that cannot record that shows nothing.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// BoardConversationTool is the board_conversation tool's name.
const BoardConversationTool = "board_conversation"

// boardConversationPrefix marks a conversation in board_post's to.
const boardConversationPrefix = "conversation:"

// boardConversationActions are board_conversation's actions.
var boardConversationActions = []string{"request", "list", "close"}

// boardRefusedConversationEnded is the board.refused reason for a message
// the conversation does not carry -- ended, expired, not open, or a session
// no longer live -- at the post or at its delivery. Its own limits refuse a
// post through the board's limit errors, as store.BoardLimitConversation.
const boardRefusedConversationEnded = "conversation_ended"

// Conversations is the approval service's board conversation half
// (approval/conversation.go), set under peer_auth: with it the
// board_conversation tool is registered.
type Conversations interface {
	RequestConversation(ctx context.Context, in approval.ConversationInput) (store.BoardConversation, bool, error)
	PasskeysOn() bool
	Origins() []string
}

// ToolCountPeerAuth is the number of tools a peer_auth daemon registers
// (serve sets Config.Warrants and Config.Conversations whenever peer_auth is
// on) whose Config.OfferAccessRequest is offerAccessRequest: ToolCountFor's
// with the warrant tools, and board_conversation. What doctor asserts.
func ToolCountPeerAuth(offerAccessRequest bool) int {
	return ToolCountFor(offerAccessRequest, true) + 1
}

// PeerAuthOnlyTools names the tools outside Catalog that a peer_auth daemon
// lists while their features are on: the warrant tools and
// board_conversation. A remote count of the catalog's tools leaves them out.
func PeerAuthOnlyTools() []string {
	return append(WarrantTools(), BoardConversationTool)
}

// PeerAuthCatalog returns the definitions of the tools a server registers
// only under peer_auth beside Catalog, for the docs: board_conversation. The
// warrant tools, also peer_auth's, are documented in their guide.
func PeerAuthCatalog() []mcp.Tool {
	return []mcp.Tool{withSessionHandle(boardConversationTool())}
}

func boardConversationTool() mcp.Tool {
	return mcp.NewTool(BoardConversationTool, hintAdd(),
		mcp.WithDescription("Ask the owner for a conversation with a session working in another project, across the "+
			"fence between your two projects; list your conversations; or close one early. Only the owner opens one, "+
			"with their own proof (a passkey on the console, or seam approve in their terminal): you name the project, "+
			"and the owner picks the session there and how long it lasts (at most the owner's max_lease, and never past "+
			"either session's end); nothing extends it. Once it is open, board_post to=conversation:<id> carries free "+
			"text both ways between exactly those two sessions, and nothing else crosses: what you hear joins what your "+
			"conversation holds, so afterwards you write only where that content may go, unless the owner also "+
			"released what you hear of that project into your own project's unit, which lasts as long as the "+
			"conversation. request: project (required), counterpart (a session there you "+
			"suggest, by name; the owner confirms or picks another), duration and reason. list: your conversations, "+
			"their state, times and counts. close: id, by either of its two sessions. Refused: a project that is your "+
			"own unit (post there with board_post), and one your owner does not let you name."),
		mcp.WithString("action", mcp.Required(), enumOf(boardConversationActions), mcp.Description("what to do")),
		mcp.WithString("project", mcp.Description("request: the project to talk into")),
		mcp.WithString("counterpart", mcp.Description("request: a session working in that project you suggest, by "+
			"its name or id; the owner sees it as a suggestion and picks the session")),
		mcp.WithString("duration", enumOf(approval.ConversationDurations), mcp.Description("request: how long you ask "+
			"for: 1h, 2h (the default), 4h or session (until either session ends); each capped by the owner's "+
			"max_lease, and the owner picks the length")),
		mcp.WithString("reason", mcp.Description(fmt.Sprintf("request: why, in your own words, at most %d "+
			"characters; the owner sees it labeled as yours", store.MaxAccessReasonRunes))),
		mcp.WithString("id", mcp.Description("close: the conversation's id (or its short id, C-XXXX)")),
	)
}

// offerBoardConversation is exposedTools' part for board_conversation: listed
// and callable only while it is registered (peer_auth) and the board is on.
func (s *Server) offerBoardConversation(ctx context.Context, tools []mcp.Tool) []mcp.Tool {
	if s.cfg.Conversations == nil || s.boardOn(ctx) {
		return tools
	}
	return slices.DeleteFunc(tools, func(t mcp.Tool) bool { return t.Name == BoardConversationTool })
}

func (s *Server) handleBoardConversation(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	const tool = BoardConversationTool
	if s.cfg.Conversations == nil || !s.boardOn(ctx) {
		return errResult(tool, errors.New("board conversations are not available: they need peer_auth and the "+
			"message board on"))
	}
	ctx = access.WithLockRequester(ctx, nil)
	actor, err := s.boardActorFor(ctx, req)
	if err != nil {
		return errResult(tool, err)
	}
	s.settleBoardConversations(ctx)
	switch action := argString(req, "action"); action {
	case "request":
		return s.boardConversationRequest(ctx, req, actor)
	case "list":
		return s.boardConversationList(ctx, actor)
	case "close":
		return s.boardConversationClose(ctx, req, actor)
	default:
		return errResult(tool, fmt.Errorf("invalid action %q: valid values are %s", action,
			strings.Join(boardConversationActions, ", ")))
	}
}

func (s *Server) boardConversationRequest(ctx context.Context, req mcp.CallToolRequest, actor boardActor) (*mcp.CallToolResult, error) {
	const tool = BoardConversationTool
	project := argString(req, "project")
	if project == "" {
		return errResult(tool, errors.New("project is required with action=request: the project to talk into"))
	}
	if argString(req, "id") != "" {
		return errResult(tool, errors.New("id is for action=close: a request names the project"))
	}
	if !s.requestsOn(ctx) && !access.ReachShaped(ctx) {
		return errResult(tool, errors.New("board conversations need access requests on (isolation.requests, or the "+
			"family_fences feature), so that what each side hears counts against where it writes"))
	}
	c, filed, err := s.cfg.Conversations.RequestConversation(ctx, approval.ConversationInput{
		SessionID: actor.session.ID, Project: project, Counterpart: argString(req, "counterpart"),
		Duration: argString(req, "duration"), Reason: argString(req, "reason"),
	})
	if errors.Is(err, approval.ErrConverseConfined) {
		// Recorded as a post the converse rule refuses is: board.refused
		// converse, and access.refused board.fence while screening is on.
		s.recordBoardRefusal(ctx, boardSender{session: actor.session},
			&boardRefusal{reason: boardRefusedConverse, target: project, tool: tool})
	}
	if err != nil {
		return errResult(tool, err)
	}
	status := "requested"
	if !filed {
		status = "waiting"
	}
	out := map[string]any{
		"status": status, "id": c.ID, "short_id": c.Short(), "project": c.Project, "duration": c.Duration,
		"request_expires_at": c.RequestExpiresAt,
		"approve": fmt.Sprintf("only the owner opens it: on the console's Board screen with a passkey, or with seam "+
			"approve %s in a terminal of their own; this session cannot approve it, and nor can any other agent",
			c.Short()),
		"next": fmt.Sprintf("board_conversation action=list shows whether it opened and with which session; once it "+
			"is open, board_post to=%s%s carries text to that session", boardConversationPrefix, c.ID),
	}
	if page := s.boardConversationPage(c.ID); page != "" {
		out["page"] = page
	}
	return jsonResult(out)
}

// boardConversationPage is the console page that opens conversation id, ""
// when passkeys are not set up.
func (s *Server) boardConversationPage(id string) string {
	if !s.cfg.Conversations.PasskeysOn() {
		return ""
	}
	origins := s.cfg.Conversations.Origins()
	if len(origins) == 0 {
		return ""
	}
	return origins[0] + "/console/board/conversations/" + id
}

func (s *Server) boardConversationList(ctx context.Context, actor boardActor) (*mcp.CallToolResult, error) {
	const tool = BoardConversationTool
	rows, err := store.BoardConversationsOfSession(ctx, s.cfg.DB, actor.session.ID, 0)
	if err != nil {
		return errResult(tool, err)
	}
	names := s.boardNamer(ctx, actor.session.ID)
	now := s.now()
	views := make([]map[string]any, 0, len(rows))
	for _, c := range rows {
		views = append(views, boardConversationView(ctx, c, actor.session.ID, names, now))
	}
	return jsonResult(map[string]any{"conversations": views,
		"note": "a conversation carries text only while it is open: board_post to=conversation:<id>"})
}

// boardConversationView is one conversation as one of its sessions is shown
// it: ids, its role, the state, the other session once open (named as the
// reader may see it), times and counts.
func boardConversationView(ctx context.Context, c store.BoardConversation, me string, names *boardNamer, now time.Time) map[string]any {
	role := "counterpart"
	if c.Requester.Session == me {
		role = "requester"
	}
	out := map[string]any{"id": c.ID, "short_id": c.Short(), "state": c.StateAt(now), "role": role,
		"requested_at": c.RequestedAt, "messages": c.Messages, "bytes": c.Bytes}
	if role == "requester" {
		out["project"] = c.Project
		out["duration"] = c.Duration
		if c.State == store.BoardConversationRequested {
			out["request_expires_at"] = c.RequestExpiresAt
		}
	}
	if other, ok := c.Other(me); ok {
		out["with"] = names.session(other.Session)
		if access.Visible(ctx, other.Home) {
			out["with_project"] = other.Home
		}
	}
	if !c.OpenedAt.IsZero() {
		out["opened_at"], out["expires_at"] = c.OpenedAt, c.ExpiresAt
		out["limits"] = map[string]any{"max_messages": c.Limits.MaxMessages, "max_bytes": c.Limits.MaxBytes,
			"max_text_bytes": c.Limits.MaxTextBytes}
		if role == "requester" {
			out["release"] = c.Release
		}
	}
	if !c.EndedAt.IsZero() {
		out["ended_at"], out["end_reason"] = c.EndedAt, c.EndReason
	}
	return out
}

func (s *Server) boardConversationClose(ctx context.Context, req mcp.CallToolRequest, actor boardActor) (*mcp.CallToolResult, error) {
	const tool = BoardConversationTool
	ref := argString(req, "id")
	if ref == "" {
		return errResult(tool, errors.New("id is required with action=close: the conversation's id"))
	}
	c, err := s.boardConversationOf(ctx, actor.session, ref)
	if err != nil {
		return errResult(tool, err)
	}
	closed, err := store.CloseBoardConversation(ctx, s.cfg.DB, c.ID, store.BoardConversationEndClosed,
		actor.session.ID, s.now())
	if errors.Is(err, store.ErrBoardConversationNotOpen) {
		return errResult(tool, fmt.Errorf("conversation %s is %s, not open: nothing to close", c.Short(),
			c.StateAt(s.now())))
	}
	if err != nil {
		return errResult(tool, err)
	}
	s.recordConversationEnd(ctx, closed)
	return jsonResult(map[string]any{"status": "closed", "id": closed.ID, "short_id": closed.Short(),
		"note": "it carries no more messages, either way; a new conversation is a new request to the owner"})
}

// boardConversationOf is the conversation ref names, when session is one of
// its two sessions and this request is that party's process tree
// (boardPartyTree); every other conversation, one that does not exist, and
// one another process acting as the session names, answer alike.
func (s *Server) boardConversationOf(ctx context.Context, session core.Session, ref string) (store.BoardConversation, error) {
	missing := fmt.Errorf("no conversation %q of this session: board_conversation action=list shows yours", ref)
	c, err := store.ResolveBoardConversation(ctx, s.cfg.DB, ref)
	switch {
	case errors.Is(err, store.ErrBoardConversationNotFound), errors.Is(err, store.ErrBoardConversationInvalid):
		return store.BoardConversation{}, missing
	case err != nil:
		return store.BoardConversation{}, err
	case !c.Has(session.ID):
		return store.BoardConversation{}, missing
	}
	party, err := s.boardPartyTree(ctx, c, session)
	if err != nil {
		return store.BoardConversation{}, err
	}
	if !party {
		return store.BoardConversation{}, missing
	}
	return c, nil
}

// boardConversationRecipient is the session a post into conversation ref by
// sender goes to: its other session, while it is live. A conversation the
// sender is not one of answers as a missing one; one that does not carry the
// post is a refusal (conversation_ended).
func (s *Server) boardConversationRecipient(ctx context.Context, sender core.Session, ref string) (store.BoardConversation, core.Session, error) {
	c, err := s.boardConversationOf(ctx, sender, ref)
	if err != nil {
		return store.BoardConversation{}, core.Session{}, err
	}
	other, ok := c.Other(sender.ID)
	if !ok {
		return c, core.Session{}, boardConversationEndedRefusal(c, s.now())
	}
	rec, found, err := store.SessionByID(ctx, s.cfg.DB, other.Session)
	if err != nil {
		return store.BoardConversation{}, core.Session{}, err
	}
	if !found || rec.Status != core.SessionActive || !c.LiveAt(s.now()) {
		return c, core.Session{}, boardConversationEndedRefusal(c, s.now())
	}
	return c, rec, nil
}

// boardConversationPost judges a post of msg by sender into conversation ref:
// the conversation and the session it goes to, or the refusal the sender
// reads (conversation_ended, or the edge's). A conversation the sender is not
// one of -- and every conversation while none can exist -- answers as a
// missing one, an error.
func (s *Server) boardConversationPost(ctx context.Context, sender boardSender, ref string,
	msg store.BoardMessage) (store.BoardConversation, core.Session, *boardRefusal, error) {
	if s.cfg.Conversations == nil {
		return store.BoardConversation{}, core.Session{}, nil,
			fmt.Errorf("no conversation %q of this session: to takes a session, channel:<name>, or a conversation "+
				"the owner opened for this session", ref)
	}
	s.settleBoardConversations(ctx)
	c, rec, err := s.boardConversationRecipient(ctx, sender.session, ref)
	var refusal *boardRefusal
	if errors.As(err, &refusal) {
		refusal.msgType, refusal.size = msg.Type, len(msg.Body)
		return c, core.Session{}, refusal, nil
	}
	if err != nil {
		return store.BoardConversation{}, core.Session{}, nil, err
	}
	leg := store.BoardLeg{Conversation: c.ID, From: sender.session.ID, To: rec.ID, At: s.now()}
	edge, err := s.boardEdge(ctx, sender, boardParty{session: rec, home: rec.ProjectSlug, leg: leg})
	if err != nil {
		return store.BoardConversation{}, core.Session{}, nil, err
	}
	if edge.Why == store.BoardWhyConversationEnded {
		refusal = boardConversationEndedRefusal(c, s.now())
		refusal.msgType, refusal.size = msg.Type, len(msg.Body)
		return c, core.Session{}, refusal, nil
	}
	if refusal = boardRefusalFor(edge, msg.Type, boardConversationPrefix+c.ID, store.BoardToSession,
		rec.ProjectSlug); refusal != nil {
		refusal.size, refusal.conversation = len(msg.Body), c.ID
		return c, core.Session{}, refusal, nil
	}
	return c, rec, nil, nil
}

// boardConversationEndedRefusal is the refusal of a post into c, which does
// not carry it.
func boardConversationEndedRefusal(c store.BoardConversation, now time.Time) *boardRefusal {
	return &boardRefusal{reason: boardRefusedConversationEnded, toKind: store.BoardToSession, conversation: c.ID,
		msg: fmt.Sprintf("conversation %s is %s: it carries no messages now (it is open only between the owner's "+
			"approval and its end, while both of its sessions are live); a new conversation is a new request to the "+
			"owner (board_conversation action=request)", c.Short(), c.StateAt(now))}
}

// boardHeldOf is the label sender's conversation holds at a post: the
// entries of every clearance the edge judged it by, the label a delivery
// adds to its recipient.
func boardHeldOf(sender boardSender) []string {
	var out []string
	for _, g := range sender.held {
		out = append(out, g.Label()...)
	}
	return slices.Compact(slices.Sorted(slices.Values(out)))
}

// boardLegOf is the conversation leg of m delivered to rec at now: zero for a
// message in no conversation.
func boardLegOf(m store.BoardMessage, rec core.Session, now time.Time) store.BoardLeg {
	if m.Conversation == "" {
		return store.BoardLeg{}
	}
	return store.BoardLeg{Conversation: m.Conversation, From: m.Sender.Session, To: rec.ID, At: now}
}

// errBoardHeardUnjudged is a conversation message whose recipient's own
// conversation the clearance does not judge in this request: what it would
// hear could not count against where it writes, so it is not shown.
var errBoardHeardUnjudged = errors.New("the recipient's clearance is not judged here")

// boardHeard records what delivering m, a message of a conversation, to rec
// adds (store.RecordHeldDelivery): m's held label, on every holder of rec's
// conversation -- under peer_auth the agent process of this request's chain
// that is rec's as the conversation's party (boardPartyHop), and always its
// conversation and its own session -- and, with the release, a flow from
// each entry of the conversation's project's own label into each project of
// the requester's home's unit (store.BoardConversationRelease): any other
// entry the sender held grows the label and clears nothing. The call in ctx
// then keeps no text in its tool.call event (withholdCallText). It refuses
// (and so the message is not shown) when the recipient's clearance is not
// judged here: under peer_auth a view no chain holds, or a chain that is not
// rec's process tree as the party; without a View, access requests off.
func (s *Server) boardHeard(ctx context.Context, rec core.Session, m store.BoardMessage) error {
	c, err := store.BoardConversationByID(ctx, s.cfg.DB, m.Conversation)
	if err != nil {
		return err
	}
	var holders []store.Holder
	h, err := store.HolderOfSession(rec.ID)
	if err != nil {
		return err
	}
	holders = append(holders, h)
	if rec.ExternalClient != "" && rec.ExternalSessionID != "" {
		h, err := store.HolderOfConversation(rec.ExternalClient, rec.ExternalSessionID)
		if err != nil {
			return err
		}
		holders = append(holders, h)
	}
	if v, hasView := access.FromContext(ctx); hasView {
		if !v.ChainHolds() || (v.Account() == "" && !s.requestsOn(ctx)) {
			return errBoardHeardUnjudged
		}
		key, err := s.boardPartyHop(ctx, v, c, rec)
		if err != nil {
			return err
		}
		h, err := store.HolderOfProcess(key)
		if err != nil {
			return err
		}
		holders = append(holders, h)
	} else if !s.requestsOn(ctx) {
		return errBoardHeardUnjudged
	}
	var releaseFrom, releaseTo []string
	entries := m.Held
	if rec.ID == c.Requester.Session {
		if releaseFrom, releaseTo, err = store.BoardConversationRelease(ctx, s.cfg.DB, c); err != nil {
			return err
		}
		if c.Converse() && !slices.Contains(entries, c.Project) {
			// A converse conversation's requester holds its project whatever
			// the sender's label said: the row it records is what confines
			// the tab (access.Grants.ConverseHeard), so it is never left out.
			entries = append(slices.Clone(entries), c.Project)
		}
	}
	if err := store.RecordHeldDelivery(ctx, s.cfg.DB, store.HeldDelivery{Holders: holders, Entries: entries,
		ReleaseFrom: releaseFrom, ReleaseTo: releaseTo, Via: store.HeldViaConversation, Ref: c.ID,
		SessionID: rec.ID}, s.now()); err != nil {
		return err
	}
	// The call that shows it -- a tool result it is appended to, board_read's
	// answer -- carries the counterpart's words, and its clearance was judged
	// when it started, before this delivery grew the label: its tool.call
	// event keeps none of its text (DA-T7b C3). A hook's injection judges its
	// clearance when it records, after the delivery (hooks eventRef).
	withholdCallText(ctx)
	return nil
}

// boardAgentHop is the key of the hop of v's chain that rec's conversation's
// own row (its ambient session, else rec) is stamped with: the agent process
// whose tree the label follows under peer_auth. No such hop is
// errBoardHeardUnjudged.
func (s *Server) boardAgentHop(ctx context.Context, v access.View, rec core.Session) (string, error) {
	row := rec.ID
	if rec.ExternalClient != "" && rec.ExternalSessionID != "" {
		amb, found, err := store.AmbientSessionByExternalIdentity(ctx, s.cfg.DB, rec.ExternalClient, rec.ExternalSessionID)
		if err != nil {
			return "", err
		}
		if found {
			row = amb.ID
		}
	}
	procs, err := store.SessionAgentProcesses(ctx, s.cfg.DB, []string{row})
	if err != nil {
		return "", err
	}
	stamp := procs[row].AgentProcess
	if stamp == "" {
		return "", errBoardHeardUnjudged
	}
	for _, t := range v.Principal().Chain {
		if t.AgentID() == stamp {
			if k := t.Key(); k != "" {
				return k, nil
			}
		}
	}
	return "", errBoardHeardUnjudged
}

// boardPartyHop is the key of the hop of v's chain that is session's process
// as a party of c (DA-T7b C2): for c's requester, the agent process its
// request was anchored to (requester_process, recorded once and never
// re-stamped); for its counterpart, the hop its conversation's own row is
// stamped with (boardAgentHop). A chain that holds neither is
// errBoardHeardUnjudged: this request is another process acting as the
// session -- another tab of the same account -- or a requester resumed in a
// new process, which the owner did not open the conversation for.
func (s *Server) boardPartyHop(ctx context.Context, v access.View, c store.BoardConversation, session core.Session) (string, error) {
	if session.ID != c.Requester.Session {
		return s.boardAgentHop(ctx, v, session)
	}
	if c.RequesterProcess != "" {
		for _, t := range v.Principal().Chain {
			if t.Key() == c.RequesterProcess {
				return c.RequesterProcess, nil
			}
		}
	}
	return "", errBoardHeardUnjudged
}

// boardPartyTree reports whether this request may act as session in c, one of
// its two sessions: under peer_auth, whether its kernel-verified chain holds
// session's party hop (boardPartyHop), the one judgment of who posts into,
// reads, closes and is delivered a conversation. The seam CLI in the party's
// own shell is a child of its agent, so its chain holds the hop. Without a
// View (no peer_auth) nothing narrows it.
func (s *Server) boardPartyTree(ctx context.Context, c store.BoardConversation, session core.Session) (bool, error) {
	v, hasView := access.FromContext(ctx)
	if !hasView {
		return true, nil
	}
	if !v.ChainHolds() {
		return false, nil
	}
	_, err := s.boardPartyHop(ctx, v, c, session)
	switch {
	case errors.Is(err, errBoardHeardUnjudged):
		return false, nil
	case err != nil:
		return false, err
	}
	return true, nil
}

// boardConversationReader reports whether this request may read reader's
// messages of conversation id, sent or received: whether it is reader's
// process tree as one of its two parties (boardPartyTree).
func (s *Server) boardConversationReader(ctx context.Context, id string, reader core.Session) (bool, error) {
	c, err := store.BoardConversationByID(ctx, s.cfg.DB, id)
	switch {
	case errors.Is(err, store.ErrBoardConversationNotFound):
		return false, nil
	case err != nil:
		return false, err
	case !c.Has(reader.ID):
		return false, nil
	}
	return s.boardPartyTree(ctx, c, reader)
}

// boardTaker is who this request takes rec's waiting messages as
// (store.TakeBoardMessagesAs): under peer_auth, the conversations of rec this
// request is the party's tree of, and every one that no longer carries
// anything (its message is taken and refused, never shown). A message of any
// other conversation -- one another process acting as rec would swallow --
// stays waiting for the party.
func (s *Server) boardTaker(ctx context.Context, rec core.Session) (store.BoardTaker, error) {
	if _, hasView := access.FromContext(ctx); !hasView {
		return store.BoardTaker{}, nil
	}
	taker := store.BoardTaker{Judged: true}
	convs, err := store.BoardConversationsOfSession(ctx, s.cfg.DB, rec.ID, 0)
	if err != nil {
		return store.BoardTaker{}, err
	}
	now := s.now()
	for _, c := range convs {
		take := !c.LiveAt(now)
		if !take {
			if take, err = s.boardPartyTree(ctx, c, rec); err != nil {
				return store.BoardTaker{}, err
			}
		}
		if take {
			taker.Conversations = append(taker.Conversations, c.ID)
		}
	}
	return taker, nil
}

// settleBoardConversations brings the conversations up to now
// (store.SettleBoardConversations) and records each end it takes, once:
// board.conversation_expired or board.conversation_closed. Best effort: a
// failure is logged. A settle that fails takes nothing, and an end whose
// event fails to record is given back (store.RecordBoardConversationEnd), so
// a later settle -- this path's, the hooks', the upkeep's -- records it.
func (s *Server) settleBoardConversations(ctx context.Context) {
	if s.cfg.DB == nil {
		return
	}
	ended, err := store.SettleBoardConversations(ctx, s.cfg.DB, s.now())
	if err != nil {
		s.logger.Warn("mcp: settle board conversations", "error", err)
		return
	}
	for _, c := range ended {
		s.recordConversationEnd(ctx, c)
	}
}

// recordConversationEnd records the end of c, whose mark this call took,
// exactly once (store.RecordBoardConversationEnd). Each end is the
// conversation's, not this call's: no principal of the request stamps it.
func (s *Server) recordConversationEnd(ctx context.Context, c store.BoardConversation) {
	quiet := access.WithView(context.WithoutCancel(ctx), access.View{})
	if err := store.RecordBoardConversationEnd(quiet, s.cfg.DB, c, func(e core.Event) error {
		if s.cfg.Events == nil {
			return nil
		}
		_, err := s.cfg.Events.Record(quiet, e)
		return err
	}); err != nil {
		s.logger.Warn("mcp: record board conversation end", "conversation", c.ID, "error", err)
	}
}
