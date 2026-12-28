// Command seamlessd is the Seamless server daemon and operator CLI.
//
// Subcommands:
//
//	seamlessd serve         start the HTTP server
//	seamlessd doctor        run configuration + database self-checks
//	seamlessd export        write the whole instance to one archive (corpus + db snapshot + manifest)
//	seamlessd import        import a Seam v1 data directory, or a seamlessd export archive
//	seamlessd backups       list the backups in the backup folder and <data_dir>/backups
//	                        (pre-update: take the updater's backup, for a hand install)
//	seamlessd restore       put a backup back (replace everything, or --merge what is missing)
//	seamlessd setup         ask how this computer uses Seamless, or offer to change it (the installers run it)
//	seamlessd install-hooks install agent hooks, MCP, and maintained skills
//	seamlessd client-config print the pairing commands for a client machine
//	seamlessd uninstall     remove Seamless (service, hooks, MCP, skills, binaries)
//	seamlessd update        upgrade in place to the newest release (runs that release's verified installer;
//	                        a client computer follows the release its server runs)
//	seamlessd map-repo      override a repo's auto-derived project slug (rarely needed)
//	seamlessd unmap-repo    remove this machine's mapping for a repo path, or every stale one
//	seamlessd retire-project mark a mistakenly minted, empty project retired (or --undo)
//	seamlessd family        manage project families
//	seamlessd console-open  open the console in a browser, pre-authenticated
//	seamlessd devices       the computers paired with this server: pairing codes, the list, revoke
//	seamlessd relay         the relay on a client computer: serve the socket agents dial, pair it with a server,
//	                        or upgrade root's copy of seamlessd after an update (in the owner's own terminal)
//	seamlessd peer-auth     turn on locked projects: move the daemon to an account of its own (setup|status|undo)
//	seamlessd start         start|stop|restart|status the installed service
//	seamlessd version       print the version
package main

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/arctop/seamless/internal/a2a"
	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/commitfeed"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/console"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/feed"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/hooks"
	"github.com/arctop/seamless/internal/llm"
	"github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/transcripts"
	"github.com/arctop/seamless/internal/update"
	"github.com/arctop/seamless/internal/warrants"
)

// version is the seamlessd build version, injected from the git tag at build
// time: goreleaser sets it via -X main.version (see .goreleaser.yaml) and so
// does `make build`/`make install` (see the Makefile's VERSION). The git tag is
// the single source of truth -- this default is a non-release dev sentinel
// (never a real version number, which would silently go stale here). A build
// with no ldflags (`go install ...@vX.Y.Z`, a plain `go build`) has it replaced
// at startup from the binary's build info (applyBuildInfo, buildinfo.go);
// `go test` and -buildvcs=false builds keep it.
var version = devVersion

// commit and buildDate are link-time build metadata, set via
//
//	go build -ldflags "-X main.commit=$(git rev-parse --short HEAD) -X main.buildDate=<utc>"
//
// (see the Makefile and .goreleaser.yaml). With no ldflags they come from the
// build info's vcs.revision and vcs.time when the toolchain recorded them (a
// `go build` in a git checkout), and otherwise stay "unknown" (`go test`, a
// module-proxy `go install`).
var (
	commit    = unknownBuildInfo
	buildDate = unknownBuildInfo
)

// buildVersion is the version plus the short commit when known, e.g.
// "0.0.0-dev+1a2b3c4". It is surfaced in /healthz, the MCP handshake, and the
// startup log so a stale running daemon (older code than the working tree) is
// visible at a glance.
func buildVersion() string {
	if commit == "unknown" {
		return version
	}
	return version + "+" + commit
}

func main() {
	applyBuildInfo()
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))

	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "serve":
		err = runServe(args)
	case "doctor":
		err = runDoctor(args)
	case "export":
		err = runExport(args)
	case "import":
		err = runImport(args)
	case "backups":
		err = runBackups(args)
	case "restore":
		err = runRestore(args)
	case "setup":
		err = runSetup(args)
	case "install-hooks":
		err = runInstallHooks(args)
	case "install-service":
		err = runInstallService(args)
	case "install-summary":
		err = runInstallSummary(args)
	case "client-config":
		err = runClientConfig(args)
	case "uninstall":
		err = runUninstall(args)
	case "update":
		err = runUpdate(args)
	case "map-repo":
		err = runMapRepo(args)
	case "unmap-repo":
		err = runUnmapRepo(args)
	case "retire-project":
		err = runRetireProject(args)
	case "family":
		err = runFamily(args)
	case "approvers":
		err = runApprovers(args)
	case "approve":
		err = runApprove(args)
	case "devices":
		err = runDevices(args)
	case "relay":
		err = runRelay(args)
	case "peer-auth":
		err = runPeerAuth(args)
	case "console-open":
		err = runConsoleOpen(args)
	case "start":
		err = runServiceAction(actionStart, args)
	case "stop":
		err = runServiceAction(actionStop, args)
	case "restart":
		err = runServiceAction(actionRestart, args)
	case "status":
		err = runServiceAction(actionStatus, args)
	case "version", "-v", "--version":
		fmt.Printf("seamlessd %s (commit %s, built %s, %s build)\n", version, commit, buildDate, distribution)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		usage()
		os.Exit(2)
	}
	if errors.Is(err, errServeRestart) {
		err = reexecSelf()
	}
	if errors.Is(err, errServiceDeferred) {
		// install-service said why on stdout; install.ps1 reads the code.
		os.Exit(serviceDeferredExit)
	}
	if errors.Is(err, flag.ErrHelp) {
		// -h printed the usage it was asked for: no failure to log or exit
		// 1 on. The installers' -h probes read the output, never the code.
		return
	}
	if err != nil {
		// A refusal seamlessd approve words for the owner (approve.go's
		// ownerError) is that one line, not a log record: seam approve runs
		// this command through sudo on the owner's own terminal. So is
		// install-service's, which install.ps1 shows as it is.
		var said *ownerError
		if errors.As(err, &said) {
			fmt.Fprintln(os.Stderr, said.Error())
			os.Exit(1)
		}
		slog.Error("command failed", "cmd", cmd, "err", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `seamlessd %s -- Seamless server daemon

usage:
  seamlessd serve          start the HTTP server (127.0.0.1:8081)
  seamlessd doctor         run configuration + database self-checks
  seamlessd export         write the whole instance to one archive: corpus + db snapshot + manifest
                           (-o FILE, or -o - for stdout; --no-db for the markdown trees only)
  seamlessd import         import a Seam v1 data directory (--from ~/.seam), or a seamlessd export
                           archive (--from FILE|-; --dry-run previews, --force allows a live restore)
  seamlessd backups        list the backups in the backup folder and in <data_dir>/backups (--json);
                           pre-update takes the updater's backup, for binaries replaced by hand
  seamlessd restore        put a backup back: <file|name>; replaces all data, today's saved first so it
                           can be undone (--merge only brings back what is missing; --yes skips the prompt)
  seamlessd setup          ask how this computer uses Seamless, or offer to change it (the installers
                           run it; SEAMLESS_SETUP answers it for a script)
  seamlessd install-hooks  install Claude Code/Codex hooks, MCP, and maintained skills
  seamlessd install-service
                           Windows: register and start the at-logon Scheduled Task the daemon runs
                           from (the installer runs it; --config PATH --log-file PATH)
  seamlessd client-config  print the commands that pair another machine as a client (run on the SERVER;
                           --redact masks the key so the output is safe to paste into a ticket)
  seamlessd uninstall      remove Seamless: service, hooks, MCP, skills, binaries
                           (--purge also deletes config + ~/.seamless; --dry-run to preview)
  seamlessd update         upgrade in place to the newest release by running its verified installer;
                           backed up, confirmed and rolled back on an installer-made install; a client
                           computer installs the release its server runs instead, and its session
                           starts do that by themselves (--follow-server; update.auto: false stops it)
                           (--check reports installed vs newest; --dry-run previews; honors SEAMLESS_VERSION)
  seamlessd map-repo       override a repo's auto-derived project slug (rarely needed;
                           repos self-map on first session -- repo_project_map);
                           --host NAME --path DIR maps another machine's clone, such as
                           a restricted account's behind a relay
  seamlessd unmap-repo     remove this machine's mapping for a repo (--path DIR), or every mapping
                           whose path no longer exists (--stale); --dry-run previews. Projects stay.
                           --host NAME --path DIR removes another machine's mapping on a shared daemon
  seamlessd retire-project mark a mistakenly minted project retired (--project SLUG); refused while
                           repos map to it or it holds memories, notes or open tasks; --undo; --dry-run
  seamlessd family         manage project families (list|add|remove|preview)
  seamlessd approvers      the owner's passkeys and Touch ID keys for locked projects
                           (enroll-code <kind> --key <fingerprint>|list|remove|reset; run as the daemon's account)
  seamlessd approve        commit an access approval for a locked project (seam approve runs it
                           through sudo -k as the daemon's account)
  seamlessd peer-auth      turn on locked projects, macOS and Linux: move this computer's daemon to an account of its
                           own in one guided, resumable command (setup; status shows where it stands; undo rolls back)
  seamlessd console-open   open the console in a browser, pre-authenticated
                           (--browser "Google Chrome" targets a specific browser; macOS only)
  seamlessd devices        the computers paired with this server, on a server that serves others
                           (code|list|revoke <id|name>; as the daemon's account under peer_auth)
  seamlessd relay          the relay on a client computer, macOS and Linux (serve: the socket agents dial,
                           forwarded to the server; pair --server URL --code CODE; as the relay's account;
                           upgrade [--print]: after an update, root's copy of this seamlessd and a restart,
                           as yourself in your own terminal)
  seamlessd start          start the installed service (launchd/systemd/Scheduled Task)
  seamlessd stop           stop the installed service
  seamlessd restart        restart the installed service in place
  seamlessd status         print the installed service's state
  seamlessd version        print the version
`, version)
}

