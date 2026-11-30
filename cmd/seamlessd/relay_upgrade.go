//go:build darwin || linux

package main

// seamlessd relay upgrade (owner decision D-2, 2026-11-30): on a client
// computer the relay runs root's own copy of seamlessd (relay.DefaultBinary)
// as its own account, and updating the computer replaces the owner's copy
// (~/.local/bin) alone, so the relay lags until root's copy is made again.
// This is the one command the owner runs for that, in their own terminal, as
// themselves: it checks that this seamlessd is a release no older than root's
// copy, runs block 2's copy, check and move of the root step for it
// (clientRelayUpgradeBlocks), restarts the relay, and waits until the relay
// answers again. Every root command goes through sudo by its full path, on
// the owner's terminal, where sudo asks for the password, so an agent cannot
// run it; --print prints the commands instead and runs nothing.
//
// Root never runs this binary or any other a non-root account could replace:
// root's copy is compared by its SHA-256 and the release it is -- its own
// `version`, which the owner runs only while the copy and every directory
// above it are root's alone (relayRootCopyRelease), else its build info, read
// from the file -- and root's commands only write what the owner's shell reads
// and check it before it goes into place. No root timer or watcher does this
// unattended.
//
// A computer whose owner handed the relay's account its binary
// (clientRelaySelfUpdateCommand) has a relay that updates itself
// (relay_self_serve.go): the upgrade refuses there, since block 2 would make
// the binary root's again and silently end that, unless --root-owned asks for
// exactly that. Then block 2 also removes what the self-update left beside
// the binary, and copies this seamlessd even when root's copy already has its
// bytes: the relay's account wrote that file.

import (
	"context"
	"debug/buildinfo"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/relay"
	"github.com/arctop/seamless/internal/shellcmd"
	"github.com/arctop/seamless/internal/update"
)

// errRelayUpgradeRefused marks an upgrade that refused before it ran
// anything.
var errRelayUpgradeRefused = errors.New("relay upgrade refused")

// errRelayUpgradeStopped marks an upgrade whose commands ran and stopped, or
// whose relay did not answer after them.
var errRelayUpgradeStopped = errors.New("relay upgrade stopped")

// The wait for the restarted relay: about 30 seconds in all, a probe every
// quarter second, each bounded on its own.
const (
	relayUpgradeWait         = 30 * time.Second
	relayUpgradePoll         = 250 * time.Millisecond
	relayUpgradeProbeTimeout = 5 * time.Second
)

// relayUpgradeEnv is what the upgrade reads of this computer and does to it.
// hostRelayUpgradeEnv is the real one; tests fake every part, the shell above
// all, so no test runs sudo, launchctl or systemctl.
type relayUpgradeEnv struct {
	goos string
	euid int
	// terminal reports a terminal on stdin and on stdout.
	terminal func() bool
	// exe is this seamlessd's path, symlinks resolved.
	exe func() (string, error)
	// version and distribution are this build's stamps.
	version, distribution string
	// binary is root's copy of seamlessd, the one the relay's service runs,
	// and socket the relay's socket.
	binary, socket string
	// installed reports whether the relay's service is installed here.
	installed func() bool
	// owners reads who owns root's copy and its directory, and the relay's
	// account's uid (the owner of its data directory).
	owners func() (relayBinOwners, uint32, error)
	// release is the release root's copy is (relayRootCopyRelease): its own
	// `version`, run as the owner only while root's alone, else its build
	// info; ok false when neither names one.
	release func(path string) (update.Version, bool)
	// shell runs one block, as the owner, on the owner's terminal.
	shell func(ctx context.Context, script string) error
	// socketFile reads the socket's file without following it, to tell the
	// one a restarted relay binds from the one before.
	socketFile func(path string) (os.FileInfo, error)
	// healthz sends GET /healthz through the socket: the status and the first
	// line of the answer.
	healthz func(ctx context.Context, socket string) (int, string, error)
	// wait bounds the wait for the restarted relay, and poll spaces its probes.
	wait, poll time.Duration
	out        io.Writer
}

