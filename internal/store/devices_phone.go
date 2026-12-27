package store

// Paired phones (migration 082; plan:phone-app; the phones feature). A phone
// is the third device kind, and the only one that begins its own pairing:
//
//   - It posts two public keys, a transport key and an approver key, each
//     with a signature that covers both (internal/devices verifies them), and
//     is recorded as waiting (BeginPhonePairing). The answer carries a short
//     code that only names the row. Anyone who reaches the listener can post
//     one, so the phones waiting at once are capped by the address each came
//     from, and a new one never waits for room: it displaces (the rule a
//     passkey enrollment follows, peerSourceDisplaced).
//   - A waiting phone holds no name (the name index leaves it out), so it can
//     neither block a computer's pairing under that name nor tell its sender
//     that a name is taken.
//   - One step makes it active: ActivatePhone, which `seamlessd devices
//     phone` runs after the owner compared the name and both fingerprints.
//     In one transaction it takes the name, makes the device active and
//     enrolls the approver key as an approver credential of kind phone.
//     Nothing else activates a phone: ApproveDevice refuses the kind.
//   - Revoking it removes that credential and ends what the key approved, in
//     the revocation's own transaction (RevokeDeviceEndingAccess).
//
// A phone's row is no credential anywhere a computer's is: DeviceByKey and
// DeviceBySecret never return one, and ListDevices lists computers only
// (ListPhones lists these).

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// DevicePhoneKind is a paired phone: two hardware keys, no bearer key and no
// client certificate. It is not among DeviceKinds: no one-time code pairs
// one.
const DevicePhoneKind = "phone"

// DeviceApprovedTerminal is approved_by for a phone: the terminal step, run
// as the daemon's account under peer_auth, is the one thing that approves
// one.
const DeviceApprovedTerminal = "terminal"

// What a phone says of where its keys live.
const (
	PhoneSecurityStrongBox = "strongbox"
	PhoneSecurityTEE       = "tee"
)

const (
	// maxPendingPhones and maxPendingPhonesFrom cap the phones waiting at
	// once: in all (loopback aside) and from one address.
	maxPendingPhones     = 32
	maxPendingPhonesFrom = 4
	// MaxPhoneAppIDLen and MaxPhoneAppVersionLen bound what the app reports
	// of itself.
	MaxPhoneAppIDLen      = 128
	MaxPhoneAppVersionLen = 64
	// phoneKeyLen is a raw uncompressed P-256 point.
	phoneKeyLen = 65
)

var (
	// ErrPhoneCode is a code that names no phone still waiting: mistyped,
	// already approved, denied, past its deadline, or displaced by newer
	// pairings. One error for all, as ErrPairingCode is.
	ErrPhoneCode = errors.New("no phone is waiting for that code")
	// ErrPhoneChanged is an activation whose waiting phone is not the one the
	// owner was shown: the code names another row now.
	ErrPhoneChanged = errors.New("the phone waiting for that code is not the one that was shown")
	// ErrNotPhone is a phone asked for by an id that names a computer.
	ErrNotPhone = errors.New("that device is not a phone")
)

// PhoneNameTakenError is an activation refused because another device holds
// the phone's name. Nothing changed: the phone still waits. It wraps
// ErrDeviceNameTaken.
type PhoneNameTakenError struct {
	// Holder is the device that has the name.
	Holder Device
}

func (e *PhoneNameTakenError) Error() string {
	return fmt.Sprintf("%s: %s %s (%s) has the name", ErrDeviceNameTaken, e.Holder.Kind, e.Holder.Name, e.Holder.ID)
}

func (e *PhoneNameTakenError) Unwrap() error { return ErrDeviceNameTaken }

// Phone is one row of devices of kind phone. The embedded Device holds the
// transport key (PublicKey, DER SubjectPublicKeyInfo) and its fingerprint.
type Phone struct {
	Device
	// ApproverKey is the approver key, a raw uncompressed P-256 point.
	ApproverKey []byte `json:"-"`
	// ApproverFingerprint is that key's fingerprint, as the phone shows it
	// (ApproverKeyFingerprint over the point).
	ApproverFingerprint string `json:"approver_fingerprint"`
	// RemoteAddr is the address its pairing request came from.
	RemoteAddr string `json:"remote_addr,omitempty"`
	// AppID, AppVersion and AppSecurity are what the app said of itself.
	// Nothing is decided by them.
	AppID       string `json:"app,omitempty"`
	AppVersion  string `json:"version,omitempty"`
	AppSecurity string `json:"security,omitempty"`
}

