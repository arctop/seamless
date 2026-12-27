//go:build !windows

package main

// The repo-lock hooks end to end: real repositories under t.TempDir, the
// committed .githooks scripts, a seam binary built from this tree, and the
// stand-in daemon answering locks_list as each row needs. Nothing here reaches
// a real daemon or a real git config: SEAMLESS_CONFIG, HOME and every global
// git config point inside the test, and every inherited GIT_* variable is
// dropped (a test run from inside a git hook would otherwise inherit its
// index).

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/gitread"
)

// lcWrapEnv makes this test binary a wrapper instead of a test run (TestMain):
// it runs its arguments as a child and exits with the child's code, standing
// between the agent (the test process) and git as fanout-land's node or make
// does.
const lcWrapEnv = "SEAM_TEST_LC_WRAP"

func TestMain(m *testing.M) {
	if os.Getenv(lcWrapEnv) == "1" {
		os.Exit(lcWrap(os.Args[1:]))
	}
	// A hook under test never starts a detached upload of its own: that
	// would be this test binary, running every test again, each of which
	// could start another. A test that wants the upload passes a spawner.
	if len(os.Args) > 1 && (os.Args[1] == "hook-transcript" || os.Args[1] == "hook-usage") {
		os.Exit(3)
	}
	spawnTranscript = func([]string) error {
		return errors.New("a test reached the real detached spawner: pass hookOpts.spawn")
	}
	spawnFollowUp = func(string, []string) error {
		return errors.New("a test reached the real follow-up spawner: pass hookOpts.spawnExe")
	}
	// Nor does it keep usage nudge markers in the real cache folder: with no
	// folder it sends no nudge. A test that wants them passes hookOpts.nudgeDir.
	defaultUsageNudgeDir = func() string { return "" }
	os.Exit(m.Run())
}

// lcWrap runs argv with this process's stdio and returns its exit code.
func lcWrap(argv []string) int {
	if len(argv) == 0 {
		return 2
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, lcWrapEnv+"=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	if err != nil {
		return 127
	}
	return 0
}

// lcHarness is one end-to-end world: the binaries, the daemon, the remote.
type lcHarness struct {
	base    string // the test's folder
	binDir  string // seam, first on PATH
	gitDir  string // the folder git is in
	cfgPath string
	server  string // the daemon's URL, as the config names it
	env     []string

	fx       *daemonFixture
	requests atomic.Int64 // every HTTP request the daemon saw

	mu       sync.Mutex
	answer   string // locks_list's reply for the checkout with lcOrigin
	lastArgs map[string]any
	// answerAs, when set, replies for the checkout with lcOrigin in place of
	// answer, from the agent process the call named; asked records each one.
	answerAs func(proc string) string
	asked    []string
}

// lcGitAtLeast228 skips the test without a git that runs reference-transaction.
func lcGitAtLeast228(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git executable")
	}
	out, err := exec.Command(path, "version").Output()
	require.NoError(t, err)
	m := regexp.MustCompile(`git version (\d+)\.(\d+)`).FindStringSubmatch(string(out))
	require.Len(t, m, 3, "unreadable git version %q", out)
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major < 2 || (major == 2 && minor < 28) {
		t.Skipf("git %s.%s predates the reference-transaction hook (2.28)", m[1], m[2])
	}
	return path
}

// lcNewHarness builds seam, starts the stand-in daemon, and makes the remote
// (a bare repository the origin URL lcOrigin is rewritten to) with one commit
// that carries this tree's .githooks scripts.
func lcNewHarness(t *testing.T) *lcHarness {
	t.Helper()
	gitPath := lcGitAtLeast228(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	h := &lcHarness{base: base, binDir: filepath.Join(base, "bin"), gitDir: filepath.Dir(gitPath)}

	build := exec.Command("go", "build", "-buildvcs=false", "-o", filepath.Join(h.binDir, "seam"), ".")
	build.Env = append(lcCleanEnv(os.Environ()), "PATH="+os.Getenv("PATH"))
	out, err := build.CombinedOutput()
	require.NoError(t, err, "go build ./cmd/seam: %s", out)

	h.answer = lcAnswer(lcTerminal)
	h.fx = newDaemonFixture(t, map[string]toolFunc{
		"locks_list": func(args map[string]any) toolReply {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.lastArgs = args
			if args["repo_origin"] != lcOrigin {
				return toolReply{text: lcAnswer(lcTerminal)}
			}
			if h.answerAs != nil {
				proc := h.fx.lastHeader("locks_list").Get(agentProcessHeader)
				h.asked = append(h.asked, proc)
				return toolReply{text: h.answerAs(proc)}
			}
			return toolReply{text: h.answer}
		},
	}, nil, "")
	counting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.requests.Add(1)
		h.fx.mux.ServeHTTP(w, r)
	}))
	t.Cleanup(counting.Close)

	home := filepath.Join(base, "home")
	require.NoError(t, os.MkdirAll(home, 0o700))
	h.cfgPath = filepath.Join(home, "seamless.yaml")
	h.server = counting.URL
	h.writeConfig(t, h.server)
	remotes := filepath.Join(base, "remotes")
	gitconfig := "[url \"" + remotes + "/\"]\n\tinsteadOf = git@github.com:example/\n" +
		"[init]\n\tdefaultBranch = main\n[advice]\n\tdetachedHead = false\n"
	require.NoError(t, os.WriteFile(filepath.Join(home, "gitconfig"), []byte(gitconfig), 0o600))
	h.env = append(lcCleanEnv(os.Environ()),
		"HOME="+home, "USERPROFILE="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		"GIT_CONFIG_GLOBAL="+filepath.Join(home, "gitconfig"), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=example", "GIT_AUTHOR_EMAIL=agent@example.com",
		"GIT_COMMITTER_NAME=example", "GIT_COMMITTER_EMAIL=agent@example.com",
		"SEAMLESS_CONFIG="+h.cfgPath)
	h.setPath(h.binDir, h.gitDir, "/usr/bin", "/bin")

	// The remote, seeded with the hook scripts this tree commits.
	seed := filepath.Join(base, "seed")
	h.mustGit(t, base, "init", "-q", seed)
	for _, name := range []string{"reference-transaction", "pre-push"} {
		body, err := os.ReadFile(filepath.Join("..", "..", ".githooks", name))
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Join(seed, ".githooks"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(seed, ".githooks", name), body, 0o755))
	}
	h.mustGit(t, seed, "add", ".githooks")
	h.mustGit(t, seed, "commit", "-q", "-m", "seed")
	h.mustGit(t, base, "clone", "-q", "--bare", seed, filepath.Join(remotes, "example-app.git"))
	return h
}

