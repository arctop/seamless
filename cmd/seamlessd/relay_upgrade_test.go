//go:build darwin || linux

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/relay"
	"github.com/arctop/seamless/internal/update"
)

// No test runs a block through the real shell: one that reached the host's
// environment by mistake gets this refusal, never sudo.
func init() {
	relayUpgradeRunShell = func(context.Context, string) error {
		return errors.New("test: relay upgrade's real shell is never run by a test")
	}
}

// relayUpgradeRig is a client computer for the upgrade: this seamlessd (a
// release 1.4.0) and root's copy (release 1.3.0, other bytes) as files of a
// temp dir, the relay's service installed, a terminal, a shell that records
// each block and runs none, and a relay that answers once it restarted.
type relayUpgradeRig struct {
	env     relayUpgradeEnv
	out     bytes.Buffer
	mu      sync.Mutex
	scripts []string
	probes  int
	self    string
}

func relayUpgradeNewRig(t *testing.T) *relayUpgradeRig {
	t.Helper()
	dir := t.TempDir()
	r := &relayUpgradeRig{self: filepath.Join(dir, "home", "seamlessd")}
	root := filepath.Join(dir, "opt", "seamlessd")
	for path, body := range map[string]string{r.self: "release 1.4.0", root: "release 1.3.0"} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o755))
	}
	r.env = relayUpgradeEnv{
		goos: runtime.GOOS, euid: 501,
		terminal: func() bool { return true },
		exe:      func() (string, error) { return r.self, nil },
		version:  "1.4.0", distribution: update.DistributionRelease,
		binary: root, socket: filepath.Join(dir, "run", "s.sock"),
		installed: func() bool { return true },
		// Root's copy and its directory are root's, as the root step leaves
		// them; the relay's account is uid 480.
		owners: func() (relayBinOwners, uint32, error) {
			return relayBinOwners{dir: filepath.Dir(root), binary: root,
				dirOf: relay.FileFacts{IsDir: true, Mode: fs.ModeDir | 0o755},
				binOf: relay.FileFacts{Mode: 0o755}}, 480, nil
		},
		release: func(string) (update.Version, bool) { return update.Version{Major: 1, Minor: 3}, true },
		shell: func(_ context.Context, script string) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.scripts = append(r.scripts, script)
			return nil
		},
		// No relay ran before the restart; one answers after it.
		socketFile: func(string) (os.FileInfo, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if len(r.scripts) < 2 {
				return nil, fs.ErrNotExist
			}
			return os.Stat(dir)
		},
		healthz: func(context.Context, string) (int, string, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.probes++
			return http.StatusOK, `{"status":"ok"}`, nil
		},
		wait: 10 * time.Second, poll: 5 * time.Millisecond,
	}
	r.env.out = &r.out
	return r
}

// relayUpgradeRan is the blocks the rig's shell was given.
func (r *relayUpgradeRig) ran() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.scripts...)
}

// relayUpgradeExpect is the two blocks, as one AND-list each, the upgrade
// runs for the rig's seamlessd.
func relayUpgradeExpect(t *testing.T, r *relayUpgradeRig) []string {
	t.Helper()
	sum, err := clientExeSHA256(func() (string, error) { return r.self, nil })
	require.NoError(t, err)
	var out []string
	for _, b := range clientRelayUpgradeBlocks(r.env.goos, r.self, sum) {
		out = append(out, rootstepChain(b[1:]))
	}
	return out
}

// requireRelayUpgradeRefused is a refusal in the owner's words that ran
// nothing and printed nothing.
func requireRelayUpgradeRefused(t *testing.T, r *relayUpgradeRig, err error, words ...string) {
	t.Helper()
	require.ErrorIs(t, err, errRelayUpgradeRefused)
	var said *ownerError
	require.ErrorAs(t, err, &said, "main prints the one line, not a log record")
	require.True(t, strings.HasPrefix(err.Error(), "seamlessd relay upgrade: "), err.Error())
	require.True(t, strings.HasSuffix(err.Error(), ". Nothing changed"), err.Error())
	for _, w := range words {
		require.Contains(t, err.Error(), w)
	}
	require.Empty(t, r.ran(), "nothing ran")
	require.Zero(t, r.probes, "nothing was probed")
	require.Empty(t, r.out.String(), "nothing was printed")
}

