package store

// A paired phone's console unlocks (plan:phone-app, step A12; the phones
// feature). A phone opens a locked project as a browser does, with a row of
// console_unlocks, and for itself alone:
//
//   - Its token_hash is HashPhoneUnlock of its device id and the hash of its
//     transport key, under a prefix no browser's hash uses. So no cookie and
//     no browser key hashes to a phone's row, no phone to a browser's, and a
//     phone paired again (another id, another key) names none of the rows
//     the phone before it held.
//   - Its claim_hash is PhoneUnlockMark of the device id, from begin to end:
//     the mark that tells a phone's row from a browser's passkey ceremony,
//     both of which carry a challenge. The caps count the kinds apart by it
//     (pendingPhone, pendingPasskey), so a phone looping on begin never
//     displaces a browser's ceremony, nor a browser a phone's.
//   - The phone begins its own unlock (BeginPhoneUnlock), and it goes live
//     once the phone's approver key signed the row's challenge
//     (PendingConsoleUnlock, then GrantConsoleUnlock, as a passkey's does).
//   - It ends at its time, when the phone or the owner locks it again
//     (EndPhoneUnlocks, EndConsoleUnlock), with every other unlock at a reset,
//     with its project's lock, and with its phone, in the transaction that
//     revokes the phone (endPhoneUnlocksTx).
//
// It is never a lease, as no console unlock is: nothing here is read by the
// access layer.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// phoneUnlockTag is the domain prefix of a phone's token hash. It is the tag
// of the message the phone signs for an unlock (phonemsg.TagUnlock; the store
// does not import that package, and a test holds the two equal).
const phoneUnlockTag = "seamless phone unlock v1"

// maxPendingPhoneUnlocks caps the unlocks one phone has waiting for its
// signature: a begin past it displaces that phone's oldest. All phones
// together hold at most maxPendingConsoleUnlocks, a cap of their own.
const maxPendingPhoneUnlocks = 4

// pendingPhone is a phone's unlock waiting for its signature: it carries a
// challenge, as a passkey ceremony does, and the mark of its phone.
const pendingPhone pendingKind = `challenge IS NOT NULL AND claim_hash != ''`

// HashPhoneUnlock is the token_hash of a paired phone's console unlocks: hex
// SHA-256 of "seamless phone unlock v1", a zero byte, the phone's device id,
// a zero byte, and the hex SHA-256 of its transport key's DER
// SubjectPublicKeyInfo. It is "" unless deviceID is a device id and keyHash
// such a hash, and "" names no row. A browser's hash (HashBrowserUnlock) is
// taken under another prefix, so the two are never the same value.
func HashPhoneUnlock(deviceID, keyHash string) string {
	if !phoneUnlockID(deviceID) || !lowerHex64(keyHash) {
		return ""
	}
	sum := sha256.Sum256([]byte(phoneUnlockTag + "\x00" + deviceID + "\x00" + keyHash))
	return hex.EncodeToString(sum[:])
}

// PhoneUnlockMark is the claim_hash of a phone's unlock rows: hex SHA-256 of
// the device id under a prefix of its own. It marks a row as that phone's
// and opens nothing: a row is read by its token hash alone.
func PhoneUnlockMark(deviceID string) string {
	if !phoneUnlockID(deviceID) {
		return ""
	}
	sum := sha256.Sum256([]byte("seamless phone unlock holder v1\x00" + deviceID))
	return hex.EncodeToString(sum[:])
}

// phoneUnlockID reports whether id can be a device id inside a hash: not
// empty, and of printable ASCII without a space, so no zero byte moves the
// boundary between the hash's parts.
func phoneUnlockID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] <= 0x20 || id[i] > 0x7e {
			return false
		}
	}
	return true
}

// lowerHex64 reports whether s is 64 lowercase hex digits, the one form a
// key's hash is written in.
func lowerHex64(s string) bool {
	if len(s) != 2*sha256.Size {
		return false
	}
	return strings.Trim(s, "0123456789abcdef") == ""
}

// makeRoomForPhoneUnlock is makeRoomForUnlock for a phone's begin: it purges
// the pending unlocks past their deadline, then drops the phone's oldest
// pending unlock when the phone holds maxPendingPhoneUnlocks, else, when all
// phones together hold maxPendingConsoleUnlocks, the oldest of the phone
// holding the most. Only phones' rows are counted and only phones' rows go.
func makeRoomForPhoneUnlock(ctx context.Context, tx *sql.Tx, tokenHash string, now time.Time) error {
	return makeRoomBy(ctx, tx, pendingPhone, "token_hash", tokenHash, maxPendingPhoneUnlocks, now)
}

