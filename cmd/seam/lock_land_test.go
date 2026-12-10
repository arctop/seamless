//go:build !windows

package main

import (
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// llLockJSON is LOCK app main with a landing queue of queued entries.
func llLockJSON(queued int) string {
	return fmt.Sprintf(`{"id":"01KLOCKLOCKLOCKLOCKLOCKLOC","kind":"repo","title":"LOCK app main","label":"app main",`+
		`"name":"main","refs":["refs/heads/main"],"state":"active","held":true,"waiting":0,"aliases":[],"projects":[],`+
		`"landing":{"queued":%d,"in_batch":0}}`, queued)
}

// llEntryJSON is an entry in state, with extra fields.
func llEntryJSON(state, extra string) string {
	return `{"id":"01KENTRYENTRYENTRYENTRYENT","lock":"01KLOCKLOCKLOCKLOCKLOCKLOC","state":"` + state +
		`","ref":"refs/heads/land/t1","tip":"` + strings.Repeat("a", 40) + `","base":"` + strings.Repeat("0", 40) +
		`","submitter_session":"cc/alice"` + extra + `}`
}

// llFixture serves locks_land with answer, which sees each call's arguments.
func llFixture(t *testing.T, answer func(n int64, args map[string]any) toolReply) *daemonFixture {
	t.Helper()
	var n atomic.Int64
	return newDaemonFixture(t, map[string]toolFunc{
		"locks_land": func(args map[string]any) toolReply { return answer(n.Add(1), args) },
	}, nil, "")
}

// A submit names the change's ref by its task, its tip and its base, and
// says where the entry stands; without a base, or a ref or a task, it asks
// for one and calls nothing.
func TestLockSubmit(t *testing.T) {
	fx := llFixture(t, func(_ int64, _ map[string]any) toolReply {
		return toolReply{text: `{"lock":` + llLockJSON(1) + `,"entry":` + llEntryJSON("queued", `,"position":1`) + `,"resubmitted":false}`}
	})
	tip, base := strings.Repeat("a", 40), strings.Repeat("0", 40)
	stdout, stderr, code := lrRun(t, fx, nil, "lock", "submit", "--id", "01KLOCKLOCKLOCKLOCKLOCKLOC", "--task", "t1",
		"--tip", tip, "--base", base)
	require.Equal(t, 0, code, stderr)
	require.Equal(t, "submitted refs/heads/land/t1 @ aaaaaaaaaaaa to the landing queue of LOCK app main: entry "+
		"01KENTRYENTRYENTRYENTRYENT, number 1 (wait for it with seam lock wait-entry 01KENTRYENTRYENTRYENTRYENT)\n", stdout)
	calls := fx.lqCalls()
	require.Len(t, calls, 1)
	require.Equal(t, map[string]any{"action": "submit", "id": "01KLOCKLOCKLOCKLOCKLOCKLOC", "task": "t1",
		"ref": "refs/heads/land/t1", "tip": tip, "base": base}, calls[0].args)

	_, stderr, code = lrRun(t, fx, nil, "lock", "submit", "--id", "x", "--task", "t1", "--tip", tip)
	require.Equal(t, 1, code)
	require.Contains(t, stderr, "--base is required")
	_, stderr, code = lrRun(t, fx, nil, "lock", "submit", "--id", "x", "--tip", tip, "--base", base)
	require.Equal(t, 1, code)
	require.Contains(t, stderr, "name the change's ref with --ref, or its task with --task")
	require.Len(t, fx.lqCalls(), 1, "nothing called")
}

// A take inside a `seam lock run` that started a session of its own acts as
// that session, the lock's holder; settle takes exactly one outcome.
func TestLockTakeAndSettle(t *testing.T) {
	fx := llFixture(t, func(_ int64, args map[string]any) toolReply {
		if args["action"] == "take" {
			return toolReply{text: `{"lock":` + llLockJSON(0) + `,"taken":1,"batch":[` + llEntryJSON("in_batch", "") + `]}`}
		}
		return toolReply{text: `{"lock":` + llLockJSON(0) + `,"entries":[` +
			llEntryJSON("landed", `,"landed_sha":"`+strings.Repeat("1", 40)+`"`) + `]}`}
	})
	held := map[string]string{lrHeldEnv: fmt.Sprintf("01KLOCKLOCKLOCKLOCKLOCKLOC:%d:01KRUNSESSIONRUNSESSIONRUN", os.Getppid())}
	stdout, stderr, code := lrRun(t, fx, held, "lock", "take", "--id", "01KLOCKLOCKLOCKLOCKLOCKLOC", "--max", "4")
	require.Equal(t, 0, code, stderr)
	require.Equal(t, "took 1 into your batch of 1 on LOCK app main\n01KENTRYENTRYENTRYENTRYENT  refs/heads/land/t1  tip "+
		strings.Repeat("a", 40)+"  base "+strings.Repeat("0", 40)+"\n", stdout)
	require.Equal(t, map[string]any{"action": "take", "id": "01KLOCKLOCKLOCKLOCKLOCKLOC", "max": float64(4),
		"session_id": "01KRUNSESSIONRUNSESSIONRUN"}, fx.lqCalls()[0].args)

	_, stderr, code = lrRun(t, fx, nil, "lock", "settle", "01KENTRYENTRYENTRYENTRYENT")
	require.Equal(t, 1, code)
	require.Contains(t, stderr, "settle with one of --landed SHA, --ejected REASON or --requeue")
	_, _, code = lrRun(t, fx, nil, "lock", "settle", "--requeue", "--ejected", "conflict", "01KENTRYENTRYENTRYENTRYENT")
	require.Equal(t, 1, code)

	stdout, stderr, code = lrRun(t, fx, nil, "lock", "settle", "--landed", strings.Repeat("1", 40), "01KENTRYENTRYENTRYENTRYENT")
	require.Equal(t, 0, code, stderr)
	require.Equal(t, "01KENTRYENTRYENTRYENTRYENT  landed as 111111111111  refs/heads/land/t1 @ aaaaaaaaaaaa  by cc/alice\n", stdout)
	calls := fx.lqCalls()
	require.Equal(t, map[string]any{"action": "settle", "entries": []any{"01KENTRYENTRYENTRYENTRYENT"}, "outcome": "landed",
		"landed_sha": strings.Repeat("1", 40)}, calls[len(calls)-1].args)
}

// wait-entry polls the entry until it settles: exit 0 landed, 1 ejected, 124
// when its timeout runs out, 75 when the queue itself fails.
func TestLockWaitEntry(t *testing.T) {
	lqFastRetry(t)
	settles := func(final string) func(int64, map[string]any) toolReply {
		return func(n int64, _ map[string]any) toolReply {
			switch n {
			case 1:
				return toolReply{text: `{"lock":` + llLockJSON(1) + `,"entry":` + llEntryJSON("queued", `,"position":2`) + `}`}
			case 2:
				return toolReply{text: `{"lock":` + llLockJSON(0) + `,"entry":` + llEntryJSON("in_batch", "") + `}`}
			}
			return toolReply{text: `{"lock":` + llLockJSON(0) + `,"entry":` + final + `}`}
		}
	}
	fx := llFixture(t, settles(llEntryJSON("landed", `,"landed_sha":"`+strings.Repeat("1", 40)+`"`)))
	stdout, stderr, code := lrRun(t, fx, nil, "lock", "wait-entry", "01KENTRYENTRYENTRYENTRYENT")
	require.Equal(t, 0, code, stderr)
	require.Contains(t, stdout, "landed as 111111111111")
	require.Contains(t, stderr, "seam lock wait-entry: 01KENTRYENTRYENTRYENTRYENT  queued #2")
	require.Contains(t, stderr, "seam lock wait-entry: 01KENTRYENTRYENTRYENTRYENT  in batch")
	require.Equal(t, map[string]any{"action": "show", "entry": "01KENTRYENTRYENTRYENTRYENT"}, fx.lqCalls()[0].args)

	fx = llFixture(t, settles(llEntryJSON("ejected", `,"reason":"conflict"`)))
	stdout, stderr, code = lrRun(t, fx, nil, "lock", "wait-entry", "01KENTRYENTRYENTRYENTRYENT")
	require.Equal(t, llExitEjected, code, stderr)
	require.Contains(t, stdout, "ejected (conflict)")
	require.NotContains(t, stderr, "error:", "the line says it; nothing more")

	fx = llFixture(t, func(int64, map[string]any) toolReply {
		return toolReply{text: `{"lock":` + llLockJSON(1) + `,"entry":` + llEntryJSON("queued", `,"position":1`) + `}`}
	})
	_, stderr, code = lrRun(t, fx, nil, "lock", "wait-entry", "--timeout", "50ms", "01KENTRYENTRYENTRYENTRYENT")
	require.Equal(t, twExitTimeout, code)
	require.Contains(t, stderr, "seam lock wait-entry: timed out after 50ms waiting for entry 01KENTRYENTRYENTRYENTRYENT")

	fx = llFixture(t, func(int64, map[string]any) toolReply {
		return toolReply{text: "locks_land: landing entry not found: no entry with id \"x\"", isError: true}
	})
	_, stderr, code = lrRun(t, fx, nil, "lock", "wait-entry", "x")
	require.Equal(t, lrExitLock, code)
	require.True(t, strings.HasPrefix(stderr, "seam lock wait-entry: "), stderr)
	require.Contains(t, stderr, "no entry with id")
}

// The landing commands' synopses are the specs' own.
func TestLockLand_Synopses(t *testing.T) {
	require.Equal(t, "seam lock submit [--base SHA] [--cwd DIR] [--id ID] [--json] [--name NAME] [--ref REF] [--session NAME] "+
		"[--task ID] [--tip SHA]", synopsis(lockSubmitCmd))
	require.Equal(t, "seam lock take [--cwd DIR] [--id ID] [--json] [--max N] [--name NAME] [--session NAME]", synopsis(lockTakeCmd))
	require.Equal(t, "seam lock settle [--ejected REASON] [--json] [--landed SHA] [--requeue] [--session NAME] <entry>...",
		synopsis(lockSettleCmd))
	require.Equal(t, "seam lock withdraw [--json] [--session NAME] <entry>", synopsis(lockWithdrawCmd))
	require.Equal(t, "seam lock wait-entry [--json] [--timeout D] <entry>", synopsis(lockWaitEntryCmd))
	require.Equal(t, "seam lock queue [--cwd DIR] [--id ID] [--json] [--name NAME] [--settled N]", synopsis(lockQueueCmd))
}
