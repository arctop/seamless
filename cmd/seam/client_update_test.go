package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/update"
)

// clientFollowRig is one client computer under a temp dir: a home with the
// installer's config (a key client's, which loads on every OS: a socket
// server_url is no absolute path on Windows), an install dir holding seam and
// seamlessd, and the follower's record directory. Nothing in it is this
// machine's own. Whether its daemon is on another computer is the world's
// onClient, which TestClientFollowJob_HostWorldReadsTheEnv ties to
// onClientComputer.
type clientFollowRig struct {
	t          *testing.T
	home       string
	installDir string
	stateDir   string
	cfgPath    string
	world      clientFollowWorld
	now        time.Time
}

func newClientFollowRig(t *testing.T) *clientFollowRig {
	t.Helper()
	root := t.TempDir()
	r := &clientFollowRig{
		t:          t,
		home:       filepath.Join(root, "home"),
		installDir: filepath.Join(root, "home", ".local", "bin"),
		stateDir:   filepath.Join(root, "cache", "seamless", "client-update"),
		now:        time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC),
	}
	r.cfgPath = filepath.Join(r.home, ".config", "seamless", "seamless.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(r.cfgPath), 0o700))
	require.NoError(t, os.MkdirAll(r.installDir, 0o700))
	require.NoError(t, os.WriteFile(r.cfgPath, []byte("role: client\nserver_url: \"https://server.example:8081\"\nmcp:\n  api_key: \"example-device-key\"\n"), 0o600))
	for _, name := range []string{"seam", "seamlessd"} {
		require.NoError(t, os.WriteFile(filepath.Join(r.installDir, name), []byte("#!/bin/sh\n"), 0o755))
	}
	r.world = clientFollowWorld{
		goos:     "darwin",
		onClient: func() bool { return true },
		exe:      func() (string, error) { return filepath.Join(r.installDir, "seam"), nil },
		resolve:  filepath.EvalSymlinks,
		stat:     os.Stat,
		writable: func(string) bool { return true },
		home:     func() (string, error) { return r.home, nil },
		stateDir: func() (string, error) { return r.stateDir, nil },
		now:      func() time.Time { return r.now },
	}
	return r
}

// cfg loads the rig's config, as the hook does.
func (r *clientFollowRig) cfg() config.Config {
	r.t.Helper()
	cfg, err := config.LoadFrom(r.cfgPath)
	require.NoError(r.t, err)
	return cfg
}

// decide runs the decision for a seam of release own told serverBuild.
func (r *clientFollowRig) decide(cfg config.Config, own, serverBuild string) (string, []string) {
	r.t.Helper()
	v, ok := update.Parse(own)
	require.True(r.t, ok, own)
	return decideClientFollow(r.world, cfg, v, serverBuild)
}

// seamlessd is the rig's seamlessd, symlinks resolved as the decision
// resolves this seam (macOS's temp dir is under a symlink).
func (r *clientFollowRig) seamlessd() string {
	r.t.Helper()
	dir, err := filepath.EvalSymlinks(r.installDir)
	require.NoError(r.t, err)
	return filepath.Join(dir, "seamlessd")
}

// A client computer whose server runs a newer release starts the seamlessd
// beside its seam, pinned to exactly the server's release and the
// installer's config.
func TestClientFollowJob_StartsTheSiblingForTheServersRelease(t *testing.T) {
	r := newClientFollowRig(t)
	exe, args := r.decide(r.cfg(), "0.11.3", "0.11.4")
	require.Equal(t, r.seamlessd(), exe)
	require.Equal(t, []string{"update", "--follow-server", "0.11.4", "--config", r.cfgPath}, args)

	// The command line is the follower's: it parses as follow mode.
	require.Equal(t, "update", args[0])
}

