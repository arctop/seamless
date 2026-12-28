package store

// Paired devices (migration 042; plan networked-relay). Every computer that
// connects to a networked server pairs with it once, through a one-time code,
// and gets a credential of its own:
//
//   - a relay (macOS and Linux clients) proves itself with a TLS client
//     certificate over its own key: the row keeps the public key and its hash,
//     and a request is the relay's only when the key it presented hashes to an
//     active row's key_hash;
//   - a key device (Windows, or a machine where the owner has no root) holds a
//     bearer key of its own: the row keeps only the key's hash.
//
// The code is minted on the server (the console's Devices page, or
// `seamlessd devices code`), lives PairingCodeTTL, and pairs one computer once.
// It is never the long-lived credential. Without peer_auth it is the approval:
// the pairing it takes is active at once (approved_by ''). Under peer_auth the
// pairing waits (pending) until the owner approves it with a passkey, after
// comparing the fingerprint both ends show (ApproveDevice); the code alone
// opens nothing.
//
// The rows are input to the daemon's edge (internal/devices) and never a grant
// on their own: the edge matches a request's credential against an active row
// on every request, so a revoked device is refused at its next request.
//
// A phone (migration 082, the phones feature) is a third kind in the same
// table, with its own pairing and its own file: devices_phone.go.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// Device kinds.
const (
	// DeviceRelayKind is a client machine's relay: a TLS client certificate over
	// its own key.
	DeviceRelayKind = "relay"
	// DeviceKeyKind is a computer with a bearer key of its own.
	DeviceKeyKind = "key"
)

// DeviceKinds is the canonical set of a computer's kinds: what a one-time
// code pairs (PairDevice) and what a request's credential is matched as
// (DeviceByKey). A phone (DevicePhoneKind, devices_phone.go) is the third
// kind the table holds and is deliberately not among them: it pairs through
// its own request and one terminal step, and its row is never a credential
// here.
var DeviceKinds = []string{DeviceRelayKind, DeviceKeyKind}

// Device statuses.
const (
	// DevicePending waits for the owner's passkey (peer_auth only).
	DevicePending = "pending"
	// DeviceActive is paired: its credential is accepted.
	DeviceActive = "active"
	// DeviceDenied is a pending pairing the owner turned down.
	DeviceDenied = "denied"
	// DeviceExpired is a pending pairing nobody approved in time.
	DeviceExpired = "expired"
	// DeviceRevoked is a paired device the owner revoked.
	DeviceRevoked = "revoked"
)

// DeviceStatuses is the canonical status set.
var DeviceStatuses = []string{DevicePending, DeviceActive, DeviceDenied, DeviceExpired, DeviceRevoked}

// Where a code was minted or a device was ended from.
const (
	DeviceByConsole  = "console"
	DeviceByTerminal = "terminal"
	// DeviceByRestore is a device a restored database brought back, revoked
	// on the way in (archive.Import).
	DeviceByRestore = "restore"
	// DeviceByPhone is a phone did it: unpaired itself, or the owner's signed
	// denial of a pairing.
	DeviceByPhone = "phone"
)

// DeviceBys is the canonical set of minted_by and revoked_by values.
var DeviceBys = []string{DeviceByConsole, DeviceByTerminal, DeviceByRestore, DeviceByPhone}

const (
	// PairingCodeTTL is how long a pairing code stays valid: time to carry it
	// to the other computer and enter it there.
	PairingCodeTTL = 10 * time.Minute
	// DevicePendingTTL is how long a pairing waits for the owner's approval.
	DevicePendingTTL = 10 * time.Minute
	// pairingCodeLen is 16 Crockford base32 symbols, 80 bits: without
	// peer_auth a code is the approval, so it must not be guessable within
	// its lifetime.
	pairingCodeLen = 16
	// maxOpenPairingCodes caps the codes waiting to be used at once, so a
	// caller looping on the mint cannot grow the table without bound.
	maxOpenPairingCodes = 16
	// pairingCodeKeep is how long a used or expired code stays on record.
	pairingCodeKeep = 30 * 24 * time.Hour
	// deviceTouchEvery is how often a device's last_used_at moves: at most
	// one write a minute per device, whatever its request rate.
	deviceTouchEvery = time.Minute
	// MaxDeviceNameLen is a host name's length limit.
	MaxDeviceNameLen = 253
	// maxKeyPrefixLen bounds key_prefix.
	maxKeyPrefixLen = 32
)

var (
	// ErrPairingCode is a pairing code that is malformed, absent, expired or
	// already used. One error for all, so a caller learns nothing about which.
	ErrPairingCode = errors.New("pairing code is not valid")
	// ErrTooManyPairingCodes is a mint refused while maxOpenPairingCodes wait.
	ErrTooManyPairingCodes = errors.New("too many pairing codes are waiting to be used")
	// ErrDeviceNotFound is a device id, secret or key that names no row.
	ErrDeviceNotFound = errors.New("device not found")
	// ErrDeviceNameTaken is a pairing under a name a pending or active device
	// holds: revoke that one first.
	ErrDeviceNameTaken = errors.New("a device of that name is already paired or waiting")
	// ErrDeviceNameReserved is a pairing under the server's own host name.
	ErrDeviceNameReserved = errors.New("that is the server's own name")
	// ErrDeviceKeyTaken is a pairing of a key a pending or active device holds.
	ErrDeviceKeyTaken = errors.New("that key is already paired or waiting")
	// ErrDeviceNotPending is an approval of a device that is not waiting:
	// already approved, denied, revoked, or past its deadline.
	ErrDeviceNotPending = errors.New("that device is not waiting for approval")
	// ErrDeviceNotCodeOnly is an approval in place of a device that is not an
	// active relay its one-time code alone paired: a passkey approved it
	// already, it was revoked, or it is no relay.
	ErrDeviceNotCodeOnly = errors.New("that device is not an active relay its one-time code alone paired")
	// ErrDeviceEnded is a revocation of a device already ended.
	ErrDeviceEnded = errors.New("that device is already revoked or was never paired")
	// ErrDeviceSecretUsed is a pairing with a secret an earlier pairing
	// chose: a device draws a fresh one for every pairing.
	ErrDeviceSecretUsed = errors.New("that pairing secret was used before: draw a new one")
	// ErrDeviceKeyCollected is a key collection for a device that has no key
	// to give: not a key device, not active, or its key already collected.
	ErrDeviceKeyCollected = errors.New("this device has no key waiting to be collected")
	// ErrInvalidDevice is a malformed device argument.
	ErrInvalidDevice = errors.New("invalid device")
)

