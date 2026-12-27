package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
)

const (
	twID = "01KWAITWAITWAITWAITWAITWAI"

	// The words no wait may print: a task's title and body, and a gate's who,
	// what and note.
	twSecretTitle = "TITLE-ship-the-vault"
	twSecretBody  = "BODY-the-vault-key"
	twSecretWho   = "WHO-reviewer"
	twSecretWhat  = "WHAT-sign-the-contract"
	twSecretNote  = "NOTE-signed-in-person"
)

// twT0 is the wait's start on the fake clock; each poll after the first moves
// it 10s, as a 10s interval would.
var twT0 = time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

// The rows a canned tasks_list id answer is made of, title and body included
// so a test can see the wait print neither. twRowLive's lease ends a year
// after twT0, past any clock a wait here reaches: each poll moves it 10s, and
// a 1ms poll for a 500ms timeout without -race made more than 360 polls, so a
// lease an hour out read as lapsed.
const (
	twRowOpen     = `,"status":"open"`
	twRowLive     = `,"status":"in_progress","claimed_by":"cc/example-holder","lease_expires_at":"2027-11-20T10:00:00.000000000Z"`
	twRowLapsed   = `,"status":"in_progress","claimed_by":"cc/example-holder","lease_expires_at":"2026-11-20T09:59:00.000000000Z"`
	twRowDone     = `,"status":"done"`
	twRowDropped  = `,"status":"dropped"`
	twRowGateUp   = `,"status":"open","gate":{"who":"` + twSecretWho + `","what":"` + twSecretWhat + `","open":true}`
	twRowGateDown = `,"status":"open","gate":{"who":"` + twSecretWho + `","what":"` + twSecretWhat + `","open":false,` +
		`"cleared_at":"2026-11-20T10:00:05.000000000Z","cleared_by":"console","note":"` + twSecretNote + `"}`
	twRowBlocked = `,"status":"open","depends_on":["01KBLOCKBLOCKBLOCKBLOCKBLO"]`
	twRowFenced  = `,"status":"open","plan":"example-plan","depends_on_withheld":1`
)

// twAnswer is one tasks_list id answer holding the task with row's fields.
func twAnswer(row string) string {
	return `{"project":"example-app","tasks":[{"id":"` + twID + `","title":"` + twSecretTitle + `","body":"` +
		twSecretBody + `","project":"example-app","created_by":"cc/example-maker"` + row + `}]}`
}

// twScript plays a task's rows in turn, one per tasks_list call, keeping the
// last; each call after the first moves the clock 10s.
type twScript struct {
	mu    sync.Mutex
	rows  []string
	calls int
	clock time.Time
	// noticeFrom is the call from which the daemon says a notice waits for
	// the wait's session (1: the first); 0, never.
	noticeFrom int
	// withheld is whether it says that it does not tell.
	withheld bool
}

func newTWScript(rows ...string) *twScript { return &twScript{rows: rows, clock: twT0} }

func (s *twScript) list(map[string]any) toolReply {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls > 0 {
		s.clock = s.clock.Add(10 * time.Second)
	}
	s.calls++
	row := s.rows[0]
	if len(s.rows) > 1 {
		s.rows = s.rows[1:]
	}
	reply := toolReply{text: twAnswer(row)}
	if s.noticeFrom > 0 && s.calls >= s.noticeFrom {
		reply.meta = map[string]any{pendingNoticesMetaKey: 2}
	}
	if s.withheld {
		reply.meta = map[string]any{seamCLIMetaKey: true, noticesWithheldMetaKey: true}
	}
	return reply
}

func (s *twScript) now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clock
}

func (s *twScript) polls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// twFastPolls lets a test poll every millisecond.
func twFastPolls(t *testing.T) {
	t.Helper()
	prev := twIntervalFloor
	twIntervalFloor = time.Millisecond
	t.Cleanup(func() { twIntervalFloor = prev })
}

