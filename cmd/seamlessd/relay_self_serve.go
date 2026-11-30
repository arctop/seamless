//go:build darwin || linux

package main

// The relay's self-update (plan:client-updates, decision D-2), an opt-in: a
// relay whose own account owns its bin directory and the seamlessd in it
// (relayBinOwners.selfUpdating, after clientRelaySelfUpdateCommand) follows
// the server's release by itself. Anywhere else it only reports its build
// (relay.Forwarder.ReportingBuild), and the owner runs `seamlessd relay
// upgrade`. Only a release build does either (constraint
// dev-and-fixture-daemons-never-self-update).
//
// The relay asks the server which release it runs -- its /healthz, through the
// relay's own pinned client -- RelaySelfFirstCheck after it starts and every
// RelaySelfCheckInterval after that, never the release GitHub calls newest
// (D-1), and only ever moves forward. For a newer one it fetches and verifies
// the release as a peer_auth daemon's updater does (fetchSystemTarget,
// verifySystemDownload: Sigstore for the exact tag, and the owner's signature
// when root pinned /opt/seamless/etc/release_signers), stages the new
// seamlessd beside its own, runs it as itself (`version`, which must name the
// release), keeps its own binary as .seamlessd.rollback, renames the new one
// into place and exits: launchd's KeepAlive or systemd's Restart=always starts
// the binary on disk. The new relay drops the kept copy once it reaches the
// server, within RelaySelfConfirmWindow; otherwise -- or when it fails to
// start, or starts RelaySelfMaxBoots times without confirming -- it puts the
// kept binary back and exits, so the service starts the old one again.
//
// Nothing outlives the relay. The check, the download, the run of the new
// binary and the swap all happen in the relay's own process and end before it
// exits; the confirmation and the rollback are the new process's own. So,
// unlike the peer_auth daemon's updater (a systemd-run --user unit, since a
// stop kills the unit's whole cgroup), it needs no unit of its own: systemd
// may end every process in the relay's cgroup when the relay exits, and there
// is none left. No root timer, no root watcher, and nothing root runs.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/relay"
	"github.com/arctop/seamless/internal/releasesig"
	"github.com/arctop/seamless/internal/sshsig"
	"github.com/arctop/seamless/internal/update"
)

// errRelaySwapped is a relay that put a new release in place: it exits 0,
// for its service manager to start the new binary.
var errRelaySwapped = errors.New("relay: a new release is in place; exiting for the service to start it")

// errRelayPutBack is a new relay that put the old binary back: it exits, for
// its service manager to start the old one again.
var errRelayPutBack = errors.New("relay: the new release did not reach the server, and the old binary is back")

// relaySelfName is the binary a relay swaps.
const relaySelfName = "seamlessd"

// relaySelfLockWait bounds the wait for the self-update's lock at start: the
// relay that held it is exiting.
const relaySelfLockWait = 15 * time.Second

// relaySelfEnv is what the relay's self-update reads, runs and waits on.
// hostRelaySelfEnv is the real one; tests fake the release server, the
// verifier, the run of the new binary and the clock.
type relaySelfEnv struct {
	euid                  int
	version, distribution string
	goos, goarch          string
	// exe is the binary this relay runs, symlinks resolved; binary the
	// layout's seamlessd, the one its service runs (relayLayoutBinary). The
	// relay updates itself only when they are one file.
	exe    func() (string, error)
	binary string
	// inspect reads a path's owner and mode without following a final
	// symlink.
	inspect func(string) (relay.FileFacts, error)
	// pin is root's release_signers for this relay (relayLayoutSigners): when
	// there, a release must carry the owner's signature too. signers reads it,
	// held to root's rules (loadReleaseSigners with rootOnly).
	pin     string
	signers func(path string) ([]sshsig.Signer, error)
	// releases reads a release and its assets; verify checks an asset's
	// Sigstore bundle for release v's exact tag.
	releases releaseSource
	verify   func(bundle, artifact []byte, v update.Version) error
	// smoke runs a staged binary as this account and returns the release its
	// `version` names (seamlessdVersion).
	smoke func(ctx context.Context, path string) (update.Version, error)
	// ask builds the relay's question to the server from its pinned
	// transport (relaySelfAsk when nil).
	ask func(rt http.RoundTripper, server string) relaySelfServer
	now func() time.Time
	// The pacing: update.RelaySelf* (and relaySelfLockWait) unless a test
	// shortens it.
	firstCheck, interval, confirmWindow, confirmPoll, lockWait time.Duration
	maxBoots                                                   int
}

