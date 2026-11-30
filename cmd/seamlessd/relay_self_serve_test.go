//go:build darwin || linux

package main

// The relay's self-update in the updater's test world: real tar.gz archives
// on its release server, signed by its virtual Sigstore, swapped into a real
// bin directory the test's account owns -- the relay's account here, as
// after the owner's chown -R -- and the new binary "run" by reading the
// release it names. Nothing here dials a real server or runs a binary.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/relay"
	"github.com/arctop/seamless/internal/sshsig"
	"github.com/arctop/seamless/internal/sshsig/sshsigtest"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/update"
)

// relaySelfLogs is a logger's output, safe to read while the relay writes it.
type relaySelfLogs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *relaySelfLogs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *relaySelfLogs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// relaySelfRig is a relay's bin directory holding seamlessd of release from,
// the release server publishing the releases a test asks for, and the
// self-update's world wired to both.
type relaySelfRig struct {
	t       *testing.T
	w       *world
	dir     string
	bin     string
	env     relaySelfEnv
	logs    *relaySelfLogs
	logger  *slog.Logger
	signers []sshsig.Signer
	smoked  []string
}

func relaySelfNewRig(t *testing.T, from string) *relaySelfRig {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("the relay never updates itself as root, and the test's account plays the relay's")
	}
	w := newWorld(t, "darwin", "arm64", from)
	base, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	r := &relaySelfRig{t: t, w: w, dir: filepath.Join(base, "bin"), logs: &relaySelfLogs{}}
	r.bin = filepath.Join(r.dir, "seamlessd")
	require.NoError(t, os.Mkdir(r.dir, 0o755))
	require.NoError(t, os.WriteFile(r.bin, []byte("seamlessd "+from+"\n"), 0o755))
	r.logger = slog.New(slog.NewTextHandler(r.logs, nil))
	r.env = relaySelfEnv{
		euid: os.Geteuid(), version: from, distribution: update.DistributionRelease, goos: w.goos, goarch: w.goarch,
		exe: func() (string, error) { return r.bin, nil }, binary: r.bin, inspect: relay.HostEnv().Inspect,
		pin:      filepath.Join(base, "etc", "release_signers"),
		signers:  func(string) ([]sshsig.Signer, error) { return r.signers, nil },
		releases: w.deps(nil).releases, verify: w.verify,
		smoke: func(_ context.Context, path string) (update.Version, error) {
			r.smoked = append(r.smoked, path)
			raw, err := os.ReadFile(path)
			if err != nil {
				return update.Version{}, err
			}
			return parseSeamlessdVersion(string(raw))
		},
		now: time.Now, firstCheck: 5 * time.Millisecond, interval: time.Hour, confirmWindow: 300 * time.Millisecond,
		confirmPoll: 5 * time.Millisecond, lockWait: 50 * time.Millisecond, maxBoots: update.RelaySelfMaxBoots,
	}
	return r
}

// publish puts release v on the server with an archive holding its
// seamlessd and seam.
func (r *relaySelfRig) publish(v string) {
	r.w.publish(v, releaseOpts{archive: releaseArchive(r.t, v)})
}

// as is the rig's world for a relay running release v.
func (r *relaySelfRig) as(v string) relaySelfEnv {
	e := r.env
	e.version = v
	return e
}

// start is startRelaySelf for a relay of release v, closed with the test.
func (r *relaySelfRig) start(v string) (*relaySelf, error) {
	r.t.Helper()
	s, err := startRelaySelf(context.Background(), r.as(v), r.logger)
	if s != nil {
		r.t.Cleanup(s.close)
	}
	return s, err
}

// record is the record on disk.
func (r *relaySelfRig) record() update.RelaySelfRecord {
	r.t.Helper()
	rec, err := update.ReadRelaySelfRecord(r.dir)
	require.NoError(r.t, err)
	return rec
}

// requireBinary checks the bin dir's seamlessd is release v, 0755, and that
// nothing but names lies beside it.
func (r *relaySelfRig) requireBinary(v string, beside ...string) {
	r.t.Helper()
	raw, err := os.ReadFile(r.bin)
	require.NoError(r.t, err)
	require.Equal(r.t, "seamlessd "+v+"\n", string(raw))
	info, err := os.Stat(r.bin)
	require.NoError(r.t, err)
	require.Equal(r.t, os.FileMode(0o755), info.Mode().Perm())
	entries, err := os.ReadDir(r.dir)
	require.NoError(r.t, err)
	var names []string
	for _, e := range entries {
		if e.Name() != "seamlessd" {
			names = append(names, e.Name())
		}
	}
	require.ElementsMatch(r.t, beside, names, "nothing else beside the binary: no seam, nothing staged")
}