// runServe starts the HTTP server and blocks until SIGINT/SIGTERM, then shuts
// down gracefully. It wires /healthz, the MCP tool endpoint at /api/mcp, the
// A2A endpoint at /api/a2a with its agent card at /.well-known/agent-card.json,
// the SessionStart/UserPromptSubmit/SessionEnd hooks under /api/hooks, and the
// server-rendered observability console under /console.
func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", "", "HTTP bind address (overrides config)")
	cfgPath := fs.String("config", "", "path to seamless.yaml (overrides $SEAMLESS_CONFIG and the search path)")
	logFile := fs.String("log-file", "", "append logs to this file in addition to stderr")
	if err := fs.Parse(args); err != nil {
		return err
	}

	detached := detachTaskConsole()
	closeLog, err := applyServeEnv(*cfgPath, *logFile, detached)
	if err != nil {
		return err
	}
	defer closeLog()
	if detached {
		slog.Info("gave back the console window the Scheduled Task opened for this daemon; its output goes to the log file")
	}

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("seamlessd.serve: %w", err)
	}
	// Refuse before anything opens a file or a port. A client install has no
	// daemon of its own by definition, and serving one here would quietly give
	// the machine a second, empty corpus that its own hooks never write to.
	if cfg.IsClient() {
		return fmt.Errorf("seamlessd.serve: role: client runs no daemon -- this install dials %s; remove `role: client` to serve here", cfg.DaemonAddress())
	}
	var keyPath string
	cfg, keyPath, err = config.EnsureAPIKey(cfg)
	if err != nil {
		return fmt.Errorf("seamlessd.serve: %w", err)
	}
	if keyPath != "" {
		slog.Info("first run: generated mcp.api_key", "config", keyPath)
	}
	bind := cfg.Addr
	if *addr != "" {
		// The flag is the bind address, so it becomes the config's: everything
		// downstream that derives "where do clients reach this daemon" --
		// ServerURL, ServerHost, the Host allowlist, the agent card -- must
		// answer from the address actually listened on, not from a superseded
		// `addr:`. A configured server_url still wins over both.
		bind = *addr
		cfg.Addr = bind
	}
	// serverURL is for the log lines alone (the advertised-loopback warning,
	// "seamlessd listening"): every daemon log has them, so they name it with
	// any user and password taken out.
	serverURL := config.RedactedURL(cfg.ServerURL())
	logger := slog.Default()

	// peer_auth: build the policy and refuse a deployment in which the boundary
	// would not hold, before anything opens a file in the data dir (preflight
	// creates a missing data dir 0700 once its parents have passed).
	var peer *peerAuthRuntime
	if cfg.PeerAuth.Enabled {
		peer, err = preparePeerAuth(cfg, defaultPeerAuthEnv())
		if err != nil {
			return fmt.Errorf("seamlessd.serve: %w", err)
		}
	}

	// One daemon per data dir, decided before anything touches it: a second
	// serve must never migrate, reconcile, or adopt anything under the one
	// already serving, and without this it did all three before failing to bind.
	// Deferred ahead of db.Close, so the lock outlives the database handle.
	dirLock, err := lockDataDir(context.Background(), cfg.DataDir, func(lock, holder string) {
		slog.Info("data dir in use; waiting for the daemon that holds it to exit",
			"lock", lock, "holder", holder, "wait", dataDirLockWait)
	})
	lockOK := true
	switch {
	case errors.Is(err, errLockUnsupported):
		// Refusing to serve would leave a data dir on such a mount unusable;
		// serving without the guard is what every earlier release did.
		slog.Warn("data dir lock unavailable on this file system; a second daemon on this data dir will not be refused",
			"data_dir", cfg.DataDir, "err", err)
		lockOK = false
	case err != nil:
		return fmt.Errorf("seamlessd.serve: %w", err)
	default:
		defer func() { _ = dirLock.Close() }()
	}

	// A restore staged before the restart finishes here, under the lock and
	// before anything opens the database (internal/backup): the swap, or the
	// merge. A swap that could not be undone stops the start, naming where
	// today's data is.
	var restorePolicy *access.Policy
	if peer != nil {
		restorePolicy = peer.policy
	}
	if err := applyPendingRestore(context.Background(), cfg, restorePolicy, lockOK, logger); err != nil {
		return fmt.Errorf("seamlessd.serve: %w", err)
	}

	db, err := store.Open(cfg.DBPath())
	if err != nil {
		return fmt.Errorf("seamlessd.serve: %w", err)
	}
	defer func() { _ = db.Close() }()
	if v, verr := store.SchemaVersion(db); verr == nil {
		slog.Info("database ready", "path", cfg.DBPath(), "schema_version", v)
		// store.Open applies nothing to a database AHEAD of this binary and
		// serves it anyway; say so in the same words doctor uses.
		if compiled := store.LatestSchemaVersion(); v > compiled {
			slog.Warn("database schema is newer than this seamlessd",
				"schema_version", v, "compiled_schema_version", compiled,
				"cause", schemaAheadCause, "fix", schemaAheadFix)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var restartRequested atomic.Bool

	// Claim this machine's identity before anything reads the repo map or a
	// session row: rows written before host scoping (and by seeders or a
	// map-repo that ran before the daemon ever did) carry no host, and every
	// resolver below asks for one. It is idempotent, so it runs on every start.
	if err := store.AdoptLocalHost(ctx, db, config.Hostname()); err != nil {
		return fmt.Errorf("seamlessd.serve: adopt local host: %w", err)
	}

	// peer_auth, second half of the preflight: the policy against the projects
	// table. A lock naming a project that does not exist protects nothing.
	if peer != nil {
		consoleLocks, lerr := store.ConsoleLockedSlugs(ctx, db)
		if lerr != nil {
			return fmt.Errorf("seamlessd.serve: console locks: %w", lerr)
		}
		peer.policy = peer.policy.WithConsoleLocks(consoleLocks)
		if len(cfg.PeerAuth.LegacyLocked) > 0 {
			logger.Warn("peer_auth.locked is the old name of peer_auth.force_locked: rename the key")
		}
		problems, perr := projectProblems(ctx, db, peer.policy)
		if perr != nil {
			return fmt.Errorf("seamlessd.serve: peer_auth projects: %w", perr)
		}
		if len(problems) > 0 {
			return fmt.Errorf("seamlessd.serve: %w: %s", errPeerAuthPreflight, strings.Join(problems, "; "))
		}
		// A restricted entry's exclude or only against the projects table: a
		// typo in an exclude disables that entry alone, never the daemon.
		if peer.policy, perr = applyRestrictedReach(ctx, db, peer.policy, logger); perr != nil {
			return fmt.Errorf("seamlessd.serve: peer_auth restricted reach: %w", perr)
		}
		peer.logPolicy(logger)
	}

	// Files subsystem: markdown source of truth, watcher, reconcile, and
	// embed-on-index when an embedder is configured.
	mgr, err := files.NewManager(cfg.DataDir, db, logger)
	if err != nil {
		return fmt.Errorf("seamlessd.serve: %w", err)
	}
	defer func() { _ = mgr.Close() }()

	// The console's off switch is read once, here, before anything holds the
	// embedder -- so a toggle applies on the next restart, never mid-process.
	embedMode := store.EmbedderModeAuto
	if mode, merr := store.EmbedderMode(ctx, db); merr != nil {
		slog.Warn("embedder mode override unreadable; defaulting to auto", "err", merr)
	} else {
		embedMode = mode
	}

	var embedder llm.Embedder
	embedRT := console.EmbeddingRuntime{Provider: cfg.LLM.Provider, Model: cfg.LLM.EmbeddingModel()}
	if embedMode == store.EmbedderModeOff {
		embedRT.OverriddenOff = true
		embedRT.Reason = "switched off in the console Settings"
		slog.Info("embeddings disabled by console override; recall degrades to FTS")
	} else if e, eerr := llm.NewEmbedder(cfg.LLM); eerr != nil {
		// Separate a deliberate opt-out (no credential) from a mistake (a
		// malformed base_url). Both leave recall lexical-only for the life of
		// the process, and that is the only other symptom the owner ever sees,
		// so a typo says so at Error rather than blending into the warnings.
		embedRT.Reason = eerr.Error()
		if errors.Is(eerr, llm.ErrConfig) {
			embedRT.Misconfigured = true
			slog.Error("embeddings disabled by a misconfiguration; recall stays FTS-only until it is fixed", "err", eerr)
		} else {
			slog.Warn("embeddings disabled; recall degrades to FTS", "err", eerr)
		}
	} else {
		embedder = e
		mgr.SetEmbedder(embedder)
		embedRT.Enabled = true
		embedRT.Model = embedder.Model()
		slog.Info("embeddings enabled", "provider", cfg.LLM.Provider, "model", embedder.Model())
	}
	if err := mgr.Start(ctx); err != nil {
		return fmt.Errorf("seamlessd.serve: files start: %w", err)
	}

	ret := retrieve.New(db, embedder, cfg.Budgets, logger)
	ret.SetBodyReader(mgr.Store()) // enables the pinned-stage briefing section
	ret.SetBriefingConfig(cfg.Briefing)
	ret.SetSearchConfig(cfg.Search)
	ret.SetFeaturesConfig(cfg.Features)
	// The repo-lock presence line counts a session live by the same threshold
	// as the reaper and the console (gardener.session_idle_minutes).
	ret.SetSessionIdle(time.Duration(cfg.Gardener.SessionIdleMinutes) * time.Minute)
	rec := events.NewRecorder(db)
	rec.ArmMilestones()
	// A restricted entry's control, converse or grantable list that changed
	// in the config since the last start: access.reach_changed, before
	// anything serves.
	var reachPolicy *access.Policy
	if peer != nil {
		reachPolicy = peer.policy
	}
	logReachChanges(ctx, db, rec.Record, reachPolicy, logger)

	// One id per process, served by /healthz and kept in the update state: it
	// tells this daemon apart from another answering on the same port, and
	// from the one it replaced.
	instance, err := core.NewID()
	if err != nil {
		return fmt.Errorf("seamlessd.serve: instance id: %w", err)
	}
	// The request-activity tracker (activity.go) wraps the routes below
	// (daemonHandler), and the automatic update reads its snapshot to tell
	// whether anything is using the daemon. It is built here because the
	// checker takes it at construction; its clock starts a few milliseconds
	// before the listener does, which is nothing against the 90 seconds of
	// quiet the deadline waits for.
	activity := newActivityTracker(time.Now)
	// The background update check (internal/update): built here, started only
	// once the listener is bound, so a daemon that cannot bind never records
	// itself as running. The briefing asks it for the update notice.
	upd := newUpdateChecker(cfg, db, rec, instance, activity, logger)
	ret.SetUpdateNotice(upd.Notice)
	// Scheduled backups and the restore commands (internal/backup): built
	// here, started once the listener is bound, like the update check. A
	// staged restore restarts the daemon in place, as a console lock does.
	backups := newBackupService(cfg, db, rec, restorePolicy, upd, func() {
		restartRequested.Store(true)
		stop()
	}, logger)

	// Gardener: propose-only maintenance, exposed to the gardener_apply MCP tool
	// and run on a schedule that also carries the daemon's upkeep. Seamless runs
	// no chat model: a provider key means embeddings and nothing else.
	gardenCfg := gardener.FromConfig(cfg.Gardener)
	// The reaper reads a reaped session's transcript only without peer_auth.
	gardenCfg.PeerAuth = cfg.PeerAuth.Enabled
	// A proposed tool-time rule is applied only while the feature is on: the
	// file/env features, under the console's stored override, read live.
	gardenCfg.Features = cfg.Features
	// The message board's retention: 0 (the default) keeps every message.
	gardenCfg.BoardRetention = cfg.Board.Retention.Std()
	garden := gardener.New(db, mgr, embedder, rec, gardenCfg, logger)
	// Write screening (the screening optional feature): the held queue and the
	// session marks. Built unconditionally and inert while the feature is off --
	// every surface asks the effective features before calling in, so the
	// console toggle applies without a restart.
	screeningOn := func(ctx context.Context) bool {
		return features.Enabled(liveFeatures(ctx, cfg, db, logger), features.Screening)
	}
	screen := screening.New(screening.Config{
		DB: db, Files: mgr, Events: rec, Gardener: garden, Logger: logger,
		Rules:   screening.Rules{URLAllowlist: cfg.Screening.URLAllowlist, BlobMinLength: cfg.Screening.BlobMinLength},
		Enabled: screeningOn, LockdownFile: cfg.Screening.LockdownFile,
		DriftInterval: time.Duration(cfg.Screening.DriftInterval),
	})
	// Part 2 of the feature: lockdown narrows what briefings and prompt recall
	// inject; the corpus watch (review, drift, the lockdown file's changes)
	// runs in the background, inert while the feature is off.
	ret.SetLockdown(screen.LockdownOn)
	screen.Run(ctx)
	// stop() first: on an early return ctx is still live, and Wait would block.
	defer func() { stop(); screen.Wait() }()
	// The metadata feed: off unless screening.feed_socket names a consumer.
	feedSpool := cfg.Screening.FeedSpool
	if feedSpool == "" {
		feedSpool = filepath.Join(cfg.DataDir, "feed")
	}
	var lockedSlugs func(string) bool
	if peer != nil {
		hidden := peer.policy.ConsoleHidden()
		lockedSlugs = func(slug string) bool { return slices.Contains(hidden, slug) }
	}
	garden.SetAutoGuard(autoApplyGuard(screen, lockedSlugs))
	metaFeed := feed.New(feed.Config{
		DB: db, Events: rec, Socket: cfg.Screening.FeedSocket, Spool: feedSpool,
		Host: feed.HostName(config.Hostname()), Enabled: screeningOn, Locked: lockedSlugs, Logger: logger,
	})
	if ferr := metaFeed.Run(ctx); ferr != nil {
		// The daemon serves without the feed rather than not at all; the
		// owner sees why in the log, and the spool keeps nothing until fixed.
		slog.Error("metadata feed not started", "error", ferr)
	}
	defer func() { stop(); metaFeed.Wait() }()
	// Commit records' snapshot: off unless commits.snapshot_file names a file.
	// It reads the database and writes that one file, nothing else.
	commitSnap := commitfeed.NewWriter(commitfeed.WriterConfig{
		DB: db, File: cfg.Commits.SnapshotFile, Every: time.Duration(cfg.Commits.SnapshotInterval),
		Window: time.Duration(cfg.Commits.SnapshotWindow), Host: feed.HostName(config.Hostname()),
		// The reaper's liveness threshold: a session idle past it has ended,
		// in the snapshot as in the console, whether or not the reaper runs.
		Idle:   time.Duration(cfg.Gardener.SessionIdleMinutes) * time.Minute,
		Locked: lockedSlugs, Logger: logger,
	})
	if cerr := commitSnap.Run(ctx); cerr != nil {
		// Like the feed: the daemon serves without it, and the log says why.
		slog.Error("commit snapshot writer not started", "error", cerr)
	}
	defer func() { stop(); commitSnap.Wait() }()

	if cfg.MCP.APIKey == "" && retiredKey(cfg) {
		slog.Info("mcp.api_key is retired: TCP serves the console's passkey sign-in, its pages and /healthz; MCP and hooks use the socket")
	} else if cfg.MCP.APIKey == "" {
		slog.Warn("mcp.api_key is empty; MCP and hook requests will be rejected -- set it in seamless.yaml")
	}
	// Locked projects: the approval service backs the lock's requests, the
	// session-end revocations, and the console's Approvers, access and lock
	// pages. It exists whenever peer_auth is on, even with nothing locked yet:
	// the owner enrolls a passkey before the first lock, since the console's
	// lock needs one. Off, every surface below behaves exactly as before.
	var approvalSvc *approval.Service
	if peer != nil {
		svc, aerr := newApprovals(cfg, db, rec, logger)
		if aerr != nil {
			return fmt.Errorf("seamlessd.serve: %w", aerr)
		}
		approvalSvc = svc
		// A passkey works only under the relying party it was enrolled for, and
		// only on an origin this daemon holds on every address: say so in the
		// log as doctor does, without holding up the start (the origins once
		// the listeners are bound, warnPasskeyOrigins below).
		warnPasskeyOrigin(ctx, cfg, db, logger)
	}
	// Warrants (the warrants optional feature): every requester and executor
	// is an account the peer_auth socket names, so the service exists only
	// under peer_auth. Its tools are registered with it and answer only while
	// the feature is on (a console switch, live). Off -- no peer_auth --
	// none of it exists.
	var warrantSvc *warrants.Service
	if peer != nil {
		if warrantSvc, err = newWarrants(ctx, cfg, db, rec, logger); err != nil {
			return fmt.Errorf("seamlessd.serve: %w", err)
		}
		// A scope warrant renewal's digest note is read from its file (WR5).
		warrantSvc.SetNotes(warrants.FilesNotes(db, mgr.Store()))
		// The owner's briefings carry the WARRANTS line while the feature is on.
		ret.SetWarrants(true)
	}
	// Read grants (access requests): a read refused at a confidential
	// project's fence files a request the owner may approve. Under peer_auth
	// they ride the approval service (the agent's process tree, the same
	// proofs); without it they are the advisory tier (the session, the bearer
	// key). Access requests are on while isolation.requests is, or while the
	// family_fences feature is (features.RequestsOn), and the feature is a
	// console toggle: so the service is always built, and every surface asks
	// the switch live and leaves it unused while it is off -- the default.
	grantSvc := approval.NewGrants(approval.GrantsConfig{DB: db, Approvals: approvalSvc, Events: rec,
		Host: config.Hostname(), LeaseCap: cfg.PeerAuth.LeaseCap(), Phones: phonesOn(cfg), Logger: logger})
	var mcpApprovals mcp.Approvals
	var hookApprovals hooks.Approvals
	var revokeLeases func(context.Context, string) (int64, error)
	if approvalSvc != nil {
		mcpApprovals, hookApprovals, revokeLeases = approvalSvc, approvalSvc, approvalSvc.RevokeSession
	}
	// Device pairing (internal/devices): on a server that serves other
	// computers (pairingOn), the Devices page, the pairing endpoint, the edge
	// that authenticates a paired device and the client certificate a relay
	// presents. Off -- a default install -- none of it exists.
	pairing, err := newPairing(cfg, db, rec, approvalSvc, logger)
	if err != nil {
		return fmt.Errorf("seamlessd.serve: %w", err)
	}
	var consoleDevices console.DevicesView
	if pairing != nil {
		consoleDevices = pairing
	}
	var mcpGrants mcp.Grants
	var consoleGrants console.GrantsView
	if grantSvc != nil {
		mcpGrants, consoleGrants = grantSvc, grantSvc
		// A session's end revokes its leases and its read grants: the hooks'
		// SessionEnd says so through the one callback they take. It runs
		// whatever the switch says now, so a grant given while access
		// requests were on still ends with its session.
		leaseRevoke := revokeLeases
		revokeLeases = func(ctx context.Context, sessionID string) (int64, error) {
			var n int64
			if leaseRevoke != nil {
				m, err := leaseRevoke(ctx, sessionID)
				if err != nil {
					return m, err
				}
				n = m
			}
			m, err := grantSvc.RevokeSession(ctx, sessionID)
			return n + m, err
		}
	}
	// The session flag's transcript copies (<data_dir>/transcripts): the hooks
	// make them at a flagged session's end, MCP at once for a session flagged
	// after it ended, and the console serves them to the owner. A copy still
	// in flight at shutdown gets a bounded wait before the database closes.
	transcriptCopies, err := transcripts.New(transcripts.Config{
		DataDir: cfg.DataDir, DB: db, Events: rec, LocalHost: config.Hostname(), PeerAuth: cfg.PeerAuth.Enabled, Logger: logger,
	})
	if err != nil {
		return fmt.Errorf("seamlessd.serve: %w", err)
	}
	defer transcriptCopies.WaitFor(10 * time.Second)
	// The reaper settles a flagged session it expired, or one that ended
	// without its end signal, after each pass.
	garden.SetTranscripts(transcriptCopies)
	// A job without an agent is on record once, whichever edge it reads at.
	jobs := &approval.Jobs{}
	mcpSrv := mcp.New(mcp.Config{
		DB: db, Files: mgr, Retrieve: ret, Events: rec, Gardener: garden, Embedder: embedder, Screening: screen,
		Transcripts: transcriptCopies, Jobs: jobs,
		APIKey: cfg.MCP.APIKey, Version: buildVersion(), LocalHost: config.Hostname(),
		SocketURL:           retiredKeySocketURL(cfg),
		ToolEventMaxChars:   cfg.Budgets.EventMaxChars(),
		CaptureAllowedPorts: cfg.Capture.AllowedPorts, Logger: logger,
		// Commit records: off, session_end and tasks_update are registered
		// without their commits argument.
		RecordCommits: cfg.Commits.Record,
		// The message board's limits (board:): every post is judged by them
		// while the feature is on.
		Board: cfg.Board,
		// The file/env optional-features base. The server layers the console's
		// stored override on top of it per request, so a toggle needs no restart
		// -- but without this line the file and SEAMLESS_FEATURES_* env would be
		// invisible to the tool gate, leaving the DB row as the only way in.
		Features:  cfg.Features,
		Approvals: mcpApprovals,
		Grants:    mcpGrants,
		// The file's isolation.requests; the server adds family_fences live.
		IsolationRequests: cfg.Isolation.Requests,
		// access_request exists while a project is locked, or while access
		// requests are on without peer_auth (the advisory tier's explicit
		// ask): the server registers it on every daemon without peer_auth and
		// lists it only while they are on, so every other install's tool list
		// is unchanged.
		OfferAccessRequest: mcp.OffersAccessRequest(peer != nil && (peer.policy.HasLocked() || peer.policy.HasGrantable()),
			peer != nil, cfg.Isolation.Requests),
		// family_change exists only while a family-shaped restricted entry may
		// tighten its family (tighten: true); it is offered to that account
		// alone, while family_fences is on.
		OfferFamilyChange: peer != nil && peer.policy.HasTighten(),
		Warrants:          warrantSvc,
		// board_conversation exists under peer_auth (the approval service
		// opens what it asks for); it is listed while the board is on.
		Conversations: mcpConversations(approvalSvc),
		// tasks_file exists only while an executor's entry has file_tasks;
		// it is offered to such an executor alone, while warrants are on.
		OfferTasksFile: warrantSvc != nil && cfg.Warrants.FilesTasks(),
	})
	// A2A: the agent-to-agent surface, one recall skill over the same retrieve
	// service and bearer key as MCP. The endpoint URL in the card is the URL
	// clients actually dial (server_url, else the effective bind address), so a
	// non-default addr:, a wildcard bind and a TLS listener all advertise
	// themselves correctly.
	a2aSrv, err := a2a.New(a2a.Config{
		Retrieve: ret, Events: rec, APIKey: cfg.MCP.APIKey,
		Version: buildVersion(), Endpoint: a2aEndpoint(cfg),
		Logger: logger,
	})
	if err != nil {
		return fmt.Errorf("seamlessd.serve: a2a: %w", err)
	}
	hooksH := hooks.NewHandler(hooks.Config{
		DB: db, Retrieve: ret, Events: rec, Files: mgr,
		APIKey: cfg.MCP.APIKey, MaxEventChars: cfg.Budgets.EventMaxChars(),
		PlanCapture: cfg.PlanCapture, LocalHost: config.Hostname(), Logger: logger,
		Features: cfg.Features, Screening: screen, RevokeSessionLeases: revokeLeases, Approvals: hookApprovals,
		ReadGrants: cfg.Isolation.Requests, Transcripts: transcriptCopies, Jobs: jobs,
		// The message board's delivery is the MCP server's: a prompt, a
		// session start and a tool call take from the same cursor, and each
		// message's edge is judged again in one place.
		BoardMessages: mcpSrv.BoardHookDelivery,
		// The daemon's own build: a release's is named on every session-start
		// answer, and a main session is told when its seam or relay is behind.
		Build: update.BuildToken(distribution, version),
	})
	// The Diary's mid-session usage reads run after their prompt is answered:
	// one still running at shutdown gets a bounded wait before the database
	// closes, as a transcript copy does.
	// So does an event write a hook left running past its deadline.
	defer hooksH.WaitFor(10 * time.Second)
	// And the repeated calls counted since their last line are written.
	defer mcpSrv.KeepRepeats()()
	// The console reads through a read-only handle of its own, so no page holds
	// the connection the writes need: one on which locked projects do not
	// exist, when there are any (store.OpenView); its writes go to the main
	// handle after reading their target through the filtered one. The handles
	// form a pool (store.Views), and each request reads the one that leaves
	// in what its agent tree's lease or its browser's console unlock opens.
	consoleDB, consoleEvents := db, rec
	var consoleWriteDB *sql.DB
	var consoleViews *store.Views
	consoleReadsAll := false
	if peer != nil && peer.policy.HasLocked() {
		views, verr := store.OpenViews(cfg.DBPath(), peer.policy.OwnerLocked())
		if verr != nil {
			return fmt.Errorf("seamlessd.serve: %w", verr)
		}
		defer func() { _ = views.Close() }()
		viewDB, verr := views.For(nil)
		if verr != nil {
			return fmt.Errorf("seamlessd.serve: %w", verr)
		}
		consoleDB, consoleWriteDB, consoleEvents = viewDB, db, rec.ReadingFrom(viewDB)
		consoleViews = views
	} else if reads, rerr := store.OpenReads(cfg.DBPath()); rerr != nil {
		// The console reads through the writer then, one read at a time.
		logger.Warn("the console has no read handle of its own", "error", rerr)
	} else {
		defer func() { _ = reads.Close() }()
		consoleDB, consoleWriteDB, consoleEvents, consoleReadsAll = reads, db, rec.ReadingFrom(reads), true
	}
	// The Approvers and access pages exist only under peer_auth: off, the
	// console has no such pages and nothing on another page changes.
	var approvals console.ApprovalsView
	var terminal *console.TerminalApprover
	if approvalSvc != nil {
		approvals = approvalSvc
		terminal = terminalApprover(cfg)
	}
	// The Warrants screen likewise (warrants under peer_auth): off, the
	// console has no such screen and the Approvers page no export.
	var consoleWarrants console.WarrantsView
	if warrantSvc != nil {
		consoleWarrants = warrantSvc
	}
	// Console sign-in with a passkey (console.sign_in: passkey). Off -- the
	// default -- it is nil and the console signs browsers in with the key
	// exactly as before.
	signIn, err := newConsoleSignIn(cfg, db, logger)
	if err != nil {
		return fmt.Errorf("seamlessd.serve: %w", err)
	}
	if signIn != nil && approvalSvc == nil {
		// Without peer_auth the passkeys sign in only, and their relying
		// party is checked as peer_auth's start checks it.
		warnPasskeyOrigin(ctx, cfg, db, logger)
	}
	// The owner's briefings count what the console's Home counts (the NEEDS
	// YOU line), so they are told of the same queues.
	ownerQueues := ownerneeds.Daemon{
		Locked: approvals != nil, Grants: consoleGrants != nil, Requests: cfg.Isolation.Requests,
		Restricted: peer != nil && peer.policy.HasRestricted(), Warrants: warrantSvc != nil, Conversations: approvalSvc != nil,
	}
	if consoleDevices != nil && consoleDevices.Approvals() != nil {
		ownerQueues.Devices, ownerQueues.InPlace = true, consoleDevices.InPlace
	}
	ret.SetOwnerQueues(ownerQueues)
	// What wakes the owner's phones (push.go): nil unless phones are on.
	phonePushes, err := startPhonePush(ctx, cfg, db, rec, ownerQueues, logger)
	if err != nil {
		return fmt.Errorf("seamlessd.serve: %w", err)
	}
	defer func() { stop(); phonePushes.wait() }()
	consoleSrv, err := console.New(console.Config{
		DB: consoleDB, WriteDB: consoleWriteDB, ReadsAll: consoleReadsAll, Files: mgr, Gardener: garden, Events: consoleEvents, Retrieve: ret,
		Screening: screen,
		APIKey:    cfg.MCP.APIKey, DataDir: cfg.DataDir, ConfigPath: absConfigPath(cfg.SourcePath()),
		DBPath:  cfg.DBPath(),
		Budgets: cfg.Budgets, GardenerCfg: cfg.Gardener, BriefingCfg: cfg.Briefing,
		// The file/env optional-features base; the console layers its own stored
		// override on top per request (same precedence as BriefingCfg).
		Features:     cfg.Features,
		PhonesWhyOff: phonesWhyOff(cfg),
		// Home's getting-started path names a client whose hooks are missing.
		HookSetup: firstRunHooks(cfg),
		// The file/env console level base, layered the same way. Presentation
		// only: nothing an agent receives reads it.
		Level:     cfg.Console.Level,
		Remember:  true,
		Version:   buildVersion(),
		Embedding: embedRT,
		// The background update check backs Settings -> Updates, the Home
		// version fact and the "updated" banner.
		Updates: upd,
		// The backup service backs Settings -> Backups, the Your setup row,
		// the every-page alert and the System screen's Backups part.
		Backups:        backups,
		SessionIdleTTL: time.Duration(cfg.Gardener.SessionIdleMinutes) * time.Minute,
		// Secure only under TLS: a browser drops a Secure cookie arriving over
		// http, so setting it unconditionally would lock the owner out of the
		// console on the default loopback install.
		SecureCookies: cfg.TLSEnabled(),
		Approvals:     approvals,
		Warrants:      consoleWarrants,
		ForceLocked:   cfg.PeerAuth.ForceLocked,
		// A change to the locked projects applies at startup: the console asks
		// for a clean shutdown, and main re-executes this binary once it is done.
		RequestRestart: func() {
			restartRequested.Store(true)
			stop()
		},
		Grants:   consoleGrants,
		Terminal: terminal,
		Views:    consoleViews,
		SignIn:   signIn,
		Devices:  consoleDevices,
		// The file's isolation.requests; the console adds family_fences live.
		IsolationRequests: cfg.Isolation.Requests,
		// Restricted local accounts file proposals into the held queue, so the
		// queue's list and Promote/Discard are served even with write screening
		// off whenever peer_auth lists one.
		RestrictedAccounts: peer != nil && peer.policy.HasRestricted(),
		// Features that need peer_auth say so on Settings -> Features while
		// it is off.
		PeerAuth:    peer != nil,
		Transcripts: transcriptCopies,
		Deployment:  consoleDeployment(cfg, bind, mcpSrv.NumTools()),
		// The scope warrant renewal pages (WR5); nil without peer_auth.
		WarrantRenewals: warrantSvc,
		Logger:          logger,
	})
	if err != nil {
		return fmt.Errorf("seamlessd.serve: console: %w", err)
	}
	consoleSrv.WarmSoon(ctx)

	// The owner API (the phones feature; ownerapi.go): nil routes while the
	// feature is off, and then nothing is registered under its prefix.
	ownerAPI, err := ownerAPIRoutes(phonePushes, consoleSrv, pairing, logger)
	if err != nil {
		return fmt.Errorf("seamlessd.serve: %w", err)
	}

	// The gardener's schedule always runs: its upkeep (session reaping, tool
	// event pruning, retrieval stats, moot proposals) is the daemon's, and
	// gardener.enabled turns off only the proposal passes.
	garden.Start(ctx)
	if cfg.Gardener.Enabled {
		slog.Info("gardener enabled: upkeep and suggestions", "interval", time.Duration(cfg.Gardener.IntervalMinutes)*time.Minute,
			"dedup_threshold", cfg.Gardener.DedupThreshold, "staleness_days", cfg.Gardener.StalenessDays)
	} else {
		slog.Info("gardener suggestions off (gardener.enabled: false); upkeep still runs",
			"interval", time.Duration(cfg.Gardener.IntervalMinutes)*time.Minute)
	}

	// A relay's report of its own build (update.RelayBuildHeader) reaches a
	// route only on a request an active relay's certificate authenticated: the
	// device edge keeps it there alone, and the guard removes every other copy
	// on both listeners (the peer_auth socket, and TCP while pairing is off).
	mux := devices.RelayBuildGuard(daemonRoutes{
		healthz:   healthzHandler(db, instance, upd.Status),
		mcp:       mcpSrv.Handler(),
		a2a:       a2aSrv.Handler(),
		agentCard: a2aSrv.CardHandler(),
		hooks:     hooksH,
		console:   consoleSrv,
		ownerAPI:  ownerAPI,
	}.mux())

	// Host allowlist outermost, then the activity tracker, then the routes
	// (daemonHandler). The effective list is allowed_hosts plus the host of
	// server_url, so naming the daemon is all it takes to arm the guard --
	// including on a wildcard bind.
	tlsOn := cfg.TLSEnabled()
	// Under peer_auth every TCP request is the owner's: the bearer key the
	// routes check is the owner account's key.
	tcpRoutes := mux
	if pairing != nil {
		if peer != nil {
			// Under peer_auth a relay peer_auth.relays maps is judged by what
			// it forwards of its local caller, as the socket judges a peer
			// (relayHandler); every other request keeps the owner's view.
			relayLeases := storeLeasesWith(db, cfg.Features)
			relayLeases.expired = tabExpiryRecorder(db, rec, logger)
			tcpRoutes = relayHandler(peer.policy, relayLeases, logger, tcpRoutes)
		}
		// A paired device's own credential is matched here, before any route:
		// a relay's client certificate, a key device's key.
		tcpRoutes = pairing.Edge(tcpRoutes)
	}
	if peer != nil {
		tcpRoutes = ownerHandler(peer.policy, tcpRoutes)
	}
	// Refusals (write screening's access.refused, when on) are watched on both
	// listeners, outside everything that can refuse.
	tcpRoutes = refusalWatch(screen, tcpRoutes)
	// The handler is set once the listeners are bound: the Host allowlist names
	// the IPv6 addresses paired with bind, which only the bind can tell.
	srv := newHTTPServer(ctx, bind, nil)
	if tlsOn {
		// TLS 1.2 floor: everything below it is either broken or obsolete, and
		// nothing that speaks to this daemon (Go, curl, a browser) needs it.
		// The key pair loads here, before the bind, so an unusable certificate
		// fails the start outright instead of after the update check has
		// recorded this process as the running daemon.
		pair, perr := tls.LoadX509KeyPair(cfg.TLS.CertFile, cfg.TLS.KeyFile)
		if perr != nil {
			stop()
			garden.Wait()
			return fmt.Errorf("seamlessd.serve: load TLS key pair: %w", perr)
		}
		srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}}
		if pairing != nil {
			// A client that offers the relay protocol is asked for its
			// certificate, matched by its key at the edge; no other client
			// is asked for one.
			srv.TLSConfig = devices.WithRelayClientAuth(srv.TLSConfig)
			// The certificate a phone compares is this one, the pair the
			// listener serves from here until the daemon stops (the phones
			// feature; nothing while it is off).
			pairing.ServeLeaf(pair.Certificate[0])
		}
	}
	warnNonLoopbackBind(bind, tlsOn)
	warnAdvertisedLoopback(bind, serverURL)

	// Bind first, then start the update check, then serve: the check writes
	// "this process is the running daemon" into the update state, which must
	// never describe a daemon that lost the port (another instance holds it).
	ln, err := net.Listen("tcp", bind)
	if err != nil {
		stop() // stop background work (gardener, watcher ctx) on the error path too
		garden.Wait()
		return fmt.Errorf("seamlessd.serve: %w", err)
	}
	// Beside a concrete IPv4 address, the IPv6 addresses of its interface that
	// reach no further (listen_pair.go). They are facts about the listener, as
	// the bind host is, so the Host allowlist admits them the same way. One
	// another process may hold stops the start when it matters (pairedNeed):
	// ::1, an address of a name browsers and clients dial, any under
	// peer_auth. The service manager starts serve again, and it runs once the
	// address is free. An address that appears later is taken while serve
	// runs (watchPaired, below).
	lnPort := ""
	if _, p, perr := net.SplitHostPort(ln.Addr().String()); perr == nil {
		lnPort = p
	}
	pairs := newPairWatch(ln, hostIfaceAddrs, pairedListen, pairedNeedFor(cfg, lnPort))
	var paired []net.Listener
	if pairs != nil {
		paired, err = pairs.start(ctx)
	}
	if err != nil {
		_ = ln.Close()
		stop()
		garden.Wait()
		return fmt.Errorf("seamlessd.serve: %w", err)
	}
	lns := append([]net.Listener{ln}, paired...)
	pairedHosts := newPairedHostSet(paired)
	srv.Handler = daemonHandlerPaired(bind, cfg.AllowedHostsEffective(), pairedHosts, activity, tcpRoutes)
	if approvalSvc != nil || signIn != nil {
		// The passkey origins, judged against what these listeners hold.
		warnPasskeyOrigins(ctx, cfg, bind, heldBy(lns), logger)
	}
	// The peer_auth socket: the same routes, no Host guard (a Unix socket has no
	// DNS name to rebind and no browser can reach it), and each connection's
	// principal read from the kernel at accept. The refusal of an unknown peer
	// sits outside the activity tracker for the guard's reason: a refused
	// knock is not someone using the daemon.
	var sockSrv *http.Server
	var sockLn net.Listener
	if peer != nil {
		sockLn, err = peer.listenSocket()
		if err != nil {
			for _, l := range lns {
				_ = l.Close()
			}
			stop()
			garden.Wait()
			return fmt.Errorf("seamlessd.serve: %w", err)
		}
		// The owner's process chain is walked while a project is locked, and for
		// read grants (access requests), which are keyed on it under peer_auth:
		// asked per request, so family_fences turns the walk on and off live.
		sockLeases := storeLeasesWith(db, cfg.Features)
		sockLeases.chains = requestsChains(cfg, db)
		sockLeases.expired = tabExpiryRecorder(db, rec, logger)
		sockSrv = newHTTPServer(ctx, peer.cfg.Socket.Path, refusalWatch(screen, peerHandler(peer.policy, sockLeases, logger, activity.wrap(mux))))
		sockSrv.ConnContext = peerConnContext
	}
	upd.Start(ctx)
	backups.Start(ctx)
	if pairing != nil {
		// Ends the running requests of a device revoked from the terminal.
		pairingDone := make(chan struct{})
		go func() {
			defer close(pairingDone)
			pairing.Run(ctx)
		}()
		defer func() { stop(); <-pairingDone }()
		slog.Info("device pairing on", "peer_auth_approval", cfg.PeerAuth.Enabled, "tls", tlsOn)
	}

	// The first error ends serve; any after it is dropped, never blocked on:
	// the listeners watchPaired adds serve into the same channel.
	errCh := make(chan error, 1)
	fail := func(err error) {
		select {
		case errCh <- err:
		default:
		}
	}
	listening := []any{"addr", bind}
	for _, l := range paired {
		listening = append(listening, "also", l.Addr().String())
	}
	slog.Info("seamlessd listening", append(listening, "url", serverURL, "tls", tlsOn,
		"data_dir", cfg.DataDir,
		"version", buildVersion(), "commit", commit, "built", buildDate, "mcp_tools", mcpSrv.NumTools(),
		"distribution", distribution, "instance", instance)...)
	// One server on every TCP listener: Shutdown and Close reach them all, and
	// one served after Shutdown began is closed at once (http.Server.Serve).
	serveOn := func(l net.Listener) {
		go func() {
			serve := func() error { return srv.Serve(l) }
			if tlsOn {
				// The certificate is already in srv.TLSConfig, so no file names.
				serve = func() error { return srv.ServeTLS(l, "", "") }
			}
			if err := serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				fail(err)
			}
		}()
	}
	for _, l := range lns {
		serveOn(l)
	}
	if pairs != nil {
		// An IPv6 address that appears beside the bind once serve runs is
		// listened on by the start's rules, its host admitted before it is
		// served; the passkey origins are judged again against what serve
		// then holds. One another process holds that serve must hold stops
		// serve, as it would have stopped the start (pairWatch).
		var judge func(heldAddrs)
		if approvalSvc != nil || signIn != nil {
			judge = func(held heldAddrs) { warnPasskeyOrigins(ctx, cfg, bind, held, logger) }
		}
		watchDone := watchPaired(ctx, pairs, pairWatchInterval, pairedHosts, serveOn, judge, fail)
		defer func() { stop(); <-watchDone }()
	}
	if sockSrv != nil {
		go func() {
			slog.Info("seamlessd listening on the peer_auth socket", "socket", peer.cfg.Socket.Path)
			if err := sockSrv.Serve(sockLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
				fail(err)
			}
		}()
	}

	select {
	case <-ctx.Done():
		slog.Info("shutdown signal received")
	case err := <-errCh:
		stop() // stop background work (gardener, watcher ctx) on the error path too
		if sockSrv != nil {
			_ = sockSrv.Close()
		}
		_ = srv.Close()
		garden.Wait()
		upd.Wait()
		backups.Wait()
		return fmt.Errorf("seamlessd.serve: %w", err)
	}

	// Drain order: cancel ctx (stops the gardener and update loops and
	// unblocks long-lived request streams via the server's base context), shut
	// the listener down, then wait for both loops so nothing still touches the
	// DB when the deferred mgr.Close/db.Close run.
	stop()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if sockSrv != nil {
		// Closing the listener unlinks the socket file (net.UnixListener's
		// default), so a stopped daemon leaves nothing at the path to dial.
		if err := sockSrv.Shutdown(shutdownCtx); err != nil {
			slog.Warn("seamlessd: peer_auth socket shutdown", "err", err)
		}
	}
	if err := srv.Shutdown(shutdownCtx); err != nil {
		garden.Wait()
		upd.Wait()
		backups.Wait()
		return fmt.Errorf("seamlessd.serve: shutdown: %w", err)
	}
	garden.Wait()
	upd.Wait()
	// Bounded: a backup stalled writing to a slow disk is abandoned here.
	backups.Wait()
	slog.Info("seamlessd stopped")
	if restartRequested.Load() {
		return errServeRestart
	}
	return nil
}