// lcCleanEnv drops every SEAMLESS_*, GIT_* and CODEX_* variable, PATH, and
// Claude Code's CLAUDECODE and CLAUDE_PID from env: the agent markers
// (lcAgentMarker) of an agent running the tests would otherwise make every
// row an agent's.
func lcCleanEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case strings.HasPrefix(k, "SEAMLESS_"), strings.HasPrefix(k, "GIT_"), strings.HasPrefix(k, "CODEX_"):
		case k == "PATH", k == "CLAUDECODE", k == "CLAUDE_PID":
		default:
			out = append(out, kv)
		}
	}
	return out
}

// withEnv returns a copy of h's environment with kv (name=value) added.
func (h *lcHarness) withEnv(kv ...string) []string {
	return append(append([]string{}, h.env...), kv...)
}

func (h *lcHarness) writeConfig(t *testing.T, serverURL string) {
	cfg := "server_url: \"" + serverURL + "\"\nmcp:\n  api_key: \"lc-key\"\nupdate:\n  check: false\n"
	require.NoError(t, os.WriteFile(h.cfgPath, []byte(cfg), 0o600))
}

// setPath sets PATH to dirs.
func (h *lcHarness) setPath(dirs ...string) {
	env := h.env[:0:0]
	for _, kv := range h.env {
		if !strings.HasPrefix(kv, "PATH=") {
			env = append(env, kv)
		}
	}
	h.env = append(env, "PATH="+strings.Join(dirs, string(os.PathListSeparator)))
}

// setAnswer sets the lock locks_list reports for this repository.
func (h *lcHarness) setAnswer(answer string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.answer = answer
}

// lastArg is one argument of the stand-in's last locks_list call, read under
// the lock the handler writes it under (the daemon serves on its own
// goroutines).
func (h *lcHarness) lastArg(key string) any {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lastArgs[key]
}

// git runs git in dir and returns its exit code and combined output.
func (h *lcHarness) git(t *testing.T, dir string, args ...string) (int, string) {
	t.Helper()
	return h.gitWith(t, h.env, dir, args...)
}

// gitWith is git with env in place of h's environment.
func (h *lcHarness) gitWith(t *testing.T, env []string, dir string, args ...string) (int, string) {
	t.Helper()
	cmd := exec.Command(filepath.Join(h.gitDir, "git"), args...)
	cmd.Env = env
	return h.run(t, cmd, dir)
}

// wrappedGit runs git in dir through a wrapper process (lcWrap): this test
// binary again, below the test process and above git. It returns git's exit
// code and combined output, and the wrapper's pid.
func (h *lcHarness) wrappedGit(t *testing.T, dir string, args ...string) (int, string, int) {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.Command(self, append([]string{filepath.Join(h.gitDir, "git")}, args...)...)
	cmd.Env = append(append([]string{}, h.env...), lcWrapEnv+"=1")
	var out strings.Builder
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, &out, &out
	require.NoError(t, cmd.Start())
	err = cmd.Wait()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), out.String(), cmd.Process.Pid
	}
	require.NoError(t, err)
	return 0, out.String(), cmd.Process.Pid
}

// run runs cmd in dir and returns its exit code and combined output.
func (h *lcHarness) run(t *testing.T, cmd *exec.Cmd, dir string) (int, string) {
	t.Helper()
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), string(out)
	}
	require.NoError(t, err)
	return 0, string(out)
}

func (h *lcHarness) mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	code, out := h.git(t, dir, args...)
	require.Equal(t, 0, code, "git %v: %s", args, out)
	return strings.TrimSpace(out)
}

// clone makes a checkout of lcOrigin at name, with the hooks on.
func (h *lcHarness) clone(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(h.base, name)
	h.mustGit(t, h.base, "clone", "-q", lcOrigin, dir)
	h.mustGit(t, dir, "config", "core.hooksPath", ".githooks")
	return dir
}

