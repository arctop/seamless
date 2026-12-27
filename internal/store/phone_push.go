package store

// Where the paired phones are woken (migration 083; plan:phone-app). A phone
// has at most one registration, and only while it is active: a row is written
// for an active phone alone, read for an active phone alone, and removed in
// the transaction that revokes the phone (endPhoneAccessTx). internal/push
// judges what a phone registers and says what became of a push; this file
// keeps both and judges neither.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// PhonePush is one phone's registration. Its endpoint and auth are secrets,
// so it prints, logs and marshals as its id, phone and kind.
type PhonePush struct {
	DeviceID string
	// ID is the registration's own: new with each address a phone registers.
	ID, Kind, Endpoint, P256dh, Auth string
	// Cursor is the last signal dealt with for this phone, '' before the first.
	Cursor    string
	CreatedAt time.Time
	// Last is the newest push, zero before the first.
	Last PhonePushResult
}

// PhonePushResult is what became of one push, in internal/push's fixed words.
type PhonePushResult struct {
	At      time.Time
	Outcome string
	Status  int
	Why     string
}

func (p PhonePush) String() string {
	return fmt.Sprintf("push registration %s of phone %s (%s)", p.ID, p.DeviceID, p.Kind)
}

// GoString says no more than String does.
func (p PhonePush) GoString() string { return p.String() }

// LogValue says no more than String does.
func (p PhonePush) LogValue() slog.Value { return slog.StringValue(p.String()) }

// MarshalJSON says no more than String does.
func (p PhonePush) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"id": p.ID, "device": p.DeviceID, "kind": p.Kind})
}

// activePhone is the condition every read and every registration carries: the
// SQL expression id names a phone that is active.
func activePhone(id string) string {
	return `EXISTS (SELECT 1 FROM devices d WHERE d.id = ` + id + ` AND d.kind = '` + DevicePhoneKind + `' AND d.status = '` + DeviceActive + `')`
}

// RegisterPhonePush keeps reg (its DeviceID, Kind, Endpoint, P256dh and Auth)
// as its phone's registration at now, in place of the one the phone had, whose
// cursor stays. The same registration again changes nothing, and changed is
// false: an app registers at every start. A phone that is not active, one
// revoked a moment ago included, is ErrDeviceNotFound, and nothing is written.
func RegisterPhonePush(ctx context.Context, db *sql.DB, reg PhonePush, now time.Time) (changed bool, err error) {
	const op = "store.RegisterPhonePush"
	id, err := core.NewID()
	if err != nil {
		return false, fmt.Errorf("%s: %w", op, err)
	}
	// One statement: the phone is active when the row is written, or there is
	// none.
	res, err := db.ExecContext(ctx, `INSERT INTO phone_push (device_id, id, kind, endpoint, p256dh, auth, created_at)
		SELECT ?, ?, ?, ?, ?, ?, ? WHERE `+activePhone("?")+`
		ON CONFLICT (device_id) DO UPDATE SET id = excluded.id, kind = excluded.kind, endpoint = excluded.endpoint,
			p256dh = excluded.p256dh, auth = excluded.auth, created_at = excluded.created_at,
			last_at = NULL, last_outcome = '', last_status = 0, last_why = ''
		WHERE (phone_push.kind, phone_push.endpoint, phone_push.p256dh, phone_push.auth) IS NOT (excluded.kind, excluded.endpoint, excluded.p256dh, excluded.auth)`,
		reg.DeviceID, id, reg.Kind, reg.Endpoint, reg.P256dh, reg.Auth, core.FormatTime(now), reg.DeviceID)
	if err != nil {
		return false, fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("%s: %w", op, err)
	}
	if n > 0 {
		return true, nil
	}
	// Nothing written: the phone had just this registration, or is not active.
	// A phone that ended never becomes active again, so this read cannot say
	// yes for one the statement refused.
	var active bool
	if err := db.QueryRowContext(ctx, `SELECT `+activePhone("?"), reg.DeviceID).Scan(&active); err != nil {
		return false, fmt.Errorf("%s: %w", op, err)
	}
	if !active {
		return false, fmt.Errorf("%s: %w", op, ErrDeviceNotFound)
	}
	return false, nil
}

