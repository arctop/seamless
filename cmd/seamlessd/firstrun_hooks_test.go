package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/console"
)

// Home's getting-started path names a client whose hooks doctor finds missing,
// with doctor's own command, and says nothing of a client that is not here,
// one that is set up, or hooks only an administrator can fix.
func TestFirstRunHooks_NamesOnlyWhatInstallHooksFixes(t *testing.T) {
	w := newManagedHooksWorld(t)
	t.Setenv("CODEX_HOME", "")
	home := filepath.Dir(filepath.Dir(w.userPath))
	ask := firstRunHooks(w.cfg)
	require.Empty(t, ask(), "no client is on this computer")

	require.NoError(t, os.MkdirAll(filepath.Join(home, ".claude"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".codex"), 0o755))
	require.Equal(t, []console.HookSetup{
		{Client: "Claude Code", Command: "seamlessd install-hooks --client claude"},
		{Client: "Codex", Command: "seamlessd install-hooks --client codex"},
	}, ask())

	w.installUser(t)
	require.Equal(t, []console.HookSetup{{Client: "Codex", Command: "seamlessd install-hooks --client codex"}}, ask())
	require.NoError(t, os.RemoveAll(filepath.Join(home, ".codex")))
	require.Empty(t, ask())

	require.NoError(t, os.Remove(w.userPath))
	w.writeManaged(t, "managed-settings.json", filepath.Join(home, "gone", seamBinName()))
	require.Empty(t, ask(), "an administrator's file: install-hooks cannot fix it")

	w.cfg.PeerAuth.Enabled = true
	require.Nil(t, firstRunHooks(w.cfg), "the daemon's own account has no agent settings")
}
