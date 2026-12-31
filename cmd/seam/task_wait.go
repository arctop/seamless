package main

// seam task wait -- wait until a task reaches a state. It is made for an agent
// harness's background mode, as seam lock acquire --wait is (lock_wait.go):
// the command exits when the task is done, dropped, gated, released or lapsed,
// or when a notice waits for the session the wait acts as (--until picks the
// states), and the agent is re-invoked then.
//
// The notice wake is how an agent that waits is reached at all: a cleared gate
// on a step it holds, a lost claim, a warrant's notice or a message board
// message is told only at the agent's next prompt or Seamless tool call, and a
// waiting agent makes neither. The
// daemon answers each seam call with how many wait (a count in the result's
// _meta, callToolNotices) and keeps them: the seam CLI never takes a notice,
// so the agent's first tool call after the wake carries them.
//
// Each poll is one tasks_list id=<id>, under the fence seam task list --id
// meets: a task this connection may not read is refused on the first ask, and
// the wait ends there. Every state is read from the task's own row on each
// poll, never from its events, since a lapsed lease and a reaped claim record
// no task.transition. So a wait sees states, not every change between two
// polls: a claim taken and released inside one interval is not seen.
//
// It rides out a daemon restart (an automatic update performs one) and a
// daemon too busy to answer: a poll that meets a fault (daemon_fault.go) is
// asked again, on dialretry.go's backoff, until twDialBudget is spent. Every
// poll is a read, so asking again is always safe.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/validate"
)

var taskWaitCmd = spec("task wait", groupTasks,
	"wait until a task is done, dropped, gated, released or lapsed, or a notice waits for you (--until picks the states)",
	exactly(1, "id"), bindTaskWait, runTaskWait).withLong(`Asks tasks_list for the task every --interval and exits when it reaches one of
the --until states:

  done, dropped   its status
  gated           it has an open gate (a gate-kind task's is open until cleared)
  gate-cleared    its gate was cleared
  released        a claim the wait saw has ended, and the task is open
  claimed         a live claim holds it
  lapsed          it is in progress with its lease past
  ready           it is open, with no open blocker and no open gate
  notice          a notice waits for the session the wait acts as: a gate
                  cleared on a step it holds, a claim it lost, a message
                  board message

A connection that reads the task through a restricted account's control view
sees its metadata only, no claim among it: claimed, lapsed and released never
wake that wait, and asked for alone they are refused.

The wait never takes a notice: your next Seamless tool call, as that session,
shows it. Run the wait in your shell's background mode, so you are woken when
it exits. Where hooks bind your shell's seam calls to your session the wait
acts as it; elsewhere pass --session, or no notice can wake the wait. The
server tells what waits for a session only to its own agent: for another
agent's, a wait that names notice in --until ends at once with exit 1, and any
other says so once and waits for the task's own states.

The first read is the baseline: a state already true then returns at once.
--start-within wakes not-started when the task is still open and no claim was
seen by then. The one line it prints carries ids, states and times only:

  seam task wait: task <id>: <wake>; status <status>; <seconds>s

Exit 0 on a wake, 124 when --timeout ends the wait (the line says timeout), 1
on a refusal or an error, 2 on a bad command line. A daemon restart does not
end the wait: it dials the daemon again for up to 30s.`)

// The states --until takes, and the two wakes it does not.
const (
	twDone        = "done"
	twDropped     = "dropped"
	twGated       = "gated"
	twGateCleared = "gate-cleared"
	twReleased    = "released"
	twClaimed     = "claimed"
	twLapsed      = "lapsed"
	twReady       = "ready"
	twNotice      = "notice"

	twNotStarted = "not-started" // --start-within
	twTimedOut   = "timeout"     // --timeout
)

// twStates are the states --until takes, in the order a read that shows more
// than one of them names them. notice comes last: the task's own state says
// more, and the notice still waits for the agent's next tool call.
var twStates = []string{twDone, twDropped, twGated, twGateCleared, twReleased, twClaimed, twLapsed, twReady, twNotice}

