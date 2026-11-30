package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/update"
)

// seam touchid update and the session start's decider. Every test here runs in
// a temp home with a stand-in release host and a fake program runner (no real
// codesign, spctl, ditto, plutil or pgrep), with seam's cache directory inside
// that home: never the owner's app, never the real os.UserCacheDir().

// tidPlist is an Info.plist as scripts/approver/build.sh writes it, carrying
// version as SeamlessVersion.
func tidPlist(version string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleIdentifier</key>
	<string>com.arctop.seamless.approve</string>
	<key>CFBundleShortVersionString</key>
	<string>` + version + `</string>
	<key>LSUIElement</key>
	<true/>
	<key>SeamlessVersion</key>
	<string>` + version + `</string>
</dict>
</plist>
`
}

// tidInstallApp puts an app of version at app, with a marker file that only
// the app put there carries.
func tidInstallApp(t *testing.T, app, version string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(tidPlist(version)), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(app, "Contents", "MacOS", "installed-before"), []byte("x"), 0o644))
}

// tidUpdateRig is newTouchRig with an installed app of version, a release
// whose app is fakeRelease, and a fixed clock.
func tidUpdateRig(t *testing.T, version string) *touchRig {
	t.Helper()
	rig := newTouchRig(t, happyDaemon(), "")
	rig.runner.stagedVersion = fakeRelease.String()
	rig.e.now = func() time.Time { return tidNow }
	if version != "" {
		tidInstallApp(t, rig.target(), version)
	}
	return rig
}

var tidNow = time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)

func (r *touchRig) cacheDir(t testing.TB) string {
	t.Helper()
	dir, err := r.world.cacheDir()
	require.NoError(t, err)
	return dir
}

func (r *touchRig) updateState(t *testing.T) touchIDUpdateState {
	t.Helper()
	return loadTouchIDUpdateState(r.cacheDir(t))
}

func (r *touchRig) updateLog(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(r.cacheDir(t), touchIDUpdateLogName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	require.NoError(t, err)
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

// installedVersion is the SeamlessVersion of the app at the target ("" when
// none can be read), and whether it is still the app tidInstallApp put there.
func (r *touchRig) installedVersion(t *testing.T) (string, bool) {
	t.Helper()
	raw, _ := approverVersion(context.Background(), r.e.run, r.target())
	_, err := os.Stat(filepath.Join(r.target(), "Contents", "MacOS", "installed-before"))
	return raw, err == nil
}

// The whole update: the installed app's team is read first, the release is
// fetched and checked exactly as seam touchid enroll checks it, the app is
// swapped in one rename, and nothing else happens -- no daemon, no open, no
// enrollment, no question.
func TestTouchIDUpdate_ReplacesAnOlderReleaseKeepingTheKey(t *testing.T) {
	rig := tidUpdateRig(t, "0.8.1")
	require.Equal(t, 0, rig.run("update"), rig.errb.String())

	stage := rig.staging(t)
	staged := filepath.Join(stage, approverAppName)
	pinned := `-R=anchor apple generic and identifier "com.arctop.seamless.approve" and certificate leaf[subject.OU] = "` + fakeTeam + `"`
	require.Equal(t, [][]string{
		{"codesign", "-dvv", fakeSelf},
		{"codesign", "-dvv", rig.target()},
		{"pgrep", "-x", "SeamApprove"},
		{"ditto", "-x", "-k", filepath.Join(stage, update.ApproverAsset(fakeRelease)), stage},
		{"codesign", "--verify", "--strict", "--deep", staged},
		{"codesign", "-dvv", staged},
		{"spctl", "--assess", "--type", "execute", staged},
		{"codesign", "-dvv", fakeSelf},
		{"codesign", "--verify", "--strict", "--deep", pinned, staged},
		{"codesign", "-dvv", staged},
		{"pgrep", "-x", "SeamApprove"},
	}, rig.runner.recorded())
	require.Equal(t, filepath.Join(rig.home, "Applications"), filepath.Dir(stage), "staged beside the target, so the swap is one rename")
	require.Len(t, rig.host.seen, 3, "checksums.txt, its bundle, the app")
	require.Equal(t, []sigCall{{string(rig.host.bundle), rig.host.sums, fakeRelease}}, rig.sigCalls)

	got, before := rig.installedVersion(t)
	require.Equal(t, "0.9.1", got)
	require.False(t, before, "the app was replaced")
	require.Empty(t, rig.leftovers(t), "no staging directory and no previous app are left")
	require.Contains(t, rig.out.String(), "Updated Seamless Approve at "+rig.target()+" from 0.8.1 to 0.9.1. Its Touch ID key carries over: nothing to enroll again.")
	require.Contains(t, rig.out.String(), "Fetching "+update.ApproverAsset(fakeRelease), "run by hand, it says what it fetches")

	st := rig.updateState(t)
	require.Equal(t, touchIDUpdateState{Target: "0.9.1", Installed: "0.9.1", InstalledAt: tidNow}, st)
	require.Empty(t, rig.updateLog(t), "only --auto logs")
}

// --auto, the session start's mode, prints nothing and logs one line a run.
func TestTouchIDUpdate_AutoIsQuietAndLogsOneLineARun(t *testing.T) {
	rig := tidUpdateRig(t, "0.8.1")
	require.Equal(t, 0, rig.run("update", "--auto"), rig.errb.String())
	require.Empty(t, rig.out.String())
	got, _ := rig.installedVersion(t)
	require.Equal(t, "0.9.1", got)

	// The next run finds the app current, fetches nothing, and says so.
	rig.host.seen = nil
	require.Equal(t, 0, rig.run("update", "--auto"))
	require.Empty(t, rig.out.String())
	require.Empty(t, rig.host.seen)

	log := rig.updateLog(t)
	require.Len(t, log, 2)
	require.Equal(t, "2026-11-30T20:00:00Z seam 0.9.1: Updated Seamless Approve at "+rig.target()+
		" from 0.8.1 to 0.9.1. Its Touch ID key carries over: nothing to enroll again.", log[0])
	require.Equal(t, "2026-11-30T20:00:00Z seam 0.9.1: nothing to do: Seamless Approve at "+rig.target()+" is 0.9.1, this seam's release", log[1])
}

// Every condition the owner's decision names, and the ones that keep a key
// reachable: when one does not hold, the app is left as it is, nothing is
// fetched, and the run says why. A refusal every later session start would
// repeat is recorded, so the backoff spares them; a moment's state (the app
// open, the lock held) is not.
func TestTouchIDUpdate_LeavesTheAppAlone(t *testing.T) {
	for _, tc := range []struct {
		name      string
		installed string // "" installs nothing
		mutate    func(*touchRig)
		args      []string
		code      int
		want      string
		recorded  bool
		noRun     bool // no program runs at all
	}{
		{name: "not installed", want: "nothing to do: Seamless Approve is not installed at", noRun: true},
		{name: "this seam's release", installed: "0.9.1", want: "is 0.9.1, this seam's release", noRun: true},
		{name: "newer than this seam", installed: "0.10.0", want: "is 0.10.0, newer than this seam (0.9.1), and is never downgraded", noRun: true},
		{name: "a development build", installed: "0.0.0-dev", want: `a local or development build (version "0.0.0-dev")`, noRun: true},
		{name: "a local build with a suffix", installed: "0.9.0-rc1", want: `a local or development build (version "0.9.0-rc1")`, noRun: true},
		{name: "a version spelled with a v", installed: "v0.8.1", want: `a local or development build (version "v0.8.1")`, noRun: true},
		{name: "no version at all", installed: "0.8.1", mutate: func(r *touchRig) {
			require.NoError(r.tb(), os.WriteFile(filepath.Join(r.target(), "Contents", "Info.plist"), []byte("<plist><dict></dict></plist>"), 0o644))
		}, want: "cannot be read", noRun: true},
		{name: "a seam with no release", installed: "0.8.1", mutate: func(r *touchRig) {
			r.world.version = func() (update.Version, bool) { return update.Version{}, false }
		}, want: "this seam is not a release build, so it has no release of Seamless Approve to install", noRun: true},
		{name: "a seam with no Developer ID", installed: "0.8.1", mutate: func(r *touchRig) { r.runner.selfTeam = "" },
			want: "this seam is not signed with a Developer ID", recorded: true},
		{name: "another team's app", installed: "0.8.1", mutate: func(r *touchRig) { r.runner.appTeam = otherTeam },
			want: `signed as "com.arctop.seamless.approve" by team ` + otherTeam + ", and this seam by team " + fakeTeam, recorded: true},
		{name: "an ad hoc app", installed: "0.8.1", mutate: func(r *touchRig) { r.runner.appTeam = "" },
			want: "by no Developer ID team (ad hoc or unsigned)", recorded: true},
		{name: "another app at the path", installed: "0.8.1", mutate: func(r *touchRig) { r.runner.identifier = "com.example.other" },
			want: `signed as "com.example.other"`, recorded: true},
		{name: "the app is open", installed: "0.8.1", mutate: func(r *touchRig) { r.runner.running = []bool{true} },
			want: "Seamless Approve is open (an approval or an enrollment is under way)"},
		{name: "pgrep cannot tell", installed: "0.8.1", mutate: func(r *touchRig) { r.runner.pgrepCode = 3 },
			code: 1, want: "pgrep could not tell whether Seamless Approve is open (exit status 3)", recorded: true},
		{name: "the lock is held", installed: "0.8.1", mutate: func(r *touchRig) {
			dir := r.cacheDir(r.tb())
			require.NoError(r.tb(), os.MkdirAll(dir, 0o700))
			unlock, err := lockTouchIDUpdate(filepath.Join(dir, touchIDUpdateLockName))
			require.NoError(r.tb(), err)
			r.tb().Cleanup(unlock)
		}, want: "nothing to do now: another seam is updating Seamless Approve", noRun: true},
		{name: "--auto from a source build", installed: "0.8.1", mutate: func(r *touchRig) { r.world.release = nil },
			args: []string{"--auto"}, want: "this seam is not a release build, so a session start leaves the app alone", noRun: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := tidUpdateRig(t, tc.installed)
			if tc.mutate != nil {
				tc.mutate(rig)
			}
			require.Equal(t, tc.code, rig.run(append([]string{"update"}, tc.args...)...), rig.errb.String())
			said := rig.out.String() + rig.errb.String()
			if slices.Contains(tc.args, "--auto") {
				require.Empty(t, rig.out.String())
				said = strings.Join(rig.updateLog(t), "\n")
			}
			require.Contains(t, said, tc.want)
			require.Empty(t, rig.host.seen, "nothing is fetched")
			if tc.noRun {
				require.Empty(t, rig.runner.recorded(), "nothing runs")
			}
			for _, c := range rig.runner.recorded() {
				require.NotEqual(t, "ditto", c[0], "nothing is staged")
			}
			if tc.installed != "" {
				got, before := rig.installedVersion(t)
				if tc.name != "no version at all" {
					require.Equal(t, tc.installed, got)
				}
				require.True(t, before, "the installed app is untouched")
			}
			require.Empty(t, rig.leftovers(t))
			st := rig.updateState(t)
			if tc.recorded {
				require.Equal(t, "0.9.1", st.Target)
				require.Equal(t, tidNow, st.FailedAt)
				require.NotEmpty(t, st.Reason)
			} else {
				require.True(t, st.FailedAt.IsZero(), "nothing recorded: %+v", st)
			}
		})
	}
}

// A release whose app fails a check is refused, the installed app stays, and
// the failure is recorded for the backoff.
func TestTouchIDUpdate_RefusesAReleaseAppThatFailsACheck(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*touchRig)
		want   string
	}{
		{"checksums.txt without the release signature", func(r *touchRig) { r.sigErr = errors.New("no match") },
			"does not carry the release workflow's signature"},
		{"a zip that is not the one listed", func(r *touchRig) { r.host.zip = []byte("PK\x03\x04 another app") }, "checksum"},
		{"Gatekeeper refuses it", func(r *touchRig) { r.runner.spctlFails = true }, "Gatekeeper does not accept it as notarized"},
		{"a signature that does not chain to Apple", func(r *touchRig) { r.runner.requirementBad = true }, "does not chain to Apple"},
		{"an app of another version", func(r *touchRig) { r.runner.stagedVersion = "0.9.0" }, `the release's app names version "0.9.0", not 0.9.1`},
		{"an app with no version", func(r *touchRig) { r.runner.stagedVersion = "0.0.0-dev" }, `names version "0.0.0-dev", not 0.9.1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := tidUpdateRig(t, "0.8.1")
			tc.mutate(rig)
			require.Equal(t, 1, rig.run("update"))
			require.Contains(t, rig.errb.String(), tc.want)
			got, before := rig.installedVersion(t)
			require.Equal(t, "0.8.1", got)
			require.True(t, before, "the installed app is untouched")
			require.Empty(t, rig.leftovers(t))
			st := rig.updateState(t)
			require.Equal(t, "0.9.1", st.Target)
			require.Equal(t, tidNow, st.FailedAt)
			require.Contains(t, st.Reason, tc.want)
		})
	}
}

// The app opened while the release was fetched (an approval came in): it is
// not swapped from under it, the staged app goes, and nothing is recorded, so
// the next session start tries again.
func TestTouchIDUpdate_AnAppOpenedDuringTheFetchIsNotReplaced(t *testing.T) {
	rig := tidUpdateRig(t, "0.8.1")
	rig.runner.running = []bool{false, true}
	require.Equal(t, 0, rig.run("update"), rig.errb.String())
	require.Contains(t, rig.out.String(), "Seamless Approve is open")
	require.Len(t, rig.host.seen, 3, "it was fetched")
	got, before := rig.installedVersion(t)
	require.Equal(t, "0.8.1", got)
	require.True(t, before)
	require.Empty(t, rig.leftovers(t))
	require.True(t, rig.updateState(t).FailedAt.IsZero())
}

// A failure keeps session starts off that release for touchIDUpdateBackoff;
// the owner's own run tries at once, and a newer release is a new target.
func TestTouchIDUpdate_AFailureBacksOffPerRelease(t *testing.T) {
	rig := tidUpdateRig(t, "0.8.1")
	rig.sigErr = errors.New("no match")
	require.Equal(t, 1, rig.run("update", "--auto"))
	require.Empty(t, rig.out.String())
	log := rig.updateLog(t)
	require.Len(t, log, 1)
	require.Contains(t, log[0], "seam 0.9.1: failed: refusing Seamless Approve: checksums.txt of v0.9.1 does not carry")
	require.Equal(t, tidNow, rig.updateState(t).FailedAt)

	job := func(at time.Time) []string {
		rig.e.now = func() time.Time { return at }
		return touchIDUpdateJob(context.Background(), rig.e, config.Defaults())
	}
	require.Nil(t, job(tidNow.Add(time.Hour)), "within the backoff")
	require.Nil(t, job(tidNow.Add(touchIDUpdateBackoff-time.Second)))
	require.Equal(t, []string{"touchid", "update", "--auto"}, job(tidNow.Add(touchIDUpdateBackoff)), "the backoff has passed")
	require.Equal(t, []string{"touchid", "update", "--auto"}, job(tidNow.Add(-time.Hour)), "a record from the future holds nothing up")

	// --auto itself honors it too: two runs a session start began at once
	// never both try.
	rig.host.seen = nil
	rig.e.now = func() time.Time { return tidNow.Add(time.Hour) }
	require.Equal(t, 0, rig.run("update", "--auto"))
	require.Empty(t, rig.host.seen)
	require.Contains(t, rig.updateLog(t)[1], "seam 0.9.1: waiting until 2026-12-01T02:00:00Z to try 0.9.1 again: the last try failed (refusing Seamless Approve")

	// A newer seam is a new release: tried at once.
	rig.world.version = func() (update.Version, bool) { return update.Version{Major: 0, Minor: 9, Patch: 2}, true }
	require.Equal(t, []string{"touchid", "update", "--auto"}, job(tidNow.Add(time.Hour)))
	rig.world.version = func() (update.Version, bool) { return fakeRelease, true }

	// The owner's run tries at once, and its success clears the failure.
	rig.sigErr = nil
	require.Equal(t, 0, rig.run("update"), rig.errb.String())
	require.Contains(t, rig.out.String(), "from 0.8.1 to 0.9.1")
	st := rig.updateState(t)
	require.True(t, st.FailedAt.IsZero())
	require.Equal(t, "0.9.1", st.Installed)
	require.Nil(t, job(tidNow.Add(time.Hour)), "up to date")
}

// The decider runs on every session start: it runs no program, reads only the
// app's Info.plist and the record, and says nothing unless every cheap
// condition holds.
func TestTouchIDUpdateJob_Decides(t *testing.T) {
	due := []string{"touchid", "update", "--auto"}
	for _, tc := range []struct {
		name      string
		installed string
		mutate    func(*touchRig)
		update    func(*config.Update)
		want      []string
	}{
		{name: "an older release", installed: "0.8.1", want: due},
		{name: "one patch behind", installed: "0.9.0", want: due},
		{name: "a source build", installed: "0.8.1", mutate: func(r *touchRig) {
			r.world.release = func() bool { return false }
			r.world.home = func() (string, error) { r.tb().Error("a source build looks at nothing"); return "", errors.New("no") }
			r.world.cacheDir = func() (string, error) { r.tb().Error("a source build looks at nothing"); return "", errors.New("no") }
		}},
		{name: "not macOS", installed: "0.8.1", mutate: func(r *touchRig) { r.e.goos = "linux" }},
		{name: "update.check false", installed: "0.8.1", update: func(u *config.Update) { off := false; u.Check = &off }},
		{name: "update.auto false", installed: "0.8.1", update: func(u *config.Update) { off := false; u.Auto = &off }},
		{name: "update.auto true", installed: "0.8.1", want: due, update: func(u *config.Update) { on := true; u.Auto = &on }},
		{name: "no release version", installed: "0.8.1", mutate: func(r *touchRig) {
			r.world.version = func() (update.Version, bool) { return update.Version{}, false }
		}},
		{name: "not installed"},
		{name: "this seam's release", installed: "0.9.1"},
		{name: "newer", installed: "1.0.0"},
		{name: "a development build", installed: "0.0.0-dev"},
		{name: "a version that cannot be read", installed: "0.8.1", mutate: func(r *touchRig) {
			require.NoError(r.tb(), os.WriteFile(filepath.Join(r.target(), "Contents", "Info.plist"), []byte("not a plist"), 0o644))
		}},
		{name: "a home that cannot be found", installed: "0.8.1", mutate: func(r *touchRig) {
			r.world.home = func() (string, error) { return "", errors.New("no home") }
		}},
		{name: "a recent failure", installed: "0.8.1", mutate: func(r *touchRig) {
			tidRecord(r, touchIDUpdateState{Target: "0.9.1", FailedAt: tidNow.Add(-time.Hour), Reason: "x"})
		}},
		{name: "an old failure", installed: "0.8.1", want: due, mutate: func(r *touchRig) {
			tidRecord(r, touchIDUpdateState{Target: "0.9.1", FailedAt: tidNow.Add(-7 * time.Hour), Reason: "x"})
		}},
		{name: "another release's failure", installed: "0.8.1", want: due, mutate: func(r *touchRig) {
			tidRecord(r, touchIDUpdateState{Target: "0.9.0", FailedAt: tidNow.Add(-time.Hour), Reason: "x"})
		}},
		{name: "a malformed record", installed: "0.8.1", want: due, mutate: func(r *touchRig) {
			dir := r.cacheDir(r.tb())
			require.NoError(r.tb(), os.MkdirAll(dir, 0o700))
			require.NoError(r.tb(), os.WriteFile(filepath.Join(dir, touchIDUpdateStateName), []byte(`{"target":"0.9.1","failed_at":`), 0o600))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := tidUpdateRig(t, tc.installed)
			rig.e.exec = func(_ context.Context, argv []string, _ io.Reader, _, _ io.Writer) (int, error) {
				t.Errorf("the decider runs nothing: %v", argv)
				return -1, errNoRunner
			}
			if tc.mutate != nil {
				tc.mutate(rig)
			}
			cache := filepath.Join(rig.home, "Library")
			_, err := os.Stat(cache)
			hadCache := err == nil
			cfg := config.Defaults()
			if tc.update != nil {
				tc.update(&cfg.Update)
			}
			require.Equal(t, tc.want, touchIDUpdateJob(context.Background(), rig.e, cfg))
			_, err = os.Stat(cache)
			require.Equal(t, hadCache, err == nil, "the decider creates nothing")
		})
	}
}

func tidRecord(r *touchRig, st touchIDUpdateState) {
	dir := r.cacheDir(r.tb())
	require.NoError(r.tb(), os.MkdirAll(dir, 0o700))
	require.NoError(r.tb(), saveTouchIDUpdateState(dir, st))
}

// A session start whose decider says yes starts this seam, detached, with
// exactly the update's arguments; the hook's own output is unchanged.
func TestTouchIDUpdateJob_ASessionStartStartsIt(t *testing.T) {
	rig := tidUpdateRig(t, "0.8.1")
	e, got := captureHookServer(t, `{"session_id":"abc","cwd":`+quote(t.TempDir())+`}`)
	e.goos = "darwin"
	var spawned [][]string
	o := &hookOpts{spawnExe: func(exe string, args []string) error {
		spawned = append(spawned, append([]string{exe}, args...))
		return nil
	}}
	require.NoError(t, runHook(context.Background(), e, o, []string{"session-start"}))
	require.NotNil(t, *got)
	self, err := os.Executable()
	require.NoError(t, err)
	require.Equal(t, [][]string{{self, "touchid", "update", "--auto"}}, spawned)

	// Up to date: nothing starts.
	tidInstallApp(t, rig.target(), "0.9.1")
	spawned = nil
	e, _ = captureHookServer(t, `{"session_id":"abc","cwd":`+quote(t.TempDir())+`}`)
	e.goos = "darwin"
	require.NoError(t, runHook(context.Background(), e, o, []string{"session-start"}))
	require.Empty(t, spawned)
}

// approverVersion reads the top-level SeamlessVersion of an XML plist without
// running anything, and has plutil convert a binary one.
func TestApproverVersion_ReadsTheInfoPlist(t *testing.T) {
	noRun := func(_ context.Context, argv []string, _ io.Reader, _, _ io.Writer) (int, error) {
		t.Errorf("nothing runs for an XML plist: %v", argv)
		return -1, errNoRunner
	}
	for _, tc := range []struct {
		name, plist, want, wantErr string
	}{
		{name: "the build's plist", plist: tidPlist("0.8.1"), want: "0.8.1"},
		{name: "a development build", plist: tidPlist("0.0.0-dev"), want: "0.0.0-dev"},
		{name: "a nested key is not it", plist: `<plist version="1.0"><dict><key>Other</key><dict><key>SeamlessVersion</key><string>9.9.9</string></dict>` +
			`<key>SeamlessVersion</key><string>0.8.1</string></dict></plist>`, want: "0.8.1"},
		{name: "a key whose value is skipped", plist: `<plist><dict><key>A</key><array><string>SeamlessVersion</string></array>` +
			`<key>SeamlessVersion</key><string>0.10.4</string></dict></plist>`, want: "0.10.4"},
		{name: "escaped text", plist: `<plist><dict><key>SeamlessVersion</key><string>0.8.1&amp;x</string></dict></plist>`, want: "0.8.1&x"},
		{name: "no such key", plist: `<plist><dict><key>CFBundleVersion</key><string>0.8.1</string></dict></plist>`, wantErr: "no such key"},
		{name: "only nested", plist: `<plist><dict><key>X</key><dict><key>SeamlessVersion</key><string>0.8.1</string></dict></dict></plist>`, wantErr: "no such key"},
		{name: "not a string", plist: `<plist><dict><key>SeamlessVersion</key><integer>8</integer></dict></plist>`, wantErr: "is a <integer>, not a string"},
		{name: "not a plist", plist: `<html><body/></html>`, wantErr: "not a property list"},
		{name: "an array at the top", plist: `<plist><array/></plist>`, wantErr: "not a property list of a dictionary"},
		{name: "not XML", plist: `SeamlessVersion=0.8.1`, wantErr: "no such key"},
		{name: "cut short", plist: `<plist><dict><key>SeamlessVersion</key><string>0.8`, wantErr: "not a property list"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := filepath.Join(t.TempDir(), approverAppName)
			require.NoError(t, os.MkdirAll(filepath.Join(app, "Contents"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(tc.plist), 0o644))
			got, err := approverVersion(context.Background(), noRun, app)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}

	app := filepath.Join(t.TempDir(), approverAppName)
	_, err := approverVersion(context.Background(), noRun, app)
	require.ErrorIs(t, err, os.ErrNotExist, "no app, no version")

	// A binary plist goes through plutil, and its answer is read the same way.
	plist := filepath.Join(app, "Contents", "Info.plist")
	require.NoError(t, os.MkdirAll(filepath.Dir(plist), 0o755))
	require.NoError(t, os.WriteFile(plist, []byte("bplist00\x01\x02"), 0o644))
	var ran [][]string
	plutil := func(code int, out string) approverRunner {
		return func(_ context.Context, argv []string, _ io.Reader, stdout, stderr io.Writer) (int, error) {
			ran = append(ran, argv)
			if code == 0 {
				_, _ = io.WriteString(stdout, out)
			} else {
				_, _ = io.WriteString(stderr, out)
			}
			return code, nil
		}
	}
	got, err := approverVersion(context.Background(), plutil(0, tidPlist("0.10.3")), app)
	require.NoError(t, err)
	require.Equal(t, "0.10.3", got)
	require.Equal(t, [][]string{{"plutil", "-convert", "xml1", "-o", "-", plist}}, ran)
	_, err = approverVersion(context.Background(), plutil(1, "Property List error:\nbad"), app)
	require.ErrorContains(t, err, "plutil cannot read "+plist+" (exit status 1): Property List error: bad")

	// An oversized file is not read through.
	require.NoError(t, os.WriteFile(plist, bytes.Repeat([]byte(" "), maxInfoPlistBytes+1), 0o644))
	_, err = approverVersion(context.Background(), noRun, app)
	require.ErrorContains(t, err, "is larger than")
}

// On a client computer an app from before --role (v0.10.4) is opened without
// it, as every app was then; from v0.10.4 on, and for an app whose version
// names no release, it is told --role client. A server's app never is.
func TestApproverRoleGate_TheBridgeGivesRoleOnlyToAnAppThatTakesIt(t *testing.T) {
	const socket = "/opt/seamless/run/seamlessd.sock"
	self := func() (string, error) { return fakeSelf, nil }
	for _, tc := range []struct {
		name    string
		version string // "" writes no Info.plist
		role    bool
	}{
		{name: "the first release without it", version: "0.10.3"},
		{name: "an older release", version: "0.8.1"},
		{name: "the first release with it", version: "0.10.4", role: true},
		{name: "a later release", version: "0.11.3", role: true},
		{name: "a development build", version: "0.0.0-dev", role: true},
		{name: "no version to read", role: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := filepath.Join(t.TempDir(), approverAppName)
			require.NoError(t, os.MkdirAll(app, 0o755))
			if tc.version != "" {
				tidInstallApp(t, app, tc.version)
			}
			for _, onClient := range []bool{false, true} {
				var opened []string
				signature := newTouchRunner()
				run := func(ctx context.Context, argv []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
					if argv[0] == "codesign" {
						return signature.exec(ctx, argv, stdin, stdout, stderr)
					}
					require.Equal(t, "open", argv[0], "nothing runs but codesign and open")
					opened = argv
					return 0, nil
				}
				require.NoError(t, launchApprover(context.Background(), run, self, "darwin", app, socket, testRequestID, "1h", onClient))
				want := []string{"open", "-n", "-a", app, "--args", "approve", "--socket", socket, "--request", testRequestID, "--for", "1h"}
				if onClient && tc.role {
					want = append(want, "--role", "client")
				}
				require.Equal(t, want, opened, "onClient %v", onClient)
			}
		})
	}
	require.Equal(t, update.Version{Major: 0, Minor: 10, Patch: 4}, approverRoleSince, "the first tag holding commit 538c94b1")
}

// On a client computer, an app kept at the y/N that predates --role is
// refused before it opens: without the flag it would show the server's
// commands as this Mac's. One that takes it opens with it.
func TestTouchIDEnrollOnClient_RefusesAKeptAppThatPredatesRole(t *testing.T) {
	d := &stubDaemon{terminal: tidServerTerminal}
	rig := tidClientRig(t, d)
	rig.e.stdin = strings.NewReader("n\n")
	tidInstallApp(t, rig.target(), "0.10.3")
	require.Equal(t, 1, rig.run("enroll"))
	require.Contains(t, rig.errb.String(), "the installed Seamless Approve is 0.10.3, older than 0.10.4, the first release that enrolls on a client computer")
	require.Contains(t, rig.errb.String(), "run seam touchid enroll again and answer y to replace it")
	for _, c := range rig.runner.recorded() {
		require.NotEqual(t, "open", c[0], "it never opens")
	}
	require.Empty(t, rig.host.seen, "the kept app is not replaced")

	rig = tidClientRig(t, d)
	rig.e.stdin = strings.NewReader("n\n")
	tidInstallApp(t, rig.target(), "0.10.4")
	rig.runner.helper = tidEnrolls(t, d)
	require.Equal(t, 0, rig.run("enroll", "--name", "Touch ID on client"), rig.errb.String())
	calls := rig.runner.recorded()
	require.Equal(t, []string{"open", "-W", "-n", "-a", rig.target(), "--args",
		"enroll", "--socket", rig.sock, "--name", "Touch ID on client", "--role", "client"}, calls[len(calls)-1])
}

// seam touchid status puts the app's version beside this seam's, and says how
// the last update went.
func TestTouchIDUpdate_StatusShowsBothVersions(t *testing.T) {
	rig := tidUpdateRig(t, "0.8.1")
	require.Equal(t, 0, rig.run("status"), rig.errb.String())
	require.Contains(t, rig.out.String(), "\nVersions: Seamless Approve 0.8.1, older than this seam (0.9.1): seam touchid update replaces it "+
		"with this seam's release and keeps its key, and a session start runs it\n")
	require.NotContains(t, rig.out.String(), "Last update:")

	tidRecord(rig, touchIDUpdateState{Target: "0.9.1", FailedAt: tidNow.Add(-time.Hour), Reason: "could not reach GitHub"})
	rig.out.Reset()
	require.Equal(t, 0, rig.run("status"), rig.errb.String())
	require.Contains(t, rig.out.String(), "\nLast update: trying 0.9.1 at "+tidNow.Add(-time.Hour).Local().Format("2006-01-02 15:04")+
		" did not install it: could not reach GitHub (session starts try it again after "+tidNow.Add(5*time.Hour).Local().Format("2006-01-02 15:04")+"; seam touchid update tries now)\n")

	require.Equal(t, 0, rig.run("update"), rig.errb.String())
	rig.out.Reset()
	require.Equal(t, 0, rig.run("status"), rig.errb.String())
	require.Contains(t, rig.out.String(), "\nVersions: Seamless Approve 0.9.1, the same release as this seam\n")
	require.Contains(t, rig.out.String(), "\nLast update: installed 0.9.1 at "+tidNow.Local().Format("2006-01-02 15:04")+"\n")

	for version, want := range map[string]string{
		"1.0.0":     "Versions: Seamless Approve 1.0.0, newer than this seam (0.9.1), which never downgrades it\n",
		"0.0.0-dev": `Versions: Seamless Approve "0.0.0-dev", a local or development build, which seam leaves alone; this seam 0.9.1` + "\n",
	} {
		tidInstallApp(t, rig.target(), version)
		rig.out.Reset()
		require.Equal(t, 0, rig.run("status"), rig.errb.String())
		require.Contains(t, rig.out.String(), want)
	}

	rig.world.version = func() (update.Version, bool) { return update.Version{}, false }
	rig.out.Reset()
	require.Equal(t, 0, rig.run("status"), rig.errb.String())
	require.Contains(t, rig.out.String(), "this seam is a source build ("+buildToken()+"), which installs no release of the app\n")
}

// The --auto log keeps its newest lines and stays small.
func TestTouchIDUpdate_LogStaysSmall(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "seamless")
	line := strings.Repeat("x", 200)
	for range 1000 {
		appendTouchIDUpdateLog(dir, tidNow, line)
	}
	appendTouchIDUpdateLog(dir, tidNow, "the last\nline")
	data, err := os.ReadFile(filepath.Join(dir, touchIDUpdateLogName))
	require.NoError(t, err)
	require.LessOrEqual(t, len(data), touchIDUpdateLogMax+len(line)+64)
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	require.Equal(t, "2026-11-30T20:00:00Z the last line", lines[len(lines)-1], "one line a run, folded")
	for _, l := range lines[:len(lines)-1] {
		require.Equal(t, "2026-11-30T20:00:00Z "+line, l, "only whole lines are kept")
	}
	fi, err := os.Stat(filepath.Join(dir, touchIDUpdateLogName))
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		require.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	}
}

// The record round-trips, and a hand-edited one cannot smuggle text in as a
// version.
func TestTouchIDUpdate_TheRecord(t *testing.T) {
	dir := t.TempDir()
	st := touchIDUpdateState{}
	st.failed(fakeRelease, tidNow, "line one\nline two "+strings.Repeat("y", 500))
	require.NoError(t, saveTouchIDUpdateState(dir, st))
	got := loadTouchIDUpdateState(dir)
	require.Equal(t, st, got)
	require.NotContains(t, got.Reason, "\n")
	require.True(t, strings.HasSuffix(got.Reason, "..."))
	require.Len(t, []rune(got.Reason), maxTouchIDUpdateReason+3)

	raw, err := json.Marshal(map[string]any{"target": "0.9.1; rm -rf", "failed_at": tidNow, "reason": "x", "installed": "v1", "installed_at": tidNow})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, touchIDUpdateStateName), raw, 0o600))
	require.Equal(t, touchIDUpdateState{}, loadTouchIDUpdateState(dir))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "no temp file is left behind")
}

func TestTouchIDUpdate_Help(t *testing.T) {
	page := commandHelp(touchIDUpdateCmd)
	for _, want := range []string{"usage: seam touchid update [--auto]", "nothing is enrolled again", "It asks nothing",
		"never installs\nan app where none is", "~/Library/Caches/seamless", "waits 6 hours"} {
		require.Contains(t, page, want)
	}
	e, out, _ := stubEnv()
	e.goos = "linux"
	require.Equal(t, 1, dispatch(context.Background(), e, []string{"touchid", "update"}))
	require.Equal(t, 0, dispatch(context.Background(), e, []string{"touchid", "update", "--auto"}), "the session start's mode is quiet off macOS")
	require.Empty(t, out.String())
}
