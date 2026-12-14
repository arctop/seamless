package main

// seam doctor -- client-side reachability + tool-count check.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/gitread"
)

// expectedTools mirrors mcp.ToolCount without importing the mcp server package
// into the CLI (which would pull its whole dependency tree). doctor asserts the
// running server exposes this many tools via tools/list.
//
// It is the REGISTERED count, which is not the same as the exposed count:
// optional features (internal/features) ship OFF, and a disabled feature's tools
// are hidden from tools/list. What a given daemon should be exposing is
// expectedTools minus the tools of ITS disabled features, which is why doctor
// reads the effective feature state from the console before judging the number
// (mcpToolsCheck below).
//
// seamlessd's own doctor asserts its compiled-in mcp.ToolCount against
// REGISTRATION on a SERVER install, which is feature-independent and correctly
// stays a bare equality; on a CLIENT install it asks the same live question this
// command does, through the same features.ToolCountVerdict. The two checks
// measure different things on purpose.
const expectedTools = 41

// lockedOnlyTool is the one tool a daemon lists only while it locks a project
// or, without peer_auth, while its access requests are on (mcp.LockedOnlyTools):
// a live tools/list that carries it is judged against one more registered tool,
// as seamlessd's doctor does with mcp.ToolCountWith.
const lockedOnlyTool = "access_request"

// warrantTools mirror mcp.WarrantTools: the tools a peer_auth daemon
// registers for the warrants feature and lists only while it is on. Neither
// expectedTools nor the feature arithmetic counts them, so a live list that
// carries them is judged without them.
var warrantTools = []string{"warrant_request", "warrant_withdraw", "warrant_list", "warrant_claim", "warrant_receipt",
	"warrant_catalog"}

// conversationTool mirrors mcp.BoardConversationTool: a peer_auth daemon
// registers it and lists it only while the message board is on. Like the
// warrant tools it is outside expectedTools and the feature arithmetic.
const conversationTool = "board_conversation"

var doctorCmd = spec("doctor", groupObservability, "reachability + key + tool-count check",
	noArgs(), bindNoOpts, runDoctor)

func runDoctor(ctx context.Context, e *env, _ *noOpts, _ []string) error {
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	base := cfg.ServerURL()

	var failed int
	report := func(ok bool, name, detail string) {
		label := "ok"
		if !ok {
			label = "FAIL"
			failed++
		}
		fmt.Fprintf(e.stdout, "  [%-4s] %s: %s\n", label, name, detail)
	}

	// Which file answered comes first: every line below describes the server
	// that file names. A ./seamless.yaml this command did not read is named
	// too, since seamlessd still reads one and the two would then disagree.
	report(true, "config", configSourceDetail(cfg))
	if note := ignoredWorkingDirConfig(cfg); note != "" {
		fmt.Fprintf(e.stdout, "  [%-4s] %s: %s\n", "note", "config", note)
	}

	// Health.
	client, cerr := cfg.HTTPClient(healthTimeout)
	if cerr != nil {
		return cerr
	}
	resp, herr := client.Get(base + "/healthz")
	if herr != nil {
		report(false, "server", "unreachable at "+cfg.DaemonAddress()+": "+herr.Error())
		if failed > 0 {
			return fmt.Errorf("doctor: %d check(s) failed", failed)
		}
	} else {
		var hz map[string]any
		derr := json.NewDecoder(resp.Body).Decode(&hz)
		_ = resp.Body.Close()
		if derr != nil {
			// Without this the check still fails, but reports a blank status and no reason.
			report(false, "server", "unreadable health response from "+cfg.DaemonAddress()+": "+derr.Error())
		} else {
			report(str(hz["status"]) == "ok", "server", fmt.Sprintf("%s (%s)", str(hz["status"]), cfg.DaemonAddress()))
		}
	}

	// Key + tool count via MCP tools/list.
	cli, _, derr := e.dial(ctx)
	if derr != nil {
		report(false, "mcp", "connect failed: "+derr.Error())
		return fmt.Errorf("doctor: %d check(s) failed", failed)
	}
	defer func() { _ = cli.Close() }()

	tools, terr := cli.ListTools(ctx, mcp.ListToolsRequest{})
	lockTools := false
	if terr != nil {
		report(false, "mcp_tools", "tools/list failed (bad key?): "+terr.Error())
	} else {
		locked := slices.ContainsFunc(tools.Tools, func(t mcp.Tool) bool { return t.Name == lockedOnlyTool })
		lockTools = slices.ContainsFunc(tools.Tools, func(t mcp.Tool) bool { return t.Name == "locks_list" })
		live, warrantsLive, conversationsLive := len(tools.Tools), 0, 0
		for _, t := range tools.Tools {
			switch {
			case slices.Contains(warrantTools, t.Name):
				warrantsLive++
			case t.Name == conversationTool:
				conversationsLive++
			}
		}
		ok, detail := toolsCheck(cfg, live-warrantsLive-conversationsLive, locked)
		if warrantsLive > 0 {
			detail += fmt.Sprintf(", and %d warrant tools (the warrants feature)", warrantsLive)
		}
		if conversationsLive > 0 {
			detail += ", and " + conversationTool + " (board conversations)"
		}
		report(ok, "mcp_tools", detail)
	}

	out, perr := callTool(ctx, cli, "project_list", nil)
	if perr != nil {
		report(false, "projects", perr.Error())
	} else {
		ps, _ := out["projects"].([]any)
		report(true, "projects", fmt.Sprintf("%d registered", len(ps)))
	}

	// Repo locks on: a lock declared for the working directory's repository is
	// checked at commit time only where the checkout runs the hooks.
	if lockTools {
		if label, detail := lockHooksCheck(ctx, cli, ""); label != "" {
			fmt.Fprintf(e.stdout, "  [%-4s] %s: %s\n", label, "repo_lock_hooks", detail)
		}
	}

	if failed > 0 {
		return fmt.Errorf("doctor: %d check(s) failed", failed)
	}
	return nil
}

