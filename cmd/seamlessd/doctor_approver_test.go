package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/update"
)

// approverDoctorWorld is a Mac whose home is a temp dir, with the app at the
// version given ("" installs none) and this seamlessd at own.
func approverDoctorWorld(t *testing.T, appVersion string, own string) (approverDoctorFacts, string) {
	t.Helper()
	home := t.TempDir()
	app := filepath.Join(home, "Applications", "Seamless Approve.app")
	if appVersion != "" {
		require.NoError(t, os.MkdirAll(filepath.Join(app, "Contents"), 0o755))
	}
	return approverDoctorFacts{
		goos: "darwin",
		home: func() (string, error) { return home, nil },
		appVersion: func(plist string) (string, error) {
			require.Equal(t, filepath.Join(app, "Contents", "Info.plist"), plist)
			if appVersion == "unreadable" {
				return "", errors.New("plutil cannot read SeamlessVersion")
			}
			return appVersion, nil
		},
		own: func() (update.Version, bool) { return update.ParseBuild(own) },
	}, app
}

// The row compares the installed app's release with this seamlessd's, and is
// not there at all where the app is not installed or off macOS.
func TestApproverAppDoctor_Rows(t *testing.T) {
	for _, tc := range []struct {
		name, app, own string
		status         checkStatus
		want           string // "" is no row
	}{
		{name: "not installed", app: "", own: "0.11.4"},
		{name: "the same release", app: "0.11.4", own: "0.11.4", status: statusOK, want: "is 0.11.4, this release"},
		{name: "older", app: "0.8.1", own: "0.11.4", status: statusWarn,
			want: "is 0.8.1, older than this release (0.11.4): a session start's seam replaces it with its own release, keeping its Touch ID key; " +
				"seam touchid update does it now, or says why it does not"},
		{name: "newer", app: "0.12.0", own: "0.11.4", status: statusInfo, want: "is 0.12.0, newer than this seamlessd (0.11.4): seam never downgrades it"},
		{name: "a development build", app: "0.0.0-dev", own: "0.11.4", status: statusInfo,
			want: `is a local or development build (version "0.0.0-dev"): seam leaves it alone, and seam touchid enroll replaces it with a release`},
		{name: "a long odd version", app: "0.1\x1b[2J" + string(make([]byte, 60)), own: "0.11.4", status: statusInfo, want: `(version "0.1\x1b[2J`},
		{name: "unreadable", app: "unreadable", own: "0.11.4", status: statusWarn,
			want: "names no version that can be read (plutil cannot read SeamlessVersion): seam touchid enroll installs this seam's release of it"},
		{name: "a source seamlessd", app: "0.8.1", own: "0.0.0-dev+source", status: statusInfo,
			want: "is 0.8.1; this seamlessd is not a release build, so there is no release to compare it with"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, app := approverDoctorWorld(t, tc.app, tc.own)
			rows := approverAppRows(f)
			if tc.want == "" {
				require.Empty(t, rows)
				return
			}
			require.Len(t, rows, 1)
			require.Equal(t, approverDoctorName, rows[0].name)
			require.Equal(t, tc.status, rows[0].status)
			if tc.name != "a long odd version" {
				require.Equal(t, "Seamless Approve at "+app+" "+tc.want, rows[0].detail)
				return
			}
			require.Contains(t, rows[0].detail, tc.want)
			require.NotContains(t, rows[0].detail, "\x1b", "a control character is escaped")
			require.Contains(t, rows[0].detail, `...")`, "a long value is cut short")
		})
	}

	f, _ := approverDoctorWorld(t, "0.8.1", "0.11.4")
	f.goos = "linux"
	require.Empty(t, approverAppRows(f), "macOS only")
	f, _ = approverDoctorWorld(t, "0.8.1", "0.11.4")
	f.home = func() (string, error) { return "", errors.New("no home") }
	require.Empty(t, approverAppRows(f))

	// A file, or a link, at the app's path is no installed app.
	f, app := approverDoctorWorld(t, "", "0.11.4")
	require.NoError(t, os.MkdirAll(filepath.Dir(app), 0o755))
	require.NoError(t, os.WriteFile(app, []byte("x"), 0o644))
	require.Empty(t, approverAppRows(f))
}

// On this machine, with a home that holds no app, the row is not there; and
// the host's reader asks plutil, which reads an XML and a binary plist alike.
func TestApproverAppDoctor_OnThisMachine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	require.Empty(t, approverAppChecks(), "no app in this home")

	if runtime.GOOS != "darwin" {
		t.Skip("plutil is macOS's")
	}
	plist := filepath.Join(t.TempDir(), "Info.plist")
	require.NoError(t, os.WriteFile(plist, []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleIdentifier</key>
	<string>com.arctop.seamless.approve</string>
	<key>SeamlessVersion</key>
	<string>0.8.1</string>
</dict>
</plist>
`), 0o644))
	got, err := plistSeamlessVersion(plist)
	require.NoError(t, err)
	require.Equal(t, "0.8.1", got)

	require.NoError(t, exec.Command("/usr/bin/plutil", "-convert", "binary1", plist).Run())
	raw, err := os.ReadFile(plist)
	require.NoError(t, err)
	require.Equal(t, "bplist", string(raw[:6]))
	got, err = plistSeamlessVersion(plist)
	require.NoError(t, err)
	require.Equal(t, "0.8.1", got)

	require.NoError(t, os.WriteFile(plist, []byte(`<plist version="1.0"><dict></dict></plist>`), 0o644))
	_, err = plistSeamlessVersion(plist)
	require.ErrorContains(t, err, "plutil cannot read SeamlessVersion from "+plist)
}

// Landed with doctor.go's and doctor_daemon_account.go's registration: the
// row is in both reports that describe this machine's agent clients, a
// server's without peer_auth (agentClientChecks) and a client's
// (clientChecks), beside the hooks' seam; under peer_auth the daemon's config
// stands for its client rows with one row, which names no app.
func TestApproverAppDoctor_InTheClientReports(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the row is macOS's")
	}
	dir := t.TempDir()
	writeClientConfig(t, dir, "http://127.0.0.1:1", filepath.Join(dir, "seamless-data"))
	contents := filepath.Join(dir, "Applications", "Seamless Approve.app", "Contents")
	require.NoError(t, os.MkdirAll(contents, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(contents, "Info.plist"),
		[]byte(`<plist version="1.0"><dict><key>SeamlessVersion</key><string>0.8.1</string></dict></plist>`), 0o644))

	cfg, err := config.Load()
	require.NoError(t, err)
	require.True(t, cfg.IsClient())
	require.Contains(t, checkNames(clientChecks(cfg)), approverDoctorName)

	server := config.Defaults()
	d := doctorDB{why: "no database yet"}
	require.Contains(t, checkNames(agentClientChecks(server, d)), approverDoctorName)
	server.PeerAuth.Enabled = true
	require.NotContains(t, checkNames(agentClientChecks(server, d)), approverDoctorName)
}