// It is the owner's own terminal step: without a terminal on stdin and
// stdout it refuses before it reads anything, naming --print.
func TestRelayUpgrade_RefusesWithoutATerminal(t *testing.T) {
	r := relayUpgradeNewRig(t)
	r.env.terminal = func() bool { return false }
	err := relayUpgrade(context.Background(), r.env, relayUpgradeOptions{})
	requireRelayUpgradeRefused(t, r, err, "the owner's own terminal step", "needs a terminal on stdin and stdout",
		"an agent cannot use it", "`!` in an agent's session", "seamlessd relay upgrade --print prints its commands")
}

// --print needs no terminal and runs nothing: it prints what this seamlessd
// and root's copy are, then the two blocks to paste, at the margin.
func TestRelayUpgrade_PrintNeedsNoTerminalAndRunsNothing(t *testing.T) {
	r := relayUpgradeNewRig(t)
	r.env.terminal = func() bool { return false }
	require.NoError(t, relayUpgrade(context.Background(), r.env, relayUpgradeOptions{printOnly: true}))
	require.Empty(t, r.ran(), "--print runs nothing")
	require.Zero(t, r.probes)
	out := r.out.String()
	want := relayUpgradeExpect(t, r)
	require.Equal(t, fmt.Sprintf("Root's copy of seamlessd, %s, which the relay's service runs, is release 1.3.0; this one, %s, is release 1.4.0.\n"+
		"As an administrator, run these, reading them first. Paste each block whole: it stops at its first failure.\n"+
		"\n1. root's copy of seamlessd: your shell reads this one, root stages it in its own directory, checks its SHA-256 and moves it into place\n%s\n"+
		"\n2. restart the relay, which runs the binary it started with until then\n%s\n"+
		"\nThen seamlessd doctor checks root's copy (relay.binary) and that the relay answers at %s (relay.socket).\n",
		r.env.binary, r.self, want[0], want[1], r.env.socket), out)

	// What it prints parses in every shell an owner pastes into.
	for _, block := range want {
		for _, sh := range rootstepShells(t) {
			res, err := exec.Command(sh, "-n", "-c", block+"\n").CombinedOutput()
			require.NoError(t, err, "%s:\n%s\n%s", sh, res, block)
		}
	}
}

// Root's copy is this seamlessd already: it says so and ends, with no sudo
// and no restart, whether asked to run or to print.
func TestRelayUpgrade_AlreadyCurrentRunsNothing(t *testing.T) {
	for _, printOnly := range []bool{false, true} {
		r := relayUpgradeNewRig(t)
		data, err := os.ReadFile(r.self)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(r.env.binary, data, 0o755))
		r.env.release = func(string) (update.Version, bool) { panic("an equal SHA-256 needs no release") }
		require.NoError(t, relayUpgrade(context.Background(), r.env, relayUpgradeOptions{printOnly: printOnly}))
		require.Empty(t, r.ran(), "no sudo at all")
		require.Zero(t, r.probes)
		require.Equal(t, fmt.Sprintf("Root's copy of seamlessd, %s, which the relay's service runs, is this one already (%s, release 1.4.0): "+
			"nothing to copy.\nA relay started before it was copied runs the binary before until it restarts: %s\n",
			r.env.binary, r.self, relayRestartCommand(runtime.GOOS)), r.out.String())
	}
}

// A source build is refused: the upgrade puts a release alone into root's
// place. A goreleaser snapshot is stamped release and still not one.
func TestRelayUpgrade_RefusesASourceBuild(t *testing.T) {
	for _, build := range [][2]string{
		{update.DistributionSource, "0.0.0-dev"},
		{update.DistributionSource, "1.4.0"},
		{update.DistributionRelease, "1.4.0-SNAPSHOT-abc1234"},
		{update.DistributionRelease, "0.0.0-dev"},
	} {
		for _, printOnly := range []bool{false, true} {
			r := relayUpgradeNewRig(t)
			r.env.distribution, r.env.version = build[0], build[1]
			err := relayUpgrade(context.Background(), r.env, relayUpgradeOptions{printOnly: printOnly})
			requireRelayUpgradeRefused(t, r, err, "this seamlessd is a source build ("+build[1]+")", "a release alone",
				"block 2 of the root step seamlessd setup prints", relayRestartCommand(runtime.GOOS))
		}
	}
}

