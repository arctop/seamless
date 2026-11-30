//go:build darwin || linux

package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/relay"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/update"
)

// relayDoctorRows indexes doctor's relay rows by name; a name may repeat
// (one row per preflight problem), so each maps to every row it has.
func relayDoctorRows(rows []check) map[string][]check {
	out := map[string][]check{}
	for _, r := range rows {
		out[r.name] = append(out[r.name], r)
	}
	return out
}

// relayDoctorOne is the one row named name.
func relayDoctorOne(t *testing.T, rows map[string][]check, name string) check {
	t.Helper()
	require.Len(t, rows[name], 1, "%s: %v", name, rows)
	return rows[name][0]
}

// A computer with no relay gets no relay rows at all; the default looks at
// the root layout.
func TestRelayDoctor_NoRelayNoRows(t *testing.T) {
	l, env := relayCmdLayout(t)
	require.Nil(t, relayDoctorChecks(context.Background(), relayDoctorEnv{layout: l, env: env}))
	def := defaultRelayDoctorEnv()
	require.Equal(t, relay.DefaultLayout(), def.layout)
	require.Equal(t, os.Geteuid(), def.env.EUID, "doctor judges as whoever runs it")
	require.Equal(t, relay.DefaultBinary, relayLayoutBinary(def.layout), "root's copy, the one the relay's service runs")
}

// Root's copy of seamlessd, the one the relay's service runs, against the
// seamlessd running doctor, by SHA-256: an update replaces the owner's own
// copy alone, so a copy that differs is a warning that names seamlessd relay
// upgrade (and its --print, to read first), the same one a note, and none a
// warning too -- whichever account runs doctor, since root's copy is 0755.
func TestRelayDoctor_SaysWhenRootsCopyIsNotThisSeamlessd(t *testing.T) {
	l, env := relayCmdLayout(t)
	require.NoError(t, os.Mkdir(l.DataDir, 0o700))
	rootCopy := relayLayoutBinary(l)
	env = relaySelfAsRootsCopy(env, rootCopy)
	acct := uint32(os.Geteuid())
	self := filepath.Join(t.TempDir(), "seamlessd")
	require.NoError(t, os.WriteFile(self, []byte("#!/bin/sh\n# the build an update just installed\n"), 0o755))
	env.Exe = func() (string, error) { return self, nil }
	e := relayDoctorEnv{layout: l, env: env, account: func(uint32) string { return "_example_relay" }, timeout: 5 * time.Second}

	// Wired in after the preflight's rows, before the pairing's.
	all := relayDoctorChecks(context.Background(), e)
	var names []string
	for _, r := range all {
		names = append(names, r.name)
	}
	at := slices.Index(names, "relay.binary")
	require.Positive(t, at, "%v", names)
	require.Equal(t, "relay", names[at-1], "%v", names)
	require.Equal(t, "relay.pairing", names[at+1], "%v", names)
	row := all[at]
	require.Equal(t, statusWarn, row.status)
	for _, want := range []string{"the relay runs a different seamlessd from this one (" + self + ")", "root's copy, " + rootCopy,
		"an update replaces yours alone", "-- update root's copy: run seamlessd relay upgrade, as yourself, in a terminal of your own: " +
			"it copies this seamlessd into root's place through sudo and restarts the relay (seamlessd relay upgrade --print shows its " +
			"commands first): " + setupDocs + "guides/network-install/#the-relays-root-step"} {
		require.Contains(t, row.detail, want)
	}
	require.NotContains(t, row.detail, "seamlessd setup again", "the upgrade is the one command now")

	// Another account (the owner's, as doctor usually runs) compares the same.
	owner := e
	owner.env.EUID = os.Geteuid() + 1
	require.Equal(t, row, relayDoctorOne(t, relayDoctorRows(relayDoctorChecks(context.Background(), owner)), "relay.binary"))

	// Block 2 run again: root's copy is this one.
	raw, err := os.ReadFile(self)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(rootCopy, raw, 0o755))
	row, ok := relayBinaryRow(e, acct)
	require.True(t, ok)
	require.Equal(t, statusInfo, row.status, row.detail)
	require.Equal(t, "root's copy of seamlessd, "+rootCopy+", which the relay's service runs, is this one", row.detail)

	// Unreadable, or none at all.
	if os.Geteuid() != 0 {
		require.NoError(t, os.Chmod(rootCopy, 0o000))
		row, ok = relayBinaryRow(e, acct)
		require.NoError(t, os.Chmod(rootCopy, 0o755))
		require.True(t, ok)
		require.Equal(t, statusWarn, row.status)
		require.Contains(t, row.detail, "cannot compare root's copy of seamlessd, "+rootCopy+", with this one")
	}
	require.NoError(t, os.Remove(rootCopy))
	row, ok = relayBinaryRow(e, acct)
	require.True(t, ok)
	require.Equal(t, statusWarn, row.status)
	require.Contains(t, row.detail, "no seamlessd at "+rootCopy+", the one the relay's service runs")
	require.Contains(t, row.detail, "put this one there: run seamlessd relay upgrade")

	// Doctor that cannot locate itself says so; with no way to, no row.
	lost := e
	lost.env.Exe = func() (string, error) { return "", errors.New("example: no executable") }
	require.NoError(t, os.WriteFile(rootCopy, raw, 0o755))
	row, ok = relayBinaryRow(lost, acct)
	require.True(t, ok)
	require.Equal(t, statusWarn, row.status)
	require.Contains(t, row.detail, "cannot locate this seamlessd to compare it with root's copy, "+rootCopy+": example: no executable")
	lost.env.Exe = nil
	_, ok = relayBinaryRow(lost, acct)
	require.False(t, ok)
}

