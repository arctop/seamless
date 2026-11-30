package main

// The client follower (`seamlessd update --follow-server`) in the updater's
// test world: the release server, the virtual Sigstore and the fake
// installer are the world's; the config is a client's, the server's release
// is whatever the test says, and the follower's record lives in a temp dir.
// Nothing reaches this machine's cache directory, a real installer or the
// network.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/hooks"
	"github.com/arctop/seamless/internal/relay"
	"github.com/arctop/seamless/internal/sshsig"
	"github.com/arctop/seamless/internal/update"
)

// clientFollowRig is a client computer in the updater's world.
type clientFollowRig struct {
	*world
	stateDir  string
	seam      string
	server    update.Version
	serverErr error
	relay     bool
	writable  bool
	exe       string
	reported  func() (update.Version, error) // nil: the installed seamlessd's content
}

// clientFollowKeyConfig is a key client's config: its server over TLS, with
// a device key of its own.
const clientFollowKeyConfig = "role: client\nserver_url: \"https://server.example:8081\"\nmcp:\n  api_key: \"example-device-key\"\n"

// clientFollowRelayConfig is a relay client's config: the relay's socket and
// no key.
const clientFollowRelayConfig = "role: client\nserver_url: \"unix:///opt/seamless/run/seamlessd.sock\"\n"

// clientFollowNeedsSockets skips a test of a socket server_url on Windows,
// where unix:///opt/... is no absolute path and the config does not load: a
// relay client is a macOS or Linux computer.
func clientFollowNeedsSockets(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a socket server_url names a Unix path")
	}
}

// newClientFollowRig stands up a client computer running from, whose server
// runs server, with Claude Code's hooks wired to the seam beside seamlessd.
func newClientFollowRig(t *testing.T, from, server string) *clientFollowRig {
	t.Helper()
	w := newWorld(t, "linux", "amd64", from)
	r := &clientFollowRig{
		world: w, stateDir: filepath.Join(filepath.Dir(w.home), "cache", "seamless", "client-update"),
		seam: filepath.Join(w.installDir, "seam"), server: mustVersion(t, server), writable: true, exe: w.exe,
	}
	require.NoError(t, os.WriteFile(r.seam, []byte("seam "+from+"\n"), 0o755))
	r.writeConfig(clientFollowKeyConfig)
	r.wireClaude(r.seam)
	w.installer = func(w *world, run installerRun) error {
		v := installerVersion(w.t, run)
		if err := os.WriteFile(w.exe, []byte("seamlessd "+v+"\n"), 0o755); err != nil {
			return err
		}
		return os.WriteFile(r.seam, []byte("seam "+v+"\n"), 0o755)
	}
	return r
}

// writeConfig replaces the client's config with body.
func (r *clientFollowRig) writeConfig(body string) {
	r.t.Helper()
	require.NoError(r.t, os.WriteFile(r.cfgPath, []byte(body), 0o600))
	var err error
	r.cfg, err = config.LoadFrom(r.cfgPath)
	require.NoError(r.t, err)
}

// wireClaude installs Seamless's Claude Code hooks running seamBin, as
// install-hooks does for this client.
func (r *clientFollowRig) wireClaude(seamBin string) {
	r.t.Helper()
	path := filepath.Join(r.home, ".claude", "settings.json")
	require.NoError(r.t, os.MkdirAll(filepath.Dir(path), 0o700))
	_, err := hooks.Install(hooks.InstallOptions{
		Client: hooks.ClientClaudeCode, SettingsPath: path, BaseURL: r.cfg.HookBaseURL(), APIKey: r.cfg.MCP.APIKey,
		SeamBin: seamBin, ConfigPath: r.cfgPath,
	})
	require.NoError(r.t, err)
}

