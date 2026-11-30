package main

// Doctor's client.update row and `update --check`'s follower rows, on the
// client follower's test world (clientFollowRig): a temp home, a temp cache
// folder, the server's release as each test says. Nothing reads this
// machine's cache folder or asks a real server.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/update"
)

// cuNow is the clock every view here reads.
var cuNow = time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)

// cuDeps is the rig's follower world on cuNow, adjusted by mutate.
func cuDeps(r *clientFollowRig, mutate func(d *followDeps)) followDeps {
	d := r.deps()
	d.now = func() time.Time { return cuNow }
	if mutate != nil {
		mutate(&d)
	}
	return d
}

// cuView is the follower's view of the rig's computer.
func cuView(r *clientFollowRig, mutate func(d *followDeps)) clientFollowView {
	return loadClientFollowView(context.Background(), r.cfg, r.cfgPath, cuDeps(r, mutate))
}

// cuRecord writes the follower's record and an empty log beside it.
func cuRecord(t *testing.T, r *clientFollowRig, rec update.ClientRecord) {
	t.Helper()
	require.NoError(t, update.WriteClientRecord(r.stateDir, rec))
	require.NoError(t, os.WriteFile(update.ClientLogPath(r.stateDir), []byte("log\n"), 0o600))
}

// cuFailed is a run from from to to that failed at fetch, failures in a row,
// an hour before cuNow, whose backoff ends next.
func cuFailed(t *testing.T, from, to string, failures int, next time.Time) update.ClientRecord {
	at := cuNow.Add(-time.Hour)
	return update.ClientRecord{From: mustVersion(t, from), To: mustVersion(t, to), StartedAt: at.Add(-time.Minute), FinishedAt: at,
		Stage: update.StageFetch, Error: "fetch: GitHub answered 503\n  try later", Failures: failures, NextTry: next}
}