// relayLayoutSigners is root's release_signers pin for the relay of layout l:
// etc/release_signers beside its data directory (/opt/seamless/etc, the
// peer_auth daemon's pasReleaseSigners in the default layout).
func relayLayoutSigners(l relay.Layout) string {
	return filepath.Join(filepath.Dir(l.DataDir), "etc", "release_signers")
}

// hostRelaySelfEnv is the self-update of a relay serving layout l on this
// computer.
func hostRelaySelfEnv(l relay.Layout) *relaySelfEnv {
	return &relaySelfEnv{
		euid: os.Geteuid(), version: version, distribution: distribution, goos: runtime.GOOS, goarch: runtime.GOARCH,
		exe: resolvedExecutable, binary: relayLayoutBinary(l), inspect: relay.HostEnv().Inspect,
		pin:      relayLayoutSigners(l),
		signers:  func(path string) ([]sshsig.Signer, error) { return loadReleaseSigners(path, true, hostSignersFS()) },
		releases: newReleaseSource(), verify: releasesig.Embedded(), smoke: seamlessdVersion, now: time.Now,
		firstCheck: update.RelaySelfFirstCheck, interval: update.RelaySelfCheckInterval,
		confirmWindow: update.RelaySelfConfirmWindow, confirmPoll: update.RelaySelfConfirmPoll, lockWait: relaySelfLockWait,
		maxBoots: update.RelaySelfMaxBoots,
	}
}

// relaySelf is one relay process's self-update: it holds the bin directory's
// update lock for as long as the relay serves.
type relaySelf struct {
	e      relaySelfEnv
	dir    string
	own    update.Version
	lock   *fileLock
	logger *slog.Logger

	mu sync.Mutex
	// pending is a swap this binary has yet to confirm; rec its record.
	pending bool
	rec     update.RelaySelfRecord
}

// startRelaySelf starts the self-update of a relay about to serve, before
// anything else it does: nil when this relay does not update itself (a
// source build, root, a binary other than the layout's, a bin directory the
// relay's account was not handed, or one another relay holds). A swap this
// binary was put in place by is settled first (boot): an error is a new
// binary that started too often without confirming, now put back, and the
// relay must exit at once.
func startRelaySelf(ctx context.Context, e relaySelfEnv, logger *slog.Logger) (*relaySelf, error) {
	if !update.IsReleaseBuild(e.distribution, e.version) || e.euid <= 0 {
		return nil, nil
	}
	own, _ := update.Parse(e.version) // IsReleaseBuild parsed it
	if !relaySelfRunsLayoutBinary(e) {
		logger.Info("relay: this is not the layout's seamlessd, so it does not update itself", "binary", e.binary)
		return nil, nil
	}
	owners, err := readRelayBinOwners(e.inspect, e.binary)
	if err != nil || !owners.selfUpdating(uint32(e.euid)) {
		logger.Info("relay: root's copy of seamlessd is not this account's, so the relay reports its build and the owner "+
			"updates it (seamlessd relay upgrade)", "binary", e.binary)
		return nil, nil
	}
	s := &relaySelf{e: e, dir: owners.dir, own: own, logger: logger}
	lock, err := waitLockFile(ctx, filepath.Join(s.dir, update.RelaySelfLockName), e.lockWait, 50*time.Millisecond, nil)
	if err != nil {
		logger.Warn("relay: another relay holds the self-update of this binary, so this one does not update itself", "error", err)
		return nil, nil
	}
	s.lock = lock
	if err := s.boot(); err != nil {
		s.close()
		return nil, err
	}
	logger.Info("relay: this account owns its binary, so the relay follows the server's release by itself", "binary", e.binary,
		"version", own.String())
	return s, nil
}