const phonePushColumns = `device_id, id, kind, endpoint, p256dh, auth, cursor, created_at, last_at, last_outcome, last_status, last_why`

// PhonePushes lists the registration of every active phone, by device id.
func PhonePushes(ctx context.Context, db *sql.DB) ([]PhonePush, error) {
	const op = "store.PhonePushes"
	rows, err := db.QueryContext(ctx, `SELECT `+phonePushColumns+` FROM phone_push WHERE `+
		activePhone("phone_push.device_id")+` ORDER BY device_id`)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	var out []PhonePush
	for rows.Next() {
		p, err := scanPhonePush(rows)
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

// PhonePushOf returns the registration of the active phone deviceID; ok is
// false when it has none, or is no active phone.
func PhonePushOf(ctx context.Context, db *sql.DB, deviceID string) (reg PhonePush, ok bool, err error) {
	reg, err = scanPhonePush(db.QueryRowContext(ctx, `SELECT `+phonePushColumns+` FROM phone_push WHERE device_id = ? AND `+
		activePhone("phone_push.device_id"), deviceID))
	if errors.Is(err, sql.ErrNoRows) {
		return PhonePush{}, false, nil
	}
	if err != nil {
		return PhonePush{}, false, fmt.Errorf("store.PhonePushOf: %w", err)
	}
	return reg, true, nil
}

func scanPhonePush(row interface{ Scan(...any) error }) (PhonePush, error) {
	var (
		p       PhonePush
		created string
		last    sql.NullString
	)
	if err := row.Scan(&p.DeviceID, &p.ID, &p.Kind, &p.Endpoint, &p.P256dh, &p.Auth, &p.Cursor, &created, &last,
		&p.Last.Outcome, &p.Last.Status, &p.Last.Why); err != nil {
		return PhonePush{}, err
	}
	var err error
	if p.CreatedAt, err = core.ParseTime(created); err != nil {
		return PhonePush{}, fmt.Errorf("created_at: %w", err)
	}
	if p.Last.At, err = nullTime(last); err != nil {
		return PhonePush{}, fmt.Errorf("last_at: %w", err)
	}
	return p, nil
}

// The writes about a push that was sent. Each names the registration it was
// sent to, and does nothing, with no error, when that one is gone: revoked with
// its phone, forgotten, or replaced by another address meanwhile.

// AdvancePhonePush sets the cursor of registration id.
func AdvancePhonePush(ctx context.Context, db *sql.DB, id, cursor string) error {
	return writePhonePush(ctx, db, "store.AdvancePhonePush", `UPDATE phone_push SET cursor = ? WHERE id = ?`, cursor, id)
}

// RecordPhonePush keeps res as what became of the newest push to registration
// id.
func RecordPhonePush(ctx context.Context, db *sql.DB, id string, res PhonePushResult) error {
	return writePhonePush(ctx, db, "store.RecordPhonePush",
		`UPDATE phone_push SET last_at = ?, last_outcome = ?, last_status = ?, last_why = ? WHERE id = ?`,
		core.FormatTime(res.At), res.Outcome, res.Status, res.Why, id)
}

// DeletePhonePush removes registration id: its address is no more.
func DeletePhonePush(ctx context.Context, db *sql.DB, id string) error {
	return writePhonePush(ctx, db, "store.DeletePhonePush", `DELETE FROM phone_push WHERE id = ?`, id)
}

// ForgetPhonePush removes the registration of the phone deviceID, if it has
// one: that phone asked for it.
func ForgetPhonePush(ctx context.Context, db *sql.DB, deviceID string) error {
	return writePhonePush(ctx, db, "store.ForgetPhonePush", `DELETE FROM phone_push WHERE device_id = ?`, deviceID)
}

func writePhonePush(ctx context.Context, db *sql.DB, op, q string, args ...any) error {
	if _, err := db.ExecContext(ctx, q, args...); err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	return nil
}
