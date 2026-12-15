package mcp

// The board's limits and its events for monitors (plan
// family-fences-board-warrants, MB5).
//
// Limits. Each post is judged by the board: block's limits (config.Board,
// Config.Board): its size (text bytes, a typed message's canonical bytes, the
// number of refs) here before anything else is read, its sender's rate and
// its recipient's waiting messages in the post's own transaction
// (store.PostBoardMessageLimited); a join by the channel's member cap. Each
// refusal has its own words and its own record.
//
// Events. Three kinds, always recorded while the board is on, and carried to
// a metadata feed's monitors only through internal/feed's allowlist:
// board.posted (the sender's), board.delivered (the recipient's: by a hook,
// a tool result or board_read) and board.refused (the sender's: fence, type,
// rate, size, pending, members, or edge_changed at delivery). Their payloads
// are fixed and trimmed: ids, the type, the recipient's kind, counts, the size
// in bytes and a reason code. Never the text, a typed message's values, a
// channel's name or the refs. The sender's principal is the event's session's
// (the feed names its account on the frame's actor).

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// The limits' refusal reasons, beside the edge's (boardRefusedFence,
// boardRefusedType), as board.refused names them.
const (
	boardRefusedRate    = store.BoardLimitRate
	boardRefusedPending = store.BoardLimitPending
	boardRefusedSize    = "size"
	boardRefusedMembers = "members"
	// boardRefusedEdgeChanged is a message taken for its recipient whose edge
	// no longer lets it through: not shown (boardDeliverable).
	boardRefusedEdgeChanged = "edge_changed"
)

// How a message was delivered, as board.delivered names it.
const (
	boardViaHook = "hook"
	boardViaTool = "tool"
	boardViaRead = "read"
)

// boardLimits are the limits this server judges posts by.
func (s *Server) boardLimits() config.Board { return s.cfg.Board.Resolved() }

// boardStoreLimits are the counted limits as the store applies them.
func (s *Server) boardStoreLimits() store.BoardLimits {
	b := s.boardLimits()
	return store.BoardLimits{RatePerSession: b.RatePerSession, RatePerAccount: b.RatePerAccount,
		Window: b.RateWindow.Std(), MaxPending: b.MaxPending}
}

// boardSizeRefusal is the refusal of a post larger than the limits allow, nil
// for one within them: its text, its typed form, or its refs.
func (s *Server) boardSizeRefusal(c boardContent, refs int) *boardRefusal {
	lim := s.boardLimits()
	r := &boardRefusal{reason: boardRefusedSize, msgType: c.typ, size: len(c.body)}
	switch {
	case c.typ == store.BoardText && len(c.body) > lim.MaxTextBytes:
		r.msg = fmt.Sprintf("text is %d bytes, more than the %d a message holds: put the rest in a note and add its id "+
			"to refs", len(c.body), lim.MaxTextBytes)
	case c.typ != store.BoardText && len(c.body) > lim.MaxTypedBytes:
		r.msg = fmt.Sprintf("the %s message is %d bytes, more than the %d a typed message holds: name fewer ids, or "+
			"point at a note that lists them", c.typ, len(c.body), lim.MaxTypedBytes)
	case refs > lim.MaxRefs:
		r.msg = fmt.Sprintf("refs names %d items, at most %d: point at a note that lists the rest", refs, lim.MaxRefs)
	default:
		return nil
	}
	return r
}

// boardLimitRefusal is the refusal for a post the store's counted limits
// refused (a *store.BoardLimitError), nil for any other error. to is the
// recipient as the sender may see it named.
func boardLimitRefusal(err error, c boardContent, to string, kind store.BoardRecipientKind) *boardRefusal {
	var le *store.BoardLimitError
	if !errors.As(err, &le) {
		return nil
	}
	r := &boardRefusal{reason: le.Reason, msgType: c.typ, toKind: kind, size: len(c.body)}
	window := config.Duration(le.Window).String()
	switch {
	case le.Reason == store.BoardLimitRate && le.Scope == store.BoardRateAccount:
		r.msg = fmt.Sprintf("this account's sessions posted %d messages in the last %s, the most the board takes "+
			"from one account: wait, or say more in one message", le.Count, window)
	case le.Reason == store.BoardLimitRate:
		r.msg = fmt.Sprintf("this session posted %d messages in the last %s, the most the board takes: wait, or say "+
			"more in one message", le.Count, window)
	case le.Reason == store.BoardLimitConversation && le.Scope == "text":
		r.msg = fmt.Sprintf("this message is %d bytes, and %s takes at most %d in one text message: say it in "+
			"fewer words", le.Count, to, le.Limit)
	case le.Reason == store.BoardLimitConversation && le.Scope == "bytes":
		r.msg = fmt.Sprintf("%s has carried %d bytes, and takes at most %d in all: it carries nothing more; ask "+
			"the owner for a new conversation if one is needed", to, le.Count, le.Limit)
	case le.Reason == store.BoardLimitConversation:
		r.msg = fmt.Sprintf("%s has carried %d messages, the most it takes: it carries nothing more; ask the owner "+
			"for a new conversation if one is needed", to, le.Count)
	default:
		r.msg = fmt.Sprintf("%s already has %d messages waiting, the most the board holds for one session: wait for "+
			"it to read them, or reach it another way", to, le.Count)
	}
	return r
}

