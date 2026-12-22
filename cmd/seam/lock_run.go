package main

// seam lock run -- hold a lock around a command: wait for it (in its queue),
// refresh the lease while the command runs, and release it when the command
// ends, exiting with the command's own status. It is how a job that must not
// run beside its kind takes its lock: a full test gate under a host lock
// (`seam lock run --host-lock gate -- make check`), or a lander's whole batch
// under a repository's lock (`seam lock run --name land -- ./land.sh`).
//
// Exit codes: the command's own status, or 128+N when signal N ended it. A
// failure of the lock itself -- no such lock, the feature off, a declaration
// the owner has not approved, the wait's timeout, a daemon that does not
// answer -- exits lrExitLock (75, EX_TEMPFAIL) with one `seam lock run:` line
// on stderr, and the command never runs: a wrapper tells "the lock failed"
// from "the command failed" by it. A signal that ends the wait exits 128+N.
//
// Nesting: a run exports SEAMLESS_LOCK_HELD (lrHeldEnv), one entry per lock
// held by the runs around the command, "<lock id>:<pid of the run>:<session
// ULID>". A run, an acquire or a release inside the command that names a lock
// an enclosing run holds -- and whose pid is an ancestor of the process, so a
// stale variable never counts -- passes through: the run runs its command
// without taking a second slot (which, at one slot, would wait for itself
// forever), an acquire says it is held, and a release leaves the hold to the
// run. The session is set only when the run started a session of its own (a
// run from a terminal, which no agent session binds): it names the session
// that holds the lock, which no agent's own session is.
//
// Signals: the command runs in a process group of its own, and SIGINT, SIGTERM
// and SIGHUP are forwarded to that group; the run releases the lock once the
// command ends. A run killed outright stops refreshing the lease, so its hold
// lapses within the lease (lrDefaultLease, two minutes unless --lease says).

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"

	"github.com/arctop/seamless/internal/core"
)

var lockRunCmd = spec("lock run", groupLocks,
	"hold a lock around a command: wait for it, keep it while the command runs, release it after (exit 75: the lock failed)",
	atLeast(1, "command").withHint("put the command after --: seam lock run --host-lock gate -- make check"),
	bindLockRun, runLockRun)

const (
	// lrExitLock is a run whose lock failed, so its command never ran:
	// EX_TEMPFAIL, a temporary failure the caller may retry.
	lrExitLock = 75
	// lrHeldEnv names the locks the runs around a process hold.
	lrHeldEnv = "SEAMLESS_LOCK_HELD"
	// lrDefaultLease is a run's lease unless --lease says: short, so a run
	// killed outright frees the lock soon, and refreshed every quarter of it.
	lrDefaultLease = 120
	// lrReleaseTimeout bounds the release after the command ends, so a daemon
	// that stopped answering cannot hold the run open (the lease lapses anyway).
	lrReleaseTimeout = 10 * time.Second
	// lrMaxAncestry bounds the walk up the process tree that checks a token's
	// run is an ancestor.
	lrMaxAncestry = 64
)

type lockRunOpts struct {
	name     *string
	hostLock *string
	id       *string
	lease    *int
	session  *string
	cwd      *string
	timeout  *time.Duration
}

func bindLockRun(fs *flag.FlagSet) *lockRunOpts {
	return &lockRunOpts{
		name:     fs.String("name", "", "the lock's `NAME` on this repository (default: main)"),
		hostLock: hostLockFlag(fs),
		id:       fs.String("id", "", "name the lock by its `ID` instead of the checkout"),
		lease: posIntFlag(fs, "lease", 0, fmt.Sprintf("lease `SECONDS` of the hold, refreshed every quarter of it while the "+
			"command runs (default %d)", lrDefaultLease)),
		session: actorSessionFlag(fs),
		cwd:     fs.String("cwd", "", "the checkout `DIR` (default: the working directory)"),
		timeout: lqDurationFlag(fs, "timeout", "give up waiting for the lock after `D` (a duration: 90s, 10m) and exit 75 "+
			"without running the command (default: no limit)"),
	}
}

// lrExit is a run's exit status, printed nowhere by dispatch: the run says what
// it has to say itself (a lock failure's line; nothing for the command's own
// status, which the command reported).
type lrExit struct {
	code int
	msg  string
}

func (x *lrExit) Error() string     { return x.msg }
func (x *lrExit) seamExitCode() int { return x.code }
func (x *lrExit) seamQuiet()        {}

// lrFail is a lock failure: its line on stderr, exit lrExitLock.
func lrFail(e *env, format string, args ...any) error {
	msg := "seam lock run: " + fmt.Sprintf(format, args...)
	fmt.Fprintln(e.stderr, msg)
	return &lrExit{code: lrExitLock, msg: msg}
}