// Each gate, broken alone, starts nothing.
func TestClientFollowJob_EachGateRefuses(t *testing.T) {
	on := func(r *clientFollowRig) (config.Config, string, string) { return r.cfg(), "0.11.3", "0.11.4" }
	cases := []struct {
		name  string
		setup func(r *clientFollowRig) (cfg config.Config, own, header string)
	}{
		{"no header: an older server", func(r *clientFollowRig) (config.Config, string, string) {
			cfg, own, _ := on(r)
			return cfg, own, ""
		}},
		{"a source build serves", func(r *clientFollowRig) (config.Config, string, string) {
			cfg, own, _ := on(r)
			return cfg, own, "0.11.4+source"
		}},
		{"the server's release is this seam's", func(r *clientFollowRig) (config.Config, string, string) {
			cfg, own, _ := on(r)
			return cfg, own, own
		}},
		{"the server went back: never a downgrade", func(r *clientFollowRig) (config.Config, string, string) {
			cfg, _, _ := on(r)
			return cfg, "0.11.4", "0.11.3"
		}},
		{"a server's own config (role server)", func(r *clientFollowRig) (config.Config, string, string) {
			require.NoError(t, os.WriteFile(r.cfgPath, []byte("mcp:\n  api_key: k\n"), 0o600))
			return r.cfg(), "0.11.3", "0.11.4"
		}},
		{"a peer_auth server's owner: role client on the daemon's own socket, no relay here", func(r *clientFollowRig) (config.Config, string, string) {
			r.world.onClient = func() bool { return false }
			return on(r)
		}},
		{"update.auto false in the client's config is final", func(r *clientFollowRig) (config.Config, string, string) {
			require.NoError(t, os.WriteFile(r.cfgPath, []byte("role: client\nserver_url: \"https://server.example:8081\"\nmcp:\n  api_key: \"example-device-key\"\nupdate:\n  auto: false\n"), 0o600))
			return on(r)
		}},
		{"update.check false: no update traffic at all", func(r *clientFollowRig) (config.Config, string, string) {
			require.NoError(t, os.WriteFile(r.cfgPath, []byte("role: client\nserver_url: \"https://server.example:8081\"\nmcp:\n  api_key: \"example-device-key\"\nupdate:\n  check: false\n"), 0o600))
			return on(r)
		}},
		{"Windows: no detached spawner yet", func(r *clientFollowRig) (config.Config, string, string) {
			r.world.goos = "windows"
			return on(r)
		}},
		{"no seamlessd beside this seam", func(r *clientFollowRig) (config.Config, string, string) {
			require.NoError(t, os.Remove(filepath.Join(r.installDir, "seamlessd")))
			return on(r)
		}},
		{"a seamlessd that is a directory", func(r *clientFollowRig) (config.Config, string, string) {
			require.NoError(t, os.Remove(filepath.Join(r.installDir, "seamlessd")))
			require.NoError(t, os.Mkdir(filepath.Join(r.installDir, "seamlessd"), 0o700))
			return on(r)
		}},
		{"a directory this account cannot write: root's or the daemon's /opt/seamless/bin", func(r *clientFollowRig) (config.Config, string, string) {
			r.world.writable = func(string) bool { return false }
			return on(r)
		}},
		{"a Homebrew Caskroom", func(r *clientFollowRig) (config.Config, string, string) {
			cask := filepath.Join(r.home, "homebrew", "Caskroom", "seamless", "0.11.3")
			require.NoError(t, os.MkdirAll(cask, 0o700))
			for _, name := range []string{"seam", "seamlessd"} {
				require.NoError(t, os.WriteFile(filepath.Join(cask, name), []byte("#!/bin/sh\n"), 0o755))
			}
			r.world.exe = func() (string, error) { return filepath.Join(cask, "seam"), nil }
			return on(r)
		}},
		{"this executable cannot be located", func(r *clientFollowRig) (config.Config, string, string) {
			r.world.exe = func() (string, error) { return "", errors.New("no /proc") }
			return on(r)
		}},
		{"a config that is not the installer's", func(r *clientFollowRig) (config.Config, string, string) {
			other := filepath.Join(r.home, "elsewhere.yaml")
			raw, err := os.ReadFile(r.cfgPath)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(other, raw, 0o600))
			cfg, err := config.LoadFrom(other)
			require.NoError(t, err)
			return cfg, "0.11.3", "0.11.4"
		}},
		{"no config file at all", func(r *clientFollowRig) (config.Config, string, string) {
			cfg := r.cfg()
			cfg2, err := config.LoadFrom("")
			require.NoError(t, err)
			cfg2.Role, cfg2.AdvertisedURL = cfg.Role, cfg.AdvertisedURL
			return cfg2, "0.11.3", "0.11.4"
		}},
		{"a follower is running", func(r *clientFollowRig) (config.Config, string, string) {
			require.NoError(t, update.WriteClientRecord(r.stateDir, update.ClientRecord{
				From: clientFollowMust(t, "0.11.3"), To: clientFollowMust(t, "0.11.4"), StartedAt: r.now.Add(-time.Minute)}))
			return on(r)
		}},
		{"the last one failed and backs off", func(r *clientFollowRig) (config.Config, string, string) {
			require.NoError(t, update.WriteClientRecord(r.stateDir, update.ClientRecord{
				From: clientFollowMust(t, "0.11.3"), To: clientFollowMust(t, "0.11.4"), StartedAt: r.now.Add(-time.Hour),
				FinishedAt: r.now.Add(-time.Hour), Stage: update.StageFetch, Error: "fetch: down", Failures: 1, NextTry: r.now.Add(5 * time.Hour)}))
			return on(r)
		}},
		{"the record's directory cannot be read", func(r *clientFollowRig) (config.Config, string, string) {
			r.world.stateDir = func() (string, error) { return "", errors.New("no cache dir") }
			return on(r)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newClientFollowRig(t)
			cfg, own, header := tc.setup(r)
			exe, args := r.decide(cfg, own, header)
			require.Empty(t, exe)
			require.Nil(t, args)
		})
	}
}

