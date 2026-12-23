package hooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// The tool rules hook (install_toolrules.go): Claude Code's PreToolUse on
// Bash and Monitor, written only while tool-time rules are on, removed while they are off
// and by Uninstall, and never written for Codex. Another tool's PreToolUse
// guard is foreign and stays put every time.

func toolRulesInstallOpts(path string, on bool) InstallOptions {
	return InstallOptions{
		SettingsPath: path, BaseURL: "http://127.0.0.1:8081", APIKey: "k",
		SeamBin: "/opt/bin/seam", ConfigPath: "/etc/seamless.yaml", ToolRules: on,
	}
}

func readHooksObj(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var settings map[string]any
	require.NoError(t, json.Unmarshal(raw, &settings))
	obj, _ := settings["hooks"].(map[string]any)
	return obj
}

// foreignGuard is another tool's PreToolUse hook on Bash.
const foreignGuard = `{"matcher":"Bash","hooks":[{"type":"command","command":"/usr/local/bin/guard","args":["check"]}]}`

func TestInstall_ToolRulesHookOnlyWhileOn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"hooks":{"PreToolUse":[`+foreignGuard+`]}}`), 0o600))

	// Off (the default): nothing of ours, no action named for it, and the
	// foreign guard untouched.
	res, err := Install(toolRulesInstallOpts(path, false))
	require.NoError(t, err)
	for _, a := range res.Actions {
		require.NotContains(t, a, "PreToolUse")
	}
	require.Len(t, res.Actions, len(seamlessHooks))
	require.Len(t, entryArray(readHooksObj(t, path), "PreToolUse"), 1)

	// On: added beside the guard, exec form, matcher Bash|Monitor, 3s.
	res, err = Install(toolRulesInstallOpts(path, true))
	require.NoError(t, err)
	require.True(t, res.Changed)
	require.Contains(t, res.Actions, "PreToolUse: added")
	arr := entryArray(readHooksObj(t, path), "PreToolUse")
	require.Len(t, arr, 2)
	require.Equal(t, map[string]any{
		managedMarker: true,
		"matcher":     "Bash|Monitor",
		"hooks": []any{map[string]any{
			"type": "command", "command": "/opt/bin/seam",
			"args":    []any{"hook", "pre-tool-use", "--config", "/etc/seamless.yaml"},
			"timeout": float64(3),
		}},
	}, arr[1])

	// Current, and judged only when asked about.
	status, err := InstalledStatus(toolRulesInstallOpts(path, true))
	require.NoError(t, err)
	require.Contains(t, status.Current, ToolRulesEvent)
	status, err = InstalledStatus(toolRulesInstallOpts(path, false))
	require.NoError(t, err)
	require.NotContains(t, status.Owned, ToolRulesEvent)

	// A second install with it on changes nothing.
	res, err = Install(toolRulesInstallOpts(path, true))
	require.NoError(t, err)
	require.False(t, res.Changed)
	require.Contains(t, res.Actions, "PreToolUse: unchanged")

	// Off again: ours goes, the guard stays.
	res, err = Install(toolRulesInstallOpts(path, false))
	require.NoError(t, err)
	require.True(t, res.Changed)
	require.Equal(t, "PreToolUse: removed", res.Actions[len(res.Actions)-1])
	arr = entryArray(readHooksObj(t, path), "PreToolUse")
	require.Len(t, arr, 1)
	require.False(t, isManaged(arr[0]))
}

// An install that has the hook with the matcher an earlier release wrote gets
// this one's at the next install, in place and once, whether or not Claude
// Code stripped the marker; until then its status is stale. Another tool's
// guard keeps its own matcher.
func TestInstall_ToolRulesHookTakesTheNewMatcher(t *testing.T) {
	for name, tc := range map[string]struct {
		marked bool
		action string
	}{"marked": {true, "updated"}, "marker stripped": {false, "adopted"}} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			opts := toolRulesInstallOpts(path, true)
			old := buildEntry(ClientClaudeCode, toolRulesHook, opts.SeamBin, opts.ConfigPath)
			old["matcher"] = "Bash"
			if !tc.marked {
				delete(old, managedMarker)
			}
			ours, err := json.Marshal(old)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, []byte(`{"hooks":{"PreToolUse":[`+string(ours)+`,`+foreignGuard+`]}}`), 0o600))

			status, err := InstalledStatus(opts)
			require.NoError(t, err)
			require.Contains(t, status.Stale, ToolRulesEvent)

			res, err := Install(opts)
			require.NoError(t, err)
			require.Contains(t, res.Actions, "PreToolUse: "+tc.action)
			arr := entryArray(readHooksObj(t, path), "PreToolUse")
			require.Len(t, arr, 2)
			require.Equal(t, "Bash|Monitor", arr[0].(map[string]any)["matcher"])
			require.Equal(t, "Bash", arr[1].(map[string]any)["matcher"])
			status, err = InstalledStatus(opts)
			require.NoError(t, err)
			require.Contains(t, status.Current, ToolRulesEvent)
		})
	}
}

// Off, a file whose only PreToolUse entry was ours loses the event key, and
// the rest of the profile is exactly what an install without the feature
// writes.
func TestInstall_ToolRulesOffLeavesTheFileAsWithoutTheFeature(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.json")
	_, err := Install(toolRulesInstallOpts(plain, false))
	require.NoError(t, err)

	toggled := filepath.Join(dir, "toggled.json")
	_, err = Install(toolRulesInstallOpts(toggled, true))
	require.NoError(t, err)
	_, err = Install(toolRulesInstallOpts(toggled, false))
	require.NoError(t, err)

	a, err := os.ReadFile(plain)
	require.NoError(t, err)
	b, err := os.ReadFile(toggled)
	require.NoError(t, err)
	require.Equal(t, string(a), string(b))
	require.NotContains(t, string(b), "PreToolUse")
}

// Uninstall removes it whatever the feature says now, and says nothing about
// it for a file that never held it.
func TestUninstall_RemovesTheToolRulesHook(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	_, err := Install(toolRulesInstallOpts(path, false))
	require.NoError(t, err)
	res, err := Uninstall(UninstallOptions{SettingsPath: path, BaseURL: "http://127.0.0.1:8081"})
	require.NoError(t, err)
	require.Len(t, res.Actions, len(seamlessHooks), "no PreToolUse line for a file without it")

	_, err = Install(toolRulesInstallOpts(path, true))
	require.NoError(t, err)
	res, err = Uninstall(UninstallOptions{SettingsPath: path, BaseURL: "http://127.0.0.1:8081"})
	require.NoError(t, err)
	require.Contains(t, res.Actions, "PreToolUse: removed")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "pre-tool-use")
}

// Codex has no PreToolUse hook: the option writes nothing there.
func TestInstall_ToolRulesWritesNothingForCodex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hooks.json")
	opts := toolRulesInstallOpts(path, true)
	opts.Client = ClientCodex
	res, err := Install(opts)
	require.NoError(t, err)
	require.Len(t, res.Actions, len(codexHooks))
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "PreToolUse")
}

// Claude Code's managed settings may carry it: then it is theirs to run, as
// for every other event.
func TestInstall_ToolRulesHookLeftToManagedSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	opts := toolRulesInstallOpts(path, true)
	opts.Covered = []string{ToolRulesEvent}
	res, err := Install(opts)
	require.NoError(t, err)
	require.Contains(t, res.Actions, "PreToolUse: managed")
	require.NotContains(t, readHooksObj(t, path), "PreToolUse")

	// Covering it while the feature is off names an event outside the profile.
	opts.ToolRules = false
	_, err = Install(opts)
	require.Error(t, err)
}