func (h *lcHarness) rev(t *testing.T, dir, ref string) string {
	t.Helper()
	return h.mustGit(t, dir, "rev-parse", "--verify", "-q", ref)
}

// lcHeldByAnother is the lock held by another session, refs/heads/main and
// every v* tag guarded.
func lcHeldByAnother(bound *bool) string {
	return lcAnswer(bound, lcLock(lcLockOpts{held: true, holder: "cc/lc-holder", refs: []string{"refs/heads/main", "refs/tags/v*"}}))
}

// lcRequireRefused asserts a refused git command whose output names the lock,
// its holder, since and until: a bare "refused" fails it.
func lcRequireRefused(t *testing.T, code int, out string) {
	t.Helper()
	require.NotEqual(t, 0, code, "refused: %s", out)
	for _, w := range []string{"LOCK example-app main", "session cc/lc-holder holds the lock",
		"since 2026-11-15T18:00:00Z", "until 2026-11-15T18:15:00Z", "seam lock acquire --wait"} {
		require.Contains(t, out, w)
	}
}

func TestLockCheckHooks_EndToEnd(t *testing.T) {
	h := lcNewHarness(t)
	main := h.clone(t, "main")
	other := h.clone(t, "other-host")
	require.True(t, gitread.LockHooksActive(main), "the committed hooks under core.hooksPath=.githooks are on")
	h.mustGit(t, other, "config", "--unset", "core.hooksPath")
	require.False(t, gitread.LockHooksActive(other), "the control: the same checkout with the hooks off")
	h.mustGit(t, other, "config", "core.hooksPath", ".githooks")

	// Work to land: a topic branch, which no lock guards.
	h.mustGit(t, main, "checkout", "-q", "-b", "topic")
	h.mustGit(t, main, "commit", "-q", "--allow-empty", "-m", "topic work")
	h.mustGit(t, main, "checkout", "-q", "main")
	mainAt := h.rev(t, main, "refs/heads/main")

	t.Run("held by another session", func(t *testing.T) {
		h.setAnswer(lcHeldByAnother(lcAgent))

		code, out := h.git(t, main, "commit", "--allow-empty", "-m", "on main")
		lcRequireRefused(t, code, out)
		require.Equal(t, mainAt, h.rev(t, main, "refs/heads/main"), "main did not move")
		require.Equal(t, lcOrigin, h.lastArg("repo_origin"))

		code, out = h.git(t, other, "commit", "--allow-empty", "-m", "on main elsewhere")
		lcRequireRefused(t, code, out)
		require.Equal(t, filepath.Join(h.base, "other-host"), h.lastArg("repo_root"),
			"a second clone at another path finds the lock by its origin alone")

		code, out = h.git(t, main, "commit", "--no-verify", "--allow-empty", "-m", "skipping hooks")
		lcRequireRefused(t, code, out)
		require.Contains(t, out, "--no-verify does not skip the reference-transaction hook")

		code, out = h.git(t, main, "merge", "--ff-only", "topic")
		lcRequireRefused(t, code, out)
		code, out = h.git(t, main, "update-ref", "refs/heads/main", "topic")
		lcRequireRefused(t, code, out)
		require.Equal(t, mainAt, h.rev(t, main, "refs/heads/main"))

		code, out = h.git(t, main, "tag", "v1.0")
		lcRequireRefused(t, code, out)
		h.mustGit(t, main, "tag", "nightly") // a tag no lock guards

		code, out = h.git(t, main, "push", "origin", "topic:main")
		lcRequireRefused(t, code, out)
		require.Contains(t, out, "this push moves refs/heads/main on origin")
		code, out = h.git(t, main, "push", "origin", "topic^{/topic work}:refs/heads/main")
		lcRequireRefused(t, code, out)
		require.Contains(t, out, "this push moves refs/heads/main on origin", "a commit named in words")
		require.Equal(t, mainAt, h.rev(t, filepath.Join(h.base, "remotes", "example-app.git"), "refs/heads/main"))

		code, out = h.git(t, main, "pack-refs", "--all")
		require.Equal(t, 0, code, "pack-refs rewrites refs without moving them: %s", out)

		// The control for every row above: the same lock held by a session the
		// caller may not see is refused too, in words that name no session.
		h.setAnswer(lcAnswer(lcAgent, lcLock(lcLockOpts{held: true})))
		code, out = h.git(t, main, "commit", "--allow-empty", "-m", "on main")
		require.NotEqual(t, 0, code)
		require.Contains(t, out, "another session holds the lock")
		require.NotContains(t, out, "cc/lc-holder")
	})

	t.Run("held by the caller", func(t *testing.T) {
		h.setAnswer(lcAnswer(lcAgent, lcLock(lcLockOpts{held: true, mine: true, holder: "cc/lc-me",
			refs: []string{"refs/heads/main", "refs/tags/v*"}})))
		h.mustGit(t, other, "commit", "-q", "--allow-empty", "-m", "on main elsewhere")
		h.mustGit(t, main, "merge", "-q", "--ff-only", "topic")
		h.mustGit(t, main, "update-ref", "refs/heads/main", "topic")
		h.mustGit(t, main, "commit", "-q", "--allow-empty", "-m", "on main")
		h.mustGit(t, main, "tag", "v1.0")
		h.mustGit(t, main, "push", "-q", "origin", "main", "v1.0")
		require.Equal(t, h.rev(t, main, "refs/heads/main"), h.rev(t, filepath.Join(h.base, "remotes", "example-app.git"), "refs/heads/main"))
	})

	t.Run("free", func(t *testing.T) {
		h.setAnswer(lcAnswer(lcAgent, lcLock(lcLockOpts{refs: []string{"refs/heads/main", "refs/tags/v*"}})))
		code, out := h.git(t, main, "commit", "--allow-empty", "-m", "an agent, unlocked")
		require.NotEqual(t, 0, code, out)
		require.Contains(t, out, "this session does not hold it")

		h.setAnswer(lcAnswer(lcTerminal, lcLock(lcLockOpts{refs: []string{"refs/heads/main", "refs/tags/v*"}})))
		h.mustGit(t, main, "commit", "-q", "--allow-empty", "-m", "the owner at a terminal")
		h.mustGit(t, main, "tag", "v1.1")
	})

	t.Run("a fetch brings guarded tags without asking", func(t *testing.T) {
		h.setAnswer(lcHeldByAnother(lcAgent))
		h.mustGit(t, main, "push", "-q", "--no-verify", "origin", "main", "v1.1") // the holder's release, as it were
		before := h.requests.Load()
		code, out := h.git(t, other, "fetch", "-q", "origin")
		require.Equal(t, 0, code, out)
		require.Equal(t, h.rev(t, main, "refs/tags/v1.1"), h.rev(t, other, "refs/tags/v1.1"))
		require.Equal(t, before, h.requests.Load(), "a fetch never asks the daemon")
	})

	t.Run("a detached-HEAD commit in a worktree asks nothing", func(t *testing.T) {
		h.setAnswer(lcHeldByAnother(lcAgent))
		wt := filepath.Join(h.base, "wt")
		h.mustGit(t, main, "worktree", "add", "-q", "--detach", wt)
		before := h.requests.Load()
		h.mustGit(t, wt, "commit", "-q", "--allow-empty", "-m", "detached work")
		require.Equal(t, before, h.requests.Load(), "no daemon call")

		// The control: the same worktree moving main does call, and is refused.
		code, out := h.git(t, wt, "update-ref", "refs/heads/main", "HEAD")
		lcRequireRefused(t, code, out)
		require.Greater(t, h.requests.Load(), before)
	})

	t.Run("the daemon down", func(t *testing.T) {
		closed := httptest.NewServer(http.NotFoundHandler())
		closed.Close()
		h.writeConfig(t, closed.URL)
		t.Cleanup(func() { h.writeConfig(t, h.server) })
		code, out := h.git(t, main, "commit", "--allow-empty", "-m", "daemon down")
		require.Equal(t, 0, code, out)
		require.Contains(t, out, "seam lock check: warning: seamlessd is unreachable")
	})
}