// relaySelfRunsLayoutBinary reports whether this relay runs the layout's
// seamlessd, the file its service starts.
func relaySelfRunsLayoutBinary(e relaySelfEnv) bool {
	exe, err := e.exe()
	if err != nil {
		return false
	}
	a, aerr := os.Stat(exe)
	b, berr := os.Stat(e.binary)
	return aerr == nil && berr == nil && os.SameFile(a, b)
}

// close lets go of the update lock.
func (s *relaySelf) close() {
	if s.lock != nil {
		_ = s.lock.Close()
		s.lock = nil
	}
}

// swap is the relay's seamlessd as a swap of one binary: kept, if it was,
// as the rollback name beside it.
func (s *relaySelf) swap() binarySwap {
	return binarySwap{dir: s.dir, names: []string{relaySelfName}, had: map[string]bool{relaySelfName: true}}
}

// write saves rec as the record; a failure is logged and returned.
func (s *relaySelf) write(rec update.RelaySelfRecord) error {
	if err := update.WriteRelaySelfRecord(s.dir, rec); err != nil {
		s.logger.Warn("relay: write the self-update record", "error", err)
		return err
	}
	return nil
}

// note saves rec as an attempt's end, where nothing is left to decide on the
// write: the binaries are already where they stay, and a failed write is in
// the relay's log (write) for the owner, with doctor reading the record
// before it.
func (s *relaySelf) note(rec update.RelaySelfRecord) {
	if err := s.write(rec); err != nil {
		return // logged by write; the outcome stands without its record
	}
}

// boot settles what the last relay left: a swap that put this binary in place
// waits for it to reach the server (pending), unless it has started too often
// already, when the old binary goes back at once (errRelayPutBack); a swap
// that did not hold, or an attempt that died before it swapped anything, is
// recorded as failed; a kept or staged binary nothing needs is removed.
func (s *relaySelf) boot() error {
	rec, err := update.ReadRelaySelfRecord(s.dir)
	if err != nil {
		s.logger.Warn("relay: the self-update record is replaced", "error", err)
		rec = update.RelaySelfRecord{}
	}
	sw := s.swap()
	sw.unstage()
	kept := rollbackName(s.dir, relaySelfName)
	_, kerr := os.Lstat(kept)
	haveKept := kerr == nil
	now := s.e.now()
	switch {
	case rec.Pending() && rec.To == s.own:
		rec.Boots++
		if rec.Boots > s.e.maxBoots {
			s.mu.Lock()
			s.rec, s.pending = rec, true
			s.mu.Unlock()
			return s.putBack(fmt.Errorf("v%s started %d times without reaching the server", rec.To, rec.Boots))
		}
		if err := s.write(rec); err != nil {
			// Without its count a crashing binary could start for ever:
			// put the old one back while the way back is certain.
			s.mu.Lock()
			s.rec, s.pending = rec, true
			s.mu.Unlock()
			return s.putBack(fmt.Errorf("v%s could not count its start: %w", rec.To, err))
		}
		s.mu.Lock()
		s.rec, s.pending = rec, true
		s.mu.Unlock()
		s.logger.Info("relay: this release was put in place by the relay before it; it confirms once it reaches the server",
			"from", rec.From.String(), "to", rec.To.String(), "start", rec.Boots)
		return nil
	case rec.Pending():
		rec.Fail(update.StageConfirm, fmt.Errorf("the relay runs v%s, not v%s: the swap did not hold", s.own, rec.To), now)
		if haveKept && s.own == rec.From {
			_ = os.Remove(kept)
		}
		s.note(rec)
	case rec.Running():
		rec.Fail(rec.Stage, errors.New("the relay stopped before the attempt finished"), now)
		if haveKept {
			_ = os.Remove(kept) // nothing was swapped: the binary on disk is this one
		}
		s.note(rec)
	case haveKept:
		// A swap confirmed whose kept copy outlived it.
		_ = os.Remove(kept)
	}
	return nil
}

