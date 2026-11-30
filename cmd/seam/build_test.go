package main

import (
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/update"
)

// seamVersionOwnInfo is a synthetic build info: the main module's version and
// vcs settings as alternating key/value pairs.
func seamVersionOwnInfo(mainVersion string, kv ...string) *debug.BuildInfo {
	info := &debug.BuildInfo{Main: debug.Module{Path: "github.com/arctop/seamless", Version: mainVersion}}
	for i := 0; i+1 < len(kv); i += 2 {
		info.Settings = append(info.Settings, debug.BuildSetting{Key: kv[i], Value: kv[i+1]})
	}
	return info
}

// seamVersionOwnGit is what `go build` records in a git checkout.
func seamVersionOwnGit(mainVersion string, modified bool) *debug.BuildInfo {
	mod := "false"
	if modified {
		mod = "true"
	}
	return seamVersionOwnInfo(mainVersion, "vcs", "git", "vcs.revision", "2d3e1be73770fa365727bbf88648ee15a030de4f",
		"vcs.time", "2026-10-09T04:33:12Z", "vcs.modified", mod)
}

// seam names an unstamped build the way seamlessd does
// (cmd/seamlessd/buildinfo_test.go's TestResolveBuildMeta), so `seam version`
// compares the two binaries of one `go install` or `go build` like with like;
// any stamp wins wholesale, and the distribution only ever comes from one.
func TestSeamVersionOwn_ResolveOwnBuild(t *testing.T) {
	unstamped := seamBuild{version: devVersion, commit: unknownBuildInfo, date: unknownBuildInfo, distribution: update.DistributionSource}
	tests := []struct {
		name    string
		stamped seamBuild
		info    *debug.BuildInfo
		want    seamBuild
	}{
		{"module proxy install of a release", unstamped, seamVersionOwnInfo("v0.6.0"),
			seamBuild{"0.6.0", "unknown", "unknown", "source"}},
		{"module proxy install of an untagged commit", unstamped, seamVersionOwnInfo("v0.6.1-0.20261009043312-2d3e1be73770"),
			seamBuild{"0.6.1-0.20261009043312-2d3e1be73770", "unknown", "unknown", "source"}},
		{"go build at a clean tag", unstamped, seamVersionOwnGit("v0.6.0", false),
			seamBuild{"0.6.0", "2d3e1be", "2026-10-09T04:33:12Z", "source"}},
		{"go build at a dirty tag", unstamped, seamVersionOwnGit("v0.6.0+dirty", true),
			seamBuild{"0.6.0-dirty", "2d3e1be", "unknown", "source"}},
		{"go build past a tag, dirty", unstamped, seamVersionOwnGit("v0.6.1-0.20261009043312-2d3e1be73770+dirty", true),
			seamBuild{"0.6.1-0.20261009043312-2d3e1be73770-dirty", "2d3e1be", "unknown", "source"}},
		{"go test or -buildvcs=false", unstamped, seamVersionOwnInfo("(devel)"), unstamped},
		{"no build info at all", unstamped, nil, unstamped},
		{"a release stamp wins", seamBuild{"0.11.3", "272a2ff", "2026-11-25T21:26:37Z", "release"},
			seamVersionOwnGit("v0.11.3-0.20261125212637-272a2ff60929", false),
			seamBuild{"0.11.3", "272a2ff", "2026-11-25T21:26:37Z", "release"}},
		{"the Makefile's dev stamp off a tag wins", seamBuild{devVersion, "1a2b3c4", "2026-11-30T20:00:00Z", "source"},
			seamVersionOwnGit("v0.6.0", false),
			seamBuild{devVersion, "1a2b3c4", "2026-11-30T20:00:00Z", "source"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, resolveOwnBuild(tt.stamped, tt.info))
		})
	}
}

// ownBuild reads the stamps, which win over whatever the test binary's own
// build info says.
func TestSeamVersionOwn_OwnBuildReadsTheStamps(t *testing.T) {
	seamVersionOwnStamp(t, "0.11.2", "1f0e2d3", "2026-11-20T18:00:00Z", update.DistributionRelease)
	require.Equal(t, seamBuild{"0.11.2", "1f0e2d3", "2026-11-20T18:00:00Z", "release"}, ownBuild())
	require.Equal(t, "seam 0.11.2 (commit 1f0e2d3, built 2026-11-20T18:00:00Z, release build)", ownVersionLine(ownBuild()))
	// The stamps the build header and the unattended jobs read are untouched
	// by any of this: only a release stamp is a release.
	require.Equal(t, "0.11.2", buildToken())
	require.True(t, isReleaseBuild())
}