// twRun runs seam task wait against fx, its clock the script's.
func twRun(fx *daemonFixture, s *twScript, args ...string) (string, string, int) {
	e, out, errb := fx.env()
	e.now = s.now
	code := dispatch(context.Background(), e, append([]string{"task", "wait", twID, "--interval", "1ms"}, args...))
	return out.String(), errb.String(), code
}

// Each state wakes the wait with its own word, once a later read shows it,
// and the line names the task, the wake, the status and the seconds waited.
func TestTaskWait_EachStateWakesWithItsWord(t *testing.T) {
	twFastPolls(t)
	for _, tc := range []struct {
		state  string
		until  []string // nil: the default
		rows   []string
		status string
		secs   int
	}{
		{"done", nil, []string{twRowOpen, twRowLive, twRowDone}, "done", 20},
		{"dropped", nil, []string{twRowOpen, twRowDropped}, "dropped", 10},
		{"gated", nil, []string{twRowOpen, twRowOpen, twRowGateUp}, "open", 20},
		{"gate-cleared", []string{"--until", "gate-cleared"}, []string{twRowGateUp, twRowGateDown}, "open", 10},
		{"released", nil, []string{twRowLive, twRowLive, twRowOpen}, "open", 20},
		{"claimed", []string{"--until", "claimed"}, []string{twRowOpen, twRowLive}, "in_progress", 10},
		{"lapsed", nil, []string{twRowLive, twRowLapsed}, "in_progress", 10},
		{"ready", []string{"--until", "ready"}, []string{twRowGateUp, twRowOpen}, "open", 10},
	} {
		t.Run(tc.state, func(t *testing.T) {
			s := newTWScript(tc.rows...)
			fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
			stdout, stderr, code := twRun(fx, s, tc.until...)
			require.Equal(t, 0, code, stderr)
			require.Equal(t, fmt.Sprintf("seam task wait: task %s: %s; status %s; %ds\n", twID, tc.state, tc.status, tc.secs), stdout)
			require.Empty(t, stderr)
			require.Equal(t, len(tc.rows), s.polls(), "it wakes at the first read that shows the state")
		})
	}
}

// A notice waiting for the wait's session wakes it by default, by its own
// word, with a line on stderr that says where to read it and never what it
// says; a state of the task read at the same time wins, and a wait whose
// --until leaves notice out keeps waiting.
func TestTaskWait_ANoticeWakesTheWait(t *testing.T) {
	twFastPolls(t)
	t.Run("by default", func(t *testing.T) {
		s := newTWScript(twRowLive)
		s.noticeFrom = 3
		fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
		stdout, stderr, code := twRun(fx, s)
		require.Equal(t, 0, code, stderr)
		require.Equal(t, fmt.Sprintf("seam task wait: task %s: notice; status in_progress; 20s\n", twID), stdout)
		require.Equal(t, "seam task wait: a notice waits for this session; your next Seamless tool call shows it\n", stderr)
		require.Equal(t, 3, s.polls())
	})
	t.Run("the task's state wins", func(t *testing.T) {
		s := newTWScript(twRowLive, twRowDone)
		s.noticeFrom = 2
		fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
		stdout, stderr, code := twRun(fx, s)
		require.Equal(t, 0, code, stderr)
		require.Contains(t, stdout, ": done; status done; ")
		require.Empty(t, stderr)
	})
	t.Run("asked for by name", func(t *testing.T) {
		s := newTWScript(twRowGateUp, twRowGateUp, twRowGateDown)
		s.noticeFrom = 2
		fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
		stdout, _, code := twRun(fx, s, "--until", "gate-cleared,notice")
		require.Equal(t, 0, code)
		require.Contains(t, stdout, ": notice; status open; 10s")
	})
	t.Run("left out", func(t *testing.T) {
		s := newTWScript(twRowGateUp, twRowGateUp, twRowGateDown)
		s.noticeFrom = 1
		fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
		stdout, stderr, code := twRun(fx, s, "--until", "gate-cleared")
		require.Equal(t, 0, code, stderr)
		require.Contains(t, stdout, ": gate-cleared; status open; 20s")
		require.Empty(t, stderr)
	})
}