// relaySelfAsRootsCopy is env with binary and its directory reported as
// root's, as the root step leaves them: a test's files are its own account's,
// which is the relay's account in relayCmdLayout, and would read as a relay
// that updates itself.
func relaySelfAsRootsCopy(env relay.Env, binary string) relay.Env {
	inspect := env.Inspect
	env.Inspect = func(path string) (relay.FileFacts, error) {
		f, err := inspect(path)
		if err == nil && (path == binary || path == filepath.Dir(binary)) {
			f.UID = 0
		}
		return f, err
	}
	return env
}

// The restart that puts root's new copy to work: the relay's LaunchDaemon on
// macOS, its system unit on Linux, as the root step's block 4 names them, and
// by the same full paths.
func TestRelayRestartCommand(t *testing.T) {
	require.Equal(t, "/usr/bin/sudo /bin/launchctl kickstart -k system/com.arctop.seamless.relay", relayRestartCommand("darwin"))
	require.Equal(t, "/usr/bin/sudo /bin/systemctl restart seamless-relay", relayRestartCommand("linux"))
}

// A paired, running relay, seen as its own account: the account (no pin, so a
// warning with the command that pins it), the layout, the pairing (which
// server, which certificate), the socket and the server all reported; then the
// same relay seen as another account, which cannot read the pairing but sends
// /healthz through the socket; then with the server gone, and with the relay
// stopped.
func TestRelayDoctor_ReportsThePairingTheSocketAndTheServer(t *testing.T) {
	d := deviceNewDaemon(t, false)
	l, env := relayCmdLayout(t)
	code, err := d.pairing.MintCode(context.Background(), store.DeviceByConsole)
	require.NoError(t, err)
	require.NoError(t, relayPair(context.Background(), relayPairOptions{dataDir: l.DataDir, env: env,
		pair: relay.PairOptions{OwnerUID: relayCmdOwner, Server: d.srv.URL, Code: code.Code, Name: "example-laptop", CA: relayCmdServerPEM(t, d.srv.URL, d.pool)}},
		io.Discard, io.Discard))
	st, err := relay.LoadState(l.DataDir)
	require.NoError(t, err)
	relayCmdStart(t, l, env)
	e := relayDoctorEnv{layout: l, env: env, account: func(uint32) string { return "_example_relay" }, timeout: 10 * time.Second}

	rows := relayDoctorRows(relayDoctorChecks(context.Background(), e))
	account := relayDoctorOne(t, rows, "relay.account")
	require.Equal(t, statusWarn, account.status)
	require.Contains(t, account.detail, "no pin at "+access.DaemonAccountPath)
	require.Contains(t, account.detail, pinCommand("_example_relay"))
	layout := relayDoctorOne(t, rows, "relay")
	require.Equal(t, statusOK, layout.status, layout.detail)
	require.Contains(t, layout.detail, "and this binary", "doctor as the relay's account checks the binary too")
	pairing := relayDoctorOne(t, rows, "relay.pairing")
	require.Equal(t, statusOK, pairing.status)
	for _, want := range []string{d.srv.URL, st.ServerFingerprint, st.DeviceID, "example-laptop", st.Fingerprint,
		"the owner here is uid " + strconv.FormatUint(uint64(relayCmdOwner), 10)} {
		require.Contains(t, pairing.detail, want)
	}
	require.Empty(t, rows["relay.owner"], "a pairing that names the owner's uid earns no warning")
	require.Equal(t, statusOK, relayDoctorOne(t, rows, "relay.socket").status)
	server := relayDoctorOne(t, rows, "relay.server")
	require.Equal(t, statusOK, server.status, server.detail)
	binary := relayDoctorOne(t, rows, "relay.binary")
	require.Equal(t, statusInfo, binary.status, "the layout's seamlessd is the one running: %s", binary.detail)

	// Pinned as the relay's account: the clients trust no other.
	pinned := e
	pinned.env.DaemonAccount = func() (access.DaemonPin, bool, error) {
		return access.DaemonPin{Name: "_example_relay", UID: uint32(os.Geteuid()), Path: access.DaemonAccountPath}, true, nil
	}
	require.Equal(t, statusOK, relayDoctorOne(t, relayDoctorRows(relayDoctorChecks(context.Background(), pinned)), "relay.account").status)
	pinnedOther := e
	pinnedOther.env.DaemonAccount = func() (access.DaemonPin, bool, error) {
		return access.DaemonPin{Name: "_seamless", UID: uint32(os.Geteuid()) + 1, Path: access.DaemonAccountPath}, true, nil
	}
	other := relayDoctorRows(relayDoctorChecks(context.Background(), pinnedOther))
	require.Equal(t, statusFail, relayDoctorOne(t, other, "relay.account").status)
	require.Equal(t, statusFail, relayDoctorOne(t, other, "relay").status, "the preflight refuses it too")

	// Another account (the owner's): the pairing is not its to read, the path
	// through the socket is checked end to end.
	if os.Geteuid() != 0 {
		require.NoError(t, os.Chmod(filepath.Join(l.DataDir, relay.StateName), 0o000))
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(l.DataDir, relay.StateName), 0o600) })
		owner := e
		owner.env.EUID = os.Geteuid() + 1
		rows = relayDoctorRows(relayDoctorChecks(context.Background(), owner))
		require.Equal(t, statusOK, relayDoctorOne(t, rows, "relay").status, "%v", rows)
		require.NotContains(t, relayDoctorOne(t, rows, "relay").detail, "binary", "another account cannot tell the relay's binary")
		pairing = relayDoctorOne(t, rows, "relay.pairing")
		require.Equal(t, statusInfo, pairing.status)
		require.Contains(t, pairing.detail, "readable by the relay's account alone")
		socket := relayDoctorOne(t, rows, "relay.socket")
		require.Equal(t, statusOK, socket.status, socket.detail)
		require.Contains(t, socket.detail, "the server behind it answered /healthz")
		require.Empty(t, rows["relay.server"], "the server is probed through the socket alone")

		// The server gone: the relay says so through the socket.
		d.srv.Close()
		rows = relayDoctorRows(relayDoctorChecks(context.Background(), owner))
		socket = relayDoctorOne(t, rows, "relay.socket")
		require.Equal(t, statusFail, socket.status)
		require.True(t, strings.HasPrefix(socket.detail, "seamless relay: the server at "+d.srv.URL+" could not be reached"), socket.detail)
		require.NoError(t, os.Chmod(filepath.Join(l.DataDir, relay.StateName), 0o600))
	} else {
		d.srv.Close()
	}
	rows = relayDoctorRows(relayDoctorChecks(context.Background(), e))
	server = relayDoctorOne(t, rows, "relay.server")
	require.Equal(t, statusFail, server.status)
	require.Contains(t, server.detail, "does not answer")
}

