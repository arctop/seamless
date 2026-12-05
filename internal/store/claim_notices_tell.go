package store

// Tells (the tell optional feature): one session's pointer to a note another
// session left for it, carried to the recipient once, on its next prompt or
// Seamless tool call, by the claim notices' delivery. A tell is a claim_notices
// row (claim_notices.go's table: kind note, reason message, the note's id, the
// sender as new_holder, the time it was sent as lost_at); it needs no table or
// migration of its own. The surface judges who may tell whom about which note
// (session_tell); the store keeps the one rule a row count decides: how many a
// session may have waiting.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// TellCap is how many tells one session may have waiting, not yet delivered,
// so no sender can bury a session's next prompt under messages.
const TellCap = 20

// ErrTellCap is RecordTell's refusal of a tell to a session that already has
// TellCap tells waiting.
var ErrTellCap = errors.New("store: too many tells waiting")

// Tell is one tell as RecordTell records it.
type Tell struct {
	// To is the recipient session's id; From the sender's, "" when the tell
	// came from no session (the owner's terminal).
	To, From string
	// NoteID is the note the message is in, and Project the note's project
	// ("" the global scope).
	NoteID, Project string
	// At is when the tell was sent.
	At time.Time
}

// RecordTell records t for DeliverClaimNotices to carry to t.To once, and
// answers the notice as recorded. Counting the tells t.To has waiting and the
// insert are one statement, so the cap holds against concurrent senders: with
// TellCap waiting, the tell is refused (ErrTellCap) and nothing is written. A
// tell with no recipient, note or time is refused as an invalid notice
// (ErrInvalidClaimNotice).
func RecordTell(ctx context.Context, db *sql.DB, t Tell) (ClaimNotice, error) {
	const op = "store.RecordTell"
	n := ClaimNotice{SessionID: t.To, Kind: ClaimResourceNote, ResourceID: t.NoteID, Project: t.Project,
		NewHolder: t.From, Reason: ClaimTellMessage, LostAt: t.At.UTC()}
	if err := n.prepare(); err != nil {
		return ClaimNotice{}, fmt.Errorf("%s: %w", op, err)
	}
	args := append(n.insertArgs(), n.SessionID, ClaimTellMessage, TellCap)
	res, err := db.ExecContext(ctx, `INSERT INTO claim_notices (`+claimNoticeInsertCols+`)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
		 WHERE (SELECT COUNT(*) FROM claim_notices
		         WHERE session_id = ? AND delivered_at IS NULL AND reason = ?) < ?`, args...)
	if err != nil {
		return ClaimNotice{}, fmt.Errorf("%s: %w", op, err)
	}
	inserted, err := res.RowsAffected()
	if err != nil {
		return ClaimNotice{}, fmt.Errorf("%s: %w", op, err)
	}
	if inserted == 0 {
		return ClaimNotice{}, fmt.Errorf("%s: %w: %d", op, ErrTellCap, TellCap)
	}
	return n, nil
}
