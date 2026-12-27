package store

// The message board's limits (plan family-fences-board-warrants, MB5): how
// many posts a sender session and a principal may make in a window, and how
// many messages may wait for one recipient. Both are judged in the post's own
// transaction (postBoardMessage), so a refused post writes nothing and a
// written one counts at once.
//
// A full recipient. A direct post to a session that already has MaxPending
// messages waiting is refused. A channel post still lands for the members
// with room: a member whose queue is full gets a drop record instead
// (board_drops, migration 068), its waiting messages leave the post out
// (boardWaitingSQL), and its next delivery says once how many posts of which
// channel it missed (TakeBoardDropNotices). The post stays in the channel's
// record, which board_read channel=<name> reads. A post reaching every member
// or none (the edge's rule, M4) concerns what a sender may say, not who has
// room: a full queue tells the sender nothing about where a member works.
//
// The size limits (text, typed, refs) and the channel member cap need no
// count, so the surface judges them before it calls here.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// The board's limit reasons, as a refusal names them.
const (
	// BoardLimitRate is a sender over its post rate.
	BoardLimitRate = "rate"
	// BoardLimitPending is a recipient with too many messages waiting.
	BoardLimitPending = "pending"
)

// The scopes of a rate limit.
const (
	// BoardRateSession is one sender session's posts.
	BoardRateSession = "session"
	// BoardRateAccount is one principal's posts: a restricted account's, or
	// (account "") every session of the owner's account.
	BoardRateAccount = "account"
)

// ErrBoardLimit is a post one of the board's limits refuses; the error is a
// *BoardLimitError, which says which.
var ErrBoardLimit = errors.New("store: a board limit refuses the post")

// BoardLimits are the limits a post is judged under. A zero field applies no
// limit.
type BoardLimits struct {
	// RatePerSession and RatePerAccount are the most posts one sender session
	// and one principal (BoardSender.Account) may make within Window.
	RatePerSession int
	RatePerAccount int
	Window         time.Duration
	// MaxPending is the most messages that may wait for one recipient
	// session.
	MaxPending int
}

// BoardLimitError is a post a limit refused.
type BoardLimitError struct {
	// Reason is BoardLimitRate, BoardLimitPending or BoardLimitConversation.
	Reason string
	// Scope is BoardRateSession or BoardRateAccount for a rate; messages,
	// bytes or text for a conversation's limit.
	Scope string
	// Limit is the limit, Count what was already there: posts in the window,
	// or messages waiting.
	Limit, Count int
	// Window is a rate's window.
	Window time.Duration
}

func (e *BoardLimitError) Error() string {
	if e.Reason == BoardLimitRate {
		return fmt.Sprintf("store: board %s rate: %d posts in %s, at most %d", e.Scope, e.Count, e.Window, e.Limit)
	}
	if e.Reason == BoardLimitConversation {
		return fmt.Sprintf("store: board conversation %s: %d, at most %d", e.Scope, e.Count, e.Limit)
	}
	return fmt.Sprintf("store: board recipient has %d messages waiting, at most %d", e.Count, e.Limit)
}

// Is makes a *BoardLimitError match ErrBoardLimit.
func (e *BoardLimitError) Is(target error) bool { return target == ErrBoardLimit }

// PostBoardMessageLimited is PostBoardMessage under lim: a sender over a rate,
// or a direct post to a full recipient, is a *BoardLimitError (ErrBoardLimit)
// and writes nothing; a channel post writes a drop record for each member
// whose queue is full. It answers the message as stored and the sessions of
// those members.
func PostBoardMessageLimited(ctx context.Context, db *sql.DB, m BoardMessage, lim BoardLimits) (BoardMessage, []string, error) {
	posted, dropped, err := postBoardMessage(ctx, db, m, lim)
	if err != nil {
		return BoardMessage{}, nil, fmt.Errorf("store.PostBoardMessageLimited: %w", err)
	}
	return posted, dropped, nil
}

