package main

// seam lock submit|take|settle|withdraw|wait-entry|queue -- a repo lock's
// landing queue (the locks_land MCP tool). An agent whose change is gated
// submits it -- the ref holding it, its tip and the base it was gated on -- and
// waits for it with `seam lock wait-entry`; a lander holding the lock takes a
// batch, stacks and gates it once, lands it, and settles each entry. Seamless
// runs nothing and pushes nothing: the lander does.
//
// wait-entry's exit codes: 0 the entry landed, 1 it was ejected, 124 the wait's
// --timeout ran out, 75 (lrExitLock) the queue itself failed -- no such entry,
// the feature off, a daemon that does not answer -- each with one line.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/gitread"
)

var (
	lockSubmitCmd = spec("lock submit", groupLocks, "submit a gated change to this repository's landing queue (its ref, tip and base)",
		noArgs(), bindLockSubmit, runLockSubmit)
	lockTakeCmd = spec("lock take", groupLocks, "take a batch of the landing queue of a lock you hold, in queue order",
		noArgs(), bindLockTake, runLockTake)
	lockSettleCmd = spec("lock settle", groupLocks, "settle entries of your batch: --landed SHA, --ejected REASON or --requeue",
		atLeast(1, "entry"), bindLockSettle, runLockSettle)
	lockWithdrawCmd = spec("lock withdraw", groupLocks, "withdraw your queued entry from its landing queue",
		exactly(1, "entry"), bindLockWithdraw, runLockWithdraw)
	lockWaitEntryCmd = spec("lock wait-entry", groupLocks, "wait until an entry lands (exit 0) or is ejected (exit 1)",
		exactly(1, "entry"), bindLockWaitEntry, runLockWaitEntry)
	lockQueueCmd = spec("lock queue", groupLocks, "show a lock's landing queue: the batch, the queued entries, the latest settled",
		noArgs(), bindLockQueue, runLockQueue)
)

// llExitEjected is wait-entry's exit for an entry that was ejected.
const llExitEjected = 1

// llCall dials, then calls locks_land once with args.
func llCall(ctx context.Context, e *env, args map[string]any) (map[string]any, string, error) {
	cli, _, err := e.dial(ctx)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = cli.Close() }()
	return llCallWith(ctx, e, cli, args)
}

// llCallWith calls locks_land once on cli. A take or a settle inside a `seam
// lock run` that started a session of its own (a run from a terminal) acts as
// that session, the lock's holder, unless --session names another.
func llCallWith(ctx context.Context, e *env, cli *mcpclient.Client, args map[string]any) (map[string]any, string, error) {
	if a := str(args["action"]); (a == "take" || a == "settle") && str(args["session"]) == "" {
		if s := lrRunSession(e); s != "" {
			args["session_id"] = s
		}
	}
	return lkCall(ctx, cli, "locks_land", args)
}

// lrRunSession is the session the innermost enclosing `seam lock run` started
// for itself, "" when none did (an agent's run holds the lock as the agent's
// own session, which its lock commands act as anyway).
func lrRunSession(e *env) string {
	tokens := lrTokens(e)
	for i := len(tokens) - 1; i >= 0; i-- {
		if t := tokens[i]; t.session != "" && lrIsAncestor(t.pid) {
			return t.session
		}
	}
	return ""
}