func clientFollowMust(t *testing.T, s string) update.Version {
	t.Helper()
	v, ok := update.Parse(s)
	require.True(t, ok, s)
	return v
}

// The record holds a follower back only for what it says: a newer release
// than the one that failed gets a try at once, a backoff that ran out lets the
// next one start, and a record that does not decode is the follower's to
// replace.
func TestClientFollowJob_TheRecordHoldsBackOnlyWhatItSays(t *testing.T) {
	r := newClientFollowRig(t)
	failed := update.ClientRecord{From: clientFollowMust(t, "0.11.3"), To: clientFollowMust(t, "0.11.4"), StartedAt: r.now.Add(-time.Hour),
		FinishedAt: r.now.Add(-time.Hour), Stage: update.StageVerify, Error: "verify: bad", Failures: 3, NextTry: r.now.Add(time.Hour)}
	require.NoError(t, update.WriteClientRecord(r.stateDir, failed))
	exe, _ := r.decide(r.cfg(), "0.11.3", "0.11.4")
	require.Empty(t, exe, "backing off v0.11.4")
	exe, args := r.decide(r.cfg(), "0.11.3", "0.11.5")
	require.Equal(t, r.seamlessd(), exe, "v0.11.5 is not the release that failed")
	require.Equal(t, "0.11.5", args[2])

	r.now = failed.NextTry
	exe, _ = r.decide(r.cfg(), "0.11.3", "0.11.4")
	require.Equal(t, r.seamlessd(), exe, "the backoff ran out")

	require.NoError(t, os.WriteFile(update.ClientRecordPath(r.stateDir), []byte("{not json"), 0o600))
	exe, _ = r.decide(r.cfg(), "0.11.3", "0.11.4")
	require.Equal(t, r.seamlessd(), exe, "a record that does not decode never blocks for good")

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		require.NoError(t, os.Chmod(update.ClientRecordPath(r.stateDir), 0o000))
		t.Cleanup(func() { _ = os.Chmod(update.ClientRecordPath(r.stateDir), 0o600) })
		exe, _ = r.decide(r.cfg(), "0.11.3", "0.11.4")
		require.Empty(t, exe, "a record this account cannot read is a directory the follower could not write either")
	}
}

// A symlinked seam (a hand-made link to the install dir) is followed to its
// file: the seamlessd beside the real seam is the one started.
func TestClientFollowJob_ResolvesThisSeamsLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	r := newClientFollowRig(t)
	linkDir := filepath.Join(r.home, "bin")
	require.NoError(t, os.MkdirAll(linkDir, 0o700))
	require.NoError(t, os.Symlink(filepath.Join(r.installDir, "seam"), filepath.Join(linkDir, "seam")))
	r.world.exe = func() (string, error) { return filepath.Join(linkDir, "seam"), nil }
	exe, _ := r.decide(r.cfg(), "0.11.3", "0.11.4")
	require.Equal(t, r.seamlessd(), exe)
}

// The real decider never acts for a build that is not a release: this test
// binary is a source build, so a session start's header, however new, starts
// nothing, and nothing of this machine is read.
func TestClientFollowJob_ASourceBuildNeverFollows(t *testing.T) {
	require.False(t, isReleaseBuild())
	e := &env{relayHere: func() bool { panic("a source build reads nothing") }}
	cfg, err := config.LoadFrom("")
	require.NoError(t, err)
	cfg.Role, cfg.AdvertisedURL = config.RoleClient, "https://server.example:8081"
	exe, args := clientUpdateJob(context.Background(), e, cfg, "999.0.0")
	require.Empty(t, exe)
	require.Nil(t, args)
}

// The real world reads this machine through the hook's env: its platform and
// clock, and onClientComputer over its relay probe.
func TestClientFollowJob_HostWorldReadsTheEnv(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	relay := false
	e := &env{goos: "linux", now: func() time.Time { return now }, relayHere: func() bool { return relay }}
	cfg, err := config.LoadFrom("")
	require.NoError(t, err)
	cfg.Role, cfg.AdvertisedURL = config.RoleClient, config.RelaySocketURL
	w := hostClientFollow(e, cfg)
	require.Equal(t, "linux", w.goos)
	require.Equal(t, now, w.now())
	require.False(t, w.onClient(), "the daemon's own socket with no relay here is a server's")
	relay = true
	require.True(t, w.onClient(), "the same socket with a relay here is a client computer's")
}

// A directory this account cannot write is refused by the real check.
func TestClientFollowJob_WritableIsThisAccountsAnswer(t *testing.T) {
	dir := t.TempDir()
	require.True(t, dirWritableByMe(dir))
	require.False(t, dirWritableByMe(filepath.Join(dir, "missing")))
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	require.False(t, dirWritableByMe(dir))
	_, err := os.Stat(dir)
	require.False(t, errors.Is(err, fs.ErrNotExist))
}