// A wait the daemon does not tell what waits for its session: asked for by
// name, notice ends it at once with the reason and what to do; as one of the
// defaults, it is said once and the task's own states still wake the wait. A
// state true already is the answer either way.
func TestTaskWait_WithheldNoticesAreSaid(t *testing.T) {
	twFastPolls(t)
	run := func(t *testing.T, rows []string, args ...string) (*twScript, string, string, int) {
		s := newTWScript(rows...)
		s.withheld = true
		fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
		stdout, stderr, code := twRun(fx, s, append([]string{"--session", "cc/other", "--timeout", "5s"}, args...)...)
		return s, stdout, stderr, code
	}
	for _, until := range []string{"notice", "gate-cleared,notice"} {
		s, stdout, stderr, code := run(t, []string{twRowGateUp}, "--until", until)
		require.Equal(t, 1, code, until)
		require.Empty(t, stdout)
		require.Equal(t, 1, s.polls(), "it ends at once")
		require.Contains(t, stderr, "seam task wait would never wake for what waits for session cc/other")
		require.Contains(t, stderr, "leave --session off")
		require.Contains(t, stderr, "board_read")
	}

	s, stdout, stderr, code := run(t, []string{twRowLive, twRowLive, twRowDone})
	require.Equal(t, 0, code, stderr)
	require.Contains(t, stdout, ": done; status done; 20s")
	require.Equal(t, 3, s.polls())
	require.Equal(t, 1, strings.Count(stderr, "would never wake for what waits for session cc/other"), "said once: %s", stderr)
	require.Contains(t, stderr, "; waiting for the task's own states\n")

	_, stdout, stderr, code = run(t, []string{twRowGateDown}, "--until", "gate-cleared,notice")
	require.Equal(t, 0, code, stderr)
	require.Contains(t, stdout, ": gate-cleared; ")
	require.Empty(t, stderr)

	_, stdout, stderr, code = run(t, []string{twRowGateUp, twRowGateDown}, "--until", "gate-cleared")
	require.Equal(t, 0, code, stderr)
	require.Contains(t, stdout, ": gate-cleared; ")
	require.Empty(t, stderr, "a wait that does not ask for notices is not told of them")
}

// A count the daemon did not send as a whole positive number is no notice.
func TestPendingNotices_ReadsOnlyAWholeCount(t *testing.T) {
	for _, tc := range []struct {
		meta map[string]any
		want int
	}{
		{nil, 0},
		{map[string]any{pendingNoticesMetaKey: float64(3)}, 3},
		{map[string]any{pendingNoticesMetaKey: float64(0)}, 0},
		{map[string]any{pendingNoticesMetaKey: float64(-1)}, 0},
		{map[string]any{pendingNoticesMetaKey: 1.5}, 0},
		{map[string]any{pendingNoticesMetaKey: "2"}, 0},
		{map[string]any{"other": float64(2)}, 0},
	} {
		res := mcp.NewToolResultText("{}")
		if tc.meta != nil {
			res.Meta = mcp.NewMetaFromMap(tc.meta)
		}
		require.Equal(t, tc.want, pendingNotices(res), "%v", tc.meta)
	}
	require.Zero(t, pendingNotices(nil))
}

