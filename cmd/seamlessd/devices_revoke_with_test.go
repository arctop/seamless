package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/store"
)

// rwKeyDevice pairs a key device of name that the phone approved.
func rwKeyDevice(t *testing.T, r *pairPhTerminalRig, name string, phone store.Phone) store.Device {
	t.Helper()
	ctx := context.Background()
	code, _, err := store.MintPairingCode(ctx, r.db, store.DeviceByTerminal, r.now)
	require.NoError(t, err)
	d, err := store.PairDevice(ctx, r.db, code, store.NewDevice{Kind: store.DeviceKeyKind, Name: name,
		Fingerprint: store.ApproverKeyFingerprint([]byte(name)), SecretHash: devices.KeyHash(name), Pending: true}, r.now)
	require.NoError(t, err)
	cred, err := store.PhoneApprover(ctx, r.db, phone.ID)
	require.NoError(t, err)
	d, err = store.ApproveDeviceByPhone(ctx, r.db, d.ID, d.Fingerprint, cred.ID, phone.ID, r.now)
	require.NoError(t, err)
	return d
}

// A phone goes at once. The computers it had approved are named after that, and
// the answer decides them: Enter and yes revoke them, anything else, an input
// that ends and a terminal that is none leave them, and say how to go on.
func TestDevicesRevoke_AsksAboutTheComputersAPhoneApproved(t *testing.T) {
	for name, c := range map[string]struct {
		args        []string
		typed       string
		interactive bool
		gone        bool
	}{
		"enter":                          {nil, "\n", true, true},
		"yes":                            {nil, "Yes\n", true, true},
		"no":                             {nil, "n\n", true, false},
		"another word":                   {nil, "what\n", true, false},
		"the input ends":                 {nil, "", true, false},
		"no terminal":                    {nil, "y\n", false, false},
		"the flag, and nothing is asked": {[]string{"--with-approved"}, "n\n", true, true},
		"the flag without a terminal":    {[]string{"--with-approved"}, "", false, true},
	} {
		t.Run(name, func(t *testing.T) {
			r := pairPhNewTerminalRig(t)
			ctx := context.Background()
			phone, code := r.begin(t, "phone-one", "203.0.113.7")
			_, err := r.run(code, "y\n", true)
			require.NoError(t, err)
			ci, desk := rwKeyDevice(t, r, "example-ci", phone), rwKeyDevice(t, r, "example-desk", phone)
			revoke := func(typed string, interactive bool, args ...string) (string, error) {
				cmd, err := parseDevices(append([]string{"revoke"}, args...))
				require.NoError(t, err)
				var out bytes.Buffer
				cmd.tty = unlockTerminal{in: strings.NewReader(typed), out: &out, interactive: interactive}
				err = cmd.run(ctx, r.db, r.cfg, &out)
				return out.String(), err
			}
			said, err := revoke(c.typed, c.interactive, append(c.args, "phone-one")...)
			require.NoError(t, err)
			first, rest, _ := strings.Cut(said, "\n")
			require.Contains(t, first, "Revoked phone phone-one ("+phone.ID+")")
			for _, d := range []store.Device{ci, desk} {
				require.Contains(t, rest, d.Name+" (key device, "+d.ID+"), paired "+deviceDay(d.EnrolledAt)+", not seen yet")
			}
			asked := c.interactive && len(c.args) == 0
			require.Equal(t, asked, strings.Contains(rest, "Revoke them too [Y/n]: "))
			want := store.DeviceActive
			if c.gone {
				want = store.DeviceRevoked
			}
			for id, status := range map[string]string{phone.ID: store.DeviceRevoked, ci.ID: want, desk.ID: want} {
				d, err := store.DeviceByID(ctx, r.db, id)
				require.NoError(t, err)
				require.Equal(t, status, d.Status)
			}
			again := "seamlessd devices revoke " + phone.ID + " --with-approved"
			if c.gone {
				require.Contains(t, rest, "Revoked example-ci ("+ci.ID+")")
				require.NotContains(t, rest, again)
				_, err = revoke("", false, phone.ID)
				require.ErrorIs(t, err, store.ErrDeviceEnded, "nothing is left")
				return
			}
			// The command it names finishes the job, though the phone has ended.
			require.Contains(t, rest, again)
			said, err = revoke("", false, phone.ID, "--with-approved")
			require.NoError(t, err)
			require.Contains(t, said, "That phone had ended before.")
			require.Contains(t, said, "Revoked example-desk ("+desk.ID+")")
		})
	}
}

func TestParseDevices_Revoke(t *testing.T) {
	for _, ok := range [][]string{{"revoke", "phone-one", "--with-approved"}, {"revoke", "--with-approved", "phone-one"}} {
		cmd, err := parseDevices(ok)
		require.NoError(t, err)
		require.Equal(t, devicesCmd{verb: "revoke", ref: "phone-one", withApproved: true}, cmd)
	}
	for _, bad := range [][]string{{"revoke"}, {"revoke", "--with-approved"}, {"revoke", "a", "b"}, {"revoke", ""}, {"revoke", "a", "--yes"}} {
		_, err := parseDevices(bad)
		require.Error(t, err, "%v", bad)
	}
}