// hooks.followUpstream keeps a branch on its upstream, with no lock declared
// and no seam involved: every way of putting a commit origin lacks on main is
// refused, --no-verify included; following origin is not; another branch and
// a detached worktree take commits as before. Without the setting, a commit on
// main goes through (the control).
func TestLockCheckHooks_FollowUpstream(t *testing.T) {
	h := lcNewHarness(t)
	main := h.clone(t, "main")
	merger := h.clone(t, "merger") // origin's main moving, as a merged pull request moves it
	h.mustGit(t, main, "config", "--add", "hooks.followUpstream", "main")
	mainAt := h.rev(t, main, "refs/heads/main")
	refused := func(t *testing.T, code int, out string) {
		t.Helper()
		require.NotEqual(t, 0, code, out)
		require.Contains(t, out, "main only follows refs/remotes/origin/main here (hooks.followUpstream)")
		require.Contains(t, out, "open a pull request")
		require.Equal(t, mainAt, h.rev(t, main, "refs/heads/main"), "main did not move")
	}

	code, out := h.git(t, main, "commit", "--allow-empty", "-m", "on main")
	refused(t, code, out)
	code, out = h.git(t, main, "commit", "--no-verify", "--allow-empty", "-m", "skipping hooks")
	refused(t, code, out)

	wt := filepath.Join(h.base, "wt")
	h.mustGit(t, main, "worktree", "add", "-q", "--detach", wt)
	h.mustGit(t, wt, "commit", "-q", "--allow-empty", "-m", "detached work")
	work := h.rev(t, wt, "HEAD")
	code, out = h.git(t, main, "merge", "--ff-only", work)
	refused(t, code, out)
	code, out = h.git(t, main, "cherry-pick", "--allow-empty", work)
	refused(t, code, out)
	_, _ = h.git(t, main, "cherry-pick", "--abort")
	code, out = h.git(t, wt, "update-ref", "refs/heads/main", work)
	refused(t, code, out)

	h.mustGit(t, main, "checkout", "-q", "-b", "topic")
	h.mustGit(t, main, "commit", "-q", "--allow-empty", "-m", "topic work")
	h.mustGit(t, main, "checkout", "-q", "main")

	// origin moves: main follows it, by pull and by a fetch that moves main
	// and origin/main together.
	h.mustGit(t, merger, "commit", "-q", "--allow-empty", "-m", "a merged pull request")
	h.mustGit(t, merger, "push", "-q", "origin", "main")
	h.mustGit(t, main, "pull", "-q", "--ff-only")
	require.Equal(t, h.rev(t, merger, "HEAD"), h.rev(t, main, "refs/heads/main"))
	h.mustGit(t, merger, "commit", "-q", "--allow-empty", "-m", "another merged pull request")
	h.mustGit(t, merger, "push", "-q", "origin", "main")
	h.mustGit(t, main, "checkout", "-q", "topic")
	h.mustGit(t, main, "fetch", "-q", "origin", "main:main")
	require.Equal(t, h.rev(t, merger, "HEAD"), h.rev(t, main, "refs/heads/main"))
	h.mustGit(t, main, "checkout", "-q", "main")
	mainAt = h.rev(t, main, "refs/heads/main")
	h.mustGit(t, main, "reset", "-q", "--hard", "origin/main~1")
	h.mustGit(t, main, "reset", "-q", "--hard", "origin/main")

	h.mustGit(t, main, "config", "--unset-all", "hooks.followUpstream")
	h.mustGit(t, main, "commit", "-q", "--allow-empty", "-m", "on main, unguarded")
	require.NotEqual(t, mainAt, h.rev(t, main, "refs/heads/main"))
}