// relaySelfAnswers is a server whose /healthz says it runs release v.
func relaySelfAnswers(t *testing.T, v string) relaySelfServer {
	return func(context.Context) (int, update.Version, error) {
		return http.StatusOK, mustVersion(t, v), nil
	}
}

// relaySelfDown is a server that does not answer.
func relaySelfDown(context.Context) (int, update.Version, error) {
	return 0, update.Version{}, errors.New("example: connection refused")
}

var relaySelfKept = []string{update.RelaySelfRollbackName, update.RelaySelfRecordName, update.RelaySelfLockName}
var relaySelfDone = []string{update.RelaySelfRecordName, update.RelaySelfLockName}

// The whole update: the relay asks, the server runs a newer release, the
// relay verifies it, runs the new seamlessd as itself, keeps its own as the
// rollback, puts the new one in place (seamlessd alone: no seam), and says
// so; the new relay starts, finds the swap pending, reaches the server and
// drops the kept binary.
func TestRelaySelf_SwapsInTheServersReleaseAndTheNewRelayConfirms(t *testing.T) {
	r := relaySelfNewRig(t, "0.7.2")
	r.publish("0.7.3")
	s, err := r.start("0.7.2")
	require.NoError(t, err)
	require.NotNil(t, s)
	require.True(t, s.check(context.Background(), relaySelfAnswers(t, "0.7.3")))
	r.requireBinary("0.7.3", relaySelfKept...)
	kept, err := os.ReadFile(rollbackName(r.dir, relaySelfName))
	require.NoError(t, err)
	require.Equal(t, "seamlessd 0.7.2\n", string(kept))
	require.Equal(t, []string{stagedName(r.dir, relaySelfName)}, r.smoked, "the staged binary was run before it went into place")
	rec := r.record()
	require.True(t, rec.Pending(), "%+v", rec)
	require.Equal(t, mustVersion(t, "0.7.2"), rec.From)
	require.Equal(t, mustVersion(t, "0.7.3"), rec.To)
	require.Contains(t, r.logs.String(), "checksums.txt signed by the release workflow on v0.7.3")
	s.close()

	// The service starts the binary on disk: v0.7.3.
	n, err := r.start("0.7.3")
	require.NoError(t, err)
	require.NotNil(t, n)
	require.Equal(t, 1, r.record().Boots)
	require.NoError(t, n.confirm(context.Background(), relaySelfAnswers(t, "0.7.3")))
	r.requireBinary("0.7.3", relaySelfDone...)
	rec = r.record()
	require.True(t, rec.OK, "%+v", rec)
	require.Equal(t, update.StageDone, rec.Stage)
	require.Zero(t, rec.Failures)
	require.False(t, rec.Pending())
}

// A new relay that cannot reach the server within the window puts the old
// binary back and says why; the old relay then waits out the backoff for
// that release, and tries a newer one at once.
func TestRelaySelf_ANewReleaseThatNeverReachesTheServerIsPutBack(t *testing.T) {
	r := relaySelfNewRig(t, "0.7.2")
	r.publish("0.7.3")
	s, err := r.start("0.7.2")
	require.NoError(t, err)
	require.True(t, s.check(context.Background(), relaySelfAnswers(t, "0.7.3")))
	s.close()

	n, err := r.start("0.7.3")
	require.NoError(t, err)
	err = n.confirm(context.Background(), relaySelfDown)
	require.ErrorIs(t, err, errRelayPutBack)
	require.ErrorContains(t, err, "v0.7.3 did not reach the server within 300ms: example: connection refused")
	r.requireBinary("0.7.2", relaySelfDone...)
	rec := r.record()
	require.True(t, rec.RolledBack)
	require.Equal(t, update.StageRollback, rec.Stage)
	require.Equal(t, 1, rec.Failures)
	require.WithinDuration(t, time.Now().Add(update.ClientBackoff(1)), rec.NextTry, time.Minute)
	n.close()

	// The old release again: v0.7.3 waits out its backoff, v0.7.4 does not.
	old, err := r.start("0.7.2")
	require.NoError(t, err)
	require.False(t, old.check(context.Background(), relaySelfAnswers(t, "0.7.3")))
	require.Contains(t, r.logs.String(), "the update to v0.7.3 failed 1 in a row")
	r.publish("0.7.4")
	require.True(t, old.check(context.Background(), relaySelfAnswers(t, "0.7.4")))
	r.requireBinary("0.7.4", relaySelfKept...)
	require.Equal(t, 1, r.record().Failures, "the failures before it are carried")
}