// The first read is the baseline: a state already true returns at once, after
// one call. released is the exception by its nature: a row cannot say a claim
// ended before the wait began.
func TestTaskWait_AStateTrueAtTheStartReturnsAtOnce(t *testing.T) {
	twFastPolls(t)
	for name, tc := range map[string]struct {
		row, want string
		until     []string
	}{
		"done":    {twRowDone, "done; status done; 0s", nil},
		"gated":   {twRowGateUp, "gated; status open; 0s", nil},
		"lapsed":  {twRowLapsed, "lapsed; status in_progress; 0s", nil},
		"claimed": {twRowLive, "claimed; status in_progress; 0s", []string{"--until", "claimed,done"}},
		"cleared": {twRowGateDown, "gate-cleared; status open; 0s", []string{"--until", "gate-cleared"}},
		"ready":   {twRowOpen, "ready; status open; 0s", []string{"--until", "ready"}},
		"held":    {twRowLive, "claimed; status in_progress; 0s", []string{"--until", "ready,claimed"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTWScript(tc.row)
			fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
			stdout, stderr, code := twRun(fx, s, tc.until...)
			require.Equal(t, 0, code, stderr)
			require.Equal(t, "seam task wait: task "+twID+": "+tc.want+"\n", stdout)
			require.Equal(t, 1, s.polls())
		})
	}

	s := newTWScript(twRowOpen)
	fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
	_, _, code := twRun(fx, s, "--until", "released", "--timeout", "30ms")
	require.Equal(t, twExitTimeout, code, "an open task never claimed was not released")
}

// twTimeoutSeconds are the waited seconds a --timeout line may report once
// the script has answered polls calls. The real deadline can fire while a
// poll is in flight, and that poll may reach the script, moving its clock,
// only after the line is printed: then the line counts one poll fewer.
func twTimeoutSeconds(polls int) []int { return []int{10 * (polls - 1), 10 * (polls - 2)} }

// --timeout ends the wait with exit 124 and the line, which says timeout and
// the last status read; --json says the same as an object. The timeout leaves
// room for several polls under a loaded -race run: at 40 ms a poll sometimes
// took the whole of it.
func TestTaskWait_TimeoutExits124(t *testing.T) {
	twFastPolls(t)
	s := newTWScript(twRowOpen)
	fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
	stdout, stderr, code := twRun(fx, s, "--timeout", "500ms")
	require.Equal(t, twExitTimeout, code, stderr)
	require.Greater(t, s.polls(), 1, "it kept asking until the deadline")
	var lines []string
	for _, secs := range twTimeoutSeconds(s.polls()) {
		lines = append(lines, fmt.Sprintf("seam task wait: task %s: timeout; status open; %ds\n", twID, secs))
	}
	require.Contains(t, lines, stdout)
	require.Contains(t, stderr, "error: timed out after 500ms waiting for task "+twID)

	s = newTWScript(twRowLive)
	fx = newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
	stdout, _, code = twRun(fx, s, "--timeout", "500ms", "--until", "done", "--json")
	require.Equal(t, twExitTimeout, code)
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(stdout), &got), stdout)
	var secs []any
	for _, n := range twTimeoutSeconds(s.polls()) {
		secs = append(secs, float64(n))
	}
	require.Contains(t, secs, got["waited_seconds"])
	delete(got, "waited_seconds")
	require.Equal(t, map[string]any{"id": twID, "wake": "timeout", "status": "in_progress", "gate": "none", "claimed": true}, got)
}

// A task the connection may not read (or none at all) is refused by the
// first call, and the wait ends there with exit 1: no retry, nothing on stdout.
func TestTaskWait_AnUnreadableTaskEndsAfterOneCall(t *testing.T) {
	twFastPolls(t)
	fx := newDaemonFixture(t, map[string]toolFunc{
		"tasks_list": func(map[string]any) toolReply {
			return toolReply{text: `tasks_list: project example-vault is confidential: bind to it to read it`, isError: true}
		},
	}, nil, "")
	stdout, stderr, code := fx.run(t, "task", "wait", twID)
	require.Equal(t, 1, code)
	require.Empty(t, stdout)
	require.Contains(t, stderr, "project example-vault is confidential")
	require.Equal(t, 1, fx.callCount(), "refused once, never asked again")
}

