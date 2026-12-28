package devices

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// withPair pairs a computer of name that phone approved, or the owner's
// passkey when phone is "".
func withPair(t *testing.T, f *pairPhFixture, name, phone string) store.Device {
	t.Helper()
	ctx := context.Background()
	code, _, err := store.MintPairingCode(ctx, f.db, store.DeviceByConsole, f.pairNow())
	require.NoError(t, err)
	secret := KeyHash("secret of " + name)
	d, err := store.PairDevice(ctx, f.db, code, store.NewDevice{Kind: store.DeviceKeyKind, Name: name,
		Fingerprint: store.ApproverKeyFingerprint([]byte(name)), SecretHash: secret, Pending: true}, f.pairNow())
	require.NoError(t, err)
	if phone == "" {
		d, err = store.ApproveDevice(ctx, f.db, d.ID, d.Fingerprint, "01PASSKEY", f.pairNow())
	} else {
		cred, credErr := store.PhoneApprover(ctx, f.db, phone)
		require.NoError(t, credErr)
		d, err = store.ApproveDeviceByPhone(ctx, f.db, d.ID, d.Fingerprint, cred.ID, phone, f.pairNow())
	}
	require.NoError(t, err)
	return d
}

func withNames(list []store.Device) []string {
	out := []string{}
	for _, d := range list {
		out = append(out, d.Name)
	}
	return out
}

func withStatus(t *testing.T, f *pairPhFixture, d store.Device) string {
	t.Helper()
	got, err := store.DeviceByID(context.Background(), f.db, d.ID)
	require.NoError(t, err)
	return got.Status
}

// A phone's revocation takes the computers named with it, tells which others it
// had let in, and touches nothing else. Each is recorded as a revocation of its
// own.
func TestRevokeWith_ThePhoneAndTheComputersNamed(t *testing.T) {
	f := pairPhNewFixture(t)
	ctx := context.Background()
	_, phone := f.paired(t, "phone-one")
	_, other := f.paired(t, "phone-two")
	gone, stays := withPair(t, f, "example-ci", phone.ID), withPair(t, f, "example-desk", phone.ID)
	others, desk := withPair(t, f, "example-other", other.ID), withPair(t, f, "example-mine", "")

	// A computer another phone let in, one no phone did, or none at all: the
	// whole call is refused, the phone's own revocation too.
	for _, foreign := range []string{others.ID, desk.ID, "01NOSUCHDEVICE", phone.ID, ""} {
		_, err := f.svc.RevokeWith(ctx, phone.ID, store.DeviceByConsole, []string{gone.ID, foreign})
		require.ErrorIs(t, err, ErrNotThatPhones, "%q", foreign)
	}
	require.Equal(t, store.DeviceActive, withStatus(t, f, phone.Device))
	require.Equal(t, store.DeviceActive, withStatus(t, f, gone))

	out, err := f.svc.RevokeWith(ctx, phone.ID, store.DeviceByConsole, []string{gone.ID, gone.ID})
	require.NoError(t, err)
	require.Equal(t, store.DeviceRevoked, out.Device.Status)
	require.False(t, out.Ended)
	require.Equal(t, []string{"example-ci"}, withNames(out.With))
	require.Equal(t, []string{"example-desk"}, withNames(out.Left))
	require.Equal(t, store.DeviceRevoked, withStatus(t, f, gone))
	for _, d := range []store.Device{stays, others, desk, other.Device} {
		require.Equal(t, store.DeviceActive, withStatus(t, f, d), d.Name)
	}
	evs, err := f.rec.ByKinds(ctx, []core.EventKind{EventRevoked}, "", "", 10)
	require.NoError(t, err)
	ids := []string{}
	for _, e := range evs {
		ids = append(ids, e.ItemID)
	}
	require.ElementsMatch(t, []string{phone.ID, gone.ID}, ids)

	// Later, with the phone long ended: the rest, and then there is no more.
	out, err = f.svc.RevokeWith(ctx, phone.ID, store.DeviceByConsole, []string{stays.ID})
	require.NoError(t, err)
	require.True(t, out.Ended)
	require.Equal(t, []string{"example-desk"}, withNames(out.With))
	require.Empty(t, out.Left)
	_, err = f.svc.RevokeWith(ctx, phone.ID, store.DeviceByConsole, nil)
	require.ErrorIs(t, err, store.ErrDeviceEnded)
}

// A computer is revoked as before, and names nothing that goes with it.
func TestRevokeWith_AComputerAlone(t *testing.T) {
	f := pairPhNewFixture(t)
	ctx := context.Background()
	_, phone := f.paired(t, "phone-one")
	one, two := withPair(t, f, "example-ci", phone.ID), withPair(t, f, "example-desk", phone.ID)
	_, err := f.svc.RevokeWith(ctx, one.ID, store.DeviceByConsole, []string{two.ID})
	require.ErrorIs(t, err, ErrNotThatPhones)
	out, err := f.svc.RevokeWith(ctx, one.ID, store.DeviceByConsole, nil)
	require.NoError(t, err)
	require.Equal(t, store.DeviceRevoked, out.Device.Status)
	require.Empty(t, out.With)
	require.Empty(t, out.Left)
	require.Equal(t, store.DeviceActive, withStatus(t, f, two))
	require.Equal(t, store.DeviceActive, withStatus(t, f, phone.Device))
}