// An unpaired relay, a stopped one, and a socket someone else holds.
func TestRelayDoctor_UnpairedStoppedAndForeign(t *testing.T) {
	l, env := relayCmdLayout(t)
	require.NoError(t, os.Mkdir(l.DataDir, 0o700))
	e := relayDoctorEnv{layout: l, env: env, account: func(uint32) string { return "_example_relay" }, timeout: 5 * time.Second}
	rows := relayDoctorRows(relayDoctorChecks(context.Background(), e))
	pairing := relayDoctorOne(t, rows, "relay.pairing")
	require.Equal(t, statusFail, pairing.status)
	require.Contains(t, pairing.detail, "not paired: pair it as _example_relay with seamlessd relay pair")
	socket := relayDoctorOne(t, rows, "relay.socket")
	require.Equal(t, statusFail, socket.status)
	require.Contains(t, socket.detail, "no socket at "+l.Socket)
	require.Empty(t, rows["relay.server"])

	require.NoError(t, os.WriteFile(l.Socket, []byte("x"), 0o600))
	socket = relayDoctorOne(t, relayDoctorRows(relayDoctorChecks(context.Background(), e)), "relay.socket")
	require.Equal(t, statusFail, socket.status)
	require.Contains(t, socket.detail, "is not a socket")

	require.NoError(t, os.Chmod(l.DataDir, 0o755))
	rows = relayDoctorRows(relayDoctorChecks(context.Background(), e))
	var found bool
	for _, r := range rows["relay"] {
		found = found || (r.status == statusFail && strings.Contains(r.detail, "must be 0700"))
	}
	require.True(t, found, "the preflight's refusal is a failing row: %v", rows["relay"])
}

