package main

// seam touchid update: the Touch ID app keeps up with seam (plan:client-updates,
// decision A). seam, running as the owner, keeps ~/Applications/Seamless
// Approve.app at its own release; the daemon's updater does not, because under
// peer_auth it runs as the daemon's account, and the app is part of what
// approvals rest on.
//
// It replaces the app and nothing else: no enrollment, no question. The
// approver key lives in the keychain access group
// "<team>.com.arctop.seamless.approve" (macos/SeamApprove Keychain.swift reads
// it from the app's own entitlements), so an app of the same Developer ID team
// reaches the same key, and the daemon, which holds only the key's public half,
// sees no change. That is why it acts only when this seam has a Developer ID
// team and the installed app is signed by that team: the new app is held to it
// (verifyApprover, as seam touchid enroll holds a release asset), and an app of
// another team would be a new key store.
//
// A session start runs it detached (touchIDUpdateJob, through the hook's
// sessionStartJobs) as `seam touchid update --auto` when the installed app is
// a release older than this seam. The steps are seam touchid enroll's own:
// stageRelease, verifyApprover and swapInstall. Its lock, its record of the
// last attempt (which a failure's backoff reads) and the --auto log live in
// seam's cache directory, os.UserCacheDir()/seamless.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/update"
)

// touchIDUpdateBackoff is how long a failed or refused refresh to one release
// keeps session starts from trying that release again. A failure is a network
// outage, a release host that answers wrongly, an app that fails a check, or a
// seam or app this command leaves alone (no Developer ID team, another team's
// app): none clears within minutes, and a session start can come every few
// minutes, each retry fetching a few MB. Six hours tries a stuck release about
// four times a day; a newer seam is a new release and tries at once, and the
// owner's own seam touchid update tries at once whatever the record says. The
// app it would replace keeps working meanwhile.
const touchIDUpdateBackoff = 6 * time.Hour

// touchIDUpdateTimeout bounds one refresh: three fetches, an unzip and a few
// codesign and spctl runs, well under a minute when the network is up. A run
// that hangs would hold the lock until its process ends, and the next session
// start's run would skip.
const touchIDUpdateTimeout = 5 * time.Minute

// The files seam touchid update keeps in the cache directory.
const (
	touchIDUpdateLockName  = "touchid-update.lock"
	touchIDUpdateStateName = "touchid-update.json"
	touchIDUpdateLogName   = "touchid-update.log"
	// touchIDUpdateLogMax caps the --auto log: past it, the older half goes.
	touchIDUpdateLogMax = 64 << 10
	// maxTouchIDUpdateState bounds the read of the record, a few hundred bytes.
	maxTouchIDUpdateState = 64 << 10
	// maxTouchIDUpdateReason caps the reason kept in the record, in runes.
	maxTouchIDUpdateReason = 400
)

// approverExecutable is the app's process name (CFBundleExecutable), which
// pgrep matches to tell whether Seamless Approve is open.
const approverExecutable = "SeamApprove"

// errTouchIDUpdateBusy is the update's lock, held by another seam.
var errTouchIDUpdateBusy = errors.New("another seam is updating Seamless Approve")

var touchIDUpdateCmd = spec("touchid update", groupAccess,
	"replace the Touch ID approver with this seam's release, keeping its key",
	noArgs(), bindTouchIDUpdate, runTouchIDUpdate).withLong(
	`Replaces Seamless Approve at ~/Applications/Seamless Approve.app with this
seam's own release of it (seamless-approve_<version>_darwin.zip), checked as
seam touchid enroll checks a release asset: the release workflow's signature
on checksums.txt, the zip's line there, an intact code signature naming the
helper, Gatekeeper, and the same Developer ID team as this seam. The Touch ID
key stays: it is in the keychain group of that team, which the new app
reaches as the old one did, so nothing is enrolled again. It asks nothing.

It acts only when the app is installed, its version is a release older than
this seam's, this seam is signed with a Developer ID, the installed app is
signed by the same team, and Seamless Approve is not open. It never installs
an app where none is, never replaces a newer one, and leaves a local or
development build alone; it says why when it does nothing.

A session start runs it, detached, as seam touchid update --auto when a
release build of seam finds the installed app older than itself. That mode
prints nothing and appends one line per run to touchid-update.log in seam's
cache directory (~/Library/Caches/seamless). After a failure it waits 6 hours
before trying the same release again; run by hand, it tries at once.`)