// deps wires the follower to the rig.
func (r *clientFollowRig) deps() followDeps {
	d := followDeps{
		updaterDeps: r.world.deps(nil),
		stateDir:    func() (string, error) { return r.stateDir, nil },
		exe:         func() (string, error) { return r.exe, nil },
		relayHere:   func() bool { return r.relay },
		writable:    func(string) bool { return r.writable },
		binaryVersion: func(_ context.Context, path string) (update.Version, error) {
			if r.reported != nil {
				return r.reported()
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return update.Version{}, err
			}
			return parseSeamlessdVersion(string(raw))
		},
	}
	d.serverRelease = func(context.Context, config.Config) (update.Version, error) { return r.server, r.serverErr }
	return d
}

// follow runs the follower for target and returns its error and record.
func (r *clientFollowRig) follow(target string) (update.ClientRecord, error) {
	r.t.Helper()
	f, err := parseUpdateFlags([]string{"--follow-server", target, "--config", r.cfgPath})
	require.NoError(r.t, err)
	err = runFollowServer(context.Background(), f, r.deps())
	rec, rerr := update.ReadClientRecord(r.stateDir)
	require.NoError(r.t, rerr)
	return rec, err
}

// log is the follower's log.
func (r *clientFollowRig) log() string {
	r.t.Helper()
	raw, err := os.ReadFile(update.ClientLogPath(r.stateDir))
	require.NoError(r.t, err)
	return string(raw)
}

func TestClientFollowFlags(t *testing.T) {
	f, err := parseUpdateFlags([]string{"--follow-server", "0.11.4", "--config", "/home/example/.config/seamless/seamless.yaml"})
	require.NoError(t, err)
	require.Equal(t, "0.11.4", f.follow)
	require.True(t, f.set["follow-server"])
	for _, extra := range [][]string{{"--auto"}, {"--url", "https://example.com/install"}, {"--check"}, {"--dry-run"}} {
		_, err := parseUpdateFlags(append([]string{"--follow-server", "0.11.4", "--config", "/c.yaml"}, extra...))
		require.Error(t, err, "%v", extra)
	}
	_, err = parseUpdateFlags([]string{"--follow-server", "0.11.4", "--from", "0.11.3"})
	require.ErrorContains(t, err, "needs --auto")
	// The hook's command line, exactly as cmd/seam builds it, parses.
	f, err = parseUpdateFlags([]string{"--follow-server", "0.11.4", "--config", "/c.yaml"})
	require.NoError(t, err)
	require.Equal(t, "/c.yaml", f.config)
}

// The follower installs exactly the server's release with the release's own
// verified installer, over the install as it is, and records the success.
func TestClientFollowServer_InstallsTheServersReleaseAndRecords(t *testing.T) {
	r := newClientFollowRig(t, "0.11.3", "0.11.4")
	r.publish("0.11.4", releaseOpts{})
	r.publish("0.11.5", releaseOpts{}) // GitHub's newest: never the target
	before := time.Now().UTC()

	rec, err := r.follow("0.11.4")
	require.NoError(t, err)
	require.True(t, rec.OK, rec.Error)
	require.Equal(t, "0.11.3", rec.From.String())
	require.Equal(t, "0.11.4", rec.To.String())
	require.Zero(t, rec.Failures)
	require.False(t, rec.FinishedAt.Before(before))
	require.Equal(t, rec.FinishedAt.Add(update.ClientSuccessHold), rec.NextTry)

	require.Len(t, r.installs, 1)
	run := r.installs[0]
	require.True(t, run.unattended, "no terminal")
	env := envOf(t, run.env)
	require.Equal(t, "0.11.4", env["SEAMLESS_VERSION"])
	require.Equal(t, r.installDir, env["SEAMLESS_INSTALL_DIR"])
	require.Equal(t, r.pin("0.11.4"), env["SEAMLESS_CHECKSUMS_SHA256"])
	require.Equal(t, "claude", env["SEAMLESS_CLIENT"], "the clients already wired, never one added")
	for k := range env {
		if strings.HasPrefix(k, "SEAMLESS_") {
			require.Contains(t, installerKnobs, k, "only the follower's knobs reach the installer, never the inherited %s", k)
		}
	}
	require.NotContains(t, env, "SEAMLESS_MCP_API_KEY")
	require.Equal(t, "/usr/bin:/bin", env["PATH"], "the rest of the environment is inherited")
	require.Equal(t, "#!/bin/sh\n# the v0.11.4 installer\n", string(run.script))

	log := r.log()
	require.Contains(t, log, "client update: v0.11.3 -> v0.11.4")
	require.Contains(t, log, "the server runs v0.11.4")
	require.Contains(t, log, "confirm: ")
	require.NotContains(t, log, "example-device-key", "the key stays out of the log")

	info, err := os.Stat(update.ClientLockPath(r.stateDir))
	require.NoError(t, err, "the lock file stays, as every lock file does")
	require.True(t, info.Mode().IsRegular())
}

