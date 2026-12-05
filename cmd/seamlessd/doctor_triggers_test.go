package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/hooks"
	"github.com/arctop/seamless/internal/store"
)

// Tool-time rules in install-hooks and doctor (doctor_triggers.go): the
// PreToolUse hook follows the feature as the console resolves it, and doctor
// names a disagreement and the triggers the index skipped.

func setStoredToolRules(t *testing.T, dataDir string, on bool) {
	t.Helper()
	db, err := store.Open(filepath.Join(dataDir, "seam.db"))
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	require.NoError(t, store.SetFeaturesConfig(context.Background(), db, config.Features{ToolRules: on}))
}

// The hook is written only while the effective feature is on -- the stored
// console override over the file/env base -- and removed when it goes off.
func TestRunInstallHooks_ToolRulesHookFollowsTheEffectiveFeature(t *testing.T) {
	home := t.TempDir()
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	cfgPath := filepath.Join(tmp, "seamless.yaml")
	require.NoError(t, os.WriteFile(cfgPath,
		[]byte("data_dir: "+dataDir+"\nmcp:\n  api_key: \"test-key\"\n"), 0o600))
	t.Setenv("SEAMLESS_CONFIG", cfgPath)
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	settings := filepath.Join(tmp, "settings.json")
	install := func(t *testing.T) string {
		t.Helper()
		return captureStdout(t, func() error {
			return runInstallHooks([]string{
				"--client", "claude", "--settings", settings, "--mcp=false", "--skills=false",
				"--seam", "/opt/seam", "--url", "http://127.0.0.1:8081",
			})
		})
	}
	hasHook := func() bool {
		raw, err := os.ReadFile(settings)
		require.NoError(t, err)
		return strings.Contains(string(raw), `"PreToolUse"`) && strings.Contains(string(raw), `"pre-tool-use"`)
	}

	out := install(t)
	require.False(t, hasHook(), "off by default: no PreToolUse hook")
	require.NotContains(t, out, "PreToolUse")
	require.NoDirExists(t, dataDir, "reading the toggle must not create a database")

	setStoredToolRules(t, dataDir, true)
	out = install(t)
	require.True(t, hasHook())
	require.Contains(t, out, "added: PreToolUse")

	setStoredToolRules(t, dataDir, false)
	out = install(t)
	require.False(t, hasHook())
	require.Contains(t, out, "removed: PreToolUse")
}

// The hook row: nothing while the feature is off and no file has the hook;
// a warning while the two disagree, either way; OK when they agree.
func TestToolRulesHookCheck_JudgesTheHookAgainstTheFeature(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Chdir(t.TempDir())
	binDir := t.TempDir()
	seamBin := filepath.Join(binDir, seamBinName())
	writeTestExecutable(t, seamBin)
	t.Setenv("PATH", binDir)
	cfg := doctorTestConfig(t, t.TempDir())

	_, ok := toolRulesHookCheck(cfg, false)
	require.False(t, ok, "off and absent: no row")

	require.NoError(t, os.MkdirAll(filepath.Join(home, ".claude"), 0o755))
	row, ok := toolRulesHookCheck(cfg, true)
	require.True(t, ok)
	require.Equal(t, statusWarn, row.status)
	require.Contains(t, row.detail, "PreToolUse hook is not installed")

	path := installDoctorClaudeHooks(t, cfg, seamBin)
	opts := doctorInstallOptions(hooks.ClientClaudeCode, path, cfg)
	opts.ToolRules = true
	_, err := hooks.Install(opts)
	require.NoError(t, err)
	row, ok = toolRulesHookCheck(cfg, true)
	require.True(t, ok)
	require.Equal(t, statusOK, row.status, row.detail)
	require.Contains(t, row.detail, path)

	row, ok = toolRulesHookCheck(cfg, false)
	require.True(t, ok)
	require.Equal(t, statusWarn, row.status)
	require.Contains(t, row.detail, "runs while tool rules are off")

	// Written for another seam: stale, named as such.
	other := opts
	other.SeamBin = filepath.Join(binDir, "elsewhere", seamBinName())
	_, err = hooks.Install(other)
	require.NoError(t, err)
	row, ok = toolRulesHookCheck(cfg, true)
	require.True(t, ok)
	require.Equal(t, statusWarn, row.status)
	require.Contains(t, row.detail, "differs from what install-hooks writes")

	// The base hooks row is unchanged by any of it.
	require.Equal(t, "hooks", hooksCheck(cfg).name)
}

