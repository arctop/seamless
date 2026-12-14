package store

// A session's end on the message board (plan family-fences-board-warrants,
// MB4). A session that ends -- its session_end, its client's SessionEnd hook,
// or the idle reaper -- can no longer be posted to (the board reaches only a
// live session), and what still waited for it is not handed out if it comes
// back: its channel memberships end, and the messages addressed to it expire.
// The board conversations it is one of end with it (session_ended), and the
// requests it filed that still wait lapse: their events are recorded by the
// next SettleBoardConversations, which every end path calls.

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// EndBoardSession closes sessionID's place on the board as it ends: each
// channel membership it holds ends (left_at), and its inbox cursor moves past
// the newest message addressed to it, so the messages that waited for it
// expire unread. A channel's waiting messages expire with the membership: only
// a member is handed them, and a session that joins again starts at the
// channel's newest message. It returns how many messages expired and how many
// channels it left, in one transaction. A session with no place on the board
// -- every session while the feature is off -- writes nothing.
func EndBoardSession(ctx context.Context, db *sql.DB, sessionID string, now time.Time) (expired, left int, err error) {
	const op = "store.EndBoardSession"
	if sessionID == "" {
		return 0, 0, nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+boardWaitingSQL+`)`,
		boardWaitingArgs(sessionID)...).Scan(&expired); err != nil {
		return 0, 0, fmt.Errorf("%s: %w", op, err)
	}
	at := core.FormatTime(now)
	if expired > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO board_cursors (session_id, channel_id, last_seq, updated_at)
			VALUES (?, '', (SELECT COALESCE(MAX(seq), 0) FROM board_messages WHERE to_kind = 'session' AND to_session = ?), ?)
			ON CONFLICT (session_id, channel_id) DO UPDATE SET last_seq = MAX(board_cursors.last_seq, excluded.last_seq),
				updated_at = excluded.updated_at`, sessionID, sessionID, at); err != nil {
			return 0, 0, fmt.Errorf("%s: cursor: %w", op, err)
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE board_members SET left_at = ? WHERE session_id = ? AND left_at IS NULL`,
		at, sessionID)
	if err != nil {
		return 0, 0, fmt.Errorf("%s: memberships: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, 0, fmt.Errorf("%s: rows affected: %w", op, err)
	}
	if err := endBoardConversationsTx(ctx, tx, sessionID, now); err != nil {
		return 0, 0, fmt.Errorf("%s: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, fmt.Errorf("%s: commit: %w", op, err)
	}
	return expired, int(n), nil
}
