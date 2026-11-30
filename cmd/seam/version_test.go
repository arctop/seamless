package main

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

// seamVersionOwnStamp stamps this test binary's seam as a build would (-X
// main.version and so on) until the test ends. Stamps win wholesale over the
// toolchain's build info (resolveOwnBuild), so the line is exactly these.
func seamVersionOwnStamp(t *testing.T, v, c, date, dist string) {
	t.Helper()
	oldV, oldC, oldD, oldDist := version, commit, buildDate, distribution
	version, commit, buildDate, distribution = v, c, date, dist
	t.Cleanup(func() { version, commit, buildDate, distribution = oldV, oldC, oldD, oldDist })
}

// All three spellings reach one handler, and each prints the daemon's version in
// `seamlessd version`'s own phrasing: /healthz reports version as
// buildVersion() ("0.3.8+1a2b3c4") with commit and built alongside, so seam
// reassembles that one line instead of inventing a second format. A seam of
// the daemon's own build adds no line of its own.
func TestVersion_AllThreeSpellingsPrintTheDaemonVersion(t *testing.T) {
	seamVersionOwnStamp(t, "9.9.9", "cafe123", "2026-07-18T09:12:04Z", "source")
	for _, argv := range [][]string{{"version"}, {"-v"}, {"--version"}} {
		e, out, _ := healthzOnly(t,
			`{"status":"ok","version":"9.9.9+cafe123","commit":"cafe123","built":"2026-07-18T09:12:04Z"}`)

		require.Equal(t, 0, dispatch(context.Background(), e, argv))
		require.Equal(t, "seamlessd 9.9.9 (commit cafe123, built 2026-07-18T09:12:04Z)\n", out.String())
	}
}

// An unreachable daemon, a config that does not load and an answer that is
// not a health answer each fail the command, and no daemon line is printed
// for a daemon that was never heard. seam's own line still is: labeled as
// seam's, it cannot pass for the daemon's, and it is the one build left to
// report.
func TestVersion_UnreachableDaemonFails(t *testing.T) {
	seamVersionOwnStamp(t, "0.11.2", "1f0e2d3", "2026-11-20T18:00:00Z", "release")
	const own = "seam 0.11.2 (commit 1f0e2d3, built 2026-11-20T18:00:00Z, release build)\n"

	e, out, errb := stubEnv()
	e.loadConfig = func() (config.Config, error) {
		cfg := config.Defaults()
		// A port nothing is listening on: the daemon-down path, not a stub.
		cfg.Addr = "127.0.0.1:1"
		return cfg, nil
	}
	require.Equal(t, 1, dispatch(context.Background(), e, []string{"version"}))
	require.Equal(t, own, out.String(), "seam's line alone: no daemon line for a daemon that was never reached")
	require.Contains(t, errb.String(), "server unreachable at http://127.0.0.1:1")

	e, out, errb = stubEnv()
	e.loadConfig = func() (config.Config, error) { return config.Config{}, errors.New("config: bad yaml") }
	require.Equal(t, 1, dispatch(context.Background(), e, []string{"version"}))
	require.Equal(t, own, out.String())
	require.Contains(t, errb.String(), "config: bad yaml")
}

// Something answered on the port but it was not seamlessd. Same reasoning as the
// unreachable case: no daemon version was learned, so none is printed.
func TestVersion_UnreadableHealthResponseFails(t *testing.T) {
	seamVersionOwnStamp(t, "0.11.2", "1f0e2d3", "b", "release")
	e, out, errb := healthzOnly(t, `not json`)

	require.Equal(t, 1, dispatch(context.Background(), e, []string{"version"}))
	require.Equal(t, "seam 0.11.2 (commit 1f0e2d3, built b, release build)\n", out.String())
	require.Contains(t, errb.String(), "unreadable health response")
}

// versionOf strips the daemon's "+commit" suffix, since /healthz reports
// buildVersion() while `seamlessd version` prints the bare version with the
// commit alongside. An unlinked dev build carries no suffix and passes through.
func TestVersionOf(t *testing.T) {
	require.Equal(t, "0.3.8", versionOf("0.3.8+1a2b3c4"))
	require.Equal(t, "0.0.0-dev", versionOf("0.0.0-dev"))
	require.Equal(t, "", versionOf(""))
}

// A daemon whose background check saw a newer release says so on a second
// line; one that did not (or a value that is not a release version) adds none.
func TestVersion_UpdateAvailableLine(t *testing.T) {
	seamVersionOwnStamp(t, "0.7.2", "cafe123", "b", "source")
	tests := []struct {
		name string
		body string
		want string
	}{
		{"available", `{"status":"ok","version":"0.7.2+cafe123","commit":"cafe123","built":"b","update_available":"0.7.3"}`,
			"seamlessd 0.7.2 (commit cafe123, built b)\nupdate available: v0.7.3 (seamlessd update --check on the daemon's machine shows how to update)\n"},
		{"absent", `{"status":"ok","version":"0.7.2+cafe123","commit":"cafe123","built":"b"}`,
			"seamlessd 0.7.2 (commit cafe123, built b)\n"},
		{"not a version", `{"status":"ok","version":"0.7.2+cafe123","commit":"cafe123","built":"b","update_available":"run rm -rf"}`,
			"seamlessd 0.7.2 (commit cafe123, built b)\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, out, _ := healthzOnly(t, tt.body)
			require.Equal(t, 0, dispatch(context.Background(), e, []string{"version"}))
			require.Equal(t, tt.want, out.String())
		})
	}
}

