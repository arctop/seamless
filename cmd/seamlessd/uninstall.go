package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/hooks"
	agentskills "github.com/arctop/seamless/internal/skills"
	"github.com/arctop/seamless/internal/update"
)

// Service identifiers, duplicated on purpose from the three install surfaces that
// each own a copy: the Makefile + deploy/launchd/com.arctop.seamless.plist and
// docs/install (launchd, systemd --user), and docs/install.ps1 (Scheduled Task).
// Each installer is fetched standalone with no shared template to read, so the
// names live at every site; keep these in sync when any installer renames one.
//
// legacyLaunchdLabel is the LaunchAgent label every release before the rename
// (plan:move-to-arctop) installed under. A Mac keeps it until an installer or
// `make install` that knows launchdLabel runs there again, and a rollback to a
// pre-rename release puts it back, so everything that finds, controls or
// removes the job accepts both (launchdJob), and the installers boot out and
// delete whichever one they are not installing.
const (
	launchdLabel       = "com.arctop.seamless"
	legacyLaunchdLabel = "org.thereisnospoon.seamless"
	systemdUnit        = "seamless.service"
)

// launchdPlist is label's LaunchAgent definition under home.
func launchdPlist(home, label string) string {
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist")
}

// launchdJob is the label of the LaunchAgent installed under home: the legacy
// label only when its plist is there and the current one's is not, else the
// current label (also when neither is installed, so a not-installed message
// names the plist an install writes today). exists is a stat.
func launchdJob(home string, exists func(string) bool) string {
	if !exists(launchdPlist(home, launchdLabel)) && exists(launchdPlist(home, legacyLaunchdLabel)) {
		return legacyLaunchdLabel
	}
	return launchdLabel
}