// A new binary that crashes before it confirms is started again by its
// service; the start after RelaySelfMaxBoots puts the old one back at once.
func TestRelaySelf_ANewReleaseThatKeepsCrashingIsPutBack(t *testing.T) {
	r := relaySelfNewRig(t, "0.7.2")
	r.publish("0.7.3")
	s, err := r.start("0.7.2")
	require.NoError(t, err)
	require.True(t, s.check(context.Background(), relaySelfAnswers(t, "0.7.3")))
	s.close()
	for i := 1; i <= update.RelaySelfMaxBoots; i++ {
		n, err := r.start("0.7.3")
		require.NoError(t, err)
		require.Equal(t, i, r.record().Boots)
		n.close() // a crash: nothing confirmed, nothing put back
	}
	n, err := r.start("0.7.3")
	require.Nil(t, n)
	require.ErrorIs(t, err, errRelayPutBack)
	require.ErrorContains(t, err, "v0.7.3 started 4 times without reaching the server")
	r.requireBinary("0.7.2", relaySelfDone...)
	require.True(t, r.record().RolledBack)
}

// The relay updates itself only as a release build, never as root, only from
// the layout's binary, only with both the binary and its directory its own,
// and only ever forward.
func TestRelaySelf_OnlyAReleaseHandedItsBinaryMovesForward(t *testing.T) {
	r := relaySelfNewRig(t, "0.7.2")
	r.publish("0.7.3")

	source := r.as("0.7.2")
	source.distribution = update.DistributionSource
	s, err := startRelaySelf(context.Background(), source, r.logger)
	require.NoError(t, err)
	require.Nil(t, s, "a source build never updates itself")

	// Nor root, even over a layout root owns: root never runs or swaps a
	// binary it fetched.
	root := r.as("0.7.2")
	root.euid = 0
	root.inspect = func(path string) (relay.FileFacts, error) {
		f, err := relay.HostEnv().Inspect(path)
		f.UID = 0
		return f, err
	}
	s, err = startRelaySelf(context.Background(), root, r.logger)
	require.NoError(t, err)
	require.Nil(t, s, "nor does root")

	other := r.as("0.7.2")
	elsewhere := filepath.Join(t.TempDir(), "seamlessd")
	require.NoError(t, os.WriteFile(elsewhere, []byte("seamlessd 0.7.2\n"), 0o755))
	other.exe = func() (string, error) { return elsewhere, nil }
	s, err = startRelaySelf(context.Background(), other, r.logger)
	require.NoError(t, err)
	require.Nil(t, s, "nor a relay run from another binary than its service's")

	for name, rootsOwn := range map[string][]string{
		"root's copy, as the root step leaves it": {r.dir, r.bin},
		"its directory alone handed over":         {r.bin},
		"the binary alone handed over":            {r.dir},
	} {
		e := r.as("0.7.2")
		e.inspect = func(path string) (relay.FileFacts, error) {
			f, err := relay.HostEnv().Inspect(path)
			for _, p := range rootsOwn {
				if path == p {
					f.UID = 0
				}
			}
			return f, err
		}
		s, err = startRelaySelf(context.Background(), e, r.logger)
		require.NoError(t, err, name)
		require.Nil(t, s, name)
	}
	require.Contains(t, r.logs.String(), "the relay reports its build and the owner updates it (seamlessd relay upgrade)")

	s, err = r.start("0.7.2")
	require.NoError(t, err)
	require.NotNil(t, s)
	for _, server := range []string{"0.7.2", "0.7.1"} {
		require.False(t, s.check(context.Background(), relaySelfAnswers(t, server)), server)
	}
	require.False(t, s.check(context.Background(), relaySelfDown))
	require.False(t, s.check(context.Background(), func(context.Context) (int, update.Version, error) {
		return http.StatusOK, update.Version{}, errors.New("the server is not a release build")
	}))
	r.requireBinary("0.7.2", update.RelaySelfLockName)
	require.Zero(t, r.record(), "nothing was attempted")
	require.Empty(t, r.smoked)

	// Handed back to root while it serves: the next look does nothing.
	s.e.inspect = func(path string) (relay.FileFacts, error) {
		f, err := relay.HostEnv().Inspect(path)
		if path == r.dir {
			f.UID = 0
		}
		return f, err
	}
	require.False(t, s.check(context.Background(), relaySelfAnswers(t, "0.7.3")))
	r.requireBinary("0.7.2", update.RelaySelfLockName)
}