type touchIDUpdateOpts struct {
	auto *bool
}

func bindTouchIDUpdate(fs *flag.FlagSet) *touchIDUpdateOpts {
	return &touchIDUpdateOpts{auto: fs.Bool("auto", false,
		"a session start's mode: print nothing, log one line, and wait out a recent failure")}
}

// touchIDUpdateJob decides, at a session start, whether the installed Touch ID
// app should be refreshed: it returns the arguments of a detached run of this
// seam ({"touchid", "update", "--auto"}), or nil when there is nothing to do.
// It runs on every session start, inside the hook's deadline, so it stays
// cheap and runs nothing: a release build of seam on macOS, the app's
// directory, its Info.plist's version (a binary plist alone costs one plutil
// run), and the record of the last failure, whose backoff it honors. Whether
// this seam has a Developer ID team, the installed app's signer and whether
// the app is open are the detached run's checks: each runs a program.
func touchIDUpdateJob(ctx context.Context, e *env, cfg config.Config) []string {
	w := newTouchIDWorld()
	// First, and without touching the disk: a source build (every test
	// binary among them) never acts on its version unattended.
	if !w.isRelease() || e.platform() != "darwin" {
		return nil
	}
	// The config's own switches, as a client's follow reads them: update.check
	// false means no update traffic at all, and update.auto false leaves every
	// install to the owner. The fetch is GitHub's, so both stop it.
	if !update.ClientFollows(cfg.Update) {
		return nil
	}
	v, ok := w.version()
	if !ok {
		return nil
	}
	home, err := w.home()
	if err != nil {
		return nil
	}
	target := approverAppPath(home)
	if !isDir(target) {
		return nil
	}
	if have, ok := approverRelease(ctx, e.run, target); !ok || have.Compare(v) >= 0 {
		return nil
	}
	dir, err := w.cache()
	if err != nil {
		return nil
	}
	if _, waiting := loadTouchIDUpdateState(dir).waiting(v, e.clock()); waiting {
		return nil
	}
	return []string{"touchid", "update", "--auto"}
}

func runTouchIDUpdate(ctx context.Context, e *env, o *touchIDUpdateOpts, _ []string) error {
	auto := *o.auto
	if e.platform() != "darwin" {
		if auto {
			return nil
		}
		return errTouchIDNotMac
	}
	ctx, cancel := context.WithTimeout(ctx, touchIDUpdateTimeout)
	defer cancel()
	w := newTouchIDWorld()
	quiet := e
	if auto {
		q := *e
		q.stdout = io.Discard
		quiet = &q
	}
	res := refreshTouchIDApp(ctx, quiet, w, auto)
	if auto {
		if dir, err := w.cache(); err == nil {
			appendTouchIDUpdateLog(dir, e.clock(), res.logLine())
		}
		return res.err
	}
	if res.err != nil {
		return res.err
	}
	fmt.Fprintln(e.stdout, res.msg)
	return nil
}

// touchIDUpdateResult is one run's outcome: what it did or why it did nothing
// (msg), or why it failed (err). version is this seam's release, when known.
type touchIDUpdateResult struct {
	msg     string
	err     error
	version string
}

// logLine is the result as the --auto log's line.
func (r touchIDUpdateResult) logLine() string {
	seam := "seam"
	if r.version != "" {
		seam += " " + r.version
	}
	if r.err != nil {
		return seam + ": failed: " + r.err.Error()
	}
	return seam + ": " + r.msg
}

