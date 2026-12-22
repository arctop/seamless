package main

// seam lock -- list, declare, acquire and release repo locks (the locks_* MCP
// tools). A lock guards a repository's refs, and is named by the repository's
// checkout: seam resolves the checkout's git identity on this machine (its
// root, its main checkout, its origin, following a side clone's local-path
// origin to the repository it was cloned from) and sends it, so the daemon
// never reads this machine's disk to find it. A host lock (--host-lock NAME) is
// a lock on this machine instead, named by its name alone: the daemon keys it
// on the machine name seam sends with every call.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/gitread"
)

var (
	lockListCmd = spec("lock list", groupLocks, "list the locks, this repository's with --here, or this machine's host locks with --host",
		noArgs(), bindLockList, runLockList)
	lockDeclareCmd = spec("lock declare", groupLocks, "declare this repository's lock, or this machine's (--host-lock), once per name",
		noArgs(), bindLockDeclare, runLockDeclare)
	lockAcquireCmd = spec("lock acquire", groupLocks, "take this repository's lock or a host lock, or refresh the lease you hold (--wait: queue for it)",
		noArgs(), bindLockAcquire, runLockAcquire)
	lockReleaseCmd = spec("lock release", groupLocks, "release a lock you hold (--force: the owner's override)",
		noArgs(), bindLockRelease, runLockRelease)
)

// lkReadLocalRepo reports the main checkout root and the origin of the
// repository at path, or "" and "" when path is no checkout:
// core.FollowLocalOrigin's reader, on this machine's disk.
func lkReadLocalRepo(path string) (string, string) {
	if _, err := os.Lstat(filepath.Join(path, ".git")); err != nil {
		return "", ""
	}
	main := gitread.MainWorktreeRoot(path)
	return main, gitread.OriginURL(main)
}

// lkCheckout resolves the checkout at dir ("" = the working directory) to the
// identity the lock tools take. A directory outside any repository is an error
// naming the remedy.
func lkCheckout(dir string) (map[string]any, error) {
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		dir = wd
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	root := gitread.RepoRoot(abs)
	if root == "" {
		return nil, fmt.Errorf("%s is not inside a git repository: run seam lock from the repository's checkout, or pass --cwd", abs)
	}
	main := gitread.MainWorktreeRoot(root)
	args := map[string]any{"cwd": abs, "repo_root": root, "main_worktree_root": main}
	if origin := core.FollowLocalOrigin(gitread.OriginURL(main), main, lkReadLocalRepo); origin != "" {
		args["repo_origin"] = origin
	}
	return args, nil
}

// lkCall calls a lock tool once and returns its answer decoded and as sent
// (for --json). A refusal from a server that does not serve the tool at all --
// repo locks switched off there, or a server that predates them -- is said in
// those words, found by asking tools/list rather than by reading the error.
func lkCall(ctx context.Context, cli *mcpclient.Client, tool string, args map[string]any) (map[string]any, string, error) {
	return lkCallRun(ctx, cli, tool, args, "")
}

// lockRunMetaKey is the _meta key under which a `seam lock run` names itself on
// its acquires and releases (internal/mcp's LockRunMetaKey; call_catalog_test
// holds the two equal).
const lockRunMetaKey = "seamless/lock_run"

// lkCallRun is lkCall for the run of `seam lock run` named run ("" for none):
// the daemon keeps its hold and its place apart from its session's other runs'.
// An error that is the daemon's fault rather than its answer is marked as one
// (isFault).
func lkCallRun(ctx context.Context, cli *mcpclient.Client, tool string, args map[string]any, run string) (map[string]any, string, error) {
	var meta map[string]any
	if run != "" {
		meta = map[string]any{lockRunMetaKey: run}
	}
	callCtx, status := withCallStatus(ctx)
	_, text, err := callToolMeta(callCtx, cli, tool, args, meta)
	if err = markFault(err, status.Load()); isFault(err) {
		return nil, "", err
	}
	if err != nil {
		if off := lkServed(ctx, cli, tool); off != nil {
			return nil, "", off
		}
		return nil, "", err
	}
	// Every answer is a JSON object: unreadable text is something other than
	// seamlessd answering, never an empty result.
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		return nil, "", fmt.Errorf("unreadable %s response from seamlessd: %w", tool, err)
	}
	return out, text, nil
}