// applyServeEnv wires the two supervisor-facing serve flags before config load
// and returns a cleanup that closes the log file (always safe to call).
//
// --config becomes config.Load's documented $SEAMLESS_CONFIG override, moved onto
// the command line so a supervisor that cannot carry an env prefix -- notably a
// Windows Scheduled Task -- can still pin the config explicitly. Exporting it keeps
// config.Load's search order the single code path, the same shape as `seam hook
// --config`.
//
// --log-file gives the daemon a log the supervisor does not capture for it:
// launchd/systemd redirect stderr to ~/.seamless/seamlessd.log, a Scheduled Task
// does not, so the task passes --log-file to reach the same file every doc and the
// installer's health-check message point at. stderr stays wired, so an interactive
// `serve` still prints and a foreground run tees to the file.
//
// detached says serve gave back the console the task opened for it
// (detachTaskConsole): it has no stderr left to tee to, so the log file gets
// the logs alone, and stdout and stderr point at the file too (serveStdioTo),
// so a panic is in the log the task's serve writes.
func applyServeEnv(cfgPath, logFile string, detached bool) (func(), error) {
	noop := func() {}
	if cfgPath != "" {
		if err := os.Setenv("SEAMLESS_CONFIG", cfgPath); err != nil {
			return noop, fmt.Errorf("seamlessd.serve: set config path: %w", err)
		}
	}
	if logFile == "" {
		return noop, nil
	}
	f, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return noop, fmt.Errorf("seamlessd.serve: open log file: %w", err)
	}
	out := io.MultiWriter(os.Stderr, f)
	if detached {
		serveStdioTo(f)
		out = f
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelInfo})))
	return func() { _ = f.Close() }, nil
}

