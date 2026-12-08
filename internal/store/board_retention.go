package store

// The message board's retention (board.retention, plan
// family-fences-board-warrants, MB5). By default the board keeps every
// message. With a retention set, the gardener's upkeep deletes the messages
// older than it, through the one path the table's delete trigger lets through
// (migration 068): this pass writes its cutoff into board_retention, deletes,
// and removes the row before it commits, so no other connection ever sees one
// and every other delete is still refused.

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// boardPrunable selects the messages the retention pass may delete (bound
// with the cutoff): older than it, and waiting for nobody -- not for a live
// recipient session past its cursor, not for a current channel member past
// its cursor (a post its full queue dropped waits for it no more), and not,
// for a status that asks for the owner, past the owner's read mark.
const boardPrunable = `m.created_at < ?
	AND NOT (m.to_kind = 'session' AND EXISTS (SELECT 1 FROM sessions s WHERE s.id = m.to_session AND s.status = 'active')
		AND m.seq > COALESCE((SELECT c.last_seq FROM board_cursors c WHERE c.session_id = m.to_session AND c.channel_id = ''), 0))
	AND NOT (m.to_kind = 'channel' AND EXISTS (SELECT 1 FROM board_members b
		WHERE b.channel_id = m.to_channel AND b.left_at IS NULL AND b.session_id <> m.sender_session
		  AND m.seq > COALESCE((SELECT c.last_seq FROM board_cursors c WHERE c.session_id = b.session_id AND c.channel_id = m.to_channel), 0)
		  AND NOT EXISTS (SELECT 1 FROM board_drops d WHERE d.message_id = m.id AND d.session_id = b.session_id)))
	AND NOT (m.needs_owner = 1
		AND m.seq > COALESCE((SELECT c.last_seq FROM board_cursors c WHERE c.session_id = '' AND c.channel_id = ''), 0))`

// PruneBoardMessages deletes the messages posted before cutoff that wait for
// nobody, with their drop records, in one transaction, and returns how many
// messages it deleted. A zero cutoff deletes nothing.
func PruneBoardMessages(ctx context.Context, db *sql.DB, cutoff time.Time) (int, error) {
	const op = "store.PruneBoardMessages"
	if cutoff.IsZero() {
		return 0, nil
	}
	at := core.FormatTime(cutoff)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO board_retention (id, cutoff) VALUES (1, ?)`, at); err != nil {
		return 0, fmt.Errorf("%s: cutoff: %w", op, err)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM board_messages WHERE id IN (SELECT m.id FROM board_messages m WHERE `+
		boardPrunable+`)`, at)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("%s: rows affected: %w", op, err)
	}
	if n > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM board_drops
			WHERE NOT EXISTS (SELECT 1 FROM board_messages m WHERE m.id = board_drops.message_id)`); err != nil {
			return 0, fmt.Errorf("%s: drop records: %w", op, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM board_retention`); err != nil {
		return 0, fmt.Errorf("%s: cutoff: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("%s: commit: %w", op, err)
	}
	return int(n), nil
}
