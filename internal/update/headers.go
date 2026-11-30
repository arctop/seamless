package update

// Build headers: how the processes of one install tell each other which
// release they run, so a part that has fallen behind can be named and updated
// (plan:client-updates). Every value is a build token (BuildToken), and every
// reader parses it with ParseBuild: only a published release's version is
// ever compared or shown (Text shown to an agent or the owner is built from
// parsed versions, never from what a header said).

import "strings"

const (
	// SeamBuildHeader is the request header seam sets on every hook request
	// it makes: its own build token. A daemon compares it with its own
	// version to tell the owner that the seam a computer's hooks run is
	// behind.
	SeamBuildHeader = "X-Seamless-Build-Seam"
	// RelayBuildHeader is the request header a relay sets on every request it
	// forwards: the build token of the seamlessd it runs, after removing any
	// copy its local caller sent. It is deliberately not under
	// devices.RelayAttributePrefix: a server before this header refuses any
	// X-Seamless-Relay-* header it does not know, and would refuse every
	// request of a relay that sent one. The server's edge reads it only on a
	// request an active relay credential authenticated, and removes it from
	// every other request before any route runs.
	RelayBuildHeader = "X-Seamless-Build-Relay"
	// ServerBuildHeader is the response header a daemon sets on its answer to
	// a session-start hook: its own build token. A client computer's seam
	// follows it (D-1: clients follow the server's version, never GitHub's
	// latest).
	ServerBuildHeader = "X-Seamless-Build-Server"
)

// sourceBuildSuffix marks a build token that names no published release.
const sourceBuildSuffix = "+source"

// BuildToken is the value a build header carries for a binary of this
// distribution and version: the bare "X.Y.Z" of a release build
// (IsReleaseBuild), and the version with "+source" appended for anything
// else -- make install, go build, a goreleaser snapshot -- which ParseBuild
// therefore never reads as a release, whatever number it carries.
func BuildToken(distribution, version string) string {
	if IsReleaseBuild(distribution, version) {
		return version
	}
	v := strings.TrimSpace(version)
	if v == "" {
		v = "0.0.0-dev"
	}
	if strings.HasSuffix(v, sourceBuildSuffix) {
		return v
	}
	return v + sourceBuildSuffix
}

// ParseBuild reads a build header's value: the version of a published
// release in BuildToken's one spelling ("0.11.3", no "v"), and ok=false for
// anything else -- an absent header, a source build's token, a malformed or
// oddly spelled value.
func ParseBuild(token string) (Version, bool) {
	t := strings.TrimSpace(token)
	v, ok := Parse(t)
	if !ok || v.String() != t {
		return Version{}, false
	}
	return v, true
}
