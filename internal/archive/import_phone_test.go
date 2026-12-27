package archive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
)

// pairPhImportPhone records a phone of name waiting in db at now, from addr,
// and returns its row and its code. The keys are stand-ins of the right
// shape: the store checks their form, and internal/devices verifies real ones.
func pairPhImportPhone(t *testing.T, db *sql.DB, name, addr string, now time.Time) (store.Phone, string) {
	t.Helper()
	point := func(role string) []byte {
		b := make([]byte, 65)
		b[0] = 0x04
		x, y := sha256.Sum256([]byte("x:"+role+name)), sha256.Sum256([]byte("y:"+role+name))
		copy(b[1:], x[:])
		copy(b[33:], y[:])
		return b
	}
	transport, approver := point("transport:"), point("approver:")
	p, code, err := store.BeginPhonePairing(context.Background(), db, store.NewPhone{Name: name,
		TransportKey: append([]byte("spki:"), transport...), TransportPoint: transport,
		ApproverKey: approver, ApproverSPKI: append([]byte("spki:"), approver...),
		From: addr, AppID: "com.example.owner", AppVersion: "1.2.3", AppSecurity: store.PhoneSecurityStrongBox}, now)
	require.NoError(t, err)
	return p, code
}

// A phone is a device the snapshot holds as it stood, and its approver key a
// credential that came back with it: a fresh restore revokes every phone,
// paired or waiting, removes each one's key, and says so apart from the
// computers, since a phone pairs again in its own way.
func TestImport_FreshRevokesRestoredPhones(t *testing.T) {
	ctx := context.Background()
	src := seedIndexed(t, specA)
	srcDB, err := store.Open(filepath.Join(src, DBName))
	require.NoError(t, err)
	now := time.Now().UTC()
	laptop := pairImportDevice(t, srcDB, "example-laptop", now)
	shown, code := pairPhImportPhone(t, srcDB, "phone-one", "203.0.113.7", now)
	paired, cred, err := store.ActivatePhone(ctx, srcDB, code, shown, now)
	require.NoError(t, err)
	require.Equal(t, store.DeviceActive, paired.Status)
	waiting, waitingCode := pairPhImportPhone(t, srcDB, "phone-two", "203.0.113.8", now)
	require.NoError(t, srcDB.Close())

	dst := filepath.Join(t.TempDir(), "restored")
	rep, err := Import(ctx, ImportOptions{DataDir: dst, Src: bytes.NewReader(exportOf(t, src))})
	require.NoError(t, err)
	said := func(words string) bool {
		return slices.ContainsFunc(rep.Warnings, func(w string) bool { return strings.Contains(w, words) })
	}
	require.True(t, said("revoked the 1 paired device(s) this backup held: pair each computer again"), "%v", rep.Warnings)
	require.True(t, said("revoked the 2 phone(s) this backup held, each with its approver key"), "%v", rep.Warnings)
	require.True(t, said("seamlessd devices phone"), "%v", rep.Warnings)
	require.False(t, said("approver credential(s)"), "a phone's key is no passkey and no Touch ID key to check: %v", rep.Warnings)

	dstDB, err := store.Open(filepath.Join(dst, DBName))
	require.NoError(t, err)
	t.Cleanup(func() { _ = dstDB.Close() })
	got, err := store.PhoneByID(ctx, dstDB, paired.ID)
	require.NoError(t, err)
	require.Equal(t, store.DeviceRevoked, got.Status, "no paired phone survives a restore")
	require.Equal(t, store.DeviceByRestore, got.RevokedBy)
	got, err = store.PhoneByID(ctx, dstDB, waiting.ID)
	require.NoError(t, err)
	require.Equal(t, store.DeviceDenied, got.Status, "nor one that waited")
	require.Equal(t, store.DeviceByRestore, got.RevokedBy)

	_, err = store.PhoneApprover(ctx, dstDB, paired.ID)
	require.ErrorIs(t, err, store.ErrApproverNotFound, "its approver key is removed with it")
	_, err = store.ApproverByID(ctx, dstDB, cred.ID)
	require.ErrorIs(t, err, store.ErrApproverNotFound)
	keys, err := store.PhoneApprovers(ctx, dstDB)
	require.NoError(t, err)
	require.Empty(t, keys, "no phone's key is left enrolled")

	_, err = store.PhoneByCode(ctx, dstDB, waitingCode, time.Now())
	require.ErrorIs(t, err, store.ErrPhoneCode, "a code from the snapshot names no phone after it")
	_, _, err = store.ActivatePhone(ctx, dstDB, waitingCode, waiting, time.Now())
	require.Error(t, err, "and pairs none")
	_, err = store.PhoneApprover(ctx, dstDB, waiting.ID)
	require.ErrorIs(t, err, store.ErrApproverNotFound)

	computer, err := store.DeviceByID(ctx, dstDB, laptop.ID)
	require.NoError(t, err)
	require.Equal(t, store.DeviceRevoked, computer.Status, "the computers end as before")
}

// With no phone in the backup the report reads as it did.
func TestImport_FreshSaysNothingOfPhonesWithoutOne(t *testing.T) {
	ctx := context.Background()
	src := seedIndexed(t, specA)
	srcDB, err := store.Open(filepath.Join(src, DBName))
	require.NoError(t, err)
	pairImportDevice(t, srcDB, "example-laptop", time.Now().UTC())
	require.NoError(t, srcDB.Close())

	rep, err := Import(ctx, ImportOptions{DataDir: filepath.Join(t.TempDir(), "restored"), Src: bytes.NewReader(exportOf(t, src))})
	require.NoError(t, err)
	require.Contains(t, rep.Warnings,
		"revoked the 1 paired device(s) this backup held: pair each computer again from the console's Devices page")
	require.False(t, slices.ContainsFunc(rep.Warnings, func(w string) bool { return strings.Contains(w, "phone") }), "%v", rep.Warnings)
}