// BeginPhoneUnlock records an unlock of project begun by the paired phone
// deviceID, whose transport key hashes to keyHash: pending for ttl under the
// phone's token hash (HashPhoneUnlock), carrying a fresh challenge
// (ConsoleUnlockChallenge over the row's id, the project, that token hash and
// a nonce), live for lease once granted. The caller has checked that project
// is locked and that the phone is paired.
func BeginPhoneUnlock(ctx context.Context, db *sql.DB, project, deviceID, keyHash string, lease, ttl time.Duration, now time.Time) (ConsoleUnlock, error) {
	const op = "store.BeginPhoneUnlock"
	if err := validConsoleUnlock(project, lease, ttl); err != nil {
		return ConsoleUnlock{}, fmt.Errorf("%s: %w", op, err)
	}
	tokenHash, mark := HashPhoneUnlock(deviceID, keyHash), PhoneUnlockMark(deviceID)
	if tokenHash == "" || mark == "" {
		return ConsoleUnlock{}, fmt.Errorf("%s: %w: a phone's device id and the hash of its transport key are required", op, ErrInvalidConsoleUnlock)
	}
	id, err := core.NewID()
	if err != nil {
		return ConsoleUnlock{}, fmt.Errorf("%s: %w", op, err)
	}
	nonce := make([]byte, ConsoleTokenBytes)
	if _, err := rand.Read(nonce); err != nil {
		return ConsoleUnlock{}, fmt.Errorf("%s: nonce: %w", op, err)
	}
	now = now.UTC()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return ConsoleUnlock{}, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := makeRoomForPhoneUnlock(ctx, tx, tokenHash, now); err != nil {
		return ConsoleUnlock{}, fmt.Errorf("%s: %w", op, err)
	}
	challenge := ConsoleUnlockChallenge(id, project, tokenHash, nonce)
	if _, err := tx.ExecContext(ctx, `INSERT INTO console_unlocks (id, project_slug, status, token_hash, claim_hash, challenge,
		lease_seconds, created_at, pending_until) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, project, ConsoleUnlockPending, tokenHash, mark, challenge, int64(lease/time.Second),
		core.FormatTime(now), core.FormatTime(now.Add(ttl))); err != nil {
		return ConsoleUnlock{}, fmt.Errorf("%s: %w", op, err)
	}
	u, err := consoleUnlockByID(ctx, tx, id)
	if err != nil {
		return ConsoleUnlock{}, fmt.Errorf("%s: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return ConsoleUnlock{}, fmt.Errorf("%s: %w", op, err)
	}
	return u, nil
}

// EndPhoneUnlocks locks project again for the phone whose rows carry
// tokenHash, at now: its live unlock of project ends (ConsoleUnlockEndLocked)
// and its unlocks of project still waiting for a signature end with it,
// their challenges cleared. It returns how many live unlocks ended. A token
// hash that is none, or one that holds nothing of project, ends nothing.
func EndPhoneUnlocks(ctx context.Context, db *sql.DB, tokenHash, project string, now time.Time) (int64, error) {
	const op = "store.EndPhoneUnlocks"
	if !validTokenHash(tokenHash) {
		return 0, nil
	}
	at := core.FormatTime(now)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE console_unlocks SET status = ?, ended_at = ?, ended_reason = ?, challenge = NULL
		WHERE token_hash = ? AND project_slug = ? AND status = ? AND `+string(pendingPhone),
		ConsoleUnlockEnded, at, ConsoleUnlockEndLocked, tokenHash, project, ConsoleUnlockPending); err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	res, err := tx.ExecContext(ctx, `UPDATE console_unlocks SET status = ?, ended_at = ?, ended_reason = ?
		WHERE token_hash = ? AND project_slug = ? AND status = ? AND expires_at > ?`,
		ConsoleUnlockEnded, at, ConsoleUnlockEndLocked, tokenHash, project, ConsoleUnlockLive, at)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	return n, nil
}