// refreshTouchIDApp replaces the app at ~/Applications with this seam's
// release when every condition holds (the command's help), records the
// outcome for the backoff, and says what it did. A condition that does not
// hold is a result with no error, and a refusal the next session start would
// only repeat is recorded as a failure is.
func refreshTouchIDApp(ctx context.Context, e *env, w touchIDWorld, auto bool) touchIDUpdateResult {
	if auto && !w.isRelease() {
		return touchIDUpdateResult{msg: "nothing to do: this seam is not a release build, so a session start leaves the app alone"}
	}
	v, ok := w.version()
	if !ok {
		return touchIDUpdateResult{msg: "nothing to do: this seam is not a release build, so it has no release of Seamless Approve to install"}
	}
	res := refreshTouchIDAppTo(ctx, e, w, v, auto)
	res.version = v.String()
	return res
}

func refreshTouchIDAppTo(ctx context.Context, e *env, w touchIDWorld, v update.Version, auto bool) touchIDUpdateResult {
	done := func(format string, a ...any) touchIDUpdateResult {
		return touchIDUpdateResult{msg: fmt.Sprintf(format, a...)}
	}
	failed := func(err error) touchIDUpdateResult { return touchIDUpdateResult{err: err} }
	home, err := w.home()
	if err != nil {
		return failed(fmt.Errorf("find the home directory: %w", err))
	}
	target := approverAppPath(home)
	if !isDir(target) {
		return done("nothing to do: Seamless Approve is not installed at %s (seam touchid enroll installs it)", printable(target))
	}
	dir, err := w.cache()
	if err != nil {
		return failed(fmt.Errorf("find seam's cache directory: %w", err))
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return failed(fmt.Errorf("create %s: %w", dir, err))
	}
	unlock, err := lockTouchIDUpdate(filepath.Join(dir, touchIDUpdateLockName))
	if errors.Is(err, errTouchIDUpdateBusy) {
		return done("nothing to do now: %v", err)
	}
	if err != nil {
		return failed(err)
	}
	defer unlock()

	// Read under the lock: a run that held it a moment ago may have
	// installed this very release.
	raw, err := approverVersion(ctx, e.run, target)
	if err != nil {
		return done("left alone: the version of Seamless Approve at %s cannot be read (%v)", printable(target), err)
	}
	have, ok := update.ParseBuild(raw)
	switch {
	case !ok:
		return done("left alone: Seamless Approve at %s is a local or development build (version %q); seam touchid enroll replaces it with a release",
			printable(target), raw)
	case have.Compare(v) == 0:
		return done("nothing to do: Seamless Approve at %s is %s, this seam's release", printable(target), v)
	case have.Compare(v) > 0:
		return done("left alone: Seamless Approve at %s is %s, newer than this seam (%s), and is never downgraded", printable(target), have, v)
	}

	now := e.clock()
	st := loadTouchIDUpdateState(dir)
	if auto {
		if until, waiting := st.waiting(v, now); waiting {
			return done("waiting until %s to try %s again: the last try failed (%s)",
				until.UTC().Format(time.RFC3339), v, printable(st.Reason))
		}
	}
	// record keeps a failure, or a refusal every later run would repeat, so
	// session starts wait out the backoff before trying this release again.
	record := func(res touchIDUpdateResult) touchIDUpdateResult {
		why := res.msg
		if res.err != nil {
			why = res.err.Error()
		}
		st.failed(v, now, why)
		if err := saveTouchIDUpdateState(dir, st); err != nil && res.err != nil {
			res.err = fmt.Errorf("%w (and the attempt could not be recorded: %w)", res.err, err)
		}
		return res
	}
	// stop is approverOpen's answer: the app being open is a moment the next
	// session start tries past, so only pgrep's failure is recorded.
	stop := func(res touchIDUpdateResult) touchIDUpdateResult {
		if res.err != nil {
			return record(res)
		}
		return res
	}

	own := ownTeam(ctx, e.run, w.self)
	if own == "" {
		return record(done("left alone: this seam is not signed with a Developer ID, so nothing holds a new app to its team " +
			"without asking; seam touchid enroll replaces it, with a question"))
	}
	sig, err := describeSignature(ctx, e.run, target)
	if err != nil {
		return record(failed(fmt.Errorf("read the signature of the installed app: %w", err)))
	}
	if sig.identifier != approverBundleID || sig.team != own {
		return record(done("left alone: Seamless Approve at %s is signed as %q by %s, and this seam by team %s; "+
			"an app of another team cannot reach its Touch ID key, so seam touchid enroll replaces it and enrolls again",
			printable(target), sig.identifier, teamWords(sig.team), own))
	}
	if res, open := approverOpen(ctx, e); open {
		return stop(res)
	}

	tmp, err := os.MkdirTemp(filepath.Dir(target), ".seamless-approve-")
	if err != nil {
		return record(failed(fmt.Errorf("make a staging directory beside %s: %w", printable(target), err)))
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(tmp)
		}
	}()
	staged := filepath.Join(tmp, approverAppName)
	if err := stageRelease(ctx, e, w, v, tmp); err != nil {
		return record(failed(err))
	}
	if !isDir(staged) {
		return record(failed(fmt.Errorf("%w: the archive holds no %s", errApproverRefused, approverAppName)))
	}
	// The y/N in verifyApprover is never reached: this seam names a team,
	// so the release asset is pinned to it.
	if err := verifyApprover(ctx, e, w, nil, staged, true, false); err != nil {
		return record(failed(err))
	}
	// The team the key's group belongs to, read off the new app itself.
	if got, err := describeSignature(ctx, e.run, staged); err != nil || got.team != own {
		return record(failed(fmt.Errorf("%w: the release's app is not signed by team %s, the installed app's", errApproverRefused, own)))
	}
	if got, verr := approverVersion(ctx, e.run, staged); verr != nil {
		return record(failed(fmt.Errorf("%w: the release's app names no version that can be read (%w), not %s", errApproverRefused, verr, v)))
	} else if rel, ok := update.ParseBuild(got); !ok || rel != v {
		return record(failed(fmt.Errorf("%w: the release's app names version %q, not %s", errApproverRefused, got, v)))
	}
	// Once more right before the swap: the fetch took a while, and an
	// approval may have opened the app since.
	if res, open := approverOpen(ctx, e); open {
		return stop(res)
	}
	if err := swapInstall(staged, target, tmp, &keep); err != nil {
		return record(failed(err))
	}
	st.installed(v, now)
	msg := fmt.Sprintf("Updated Seamless Approve at %s from %s to %s. Its Touch ID key carries over: nothing to enroll again.", printable(target), have, v)
	if err := saveTouchIDUpdateState(dir, st); err != nil {
		msg += fmt.Sprintf(" (The update could not be recorded: %v.)", err)
	}
	return touchIDUpdateResult{msg: msg}
}

