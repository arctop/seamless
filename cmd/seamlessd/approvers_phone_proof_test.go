package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// `seamlessd approvers` and doctor on a paired phone's key (plan:phone-app,
// step A5): they say what it is where one is paired, count it as nothing it
// is not, and with no phone paired they read as they always did.

// proofCmdConfig is a config with the phones feature as given: on needs a
// daemon that serves TLS itself (phonesOn).
func proofCmdConfig(phones, keptOut bool) config.Config {
	cfg := config.Defaults()
	cfg.Addr = "127.0.0.1:9123"
	cfg.PeerAuth.ForceLocked = []string{"example-finance"}
	if phones {
		cfg.Features.Phones = true
		cfg.TLS.CertFile, cfg.TLS.KeyFile = "/opt/seamless/etc/cert.pem", "/opt/seamless/etc/key.pem"
	}
	cfg.Phones.KeepOutOfLockedProjects = keptOut
	return cfg
}

// proofCmdPoint is a stand-in for an uncompressed P-256 point made of seed:
// the store records a phone's keys and never verifies with them.
func proofCmdPoint(seed string) []byte {
	b := make([]byte, 65)
	b[0] = 0x04
	sum := sha256.Sum256([]byte(seed))
	copy(b[1:], sum[:])
	copy(b[33:], sum[:])
	return b
}

// proofCmdPairPhone pairs a phone as the terminal step does.
func proofCmdPairPhone(t *testing.T, db *sql.DB, name string, now time.Time) (store.Phone, store.ApproverCredential) {
	t.Helper()
	ctx := context.Background()
	transport, approver := proofCmdPoint("transport:"+name), proofCmdPoint("approver:"+name)
	p, code, err := store.BeginPhonePairing(ctx, db, store.NewPhone{Name: name, TransportKey: append([]byte("spki:"), transport...),
		TransportPoint: transport, ApproverKey: approver, ApproverSPKI: append([]byte("spki:"), approver...), From: "203.0.113.7",
		AppID: "com.example.owner", AppVersion: "1.0.0", AppSecurity: store.PhoneSecurityTEE}, now)
	require.NoError(t, err)
	active, cred, err := store.ActivatePhone(ctx, db, code, p, now)
	require.NoError(t, err)
	return active, cred
}