// A release the relay cannot verify is never staged, run or swapped, and the
// record says why, with its next try.
func TestRelaySelf_RefusesAReleaseItCannotVerify(t *testing.T) {
	for _, tt := range []struct {
		name    string
		publish func(t *testing.T, w *world)
		stage   update.Stage
		errText string
	}{
		{"an archive that does not match checksums.txt", func(t *testing.T, w *world) {
			w.publish("0.7.3", releaseOpts{archive: releaseArchive(t, "0.7.3")})
			w.mu.Lock()
			w.assets["v0.7.3"][platformArchive(mustVersion(t, "0.7.3"), w.goos, w.goarch)] = releaseArchive(t, "6.6.6")
			w.mu.Unlock()
		}, update.StageVerify, "does not match its checksum"},
		{"checksums.txt signed for another tag", func(t *testing.T, w *world) {
			w.publish("0.7.3", releaseOpts{archive: releaseArchive(t, "0.7.3"), checksumsSigner: signedFor("0.7.1")})
		}, update.StageVerify, "checksums.txt of v0.7.3"},
		{"no checksums bundle", func(t *testing.T, w *world) {
			w.publish("0.7.3", releaseOpts{archive: releaseArchive(t, "0.7.3"), noChecksumsSign: true})
		}, update.StageVerify, "has no checksums.txt.sigstore.json"},
		{"an archive without seam", func(t *testing.T, w *world) {
			w.publish("0.7.3", releaseOpts{archive: tarGz(t, map[string]string{"seamlessd": "seamlessd 0.7.3\n"})})
		}, update.StageVerify, "no seam"},
		{"a seamlessd that is a symlink", func(t *testing.T, w *world) {
			w.publish("0.7.3", releaseOpts{archive: tarGz(t, map[string]string{"seamlessd": "", "seam": "seam 0.7.3\n"}, "seamlessd")})
		}, update.StageVerify, "seamlessd is not a regular file"},
		{"a release still uploading", func(t *testing.T, w *world) {
			w.publish("0.7.3", releaseOpts{archive: releaseArchive(t, "0.7.3")})
			w.setAssetState("0.7.3", platformArchive(mustVersion(t, "0.7.3"), w.goos, w.goarch), "open")
		}, update.StageFetch, "still uploading"},
		{"a release pulled as a prerelease", func(t *testing.T, w *world) {
			w.publish("0.7.3", releaseOpts{archive: releaseArchive(t, "0.7.3"), prerelease: true})
		}, update.StageVerify, "marked a draft or prerelease"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := relaySelfNewRig(t, "0.7.2")
			tt.publish(t, r.w)
			s, err := r.start("0.7.2")
			require.NoError(t, err)
			require.False(t, s.check(context.Background(), relaySelfAnswers(t, "0.7.3")))
			r.requireBinary("0.7.2", update.RelaySelfRecordName, update.RelaySelfLockName)
			require.Empty(t, r.smoked, "nothing unverified runs")
			rec := r.record()
			require.True(t, rec.Finished())
			require.False(t, rec.OK)
			require.Equal(t, tt.stage, rec.Stage, rec.Error)
			require.Contains(t, rec.Error, tt.errText)
			require.Equal(t, 1, rec.Failures)
			require.False(t, rec.NextTry.IsZero())
		})
	}
}

