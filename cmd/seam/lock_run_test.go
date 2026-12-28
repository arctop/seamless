//go:build !windows

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// lrGateID is the host lock the fixture answers with.
const lrGateID = "01KHOSTHOSTHOSTHOSTHOSTHOS"

// lrGateJSON is the host lock example-host gate, one slot, with held of them
// held and waiting sessions queued.
func lrGateJSON(held, waiting int) string {
	return fmt.Sprintf(`{"id":%q,"kind":"host","title":"HOST example-host gate","label":"example-host gate","name":"gate",`+
		`"host":"example-host","refs":[],"state":"active","slots":1,"held":%t,"held_slots":%d,"free_slots":%d,"full":%t,`+
		`"holds":[],"holds_hidden":%d,"waiting":%d,"aliases":[],"projects":[]}`,
		lrGateID, held > 0, held, 1-held, held > 0, held, waiting)
}

// lrFixture serves locks_list (the gate, and whether the caller is bound),
// locks_acquire (acquire answers each call), locks_release and session_start.
func lrFixture(t *testing.T, bound bool, acquire func(n int64) string) *daemonFixture {
	t.Helper()
	var n atomic.Int64
	return newDaemonFixture(t, map[string]toolFunc{
		"locks_list": fixedReply(fmt.Sprintf(`{"locks":[%s],"caller_bound":%t}`, lrGateJSON(0, 0), bound)),
		"locks_acquire": func(map[string]any) toolReply {
			return toolReply{text: acquire(n.Add(1))}
		},
		"locks_release": fixedReply(`{"lock":` + lrGateJSON(0, 0) + `,"released":true}`),
		"session_start": fixedReply(`{"session_id":"01KSESSIONSESSIONSESSIONSE","project":"demo"}`),
	}, nil, "")
}

// lrAcquired is an acquire that took the gate.
func lrAcquired(int64) string {
	return `{"lock":` + lrGateJSON(1, 0) + `,"acquired":true,"heartbeat":false}`
}

// lrRun dispatches argv against fx with the environment getenv reads.
func lrRun(t *testing.T, fx *daemonFixture, getenv map[string]string, argv ...string) (string, string, int) {
	t.Helper()
	e, out, errb := fx.env()
	e.getenv = func(k string) string { return getenv[k] }
	code := dispatch(context.Background(), e, argv)
	return out.String(), errb.String(), code
}

// lrCallNames lists the tools the fixture served, in order.
func lrCallNames(fx *daemonFixture) []string {
	var out []string
	for _, c := range fx.lqCalls() {
		out = append(out, c.name)
	}
	return out
}

// A run takes the lock, runs the command with the hold named in its
// environment, releases it, and exits with the command's own status, printing
// nothing of its own.
func TestLockRun_HoldsTheLockAroundTheCommand(t *testing.T) {
	fx := lrFixture(t, true, lrAcquired)
	stdout, stderr, code := lrRun(t, fx, nil, "lock", "run", "--host-lock", "gate", "--",
		"sh", "-c", `echo "held=$SEAMLESS_LOCK_HELD"; exit 3`)
	require.Equal(t, 3, code, stderr)
	require.Empty(t, stderr, "the command's status is its own to report")
	require.Equal(t, fmt.Sprintf("held=%s:%d:\n", lrGateID, os.Getpid()), stdout)

	calls := fx.lqCalls()
	require.Equal(t, []string{"locks_list", "locks_acquire", "locks_release"}, lrCallNames(fx))
	require.Equal(t, map[string]any{"kind": "host", "name": "gate", "lease_seconds": float64(lrDefaultLease), "wait": true}, calls[1].args)
	require.Equal(t, map[string]any{"kind": "host", "name": "gate"}, calls[2].args)
	require.Equal(t, map[string]any{"kind": "host"}, calls[0].args)

	_, _, code = lrRun(t, fx, nil, "lock", "run", "--host-lock", "gate", "--", "true")
	require.Equal(t, 0, code)
}

// A lock that fails -- here, none declared -- exits 75 with one `seam lock
// run:` line, and the command never runs.
func TestLockRun_ALockFailureExits75WithoutRunningTheCommand(t *testing.T) {
	fx := newDaemonFixture(t, map[string]toolFunc{
		"locks_list": fixedReply(`{"locks":[],"caller_bound":true}`),
	}, nil, "")
	marker := filepath.Join(t.TempDir(), "ran")
	_, stderr, code := lrRun(t, fx, nil, "lock", "run", "--host-lock", "gate", "--", "touch", marker)
	require.Equal(t, lrExitLock, code)
	require.Equal(t, "seam lock run: no such lock is declared: no host lock named gate on this machine "+
		"(declare it with seam lock declare --host-lock gate)\n", stderr)
	require.NoFileExists(t, marker)

	_, stderr, code = lrRun(t, fx, nil, "lock", "run", "--host-lock", "gate", "--name", "main", "--", "true")
	require.Equal(t, lrExitLock, code)
	require.True(t, strings.HasPrefix(stderr, "seam lock run: "), stderr)
}