// unconfirmed is the end of a relay that serves a swap it has not confirmed:
// one that stops with an error (its preflight, its pairing, its socket) puts
// the old binary back, and says so. Any other end passes through.
func (s *relaySelf) unconfirmed(err error) error {
	s.mu.Lock()
	pending := s.pending
	s.mu.Unlock()
	if err == nil || !pending || errors.Is(err, errRelayPutBack) {
		return err
	}
	return errors.Join(err, s.putBack(fmt.Errorf("v%s stopped before it reached the server: %w", s.own, err)))
}

// putBack undoes the swap this binary is pending on: the kept binary renamed
// over it, the record failed. It returns errRelayPutBack, with why.
func (s *relaySelf) putBack(why error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.rec
	s.pending = false
	perr := s.swap().putBack()
	rec.RolledBack = perr == nil
	cause := why
	if perr != nil {
		cause = fmt.Errorf("%w; and the old binary could not be put back (%w): check %s and %s beside it", why, perr,
			filepath.Join(s.dir, relaySelfName), update.RelaySelfRollbackName)
	}
	rec.Fail(update.StageRollback, cause, s.e.now())
	s.rec = rec
	s.note(rec)
	s.logger.Warn("relay: the new release is put back", "from", rec.From.String(), "to", rec.To.String(), "error", cause)
	return fmt.Errorf("%w: %w", errRelayPutBack, cause)
}

// relaySelfServer is the relay's own question to the server: its /healthz
// through the pinned client, the status and, on a 200, the release it serves.
type relaySelfServer func(ctx context.Context) (int, update.Version, error)

// relaySelfAsk is relaySelfServer over the relay's transport to server.
func relaySelfAsk(rt http.RoundTripper, server string) relaySelfServer {
	client := &http.Client{Transport: rt, CheckRedirect: config.RefuseRedirect, Timeout: serverReleaseTimeout}
	return func(ctx context.Context) (int, update.Version, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server+"/healthz", nil)
		if err != nil {
			return 0, update.Version{}, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, update.Version{}, err
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return resp.StatusCode, update.Version{}, fmt.Errorf("/healthz answered %s", resp.Status)
		}
		v, err := parseServerRelease(io.LimitReader(resp.Body, 64<<10))
		return resp.StatusCode, v, err
	}
}

// run is the self-update while the relay serves: the confirmation of a
// pending swap first, then the server's release asked after firstCheck and
// every interval. It ends the serving through restart with errRelaySwapped
// once a new release is in place, or errRelayPutBack once the old one is back.
func (s *relaySelf) run(ctx context.Context, restart context.CancelCauseFunc, ask relaySelfServer) {
	s.mu.Lock()
	pending := s.pending
	s.mu.Unlock()
	if pending {
		if err := s.confirm(ctx, ask); err != nil {
			restart(err)
			return
		}
		if ctx.Err() != nil {
			return
		}
	}
	wait := s.e.firstCheck
	for {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		wait = s.e.interval
		if s.check(ctx, ask) {
			restart(errRelaySwapped)
			return
		}
	}
}

