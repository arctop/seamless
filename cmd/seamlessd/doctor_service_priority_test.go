package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Every launchd service file Seamless writes or documents names the
// ProcessType: one that does not is throttled below the programs whose hooks
// wait for it.
func TestEveryLaunchdServiceFileNamesItsProcessType(t *testing.T) {
	read := func(parts ...string) string {
		raw, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, parts...)...))
		require.NoError(t, err)
		return string(raw)
	}
	install := read("docs", "install")
	i := strings.Index(install, "<!DOCTYPE plist")
	j := strings.Index(install, "</plist>")
	require.True(t, i >= 0 && j > i, "docs/install writes a plist")
	for name, plist := range map[string]string{
		"make install":          read("deploy", "launchd", launchdLabel+".plist"),
		"docs/install":          install[i : j+len("</plist>")],
		"peer-auth setup":       pasDaemonPlist(pasPlan{Account: "_seamless"}),
		"relay":                 clientRelayPlist(),
		"service.md, peer_auth": docBlock(t, "docs-src/reference/service.md", "## A system service for peer_auth", "xml"),
		"service.md, relay":     docBlock(t, "docs-src/reference/service.md", "## The relay's service on a Client", "xml"),
	} {
		require.Equal(t, launchdProcessType, plistString([]byte(plist), "ProcessType"), name)
	}
}

func TestServicePriorityChecks(t *testing.T) {
	const daemon = "/Library/LaunchDaemons/com.arctop.seamless.daemon.plist"
	right := pasDaemonPlist(pasPlan{Account: "_seamless"})
	old := strings.Replace(right, "  <key>ProcessType</key>       <string>Interactive</string>\n", "", 1)
	require.NotEqual(t, right, old)
	rows := func(goos string, files map[string]string) []check {
		return servicePriorityChecks(goos, "/h", func(p string) ([]byte, error) {
			if s, ok := files[filepath.ToSlash(p)]; ok {
				return []byte(s), nil
			}
			return nil, fs.ErrNotExist
		})
	}
	require.Empty(t, rows("darwin", nil), "no service file")
	require.Empty(t, rows("darwin", map[string]string{daemon: right}), "the file setup writes")
	require.Empty(t, rows("linux", map[string]string{daemon: old}), "launchd is macOS's")

	got := rows("darwin", map[string]string{daemon: old})
	require.Len(t, got, 1)
	require.Equal(t, statusWarn, got[0].status)
	require.Equal(t, "service priority", got[0].name)
	require.Contains(t, got[0].detail, "/usr/bin/sudo /usr/bin/plutil -replace ProcessType -string Interactive "+daemon+
		" && /usr/bin/sudo /bin/launchctl bootout system/com.arctop.seamless.daemon"+
		" && /usr/bin/sudo /bin/launchctl bootstrap system "+daemon)

	background := strings.Replace(right, "<string>Interactive</string>", "<string>Background</string>", 1)
	require.Len(t, rows("darwin", map[string]string{daemon: background}), 1, "another type is throttled too")

	got = rows("darwin", map[string]string{"/h/Library/LaunchAgents/com.arctop.seamless.plist": installerPlist})
	require.Len(t, got, 1)
	require.Contains(t, got[0].detail, "re-run the installer")
}

func TestPlistString(t *testing.T) {
	const doc = `<plist version="1.0"><dict>
<key>EnvironmentVariables</key><dict><key>ProcessType</key><string>nested</string></dict>
<key>ProgramArguments</key><array><string>ProcessType</string><string>x</string></array>
<key>RunAtLoad</key><true/><key>Label</key><string> a.b </string></dict></plist>`
	require.Equal(t, "a.b", plistString([]byte(doc), "Label"))
	require.Empty(t, plistString([]byte(doc), "ProcessType"), "only a top-level key counts")
	require.Empty(t, plistString([]byte(doc), "RunAtLoad"), "not a string")
	require.Empty(t, plistString([]byte("not xml <"), "Label"))
}