// judge applies lim to m inside the post's transaction, and answers the
// channel members whose queues are full.
func (lim BoardLimits) judge(ctx context.Context, q boardQuerier, m BoardMessage) ([]string, error) {
	if lim.Window > 0 {
		since := core.FormatTime(m.CreatedAt.Add(-lim.Window))
		for _, r := range []struct {
			scope, query, key string
			limit             int
		}{
			{BoardRateSession, `SELECT COUNT(*) FROM board_messages WHERE sender_session = ? AND created_at >= ?`,
				m.Sender.Session, lim.RatePerSession},
			{BoardRateAccount, `SELECT COUNT(*) FROM board_messages WHERE sender_account = ? AND created_at >= ?`,
				m.Sender.Account, lim.RatePerAccount},
		} {
			if r.limit <= 0 {
				continue
			}
			var n int
			if err := q.QueryRowContext(ctx, r.query, r.key, since).Scan(&n); err != nil {
				return nil, fmt.Errorf("rate: %w", err)
			}
			if n >= r.limit {
				return nil, &BoardLimitError{Reason: BoardLimitRate, Scope: r.scope, Limit: r.limit, Count: n, Window: lim.Window}
			}
		}
	}
	if lim.MaxPending <= 0 {
		return nil, nil
	}
	if m.ToKind == BoardToSession {
		n, err := boardWaitingCount(ctx, q, m.ToSession)
		if err != nil {
			return nil, err
		}
		if n >= lim.MaxPending {
			return nil, &BoardLimitError{Reason: BoardLimitPending, Limit: lim.MaxPending, Count: n}
		}
		return nil, nil
	}
	members, err := boardOtherMembers(ctx, q, m.ToChannel, m.Sender.Session)
	if err != nil {
		return nil, err
	}
	var full []string
	for _, id := range members {
		n, err := boardWaitingCount(ctx, q, id)
		if err != nil {
			return nil, err
		}
		if n >= lim.MaxPending {
			full = append(full, id)
		}
	}
	return full, nil
}

// boardOtherMembers is a channel's current members but the sender, in the
// order they joined.
func boardOtherMembers(ctx context.Context, q boardQuerier, channelID, sender string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT session_id FROM board_members
		WHERE channel_id = ? AND left_at IS NULL AND session_id <> ? ORDER BY joined_at, session_id`,
		channelID, sender)
	if err != nil {
		return nil, fmt.Errorf("members: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var members []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("members: %w", err)
		}
		members = append(members, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("members: %w", err)
	}
	return members, nil
}

// boardWaitingCount is how many messages wait for sessionID.
func boardWaitingCount(ctx context.Context, q boardQuerier, sessionID string) (int, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+boardWaitingSQL+`)`,
		boardWaitingArgs(sessionID)...).Scan(&n); err != nil {
		return 0, fmt.Errorf("waiting: %w", err)
	}
	return n, nil
}

// BoardDropNotice is what one delivery tells a member about the posts of one
// channel its full queue dropped.
type BoardDropNotice struct {
	ChannelID string
	Count     int
}

// TakeBoardDropNotices answers, once, the posts sessionID's full queue dropped
// that no delivery has told it of yet, counted per channel (in channel id
// order), and marks them told, in one statement: of two deliveries racing,
// one tells each drop.
func TakeBoardDropNotices(ctx context.Context, db *sql.DB, sessionID string, now time.Time) ([]BoardDropNotice, error) {
	const op = "store.TakeBoardDropNotices"
	if sessionID == "" {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `UPDATE board_drops SET told_at = ? WHERE session_id = ? AND told_at IS NULL
		RETURNING channel_id`, core.FormatTime(now), sessionID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	counts := map[string]int{}
	var order []string
	for rows.Next() {
		var ch string
		if err := rows.Scan(&ch); err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		if counts[ch] == 0 {
			order = append(order, ch)
		}
		counts[ch]++
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	slices.Sort(order)
	out := make([]BoardDropNotice, 0, len(order))
	for _, ch := range order {
		out = append(out, BoardDropNotice{ChannelID: ch, Count: counts[ch]})
	}
	return out, nil
}

// PendingBoardDropCount is how many drops wait to be told to sessionID.
func PendingBoardDropCount(ctx context.Context, db *sql.DB, sessionID string) (int, error) {
	var n int
	if err := readHandle(db).QueryRowContext(ctx, `SELECT COUNT(*) FROM board_drops WHERE session_id = ? AND told_at IS NULL`,
		sessionID).Scan(&n); err != nil {
		return 0, fmt.Errorf("store.PendingBoardDropCount: %w", err)
	}
	return n, nil
}

// BoardDropsOf returns, per message id among ids, the sessions its post was
// dropped for.
func BoardDropsOf(ctx context.Context, db *sql.DB, ids []string) (map[string][]string, error) {
	const op = "store.BoardDropsOf"
	out := map[string][]string{}
	set, ok, err := idSet(ids)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	if !ok {
		return out, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT message_id, session_id FROM board_drops
		WHERE message_id IN (SELECT value FROM json_each(?)) ORDER BY message_id, session_id`, set)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var msg, sess string
		if err := rows.Scan(&msg, &sess); err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		out[msg] = append(out[msg], sess)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}