// The daemon's distribution joins the line the way `seamlessd version` prints
// it; anything but the two known values is left out rather than echoed. A
// seam of the same version and commit but another distribution -- or one the
// daemon names oddly -- is not the daemon's build, and says so.
func TestVersion_PrintsTheDistribution(t *testing.T) {
	seamVersionOwnStamp(t, "0.7.2", "c", "b", "release")
	const own = "seam 0.7.2 (commit c, built b, release build)\n"
	for body, want := range map[string]string{
		`{"version":"0.7.2+c","commit":"c","built":"b","distribution":"release"}`: "seamlessd 0.7.2 (commit c, built b, release build)\n",
		`{"version":"0.7.2+c","commit":"c","built":"b","distribution":"source"}`:  "seamlessd 0.7.2 (commit c, built b, source build)\n" + own,
		`{"version":"0.7.2+c","commit":"c","built":"b","distribution":"pwned"}`:   "seamlessd 0.7.2 (commit c, built b)\n" + own,
	} {
		e, out, _ := healthzOnly(t, body)
		require.Equal(t, 0, dispatch(context.Background(), e, []string{"version"}))
		require.Equal(t, want, out.String())
	}
}

// seam's line follows the daemon's, before the update line, whenever seam's
// build is not the daemon's: another version, another commit (the Makefile
// stamps the last tag on every build after it), or another distribution. The
// build date alone is no difference: each half of a release is built on its
// own clock.
func TestSeamVersionOwn_PrintedWhenTheBuildDiffers(t *testing.T) {
	const daemon = "seamlessd 0.11.3 (commit 272a2ff, built 2026-11-25T21:26:37Z, release build)\n"
	body := func(v, c, dist string) string {
		return fmt.Sprintf(`{"version":%q,"commit":%q,"built":"2026-11-25T21:26:37Z","distribution":%q,"update_available":"0.11.4"}`, v, c, dist)
	}
	tests := []struct {
		name             string
		v, c, date, dist string
		hzV, hzC, hzDist string
		wantOwn          bool
	}{
		{"the daemon's build", "0.11.3", "272a2ff", "2026-11-25T21:26:37Z", "release", "0.11.3+272a2ff", "272a2ff", "release", false},
		{"built on another clock", "0.11.3", "272a2ff", "2026-11-26T03:10:00Z", "release", "0.11.3+272a2ff", "272a2ff", "release", false},
		{"an older release", "0.11.2", "1f0e2d3", "2026-11-20T18:00:00Z", "release", "0.11.3+272a2ff", "272a2ff", "release", true},
		{"a newer release", "0.11.4", "9a8b7c6", "2026-12-01T10:00:00Z", "release", "0.11.3+272a2ff", "272a2ff", "release", true},
		{"the same tag, a later commit", "0.11.3", "abc1234", "2026-11-26T03:10:00Z", "release", "0.11.3+272a2ff", "272a2ff", "release", true},
		{"the same commit, a source build", "0.11.3", "272a2ff", "2026-11-25T21:26:37Z", "source", "0.11.3+272a2ff", "272a2ff", "release", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			seamVersionOwnStamp(t, tt.v, tt.c, tt.date, tt.dist)
			e, out, _ := healthzOnly(t, body(tt.hzV, tt.hzC, tt.hzDist))
			require.Equal(t, 0, dispatch(context.Background(), e, []string{"version"}))
			want := daemon
			if tt.wantOwn {
				want += fmt.Sprintf("seam %s (commit %s, built %s, %s build)\n", tt.v, tt.c, tt.date, tt.dist)
			}
			want += "update available: v0.11.4 (seamlessd update --check on the daemon's machine shows how to update)\n"
			require.Equal(t, want, out.String())
		})
	}
}

// A daemon from before /healthz named its distribution is compared on version
// and commit alone, and an unstamped pair (commit unknown on both) on version.
func TestSeamVersionOwn_OlderDaemonsAndUnknownCommits(t *testing.T) {
	seamVersionOwnStamp(t, "0.6.0", "unknown", "unknown", "source")
	e, out, _ := healthzOnly(t, `{"version":"0.6.0","commit":"unknown","built":"unknown"}`)
	require.Equal(t, 0, dispatch(context.Background(), e, []string{"version"}))
	require.Equal(t, "seamlessd 0.6.0 (commit unknown, built unknown)\n", out.String())

	e, out, _ = healthzOnly(t, `{"version":"0.5.9+1a2b3c4","commit":"1a2b3c4","built":"b"}`)
	require.Equal(t, 0, dispatch(context.Background(), e, []string{"version"}))
	require.Equal(t, "seamlessd 0.5.9 (commit 1a2b3c4, built b)\nseam 0.6.0 (commit unknown, built unknown, source build)\n", out.String())
}

// --json is the daemon's /healthz answer itself, byte for byte: nothing of
// seam's joins it, whether or not seam's build differs.
func TestSeamVersionOwn_JSONIsTheDaemonsAnswerAlone(t *testing.T) {
	seamVersionOwnStamp(t, "0.11.2", "1f0e2d3", "b", "release")
	const body = `{"status":"ok","version":"0.11.3+272a2ff","commit":"272a2ff","built":"b","distribution":"release"}`
	e, out, _ := healthzOnly(t, body)
	require.Equal(t, 0, dispatch(context.Background(), e, []string{"version", "--json"}))
	require.Equal(t, body+"\n", out.String())
}