// serveStdioTo is redirectStdio, a seam a test swaps: pointing the test
// binary's own standard handles at a temp file would take its output along.
var serveStdioTo = redirectStdio

// routeRegistrar mounts its own routes on a mux (the hook handler, the
// console).
type routeRegistrar interface {
	Register(mux *http.ServeMux)
}

// daemonRoutes is every route runServe serves. It is split from runServe so a
// test can build the real route table: activity_test.go checks the activity
// tracker's exemptions (activityExempt) against these registrations, not
// against a copy of them that could drift.
type daemonRoutes struct {
	healthz, mcp, a2a, agentCard http.Handler
	hooks, console               routeRegistrar
	// ownerAPI is the phones feature's routes (internal/ownerapi), nil while
	// the feature is off: then nothing is registered under its prefix.
	ownerAPI routeRegistrar
}

// mux registers the routes on a new mux.
func (d daemonRoutes) mux() *http.ServeMux {
	mux := http.NewServeMux()
	// Redirect the bare root to the console; {$} matches only "/" so other
	// unmatched paths still return 404.
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/console/", http.StatusFound)
	})
	mux.Handle("/healthz", d.healthz)
	mux.Handle("/api/mcp", d.mcp)
	mux.Handle("/api/a2a", d.a2a)
	// The agent card is public discovery metadata (RFC 8615); the endpoint it
	// names is what demands the bearer key.
	mux.Handle("/.well-known/agent-card.json", d.agentCard)
	d.hooks.Register(mux)
	d.console.Register(mux)
	if d.ownerAPI != nil {
		d.ownerAPI.Register(mux)
	}
	return mux
}

