package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// writeConfig writes body as a seamless.yaml in a temp dir and loads it.
func loadYAML(t *testing.T, body string) (Config, error) {
	t.Helper()
	clearSeamlessEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := filepath.Join(t.TempDir(), "seamless.yaml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return LoadFrom(path)
}

const peerBase = `
data_dir: /opt/seamless/data
peer_auth:
  enabled: true
  owner: _example_owner
  socket:
    path: /opt/seamless/run/seamlessd.sock
`

func TestPeerAuth_DefaultIsOff(t *testing.T) {
	require.Equal(t, PeerAuth{}, Defaults().PeerAuth)
	cfg, err := loadYAML(t, "addr: 127.0.0.1:8081\n")
	require.NoError(t, err)
	require.False(t, cfg.PeerAuth.Enabled)
}

func TestPeerAuth_LoadsAFullBlock(t *testing.T) {
	cfg, err := loadYAML(t, peerBase+`  locked: [example-finance, example-ops]
  restricted: [_example_agent]
`)
	require.NoError(t, err)
	pa := cfg.PeerAuth
	require.True(t, pa.Enabled)
	require.Equal(t, "_example_owner", pa.Owner)
	require.Equal(t, []string{"example-finance", "example-ops"}, pa.ReferencedProjects())
	mode, err := pa.Socket.SocketFileMode()
	require.NoError(t, err)
	require.Equal(t, uint32(0o666), mode, "an unset mode is the default")
}

func TestPeerAuth_ShapeRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml string
		want string
	}{
		{"owner missing", `
data_dir: /opt/seamless/data
peer_auth:
  enabled: true
  socket: {path: /opt/seamless/run/s.sock}
`, "peer_auth.owner is required"},
		{"socket path missing", `
data_dir: /opt/seamless/data
peer_auth: {enabled: true, owner: _example_owner}
`, "peer_auth.socket.path is required"},
		{"socket path relative", `
data_dir: /opt/seamless/data
peer_auth: {enabled: true, owner: _example_owner, socket: {path: run/s.sock}}
`, "must be absolute"},
		{"socket inside the data dir", `
data_dir: /opt/seamless/data
peer_auth: {enabled: true, owner: _example_owner, socket: {path: /opt/seamless/data/run/s.sock}}
`, "inside data_dir"},
		{"mode not octal", peerBase + "    mode: rw-rw-rw-\n", "not an octal mode"},
		{"mode beyond 0777", peerBase + "    mode: \"4777\"\n", "beyond 0777"},
		{"mode without owner rw", peerBase + "    mode: \"0066\"\n", "owner read and write"},
		// An unknown key under peer_auth is refused (KnownFields). Top-level
		// "sealed" was this row's sample until it became the lock's pre-release
		// name, which now has its own refusal (TestPeerAuth_SealedKeyRenamed);
		// "seal" keeps the property tested.
		{"a misspelled key", peerBase + "  seal: [x]\n", "field seal not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadYAML(t, tc.yaml)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}
}

// peer_auth.force_locked is the documented key; locked, its earlier name, keeps
// loading, because a config that loaded before must still load and a lost lock
// would open what it closed.
func TestPeerAuth_ForceLockedAndItsOldName(t *testing.T) {
	cfg, err := loadYAML(t, peerBase+"  force_locked: [example-finance]\n")
	require.NoError(t, err)
	require.Equal(t, []string{"example-finance"}, cfg.PeerAuth.ForceLocked)
	require.Empty(t, cfg.PeerAuth.LegacyLocked)

	cfg, err = loadYAML(t, peerBase+"  locked: [example-finance]\n")
	require.NoError(t, err)
	require.Equal(t, []string{"example-finance"}, cfg.PeerAuth.ForceLocked, "the old key still locks")
	require.Equal(t, []string{"example-finance"}, cfg.PeerAuth.LegacyLocked, "doctor reads this to name the new key")

	cfg, err = loadYAML(t, peerBase+"  force_locked: [example-finance]\n  locked: [example-finance, example-legal]\n")
	require.NoError(t, err)
	require.Equal(t, []string{"example-finance", "example-legal"}, cfg.PeerAuth.ForceLocked, "both keys count, and a slug under both once")

	_, err = loadYAML(t, peerBase+"  locked: [example-finance, example-finance]\n")
	require.ErrorContains(t, err, "twice", "one key listing a slug twice is still refused")
}

// peer_auth.locked (the approval design): locked projects, checked always,
// enabled or not.
func TestPeerAuth_LockedList(t *testing.T) {
	cfg, err := loadYAML(t, peerBase+"  locked: [example-finance, \" example-legal\", example-ip]\n")
	require.NoError(t, err)
	require.Equal(t, []string{"example-finance", " example-legal", "example-ip"}, cfg.PeerAuth.ForceLocked)
	require.Equal(t, []string{"example-finance", "example-ip", "example-legal"}, cfg.PeerAuth.ReferencedProjects(),
		"serve and doctor check every locked slug against the projects table")

	for _, tc := range []struct {
		name, yaml, want string
	}{
		{"global", peerBase + "  locked: [global]\n", "global scope"},
		{"the _global alias", peerBase + "  locked: [_global]\n", "global scope"},
		{"the widening token", peerBase + "  locked: [all]\n", "reserved"},
		{"a traversal slug", peerBase + "  locked: [\"../notes\"]\n", "invalid project"},
		{"listed twice", peerBase + "  locked: [example-finance, \"example-finance \"]\n", "twice"},
		{"disabled is still checked", "peer_auth:\n  enabled: false\n  locked: [global]\n", "global scope"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadYAML(t, tc.yaml)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}
}

// peer_auth.restricted lists restricted local accounts beside the locked
// projects. It is refused while disabled, for the owner, twice, and with a
// field the block does not have.
func TestPeerAuth_RestrictedAccounts(t *testing.T) {
	cfg, err := loadYAML(t, peerBase+"  locked: [example-finance]\n  restricted: [_example_agent, \"502\"]\n")
	require.NoError(t, err)
	require.Equal(t, BareRestricted("_example_agent", "502"), cfg.PeerAuth.Restricted)
	require.Equal(t, []string{"example-finance"}, cfg.PeerAuth.ReferencedProjects(),
		"a restricted account names no project: its reach is every open one")

	for _, tc := range []struct {
		name, yaml, want string
	}{
		{"while disabled", "peer_auth:\n  enabled: false\n  restricted: [_example_agent]\n",
			"peer_auth.restricted lists accounts while peer_auth is disabled"},
		{"while disabled, the block otherwise unset", "peer_auth:\n  restricted: [_example_agent]\n",
			"while peer_auth is disabled"},
		{"the owner", peerBase + "  restricted: [_example_owner]\n", `lists "_example_owner", the owner`},
		{"twice", peerBase + "  restricted: [_example_agent, _example_agent]\n", "twice"},
		{"not an account name", peerBase + "  restricted: [\"a b\"]\n", "not an OS account name"},
		{"padded", peerBase + "  restricted: [\" _example_agent\"]\n", "not an OS account name"},
		{"empty", peerBase + "  restricted: [\"\"]\n", "not an OS account name"},
		{"an unknown field", peerBase + "  restricted_accounts: [_example_agent]\n", "restricted_accounts"},
		{"an entry with a key it does not have", peerBase + "  restricted:\n    - name: _example_agent\n", `unknown key "name"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadYAML(t, tc.yaml)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}
}

// The lock was spelled peer_auth.sealed before any release shipped it. A config
// that still says so is refused with the new name rather than a bare "field
// sealed not found", enabled or not, whatever the list holds. A nested
// users.<account>.sealed is not that key: it draws the retired users refusal.
func TestPeerAuth_SealedKeyRenamed(t *testing.T) {
	for name, body := range map[string]string{
		"enabled":                 peerBase + "  sealed: [example-finance]\n",
		"disabled":                "peer_auth:\n  enabled: false\n  sealed: [example-finance]\n",
		"an empty list":           "peer_auth:\n  sealed: []\n",
		"beside the new key":      peerBase + "  locked: [example-finance]\n  sealed: [example-finance]\n",
		"the block from an alias": "base: &pa\n  sealed: [example-finance]\npeer_auth: *pa\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadYAML(t, body)
			require.Error(t, err)
			require.Contains(t, err.Error(), "peer_auth.sealed was renamed to peer_auth.force_locked")
		})
	}

	_, err := loadYAML(t, peerBase+"  users:\n    _example_finance:\n      sealed: [example-finance]\n")
	require.ErrorIs(t, err, ErrPeerAuthUsersRetired, "users.<account>.sealed is not the renamed key")
}

// peer_auth.users is the retired 2026-10-31 design: anything in it is refused
// at load in one sentence, whether peer_auth is on or off and whatever else
// the block holds (owner decision, 2026-11-06). Absent or empty it loads, and
// the key stays known: a config that names it is not an unknown-field error.
func TestPeerAuth_UsersRefused(t *testing.T) {
	const refusal = "config: peer_auth.users was the 2026-10-31 design, which sealed projects to other OS accounts, " +
		"and is no longer supported: list the projects under peer_auth.force_locked and remove users"
	require.EqualError(t, ErrPeerAuthUsersRetired, refusal, "the sentence the guide quotes")
	for name, body := range map[string]string{
		"enabled":                         peerBase + "  users:\n    _example_finance:\n      sealed: [example-finance]\n",
		"disabled":                        "peer_auth:\n  enabled: false\n  users:\n    _example_finance:\n      sealed: [example-finance]\n",
		"the block otherwise unset":       "peer_auth:\n  users:\n    _example_hq: {projects: [example-hq]}\n",
		"an entry reaching nothing":       peerBase + "  users:\n    _example_hq: {}\n",
		"an entry with no value":          peerBase + "  users:\n    _example_hq:\n      sealed: []\n",
		"a value of a shape it never had": peerBase + "  users:\n    _example_hq: {nonsense: true}\n",
		"beside locked":                   peerBase + "  locked: [example-finance]\n  users:\n    _a: {sealed: [example-legal]}\n",
		"beside restricted":               peerBase + "  restricted: [_example_agent]\n  users:\n    _a: {projects: [example-hq]}\n",
		"before any other shape error":    "data_dir: /opt/seamless/data\npeer_auth:\n  enabled: true\n  users:\n    _a: {sealed: [x]}\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadYAML(t, body)
			require.EqualError(t, err, refusal)
			require.ErrorIs(t, err, ErrPeerAuthUsersRetired)
		})
	}

	for name, body := range map[string]string{
		"absent, enabled":  peerBase,
		"absent, disabled": "peer_auth:\n  enabled: false\n",
		"empty, enabled":   peerBase + "  users: {}\n",
		"empty, disabled":  "peer_auth:\n  enabled: false\n  users: {}\n",
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := loadYAML(t, body)
			require.NoError(t, err)
			require.Empty(t, cfg.PeerAuth.Users)
			require.NoError(t, cfg.PeerAuth.RetiredUsersRefusal())
		})
	}

	// A null is refused as every config key's null is: leaving the key out is
	// how to say "unset".
	_, err := loadYAML(t, peerBase+"  users:\n")
	require.ErrorContains(t, err, "peer_auth.users must not be null")
}

func TestPeerAuth_EnvOverrides(t *testing.T) {
	clearSeamlessEnv(t)
	t.Setenv("SEAMLESS_DATA_DIR", "/opt/seamless/data")
	t.Setenv("SEAMLESS_PEER_AUTH_ENABLED", "true")
	t.Setenv("SEAMLESS_PEER_AUTH_OWNER", "_example_owner")
	t.Setenv("SEAMLESS_PEER_AUTH_SOCKET_PATH", "/opt/seamless/run/s.sock")
	t.Setenv("SEAMLESS_PEER_AUTH_SOCKET_MODE", "0660")
	t.Setenv("SEAMLESS_PEER_AUTH_SOCKET_GROUP", "_seamless_clients")
	cfg, err := LoadFrom("")
	require.NoError(t, err)
	require.True(t, cfg.PeerAuth.Enabled)
	require.Equal(t, "_example_owner", cfg.PeerAuth.Owner)
	require.Equal(t, "/opt/seamless/run/s.sock", cfg.PeerAuth.Socket.Path)
	require.Equal(t, "_seamless_clients", cfg.PeerAuth.Socket.Group)
	mode, err := cfg.PeerAuth.Socket.SocketFileMode()
	require.NoError(t, err)
	require.Equal(t, uint32(0o660), mode)

	t.Setenv("SEAMLESS_PEER_AUTH_ENABLED", "yes please")
	_, err = LoadFrom("")
	require.ErrorContains(t, err, "SEAMLESS_PEER_AUTH_ENABLED")
}

func TestServerURL_Socket(t *testing.T) {
	cfg, err := loadYAML(t, "role: client\nserver_url: unix:///opt/seamless/run/seamlessd.sock\n")
	require.NoError(t, err)
	require.Equal(t, "/opt/seamless/run/seamlessd.sock", cfg.SocketPath())
	require.Equal(t, SocketBaseURL, cfg.ServerURL(), "every dial builds on an http URL the socket transport ignores")
	require.Equal(t, "unix:///opt/seamless/run/seamlessd.sock", cfg.HookBaseURL())
	require.Equal(t, "unix:/opt/seamless/run/seamlessd.sock", cfg.DaemonAddress())
	require.Empty(t, cfg.AllowedHostsEffective(), "a socket names no host to allow")

	cfg, err = loadYAML(t, "role: client\nserver_url: unix:/opt/seamless/run/seamlessd.sock\n")
	require.NoError(t, err, "the one-slash spelling")
	require.Equal(t, "/opt/seamless/run/seamlessd.sock", cfg.SocketPath())

	for _, bad := range []string{
		"unix://host/opt/s.sock", "unix:relative.sock", "unix:///opt/../etc/s.sock", "unix:///opt/s.sock?x=1", "unix:///opt/s.sock#f",
	} {
		_, err := loadYAML(t, "role: client\nserver_url: \""+bad+"\"\n")
		require.Error(t, err, bad)
	}

	cfg, err = loadYAML(t, "server_url: http://studio.local:8081\n")
	require.NoError(t, err)
	require.Empty(t, cfg.SocketPath())
	require.Equal(t, cfg.ServerURL(), cfg.HookBaseURL())
}

// peer_auth.passkeys: the WebAuthn relying party of the approver passkeys.
// Checked always, enabled or not; unset, it is the console on localhost.
func TestPeerAuth_Passkeys(t *testing.T) {
	cfg, err := loadYAML(t, "addr: 127.0.0.1:9123\n"+strings.TrimPrefix(peerBase, "\n"))
	require.NoError(t, err)
	rp, origins := cfg.RelyingParty()
	require.Equal(t, "localhost", rp, "an IP is not a valid RP ID, so the default names localhost")
	require.Equal(t, []string{"http://localhost:9123"}, origins, "the console's own port")

	cfg, err = loadYAML(t, peerBase+`  passkeys:
    rp_id: seamless.example.com
    origins: ["https://seamless.example.com", "https://console.seamless.example.com:8443/"]
`)
	require.NoError(t, err)
	rp, origins = cfg.RelyingParty()
	require.Equal(t, "seamless.example.com", rp)
	require.Equal(t, []string{"https://seamless.example.com", "https://console.seamless.example.com:8443"}, origins)

	cfg, err = loadYAML(t, peerBase+"  passkeys:\n    rp_id: localhost\n    origins: [\"http://localhost:8081\", \"http://app.localhost:8081\"]\n")
	require.NoError(t, err, "http is fine on localhost and its subdomains")
	_, origins = cfg.RelyingParty()
	require.Equal(t, []string{"http://localhost:8081", "http://app.localhost:8081"}, origins)

	for _, tc := range []struct{ name, block, want string }{
		{"an IP literal as rp_id", "    rp_id: 127.0.0.1\n", "IP address"},
		{"an IPv6 rp_id", "    rp_id: \"::1\"\n", "IP address"},
		{"uppercase", "    rp_id: Example.com\n", "host name"},
		{"a port in rp_id", "    rp_id: localhost:8081\n", "host name"},
		{"a scheme in rp_id", "    rp_id: https://example.com\n", "host name"},
		{"origins without rp_id", "    origins: [\"http://localhost:8081\"]\n", "without rp_id"},
		{"http off localhost", "    rp_id: example.com\n    origins: [\"http://example.com\"]\n", "only on localhost"},
		{"a mismatched host", "    rp_id: example.com\n    origins: [\"https://example.org\"]\n", "subdomain"},
		{"a suffix that is not a subdomain", "    rp_id: example.com\n    origins: [\"https://badexample.com\"]\n", "subdomain"},
		{"an IP origin", "    rp_id: localhost\n    origins: [\"http://127.0.0.1:8081\"]\n", "IP address"},
		{"a path", "    rp_id: localhost\n    origins: [\"http://localhost:8081/console\"]\n", "nothing else"},
		{"another scheme", "    rp_id: localhost\n    origins: [\"ftp://localhost\"]\n", "scheme"},
		{"listed twice", "    rp_id: localhost\n    origins: [\"http://localhost:1\", \"http://localhost:1/\"]\n", "twice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadYAML(t, peerBase+"  passkeys:\n"+tc.block)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
			_, err = loadYAML(t, "peer_auth:\n  enabled: false\n  passkeys:\n"+tc.block)
			require.Error(t, err, "checked while disabled too")
		})
	}
}

// A TLS install that serves a host name derives its relying party from that
// name when peer_auth.passkeys is empty: the exact host as RP ID, its https
// origin with the port as clients dial it. Anything else keeps the localhost
// default, and a configured block always wins.
func TestPeerAuth_PasskeysDerivedFromTheServedName(t *testing.T) {
	const tlsBlock = "tls:\n  cert_file: /opt/seamless/etc/tls/c.pem\n  key_file: /opt/seamless/etc/tls/k.pem\n"
	for _, tc := range []struct {
		name, body string
		rp         string
		origins    []string
	}{
		{"a tailnet name on a tailnet address",
			"addr: 100.64.0.7:8081\nserver_url: https://studio.example.ts.net:8081\n" + tlsBlock,
			"studio.example.ts.net", []string{"https://studio.example.ts.net:8081"}},
		{"the name is lower-cased, as a browser sends it",
			"addr: 0.0.0.0:8081\nserver_url: https://Studio.Example.TS.net:8081/\n" + tlsBlock,
			"studio.example.ts.net", []string{"https://studio.example.ts.net:8081"}},
		{"port 443 is the origin's default and is not spelled",
			"addr: 0.0.0.0:443\nserver_url: https://seamless.example.com\n" + tlsBlock,
			"seamless.example.com", []string{"https://seamless.example.com"}},
		{"a hostname bind with no server_url",
			"addr: studio.local:9443\n" + tlsBlock,
			"studio.local", []string{"https://studio.local:9443"}},
		{"an IP server_url keeps localhost",
			"addr: 100.64.0.7:8081\nserver_url: https://100.64.0.7:8081\n" + tlsBlock,
			"localhost", []string{"https://localhost:8081"}},
		{"a loopback install keeps localhost",
			"addr: 127.0.0.1:8081\n" + tlsBlock,
			"localhost", []string{"https://localhost:8081"}},
		{"no TLS keeps localhost, whatever server_url says",
			"addr: 0.0.0.0:8081\nserver_url: http://studio.local:8081\n",
			"localhost", []string{"http://localhost:8081"}},
		{"an http server_url on a TLS install derives nothing",
			"addr: 0.0.0.0:8081\nserver_url: http://studio.local:8081\n" + tlsBlock,
			"localhost", []string{"https://localhost:8081"}},
		{"a configured rp_id wins",
			"addr: 0.0.0.0:8081\nserver_url: https://studio.example.ts.net:8081\n" + tlsBlock +
				strings.TrimPrefix(peerBase, "\n") + "  passkeys:\n    rp_id: example.ts.net\n",
			"example.ts.net", []string{"https://example.ts.net:8081"}},
		{"configured origins win",
			"addr: 0.0.0.0:8081\nserver_url: https://studio.example.ts.net:8081\n" + tlsBlock +
				strings.TrimPrefix(peerBase, "\n") + "  passkeys:\n    rp_id: localhost\n    origins: [\"https://localhost:8081\"]\n",
			"localhost", []string{"https://localhost:8081"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadYAML(t, tc.body)
			require.NoError(t, err)
			rp, origins := cfg.RelyingParty()
			require.Equal(t, tc.rp, rp)
			require.Equal(t, tc.origins, origins)
		})
	}
}

// peer_auth.max_lease caps every approved lease: unset is 10h, set is at most
// 24h.
func TestPeerAuth_MaxLease(t *testing.T) {
	cfg, err := loadYAML(t, peerBase)
	require.NoError(t, err)
	require.Equal(t, 10*time.Hour, cfg.PeerAuth.LeaseCap(), "the owner's default")
	cfg, err = loadYAML(t, peerBase+"  max_lease: 2h\n")
	require.NoError(t, err)
	require.Equal(t, 2*time.Hour, cfg.PeerAuth.LeaseCap())
	for _, bad := range []string{"25h", "-1h", "90"} {
		_, err := loadYAML(t, peerBase+"  max_lease: "+bad+"\n")
		require.Error(t, err, bad)
	}
}