// Root's copy naming a newer release than this one is refused: an upgrade
// never puts an older release in its place. The same release (other bytes)
// and a copy that names none go ahead, saying what root's copy is.
func TestRelayUpgrade_RefusesAnOlderRelease(t *testing.T) {
	r := relayUpgradeNewRig(t)
	r.env.release = func(path string) (update.Version, bool) {
		require.Equal(t, r.env.binary, path, "root's copy is the one read")
		return update.Version{Major: 1, Minor: 5}, true
	}
	err := relayUpgrade(context.Background(), r.env, relayUpgradeOptions{})
	requireRelayUpgradeRefused(t, r, err, "root's copy of seamlessd, "+r.env.binary+", is release 1.5.0, newer than this one ("+r.self+
		", release 1.4.0)", "never puts an older release", "Update this computer's seamlessd first")

	for name, tc := range map[string]struct {
		v     update.Version
		named bool
		says  string
	}{
		"the same release": {update.Version{Major: 1, Minor: 4}, true, "is release 1.4.0; this one"},
		"no release named": {update.Version{}, false, "is a build that names no release; this one"},
	} {
		r := relayUpgradeNewRig(t)
		r.env.release = func(string) (update.Version, bool) { return tc.v, tc.named }
		require.NoError(t, relayUpgrade(context.Background(), r.env, relayUpgradeOptions{printOnly: true}), name)
		require.Contains(t, r.out.String(), tc.says, name)
	}
}

// It runs as the owner, never as root (root never runs a seamlessd another
// account could replace), and only where setup installed a relay's service
// -- never on a server, whose /opt/seamless/bin is the daemon's.
func TestRelayUpgrade_RefusesRootAndAComputerWithoutARelay(t *testing.T) {
	for _, printOnly := range []bool{false, true} {
		r := relayUpgradeNewRig(t)
		r.env.euid = 0
		requireRelayUpgradeRefused(t, r, relayUpgrade(context.Background(), r.env, relayUpgradeOptions{printOnly: printOnly}), "it runs as you, never as root",
			"Run it again without sudo")

		r = relayUpgradeNewRig(t)
		r.env.installed = func() bool { return false }
		svc := clientRelayUnitPath()
		if runtime.GOOS == "darwin" {
			svc = clientRelayPlistPath()
		}
		requireRelayUpgradeRefused(t, r, relayUpgrade(context.Background(), r.env, relayUpgradeOptions{printOnly: printOnly}),
			"this computer has no relay's service ("+svc+")", "setup prints the root step that installs one")
	}
	def := hostRelayUpgradeEnv()
	require.Equal(t, relay.DefaultBinary, def.binary)
	require.Equal(t, relay.DefaultSocketPath, def.socket)
	require.Equal(t, relayUpgradeWait, def.wait)
	require.Equal(t, os.Geteuid(), def.euid)
	require.Error(t, def.shell(context.Background(), "true"), "a test never reaches the real shell")
}

// Run: the copy block, then the restart, each through the shell as printed,
// then a wait until the relay answers through its socket.
func TestRelayUpgrade_RunsTheCopyThenTheRestartThenWaits(t *testing.T) {
	r := relayUpgradeNewRig(t)
	require.NoError(t, relayUpgrade(context.Background(), r.env, relayUpgradeOptions{}))
	require.Equal(t, relayUpgradeExpect(t, r), r.ran())
	require.Equal(t, 1, r.probes)
	out := r.out.String()
	for _, want := range []string{
		"is release 1.3.0; this one, " + r.self + ", is release 1.4.0.\n",
		"Running these as an administrator: sudo asks for your password, and each block stops at its first failure.\n",
		"\n1. root's copy of seamlessd: ", pasIndent(relayUpgradeExpect(t, r)[0]),
		"\n2. restart the relay, ", pasIndent(relayUpgradeExpect(t, r)[1]),
		"Waiting for the relay to answer at " + r.env.socket + " (up to 10s)...\n",
		"The relay serves again, running release 1.4.0: the server answered /healthz through it.\n",
	} {
		require.Contains(t, out, want)
	}

	// Root's copy missing: the relay's service has nothing to run, and the
	// upgrade puts this one there.
	r = relayUpgradeNewRig(t)
	require.NoError(t, os.Remove(r.env.binary))
	r.env.release = func(string) (update.Version, bool) { panic("a missing copy names nothing") }
	require.NoError(t, relayUpgrade(context.Background(), r.env, relayUpgradeOptions{}))
	require.Len(t, r.ran(), 2)
	require.Contains(t, r.out.String(), "which the relay's service runs, is missing (the relay's service has nothing to run); this one")

	// The relay answers, but not well: it serves, and the words say so.
	for status, says := range map[int]string{
		http.StatusBadGateway:   "running release 1.4.0, and it says: seamless relay: the server does not answer\nseamlessd doctor says more.\n",
		http.StatusUnauthorized: "running release 1.4.0, but the server refuses it (unauthorized): pair it again",
		http.StatusForbidden:    "running release 1.4.0; the server answered /healthz through it with 403: forbidden\n",
	} {
		r = relayUpgradeNewRig(t)
		r.env.healthz = func(context.Context, string) (int, string, error) {
			switch status {
			case http.StatusBadGateway:
				return status, `{"error":"seamless relay: the server does not answer"}`, nil
			case http.StatusUnauthorized:
				return status, "unauthorized", nil
			}
			return status, "forbidden", nil
		}
		require.NoError(t, relayUpgrade(context.Background(), r.env, relayUpgradeOptions{}), status)
		require.Contains(t, r.out.String(), says, status)
	}
}

