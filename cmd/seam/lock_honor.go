package main

import (
	"context"
	"fmt"
	"strings"

	mcpclient "github.com/mark3labs/mcp-go/client"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/shellcmd"
)

// lkWarnUnhonored runs after `seam lock acquire` holds a repository's lock.
// The lock hooks (`seam lock check`) judge a ref move by the session the agent
// behind git is bound to, found by walking up the process chain from git
// (lcList), and they pass only that session's own hold (lcAllowed). A hold
// taken as some other session is one they refuse: --session naming another
// session, or a session started afresh after the agent's own had ended. Then
// the acquire succeeds and the landing it was for fails later, after git has
// already rewritten the checkout's files for a merge or a pull
// (01M9HTHR92PH583GBRM24C85G8). So the acquire asks the hooks' question now,
// from the same shell, and warns on stderr when the answer would be a refusal.
//
// It only warns. The hold stays, because it may be meant for a process that
// runs as the holding session, and the warning names the release. The
// acquire's own answer settles the common case with no further call: the
// server marks a hold owned by the acquiring connection's session
// (held_by_caller), and that connection asks as this process's agent, where
// the hooks' walk ends too. An answer without the mark (a server that predates
// it) skips the check, as do a host lock and a lock named by --id. Every
// failure says nothing: the acquire succeeded, and nothing here may undo that.
//
// release is the `seam lock release` command that names the same lock
// (lkReleaseCommand); the warning adds the holder's --session to it.
func lkWarnUnhonored(ctx context.Context, e *env, cli *mcpclient.Client, args, acquired map[string]any, release string) {
	got, _ := acquired["lock"].(map[string]any)
	mine, said := got["held_by_caller"].(bool)
	if !said || mine || str(args["id"]) != "" || str(args["kind"]) == string(core.RepoLockKindHost) ||
		str(got["kind"]) == string(core.RepoLockKindHost) || str(got["id"]) == "" {
		return
	}
	checkout := map[string]any{}
	for _, k := range []string{"cwd", "repo_root", "main_worktree_root", "repo_origin"} {
		if v, ok := args[k]; ok {
			checkout[k] = v
		}
	}
	ctx, cancel := context.WithTimeout(ctx, lcDaemonTimeout)
	defer cancel()
	chain := lcAgentChain()
	out, err := lcList(ctx, cli, checkout, chain)
	if err != nil {
		return
	}
	bound, said := out["caller_bound"].(bool)
	if !said {
		return
	}
	var l map[string]any
	locks, _ := out["locks"].([]any)
	for _, item := range locks {
		if m, _ := item.(map[string]any); m != nil && str(m["id"]) == str(got["id"]) {
			l = m
			break
		}
	}
	if l == nil || str(l["state"]) != string(core.RepoLockActive) || l["held"] != true {
		return
	}
	unbound := ""
	if !bound {
		unbound = lcAgentMarker(lcGetenv, chain)
	}
	if lcAllowed(l, bound || unbound != "") {
		return
	}
	fmt.Fprintln(e.stderr, lkUnhonoredWarning(l, bound, unbound, release))
}

// lkUnhonoredWarning says why the hooks will refuse this shell's ref moves
// under the hold just taken, and what to do: who holds the lock, what the
// hooks will see from here, and the remedy. bound and unbound are lcCheck's:
// the caller is bound to a session, or is an agent (its marker named) bound to
// none; neither is a caller with no session at all, the owner at a terminal.
func lkUnhonoredWarning(l map[string]any, bound bool, unbound, release string) string {
	holder := str(l["holder_session"])
	who := "another session"
	if holder != "" {
		who = "session " + holder
		release += " --session " + shellcmd.PosixArg(holder)
	}
	head := fmt.Sprintf("seam lock acquire: warning: git run from this shell cannot use this hold. %s is held by %s, but ",
		lkTitle(l), who)
	switch {
	case unbound != "":
		return head + fmt.Sprintf("this shell is an agent (%s is set) that no live Seamless session is bound to, "+
			"so the lock hooks will refuse its moves of the refs the lock guards.\n"+
			"%sResume your own session (session_start, with name=<the cc/... or cx/... name your briefing printed>), "+
			"release this hold (%s), and acquire again.", unbound, hintIndent, release)
	case bound:
		return head + fmt.Sprintf("the lock hooks will see git from this shell as a different session, "+
			"so they will refuse its moves of the refs the lock guards.\n"+
			"%sRelease this hold (%s), and acquire again from this shell as its own session: without --session.",
			hintIndent, release)
	default:
		return head + fmt.Sprintf("git here runs as no session, and the lock hooks refuse such a caller while any session holds the lock.\n"+
			"%sRun the landing from the holding session, or release this hold (%s) and land with the lock free.",
			hintIndent, release)
	}
}

// lkReleaseCommand is the `seam lock release` command that names the lock an
// acquire with cwd and name named.
func lkReleaseCommand(cwd, name string) string {
	words := []string{"seam lock release"}
	if c := strings.TrimSpace(cwd); c != "" {
		words = append(words, "--cwd", shellcmd.PosixArg(c))
	}
	if n := strings.TrimSpace(name); n != "" {
		words = append(words, "--name", shellcmd.PosixArg(n))
	}
	return strings.Join(words, " ")
}