// A daemon that goes away mid-wait (an update's restart) is dialed again
// until it is back, and the wait goes on to its wake. The outage is said on
// stderr, once.
func TestTaskWait_RidesOutADaemonRestart(t *testing.T) {
	twFastPolls(t)
	s := newTWScript(twRowOpen, twRowDone)
	fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")

	// The daemon serves the baseline and then stops listening: that answer
	// closes its connection, and no new one is taken until the retry's second
	// wait brings a new daemon up at the same address.
	addr := deadAddr(t)
	var calls atomic.Int32
	var mu sync.Mutex
	var ln net.Listener
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		r.Body = io.NopCloser(bytes.NewReader(body))
		if !bytes.Contains(body, []byte(`"tools/call"`)) || calls.Add(1) > 1 {
			fx.mux.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Connection", "close")
		fx.mux.ServeHTTP(w, r)
		mu.Lock()
		defer mu.Unlock()
		require.NoError(t, ln.Close())
	})
	srv := serveAt(t, addr, handler)
	mu.Lock()
	ln = srv.Listener
	mu.Unlock()
	clk := &fakeClock{t: twT0, onWait: func(n int) {
		if n == 2 {
			serveAt(t, addr, fx.mux)
		}
	}}
	prev := twNewRetry
	twNewRetry = clk.policy
	t.Cleanup(func() { twNewRetry = prev })

	cfg := fx.config()
	cfg.Addr = addr
	e, out, errb := stubEnv()
	e.now = s.now
	e.dial = func(ctx context.Context) (*mcpclient.Client, config.Config, error) { return dialWith(ctx, cfg) }
	code := dispatch(context.Background(), e, []string{"task", "wait", twID, "--interval", "1ms"})
	require.Equal(t, 0, code, errb.String())
	require.Equal(t, "seam task wait: task "+twID+": done; status done; 10s\n", out.String())
	require.Equal(t, "seam task wait: seamlessd is not answering; dialing it again for up to 30s\n", errb.String())
	require.Len(t, clk.recorded(), 2, "refused twice while the port was closed")
	require.Equal(t, 2, s.polls(), "the baseline, then one read from the new daemon")
}

// A daemon that stays down past the budget ends the wait with exit 1, naming
// how long it did not answer. The wait asks for the bridge's 30s; the test
// spends 2s of the fake clock, since a refused dial on Windows takes real
// seconds each.
func TestTaskWait_ADaemonThatStaysDownEndsTheWait(t *testing.T) {
	clk := &fakeClock{t: twT0}
	var asked time.Duration
	prev := twNewRetry
	twNewRetry = func(budget time.Duration) *dialRetry {
		asked = budget
		return clk.policy(2 * time.Second)
	}
	t.Cleanup(func() { twNewRetry = prev })
	cfg := config.Defaults()
	cfg.Addr = deadAddr(t)
	cfg.MCP.APIKey = "fixture-key"
	e, out, errb := stubEnv()
	e.dial = func(ctx context.Context) (*mcpclient.Client, config.Config, error) { return dialWith(ctx, cfg) }
	code := dispatch(context.Background(), e, []string{"task", "wait", twID})
	require.Equal(t, 1, code)
	require.Empty(t, out.String())
	require.Equal(t, 30*time.Second, asked)
	require.Contains(t, errb.String(), "error: seamlessd did not answer for 2s")
	require.Equal(t, 2*time.Second, clk.waited(), "the whole budget, and no more")
}