// configSourceDetail names the config file seam loaded, or that it found none.
func configSourceDetail(cfg config.Config) string {
	if src := cfg.SourcePath(); src != "" {
		return "loaded from " + src
	}
	return "defaults + env (no $SEAMLESS_CONFIG and no ~/.config/seamless/seamless.yaml)"
}

// ignoredWorkingDirConfig is the note for a seamless.yaml in the working
// directory that seam did not load: config.LoadClient never reads one, though
// seamlessd's search still does, and a developer running ./bin/seam beside the
// pre-install layout's config would otherwise see the defaults with no reason
// given. "" when there is no such file, or it is the one loaded.
func ignoredWorkingDirConfig(cfg config.Config) string {
	here, err := os.Stat(config.WorkingDirConfig)
	if err != nil {
		return ""
	}
	if src := cfg.SourcePath(); src != "" {
		if loaded, lerr := os.Stat(src); lerr == nil && os.SameFile(here, loaded) {
			return ""
		}
	}
	abs, err := filepath.Abs(config.WorkingDirConfig)
	if err != nil {
		abs = config.WorkingDirConfig
	}
	return fmt.Sprintf("%s is not read: seam reads $SEAMLESS_CONFIG, then ~/.config/seamless/seamless.yaml, never the working directory's; "+
		"to use it, set SEAMLESS_CONFIG=%s", abs, abs)
}

// toolsCheck judges the live tools/list count and renders the mcp_tools detail.
// It reads the daemon's effective optional-feature state first, because with
// optional features defaulting to OFF a fresh install exposes FEWER tools than
// are registered, and that is the common case rather than the exception.
//
// The judging itself is features.ToolCountVerdict, shared with the client-role
// `seamlessd doctor`, which asks this same question from the other binary. Only
// the registered count differs between them: seamlessd reads mcp.ToolCount
// directly, this CLI mirrors it in expectedTools above. locked says the live
// list carries lockedOnlyTool, which a daemon locking a project registers too.
func toolsCheck(cfg config.Config, live int, locked bool) (bool, string) {
	feats, ferr := consoleFeatures(cfg)
	why := ""
	if ferr != nil {
		why = ferr.Error()
	}
	registered := expectedTools
	if locked {
		registered++
	}
	return features.ToolCountVerdict(registered, live, feats, why)
}

// consoleFeatures reads the daemon's effective optional-feature state from the
// console settings JSON -- the state the MCP tool gate actually resolves, file
// and env base plus the console's stored override, rather than whatever this
// machine's config file happens to say.
//
// The field is a POINTER on purpose: a daemon that predates the features
// contract answers without it, and decoding an absent object into a value would
// yield "every optional feature off" -- a plausible dummy indistinguishable from
// a real answer, and one that would lower the expected tool count on a daemon
// exposing all of them. Absent has to stay distinguishable from off.
func consoleFeatures(cfg config.Config) (*config.Features, error) {
	var data struct {
		FeaturesConfig *config.Features `json:"featuresConfig"`
	}
	if err := consoleJSON(cfg, "/console/settings?format=json", &data); err != nil {
		return nil, err
	}
	if data.FeaturesConfig == nil {
		return nil, errors.New("settings JSON carries no featuresConfig")
	}
	return data.FeaturesConfig, nil
}

// lockHooksDocs is where the hook lines any repository can add are.
const lockHooksDocs = "https://thereisnospoon.org/docs/guides/coordinate-agents/#commit-time-lock-checks"

// lockHooksCheck is seam doctor's repo_lock_hooks row for the checkout at dir
// ("" = the working directory): "ok" when its repository declares a lock and
// the checkout runs the repo-lock hooks (gitread.LockHooksActive), a "note"
// saying "hooks off" with the remedy when it does not, and no row ("") when
// dir is no checkout, the repository declares no active lock, or the locks
// cannot be read. A note and not a failure: the hooks are opt-in.
func lockHooksCheck(ctx context.Context, cli *mcpclient.Client, dir string) (label, detail string) {
	checkout, err := lkCheckout(dir)
	if err != nil {
		return "", ""
	}
	out, _, err := lkCall(ctx, cli, "locks_list", checkout)
	if err != nil {
		return "", ""
	}
	var labels []string
	locks, _ := out["locks"].([]any)
	for _, item := range locks {
		if l, _ := item.(map[string]any); l != nil && str(l["state"]) == string(core.RepoLockActive) {
			labels = append(labels, "LOCK "+str(l["label"]))
		}
	}
	if len(labels) == 0 {
		return "", ""
	}
	root := str(checkout["repo_root"])
	if gitread.LockHooksActive(root) {
		return "ok", fmt.Sprintf("%s: checked at commit and push time in %s", strings.Join(labels, ", "), root)
	}
	return "note", fmt.Sprintf("hooks off: %s is declared for this repository, but %s runs no reference-transaction "+
		"hook that calls seam lock check, so a commit that moves a guarded ref here is not checked; "+
		"add the hooks (%s)", strings.Join(labels, ", "), root, lockHooksDocs)
}
