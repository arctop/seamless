package main

// seam's build stamps, linked in exactly as seamlessd's are
// (cmd/seamlessd/main.go, buildinfo.go): .goreleaser.yaml stamps a release's
// version, commit, date and main.distribution=release on both binaries (the
// darwin half through cmd/releasekit, which reads the same entries), and the
// Makefile stamps version, commit and date, never the distribution.
//
// seam reports its own build because the binaries of one install do not
// always move together: a client computer's seam follows its server, root's
// relay copy and a hooks-only copy of seam are updated apart from the daemon,
// and the Touch ID app is fetched for seam's own release. A release build
// cannot learn its version from the toolchain instead: it is built before its
// tag exists, so its build info names a pseudo-version
// (v0.11.3-0.20261125212637-272a2ff60929), which is no release.

import (
	"runtime/debug"

	"github.com/arctop/seamless/internal/update"
)

// version, commit and buildDate are link-time build metadata
// (-X main.version=... and so on). The defaults are the dev sentinel and
// "unknown", as seamlessd's are.
var version = devVersion

// commit and buildDate are read by `seam version` (step B1 of
// plan:client-updates), which drops this directive.
//
//nolint:unused // stamped with -X; seam version prints them once B1 lands
var (
	commit    = unknownBuildInfo
	buildDate = unknownBuildInfo
)

// distribution names the pipeline that produced this binary: only
// .goreleaser.yaml stamps "release" (constraint
// dev-and-fixture-daemons-never-self-update). Nothing a source build does
// unattended may key on anything else.
var distribution = update.DistributionSource

const (
	devVersion       = "0.0.0-dev"
	unknownBuildInfo = "unknown"
)

// buildToken is this seam's value for update.SeamBuildHeader: the bare
// version of a release build, a "+source" token for any other.
func buildToken() string { return update.BuildToken(distribution, version) }

// isReleaseBuild reports whether this seam is a published release: stamped
// by the release pipeline with a clean X.Y.Z version.
func isReleaseBuild() bool { return update.IsReleaseBuild(distribution, version) }

// ownReleaseVersion is this seam's release version: the release pipeline's
// stamp, or -- for a build no pipeline stamped, such as `go install
// .../cmd/seam@vX.Y.Z` -- the toolchain's record of the module version it was
// built at, when that is exactly a release tag. A build off a tag, from a
// dirty tree, or with no VCS stamp (go test, -buildvcs=false) has none, and so
// no release asset to fetch. Anything that acts unattended on the answer also
// requires isReleaseBuild.
func ownReleaseVersion() (update.Version, bool) {
	if isReleaseBuild() {
		return update.Parse(version)
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return update.Version{}, false
	}
	return update.ParseTag(info.Main.Version)
}