// A run inside a run that holds the same lock passes through: it runs its
// command without asking for the lock again, which at one slot would wait for
// itself forever. A token whose run is no ancestor is stale and counts for
// nothing.
func TestLockRun_NestedRunPassesThrough(t *testing.T) {
	fx := lrFixture(t, true, lrAcquired)
	held := map[string]string{lrHeldEnv: fmt.Sprintf("01KOTHEROTHEROTHEROTHEROTH:1:,%s:%d:", lrGateID, os.Getppid())}
	_, stderr, code := lrRun(t, fx, held, "lock", "run", "--host-lock", "gate", "--", "sh", "-c", "exit 4")
	require.Equal(t, 4, code)
	require.Contains(t, stderr, "seam lock run: HOST example-host gate is held by the enclosing seam lock run (pid ")
	require.Equal(t, []string{"locks_list"}, lrCallNames(fx), "nothing asked of the lock")

	// Acquire and release inside the run leave the run's hold alone.
	stdout, _, code := lrRun(t, fx, held, "lock", "acquire", "--host-lock", "gate")
	require.Equal(t, 0, code)
	require.Contains(t, stdout, "HOST example-host gate is held by the enclosing seam lock run")
	stdout, _, code = lrRun(t, fx, held, "lock", "release", "--host-lock", "gate")
	require.Equal(t, 0, code)
	require.Contains(t, stdout, "which releases it when its command ends")
	require.NotContains(t, lrCallNames(fx), "locks_acquire")
	require.NotContains(t, lrCallNames(fx), "locks_release")

	stale := map[string]string{lrHeldEnv: lrGateID + ":999999:"}
	_, _, code = lrRun(t, fx, stale, "lock", "run", "--host-lock", "gate", "--", "true")
	require.Equal(t, 0, code)
	require.Contains(t, lrCallNames(fx), "locks_acquire", "a stale token takes the lock as any run does")
}

// A run waits in the lock's queue, saying so on stderr, and with --timeout
// gives up its place and exits 75 without running the command. The timeout
// covers the first call too, so it leaves a busy machine time to make it.
func TestLockRun_WaitsAndTimesOut(t *testing.T) {
	lqFastRetry(t)
	queued := func(int64) string {
		return `{"lock":` + lrGateJSON(1, 3) + `,"acquired":false,"queued":true,"position":2}`
	}
	fx := lrFixture(t, true, queued)
	marker := filepath.Join(t.TempDir(), "ran")
	_, stderr, code := lrRun(t, fx, nil, "lock", "run", "--host-lock", "gate", "--timeout", "1s", "--", "touch", marker)
	require.Equal(t, lrExitLock, code)
	require.Contains(t, stderr, "seam lock run: waiting for HOST example-host gate: busy, 1 of 1 slots held, 3 waiting (number 2)\n")
	require.Contains(t, stderr, "seam lock run: timed out after 1s waiting for HOST example-host gate (number 2 in its queue)")
	require.Equal(t, 1, strings.Count(stderr, "seam lock run: waiting for"), "one line while the place stays")
	require.NoFileExists(t, marker)
	names := lrCallNames(fx)
	require.Equal(t, "locks_release", names[len(names)-1], "the place is given up")

	// A wait that is granted runs the command.
	fx = lrFixture(t, true, func(n int64) string {
		if n < 3 {
			return queued(n)
		}
		return lrAcquired(n)
	})
	_, stderr, code = lrRun(t, fx, nil, "lock", "run", "--host-lock", "gate", "--", "true")
	require.Equal(t, 0, code, stderr)
	require.Contains(t, stderr, "waiting for HOST example-host gate")
}

// A wait the queue gives no number says so once, then its number.
func TestLockWait_SaysWhenItHasNoPlace(t *testing.T) {
	lqFastRetry(t)
	answers := func(last string) func(int64) string {
		return func(n int64) string {
			switch {
			case n < 3:
				return `{"lock":` + lrGateJSON(1, 3) + `,"acquired":false,"queued":true,"position":0}`
			case n < 5:
				return `{"lock":` + lrGateJSON(1, 3) + `,"acquired":false,"queued":true,"position":3}`
			}
			return last
		}
	}
	fx := lrFixture(t, true, answers(lrAcquired(0)))
	_, stderr, code := lrRun(t, fx, nil, "lock", "run", "--host-lock", "gate", "--", "true")
	require.Equal(t, 0, code, stderr)
	const run = "seam lock run: waiting for HOST example-host gate: busy, 1 of 1 slots held, 3 waiting "
	require.Contains(t, stderr, run+"(no number yet)\n"+run+"(number 3)\n")
	require.Equal(t, 2, strings.Count(stderr, "waiting for"), "a line per place, never per ask")

	fx = lrFixture(t, true, answers(lrAcquired(0)))
	_, stderr, code = fx.run(t, "lock", "acquire", "--host-lock", "gate", "--wait")
	require.Equal(t, 0, code, stderr)
	require.Contains(t, stderr, "queued for HOST example-host gate: no number yet, 3 waiting")
	require.Equal(t, 2, strings.Count(stderr, "queued for"))
}

