package store

// The owner's view of the message board (plan family-fences-board-warrants,
// MB5): the console's reads of every message and channel. The owner posts
// nothing in this version and writes nothing here: the board is the agents'
// channel, and a status that asks for the owner (needs_owner) is read where
// it was posted, beside the gate on its task that the owner acts on.
//
// Every read here takes the handle it is given: the console passes the
// request's (a store.OpenView under peer_auth), so a message whose sender or
// recipient works in a project locked to the browser is absent from the read
// itself.

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/arctop/seamless/internal/core"
)

// BoardListQuery picks messages for the console's board view, newest first.
// Every filter is optional and they combine.
type BoardListQuery struct {
	// Sender is a sender session's id.
	Sender string
	// Account is a sender's principal: a restricted account's name, or
	// BoardOwnerAccountFilter for the owner's own account.
	Account string
	// Channel is a channel id: the posts to it. BoardDirectFilter picks the
	// direct messages (to one session) instead.
	Channel string
	// Pair, when both are set, picks the direct conversation between two
	// sessions: each one's messages to the other.
	Pair [2]string
	// Type is text, control or status.
	Type BoardMessageType
	// NeedsOwner keeps only the statuses that ask for the owner.
	NeedsOwner bool
	// Before, when non-zero, starts the window below that seq (the next page).
	Before int64
	// Limit is the window's size, clamped to 1..BoardReadMax.
	Limit int
}

const (
	// BoardOwnerAccountFilter is BoardListQuery.Account for the owner's own
	// account (sender_account '').
	BoardOwnerAccountFilter = "owner"
	// BoardDirectFilter is BoardListQuery.Channel for the direct messages.
	BoardDirectFilter = "direct"
)

// ListBoardMessages returns a window of the board, newest first, and whether
// older messages lie past it.
func ListBoardMessages(ctx context.Context, db *sql.DB, q BoardListQuery) ([]BoardMessage, bool, error) {
	const op = "store.ListBoardMessages"
	var where []string
	var args []any
	if q.Sender != "" {
		where, args = append(where, `m.sender_session = ?`), append(args, q.Sender)
	}
	switch q.Account {
	case "":
	case BoardOwnerAccountFilter:
		where = append(where, `m.sender_account = ''`)
	default:
		where, args = append(where, `m.sender_account = ?`), append(args, q.Account)
	}
	switch q.Channel {
	case "":
	case BoardDirectFilter:
		where = append(where, `m.to_kind = 'session'`)
	default:
		where, args = append(where, `m.to_kind = 'channel' AND m.to_channel = ?`), append(args, q.Channel)
	}
	if q.Pair[0] != "" && q.Pair[1] != "" {
		where = append(where, `m.to_kind = 'session' AND ((m.sender_session = ? AND m.to_session = ?) OR (m.sender_session = ? AND m.to_session = ?))`)
		args = append(args, q.Pair[0], q.Pair[1], q.Pair[1], q.Pair[0])
	}
	if q.Type != "" {
		where, args = append(where, `m.type = ?`), append(args, string(q.Type))
	}
	if q.NeedsOwner {
		where = append(where, `m.needs_owner = 1`)
	}
	if q.Before > 0 {
		where, args = append(where, `m.seq < ?`), append(args, q.Before)
	}
	cond := ""
	if len(where) > 0 {
		cond = " WHERE " + strings.Join(where, " AND ")
	}
	limit := boardReadLimit(q.Limit)
	rows, err := db.QueryContext(ctx, `SELECT `+boardMessageCols+` FROM board_messages m`+cond+
		` ORDER BY m.seq DESC LIMIT ?`, append(args, limit+1)...)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", op, err)
	}
	msgs, err := scanBoardMessages(rows)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", op, err)
	}
	more := len(msgs) > limit
	if more {
		msgs = msgs[:limit]
	}
	return msgs, more, nil
}

// BoardChannelTally is one channel as the console lists it: the channel, its
// current members, and how many messages it holds.
type BoardChannelTally struct {
	BoardChannel
	MemberIDs []string
	Messages  int
}

// BoardChannelTallies returns every channel, open or closed, by home and name,
// with its current members (in the order they joined) and its message count.
func BoardChannelTallies(ctx context.Context, db *sql.DB) ([]BoardChannelTally, error) {
	const op = "store.BoardChannelTallies"
	rows, err := db.QueryContext(ctx, `SELECT `+boardChannelCols+`,
		(SELECT COUNT(*) FROM board_messages bm WHERE bm.to_kind = 'channel' AND bm.to_channel = c.id)
		FROM board_channels c ORDER BY c.home_project, c.name, c.id`)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	out, err := boardScanTallies(rows)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	for i := range out {
		members, err := BoardChannelMembers(ctx, db, out[i].ID)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		for _, m := range members {
			out[i].MemberIDs = append(out[i].MemberIDs, m.SessionID)
		}
	}
	return out, nil
}

// boardScanTallies reads BoardChannelTallies' rows, members aside, and
// closes them.
func boardScanTallies(rows *sql.Rows) ([]BoardChannelTally, error) {
	defer func() { _ = rows.Close() }()
	var out []BoardChannelTally
	for rows.Next() {
		var t BoardChannelTally
		var created string
		var closed sql.NullString
		if err := rows.Scan(&t.ID, &t.Name, &t.HomeProject, &t.CreatedSession, &t.CreatedAccount, &created, &closed,
			&t.Members, &t.Messages); err != nil {
			return nil, err
		}
		var err error
		if t.CreatedAt, err = core.ParseTime(created); err != nil {
			return nil, fmt.Errorf("created_at: %w", err)
		}
		if closed.Valid {
			at, err := core.ParseTime(closed.String)
			if err != nil {
				return nil, fmt.Errorf("closed_at: %w", err)
			}
			t.ClosedAt = &at
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// BoardSenderTally is one sender session as the console's filter lists it.
type BoardSenderTally struct {
	Session string
	Account string
	Posts   int
}

// BoardSenderTallies returns every session that posted, with its principal
// and how many messages it posted, most first.
func BoardSenderTallies(ctx context.Context, db *sql.DB) ([]BoardSenderTally, error) {
	const op = "store.BoardSenderTallies"
	rows, err := db.QueryContext(ctx, `SELECT sender_session, MAX(sender_account), COUNT(*) FROM board_messages
		GROUP BY sender_session ORDER BY COUNT(*) DESC, sender_session`)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	var out []BoardSenderTally
	for rows.Next() {
		var t BoardSenderTally
		if err := rows.Scan(&t.Session, &t.Account, &t.Posts); err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}
