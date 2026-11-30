package main

// seam version -- the running daemon's version, and seam's own build when it
// differs.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/arctop/seamless/internal/update"
)

var versionCmd = spec("version", groupObservability, "the running daemon's version, and seam's own when it differs",
	noArgs(), bindVersion, runVersion).
	withLong(`Prints the version of the daemon this CLI is configured to talk to, in
the same form as ` + "`seamlessd version`" + `, then this seam's own build when it
differs from the daemon's:

    seamlessd 0.3.8 (commit 6d664d2, built 2026-07-18T09:12:04Z, release build)
    seam 0.3.7 (commit 1f0e2d3, built 2026-07-02T16:40:11Z, release build)

Both are shown because the binaries of one install do not always move
together. Only the daemon can report what is actually RUNNING -- a daemon
nobody restarted still serves its old version beside newer binaries -- so its
line comes from its /healthz. seam is updated apart from it: a client
computer's seam follows its server at a session start, and a copy of seam
the hooks run (your own beside your seamlessd under peer_auth, root's, one on
PATH) moves only when that copy is updated. seam's line is left out when its
version, commit and distribution are the daemon's; the build date is not
compared, because each half of a release is built on its own clock. The line
describes this seam binary: the hooks may run another (seamlessd
install-hooks --seam names the one they run).

When the daemon cannot be reached, or what answered is not a health answer,
seam still prints its own line and the command fails: the line is labeled as
seam's, so it cannot pass for the daemon's, and it is the one build left to
report.

--json prints the daemon's /healthz answer itself, as the daemon sent it, and
nothing of seam's.`)

type versionOpts struct {
	asJSON *bool
}

func bindVersion(fs *flag.FlagSet) *versionOpts {
	return &versionOpts{asJSON: jsonFlag(fs, "print the daemon's /healthz answer as-is (for jq)")}
}

// runVersion prints the running daemon's version, in seamlessd's own phrasing,
// and then seam's own build when it is not the daemon's.
//
// /healthz reports version as buildVersion() ("0.3.8+1a2b3c4") plus commit and
// built separately, which is everything `seamlessd version` prints -- so seam
// reassembles that one line rather than inventing a second format for the same
// fact, and prints its own build in the same form.
func runVersion(_ context.Context, e *env, o *versionOpts, _ []string) error {
	if *o.asJSON {
		return printHealthz(e)
	}
	own := ownBuild()
	hz, err := daemonHealth(e)
	if err != nil {
		// The daemon's build is unknown, so seam's is the only one to show,
		// labeled as seam's; the command still fails.
		fmt.Fprintln(e.stdout, ownVersionLine(own))
		return err
	}

	// A daemon new enough to report its distribution gets it in the line, as
	// `seamlessd version` prints it; an older one is printed as it always was.
	build := ""
	if d := str(hz["distribution"]); d == update.DistributionRelease || d == update.DistributionSource {
		build = ", " + d + " build"
	}
	fmt.Fprintf(e.stdout, "seamlessd %s (commit %s, built %s%s)\n",
		versionOf(str(hz["version"])), str(hz["commit"]), str(hz["built"]), build)
	if !sameBuild(own, hz) {
		fmt.Fprintln(e.stdout, ownVersionLine(own))
	}
	if line := updateAvailableLine(hz); line != "" {
		fmt.Fprintln(e.stdout, line)
	}
	return nil
}

// healthzAnswer asks the daemon this CLI is configured for for its /healthz,
// returning the answer and the daemon's address for errors.
func healthzAnswer(e *env) (*http.Response, string, error) {
	cfg, err := e.loadConfig()
	if err != nil {
		return nil, "", err
	}
	client, err := cfg.HTTPClient(healthTimeout)
	if err != nil {
		return nil, "", err
	}
	resp, err := client.Get(cfg.ServerURL() + "/healthz")
	if err != nil {
		return nil, "", fmt.Errorf("server unreachable at %s: %w", cfg.DaemonAddress(), err)
	}
	return resp, cfg.DaemonAddress(), nil
}

// printHealthz is --json: the daemon's /healthz answer, as it sent it.
func printHealthz(e *env) error {
	resp, addr, err := healthzAnswer(e)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("unreadable health response from %s: %w", addr, err)
	}
	if !json.Valid(body) {
		return fmt.Errorf("unreadable health response from %s: not JSON", addr)
	}
	return writeRaw(e.stdout, body)
}

// daemonHealth is the daemon's /healthz answer, decoded.
func daemonHealth(e *env) (map[string]any, error) {
	resp, addr, err := healthzAnswer(e)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var hz map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&hz); err != nil {
		return nil, fmt.Errorf("unreadable health response from %s: %w", addr, err)
	}
	return hz, nil
}

// ownVersionLine is seam's own build, in the daemon line's form.
func ownVersionLine(b seamBuild) string {
	build := ""
	if b.distribution != "" {
		build = ", " + b.distribution + " build"
	}
	return fmt.Sprintf("seam %s (commit %s, built %s%s)", b.version, b.commit, b.date, build)
}

// sameBuild reports whether the daemon's /healthz names seam's own build: the
// same version and commit, and the same distribution when the daemon reports
// one (a daemon from before it did is older than any seam that compares).
// Version and commit name the code -- the Makefile stamps the last tag as the
// version of every build after it, so the commit is what tells them apart --
// and the distribution names how the binary updates. The build date is left
// out: a release's darwin binaries are built on the owner's Mac and its linux
// and windows ones in CI, each stamped with its own start, so the seam and
// the daemon of one release on two computers differ in date alone.
func sameBuild(own seamBuild, hz map[string]any) bool {
	if versionOf(str(hz["version"])) != own.version || str(hz["commit"]) != own.commit {
		return false
	}
	d := str(hz["distribution"])
	return d == "" || d == own.distribution
}

// updateAvailableLine is the one extra line version and status print when the
// daemon's background check has seen a newer release (/healthz
// "update_available"), or "" when it has not. The value is printed only once it
// parses as a release version: the line is for the owner, and the daemon is
// the one machine that knows how it was installed, so the line sends them
// there instead of guessing a command.
func updateAvailableLine(hz map[string]any) string {
	v, ok := update.Parse(str(hz["update_available"]))
	if !ok {
		return ""
	}
	return fmt.Sprintf("update available: v%s (seamlessd update --check on the daemon's machine shows how to update)", v)
}

// versionOf strips the "+commit" suffix from the daemon's buildVersion, since
// `seamlessd version` prints the bare version and the commit separately. A
// version without the suffix (an unlinked dev build) passes through unchanged.
func versionOf(s string) string {
	base, _, _ := strings.Cut(s, "+")
	return base
}
