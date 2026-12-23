package main

// Tool-time rules (the tool_rules optional feature) in install-hooks and
// doctor. Claude Code's PreToolUse hook is written only while the feature is
// on (internal/hooks install_toolrules.go): every Bash and Monitor call starts
// a seam process for it. So install-hooks asks the feature as every live
// surface resolves it (installFeatures, read once with the skills'), and
// doctor warns while the Claude Code files and the feature disagree, and names
// the triggers the index could not apply. With the feature off and nothing of
// it anywhere, doctor prints no row.

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/hooks"
	"github.com/arctop/seamless/internal/store"
)

// toolRulesCovered is the tool rules hook's event when Claude Code's managed
// settings already carry it and the install wants it: then it is theirs to
// run, as every other covered event is (installClaudeHooks).
func toolRulesCovered(managed claudeManagedHooks, opts hooks.InstallOptions) []string {
	if !opts.ToolRules {
		return nil
	}
	return managed.covered([]string{hooks.ToolRulesEvent})
}

// toolRulesDoctorChecks is the server's rows: the hook against the feature,
// in the Claude Code files of the account doctor runs as (hooksCheck's), and
// the triggers the index skipped. Under peer_auth the daemon's account runs
// no agent, so the hook row is left out, as agentClientChecks leaves the
// others.
func toolRulesDoctorChecks(ctx context.Context, cfg config.Config, d doctorDB) []check {
	on := cfg.Features.ToolRules
	if d.handle != nil {
		if effective, _, err := store.FeaturesConfig(ctx, d.handle, cfg.Features); err == nil {
			on = effective.ToolRules
		}
	}
	var checks []check
	if !cfg.PeerAuth.Enabled {
		if row, ok := toolRulesHookCheck(cfg, on); ok {
			checks = append(checks, row)
		}
	}
	if d.current != nil {
		if row, ok := triggerProblemsCheck(ctx, d.current, on); ok {
			checks = append(checks, row)
		}
	}
	return checks
}

// clientToolRulesChecks is a client computer's row: its hook against its
// server's feature state. A server that cannot be read leaves no row; the
// mcp_tools row already says why.
func clientToolRulesChecks(cfg config.Config) []check {
	dialURL := cfg.HookBaseURL()
	if hooks.IsSocketBaseURL(dialURL) {
		dialURL = cfg.ServerURL()
	}
	feats, err := clientConsoleFeatures(cfg, dialURL)
	if err != nil {
		return nil
	}
	if row, ok := toolRulesHookCheck(cfg, feats.ToolRules); ok {
		return []check{row}
	}
	return nil
}