// NewPhone is what a phone's pairing request records. The caller has
// verified both signatures and that both keys are P-256 keys in their one
// encoding.
type NewPhone struct {
	Name string
	// TransportKey is the transport key as a DER SubjectPublicKeyInfo, and
	// TransportPoint the same key as a raw point.
	TransportKey   []byte
	TransportPoint []byte
	// ApproverKey is the approver key as a raw point, and ApproverSPKI the
	// same key as a DER SubjectPublicKeyInfo.
	ApproverKey  []byte
	ApproverSPKI []byte
	// From is the address the request came from.
	From string
	// AppID, AppVersion and AppSecurity are the app's own report.
	AppID       string
	AppVersion  string
	AppSecurity string
}

func keyHashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// reportedWord reports whether s is at most limit bytes of what an
// application id or a version is written with: letters, digits, '.', '_',
// '-' and '+'. No space and no other mark: the Devices page and the terminal
// step print it inside a sentence of their own, and whoever asked to pair
// wrote it, before anybody paired them.
func reportedWord(s string, limit int) bool {
	if len(s) > limit {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '.' && c != '_' && c != '-' && c != '+' {
			return false
		}
	}
	return true
}

func (p NewPhone) validate() error {
	if err := ValidDeviceName(p.Name); err != nil {
		return err
	}
	if len(p.TransportKey) == 0 || len(p.ApproverSPKI) == 0 {
		return fmt.Errorf("%w: a phone pairs with both keys", ErrInvalidDevice)
	}
	for _, point := range [][]byte{p.TransportPoint, p.ApproverKey} {
		if len(point) != phoneKeyLen || point[0] != 0x04 {
			return fmt.Errorf("%w: a phone's key is an uncompressed P-256 point (%d bytes)", ErrInvalidDevice, phoneKeyLen)
		}
	}
	if string(p.TransportPoint) == string(p.ApproverKey) {
		return fmt.Errorf("%w: a phone's two keys differ", ErrInvalidDevice)
	}
	if !reportedWord(p.AppID, MaxPhoneAppIDLen) || !reportedWord(p.AppVersion, MaxPhoneAppVersionLen) {
		return fmt.Errorf("%w: the app's id and version are letters, digits, '.', '_', '-' and '+', at most %d and %d of them",
			ErrInvalidDevice, MaxPhoneAppIDLen, MaxPhoneAppVersionLen)
	}
	if p.AppSecurity != PhoneSecurityStrongBox && p.AppSecurity != PhoneSecurityTEE {
		return fmt.Errorf("%w: security is %s or %s", ErrInvalidDevice, PhoneSecurityStrongBox, PhoneSecurityTEE)
	}
	return nil
}

// phoneCodeHash is what code_hash stores of a phone's code: hex SHA-256 of
// its canonical form under a prefix no other code uses.
func phoneCodeHash(code string) string {
	sum := sha256.Sum256([]byte("seamless phone pairing code v1\x00" + NormalizeEnrollCode(code)))
	return hex.EncodeToString(sum[:])
}

// phoneSecretHash fills a phone's secret_hash, which the column and its
// index need: a hash under a prefix no pairing secret is hashed with, so no
// secret asks after a phone (DeviceBySecret refuses the kind as well).
func phoneSecretHash(id string) string {
	sum := sha256.Sum256([]byte("seamless phone has no pairing secret v1\x00" + id))
	return hex.EncodeToString(sum[:])
}

// newPhoneCode draws a phone's code, printed XXXX-XXXX. A variable so a test
// can force the re-roll.
var newPhoneCode = func() (string, error) {
	raw := make([]byte, unlockCodeLen)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	b := make([]byte, unlockCodeLen)
	for i, v := range raw {
		// 256 is a multiple of the 32 symbols, so every symbol is as likely.
		b[i] = enrollCodeSymbols[int(v)%len(enrollCodeSymbols)]
	}
	return FormatUnlockCode(string(b)), nil
}

const phoneCols = deviceCols + `, approver_key, remote_addr, app_id, app_version, app_security`

func scanPhone(row interface{ Scan(...any) error }) (Phone, error) {
	var p Phone
	d, err := scanDeviceWith(row, &p.ApproverKey, &p.RemoteAddr, &p.AppID, &p.AppVersion, &p.AppSecurity)
	if err != nil {
		return Phone{}, err
	}
	p.Device = d
	if len(p.ApproverKey) > 0 {
		p.ApproverFingerprint = ApproverKeyFingerprint(p.ApproverKey)
	}
	return p, nil
}

