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
// the owner has not approved, the wait's timeout, a daemon that is not there --
// exits lrExitLock (75, EX_TEMPFAIL) with a `seam lock run:` line on stderr,
// and the command never runs: a wrapper tells "the lock failed" from "the
// command failed" by it. A signal that ends the wait exits 128+N.
//
// Faults (daemon_fault.go): a daemon that restarts or is too loaded to answer
// has refused nothing. The run asks again, longer apart each time, until the
// timeout, and says so once; its place in the queue is kept while the daemon
// is back within core.RepoLockWaitLease. Only a daemon that cannot be dialed at
// all from the run's start ends it sooner, after lrDialBudget: none is running.
//
// Runs of one session: the run mints an id and sends it with every acquire and
// release (lockRunMetaKey), so the daemon keeps its hold and its place apart
// from the session's other runs'. Two runs started side by side take the lock
// one after the other, and neither's end frees it under the other. The id is
// also the run's proof of itself: a run whose agent's shell has ended is no
// longer in the agent's process tree, and where the daemon binds a session to
// its tree (a family-shaped restricted account) it takes that run's release by
// the id alone, and nothing else from it. So the id is never printed, exported
// or put on a command line.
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
	"maps"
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

// lrDialBudget is how long a run dials a daemon it has not reached yet before it
// fails: a restart's length with room to spare (twDialBudget). A daemon it has
// reached once is asked until the timeout. A variable for the tests.
var lrDialBudget = twDialBudget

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

// lrWait is a run's wait for its lock: everything it asks the daemon before the
// command starts, and what may end the wait meanwhile.
type lrWait struct {
	e        *env
	sigs     <-chan os.Signal
	timeout  time.Duration
	deadline <-chan time.Time // nil: no limit
	started  time.Time
	// reached is set once the daemon has answered anything at all.
	reached bool
	down    outage
	// title names the lock for a line, as far as the wait knows it; position is
	// the run's place in the queue, 0 for none.
	title    string
	position int
}

// lrStop is what ended a run's wait from outside: a signal, the timeout, or the
// caller's context.
type lrStop struct {
	sig os.Signal
	err error // the context's; nil for a signal and the timeout
}

func (s *lrStop) Error() string { return "the wait was ended" }

// lrUntil waits for ch, or for what ends the wait first, which it returns.
func lrUntil[T any](ctx context.Context, w *lrWait, ch <-chan T) (T, *lrStop) {
	var none T
	select {
	case v := <-ch:
		return v, nil
	case <-w.deadline:
		return none, &lrStop{}
	case sig := <-w.sigs:
		return none, &lrStop{sig: sig}
	case <-ctx.Done():
		return none, &lrStop{err: ctx.Err()}
	}
}

// ask makes call until the daemon answers it, and returns that answer's error.
// A fault is asked again after the outage's pause; what ends the wait ends the
// call, and is an *lrStop. call may be made more than once, so it is one that
// may be: a read, an acquire (which keeps what the last one took), or a session
// that idles out unused.
func (w *lrWait) ask(ctx context.Context, call func(context.Context) error) error {
	for {
		askCtx, cancel := context.WithTimeout(ctx, lqAskTimeout)
		answer := make(chan error, 1)
		go func() { answer <- call(askCtx) }()
		err, stop := lrUntil(ctx, w, answer)
		cancel()
		if stop != nil {
			<-answer //nolint:errcheck // canceled above: waited for so the connection is the caller's again
			return stop
		}
		if !isDialError(err) {
			w.reached = true
		}
		if !isFault(err) {
			w.down.answered()
			return err
		}
		if !w.reached && time.Since(w.started) >= lrDialBudget {
			return err
		}
		pause := time.NewTimer(w.down.failed(err))
		_, stop = lrUntil(ctx, w, pause.C)
		pause.Stop()
		if stop != nil {
			return stop
		}
	}
}

// fail ends the run with err, which ended its wait: a signal exits 128+N, and
// anything else is a lock failure. The command never ran.
func (w *lrWait) fail(err error) error {
	place := "; the command did not run"
	if w.position > 0 {
		place = ": left the queue; the command did not run"
	}
	var stop *lrStop
	switch {
	case !errors.As(err, &stop):
		return lrFail(w.e, "%v", err)
	case stop.sig != nil:
		msg := fmt.Sprintf("seam lock run: %v while waiting for %s%s", stop.sig, w.title, place)
		fmt.Fprintln(w.e.stderr, msg)
		return &lrExit{code: 128 + lrSignalNumber(stop.sig), msg: msg}
	case stop.err != nil:
		return lrFail(w.e, "the wait for %s ended: %v", w.title, stop.err)
	}
	number := ""
	if w.position > 0 {
		number = fmt.Sprintf(" (number %d in its queue)", w.position)
	}
	return lrFail(w.e, "timed out after %s waiting for %s%s%s%s", w.timeout, w.title, number, place, w.down.words())
}