// A new seamlessd that does not run here, or runs as another release, stays
// out of place.
func TestRelaySelf_ANewBinaryThatDoesNotRunHereIsNotSwapped(t *testing.T) {
	for name, smoke := range map[string]func(context.Context, string) (update.Version, error){
		"it fails": func(context.Context, string) (update.Version, error) {
			return update.Version{}, errors.New("exec format error")
		},
		"it names another": func(context.Context, string) (update.Version, error) { return mustVersion(t, "0.7.1"), nil },
		"it names no release": func(context.Context, string) (update.Version, error) {
			return parseSeamlessdVersion("seamlessd 0.0.0-dev (x)")
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := relaySelfNewRig(t, "0.7.2")
			r.publish("0.7.3")
			r.env.smoke = smoke
			s, err := r.start("0.7.2")
			require.NoError(t, err)
			require.False(t, s.check(context.Background(), relaySelfAnswers(t, "0.7.3")))
			r.requireBinary("0.7.2", update.RelaySelfRecordName, update.RelaySelfLockName)
			rec := r.record()
			require.Equal(t, update.StageInstall, rec.Stage)
			require.Contains(t, rec.Error, "v0.7.3's seamlessd does not run here as v0.7.3")
		})
	}
}

// With root's release_signers pin beside the layout, a release must carry the
// owner's signature by a key it lists; a pin that cannot be read refuses
// everything.
func TestRelaySelf_HoldsTheReleaseToRootsPin(t *testing.T) {
	r := relaySelfNewRig(t, "0.7.2")
	owner, err := sshsigtest.NewKey("sk-ssh-ed25519@openssh.com")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(r.env.pin), 0o755))
	require.NoError(t, os.WriteFile(r.env.pin, []byte(owner.SignersLine("owner", "seamless-release")+"\n"), 0o644))
	signers, err := loadReleaseSigners(r.env.pin, false, signersFS{euid: os.Geteuid(), open: func(p string) (io.ReadCloser, error) { return os.Open(p) }})
	require.NoError(t, err)
	r.signers = signers

	r.publish("0.7.3") // no owner's signature
	s, err := r.start("0.7.2")
	require.NoError(t, err)
	require.False(t, s.check(context.Background(), relaySelfAnswers(t, "0.7.3")))
	rec := r.record()
	require.Equal(t, update.StageVerify, rec.Stage)
	require.Contains(t, rec.Error, "has no "+update.OwnerSignatureAsset)
	r.requireBinary("0.7.2", update.RelaySelfRecordName, update.RelaySelfLockName)

	// Signed, but by a key the pin does not list; then over other bytes.
	stranger, err := sshsigtest.NewKey("sk-ssh-ed25519@openssh.com")
	require.NoError(t, err)
	r.w.publish("0.7.4", releaseOpts{archive: releaseArchive(t, "0.7.4"), ownerKey: stranger})
	require.False(t, s.check(context.Background(), relaySelfAnswers(t, "0.7.4")))
	rec = r.record()
	require.Equal(t, update.StageVerify, rec.Stage)
	require.Contains(t, rec.Error, update.OwnerSignatureAsset+" of v0.7.4, against update.release_signers ("+r.env.pin+")")
	r.w.publish("0.7.5", releaseOpts{archive: releaseArchive(t, "0.7.5"), ownerKey: owner, ownerSigns: []byte("other bytes")})
	require.False(t, s.check(context.Background(), relaySelfAnswers(t, "0.7.5")))
	require.Equal(t, update.StageVerify, r.record().Stage)
	require.Empty(t, r.smoked, "nothing the pin refuses runs")
	r.requireBinary("0.7.2", update.RelaySelfRecordName, update.RelaySelfLockName)

	r.w.publish("0.7.6", releaseOpts{archive: releaseArchive(t, "0.7.6"), ownerKey: owner})
	require.True(t, s.check(context.Background(), relaySelfAnswers(t, "0.7.6")))
	r.requireBinary("0.7.6", relaySelfKept...)
	require.Contains(t, r.logs.String(), "signature verified")

	// A pin there that cannot be used holds everything back.
	r2 := relaySelfNewRig(t, "0.7.2")
	r2.publish("0.7.3")
	require.NoError(t, os.MkdirAll(filepath.Dir(r2.env.pin), 0o755))
	require.NoError(t, os.WriteFile(r2.env.pin, []byte("garbage\n"), 0o644))
	r2.env.signers = func(path string) ([]sshsig.Signer, error) {
		return nil, fmt.Errorf("%w: %s is owned by uid 480", errReleaseSigners, path)
	}
	s2, err := r2.start("0.7.2")
	require.NoError(t, err)
	require.False(t, s2.check(context.Background(), relaySelfAnswers(t, "0.7.3")))
	rec = r2.record()
	require.Equal(t, update.StageGates, rec.Stage)
	require.Contains(t, rec.Error, "is owned by uid 480")
	r2.requireBinary("0.7.2", update.RelaySelfRecordName, update.RelaySelfLockName)
}