// A relay client is followed as a key client is: its socket server_url is a
// client computer's when the relay's data directory is there.
func TestClientFollowServer_ARelayClient(t *testing.T) {
	clientFollowNeedsSockets(t)
	r := newClientFollowRig(t, "0.11.3", "0.11.4")
	r.writeConfig(clientFollowRelayConfig)
	r.wireClaude(r.seam)
	r.publish("0.11.4", releaseOpts{})
	r.relay = true
	rec, err := r.follow("0.11.4")
	require.NoError(t, err)
	require.True(t, rec.OK, rec.Error)
	require.Len(t, r.installs, 1)
	env := envOf(t, r.installs[0].env)
	require.Equal(t, "claude", env["SEAMLESS_CLIENT"], "the socket's seam command hooks are the install's own")
	require.Equal(t, r.installDir, env["SEAMLESS_INSTALL_DIR"])
}

// Before it holds the lock the follower refuses what must never write a
// record: a source build, a target that is not exactly a release, a config
// that is not an absolute path, and a lock another follower holds.
func TestClientFollowServer_RefusesBeforeRecording(t *testing.T) {
	nothing := func(t *testing.T, r *clientFollowRig) {
		t.Helper()
		_, err := os.Stat(update.ClientRecordPath(r.stateDir))
		require.ErrorIs(t, err, os.ErrNotExist)
		require.Empty(t, r.installs)
	}
	t.Run("a source build", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		d := r.deps()
		d.distribution = update.DistributionSource
		f, err := parseUpdateFlags([]string{"--follow-server", "0.11.4", "--config", r.cfgPath})
		require.NoError(t, err)
		require.ErrorContains(t, runFollowServer(context.Background(), f, d), "release build")
		nothing(t, r)
	})
	for _, target := range []string{"v0.11.4", "0.11.4-rc1", "0.11", "latest"} {
		t.Run("target "+target, func(t *testing.T) {
			r := newClientFollowRig(t, "0.11.3", "0.11.4")
			f, err := parseUpdateFlags([]string{"--follow-server", target, "--config", r.cfgPath})
			require.NoError(t, err)
			require.ErrorContains(t, runFollowServer(context.Background(), f, r.deps()), "want a release version X.Y.Z")
			nothing(t, r)
		})
	}
	t.Run("a relative config", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		f, err := parseUpdateFlags([]string{"--follow-server", "0.11.4", "--config", "seamless.yaml"})
		require.NoError(t, err)
		require.ErrorContains(t, runFollowServer(context.Background(), f, r.deps()), "absolute path")
		nothing(t, r)
	})
	t.Run("another follower holds the lock", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		r.publish("0.11.4", releaseOpts{})
		require.NoError(t, os.MkdirAll(r.stateDir, 0o700))
		held, err := tryLockFile(update.ClientLockPath(r.stateDir))
		require.NoError(t, err)
		defer func() { _ = held.Close() }()
		_, err = r.follow("0.11.4")
		require.ErrorIs(t, err, errLockHeld)
		require.ErrorContains(t, err, "another client update is running")
		nothing(t, r)
	})
}