// relayUpgradeRunShell runs a block through /bin/sh with the process's own
// stdin, stdout and stderr, so sudo asks on the owner's terminal. The tests
// replace it with one that refuses, so a test that reached the host's
// environment by mistake runs nothing.
var relayUpgradeRunShell = func(ctx context.Context, script string) error {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", script)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// hostRelayUpgradeEnv is this process on this computer.
func hostRelayUpgradeEnv() relayUpgradeEnv {
	return relayUpgradeEnv{
		goos: runtime.GOOS, euid: os.Geteuid(),
		terminal: func() bool { return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) },
		exe: func() (string, error) {
			exe, err := os.Executable()
			if err != nil {
				return "", err
			}
			return filepath.EvalSymlinks(exe)
		},
		version: version, distribution: distribution,
		binary: relay.DefaultBinary, socket: relay.DefaultSocketPath,
		installed: func() bool {
			isRelay, installed := relaySocketServer(hostRelaySocketEnv())
			return isRelay && installed
		},
		owners: func() (relayBinOwners, uint32, error) {
			inspect := relay.HostEnv().Inspect
			data, err := inspect(relay.DefaultDataDir)
			if err != nil {
				return relayBinOwners{}, 0, err
			}
			o, err := readRelayBinOwners(inspect, relay.DefaultBinary)
			return o, data.UID, err
		},
		release:    relayRootCopyRelease,
		shell:      relayUpgradeRunShell,
		socketFile: os.Lstat,
		healthz:    relayUpgradeHealthz,
		wait:       relayUpgradeWait, poll: relayUpgradePoll,
		out: os.Stdout,
	}
}

