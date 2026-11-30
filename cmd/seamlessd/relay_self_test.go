//go:build darwin || linux

package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/relay"
	"github.com/arctop/seamless/internal/update"
)

// relaySelfFacts is a fake file system: path -> its facts; every other path
// is a root directory, 0755.
func relaySelfFacts(files map[string]relay.FileFacts) func(string) (relay.FileFacts, error) {
	return func(path string) (relay.FileFacts, error) {
		if f, ok := files[path]; ok {
			if f.Mode == fs.ModeIrregular {
				return relay.FileFacts{}, fs.ErrNotExist
			}
			return f, nil
		}
		return relay.FileFacts{IsDir: true, Mode: fs.ModeDir | 0o755}, nil
	}
}

var (
	relaySelfRootDir   = relay.FileFacts{IsDir: true, Mode: fs.ModeDir | 0o755}
	relaySelfRootFile  = relay.FileFacts{Mode: 0o755}
	relaySelfRelayDir  = relay.FileFacts{UID: 480, IsDir: true, Mode: fs.ModeDir | 0o755}
	relaySelfRelayFile = relay.FileFacts{UID: 480, Mode: 0o755}
	relaySelfGone      = relay.FileFacts{Mode: fs.ModeIrregular}
)

// Whose the relay's binary is: the relay updates itself only once its
// account owns both the directory (writable) and the regular file in it; any
// part of that is handed over, which the upgrade will not silently undo.
func TestRelayBinOwners(t *testing.T) {
	const bin = "/opt/seamless/bin/seamlessd"
	for _, tt := range []struct {
		name               string
		dir, file          relay.FileFacts
		selfUpdating, half bool
	}{
		{"root's copy, as the root step leaves it", relaySelfRootDir, relaySelfRootFile, false, false},
		{"handed over whole (chown -R)", relaySelfRelayDir, relaySelfRelayFile, true, true},
		{"the directory alone", relaySelfRelayDir, relaySelfRootFile, false, true},
		{"the binary alone", relaySelfRootDir, relaySelfRelayFile, false, true},
		{"a directory it cannot write", relay.FileFacts{UID: 480, IsDir: true, Mode: fs.ModeDir | 0o555}, relaySelfRelayFile, false, true},
		{"a symlink for a binary", relaySelfRelayDir, relay.FileFacts{UID: 480, Symlink: true, Mode: fs.ModeSymlink | 0o777}, false, true},
		{"no binary", relaySelfRelayDir, relaySelfGone, false, true},
		{"another account's", relay.FileFacts{UID: 501, IsDir: true, Mode: fs.ModeDir | 0o755}, relay.FileFacts{UID: 501, Mode: 0o755}, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			o, err := readRelayBinOwners(relaySelfFacts(map[string]relay.FileFacts{"/opt/seamless/bin": tt.dir, bin: tt.file}), bin)
			require.NoError(t, err)
			require.Equal(t, tt.selfUpdating, o.selfUpdating(480))
			require.Equal(t, tt.half, o.handedTo(480))
			require.False(t, o.selfUpdating(0), "root is never the relay's account")
			require.False(t, o.handedTo(0))
		})
	}
	_, err := readRelayBinOwners(func(string) (relay.FileFacts, error) { return relay.FileFacts{}, fs.ErrPermission }, bin)
	require.ErrorIs(t, err, fs.ErrPermission)
}

// Root's copy is run as another account only while it and every directory
// above it are root's alone: nothing but root could have put it there. One
// the relay's account may replace is never run.
func TestRelayRootCopyVersion_RunsRootsCopyAlone(t *testing.T) {
	const bin = "/opt/seamless/bin/seamlessd"
	for _, tt := range []struct {
		name  string
		files map[string]relay.FileFacts
		runs  bool
		why   string
	}{
		{"root's alone", map[string]relay.FileFacts{bin: relaySelfRootFile}, true, ""},
		{"the relay's binary", map[string]relay.FileFacts{bin: relaySelfRelayFile}, false, "is owned by uid 480, not root"},
		{"the relay's directory", map[string]relay.FileFacts{bin: relaySelfRootFile, "/opt/seamless/bin": relaySelfRelayDir}, false,
			"the directory /opt/seamless/bin above " + bin + " is owned by uid 480"},
		{"a group-writable binary", map[string]relay.FileFacts{bin: {Mode: 0o775}}, false, "is mode 0775"},
		{"a world-writable directory above", map[string]relay.FileFacts{bin: relaySelfRootFile,
			"/opt": {IsDir: true, Mode: fs.ModeDir | fs.ModeSticky | 0o777}}, false, "the directory /opt above"},
		{"a symlink", map[string]relay.FileFacts{bin: {Symlink: true, Mode: fs.ModeSymlink | 0o755}}, false, "is not a regular file"},
		{"no binary", map[string]relay.FileFacts{bin: relaySelfGone}, false, "file does not exist"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var ran []string
			run := func(_ context.Context, path string) (update.Version, error) {
				ran = append(ran, path)
				return mustVersion(t, "1.5.0"), nil
			}
			v, err := relayRootCopyVersionWith(context.Background(), relaySelfFacts(tt.files), run, bin)
			if tt.runs {
				require.NoError(t, err)
				require.Equal(t, mustVersion(t, "1.5.0"), v)
				require.Equal(t, []string{bin}, ran)
				return
			}
			require.ErrorContains(t, err, tt.why)
			require.ErrorContains(t, err, "root's copy of seamlessd is not run as this account")
			require.Empty(t, ran, "a binary another account could replace is never run")
		})
	}
	_, err := relayRootCopyVersionWith(context.Background(), relaySelfFacts(nil), nil, "seamlessd")
	require.ErrorContains(t, err, "is not an absolute path")
}