// boardChannelFull is the refusal of a join to a channel at its member cap.
func boardChannelFull(ch store.BoardChannel, limit int) *boardRefusal {
	return &boardRefusal{reason: boardRefusedMembers, toKind: store.BoardToChannel, target: ch.HomeProject,
		msg: fmt.Sprintf("channel %s already has %d members, the most a channel holds: ask a member to leave, or open "+
			"another channel", ch.Name, limit)}
}

// recordBoardPosted records board.posted for m, filed in its sender's home:
// recipients are the sessions it waits for, dropped the channel members a
// full queue skipped.
func (s *Server) recordBoardPosted(ctx context.Context, m store.BoardMessage, recipients, dropped int) {
	payload := map[string]any{"message": m.ID, "msg_type": string(m.Type), "to": string(m.ToKind),
		"recipients": recipients, "dropped": dropped, "size": m.Size}
	if m.Schema != "" {
		payload["schema"] = m.Schema
	}
	if m.NeedsOwner {
		payload["needs_owner"] = true
	}
	if m.Conversation != "" {
		payload["conversation"] = m.Conversation
	}
	s.record(ctx, core.EventBoardPosted, m.Sender.Session, s.boardEventHome(ctx, m.Conversation, m.Sender.Project, payload),
		m.ID, payload)
}

// boardEventHome is the project a board event about a message of
// conversation (its id, "" for none) is filed in: home, unless the
// conversation is a converse one, whose record stays in its own project
// alone (store.BoardConversation.EventProject) and whose events say so in
// payload's reach. A conversation that cannot be read keeps home.
func (s *Server) boardEventHome(ctx context.Context, conversation, home string, payload map[string]any) string {
	if conversation == "" {
		return home
	}
	c, err := store.BoardConversationByID(ctx, s.cfg.DB, conversation)
	if err != nil || !c.Converse() {
		return home
	}
	payload["reach"] = c.Reach
	return c.EventProject()
}

// recordBoardDelivered records board.delivered for m as handed to rec via a
// hook, a tool result or board_read, filed in the recipient's home: the
// recipient acted, in its own call.
func (s *Server) recordBoardDelivered(ctx context.Context, rec core.Session, m store.BoardMessage, via string) {
	payload := map[string]any{
		"message": m.ID, "msg_type": string(m.Type), "to": string(m.ToKind), "to_session": rec.ID,
		"from_session": m.Sender.Session, "via": via,
	}
	if m.Conversation != "" {
		payload["conversation"] = m.Conversation
	}
	s.record(ctx, core.EventBoardDelivered, rec.ID, s.boardEventHome(ctx, m.Conversation, rec.ProjectSlug, payload), m.ID,
		payload)
}

// recordBoardRefused records board.refused for r, filed under the sender
// session in its home, at most one event per sender session and reason (and
// tool, for a refusal that is no post) in boardRefusalWindow: the refusals in
// between are counted and ride on the next one as suppressed.
func (s *Server) recordBoardRefused(ctx context.Context, sender core.Session, r *boardRefusal) {
	if s.cfg.Events == nil {
		return
	}
	key := sender.ID + "\x00" + r.reason
	if r.tool != "" {
		key += "\x00" + r.tool
	}
	ok, suppressed := s.boardRefusals.allow(key, s.now())
	if !ok {
		return
	}
	payload := map[string]any{"reason": r.reason, "size": r.size}
	if r.toKind != "" {
		payload["to"] = string(r.toKind)
	}
	if r.msgType != "" {
		payload["msg_type"] = string(r.msgType)
	}
	if r.message != "" {
		payload["message"] = r.message
	}
	if r.toSession != "" {
		payload["to_session"] = r.toSession
	}
	if r.conversation != "" {
		payload["conversation"] = r.conversation
	}
	if r.tool != "" {
		payload["tool"] = r.tool
	}
	if suppressed > 0 {
		payload["suppressed"] = suppressed
	}
	if r.reason == boardRefusedEdgeChanged || (r.reason == boardRefusedConversationEnded && r.toSession != "") {
		// Judged in the recipient's call: the event is the sender's, so the
		// request's own principal (the recipient's) must not stamp it.
		ctx = access.WithView(context.WithoutCancel(ctx), access.View{})
	}
	s.record(ctx, core.EventBoardRefused, sender.ID, s.boardEventHome(ctx, r.conversation, sender.ProjectSlug, payload),
		r.message, payload)
}

// boardRefusalWindow is how long board.refused waits after one event for a
// sender session and reason before it records the next.
const boardRefusalWindow = 10 * time.Second

// boardRefusalLimiterMaxKeys bounds the limiter: past it, it starts over.
const boardRefusalLimiterMaxKeys = 4096

// boardRefusalLimiter coalesces board.refused, as screening's limiter
// coalesces access.refused: per key at most one event per window, the rest
// counted.
type boardRefusalLimiter struct {
	mu   sync.Mutex
	keys map[string]*boardRefusalKey
}

type boardRefusalKey struct {
	last       time.Time
	suppressed int
}

// allow reports whether a refusal with key is recorded at now, and how many
// were suppressed before it.
func (l *boardRefusalLimiter) allow(key string, now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.keys == nil || len(l.keys) > boardRefusalLimiterMaxKeys {
		l.keys = make(map[string]*boardRefusalKey)
	}
	k, ok := l.keys[key]
	if !ok {
		l.keys[key] = &boardRefusalKey{last: now}
		return true, 0
	}
	if now.Sub(k.last) < boardRefusalWindow {
		k.suppressed++
		return false, 0
	}
	n := k.suppressed
	k.last, k.suppressed = now, 0
	return true, n
}