func TestApproversList_SaysWhatAPairedPhonesKeyIs(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	run := func(cfg config.Config, args ...string) (string, error) {
		var out bytes.Buffer
		err := approvers(ctx, db, cfg, &out, args, now)
		return out.String(), err
	}
	off, on, kept := proofCmdConfig(false, false), proofCmdConfig(true, false), proofCmdConfig(true, true)

	// No phone paired: the list reads the same with the feature on as off.
	plain, err := run(off, "list")
	require.NoError(t, err)
	require.Contains(t, plain, "No approver credentials are enrolled")
	same, err := run(on, "list")
	require.NoError(t, err)
	require.Equal(t, plain, same)
	plainJSON, err := run(off, "list", "--json")
	require.NoError(t, err)
	sameJSON, err := run(on, "list", "--json")
	require.NoError(t, err)
	require.Equal(t, plainJSON, sameJSON)

	phone, cred := proofCmdPairPhone(t, db, "phone-one", now)

	// The feature off: not a word of it, whatever the table holds.
	stillPlain, err := run(off, "list")
	require.NoError(t, err)
	require.Equal(t, plain, stillPlain)
	stillJSON, err := run(off, "list", "--json")
	require.NoError(t, err)
	require.Equal(t, plainJSON, stillJSON)

	// On: the key is listed apart, with what it is and how it ends.
	out, err := run(on, "list")
	require.NoError(t, err)
	require.Contains(t, out, plain, "the list of passkeys and Touch ID keys is what it was")
	require.Contains(t, out, "\nPaired phones' keys (1):\n")
	require.Contains(t, out, cred.ID+"  phone    \"phone-one\"  key "+store.ApproverKeyFingerprint(cred.PublicKey)+"  phone "+phone.ID)
	require.Contains(t, out, "by the terminal step that paired it, never used")
	require.Contains(t, out, "It approves what waits on Home from its own phone, with a fingerprint each time. "+
		"It is no way to sign in to the console, change a lock, restore a backup, sign a warrant or enroll a key.")
	require.Contains(t, out, "It ends with its phone: `seamlessd devices revoke <id|name>`, run as the daemon's account, "+
		"or Revoke on the console's Devices page.")
	require.NotContains(t, out, "keeps phones away")
	keptOut, err := run(kept, "list")
	require.NoError(t, err)
	require.Contains(t, keptOut, "This server keeps phones away from locked projects (phones.keep_out_of_locked_projects): "+
		"a phone approves nothing that opens one and unlocks none.")

	asJSON, err := run(on, "list", "--json")
	require.NoError(t, err)
	var got struct {
		Approvers []approverJSON `json:"approvers"`
		Phones    []phoneKeyJSON `json:"phones"`
	}
	require.NoError(t, json.Unmarshal([]byte(asJSON), &got))
	require.Empty(t, got.Approvers, "a phone's key is not among the approvers that enroll here")
	require.Len(t, got.Phones, 1)
	require.Equal(t, phoneKeyJSON{ID: cred.ID, Kind: store.ApproverPhone, Name: "phone-one",
		Fingerprint: store.ApproverKeyFingerprint(cred.PublicKey), Device: phone.ID, AddedAt: got.Phones[0].AddedAt,
		AddedBy: store.AddedByTerminal}, got.Phones[0])

	// It is not removed by itself: the answer names the command that
	// revokes its phone, and the key stays.
	_, err = run(on, "remove", cred.ID)
	require.ErrorIs(t, err, store.ErrApproverOfPhone)
	require.ErrorContains(t, err, "Run `seamlessd devices revoke "+phone.ID+"` as the daemon's account")
	_, err = store.ApproverByID(ctx, db, cred.ID)
	require.NoError(t, err)

	// No code enrolls the kind.
	_, err = run(on, "enroll-code", "phone", "--key", store.ApproverKeyFingerprint(cred.PublicKey))
	require.ErrorContains(t, err, `invalid kind "phone"`)

	// A reset revokes the phone with its key, and says so.
	reset, err := run(on, "reset", "--yes")
	require.NoError(t, err)
	require.Contains(t, reset, "Revoked 1 phone(s), paired or waiting, each with its key")
	require.Equal(t, 1, strings.Count(reset, "phone(s)"), "said once")
	after, err := run(on, "list")
	require.NoError(t, err)
	require.Equal(t, plain, after)
	again, err := run(off, "reset", "--yes")
	require.NoError(t, err)
	require.NotContains(t, again, "phone")
}

// doctor's line about the phones' keys: nothing while the feature is off or
// no phone is paired, and otherwise what the key is a way to do and what it
// never is.
func TestApproverPhonesCheck(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	off, on, kept := proofCmdConfig(false, false), proofCmdConfig(true, false), proofCmdConfig(true, true)

	for _, cfg := range []config.Config{off, on, kept} {
		_, ok := approverPhonesCheck(ctx, cfg, db)
		require.False(t, ok, "no phone is paired")
	}
	_, ok := approverPhonesCheck(ctx, on, nil)
	require.False(t, ok)
	proofCmdPairPhone(t, db, "phone-one", time.Now())
	_, ok = approverPhonesCheck(ctx, off, db)
	require.False(t, ok, "the feature is off")

	c, ok := approverPhonesCheck(ctx, on, db)
	require.True(t, ok)
	require.Equal(t, statusInfo, c.status)
	require.Equal(t, "peer_auth.approvers.phones", c.name)
	require.Equal(t, "1 paired phone's key(s). It approves what waits on Home from its own phone, with a fingerprint each time. "+
		"It is no way to sign in to the console, change a lock, restore a backup, sign a warrant or enroll a key. "+
		"It ends with its phone: `seamlessd devices revoke <id|name>`, run as the daemon's account, or Revoke on the "+
		"console's Devices page", c.detail)
	c, ok = approverPhonesCheck(ctx, kept, db)
	require.True(t, ok)
	require.Contains(t, c.detail, "This server keeps phones away from locked projects (phones.keep_out_of_locked_projects): "+
		"a phone approves nothing that opens one and unlocks none. ")

	// The count of approvers doctor always gave leaves the phone's key out.
	require.Contains(t, approverCheck(ctx, db, "linux").detail, "no passkey or Touch ID key is enrolled")
}