// confirm waits, up to confirmWindow, for this new release to reach the
// server: /healthz answering 200 through the pinned client. Reached, it drops
// the kept binary and records the update done; not, it puts the kept binary
// back (errRelayPutBack). A relay stopped meanwhile leaves the swap pending:
// its next start counts.
func (s *relaySelf) confirm(ctx context.Context, ask relaySelfServer) error {
	deadline := s.e.now().Add(s.e.confirmWindow)
	var last error
	for {
		status, _, err := ask(ctx)
		if status == http.StatusOK {
			s.confirmed()
			return nil
		}
		if err == nil {
			err = fmt.Errorf("/healthz answered %d", status)
		}
		last = err
		if ctx.Err() != nil {
			return nil
		}
		if !s.e.now().Before(deadline) {
			s.mu.Lock()
			to := s.rec.To
			s.mu.Unlock()
			return s.putBack(fmt.Errorf("v%s did not reach the server within %s: %w", to, s.e.confirmWindow, last))
		}
		t := time.NewTimer(s.e.confirmPoll)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-t.C:
		}
	}
}

// confirmed ends a pending swap well: the kept binary dropped, the record
// done.
func (s *relaySelf) confirmed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.swap().drop(); err != nil {
		s.logger.Warn("relay: remove the kept binary", "error", err)
	}
	rec := s.rec
	rec.FinishedAt, rec.OK, rec.Stage, rec.Error, rec.Failures, rec.NextTry = s.e.now().UTC(), true, update.StageDone, "", 0, time.Time{}
	s.rec, s.pending = rec, false
	s.note(rec)
	s.logger.Info("relay: the new release reached the server; the update is done", "from", rec.From.String(), "to", rec.To.String())
}

// check asks the server which release it runs and, when it is newer than this
// relay's and no failure holds it back, attempts it. It reports whether a new
// release is in place.
func (s *relaySelf) check(ctx context.Context, ask relaySelfServer) bool {
	owners, err := readRelayBinOwners(s.e.inspect, s.e.binary)
	if err != nil || !owners.selfUpdating(uint32(s.e.euid)) {
		s.logger.Info("relay: its binary is no longer this account's, so it does not update itself", "binary", s.e.binary)
		return false
	}
	_, server, err := ask(ctx)
	if err != nil {
		s.logger.Info("relay: could not ask the server which release it runs; asking again later", "error", err)
		return false
	}
	target, ok := update.ClientTarget(server.String(), s.own)
	if !ok {
		return false
	}
	prev, err := update.ReadRelaySelfRecord(s.dir)
	if err != nil {
		s.logger.Warn("relay: the self-update record is replaced", "error", err)
		prev = update.RelaySelfRecord{}
	}
	if why := update.RelaySelfWait(prev, target, s.e.now()); why != "" {
		s.logger.Info("relay: the server runs a newer release, and the update waits: "+why, "server", target.String())
		return false
	}
	return s.attempt(ctx, target, prev)
}

// relaySelfLog is the updater's log in the relay's: one record per line.
type relaySelfLog struct{ logger *slog.Logger }

func (l relaySelfLog) Write(p []byte) (int, error) {
	for line := range strings.SplitSeq(strings.TrimSpace(string(p)), "\n") {
		// The updater stamps each line with the time; the relay's log does.
		if _, rest, ok := strings.Cut(line, " "); ok {
			line = rest
		}
		l.logger.Info("relay update: " + line)
	}
	return len(p), nil
}

