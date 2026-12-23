package hooks

import "strings"

// toolRulesHook is Claude Code's PreToolUse hook on Bash and Monitor, the
// tools that run a shell line: tool-time rules, the tool_rules optional
// feature (toolrules.go). Unlike the rows of seamlessHooks it is installed
// only while the feature is on (InstallOptions.ToolRules). Claude Code runs it
// before each of their calls, the call waits on it, and every run starts a
// seam process: measured at a median above 15ms on a loaded machine, a cost no
// installation should pay on every command for a feature it has off. So
// Install writes it only while the feature is on and removes the copy it owns
// while it is off, Uninstall removes it either way, and doctor warns when the
// file and the feature disagree (seamlessd doctor_triggers.go).
//
// Its timeout is short because the agent's command waits on it: `seam hook
// pre-tool-use` dials once and gives up a second in (cmd/seam hook.go), and
// the daemon answers within ToolRulesHookTimeout.
//
// Codex has no PreToolUse hook in its pinned contract, so codexHooks has none
// and Install never writes this one into a Codex file.
var toolRulesHook = hookSpec{
	Event: ToolRulesEvent, Matcher: "Bash|Monitor", Endpoint: "/api/hooks/pre-tool-use", Timeout: 3, CLIArg: "pre-tool-use",
}

// ToolRulesEvent is the Claude Code event the tool rules hook is installed
// under, for doctor's check of it.
const ToolRulesEvent = "PreToolUse"

// withToolRulesHook is the client's profile with the tool rules hook added
// when on is true and the client is Claude Code.
func withToolRulesHook(client Client, profile []hookSpec, on bool) []hookSpec {
	if !on || client != ClientClaudeCode {
		return profile
	}
	return append(profile[:len(profile):len(profile)], toolRulesHook)
}

// dropToolRulesHook removes every definition of the tool rules hook Seamless
// owns from hooksObj -- current, marked stale, or recognizable legacy, as the
// shared classifier judges them -- and drops the event when its array empties.
// It reports whether it removed any. Only a Claude Code file can hold one.
func dropToolRulesHook(client Client, hooksObj map[string]any, seamBin, configPath, baseURL string) bool {
	if client != ClientClaudeCode {
		return false
	}
	hs := toolRulesHook
	arr := entryArray(hooksObj, hs.Event)
	desired := buildEntry(client, hs, seamBin, configPath)
	matches, _ := classifiedHookIndices(client, arr, desired, hs, strings.TrimRight(baseURL, "/")+hs.Endpoint)
	if len(matches) == 0 {
		return false
	}
	if arr = removeIndices(arr, matches); len(arr) == 0 {
		delete(hooksObj, hs.Event)
	} else {
		hooksObj[hs.Event] = arr
	}
	return true
}