// Device is one row of devices.
type Device struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Status string `json:"status"`
	// Fingerprint is what both ends show the owner, XXXX-XXXX-XXXX-XXXX.
	Fingerprint string `json:"fingerprint"`
	// PublicKey is a relay's DER SubjectPublicKeyInfo, or a phone's transport
	// key in the same form; nil for a key device.
	PublicKey []byte `json:"-"`
	// KeyPrefix is the start of a key device's key; HasKey says the device
	// collected one (a relay always has its key).
	KeyPrefix    string     `json:"key_prefix,omitempty"`
	HasKey       bool       `json:"has_key"`
	CodeID       string     `json:"-"`
	CreatedAt    time.Time  `json:"created_at"`
	PendingUntil time.Time  `json:"pending_until"`
	EnrolledAt   *time.Time `json:"enrolled_at,omitempty"`
	// ApprovedBy is the approver credential that approved it, a passkey's or
	// a paired phone's; "" for a pairing the code alone approved, and
	// DeviceApprovedTerminal for a phone.
	ApprovedBy string `json:"approved_by,omitempty"`
	// ApprovedByPhone is the phone whose key that was, by its device id, ""
	// for none (migration 084). It outlives the phone and its credential.
	ApprovedByPhone string     `json:"approved_by_phone,omitempty"`
	LastUsedAt      *time.Time `json:"last_used_at,omitempty"`
	RevokedAt       *time.Time `json:"revoked_at,omitempty"`
	RevokedBy       string     `json:"revoked_by,omitempty"`
	// OwnerUID is a relay's owner's uid on its computer, as the relay named
	// it when it paired (migration 050): without peer_auth the edge serves
	// that uid alone through the relay. 0 when none is recorded: a key
	// device, a pairing from before migration 050, or one a relay of an
	// earlier release made (OwnerUnbound).
	OwnerUID uint32 `json:"owner_uid,omitempty"`
	// RelayBuild is the build of a relay's seamlessd, as its last recorded
	// request named it (migration 059): a published release's version
	// ("0.12.3"), DeviceBuildSource, or "" for a request that named none (a
	// relay of an earlier release). RelayBuildSeenAt is when; nil until a
	// relay's request was recorded, and always for a key device. The four
	// build fields are never marshaled as stored: a surface shows a build
	// only as update.ParseBuild reads it (the console's Devices page).
	RelayBuild       string     `json:"-"`
	RelayBuildSeenAt *time.Time `json:"-"`
	// SeamBuild is seam's build, as the last hook request that named one said:
	// a release's version or DeviceBuildSource; "" while none has.
	// SeamBuildSeenAt is when; nil until then.
	SeamBuild       string     `json:"-"`
	SeamBuildSeenAt *time.Time `json:"-"`
}

// OwnerUnbound reports a relay whose pairing recorded no owner's uid: one
// paired before migration 050, or by a relay of an earlier release. Without
// peer_auth every caller it forwards is the owner, as before; pairing it again
// with a relay of this release binds it.
func (d Device) OwnerUnbound() bool {
	return d.Kind == DeviceRelayKind && d.OwnerUID == 0
}

// Live reports whether the device is pending or active at now: a pending one
// past its deadline is not.
func (d Device) Live(now time.Time) bool {
	switch d.Status {
	case DeviceActive:
		return true
	case DevicePending:
		return now.Before(d.PendingUntil)
	}
	return false
}

// StatusAt is the device's status as of now: a pending row past its deadline
// reads as expired, though the row still says pending until the next pairing
// sweeps it.
func (d Device) StatusAt(now time.Time) string {
	if d.Status == DevicePending && !now.Before(d.PendingUntil) {
		return DeviceExpired
	}
	return d.Status
}

// NewDevice is what a pairing records.
type NewDevice struct {
	Kind string
	Name string
	// Fingerprint is what both ends show (FormatKeyFingerprint form).
	Fingerprint string
	// PublicKey is a relay's DER SubjectPublicKeyInfo; nil for a key device.
	PublicKey []byte
	// KeyHash is a relay's public key hash, or the hash of the key a key
	// device paired with at once; "" for a key device that waits.
	KeyHash   string
	KeyPrefix string
	// SecretHash is the hash of the pairing secret the device chose.
	SecretHash string
	// Pending makes the pairing wait for the owner's approval (peer_auth);
	// otherwise the code approves it and it is active at once.
	Pending bool
	// Reserved is the server's own host name, which no device may take
	// (ErrDeviceNameReserved); "" reserves none. It is judged after the code,
	// so a caller without one learns nothing of it.
	Reserved string
	// OwnerUID is a relay's owner's uid on its computer (Device.OwnerUID); 0
	// records none, as a relay of an earlier release pairs. A key device
	// names none.
	OwnerUID uint32
}

// ValidDeviceName checks a device's name: a host name as config.Hostname
// reports one, lower-cased, of 1 to MaxDeviceNameLen characters drawn from
// letters, digits, '-', '_' and '.', with no empty label and no label that
// starts or ends with '-'. It becomes the host every request of the device
// speaks for, so it is held to the shape of one.
func ValidDeviceName(name string) error {
	if name == "" || len(name) > MaxDeviceNameLen {
		return fmt.Errorf("%w: a device name is 1 to %d characters", ErrInvalidDevice, MaxDeviceNameLen)
	}
	for label := range strings.SplitSeq(name, ".") {
		if label == "" {
			return fmt.Errorf("%w: device name %q has an empty label", ErrInvalidDevice, name)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("%w: device name %q has a label that starts or ends with '-'", ErrInvalidDevice, name)
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
				return fmt.Errorf("%w: device name %q: a name holds lower-case letters, digits, '-', '_' and '.'", ErrInvalidDevice, name)
			}
		}
	}
	return nil
}

func validDeviceKind(kind string) error {
	if !slices.Contains(DeviceKinds, kind) {
		return fmt.Errorf("%w: kind %q: valid kinds are %s", ErrInvalidDevice, kind, strings.Join(DeviceKinds, ", "))
	}
	return nil
}

func validDeviceBy(by string) error {
	if !slices.Contains(DeviceBys, by) {
		return fmt.Errorf("%w: %q: valid values are %s", ErrInvalidDevice, by, strings.Join(DeviceBys, ", "))
	}
	return nil
}

