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
	"strings"

	"github.com/arctop/seamless/internal/update"
)

// version, commit and buildDate are link-time build metadata
// (-X main.version=... and so on). The defaults are the dev sentinel and
// "unknown", as seamlessd's are.
var version = devVersion

// commit and buildDate are what `seam version` prints of seam's own build
// beside its version (ownBuild).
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

// seamBuild is seam's own build as `seam version` prints it, in the fields
// `seamlessd version` prints of the daemon.
type seamBuild struct {
	version, commit, date, distribution string
}

// ownCommitLen is the short commit the stamps carry (`git rev-parse --short`
// in the Makefile, .ShortCommit in goreleaser), as seamlessd's
// shortCommitLen.
const ownCommitLen = 7

// ownBuild is this seam's build for `seam version` to print: the link-time
// stamps, or, for a build no stamp touched, what the toolchain recorded
// (resolveOwnBuild). It is for the owner's eyes only: buildToken and
// isReleaseBuild keep to the stamps.
func ownBuild() seamBuild {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		info = nil
	}
	return resolveOwnBuild(seamBuild{version: version, commit: commit, date: buildDate, distribution: distribution}, info)
}

// resolveOwnBuild is seamlessd's resolveBuildMeta (cmd/seamlessd/buildinfo.go)
// for seam, so the two binaries of one `go install` or `go build` name their
// builds alike and `seam version` compares like with like. Any stamp wins
// wholesale. For a build whose version, commit and date are all still the
// in-source defaults: the version is the module version without its "v" and
// any "+..." suffix ("(devel)" and "" keep the default), with "-dirty" for a
// modified checkout; the commit is the VCS revision cut to ownCommitLen; the
// date is the commit time of a clean checkout. The distribution is never
// read from the toolchain: only the release pipeline stamps one.
func resolveOwnBuild(stamped seamBuild, info *debug.BuildInfo) seamBuild {
	if info == nil || stamped.version != devVersion || stamped.commit != unknownBuildInfo || stamped.date != unknownBuildInfo {
		return stamped
	}
	var revision, vcsTime string
	var modified bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.time":
			vcsTime = s.Value
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}
	out := stamped
	if v := info.Main.Version; v != "" && v != "(devel)" {
		v, _, _ = strings.Cut(v, "+")
		out.version = strings.TrimPrefix(v, "v")
		if modified {
			out.version += "-dirty"
		}
	}
	if revision != "" {
		out.commit = revision[:min(len(revision), ownCommitLen)]
	}
	if vcsTime != "" && !modified {
		out.date = vcsTime
	}
	return out
}