// twDefaultUntil is --until's default: the states that change what the waiter
// should do next, finished or not, and a notice, which is addressed to the
// waiter itself. claimed, gate-cleared and ready are asked for by name.
var twDefaultUntil = []string{twDone, twDropped, twGated, twReleased, twLapsed, twNotice}

const (
	twDefaultTimeout     = 4 * time.Hour
	twDefaultStartWithin = 15 * time.Minute
	// twDefaultInterval paces the polls. Each is a tool call and a heartbeat
	// that keeps the waiting session live. It asks for the task without its body
	// (taskRowsMetaKey), and the daemon counts the ones answered as the last was
	// instead of logging them.
	twDefaultInterval = 30 * time.Second

	// twExitTimeout is a wait that ran out its --timeout: timeout(1)'s code,
	// so a harness tells "the task did not move" from "the wait went wrong".
	twExitTimeout = 124

	// twDialBudget is how long one poll asks a daemon that does not answer
	// before the wait ends with an error: the bridge's span (proxyDialBudget),
	// an update's restart with room to spare.
	twDialBudget = proxyDialBudget
)

// twIntervalFloor is the least --interval: each poll is a tool call the daemon
// logs. A variable so a test can poll without waiting.
var twIntervalFloor = 2 * time.Second

// twNewRetry is the dial retry policy a wait uses (dialretry.go). A variable
// so a test can swap the clock.
var twNewRetry = newDialRetry

// The gate a task answer carries, as --json names it.
const (
	twGateNone   = "none"
	twGateOpen   = "open"
	twGateClosed = "cleared"
)

type taskWaitOpts struct {
	until       *[]string
	untilNamed  *bool // --until was given, not its default
	timeout     *time.Duration
	startWithin *time.Duration
	interval    *time.Duration
	asJSON      *bool
	session     *string
}

func bindTaskWait(fs *flag.FlagSet) *taskWaitOpts {
	o := &taskWaitOpts{
		until: new([]string), untilNamed: new(bool), timeout: new(time.Duration),
		startWithin: new(time.Duration), interval: new(time.Duration),
	}
	*o.until = slices.Clone(twDefaultUntil)
	*o.timeout, *o.startWithin, *o.interval = twDefaultTimeout, twDefaultStartWithin, twDefaultInterval
	fs.Var(&twUntilValue{val: o.until, named: o.untilNamed}, "until",
		"wake on any of these comma-separated `STATES`: "+strings.Join(twStates, ", "))
	fs.Var(&twDurationValue{val: o.timeout, want: "a positive duration, such as 30m or 4h"}, "timeout",
		"give up after `DURATION`, exiting 124")
	fs.Var(&twDurationValue{val: o.startWithin, never: true, want: "0 (never) or a positive duration, such as 15m"},
		"start-within", "wake not-started when the task is still unclaimed after `DURATION` (0: never)")
	fs.Var(&twDurationValue{val: o.interval, floor: &twIntervalFloor, want: "a duration of at least 2s, such as 10s or 1m"},
		"interval", "ask every `DURATION` (each ask is one tasks_list call)")
	o.asJSON = jsonFlag(fs, "print the wake as one JSON object (id, wake, status, gate, claimed, waited_seconds) instead of the line")
	o.session = actorSessionFlag(fs)
	return o
}

// twUntilValue is --until: a comma list of known states. An unknown one is
// refused at parse time, so a typo never waits for a state that cannot come.
// named is set once the flag is given.
type twUntilValue struct {
	val   *[]string
	named *bool
}

func (u *twUntilValue) String() string {
	if u.val == nil {
		return ""
	}
	return strings.Join(*u.val, ",")
}

func (u *twUntilValue) Set(s string) error {
	var states []string
	for st := range strings.SplitSeq(s, ",") {
		st = strings.TrimSpace(st)
		switch {
		case st == "":
		case !slices.Contains(twStates, st):
			return fmt.Errorf("unknown state %q: valid states are %s", st, strings.Join(twStates, ", "))
		case !slices.Contains(states, st):
			states = append(states, st)
		}
	}
	if len(states) == 0 {
		return fmt.Errorf("name at least one state: %s", strings.Join(twStates, ", "))
	}
	*u.val = states
	*u.named = true
	return nil
}