// What a relay that stopped part way left is settled at the next start: an
// attempt that died before it swapped is a failure, a swap that did not hold
// (the old release runs) is one too, and a kept or staged binary nothing
// needs is removed.
func TestRelaySelf_SettlesWhatTheLastRelayLeft(t *testing.T) {
	r := relaySelfNewRig(t, "0.7.2")
	now := time.Now().UTC()
	write := func(rec update.RelaySelfRecord) {
		require.NoError(t, update.WriteRelaySelfRecord(r.dir, rec))
		require.NoError(t, os.WriteFile(rollbackName(r.dir, relaySelfName), []byte("seamlessd 0.7.2\n"), 0o755))
		require.NoError(t, os.WriteFile(stagedName(r.dir, relaySelfName), []byte("half a binary"), 0o755))
	}

	write(update.RelaySelfRecord{From: mustVersion(t, "0.7.2"), To: mustVersion(t, "0.7.3"), StartedAt: now, Stage: update.StageFetch})
	s, err := r.start("0.7.2")
	require.NoError(t, err)
	rec := r.record()
	require.True(t, rec.Finished())
	require.Equal(t, update.StageFetch, rec.Stage)
	require.Contains(t, rec.Error, "the relay stopped before the attempt finished")
	require.Equal(t, 1, rec.Failures)
	r.requireBinary("0.7.2", update.RelaySelfRecordName, update.RelaySelfLockName)
	s.close()

	write(update.RelaySelfRecord{From: mustVersion(t, "0.7.2"), To: mustVersion(t, "0.7.3"), StartedAt: now, SwappedAt: now})
	s, err = r.start("0.7.2")
	require.NoError(t, err)
	rec = r.record()
	require.Equal(t, update.StageConfirm, rec.Stage)
	require.Contains(t, rec.Error, "the relay runs v0.7.2, not v0.7.3: the swap did not hold")
	r.requireBinary("0.7.2", update.RelaySelfRecordName, update.RelaySelfLockName)
	s.close()

	// A finished record with a kept binary beside it: the kept one goes.
	require.NoError(t, os.WriteFile(rollbackName(r.dir, relaySelfName), []byte("seamlessd 0.7.1\n"), 0o755))
	_, err = r.start("0.7.2")
	require.NoError(t, err)
	r.requireBinary("0.7.2", update.RelaySelfRecordName, update.RelaySelfLockName)
}

// One relay at a time updates a binary: another that finds the lock held
// leaves it alone.
func TestRelaySelf_ARelayThatFindsTheLockHeldLeavesTheBinaryAlone(t *testing.T) {
	r := relaySelfNewRig(t, "0.7.2")
	held, err := tryLockFile(filepath.Join(r.dir, update.RelaySelfLockName))
	require.NoError(t, err)
	defer func() { _ = held.Close() }()
	s, err := r.start("0.7.2")
	require.NoError(t, err)
	require.Nil(t, s)
	require.Contains(t, r.logs.String(), "another relay holds the self-update of this binary")
}

// The run loop: a pending swap confirmed first, then the server asked after
// firstCheck; a swap ends the serving with errRelaySwapped, a put-back with
// errRelayPutBack.
func TestRelaySelf_RunEndsTheServingWithWhatHappened(t *testing.T) {
	r := relaySelfNewRig(t, "0.7.2")
	r.publish("0.7.3")
	s, err := r.start("0.7.2")
	require.NoError(t, err)
	require.ErrorIs(t, relaySelfRunCause(t, s, relaySelfAnswers(t, "0.7.3")), errRelaySwapped)
	s.close()

	n, err := r.start("0.7.3")
	require.NoError(t, err)
	require.ErrorIs(t, relaySelfRunCause(t, n, relaySelfDown), errRelayPutBack)
	r.requireBinary("0.7.2", relaySelfDone...)

	// A stop while it confirms leaves the swap pending, for the next start.
	r.publish("0.7.4")
	n.close()
	old, err := r.start("0.7.2")
	require.NoError(t, err)
	require.True(t, old.check(context.Background(), relaySelfAnswers(t, "0.7.4")))
	old.close()
	n, err = r.start("0.7.4")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	n.run(ctx, func(error) { t.Error("a stopped relay neither swaps nor puts back") }, relaySelfDown)
	require.True(t, r.record().Pending())
}

