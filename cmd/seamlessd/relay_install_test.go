package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// relayUpgradeTestSum is a SHA-256 as clientExeSHA256 writes it.
var relayUpgradeTestSum = strings.Repeat("ab", 32)

// `seamlessd relay upgrade`'s commands, word for word on macOS and on Linux:
// root's top and bin directories made root's again, block 2's copy, check
// and move of this seamlessd, then the relay's restart. Every tool by its
// full path; every path the POSIX one printed for that computer.
func TestRelayUpgradeBlocks_WordForWord(t *testing.T) {
	src := "/h/.local/bin/seamlessd"
	check := "echo '" + relayUpgradeTestSum + "  /opt/seamless/bin/.seamlessd.new' | /usr/bin/sudo "
	why := "root's copy of seamlessd: your shell reads this one, root stages it in its own directory, checks its SHA-256 and moves it into place"
	restart := "restart the relay, which runs the binary it started with until then"
	require.Equal(t, [][]string{{why,
		"/usr/bin/sudo /usr/bin/install -d -o root -g wheel -m 0755 /opt/seamless /opt/seamless/bin",
		"/usr/bin/sudo /usr/bin/install -m 0600 /dev/null /opt/seamless/bin/.seamlessd.new",
		"/usr/bin/sudo /usr/bin/tee /opt/seamless/bin/.seamlessd.new >/dev/null < /h/.local/bin/seamlessd",
		check + "/usr/bin/shasum -a 256 -c",
		"/usr/bin/sudo /usr/sbin/chown root:wheel /opt/seamless/bin/.seamlessd.new",
		"/usr/bin/sudo /bin/chmod 0755 /opt/seamless/bin/.seamlessd.new",
		"/usr/bin/sudo /bin/mv -f /opt/seamless/bin/.seamlessd.new /opt/seamless/bin/seamlessd",
	}, {restart, "/usr/bin/sudo /bin/launchctl kickstart -k system/com.arctop.seamless.relay"}},
		clientRelayUpgradeBlocks("darwin", src, relayUpgradeTestSum))
	require.Equal(t, [][]string{{why,
		"/usr/bin/sudo /usr/bin/install -d -o root -g root -m 0755 /opt/seamless /opt/seamless/bin",
		"/usr/bin/sudo /usr/bin/install -m 0600 /dev/null /opt/seamless/bin/.seamlessd.new",
		"/usr/bin/sudo /usr/bin/tee /opt/seamless/bin/.seamlessd.new >/dev/null < /h/.local/bin/seamlessd",
		check + "/usr/bin/sha256sum -c",
		"/usr/bin/sudo /bin/chown root:root /opt/seamless/bin/.seamlessd.new",
		"/usr/bin/sudo /bin/chmod 0755 /opt/seamless/bin/.seamlessd.new",
		"/usr/bin/sudo /bin/mv -f /opt/seamless/bin/.seamlessd.new /opt/seamless/bin/seamlessd",
	}, {restart, "/usr/bin/sudo /bin/systemctl restart seamless-relay"}},
		clientRelayUpgradeBlocks("linux", src, relayUpgradeTestSum))

	// A path with a space, a quote or a metacharacter is one quoted word.
	text := rootstepChain(clientRelayUpgradeBlocks("linux", "/h/my bin/o'k;d", relayUpgradeTestSum)[0][1:])
	require.Contains(t, text, `>/dev/null < '/h/my bin/o'\''k;d' &&`)
}

// The upgrade reuses block 2's builder: its copy, check and move are block
// 2's commands word for word, and nothing else of the root step runs -- no
// account or group, none of the relay's own directories, no certificate, no
// pin, no pairing, no service written or loaded.
func TestRelayUpgradeBlocks_AreBlockTwosCopyAlone(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		p := rootstepPlan(goos)
		p.caPEM = "-----BEGIN CERTIFICATE-----\nQUJD\n-----END CERTIFICATE-----\n"
		setup := clientRelayRootStep(p)[1][1:]
		up := clientRelayUpgradeBlocks(goos, p.source, p.sha256)
		require.Len(t, up, 2, goos)
		cp := up[0][2:]
		require.Len(t, cp, 6, "%s: stage, fill, check, own, mode, move", goos)
		at := slices.Index(setup, cp[0])
		require.GreaterOrEqual(t, at, 0, "%s: block 2 stages the same way", goos)
		require.Equal(t, setup[at:at+len(cp)], cp, "%s: block 2's copy, check and move, word for word", goos)
		require.Equal(t, strings.TrimSuffix(setup[0], " /opt/seamless/etc"), up[0][1],
			"%s: block 2's first command, for root's top and bin directories alone", goos)

		text := strings.Join(slices.Concat(up[0][1:], up[1][1:]), "\n")
		for _, never := range []string{"dscl", "useradd", "groupadd", "usermod", "/opt/seamless/run", "/opt/seamless/home",
			"/opt/seamless/relay", "/opt/seamless/etc", "daemon-account", "server-ca", "relay pair", "bootstrap", "enable",
			"daemon-reload", "<<", "-u "} {
			require.NotContains(t, text, never, "%s: the upgrade runs no %q", goos, never)
		}
	}
}