// runRelayUpgrade parses `seamlessd relay upgrade` and runs it until it ends,
// or until SIGINT or SIGTERM.
func runRelayUpgrade(args []string) error {
	set := flag.NewFlagSet("relay upgrade", flag.ContinueOnError)
	printOnly := set.Bool("print", false, "print the commands, to read or to run as an administrator, instead of running them")
	rootOwned := set.Bool("root-owned", false, "where the relay updates itself, make its binary root's again first, as the root step left it")
	if err := set.Parse(args); err != nil {
		return err
	}
	if set.NArg() > 0 {
		return fmt.Errorf("seamlessd relay upgrade: unexpected argument %q", set.Arg(0))
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return relayUpgrade(ctx, hostRelayUpgradeEnv(), relayUpgradeOptions{printOnly: *printOnly, rootOwned: *rootOwned})
}

// relayUpgradeOptions are one upgrade's flags.
type relayUpgradeOptions struct {
	// printOnly prints the commands and runs nothing.
	printOnly bool
	// rootOwned takes root's copy back from a relay that updates itself.
	rootOwned bool
}

// relayUpgradeRefusal is a refusal in the owner's words: nothing ran.
func relayUpgradeRefusal(format string, a ...any) error {
	return &ownerError{msg: "seamlessd relay upgrade: " + fmt.Sprintf(format, a...) + ". Nothing changed", cause: errRelayUpgradeRefused}
}

// relayUpgradeStop is a stop after commands ran, in the owner's words,
// wrapping what stopped it.
func relayUpgradeStop(err error, format string, a ...any) error {
	return &ownerError{msg: "seamlessd relay upgrade: " + fmt.Sprintf(format, a...), cause: fmt.Errorf("%w: %w", errRelayUpgradeStopped, err)}
}

// relayUpgradeNotTerminal is the refusal without the owner's terminal.
const relayUpgradeNotTerminal = "it is the owner's own terminal step: it needs a terminal on stdin and stdout, where sudo asks for " +
	"your password, so an agent cannot use it, and " + relayUpgradeNotBang + ". seamlessd relay upgrade --print prints its " +
	"commands, to read and then run as an administrator"

// relayUpgradeNotBang is why `!` in an agent's session cannot run it (seam
// approve's words).
const relayUpgradeNotBang = "neither can `!` in an agent's session, which runs it in the agent's shell, with no terminal"

// relayUpgradeSelfUpdating is the refusal on a computer whose relay updates
// itself.
func relayUpgradeSelfUpdating(binary string) error {
	return relayUpgradeRefusal("the relay's account owns %s (or the directory it is in), so the relay updates itself: it follows "+
		"the server's release on its own, and root's copy is not this command's to replace. To have root's copy back, kept by this "+
		"command as the root step left it, run seamlessd relay upgrade --root-owned", binary)
}

// relayUpgrade is one `seamlessd relay upgrade`: o.printOnly prints the
// commands and runs nothing, and needs no terminal.
func relayUpgrade(ctx context.Context, e relayUpgradeEnv, o relayUpgradeOptions) error {
	printOnly := o.printOnly
	if e.euid == 0 {
		return relayUpgradeRefusal("it runs as you, never as root: it runs sudo itself for root's commands, and root never runs a " +
			"seamlessd another account could replace. Run it again without sudo")
	}
	if !printOnly && !e.terminal() {
		return relayUpgradeRefusal("%s", relayUpgradeNotTerminal)
	}
	if !e.installed() {
		svc := clientRelayUnitPath()
		if e.goos == "darwin" {
			svc = clientRelayPlistPath()
		}
		return relayUpgradeRefusal("this computer has no relay's service (%s): it refreshes the binary of a relay seamlessd setup "+
			"installed, and setup prints the root step that installs one", svc)
	}
	owners, relayUID, err := e.owners()
	if err != nil {
		return relayUpgradeRefusal("cannot tell who owns root's copy of seamlessd, %s: %v", e.binary, err)
	}
	takeBack := owners.handedTo(relayUID)
	if takeBack && !o.rootOwned {
		return relayUpgradeSelfUpdating(e.binary)
	}
	if !update.IsReleaseBuild(e.distribution, e.version) {
		return relayUpgradeRefusal("this seamlessd is a source build (%s), and it puts a release alone into root's place: run it "+
			"from a release (the installer puts one in ~/.local/bin). For this build, block 2 of the root step seamlessd setup prints "+
			"copies it, and %s restarts the relay", e.version, relayRestartCommand(e.goos))
	}
	ours, _ := update.Parse(e.version) // IsReleaseBuild parsed it
	self, err := e.exe()
	if err != nil {
		return relayUpgradeRefusal("cannot locate this seamlessd to copy it: %v", err)
	}
	sum, err := clientExeSHA256(func() (string, error) { return self, nil })
	if err != nil {
		return relayUpgradeRefusal("cannot read this seamlessd, %s: %v", self, err)
	}
	if why := clientRelayUpgradeProblem(e.goos, self, sum); why != "" {
		return relayUpgradeRefusal("%s", why)
	}

	// Root's copy, compared by its SHA-256 and the release it is: run as the
	// owner only while root's alone (relayRootCopyRelease).
	theirs := "missing (the relay's service has nothing to run)"
	switch rootSum, err := clientExeSHA256(func() (string, error) { return e.binary, nil }); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return relayUpgradeRefusal("cannot read root's copy of seamlessd, %s, to compare it with this one: %v", e.binary, err)
	case rootSum == sum && !takeBack:
		fmt.Fprintf(e.out, "Root's copy of seamlessd, %s, which the relay's service runs, is this one already (%s, release %s): "+
			"nothing to copy.\nA relay started before it was copied runs the binary before until it restarts: %s\n",
			e.binary, self, ours, relayRestartCommand(e.goos))
		return nil
	default:
		v, named := e.release(e.binary)
		if named && v.Compare(ours) > 0 {
			return relayUpgradeRefusal("root's copy of seamlessd, %s, is release %s, newer than this one (%s, release %s): an upgrade "+
				"never puts an older release into root's place. Update this computer's seamlessd first, then run seamlessd relay "+
				"upgrade again", e.binary, v, self, ours)
		}
		theirs = "a build that names no release"
		if named {
			theirs = "release " + v.String()
		}
	}
	blocks := clientRelayUpgradeBlocks(e.goos, self, sum)
	if takeBack {
		blocks = clientRelayTakeBackBlocks(e.goos, self, sum)
		theirs += ", the relay's account's"
	}
	fmt.Fprintf(e.out, "Root's copy of seamlessd, %s, which the relay's service runs, is %s; this one, %s, is release %s.\n",
		e.binary, theirs, self, ours)

	if printOnly {
		fmt.Fprintln(e.out, "As an administrator, run these, reading them first. Paste each block whole: it stops at its first failure.")
		for i, b := range blocks {
			fmt.Fprintf(e.out, "\n%d. %s\n%s\n", i+1, b[0], rootstepChain(b[1:]))
		}
		fmt.Fprintf(e.out, "\nThen seamlessd doctor checks root's copy (relay.binary) and that the relay answers at %s (relay.socket).\n", e.socket)
		return nil
	}

	fmt.Fprintln(e.out, "Running these as an administrator: sudo asks for your password, and each block stops at its first failure.")
	fmt.Fprintf(e.out, "\n1. %s\n%s\n", blocks[0][0], pasIndent(rootstepChain(blocks[0][1:])))
	if err := e.shell(ctx, rootstepChain(blocks[0][1:])); err != nil {
		return relayUpgradeStop(err, "the copy stopped (%v), so root's copy is as it was and the relay runs it still. Nothing else ran", err)
	}
	// The socket the relay serves now, to tell it from the one the
	// restarted relay binds: a restart unlinks it (or the new relay removes
	// it as stale) and binds another.
	before, err := e.socketFile(e.socket)
	if err != nil {
		before = nil
	}
	fmt.Fprintf(e.out, "\n2. %s\n%s\n", blocks[1][0], pasIndent(rootstepChain(blocks[1][1:])))
	if err := e.shell(ctx, rootstepChain(blocks[1][1:])); err != nil {
		return relayUpgradeStop(err, "root's copy is this seamlessd now, but the relay's restart stopped (%v): restart it (%s); "+
			"until then it runs the binary before", err, relayRestartCommand(e.goos))
	}

	fmt.Fprintf(e.out, "\nWaiting for the relay to answer at %s (up to %s)...\n", e.socket, e.wait)
	status, line, err := relayUpgradeAwait(ctx, e, before)
	if err != nil {
		hint := ""
		if errors.Is(err, fs.ErrPermission) {
			hint = fmt.Sprintf(" (your account may not connect to it: the relay hands it to %s, which setup puts you in; on Linux "+
				"log out and back in once)", clientRelayGroup)
		}
		return relayUpgradeStop(err, "root's copy is this seamlessd and the relay's service restarted, but the relay does not answer "+
			"at %s: %v%s. Doctor run as the relay's account says why: %s -u %s -H %s doctor", e.socket, err, hint,
			shellcmd.Sudo, clientRelayAccount, relay.DefaultBinary)
	}
	serves := fmt.Sprintf("The relay serves again, running release %s", ours)
	switch {
	case status == http.StatusOK:
		fmt.Fprintf(e.out, "%s: the server answered /healthz through it.\n", serves)
	case strings.HasPrefix(relayErrorText(line), "seamless relay: "):
		fmt.Fprintf(e.out, "%s, and it says: %s\nseamlessd doctor says more.\n", serves, relayErrorText(line))
	case status == http.StatusUnauthorized:
		fmt.Fprintf(e.out, "%s, but the server refuses it (%s): pair it again (seamlessd doctor names the command).\n", serves, line)
	default:
		fmt.Fprintf(e.out, "%s; the server answered /healthz through it with %d: %s\nseamlessd doctor says more.\n", serves, status, line)
	}
	return nil
}

