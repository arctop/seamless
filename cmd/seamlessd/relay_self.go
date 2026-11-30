package main

// Who may replace the relay's seamlessd, as the relay's self-update
// (relay_self_serve.go), seamlessd relay upgrade and doctor all judge it. The
// root step leaves root's copy of seamlessd (relay.DefaultBinary) and its
// directory root's: the relay only reports its build, and the owner updates
// root's copy with `seamlessd relay upgrade` (decision D-2). The owner may
// instead hand both to the relay's account (clientRelaySelfUpdateCommand), as
// an administrator: whoever owns the bin directory decides, as for a peer_auth
// daemon (update.KindSystem), and the relay then follows the server's release
// by itself. A relay never changes an owner itself.
//
// Whatever the relay's account can write, root and the owner never run: root
// only copies the owner's own seamlessd over it, and the owner's processes
// read the file (its SHA-256, its build info) and run it only while it is
// root's alone (relayRootCopyVersion).

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"strings"

	"github.com/arctop/seamless/internal/relay"
	"github.com/arctop/seamless/internal/shellcmd"
	"github.com/arctop/seamless/internal/update"
)

// relayBinOwners is who owns the relay's bin directory and the seamlessd in
// it, read without following a final symlink.
type relayBinOwners struct {
	dir, binary   string
	dirOf, binOf  relay.FileFacts
	binaryMissing bool
}

// readRelayBinOwners reads the owners of binary and of its directory. A
// binary that is not there is binaryMissing, not an error.
func readRelayBinOwners(inspect func(string) (relay.FileFacts, error), binary string) (relayBinOwners, error) {
	o := relayBinOwners{dir: filepath.Dir(binary), binary: binary}
	var err error
	if o.dirOf, err = inspect(o.dir); err != nil {
		return o, err
	}
	o.binOf, err = inspect(binary)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		o.binaryMissing = true
	case err != nil:
		return o, err
	}
	return o, nil
}

// selfUpdating reports whether the account uid (never root) has been handed
// the relay's binary: it owns the bin directory, which it may write, and the
// regular file in it. Only then does the relay update itself.
func (o relayBinOwners) selfUpdating(uid uint32) bool {
	return uid != 0 && o.dirOf.IsDir && !o.dirOf.Symlink && o.dirOf.UID == uid && o.dirOf.Mode.Perm()&0o200 != 0 &&
		!o.binaryMissing && !o.binOf.Symlink && o.binOf.Mode.IsRegular() && o.binOf.UID == uid
}

// handedTo reports whether the account uid (never root) owns the bin
// directory or the binary: the opt-in, whole or in half.
func (o relayBinOwners) handedTo(uid uint32) bool {
	return uid != 0 && (o.dirOf.UID == uid || (!o.binaryMissing && o.binOf.UID == uid))
}

// clientRelaySelfUpdateCommand is the opt-in, for root to run: the relay's
// account gets its bin directory and the seamlessd in it, then the relay
// restarts, since it reads who owns them as it starts. chown -R walks no
// symlink (-P, the default), and everything in the directory is root's
// before it runs.
func clientRelaySelfUpdateCommand(goos string) string {
	t := shellcmd.ToolsFor(goos)
	return rootstepChain([]string{t.AsRoot(t.Chown, "-R", clientRelayAccount, clientRelayBinDir), relayRestartCommand(goos)})
}

// clientRelaySelfFiles are what the relay's self-update leaves in its bin
// directory beside seamlessd, as root's commands name them: its record, its
// lock, and the kept and staged binaries of a swap.
func clientRelaySelfFiles(dir string) []string {
	return []string{path.Join(dir, update.RelaySelfRollbackName), path.Join(dir, update.RelaySelfStagedName),
		path.Join(dir, update.RelaySelfRecordName), path.Join(dir, update.RelaySelfLockName)}
}