// llShort is a commit id as a line shows it.
func llShort(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// llEntryLine renders an entry as one line: its id, its state (its place when
// queued, the commit when landed, the reason when ejected), its ref and tip,
// and its submitter and task where the server named them.
func llEntryLine(m map[string]any) string {
	state := str(m["state"])
	switch state {
	case string(core.RepoLockEntryQueued):
		state = fmt.Sprintf("queued #%d", int(num(m["position"])))
	case string(core.RepoLockEntryInBatch):
		state = "in batch"
		if who := str(m["taken_by_session"]); who != "" {
			state += " of " + who
		}
	case string(core.RepoLockEntryLanded):
		state = "landed as " + llShort(str(m["landed_sha"]))
	case string(core.RepoLockEntryEjected):
		state = "ejected (" + str(m["reason"]) + ")"
	}
	line := fmt.Sprintf("%s  %s  %s @ %s", str(m["id"]), state, str(m["ref"]), llShort(str(m["tip"])))
	if who := str(m["submitter_session"]); who != "" {
		line += "  by " + who
	}
	if task := str(m["task"]); task != "" {
		line += "  task " + task
	}
	return line
}

// llLandingWords is a repo lock's landing queue, for its list line: "" when
// nothing waits in it.
func llLandingWords(l map[string]any) string {
	q, _ := l["landing"].(map[string]any)
	queued, batch := int(num(q["queued"])), int(num(q["in_batch"]))
	if queued == 0 && batch == 0 {
		return ""
	}
	return fmt.Sprintf("  landing: %d queued, %d in batch", queued, batch)
}

// --- lock submit ---

type lockSubmitOpts struct {
	name, id, cwd, task, ref, tip, base, session *string
	asJSON                                       *bool
}

func bindLockSubmit(fs *flag.FlagSet) *lockSubmitOpts {
	return &lockSubmitOpts{
		name:    fs.String("name", "", "the lock's `NAME` on this repository (default: main)"),
		id:      fs.String("id", "", "name the lock by its `ID` instead of the checkout"),
		cwd:     fs.String("cwd", "", "the checkout `DIR` (default: the working directory)"),
		task:    fs.String("task", "", "the `ID` of the task the change is for; one open entry per task"),
		ref:     fs.String("ref", "", "the full `REF` holding the change (default: refs/heads/land/<task>)"),
		tip:     fs.String("tip", "", "the full commit id `SHA` the ref points at (default: the checkout's HEAD)"),
		base:    fs.String("base", "", "the full commit id `SHA` the change was gated on (required)"),
		session: actorSessionFlag(fs),
		asJSON:  jsonFlag(fs, jsonUsage),
	}
}

func runLockSubmit(ctx context.Context, e *env, o *lockSubmitOpts, _ []string) error {
	target, err := lkTargetArgs(*o.id, *o.name, *o.cwd, "")
	if err != nil {
		return err
	}
	task, ref := strings.TrimSpace(*o.task), strings.TrimSpace(*o.ref)
	if ref == "" {
		if task == "" {
			return errors.New("name the change's ref with --ref, or its task with --task (the ref is then refs/heads/land/<task>)")
		}
		ref = "refs/heads/land/" + task
	}
	base := strings.TrimSpace(*o.base)
	if base == "" {
		return errors.New("--base is required: the full commit id the change was gated on")
	}
	tip := strings.TrimSpace(*o.tip)
	if tip == "" {
		dir := *o.cwd
		if dir == "" {
			if dir, err = os.Getwd(); err != nil {
				return err
			}
		}
		if tip = gitread.Head(dir); tip == "" {
			return fmt.Errorf("could not read the HEAD of %s: pass --tip", dir)
		}
	}
	args := map[string]any{"action": "submit", "ref": ref, "tip": tip, "base": base}
	for k, v := range target {
		args[k] = v
	}
	if task != "" {
		args["task"] = task
	}
	if s := strings.TrimSpace(*o.session); s != "" {
		args["session"] = s
	}
	out, text, err := llCall(ctx, e, args)
	if err != nil {
		return err
	}
	if *o.asJSON {
		return writeRaw(e.stdout, []byte(text))
	}
	l, _ := out["lock"].(map[string]any)
	m, _ := out["entry"].(map[string]any)
	verb := "submitted"
	if out["resubmitted"] == true {
		verb = "resubmitted"
	}
	fmt.Fprintf(e.stdout, "%s %s @ %s to the landing queue of %s: entry %s, number %d (wait for it with seam lock wait-entry %s)\n",
		verb, str(m["ref"]), llShort(str(m["tip"])), lkTitle(l), str(m["id"]), int(num(m["position"])), str(m["id"]))
	return nil
}

// --- lock take ---

type lockTakeOpts struct {
	name, id, cwd, session *string
	max                    *int
	asJSON                 *bool
}

func bindLockTake(fs *flag.FlagSet) *lockTakeOpts {
	return &lockTakeOpts{
		name:    fs.String("name", "", "the lock's `NAME` on this repository (default: main)"),
		id:      fs.String("id", "", "name the lock by its `ID` instead of the checkout"),
		cwd:     fs.String("cwd", "", "the checkout `DIR` (default: the working directory)"),
		max:     posIntFlag(fs, "max", 0, fmt.Sprintf("the most entries your batch holds, `N` (default %d)", core.MaxRepoLockBatch)),
		session: actorSessionFlag(fs),
		asJSON:  jsonFlag(fs, jsonUsage),
	}
}

func runLockTake(ctx context.Context, e *env, o *lockTakeOpts, _ []string) error {
	args, err := lkTargetArgs(*o.id, *o.name, *o.cwd, "")
	if err != nil {
		return err
	}
	args["action"] = "take"
	if *o.max > 0 {
		args["max"] = *o.max
	}
	if s := strings.TrimSpace(*o.session); s != "" {
		args["session"] = s
	}
	out, text, err := llCall(ctx, e, args)
	if err != nil {
		return err
	}
	if *o.asJSON {
		return writeRaw(e.stdout, []byte(text))
	}
	l, _ := out["lock"].(map[string]any)
	batch, _ := out["batch"].([]any)
	fmt.Fprintf(e.stdout, "took %d into your batch of %d on %s\n", int(num(out["taken"])), len(batch), lkTitle(l))
	for _, item := range batch {
		m, _ := item.(map[string]any)
		fmt.Fprintf(e.stdout, "%s  %s  tip %s  base %s\n", str(m["id"]), str(m["ref"]), str(m["tip"]), str(m["base"]))
	}
	return nil
}

// --- lock settle ---

type lockSettleOpts struct {
	landed, ejected, session *string
	requeue, asJSON          *bool
}

func bindLockSettle(fs *flag.FlagSet) *lockSettleOpts {
	return &lockSettleOpts{
		landed: fs.String("landed", "", "the entries landed, as the full commit id `SHA`"),
		ejected: fs.String("ejected", "", "the entries did not land, for `REASON`: "+
			strings.Join(core.RepoLockEjectReasons, ", ")),
		requeue: fs.Bool("requeue", false, "put the entries back in their places in the queue"),
		session: actorSessionFlag(fs),
		asJSON:  jsonFlag(fs, jsonUsage),
	}
}

func runLockSettle(ctx context.Context, e *env, o *lockSettleOpts, entries []string) error {
	args := map[string]any{"action": "settle", "entries": entries}
	set := 0
	if v := strings.TrimSpace(*o.landed); v != "" {
		args["outcome"], args["landed_sha"] = "landed", v
		set++
	}
	if v := strings.TrimSpace(*o.ejected); v != "" {
		args["outcome"], args["reason"] = "ejected", v
		set++
	}
	if *o.requeue {
		args["outcome"] = "requeue"
		set++
	}
	if set != 1 {
		return errors.New("settle with one of --landed SHA, --ejected REASON or --requeue")
	}
	if s := strings.TrimSpace(*o.session); s != "" {
		args["session"] = s
	}
	out, text, err := llCall(ctx, e, args)
	if err != nil {
		return err
	}
	if *o.asJSON {
		return writeRaw(e.stdout, []byte(text))
	}
	got, _ := out["entries"].([]any)
	for _, item := range got {
		m, _ := item.(map[string]any)
		fmt.Fprintln(e.stdout, llEntryLine(m))
	}
	return nil
}

// --- lock withdraw ---

type lockWithdrawOpts struct {
	session *string
	asJSON  *bool
}

func bindLockWithdraw(fs *flag.FlagSet) *lockWithdrawOpts {
	return &lockWithdrawOpts{session: actorSessionFlag(fs), asJSON: jsonFlag(fs, jsonUsage)}
}

func runLockWithdraw(ctx context.Context, e *env, o *lockWithdrawOpts, pos []string) error {
	args := map[string]any{"action": "withdraw", "entry": pos[0]}
	if s := strings.TrimSpace(*o.session); s != "" {
		args["session"] = s
	}
	out, text, err := llCall(ctx, e, args)
	if err != nil {
		return err
	}
	if *o.asJSON {
		return writeRaw(e.stdout, []byte(text))
	}
	l, _ := out["lock"].(map[string]any)
	fmt.Fprintf(e.stdout, "withdrew entry %s from the landing queue of %s\n", pos[0], lkTitle(l))
	return nil
}

// --- lock wait-entry ---

type lockWaitEntryOpts struct {
	timeout *time.Duration
	asJSON  *bool
}

func bindLockWaitEntry(fs *flag.FlagSet) *lockWaitEntryOpts {
	return &lockWaitEntryOpts{
		timeout: lqDurationFlag(fs, "timeout", "give up after `D` (a duration: 90s, 10m) and exit 124 (default: no limit)"),
		asJSON:  jsonFlag(fs, jsonUsage),
	}
}

// llWaitFail is a wait-entry whose queue failed: its line on stderr, exit 75.
func llWaitFail(e *env, format string, args ...any) error {
	msg := "seam lock wait-entry: " + fmt.Sprintf(format, args...)
	fmt.Fprintln(e.stderr, msg)
	return &lrExit{code: lrExitLock, msg: msg}
}

func runLockWaitEntry(ctx context.Context, e *env, o *lockWaitEntryOpts, pos []string) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	id := pos[0]
	cli, _, err := e.dial(ctx)
	if err != nil {
		return llWaitFail(e, "%v", err)
	}
	defer func() { _ = cli.Close() }()
	var deadline <-chan time.Time
	if *o.timeout > 0 {
		t := time.NewTimer(*o.timeout)
		defer t.Stop()
		deadline = t.C
	}
	said := ""
	for {
		out, text, err := lkCall(ctx, cli, "locks_land", map[string]any{"action": "show", "entry": id})
		if err != nil {
			if ctx.Err() != nil {
				return llWaitFail(e, "the wait for entry %s was interrupted", id)
			}
			return llWaitFail(e, "%v", err)
		}
		m, _ := out["entry"].(map[string]any)
		switch str(m["state"]) {
		case string(core.RepoLockEntryLanded), string(core.RepoLockEntryEjected):
			if *o.asJSON {
				if err := writeRaw(e.stdout, []byte(text)); err != nil {
					return err
				}
			} else {
				fmt.Fprintln(e.stdout, llEntryLine(m))
			}
			if str(m["state"]) == string(core.RepoLockEntryEjected) {
				return &lrExit{code: llExitEjected, msg: "entry " + id + " was ejected"}
			}
			return nil
		}
		if line := llEntryLine(m); line != said {
			said = line
			fmt.Fprintln(e.stderr, "seam lock wait-entry: "+line)
		}
		next := time.NewTimer(lqRetryEvery)
		select {
		case <-next.C:
		case <-deadline:
			next.Stop()
			msg := fmt.Sprintf("seam lock wait-entry: timed out after %s waiting for entry %s", *o.timeout, id)
			fmt.Fprintln(e.stderr, msg)
			return &lrExit{code: twExitTimeout, msg: msg}
		case <-ctx.Done():
			next.Stop()
			return llWaitFail(e, "the wait for entry %s was interrupted", id)
		}
	}
}