// errLkNotServed is a server whose tools/list holds no lock tool.
var errLkNotServed = errors.New("this server does not offer the repo lock tools: repo locks are switched off there " +
	"-- turn them on in its console under Settings -> Features, or with features.repo_locks: true in its config " +
	"(no lock is deleted while they are off) -- or the server predates them")

// lkServed returns errLkNotServed when the server lists no tool named tool, nil
// when it does or when the list cannot be read (the call's own error stands).
func lkServed(ctx context.Context, cli *mcpclient.Client, tool string) error {
	res, err := cli.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		return nil
	}
	for _, t := range res.Tools {
		if t.Name == tool {
			return nil
		}
	}
	return fmt.Errorf("%w (no %s)", errLkNotServed, tool)
}

// lkTitle is how a line names a lock: "LOCK seamless main", or "HOST
// example-host gate" for a host lock. A server that predates host locks sends
// no title, and every lock it has is a repo lock.
func lkTitle(l map[string]any) string {
	if t := str(l["title"]); t != "" {
		return t
	}
	return "LOCK " + str(l["label"])
}

// lkLine renders one lock as the human line every lock command prints:
// "LOCK seamless main", its state, and its refs.
func lkLine(l map[string]any) string {
	if str(l["kind"]) == "host" {
		return lhLine(l)
	}
	state := "free"
	switch {
	case str(l["state"]) == string(core.RepoLockRequested):
		state = "waits for the owner's approval"
	case l["held"] == true:
		state = "held"
		if who := str(l["holder_session"]); who != "" {
			state += " by " + who
		}
		if until := lkWhen(str(l["until"])); until != "" {
			state += " until " + until
		}
	case l["lapsed"] == true:
		state = "free (a lapsed hold)"
	}
	line := fmt.Sprintf("%s  %s  %s", lkTitle(l), state, strings.Join(strs(l["refs"]), ","))
	return line + lkQueueWords(l) + llLandingWords(l)
}

// lkQueueWords is the queue when anyone waits -- its length, and the next
// waiter where the server named that session -- or "".
func lkQueueWords(l map[string]any) string {
	n := int(num(l["waiting"]))
	if n == 0 {
		return ""
	}
	out := fmt.Sprintf("  %d waiting", n)
	if next := str(l["next_waiter_session"]); next != "" {
		out += ", next " + next
	}
	return out
}

// lhLine renders a host lock: "HOST example-host gate", whether it is free,
// held or full with how many of its slots, the holders the server named (the
// rest counted), and the queue.
func lhLine(l map[string]any) string {
	slots := max(int(num(l["slots"])), 1)
	held := int(num(l["held_slots"]))
	var state string
	switch {
	case str(l["state"]) == string(core.RepoLockRequested):
		state = "waits for the owner's approval"
	case l["full"] == true:
		state = fmt.Sprintf("busy %d/%d", held, slots)
	case held > 0:
		state = fmt.Sprintf("held %d/%d", held, slots)
	default:
		state = fmt.Sprintf("free 0/%d", slots)
	}
	if who := lhHolderWords(l); who != "" {
		state += " by " + who
	}
	return fmt.Sprintf("%s  %s", lkTitle(l), state) + lkQueueWords(l)
}

// lhHolderWords names a host lock's holders the server named, and counts the
// rest: "cc/a, cc/b and 1 other"; "" when none holds it.
func lhHolderWords(l map[string]any) string {
	var names []string
	holds, _ := l["holds"].([]any)
	for _, h := range holds {
		if m, _ := h.(map[string]any); str(m["holder_session"]) != "" {
			names = append(names, str(m["holder_session"]))
		}
	}
	out := strings.Join(names, ", ")
	if hidden := int(num(l["holds_hidden"])); hidden > 0 {
		other := fmt.Sprintf("%d other", hidden)
		if out == "" {
			if hidden == 1 {
				return "1 session"
			}
			return fmt.Sprintf("%d sessions", hidden)
		}
		out += " and " + other
	}
	return out
}

