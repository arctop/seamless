package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// lhAcquired renders an acquire's answer that holds the lock lock describes.
func lhAcquired(lock lcLockOpts) string {
	return `{"lock":` + lcLock(lock) + `,"acquired":true,"heartbeat":false,"reclaimed":false}`
}

// lhCallNames lists the tools the fixture served, in order.
func lhCallNames(fx *daemonFixture) []string {
	var names []string
	for _, c := range fx.lqCalls() {
		names = append(names, c.name)
	}
	return names
}

// After an acquire holds a repository's lock, seam asks the lock hooks'
// question from this same shell and warns when the hooks will refuse its ref
// moves anyway: the hold belongs to a session other than the one the hooks
// will see from here (01M9HTHR92PH583GBRM24C85G8). The acquire's own answer
// settles the common case with no further call, and every failure is quiet:
// the acquire still succeeds.
func TestLock_AcquireWarnsWhenTheHooksWillNotHonorTheHold(t *testing.T) {
	repo := lcFakeRepo(t, lcOrigin)
	other := lcLockOpts{held: true, holder: "cc/lc-holder"}
	release := "seam lock release --cwd " + repo + " --session cc/lc-holder"
	for _, tc := range []struct {
		name     string
		env      []string
		acquired lcLockOpts
		list     *toolReply // nil: no locks_list tool at all
		argv     []string   // after "lock acquire"; nil = --cwd repo
		calls    []string   // the tools served, in order
		warn     []string   // in stderr; nil means stderr stays empty
		absent   []string
	}{
		{name: "the acquiring session holds it", acquired: lcLockOpts{held: true, mine: true, holder: "cc/lc-me"},
			calls: []string{"locks_acquire"}},
		{name: "a server that predates held_by_caller", acquired: lcLockOpts{held: true, holder: "cc/lc-holder", omitHeldByMe: true},
			calls: []string{"locks_acquire"}},
		{name: "a lock named by its id", acquired: other, argv: []string{"--id", "01KLCLOCKLCLOCKLCLOCKLCLOC"},
			list: &toolReply{text: lcAnswer(lcAgent, lcLock(other))}, calls: []string{"locks_acquire"}},
		{name: "an agent bound to another session", acquired: other,
			list:  &toolReply{text: lcAnswer(lcAgent, lcLock(other))},
			calls: []string{"locks_acquire", "locks_list"},
			warn: []string{"seam lock acquire: warning: git run from this shell cannot use this hold. " +
				"LOCK example-app main is held by session cc/lc-holder, but the lock hooks will see git from this shell as a different session",
				"Release this hold (" + release + "), and acquire again from this shell as its own session: without --session."},
			absent: []string{"session_start"}},
		{name: "an agent no live session is bound to", env: []string{"CLAUDECODE", "1"}, acquired: other,
			list: &toolReply{text: lcAnswer(lcTerminal, lcLock(other))},
			warn: []string{"held by session cc/lc-holder, but this shell is an agent (CLAUDECODE is set) that no live Seamless session is bound to",
				"Resume your own session (session_start, with name=<the cc/... or cx/... name your briefing printed>)",
				"release this hold (" + release + "), and acquire again."}},
		{name: "the owner at a terminal", acquired: other,
			list: &toolReply{text: lcAnswer(lcTerminal, lcLock(other))},
			warn: []string{"git here runs as no session, and the lock hooks refuse such a caller while any session holds the lock",
				"Run the landing from the holding session, or release this hold (" + release + ")"},
			absent: []string{"session_start", "is set"}},
		{name: "a holder this caller may not see", acquired: lcLockOpts{held: true},
			list:   &toolReply{text: lcAnswer(lcAgent, lcLock(lcLockOpts{held: true}))},
			warn:   []string{"is held by another session, but", "Release this hold (seam lock release --cwd " + repo + "), and"},
			absent: []string{"seam lock release --cwd " + repo + " --session"}},
		// The hooks walk up from git past a wrapper to the agent: the answer
		// that binds is the one that counts, and here it holds the lock.
		{name: "the hooks' walk ends at the holder", acquired: other,
			list:  &toolReply{text: lcAnswer(lcAgent, lcLock(lcLockOpts{held: true, mine: true, holder: "cc/lc-holder"}))},
			calls: []string{"locks_acquire", "locks_list"}},
		{name: "locks_list fails", acquired: other, list: &toolReply{text: "boom", isError: true}},
		{name: "no locks_list tool", acquired: other},
		{name: "a server that names no caller_bound", acquired: other, list: &toolReply{text: lcAnswer(nil, lcLock(other))}},
		{name: "the lock lapsed in between", acquired: other, list: &toolReply{text: lcAnswer(lcAgent, lcLock(lcLockOpts{lapsed: true}))}},
		{name: "another lock's answer", acquired: other,
			list: &toolReply{text: `{"locks":[` + strings.Replace(lcLock(other), "01KLCLOCKLCLOCKLCLOCKLCLOC", "01KLCOTHEROTHEROTHEROTHERO", 1) +
				`],"caller_bound":true}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lcStubEnv(t, tc.env...)
			lcStubChain(t)
			tools := map[string]toolFunc{"locks_acquire": fixedReply(lhAcquired(tc.acquired))}
			if tc.list != nil {
				reply := *tc.list
				tools["locks_list"] = func(map[string]any) toolReply { return reply }
			}
			fx := newDaemonFixture(t, tools, nil, "")
			argv := tc.argv
			if argv == nil {
				argv = []string{"--cwd", repo}
			}
			stdout, stderr, code := fx.run(t, append([]string{"lock", "acquire"}, argv...)...)
			require.Equal(t, 0, code, stderr)
			require.Equal(t, "acquired LOCK example-app main until 2026-11-15T18:15:00Z\n", stdout)
			if tc.calls != nil {
				require.Equal(t, tc.calls, lhCallNames(fx))
			}
			if tc.warn == nil {
				require.Empty(t, stderr)
				return
			}
			require.Equal(t, 1, strings.Count(stderr, "seam lock acquire: warning:"), stderr)
			for _, w := range tc.warn {
				require.Contains(t, stderr, w)
			}
			for _, w := range tc.absent {
				require.NotContains(t, stderr, w)
			}
		})
	}
}

// The check asks locks_list for the checkout alone, as the hooks do: no lock
// name, session or lease rides along.
func TestLock_AcquireChecksTheHoldWithTheCheckoutAlone(t *testing.T) {
	lcStubChain(t)
	repo := lcFakeRepo(t, lcOrigin)
	other := lcLockOpts{held: true, holder: "cc/lc-holder"}
	fx := newDaemonFixture(t, map[string]toolFunc{
		"locks_acquire": fixedReply(lhAcquired(other)),
		"locks_list":    fixedReply(lcAnswer(lcAgent, lcLock(other))),
	}, nil, "")
	_, stderr, code := fx.run(t, "lock", "acquire", "--cwd", repo, "--name", "main", "--lease", "300", "--session", "cc/lc-holder")
	require.Equal(t, 0, code, stderr)
	require.Contains(t, stderr, "seam lock release --cwd "+repo+" --name main --session cc/lc-holder")
	args := fx.lastCall(t).args
	require.Equal(t, "locks_list", fx.lastCall(t).name)
	require.Equal(t, repo, args["repo_root"])
	require.Equal(t, lcOrigin, args["repo_origin"])
	for _, k := range []string{"name", "session", "lease_seconds", "wait"} {
		require.NotContains(t, args, k)
	}
}

// --wait and --json take the same check: the acquire line or the answer goes
// to stdout as before, the warning to stderr.
func TestLock_AcquireWaitAndJSONWarnToo(t *testing.T) {
	lqFastRetry(t)
	lcStubChain(t)
	repo := lcFakeRepo(t, lcOrigin)
	other := lcLockOpts{held: true, holder: "cc/lc-holder"}
	fx := newDaemonFixture(t, map[string]toolFunc{
		"locks_acquire": fixedReply(lhAcquired(other)),
		"locks_list":    fixedReply(lcAnswer(lcAgent, lcLock(other))),
	}, nil, "")

	stdout, stderr, code := fx.run(t, "lock", "acquire", "--wait", "--cwd", repo)
	require.Equal(t, 0, code, stderr)
	require.Equal(t, "acquired LOCK example-app main until 2026-11-15T18:15:00Z\n", stdout)
	require.Contains(t, stderr, "seam lock acquire: warning: git run from this shell cannot use this hold.")

	stdout, stderr, code = fx.run(t, "lock", "acquire", "--json", "--cwd", repo)
	require.Equal(t, 0, code, stderr)
	require.Equal(t, lhAcquired(other)+"\n", stdout, "--json is the daemon's answer as sent")
	require.Contains(t, stderr, "seam lock acquire: warning: git run from this shell cannot use this hold.")
}

// The release a warning names quotes a checkout path the shell would split.
func TestLock_ReleaseCommandQuotesTheCheckout(t *testing.T) {
	require.Equal(t, "seam lock release", lkReleaseCommand("", ""))
	require.Equal(t, "seam lock release --cwd /repos/app --name release", lkReleaseCommand("/repos/app", "release"))
	spaced := filepath.Join(string(os.PathSeparator)+"repos", "my app")
	require.Equal(t, "seam lock release --cwd '"+spaced+"'", lkReleaseCommand(spaced, ""))
}