// A block that fails stops the upgrade there: a failed copy leaves root's
// copy as it was and restarts nothing; a failed restart says to restart it.
func TestRelayUpgrade_StopsWhereABlockFails(t *testing.T) {
	boom := errors.New("exit status 1")
	for n, says := range map[int]string{
		1: "the copy stopped (exit status 1), so root's copy is as it was and the relay runs it still. Nothing else ran",
		2: "root's copy is this seamlessd now, but the relay's restart stopped (exit status 1): restart it (" +
			relayRestartCommand(runtime.GOOS) + "); until then it runs the binary before",
	} {
		r := relayUpgradeNewRig(t)
		record := r.env.shell
		r.env.shell = func(ctx context.Context, script string) error {
			_ = record(ctx, script)
			if len(r.ran()) == n {
				return boom
			}
			return nil
		}
		err := relayUpgrade(context.Background(), r.env, relayUpgradeOptions{})
		require.ErrorIs(t, err, errRelayUpgradeStopped)
		require.ErrorIs(t, err, boom)
		require.Equal(t, "seamlessd relay upgrade: "+says, err.Error())
		require.Len(t, r.ran(), n)
		require.Zero(t, r.probes, "no wait after a block that failed")
	}
}

// The wait gives up after its deadline, naming doctor as the relay's
// account; a socket this account may not connect to ends it at once.
func TestRelayUpgrade_WaitGivesUp(t *testing.T) {
	r := relayUpgradeNewRig(t)
	r.env.wait = 50 * time.Millisecond
	r.env.healthz = func(context.Context, string) (int, string, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.probes++
		return 0, "", syscall.ECONNREFUSED
	}
	err := relayUpgrade(context.Background(), r.env, relayUpgradeOptions{})
	require.ErrorIs(t, err, errRelayUpgradeStopped)
	require.ErrorIs(t, err, syscall.ECONNREFUSED)
	require.Contains(t, err.Error(), "root's copy is this seamlessd and the relay's service restarted, but the relay does not answer at "+
		r.env.socket+": no answer within 50ms")
	require.Contains(t, err.Error(), "Doctor run as the relay's account says why: /usr/bin/sudo -u _seamless -H /opt/seamless/bin/seamlessd doctor")
	require.NotContains(t, err.Error(), "log out")
	require.Positive(t, r.probes)

	r = relayUpgradeNewRig(t)
	r.env.healthz = func(context.Context, string) (int, string, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.probes++
		return 0, "", &net.OpError{Op: "dial", Net: "unix", Err: os.NewSyscallError("connect", syscall.EACCES)}
	}
	err = relayUpgrade(context.Background(), r.env, relayUpgradeOptions{})
	require.ErrorIs(t, err, fs.ErrPermission)
	require.Contains(t, err.Error(), "your account may not connect to it: the relay hands it to _seamlessowner")
	require.Equal(t, 1, r.probes, "permission does not come with waiting")
}