// lrHeld is one lock an enclosing run holds (an lrHeldEnv entry).
type lrHeld struct {
	id      string
	pid     int
	session string
	title   string
}

// lrTokens parses lrHeldEnv. A malformed entry is skipped: it names no hold.
func lrTokens(e *env) []lrHeld {
	raw := ""
	if e.getenv != nil {
		raw = e.getenv(lrHeldEnv)
	}
	var out []lrHeld
	for entry := range strings.SplitSeq(raw, ",") {
		parts := strings.Split(strings.TrimSpace(entry), ":")
		if len(parts) != 3 || parts[0] == "" {
			continue
		}
		pid, err := strconv.Atoi(parts[1])
		if err != nil || pid <= 0 {
			continue
		}
		out = append(out, lrHeld{id: parts[0], pid: pid, session: parts[2]})
	}
	return out
}

// lrIsAncestor reports whether pid is an ancestor of this process. Where this
// OS has no process table reader (lcProcLookup), the token alone is trusted:
// its run set it for its own descendants.
func lrIsAncestor(pid int) bool {
	if _, _, err := lcProcLookup(os.Getpid()); err != nil {
		return true
	}
	cur := os.Getppid()
	for range lrMaxAncestry {
		if cur <= 1 {
			return false
		}
		if cur == pid {
			return true
		}
		ppid, _, err := lcProcLookup(cur)
		if err != nil {
			return false
		}
		cur = ppid
	}
	return false
}

// lrListArgs are the arguments of locks_list that name the lock target names:
// its kind and machine, or its checkout.
func lrListArgs(target map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range []string{"kind", "host", "cwd", "repo_root", "main_worktree_root", "repo_origin"} {
		if v, ok := target[k]; ok {
			out[k] = v
		}
	}
	return out
}

// errLrNotDeclared is a target no declared lock answers to.
var errLrNotDeclared = errors.New("no such lock is declared")

// lrResolve finds the lock target names (by id, by a host lock's name, or by
// the checkout and the name) and reports its id and title, and whether this
// connection is bound to a session (locks_list's caller_bound).
func lrResolve(ctx context.Context, cli *mcpclient.Client, target map[string]any) (id, title string, bound bool, err error) {
	out, _, err := lkCall(ctx, cli, "locks_list", lrListArgs(target))
	if err != nil {
		return "", "", false, err
	}
	bound = out["caller_bound"] == true
	wantID, name := str(target["id"]), str(target["name"])
	if wantID == "" && name == "" {
		name = core.DefaultRepoLockName
	}
	locks, _ := out["locks"].([]any)
	for _, item := range locks {
		l, _ := item.(map[string]any)
		if (wantID != "" && str(l["id"]) == wantID) || (wantID == "" && str(l["name"]) == name) {
			return str(l["id"]), lkTitle(l), bound, nil
		}
	}
	switch {
	case wantID != "":
		return "", "", bound, fmt.Errorf("%w: no lock with id %s", errLrNotDeclared, wantID)
	case str(target["kind"]) == string(core.RepoLockKindHost):
		return "", "", bound, fmt.Errorf("%w: no host lock named %s on this machine (declare it with seam lock declare --host-lock %s)",
			errLrNotDeclared, name, name)
	}
	return "", "", bound, fmt.Errorf("%w: no lock named %s for this repository (declare it with seam lock declare --name %s)",
		errLrNotDeclared, name, name)
}

// lrEnclosing reports the enclosing run's hold of the lock target names, when
// a run around this process holds it. With no lrHeldEnv it asks the daemon
// nothing.
func lrEnclosing(ctx context.Context, e *env, cli *mcpclient.Client, target map[string]any) (lrHeld, bool, error) {
	tokens := lrTokens(e)
	if len(tokens) == 0 {
		return lrHeld{}, false, nil
	}
	id, title, _, err := lrResolve(ctx, cli, target)
	if errors.Is(err, errLrNotDeclared) {
		return lrHeld{}, false, nil // no enclosing run holds a lock that is not there: the call's own answer says so
	}
	if err != nil {
		return lrHeld{}, false, err
	}
	for _, t := range tokens {
		if t.id == id && lrIsAncestor(t.pid) {
			t.title = title
			return t, true, nil
		}
	}
	return lrHeld{}, false, nil
}

