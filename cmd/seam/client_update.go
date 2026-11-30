package main

// A client computer's own binaries follow the server it dials
// (plan:client-updates, decision D-1): when the server's answer to a session
// start names a newer release than this seam, the hook starts an unattended
// update of this computer's seamlessd and seam to exactly that release.
//
// The decision runs on every session start, after the hook's reply is
// written and inside its few-second deadline, so it reads only what it must:
// the build stamps and the header first, then the config already loaded, one
// Lstat (whether a relay serves this computer), a few stats beside this
// executable, and the follower's small record. No network, no writes. What
// costs more -- the hooks' recorded seam, the release's signatures, the
// installer -- is the follower's (`seamlessd update --follow-server`), which
// records a refusal with a backoff, so a computer it will not update is
// asked again at most every few hours.

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/update"
)

// clientUpdateJob decides, at a session start, whether this computer's own
// binaries should follow the server: it returns the program to start detached
// (the seamlessd beside this seam) and its arguments, or "" and nil when there
// is nothing to do. serverBuild is the update.ServerBuildHeader the daemon
// answered with, "" when it sent none. It runs on every session start, so it
// must stay cheap: no network, a few file reads at most.
//
// Only a release build follows (constraint
// dev-and-fixture-daemons-never-self-update): a source build's version names
// no release it was built as, and nothing unattended keys on it.
func clientUpdateJob(_ context.Context, e *env, cfg config.Config, serverBuild string) (exe string, args []string) {
	own, ok := ownReleaseVersion()
	if !isReleaseBuild() || !ok {
		return "", nil
	}
	return decideClientFollow(hostClientFollow(e, cfg), cfg, own, serverBuild)
}

// clientFollowWorld is what the decision reads of this computer, injected so
// a test plays any layout under a temp dir and never this machine's own.
type clientFollowWorld struct {
	goos string
	// onClient reports whether cfg's daemon is on another computer
	// (onClientComputer): a peer_auth server's owner is role: client too.
	onClient func() bool
	// exe is this seam executable (os.Executable), resolve its symlinks
	// (filepath.EvalSymlinks), stat a path's file (os.Stat).
	exe     func() (string, error)
	resolve func(string) (string, error)
	stat    func(string) (fs.FileInfo, error)
	// writable reports whether this account may create files in dir: the
	// installer replaces the binaries by renaming new ones into it.
	writable func(dir string) bool
	// home is this account's home directory (os.UserHomeDir).
	home func() (string, error)
	// stateDir is the follower's record directory
	// (update.UserClientStateDir).
	stateDir func() (string, error)
	now      func() time.Time
}

// hostClientFollow is this computer, for cfg.
func hostClientFollow(e *env, cfg config.Config) clientFollowWorld {
	return clientFollowWorld{
		goos:     e.platform(),
		onClient: func() bool { return onClientComputer(e, cfg) },
		exe:      os.Executable,
		resolve:  filepath.EvalSymlinks,
		stat:     os.Stat,
		writable: dirWritableByMe,
		home:     os.UserHomeDir,
		stateDir: update.UserClientStateDir,
		now:      e.clock,
	}
}

// clientFollowSpawns reports whether a session start on goos can start the
// follower at all. The hook starts it detached (spawnFollowUp, which is
// spawnDetached), and spawnDetached has no Windows form yet: it only ever
// returns an error there, which the hook would print at every session start.
// Until it has one, a Windows client is updated by hand (`seamlessd update`).
func clientFollowSpawns(goos string) bool { return goos != "windows" }

// decideClientFollow is clientUpdateJob over w, for the release own this seam
// is. The gates, cheapest first:
//
//  1. the server's build names a release newer than own (update.ClientTarget):
//     a client follows its server, only forward, never GitHub's newest;
//  2. the config is a client's, and its daemon is on another computer
//     (onClientComputer): never on a server's own machine, whose owner's
//     config is role: client on the daemon's socket;
//  3. this computer's own config lets it follow (update.ClientFollows:
//     update.auto or update.check false is final);
//  4. the follower can be started detached on this OS (clientFollowSpawns);
//  5. this seam is an installer's: a file outside a Homebrew Caskroom, with
//     the seamlessd beside it, in a directory this account can write, and
//     the config loaded is the installer's ~/.config/seamless/seamless.yaml;
//  6. no follower is running, and the last one's backoff (or its hold after
//     a success) has passed for this release (update.ClientWait).
//
// It returns the seamlessd beside this seam and
// `update --follow-server X.Y.Z --config <the installer's config>`.
func decideClientFollow(w clientFollowWorld, cfg config.Config, own update.Version, serverBuild string) (string, []string) {
	target, ok := update.ClientTarget(serverBuild, own)
	if !ok || !cfg.IsClient() || !w.onClient() || !update.ClientFollows(cfg.Update) || !clientFollowSpawns(w.goos) {
		return "", nil
	}
	seamlessd, ok := w.sibling()
	if !ok {
		return "", nil
	}
	configPath, ok := w.installersConfig(cfg)
	if !ok {
		return "", nil
	}
	dir, err := w.stateDir()
	if err != nil {
		return "", nil
	}
	rec, err := update.ReadClientRecord(dir)
	if err != nil && !errors.Is(err, update.ErrClientRecordCorrupt) {
		// A record this account cannot read is a directory the follower
		// could not lock or write either: starting one would only fail. One
		// that does not decode is the follower's to replace.
		return "", nil
	}
	if update.ClientWait(rec, target, w.now()) != "" {
		return "", nil
	}
	return seamlessd, []string{"update", "--follow-server", target.String(), "--config", configPath}
}

// sibling is the seamlessd beside this seam, when this seam is a file the
// installer could have put there: symlinks resolved, outside a Homebrew
// Caskroom (brew owns those files), with a seamlessd regular file beside it,
// in a directory this account can write.
func (w clientFollowWorld) sibling() (string, bool) {
	exe, err := w.exe()
	if err != nil || exe == "" {
		return "", false
	}
	if exe, err = w.resolve(exe); err != nil || !filepath.IsAbs(exe) {
		return "", false
	}
	if strings.Contains(filepath.ToSlash(exe), "/Caskroom/") {
		return "", false
	}
	dir := filepath.Dir(exe)
	name := "seamlessd"
	if w.goos == "windows" {
		name = "seamlessd.exe"
	}
	seamlessd := filepath.Join(dir, name)
	info, err := w.stat(seamlessd)
	if err != nil || !info.Mode().IsRegular() || !w.writable(dir) {
		return "", false
	}
	return seamlessd, true
}

// installersConfig is the config this seam loaded, as an absolute path, when
// it is the installer's own (~/.config/seamless/seamless.yaml, compared as a
// file): the installer refuses any other, and a follower must rewire the
// hooks to exactly the file they read now.
func (w clientFollowWorld) installersConfig(cfg config.Config) (string, bool) {
	src := cfg.SourcePath()
	if src == "" {
		return "", false
	}
	abs, err := filepath.Abs(src)
	if err != nil {
		return "", false
	}
	home, err := w.home()
	if err != nil || home == "" {
		return "", false
	}
	a, err := w.stat(abs)
	if err != nil {
		return "", false
	}
	b, err := w.stat(filepath.Join(home, ".config", "seamless", "seamless.yaml"))
	if err != nil || !os.SameFile(a, b) {
		return "", false
	}
	return abs, true
}