// Every gate refuses before anything is downloaded or run, and the refusal is
// recorded with a backoff, so the hook does not start the follower again at
// the next session start.
func TestClientFollowServer_GateRefusalsAreRecordedWithABackoff(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(t *testing.T, r *clientFollowRig)
		want   string
		target string // "" is 0.11.4, the server's release
	}{
		{"a server's own config", func(_ *testing.T, r *clientFollowRig) {
			r.writeConfig("mcp:\n  api_key: k\n")
		}, "not a client's config", ""},
		{"a peer_auth server's owner: the daemon's own socket, no relay here", func(t *testing.T, r *clientFollowRig) {
			clientFollowNeedsSockets(t)
			r.writeConfig(clientFollowRelayConfig)
		}, "no relay serves it here", ""},
		{"update.auto false in the client's config is final", func(_ *testing.T, r *clientFollowRig) {
			r.writeConfig(clientFollowKeyConfig + "update:\n  auto: false\n")
		}, "does not follow its server", ""},
		{"update.check false", func(_ *testing.T, r *clientFollowRig) {
			r.writeConfig(clientFollowKeyConfig + "update:\n  check: false\n")
		}, "does not follow its server", ""},
		{"the release this computer runs: only forward", func(_ *testing.T, r *clientFollowRig) {
			r.server = mustVersion(r.t, "0.11.3")
		}, "only moves forward", "0.11.3"},
		{"a config that is not the installer's", func(t *testing.T, r *clientFollowRig) {
			other := filepath.Join(r.home, "elsewhere.yaml")
			require.NoError(t, os.WriteFile(other, []byte(clientFollowKeyConfig), 0o600))
			r.cfgPath = other
		}, "not the installer's", ""},
		{"Homebrew's", func(t *testing.T, r *clientFollowRig) {
			cask := filepath.Join(r.home, "homebrew", "Caskroom", "seamless", "0.11.3")
			require.NoError(t, os.MkdirAll(cask, 0o700))
			r.exe = filepath.Join(cask, "seamlessd")
		}, "Homebrew", ""},
		{"no seam beside this seamlessd", func(t *testing.T, r *clientFollowRig) {
			require.NoError(t, os.Remove(r.seam))
		}, "no seam beside", ""},
		{"the hooks run another seam", func(t *testing.T, r *clientFollowRig) {
			other := filepath.Join(r.home, "opt", "seam")
			require.NoError(t, os.MkdirAll(filepath.Dir(other), 0o700))
			require.NoError(t, os.WriteFile(other, nil, 0o755))
			r.wireClaude(other)
		}, "disagree about where it lives", ""},
		{"a directory this account cannot write", func(_ *testing.T, r *clientFollowRig) {
			r.writable = false
		}, "cannot write", ""},
		{"the server went back since the hook asked", func(_ *testing.T, r *clientFollowRig) {
			r.server = mustVersion(r.t, "0.11.4")
		}, "a client never moves past its server", "0.11.5"},
		{"the server cannot be asked", func(_ *testing.T, r *clientFollowRig) {
			r.serverErr = errors.New("dial unix /opt/seamless/run/seamlessd.sock: connect: no such file or directory")
		}, "which release it runs", ""},
		{"update.release_signers that cannot be used", func(_ *testing.T, r *clientFollowRig) {
			r.writeConfig(clientFollowKeyConfig + "update:\n  release_signers: " + filepath.Join(r.home, "missing_signers") + "\n")
		}, "update.release_signers", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newClientFollowRig(t, "0.11.3", "0.11.4")
			r.publish("0.11.4", releaseOpts{})
			tc.setup(t, r)
			target := tc.target
			if target == "" {
				target = "0.11.4"
			}
			rec, err := r.follow(target)
			require.Error(t, err)
			require.ErrorContains(t, err, tc.want)
			require.False(t, rec.OK)
			require.Equal(t, update.StageGates, rec.Stage)
			require.Contains(t, rec.Error, tc.want)
			require.Equal(t, 1, rec.Failures)
			require.Equal(t, rec.FinishedAt.Add(update.ClientBackoffBase), rec.NextTry)
			require.Empty(t, r.installs, "nothing ran")
			require.NotEmpty(t, update.ClientWait(rec, mustVersion(t, target), rec.FinishedAt.Add(time.Minute)),
				"the hook holds off the next session start")
		})
	}
}