// attempt installs target over this relay's binary: the record first, then
// the release fetched and verified as a peer_auth daemon's updater verifies
// it, the new seamlessd staged and run as this account, the old one kept, the
// record saying swapped, and the rename. It reports whether the new binary is
// in place; every other end is a failed record with its next try.
func (s *relaySelf) attempt(ctx context.Context, target update.Version, prev update.RelaySelfRecord) bool {
	now := s.e.now().UTC()
	rec := update.RelaySelfRecord{From: s.own, To: target, StartedAt: now, Stage: update.StageFetch, Failures: prev.FailuresBefore()}
	if s.write(rec) != nil {
		return false // never an attempt without its record
	}
	fail := func(stage update.Stage, err error) bool {
		rec.Fail(stage, err, s.e.now())
		if ctx.Err() != nil {
			// Cut short by the relay's own stop: no failure of the
			// release's, and the next start may try again.
			rec.Failures, rec.NextTry = prev.FailuresBefore(), time.Time{}
			rec.Error = fmt.Sprintf("%s: the relay stopped while it updated: %v", stage, err)
		}
		s.note(rec)
		s.logger.Warn("relay: the update failed", "from", s.own.String(), "to", target.String(), "error", rec.Error,
			"next_try", rec.NextTry.Format(time.RFC3339))
		return false
	}
	s.logger.Info("relay: the server runs a newer release; updating to it", "from", s.own.String(), "to", target.String())

	cfg := config.Config{}
	if _, err := os.Lstat(s.e.pin); !errors.Is(err, fs.ErrNotExist) {
		cfg.Update.ReleaseSigners = s.e.pin // a pin that cannot be read refuses, never reads as none
	}
	d := updaterDeps{goos: s.e.goos, goarch: s.e.goarch, version: s.own.String(), distribution: s.e.distribution,
		now: s.e.now, releases: s.e.releases, verify: s.e.verify,
		signers: func(c config.Config) ([]sshsig.Signer, error) { return s.e.signers(c.Update.ReleaseSigners) }}
	u := &updater{d: d, log: relaySelfLog{s.logger}, job: updateJob{req: update.SpawnRequest{From: s.own, To: target}, cfg: cfg}}
	if err := u.loadPin(); err != nil {
		return fail(update.StageGates, err)
	}
	dl, err := u.fetchSystemTarget(ctx)
	if err != nil {
		return fail(fetchFailureStage(err), err)
	}
	if err := verifySystemDownload(dl, u.d.verify); err != nil {
		return fail(update.StageVerify, err)
	}
	if u.pinned() {
		if err := u.verifyPinned(dl.version, dl.checksums, dl.ownerSig, nil); err != nil {
			return fail(update.StageVerify, err)
		}
	}
	s.logger.Info(fmt.Sprintf("relay update: signature verified -- checksums.txt signed by the release workflow on v%s; %s matches it",
		dl.version, dl.archiveName))

	sw, err := keepBinaryNames(s.dir, []string{relaySelfName})
	if err != nil {
		return fail(update.StageInstall, err)
	}
	if err := sw.stageNew(dl.archive); err != nil {
		return fail(update.StageInstall, errors.Join(fmt.Errorf("stage v%s's seamlessd: %w", target, err), sw.drop()))
	}
	staged := stagedName(s.dir, relaySelfName)
	got, err := s.e.smoke(ctx, staged)
	if err == nil && got != target {
		err = fmt.Errorf("it names v%s", got)
	}
	if err != nil {
		sw.unstage()
		return fail(update.StageInstall, errors.Join(fmt.Errorf("v%s's seamlessd does not run here as v%s: %w", target, target, err), sw.drop()))
	}

	// The record says swapped before the rename: a relay that dies between
	// the two starts as the old release, which reads the swap as not held.
	rec.SwappedAt, rec.Stage = s.e.now().UTC(), update.StageConfirm
	if s.write(rec) != nil {
		sw.unstage()
		rec.SwappedAt = time.Time{}
		return fail(update.StageInstall, errors.Join(errors.New("the record could not say the swap was made"), sw.drop()))
	}
	if err := sw.swapIn(); err != nil {
		sw.unstage()
		rec.SwappedAt = time.Time{}
		if !errors.Is(err, errPutBack) {
			err = errors.Join(err, sw.drop())
		}
		return fail(update.StageInstall, err)
	}
	s.logger.Info("relay: the new release is in place; exiting for the service to start it", "from", s.own.String(),
		"to", target.String(), "kept", rollbackName(s.dir, relaySelfName))
	return true
}