// relayUpgradeAwait waits, up to e.wait, until the relay answers /healthz
// through a socket other than before (the one the relay served before its
// restart; nil when there was none), and returns that answer. A socket this
// account may not connect to ends the wait at once: waiting changes nothing.
func relayUpgradeAwait(ctx context.Context, e relayUpgradeEnv, before os.FileInfo) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, e.wait)
	defer cancel()
	tick := time.NewTicker(e.poll)
	defer tick.Stop()
	var last error // every pass sets it before the select reads it
	for {
		switch now, err := e.socketFile(e.socket); {
		case err != nil:
			last = err
		case before != nil && os.SameFile(before, now) && before.ModTime().Equal(now.ModTime()):
			last = errors.New("the socket is still the one the relay served before its restart")
		default:
			status, line, err := e.healthz(ctx, e.socket)
			if err == nil {
				return status, line, nil
			}
			if errors.Is(err, fs.ErrPermission) {
				return 0, "", err
			}
			last = err
		}
		select {
		case <-ctx.Done():
			return 0, "", fmt.Errorf("no answer within %s (%w)", e.wait, last)
		case <-tick.C:
		}
	}
}

// relayUpgradeHealthz sends GET /healthz through the relay's socket, as
// doctor's relay.socket row does: the relay forwards it, so an answer is the
// relay serving.
func relayUpgradeHealthz(ctx context.Context, socket string) (int, string, error) {
	cfg := config.Defaults()
	cfg.AdvertisedURL = "unix://" + socket
	client, err := cfg.HTTPClient(relayUpgradeProbeTimeout)
	if err != nil {
		return 0, "", err
	}
	client.CheckRedirect = config.RefuseRedirect
	defer client.CloseIdleConnections()
	return relayHealthz(ctx, client, config.SocketBaseURL+"/healthz")
}

// relayRootCopyRelease is the release root's copy of seamlessd at path is:
// what its own `version` prints, run as this account while it is root's alone
// (relayRootCopyVersion), and only otherwise -- a copy the relay's account
// owns, which is never run -- what its build info names (relayBinaryRelease).
// The build info alone is not enough: a macOS release is built before its
// tag exists, so its Go build info names a pseudo-version, which no release
// parses as, and the older-release guard would never hold there.
func relayRootCopyRelease(path string) (update.Version, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), seamlessdVersionTimeout)
	defer cancel()
	return relayRootCopyReleaseWith(ctx, relayRootCopyVersion, relayBinaryRelease, path)
}

// relayRootCopyReleaseWith is relayRootCopyRelease with its guarded run
// (relayRootCopyVersion) and its build-info read injected.
func relayRootCopyReleaseWith(ctx context.Context, version func(context.Context, string) (update.Version, error),
	read func(string) (update.Version, bool), path string) (update.Version, bool) {
	if v, err := version(ctx, path); err == nil {
		return v, true
	}
	return read(path)
}

// relayBinaryRelease is the release a seamlessd binary names in its Go build
// info, read from the file and never by running it: the module version the
// release's tag stamps (go1.24 and later stamp it from the tag the build ran
// at). A modified tree's "+dirty" is cut, so it reads as the release it was
// made from. ok is false for a binary that names none: a build off a tag, a
// file that is no Go binary.
func relayBinaryRelease(path string) (update.Version, bool) {
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return update.Version{}, false
	}
	return update.Parse(moduleVersion(info.Main.Version))
}