// daemonHandler is what the daemon serves: the Host allowlist outermost, so a
// rebound request is refused before it can reach even an unauthenticated
// route (see netguard.go); inside it the activity tracker; inside that the
// routes. The tracker sits inside the guard so a request the guard refuses
// never counts: a page in the owner's browser knocking on the port under a
// rebound name is not someone using the daemon, and counting it would let any
// web page hold off an automatic update. Everything the guard lets through
// counts unless activityExempt says otherwise, a request the bearer check then
// refuses included; update.Decide allows for a client looping on a bad key.
func daemonHandler(bind string, allowedHosts []string, activity *activityTracker, routes http.Handler) http.Handler {
	return daemonHandlerPaired(bind, allowedHosts, nil, activity, routes)
}

// daemonHandlerPaired is daemonHandler whose Host allowlist also admits the
// hosts in paired, the IPv6 addresses serve listens on beside its bind, read
// at each request: pairWatch adds one while serve runs, before it serves
// there. They are facts about the listeners, as the bind host is. A nil paired
// admits nothing more. Paired addresses exist only beside a concrete IPv4
// bind, where hostGuard always guards, so admitting them here is the same as
// listing them in allowedHosts.
func daemonHandlerPaired(bind string, allowedHosts []string, paired *pairedHostSet, activity *activityTracker,
	routes http.Handler) http.Handler {
	inner := activity.wrap(routes)
	guarded := hostGuard(bind, allowedHosts, inner)
	if paired == nil {
		return guarded
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if paired.has(requestHost(r)) {
			inner.ServeHTTP(w, r)
			return
		}
		guarded.ServeHTTP(w, r)
	})
}

