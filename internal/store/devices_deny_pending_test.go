package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// DenyPendingDevice ends a pairing that waits and nothing else: a device that
// was approved before the write stays paired, and an ended one stays as it
// ended.
func TestDenyPendingDevice_OnlyWhileItWaits(t *testing.T) {
	ctx := context.Background()
	db := deviceDB(t)
	pair := func(nd NewDevice) Device {
		code, _, err := MintPairingCode(ctx, db, DeviceByConsole, deviceT0)
		require.NoError(t, err)
		d, err := PairDevice(ctx, db, code, nd, deviceT0)
		require.NoError(t, err)
		return d
	}

	waits := pair(deviceRelay("example-laptop", "relay-key-1", true))
	_, err := DenyPendingDevice(ctx, db, waits.ID, "someone", deviceT0)
	require.ErrorIs(t, err, ErrInvalidDevice)
	denied, err := DenyPendingDevice(ctx, db, waits.ID, DeviceByPhone, deviceT0.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, DeviceDenied, denied.Status)
	require.Equal(t, DeviceByPhone, denied.RevokedBy)
	_, err = DenyPendingDevice(ctx, db, waits.ID, DeviceByPhone, deviceT0.Add(2*time.Minute))
	require.ErrorIs(t, err, ErrDeviceEnded, "a denial works once")

	approved := pair(deviceRelay("example-ci", "relay-key-2", true))
	_, err = ApproveDevice(ctx, db, approved.ID, approved.Fingerprint, "01PASSKEY", deviceT0)
	require.NoError(t, err)
	_, err = DenyPendingDevice(ctx, db, approved.ID, DeviceByPhone, deviceT0.Add(time.Minute))
	require.ErrorIs(t, err, ErrDeviceEnded, "one approved in between stays paired")
	still, err := DeviceByID(ctx, db, approved.ID)
	require.NoError(t, err)
	require.Equal(t, DeviceActive, still.Status)

	_, err = DenyPendingDevice(ctx, db, "01NOSUCHDEVICE", DeviceByPhone, deviceT0)
	require.ErrorIs(t, err, ErrDeviceNotFound)
}
