package store

// A phone's approver key as an approver credential (migration 082;
// plan:phone-app). It is the third kind in approver_credentials, and unlike
// a passkey or a Touch ID key it takes no enrollment code and has no
// enrollment of its own: the row is written in the transaction that makes
// its phone active (ActivatePhone, the terminal step) and deleted in the one
// that revokes the phone (endPhoneAccessTx). So a credential of this kind
// exists exactly while its phone is paired.
//
// It is not among ApproverKinds, and ApproverCredentials and CountApprovers
// leave it out: a surface that asks what can approve, sign in to the console
// or unlock a project counts passkeys and Touch ID keys. What a phone's key
// may sign is decided where its proof is verified, from this row and the
// phone's session together.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/core"
)

const (
	// ApproverPhone is a paired phone's approver key: a hardware-bound P-256
	// key that signs with a biometric per use.
	ApproverPhone = "phone"
	// AddedByTerminal is approver_credentials.added_by for a phone's key: the
	// terminal step that paired the phone enrolled it.
	AddedByTerminal = "terminal"
	// approverAlgES256 is the COSE algorithm of a P-256 key (ES256), as a
	// Touch ID key's row records it.
	approverAlgES256 = -7
)

// ErrApproverOfPhone is a removal of a phone's approver key by itself: the
// key ends with its phone, so the phone is what the owner revokes.
var ErrApproverOfPhone = errors.New("that credential is a phone's key: revoke the phone, and its key goes with it")

// ErrKeyOfAPhone is an enrollment, as a passkey or a Touch ID key, of a key a
// waiting or paired phone holds, in either of its roles. Enrolled, a phone's
// approver key would sign from another place than its phone's session, past
// what a phone may sign, and would outlive the phone's revocation.
var ErrKeyOfAPhone = errors.New("that key is a phone's: a phone's key is enrolled by pairing the phone, and by nothing else")

// carriesPoint reports whether publicKey, a credential's key as its row holds
// it, is the P-256 key point (0x04, X, Y): the point itself (a Touch ID
// key's row, a phone's), bytes that hold it whole (a SubjectPublicKeyInfo
// ends in it), or a COSE EC2 key (a passkey's row) whose x and y are its
// coordinates, each a 32-byte string there.
func carriesPoint(publicKey, point []byte) bool {
	if len(point) != phoneKeyLen || point[0] != 0x04 {
		return false
	}
	if bytes.Contains(publicKey, point) {
		return true
	}
	x := append([]byte{0x58, 0x20}, point[1:33]...)
	y := append([]byte{0x58, 0x20}, point[33:]...)
	return bytes.Contains(publicKey, x) && bytes.Contains(publicKey, y)
}

// transportPoint is the key point a phone's transport key, a DER
// SubjectPublicKeyInfo of a P-256 key, ends in; nil when spki is too short
// to hold one.
func transportPoint(spki []byte) []byte {
	if len(spki) < phoneKeyLen || spki[len(spki)-phoneKeyLen] != 0x04 {
		return nil
	}
	return spki[len(spki)-phoneKeyLen:]
}

// phonePointsTx lists, inside tx, every key point a phone holds now: both
// keys of each phone that waits or is paired, and the key of every approver
// credential of kind phone.
func phonePointsTx(ctx context.Context, tx *sql.Tx) ([][]byte, error) {
	rows, err := tx.QueryContext(ctx, `SELECT public_key, approver_key FROM devices WHERE kind = ?1 AND status IN (?2, ?3)
		UNION ALL SELECT NULL, public_key FROM approver_credentials WHERE kind = ?4`,
		DevicePhoneKind, DevicePending, DeviceActive, ApproverPhone)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out [][]byte
	for rows.Next() {
		var spki, point []byte
		if err := rows.Scan(&spki, &point); err != nil {
			return nil, err
		}
		if t := transportPoint(spki); t != nil {
			out = append(out, t)
		}
		if len(point) == phoneKeyLen {
			out = append(out, point)
		}
	}
	return out, rows.Err()
}

// keyOfAPhoneTx reports, inside tx, whether publicKey, a key about to be
// enrolled as a passkey or a Touch ID key, is one a phone holds
// (phonePointsTx, carriesPoint).
func keyOfAPhoneTx(ctx context.Context, tx *sql.Tx, publicKey []byte) (bool, error) {
	points, err := phonePointsTx(ctx, tx)
	if err != nil {
		return false, err
	}
	for _, point := range points {
		if carriesPoint(publicKey, point) {
			return true, nil
		}
	}
	return false, nil
}