// The release root's copy is (seamlessd relay upgrade's older-release
// guard): its own version while root's alone, which holds on macOS too, whose
// release builds name a pseudo-version in their build info; else that build
// info, read and never run.
func TestRelayRootCopyRelease(t *testing.T) {
	const bin = "/opt/seamless/bin/seamlessd"
	run := func(context.Context, string) (update.Version, error) { return mustVersion(t, "1.5.0"), nil }
	var read []string
	buildInfo := func(path string) (update.Version, bool) {
		read = append(read, path)
		return update.Parse("v1.5.0-0.20261125212637-272a2ff60929") // a darwin release's build info
	}
	guarded := func(files map[string]relay.FileFacts, run func(context.Context, string) (update.Version, error)) func(context.Context, string) (update.Version, error) {
		return func(ctx context.Context, path string) (update.Version, error) {
			return relayRootCopyVersionWith(ctx, relaySelfFacts(files), run, path)
		}
	}
	v, ok := relayRootCopyReleaseWith(context.Background(), guarded(map[string]relay.FileFacts{bin: relaySelfRootFile}, run), buildInfo, bin)
	require.True(t, ok)
	require.Equal(t, mustVersion(t, "1.5.0"), v)
	require.Empty(t, read)

	_, ok = relayRootCopyReleaseWith(context.Background(), guarded(map[string]relay.FileFacts{bin: relaySelfRelayFile},
		func(context.Context, string) (update.Version, error) {
			t.Error("the relay's binary is never run")
			return update.Version{}, nil
		}), buildInfo, bin)
	require.False(t, ok, "a pseudo-version names no release")
	require.Equal(t, []string{bin}, read)

	failing := func(context.Context, string) (update.Version, error) {
		return update.Version{}, errors.New("exit status 1")
	}
	read = nil
	_, ok = relayRootCopyReleaseWith(context.Background(), guarded(map[string]relay.FileFacts{bin: relaySelfRootFile}, failing), buildInfo, bin)
	require.False(t, ok)
	require.Equal(t, []string{bin}, read, "a copy that does not run is read instead")
}

// The opt-in, as root runs it: the relay's account gets its binary's
// directory and the binary, then the relay restarts to read it.
func TestClientRelaySelfUpdateCommand(t *testing.T) {
	require.Equal(t, "/usr/bin/sudo /usr/sbin/chown -R _seamless /opt/seamless/bin &&\n"+
		"/usr/bin/sudo /bin/launchctl kickstart -k system/com.arctop.seamless.relay", clientRelaySelfUpdateCommand("darwin"))
	require.Equal(t, "/usr/bin/sudo /bin/chown -R _seamless /opt/seamless/bin &&\n"+
		"/usr/bin/sudo /bin/systemctl restart seamless-relay", clientRelaySelfUpdateCommand("linux"))
}

