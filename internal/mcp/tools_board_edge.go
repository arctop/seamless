package mcp

// The board's edge: what may go from one session to another, or into a
// channel (plan family-fences-board-warrants, MB3). Every board surface asks
// boardEdge or boardChannelEdge and shows its refusal; none of them judges a
// project or a fence itself. The policy is store.BoardEdge, beside the
// matrix: the relation of the two homes (store.FenceRelation's) plus what the
// sender's conversation holds (store.SessionClearance), and nothing else.
// There is no owner edge: an agent in the owner's account is judged by its
// home's fence like any other.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/board"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// boardParty is the receiving end of an edge: a session (its home is its
// project), or a channel's home (session zero). leg is set for a message
// into a board conversation (to=conversation:<id>): the edge is then the
// conversation's (store.BoardEdge).
type boardParty struct {
	session core.Session
	home    string
	leg     store.BoardLeg
}

// boardSender is a sender as the edge judges it: its session, what its
// conversation holds, and the position its message's record keeps.
type boardSender struct {
	session core.Session
	// held are the clearances whose holdings the recipient's home must be
	// cleared for before text goes there: the sender session's conversation
	// (store.SessionClearance), and on a post the request's own conversation
	// as well, for a call that acts for another conversation's session -- the
	// words come from the caller's context whichever session sends them.
	held     []access.Grants
	position string
}

// boardSenderOf loads sess's clearance as a sender's. request adds the
// request's own conversation (a post: the caller wrote the words); a read
// that judges another session's message leaves it out, since the request is
// then the reader's.
func (s *Server) boardSenderOf(ctx context.Context, sess core.Session, request bool) (boardSender, error) {
	g, err := store.SessionClearance(ctx, s.cfg.DB, sess.ID, s.now())
	if err != nil {
		return boardSender{}, err
	}
	out := boardSender{session: sess, held: []access.Grants{g}}
	if rg, ok := access.GrantsFrom(ctx); ok && request {
		out.held = append(out.held, rg)
	}
	if out.position, err = store.BoardPosition(ctx, s.cfg.DB, sess.ProjectSlug, out.held...); err != nil {
		return boardSender{}, err
	}
	return out, nil
}

// boardEdge decides what sender may send to to: store.BoardEdge from the
// sender's home to the recipient's.
func (s *Server) boardEdge(ctx context.Context, sender boardSender, to boardParty) (store.BoardEdgeResult, error) {
	return store.BoardEdge(ctx, s.cfg.DB, sender.session.ProjectSlug, to.home, to.leg, sender.held...)
}

// boardChannelEdge is what sender may post to channel ch with members: the
// meet of its edges into the channel's home and to every other member who is
// a live session (E21). A post goes to all of them or to none (M4): a type the
// meet excludes is refused whole, never delivered to the members whose edges
// would take it, which would tell the sender which members sit behind a
// fence. The result's Why is the reason of the last edge that narrowed the
// meet. It answers how many members would be handed the post.
func (s *Server) boardChannelEdge(ctx context.Context, sender boardSender, ch store.BoardChannel,
	members []store.BoardMember) (edge store.BoardEdgeResult, recipients int, err error) {
	byHome := map[string]store.BoardEdgeResult{}
	judge := func(home string) (store.BoardEdgeResult, error) {
		if e, ok := byHome[home]; ok {
			return e, nil
		}
		e, err := s.boardEdge(ctx, sender, boardParty{home: home})
		byHome[home] = e
		return e, err
	}
	edge, err = judge(ch.HomeProject)
	if err != nil {
		return store.BoardEdgeResult{}, 0, err
	}
	for _, m := range members {
		if m.SessionID == sender.session.ID {
			continue
		}
		sess, found, err := store.SessionByID(ctx, s.cfg.DB, m.SessionID)
		if err != nil {
			return store.BoardEdgeResult{}, 0, err
		}
		if !found || sess.Status != core.SessionActive {
			continue
		}
		e, err := judge(sess.ProjectSlug)
		if err != nil {
			return store.BoardEdgeResult{}, 0, err
		}
		if meet := edge.Class.Meet(e.Class); meet != edge.Class {
			edge.Class, edge.Why = meet, e.Why
		}
		recipients++
	}
	return edge, recipients, nil
}

