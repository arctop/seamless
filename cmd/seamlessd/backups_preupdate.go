package main

// `seamlessd backups pre-update`: the updater's pre-update backup (plan step
// 5, takeBackup in update_backup.go), taken on its own, for an install whose
// binaries are replaced by hand: a root-owned bin a system daemon cannot
// write, where the updater only notifies and so never takes it. The same file
// name, kind and place as the updater's (pre-update-v<version>-<UTC
// time>.tar.gz in <data_dir>/backups, the newest two kept), so Settings >
// Backups lists it as a backup before that version's update and `seamlessd
// restore` puts it back.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/arctop/seamless/internal/backup"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/update"
)

// backupsPreUpdateUsage is the subcommand's usage.
const backupsPreUpdateUsage = `seamlessd backups pre-update [--json]

Takes the backup the updater takes before it replaces this release:
pre-update-v<version>-<UTC time>.tar.gz in <data_dir>/backups, the newest
two kept. For an install whose binaries are replaced by hand: run it with the
release about to be replaced, while it still serves, and replace the binaries
only once it succeeds. Under peer_auth, run it as the daemon's account, never
as root.`

// preUpdateDeps is what the subcommand reads from the world.
type preUpdateDeps struct {
	out       io.Writer
	euid      int
	inspect   func(string) (fileFacts, error)
	exe       func() (string, error)
	now       func() time.Time
	freeBytes func(string) (uint64, error)
	// version is this build's stamped version (main.version), build its
	// version+commit (buildVersion), recorded in the archive's manifest.
	version, build string
}

func realPreUpdateDeps() preUpdateDeps {
	return preUpdateDeps{
		out: os.Stdout, euid: os.Geteuid(), inspect: inspectPath, exe: os.Executable,
		now: time.Now, freeBytes: freeBytes, version: version, build: buildVersion(),
	}
}

// preUpdateResult is the --json answer.
type preUpdateResult struct {
	Path    string `json:"path"`
	Bytes   int64  `json:"bytes"`
	Schema  int    `json:"schema"`
	Version string `json:"version"`
	// Pruned is false when an older backup could not be removed; the new one
	// is in place all the same.
	Pruned bool `json:"pruned"`
}

// runBackupsPreUpdate is `seamlessd backups pre-update [--json]`.
func runBackupsPreUpdate(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return backupsPreUpdate(ctx, args, realPreUpdateDeps())
}

func backupsPreUpdate(ctx context.Context, args []string, d preUpdateDeps) error {
	flags := flag.NewFlagSet("backups pre-update", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "print the result as JSON")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, werr := fmt.Fprintln(d.out, backupsPreUpdateUsage)
			return werr
		}
		return fmt.Errorf("seamlessd.backups: %w\n\n%s", err, backupsPreUpdateUsage)
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("seamlessd.backups: unexpected argument %q\n\n%s", flags.Arg(0), backupsPreUpdateUsage)
	}
	// The file is named for the release it saves, and only a release has a
	// number to name it by.
	from, ok := update.Parse(d.version)
	if !ok {
		return fmt.Errorf("seamlessd.backups: this seamlessd is a development build (%s), and a pre-update backup is named for the release it saves: use seamlessd export", d.build)
	}

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("seamlessd.backups: %w", err)
	}
	if cfg.IsClient() {
		return errors.New("seamlessd.backups: role: client keeps no data here; take the backup on the server")
	}
	if cfg.PeerAuth.Enabled {
		// A file root wrote into the data dir is one the daemon can neither
		// prune nor read back for a restore.
		if err := daemonAccountCheck(cfg, d.euid, d.inspect, "backups pre-update"); err != nil {
			return fmt.Errorf("seamlessd.backups: %w", err)
		}
	}
	if held, herr := updaterLockHeld(cfg.DataDir); herr == nil && held {
		return errors.New("seamlessd.backups: an update is running, and it takes its own backup; try again once it has finished")
	}
	if backup.RestorePending(cfg.DataDir) {
		return fmt.Errorf("seamlessd.backups: a restore is waiting to finish (%s): restart Seamless to finish it, or cancel it in the console's Settings > Backups, then back up",
			backup.PendingPath(cfg.DataDir))
	}
	if _, err := os.Stat(cfg.DBPath()); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("seamlessd.backups: no database at %s: the daemon creates it when it first starts, so there is nothing to back up yet", cfg.DBPath())
	}

	exe, err := d.exe()
	if err != nil {
		return fmt.Errorf("seamlessd.backups: find this seamlessd: %w", err)
	}
	id, err := core.NewID()
	if err != nil {
		return fmt.Errorf("seamlessd.backups: %w", err)
	}
	res, err := takeBackup(ctx, backupRequest{
		dataDir: cfg.DataDir, from: from, attemptID: id, at: d.now(),
		exe: exe, version: d.build, freeBytes: d.freeBytes,
	})
	pruned := true
	if errors.Is(err, errBackupPrune) {
		pruned = false
	} else if err != nil {
		return fmt.Errorf("seamlessd.backups: %w", err)
	}
	fi, serr := os.Stat(res.path)
	if serr != nil {
		return fmt.Errorf("seamlessd.backups: %w", serr)
	}

	if *asJSON {
		enc := json.NewEncoder(d.out)
		enc.SetIndent("", "  ")
		return enc.Encode(preUpdateResult{Path: res.path, Bytes: fi.Size(), Schema: res.schema, Version: from.String(), Pruned: pruned})
	}
	if _, werr := fmt.Fprintf(d.out, "backed up v%s: %s (%s, schema v%d)\n", from, res.path, sizeWord(fi.Size()), res.schema); werr != nil {
		return werr
	}
	if !pruned {
		_, werr := fmt.Fprintf(d.out, "an older pre-update backup could not be removed (%v); the next backup tries again\n", err)
		return werr
	}
	return nil
}