// lkWhen renders a stored timestamp to the second, in UTC; "" for none.
func lkWhen(ts string) string {
	t, err := core.ParseTime(ts)
	if err != nil || t.IsZero() {
		return ts
	}
	return t.UTC().Format(time.RFC3339)
}

// --- lock list ---

type lockListOpts struct {
	here   *bool
	host   *bool
	cwd    *string
	asJSON *bool
}

func bindLockList(fs *flag.FlagSet) *lockListOpts {
	return &lockListOpts{
		here:   fs.Bool("here", false, "list only the locks of the repository the working directory (or --cwd) is in"),
		host:   fs.Bool("host", false, "list only this machine's host locks"),
		cwd:    fs.String("cwd", "", "the checkout `DIR` --here names (default: the working directory)"),
		asJSON: jsonFlag(fs, jsonUsage),
	}
}

func runLockList(ctx context.Context, e *env, o *lockListOpts, _ []string) error {
	args := map[string]any{}
	if *o.host && (*o.here || *o.cwd != "") {
		return errors.New("pass --host, or --here (or --cwd), not both")
	}
	if *o.host {
		args["kind"] = string(core.RepoLockKindHost)
	}
	if *o.here || *o.cwd != "" {
		checkout, err := lkCheckout(*o.cwd)
		if err != nil {
			return err
		}
		args = checkout
	}
	cli, _, err := e.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	out, text, err := lkCall(ctx, cli, "locks_list", args)
	if err != nil {
		return err
	}
	if *o.asJSON {
		return writeRaw(e.stdout, []byte(text))
	}
	locks, _ := out["locks"].([]any)
	if len(locks) == 0 {
		if *o.host {
			fmt.Fprintln(e.stdout, "(no host locks)")
			return nil
		}
		fmt.Fprintln(e.stdout, "(no repo locks)")
		return nil
	}
	for _, l := range locks {
		m, _ := l.(map[string]any)
		fmt.Fprintln(e.stdout, lkLine(m))
	}
	return nil
}

// --- lock declare ---

type lockDeclareOpts struct {
	name     *string
	hostLock *string
	slots    *int
	refs     *string
	projects *string
	session  *string
	cwd      *string
	asJSON   *bool
}

func bindLockDeclare(fs *flag.FlagSet) *lockDeclareOpts {
	return &lockDeclareOpts{
		name:     fs.String("name", "", "the lock's `NAME` on its repository (default: main)"),
		hostLock: hostLockFlag(fs),
		slots:    posIntFlag(fs, "slots", 0, "with --host-lock, the number `N` of sessions that may hold it at once (default 1)"),
		refs:     fs.String("refs", "", "comma-separated guarded `REFS`: full ref names or one-'*' patterns (default: refs/heads/<name>)"),
		projects: fs.String("projects", "", "comma-separated `SLUGS` whose restricted accounts may hold it (default: the checkout's project; the owner's declaration adds them to a lock that exists)"),
		session:  actorSessionFlag(fs),
		cwd:      fs.String("cwd", "", "the checkout `DIR` (default: the working directory)"),
		asJSON:   jsonFlag(fs, jsonUsage),
	}
}