func phoneWhere(ctx context.Context, q deviceQueryer, where string, args ...any) (Phone, error) {
	p, err := scanPhone(q.QueryRowContext(ctx, `SELECT `+phoneCols+` FROM devices WHERE kind = '`+DevicePhoneKind+`' AND `+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return Phone{}, ErrDeviceNotFound
	}
	return p, err
}

// purgePhones deletes, inside tx, the phones that waited past their deadline
// at at. A waiting phone was posted by anyone who reached the listener, so
// one that nobody approved leaves no row behind: the table never grows by
// what such a caller sends.
func purgePhones(ctx context.Context, tx *sql.Tx, at string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM devices WHERE kind = ? AND status = ? AND pending_until <= ?`,
		DevicePhoneKind, DevicePending, at)
	return err
}

// BeginPhonePairing records p as a phone waiting DevicePendingTTL for the
// terminal step, and returns the row and the code the phone shows, printed
// XXXX-XXXX. Only the code's hash is kept.
//
// Phones past their deadline are purged first; then the one the new phone
// displaces goes, if any: at most maxPendingPhonesFrom wait from one address
// and maxPendingPhones in all, and a new one never waits for room. A key that
// a waiting or active device holds, in either role, or that is enrolled as
// an approver credential, is ErrDeviceKeyTaken. The name is checked for its
// form alone: whether it is free is the activation's question
// (ActivatePhone), so this answer says nothing about the names in use.
func BeginPhonePairing(ctx context.Context, db *sql.DB, p NewPhone, now time.Time) (Phone, string, error) {
	const op = "store.BeginPhonePairing"
	p.From = printableASCII(p.From, MaxTerminalSignInAddr)
	if err := p.validate(); err != nil {
		return Phone{}, "", fmt.Errorf("%s: %w", op, err)
	}
	id, err := core.NewID()
	if err != nil {
		return Phone{}, "", fmt.Errorf("%s: %w", op, err)
	}
	now = now.UTC()
	at := core.FormatTime(now)
	transportHash, approverHash := keyHashOf(p.TransportKey), keyHashOf(p.ApproverKey)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Phone{}, "", fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	// A write first: the transaction holds the write lock from here, so
	// what it reads below cannot change under it.
	if err := purgePhones(ctx, tx, at); err != nil {
		return Phone{}, "", fmt.Errorf("%s: purge: %w", op, err)
	}
	// Neither key may be a live device's, in either role, nor an enrolled
	// approver's: the approver key as a transport key would let one key
	// both open sessions and sign decisions.
	var taken int
	if err := tx.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM devices WHERE status IN (?1, ?2) AND key_hash IS NOT NULL AND key_hash IN (?3, ?4)) +
		(SELECT COUNT(*) FROM devices WHERE status IN (?1, ?2) AND approver_key_hash IS NOT NULL AND approver_key_hash IN (?5, ?6))`,
		DevicePending, DeviceActive, transportHash, keyHashOf(p.ApproverSPKI), approverHash, keyHashOf(p.TransportPoint)).Scan(&taken); err != nil {
		return Phone{}, "", fmt.Errorf("%s: %w", op, err)
	}
	// Nor an enrolled credential's, of any kind: a Touch ID key's row holds
	// the point, a passkey's its coordinates (enrolledPointTx).
	enrolled, err := enrolledPointTx(ctx, tx, p.ApproverKey, p.TransportPoint)
	if err != nil {
		return Phone{}, "", fmt.Errorf("%s: %w", op, err)
	}
	if taken > 0 || enrolled {
		return Phone{}, "", fmt.Errorf("%s: %w", op, ErrDeviceKeyTaken)
	}
	displaced, err := peerSourceDisplaced(ctx, tx, peerSource(p.From), maxPendingPhonesFrom, maxPendingPhones,
		`SELECT id, remote_addr FROM devices WHERE kind = ? AND status = ? ORDER BY created_at, id`, DevicePhoneKind, DevicePending)
	if err != nil {
		return Phone{}, "", fmt.Errorf("%s: %w", op, err)
	}
	if displaced != "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM devices WHERE id = ? AND kind = ? AND status = ?`,
			displaced, DevicePhoneKind, DevicePending); err != nil {
			return Phone{}, "", fmt.Errorf("%s: displace: %w", op, err)
		}
	}
	code := ""
	for range unlockCodeTries {
		c, err := newPhoneCode()
		if err != nil {
			return Phone{}, "", fmt.Errorf("%s: code: %w", op, err)
		}
		var shown int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM devices WHERE code_hash = ? AND status = ?`,
			phoneCodeHash(c), DevicePending).Scan(&shown); err != nil {
			return Phone{}, "", fmt.Errorf("%s: %w", op, err)
		}
		if shown == 0 {
			code = c
			break
		}
	}
	if code == "" {
		return Phone{}, "", fmt.Errorf("%s: no free code after %d tries", op, unlockCodeTries)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO devices (id, kind, name, status, fingerprint, public_key, key_hash, secret_hash,
		code_id, created_at, pending_until, approver_key, approver_key_hash, code_hash, remote_addr, app_id, app_version, app_security)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, DevicePhoneKind, p.Name, DevicePending, ApproverKeyFingerprint(p.TransportKey), p.TransportKey, transportHash,
		phoneSecretHash(id), at, core.FormatTime(now.Add(DevicePendingTTL)), p.ApproverKey, approverHash, phoneCodeHash(code),
		p.From, p.AppID, p.AppVersion, p.AppSecurity); err != nil {
		return Phone{}, "", fmt.Errorf("%s: %w", op, err)
	}
	out, err := phoneWhere(ctx, tx, `id = ?`, id)
	if err != nil {
		return Phone{}, "", fmt.Errorf("%s: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return Phone{}, "", fmt.Errorf("%s: %w", op, err)
	}
	return out, code, nil
}

// PhoneByCode returns the phone code names while it waits: what the owner is
// about to approve. A malformed code, and one that names no waiting phone,
// are ErrPhoneCode.
func PhoneByCode(ctx context.Context, db *sql.DB, code string, now time.Time) (Phone, error) {
	const op = "store.PhoneByCode"
	if FormatUnlockCode(code) == "" {
		return Phone{}, fmt.Errorf("%s: %w", op, ErrPhoneCode)
	}
	p, err := phoneWhere(ctx, db, `code_hash = ? AND status = ? AND pending_until > ?`,
		phoneCodeHash(code), DevicePending, core.FormatTime(now.UTC()))
	if errors.Is(err, ErrDeviceNotFound) {
		return Phone{}, fmt.Errorf("%s: %w", op, ErrPhoneCode)
	}
	if err != nil {
		return Phone{}, fmt.Errorf("%s: %w", op, err)
	}
	return p, nil
}

// ActivatePhone makes the waiting phone code names active, approved from the
// terminal, and enrolls its approver key as an approver credential of kind
// phone, in one transaction. shown is the phone the owner was shown and said
// yes to (PhoneByCode): the activation is a compare-and-set on that row
// still waiting before its deadline at now, under that code, with both keys
// as they were shown. So of two racing activations exactly one succeeds, a
// code works once, and a code that names another phone by now activates
// nothing (ErrPhoneChanged; ErrPhoneCode when it names none).
//
// The name is taken here: when another device holds it, active of any kind
// or a computer that waits, the activation is refused with a
// *PhoneNameTakenError naming that device, nothing changes, and the phone
// goes on waiting.
//
// Nothing else makes a phone active or enrolls a phone's key: no route calls
// this.
func ActivatePhone(ctx context.Context, db *sql.DB, code string, shown Phone, now time.Time) (Phone, ApproverCredential, error) {
	const op = "store.ActivatePhone"
	fail := func(err error) (Phone, ApproverCredential, error) {
		return Phone{}, ApproverCredential{}, fmt.Errorf("%s: %w", op, err)
	}
	if FormatUnlockCode(code) == "" {
		return fail(ErrPhoneCode)
	}
	now = now.UTC()
	at := core.FormatTime(now)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback() }()
	// A write first, for the write lock (BeginPhonePairing).
	if err := purgePhones(ctx, tx, at); err != nil {
		return fail(fmt.Errorf("purge: %w", err))
	}
	p, err := phoneWhere(ctx, tx, `code_hash = ? AND status = ? AND pending_until > ?`, phoneCodeHash(code), DevicePending, at)
	if errors.Is(err, ErrDeviceNotFound) {
		return fail(ErrPhoneCode)
	}
	if err != nil {
		return fail(err)
	}
	if p.ID != shown.ID || p.Name != shown.Name || string(p.PublicKey) != string(shown.PublicKey) ||
		string(p.ApproverKey) != string(shown.ApproverKey) {
		return fail(ErrPhoneChanged)
	}
	holder, err := deviceWhere(ctx, tx, `name = ? AND id <> ? AND (status = ? OR (status = ? AND kind <> ?))
		ORDER BY CASE status WHEN 'active' THEN 0 ELSE 1 END, id LIMIT 1`,
		p.Name, p.ID, DeviceActive, DevicePending, DevicePhoneKind)
	switch {
	case err == nil:
		return Phone{}, ApproverCredential{}, fmt.Errorf("%s: %w", op, &PhoneNameTakenError{Holder: holder})
	case !errors.Is(err, ErrDeviceNotFound):
		return fail(err)
	}
	res, err := tx.ExecContext(ctx, `UPDATE devices SET status = ?, enrolled_at = ?, approved_by = ?, code_hash = ''
		WHERE id = ? AND kind = ? AND status = ? AND pending_until > ? AND code_hash = ? AND key_hash = ? AND approver_key_hash = ?`,
		DeviceActive, at, DeviceApprovedTerminal, p.ID, DevicePhoneKind, DevicePending, at, phoneCodeHash(code),
		keyHashOf(shown.PublicKey), keyHashOf(shown.ApproverKey))
	if err != nil {
		return fail(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fail(err)
	}
	if n != 1 {
		return fail(ErrPhoneCode)
	}
	cred, err := insertPhoneApproverTx(ctx, tx, p, now)
	if err != nil {
		return fail(err)
	}
	out, err := phoneWhere(ctx, tx, `id = ?`, p.ID)
	if err != nil {
		return fail(err)
	}
	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	return out, cred, nil
}

// PhoneByID returns the phone id names, ErrDeviceNotFound for none and
// ErrNotPhone for a computer. It reads through the read pool, as DeviceByID
// does: the edge reads a phone's row on every request it makes.
func PhoneByID(ctx context.Context, db *sql.DB, id string) (Phone, error) {
	const op = "store.PhoneByID"
	p, err := phoneWhere(ctx, readHandle(db), `id = ?`, id)
	if errors.Is(err, ErrDeviceNotFound) {
		if _, derr := deviceWhere(ctx, readHandle(db), `id = ?`, id); derr == nil {
			return Phone{}, fmt.Errorf("%s: %w", op, ErrNotPhone)
		}
	}
	if err != nil {
		return Phone{}, fmt.Errorf("%s: %w", op, err)
	}
	return p, nil
}

// ListPhones returns every phone, in ListDevices' order: the waiting ones,
// then the paired ones, then the ended ones. It only reads: a waiting row
// past its deadline still says pending (StatusAt) until the next pairing
// purges it. ListDevices lists the computers.
func ListPhones(ctx context.Context, db *sql.DB) ([]Phone, error) {
	const op = "store.ListPhones"
	rows, err := db.QueryContext(ctx, `SELECT `+phoneCols+` FROM devices WHERE kind = ?
		ORDER BY CASE status WHEN 'pending' THEN 0 WHEN 'active' THEN 1 ELSE 2 END,
		COALESCE(revoked_at, enrolled_at, created_at) DESC, id DESC`, DevicePhoneKind)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	var out []Phone
	for rows.Next() {
		p, err := scanPhone(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}

// livePhoneIDsTx lists the phones still pending or active, inside tx.
func livePhoneIDsTx(ctx context.Context, tx *sql.Tx) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM devices WHERE kind = ? AND status IN (?, ?) ORDER BY id`,
		DevicePhoneKind, DevicePending, DeviceActive)
	if err != nil {
		return nil, fmt.Errorf("live phones: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("live phones: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("live phones: %w", err)
	}
	return out, nil
}