// --- lock queue ---

type lockQueueOpts struct {
	name, id, cwd *string
	settled       *int
	asJSON        *bool
}

func bindLockQueue(fs *flag.FlagSet) *lockQueueOpts {
	return &lockQueueOpts{
		name:    fs.String("name", "", "the lock's `NAME` on this repository (default: main)"),
		id:      fs.String("id", "", "name the lock by its `ID` instead of the checkout"),
		cwd:     fs.String("cwd", "", "the checkout `DIR` (default: the working directory)"),
		settled: posIntFlag(fs, "settled", 0, "show the `N` most recently settled entries too (default 10)"),
		asJSON:  jsonFlag(fs, jsonUsage),
	}
}

func runLockQueue(ctx context.Context, e *env, o *lockQueueOpts, _ []string) error {
	args, err := lkTargetArgs(*o.id, *o.name, *o.cwd, "")
	if err != nil {
		return err
	}
	args["action"] = "show"
	if *o.settled > 0 {
		args["settled"] = *o.settled
	}
	out, text, err := llCall(ctx, e, args)
	if err != nil {
		return err
	}
	if *o.asJSON {
		return writeRaw(e.stdout, []byte(text))
	}
	l, _ := out["lock"].(map[string]any)
	entries, _ := out["entries"].([]any)
	if len(entries) == 0 {
		fmt.Fprintf(e.stdout, "(the landing queue of %s is empty)\n", lkTitle(l))
		return nil
	}
	fmt.Fprintf(e.stdout, "%s%s\n", lkTitle(l), llLandingWords(l))
	for _, item := range entries {
		m, _ := item.(map[string]any)
		fmt.Fprintln(e.stdout, llEntryLine(m))
	}
	return nil
}