// The scripts refuse on exit 77 alone: an old seam (no lock check: its
// --help exits 2), a failing one (exit 1) and none at all warn and allow;
// only the "prepared" state reaches seam, and a transaction with no ref under
// refs/ (a commit on a detached HEAD) runs no seam at all.
func TestLockCheckHooks_ExitCodeContract(t *testing.T) {
	h := lcNewHarness(t)
	main := h.clone(t, "main")
	fake := filepath.Join(h.base, "fake")
	require.NoError(t, os.MkdirAll(fake, 0o755))
	calls := filepath.Join(h.base, "fake-calls")
	writeFake := func(help, code int) {
		script := "#!/bin/sh\necho \"$*\" >> " + calls + "\n" +
			"if [ \"$3\" = --help ]; then echo 'usage from the fake seam' >&2; exit " + strconv.Itoa(help) + "; fi\n" +
			"cat >/dev/null\necho 'error: from the fake seam' >&2\nexit " + strconv.Itoa(code) + "\n"
		require.NoError(t, os.WriteFile(filepath.Join(fake, "seam"), []byte(script), 0o755))
	}
	readCalls := func() []string {
		got, err := os.ReadFile(calls)
		if os.IsNotExist(err) {
			return nil
		}
		require.NoError(t, err)
		return strings.Split(strings.TrimSpace(string(got)), "\n")
	}
	h.setPath(fake, h.gitDir, "/usr/bin", "/bin")

	for _, tc := range []struct {
		name       string
		help, code int
		refused    bool
		warn       string
		calls      []string
	}{
		{name: "an older seam", help: 2, warn: "this seam has no lock check (it predates repo locks)",
			calls: []string{"lock check --help"}},
		{name: "a failing seam", code: 1, warn: "seam lock check exited 1",
			calls: []string{"lock check --help", "lock check --hook reference-transaction -- prepared"}},
		{name: "allowed", calls: []string{"lock check --help", "lock check --hook reference-transaction -- prepared"}},
		{name: "refused", code: 77, refused: true,
			calls: []string{"lock check --help", "lock check --hook reference-transaction -- prepared"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeFake(tc.help, tc.code)
			_ = os.Remove(calls)
			code, out := h.git(t, main, "commit", "--allow-empty", "-m", tc.name)
			if tc.refused {
				require.NotEqual(t, 0, code, out)
				require.Contains(t, out, "error: from the fake seam", "a refusal prints seam's own words")
			} else {
				require.Equal(t, 0, code, out)
				if tc.warn != "" {
					require.Contains(t, out, tc.warn)
				}
			}
			require.NotContains(t, out, "usage from the fake seam", "the probe is silent")
			require.Equal(t, tc.calls, readCalls(), "only the prepared transaction that moves a ref under refs/ reaches seam")
		})
	}

	t.Run("a detached-HEAD commit runs no seam", func(t *testing.T) {
		writeFake(0, 77)
		h.mustGit(t, main, "checkout", "-q", "--detach")
		_ = os.Remove(calls)
		h.mustGit(t, main, "commit", "-q", "--allow-empty", "-m", "detached")
		require.Empty(t, readCalls())
		h.mustGit(t, main, "checkout", "-q", "main")
	})

	t.Run("no seam on PATH", func(t *testing.T) {
		require.NoError(t, os.Remove(filepath.Join(fake, "seam")))
		code, out := h.git(t, main, "commit", "--allow-empty", "-m", "no seam")
		require.Equal(t, 0, code, out)
		require.Contains(t, out, "reference-transaction: seam is not on PATH")
	})
}