func runLockDeclare(ctx context.Context, e *env, o *lockDeclareOpts, _ []string) error {
	var args map[string]any
	switch host := strings.TrimSpace(*o.hostLock); {
	case host != "":
		if strings.TrimSpace(*o.name) != "" || strings.TrimSpace(*o.refs) != "" || strings.TrimSpace(*o.cwd) != "" {
			return errors.New("a host lock is named by --host-lock alone: it guards no refs and belongs to no checkout (drop --name, --refs, --cwd)")
		}
		args = map[string]any{"kind": string(core.RepoLockKindHost), "name": host}
		if *o.slots > 0 {
			args["slots"] = *o.slots
		}
	case *o.slots > 0:
		return errors.New("--slots is a host lock's: pass --host-lock NAME with it")
	default:
		checkout, err := lkCheckout(*o.cwd)
		if err != nil {
			return err
		}
		args = checkout
		if v := strings.TrimSpace(*o.name); v != "" {
			args["name"] = v
		}
		if v := strings.TrimSpace(*o.refs); v != "" {
			args["refs"] = v
		}
	}
	for key, v := range map[string]string{"projects": *o.projects, "session": *o.session} {
		if strings.TrimSpace(v) != "" {
			args[key] = v
		}
	}
	cli, _, err := e.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	out, text, err := lkCall(ctx, cli, "locks_declare", args)
	if err != nil {
		return err
	}
	if *o.asJSON {
		return writeRaw(e.stdout, []byte(text))
	}
	l, _ := out["lock"].(map[string]any)
	what := strings.Join(strs(l["refs"]), ",")
	if str(l["kind"]) == string(core.RepoLockKindHost) {
		slots := max(int(num(l["slots"])), 1)
		what = fmt.Sprintf("%d %s", slots, map[bool]string{true: "slot", false: "slots"}[slots == 1])
	}
	switch {
	case str(l["state"]) == string(core.RepoLockRequested):
		fmt.Fprintf(e.stdout, "requested %s (%s): it waits for the owner's approval on the console's Locks page\n", lkTitle(l), what)
	case out["declared"] == true:
		fmt.Fprintf(e.stdout, "declared %s (%s)\n", lkTitle(l), what)
	default:
		fmt.Fprintf(e.stdout, "%s was already declared (%s)\n", lkTitle(l), what)
		if line := lkAddedProjectsLine(out, strings.TrimSpace(*o.projects) != ""); line != "" {
			fmt.Fprintln(e.stdout, line)
		}
	}
	return nil
}

// lkAddedProjectsLine is what a declaration of a lock that exists did to its
// projects: the ones it added, or, when it named some (named) and added none,
// why, in the server's own words (its note, less the "was already declared"
// the line before says); "" when it named none and added none.
func lkAddedProjectsLine(out map[string]any, named bool) string {
	if added := strs(out["added_projects"]); len(added) > 0 {
		return "added projects: " + strings.Join(added, ", ")
	}
	if !named {
		return ""
	}
	why := str(out["note"])
	if _, after, ok := strings.Cut(why, "already declared: "); ok {
		why = after
	}
	if why == "" {
		why = "the server added none"
	}
	return "added no project: " + why
}

// --- lock acquire ---

type lockAcquireOpts struct {
	name     *string
	hostLock *string
	id       *string
	lease    *int
	session  *string
	cwd      *string
	asJSON   *bool
	wait     *bool
	timeout  *time.Duration
}

func bindLockAcquire(fs *flag.FlagSet) *lockAcquireOpts {
	return &lockAcquireOpts{
		name:     fs.String("name", "", "the lock's `NAME` on this repository (default: main)"),
		hostLock: hostLockFlag(fs),
		id:       fs.String("id", "", "name the lock by its `ID` instead of the checkout"),
		// posIntFlag: 0 can only mean absent, so the server's default applies.
		lease:   posIntFlag(fs, "lease", 0, "lease `SECONDS` before the hold lapses (default: the server's 900)"),
		session: actorSessionFlag(fs),
		cwd:     fs.String("cwd", "", "the checkout `DIR` (default: the working directory)"),
		asJSON:  jsonFlag(fs, jsonUsage),
		wait: fs.Bool("wait", false, "when the lock is not yours now, join its queue and ask again every few seconds "+
			"until you hold it (for an agent's background mode)"),
		timeout: lqDurationFlag(fs, "timeout", "with --wait, give up after `D` (a duration: 90s, 10m), leave the queue "+
			"and exit 1 (default: no limit)"),
	}
}

// hostLockFlag registers --host-lock, which names a host lock on this machine.
func hostLockFlag(fs *flag.FlagSet) *string {
	return fs.String("host-lock", "", "a host lock on this machine, by its `NAME` (gate, say), instead of a repository's lock")
}