// A release that does not verify is refused exactly as the updater refuses
// it, before the installer runs.
func TestClientFollowServer_VerifiesTheReleaseAsTheUpdaterDoes(t *testing.T) {
	t.Run("an installer signed for another tag", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		r.publish("0.11.4", releaseOpts{installerSigner: signedFor("0.11.3")})
		rec, err := r.follow("0.11.4")
		require.Error(t, err)
		require.Equal(t, update.StageVerify, rec.Stage, rec.Error)
		require.Empty(t, r.installs)
	})
	t.Run("a release that is not published", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		rec, err := r.follow("0.11.4")
		require.Error(t, err)
		require.Equal(t, update.StageVerify, rec.Stage, rec.Error)
		require.Empty(t, r.installs)
	})
	t.Run("GitHub down", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		r.publish("0.11.4", releaseOpts{})
		r.setStatus("v0.11.4", http.StatusBadGateway)
		rec, err := r.follow("0.11.4")
		require.Error(t, err)
		require.Equal(t, update.StageFetch, rec.Stage, rec.Error)
	})
	t.Run("the client's own update.release_signers: the owner signed it", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		k := pinKey(t, sshsig.KeyEd25519)
		r.publish("0.11.4", releaseOpts{ownerKey: k})
		r.pinSigners(k)
		rec, err := r.follow("0.11.4")
		require.NoError(t, err)
		require.True(t, rec.OK, rec.Error)
		require.Contains(t, r.log(), "signature verified")
	})
	t.Run("the client's own update.release_signers: nobody it lists signed it", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		r.publish("0.11.4", releaseOpts{ownerKey: pinKey(t, sshsig.KeyEd25519)})
		r.pinSigners(pinKey(t, sshsig.KeyEd25519))
		rec, err := r.follow("0.11.4")
		require.Error(t, err)
		require.Equal(t, update.StageVerify, rec.Stage, rec.Error)
		require.Empty(t, r.installs)
	})
	t.Run("the client's own update.release_signers: no signature at all", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		r.publish("0.11.4", releaseOpts{})
		r.pinSigners(pinKey(t, sshsig.KeyEd25519))
		rec, err := r.follow("0.11.4")
		require.Error(t, err)
		require.Equal(t, update.StageVerify, rec.Stage, rec.Error)
		require.Contains(t, rec.Error, "no checksums.txt.sshsig")
		require.Empty(t, r.installs)
	})
}

// After the installer the follower asks the new seamlessd which release it
// is; anything but the target is a failure, as is the installer's own.
func TestClientFollowServer_ConfirmsWhatTheInstallerLeft(t *testing.T) {
	t.Run("the installer failed", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		r.publish("0.11.4", releaseOpts{})
		r.installer = func(*world, installerRun) error { return errors.New("exit status 1") }
		rec, err := r.follow("0.11.4")
		require.Error(t, err)
		require.Equal(t, update.StageInstall, rec.Stage, rec.Error)
	})
	t.Run("the installer left the old seamlessd", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		r.publish("0.11.4", releaseOpts{})
		r.installer = func(*world, installerRun) error { return nil }
		rec, err := r.follow("0.11.4")
		require.Error(t, err)
		require.Equal(t, update.StageConfirm, rec.Stage, rec.Error)
		require.Contains(t, rec.Error, "reports v0.11.3, not v0.11.4")
	})
	t.Run("the new seamlessd does not run", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		r.publish("0.11.4", releaseOpts{})
		r.reported = func() (update.Version, error) { return update.Version{}, errors.New("exec format error") }
		rec, err := r.follow("0.11.4")
		require.Error(t, err)
		require.Equal(t, update.StageConfirm, rec.Stage, rec.Error)
	})
}