// The hook's connection names the agent that ran git, not git: the
// X-Seamless-Agent-Process header seam sends from a hook is this test's own
// process, which ran git (internal/agentproc passes over git and the hook's
// shell).
func TestLockCheckHooks_TheHookNamesTheProcessThatRanGit(t *testing.T) {
	h := lcNewHarness(t)
	main := h.clone(t, "main")
	h.setAnswer(lcAnswer(lcAgent, lcLock(lcLockOpts{held: true, mine: true})))
	h.mustGit(t, main, "commit", "-q", "--allow-empty", "-m", "on main")
	got := h.fx.lastCall(t).header.Get(agentProcessHeader)
	require.True(t, strings.HasPrefix(got, strconv.Itoa(os.Getpid())+"."),
		"the anchor is the test process that ran git (%d), not git: got %q", os.Getpid(), got)
}

// An agent that runs git through a program of its own -- fanout-land's node,
// make -- is not the nearest process above git that is not a shell: the
// wrapper is, and no session is stamped with it. The hook's check asks again as
// the processes above the wrapper and binds the agent (the test process), so
// the agent's own hold lets its landing through and a free lock refuses it;
// with no agent stamped anywhere up the chain, the terminal rule holds.
func TestLockCheckHooks_AnAgentsGitThroughAWrapper(t *testing.T) {
	h := lcNewHarness(t)
	main := h.clone(t, "main")
	h.mustGit(t, main, "checkout", "-q", "-b", "topic")
	h.mustGit(t, main, "commit", "-q", "--allow-empty", "-m", "topic work")
	h.mustGit(t, main, "checkout", "-q", "main")
	remote := filepath.Join(h.base, "remotes", "example-app.git")

	agent := strconv.Itoa(os.Getpid()) + "."
	// answer sets the daemon's reply: the lock as each asker sees it, bound
	// only when stamped says the asker is the stamped agent.
	answer := func(lock lcLockOpts, stamped func(proc string) bool) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.asked = nil
		h.answerAs = func(proc string) string {
			bound := stamped(proc)
			l := lock
			l.mine = l.mine && bound
			return lcAnswer(&bound, lcLock(l))
		}
	}
	isAgent := func(proc string) bool { return strings.HasPrefix(proc, agent) }
	asked := func() []string {
		h.mu.Lock()
		defer h.mu.Unlock()
		return append([]string(nil), h.asked...)
	}
	refs := []string{"refs/heads/main", "refs/tags/v*"}

	t.Run("the agent holds the lock", func(t *testing.T) {
		answer(lcLockOpts{held: true, mine: true, holder: "cc/lc-agent", refs: refs}, isAgent)

		code, out, wrapper := h.wrappedGit(t, main, "update-ref", "refs/heads/main", "topic")
		require.Equal(t, 0, code, "the holder's landing through a wrapper passes: %s", out)
		require.Equal(t, h.rev(t, main, "topic"), h.rev(t, main, "refs/heads/main"))
		got := asked()
		require.GreaterOrEqual(t, len(got), 2, "asked as %v", got)
		require.True(t, strings.HasPrefix(got[0], strconv.Itoa(wrapper)+"."),
			"the nearest anchor is the wrapper (%d): asked as %v", wrapper, got)
		require.True(t, isAgent(got[len(got)-1]), "the last ask is the agent's: %v", got)

		code, out, _ = h.wrappedGit(t, main, "commit", "--allow-empty", "-m", "on main")
		require.Equal(t, 0, code, out)
		code, out, _ = h.wrappedGit(t, main, "tag", "v1.0")
		require.Equal(t, 0, code, out)
		code, out, _ = h.wrappedGit(t, main, "push", "-q", "origin", "main", "v1.0")
		require.Equal(t, 0, code, out)
		require.Equal(t, h.rev(t, main, "refs/heads/main"), h.rev(t, remote, "refs/heads/main"))
	})

	t.Run("the lock is free", func(t *testing.T) {
		answer(lcLockOpts{refs: refs}, isAgent)
		at := h.rev(t, main, "refs/heads/main")
		code, out, _ := h.wrappedGit(t, main, "commit", "--allow-empty", "-m", "an agent, unlocked")
		require.NotEqual(t, 0, code, out)
		require.Contains(t, out, "this session does not hold it")
		require.Equal(t, at, h.rev(t, main, "refs/heads/main"), "main did not move")
	})

	t.Run("another session holds the lock", func(t *testing.T) {
		answer(lcLockOpts{held: true, holder: "cc/lc-holder", refs: refs}, isAgent)
		code, out, _ := h.wrappedGit(t, main, "commit", "--allow-empty", "-m", "on main")
		lcRequireRefused(t, code, out)
	})

	// The terminal rows: no process up the chain is stamped, so nothing binds.
	nobody := func(string) bool { return false }
	t.Run("no agent anywhere, the lock free", func(t *testing.T) {
		answer(lcLockOpts{refs: refs}, nobody)
		code, out, _ := h.wrappedGit(t, main, "commit", "--allow-empty", "-m", "the owner, through a wrapper")
		require.Equal(t, 0, code, out)
		require.GreaterOrEqual(t, len(asked()), 2, "the whole chain was asked")
	})
	t.Run("no agent anywhere, the lock held", func(t *testing.T) {
		answer(lcLockOpts{held: true, holder: "cc/lc-holder", refs: refs}, nobody)
		code, out, _ := h.wrappedGit(t, main, "commit", "--allow-empty", "-m", "the owner, through a wrapper")
		lcRequireRefused(t, code, out)
	})
}