// The board's refusal reasons, as a refusal record names them.
const (
	// boardRefusedFence: the edge lets nothing through.
	boardRefusedFence = "fence"
	// boardRefusedType: the edge lets other types through, not this one.
	boardRefusedType = "type"
	// boardRefusedConverse: the sender's tab heard a converse conversation,
	// and sends nothing anywhere but its project (store.BoardWhyConverse).
	boardRefusedConverse = "converse"
)

// boardRefusal is a refused post: the reason a record and a monitor read, and
// the words the sender reads. The words name the recipient only as the
// sender may see it named, never its project, and never call a side "open".
type boardRefusal struct {
	// reason is boardRefusedFence or boardRefusedType at the edge, or one of
	// the limits' reasons (board_events.go).
	reason string
	// msgType is the refused message's type.
	msgType store.BoardMessageType
	// toKind is what it was addressed to (session or channel), and target
	// the recipient's home (a channel's home for a channel post): for the
	// record only.
	toKind store.BoardRecipientKind
	target string
	// size is the refused body's length in bytes, for the record.
	size int
	// message and toSession are, for a message refused at delivery
	// (edge_changed), the message and the recipient it was not shown to.
	message, toSession string
	// conversation is the conversation the refused post was addressed to,
	// for the record; "" for any other post.
	conversation string
	// tool is, for a refusal that is no post, the tool refused
	// (board_conversation, for a conversation request a converse tab may
	// not make): for the record, which coalesces it apart from posts.
	tool string
	msg  string
}

func (r *boardRefusal) Error() string { return r.msg }

// boardControlWords and boardStatusWords say what each typed kind takes.
var (
	boardControlWords = "type=control; " + board.SchemaControl + ": " + strings.Join(board.ControlVerbs, ", ")
	boardStatusWords  = "type=status; " + board.SchemaStatus + ": state, reason, task, ids, needs_owner"
)

// boardRefusalFor is the refusal of a message of type typ along edge, nil
// when the edge lets it through. to is the recipient as the sender may see
// it named (a session's name or "channel:<name>"); kind and target are for
// the record.
func boardRefusalFor(edge store.BoardEdgeResult, typ store.BoardMessageType, to string, kind store.BoardRecipientKind,
	target string) *boardRefusal {
	if edge.Class.Allows(typ) {
		return nil
	}
	r := &boardRefusal{reason: boardRefusedType, msgType: typ, toKind: kind, target: target}
	channel := kind == store.BoardToChannel
	because := ""
	if channel {
		because = ", because a post reaches every member or none"
	}
	switch edge.Class {
	case store.BoardClassNone:
		r.reason = boardRefusedFence
		if edge.Why == store.BoardWhyConverse {
			r.reason = boardRefusedConverse
			r.msg = fmt.Sprintf("no message can go from this session to %s: this agent tab talked with a project "+
				"through its converse list, and from then on it sends nothing on the board anywhere but there -- start a "+
				"new agent tab for other work", to)
			return r
		}
		if channel {
			r.msg = fmt.Sprintf("no message can go from this session to %s: it would reach a member across a fence from "+
				"this session, and a post reaches every member or none (board_channel action=list shows what you may "+
				"post where)", to)
		} else {
			r.msg = fmt.Sprintf("no message can go from this session to %s: the two work on opposite sides of a fence, "+
				"and the board carries nothing across it (project_list shows where this session may write)", to)
		}
	case store.BoardClassControl:
		r.msg = fmt.Sprintf("%s takes only typed control messages from this session%s (%s). Send one of those; to say "+
			"more, put it in a task it can read and send reread_task naming that task", to, because, boardControlWords)
	case store.BoardClassStatus:
		r.msg = fmt.Sprintf("%s takes only typed status messages from this session%s (%s). Send one of those, naming "+
			"the tasks and notes it concerns in ids", to, because, boardStatusWords)
	default: // store.BoardClassTyped
		why := "text does not cross the fence between them"
		if edge.Why == store.BoardWhyHeld {
			why = "this conversation holds content that may not be written where it goes, so text from it stays here"
		}
		r.msg = fmt.Sprintf("%s takes only typed messages from this session%s (type=control or type=status): %s", to,
			because, why)
	}
	return r
}