// approverOpen asks pgrep whether Seamless Approve is running anywhere, so
// its bundle is never swapped from under it. open is true when the run must
// stop, and res says why: the app is open, or pgrep could not tell (res.err).
func approverOpen(ctx context.Context, e *env) (res touchIDUpdateResult, open bool) {
	var errb strings.Builder
	code, err := e.run(ctx, []string{"pgrep", "-x", approverExecutable}, nil, io.Discard, &errb)
	switch {
	case err != nil:
		return touchIDUpdateResult{err: fmt.Errorf("run pgrep to see whether Seamless Approve is open: %w", err)}, true
	case code == 0:
		return touchIDUpdateResult{msg: "nothing done: Seamless Approve is open (an approval or an enrollment is under way), " +
			"so it is not replaced now; the next session start tries again"}, true
	case code == 1:
		return touchIDUpdateResult{}, false
	}
	return touchIDUpdateResult{err: fmt.Errorf("pgrep could not tell whether Seamless Approve is open (exit status %d): %s",
		code, oneLine(errb.String()))}, true
}

// touchIDUpdateState is the record of the last refresh in the cache
// directory: the release last tried and, when that failed, when and why (the
// backoff's input); and the release the last success installed.
type touchIDUpdateState struct {
	Target      string    `json:"target,omitempty"`
	FailedAt    time.Time `json:"failed_at,omitzero"`
	Reason      string    `json:"reason,omitempty"`
	Installed   string    `json:"installed,omitempty"`
	InstalledAt time.Time `json:"installed_at,omitzero"`
}