// A probe the relay sends as itself names no caller: once the server judges
// relayed callers it refuses the probe itself (400, 403), which is still the
// edge accepting the relay's certificate. Only 401 is the pairing refused.
func TestRelayProbeVerdict(t *testing.T) {
	for status, want := range map[int]bool{
		http.StatusOK: true, http.StatusBadRequest: true, http.StatusForbidden: true, http.StatusNotFound: true,
		http.StatusUnauthorized: false, http.StatusInternalServerError: false, http.StatusServiceUnavailable: false,
	} {
		ok, why := relayProbeVerdict(status, nil)
		require.Equal(t, want, ok, status)
		require.Equal(t, want, why == "", status)
	}
	ok, _ := relayProbeVerdict(0, errors.New("example: connection refused"))
	require.False(t, ok)
}

// Doctor says who may connect to the socket, and what that means without
// peer_auth on the server.
func TestRelayDoctor_SaysWhoMayConnect(t *testing.T) {
	l, env := relayCmdLayout(t)
	require.NoError(t, os.Mkdir(l.DataDir, 0o700))
	e := relayDoctorEnv{layout: l, env: env, account: func(uint32) string { return "_example_relay" }, timeout: 5 * time.Second}
	_, ok := relayAccessRow(e)
	require.False(t, ok, "no socket, no row")
	for mode, want := range map[os.FileMode]struct {
		status checkStatus
		detail string
	}{
		// A socket every account reaches is every account as the owner,
		// unless a peer_auth server maps the relay: a warning, with the fix.
		0o666: {statusWarn, "every local account may connect"},
		0o660: {statusInfo, "only the relay's account and group"},
	} {
		ln, err := env.ListenWith(l.Socket, relay.SocketAccess{Mode: mode})
		require.NoError(t, err)
		row, ok := relayAccessRow(e)
		require.True(t, ok)
		require.Equal(t, want.status, row.status, "%04o", mode)
		require.Contains(t, row.detail, want.detail)
		if mode&0o006 != 0 {
			require.Contains(t, row.detail, "--socket-mode 0660 --socket-group "+clientRelayGroup)
			require.Contains(t, row.detail, "refuses this relay until it maps it in peer_auth.relays")
		}
		require.NoError(t, ln.Close())
	}
}

// --socket-mode and --socket-group read as peer_auth.socket's mode and
// group do.
func TestRelayCmd_SocketAccess(t *testing.T) {
	a, err := relaySocketAccess(config.DefaultPeerSocketMode, "")
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o666), a.Mode)
	require.Zero(t, a.GID)
	a, err = relaySocketAccess("0660", strconv.Itoa(os.Getegid()))
	require.NoError(t, err)
	require.Equal(t, relay.SocketAccess{Mode: 0o660, GID: os.Getegid()}, a)
	for _, bad := range [][2]string{{"bogus", ""}, {"0066", ""}, {"01666", ""}, {"0660", "example-no-such-group"}, {"0660", "0"}} {
		_, err := relaySocketAccess(bad[0], bad[1])
		require.Error(t, err, "%v", bad)
	}

	l, env := relayCmdLayout(t)
	ln, err := env.ListenWith(l.Socket, relay.SocketAccess{Mode: 0o660, GID: os.Getegid()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	f, err := env.Inspect(l.Socket)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o660), f.Mode.Perm())
	require.Equal(t, uint32(os.Getegid()), f.GID)
}