// recordBoardRefusal records a refused post with its reason, for the owner
// and the monitors: always a board.refused event (recordBoardRefused: the
// reason, the recipient's kind, the type and the size, filed in the sender's
// home, coalesced per sender session and reason); and for a fence or type
// refusal, an access.refused event with reason board.fence or board.type
// (surface mcp, the tool, the recipient's home as the target, the sender
// session and its project), rate-limited, while write screening is on, as
// every other fence refusal is recorded.
func (s *Server) recordBoardRefusal(ctx context.Context, sender boardSender, r *boardRefusal) {
	s.recordBoardRefused(ctx, sender.session, r)
	if s.cfg.Screening == nil || (r.reason != boardRefusedFence && r.reason != boardRefusedType &&
		r.reason != boardRefusedConverse) {
		return
	}
	reason := screening.RefusedBoardType
	if r.reason == boardRefusedFence || r.reason == boardRefusedConverse {
		reason = screening.RefusedBoardFence
	}
	tool, _ := ctx.Value(toolNameKey{}).(string)
	s.cfg.Screening.RecordRefused(ctx, screening.Refusal{
		Reason: reason, Surface: "mcp", Tool: tool, Target: r.target,
		SessionID: sender.session.ID, Project: sender.session.ProjectSlug,
	})
}

// boardShown keeps the messages of msgs reader may be shown: its own; the
// ones sent to it, and the channel posts made while it was a member, all of
// which the edge judged with reader as a recipient when they were posted;
// and of a channel's earlier posts, the ones whose sender's edge to reader,
// judged now from the project the sender posted in, lets the message's type
// through. A member that joined a channel later reads its record only as far
// as its own edges allow: a compartment's session that joins a channel homed
// on the plain side is never shown the text posted there before it came. A
// conversation's message is read only from its party's own process tree
// (boardConversationReader), as its delivery is. (Judging again what was posted to reader after its position changed is the
// delivery's, MB4.)
func (s *Server) boardShown(ctx context.Context, reader core.Session, msgs []store.BoardMessage) ([]store.BoardMessage, error) {
	joined := map[string]time.Time{}         // channel -> when reader last joined it
	classes := map[string]store.BoardClass{} // sender + project -> its edge to reader
	senders := map[string]boardSender{}
	parties := map[string]bool{} // conversation -> this request reads it as reader
	out := make([]store.BoardMessage, 0, len(msgs))
	for _, m := range msgs {
		if m.Conversation != "" {
			party, ok := parties[m.Conversation]
			if !ok {
				var err error
				if party, err = s.boardConversationReader(ctx, m.Conversation, reader); err != nil {
					return nil, err
				}
				parties[m.Conversation] = party
			}
			if !party {
				continue
			}
		}
		if m.Sender.Session == reader.ID || m.ToKind != store.BoardToChannel {
			out = append(out, m)
			continue
		}
		since, ok := joined[m.ToChannel]
		if !ok {
			members, err := store.BoardChannelMembers(ctx, s.cfg.DB, m.ToChannel)
			if err != nil {
				return nil, err
			}
			since = time.Unix(1<<40, 0) // not a member now: every post is earlier
			for _, mb := range members {
				if mb.SessionID == reader.ID {
					since = mb.JoinedAt
				}
			}
			joined[m.ToChannel] = since
		}
		if !m.CreatedAt.Before(since) {
			out = append(out, m)
			continue
		}
		key := m.Sender.Session + "\x00" + m.Sender.Project
		class, ok := classes[key]
		if !ok {
			snd, found := senders[m.Sender.Session]
			if !found {
				var err error
				snd, err = s.boardSenderOf(ctx, core.Session{ID: m.Sender.Session, ProjectSlug: m.Sender.Project}, false)
				switch {
				case errors.Is(err, store.ErrSessionNotFound):
					snd = boardSender{} // no row left to tell what it held: nothing is shown
				case err != nil:
					return nil, err
				}
				senders[m.Sender.Session] = snd
			}
			class = store.BoardClassNone
			if snd.session.ID != "" {
				edge, err := store.BoardEdge(ctx, s.cfg.DB, m.Sender.Project, reader.ProjectSlug, store.BoardLeg{}, snd.held...)
				if err != nil {
					return nil, err
				}
				class = edge.Class
			}
			classes[key] = class
		}
		if class.Allows(m.Type) {
			out = append(out, m)
		}
	}
	return out, nil
}
