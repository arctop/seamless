package main

// Doctor's "client.update" row on a client computer (role: client), and the
// rows `seamlessd update --check` adds there (update_check_client.go):
// whether this computer's binaries follow its server by themselves
// (plan:client-updates) and, when they do, what the follower last did -- its
// record, update.ReadClientRecord -- against the release the server runs now.
//
// Whether it follows is judged as a session start and the follower judge it:
// a release build, an OS whose session start can start the follower, then the
// follower's own gates on this computer (configRefusal, layoutRefusal), so
// the row and the follower never disagree. Nothing here writes a file or runs
// a program; it asks the server's /healthz once. Every version shown is a
// parsed one (constraint update-surfaces-render-parsed-versions-only).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/update"
)

// clientFollowView is what this computer's follower is and did.
type clientFollowView struct {
	// off says why this computer does not follow its server by itself, ""
	// when it does; byHand reports whether `seamlessd update` is the owner's
	// way instead (not for Homebrew's binaries, or on the daemon's own
	// computer).
	off    string
	byHand bool
	// own is this seamlessd's release; ownOK is false for a build that names
	// none.
	own   update.Version
	ownOK bool
	// server is the release the server runs; serverErr says why it is not
	// known.
	server    update.Version
	serverErr error
	// dir is the follower's directory ("" with no cache folder), rec its
	// record, and recErr why the record could not be read.
	dir    string
	rec    update.ClientRecord
	recErr error
	now    time.Time
}

// loadClientFollowView reads this computer, for cfg loaded from configPath
// (absolute; "" when no file was loaded), through d.
func loadClientFollowView(ctx context.Context, cfg config.Config, configPath string, d followDeps) clientFollowView {
	v := clientFollowView{now: d.now()}
	if update.IsReleaseBuild(d.distribution, d.version) {
		v.own, v.ownOK = update.Parse(d.version)
	}
	v.off, v.byHand = followOff(cfg, configPath, d)
	if d.serverRelease == nil {
		v.serverErr = errors.New("no way to ask the server which release it runs")
	} else {
		v.server, v.serverErr = d.serverRelease(ctx, cfg)
	}
	if d.stateDir == nil {
		v.recErr = errors.New("no cache folder")
		return v
	}
	v.dir, v.recErr = d.stateDir()
	if v.recErr == nil {
		v.rec, v.recErr = update.ReadClientRecord(v.dir)
	}
	return v
}

// followOff says why this computer does not follow its server by itself, ""
// when it does, and whether `seamlessd update` by hand is the way instead.
// In order: a session start starts the follower only from a release build
// (constraint dev-and-fixture-daemons-never-self-update) and not on Windows
// (cmd/seam clientFollowSpawns); the follower needs the installer's config
// file; then the follower's own gates on this computer.
func followOff(cfg config.Config, configPath string, d followDeps) (string, bool) {
	switch {
	case !update.IsReleaseBuild(d.distribution, d.version):
		return "this seamlessd is not a published release, and only a release follows its server", false
	case d.goos == "windows":
		return "a session start on Windows cannot start an update yet", true
	case configPath == "":
		return "no config file is loaded, and only an install with the installer's ~/.config/seamless/seamless.yaml follows its server", true
	}
	err := d.configRefusal(cfg, configPath)
	if err == nil {
		_, _, err = d.layoutRefusal(configPath)
	}
	if err == nil {
		return "", false
	}
	return err.Error(), !errors.As(err, new(notByHand))
}

// byHandWords is the owner's way to update this computer when it does not
// follow its server by itself.
func (v clientFollowView) byHandWords() string {
	if v.serverErr != nil {
		return "seamlessd update installs the server's release by hand"
	}
	return fmt.Sprintf("seamlessd update installs the server's release, v%s, by hand", v.server)
}

// recordUnreadable reports a record that exists but cannot be read: the hook
// then starts no follower, which could not lock or write there either. One
// that does not decode is not: the next follower replaces it.
func (v clientFollowView) recordUnreadable() bool {
	return v.recErr != nil && !errors.Is(v.recErr, update.ErrClientRecordCorrupt)
}

// running reports a follower that started within update.ClientRunWindow and
// has not finished: the hook starts no other.
func (v clientFollowView) running() bool {
	r := v.rec
	return !r.StartedAt.IsZero() && !r.Finished() && v.now.Before(r.StartedAt.Add(update.ClientRunWindow))
}

// behind reports a server whose release is newer than this computer's.
func (v clientFollowView) behind() bool {
	return v.ownOK && v.serverErr == nil && v.server.Compare(v.own) > 0
}

// failing reports a last run that failed while what it was for still
// concerns this computer: the release it tried is still ahead of this one,
// and the server, when known, still runs a newer release than this one.
func (v clientFollowView) failing() bool {
	r := v.rec
	if !r.Finished() || r.OK {
		return false
	}
	if v.ownOK && v.own.Compare(r.To) >= 0 {
		return false
	}
	return v.serverErr != nil || !v.ownOK || v.behind()
}

// due reports whether the next session start starts the follower, as the
// hook decides it (update.ClientWait), for the server's release.
func (v clientFollowView) due() bool {
	return v.behind() && update.ClientWait(v.rec, v.server, v.now) == ""
}