// relaySelfRunCause runs s until it ends the serving, and returns why; a run
// that has not ended it within 20s fails the test (its next look is an hour
// away).
func relaySelfRunCause(t *testing.T, s *relaySelf, ask relaySelfServer) error {
	t.Helper()
	ctx, restart := context.WithCancelCause(context.Background())
	defer restart(nil)
	done := make(chan struct{})
	go func() { defer close(done); s.run(ctx, restart, ask) }()
	select {
	case <-ctx.Done():
	case <-time.After(20 * time.Second):
		restart(errors.New("test: the run did not end the serving"))
		<-done
		t.Fatal("the run did not end the serving")
	}
	<-done
	return context.Cause(ctx)
}

// relaySelfDaemon pairs a relay in layout l with a real daemon's device edge
// and returns the daemon.
func relaySelfDaemon(t *testing.T, l relay.Layout, env relay.Env) *deviceDaemon {
	t.Helper()
	d := deviceNewDaemon(t, false)
	code, err := d.pairing.MintCode(context.Background(), store.DeviceByConsole)
	require.NoError(t, err)
	require.NoError(t, relayPair(context.Background(), relayPairOptions{dataDir: l.DataDir, env: env,
		pair: relay.PairOptions{OwnerUID: relayCmdOwner, Server: d.srv.URL, Code: code.Code, Name: "example-laptop",
			CA: relayCmdServerPEM(t, d.srv.URL, d.pool)}}, io.Discard, io.Discard))
	return d
}

// relaySelfServe runs relayServe until it returns, and returns its error;
// ready, when set, is told once the socket is bound.
func relaySelfServe(ctx context.Context, o relayServeOptions) <-chan error {
	done := make(chan error, 1)
	go func() { done <- relayServe(ctx, o) }()
	return done
}

// Through relay serve itself, paired with a real daemon: the relay of
// v0.7.2 asks the server over its pinned client (the server is a source build
// here, so the answer's release is stood in for), swaps in v0.7.3 and ends
// with errRelaySwapped; the relay of v0.7.3 then starts, reaches the server
// through the same client, and confirms.
func TestRelayServe_UpdatesItselfAndTheNewRelayConfirms(t *testing.T) {
	l, env := relayCmdLayout(t)
	d := relaySelfDaemon(t, l, env)
	r := relaySelfNewRig(t, "0.7.2")
	r.publish("0.7.3")
	bin, err := env.Exe()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(bin, []byte("seamlessd 0.7.2\n"), 0o755))
	r.dir, r.bin = filepath.Dir(bin), bin
	r.env.binary, r.env.exe = bin, func() (string, error) { return bin, nil }
	var asked int
	var mu sync.Mutex
	r.env.ask = func(rt http.RoundTripper, server string) relaySelfServer {
		real := relaySelfAsk(rt, server)
		return func(ctx context.Context) (int, update.Version, error) {
			status, _, err := real(ctx)
			mu.Lock()
			asked++
			mu.Unlock()
			if status != http.StatusOK {
				return status, update.Version{}, err
			}
			return status, mustVersion(t, "0.7.3"), nil
		}
	}
	require.Equal(t, d.srv.URL, mustState(t, l).ServerURL)

	other := relayCmdOtherUID
	o := relayServeOptions{layout: l, env: env, logger: r.logger, self: &other}
	old := r.as("0.7.2")
	o.selfUpdate = &old
	select {
	case err := <-relaySelfServe(context.Background(), o):
		require.ErrorIs(t, err, errRelaySwapped)
	case <-time.After(30 * time.Second):
		t.Fatal("the relay did not update itself")
	}
	r.requireBinary("0.7.3", relaySelfKept...)
	mu.Lock()
	require.Positive(t, asked)
	mu.Unlock()

	nw := r.as("0.7.3")
	nw.ask = nil // the real question: a 200 from the server is all a confirmation needs
	o.selfUpdate = &nw
	ready := make(chan net.Addr, 1)
	o.ready = func(a net.Addr) { ready <- a }
	ctx, cancel := context.WithCancel(context.Background())
	done := relaySelfServe(ctx, o)
	<-ready
	require.Eventually(t, func() bool { rec, _ := update.ReadRelaySelfRecord(r.dir); return rec.OK }, 20*time.Second, 10*time.Millisecond,
		"%s", r.logs.String())
	cancel()
	require.NoError(t, <-done, "a stop is a clean return")
	r.requireBinary("0.7.3", relaySelfDone...)
}

