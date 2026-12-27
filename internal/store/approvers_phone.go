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
	var dup int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM approver_credentials WHERE public_key = ? OR device_id = ?`,
		p.ApproverKey, p.ID).Scan(&dup); err != nil {
		return ApproverCredential{}, err
	}
	if dup > 0 {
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