// A run that no agent session binds -- from a terminal -- starts a session of
// its own to hold the lock as, and names it in the token so a lock command
// inside acts as the holder.
func TestLockRun_UnboundStartsItsOwnSession(t *testing.T) {
	lcStubChain(t)
	fx := lrFixture(t, false, lrAcquired)
	stdout, stderr, code := lrRun(t, fx, nil, "lock", "run", "--host-lock", "gate", "--", "sh", "-c", `echo "$SEAMLESS_LOCK_HELD"`)
	require.Equal(t, 0, code, stderr)
	require.Equal(t, fmt.Sprintf("%s:%d:01KSESSIONSESSIONSESSIONSE\n", lrGateID, os.Getpid()), stdout)
	calls := fx.lqCalls()
	require.Equal(t, []string{"locks_list", "session_start", "locks_acquire", "locks_release"}, lrCallNames(fx))
	require.Equal(t, "01KSESSIONSESSIONSESSIONSE", calls[2].args["session_id"])
	require.Equal(t, "01KSESSIONSESSIONSESSIONSE", calls[3].args["session_id"])
}

// An agent that starts the run through a program of its own (make, node) is not
// the nearest process above seam: that program is, and it binds no session. The
// run asks as each process further up, holds the lock as the first that binds,
// and starts no session. A chain that binds nowhere is a terminal's.
func TestLockRun_AnAgentBehindAWrapper(t *testing.T) {
	const maker, agent, above = "300.3", "200.2", "100.1"
	run := func(t *testing.T, stamped string) *daemonFixture {
		lcStubChain(t, maker, agent, above)
		var fx *daemonFixture
		fx = newDaemonFixture(t, map[string]toolFunc{
			"locks_list": func(map[string]any) toolReply {
				bound := fx.lastHeader("locks_list").Get(agentProcessHeader) == stamped
				return toolReply{text: fmt.Sprintf(`{"locks":[%s],"caller_bound":%t}`, lrGateJSON(0, 0), bound)}
			},
			"locks_acquire": fixedReply(lrAcquired(1)),
			"locks_release": fixedReply(`{"lock":` + lrGateJSON(0, 0) + `,"released":true}`),
			"session_start": fixedReply(`{"session_id":"01KSESSIONSESSIONSESSIONSE","project":"demo"}`),
		}, nil, "")
		_, stderr, code := lrRun(t, fx, nil, "lock", "run", "--host-lock", "gate", "--lease", "4", "--", "sleep", "2")
		require.Equal(t, 0, code, stderr)
		return fx
	}

	fx := run(t, agent)
	require.NotContains(t, lrCallNames(fx), "session_start")
	held := map[string]int{}
	for _, c := range fx.lqCalls() {
		if c.name != "locks_list" {
			held[c.name]++
			require.Equal(t, agent, c.header.Get(agentProcessHeader), c.name)
			require.NotContains(t, c.args, "session_id")
		}
	}
	require.GreaterOrEqual(t, held["locks_acquire"], 2, "the take and a refresh")
	require.Equal(t, 1, held["locks_release"])

	fx = run(t, "")
	require.Contains(t, lrCallNames(fx), "session_start")
	for _, c := range fx.lqCalls() {
		if c.name == "locks_acquire" {
			require.Equal(t, "01KSESSIONSESSIONSESSIONSE", c.args["session_id"])
		}
	}
}

// The run refreshes its hold while the command runs, every quarter of its
// lease.
func TestLockRun_HeartbeatsWhileTheCommandRuns(t *testing.T) {
	fx := lrFixture(t, true, lrAcquired)
	_, stderr, code := lrRun(t, fx, nil, "lock", "run", "--host-lock", "gate", "--lease", "4", "--", "sleep", "3")
	require.Equal(t, 0, code, stderr)
	acquires := 0
	for _, n := range lrCallNames(fx) {
		if n == "locks_acquire" {
			acquires++
		}
	}
	require.GreaterOrEqual(t, acquires, 2, "the take and at least one refresh")
}

// A signal the run receives reaches the command's process group, and the run
// exits as the command did: 128+15 for SIGTERM. The lock is released.
func TestLockRun_ForwardsSignalsToTheCommandsGroup(t *testing.T) {
	fx := lrFixture(t, true, lrAcquired)
	_, stderr, code := lrRun(t, fx, nil, "lock", "run", "--host-lock", "gate", "--", "sh", "-c", `kill -TERM $PPID; sleep 30`)
	require.Equal(t, 128+15, code, stderr)
	names := lrCallNames(fx)
	require.Equal(t, "locks_release", names[len(names)-1])
}