// newHTTPServer builds the daemon's HTTP server. Requests inherit ctx as their
// base context, so cancelling it (the shutdown signal) also cancels in-flight
// request contexts -- without this, the console's open SSE streams never end and
// every Shutdown stalls for its full deadline, then fails.
//
// The timeouts are chosen around the one long-lived response this server has,
// the console's SSE stream (audit L7):
//
//   - ReadHeaderTimeout / ReadTimeout bound the request side. ReadTimeout is
//     safe here only because it is *per request* and the SSE handler explicitly
//     clears its own read deadline (see console.sse); left in place it would
//     expire mid-stream, and Go's background read would then cancel the request
//     context and kill the feed.
//   - WriteTimeout stays omitted for the same reason -- it has no per-handler
//     escape hatch, so any value at all would cap how long a feed may stay open.
//   - IdleTimeout bounds keep-alive connections between requests, which is the
//     half ReadHeaderTimeout never covered: without it a client can hold open
//     connections (and their goroutines) indefinitely by simply saying nothing.
func newHTTPServer(ctx context.Context, bind string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              bind,
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MiB; Go's default, made explicit
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
}

// healthzHandler reports liveness plus a database ping, the build, this
// process's instance id, and -- when updates is set and its check found one --
// the newest release (healthzBody).
func healthzHandler(db *sql.DB, instance string, updates func() update.Status) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		status, code := "ok", http.StatusOK
		if err := db.PingContext(r.Context()); err != nil {
			status, code = "degraded", http.StatusServiceUnavailable
			slog.Warn("healthz: db ping failed", "err", err)
		}
		var st *update.Status
		if updates != nil {
			s := updates()
			st = &s
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if err := json.NewEncoder(w).Encode(healthzBody(status, instance, st)); err != nil {
			slog.Warn("healthz: encode response", "err", err)
		}
	}
}

// runDoctor runs self-checks. P0 fleshes this out step by step; later steps add
// config loading and database checks. See doctor.go.
func runDoctor(args []string) error {
	return doctor(args)
}

// autoApplyGuard is what automatic apply (gardener.auto_apply, off by
// default) asks before it applies a new proposal by itself: it leaves the
// proposal for the owner while write screening's lockdown is on, when
// screening, on now, would hold the text the apply lands, and for a project
// peer_auth locks (locked; nil locks none). With the screening feature off,
// neither screening question holds anything, as for an agent's apply.
func autoApplyGuard(screen *screening.Service, locked func(string) bool) gardener.AutoGuard {
	return gardener.AutoGuard{
		Lockdown: screen.LockdownOn,
		Holds: func(ctx context.Context, text string) bool {
			return screen.On(ctx) && screening.Judge(text, "", screen.Rules()).Held()
		},
		Locked: locked,
	}
}