// lrDial dials the daemon, marking a fault as one.
func lrDial(ctx context.Context, e *env) (*mcpclient.Client, error) {
	ctx, status := withCallStatus(ctx)
	cli, _, err := e.dial(ctx)
	return cli, markFault(err, status.Load())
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

	w := &lrWait{e: e, sigs: sigs, timeout: *o.timeout, started: time.Now(), title: "the lock",
		down: outage{e: e, name: "seam lock run"}}
	if w.timeout > 0 {
		t := time.NewTimer(w.timeout)
		defer t.Stop()
		w.deadline = t.C
	}
	var cli *mcpclient.Client
	if err := w.ask(ctx, func(ctx context.Context) (err error) {
		cli, err = lrDial(ctx, e)
		return err
	}); err != nil {
		return w.fail(err)
	}
	defer func() { _ = cli.Close() }()
	var (
		id, title string
		bound     bool
	)
	if err := w.ask(ctx, func(ctx context.Context) (err error) {
		id, title, bound, err = lrResolve(ctx, cli, target)
		return err
	}); err != nil {
		return w.fail(err)
	}
	w.title = title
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
		if err := w.ask(ctx, func(ctx context.Context) (err error) {
			own, err = lrStartSession(ctx, cli)
			return err
		}); err != nil {
			var stop *lrStop
			if !errors.As(err, &stop) {
				err = fmt.Errorf("no session to hold %s as, and starting one failed: %w", title, err)
			}
			return w.fail(err)
		}
		target["session_id"] = own
	}
	ask := map[string]any{"lease_seconds": lease}
	for k, v := range target {
		ask[k] = v
	}
	run, err := core.NewID()
	if err != nil {
		return lrFail(e, "%v", err)
	}
	if err := w.acquire(ctx, cli, ask, target, run); err != nil {
		return w.fail(err)
	}
	token := fmt.Sprintf("%s:%d:%s", id, os.Getpid(), own)
	if prior := e.getenvOr(lrHeldEnv); prior != "" {
		token = prior + "," + token
	}
	childEnv := append(os.Environ(), lrHeldEnv+"="+token)

	beat := lrHeartbeat(ctx, e, cli, ask, run, title, time.Duration(lease)*time.Second)
	runErr := lrChild(e, command, childEnv, sigs, beat)

	// A release the daemon did not answer is made again: until the lease
	// lapses, the lock it leaves held keeps every waiter out.
	relCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lrReleaseTimeout)
	defer cancel()
	if err := untilAnswered(relCtx, func(ctx context.Context) error {
		_, _, err := lkCallRun(ctx, cli, "locks_release", target, run)
		return err
	}); err != nil {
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
	callCtx, status := withCallStatus(ctx)
	out, err := callTool(callCtx, cli, "session_start", args)
	if err != nil {
		return "", markFault(err, status.Load())
	}
	id := str(out["session_id"])
	if id == "" {
		return "", errors.New("session_start answered no session id")
	}
	return id, nil
}

// acquire takes the lock for run, waiting in its queue: it asks again every
// lqRetryEvery and prints the waiting line when its place changes. target names
// the lock and the session; ask adds the lease.
//
// A wait that ends unheld releases what its asks may have left: its place, or a
// hold whose answer never came. Both are run's own, so nothing else of the
// session's is touched.
func (w *lrWait) acquire(ctx context.Context, cli *mcpclient.Client, ask, target map[string]any, run string) error {
	waiting := maps.Clone(ask)
	waiting["wait"] = true
	for said := false; ; said = true {
		var out map[string]any
		err := w.ask(ctx, func(ctx context.Context) (err error) {
			out, _, err = lkCallRun(ctx, cli, "locks_acquire", waiting, run)
			return err
		})
		if err == nil && out["queued"] != true {
			return nil
		}
		if err == nil {
			l, _ := out["lock"].(map[string]any)
			if p := int(num(out["position"])); p != w.position || !said {
				w.position = p
				fmt.Fprintln(w.e.stderr, lrWaitingLine(l, w.title, p))
			}
			next := time.NewTimer(lqRetryEvery)
			_, stop := lrUntil(ctx, w, next.C)
			next.Stop()
			if stop == nil {
				continue
			}
			err = stop
		}
		w.leave(ctx, cli, target, run)
		return err
	}
}

// leave releases run's place, or the hold an unanswered ask took. It runs on a
// context of its own, since the wait's may be the one that ended. A failure is
// said, never fatal: both lapse by themselves. Holding neither, the daemon
// refuses it, which is news only to a run that had a place.
func (w *lrWait) leave(ctx context.Context, cli *mcpclient.Client, target map[string]any, run string) {
	leaveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lqLeaveTimeout)
	defer cancel()
	_, _, err := lkCallRun(leaveCtx, cli, "locks_release", target, run)
	if err != nil && (w.position > 0 || isFault(err)) {
		fmt.Fprintf(w.e.stderr, "seam lock run: could not leave the queue (the place lapses by itself): %v\n", err)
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
	return fmt.Sprintf("seam lock run: waiting for %s: %s, %d waiting (%s)", title, busy, int(num(l["waiting"])), lqPlaceWords(position))
}

// lrHeartbeat refreshes the hold every quarter of its lease until the returned
// stop is called, saying on stderr when a refresh fails and when one works
// again. The command keeps running either way: a refresh that fails for long
// enough lets the lease lapse, which is the lock's own rule.
func lrHeartbeat(ctx context.Context, e *env, cli *mcpclient.Client, ask map[string]any, run, title string, lease time.Duration) func() {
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
			_, _, err := lkCallRun(beatCtx, cli, "locks_acquire", ask, run)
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