// The triggers row: the skipped triggers of active memories, each memory
// still indexed; a warning while the feature is on, information while it is
// off; with none skipped, a count while on and no row while off.
func TestTriggerProblemsCheck_NamesTheSkippedTriggers(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(filepath.Join(dir, "data"), db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	write := func(name string, triggers ...core.MemoryTrigger) {
		t.Helper()
		id, err := core.NewID()
		require.NoError(t, err)
		now := time.Now().UTC()
		_, err = mgr.WriteMemory(ctx, core.Memory{ID: id, Kind: core.KindGotcha, Name: name, Description: "d",
			Project: "example-ops", Body: "b\n", Created: now, Updated: now, ValidFrom: now, Triggers: triggers})
		require.NoError(t, err)
	}

	_, ok := triggerProblemsCheck(ctx, db, false)
	require.False(t, ok, "off, nothing skipped: no row")
	write("good-rule", core.MemoryTrigger{Tool: "Bash", Command: `make\s+install`})
	row, ok := triggerProblemsCheck(ctx, db, true)
	require.True(t, ok)
	require.Equal(t, check{statusOK, "triggers", "1 trigger on 1 memory apply; none skipped"}, row)

	write("bad-rule", core.MemoryTrigger{Tool: "Bash", Command: `(unclosed`})
	row, ok = triggerProblemsCheck(ctx, db, true)
	require.True(t, ok)
	require.Equal(t, statusWarn, row.status)
	require.Contains(t, row.detail, "1 trigger skipped, each memory still indexed: example-ops/bad-rule: "+
		"triggers[0].command: not a valid RE2 regular expression")

	row, ok = triggerProblemsCheck(ctx, db, false)
	require.True(t, ok)
	require.Equal(t, statusInfo, row.status)
	require.Contains(t, row.detail, "(tool rules are off)")
}

// Uninstall lists and removes the PreToolUse hook whatever the feature says,
// and names a managed copy it cannot remove.
func TestUninstallClientHooks_TakesTheToolRulesHook(t *testing.T) {
	w := newManagedHooksWorld(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(w.userPath), 0o755))
	opts := hooks.InstallOptions{
		Client: hooks.ClientClaudeCode, SettingsPath: w.userPath, BaseURL: w.cfg.HookBaseURL(),
		APIKey: w.cfg.MCP.APIKey, SeamBin: w.seamBin, ConfigPath: w.cfg.SourcePath(), ToolRules: true,
	}
	_, err := hooks.Install(opts)
	require.NoError(t, err)
	managed := filepath.Join(w.managedDir, claudeManagedSettingsFile)
	opts.SettingsPath = managed
	_, err = hooks.Install(opts)
	require.NoError(t, err)

	statusOpts := hooks.InstallOptions{
		BaseURL: w.cfg.HookBaseURL(), APIKey: w.cfg.MCP.APIKey, SeamBin: w.seamBin, ConfigPath: w.cfg.SourcePath(),
	}
	dry := captureStdout(t, func() error {
		return uninstallClientHooks(hooks.ClientClaudeCode, w.userPath, statusOpts, true)
	})
	require.Contains(t, dry, "would remove 8")
	require.Contains(t, dry, "PreToolUse")
	out := captureStdout(t, func() error {
		return uninstallClientHooks(hooks.ClientClaudeCode, w.userPath, statusOpts, false)
	})
	require.Contains(t, out, "removed 8")
	require.Contains(t, out, "PreToolUse still run from "+tildePath(managed), out)
	raw, err := os.ReadFile(w.userPath)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "pre-tool-use")
}
