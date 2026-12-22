//go:build !windows

package main

// scripts/host-lock.sh, which `make test` and `make test-race` run their test
// step through: first against a stand-in seam that answers as each row says,
// then against the seam binary of this tree and the stand-in daemon, which
// holds the script to what seam really prints. No row reaches a real daemon or
// a real lock: every inherited SEAMLESS_* variable, CI and GITHUB_ACTIONS are
// dropped, and so is what a make that started the tests hands down (check and
// CI pass TESTFLAGS=-count=1). PATH holds the test's own folder and the
// system's.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// hlScript is the script, from this package's folder.
const hlScript = "../../scripts/host-lock.sh"

// hlFakeSeam logs its arguments and answers `lock list --host` with HL_LIST
// (exit HL_LIST_EXIT). `lock run` exits 75 with seam's line when HL_RUN_FAILS
// is set, and otherwise runs the command after -- with HL_LOCKED=1.
const hlFakeSeam = `#!/bin/sh
echo "$*" >>"$HL_LOG"
case "$1 $2" in
"lock list")
	printf '%s\n' "$HL_LIST"
	exit "${HL_LIST_EXIT:-0}"
	;;
"lock run")
	if [ -n "${HL_RUN_FAILS:-}" ]; then
		echo "seam lock run: $HL_RUN_FAILS" >&2
		exit 75
	fi
	while [ "$1" != -- ]; do shift; done
	shift
	HL_LOCKED=1 exec "$@"
	;;
esac
exit 2
`

// hlFakeGo answers `go list` with as many packages as HL_PKGS says, and says
// what else it is asked to do, and under which hold.
const hlFakeGo = `#!/bin/sh
if [ "$1" != list ]; then
	echo "go $* held=$SEAMLESS_LOCK_HELD"
	exit
fi
i=0
while [ "$i" -lt "${HL_PKGS:-3}" ]; do echo "example.com/p$i"; i=$((i + 1)); done
`

const (
	hlFree    = "HOST example-host gate  free 0/1"
	hlRunLine = "lock run --host-lock gate --lease 300 --timeout 90m -- "
)

// hlDir makes a folder holding the stand-in go, and seam when it is not "".
func hlDir(t *testing.T, seam string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go"), []byte(hlFakeGo), 0o755))
	if seam != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "seam"), []byte(seam), 0o755))
	}
	return dir
}