func runLockRun(ctx context.Context, e *env, o *lockRunOpts, command []string) error {
	target, err := lkTargetArgs(*o.id, *o.name, *o.cwd, *o.hostLock)
	if err != nil {
		return lrFail(e, "%v", err)
	}
	if s := strings.TrimSpace(*o.session); s != "" {
		target["session"] = s
	}
	lease := *o.lease
	if lease == 0 {
		lease = lrDefaultLease
	}
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, lrSignals...)
	defer signal.Stop(sigs)

	cli, _, err := e.dial(ctx)
	if err != nil {
		return lrFail(e, "%v", err)
	}
	defer func() { _ = cli.Close() }()
	id, title, bound, err := lrResolve(ctx, cli, target)
	if err != nil {
		return lrFail(e, "%v", err)
	}
	for _, t := range lrTokens(e) {
		if t.id == id && lrIsAncestor(t.pid) {
			fmt.Fprintf(e.stderr, "seam lock run: %s is held by the enclosing seam lock run (pid %d): running without taking it again\n",
				title, t.pid)
			return lrChild(e, command, os.Environ(), sigs, nil)
		}
	}
	if !bound && str(target["session"]) == "" {
		ctx, bound = lrAsAgent(ctx, cli, lrListArgs(target))
	}
	// A run needs a session to hold the lock as. An agent's is bound to this
	// connection by its process; a terminal has none, so the run starts one of
	// its own, which idles out after.
	own := ""
	if !bound && str(target["session"]) == "" {
		if own, err = lrStartSession(ctx, cli); err != nil {
			return lrFail(e, "no session to hold %s as, and starting one failed: %v", title, err)
		}
		target["session_id"] = own
	}
	ask := map[string]any{"lease_seconds": lease}
	for k, v := range target {
		ask[k] = v
	}
	if err := lrAcquire(ctx, e, cli, ask, title, *o.timeout, sigs); err != nil {
		return err
	}
	token := fmt.Sprintf("%s:%d:%s", id, os.Getpid(), own)
	if prior := e.getenvOr(lrHeldEnv); prior != "" {
		token = prior + "," + token
	}
	childEnv := append(os.Environ(), lrHeldEnv+"="+token)

	beat := lrHeartbeat(ctx, e, cli, ask, title, time.Duration(lease)*time.Second)
	runErr := lrChild(e, command, childEnv, sigs, beat)

	release := map[string]any{}
	for k, v := range target {
		release[k] = v
	}
	relCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lrReleaseTimeout)
	defer cancel()
	if _, _, err := lkCall(relCtx, cli, "locks_release", release); err != nil {
		fmt.Fprintf(e.stderr, "seam lock run: could not release %s (its lease lapses by itself): %v\n", title, err)
	}
	return runErr
}

// getenvOr reads the environment through e.getenv, "" when it has none.
func (e *env) getenvOr(key string) string {
	if e.getenv == nil {
		return ""
	}
	return e.getenv(key)
}

// lrAsAgent looks further up for the agent of a run whose connection is bound
// to no session. The connection names the nearest process above seam that is
// not a shell, which is the agent only when it ran seam itself: under `make
// test`, whose recipe takes the host's gate lock, it is make, which no session
// is stamped with. So the run asks again as each process further up, as `seam
// lock check` does (lcList), and holds the lock as the first the daemon binds:
// the context returned names that process on every call made with it. A chain
// that binds nowhere (a terminal) returns ctx and false. So does a call that
// fails: the run's next call meets the same failure and reports it.
func lrAsAgent(ctx context.Context, cli *mcpclient.Client, args map[string]any) (context.Context, bool) {
	for _, proc := range lcAgentChain() {
		asProc := withAgentProcess(ctx, proc)
		out, _, err := lkCall(asProc, cli, "locks_list", args)
		if err != nil {
			return ctx, false
		}
		if out["caller_bound"] == true {
			return asProc, true
		}
	}
	return ctx, false
}

// lrStartSession starts a session for a run that no agent session binds, on
// this connection, and returns its id. It names the working directory, as seam
// prime does, so the session lands in the project the directory maps to.
func lrStartSession(ctx context.Context, cli *mcpclient.Client) (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	args := map[string]any{"cwd": cwd}
	for k, v := range identityParams("session-start", primeIdentityPayload(cwd)) {
		if name, ok := primeArgNames[k]; ok {
			args[name] = v
		}
	}
	out, err := callTool(ctx, cli, "session_start", args)
	if err != nil {
		return "", err
	}
	id := str(out["session_id"])
	if id == "" {
		return "", errors.New("session_start answered no session id")
	}
	return id, nil
}