// twDurationValue is a duration flag that refuses what its contract does not
// take: anything not positive, anything under its floor, and 0 unless 0 means
// never.
type twDurationValue struct {
	val   *time.Duration
	floor *time.Duration // the least value taken; nil: any positive one
	never bool           // 0 is taken, and means never
	want  string         // the contract, as the refusal says it
}

func (d *twDurationValue) String() string {
	if d.val == nil {
		return time.Duration(0).String() // the zero value's own text, so PrintDefaults omits it
	}
	return d.val.String()
}

func (d *twDurationValue) Set(s string) error {
	v, err := time.ParseDuration(s)
	switch {
	case err == nil && v == 0 && d.never:
	case err != nil || v <= 0, d.floor != nil && v < *d.floor:
		return errors.New("must be " + d.want)
	}
	*d.val = v
	return nil
}

func runTaskWait(ctx context.Context, e *env, o *taskWaitOpts, pos []string) error {
	w := &twWaiter{waitConn: newWaitConn(e, "seam task wait"), o: o, id: pos[0]}
	defer w.hangUp()
	return w.wait(ctx)
}

// twWaiter is one wait: its connection, dialed afresh after the daemon went
// away (waitConn), and what it has seen so far.
type twWaiter struct {
	waitConn
	o  *taskWaitOpts
	id string
}

// twRow is what a wait reads of a task: ids, states and times, never its
// title, its body or its gate's words.
//
// meta marks a row a restricted account's control view answered (FF5): the
// task's metadata only. Its claim is withheld, so it never shows claimed,
// lapsed or released, and its plan is the opaque plan_ref, which the control
// view's tasks_ready takes in the slug's place. A warrant executor's row
// (FF5b) is meta too: no claim, its plan the slug, and its gate only open or
// not, so a cleared gate reads as none.
type twRow struct {
	id, project, plan string
	status            core.TaskStatus
	claimedBy         string
	lease             time.Time // zero: none
	gate              string    // twGateNone, twGateOpen or twGateClosed
	gateKind          bool
	proposed          bool // held for the owner's approval: never ready
	meta              bool
	blockers          bool // it names blockers, or withholds some
	ready             bool // judged only when --until asks for ready
	notices           int  // notices waiting for the wait's session, as the daemon counted them
	withheld          bool // the daemon does not say how many: the session is another agent's
}

// held reports a claim, live or lapsed: in progress with a holder.
func (r twRow) held() bool { return r.status == core.TaskInProgress && r.claimedBy != "" }

// live reports a claim whose lease runs past now (core.Task.ClaimLive).
func (r twRow) live(now time.Time) bool { return r.held() && r.lease.After(now) }

// mayBeReady reports what the row alone says of ready: open, a step, not
// held for the owner's approval, and no open gate of its own. Its blockers
// are the rest.
func (r twRow) mayBeReady() bool {
	return r.status == core.TaskOpen && !r.gateKind && !r.proposed && r.gate != twGateOpen
}

// twClaimStates are the states only a claim shows, which a control view's
// row (twRow.meta) never does.
var twClaimStates = []string{twReleased, twClaimed, twLapsed}

// is reports whether the row shows state. seen is whether an earlier read
// showed a claim, which released needs: the row alone cannot tell a released
// task from one never claimed.
func (r twRow) is(state string, seen bool, now time.Time) bool {
	switch state {
	case twDone:
		return r.status == core.TaskDone
	case twDropped:
		return r.status == core.TaskDropped
	case twGated:
		return r.gate == twGateOpen
	case twGateCleared:
		return r.gate == twGateClosed
	case twReleased:
		return seen && r.status == core.TaskOpen && r.claimedBy == ""
	case twClaimed:
		return r.live(now)
	case twLapsed:
		return r.held() && !r.live(now)
	case twReady:
		return r.ready
	case twNotice:
		return r.notices > 0
	}
	return false
}