// Failures in a row double the wait, up to a day; one that died running
// counts; a success starts the count again.
func TestClientFollowServer_FailuresInARowDoubleTheBackoff(t *testing.T) {
	r := newClientFollowRig(t, "0.11.3", "0.11.4")
	for i, want := range []time.Duration{6 * time.Hour, 12 * time.Hour, 24 * time.Hour, 24 * time.Hour} {
		rec, err := r.follow("0.11.4") // not published: a verify failure
		require.Error(t, err)
		require.Equal(t, i+1, rec.Failures)
		require.Equal(t, rec.FinishedAt.Add(want), rec.NextTry)
	}
	// A follower that died running: its record has a start and no finish.
	died := update.ClientRecord{From: mustVersion(t, "0.11.3"), To: mustVersion(t, "0.11.4"), StartedAt: time.Now().Add(-time.Hour), Failures: 4}
	require.NoError(t, update.WriteClientRecord(r.stateDir, died))
	rec, err := r.follow("0.11.4")
	require.Error(t, err)
	require.Equal(t, 6, rec.Failures, "the run that died and this one")

	r.publish("0.11.4", releaseOpts{})
	rec, err = r.follow("0.11.4")
	require.NoError(t, err)
	require.True(t, rec.OK)
	require.Zero(t, rec.Failures)

	require.Equal(t, 0, failuresBefore(update.ClientRecord{}))
}

// A record that does not decode is replaced, never a reason to stop.
func TestClientFollowServer_ReplacesARecordThatDoesNotDecode(t *testing.T) {
	r := newClientFollowRig(t, "0.11.3", "0.11.4")
	r.publish("0.11.4", releaseOpts{})
	require.NoError(t, os.MkdirAll(r.stateDir, 0o700))
	require.NoError(t, os.WriteFile(update.ClientRecordPath(r.stateDir), []byte("{"), 0o600))
	rec, err := r.follow("0.11.4")
	require.NoError(t, err)
	require.True(t, rec.OK)
}

func TestClientFollowParseServerRelease(t *testing.T) {
	for _, tc := range []struct {
		body, want, err string
	}{
		{`{"status":"ok","version":"0.11.4+abc1234","distribution":"release"}`, "0.11.4", ""},
		{`{"version":"0.11.4","distribution":"release"}`, "0.11.4", ""},
		{`{"version":"0.11.4+abc1234","distribution":"source"}`, "", "not a release build"},
		{`{"version":"0.11.4+abc1234"}`, "", "not a release build"},
		{`{"version":"0.0.0-dev","distribution":"release"}`, "", "is not a release"},
		{`{"version":"v0.11.4","distribution":"release"}`, "", "is not a release"},
		{`not json`, "", "/healthz"},
	} {
		got, err := parseServerRelease(strings.NewReader(tc.body))
		if tc.err != "" {
			require.ErrorContains(t, err, tc.err, tc.body)
			continue
		}
		require.NoError(t, err, tc.body)
		require.Equal(t, tc.want, got.String())
	}
}

// readServerRelease asks the daemon the config dials, through the config's
// own client.
func TestClientFollowReadServerRelease(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := &httptest.Server{Listener: ln, Config: &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprint(w, `{"status":"ok","version":"0.11.4+abc1234","distribution":"release"}`)
	})}}
	srv.Start()
	t.Cleanup(srv.Close)
	cfg := config.Defaults()
	cfg.Role, cfg.AdvertisedURL = config.RoleClient, "http://"+ln.Addr().String()
	got, err := readServerRelease(context.Background(), cfg)
	require.NoError(t, err)
	require.Equal(t, "0.11.4", got.String())

	cfg.AdvertisedURL = "http://" + ln.Addr().String() + "/"
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	_, err = readServerRelease(context.Background(), cfg)
	require.ErrorContains(t, err, "503")
}

func TestClientFollowParseSeamlessdVersion(t *testing.T) {
	v, err := parseSeamlessdVersion("seamlessd 0.11.4 (commit abc1234, built 2026-11-30T00:00:00Z, release build)\n")
	require.NoError(t, err)
	require.Equal(t, "0.11.4", v.String())
	for _, out := range []string{"", "seam 0.11.4", "seamlessd 0.0.0-dev (commit unknown, built unknown, source build)", "seamlessd v0.11.4"} {
		_, err := parseSeamlessdVersion(out)
		require.Error(t, err, out)
	}
}