// fileExists is launchdJob's stat on the real filesystem.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// runUninstall reverses a full install on any supported OS: it stops and removes
// the per-user service, strips the Claude Code / Codex hook entries, deregisters
// the MCP server, removes the installed skills, and deletes the binaries. Config,
// the data dir (~/.seamless -- memories and notes are markdown that outlive
// the program) and the update records in the user cache folder (cacheRecords)
// are kept unless --purge is passed. Every external step is
// best-effort: an already-gone file or a missing client CLI is a note, never a
// failure, so uninstall is idempotent and safe to re-run.
//
// A client install (role: client) has neither a service nor a data dir, so both
// of those steps narrow rather than run: see uninstallService and purgePaths.
func runUninstall(args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	clientFlag := fs.String("client", "all", "which agent client(s) to remove hooks/MCP for: claude|claude-desktop|codex, a comma list of those, or all|detect")
	purge := fs.Bool("purge", false, "also delete the config dir (~/.config/seamless), the data dir (~/.seamless) and the update records in the user cache folder")
	dryRun := fs.Bool("dry-run", false, "print what would be removed and exit without changing anything")
	yes := fs.Bool("yes", false, "skip the confirmation prompt")
	settings := fs.String("settings", "~/.claude/settings.json", "Claude Code settings.json to remove hooks from")
	codexHooksFlag := fs.String("codex-hooks", "", "Codex hooks.json to remove hooks from (default $CODEX_HOME/hooks.json, else ~/.codex/hooks.json)")
	desktopConfigFlag := fs.String("desktop-config", "", "Claude desktop app claude_desktop_config.json to remove the MCP bridge from (default: the app's per-OS location)")
	urlFlag := fs.String("url", "", "base URL of seamlessd (default derived from config addr)")
	installDirFlag := fs.String("install-dir", "", "directory the binaries were installed to (default $SEAMLESS_INSTALL_DIR, else ~/.local/bin)")
	mcpFlag := fs.Bool("mcp", true, "also deregister the MCP server (claude/codex mcp remove)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// The Claude app chat surface is uninstalled by removing its desktop-config
	// entry -- no hooks, no skills, no client CLI. --client claude-desktop scopes
	// the client step to that alone; "all" (the default) includes it after the
	// hook clients on any platform that can host it, so a full uninstall never
	// leaves the app pointed at a deleted bridge binary. An absent file or entry
	// stays a quiet note.
	targets, err := parseInstallTargets(*clientFlag, detectInstallTargets())
	if err != nil {
		return fmt.Errorf("seamlessd.uninstall: %w", err)
	}
	includeDesktop := slices.Contains(targets, targetClaudeDesktop)
	clients := hookClientsFor(targets)

	// Config is best-effort: uninstall must work when the config is broken or
	// gone, and must NEVER mint a key file (no EnsureAPIKey). A load failure falls
	// back to defaults for the data dir and the hook base URL.
	cfg, cfgErr := config.Load()
	if cfgErr != nil {
		fmt.Printf("%s could not load config (%v); using defaults\n", yellow("warning:"), cfgErr)
		cfg = config.Defaults()
		if dd, e := expandHome(cfg.DataDir); e == nil {
			cfg.DataDir = dd
		}
	}
	baseURL := strings.TrimSpace(*urlFlag)
	if baseURL == "" {
		baseURL = cfg.ServerURL()
	}
	installDir := resolveInstallDir(*installDirFlag)
	configDir, cerr := expandHome("~/.config/seamless")
	if cerr != nil {
		configDir = "~/.config/seamless"
	}
	// A client install owns no data dir. It writes no database and no corpus,
	// so the ~/.seamless a client's config resolves to is config.Defaults'
	// placeholder rather than anything this install made -- and on a box that
	// used to run a server it is the SERVER's corpus, still holding the only
	// copy of every memory and note. Purging it in a client's name would delete
	// data this role never owned. Empty here means "not in scope", and every
	// surface below reads it through purgePaths.
	dataDir := cfg.DataDir
	if cfg.IsClient() {
		dataDir = ""
	}
	// The update records are in scope on either role: a client's follower
	// keeps its record there, and seam touchid update keeps its own on any Mac
	// with the Touch ID app, a server's owner's too. No cache folder (no
	// $HOME, say) is none.
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		cacheDir = ""
	}
	records := uninstallCacheRecords(cacheDir)

	printUninstallPreamble(targetNames(targets), installDir, configDir, dataDir, records, *purge, *dryRun)

	if !*dryRun && !*yes && stdinIsTerminal() && !confirmUninstall(os.Stdin, os.Stdout) {
		fmt.Println(dim("aborted -- nothing was changed"))
		return nil
	}

	// Service first: stopping it releases the running binary (notably the Windows
	// image lock) before the binaries are removed.
	uninstallService(cfg.IsClient(), installDir, *dryRun)

	for _, client := range clients {
		path, cli := *settings, "claude"
		if client == hooks.ClientCodex {
			path, cli = strings.TrimSpace(*codexHooksFlag), "codex"
			if path == "" {
				path = defaultCodexHooksPath()
			}
		}
		statusOpts := hooks.InstallOptions{
			Client: client, BaseURL: baseURL, APIKey: cfg.MCP.APIKey,
			SeamBin: filepath.Join(installDir, seamBinName()), ConfigPath: absConfigPath(cfg.SourcePath()),
		}
		if err := uninstallClientHooks(client, path, statusOpts, *dryRun); err != nil {
			return fmt.Errorf("seamlessd.uninstall: %w", err)
		}
		if *mcpFlag {
			deregisterMCP(cli, *dryRun)
		}
	}

	if includeDesktop && *mcpFlag {
		fmt.Printf("\n%s\n", bold("Claude app (chat)"))
		deregisterClaudeDesktopMCP(*desktopConfigFlag, *dryRun)
	}

	if len(clients) > 0 {
		removeSkills(clients, *dryRun)
	}
	removeBinaries(installDir, runtime.GOOS, *dryRun)
	if *purge {
		purgeData(configDir, dataDir, records, *dryRun)
	}

	fmt.Printf("\n%s\n", green("Seamless uninstalled."+dryRunTag(*dryRun)))
	if !*purge {
		kept := tildePaths(purgePaths(configDir, dataDir))
		if records.root != "" {
			kept = append(kept, "the update records in "+tildePath(records.root))
		}
		fmt.Printf("%s%s\n", fieldCont, dim("kept "+andList(kept)+" -- re-run with --purge to delete"))
	}
	return nil
}

