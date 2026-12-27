package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// phones.keep_out_of_locked_projects: the owner's switch that keeps paired
// phones away from locked projects. Off by default, read from the file alone,
// and a value that is no yes or no stops the daemon from starting.

func keepOutLoad(t *testing.T, body string) (Config, error) {
	t.Helper()
	clearSeamlessEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := filepath.Join(t.TempDir(), "seamless.yaml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return LoadFrom(path)
}

func TestPhonesKeepOutOfLockedProjects_OffUnlessTheFileSaysSo(t *testing.T) {
	require.False(t, Defaults().Phones.KeepOutOfLockedProjects, "phones may, unless the owner says otherwise")

	cfg, err := keepOutLoad(t, "")
	require.NoError(t, err)
	require.False(t, cfg.Phones.KeepOutOfLockedProjects)

	cfg, err = keepOutLoad(t, "phones:\n  keep_out_of_locked_projects: true\n")
	require.NoError(t, err)
	require.True(t, cfg.Phones.KeepOutOfLockedProjects)
	require.False(t, cfg.Features.Phones, "the switch turns no feature on")

	cfg, err = keepOutLoad(t, "phones:\n  keep_out_of_locked_projects: false\n")
	require.NoError(t, err)
	require.False(t, cfg.Phones.KeepOutOfLockedProjects)
}

func TestPhonesKeepOutOfLockedProjects_AValueThatIsNoYesOrNoIsRefused(t *testing.T) {
	for _, body := range []string{
		"phones:\n  keep_out_of_locked_projects: sometimes\n",
		"phones:\n  keep_out_of_locked_projects: [example-finance]\n",
		"phones:\n  keep_out_of_locked_projects: 2\n",
		// A misspelled key is refused, never read as off: the owner who wrote
		// it meant to keep phones out.
		"phones:\n  keep_out_of_locked: true\n",
		"phones:\n  keep_out_of_locked_project: true\n",
	} {
		_, err := keepOutLoad(t, body)
		require.Error(t, err, body)
	}
}

// File only: no environment variable turns the switch on or off.
func TestPhonesKeepOutOfLockedProjects_HasNoEnvironmentOverride(t *testing.T) {
	for _, name := range []string{"SEAMLESS_PHONES_KEEP_OUT_OF_LOCKED_PROJECTS", "SEAMLESS_PHONES_KEEPOUTOFLOCKEDPROJECTS"} {
		t.Run(name, func(t *testing.T) {
			clearSeamlessEnv(t)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			on := filepath.Join(t.TempDir(), "on.yaml")
			require.NoError(t, os.WriteFile(on, []byte("phones:\n  keep_out_of_locked_projects: true\n"), 0o600))
			off := filepath.Join(t.TempDir(), "off.yaml")
			require.NoError(t, os.WriteFile(off, nil, 0o600))

			t.Setenv(name, "false")
			cfg, err := LoadFrom(on)
			require.NoError(t, err)
			require.True(t, cfg.Phones.KeepOutOfLockedProjects, "the environment does not turn it off")
			t.Setenv(name, "true")
			cfg, err = LoadFrom(off)
			require.NoError(t, err)
			require.False(t, cfg.Phones.KeepOutOfLockedProjects, "nor on")
		})
	}
}

// The shipped example documents the key, commented out and off.
func TestPhonesKeepOutOfLockedProjects_TheExampleDocumentsIt(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "seamless.yaml.example"))
	require.NoError(t, err)
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	require.Contains(t, text, "\n# phones:\n")
	require.Contains(t, text, "\n#   keep_out_of_locked_projects: false\n")
	cfg, err := keepOutLoad(t, text)
	require.NoError(t, err)
	require.False(t, cfg.Phones.KeepOutOfLockedProjects)
}