// lcRequireNoSession asserts a refused git command whose output says the
// caller is an agent bound to no session, by its marker, and that it is to
// resume or start one before it takes the lock.
func lcRequireNoSession(t *testing.T, code int, out, marker string) {
	t.Helper()
	require.NotEqual(t, 0, code, "refused: %s", out)
	for _, w := range []string{"LOCK example-app main", "the lock is free", "an agent (" + marker + " is set)",
		"no live Seamless session is bound to", "Resume your session, or start one: session_start",
		"Then take the lock: seam lock acquire"} {
		require.Contains(t, out, w)
	}
}

// An agent whose session ended, or that no session-start hook ever stamped,
// is bound to no session, so the daemon answers for it as for the owner at a
// terminal (caller_bound false). git hands the hook the agent's environment,
// and that says it is an agent: with the lock free, its commit, merge, tag and
// push of a guarded ref are refused, and the refusal says to resume or start
// a session first. The owner's shape -- the same answer with no marker -- still
// lands, as does a marker whose agent process is not above git, and a marked
// agent the daemon binds to a session that holds the lock.
func TestLockCheckHooks_AnAgentWithNoSession(t *testing.T) {
	h := lcNewHarness(t)
	main := h.clone(t, "main")
	remote := filepath.Join(h.base, "remotes", "example-app.git")
	h.mustGit(t, main, "checkout", "-q", "-b", "topic")
	h.mustGit(t, main, "commit", "-q", "--allow-empty", "-m", "topic work")
	h.mustGit(t, main, "checkout", "-q", "main")
	refs := []string{"refs/heads/main", "refs/tags/v*"}
	free := lcAnswer(lcTerminal, lcLock(lcLockOpts{refs: refs}))
	h.setAnswer(free)
	// This test process runs git, so it stands in for the agent: the process
	// Claude Code names in CLAUDE_PID is the one whose shell ran git.
	self := strconv.Itoa(os.Getpid())

	for _, tc := range []struct {
		name   string
		env    []string
		marker string
	}{
		{name: "Claude Code", env: []string{"CLAUDECODE=1"}, marker: "CLAUDECODE"},
		{name: "Claude Code, its own process named", env: []string{"CLAUDECODE=1", "CLAUDE_PID=" + self}, marker: "CLAUDECODE"},
		{name: "Codex", env: []string{"CODEX_THREAD_ID=019a0000-0000-7000-8000-000000000000"}, marker: "CODEX_THREAD_ID"},
		{name: "Codex in its sandbox", env: []string{"CODEX_SANDBOX=seatbelt"}, marker: "CODEX_SANDBOX"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := h.withEnv(tc.env...)
			at := h.rev(t, main, "refs/heads/main")

			code, out := h.gitWith(t, env, main, "commit", "--allow-empty", "-m", "an agent with no session")
			lcRequireNoSession(t, code, out, tc.marker)
			code, out = h.gitWith(t, env, main, "merge", "--ff-only", "topic")
			lcRequireNoSession(t, code, out, tc.marker)
			require.Equal(t, at, h.rev(t, main, "refs/heads/main"), "main did not move")

			code, out = h.gitWith(t, env, main, "tag", "v2.0")
			lcRequireNoSession(t, code, out, tc.marker)
			code, _ = h.git(t, main, "rev-parse", "--verify", "-q", "refs/tags/v2.0")
			require.NotEqual(t, 0, code, "no tag was made")

			code, out = h.gitWith(t, env, main, "push", "origin", "topic:main")
			lcRequireNoSession(t, code, out, tc.marker)
			require.Contains(t, out, "this push moves refs/heads/main on origin")
			require.Equal(t, at, h.rev(t, remote, "refs/heads/main"), "the remote's main did not move")
		})
	}

	// The control for every row above: the owner at a terminal, no marker, and
	// the same answer from the daemon.
	t.Run("the owner at a terminal", func(t *testing.T) {
		h.mustGit(t, main, "merge", "-q", "--ff-only", "topic")
		h.mustGit(t, main, "commit", "-q", "--allow-empty", "-m", "the owner")
		h.mustGit(t, main, "tag", "v2.0")
		h.mustGit(t, main, "push", "-q", "origin", "main", "v2.0")
		require.Equal(t, h.rev(t, main, "refs/heads/main"), h.rev(t, remote, "refs/heads/main"))
	})

	// A marker that outlived its agent, such as a tmux server an agent started
	// passes on to every later pane: the process CLAUDE_PID names is not above
	// git (pid 1 never is), so the caller is the owner.
	t.Run("a marker whose agent is not above git", func(t *testing.T) {
		code, out := h.gitWith(t, h.withEnv("CLAUDECODE=1", "CLAUDE_PID=1"), main,
			"commit", "--allow-empty", "-m", "a leftover marker")
		require.Equal(t, 0, code, out)
	})

	t.Run("a marked agent bound to the session that holds the lock", func(t *testing.T) {
		h.setAnswer(lcAnswer(lcAgent, lcLock(lcLockOpts{held: true, mine: true, holder: "cc/lc-me", refs: refs})))
		t.Cleanup(func() { h.setAnswer(free) })
		env := h.withEnv("CLAUDECODE=1", "CLAUDE_PID="+self)
		code, out := h.gitWith(t, env, main, "commit", "--allow-empty", "-m", "the holder")
		require.Equal(t, 0, code, out)
		code, out = h.gitWith(t, env, main, "push", "-q", "origin", "main")
		require.Equal(t, 0, code, out)
	})
}