// lkTargetArgs names a lock for acquire and release: by id, by a host lock's
// name, or by the checkout and the name.
func lkTargetArgs(id, name, cwd, hostLock string) (map[string]any, error) {
	if h := strings.TrimSpace(hostLock); h != "" {
		if strings.TrimSpace(id) != "" || strings.TrimSpace(name) != "" || strings.TrimSpace(cwd) != "" {
			return nil, errors.New("pass --host-lock, or --id, or the checkout (--cwd) and --name: one of them")
		}
		return map[string]any{"kind": string(core.RepoLockKindHost), "name": h}, nil
	}
	if strings.TrimSpace(id) != "" {
		if strings.TrimSpace(name) != "" || strings.TrimSpace(cwd) != "" {
			return nil, errors.New("pass --id, or the checkout (--cwd) and --name, not both")
		}
		return map[string]any{"id": strings.TrimSpace(id)}, nil
	}
	args, err := lkCheckout(cwd)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) != "" {
		args["name"] = strings.TrimSpace(name)
	}
	return args, nil
}

func runLockAcquire(ctx context.Context, e *env, o *lockAcquireOpts, _ []string) error {
	if *o.timeout > 0 && !*o.wait {
		return errors.New("--timeout bounds a wait: pass --wait with it")
	}
	args, err := lkTargetArgs(*o.id, *o.name, *o.cwd, *o.hostLock)
	if err != nil {
		return err
	}
	if *o.lease > 0 {
		args["lease_seconds"] = *o.lease
	}
	if s := strings.TrimSpace(*o.session); s != "" {
		args["session"] = s
	}
	cli, _, err := e.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	// Inside `seam lock run` holding this very lock, the hold is the run's:
	// taking it again would only refresh it, and the run keeps it fresh.
	if held, ok, err := lrEnclosing(ctx, e, cli, args); err != nil {
		return err
	} else if ok {
		fmt.Fprintf(e.stdout, "%s is held by the enclosing seam lock run (pid %d): nothing to acquire\n", held.title, held.pid)
		return nil
	}
	var out map[string]any
	if *o.wait {
		if out, err = lqWait(ctx, e, cli, args, *o.timeout, *o.asJSON); err != nil {
			return err
		}
	} else {
		var text string
		if out, text, err = lkCall(ctx, cli, "locks_acquire", args); err != nil {
			return err
		}
		if *o.asJSON {
			err = writeRaw(e.stdout, []byte(text))
		} else {
			fmt.Fprintln(e.stdout, lkAcquiredLine(out))
		}
	}
	lkWarnUnhonored(ctx, e, cli, args, out, lkReleaseCommand(*o.cwd, *o.name))
	return err
}

// lkAcquiredLine is the line an acquire that holds the lock prints.
func lkAcquiredLine(out map[string]any) string {
	l, _ := out["lock"].(map[string]any)
	verb := "acquired"
	if out["heartbeat"] == true {
		verb = "refreshed"
	}
	until := str(l["until"])
	if str(l["kind"]) == string(core.RepoLockKindHost) {
		until = lhOwnUntil(l)
	}
	line := fmt.Sprintf("%s %s until %s", verb, lkTitle(l), lkWhen(until))
	if out["reclaimed"] == true {
		line += " (taken over from a lapsed hold)"
	}
	return line
}

// lhOwnUntil is when the caller's own hold of a host lock lapses: the hold
// the server marked as the caller's, else the latest the caller may see.
func lhOwnUntil(l map[string]any) string {
	holds, _ := l["holds"].([]any)
	latest := ""
	for _, h := range holds {
		m, _ := h.(map[string]any)
		if m["yours"] == true {
			return str(m["until"])
		}
		if u := str(m["until"]); u > latest {
			latest = u
		}
	}
	return latest
}

// --- lock release ---

type lockReleaseOpts struct {
	name     *string
	hostLock *string
	id       *string
	force    *bool
	session  *string
	cwd      *string
	asJSON   *bool
}