// --root-owned's commands: block 2's copy with root's directory taken back
// and the self-update's files removed first, then the restart.
func TestClientRelayTakeBackBlocks_WordForWord(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	for goos, want := range map[string][]string{
		"darwin": {
			"/usr/bin/sudo /usr/bin/install -d -o root -g wheel -m 0755 /opt/seamless /opt/seamless/bin",
			"/usr/bin/sudo /bin/rm -f /opt/seamless/bin/.seamlessd.rollback /opt/seamless/bin/.seamlessd.new " +
				"/opt/seamless/bin/.seamlessd.update.json /opt/seamless/bin/.seamlessd.update.lock",
			"/usr/bin/sudo /usr/bin/install -m 0600 /dev/null /opt/seamless/bin/.seamlessd.new",
			"/usr/bin/sudo /usr/bin/tee /opt/seamless/bin/.seamlessd.new >/dev/null < /h/.local/bin/seamlessd",
			"echo '" + sum + "  /opt/seamless/bin/.seamlessd.new' | /usr/bin/sudo /usr/bin/shasum -a 256 -c",
			"/usr/bin/sudo /usr/sbin/chown root:wheel /opt/seamless/bin/.seamlessd.new",
			"/usr/bin/sudo /bin/chmod 0755 /opt/seamless/bin/.seamlessd.new",
			"/usr/bin/sudo /bin/mv -f /opt/seamless/bin/.seamlessd.new /opt/seamless/bin/seamlessd",
		},
		"linux": {
			"/usr/bin/sudo /usr/bin/install -d -o root -g root -m 0755 /opt/seamless /opt/seamless/bin",
			"/usr/bin/sudo /bin/rm -f /opt/seamless/bin/.seamlessd.rollback /opt/seamless/bin/.seamlessd.new " +
				"/opt/seamless/bin/.seamlessd.update.json /opt/seamless/bin/.seamlessd.update.lock",
			"/usr/bin/sudo /usr/bin/install -m 0600 /dev/null /opt/seamless/bin/.seamlessd.new",
			"/usr/bin/sudo /usr/bin/tee /opt/seamless/bin/.seamlessd.new >/dev/null < /h/.local/bin/seamlessd",
			"echo '" + sum + "  /opt/seamless/bin/.seamlessd.new' | /usr/bin/sudo /usr/bin/sha256sum -c",
			"/usr/bin/sudo /bin/chown root:root /opt/seamless/bin/.seamlessd.new",
			"/usr/bin/sudo /bin/chmod 0755 /opt/seamless/bin/.seamlessd.new",
			"/usr/bin/sudo /bin/mv -f /opt/seamless/bin/.seamlessd.new /opt/seamless/bin/seamlessd",
		},
	} {
		blocks := clientRelayTakeBackBlocks(goos, "/h/.local/bin/seamlessd", sum)
		require.Len(t, blocks, 2, goos)
		require.Equal(t, want, blocks[0][1:], goos)
		require.Equal(t, clientRelayUpgradeBlocks(goos, "/h/.local/bin/seamlessd", sum)[1], blocks[1], goos)
		// The upgrade's own copy, unchanged, after the removal.
		up := clientRelayUpgradeBlocks(goos, "/h/.local/bin/seamlessd", sum)[0]
		require.Equal(t, up[1], blocks[0][1], "root's directories first")
		require.Equal(t, up[2:], blocks[0][3:], "then the upgrade's copy, as it is")
	}
}

// What doctor says of the relay's last update.
func TestRelaySelfRecordWords(t *testing.T) {
	t0 := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	from, to := mustVersion(t, "0.7.2"), mustVersion(t, "0.7.3")
	for _, tt := range []struct {
		rec   update.RelaySelfRecord
		words string
		warn  bool
	}{
		{update.RelaySelfRecord{}, "it has not updated itself yet", false},
		{update.RelaySelfRecord{From: from, To: to, StartedAt: t0}, "it is updating itself from v0.7.2 to v0.7.3", false},
		{update.RelaySelfRecord{From: from, To: to, StartedAt: t0, SwappedAt: t0},
			"v0.7.3, put in place at 2026-11-30 12:00 UTC, has yet to reach the server (v0.7.2 is kept beside it until it does)", false},
		{update.RelaySelfRecord{From: from, To: to, StartedAt: t0, SwappedAt: t0, FinishedAt: t0, OK: true},
			"it updated itself from v0.7.2 to v0.7.3 at 2026-11-30 12:00 UTC", false},
		{update.RelaySelfRecord{From: from, To: to, StartedAt: t0, FinishedAt: t0, Failures: 2, RolledBack: true,
			Error: "rollback: v0.7.3 did not reach the server", NextTry: t0.Add(12 * time.Hour)},
			"its update to v0.7.3 failed (2 in a row, and v0.7.2 was put back): rollback: v0.7.3 did not reach the server; " +
				"it tries again after 2026-12-01 00:00 UTC", true},
	} {
		words, warn := relaySelfRecordWords(tt.rec)
		require.Equal(t, tt.words, words)
		require.Equal(t, tt.warn, warn, tt.words)
	}
}

// The test layout is the test's account's own, which is the relay's account
// there: as after the owner's chown -R.
func TestRelaySelf_TheTestLayoutReadsAsHandedOver(t *testing.T) {
	_, env := relayCmdLayout(t)
	bin, err := env.Exe()
	require.NoError(t, err)
	o, err := readRelayBinOwners(env.Inspect, bin)
	require.NoError(t, err)
	require.True(t, o.selfUpdating(uint32(os.Geteuid())) || os.Geteuid() == 0)
	o, err = readRelayBinOwners(relaySelfAsRootsCopy(env, bin).Inspect, bin)
	require.NoError(t, err)
	require.False(t, o.handedTo(uint32(os.Geteuid())))
}