// wait reads the task until it shows an awaited state, --start-within or
// --timeout ends the wait, or the command is interrupted.
func (w *twWaiter) wait(ctx context.Context) error {
	sig, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The deadline bounds every read too, so a daemon that takes a request and
	// never answers cannot hold the wait past it.
	ctx, cancel := context.WithTimeout(sig, *w.o.timeout)
	defer cancel()
	start := w.e.clock()
	var startDue <-chan time.Time
	if *w.o.startWithin > 0 {
		t := time.NewTimer(*w.o.startWithin)
		defer t.Stop()
		startDue = t.C
	}

	var row twRow
	read, seen, late, saidWithheld := false, false, false, false
	for ctx.Err() == nil {
		r, err := w.read(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			return err // a refusal or an error: never the deadline or an interrupt
		case err == nil:
			if r.meta && !read && !slices.ContainsFunc(*w.o.until, func(st string) bool { return !slices.Contains(twClaimStates, st) }) {
				return fmt.Errorf("task %s reads as metadata only from this connection (a control view), which shows no "+
					"claim: it never wakes %s; wait for done, dropped, gated, gate-cleared, ready or notice",
					w.id, strings.Join(*w.o.until, ", "))
			}
			row, read = r, true
			now := w.e.clock()
			if wake := w.judge(row, seen, late, now); wake != "" {
				return w.report(row, wake, now.Sub(start), now)
			}
			if row.withheld && !saidWithheld && slices.Contains(*w.o.until, twNotice) {
				err := w.withheld(*w.o.session)
				if *w.o.untilNamed {
					return err
				}
				// The default's other states can still wake it.
				saidWithheld = true
				fmt.Fprintf(w.e.stderr, "%v; waiting for the task's own states\n", err)
			}
			seen = seen || row.held()
		}
		next := time.NewTimer(*w.o.interval)
		select {
		case <-next.C:
		case <-startDue:
			startDue, late = nil, true // read again at once, to judge not-started
		case <-ctx.Done():
		}
		next.Stop()
	}
	if sig.Err() != nil {
		return fmt.Errorf("the wait for task %s was interrupted", w.id)
	}
	now := w.e.clock()
	if !read {
		row = twRow{id: w.id, status: "unknown", gate: twGateNone}
	}
	if err := w.report(row, twTimedOut, now.Sub(start), now); err != nil {
		return err
	}
	return &twTimeoutError{id: w.id, after: *w.o.timeout}
}

// judge names the wake a read shows, "" for none: the first awaited state it
// shows, else not-started once --start-within has passed with the task still
// open and no claim seen.
func (w *twWaiter) judge(row twRow, seen, late bool, now time.Time) string {
	for _, state := range twStates {
		if slices.Contains(*w.o.until, state) && row.is(state, seen, now) {
			return state
		}
	}
	if late && !seen && row.status == core.TaskOpen && row.claimedBy == "" {
		return twNotStarted
	}
	return ""
}

// read asks tasks_list for the task, and, when the wait is for ready and the
// row alone cannot settle it, tasks_ready for the task's queue: a task with
// blockers is ready when the queue lists it. That answer never names a
// blocker the connection may not read, so a task waiting on a fenced one
// becomes ready here when the fenced one closes, and the wait learns nothing
// else about it.
func (w *twWaiter) read(ctx context.Context) (twRow, error) {
	out, counts, err := w.call(ctx, "tasks_list", map[string]any{"id": w.id, "session": *w.o.session})
	if err != nil {
		return twRow{}, err
	}
	row, err := twParseRow(out)
	if err != nil {
		return twRow{}, err
	}
	if row.meta && row.project == "" {
		row.project = str(out["project"]) // the row carries none: the answer names it
	}
	row.notices, row.withheld = counts.notices, counts.withheld
	if !slices.Contains(*w.o.until, twReady) || !row.mayBeReady() {
		return row, nil
	}
	if !row.blockers {
		row.ready = true
		return row, nil
	}
	args := map[string]any{"project": row.project, "agent": true, "session": *w.o.session}
	if row.project == "" {
		args["project"] = validate.GlobalProject // "" would be the session's own project
	}
	if row.plan != "" {
		args["plan"] = row.plan
	}
	queue, _, err := w.call(ctx, "tasks_ready", args)
	if err != nil {
		return twRow{}, err
	}
	ready, _ := queue["ready"].([]any)
	row.ready = slices.ContainsFunc(ready, func(t any) bool {
		m, _ := t.(map[string]any)
		return str(m["id"]) == row.id
	})
	return row, nil
}