// enrolledPointTx reports, inside tx, whether one of points, a phone's keys,
// is the key of a credential already enrolled, of any kind.
func enrolledPointTx(ctx context.Context, tx *sql.Tx, points ...[]byte) (bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT public_key FROM approver_credentials`)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var enrolled []byte
		if err := rows.Scan(&enrolled); err != nil {
			return false, err
		}
		for _, point := range points {
			if carriesPoint(enrolled, point) {
				return true, nil
			}
		}
	}
	return false, rows.Err()
}

// insertPhoneApproverTx enrolls, inside tx, the approver key of the phone p
// as an approver credential of kind phone, named as the phone is. The caller
// made the phone active in the same transaction. The credential id is the
// SHA-256 of the key, as a Touch ID key's is.
func insertPhoneApproverTx(ctx context.Context, tx *sql.Tx, p Phone, now time.Time) (ApproverCredential, error) {
	if p.Kind != DevicePhoneKind || p.ID == "" {
		return ApproverCredential{}, fmt.Errorf("%w: only a phone's key is enrolled this way", ErrInvalidApprover)
	}
	if len(p.ApproverKey) != phoneKeyLen || p.ApproverKey[0] != 0x04 {
		return ApproverCredential{}, fmt.Errorf("%w: a phone's key is an uncompressed P-256 point (%d bytes)", ErrInvalidApprover, phoneKeyLen)
	}
	id, err := core.NewID()
	if err != nil {
		return ApproverCredential{}, err
	}
	keyID := sha256.Sum256(p.ApproverKey)
	// Neither of the phone's keys may be an enrolled credential's, of any
	// kind (a Touch ID key or a passkey enrolled since the phone asked), and
	// the phone has no credential yet.
	var dup int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM approver_credentials WHERE device_id = ?`, p.ID).Scan(&dup); err != nil {
		return ApproverCredential{}, err
	}
	enrolled, err := enrolledPointTx(ctx, tx, p.ApproverKey, transportPoint(p.PublicKey))
	if err != nil {
		return ApproverCredential{}, err
	}
	if dup > 0 || enrolled {
		return ApproverCredential{}, ErrApproverExists
	}
	cred := ApproverCredential{ID: id, Kind: ApproverPhone, CredentialID: keyID[:], PublicKey: p.ApproverKey, Alg: approverAlgES256,
		Name: p.Name, AddedAt: now, AddedBy: AddedByTerminal, DeviceID: p.ID}
	if _, err := tx.ExecContext(ctx, `INSERT INTO approver_credentials (id, kind, credential_id, public_key, alg, name, added_at,
		added_by, device_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		cred.ID, cred.Kind, cred.CredentialID, cred.PublicKey, cred.Alg, cred.Name, core.FormatTime(now), cred.AddedBy, cred.DeviceID); err != nil {
		return ApproverCredential{}, err
	}
	return cred, nil
}

// PhoneApprover returns the approver credential of the phone deviceID,
// ErrApproverNotFound when it has none: a phone that waits, or one that was
// revoked. The proof of a phone's signature reads it, and checks that the
// phone is active as well.
func PhoneApprover(ctx context.Context, db *sql.DB, deviceID string) (ApproverCredential, error) {
	const op = "store.PhoneApprover"
	if deviceID == "" {
		return ApproverCredential{}, fmt.Errorf("%s: %w", op, ErrApproverNotFound)
	}
	c, err := scanApprover(db.QueryRowContext(ctx, `SELECT `+approverCols+` FROM approver_credentials
		WHERE kind = ? AND device_id = ?`, ApproverPhone, deviceID))
	if errors.Is(err, sql.ErrNoRows) {
		return ApproverCredential{}, fmt.Errorf("%s: %w: no key of phone %q", op, ErrApproverNotFound, deviceID)
	}
	if err != nil {
		return ApproverCredential{}, fmt.Errorf("%s: %w", op, err)
	}
	return c, nil
}

// PhoneApprovers returns every phone's approver credential, oldest first:
// the rows ApproverCredentials leaves out.
func PhoneApprovers(ctx context.Context, db *sql.DB) ([]ApproverCredential, error) {
	const op = "store.PhoneApprovers"
	rows, err := db.QueryContext(ctx, `SELECT `+approverCols+` FROM approver_credentials WHERE kind = ? ORDER BY added_at, id`,
		ApproverPhone)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	var out []ApproverCredential
	for rows.Next() {
		c, err := scanApprover(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}
