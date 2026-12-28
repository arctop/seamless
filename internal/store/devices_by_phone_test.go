package store

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// byPhonePair pairs a computer: waiting for the owner, or by its code alone.
func byPhonePair(t *testing.T, db *sql.DB, d NewDevice) Device {
	t.Helper()
	code, _, err := MintPairingCode(context.Background(), db, DeviceByConsole, deviceT0)
	require.NoError(t, err)
	out, err := PairDevice(context.Background(), db, code, d, deviceT0)
	require.NoError(t, err)
	return out
}

// Which phone approved a computer outlives the phone: its key goes with it,
// and the computer keeps its name for the owner who looks later.
func TestApproveDeviceByPhone_KeepsThePhoneAfterItEnded(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	phone, cred := pairPhActive(t, db, "phone-one", "one", deviceT0)
	waits := byPhonePair(t, db, deviceKeyed("example-ci", "keyA", true))
	inPlace := byPhonePair(t, db, deviceRelay("example-laptop", "relayB", false))
	desk := byPhonePair(t, db, deviceRelay("example-desk", "relayC", true))
	require.Empty(t, waits.ApprovedByPhone)

	got, err := ApproveDeviceByPhone(ctx, db, waits.ID, waits.Fingerprint, cred.ID, phone.ID, deviceT0)
	require.NoError(t, err)
	require.Equal(t, [3]string{DeviceActive, cred.ID, phone.ID}, [3]string{got.Status, got.ApprovedBy, got.ApprovedByPhone})
	got, err = ApproveDeviceInPlaceByPhone(ctx, db, inPlace.ID, inPlace.Fingerprint, cred.ID, phone.ID)
	require.NoError(t, err)
	require.Equal(t, [2]string{cred.ID, phone.ID}, [2]string{got.ApprovedBy, got.ApprovedByPhone})
	got, err = ApproveDevice(ctx, db, desk.ID, desk.Fingerprint, "01PASSKEY", deviceT0)
	require.NoError(t, err)
	require.Empty(t, got.ApprovedByPhone, "a passkey's approval names no phone")

	_, err = RevokeDevice(ctx, db, phone.ID, DeviceByPhone, deviceT0.Add(time.Minute))
	require.NoError(t, err)
	list, err := ListDevices(ctx, db)
	require.NoError(t, err)
	kept := map[string]string{}
	for _, d := range list {
		require.Equal(t, DeviceActive, d.Status, "a computer stays paired")
		kept[d.Name] = d.ApprovedByPhone
	}
	require.Equal(t, map[string]string{"example-ci": phone.ID, "example-laptop": phone.ID, "example-desk": ""}, kept)
}

// A proof that was checked a moment before the revocation approves nothing
// after it, and a credential is taken as its own phone's alone.
func TestApproveDeviceByPhone_OnlyWhileThePhoneIsPaired(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	phone, cred := pairPhActive(t, db, "phone-one", "one", deviceT0)
	other, _ := pairPhActive(t, db, "phone-two", "two", deviceT0)
	waits := byPhonePair(t, db, deviceKeyed("example-ci", "keyA", true))
	inPlace := byPhonePair(t, db, deviceRelay("example-laptop", "relayB", false))
	refused := func(phoneID string) {
		t.Helper()
		_, err := ApproveDeviceByPhone(ctx, db, waits.ID, waits.Fingerprint, cred.ID, phoneID, deviceT0)
		require.ErrorIs(t, err, ErrDeviceNotPending)
		_, err = ApproveDeviceInPlaceByPhone(ctx, db, inPlace.ID, inPlace.Fingerprint, cred.ID, phoneID)
		require.ErrorIs(t, err, ErrDeviceNotCodeOnly)
		d, err := DeviceByID(ctx, db, waits.ID)
		require.NoError(t, err)
		require.Equal(t, DevicePending, d.Status)
	}
	refused(other.ID)
	_, err := RevokeDevice(ctx, db, phone.ID, DeviceByTerminal, deviceT0)
	require.NoError(t, err)
	refused(phone.ID)
}

// Migration 084 finds the phone of what a paired phone had approved before it,
// and names none for the rest.
func TestMigration084_NamesThePhoneOfWhatItApproved(t *testing.T) {
	ctx := context.Background()
	db := openPartialDB(t, 84)
	at := core.FormatTime(deviceT0)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	for _, c := range [][3]string{{"01CREDPHONE", "phone", "01PHONE"}, {"01CREDPASSKEY", "passkey", ""}} {
		exec(`INSERT INTO approver_credentials (id, kind, credential_id, public_key, alg, name, added_at, added_by, device_id)
			VALUES (?, ?, ?, ?, -7, 'example', ?, 'terminal', ?)`, c[0], c[1], []byte(c[0]), pairPhPoint(c[0]), at, c[2])
	}
	want := map[string]string{"01CREDPHONE": "01PHONE", "01CREDPASSKEY": "", "01CREDGONE": "", "": ""}
	for by := range want {
		exec(`INSERT INTO devices (id, kind, name, status, fingerprint, secret_hash, code_id, created_at, pending_until, enrolled_at, approved_by)
			VALUES (?, 'key', ?, 'active', 'SHA256:x', ?, '01CODE', ?, ?, ?, ?)`, "01DEV"+by, "example"+by, deviceHash(by), at, at, at, by)
	}
	require.NoError(t, migrate(db, migrationList()))
	list, err := ListDevices(ctx, db)
	require.NoError(t, err)
	got := map[string]string{}
	for _, d := range list {
		got[d.ApprovedBy] = d.ApprovedByPhone
	}
	require.Equal(t, want, got)
}