// The wait tells the restarted relay from the one before: a socket that is
// still the old relay's -- answering, but not as the new one -- is not taken
// for it, and the new relay's socket, bound in its place, is. Real sockets,
// and the real probe through them.
func TestRelayUpgrade_WaitsForTheRestartedRelaysOwnSocket(t *testing.T) {
	base, err := os.MkdirTemp("", "ru") // macOS caps a socket path at 104 bytes
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	sock := filepath.Join(base, "s.sock")
	serve := func(answer string) (stop func()) {
		ln, err := net.Listen("unix", sock)
		require.NoError(t, err)
		srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if answer == "old" {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(`{"error":"seamless relay: the relay before the restart"}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		})}
		done := make(chan struct{})
		go func() { defer close(done); _ = srv.Serve(ln) }()
		return func() { _ = srv.Close(); <-done }
	}
	stopOld := serve("old")
	var stopNew func()
	t.Cleanup(func() {
		stopOld()
		if stopNew != nil {
			stopNew()
		}
	})

	r := relayUpgradeNewRig(t)
	r.env.socket, r.env.socketFile, r.env.healthz = sock, os.Lstat, relayUpgradeHealthz
	r.env.wait = 20 * time.Second
	// The restart returns while the old relay still serves; the new one binds
	// its socket only after the wait has looked at the old one three times.
	looks := 0
	r.env.socketFile = func(path string) (os.FileInfo, error) {
		if len(r.ran()) == 2 {
			if looks++; looks == 4 {
				stopOld() // unlinks the old socket, as a relay's stop does
				stopOld = func() {}
				stopNew = serve("new")
			}
		}
		return os.Lstat(path)
	}
	require.NoError(t, relayUpgrade(context.Background(), r.env, relayUpgradeOptions{}))
	require.GreaterOrEqual(t, looks, 4)
	require.Contains(t, r.out.String(), "The relay serves again, running release 1.4.0: the server answered /healthz through it.\n")
	require.NotContains(t, r.out.String(), "the relay before the restart")
}

// Root's copy names its release in its Go build info: the module version
// the release's tag stamps, read from the file. A modified tree's +dirty
// reads as its release; a build off a tag, or no Go binary at all, names
// none.
func TestRelayUpgradeBinaryRelease(t *testing.T) {
	for v, want := range map[string]string{"v1.2.3": "1.2.3", "v1.2.4+dirty": "1.2.4", "v0.13.0": "0.13.0"} {
		got, ok := update.Parse(moduleVersion(v))
		require.True(t, ok, v)
		require.Equal(t, want, got.String(), v)
	}
	for _, v := range []string{"(devel)", "", "v0.0.0-20261130205301-c96302bd6387", "v1.2.3-rc.1"} {
		_, ok := update.Parse(moduleVersion(v))
		require.False(t, ok, v)
	}
	script := filepath.Join(t.TempDir(), "seamlessd")
	require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755))
	_, ok := relayBinaryRelease(script)
	require.False(t, ok, "no Go binary")
	_, ok = relayBinaryRelease(filepath.Join(t.TempDir(), "none"))
	require.False(t, ok, "no file")
	self, err := os.Executable()
	require.NoError(t, err)
	_, ok = relayBinaryRelease(self)
	require.False(t, ok, "a test binary is (devel)")
}

// Every root command the upgrade prints or runs names sudo and its tools by
// their full paths (L4).
func TestRelayUpgradeL4(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		for i, b := range clientRelayUpgradeBlocks(goos, "/h/.local/bin/seamlessd", relayUpgradeTestSum) {
			l4RequireNoBareRootCommand(t, fmt.Sprintf("relay upgrade %s block %d", goos, i+1), rootstepChain(b[1:]))
		}
	}
}

// The copy block runs for real under /bin/sh, as the owner's shell runs it,
// with every root tool a stand-in and /opt under a scratch directory: on a
// layout setup made, it puts this seamlessd in root's place, and running it
// again changes nothing; a source that is not the binary hashed leaves
// root's copy as it was.
func TestRelayUpgrade_CopyBlockRunsOnAnExistingLayout(t *testing.T) {
	scratch := t.TempDir()
	bin := filepath.Join(scratch, "opt", "seamless", "bin")
	require.NoError(t, os.MkdirAll(bin, 0o755))
	root := filepath.Join(bin, "seamlessd")
	require.NoError(t, os.WriteFile(root, []byte("release 1.3.0"), 0o755))

	r := relayUpgradeNewRig(t)
	r.env.binary = root
	var sudo []string
	record := r.env.shell
	r.env.shell = func(ctx context.Context, script string) error {
		_ = record(ctx, script)
		log, err := rootstepRunBlock(t, script+"\n", scratch)
		_ = os.Remove(filepath.Join(scratch, "sudo.log"))
		for _, line := range strings.Split(strings.TrimSuffix(log, "\n"), "\n") {
			sudo = append(sudo, strings.ReplaceAll(strings.TrimSuffix(line, "\037"), "\037", " "))
		}
		return err
	}
	require.NoError(t, relayUpgrade(context.Background(), r.env, relayUpgradeOptions{}))
	got, err := os.ReadFile(root)
	require.NoError(t, err)
	require.Equal(t, "release 1.4.0", string(got), "root's copy is this seamlessd")
	_, err = os.Stat(filepath.Join(bin, ".seamlessd.new"))
	require.ErrorIs(t, err, fs.ErrNotExist, "nothing staged is left")
	for _, s := range sudo {
		for _, never := range []string{"dscl", "useradd", "usermod", "groupadd", "daemon-account", "relay pair"} {
			require.NotContains(t, s, never)
		}
	}
	restart := "kickstart -k system/com.arctop.seamless.relay"
	if runtime.GOOS == "linux" {
		restart = "systemctl restart seamless-relay"
	}
	require.Contains(t, strings.Join(sudo, "\n"), restart)

	// Again, on the layout the first run left: root's copy is this one, so it
	// ends before any sudo.
	r.out.Reset()
	sudo = nil
	require.NoError(t, relayUpgrade(context.Background(), r.env, relayUpgradeOptions{}))
	require.Empty(t, sudo)
	require.Contains(t, r.out.String(), "is this one already")

	// The copy block itself, run twice over: the same result.
	sum, err := clientExeSHA256(func() (string, error) { return r.self, nil })
	require.NoError(t, err)
	block := rootstepChain(clientRelayUpgradeBlocks(runtime.GOOS, r.self, sum)[0][1:]) + "\n"
	for range 2 {
		_, err := rootstepRunBlock(t, block, scratch)
		require.NoError(t, err)
		got, err := os.ReadFile(root)
		require.NoError(t, err)
		require.Equal(t, "release 1.4.0", string(got))
	}

	// A source rewritten after it was hashed: the check stops the block, and
	// root's copy is as it was.
	require.NoError(t, os.WriteFile(root, []byte("release 1.3.0"), 0o755))
	require.NoError(t, os.WriteFile(r.self, []byte("not the binary hashed"), 0o755))
	_, err = rootstepRunBlock(t, block, scratch)
	require.Error(t, err)
	got, err = os.ReadFile(root)
	require.NoError(t, err)
	require.Equal(t, "release 1.3.0", string(got))
}

// `seamlessd relay upgrade` settles its arguments before it reads anything,
// and the help names it.
func TestRelayUpgrade_SettlesItsArguments(t *testing.T) {
	require.ErrorContains(t, runRelay([]string{"upgrade", "extra"}), `seamlessd relay upgrade: unexpected argument "extra"`)
	require.Error(t, runRelay([]string{"upgrade", "--bogus"}))
	require.ErrorContains(t, runRelay(nil), "name a command: serve, pair or upgrade")
	require.ErrorContains(t, runRelay([]string{"bogus"}), `valid commands are serve, pair, upgrade`)
	require.Contains(t, relayUsageText(), "seamlessd relay upgrade [--print]")
	require.Contains(t, relayUsageText(), "no older than root's copy, "+relay.DefaultBinary)
}

// relayUpgradeHandOver makes the rig's relay one that updates itself: its
// account (uid 480) owns root's copy, or the directory, or both.
func relayUpgradeHandOver(r *relayUpgradeRig, dir, file bool) {
	r.env.owners = func() (relayBinOwners, uint32, error) {
		o := relayBinOwners{dir: filepath.Dir(r.env.binary), binary: r.env.binary,
			dirOf: relay.FileFacts{IsDir: true, Mode: fs.ModeDir | 0o755}, binOf: relay.FileFacts{Mode: 0o755}}
		if dir {
			o.dirOf.UID = 480
		}
		if file {
			o.binOf.UID = 480
		}
		return o, 480, nil
	}
}

// Where the relay updates itself -- its account owns root's copy or the
// directory it is in -- the upgrade would make them root's again and end
// that silently: it refuses, run or print, naming --root-owned.
func TestRelayUpgrade_RefusesWhereTheRelayUpdatesItself(t *testing.T) {
	for _, handed := range [][2]bool{{true, true}, {true, false}, {false, true}} {
		for _, printOnly := range []bool{false, true} {
			r := relayUpgradeNewRig(t)
			relayUpgradeHandOver(r, handed[0], handed[1])
			r.env.release = func(string) (update.Version, bool) { panic("nothing is read of the relay's copy") }
			err := relayUpgrade(context.Background(), r.env, relayUpgradeOptions{printOnly: printOnly})
			requireRelayUpgradeRefused(t, r, err, "the relay's account owns "+r.env.binary+" (or the directory it is in), so the relay "+
				"updates itself", "run seamlessd relay upgrade --root-owned")
		}
	}
	// Who owns it cannot be told: refused too.
	r := relayUpgradeNewRig(t)
	r.env.owners = func() (relayBinOwners, uint32, error) { return relayBinOwners{}, 0, fs.ErrPermission }
	requireRelayUpgradeRefused(t, r, relayUpgrade(context.Background(), r.env, relayUpgradeOptions{}),
		"cannot tell who owns root's copy of seamlessd")
	// --root-owned where root owns it already changes nothing about the run.
	r = relayUpgradeNewRig(t)
	require.NoError(t, relayUpgrade(context.Background(), r.env, relayUpgradeOptions{rootOwned: true}))
	require.Equal(t, relayUpgradeExpect(t, r), r.ran())
}

// --root-owned takes root's copy back from a relay that updates itself: the
// take-back blocks, run (or printed) as the upgrade's are, even when root's
// copy already has this seamlessd's bytes -- the relay's account wrote it.
func TestRelayUpgrade_RootOwnedTakesTheBinaryBack(t *testing.T) {
	r := relayUpgradeNewRig(t)
	relayUpgradeHandOver(r, true, true)
	data, err := os.ReadFile(r.self)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(r.env.binary, data, 0o755))
	require.NoError(t, relayUpgrade(context.Background(), r.env, relayUpgradeOptions{rootOwned: true}))
	sum, err := clientExeSHA256(func() (string, error) { return r.self, nil })
	require.NoError(t, err)
	var want []string
	for _, b := range clientRelayTakeBackBlocks(r.env.goos, r.self, sum) {
		want = append(want, rootstepChain(b[1:]))
	}
	require.Equal(t, want, r.ran())
	require.Contains(t, r.out.String(), "is release 1.3.0, the relay's account's; this one, "+r.self+", is release 1.4.0.\n")
	require.Contains(t, r.out.String(), "\n1. root's copy of seamlessd again: root takes its directory back")
	require.Contains(t, r.out.String(), "The relay serves again, running release 1.4.0")

	// Printed, the same blocks.
	r = relayUpgradeNewRig(t)
	relayUpgradeHandOver(r, true, false)
	require.NoError(t, relayUpgrade(context.Background(), r.env, relayUpgradeOptions{rootOwned: true, printOnly: true}))
	require.Empty(t, r.ran())
	sum, err = clientExeSHA256(func() (string, error) { return r.self, nil })
	require.NoError(t, err)
	require.Contains(t, r.out.String(), rootstepChain(clientRelayTakeBackBlocks(r.env.goos, r.self, sum)[0][1:]))

	// A copy the relay put there that names a newer release is still never
	// replaced by an older one.
	r = relayUpgradeNewRig(t)
	relayUpgradeHandOver(r, true, true)
	r.env.release = func(string) (update.Version, bool) { return update.Version{Major: 1, Minor: 5}, true }
	requireRelayUpgradeRefused(t, r, relayUpgrade(context.Background(), r.env, relayUpgradeOptions{rootOwned: true}),
		"is release 1.5.0, newer than this one")
}

// The flag parses, and its help names what it does.
func TestRelayUpgrade_RootOwnedFlag(t *testing.T) {
	err := runRelayUpgrade([]string{"--root-owned", "extra"})
	require.ErrorContains(t, err, `unexpected argument "extra"`)
	require.Contains(t, relayUsageText(), "--root-owned")
}