// Where the owner handed the relay's account its binary and the directory it
// is in, relay.binary says the relay follows the server by itself (not this
// seamlessd), and how its last update went, from the record any account
// reads; in half, it names both ways out.
func TestRelayDoctor_SaysTheRelayUpdatesItself(t *testing.T) {
	l, env := relayCmdLayout(t)
	require.NoError(t, os.Mkdir(l.DataDir, 0o700))
	acct := uint32(os.Geteuid())
	if acct == 0 {
		t.Skip("root is never the relay's account")
	}
	bin := relayLayoutBinary(l)
	dir := filepath.Dir(bin)
	e := relayDoctorEnv{layout: l, env: env, account: func(uint32) string { return "_example_relay" }, timeout: 5 * time.Second}
	head := "the relay's account owns " + dir + " and the seamlessd in it, so a release relay follows the server's release by itself " +
		"(seamlessd relay upgrade --root-owned, as yourself in a terminal of your own, makes it root's again); "

	row, ok := relayBinaryRow(e, acct)
	require.True(t, ok)
	require.Equal(t, check{statusInfo, "relay.binary", head + "it has not updated itself yet"}, row)
	owner := e
	owner.env.EUID, owner.env.Exe = int(acct)+1, nil
	row, ok = relayBinaryRow(owner, acct)
	require.True(t, ok, "doctor needs no seamlessd of its own to say so")
	require.Equal(t, statusInfo, row.status)
	require.Equal(t, row, relayDoctorOne(t, relayDoctorRows(relayDoctorChecks(context.Background(), owner)), "relay.binary"))

	t0 := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	from, to := update.Version{Minor: 7, Patch: 2}, update.Version{Minor: 7, Patch: 3}
	require.NoError(t, update.WriteRelaySelfRecord(dir, update.RelaySelfRecord{From: from, To: to, StartedAt: t0, SwappedAt: t0,
		FinishedAt: t0, OK: true}))
	row, _ = relayBinaryRow(e, acct)
	require.Equal(t, check{statusInfo, "relay.binary", head + "it updated itself from v0.7.2 to v0.7.3 at 2026-11-30 12:00 UTC"}, row)

	require.NoError(t, update.WriteRelaySelfRecord(dir, update.RelaySelfRecord{From: from, To: to, StartedAt: t0, FinishedAt: t0,
		Stage: update.StageVerify, Error: "verify: checksums.txt of v0.7.3: no", Failures: 1, NextTry: t0.Add(6 * time.Hour)}))
	row, _ = relayBinaryRow(e, acct)
	require.Equal(t, statusWarn, row.status)
	require.Equal(t, head+"its update to v0.7.3 failed (1 in a row): verify: checksums.txt of v0.7.3: no; it tries again after "+
		"2026-11-30 18:00 UTC", row.detail)

	require.NoError(t, os.WriteFile(update.RelaySelfRecordPath(dir), []byte("{"), 0o644))
	row, _ = relayBinaryRow(e, acct)
	require.Equal(t, statusWarn, row.status)
	require.Contains(t, row.detail, "its update record cannot be read")

	// In half: the binary is root's, its directory the relay's account's.
	half := e
	half.env = relaySelfAsRootsCopy(env, bin)
	inspect := half.env.Inspect
	half.env.Inspect = func(path string) (relay.FileFacts, error) {
		f, err := inspect(path)
		if path == dir {
			f.UID = acct
		}
		return f, err
	}
	row, _ = relayBinaryRow(half, acct)
	require.Equal(t, statusWarn, row.status)
	require.Equal(t, "the relay's account owns part of what it runs but not "+bin+", so the relay does not update itself: as an "+
		"administrator, hand it both ("+strings.ReplaceAll(clientRelaySelfUpdateCommand(runtime.GOOS), "\n", " ")+"), or seamlessd relay "+
		"upgrade --root-owned, as yourself in a terminal of your own, makes it root's again", row.detail)

	require.NoError(t, os.Remove(bin))
	row, _ = relayBinaryRow(e, acct)
	require.Equal(t, statusWarn, row.status)
	require.Contains(t, row.detail, "no seamlessd at "+bin+", the one the relay's service runs, in a directory the relay's account owns")
}