// failed records that trying release v failed at now, for why.
func (s *touchIDUpdateState) failed(v update.Version, now time.Time, why string) {
	why = oneLine(why)
	if r := []rune(why); len(r) > maxTouchIDUpdateReason {
		why = string(r[:maxTouchIDUpdateReason]) + "..."
	}
	s.Target, s.FailedAt, s.Reason = v.String(), now.UTC(), why
}

// installed records that release v was installed at now.
func (s *touchIDUpdateState) installed(v update.Version, now time.Time) {
	s.Target, s.FailedAt, s.Reason = v.String(), time.Time{}, ""
	s.Installed, s.InstalledAt = v.String(), now.UTC()
}

// waiting reports whether a failure to install release v is recent enough at
// now that session starts leave v alone, and until when. A record from the
// future (a clock set back) holds nothing up.
func (s touchIDUpdateState) waiting(v update.Version, now time.Time) (time.Time, bool) {
	if s.Target != v.String() || s.FailedAt.IsZero() {
		return time.Time{}, false
	}
	elapsed := now.Sub(s.FailedAt)
	if elapsed < 0 || elapsed >= touchIDUpdateBackoff {
		return time.Time{}, false
	}
	return s.FailedAt.Add(touchIDUpdateBackoff), true
}

// loadTouchIDUpdateState reads the record in dir; a missing, unreadable or
// malformed one is no record, so at worst a release is tried once more.
func loadTouchIDUpdateState(dir string) touchIDUpdateState {
	var st touchIDUpdateState
	f, err := os.Open(filepath.Join(dir, touchIDUpdateStateName))
	if err != nil {
		return st
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxTouchIDUpdateState+1))
	if err != nil || len(data) > maxTouchIDUpdateState || json.Unmarshal(data, &st) != nil {
		return touchIDUpdateState{}
	}
	if _, ok := update.ParseBuild(st.Target); !ok {
		st.Target, st.FailedAt, st.Reason = "", time.Time{}, ""
	}
	if _, ok := update.ParseBuild(st.Installed); !ok {
		st.Installed, st.InstalledAt = "", time.Time{}
	}
	return st
}

// saveTouchIDUpdateState writes the record in dir in one rename.
func saveTouchIDUpdateState(dir string, st touchIDUpdateState) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".touchid-update-*.json")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(append(data, '\n'))
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, touchIDUpdateStateName)); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}

// appendTouchIDUpdateLog appends one dated line to the --auto log in dir,
// first dropping the older half of a log grown past touchIDUpdateLogMax. A log
// that cannot be written is let go: nobody reads a detached run's stderr.
func appendTouchIDUpdateLog(dir string, now time.Time, line string) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	path := filepath.Join(dir, touchIDUpdateLogName)
	if fi, err := os.Stat(path); err == nil && fi.Size() > touchIDUpdateLogMax {
		if data, err := os.ReadFile(path); err == nil && len(data) > touchIDUpdateLogMax/2 {
			tail := data[len(data)-touchIDUpdateLogMax/2:]
			if i := bytes.IndexByte(tail, '\n'); i >= 0 {
				tail = tail[i+1:]
			}
			if err := os.WriteFile(path, tail, 0o600); err != nil {
				return
			}
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(f, "%s %s\n", now.UTC().Format(time.RFC3339), oneLine(line))
	_ = f.Close()
}

// seamCacheDir is where seam keeps what it may lose: os.UserCacheDir()/seamless
// (~/Library/Caches/seamless on macOS).
func seamCacheDir() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "seamless"), nil
}