// relayRootsAloneProblem says why file is not root's alone --
// a regular file root owns, writable by no one else, under directories that
// are all the same -- or "" when it is. Only then may another account run it:
// nothing but root could have put it there.
func relayRootsAloneProblem(inspect func(string) (relay.FileFacts, error), file string) string {
	if !filepath.IsAbs(file) {
		return fmt.Sprintf("%s is not an absolute path", file)
	}
	f, err := inspect(file)
	switch {
	case err != nil:
		return err.Error()
	case f.Symlink || !f.Mode.IsRegular():
		return fmt.Sprintf("%s is not a regular file", file)
	case f.UID != 0:
		return fmt.Sprintf("%s is owned by uid %d, not root", file, f.UID)
	case f.Mode.Perm()&0o022 != 0:
		return fmt.Sprintf("%s is mode %04o, writable by other accounts", file, f.Mode.Perm())
	}
	for dir := filepath.Dir(file); ; dir = filepath.Dir(dir) {
		d, err := inspect(dir)
		switch {
		case err != nil:
			return err.Error()
		case d.Symlink || !d.IsDir:
			return fmt.Sprintf("%s is not a directory", dir)
		case d.UID != 0:
			return fmt.Sprintf("the directory %s above %s is owned by uid %d, not root", dir, file, d.UID)
		case d.Mode.Perm()&0o022 != 0:
			return fmt.Sprintf("the directory %s above %s is mode %04o, writable by other accounts", dir, file, d.Mode.Perm())
		}
		if next := filepath.Dir(dir); next == dir {
			return ""
		}
	}
}

// relayRootCopyVersion is the release root's copy of seamlessd at binary
// reports, read by running it as this account (seamlessdVersion) -- and only
// while it is root's alone (relayRootsAloneProblem). A copy the relay's
// account may replace (its self-update's) is never run: its release is not
// this account's to ask, and the relay follows the server by itself.
func relayRootCopyVersion(ctx context.Context, binary string) (update.Version, error) {
	return relayRootCopyVersionWith(ctx, relay.HostEnv().Inspect, seamlessdVersion, binary)
}

// relayRootCopyVersionWith is relayRootCopyVersion with its reads and its run
// injected.
func relayRootCopyVersionWith(ctx context.Context, inspect func(string) (relay.FileFacts, error),
	run func(context.Context, string) (update.Version, error), binary string) (update.Version, error) {
	if p := relayRootsAloneProblem(inspect, binary); p != "" {
		return update.Version{}, fmt.Errorf("root's copy of seamlessd is not run as this account: %s", p)
	}
	return run(ctx, binary)
}

// relaySelfRecordWords sums the relay's last self-update record up for
// doctor, and says whether it calls for the owner: a failure. A swap waiting
// for its confirmation does not: the new relay confirms it, or puts the old
// binary back, within minutes of its start, and a relay that is not running
// is relay.socket's warning.
func relaySelfRecordWords(rec update.RelaySelfRecord) (string, bool) {
	switch {
	case rec.StartedAt.IsZero():
		return "it has not updated itself yet", false
	case rec.Pending():
		return fmt.Sprintf("v%s, put in place at %s, has yet to reach the server (v%s is kept beside it until it does)",
			rec.To, rec.SwappedAt.UTC().Format("2006-01-02 15:04 MST"), rec.From), false
	case !rec.Finished():
		return fmt.Sprintf("it is updating itself from v%s to v%s", rec.From, rec.To), false
	case rec.OK:
		return fmt.Sprintf("it updated itself from v%s to v%s at %s", rec.From, rec.To, rec.FinishedAt.UTC().Format("2006-01-02 15:04 MST")), false
	}
	words := fmt.Sprintf("its update to v%s failed (%d in a row", rec.To, rec.Failures)
	if rec.RolledBack {
		words += ", and v" + rec.From.String() + " was put back"
	}
	words += "): " + strings.TrimSpace(rec.Error)
	if !rec.NextTry.IsZero() {
		words += "; it tries again after " + rec.NextTry.UTC().Format("2006-01-02 15:04 MST")
	}
	return words, true
}
