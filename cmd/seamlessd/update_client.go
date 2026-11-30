package main

// `seamlessd update --follow-server X.Y.Z --config PATH`: a client computer's
// follower (plan:client-updates). A client runs no daemon, so nothing on it
// checks for releases; instead seam's session-start hook reads the release
// the server runs from its answer (update.ServerBuildHeader) and, when it is
// newer than this computer's, starts this command beside itself, detached
// (cmd/seam/client_update.go). The follower installs exactly the server's
// release -- never GitHub's newest (decision D-1) -- by running that release's
// verified installer over the install as it is, the way the daemon's own
// updater does (update_engine.go), and checks that the seamlessd it left
// reports the release.
//
// What it does not do, and why:
//
//   - No backup and no rollback. A client keeps no data: its config is the
//     owner's file, which the installer never edits, and its binaries are a
//     release's, which the installer of an older release puts back.
//   - No idle gate. Replacing seam and seamlessd under running processes is
//     safe -- the installer renames new files over them, and a running
//     process keeps its old file -- and the next hook runs the new seam at
//     once; an agent's MCP bridge picks it up at the agent's restart.
//   - No data dir. Its lock, record and log live in the user's cache
//     directory (update.UserClientStateDir), where the hook reads the record
//     before it starts another follower.
//
// Every run that takes the lock is recorded, a refusal included, so the
// hook backs off one it will not complete (update.ClientWait): six hours
// after a failure, doubling to a day.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/relay"
	"github.com/arctop/seamless/internal/update"
)

// followDeps is the follower's world: the updater's, plus what only a client
// computer's follower reads.
type followDeps struct {
	updaterDeps
	// stateDir is the follower's lock, record and log directory
	// (update.UserClientStateDir).
	stateDir func() (string, error)
	// exe is this seamlessd, symlinks resolved.
	exe func() (string, error)
	// relayHere reports whether a relay serves this computer: its data
	// directory (config.RelayDataDir) is there.
	relayHere func() bool
	// writable reports whether this account may create files in dir
	// (dirWritable).
	writable func(dir string) bool
	// binaryVersion runs the seamlessd at path and returns the release its
	// `version` reports (seamlessdVersion).
	binaryVersion func(ctx context.Context, path string) (update.Version, error)
	// claudeManagedDir is Claude Code's managed settings directory
	// (claudeManagedSettingsDir), for the clients the install wires.
	claudeManagedDir string
}

// realFollowDeps reads and runs this computer.
func realFollowDeps() followDeps {
	return followDeps{
		updaterDeps:      realUpdaterDeps(nil),
		stateDir:         update.UserClientStateDir,
		exe:              resolvedExecutable,
		relayHere:        relayDataDirHere,
		writable:         dirWritable,
		binaryVersion:    seamlessdVersion,
		claudeManagedDir: claudeManagedSettingsDir(),
	}
}

// resolvedExecutable is this process's executable with symlinks resolved.
func resolvedExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

// relayDataDirHere is the relay's data directory's presence, judged as seam
// and doctor judge it: anything there counts, and only a path that is not
// there at all does not.
func relayDataDirHere() bool {
	_, err := os.Lstat(config.RelayDataDir)
	return !errors.Is(err, fs.ErrNotExist)
}