// Nothing a wait prints carries a task's title or body, or its gate's who,
// what or note: the line and --json carry ids, states and times only.
func TestTaskWait_PrintsNoContent(t *testing.T) {
	twFastPolls(t)
	for _, args := range [][]string{nil, {"--json"}} {
		s := newTWScript(twRowGateUp, twRowGateDown, twRowDone)
		fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
		stdout, stderr, code := twRun(fx, s, append([]string{"--until", "gate-cleared"}, args...)...)
		require.Equal(t, 0, code, stderr)
		for _, secret := range []string{twSecretTitle, twSecretBody, twSecretWho, twSecretWhat, twSecretNote, "cc/example-holder"} {
			require.NotContains(t, stdout+stderr, secret)
		}
		if len(args) == 0 {
			require.Equal(t, "seam task wait: task "+twID+": gate-cleared; status open; 10s\n", stdout)
			continue
		}
		var got map[string]any
		require.NoError(t, json.Unmarshal([]byte(stdout), &got))
		require.Equal(t, map[string]any{"id": twID, "wake": "gate-cleared", "status": "open", "gate": "cleared",
			"claimed": false, "waited_seconds": float64(10)}, got)
		require.True(t, strings.HasSuffix(stdout, "}\n"), "one object, one line")
	}
}

// --start-within wakes not-started when the task is still open and no claim
// was seen by then; a task someone claimed is not "not started", even once
// released, and --start-within 0 never wakes.
func TestTaskWait_StartWithin(t *testing.T) {
	twFastPolls(t)
	s := newTWScript(twRowOpen)
	fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
	stdout, stderr, code := twRun(fx, s, "--start-within", "20ms", "--timeout", "10s")
	require.Equal(t, 0, code, stderr)
	require.Contains(t, stdout, ": not-started; status open; ")

	s = newTWScript(twRowLive, twRowOpen)
	fx = newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
	_, _, code = twRun(fx, s, "--until", "done", "--start-within", "10ms", "--timeout", "80ms")
	require.Equal(t, twExitTimeout, code, "a claim was seen: the task was started")

	s = newTWScript(twRowOpen)
	fx = newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
	_, _, code = twRun(fx, s, "--start-within", "0", "--timeout", "60ms")
	require.Equal(t, twExitTimeout, code, "0 is never")
}

// ready is read from the row while the row settles it (no blocker), and from
// tasks_ready's agent queue for the task's own project and plan when the task
// has blockers, withheld ones included: the queue lists the task once its
// blockers close, and names none it may not.
func TestTaskWait_ReadyFromTheRowElseTheQueue(t *testing.T) {
	twFastPolls(t)
	var mu sync.Mutex
	queued := false
	var readyArgs []map[string]any
	s := newTWScript(twRowFenced)
	fx := newDaemonFixture(t, map[string]toolFunc{
		"tasks_list": func(a map[string]any) toolReply {
			r := s.list(a)
			if s.polls() == 3 {
				mu.Lock()
				queued = true
				mu.Unlock()
			}
			return r
		},
		"tasks_ready": func(a map[string]any) toolReply {
			mu.Lock()
			defer mu.Unlock()
			readyArgs = append(readyArgs, a)
			if queued {
				return toolReply{text: `{"project":"example-app","ready":[{"id":"` + twID + `","title":"` + twSecretTitle +
					`","status":"open"}],"omitted":{"blocked":0,"gated":0,"gates":0}}`}
			}
			return toolReply{text: `{"project":"example-app","ready":[],"omitted":{"blocked":1,"gated":0,"gates":0}}`}
		},
	}, nil, "")
	stdout, stderr, code := twRun(fx, s, "--until", "ready", "--session", "cc/example-agent")
	require.Equal(t, 0, code, stderr)
	require.Equal(t, "seam task wait: task "+twID+": ready; status open; 20s\n", stdout)
	require.Len(t, readyArgs, 3, "the queue is asked once per read")
	for _, a := range readyArgs {
		require.Equal(t, map[string]any{"project": "example-app", "plan": "example-plan", "agent": true,
			"session": "cc/example-agent"}, a)
	}
	for _, c := range fx.lqCalls() {
		require.Equal(t, "cc/example-agent", c.args["session"], c.name)
	}

	// A global task's queue is named global, never left to the session's
	// project; a task the row says is not ready asks no queue.
	readyArgs = nil
	s = newTWScript(strings.Replace(twRowBlocked, `"status":"open"`, `"status":"open","project":""`, 1), twRowDone)
	fx2 := newDaemonFixture(t, map[string]toolFunc{
		"tasks_list": func(a map[string]any) toolReply {
			r := s.list(a)
			r.text = strings.Replace(r.text, `"project":"example-app","created_by"`, `"created_by"`, 1)
			return r
		},
		"tasks_ready": func(a map[string]any) toolReply {
			mu.Lock()
			defer mu.Unlock()
			readyArgs = append(readyArgs, a)
			return toolReply{text: `{"project":"","ready":[]}`}
		},
	}, nil, "")
	stdout, stderr, code = twRun(fx2, s, "--until", "ready,done")
	require.Equal(t, 0, code, stderr)
	require.Contains(t, stdout, ": done; status done; 10s")
	require.Len(t, readyArgs, 1, "the done row settles ready without the queue")
	require.Equal(t, "global", readyArgs[0]["project"])

	for _, row := range []string{twRowGateUp, twRowLive, `,"status":"open","kind":"gate","gate":{"who":"x","what":"y","open":false}`} {
		readyArgs = nil
		s = newTWScript(row)
		fx3 := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list, "tasks_ready": func(a map[string]any) toolReply {
			readyArgs = append(readyArgs, a)
			return toolReply{text: `{"ready":[]}`}
		}}, nil, "")
		_, _, code = twRun(fx3, s, "--until", "ready", "--timeout", "20ms")
		require.Equal(t, twExitTimeout, code, row)
		require.Empty(t, readyArgs, "%s: the row alone says not ready", row)
	}
}