// PendingPhoneUnlock returns unlock id while it waits for the signature of the
// phone deviceID, whose transport key hashes to keyHash, for project. Another
// phone's unlock, a browser's ceremony, another project's, one that went live
// or ended, and one past its deadline are all ErrConsoleUnlockNotFound.
func PendingPhoneUnlock(ctx context.Context, db *sql.DB, id, project, deviceID, keyHash string, now time.Time) (ConsoleUnlock, error) {
	const op = "store.PendingPhoneUnlock"
	tokenHash, mark := HashPhoneUnlock(deviceID, keyHash), PhoneUnlockMark(deviceID)
	if tokenHash == "" || mark == "" {
		return ConsoleUnlock{}, fmt.Errorf("%s: %w", op, ErrConsoleUnlockNotFound)
	}
	u, err := scanConsoleUnlock(db.QueryRowContext(ctx, `SELECT `+consoleUnlockCols+` FROM console_unlocks
		WHERE id = ? AND project_slug = ? AND token_hash = ? AND claim_hash = ? AND status = ? AND challenge IS NOT NULL AND pending_until > ?`,
		id, project, tokenHash, mark, ConsoleUnlockPending, core.FormatTime(now)))
	if errors.Is(err, sql.ErrNoRows) {
		return ConsoleUnlock{}, fmt.Errorf("%s: %w", op, ErrConsoleUnlockNotFound)
	}
	if err != nil {
		return ConsoleUnlock{}, fmt.Errorf("%s: %w", op, err)
	}
	return u, nil
}

// endPhoneUnlocksTx ends, inside tx at at, every console unlock of the phone
// id, live or still waiting for its signature: the rows that carry the
// phone's mark, and the rows under the token hash of the transport key its
// device row holds, should one ever lack the mark (the row a request of this
// phone is read by must not outlive the phone). The transaction that revokes
// a phone calls it (endPhoneAccessTx), so a phone is never recorded revoked
// with a locked project still open on it. It returns how many live unlocks
// ended.
func endPhoneUnlocksTx(ctx context.Context, tx *sql.Tx, id, at string) (int64, error) {
	mark := PhoneUnlockMark(id)
	if mark == "" {
		return 0, nil
	}
	whose, args := `claim_hash = ?`, []any{mark}
	var key []byte
	switch err := tx.QueryRowContext(ctx, `SELECT public_key FROM devices WHERE id = ? AND kind = ?`, id, DevicePhoneKind).Scan(&key); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return 0, fmt.Errorf("end the phone's unlocks: %w", err)
	case len(key) > 0:
		if token := HashPhoneUnlock(id, keyHashOf(key)); token != "" {
			whose, args = `(claim_hash = ? OR token_hash = ?)`, []any{mark, token}
		}
	}
	var live int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM console_unlocks WHERE `+whose+` AND status = ? AND expires_at > ?`,
		append(args, ConsoleUnlockLive, at)...).Scan(&live); err != nil {
		return 0, fmt.Errorf("end the phone's unlocks: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE console_unlocks SET status = ?, ended_at = ?, ended_reason = ?, challenge = NULL
		WHERE `+whose+` AND status IN (?, ?)`,
		append([]any{ConsoleUnlockEnded, at, ConsoleUnlockEndDevice}, append(args, ConsoleUnlockLive, ConsoleUnlockPending)...)...); err != nil {
		return 0, fmt.Errorf("end the phone's unlocks: %w", err)
	}
	return live, nil
}

// PhoneUnlockHolder is a paired phone as a console unlock names it.
type PhoneUnlockHolder struct {
	DeviceID string
	Name     string
}

// PhoneUnlockHolders returns the active phones by the token hash of their
// console unlocks, for the page that lists every live unlock and says whose
// each is. A server with no phone has none.
func PhoneUnlockHolders(ctx context.Context, db *sql.DB) (map[string]PhoneUnlockHolder, error) {
	const op = "store.PhoneUnlockHolders"
	rows, err := db.QueryContext(ctx, `SELECT id, name, public_key FROM devices WHERE kind = ? AND status = ?`,
		DevicePhoneKind, DeviceActive)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]PhoneUnlockHolder{}
	for rows.Next() {
		var (
			h   PhoneUnlockHolder
			key []byte
		)
		if err := rows.Scan(&h.DeviceID, &h.Name, &key); err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		if token := HashPhoneUnlock(h.DeviceID, keyHashOf(key)); token != "" && len(key) > 0 {
			out[token] = h
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}