func bindLockRelease(fs *flag.FlagSet) *lockReleaseOpts {
	return &lockReleaseOpts{
		name:     fs.String("name", "", "the lock's `NAME` on this repository (default: main)"),
		hostLock: hostLockFlag(fs),
		id:       fs.String("id", "", "name the lock by its `ID` instead of the checkout"),
		force: fs.Bool("force", false,
			"owner override: release the lock whoever holds it (through the console's owner route, which agents cannot reach on the peer_auth socket)"),
		session: actorSessionFlag(fs),
		cwd:     fs.String("cwd", "", "the checkout `DIR` (default: the working directory)"),
		asJSON:  jsonFlag(fs, jsonUsage),
	}
}

func runLockRelease(ctx context.Context, e *env, o *lockReleaseOpts, _ []string) error {
	args, err := lkTargetArgs(*o.id, *o.name, *o.cwd, *o.hostLock)
	if err != nil {
		return err
	}
	cli, _, err := e.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	if *o.force {
		return lkForceRelease(ctx, e, cli, args, *o.asJSON)
	}
	// Inside `seam lock run` holding this very lock, the hold is the run's,
	// which releases it when its command ends.
	if held, ok, err := lrEnclosing(ctx, e, cli, args); err != nil {
		return err
	} else if ok {
		fmt.Fprintf(e.stdout, "%s is held by the enclosing seam lock run (pid %d), which releases it when its command ends: left as it is\n",
			held.title, held.pid)
		return nil
	}
	if s := strings.TrimSpace(*o.session); s != "" {
		args["session"] = s
	}
	out, text, err := lkCall(ctx, cli, "locks_release", args)
	if err != nil {
		return err
	}
	if *o.asJSON {
		return writeRaw(e.stdout, []byte(text))
	}
	l, _ := out["lock"].(map[string]any)
	if out["left_queue"] == true {
		fmt.Fprintf(e.stdout, "left the queue of %s\n", lkTitle(l))
		return nil
	}
	fmt.Fprintf(e.stdout, "released %s\n", lkTitle(l))
	return nil
}

// lkForceRelease is --force: the console's owner route, by the lock's id (read
// with locks_list when the checkout names it).
func lkForceRelease(ctx context.Context, e *env, cli *mcpclient.Client, args map[string]any, asJSON bool) error {
	id := str(args["id"])
	if id == "" {
		name := str(args["name"])
		if name == "" {
			name = core.DefaultRepoLockName
		}
		delete(args, "name")
		out, _, err := lkCall(ctx, cli, "locks_list", args)
		if err != nil {
			return err
		}
		locks, _ := out["locks"].([]any)
		for _, l := range locks {
			if m, _ := l.(map[string]any); str(m["name"]) == name {
				id = str(m["id"])
				break
			}
		}
		if id == "" {
			if str(args["kind"]) == string(core.RepoLockKindHost) {
				return fmt.Errorf("no host lock named %s is declared for this machine", name)
			}
			return fmt.Errorf("no lock named %s is declared for this repository", name)
		}
	}
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	path := "/console/locks/" + id + "/release?format=json"
	if asJSON {
		body, err := consolePOSTRaw(cfg, path)
		if err != nil {
			return err
		}
		return writeRaw(e.stdout, body)
	}
	var out struct {
		Lock struct {
			Label string `json:"label"`
			Title string `json:"title"`
		} `json:"lock"`
		PriorSession string `json:"prior_holder_session"`
		PriorHolder  string `json:"prior_holder"`
		PriorHolders int    `json:"prior_holders"`
	}
	if err := consolePOST(cfg, path, &out); err != nil {
		return err
	}
	prior := out.PriorSession
	if prior == "" {
		prior = out.PriorHolder
	}
	title := out.Lock.Title
	if title == "" {
		title = "LOCK " + out.Lock.Label
	}
	if out.PriorHolders > 1 {
		fmt.Fprintf(e.stdout, "force-released %s (it was held by %d sessions)\n", title, out.PriorHolders)
		return nil
	}
	fmt.Fprintf(e.stdout, "force-released %s (it was held by %s)\n", title, orDash(prior))
	return nil
}