// nextWords says when the next try comes after a failure (failing): at the
// next session start -- at once for a server that moved past the release
// that failed -- or after the backoff.
func (v clientFollowView) nextWords() string {
	switch {
	case v.due() && v.server == v.rec.To:
		return fmt.Sprintf("the next session start tries v%s again", v.server)
	case v.due():
		return fmt.Sprintf("the next session start tries v%s, the server's release now", v.server)
	case !v.now.Before(v.rec.NextTry):
		return "the next session start tries again"
	default:
		return "the next try is " + v.heldUntil()
	}
}

// heldWords says when, and why, the hook holds back the next update for the
// server's release: the backoff after a failure, or the hold after a
// success (update.ClientWait).
func (v clientFollowView) heldWords() string {
	return "the next try is " + v.heldUntil() + ", " + v.heldWhy()
}

// heldUntil is when the hold ends: "after <time> (in <span>)".
func (v clientFollowView) heldUntil() string {
	return fmt.Sprintf("after %s (%s)", v.rec.NextTry.Local().Format(timeLayout), whenText(v.rec.NextTry, v.now))
}

// heldWhy names what holds the next update back.
func (v clientFollowView) heldWhy() string {
	if v.rec.OK {
		return "the hold after the last update succeeded"
	}
	return fmt.Sprintf("the backoff after %s in a row", update.Plural(int64(v.rec.Failures), "failure"))
}

// recordError is the last run's error, for display: on one line, without the
// stage its text begins with, which the words around it already name.
func (v clientFollowView) recordError() string {
	e := strings.TrimPrefix(v.rec.Error, string(v.rec.Stage)+": ")
	return strings.Join(strings.Fields(e), " ")
}

// logPath is the last follower's log.
func (v clientFollowView) logPath() string { return update.ClientLogPath(v.dir) }

// clientUpdateChecks is the client.update row on a client computer (role:
// client), none elsewhere.
func clientUpdateChecks(cfg config.Config) []check {
	if !cfg.IsClient() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), codexActivityTimeout)
	defer cancel()
	return []check{clientUpdateRow(loadClientFollowView(ctx, cfg, absConfigPath(cfg.SourcePath()), hostFollowDeps()))}
}

// hostFollowDeps is the follower's world for a view of this computer: what
// its gates read, with a writability check that creates no file, and the
// server's /healthz.
func hostFollowDeps() followDeps {
	home := homeDir()
	return followDeps{
		updaterDeps: updaterDeps{
			goos: runtime.GOOS, version: version, distribution: distribution, buildVersion: buildVersion(),
			environ: os.Environ(), home: home, now: time.Now, serverRelease: readServerRelease, sameFile: sameFile,
		},
		stateDir:         update.UserClientStateDir,
		exe:              resolvedExecutable,
		relayHere:        relayDataDirHere,
		writable:         dirWritableQuiet,
		claudeManagedDir: claudeManagedSettingsDir(),
	}
}

// clientUpdateRow is the client.update row: info when this computer does not
// follow its server, and why; warn when its record cannot be read, or its
// last update failed and still concerns it, with the log and the way to
// retry now; info while an update runs, or one is due; otherwise ok.
func clientUpdateRow(v clientFollowView) check {
	const name = "client.update"
	if v.off != "" {
		text := "this computer does not follow its server by itself: " + v.off
		if v.byHand {
			text += "; " + v.byHandWords()
		}
		return check{statusInfo, name, text}
	}
	r := v.rec
	switch {
	case v.recordUnreadable():
		return check{statusWarn, name, fmt.Sprintf("follows its server, but its record cannot be read (%v), so no session start updates this computer -- "+
			"make %s readable, or delete it", v.recErr, tildePath(v.dir))}
	case v.running():
		return check{statusInfo, name, fmt.Sprintf("follows its server; the update to v%s is running, started %s ago (log: %s)",
			r.To, humanDuration(v.now.Sub(r.StartedAt)), tildePath(v.logPath()))}
	case v.failing():
		text := fmt.Sprintf("follows its server, but the last update, v%s -> v%s, failed at %s %s ago (%s in a row)",
			r.From, r.To, r.Stage, humanDuration(v.now.Sub(r.FinishedAt)), update.Plural(int64(r.Failures), "failure"))
		if e := v.recordError(); e != "" {
			text += ": " + e
		}
		return check{statusWarn, name, text + "; " + v.nextWords() + " -- see " + tildePath(v.logPath()) + ", or run seamlessd update to retry now"}
	case v.serverErr != nil:
		return check{statusInfo, name, fmt.Sprintf("follows its server, whose release could not be read (%v), so nothing is known to be due", v.serverErr) +
			v.lastInstalled()}
	case v.due():
		return check{statusInfo, name, fmt.Sprintf("follows its server; this computer runs v%s and the server v%s, which the next session start installs",
			v.own, v.server) + v.lastInstalled()}
	case v.behind():
		return check{statusInfo, name, fmt.Sprintf("follows its server; this computer runs v%s and the server v%s: %s",
			v.own, v.server, v.heldWords())}
	case v.ownOK && v.own.Compare(v.server) > 0:
		return check{statusOK, name, fmt.Sprintf("follows its server; v%s here is newer than the server's v%s, and a client never goes back",
			v.own, v.server) + v.lastInstalled()}
	default:
		return check{statusOK, name, fmt.Sprintf("follows its server, up to date with its v%s", v.server) + v.lastInstalled()}
	}
}

// lastInstalled is a clause on the last update when it installed its
// release, "" otherwise.
func (v clientFollowView) lastInstalled() string {
	if r := v.rec; r.OK && r.Finished() {
		return fmt.Sprintf("; the last update installed v%s %s ago", r.To, humanDuration(v.now.Sub(r.FinishedAt)))
	}
	return ""
}