// A refused merge or pull leaves the checkout half-moved: git writes the new
// tree into the index and the files before the hook refuses the branch's move
// (01M9HTHR92PH583GBRM24C85G8). End to end, with real git: the refusal names
// the state, and each way out it names works under the real check -- the reset
// and the abort move no branch, so they pass while another session still holds
// the lock (and the reset keeps an unstaged edit), and the rerun finishes the
// merge once the caller holds it.
func TestLockCheckHooks_AHalfMovedCheckout(t *testing.T) {
	h := lcNewHarness(t)
	main := h.clone(t, "main")
	refs := []string{"refs/heads/main"}
	held := lcAnswer(lcAgent, lcLock(lcLockOpts{held: true, holder: "cc/lc-holder", refs: refs}))
	mine := lcAnswer(lcAgent, lcLock(lcLockOpts{held: true, mine: true, holder: "cc/lc-me", refs: refs}))
	write := func(name, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(main, name), []byte(body), 0o644))
	}
	status := func() string {
		t.Helper()
		return h.mustGit(t, main, "status", "--porcelain", "--untracked-files=no")
	}
	h.setAnswer(mine)
	write("notes.txt", "notes\n")
	h.mustGit(t, main, "add", "notes.txt")
	h.mustGit(t, main, "commit", "-q", "-m", "notes")
	h.mustGit(t, main, "checkout", "-q", "-b", "topic")
	write("feature.txt", "feature\n")
	h.mustGit(t, main, "add", "feature.txt")
	h.mustGit(t, main, "commit", "-q", "-m", "feature")
	h.mustGit(t, main, "checkout", "-q", "main")
	mainAt := h.rev(t, main, "refs/heads/main")
	topicAt := h.rev(t, main, "refs/heads/topic")

	t.Run("a refused fast-forward, put back", func(t *testing.T) {
		h.setAnswer(held)
		write("notes.txt", "an edit of the caller's own, not staged\n")
		code, out := h.git(t, main, "merge", "--ff-only", "topic")
		lcRequireRefused(t, code, out)
		require.Contains(t, out, "git merge has already written "+topicAt[:12]+"'s tree into this checkout's index and files, "+
			"while HEAD stays at "+mainAt[:12])
		require.Contains(t, out, "else git reset --merge (which keeps your unstaged edits to other files)")
		require.Equal(t, mainAt, h.rev(t, main, "refs/heads/main"), "main did not move")
		require.Equal(t, "A  feature.txt\n M notes.txt", status(), "the control: git did stage the new tree before the refusal")

		h.mustGit(t, main, "reset", "-q", "--merge")
		require.Equal(t, "M notes.txt", status(), "git reset --merge put the checkout back past the check, and kept the edit")
		require.NoFileExists(t, filepath.Join(main, "feature.txt"))
		h.mustGit(t, main, "checkout", "--", "notes.txt")
	})

	t.Run("a refused fast-forward, finished under the lock", func(t *testing.T) {
		h.setAnswer(held)
		code, out := h.git(t, main, "merge", "--ff-only", "topic")
		require.NotEqual(t, 0, code, out)
		h.setAnswer(mine)
		h.mustGit(t, main, "merge", "-q", "--ff-only", "topic")
		require.Equal(t, topicAt, h.rev(t, main, "refs/heads/main"))
		require.Empty(t, status(), "the rerun finished the merge")
	})

	t.Run("a refused merge, aborted", func(t *testing.T) {
		h.setAnswer(mine)
		write("main.txt", "main\n")
		h.mustGit(t, main, "add", "main.txt")
		h.mustGit(t, main, "commit", "-q", "-m", "main's own")
		h.mustGit(t, main, "checkout", "-q", "topic")
		write("more.txt", "more\n")
		h.mustGit(t, main, "add", "more.txt")
		h.mustGit(t, main, "commit", "-q", "-m", "more")
		h.mustGit(t, main, "checkout", "-q", "main")
		before := h.rev(t, main, "refs/heads/main")

		h.setAnswer(held)
		code, out := h.git(t, main, "merge", "--no-edit", "topic")
		lcRequireRefused(t, code, out)
		require.Contains(t, out, "git merge has already written")
		require.Equal(t, before, h.rev(t, main, "refs/heads/main"))
		require.FileExists(t, filepath.Join(main, ".git", "MERGE_HEAD"), "git left the merge in progress")

		h.mustGit(t, main, "merge", "--abort")
		require.Empty(t, status(), "git merge --abort put the checkout back past the check")
		require.NoFileExists(t, filepath.Join(main, ".git", "MERGE_HEAD"))
	})

	t.Run("a refused commit keeps its words", func(t *testing.T) {
		h.setAnswer(held)
		write("work.txt", "work\n")
		h.mustGit(t, main, "add", "work.txt")
		code, out := h.git(t, main, "commit", "-m", "work")
		lcRequireRefused(t, code, out)
		require.NotContains(t, out, "has already written")
		require.NotContains(t, out, "git reset", "a refused commit leaves the caller's own work staged")
		require.Equal(t, "A  work.txt", status())
	})
}