// A computer that follows its server: ok when nothing is due or the last
// update succeeded; info while one runs, is due, or waits out a hold; warn
// after a failure that still concerns it, naming the log and the way to retry
// now, and when its record cannot be read.
func TestClientUpdateRow_Follows(t *testing.T) {
	log := func(r *clientFollowRig) string { return tildePath(update.ClientLogPath(r.stateDir)) }
	tests := []struct {
		name   string
		own    string
		server string
		rec    func(t *testing.T) *update.ClientRecord
		mutate func(d *followDeps)
		status checkStatus
		want   []string // the log path is checked by needsLog
		not    []string
		log    bool
	}{
		{name: "up to date, nothing recorded", own: "0.11.4", server: "0.11.4", status: statusOK,
			want: []string{"follows its server, up to date with its v0.11.4"}, not: []string{"last update"}},
		{name: "the server is newer: the next session start installs it", own: "0.11.3", server: "0.11.4", status: statusInfo,
			want: []string{"follows its server; this computer runs v0.11.3 and the server v0.11.4, which the next session start installs"}},
		{name: "the last update succeeded", own: "0.11.4", server: "0.11.4", status: statusOK,
			rec: func(t *testing.T) *update.ClientRecord {
				return &update.ClientRecord{From: mustVersion(t, "0.11.3"), To: mustVersion(t, "0.11.4"), StartedAt: cuNow.Add(-2*time.Hour - time.Minute),
					FinishedAt: cuNow.Add(-2 * time.Hour), OK: true, NextTry: cuNow.Add(4 * time.Hour)}
			},
			want: []string{"up to date with its v0.11.4; the last update installed v0.11.4 2h ago"}},
		{name: "a failure in its backoff", own: "0.11.3", server: "0.11.4", status: statusWarn, log: true,
			rec: func(t *testing.T) *update.ClientRecord {
				r := cuFailed(t, "0.11.3", "0.11.4", 2, cuNow.Add(11*time.Hour))
				return &r
			},
			want: []string{"follows its server, but the last update, v0.11.3 -> v0.11.4, failed at fetch 1h ago (2 failures in a row): " +
				"GitHub answered 503 try later; the next try is after ", "(in 11h)", ", or run seamlessd update to retry now"}},
		{name: "a failure whose backoff is over", own: "0.11.3", server: "0.11.4", status: statusWarn, log: true,
			rec: func(t *testing.T) *update.ClientRecord {
				r := cuFailed(t, "0.11.3", "0.11.4", 1, cuNow.Add(-time.Minute))
				return &r
			},
			want: []string{"(1 failure in a row)", "the next session start tries v0.11.4 again"}},
		{name: "a failure the server has moved past", own: "0.11.3", server: "0.11.5", status: statusWarn, log: true,
			rec: func(t *testing.T) *update.ClientRecord {
				r := cuFailed(t, "0.11.3", "0.11.4", 3, cuNow.Add(20*time.Hour))
				return &r
			},
			want: []string{"the next session start tries v0.11.5, the server's release now"}},
		{name: "a failure this computer has moved past", own: "0.11.4", server: "0.11.4", status: statusOK,
			rec: func(t *testing.T) *update.ClientRecord {
				r := cuFailed(t, "0.11.3", "0.11.4", 2, cuNow.Add(11*time.Hour))
				return &r
			},
			want: []string{"up to date with its v0.11.4"}, not: []string{"failed"}},
		{name: "an update running", own: "0.11.3", server: "0.11.4", status: statusInfo, log: true,
			rec: func(t *testing.T) *update.ClientRecord {
				return &update.ClientRecord{From: mustVersion(t, "0.11.3"), To: mustVersion(t, "0.11.4"), StartedAt: cuNow.Add(-3 * time.Minute)}
			},
			want: []string{"follows its server; the update to v0.11.4 is running, started 3m ago (log: "}},
		{name: "held after a success, the hooks' seam still older", own: "0.11.3", server: "0.11.4", status: statusInfo,
			rec: func(t *testing.T) *update.ClientRecord {
				return &update.ClientRecord{From: mustVersion(t, "0.11.3"), To: mustVersion(t, "0.11.4"), StartedAt: cuNow.Add(-time.Hour),
					FinishedAt: cuNow.Add(-time.Hour), OK: true, NextTry: cuNow.Add(5 * time.Hour)}
			},
			want: []string{"this computer runs v0.11.3 and the server v0.11.4: the next try is after ", "(in 5h), the hold after the last update succeeded"}},
		{name: "the server does not answer", own: "0.11.3", server: "0.11.4", status: statusInfo,
			mutate: func(d *followDeps) {
				d.serverRelease = func(context.Context, config.Config) (update.Version, error) {
					return update.Version{}, errors.New("dial tcp: connection refused")
				}
			},
			want: []string{"follows its server, whose release could not be read (dial tcp: connection refused), so nothing is known to be due"}},
		{name: "a record that does not decode is the next follower's to replace", own: "0.11.3", server: "0.11.4", status: statusInfo,
			want: []string{"which the next session start installs"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newClientFollowRig(t, tt.own, tt.server)
			if tt.rec != nil {
				cuRecord(t, r, *tt.rec(t))
			}
			if strings.HasPrefix(tt.name, "a record that does not decode") {
				require.NoError(t, os.MkdirAll(r.stateDir, 0o700))
				require.NoError(t, os.WriteFile(update.ClientRecordPath(r.stateDir), []byte("{"), 0o600))
			}
			row := clientUpdateRow(cuView(r, tt.mutate))
			require.Equal(t, "client.update", row.name)
			require.Equal(t, tt.status, row.status, row.detail)
			for _, w := range tt.want {
				require.Contains(t, row.detail, w)
			}
			for _, n := range tt.not {
				require.NotContains(t, row.detail, n)
			}
			if tt.log {
				require.Contains(t, row.detail, log(r))
			}
			require.NotContains(t, row.detail, "\n")
		})
	}
}