// The real version check runs the program it is given, with none of this
// process's SEAMLESS_* variables.
func TestClientFollowSeamlessdVersion_RunsTheNewBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for seamlessd")
	}
	t.Setenv("SEAMLESS_CONFIG", "/must/not/reach/the/child.yaml")
	dir := t.TempDir()
	fake := filepath.Join(dir, "seamlessd")
	require.NoError(t, os.WriteFile(fake, []byte("#!/bin/sh\n[ -z \"${SEAMLESS_CONFIG:-}\" ] || { echo leaked; exit 1; }\n"+
		"[ \"$1\" = version ] || exit 2\necho 'seamlessd 0.11.4 (commit abc1234, built 2026-11-30T00:00:00Z, release build)'\n"), 0o755))
	v, err := seamlessdVersion(context.Background(), fake)
	require.NoError(t, err)
	require.Equal(t, "0.11.4", v.String())
}

// An attended `seamlessd update` on a client computer installs the release
// its server runs, never GitHub's newest (D-1), and installs nothing when
// this computer already runs it or a newer one; a release the owner pins
// still wins.
func TestClientFollowAttended_InstallsTheServersRelease(t *testing.T) {
	attended := func(t *testing.T, r *clientFollowRig, d updaterDeps, knobs ...string) (string, error) {
		t.Helper()
		d.environ = attendedEnv(r.world, knobs...)
		return runAttended(t, r.world, d)
	}
	t.Run("the server's release", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		r.publish("0.11.4", releaseOpts{})
		r.publish("0.11.5", releaseOpts{})
		out, err := attended(t, r, r.deps().updaterDeps)
		require.NoError(t, err, out)
		require.Contains(t, out, "v0.11.4")
		require.Contains(t, out, "the release its server runs")
		require.Len(t, r.installs, 1)
		require.Equal(t, "0.11.4", installerVersion(t, r.installs[0]))
	})
	t.Run("already the server's release", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.4", "0.11.4")
		r.publish("0.11.4", releaseOpts{})
		out, err := attended(t, r, r.deps().updaterDeps)
		require.NoError(t, err, out)
		require.Contains(t, out, "up to date: the release its server runs")
		require.Contains(t, out, "to reinstall it: SEAMLESS_VERSION=0.11.4 seamlessd update")
		require.Empty(t, r.installs)
	})
	t.Run("ahead of the server", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.5", "0.11.4")
		r.publish("0.11.4", releaseOpts{})
		out, err := attended(t, r, r.deps().updaterDeps)
		require.NoError(t, err, out)
		require.Contains(t, out, "ahead of its server")
		require.Empty(t, r.installs)
	})
	t.Run("the server cannot be asked", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		r.serverErr = errors.New("connection refused")
		out, err := attended(t, r, r.deps().updaterDeps)
		require.ErrorContains(t, err, "SEAMLESS_VERSION=X.Y.Z seamlessd update", out)
		require.Empty(t, r.installs)
	})
	t.Run("a relay left behind is named once the owner's copy is in", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		r.publish("0.11.4", releaseOpts{})
		d := r.deps().updaterDeps
		var asked []update.Version
		d.relayBehind = func(_ context.Context, _ config.Config, v update.Version) bool {
			asked = append(asked, v)
			return true
		}
		out, err := attended(t, r, d)
		require.NoError(t, err, out)
		require.Len(t, r.installs, 1)
		require.Equal(t, []update.Version{mustVersion(t, "0.11.4")}, asked, "the relay is compared with what was installed")
		require.Contains(t, out, relayBehindAfterUpdate)
		require.Greater(t, strings.Index(out, relayBehindAfterUpdate), strings.Index(out, "running the installer"), "said after the install")
	})
	t.Run("a current relay says nothing", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		r.publish("0.11.4", releaseOpts{})
		d := r.deps().updaterDeps
		d.relayBehind = func(context.Context, config.Config, update.Version) bool { return false }
		out, err := attended(t, r, d)
		require.NoError(t, err, out)
		require.Len(t, r.installs, 1)
		require.NotContains(t, out, "relay upgrade")
	})
	t.Run("nothing installed asks no relay", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.4", "0.11.4")
		r.publish("0.11.4", releaseOpts{})
		d := r.deps().updaterDeps
		d.relayBehind = func(context.Context, config.Config, update.Version) bool {
			t.Error("asked about the relay without installing")
			return true
		}
		out, err := attended(t, r, d)
		require.NoError(t, err, out)
		require.NotContains(t, out, "relay upgrade")
	})
	t.Run("a release the owner pins wins", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		r.publish("0.11.5", releaseOpts{})
		d := r.deps().updaterDeps
		d.serverRelease = func(context.Context, config.Config) (update.Version, error) {
			t.Error("a pin asks no server")
			return update.Version{}, errors.New("unreachable")
		}
		out, err := attended(t, r, d, "SEAMLESS_VERSION=0.11.5")
		require.NoError(t, err, out)
		require.Len(t, r.installs, 1)
		require.Equal(t, "0.11.5", installerVersion(t, r.installs[0]))
	})
}