// runFollowServer is `seamlessd update --follow-server X.Y.Z --config PATH`.
// Before anything is recorded it refuses a target that is not exactly a
// release number, a build that is not a release (constraint
// dev-and-fixture-daemons-never-self-update), a --config that is not
// absolute, and a lock another follower holds; from then on every outcome is
// recorded (update.ClientRecord), with the next try's time. It exits non-zero
// unless the release was installed and the new seamlessd reports it.
func runFollowServer(ctx context.Context, f updateFlags, d followDeps) error {
	target, err := exactVersion("--follow-server", f.follow)
	if err != nil {
		return fmt.Errorf("seamlessd.update: %w", err)
	}
	if !update.IsReleaseBuild(d.distribution, d.version) {
		return fmt.Errorf("seamlessd.update: --follow-server runs only in a release build, and this one (%s) is not", d.buildVersion)
	}
	from, _ := update.Parse(d.version)
	if f.config == "" || !filepath.IsAbs(f.config) {
		return fmt.Errorf("seamlessd.update: --config %q: the follower needs the client's config as an absolute path", f.config)
	}
	dir, err := d.stateDir()
	if err != nil {
		return fmt.Errorf("seamlessd.update: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("seamlessd.update: create %s: %w", dir, err)
	}
	lockPath := update.ClientLockPath(dir)
	lock, err := waitLockFile(ctx, lockPath, d.timing.lockWait, d.timing.lockPoll, nil)
	switch {
	case errors.Is(err, errLockHeld):
		return fmt.Errorf("seamlessd.update: another client update is running: %w", err)
	case errors.Is(err, errLockUnsupported):
		return fmt.Errorf("seamlessd.update: cannot lock %s on this file system, so another client update cannot be ruled out: %w", lockPath, err)
	case err != nil:
		return fmt.Errorf("seamlessd.update: %w", err)
	}
	defer func() { _ = lock.Close() }()

	// A record that does not decode is replaced; one that cannot be read
	// at all is a directory the record cannot be written to either.
	prev, err := update.ReadClientRecord(dir)
	if err != nil && !errors.Is(err, update.ErrClientRecordCorrupt) {
		return fmt.Errorf("seamlessd.update: %w", err)
	}
	rec := update.ClientRecord{From: from, To: target, StartedAt: d.now().UTC(), Failures: failuresBefore(prev)}
	if err := update.WriteClientRecord(dir, rec); err != nil {
		return fmt.Errorf("seamlessd.update: record the client update: %w", err)
	}

	fw := &follower{d: d, target: target, from: from, configPath: filepath.Clean(f.config)}
	logFile, logErr := os.OpenFile(update.ClientLogPath(dir), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if logErr == nil {
		defer func() { _ = logFile.Close() }()
		fw.log = logFile
	}
	fw.logf("client update: v%s -> v%s, the server's release (config %s)", from, target, fw.configPath)
	stage, runErr := fw.run(ctx)

	rec.FinishedAt = d.now().UTC()
	if runErr == nil {
		rec.OK, rec.Failures, rec.NextTry = true, 0, rec.FinishedAt.Add(update.ClientSuccessHold)
		fw.logf("finished: v%s installed", target)
	} else {
		rec.Stage, rec.Error = stage, fmt.Sprintf("%s: %v", stage, runErr)
		rec.Failures++
		rec.NextTry = rec.FinishedAt.Add(update.ClientBackoff(rec.Failures))
		fw.logf("failed at %s: %v; the next try is after %s", stage, runErr, rec.NextTry.Format(time.RFC3339))
	}
	werr := writeClientRecordRetrying(dir, rec, d.timing)
	if runErr != nil {
		return errors.Join(fmt.Errorf("seamlessd.update: the client update to v%s stopped at %s: %w", target, stage, runErr), werr)
	}
	return werr
}

// failuresBefore is how many client updates in a row had failed before this
// one: the last one's count when it failed, one more when it never finished
// (it died running), and none after a success or with no record.
func failuresBefore(prev update.ClientRecord) int {
	switch {
	case prev.StartedAt.IsZero(), prev.OK:
		return 0
	case !prev.Finished():
		return prev.Failures + 1
	default:
		return prev.Failures
	}
}

// writeClientRecordRetrying writes the final record, retrying as the
// updater's final attempt write does: on Windows the rename fails while the
// hook has the file open to read it.
func writeClientRecordRetrying(dir string, rec update.ClientRecord, timing updaterTiming) error {
	tries := max(timing.finalTries, 1)
	var err error
	for i := range tries {
		if err = update.WriteClientRecord(dir, rec); err == nil {
			return nil
		}
		if i < tries-1 {
			retry := time.NewTimer(timing.finalRetry)
			<-retry.C
		}
	}
	return fmt.Errorf("seamlessd.update: record the client update's outcome: %w", err)
}

// follower is one run of the client follower, after the lock.
type follower struct {
	d          followDeps
	target     update.Version
	from       update.Version
	configPath string
	log        io.Writer // nil when the log could not be opened
}

// logf writes one line to the follower's log.
func (fw *follower) logf(format string, args ...any) {
	if fw.log == nil {
		return
	}
	fmt.Fprintf(fw.log, "%s %s\n", fw.d.now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
}

// run is the follower proper: its gates, the download and its verification,
// the installer, and the check of what the installer left. It returns the
// stage a failure stopped at.
func (fw *follower) run(ctx context.Context) (update.Stage, error) {
	cfg, sh, u, err := fw.gates(ctx)
	if err != nil {
		return update.StageGates, err
	}

	dl, _, err := u.fetchTarget(ctx)
	if err != nil {
		return fetchFailureStage(err), err
	}
	assets, err := verifyDownload(dl, fw.d.goos, fw.d.goarch, fw.d.verify)
	if err != nil {
		return update.StageVerify, err
	}
	if u.pinned() {
		if err := u.verifyPinned(dl.version, dl.checksums, dl.ownerSig, dl.installer); err != nil {
			return update.StageVerify, err
		}
	}
	fw.logf("verify: the installer and checksums.txt signed by the release workflow on v%s; %s pinned", assets.version, assets.archive)

	knobs, err := sh.knobs()
	if err != nil {
		return update.StageInstall, err
	}
	env, err := unattendedInstallerEnv(fw.d.goos, fw.d.environ, mergeKnobs(knobs, releaseKnobs(assets)))
	if err != nil {
		return update.StageInstall, err
	}
	fw.logf("running the v%s installer (SEAMLESS_VERSION=%s, SEAMLESS_INSTALL_DIR=%s) for %s", assets.version, assets.version, sh.dir, cfg.DaemonAddress())
	out := io.Discard
	if fw.log != nil {
		out = fw.log
	}
	err = fw.d.runInstaller(installerRun{script: assets.installer, env: env, out: out, unattended: true, timeout: fw.d.timing.installer})
	fw.logf("installer exited: %s", errText(err))
	if err != nil {
		return update.StageInstall, fmt.Errorf("the v%s installer failed: %w", assets.version, err)
	}

	seamlessd := filepath.Join(sh.dir, "seamlessd")
	if fw.d.goos == "windows" {
		seamlessd += ".exe"
	}
	got, err := fw.d.binaryVersion(ctx, seamlessd)
	if err != nil {
		return update.StageConfirm, fmt.Errorf("after the installer, %s: %w", seamlessd, err)
	}
	if got != fw.target {
		return update.StageConfirm, fmt.Errorf("after the installer, %s reports v%s, not v%s", seamlessd, got, fw.target)
	}
	fw.logf("confirm: %s reports v%s", seamlessd, got)
	return "", nil
}

// gates decides whether this computer may follow its server now, and with
// what: the client's config, the install's shape, and the updater that
// fetches and verifies the release exactly as the daemon's does (fetchTarget,
// verifyPinned, update.release_signers through loadPin). In order:
//
//  1. the config at --config loads and says role: client;
//  2. its daemon is on another computer: TCP, or a socket a relay here
//     serves -- never a peer_auth server's own socket;
//  3. this computer's own config lets it follow (update.ClientFollows);
//  4. the target moves this seamlessd forward;
//  5. the config is the installer's ~/.config/seamless/seamless.yaml;
//  6. this seamlessd is an installer's: outside a Homebrew Caskroom, with
//     seam beside it, the seam the hooks run (recordedSeamsIn), in a
//     directory this account can write;
//  7. the server still runs the target or a newer release: a client never
//     moves past its server, whose answer may be older than the one the
//     hook saw;
//  8. update.release_signers, when set, can be used.
func (fw *follower) gates(ctx context.Context) (config.Config, installShape, *updater, error) {
	d := fw.d
	cfg, err := config.LoadFrom(fw.configPath)
	if err != nil {
		return cfg, installShape{}, nil, err
	}
	if err := d.configRefusal(cfg, fw.configPath); err != nil {
		return cfg, installShape{}, nil, err
	}
	if fw.target.Compare(fw.from) <= 0 {
		return cfg, installShape{}, nil, fmt.Errorf("a client only moves forward, and this seamlessd is v%s", fw.from)
	}
	dir, env, err := d.layoutRefusal(fw.configPath)
	if err != nil {
		return cfg, installShape{}, nil, err
	}
	if d.serverRelease == nil {
		return cfg, installShape{}, nil, errors.New("no way to ask the server which release it runs")
	}
	server, err := d.serverRelease(ctx, cfg)
	if err != nil {
		return cfg, installShape{}, nil, fmt.Errorf("ask %s which release it runs: %w", cfg.DaemonAddress(), err)
	}
	if server.Compare(fw.target) < 0 {
		return cfg, installShape{}, nil, fmt.Errorf("the server runs v%s now, older than v%s: a client never moves past its server", server, fw.target)
	}

	u := &updater{d: d.updaterDeps, log: fw.log, job: updateJob{
		req: update.SpawnRequest{From: fw.from, To: fw.target}, cfg: cfg, configPath: fw.configPath,
	}}
	if err := u.loadPin(); err != nil {
		return cfg, installShape{}, nil, err
	}
	sh := installShape{dir: dir}
	var notes []string
	sh.clients, notes = observeClients(env, cfg, dir, fw.configPath)
	sh.notes = append(sh.notes, notes...)
	sh.skipSkills, notes = skillOptOuts(env, sh.clients)
	sh.notes = append(sh.notes, notes...)
	for _, n := range sh.notes {
		fw.logf("shape: %s", n)
	}
	fw.logf("shape: install dir %s, clients [%s], skills left alone [%s]; the server runs v%s",
		sh.dir, strings.Join(sh.clients, ","), strings.Join(sh.skipSkills, ","), server)
	return cfg, sh, u, nil
}

// notByHand is a refusal of the follower's whose way round is not `seamlessd
// update` by hand: Homebrew owns the binaries, or this is the daemon's own
// computer, whose binaries update with the daemon. Its words are the
// refusal's own. Doctor's client.update row reads it (errors.As).
type notByHand struct{ error }

func (e notByHand) Unwrap() error { return e.error }

// configRefusal is the follower's gates 1-3 (gates), on the config at
// configPath alone: nil when its role, where its daemon is and its own
// switches let this computer follow its server.
func (d followDeps) configRefusal(cfg config.Config, configPath string) error {
	if !cfg.IsClient() {
		return fmt.Errorf("%s is not a client's config (role: client): a computer that serves updates with its daemon", configPath)
	}
	if cfg.SocketPath() != "" && !d.relayHere() {
		return notByHand{fmt.Errorf("server_url is %s, and no relay serves it here (%s): this is the daemon's own computer, "+
			"whose binaries update with the daemon", cfg.DaemonAddress(), config.RelayDataDir)}
	}
	if !update.ClientFollows(cfg.Update) {
		return fmt.Errorf("update.auto or update.check is false in %s, so this computer does not follow its server", configPath)
	}
	return nil
}

// layoutRefusal is the follower's gates 5 and 6 (gates), on this install:
// the config at configPath is the installer's, and this seamlessd an
// installer's -- outside a Homebrew Caskroom, with seam beside it, the seam
// the hooks run, in a directory this account can write. It returns that
// directory and the environment the install's shape is read in. It reads
// files and runs nothing.
func (d followDeps) layoutRefusal(configPath string) (string, shapeEnv, error) {
	installers := filepath.Join(d.home, ".config", "seamless", "seamless.yaml")
	if !d.sameFile(configPath, installers) {
		return "", shapeEnv{}, fmt.Errorf("the config is %s, not the installer's %s", configPath, installers)
	}
	exe, err := d.exe()
	if err != nil {
		return "", shapeEnv{}, fmt.Errorf("locate this seamlessd: %w", err)
	}
	if isCaskroomPath(exe) {
		return "", shapeEnv{}, notByHand{fmt.Errorf("%s is Homebrew's, which updates it: brew upgrade --cask arctop/tap/seamless", exe)}
	}
	env := shapeEnv{goos: d.goos, home: d.home, environ: d.environ, sameFile: d.sameFile, claudeManagedDir: d.claudeManagedDir}
	dir := filepath.Dir(exe)
	if info, err := os.Stat(env.seamIn(dir)); err != nil || !info.Mode().IsRegular() {
		return "", shapeEnv{}, fmt.Errorf("%w: no seam beside this seamlessd in %s", errShapeMismatch, dir)
	}
	if err := recordedSeamsIn(env, dir); err != nil {
		return "", shapeEnv{}, err
	}
	if !d.writable(dir) {
		return "", shapeEnv{}, fmt.Errorf("this account cannot write %s, where the installer would replace the binaries", dir)
	}
	return dir, env, nil
}

// isCaskroomPath reports whether exe lives in a Homebrew Caskroom, as
// update.Detect judges it.
func isCaskroomPath(exe string) bool {
	return strings.Contains(strings.ReplaceAll(exe, `\`, "/"), "/Caskroom/")
}

// serverReleaseTimeout bounds asking the server which release it runs.
const serverReleaseTimeout = 15 * time.Second

// readServerRelease asks the daemon cfg dials which release it runs: its
// /healthz, which carries no credential and reveals no data, through the
// config's own client (the relay's socket, or the server's TLS with
// tls.ca_file). Only a release build's version counts: a server built from
// source names no release a client could install.
func readServerRelease(ctx context.Context, cfg config.Config) (update.Version, error) {
	client, err := cfg.HTTPClient(serverReleaseTimeout)
	if err != nil {
		return update.Version{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.ServerURL()+"/healthz", nil)
	if err != nil {
		return update.Version{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return update.Version{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return update.Version{}, fmt.Errorf("/healthz answered %s", resp.Status)
	}
	return parseServerRelease(io.LimitReader(resp.Body, 64<<10))
}

// parseServerRelease reads a /healthz answer's release: its version, less the
// "+commit" a release build serves, from a daemon that says it is a release
// build.
func parseServerRelease(r io.Reader) (update.Version, error) {
	var body struct {
		Version      string `json:"version"`
		Distribution string `json:"distribution"`
	}
	if err := json.NewDecoder(r).Decode(&body); err != nil {
		return update.Version{}, fmt.Errorf("/healthz: %w", err)
	}
	if body.Distribution != update.DistributionRelease {
		return update.Version{}, fmt.Errorf("the server is not a release build (distribution %q)", body.Distribution)
	}
	base, _, _ := strings.Cut(body.Version, "+")
	v, ok := update.ParseBuild(base)
	if !ok {
		return update.Version{}, fmt.Errorf("the server's version %q is not a release", body.Version)
	}
	return v, nil
}

// seamlessdVersionTimeout bounds `seamlessd version` after an install.
const seamlessdVersionTimeout = 30 * time.Second

// seamlessdVersion runs the seamlessd at path with `version`, with no window
// and none of this process's SEAMLESS_* variables (it reads no config), and
// returns the release it reports.
func seamlessdVersion(ctx context.Context, path string) (update.Version, error) {
	ctx, cancel := context.WithTimeout(ctx, seamlessdVersionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "version") //nolint:gosec // a seamlessd at a known path: the installer's beside this one, or the relay's
	env, err := unattendedInstallerEnv(runtime.GOOS, os.Environ(), nil)
	if err != nil {
		return update.Version{}, err
	}
	cmd.Env = env
	cmd.SysProcAttr = installerProcAttr(true)
	out, err := cmd.Output()
	if err != nil {
		return update.Version{}, fmt.Errorf("%s version: %w", path, err)
	}
	return parseSeamlessdVersion(string(out))
}

// parseSeamlessdVersion reads `seamlessd version`'s line ("seamlessd 0.11.4
// (commit ..., built ..., release build)") for its release.
func parseSeamlessdVersion(out string) (update.Version, error) {
	fields := strings.Fields(out)
	if len(fields) < 2 || fields[0] != "seamlessd" {
		return update.Version{}, fmt.Errorf("version printed %q", firstLine(out))
	}
	v, ok := update.ParseBuild(fields[1])
	if !ok {
		return update.Version{}, fmt.Errorf("version printed %q, which names no release", firstLine(out))
	}
	return v, nil
}

// relayBehindAfterUpdate is the line an attended update on a relay client
// ends with when the relay's own seamlessd is older than the release it just
// installed: the relay runs root's copy (relay.DefaultBinary), which the
// installer never touches and only the owner's own terminal replaces
// (decision D-2). The unattended follower says nothing: the briefing names a
// relay that is behind.
const relayBehindAfterUpdate = "This computer's relay still runs the old seamlessd: run `seamlessd relay upgrade` in your own terminal."

// hostRelayBehind is relayBehindWith on this computer. Root's copy of
// seamlessd is run, as the owner, only while it is root's alone
// (relayRootCopyVersion): a copy the relay's account may replace -- a relay
// that updates itself -- is never run, and says nothing.
func hostRelayBehind(ctx context.Context, cfg config.Config, v update.Version) bool {
	return relayBehindWith(ctx, hostRelaySocketEnv(), relayRootCopyVersion, cfg, v)
}

// relayBehindWith reports whether cfg is a client of a socket that an
// installed relay serves (relaySocketServer: never the peer_auth daemon's own
// socket on its own computer) and the relay's seamlessd reports a release
// older than v. A version that cannot be read says nothing.
func relayBehindWith(ctx context.Context, env relaySocketEnv, version func(context.Context, string) (update.Version, error),
	cfg config.Config, v update.Version) bool {
	if !cfg.IsClient() || cfg.SocketPath() == "" {
		return false
	}
	if isRelay, installed := relaySocketServer(env); !isRelay || !installed {
		return false
	}
	got, err := version(ctx, relay.DefaultBinary)
	return err == nil && got.Compare(v) < 0
}
