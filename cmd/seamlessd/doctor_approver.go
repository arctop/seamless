package main

// Doctor's "Touch ID app" row (plan:client-updates): on a Mac where the owner
// installed Seamless Approve (seam touchid enroll), the app's release beside
// this seamlessd's. The app is opt-in, so where it is absent the row is not
// there at all, and it exists only on macOS.
//
// seam keeps the app at its own release (seam touchid update, which a session
// start runs on its own when a release seam finds the app older), replacing
// the app without enrolling again. An app older than this release is one that
// update has not reached yet: a seam behind the daemon, a failure it is
// waiting out, the app open at the time, or a seam that leaves it alone (no
// Developer ID, another team's app). seam touchid update, run by hand, says
// which. The row reads the app's Info.plist and changes nothing.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/update"
)

// approverDoctorName is the row's name.
const approverDoctorName = "Touch ID app"

// approverDoctorTimeout bounds the one plutil run that reads the version.
const approverDoctorTimeout = 5 * time.Second

// approverDoctorFacts is what the row reads of the machine, injectable for
// tests.
type approverDoctorFacts struct {
	goos string
	home func() (string, error)
	// appVersion reads the SeamlessVersion an app's Info.plist carries, as
	// written (scripts/approver/build.sh stamps it: a release's is the bare
	// X.Y.Z of its tag).
	appVersion func(plist string) (string, error)
	// own is this seamlessd's release, ok false for any other build.
	own func() (update.Version, bool)
}

// hostApproverDoctorFacts reads this machine.
func hostApproverDoctorFacts() approverDoctorFacts {
	return approverDoctorFacts{goos: runtime.GOOS, home: os.UserHomeDir, appVersion: plistSeamlessVersion, own: ownSeamlessdRelease}
}

// ownSeamlessdRelease is this seamlessd's version when it is a published
// release build.
func ownSeamlessdRelease() (update.Version, bool) {
	if !update.IsReleaseBuild(distribution, version) {
		return update.Version{}, false
	}
	return update.Parse(version)
}

// plistSeamlessVersion asks plutil for an Info.plist's SeamlessVersion, which
// reads an XML and a binary property list alike.
func plistSeamlessVersion(plist string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), approverDoctorTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", "SeamlessVersion", "raw", "-o", "-", plist).Output()
	if err != nil {
		return "", fmt.Errorf("plutil cannot read SeamlessVersion from %s: %w", plist, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// approverAppChecks is the row on this machine.
func approverAppChecks() []check {
	return approverAppRows(hostApproverDoctorFacts())
}

// approverAppRows is the row for the app f finds: none off macOS or where the
// app is not installed.
func approverAppRows(f approverDoctorFacts) []check {
	if f.goos != "darwin" {
		return nil
	}
	home, err := f.home()
	if err != nil {
		return nil
	}
	app := filepath.Join(home, "Applications", "Seamless Approve.app")
	if fi, err := os.Lstat(app); err != nil || !fi.IsDir() {
		return nil
	}
	row := func(status checkStatus, format string, a ...any) []check {
		return []check{{status, approverDoctorName, fmt.Sprintf("Seamless Approve at %s ", app) + fmt.Sprintf(format, a...)}}
	}
	raw, err := f.appVersion(filepath.Join(app, "Contents", "Info.plist"))
	if err != nil {
		return row(statusWarn, "names no version that can be read (%v): seam touchid enroll installs this seam's release of it", err)
	}
	have, ok := update.ParseBuild(raw)
	if !ok {
		return row(statusInfo, "is a local or development build (version %q): seam leaves it alone, and seam touchid enroll replaces it with a release", shortVersion(raw))
	}
	own, ownOK := f.own()
	switch {
	case !ownOK:
		return row(statusInfo, "is %s; this seamlessd is not a release build, so there is no release to compare it with", have)
	case have.Compare(own) == 0:
		return row(statusOK, "is %s, this release", have)
	case have.Compare(own) > 0:
		return row(statusInfo, "is %s, newer than this seamlessd (%s): seam never downgrades it", have, own)
	}
	return row(statusWarn, "is %s, older than this release (%s): a session start's seam replaces it with its own release, keeping its Touch ID key; "+
		"seam touchid update does it now, or says why it does not", have, own)
}

// shortVersion keeps an unparsed version to one short value: it came from a
// file under the owner's home, which agents can write. %q escapes the rest.
func shortVersion(raw string) string {
	if r := []rune(raw); len(r) > 40 {
		return string(r[:40]) + "..."
	}
	return raw
}