// A record this account cannot read stops every session start from updating
// the computer (the hook starts nothing it could not record): a warning.
func TestClientUpdateRow_UnreadableRecord(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a file mode that keeps this account out")
	}
	r := newClientFollowRig(t, "0.11.3", "0.11.4")
	cuRecord(t, r, cuFailed(t, "0.11.3", "0.11.4", 1, cuNow.Add(time.Hour)))
	path := update.ClientRecordPath(r.stateDir)
	require.NoError(t, os.Chmod(path, 0))
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	row := clientUpdateRow(cuView(r, nil))
	require.Equal(t, statusWarn, row.status, row.detail)
	require.Contains(t, row.detail, "follows its server, but its record cannot be read (")
	require.Contains(t, row.detail, "so no session start updates this computer -- make "+tildePath(r.stateDir)+" readable, or delete it")
}

// A computer that does not follow its server says why, as info, and -- unless
// Homebrew owns its binaries or it is the daemon's own computer -- that
// seamlessd update installs the server's release by hand. Where the reason is
// one of the follower's gates, it is the follower's own words: a follower
// started there would refuse with exactly them.
func TestClientUpdateRow_NotFollowing(t *testing.T) {
	const byHand = "; seamlessd update installs the server's release, v0.11.4, by hand"
	tests := []struct {
		name   string
		setup  func(t *testing.T, r *clientFollowRig)
		mutate func(d *followDeps)
		want   string
		hand   bool
		gate   bool // the follower's own gates refuse with the same words
	}{
		{name: "update.auto false", setup: func(_ *testing.T, r *clientFollowRig) {
			r.writeConfig(clientFollowKeyConfig + "update:\n  auto: false\n")
		}, want: "update.auto or update.check is false in ", hand: true, gate: true},
		{name: "update.check false", setup: func(_ *testing.T, r *clientFollowRig) {
			r.writeConfig(clientFollowKeyConfig + "update:\n  check: false\n")
		}, want: "update.auto or update.check is false in ", hand: true, gate: true},
		{name: "Windows", mutate: func(d *followDeps) { d.goos = "windows" },
			want: "a session start on Windows cannot start an update yet", hand: true},
		{name: "a build from source", mutate: func(d *followDeps) { d.distribution, d.version = update.DistributionSource, "0.0.0-dev" },
			want: "this seamlessd is not a published release, and only a release follows its server"},
		{name: "Homebrew's", setup: func(t *testing.T, r *clientFollowRig) {
			cask := filepath.Join(r.home, "homebrew", "Caskroom", "seamless", "0.11.3")
			require.NoError(t, os.MkdirAll(cask, 0o700))
			r.exe = filepath.Join(cask, "seamlessd")
		}, want: "is Homebrew's, which updates it: brew upgrade --cask arctop/tap/seamless", gate: true},
		{name: "the daemon's own computer", setup: func(t *testing.T, r *clientFollowRig) {
			clientFollowNeedsSockets(t)
			r.writeConfig(clientFollowRelayConfig)
		}, want: "this is the daemon's own computer, whose binaries update with the daemon", gate: true},
		{name: "no seam beside this seamlessd", setup: func(t *testing.T, r *clientFollowRig) {
			require.NoError(t, os.Remove(r.seam))
		}, want: "no seam beside this seamlessd", hand: true, gate: true},
		{name: "a config that is not the installer's", setup: func(t *testing.T, r *clientFollowRig) {
			other := filepath.Join(r.home, "elsewhere.yaml")
			require.NoError(t, os.WriteFile(other, []byte(clientFollowKeyConfig), 0o600))
			r.cfgPath = other
		}, want: "not the installer's", hand: true, gate: true},
		{name: "a directory this account cannot write", setup: func(_ *testing.T, r *clientFollowRig) {
			r.writable = false
		}, want: "this account cannot write ", hand: true, gate: true},
		{name: "no config file", setup: func(_ *testing.T, r *clientFollowRig) { r.cfgPath = "" },
			want: "no config file is loaded", hand: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newClientFollowRig(t, "0.11.3", "0.11.4")
			r.publish("0.11.4", releaseOpts{})
			if tt.setup != nil {
				tt.setup(t, r)
			}
			v := cuView(r, tt.mutate)
			row := clientUpdateRow(v)
			require.Equal(t, statusInfo, row.status, row.detail)
			require.True(t, strings.HasPrefix(row.detail, "this computer does not follow its server by itself: "), row.detail)
			require.Contains(t, row.detail, tt.want)
			if tt.hand {
				require.True(t, strings.HasSuffix(row.detail, byHand), row.detail)
			} else {
				require.NotContains(t, row.detail, "seamlessd update installs")
			}
			if tt.gate {
				rec, err := r.follow("0.11.4")
				require.Error(t, err)
				require.Equal(t, string(update.StageGates)+": "+v.off, rec.Error, "the row says what the follower refuses with")
			}
		})
	}
}