// uninstallService prints the Service block and, on a server install, runs the
// teardown.
//
// A client registers no launchd job, systemd unit or Scheduled Task: the
// installer skips that branch entirely for it, so there is nothing of this
// install's to stop. Running the teardown anyway would not be a harmless no-op
// on the one machine where it matters -- a box hosting both a server and a
// second user's client would have its running daemon stopped and deregistered
// by a client uninstall, which is precisely the blast radius the role exists to
// contain.
func uninstallService(isClient bool, installDir string, dryRun bool) {
	fmt.Printf("\n%s\n", bold("Service"))
	if isClient {
		fieldRow("kind", dim("not installed (role: client -- this install runs no daemon)"))
		return
	}
	runTeardown(serviceTeardown(runtime.GOOS, homeDir(), os.Getuid(), installDir, ownUpdateTask(), resolveWindowsService()), dryRun)
}

// purgePaths is what --purge deletes: the config dir always, the data dir only
// when this install owns one (dataDir is empty for a client role). It is the one
// derivation, shared by the preamble, the purge itself, and the "kept" footer,
// so a client can never be told it will delete a directory it then leaves alone.
func purgePaths(configDir, dataDir string) []string {
	if strings.TrimSpace(dataDir) == "" {
		return []string{configDir}
	}
	return []string{configDir, dataDir}
}

// usageNudgeDirName is the folder of markers an edit's usage nudge keeps in
// seam's cache folder, one file a session (cmd/seam/hook_nudge.go's
// usageNudgeDirName, copied as touchIDUpdateFiles are). It is seam's alone,
// so --purge removes it whole.
const usageNudgeDirName = "usage-nudge"

// touchIDUpdateFiles are the files seam touchid update keeps in seam's cache
// folder, os.UserCacheDir()/seamless: its lock, its record of the last
// refresh and its --auto log. The names are cmd/seam/touchid_update.go's
// touchIDUpdate{Lock,State,Log}Name, copied because that is another binary's
// package; a test reads that file to keep the two the same.
var touchIDUpdateFiles = []string{"touchid-update.lock", "touchid-update.json", "touchid-update.log"}

// cacheRecords is what --purge deletes from the user cache folder
// (os.UserCacheDir): the update records plan:client-updates added -- a client
// computer's follower's lock, record and log (update.ClientStateDir), and seam
// touchid update's lock, record and log -- and the follower's own directory
// once those leave it empty; and the folder of seam's usage nudge markers.
// Never the seamless folder they sit in, nor anything else there: other
// things keep files in it (the test sharder's timings, for one).
//
// Without --purge they stay, like the config: a few hundred bytes each, in a
// folder the OS may clear, and a reinstall reads them -- the follower's record
// carries its backoff, so a reinstalled client does not retry at every session
// start a release that failed an hour ago.
type cacheRecords struct {
	// root is <cache>/seamless, for display; "" when there is no cache folder.
	root string
	// files are the records, each removed alone.
	files []string
	// dir is the follower's directory, removed only when empty.
	dir string
	// nudges is the usage nudge markers' folder, removed whole.
	nudges string
}

// uninstallCacheRecords is cacheRecords under cacheDir; "" has none.
func uninstallCacheRecords(cacheDir string) cacheRecords {
	if strings.TrimSpace(cacheDir) == "" {
		return cacheRecords{}
	}
	dir := update.ClientStateDir(cacheDir)
	root := filepath.Dir(dir)
	r := cacheRecords{root: root, dir: dir, nudges: filepath.Join(root, usageNudgeDirName),
		files: []string{update.ClientLockPath(dir), update.ClientRecordPath(dir), update.ClientLogPath(dir)}}
	for _, name := range touchIDUpdateFiles {
		r.files = append(r.files, filepath.Join(root, name))
	}
	return r
}

// words names the records in full for the preamble, "" when there are none.
func (r cacheRecords) words() string {
	if r.root == "" {
		return ""
	}
	return "the update records in " + tildePath(r.root) + ": " +
		filepath.Join(filepath.Base(r.dir), "{update.lock,follow.json,follow.log}") + ", touchid-update.{lock,json,log}" +
		" and " + filepath.Base(r.nudges) + string(filepath.Separator)
}

// tildePaths abbreviates each path for display.
func tildePaths(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = tildePath(p)
	}
	return out
}