func TestTaskWait_FlagRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"an unknown state", []string{"--until", "done,finished"}, `unknown state "finished": valid states are done, dropped, gated, gate-cleared, released, claimed, lapsed, ready`},
		{"no state", []string{"--until", ","}, "name at least one state"},
		{"a fast interval", []string{"--interval", "1s"}, "must be a duration of at least 2s"},
		{"a zero timeout", []string{"--timeout", "0s"}, "must be a positive duration"},
		{"a negative start", []string{"--start-within", "-1m"}, "must be 0 (never) or a positive duration"},
		{"a start that is no duration", []string{"--start-within", "soon"}, "must be 0 (never) or a positive duration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, errb := stubEnv()
			require.Equal(t, 2, dispatch(context.Background(), e, append([]string{"task", "wait", twID}, tc.args...)), errb.String())
			require.Contains(t, errb.String(), tc.want)
			require.Contains(t, errb.String(), "usage: seam task wait")
		})
	}
	e, _, errb := stubEnv()
	require.Equal(t, 2, dispatch(context.Background(), e, []string{"task", "wait"}))
	require.Contains(t, errb.String(), "missing argument: seam task wait requires <id>")
}

// The defaults the docs state.
func TestTaskWait_Defaults(t *testing.T) {
	p, err := parse(commands(), []string{"task", "wait", twID})
	require.NoError(t, err)
	o := p.opts.(*taskWaitOpts)
	require.Equal(t, []string{"done", "dropped", "gated", "released", "lapsed", "notice"}, *o.until)
	require.Equal(t, 4*time.Hour, *o.timeout)
	require.Equal(t, 15*time.Minute, *o.startWithin)
	require.Equal(t, 30*time.Second, *o.interval)
	require.False(t, *o.asJSON)

	p, err = parse(commands(), []string{"task", "wait", twID, "--start-within", "0", "--until", "ready, claimed,ready"})
	require.NoError(t, err)
	o = p.opts.(*taskWaitOpts)
	require.Zero(t, *o.startWithin, "0 is never")
	require.Equal(t, []string{"ready", "claimed"}, *o.until, "trimmed, each once")
}