// Setup's block 2 is the same after the refactor that lets the upgrade reuse
// it: word for word, on macOS and on Linux, for a first install and for an
// existing account whose pin is there.
func TestRelayUpgradeSetupBlockTwoUnchanged(t *testing.T) {
	head := func(goos, wheel string) []string {
		return []string{"the layout, root's own copy of seamlessd (no account but root can replace it), and the pin",
			"/usr/bin/sudo /usr/bin/install -d -o root -g " + wheel + " -m 0755 /opt/seamless /opt/seamless/bin /opt/seamless/etc",
			"/usr/bin/sudo /usr/bin/install -d -o _seamless -g _seamless -m 0755 /opt/seamless/run",
			"/usr/bin/sudo /usr/bin/install -d -o _seamless -g _seamless -m 0700 /opt/seamless/home /opt/seamless/relay",
			"/usr/bin/sudo /usr/bin/install -m 0600 /dev/null /opt/seamless/bin/.seamlessd.new",
			"/usr/bin/sudo /usr/bin/tee /opt/seamless/bin/.seamlessd.new >/dev/null < /h/.local/bin/seamlessd",
			"echo '" + relayUpgradeTestSum + "  /opt/seamless/bin/.seamlessd.new' | /usr/bin/sudo " + map[string]string{
				"darwin": "/usr/bin/shasum -a 256 -c", "linux": "/usr/bin/sha256sum -c"}[goos],
			"/usr/bin/sudo " + map[string]string{"darwin": "/usr/sbin/chown", "linux": "/bin/chown"}[goos] + " root:" + wheel +
				" /opt/seamless/bin/.seamlessd.new",
			"/usr/bin/sudo /bin/chmod 0755 /opt/seamless/bin/.seamlessd.new",
			"/usr/bin/sudo /bin/mv -f /opt/seamless/bin/.seamlessd.new /opt/seamless/bin/seamlessd"}
	}
	pin := []string{"seamless_uid=$(/usr/bin/id -u _seamless)",
		`printf '%s %s\n' _seamless "$seamless_uid" | /usr/bin/sudo /usr/bin/tee /opt/seamless/etc/daemon-account >/dev/null`,
		"/usr/bin/sudo /bin/chmod 0644 /opt/seamless/etc/daemon-account"}
	for goos, wheel := range map[string]string{"darwin": "wheel", "linux": "root"} {
		p := rootstepPlan(goos)
		require.Equal(t, slices.Concat(head(goos, wheel), pin), clientRelayRootStep(p)[1], goos)
		p.accountExists, p.groupExists, p.pinned = true, true, true
		require.Equal(t, head(goos, wheel), clientRelayRootStep(p)[1], goos)
	}
}

// The upgrade prints commands only from values that hold their formats, as
// the root step does.
func TestRelayUpgradeProblem(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		require.Empty(t, clientRelayUpgradeProblem(goos, "/h/.local/bin/seamlessd", relayUpgradeTestSum), goos)
	}
	for name, tc := range map[string][3]string{
		"windows":         {"windows", "/h/.local/bin/seamlessd", relayUpgradeTestSum},
		"a relative path": {"darwin", "bin/seamlessd", relayUpgradeTestSum},
		"a control":       {"linux", "/h/bin/seam\nlessd", relayUpgradeTestSum},
		"no hash":         {"darwin", "/h/.local/bin/seamlessd", ""},
		"an upper hash":   {"darwin", "/h/.local/bin/seamlessd", strings.ToUpper(relayUpgradeTestSum)},
	} {
		require.NotEmpty(t, clientRelayUpgradeProblem(tc[0], tc[1], tc[2]), name)
	}
}