// lrAcquire takes the lock, waiting in its queue: it asks again every
// lqRetryEvery, prints the waiting line when its place changes, and gives up
// its place when the timeout or a signal ends the wait.
func lrAcquire(ctx context.Context, e *env, cli *mcpclient.Client, ask map[string]any, title string, timeout time.Duration,
	sigs <-chan os.Signal) error {
	var deadline <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		deadline = t.C
	}
	ask["wait"] = true
	defer delete(ask, "wait")
	position := 0
	leave := func() {
		release := map[string]any{}
		for k, v := range ask {
			if k != "lease_seconds" && k != "wait" {
				release[k] = v
			}
		}
		lqLeave(ctx, e, cli, release, position)
	}
	for {
		out, _, err := lkCall(ctx, cli, "locks_acquire", ask)
		if err != nil {
			leave()
			return lrFail(e, "%v", err)
		}
		if out["queued"] != true {
			return nil
		}
		l, _ := out["lock"].(map[string]any)
		if p := int(num(out["position"])); p != position {
			position = p
			fmt.Fprintln(e.stderr, lrWaitingLine(l, title, position))
		}
		next := time.NewTimer(lqRetryEvery)
		select {
		case <-next.C:
		case <-deadline:
			next.Stop()
			leave()
			return lrFail(e, "timed out after %s waiting for %s (number %d in its queue): left the queue; the command did not run",
				timeout, title, position)
		case sig := <-sigs:
			next.Stop()
			leave()
			msg := fmt.Sprintf("seam lock run: %v while waiting for %s: left the queue; the command did not run", sig, title)
			fmt.Fprintln(e.stderr, msg)
			return &lrExit{code: 128 + lrSignalNumber(sig), msg: msg}
		case <-ctx.Done():
			next.Stop()
			leave()
			return lrFail(e, "the wait for %s ended: %v", title, ctx.Err())
		}
	}
}

// lrWaitingLine is the line a waiting run prints when its place changes:
// "seam lock run: waiting for HOST example-host gate: busy, 1 of 1 slots held,
// 2 waiting (number 2)".
func lrWaitingLine(l map[string]any, title string, position int) string {
	busy := "held"
	if str(l["kind"]) == string(core.RepoLockKindHost) {
		slots := max(int(num(l["slots"])), 1)
		busy = fmt.Sprintf("busy, %d of %d slots held", int(num(l["held_slots"])), slots)
	} else if who := str(l["holder_session"]); who != "" && l["held"] == true {
		busy = "held by " + who
	} else if l["held"] != true {
		busy = "free, its queue first"
	}
	return fmt.Sprintf("seam lock run: waiting for %s: %s, %d waiting (number %d)", title, busy, int(num(l["waiting"])), position)
}

// lrHeartbeat refreshes the hold every quarter of its lease until the returned
// stop is called, saying on stderr when a refresh fails and when one works
// again. The command keeps running either way: a refresh that fails for long
// enough lets the lease lapse, which is the lock's own rule.
func lrHeartbeat(ctx context.Context, e *env, cli *mcpclient.Client, ask map[string]any, title string, lease time.Duration) func() {
	every := max(lease/4, time.Second)
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		t := time.NewTicker(every)
		defer t.Stop()
		failing := false
		for {
			select {
			case <-done:
				return
			case <-t.C:
			}
			beatCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), every)
			_, _, err := lkCall(beatCtx, cli, "locks_acquire", ask)
			cancel()
			switch {
			case err != nil && !failing:
				failing = true
				fmt.Fprintf(e.stderr, "seam lock run: could not refresh the hold on %s (the command keeps running): %v\n", title, err)
			case err == nil && failing:
				failing = false
				fmt.Fprintf(e.stderr, "seam lock run: the hold on %s is fresh again\n", title)
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() { close(done) })
		wg.Wait()
	}
}

// lrChild runs the command with env, forwarding the signals sigs carries to its
// process group, and returns its status as an lrExit (nil for 0). stopBeat,
// when set, stops the heartbeat once the command has ended.
func lrChild(e *env, command, env []string, sigs <-chan os.Signal, stopBeat func()) error {
	if stopBeat != nil {
		defer stopBeat()
	}
	c := exec.Command(command[0], command[1:]...)
	c.Stdin, c.Stdout, c.Stderr, c.Env = e.stdin, e.stdout, e.stderr, env
	lrOwnGroup(c)
	if err := c.Start(); err != nil {
		code := 126
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			code = 127
		}
		msg := fmt.Sprintf("seam lock run: cannot run %s: %v", command[0], err)
		fmt.Fprintln(e.stderr, msg)
		return &lrExit{code: code, msg: msg}
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	for {
		select {
		case sig := <-sigs:
			lrForward(c, sig)
		case err := <-done:
			code := lrStatus(c, err)
			if code == 0 {
				return nil
			}
			return &lrExit{code: code, msg: fmt.Sprintf("%s exited %d", command[0], code)}
		}
	}
}