// After an attended update the relay is named only when it is a relay's
// socket (never the peer_auth daemon's own), its service is installed, and
// its own seamlessd -- root's, at relay.DefaultBinary -- reports an older
// release than the one installed.
func TestClientFollowRelayBehind_AsksTheRelaysOwnSeamlessd(t *testing.T) {
	clientFollowNeedsSockets(t)
	load := func(t *testing.T, body string) config.Config {
		t.Helper()
		path := filepath.Join(t.TempDir(), "seamless.yaml")
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		cfg, err := config.LoadFrom(path)
		require.NoError(t, err)
		return cfg
	}
	socket := load(t, clientFollowRelayConfig)
	key := load(t, "role: client\nserver_url: \"https://server.example:8081\"\nmcp:\n  api_key: \"example-device-key\"\n")
	installed := func(goos string, paths ...string) relaySocketEnv {
		return relaySocketEnv{goos: goos, exists: func(p string) bool { return slices.Contains(paths, p) }}
	}
	relayMac := installed("darwin", clientRelayPlistPath())
	target := mustVersion(t, "0.11.4")
	tests := []struct {
		name    string
		env     relaySocketEnv
		cfg     config.Config
		version string // what the relay's seamlessd reports; "" fails
		want    bool
		asks    bool
	}{
		{"an older relay", relayMac, socket, "0.11.3", true, true},
		{"an older relay on Linux", installed("linux", "/etc/systemd/system/"+clientRelayUnit), socket, "0.11.3", true, true},
		{"a relay at the release", relayMac, socket, "0.11.4", false, true},
		{"a relay ahead", relayMac, socket, "0.11.5", false, true},
		{"a relay whose version cannot be read", relayMac, socket, "", false, true},
		{"a key client has no relay", relayMac, key, "0.11.3", false, false},
		{"the peer_auth daemon's own socket", installed("darwin", systemDaemonPlistDir+"/"+systemDaemonLabel+".plist"), socket, "0.11.3", false, false},
		{"a relay not installed yet", installed("darwin"), socket, "0.11.3", false, false},
		{"Windows has no relay", installed("windows", clientRelayPlistPath()), socket, "0.11.3", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var asked []string
			version := func(_ context.Context, path string) (update.Version, error) {
				asked = append(asked, path)
				if tt.version == "" {
					return update.Version{}, errors.New("exit status 1")
				}
				return mustVersion(t, tt.version), nil
			}
			require.Equal(t, tt.want, relayBehindWith(context.Background(), tt.env, version, tt.cfg, target))
			if tt.asks {
				require.Equal(t, []string{relay.DefaultBinary}, asked, "the relay's own seamlessd is asked")
			} else {
				require.Empty(t, asked)
			}
		})
	}
}