// endPhoneAccessTx ends, inside tx at at, everything that hangs on the phone
// id: its approver credential is removed, and the live leases and read
// grants that credential approved are revoked (LeaseRevokedDevice). The
// caller ends the phone itself in the same transaction, so a phone is never
// recorded revoked with its key still enrolled or its approvals still open.
// A move that key approved is permanent, as every move is; the event log
// names it.
//
// So do the console unlocks of the phone (endPhoneUnlocksTx) and where it is
// woken (phone_push): nothing wakes a revoked phone.
func endPhoneAccessTx(ctx context.Context, tx *sql.Tx, id, at string) (DeviceAccessEnded, error) {
	var ended DeviceAccessEnded
	unlocks, err := endPhoneUnlocksTx(ctx, tx, id, at)
	if err != nil {
		return DeviceAccessEnded{}, err
	}
	ended.Unlocks = unlocks
	for _, e := range []struct {
		n    *int64
		q    string
		args []any
	}{
		// A lease names its approval, and the approval the credential that
		// decided it; a grant names the credential itself.
		{&ended.Leases, `UPDATE access_leases SET revoked_at = ?, revoked_reason = ?
			WHERE revoked_at IS NULL AND expires_at > ? AND approval_id IN (SELECT id FROM access_approvals WHERE decided_by IN
				(SELECT id FROM approver_credentials WHERE kind = ? AND device_id = ?))`,
			[]any{at, LeaseRevokedDevice, at, ApproverPhone, id}},
		{&ended.Grants, `UPDATE access_grants SET revoked_at = ?, revoked_reason = ?
			WHERE revoked_at IS NULL AND expires_at > ? AND decided_by IN
				(SELECT id FROM approver_credentials WHERE kind = ? AND device_id = ?)`,
			[]any{at, LeaseRevokedDevice, at, ApproverPhone, id}},
		{&ended.Pushes, `DELETE FROM phone_push WHERE device_id = ?`, []any{id}},
		// The credential last: the statements above find the phone's
		// approvals by it.
		{&ended.Credentials, `DELETE FROM approver_credentials WHERE kind = ? AND device_id = ?`, []any{ApproverPhone, id}},
	} {
		res, err := tx.ExecContext(ctx, e.q, e.args...)
		if err != nil {
			return DeviceAccessEnded{}, fmt.Errorf("end the phone's access: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return DeviceAccessEnded{}, fmt.Errorf("end the phone's access: %w", err)
		}
		*e.n += n
	}
	return ended, nil
}

// revokePhonesTx ends every phone still pending or active, inside tx at at,
// from by, with everything that hangs on each (endPhoneAccessTx), and removes
// every approver credential of kind phone and every push registration that is
// left: none may outlive its phone. It returns how many phones ended. An
// approver reset and a restored database call it.
func revokePhonesTx(ctx context.Context, tx *sql.Tx, by, at string) (int64, error) {
	ids, err := livePhoneIDsTx(ctx, tx)
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if _, err := endPhoneAccessTx(ctx, tx, id, at); err != nil {
			return 0, err
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE devices SET status = CASE status WHEN ? THEN ? ELSE ? END, revoked_at = ?, revoked_by = ?,
		code_hash = '' WHERE kind = ? AND status IN (?, ?)`,
		DevicePending, DeviceDenied, DeviceRevoked, at, by, DevicePhoneKind, DevicePending, DeviceActive)
	if err != nil {
		return 0, fmt.Errorf("end the phones: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("end the phones: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM approver_credentials WHERE kind = ?`, ApproverPhone); err != nil {
		return 0, fmt.Errorf("end the phones: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM phone_push`); err != nil {
		return 0, fmt.Errorf("end the phones: %w", err)
	}
	return n, nil
}

// PhoneHalf is one half of a phone's pairing that stands without the other:
// a paired phone by its device id, or an approver key by its credential id,
// each with its name.
type PhoneHalf struct{ ID, Name string }

// PhoneHalves lists what a pairing leaves when only one half of it ended:
// phones are the active phones without an enrolled approver key, keys the
// phones' approver keys whose phone is not active. This release writes
// neither: ActivatePhone makes both halves and a revocation ends both, each in
// one transaction. A release from before migration 082, run on this database,
// writes both kinds (the migration's paragraph on a rollback). Neither is
// taken for a paired phone here: a phone without its key opens no session,
// and a key without its phone verifies nothing.
func PhoneHalves(ctx context.Context, db *sql.DB) (phones, keys []PhoneHalf, err error) {
	const op = "store.PhoneHalves"
	// One statement, so a phone that is paired or revoked meanwhile is seen
	// whole.
	rows, err := db.QueryContext(ctx, `SELECT 0 AS half, id, name FROM devices WHERE kind = ?1 AND status = ?2
			AND id NOT IN (SELECT device_id FROM approver_credentials WHERE kind = ?3)
		UNION ALL SELECT 1, id, name FROM approver_credentials WHERE kind = ?3
			AND device_id NOT IN (SELECT id FROM devices WHERE kind = ?1 AND status = ?2)
		ORDER BY half, id`, DevicePhoneKind, DeviceActive, ApproverPhone)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var half int
		var h PhoneHalf
		if err := rows.Scan(&half, &h.ID, &h.Name); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", op, err)
		}
		if half == 0 {
			phones = append(phones, h)
		} else {
			keys = append(keys, h)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", op, err)
	}
	return phones, keys, nil
}