// twParseRow reads the one task a tasks_list id answer holds.
func twParseRow(out map[string]any) (twRow, error) {
	tasks, _ := out["tasks"].([]any)
	if len(tasks) != 1 {
		return twRow{}, fmt.Errorf("unreadable tasks_list response from seamlessd: %d tasks for one id", len(tasks))
	}
	m, _ := tasks[0].(map[string]any)
	_, planRef := m["plan_ref"]
	// A warrant executor's row (FF5b) reads whether a gate is open, never
	// its words, and carries no claim; its dependencies are {id, status}.
	g, _ := m["gate"].(map[string]any)
	_, gateWords := g["who"]
	_, withheld := m["withheld"]
	executorRow := withheld && !planRef && g != nil && !gateWords
	deps, _ := m["depends_on"].([]any)
	r := twRow{
		id: str(m["id"]), project: str(m["project"]), plan: str(m["plan"]),
		status: core.TaskStatus(str(m["status"])), claimedBy: str(m["claimed_by"]),
		gate: twGateNone, gateKind: str(m["kind"]) == string(core.TaskKindGate), meta: planRef || executorRow,
		blockers: len(deps) > 0 || num(m["depends_on_withheld"]) > 0,
	}
	if planRef {
		r.plan = str(m["plan_ref"])
	}
	if a, ok := m["approval"].(map[string]any); ok {
		r.proposed = str(a["state"]) == string(core.TaskApprovalProposed)
	}
	if r.id == "" || !r.status.Valid() {
		return twRow{}, errors.New("unreadable tasks_list response from seamlessd: no task id or status")
	}
	if ts := str(m["lease_expires_at"]); ts != "" {
		lease, err := core.ParseTime(ts)
		if err != nil {
			return twRow{}, fmt.Errorf("unreadable tasks_list response from seamlessd: %w", err)
		}
		r.lease = lease
	}
	// A control view's row always carries its gate, empty words for none; an
	// executor's says only whether one is open, so a closed one reads as none.
	switch {
	case g == nil:
	case g["open"] == true:
		r.gate = twGateOpen
	case executorRow:
	case !planRef || str(g["who"]) != "":
		r.gate = twGateClosed
	}
	return r, nil
}

// twWake is --json's answer.
type twWake struct {
	ID            string `json:"id"`
	Wake          string `json:"wake"`
	Status        string `json:"status"`
	Gate          string `json:"gate"`
	Claimed       bool   `json:"claimed"`
	WaitedSeconds int64  `json:"waited_seconds"`
}

// report prints the wake: one line, or one JSON object with --json.
func (w *twWaiter) report(row twRow, wake string, waited time.Duration, now time.Time) error {
	secs := int64(max(waited, 0) / time.Second)
	if wake == twNotice {
		// The wake names no notice: only the agent's own tool call reads one.
		fmt.Fprintln(w.e.stderr, "seam task wait: a notice waits for this session; your next Seamless tool call shows it")
	}
	if *w.o.asJSON {
		b, err := json.Marshal(twWake{ID: row.id, Wake: wake, Status: string(row.status), Gate: row.gate,
			Claimed: row.live(now), WaitedSeconds: secs})
		if err != nil {
			return err
		}
		return writeRaw(w.e.stdout, b)
	}
	_, err := fmt.Fprintf(w.e.stdout, "seam task wait: task %s: %s; status %s; %ds\n", row.id, wake, row.status, secs)
	return err
}

// twTimeoutError is a wait whose --timeout ran out: exit 124.
type twTimeoutError struct {
	id    string
	after time.Duration
}

func (e *twTimeoutError) Error() string {
	return fmt.Sprintf("timed out after %s waiting for task %s", e.after, e.id)
}

func (e *twTimeoutError) seamExitCode() int { return twExitTimeout }