// clientUpdateChecks has no row for a computer that serves.
func TestClientUpdateChecks_NoneOnAServer(t *testing.T) {
	require.Empty(t, clientUpdateChecks(config.Defaults()))
}

// `update --check` on a client computer prints the follower's rows: whether
// it follows, the server's release, the last update, when it tries next, and
// its log.
func TestClientFollowRows(t *testing.T) {
	t.Run("a failure in its backoff", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		cuRecord(t, r, cuFailed(t, "0.11.3", "0.11.4", 2, cuNow.Add(11*time.Hour)))
		var b strings.Builder
		clientFollowRows(&b, cuView(r, nil))
		out := b.String()
		require.Contains(t, out, "  follows  yes -- a session start installs the server's release when it is newer\n")
		require.Contains(t, out, "  server   v0.11.4 -- the release this computer follows, and seamlessd update installs here\n")
		require.Contains(t, out, "  last     v0.11.3 -> v0.11.4, failed at fetch ")
		require.Contains(t, out, "(1h ago), 2 failures in a row: GitHub answered 503 try later\n")
		require.Contains(t, out, "  next     after ")
		require.Contains(t, out, "(in 11h) -- the backoff after 2 failures in a row\n")
		require.Contains(t, out, "  log      "+tildePath(update.ClientLogPath(r.stateDir))+"\n")
	})
	t.Run("due", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		var b strings.Builder
		clientFollowRows(&b, cuView(r, nil))
		out := b.String()
		require.Contains(t, out, "  last     none recorded\n")
		require.Contains(t, out, "  next     at the next session start, for v0.11.4\n")
		require.NotContains(t, out, "  log ", "no follower has run, so there is no log")
	})
	t.Run("installed", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.4", "0.11.4")
		cuRecord(t, r, update.ClientRecord{From: mustVersion(t, "0.11.3"), To: mustVersion(t, "0.11.4"),
			StartedAt: cuNow.Add(-3 * time.Hour), FinishedAt: cuNow.Add(-2 * time.Hour), OK: true, NextTry: cuNow.Add(4 * time.Hour)})
		var b strings.Builder
		clientFollowRows(&b, cuView(r, nil))
		out := b.String()
		require.Contains(t, out, "  last     v0.11.3 -> v0.11.4, installed ")
		require.Contains(t, out, "  next     nothing due: this computer runs the server's release or a newer one\n")
	})
	t.Run("not following", func(t *testing.T) {
		r := newClientFollowRig(t, "0.11.3", "0.11.4")
		r.writeConfig(clientFollowKeyConfig + "update:\n  auto: false\n")
		var b strings.Builder
		clientFollowRows(&b, cuView(r, nil))
		out := b.String()
		require.Contains(t, out, "  follows  no -- update.auto or update.check is false in ")
		require.Contains(t, out, fieldCont+"seamlessd update installs the server's release, v0.11.4, by hand\n")
		require.NotContains(t, out, "  next ")
	})
}

// The rows print for a client's config only: a server's, or one that does
// not load, prints none.
func TestCliClientFollowView(t *testing.T) {
	r := newClientFollowRig(t, "0.11.3", "0.11.4")
	deps := func() followDeps { return cuDeps(r, nil) }
	v := cliClientFollowView(context.Background(), r.cfgPath, deps)
	require.NotNil(t, v)
	require.Equal(t, "", v.off)
	require.Equal(t, mustVersion(t, "0.11.4"), v.server)

	r.writeConfig("mcp:\n  api_key: k\n")
	require.Nil(t, cliClientFollowView(context.Background(), r.cfgPath, deps), "a server's config")
	require.Nil(t, cliClientFollowView(context.Background(), filepath.Join(r.home, "missing.yaml"), deps), "no config")
}
