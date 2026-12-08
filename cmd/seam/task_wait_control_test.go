package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// seam task wait from a connection that reads the task through a restricted
// account's control view (plan family-fences-board-warrants, FF5): the
// answer is the fixed metadata row -- no title, no claim, the plan as an
// opaque plan_ref -- and the wait wakes on its status and its gate, prints
// the id and the status, and never a gate's words.

const twPlanRef = "0123456789abcdef0123456789abcdef"

// twControlAnswer is a control view's tasks_list id answer: status, the gate
// as the row always carries it (who "" for none), and deps.
func twControlAnswer(status, who string, open bool, approval string, deps ...string) string {
	what := ""
	if who != "" {
		what = twSecretWhat
	}
	quoted := make([]string, len(deps))
	for i, d := range deps {
		quoted[i] = `"` + d + `"`
	}
	return `{"project":"example-co-vault","tasks":[{"id":"` + twID + `","status":"` + status + `",` +
		`"gate":{"open":` + fmt.Sprint(open) + `,"who":"` + who + `","what":"` + what + `","decision":"","ready_when":""},` +
		`"depends_on":[` + strings.Join(quoted, ",") + `],"updated_at":"2026-12-08T10:00:00.000000000Z",` +
		`"approval":{"state":"` + approval + `","hash":""},"plan_ref":"` + twPlanRef + `",` +
		`"withheld":{"fields":["title","body","plan","claimed_by","created_by","commits"],"reason":"control view"}}]}`
}

// twControlScript plays control answers in turn, keeping the last.
type twControlScript struct {
	mu      sync.Mutex
	answers []string
	calls   int
}

func (s *twControlScript) list(map[string]any) toolReply {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	a := s.answers[0]
	if len(s.answers) > 1 {
		s.answers = s.answers[1:]
	}
	return toolReply{text: a}
}

func twControlRun(fx *daemonFixture, args ...string) (string, string, int) {
	e, out, errb := fx.env()
	code := dispatch(context.Background(), e, append([]string{"task", "wait", twID, "--interval", "1ms"}, args...))
	return out.String(), errb.String(), code
}

func TestTaskWait_AControlViewRow(t *testing.T) {
	twFastPolls(t)
	t.Run("status and gate wake it", func(t *testing.T) {
		s := &twControlScript{answers: []string{
			twControlAnswer("open", "", false, "native"),
			twControlAnswer("open", twSecretWho, true, "native"),
		}}
		fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
		stdout, stderr, code := twControlRun(fx)
		require.Equal(t, 0, code, stderr)
		require.True(t, strings.HasPrefix(stdout, "seam task wait: task "+twID+": gated; status open; "), stdout)
		require.NotContains(t, stdout+stderr, twSecretWho)
		require.NotContains(t, stdout+stderr, twSecretWhat)

		s = &twControlScript{answers: []string{
			twControlAnswer("open", twSecretWho, true, "native"),
			twControlAnswer("open", twSecretWho, false, "native"),
		}}
		fx = newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
		stdout, stderr, code = twControlRun(fx, "--until", "gate-cleared")
		require.Equal(t, 0, code, stderr)
		require.Contains(t, stdout, ": gate-cleared; status open; ")

		s = &twControlScript{answers: []string{twControlAnswer("open", "", false, "proposed"),
			twControlAnswer("dropped", "", false, "proposed")}}
		fx = newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
		stdout, stderr, code = twControlRun(fx)
		require.Equal(t, 0, code, stderr)
		require.Contains(t, stdout, ": dropped; status dropped; ")
		require.Equal(t, 2, s.calls, "an empty gate is no gate")
	})

	t.Run("ready asks the control view's queue by its plan_ref", func(t *testing.T) {
		s := &twControlScript{answers: []string{
			twControlAnswer("open", "", false, "proposed", "01KBLOCKBLOCKBLOCKBLOCKBLO"),
			twControlAnswer("open", "", false, "approved", "01KBLOCKBLOCKBLOCKBLOCKBLO"),
		}}
		var asked []map[string]any
		var mu sync.Mutex
		fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list, "tasks_ready": func(a map[string]any) toolReply {
			mu.Lock()
			asked = append(asked, a)
			mu.Unlock()
			return toolReply{text: `{"project":"example-co-vault","ready":[{"id":"` + twID + `"}]}`}
		}}, nil, "")
		stdout, stderr, code := twControlRun(fx, "--until", "ready")
		require.Equal(t, 0, code, stderr)
		require.Contains(t, stdout, ": ready; status open; ")
		mu.Lock()
		defer mu.Unlock()
		require.Len(t, asked, 1, "a proposed task is never ready: the queue is asked once it is approved")
		require.Equal(t, "example-co-vault", asked[0]["project"], "the answer names the project the row does not")
		require.Equal(t, twPlanRef, asked[0]["plan"])
	})

	t.Run("a claim state alone is refused", func(t *testing.T) {
		s := &twControlScript{answers: []string{twControlAnswer("in_progress", "", false, "native")}}
		fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": s.list}, nil, "")
		stdout, stderr, code := twControlRun(fx, "--until", "claimed,lapsed")
		require.Equal(t, 1, code)
		require.Empty(t, stdout)
		require.Contains(t, stderr, "metadata only")
		require.Equal(t, 1, s.calls)
	})
}
