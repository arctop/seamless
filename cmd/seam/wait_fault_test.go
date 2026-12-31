package main

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A wait against a daemon that is there and cannot answer: too busy to read
// what it needs, it says 503 "ask again". That is no refusal, and no reason to
// wake an agent.

// wfClock puts the waits' retries on a fake clock, so a test spends no real
// budget.
func wfClock(t *testing.T) *fakeClock {
	t.Helper()
	clk := &fakeClock{t: twT0}
	prev := twNewRetry
	twNewRetry = clk.policy
	t.Cleanup(func() { twNewRetry = prev })
	return clk
}

// wfBoard is a daemon whose board_read finds no message until its third
// answer, and marks its answers as the CLI's, as the real one does.
func wfBoard(t *testing.T) *daemonFixture {
	t.Helper()
	answers := 0
	return newDaemonFixture(t, map[string]toolFunc{"board_read": func(map[string]any) toolReply {
		answers++
		meta := map[string]any{seamCLIMetaKey: true}
		if answers >= 3 {
			meta[pendingMessagesMetaKey] = 1
		}
		return toolReply{text: `{"messages":[]}`, meta: meta}
	}}, nil, "")
}

// Several 503s in a row, and later another, are ridden out by both waits: each
// outage is said once, with what the daemon said, and the wait wakes as it
// would have. The connection works, so a busy daemon is not asked for another.
func TestWaits_RideOutA503(t *testing.T) {
	twFastPolls(t)
	busy := func(tool string) func(string, int) int {
		return func(what string, n int) int {
			if what == tool && (n >= 2 && n <= 4 || n == 6) {
				return http.StatusServiceUnavailable
			}
			return 0
		}
	}
	const said = ": seamlessd did not answer; asking it again for up to 30s: "

	t.Run("board", func(t *testing.T) {
		clk := wfClock(t)
		fx := wfBoard(t)
		fx.fault = busy("board_read")
		stdout, stderr, code := fx.run(t, "board", "wait", "--interval", "1ms", "--timeout", "1m")
		require.Equal(t, 0, code, stderr)
		require.True(t, strings.HasPrefix(stdout, "seam board wait: 1 message waiting; "), stdout)
		require.Equal(t, 2, strings.Count(stderr, "seam board wait"+said), "once an outage: %s", stderr)
		require.Contains(t, stderr, "the project list could not be read; ask again", "what the daemon said")
		require.Equal(t, 7, fx.askedFor("board_read"), "three answers and four faults")
		require.Equal(t, 1, fx.askedFor("initialize"), "one connection throughout")
		require.Equal(t, []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond, 100 * time.Millisecond}, clk.recorded())
	})
	t.Run("task", func(t *testing.T) {
		wfClock(t)
		s := newTWScript(twRowOpen, twRowLive, twRowDone)
		fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
		fx.fault = busy("tasks_list")
		stdout, stderr, code := twRun(fx, s)
		require.Equal(t, 0, code, stderr)
		require.Contains(t, stdout, "task "+twID+": done; status done; ")
		require.Equal(t, 2, strings.Count(stderr, "seam task wait"+said), stderr)
		require.Equal(t, 3, s.polls())
	})
}

// The fault may meet the first dial, and may be a tool error the daemon marked
// as its own failure.
func TestTaskWait_RidesOutAFaultAtTheDialAndAMarkedOne(t *testing.T) {
	twFastPolls(t)
	wfClock(t)
	s := newTWScript(twRowOpen, twRowDone)
	marked := 0
	fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": func(a map[string]any) toolReply {
		if marked++; marked <= 2 {
			return toolReply{text: "tasks_list: the task could not be read", isError: true, meta: map[string]any{retryableMetaKey: true}}
		}
		return s.list(a)
	}}, nil, "")
	fx.fault = func(what string, n int) int {
		if what == "initialize" && n <= 2 {
			return http.StatusBadGateway
		}
		return 0
	}
	stdout, stderr, code := twRun(fx, s)
	require.Equal(t, 0, code, stderr)
	require.Contains(t, stdout, "done; status done; ")
	require.Equal(t, 1, strings.Count(stderr, "asking it again"), "one outage, whatever its faults: %s", stderr)
}

// A daemon that keeps answering 503 ends the wait once the budget is spent,
// with exit 1 and what it said.
func TestTaskWait_A503ThatLastsEndsTheWait(t *testing.T) {
	twFastPolls(t)
	clk := wfClock(t)
	s := newTWScript(twRowOpen)
	fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
	fx.fault = func(what string, _ int) int {
		if what == "tasks_list" {
			return http.StatusServiceUnavailable
		}
		return 0
	}
	stdout, stderr, code := twRun(fx, s)
	require.Equal(t, 1, code)
	require.Empty(t, stdout)
	require.Contains(t, stderr, "error: seamlessd did not answer for 30s: ")
	require.Contains(t, stderr, "could not be read; ask again")
	require.Equal(t, 30*time.Second, clk.waited(), "the whole budget, and no more")
	require.Zero(t, s.polls())
}

// A refusal is an answer: it ends the wait at the first ask.
func TestTaskWait_ARefusalEndsTheWaitAtOnce(t *testing.T) {
	twFastPolls(t)
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests} {
		clk := wfClock(t)
		s := newTWScript(twRowOpen)
		fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
		fx.fault = func(what string, _ int) int {
			if what == "tasks_list" {
				return status
			}
			return 0
		}
		_, stderr, code := twRun(fx, s)
		require.Equal(t, 1, code, "%d", status)
		require.NotContains(t, stderr, "again for up to", "%d", status)
		require.Equal(t, 1, fx.askedFor("tasks_list"), "%d", status)
		require.Empty(t, clk.recorded(), "%d", status)
	}
}