// toolRulesHookCheck judges the PreToolUse hook against on, in the files
// hooksCheck reads: the account's ~/.claude/settings.json, the working
// directory's .claude/settings.json, and Claude Code's managed settings. No
// row when the feature is off and no file carries the hook.
//
// The managed settings are an administrator's, and the accounts that rely on
// them (an agent account with no hooks of its own) get only what they carry.
// So beside the hook's own state the row names a managed file that carries
// Seamless's other hooks but not this one while the feature is on, and a copy
// in this account's files that runs beside a managed one (twice for every
// Bash and Monitor call), and a managed copy install-hooks would write
// differently, the matcher of an earlier release say.
func toolRulesHookCheck(cfg config.Config, on bool) (check, bool) {
	const name = "tool rules hook"
	const fix = "seamlessd install-hooks --client claude"
	opts := doctorInstallOptions(hooks.ClientClaudeCode, "", cfg)
	opts.ToolRules = true
	var candidates []string
	if home, err := expandHome("~/.claude/settings.json"); err == nil {
		candidates = append(candidates, home)
	}
	candidates = append(candidates, filepath.Join(".claude", "settings.json"))

	var current, stale []string
	for _, path := range candidates {
		opts.SettingsPath = path
		status, err := hooks.InstalledStatus(opts)
		if err != nil {
			continue // hooksCheck names the file it cannot read
		}
		switch {
		case slices.Contains(status.Current, hooks.ToolRulesEvent):
			current = append(current, path)
		case slices.Contains(status.Owned, hooks.ToolRulesEvent):
			stale = append(stale, path)
		}
	}
	// managed carry the hook, managedStale of them another definition than this
	// one; others carry Seamless's other hooks without it.
	var managed, managedStale, others []string
	for _, src := range inspectClaudeManagedHooks(claudeManagedSettingsDir(), opts).sources {
		switch {
		case slices.Contains(src.status.Owned, hooks.ToolRulesEvent):
			managed = append(managed, src.path)
			if slices.Contains(src.status.Stale, hooks.ToolRulesEvent) {
				managedStale = append(managedStale, src.path)
			}
		case len(src.status.Owned) > 0:
			others = append(others, src.path)
		}
	}
	installed := slices.Concat(current, stale)
	and := func(paths []string) string { return strings.Join(paths, " and ") }

	switch {
	case on && len(managed) > 0 && len(installed) > 0:
		return check{statusWarn, name, fmt.Sprintf("the PreToolUse hook runs twice for every Bash and Monitor call: it is in managed settings %s and in %s (run: %s to remove that copy)",
			and(managed), and(installed), fix)}, true
	case on && len(stale) > 0:
		return check{statusWarn, name, fmt.Sprintf("tool rules are on, but the PreToolUse hook in %s differs from what install-hooks writes (run: %s)",
			and(stale), fix)}, true
	case on && len(managedStale) > 0:
		return check{statusWarn, name, fmt.Sprintf("tool rules are on, but the PreToolUse hook in managed settings %s differs from what install-hooks writes: an administrator must update it",
			and(managedStale))}, true
	case on && len(current) > 0 && len(others) > 0:
		return check{statusWarn, name, fmt.Sprintf("PreToolUse on Bash and Monitor, in %s; but the managed settings %s carry Seamless's other hooks and not this one, "+
			"so an account that relies on them checks no Bash or Monitor call: an administrator adds it there (then run: %s to remove this copy)",
			and(current), and(others), fix)}, true
	case on && len(current)+len(managed) > 0:
		return check{statusOK, name, "PreToolUse on Bash and Monitor, in " + and(slices.Concat(current, managed))}, true
	case on && len(others) > 0:
		// Before Claude Code's detection: the managed settings speak for the
		// accounts that run it, whether or not this one does.
		return check{statusWarn, name, fmt.Sprintf("tool rules are on, but Claude Code's PreToolUse hook is not installed, so no Bash or Monitor call is checked: "+
			"the managed settings %s carry Seamless's other hooks, so an administrator adds it there for every account (run: %s for this account alone)",
			and(others), fix)}, true
	case on && !claudeDetected():
		return check{statusOK, name, "tool rules are on; Claude Code not detected (no claude CLI or ~/.claude)"}, true
	case on:
		return check{statusWarn, name, "tool rules are on, but Claude Code's PreToolUse hook is not installed, so no Bash or Monitor call is checked (run: seamlessd install-hooks)"}, true
	case len(installed) > 0 && len(managed) > 0:
		return check{statusWarn, name, fmt.Sprintf("the PreToolUse hook in %s runs while tool rules are off: every Bash and Monitor call starts seam for nothing (run: seamlessd install-hooks to remove it); "+
			"the one in managed settings %s an administrator must remove", and(installed), and(managed))}, true
	case len(installed) > 0:
		return check{statusWarn, name, fmt.Sprintf("the PreToolUse hook in %s runs while tool rules are off: every Bash and Monitor call starts seam for nothing (run: seamlessd install-hooks to remove it)",
			and(installed))}, true
	case len(managed) > 0:
		return check{statusInfo, name, fmt.Sprintf("the PreToolUse hook in managed settings %s runs while tool rules are off; an administrator must remove it",
			and(managed))}, true
	}
	return check{}, false
}

// triggerProblemsMax is how many skipped triggers the row names.
const triggerProblemsMax = 5

// triggerProblemsCheck names the triggers of active memories the index could
// not apply (a hand edit, say): each memory is still indexed and served, only
// that entry never matches. On with none skipped, it says how many apply. A
// warning while the feature is on; information while it is off, when no
// trigger does anything.
func triggerProblemsCheck(ctx context.Context, db *sql.DB, on bool) (check, bool) {
	const name = "triggers"
	all, err := store.MemoryTriggerProblems(ctx, db)
	if err != nil {
		return check{statusWarn, name, "cannot read the triggers index: " + err.Error()}, true
	}
	var problems []store.TriggerProblem
	for _, p := range all {
		if p.Active {
			problems = append(problems, p)
		}
	}
	if len(problems) == 0 {
		if !on {
			return check{}, false
		}
		counts, err := store.CountMemoryTriggers(ctx, db)
		if err != nil {
			return check{statusWarn, name, "cannot count the triggers: " + err.Error()}, true
		}
		return check{statusOK, name, fmt.Sprintf("%d %s on %d %s apply; none skipped",
			counts.Triggers, triggerPlural(counts.Triggers, "trigger", "triggers"),
			counts.Memories, triggerPlural(counts.Memories, "memory", "memories"))}, true
	}
	shown := make([]string, 0, triggerProblemsMax)
	for _, p := range problems[:min(len(problems), triggerProblemsMax)] {
		scope := p.Project
		if scope == "" {
			scope = "global"
		}
		shown = append(shown, scope+"/"+p.Name+": "+p.Problem)
	}
	detail := fmt.Sprintf("%d %s skipped, each memory still indexed: %s", len(problems),
		triggerPlural(len(problems), "trigger", "triggers"), strings.Join(shown, "; "))
	if extra := len(problems) - len(shown); extra > 0 {
		detail += fmt.Sprintf("; and %d more", extra)
	}
	detail += "; fix the memory's triggers with memory_edit or in its file"
	status := statusWarn
	if !on {
		status = statusInfo
		detail += " (tool rules are off)"
	}
	return check{status, name, detail}, true
}

// triggerPlural is one or many by n.
func triggerPlural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
