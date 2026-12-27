package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// phones.push_hosts and phones.push_contact come from the file alone, and a
// value that is neither stops the daemon at its start and says which key.
func TestPhonesPush_FileOnlyAndValidated(t *testing.T) {
	clearSeamlessEnv(t)
	load := func(block string) (Config, error) {
		path := filepath.Join(t.TempDir(), "seamless.yaml")
		require.NoError(t, os.WriteFile(path, []byte("phones:\n"+block), 0o600))
		return LoadFrom(path)
	}
	require.Empty(t, Defaults().Phones.PushHosts)
	require.Empty(t, Defaults().Phones.PushContact)
	t.Setenv("SEAMLESS_PHONES_PUSH_HOSTS", "push.example.org")
	t.Setenv("SEAMLESS_PHONES_PUSH_CONTACT", "mailto:env@example.com")
	cfg, err := load("  push_hosts: [push.example.lan, \"push.example.lan:8443\", 10.20.0.0/16]\n  push_contact: mailto:push@example.com\n")
	require.NoError(t, err)
	require.Equal(t, []string{"push.example.lan", "push.example.lan:8443", "10.20.0.0/16"}, cfg.Phones.PushHosts)
	require.Equal(t, "mailto:push@example.com", cfg.Phones.PushContact)
	cfg, err = load("  certificates: []\n")
	require.NoError(t, err)
	require.Empty(t, cfg.Phones.PushHosts)
	require.Empty(t, cfg.Phones.PushContact)

	for block, says := range map[string]string{
		"  push_hosts: [\"https://push.example.lan\"]\n": "phones.push_hosts",
		"  push_hosts: [0.0.0.0/0]\n":                    "phones.push_hosts",
		"  push_hosts: [127.0.0.0/8]\n":                  "phones.push_hosts",
		"  push_contact: push@example.com\n":             "phones.push_contact",
		"  push_host: []\n":                              "push_host",
	} {
		_, err := load(block)
		require.ErrorContains(t, err, says, block)
	}
}

// The example's block is commented out, so an older release still reads a config
// made from it; with the comment signs taken away it loads, at the defaults.
func TestPhonesPush_TheExamplesBlockLoads(t *testing.T) {
	clearSeamlessEnv(t)
	raw, err := os.ReadFile(filepath.Join("..", "..", "seamless.yaml.example"))
	require.NoError(t, err)
	_, block, found := strings.Cut(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n# phones:\n")
	require.True(t, found)
	block, _, _ = strings.Cut(block, "\n\n")
	yaml := "phones:\n"
	for line := range strings.SplitSeq(block, "\n") {
		yaml += strings.TrimPrefix(line, "#") + "\n"
	}
	path := filepath.Join(t.TempDir(), "seamless.yaml")
	require.NoError(t, os.WriteFile(path, []byte(yaml), 0o600))
	cfg, err := LoadFrom(path)
	require.NoError(t, err, yaml)
	require.Empty(t, cfg.Phones.PushHosts)
	require.Empty(t, cfg.Phones.PushContact)
	require.Contains(t, yaml, "push_hosts:")
	require.Contains(t, yaml, "push_contact:")
}