// A new release whose relay stops before it confirms -- its preflight
// refusing the layout, say -- puts the old binary back on its way out.
func TestRelayServe_ANewReleaseThatCannotServePutsTheOldOneBack(t *testing.T) {
	l, env := relayCmdLayout(t)
	r := relaySelfNewRig(t, "0.7.3")
	bin, err := env.Exe()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(bin, []byte("seamlessd 0.7.3\n"), 0o755))
	require.NoError(t, os.WriteFile(rollbackName(filepath.Dir(bin), relaySelfName), []byte("seamlessd 0.7.2\n"), 0o755))
	r.dir, r.bin = filepath.Dir(bin), bin
	r.env.binary, r.env.exe = bin, func() (string, error) { return bin, nil }
	now := time.Now().UTC()
	require.NoError(t, update.WriteRelaySelfRecord(r.dir, update.RelaySelfRecord{From: mustVersion(t, "0.7.2"),
		To: mustVersion(t, "0.7.3"), StartedAt: now, SwappedAt: now}))
	require.NoError(t, os.Mkdir(l.DataDir, 0o755)) // not 0700: the preflight refuses it

	nw := r.as("0.7.3")
	err = relayServe(context.Background(), relayServeOptions{layout: l, env: env, logger: r.logger, selfUpdate: &nw})
	require.ErrorIs(t, err, errRelayPreflight)
	require.ErrorIs(t, err, errRelayPutBack)
	r.requireBinary("0.7.2", relaySelfDone...)
	rec := r.record()
	require.True(t, rec.RolledBack)
	require.Contains(t, rec.Error, "v0.7.3 stopped before it reached the server")
}

// mustState is the pairing in l's data directory.
func mustState(t *testing.T, l relay.Layout) relay.State {
	t.Helper()
	st, err := relay.LoadState(l.DataDir)
	require.NoError(t, err)
	return st
}

// The relay's account's files: the updater writes what it stages 0755 and
// the record 0644 whatever the relay's umask (077, as its service sets it):
// both are chmod'ed, never left to the umask. So the service can run the one
// and doctor, as another account, read the other.
func TestRelaySelf_WritesWhatOthersRead(t *testing.T) {
	r := relaySelfNewRig(t, "0.7.2")
	r.publish("0.7.3")
	s, err := r.start("0.7.2")
	require.NoError(t, err)
	require.True(t, s.check(context.Background(), relaySelfAnswers(t, "0.7.3")))
	for path, want := range map[string]fs.FileMode{r.bin: 0o755, update.RelaySelfRecordPath(r.dir): 0o644} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, want, info.Mode().Perm(), path)
	}
}

// An attempt cut short by the relay's own stop is no failure of the
// release's: nothing holds the next start back.
func TestRelaySelf_AnAttemptTheRelaysStopCutShortHoldsNothingBack(t *testing.T) {
	r := relaySelfNewRig(t, "0.7.2")
	r.publish("0.7.3")
	s, err := r.start("0.7.2")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.False(t, s.check(ctx, relaySelfAnswers(t, "0.7.3")))
	rec := r.record()
	require.True(t, rec.Finished())
	require.Zero(t, rec.Failures)
	require.True(t, rec.NextTry.IsZero())
	require.Contains(t, rec.Error, "the relay stopped while it updated")
	require.Empty(t, update.RelaySelfWait(rec, mustVersion(t, "0.7.3"), time.Now()))
	r.requireBinary("0.7.2", update.RelaySelfRecordName, update.RelaySelfLockName)
	require.True(t, s.check(context.Background(), relaySelfAnswers(t, "0.7.3")))
}