// hlCmd is the script over ./... running step in sh, with dir first on PATH.
func hlCmd(t *testing.T, dir string, env []string, step string) (*exec.Cmd, *strings.Builder, *strings.Builder) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, hlScript, "./...", "sh", "-c", step)
	for _, kv := range lcCleanEnv(os.Environ()) {
		k, _, _ := strings.Cut(kv, "=")
		if k != "CI" && k != "GITHUB_ACTIONS" && k != "GO" && !strings.HasPrefix(k, "MAKE") && k != "MFLAGS" && k != "TESTFLAGS" {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(append(cmd.Env, "PATH="+dir+":/usr/bin:/bin"), env...)
	var out, errb strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errb
	return cmd, &out, &errb
}

// hlCode is a finished command's exit status.
func hlCode(t *testing.T, err error) int {
	t.Helper()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	require.NoError(t, err)
	return 0
}

func TestHostLockScript(t *testing.T) {
	for _, tc := range []struct {
		name   string
		noSeam bool
		env    []string
		step   string // default: say whether it ran under the lock, exit 0

		stdout string
		stderr []string // its lines, in order
		code   int
		calls  int  // how many times seam was asked anything
		runs   bool // whether the last of them was `seam lock run`
	}{
		{name: "a declared lock is held around the step",
			env: []string{"HL_LIST=" + hlFree}, stdout: "locked=1", calls: 2, runs: true},
		{name: "a busy one is waited for the same way",
			env:    []string{"HL_LIST=HOST example-host gate  busy 1/1 by 1 session  2 waiting"},
			stdout: "locked=1", calls: 2, runs: true},
		{name: "the step's own status is the script's",
			env: []string{"HL_LIST=" + hlFree}, step: "exit 3", code: 3, calls: 2, runs: true},

		{name: "CI never asks", env: []string{"CI=true", "HL_LIST=" + hlFree}, stdout: "locked="},
		{name: "nor does GitHub Actions", env: []string{"GITHUB_ACTIONS=true", "HL_LIST=" + hlFree}, stdout: "locked="},
		{name: "no seam on PATH", noSeam: true, stdout: "locked="},
		{name: "no host lock", env: []string{"HL_LIST=(no host locks)"}, stdout: "locked=", calls: 1},
		{name: "a host lock of another name",
			env: []string{"HL_LIST=HOST example-host land  free 0/1"}, stdout: "locked=", calls: 1},
		{name: "a declaration the owner has not approved",
			env: []string{"HL_LIST=HOST example-host gate  waits for the owner's approval"}, stdout: "locked=", calls: 1},
		{name: "two packages take no lock",
			env: []string{"HL_LIST=" + hlFree, "HL_PKGS=2"}, stdout: "locked=", calls: 1},
		{name: "nor do patterns that name none",
			env: []string{"HL_LIST=" + hlFree, "HL_PKGS=0"}, stdout: "locked=", calls: 1},

		{name: "a daemon that does not answer is said once",
			env:    []string{"HL_LIST=error: connect to seamlessd: refused", "HL_LIST_EXIT=1"},
			stdout: "locked=", calls: 1,
			stderr: []string{"host-lock: running without the host's gate lock, if it has one: error: connect to seamlessd: refused"}},
		{name: "exit 75 runs the step without the lock, with one warning",
			env:    []string{"HL_LIST=" + hlFree, "HL_RUN_FAILS=timed out after 90m0s waiting for HOST example-host gate"},
			stdout: "locked=", calls: 2, runs: true,
			stderr: []string{"seam lock run: timed out after 90m0s waiting for HOST example-host gate",
				"host-lock: the host's gate lock failed (seam lock run says why above), so running without it"}},
		{name: "and the step's status is still the script's",
			env: []string{"HL_LIST=" + hlFree, "HL_RUN_FAILS=no answer"}, step: "exit 4", code: 4, calls: 2, runs: true,
			stderr: []string{"seam lock run: no answer",
				"host-lock: the host's gate lock failed (seam lock run says why above), so running without it"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seam := hlFakeSeam
			if tc.noSeam {
				seam = ""
			}
			step := tc.step
			if step == "" {
				step = `echo "locked=$HL_LOCKED"`
			}
			log := filepath.Join(t.TempDir(), "seam.log")
			cmd, out, errb := hlCmd(t, hlDir(t, seam), append(tc.env, "HL_LOG="+log), step)
			require.Equal(t, tc.code, hlCode(t, cmd.Run()), errb.String())
			require.Equal(t, tc.stdout, strings.TrimSpace(out.String()))
			require.Equal(t, strings.Join(tc.stderr, "\n"), strings.TrimSpace(errb.String()))

			var calls []string
			if b, err := os.ReadFile(log); err == nil {
				calls = strings.Split(strings.TrimSpace(string(b)), "\n")
			}
			require.Len(t, calls, tc.calls)
			for i, c := range calls {
				if i == 0 {
					require.Equal(t, "lock list --host", c)
				} else {
					require.Equal(t, hlRunLine+"sh -c "+step, c)
				}
			}
			require.Equal(t, tc.runs, len(calls) == 2)
		})
	}
}

// The script against this tree's seam: its reading of `seam lock list --host`
// and of a server with repo locks off is of what seam prints, a run inside a
// run that holds the lock passes through, and a signal to the script alone
// ends the step and frees the lock.
func TestHostLockScript_WithSeam(t *testing.T) {
	bin := hlDir(t, "")
	build := exec.Command("go", "build", "-buildvcs=false", "-o", filepath.Join(bin, "seam"), ".")
	out, err := build.CombinedOutput()
	require.NoError(t, err, "go build ./cmd/seam: %s", out)
	seamEnv := func(t *testing.T, fx *daemonFixture) []string {
		home := t.TempDir()
		cfg := filepath.Join(home, "seamless.yaml")
		require.NoError(t, os.WriteFile(cfg, []byte("server_url: \""+fx.srv.URL+"\"\nmcp:\n  api_key: \"hl-key\"\nupdate:\n  check: false\n"), 0o600))
		return []string{"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "SEAMLESS_CONFIG=" + cfg}
	}

	t.Run("holds and releases", func(t *testing.T) {
		fx := lrFixture(t, true, lrAcquired)
		cmd, stdout, stderr := hlCmd(t, bin, seamEnv(t, fx), `echo "held=$SEAMLESS_LOCK_HELD"; exit 3`)
		require.Equal(t, 3, hlCode(t, cmd.Run()), stderr.String())
		require.Contains(t, stdout.String(), "held="+lrGateID+":")
		require.Empty(t, stderr.String())
		require.Equal(t, []string{"locks_list", "locks_list", "locks_acquire", "locks_release"}, lrCallNames(fx))
		require.EqualValues(t, 300, fx.lqCalls()[2].args["lease_seconds"])
	})

	t.Run("passes through a run that holds it", func(t *testing.T) {
		// Every acquire after the first is told to wait, as one from inside
		// the hold would be at one slot.
		fx := lrFixture(t, true, func(n int64) string {
			if n == 1 {
				return lrAcquired(n)
			}
			return `{"lock":` + lrGateJSON(1, 1) + `,"acquired":false,"queued":true,"position":1}`
		})
		cmd, stdout, stderr := hlCmd(t, bin, seamEnv(t, fx), "echo ran; exit 5")
		script, err := filepath.Abs(hlScript)
		require.NoError(t, err)
		cmd.Path = filepath.Join(bin, "seam")
		cmd.Args = append([]string{"seam", "lock", "run", "--host-lock", "gate", "--", script}, cmd.Args[1:]...)
		require.Equal(t, 5, hlCode(t, cmd.Run()), stderr.String())
		require.Equal(t, "ran\n", stdout.String())
		require.Contains(t, stderr.String(), "HOST example-host gate is held by the enclosing seam lock run")
		require.NotContains(t, stderr.String(), "host-lock:")
		require.Equal(t, []string{"locks_list", "locks_acquire", "locks_list", "locks_list", "locks_release"}, lrCallNames(fx),
			"the inner run asks for no slot")
	})

	// make is then the nearest process above seam, and only this test's own
	// process, further up, is stamped with a session.
	t.Run("make takes it as the agent that ran make", func(t *testing.T) {
		mk, err := exec.LookPath("make")
		if err != nil {
			t.Skip("no make")
		}
		for target, step := range map[string]string{
			"test":      "go run ./cmd/testshard -- ./... held=" + lrGateID,
			"test-race": "go run ./cmd/testshard -race -timeout 20m -- ./... held=" + lrGateID,
		} {
			agent := fmt.Sprintf("%d.", os.Getpid())
			var fx *daemonFixture
			fx = newDaemonFixture(t, map[string]toolFunc{
				"locks_list": func(map[string]any) toolReply {
					bound := strings.HasPrefix(fx.lastHeader("locks_list").Get(agentProcessHeader), agent)
					return toolReply{text: fmt.Sprintf(`{"locks":[%s],"caller_bound":%t}`, lrGateJSON(0, 0), bound)}
				},
				"locks_acquire": fixedReply(lrAcquired(1)),
				"locks_release": fixedReply(`{"lock":` + lrGateJSON(0, 0) + `,"released":true}`),
			}, nil, "")
			cmd, stdout, stderr := hlCmd(t, bin, seamEnv(t, fx), "")
			cmd.Path, cmd.Args = mk, []string{"make", "-C", "../..", "--no-print-directory", target, "GO=" + filepath.Join(bin, "go")}
			require.Equal(t, 0, hlCode(t, cmd.Run()), stderr.String())
			require.Contains(t, stdout.String(), step, target)
			require.Empty(t, stderr.String(), target)
			calls := fx.lqCalls()
			require.Equal(t, "locks_release", calls[len(calls)-1].name)
			for _, c := range calls {
				if c.name != "locks_list" {
					require.True(t, strings.HasPrefix(c.header.Get(agentProcessHeader), agent), c.name)
				}
			}
		}
	})

	t.Run("repo locks off says nothing", func(t *testing.T) {
		fx := newDaemonFixture(t, map[string]toolFunc{"recall": fixedReply(`{}`)}, nil, "")
		cmd, stdout, stderr := hlCmd(t, bin, seamEnv(t, fx), "echo ran")
		require.Equal(t, 0, hlCode(t, cmd.Run()), stderr.String())
		require.Equal(t, "ran\n", stdout.String())
		require.Empty(t, stderr.String())
	})

	for sig, name := range map[syscall.Signal]string{syscall.SIGTERM: "TERM", syscall.SIGINT: "INT"} {
		t.Run("a "+name+" to the script ends the step", func(t *testing.T) {
			fx := lrFixture(t, true, lrAcquired)
			started := filepath.Join(t.TempDir(), "started")
			// The step answers the signal with a status of its own, so a
			// script that did not wait for it would exit 128 and the signal's
			// number instead. It ends its sleep itself: a shell's background
			// command ignores INT, and would hold the output open.
			cmd, stdout, stderr := hlCmd(t, bin, seamEnv(t, fx),
				`sleep 50 & trap 'kill $!; exit 7' `+name+`; touch "`+started+`"; wait; echo finished`)
			require.NoError(t, cmd.Start())
			require.Eventually(t, func() bool { _, err := os.Stat(started); return err == nil }, 30*time.Second, 10*time.Millisecond)
			require.NoError(t, cmd.Process.Signal(sig))
			require.Equal(t, 7, hlCode(t, cmd.Wait()), stderr.String())
			require.Empty(t, stdout.String())
			require.NotContains(t, stderr.String(), "host-lock:")
			names := lrCallNames(fx)
			require.Equal(t, "locks_release", names[len(names)-1])
		})
	}
}