// purgeExportAdvice is printed above the uninstall confirmation whenever
// --purge is in play. The data dir holds the markdown corpus, which is the
// source of truth for every memory and note -- nothing else has a copy, and
// `seamlessd export` is one command that makes the delete reversible. It is
// advice at the moment of the decision, not a second prompt.
const purgeExportAdvice = "export first: seamlessd export"

// printUninstallPreamble prints the header block: which client targets, where
// the binaries live, and whether user data is kept or purged.
func printUninstallPreamble(names []string, installDir, configDir, dataDir string, records cacheRecords, purge, dryRun bool) {
	fmt.Printf("\n%s %s\n", bold("Seamless"), dim("uninstall"+dryRunTag(dryRun)))
	fieldRow("clients", strings.Join(names, ", "))
	fieldRow("bin", tildePath(installDir))
	targets := strings.Join(tildePaths(purgePaths(configDir, dataDir)), ", ")
	recordsLine := func() {
		if w := records.words(); w != "" {
			contDim("and " + w)
		}
	}
	if purge {
		fieldRow("purge", yellow("will delete ")+dim(targets))
		recordsLine()
		// The export advice is about the markdown corpus specifically. With no
		// data dir in scope there is nothing here that only this machine has,
		// and telling a client to export first would send it to a daemon whose
		// corpus this uninstall is not touching.
		if dataDir != "" {
			fmt.Printf("%s%s%s\n", fieldCont, yellow(purgeExportAdvice),
				dim(" -- memories and notes are markdown files, and nothing else keeps a copy"))
		}
	} else {
		fieldRow("keep", dim(targets+" (use --purge to delete)"))
		recordsLine()
	}
}

// confirmUninstall asks for confirmation, defaulting to No so a stray Enter is
// safe. Only called on an interactive terminal without --yes/--dry-run.
func confirmUninstall(in io.Reader, out io.Writer) bool {
	fmt.Fprintf(out, "\n%s remove Seamless from this machine? [y/N]: ", bold("uninstall:"))
	line, _ := bufio.NewReader(in).ReadString('\n') //nolint:errcheck // EOF/short read still yields the text read; an empty line declines, the safe default
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	default:
		return false
	}
}

// resolveInstallDir picks where the binaries were installed: an explicit
// --install-dir wins, then $SEAMLESS_INSTALL_DIR (the installers' override), else
// ~/.local/bin. A leading ~ is expanded.
func resolveInstallDir(flagVal string) string {
	for _, cand := range []string{strings.TrimSpace(flagVal), strings.TrimSpace(os.Getenv("SEAMLESS_INSTALL_DIR"))} {
		if cand != "" {
			if p, err := expandHome(cand); err == nil {
				return p
			}
			return cand
		}
	}
	if p, err := expandHome("~/.local/bin"); err == nil {
		return p
	}
	return filepath.Join(homeDir(), ".local", "bin")
}

// homeDir returns the user's home directory, or "" if undiscoverable (callers
// build paths that simply won't match anything, which is a safe no-op).
func homeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// serviceTeardownPlan is the OS-specific set of steps that stop and deregister
// the per-user service. It is a pure value so it can be asserted in tests
// without executing anything, mirroring browserCommand's shape.
type serviceTeardownPlan struct {
	Label       string      // human label for the service kind
	StopCmds    []*exec.Cmd // run first, best-effort (stop + deregister)
	RemoveFiles []string    // os.Remove after StopCmds (a missing file is fine)
	ReloadCmds  []*exec.Cmd // run after RemoveFiles, best-effort
	PathEdits   []*exec.Cmd // Windows only: strip the install dir from the user PATH
}