// validHexHash reports a 64-character lower-case hex string: a SHA-256.
func validHexHash(h string) bool {
	if len(h) != 64 {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (d NewDevice) validate() error {
	if err := validDeviceKind(d.Kind); err != nil {
		return err
	}
	if err := ValidDeviceName(d.Name); err != nil {
		return err
	}
	if FormatKeyFingerprint(d.Fingerprint) != d.Fingerprint || d.Fingerprint == "" {
		return fmt.Errorf("%w: fingerprint %q is not XXXX-XXXX-XXXX-XXXX", ErrInvalidDevice, d.Fingerprint)
	}
	if !validHexHash(d.SecretHash) {
		return fmt.Errorf("%w: a pairing needs its secret's hash", ErrInvalidDevice)
	}
	if len(d.KeyPrefix) > maxKeyPrefixLen {
		return fmt.Errorf("%w: key prefix too long", ErrInvalidDevice)
	}
	switch d.Kind {
	case DeviceRelayKind:
		if len(d.PublicKey) == 0 || !validHexHash(d.KeyHash) || d.KeyPrefix != "" {
			return fmt.Errorf("%w: a relay pairs with its public key and that key's hash", ErrInvalidDevice)
		}
	case DeviceKeyKind:
		if len(d.PublicKey) != 0 {
			return fmt.Errorf("%w: a key device has no public key", ErrInvalidDevice)
		}
		if d.OwnerUID != 0 {
			return fmt.Errorf("%w: a key device names no owner's uid: only a relay forwards its callers' uids", ErrInvalidDevice)
		}
		if d.Pending && (d.KeyHash != "" || d.KeyPrefix != "") {
			return fmt.Errorf("%w: a key device that waits for approval collects its key later", ErrInvalidDevice)
		}
		if !d.Pending && (!validHexHash(d.KeyHash) || d.KeyPrefix == "") {
			return fmt.Errorf("%w: a key device paired at once needs its key's hash and prefix", ErrInvalidDevice)
		}
	}
	return nil
}

// pairingCodeHash is what code_hash stores of a code: hex SHA-256 of its
// canonical form under a prefix no other code uses.
func pairingCodeHash(code string) string {
	sum := sha256.Sum256([]byte("seamless device pairing code v1\x00" + NormalizeEnrollCode(code)))
	return hex.EncodeToString(sum[:])
}

// FormatPairingCode prints a pairing code as typed in its canonical form,
// XXXX-XXXX-XXXX-XXXX, or returns "" when it is not one.
func FormatPairingCode(code string) string {
	norm := NormalizeEnrollCode(code)
	if len(norm) != pairingCodeLen || strings.Trim(norm, enrollCodeSymbols) != "" {
		return ""
	}
	var b strings.Builder
	for i := 0; i < len(norm); i++ {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(norm[i])
	}
	return b.String()
}

// newPairingCode draws a fresh code. A variable so a test can force a
// collision.
var newPairingCode = func() (string, error) {
	raw := make([]byte, pairingCodeLen)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	b := make([]byte, pairingCodeLen)
	for i, v := range raw {
		// 256 is a multiple of the 32 symbols, so every symbol is as likely.
		b[i] = enrollCodeSymbols[int(v)%len(enrollCodeSymbols)]
	}
	return FormatPairingCode(string(b)), nil
}

// MintPairingCode creates a one-time pairing code, valid for PairingCodeTTL
// from now, minted from by (console or terminal), and returns it formatted
// for a person (XXXX-XXXX-XXXX-XXXX) with its expiry. Only its hash is stored.
// Codes that ended more than pairingCodeKeep ago are pruned first; at most
// maxOpenPairingCodes wait to be used at once.
func MintPairingCode(ctx context.Context, db *sql.DB, by string, now time.Time) (string, time.Time, error) {
	const op = "store.MintPairingCode"
	if by != DeviceByConsole && by != DeviceByTerminal {
		return "", time.Time{}, fmt.Errorf("%s: %w: minted_by %q: valid values are console, terminal", op, ErrInvalidDevice, by)
	}
	id, err := core.NewID()
	if err != nil {
		return "", time.Time{}, fmt.Errorf("%s: %w", op, err)
	}
	now = now.UTC()
	at := core.FormatTime(now)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM device_pairing_codes WHERE expires_at <= ?`,
		core.FormatTime(now.Add(-pairingCodeKeep))); err != nil {
		return "", time.Time{}, fmt.Errorf("%s: prune: %w", op, err)
	}
	var open int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM device_pairing_codes WHERE used_at IS NULL AND expires_at > ?`,
		at).Scan(&open); err != nil {
		return "", time.Time{}, fmt.Errorf("%s: %w", op, err)
	}
	if open >= maxOpenPairingCodes {
		return "", time.Time{}, fmt.Errorf("%s: %w", op, ErrTooManyPairingCodes)
	}
	code := ""
	for range unlockCodeTries {
		c, err := newPairingCode()
		if err != nil {
			return "", time.Time{}, fmt.Errorf("%s: code: %w", op, err)
		}
		var taken int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM device_pairing_codes WHERE code_hash = ?`,
			pairingCodeHash(c)).Scan(&taken); err != nil {
			return "", time.Time{}, fmt.Errorf("%s: %w", op, err)
		}
		if taken == 0 {
			code = c
			break
		}
	}
	if code == "" {
		return "", time.Time{}, fmt.Errorf("%s: no free code after %d tries", op, unlockCodeTries)
	}
	expires := now.Add(PairingCodeTTL)
	if _, err := tx.ExecContext(ctx, `INSERT INTO device_pairing_codes (id, code_hash, minted_by, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?)`, id, pairingCodeHash(code), by, at, core.FormatTime(expires)); err != nil {
		return "", time.Time{}, fmt.Errorf("%s: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return "", time.Time{}, fmt.Errorf("%s: %w", op, err)
	}
	return code, expires, nil
}

// CountOpenPairingCodes counts the codes still waiting to be used at now.
func CountOpenPairingCodes(ctx context.Context, db *sql.DB, now time.Time) (int, error) {
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM device_pairing_codes WHERE used_at IS NULL AND expires_at > ?`,
		core.FormatTime(now)).Scan(&n); err != nil {
		return 0, fmt.Errorf("store.CountOpenPairingCodes: %w", err)
	}
	return n, nil
}

const deviceCols = `id, kind, name, status, fingerprint, public_key, key_hash, key_prefix, code_id, created_at, pending_until,
	enrolled_at, approved_by, last_used_at, revoked_at, revoked_by, owner_uid, relay_build, relay_build_seen_at, seam_build,
	seam_build_seen_at, approved_by_phone`

func scanDevice(row interface{ Scan(...any) error }) (Device, error) {
	return scanDeviceWith(row)
}

// scanDeviceWith is scanDevice for a row that selects more columns after
// deviceCols (a phone's, phoneCols), scanned into more.
func scanDeviceWith(row interface{ Scan(...any) error }, more ...any) (Device, error) {
	var (
		d                         Device
		keyHash                   sql.NullString
		created, pending          string
		enrolled, used, revokedAt sql.NullString
		relaySeen, seamSeen       sql.NullString
		publicKey                 []byte
		ownerUID                  int64
	)
	dest := append([]any{&d.ID, &d.Kind, &d.Name, &d.Status, &d.Fingerprint, &publicKey, &keyHash, &d.KeyPrefix, &d.CodeID,
		&created, &pending, &enrolled, &d.ApprovedBy, &used, &revokedAt, &d.RevokedBy, &ownerUID, &d.RelayBuild, &relaySeen,
		&d.SeamBuild, &seamSeen, &d.ApprovedByPhone}, more...)
	if err := row.Scan(dest...); err != nil {
		return Device{}, err
	}
	if ownerUID < 0 || ownerUID > int64(^uint32(0)) {
		// The column's CHECK holds it to a uid; a row that is not one is no
		// pairing to serve.
		return Device{}, fmt.Errorf("device %s owner_uid %d is not a uid", d.ID, ownerUID)
	}
	d.OwnerUID = uint32(ownerUID)
	d.PublicKey = publicKey
	d.HasKey = keyHash.Valid && keyHash.String != ""
	var err error
	if d.CreatedAt, err = core.ParseTime(created); err != nil {
		return Device{}, fmt.Errorf("device %s created_at: %w", d.ID, err)
	}
	if d.PendingUntil, err = core.ParseTime(pending); err != nil {
		return Device{}, fmt.Errorf("device %s pending_until: %w", d.ID, err)
	}
	for _, f := range []struct {
		name string
		src  sql.NullString
		dst  **time.Time
	}{{"enrolled_at", enrolled, &d.EnrolledAt}, {"last_used_at", used, &d.LastUsedAt}, {"revoked_at", revokedAt, &d.RevokedAt},
		{"relay_build_seen_at", relaySeen, &d.RelayBuildSeenAt}, {"seam_build_seen_at", seamSeen, &d.SeamBuildSeenAt}} {
		if !f.src.Valid {
			continue
		}
		t, err := core.ParseTime(f.src.String)
		if err != nil {
			return Device{}, fmt.Errorf("device %s %s: %w", d.ID, f.name, err)
		}
		*f.dst = &t
	}
	return d, nil
}

// deviceQueryer is the read half a *sql.DB and a *sql.Tx share.
type deviceQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func deviceWhere(ctx context.Context, q deviceQueryer, where string, args ...any) (Device, error) {
	d, err := scanDevice(q.QueryRowContext(ctx, `SELECT `+deviceCols+` FROM devices WHERE `+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, ErrDeviceNotFound
	}
	return d, err
}

// expireDevices marks the pending devices past their deadline at at as
// expired, which frees their names and keys. A phone that waited past its
// deadline leaves no row at all (purgePhones): anyone who reaches the
// listener can post one.
func expireDevices(ctx context.Context, tx *sql.Tx, at string) error {
	if err := purgePhones(ctx, tx, at); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE devices SET status = ? WHERE status = ? AND pending_until <= ?`,
		DeviceExpired, DevicePending, at)
	return err
}

// PairDevice takes code and records d, in one transaction: the code is used
// (it pairs this device and no other), and the device waits for the owner
// (d.Pending) or is active at once. A code that is malformed, absent, expired
// or used is ErrPairingCode; a name or a key a live device holds is
// ErrDeviceNameTaken or ErrDeviceKeyTaken, and then the code stays unused. Of
// two pairings racing for one code exactly one succeeds.
func PairDevice(ctx context.Context, db *sql.DB, code string, d NewDevice, now time.Time) (Device, error) {
	const op = "store.PairDevice"
	if FormatPairingCode(code) == "" {
		return Device{}, fmt.Errorf("%s: %w", op, ErrPairingCode)
	}
	if err := d.validate(); err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	id, err := core.NewID()
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	now = now.UTC()
	at := core.FormatTime(now)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	// The code first, before anything is written: a caller with a code that
	// pairs nothing (the pairing endpoint needs no other credential) only
	// reads.
	var codeID string
	err = tx.QueryRowContext(ctx, `SELECT id FROM device_pairing_codes WHERE code_hash = ? AND used_at IS NULL AND expires_at > ?`,
		pairingCodeHash(code), at).Scan(&codeID)
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, fmt.Errorf("%s: %w", op, ErrPairingCode)
	}
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	if err := expireDevices(ctx, tx, at); err != nil {
		return Device{}, fmt.Errorf("%s: expire: %w", op, err)
	}
	// A waiting phone holds no name (migration 082): anyone who reaches the
	// listener can post one, so it never blocks a computer's pairing.
	var names, keys, secrets int
	if err := tx.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(status IN (?, ?) AND name = ? AND NOT (kind = ? AND status = ?)), 0),
		COALESCE(SUM(status IN (?, ?) AND key_hash IS NOT NULL AND key_hash = ?), 0),
		COALESCE(SUM(secret_hash = ?), 0) FROM devices`,
		DevicePending, DeviceActive, d.Name, DevicePhoneKind, DevicePending,
		DevicePending, DeviceActive, d.KeyHash, d.SecretHash).Scan(&names, &keys, &secrets); err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	switch {
	case d.Reserved != "" && d.Name == d.Reserved:
		return Device{}, fmt.Errorf("%s: %w", op, ErrDeviceNameReserved)
	case names > 0:
		return Device{}, fmt.Errorf("%s: %w", op, ErrDeviceNameTaken)
	case keys > 0 && d.KeyHash != "":
		return Device{}, fmt.Errorf("%s: %w", op, ErrDeviceKeyTaken)
	case secrets > 0:
		return Device{}, fmt.Errorf("%s: %w", op, ErrDeviceSecretUsed)
	}
	res, err := tx.ExecContext(ctx, `UPDATE device_pairing_codes SET used_at = ?, used_by = ? WHERE id = ? AND used_at IS NULL`,
		at, id, codeID)
	if err != nil {
		return Device{}, fmt.Errorf("%s: use code: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Device{}, fmt.Errorf("%s: use code: %w", op, err)
	}
	if n != 1 {
		return Device{}, fmt.Errorf("%s: %w", op, ErrPairingCode)
	}
	status, pendingUntil := DeviceActive, now
	var enrolled any = at
	if d.Pending {
		status, pendingUntil, enrolled = DevicePending, now.Add(DevicePendingTTL), nil
	}
	var keyHash any
	if d.KeyHash != "" {
		keyHash = d.KeyHash
	}
	var publicKey any
	if len(d.PublicKey) > 0 {
		publicKey = d.PublicKey
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO devices (id, kind, name, status, fingerprint, public_key, key_hash, key_prefix,
		secret_hash, code_id, created_at, pending_until, enrolled_at, owner_uid) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, d.Kind, d.Name, status, d.Fingerprint, publicKey, keyHash, d.KeyPrefix, d.SecretHash, codeID, at,
		core.FormatTime(pendingUntil), enrolled, int64(d.OwnerUID)); err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	out, err := deviceWhere(ctx, tx, `id = ?`, id)
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}

// DeviceByID returns the device id names, ErrDeviceNotFound for none.
//
// DeviceByID, DeviceBySecret and DeviceByKey read through the read pool
// (readHandle): the TCP edge reads a paired device's row on every request it
// makes, a relay's hooks included, and once more after the request is
// registered (devices.Service.Edge), and must not wait for a write on the
// writer. A pairing, an approval or a revocation committed is seen by the
// next read.
func DeviceByID(ctx context.Context, db *sql.DB, id string) (Device, error) {
	d, err := deviceWhere(ctx, readHandle(db), `id = ?`, id)
	if err != nil {
		return Device{}, fmt.Errorf("store.DeviceByID: %w", err)
	}
	return d, nil
}

// DeviceBySecret returns the device whose pairing secret hashes to
// secretHash: the device asking after its own pairing. Never a phone: a
// phone has no pairing secret, and asks after its pairing with its transport
// key.
func DeviceBySecret(ctx context.Context, db *sql.DB, secretHash string) (Device, error) {
	if !validHexHash(secretHash) {
		return Device{}, fmt.Errorf("store.DeviceBySecret: %w", ErrDeviceNotFound)
	}
	d, err := deviceWhere(ctx, readHandle(db), `secret_hash = ? AND kind <> ?`, secretHash, DevicePhoneKind)
	if err != nil {
		return Device{}, fmt.Errorf("store.DeviceBySecret: %w", err)
	}
	return d, nil
}

// DeviceByKey returns the device of kind whose credential hashes to keyHash:
// the live one (pending or active) when there is one, else the one ended most
// recently, so a caller can tell a revoked credential from one never paired.
// ErrDeviceNotFound when none ever held it, and for any kind but a computer's
// (DeviceKinds): a phone's row is no credential a request is matched by.
func DeviceByKey(ctx context.Context, db *sql.DB, kind, keyHash string) (Device, error) {
	const op = "store.DeviceByKey"
	if validDeviceKind(kind) != nil || !validHexHash(keyHash) {
		return Device{}, fmt.Errorf("%s: %w", op, ErrDeviceNotFound)
	}
	d, err := deviceWhere(ctx, readHandle(db), `kind = ? AND key_hash = ?
		ORDER BY CASE status WHEN 'active' THEN 0 WHEN 'pending' THEN 1 ELSE 2 END, created_at DESC, id DESC LIMIT 1`,
		kind, keyHash)
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	return d, nil
}

// ListDevices returns every paired computer, relays and key devices
// (DeviceKinds): the live ones first (waiting, then paired, newest first),
// then the ended ones, newest ended first. It only reads: a pending row past
// its deadline still says pending (StatusAt).
//
// Phones are left out, so that no reader written for computers (what waits
// on the owner's passkey, the hosts a repo route can name, a relay's
// mapping, the certificate renewal) takes a phone for one. ListPhones lists
// them; a surface that shows or ends every device reads both.
func ListDevices(ctx context.Context, db *sql.DB) ([]Device, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+deviceCols+` FROM devices WHERE kind IN (?, ?)
		ORDER BY CASE status WHEN 'pending' THEN 0 WHEN 'active' THEN 1 ELSE 2 END,
		COALESCE(revoked_at, enrolled_at, created_at) DESC, id DESC`, DeviceRelayKind, DeviceKeyKind)
	if err != nil {
		return nil, fmt.Errorf("store.ListDevices: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, fmt.Errorf("store.ListDevices: %w", err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.ListDevices: %w", err)
	}
	return out, nil
}

// explainDevice turns a compare-and-set that matched nothing into the reason:
// the row is absent, or not in the state the change needs.
func explainDevice(ctx context.Context, db *sql.DB, id string, notThere error) error {
	_, err := deviceWhere(ctx, db, `id = ?`, id)
	if errors.Is(err, ErrDeviceNotFound) {
		return ErrDeviceNotFound
	}
	if err != nil {
		return err
	}
	return notThere
}

// ApproveDevice makes the pending device id active, approved by credential
// (the passkey whose assertion the caller verified): a compare-and-set on the
// row still pending before its deadline at now and still showing fingerprint,
// the fingerprint the owner's assertion was bound to. Of two racing approvals
// exactly one succeeds. A device that is not waiting is ErrDeviceNotPending,
// and so is a phone, whatever its state: a passkey never approves a phone's
// pairing, which enrolls an approver key (ActivatePhone, the terminal step,
// is the one thing that does).
func ApproveDevice(ctx context.Context, db *sql.DB, id, fingerprint, credential string, now time.Time) (Device, error) {
	return approveDevice(ctx, db, id, fingerprint, credential, "", now)
}

// ApproveDeviceByPhone is ApproveDevice for credential, the approver key of the
// phone: the device keeps which phone let it in. It holds the phone to be paired
// still, in the same write: once a revocation has removed the key, a proof
// checked a moment before approves nothing.
func ApproveDeviceByPhone(ctx context.Context, db *sql.DB, id, fingerprint, credential, phone string, now time.Time) (Device, error) {
	return approveDevice(ctx, db, id, fingerprint, credential, phone, now)
}

// phoneStillApproves is the condition a phone's approval adds to its write: the
// credential is that phone's and still enrolled. An approval that is no phone's
// passes "" for the phone. Its arguments are phoneApproves'.
const phoneStillApproves = ` AND (? = '' OR EXISTS (SELECT 1 FROM approver_credentials WHERE id = ? AND kind = ? AND device_id = ?))`

func phoneApproves(credential, phone string) []any {
	return []any{phone, credential, ApproverPhone, phone}
}

func approveDevice(ctx context.Context, db *sql.DB, id, fingerprint, credential, phone string, now time.Time) (Device, error) {
	const op = "store.ApproveDevice"
	if strings.TrimSpace(credential) == "" {
		return Device{}, fmt.Errorf("%s: %w: an approval names the credential that proved it", op, ErrInvalidDevice)
	}
	at := core.FormatTime(now)
	res, err := db.ExecContext(ctx, `UPDATE devices SET status = ?, enrolled_at = ?, approved_by = ?, approved_by_phone = ?
		WHERE id = ? AND kind IN (?, ?) AND status = ? AND pending_until > ? AND fingerprint = ?`+phoneStillApproves,
		append([]any{DeviceActive, at, credential, phone, id, DeviceRelayKind, DeviceKeyKind, DevicePending, at, fingerprint},
			phoneApproves(credential, phone)...)...)
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	if n != 1 {
		return Device{}, fmt.Errorf("%s: %w", op, explainDevice(ctx, db, id, ErrDeviceNotPending))
	}
	d, err := DeviceByID(ctx, db, id)
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	return d, nil
}

// ApproveDeviceInPlace records credential (the passkey whose assertion the
// caller verified) as the approval of the active relay id that its one-time
// code alone paired (approved_by empty; owner decision R-D6): the same device,
// the same certificate, and now a passkey-approved pairing. It is one
// compare-and-set on the row still an active relay, still unapproved, never
// revoked and still showing fingerprint, the fingerprint the owner's assertion
// was bound to, so a revocation, an expiry or another approval racing it
// leaves nothing to approve: ErrDeviceNotCodeOnly. Only who approved it moves.
func ApproveDeviceInPlace(ctx context.Context, db *sql.DB, id, fingerprint, credential string) (Device, error) {
	return approveDeviceInPlace(ctx, db, id, fingerprint, credential, "")
}

// ApproveDeviceInPlaceByPhone is ApproveDeviceInPlace for a phone's approval, as
// ApproveDeviceByPhone is ApproveDevice's.
func ApproveDeviceInPlaceByPhone(ctx context.Context, db *sql.DB, id, fingerprint, credential, phone string) (Device, error) {
	return approveDeviceInPlace(ctx, db, id, fingerprint, credential, phone)
}

func approveDeviceInPlace(ctx context.Context, db *sql.DB, id, fingerprint, credential, phone string) (Device, error) {
	const op = "store.ApproveDeviceInPlace"
	if strings.TrimSpace(credential) == "" {
		return Device{}, fmt.Errorf("%s: %w: an approval names the credential that proved it", op, ErrInvalidDevice)
	}
	res, err := db.ExecContext(ctx, `UPDATE devices SET approved_by = ?, approved_by_phone = ?
		WHERE id = ? AND kind = ? AND status = ? AND approved_by = '' AND revoked_at IS NULL AND fingerprint = ?`+phoneStillApproves,
		append([]any{credential, phone, id, DeviceRelayKind, DeviceActive, fingerprint}, phoneApproves(credential, phone)...)...)
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	if n != 1 {
		return Device{}, fmt.Errorf("%s: %w", op, explainDevice(ctx, db, id, ErrDeviceNotCodeOnly))
	}
	d, err := DeviceByID(ctx, db, id)
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	return d, nil
}

// CodeOnlyRelay reports whether d is an active relay its one-time code alone
// paired, never revoked: one ApproveDeviceInPlace can approve.
func (d Device) CodeOnlyRelay() bool {
	return d.Kind == DeviceRelayKind && d.Status == DeviceActive && d.ApprovedBy == "" && d.RevokedAt == nil
}

// CollectDeviceKey gives the active key device whose pairing secret hashes to
// secretHash the key that hashes to keyHash: a compare-and-set on the device
// having none yet, so a key is collected once and the server never holds it.
// A device with no key waiting is ErrDeviceKeyCollected.
func CollectDeviceKey(ctx context.Context, db *sql.DB, secretHash, keyHash, keyPrefix string) (Device, error) {
	const op = "store.CollectDeviceKey"
	if !validHexHash(secretHash) || !validHexHash(keyHash) || keyPrefix == "" || len(keyPrefix) > maxKeyPrefixLen {
		return Device{}, fmt.Errorf("%s: %w", op, ErrInvalidDevice)
	}
	res, err := db.ExecContext(ctx, `UPDATE devices SET key_hash = ?, key_prefix = ?
		WHERE secret_hash = ? AND kind = ? AND status = ? AND key_hash IS NULL`,
		keyHash, keyPrefix, secretHash, DeviceKeyKind, DeviceActive)
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	if n != 1 {
		return Device{}, fmt.Errorf("%s: %w", op, ErrDeviceKeyCollected)
	}
	d, err := deviceWhere(ctx, db, `secret_hash = ?`, secretHash)
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	return d, nil
}

// RevokeDevice ends the device id at now, from by: an active device is
// revoked, a pending one denied. Its credential is refused from the next
// request on, and a relay's access ends with it (RevokeDeviceEndingAccess). A
// device already ended is ErrDeviceEnded. It returns the row as it now stands.
func RevokeDevice(ctx context.Context, db *sql.DB, id, by string, now time.Time) (Device, error) {
	d, _, err := RevokeDeviceEndingAccess(ctx, db, id, by, now)
	return d, err
}

// DeviceAccessEnded counts what revoking a device ended with it. A relay: its
// processes' live leases and grants, and the access requests they were still
// waiting on. A phone: the live leases and grants its approver key approved,
// that key's approver credential, what it had unlocked and where it was woken.
type DeviceAccessEnded struct {
	Leases, Grants, Requests int64
	// Credentials is the approver credentials removed: a phone's own.
	Credentials int64
	// Unlocks is the live console unlocks a phone's own key had opened.
	Unlocks int64
	// Pushes is the push registrations removed (phone_push): a phone's own.
	Pushes int64
}

// Total is how many permissions and requests were ended in all.
func (e DeviceAccessEnded) Total() int64 { return e.Leases + e.Grants + e.Requests }

// RevokeDeviceEndingAccess is RevokeDevice, and in the same transaction it
// ends everything the device's processes still hold: a relay's live leases
// and grants (relay_id, migration 043; revoked as LeaseRevokedDevice) and its
// requests still waiting for a decision (every process key of the relay
// starts with access.RelayKeyPrefix), marked expired so no proof can turn one
// into a lease later. The revocation and the endings commit together or not
// at all, so a relay is never recorded revoked with its access still open
// behind it. A key device holds no lease, grant or request of its own: there
// is nothing more to end. A phone's approver credential goes with it, and the
// live leases and read grants that credential approved end
// (endPhoneAccessTx).
func RevokeDeviceEndingAccess(ctx context.Context, db *sql.DB, id, by string, now time.Time) (Device, DeviceAccessEnded, error) {
	const op = "store.RevokeDevice"
	var ended DeviceAccessEnded
	if err := validDeviceBy(by); err != nil {
		return Device{}, ended, fmt.Errorf("%s: %w", op, err)
	}
	at := core.FormatTime(now)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Device{}, ended, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE devices SET status = CASE status WHEN ? THEN ? ELSE ? END, revoked_at = ?, revoked_by = ?,
		code_hash = '' WHERE id = ? AND status IN (?, ?)`,
		DevicePending, DeviceDenied, DeviceRevoked, at, by, id, DevicePending, DeviceActive)
	if err != nil {
		return Device{}, ended, fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Device{}, ended, fmt.Errorf("%s: %w", op, err)
	}
	if n != 1 {
		if err := tx.Rollback(); err != nil {
			return Device{}, ended, fmt.Errorf("%s: %w", op, err)
		}
		return Device{}, ended, fmt.Errorf("%s: %w", op, explainDevice(ctx, db, id, ErrDeviceEnded))
	}
	d, err := deviceWhere(ctx, tx, `id = ?`, id)
	if err != nil {
		return Device{}, ended, fmt.Errorf("%s: %w", op, err)
	}
	switch d.Kind {
	case DeviceRelayKind:
		if ended, err = endRelayAccessTx(ctx, tx, []string{d.ID}, at); err != nil {
			return Device{}, DeviceAccessEnded{}, fmt.Errorf("%s: %w", op, err)
		}
	case DevicePhoneKind:
		if ended, err = endPhoneAccessTx(ctx, tx, d.ID, at); err != nil {
			return Device{}, DeviceAccessEnded{}, fmt.Errorf("%s: %w", op, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return Device{}, DeviceAccessEnded{}, fmt.Errorf("%s: %w", op, err)
	}
	return d, ended, nil
}

// DenyPendingDevice denies the pairing of the relay or key device id while it
// is pending, and only then: one write that names the status it ends. A device
// that is paired or ended is ErrDeviceEnded, no row ErrDeviceNotFound. A
// pending device holds no access, so there is none to end.
func DenyPendingDevice(ctx context.Context, db *sql.DB, id, by string, now time.Time) (Device, error) {
	const op = "store.DenyPendingDevice"
	if err := validDeviceBy(by); err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	res, err := db.ExecContext(ctx, `UPDATE devices SET status = ?, revoked_at = ?, revoked_by = ?, code_hash = ''
		WHERE id = ? AND status = ? AND kind IN (?, ?)`,
		DeviceDenied, core.FormatTime(now), by, id, DevicePending, DeviceRelayKind, DeviceKeyKind)
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	if n != 1 {
		return Device{}, fmt.Errorf("%s: %w", op, explainDevice(ctx, db, id, ErrDeviceEnded))
	}
	d, err := DeviceByID(ctx, db, id)
	if err != nil {
		return Device{}, fmt.Errorf("%s: %w", op, err)
	}
	return d, nil
}

// liveRelayIDsTx lists the relays still pending or active, inside tx.
func liveRelayIDsTx(ctx context.Context, tx *sql.Tx) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM devices WHERE kind = ? AND status IN (?, ?) ORDER BY id`,
		DeviceRelayKind, DevicePending, DeviceActive)
	if err != nil {
		return nil, fmt.Errorf("live relays: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("live relays: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("live relays: %w", err)
	}
	return out, nil
}

// endRelayAccessTx ends, inside tx at at, the live leases and grants of the
// relays' processes and their requests still waiting for a decision.
func endRelayAccessTx(ctx context.Context, tx *sql.Tx, relays []string, at string) (DeviceAccessEnded, error) {
	var ended DeviceAccessEnded
	for _, relay := range relays {
		if relay == "" {
			continue
		}
		prefix := access.RelayKeyPrefix(relay)
		for _, e := range []struct {
			n    *int64
			q    string
			args []any
		}{
			{&ended.Leases, `UPDATE access_leases SET revoked_at = ?, revoked_reason = ?
				WHERE relay_id = ? AND revoked_at IS NULL AND expires_at > ?`, []any{at, LeaseRevokedDevice, relay, at}},
			{&ended.Grants, `UPDATE access_grants SET revoked_at = ?, revoked_reason = ?
				WHERE relay_id = ? AND revoked_at IS NULL AND expires_at > ?`, []any{at, LeaseRevokedDevice, relay, at}},
			// substr, not LIKE: the prefix is compared as it is, with no pattern
			// characters to escape.
			{&ended.Requests, `UPDATE access_approvals SET status = ?, decided_at = ?
				WHERE status = ? AND substr(process_key, 1, ?) = ?`,
				[]any{ApprovalExpired, at, ApprovalPending, len(prefix), prefix}},
		} {
			res, err := tx.ExecContext(ctx, e.q, e.args...)
			if err != nil {
				return DeviceAccessEnded{}, fmt.Errorf("end the relay's access: %w", err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return DeviceAccessEnded{}, fmt.Errorf("end the relay's access: %w", err)
			}
			*e.n += n
		}
	}
	return ended, nil
}

// RevokeAllDevices ends every pending and active device at now, from by, and
// voids every pairing code still waiting to be used, returning how many
// devices ended. A restored database brings its devices back as they stood
// when the snapshot was taken, revoked ones included; archive.Import calls
// this so none of them is accepted until it pairs again. Each relay's access
// ends with it, in the same transaction, as RevokeDeviceEndingAccess ends it,
// and so does every phone's: its approver credential is removed and what
// that credential approved ends (revokePhonesTx). The count is every device,
// phones included.
func RevokeAllDevices(ctx context.Context, db *sql.DB, by string, now time.Time) (int64, error) {
	const op = "store.RevokeAllDevices"
	if err := validDeviceBy(by); err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	at := core.FormatTime(now)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	relays, err := liveRelayIDsTx(ctx, tx)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	if _, err := endRelayAccessTx(ctx, tx, relays, at); err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	// The phones first, with what hangs on each; the statement below then
	// ends the computers.
	phones, err := revokePhonesTx(ctx, tx, by, at)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	res, err := tx.ExecContext(ctx, `UPDATE devices SET status = CASE status WHEN ? THEN ? ELSE ? END, revoked_at = ?, revoked_by = ?
		WHERE status IN (?, ?)`, DevicePending, DeviceDenied, DeviceRevoked, at, by, DevicePending, DeviceActive)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	n += phones
	if _, err := tx.ExecContext(ctx, `UPDATE device_pairing_codes SET expires_at = ? WHERE used_at IS NULL AND expires_at > ?`,
		at, at); err != nil {
		return 0, fmt.Errorf("%s: void codes: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	return n, nil
}

// TouchDue reports whether TouchDevice at now would record d's use: d is
// active, and its last use is unrecorded or deviceTouchEvery old. The edge
// asks it of the row it read first, so a request with nothing to record never
// waits for the writer.
func (d Device) TouchDue(now time.Time) bool {
	return d.Status == DeviceActive && touchDue(d.LastUsedAt, now)
}

// touchDue is TouchDevice's and RecordDeviceBuilds' condition on a stamp: never
// written, or written at or before deviceTouchEvery ago.
func touchDue(stamp *time.Time, now time.Time) bool {
	return stamp == nil || !stamp.After(now.Add(-deviceTouchEvery))
}

// TouchDevice records the active device id's use at now, at most once every
// deviceTouchEvery: a request that finds the last use recent writes nothing.
func TouchDevice(ctx context.Context, db *sql.DB, id string, now time.Time) error {
	if _, err := db.ExecContext(ctx, `UPDATE devices SET last_used_at = ?
		WHERE id = ? AND status = ? AND (last_used_at IS NULL OR last_used_at <= ?)`,
		core.FormatTime(now), id, DeviceActive, core.FormatTime(now.Add(-deviceTouchEvery))); err != nil {
		return fmt.Errorf("store.TouchDevice: %w", err)
	}
	return nil
}

// DeviceBuildSource is a build a device reported that names no published
// release: a source build, a snapshot, or a value that does not parse as a
// release's version. The devices table records it in place of the value.
const DeviceBuildSource = "source"

// maxDeviceBuildLen bounds a recorded build (the columns' CHECK).
const maxDeviceBuildLen = 32

// ValidDeviceBuild reports whether b is a build the devices table records:
// "" (none named), DeviceBuildSource, or a published release's version in
// its one spelling, three decimal numbers without a "v" or a leading zero
// ("0.12.3"). The edge stores only these, never a header's text.
func ValidDeviceBuild(b string) bool {
	if b == "" || b == DeviceBuildSource {
		return true
	}
	if len(b) > maxDeviceBuildLen {
		return false
	}
	parts := strings.Split(b, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" || (len(p) > 1 && p[0] == '0') || len(p) > 9 {
			return false
		}
		for _, c := range p {
			if c < '0' || c > '9' {
				return false
			}
		}
	}
	return true
}

// DeviceBuilds is what one request of a paired device reported of its builds,
// each in a form ValidDeviceBuild accepts. Only what a request carried is
// recorded: Relay when HasRelay (the request was a relay's; "" is a relay
// that named none), Seam when HasSeam (the request named seam's build).
type DeviceBuilds struct {
	HasRelay bool
	Relay    string
	HasSeam  bool
	Seam     string
}

// BuildsDue reports whether RecordDeviceBuilds(b) at now would record one of
// d's builds, as TouchDue does for its use.
func (d Device) BuildsDue(b DeviceBuilds, now time.Time) bool {
	return d.Status == DeviceActive && ((b.HasRelay && touchDue(d.RelayBuildSeenAt, now)) || (b.HasSeam && touchDue(d.SeamBuildSeenAt, now)))
}

// RecordDeviceBuilds records the builds the active device id's request
// reported at now, each at most once every deviceTouchEvery, as TouchDevice
// records its use: a build recorded within the last minute is left as it is,
// whatever this request said, so a device's request rate never becomes a
// write rate. The two have a stamp each (migration 059): the relay names its
// build on every request, seam on hook requests alone. A revoked or pending
// device records nothing.
func RecordDeviceBuilds(ctx context.Context, db *sql.DB, id string, b DeviceBuilds, now time.Time) error {
	const op = "store.RecordDeviceBuilds"
	if !b.HasRelay && !b.HasSeam {
		return nil
	}
	if (b.HasRelay && !ValidDeviceBuild(b.Relay)) || (b.HasSeam && !ValidDeviceBuild(b.Seam)) {
		return fmt.Errorf("%s: %w: a build is a release's version, %q or empty", op, ErrInvalidDevice, DeviceBuildSource)
	}
	// ?5 and ?7 say which builds the request carried; a build is due when it
	// was never recorded or was recorded before ?3. Every CASE reads the row
	// as it was before this statement.
	const q = `UPDATE devices SET
		relay_build         = CASE WHEN ?5 AND (relay_build_seen_at IS NULL OR relay_build_seen_at <= ?3) THEN ?6 ELSE relay_build END,
		relay_build_seen_at = CASE WHEN ?5 AND (relay_build_seen_at IS NULL OR relay_build_seen_at <= ?3) THEN ?4 ELSE relay_build_seen_at END,
		seam_build          = CASE WHEN ?7 AND (seam_build_seen_at IS NULL OR seam_build_seen_at <= ?3) THEN ?8 ELSE seam_build END,
		seam_build_seen_at  = CASE WHEN ?7 AND (seam_build_seen_at IS NULL OR seam_build_seen_at <= ?3) THEN ?4 ELSE seam_build_seen_at END
		WHERE id = ?1 AND status = ?2 AND (
			(?5 AND (relay_build_seen_at IS NULL OR relay_build_seen_at <= ?3)) OR
			(?7 AND (seam_build_seen_at IS NULL OR seam_build_seen_at <= ?3)))`
	if _, err := db.ExecContext(ctx, q, id, DeviceActive, core.FormatTime(now.Add(-deviceTouchEvery)), core.FormatTime(now),
		b.HasRelay, b.Relay, b.HasSeam, b.Seam); err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	return nil
}

// DeviceCounts are the devices by kind and state, for doctor.
type DeviceCounts struct {
	// Relays and Keys are the active computers, and Pending the computers'
	// pairings that wait for the owner's passkey.
	Relays, Keys, Pending int
	// Phones are the active phones, and PhonesPending the phones that wait
	// for the terminal step: never part of Pending, which a passkey answers.
	Phones, PhonesPending int
}

// CountDevices counts the active devices by kind and the pending ones still
// before their deadline at now, computers and phones apart.
func CountDevices(ctx context.Context, db *sql.DB, now time.Time) (DeviceCounts, error) {
	var c DeviceCounts
	if err := db.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(status = ?1 AND kind = ?2), 0), COALESCE(SUM(status = ?1 AND kind = ?3), 0),
		COALESCE(SUM(status = ?4 AND pending_until > ?5 AND kind <> ?6), 0),
		COALESCE(SUM(status = ?1 AND kind = ?6), 0),
		COALESCE(SUM(status = ?4 AND pending_until > ?5 AND kind = ?6), 0) FROM devices`,
		DeviceActive, DeviceRelayKind, DeviceKeyKind, DevicePending, core.FormatTime(now), DevicePhoneKind).Scan(
		&c.Relays, &c.Keys, &c.Pending, &c.Phones, &c.PhonesPending); err != nil {
		return DeviceCounts{}, fmt.Errorf("store.CountDevices: %w", err)
	}
	return c, nil
}