// Doctor's whole account of the approvers: with no phone, or with the feature
// off, it is the one line doctor always gave, letter for letter. With a
// paired phone and no other key, the warning no longer says that only the
// terminal approves, unless the owner's switch keeps phones out.
func TestApproverChecks_TheWarningIsTrueWithAPairedPhone(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	off, on, kept := proofCmdConfig(false, false), proofCmdConfig(true, false), proofCmdConfig(true, true)
	const onlyTerminal = "only the terminal path (seam approve) can approve access to a locked project"

	for _, goos := range []string{"darwin", "linux"} {
		today := approverCheck(ctx, db, goos)
		require.Equal(t, statusWarn, today.status)
		require.Contains(t, today.detail, onlyTerminal)
		for _, cfg := range []config.Config{off, on, kept} {
			require.Equal(t, []check{today}, approverChecks(ctx, cfg, db, goos), "no phone is paired")
		}
	}
	require.Equal(t, []check{approverCheck(ctx, nil, "linux")}, approverChecks(ctx, on, nil, "linux"))

	proofCmdPairPhone(t, db, "phone-one", time.Now())
	today := approverCheck(ctx, db, "linux")
	require.Equal(t, []check{today}, approverChecks(ctx, off, db, "linux"), "the feature is off")

	got := approverChecks(ctx, on, db, "linux")
	require.Len(t, got, 2)
	require.Equal(t, statusWarn, got[0].status, "still a warning: a phone's key signs nobody in and changes no lock")
	require.Equal(t, "peer_auth.approvers", got[0].name)
	require.Equal(t, "no passkey or Touch ID key is enrolled: a paired phone or the terminal path (seam approve) approves "+
		"access to a locked project; to enroll one, "+firstApproverAdvice("linux", true), got[0].detail)
	require.NotContains(t, got[0].detail, "only the terminal")
	phones, ok := approverPhonesCheck(ctx, on, db)
	require.True(t, ok)
	require.Equal(t, phones, got[1])

	// Kept out of locked projects: the terminal is the only way again.
	got = approverChecks(ctx, kept, db, "linux")
	require.Len(t, got, 2)
	require.Equal(t, today, got[0])
	require.Contains(t, got[0].detail, onlyTerminal)
	require.Contains(t, got[1].detail, "phones.keep_out_of_locked_projects")
}

// The daemon's approval service learns the phones feature and the owner's
// switch from the file, once: the switch says nothing while the feature is
// off, and the feature is off unless the file turns it on and the daemon
// serves TLS itself.
func TestNewApprovals_ThePhonesFeatureAndTheOwnersSwitch(t *testing.T) {
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, tc := range []struct {
		name         string
		cfg          config.Config
		phones, kept bool
	}{
		{"a default install", config.Defaults(), false, false},
		{"the switch without the feature", proofCmdConfig(false, true), false, false},
		{"the feature", proofCmdConfig(true, false), true, false},
		{"the feature and the switch", proofCmdConfig(true, true), true, true},
	} {
		svc, err := newApprovals(tc.cfg, db, events.NewRecorder(db), logger)
		require.NoError(t, err, tc.name)
		require.Equal(t, tc.phones, svc.PhonesOn(), tc.name)
		require.Equal(t, tc.kept, svc.PhonesKeptOut(), tc.name)
		require.Equal(t, tc.kept, phonesKeptOut(tc.cfg), tc.name)
	}
	// features.phones without TLS does not start the feature, so the switch
	// keeps nothing out of nothing.
	noTLS := proofCmdConfig(true, true)
	noTLS.TLS.CertFile, noTLS.TLS.KeyFile = "", ""
	svc, err := newApprovals(noTLS, db, events.NewRecorder(db), logger)
	require.NoError(t, err)
	require.False(t, svc.PhonesOn())
	require.False(t, svc.PhonesKeptOut())
}