// serviceTeardown builds the teardown steps for goos. This is the first place
// service management lives in Go; install writes the plist/unit/task from the
// Makefile and the two installer scripts, so the identifiers are re-derived here.
//
// On Windows win is what runs this user's daemon (resolveWindowsService):
// this user's Seamless tasks -- the per-user one, and a \Seamless an earlier
// release registered when its principal is this user; another user's task is
// not this uninstall's to end or delete, so it is never named -- the
// installer's Startup-shortcut fallback, and the daemon running from this
// install however it was started (windowsTeardown).
//
// It also removes what the daemon's updater spawner leaves behind
// (update_spawn.go): on Windows the per-user update task, updateTask ("" when
// this user's SID could not be read); on Linux any attempt's transient unit
// still loaded, stopped before the service so an updater caught mid-update
// cannot restart what this removes (--collect clears a finished one). The
// darwin updater is a plain process in a session of its own, which leaves
// nothing to remove.
func serviceTeardown(goos, home string, uid int, installDir, updateTask string, win windowsService) serviceTeardownPlan {
	switch goos {
	case "darwin":
		// Both labels, the legacy one too: a Mac not yet migrated has only
		// that one, and one a cross-rename rollback left behind can have both
		// loaded. A label that is not loaded fails its bootout, harmlessly.
		p := serviceTeardownPlan{Label: "launchd (" + launchdLabel + ")"}
		for _, label := range []string{launchdLabel, legacyLaunchdLabel} {
			p.StopCmds = append(p.StopCmds, exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%d/%s", uid, label)))
			p.RemoveFiles = append(p.RemoveFiles, launchdPlist(home, label))
		}
		return p
	case "windows":
		return windowsTeardown(win, installDir, updateTask)
	default: // linux and other unixes run the systemd --user unit
		unit := filepath.Join(home, ".config", "systemd", "user", systemdUnit)
		return serviceTeardownPlan{
			Label: "systemd --user (" + systemdUnit + ")",
			StopCmds: []*exec.Cmd{
				// A glob matches only units loaded now, which is every leftover
				// transient one: they exist only while loaded.
				exec.Command("systemctl", "--user", "stop", updateUnitPrefix+"*.service"),
				exec.Command("systemctl", "--user", "disable", "--now", systemdUnit),
			},
			RemoveFiles: []string{unit},
			ReloadCmds:  []*exec.Cmd{exec.Command("systemctl", "--user", "daemon-reload")},
		}
	}
}

// windowsPathRemoveScript is the PowerShell that removes installDir from the User
// Path -- the exact inverse of install.ps1's SetEnvironmentVariable('Path', ...,
// 'User'), which also rewrites the registry and broadcasts WM_SETTINGCHANGE.
func windowsPathRemoveScript(installDir string) string {
	d := strings.ReplaceAll(installDir, "'", "''") // PowerShell single-quote escape
	return fmt.Sprintf(`$d='%s'; $p=[Environment]::GetEnvironmentVariable('Path','User'); `+
		`if ($p) { $n=(($p -split ';') | Where-Object { $_ -and $_ -ne $d }) -join ';'; `+
		`[Environment]::SetEnvironmentVariable('Path',$n,'User') }`, d)
}

// runTeardown executes (or, in dry-run, describes) a service teardown plan. Stop,
// reload, and PATH commands are best-effort: an unloaded service, an absent task,
// or a locked-down box are all expected and must not fail the uninstall.
func runTeardown(p serviceTeardownPlan, dryRun bool) {
	fieldRow("kind", p.Label)
	if dryRun {
		for _, c := range p.StopCmds {
			contDim("would run " + strings.Join(c.Args, " "))
		}
		for _, f := range p.RemoveFiles {
			contDim("would remove " + tildePath(f))
		}
		for _, c := range p.ReloadCmds {
			contDim("would run " + strings.Join(c.Args, " "))
		}
		if len(p.PathEdits) > 0 {
			contDim("would remove the install dir from the user PATH")
		}
		return
	}
	runBestEffort(p.StopCmds)
	for _, f := range p.RemoveFiles {
		switch err := os.Remove(f); {
		case err == nil:
			cont(green("removed ") + dim(tildePath(f)))
		case os.IsNotExist(err):
			// nothing installed here
		default:
			cont(yellow("could not remove ") + dim(tildePath(f)))
		}
	}
	runBestEffort(p.ReloadCmds)
	runBestEffort(p.PathEdits)
	cont(green("stopped & deregistered"))
}

// runBestEffort runs each command and ignores failures: during teardown an
// unloaded service, an absent Scheduled Task, or a locked-down box are all
// expected, not errors that should stop the uninstall.
func runBestEffort(cmds []*exec.Cmd) {
	for _, c := range cmds {
		_ = c.Run() //nolint:errcheck // teardown commands are best-effort by design
	}
}

// uninstallClientHooks removes (or previews) one client's Seamless hook entries
// from its settings/hooks file, printing a block that matches install's shape.
// For Claude Code it also names any Seamless hooks in Claude Code's managed
// settings: uninstall cannot remove those, and they keep calling a seam that is
// about to be gone.
func uninstallClientHooks(client hooks.Client, path string, statusOpts hooks.InstallOptions, dryRun bool) error {
	expanded, err := expandHome(path)
	if err != nil {
		return err
	}
	label := "Claude Code"
	if client == hooks.ClientCodex {
		label = "Codex"
	}
	fmt.Printf("\n%s\n", bold(label))

	statusOpts.Client = client
	// Tool-time rules' PreToolUse counts too, on or off: uninstall removes it
	// either way (hooks.Uninstall), and a managed copy is left behind as well.
	statusOpts.ToolRules = true
	if dryRun {
		statusOpts.SettingsPath = expanded
		status, err := hooks.InstalledStatus(statusOpts)
		if err != nil {
			return err
		}
		printHookRow(len(status.Owned), status.Owned, expanded, true)
	} else {
		res, err := hooks.Uninstall(hooks.UninstallOptions{Client: client, SettingsPath: expanded, BaseURL: statusOpts.BaseURL})
		if err != nil {
			return err
		}
		printHookRow(len(removedEvents(res.Actions)), removedEvents(res.Actions), expanded, false)
		if res.BackupPath != "" {
			fieldRow("backup", dim(tildePath(res.BackupPath)))
		}
	}
	if client == hooks.ClientClaudeCode {
		printManagedLeftBehind(inspectClaudeManagedHooks(claudeManagedSettingsDir(), statusOpts))
	}
	return nil
}

// printManagedLeftBehind names the Seamless hooks Claude Code's managed settings
// still carry after an uninstall, and who can remove them.
func printManagedLeftBehind(m claudeManagedHooks) {
	for _, src := range m.sources {
		fieldRow("managed", yellow(fmt.Sprintf("%s still run from %s", hookEventNames(src.status.Owned), tildePath(src.path))))
		contDim("that file is not Seamless's to edit: ask whoever deployed it to remove them")
	}
	for _, msg := range m.errs {
		fieldRow("managed", yellow(msg))
	}
}

// printHookRow renders the "hooks" summary line for a client block.
func printHookRow(n int, events []string, path string, dryRun bool) {
	if n == 0 {
		fieldRow("hooks", dim("none installed  · "+tildePath(path)))
		return
	}
	verb := green(fmt.Sprintf("removed %d", n))
	if dryRun {
		verb = dim(fmt.Sprintf("would remove %d", n))
	}
	fieldRow("hooks", verb+"  "+dim("· "+tildePath(path)))
	contDim(strings.Join(events, ", "))
}

// removedEvents returns the event names an uninstall removed.
func removedEvents(actions []string) []string {
	var out []string
	for _, a := range actions {
		if event, act, ok := strings.Cut(a, ": "); ok && act == "removed" {
			out = append(out, event)
		}
	}
	return out
}

// mcpGetArgs / mcpRemoveArgs are the client-CLI argv for probing and removing the
// Seamless MCP server. Both clients name the server "seamless" (see
// claudeMCPAddArgs / codexMCPAddArgs) and `mcp remove` drops it from whichever
// scope holds it, so one pair serves both.
func mcpGetArgs() []string    { return []string{"mcp", "get", "seamless"} }
func mcpRemoveArgs() []string { return []string{"mcp", "remove", "seamless"} }

// deregisterMCP removes the Seamless MCP registration from a client's CLI,
// best-effort and symmetric with registerClaudeMCP/registerCodexMCP: a missing
// CLI or an absent registration is a quiet, dim note.
func deregisterMCP(cli string, dryRun bool) {
	bin, err := exec.LookPath(cli)
	if err != nil {
		fieldRow("mcp", dim(cli+" CLI not found"))
		return
	}
	if dryRun {
		fieldRow("mcp", dim("would run "+cli+" "+strings.Join(mcpRemoveArgs(), " ")))
		return
	}
	runner := execMCPCommandRunner{client: cli, path: bin, timeout: mcpCommandTimeout}
	ctx := context.Background()
	if _, getErr := runner.Run(ctx, mcpGetArgs()...); getErr != nil {
		fieldRow("mcp", dim("not registered"))
		return
	}
	if out, aerr := runner.Run(ctx, mcpRemoveArgs()...); aerr != nil {
		fieldRow("mcp", yellow("could not deregister"))
		contDim(strings.TrimSpace(string(out)))
		return
	}
	fieldRow("mcp", green("deregistered"))
}

// removeSkills removes only the selected clients' maintained packages and
// delivered-once markers. Claude and Codex homes are independent, including a
// custom CODEX_HOME, so --client=codex never disturbs Claude's skills.
func removeSkills(clients []hooks.Client, dryRun bool) {
	fmt.Printf("\n%s\n", bold("Skills"))
	opts, err := agentskills.OptionsFromEnvironment()
	if err != nil {
		fieldRow("skills", dim("none installed"))
		return
	}
	for _, client := range clients {
		label := "Claude Code"
		if client == hooks.ClientCodex {
			label = "Codex"
		}
		skillClient, clientErr := agentSkillClient(client)
		if clientErr != nil {
			fieldRow(label, yellow("could not resolve skill home"))
			contDim(clientErr.Error())
			continue
		}
		removed, removeErr := agentskills.Remove(skillClient, opts, dryRun)
		if removeErr != nil {
			fieldRow(label, yellow("could not remove skills"))
			contDim(removeErr.Error())
			continue
		}
		items := append([]string(nil), removed.Skills...)
		if removed.Marker {
			items = append(items, agentskills.OnboardMarker)
		}
		switch {
		case len(items) == 0:
			fieldRow(label, dim("none installed  · "+tildePath(removed.Root)))
		case dryRun:
			fieldRow(label, dim("would remove "+strings.Join(items, ", "))+dim("  · "+tildePath(removed.Root)))
		default:
			fieldRow(label, green("removed ")+dim(strings.Join(items, ", "))+dim("  · "+tildePath(removed.Root)))
		}
	}
}

// removeBinaries deletes the installed seamlessd/seam binaries from installDir.
func removeBinaries(installDir, goos string, dryRun bool) {
	fmt.Printf("\n%s\n", bold("Binaries"))
	for _, name := range binFileNames(goos) {
		path := filepath.Join(installDir, name)
		if _, err := os.Stat(path); err != nil {
			fieldRow("bin", dim(tildePath(path)+" (absent)"))
			continue
		}
		if dryRun {
			fieldRow("bin", dim("would remove "+tildePath(path)))
			continue
		}
		if err := removeBinary(path); err != nil {
			fieldRow("bin", yellow("could not remove ")+dim(tildePath(path)+": "+err.Error()))
		} else {
			fieldRow("bin", green("removed ")+dim(tildePath(path)))
		}
	}
}

// binFileNames is the installed binary filenames for goos (.exe on Windows).
func binFileNames(goos string) []string {
	if goos == "windows" {
		return []string{"seamlessd.exe", "seam.exe"}
	}
	return []string{"seamlessd", "seam"}
}

// removeBinary deletes an installed binary. On POSIX os.Remove unlinks even the
// running seamlessd (the inode is freed at process exit). On Windows a running
// .exe image is locked and cannot be deleted -- when the user runs the INSTALLED
// seamlessd.exe uninstall, this process still holds its own image. Renaming a
// loaded exe IS allowed there, so fall back to renaming it aside (mirroring the
// installer's Install-OneBinary) and a best-effort delete; a still-locked
// leftover (<name>.old) is harmless and cleared by a later run.
func removeBinary(path string) error {
	if err := os.Remove(path); err == nil || os.IsNotExist(err) {
		return nil
	}
	aside := path + ".old"
	_ = os.Remove(aside)
	if err := os.Rename(path, aside); err != nil {
		return err
	}
	_ = os.Remove(aside) // may still be locked until this process exits; fine
	return nil
}

// purgeData deletes the config and data directories (only with --purge). A guard
// refuses obviously wrong targets so a misconfigured data_dir cannot turn --purge
// into a catastrophe. On a client role dataDir is empty and only the config dir
// is in scope -- see purgePaths. Then it deletes the update records
// (purgeCacheRecords).
func purgeData(configDir, dataDir string, records cacheRecords, dryRun bool) {
	fmt.Printf("\n%s\n", bold("Purge"))
	for _, d := range purgePaths(configDir, dataDir) {
		if err := purgeGuard(d); err != nil {
			fieldRow("purge", yellow("refused ")+dim(tildePath(d)+": "+err.Error()))
			continue
		}
		if _, err := os.Stat(d); err != nil {
			fieldRow("purge", dim(tildePath(d)+" (absent)"))
			continue
		}
		if dryRun {
			fieldRow("purge", dim("would delete "+tildePath(d)))
			continue
		}
		if err := os.RemoveAll(d); err != nil {
			fieldRow("purge", yellow("could not delete ")+dim(tildePath(d)))
		} else {
			fieldRow("purge", green("deleted ")+dim(tildePath(d)))
		}
	}
	purgeCacheRecords(records, dryRun)
}

// purgeCacheRecords deletes each update record that is there, one file at a
// time (a link is removed, never what it points at), then the follower's
// directory if that left it empty. Nothing else in the cache folder is
// touched. A record that cannot be deleted (a follower holding its lock on
// Windows) is a note, as every purge step is.
func purgeCacheRecords(r cacheRecords, dryRun bool) {
	if r.root == "" {
		return
	}
	found := 0
	for _, f := range r.files {
		if _, err := os.Lstat(f); err != nil {
			continue
		}
		found++
		switch err := removeRecord(f, dryRun); {
		case dryRun:
			fieldRow("purge", dim("would delete "+tildePath(f)))
		case err != nil:
			fieldRow("purge", yellow("could not delete ")+dim(tildePath(f)+": "+err.Error()))
		default:
			fieldRow("purge", green("deleted ")+dim(tildePath(f)))
		}
	}
	if !dryRun {
		_ = os.Remove(r.dir) //nolint:errcheck // only an empty directory goes; one that still holds anything stays, as it should
	}
	// The nudge markers' folder is seam's alone: it goes whole. Only a real
	// directory: a link there is left, and so is what it points at.
	if st, err := os.Lstat(r.nudges); err == nil && st.IsDir() {
		found++
		switch err := removeNudges(r.nudges, dryRun); {
		case dryRun:
			fieldRow("purge", dim("would delete "+tildePath(r.nudges)))
		case err != nil:
			fieldRow("purge", yellow("could not delete ")+dim(tildePath(r.nudges)+": "+err.Error()))
		default:
			fieldRow("purge", green("deleted ")+dim(tildePath(r.nudges)))
		}
	}
	if found == 0 {
		fieldRow("purge", dim("no update records in "+tildePath(r.root)))
	}
}

// removeNudges removes the usage nudge markers' folder, or nothing in a dry
// run.
func removeNudges(dir string, dryRun bool) error {
	if dryRun {
		return nil
	}
	return os.RemoveAll(dir)
}

// removeRecord removes one record file, or nothing in a dry run.
func removeRecord(path string, dryRun bool) error {
	if dryRun {
		return nil
	}
	return os.Remove(path)
}

// purgeGuard refuses to delete a path that is empty, the filesystem root, or the
// user's home directory -- guarding against a misconfigured data_dir (e.g. "~"
// or "/") turning --purge into a disaster.
func purgeGuard(p string) error {
	if strings.TrimSpace(p) == "" {
		return fmt.Errorf("empty path")
	}
	clean := filepath.Clean(p)
	if clean == string(filepath.Separator) || clean == "." || clean == "~" {
		return fmt.Errorf("refuses %q", clean)
	}
	if home := homeDir(); home != "" && filepath.Clean(home) == clean {
		return fmt.Errorf("refuses the home directory")
	}
	return nil
}

// cont prints a continuation line aligned under a fieldRow's value column.
func cont(s string) { fmt.Printf("%s%s\n", fieldCont, s) }

// contDim prints a dimmed continuation line.
func contDim(s string) { cont(dim(s)) }

// dryRunTag annotates headers during a dry run.
func dryRunTag(dryRun bool) string {
	if dryRun {
		return " (dry run)"
	}
	return ""
}
