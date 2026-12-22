//go:build darwin || linux

package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// loAgentEnv makes the test binary play the agent of
// TestPeerAuthSocket_OrphanedLockRunReleases: the socket it reports to.
const loAgentEnv = "SEAMLESSD_TEST_LOCKRUN_AGENT"

// TestLockRunHelperAgent is that agent, in a process of its own. It connects to
// the test, which reads from the kernel who it is, waits for a byte, starts the
// command line it was given in a process group of its own, and exits when the
// test closes the connection, leaving the command running.
func TestLockRunHelperAgent(t *testing.T) {
	sock := os.Getenv(loAgentEnv)
	if sock == "" {
		t.Skip("run by TestPeerAuthSocket_OrphanedLockRunReleases")
	}
	conn, err := net.Dial("unix", sock)
	require.NoError(t, err)
	buf := make([]byte, 1)
	_, err = conn.Read(buf)
	require.NoError(t, err)
	args := os.Args[1:]
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	logFile, err := os.Create(filepath.Join(filepath.Dir(sock), "run.log"))
	require.NoError(t, err)
	cmd := exec.Command(args[0], args[1:]...) //nolint:gosec // the test's own command line
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, cmd.Start())
	_, _ = conn.Read(buf) // the test hangs up
	os.Exit(0)
}

// A `seam lock run` outlives the agent that started it, over the daemon's real
// socket: the kernel no longer reports the agent among the run's ancestors, and
// the run still lets go of its lock when its command ends, rather than leaving
// it held until the lease lapses. The seam binary, the socket, the process tree
// and its end are all real; the account is the test's own uid, family-shaped.
func TestPeerAuthSocket_OrphanedLockRunReleases(t *testing.T) {
	ctx := context.Background()
	cfg := raPolicy()
	cfg.Restricted = []config.RestrictedAccount{{Account: raAccount, Family: f8Co}}
	d := newRADaemonFor(t, cfg)
	storetest.FenceFamily(t, d.db, f8Co, core.IsolationConfidential, map[string]core.Isolation{f8App: core.IsolationOpen})
	require.NoError(t, store.SetFeaturesConfig(ctx, d.db, config.Features{FamilyFences: true, RepoLocks: true}))
	me := uint32(os.Geteuid())
	policy, err := access.New(cfg, func(n string) (access.Account, error) {
		switch n {
		case "_example_owner":
			return access.Account{UID: me + 1000, Name: n}, nil
		case raAccount:
			return access.Account{UID: me, Name: n}, nil
		}
		return access.Account{}, fmt.Errorf("no %s", n)
	})
	require.NoError(t, err)

	dir, err := os.MkdirTemp("", "lo") // short: a socket path is at most 104 bytes on macOS
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	require.NoError(t, err)
	srv := &http.Server{Handler: peerHandler(policy, storeLeases(d.db), slog.New(slog.NewTextHandler(io.Discard, nil)), d.mux),
		ConnContext: peerConnContext}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	host := config.Hostname()
	gate, err := store.DeclareHostLock(ctx, d.db, store.HostLockDeclaration{Name: "gate", Host: host,
		Projects: []string{f8App}, State: core.RepoLockActive}, time.Now().UTC())
	require.NoError(t, err)

	// The agent, told apart by the kernel, and its session.
	agentSock := filepath.Join(dir, "a.sock")
	agentLn, err := net.Listen("unix", agentSock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = agentLn.Close() })
	held, done, log := filepath.Join(dir, "held"), filepath.Join(dir, "done"), filepath.Join(dir, "run.log")
	runner := cmNewSeamRunner(t, sock)
	agent := exec.Command(os.Args[0], "-test.run=^TestLockRunHelperAgent$", "-test.timeout=5m", "--", //nolint:gosec // the test binary
		runner.bin, "lock", "run", "--host-lock", "gate", "--lease", "600", "--", "/bin/sh", "-c",
		`echo "$PPID" > "$0.new" && mv "$0.new" "$0"; i=0; while [ ! -e "$1" ] && [ $i -lt 1200 ]; do sleep 0.05; i=$((i+1)); done`,
		held, done)
	agent.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + runner.home, "TMPDIR=" + os.TempDir(), "LANG=C", "NO_COLOR=1",
		"SEAMLESS_CONFIG=" + runner.cfgPath, loAgentEnv + "=" + agentSock}
	require.NoError(t, agent.Start())
	reaped := false
	runPID := 0
	t.Cleanup(func() {
		_ = os.WriteFile(done, nil, 0o600)
		if !reaped {
			_ = agent.Process.Kill()
			_ = agent.Wait()
		}
		if runPID > 0 && t.Failed() {
			_ = syscall.Kill(runPID, syscall.SIGTERM)
		}
	})
	require.NoError(t, agentLn.(*net.UnixListener).SetDeadline(time.Now().Add(time.Minute)))
	conn, err := agentLn.Accept()
	require.NoError(t, err)
	peer, err := access.ReadPeer(conn)
	require.NoError(t, err)
	hops, err := peer.Chain()
	require.NoError(t, err)
	require.Equal(t, int32(agent.Process.Pid), hops[0].Token.PID)
	id, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, store.CreateSession(ctx, d.db, core.Session{ID: id, Name: "cc/orphaned", ProjectSlug: f8App,
		Status: core.SessionActive, Ambient: true, Host: host, ExternalSessionID: "orphaned", ExternalClient: "claude-code",
		Account: raAccount, CWD: "/work/co-app", CreatedAt: now, UpdatedAt: now}))
	require.NoError(t, store.SetSessionAgentProcess(ctx, d.db, id, hops[0].Token.AgentID()))
	_, err = conn.Write([]byte{1})
	require.NoError(t, err)

	said := func() string {
		b, err := os.ReadFile(log)
		if err != nil {
			return err.Error()
		}
		return string(b)
	}
	holds := func() []core.RepoLockHold {
		l, ok, err := store.RepoLockByID(ctx, d.db, gate.Lock.ID)
		require.NoError(t, err)
		require.True(t, ok)
		return l.Holds
	}
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(held)
		if err != nil {
			return false
		}
		runPID, err = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil
	}, time.Minute, 20*time.Millisecond, "the run never held its lock")
	got := holds()
	require.Len(t, got, 1, said())
	require.Equal(t, id, got[0].Session, "it holds as the agent's session")
	require.NotEmpty(t, got[0].Run)

	// The agent ends; its run goes on with the system's first process (or a
	// subreaper) above it.
	require.NoError(t, conn.Close())
	require.NoError(t, agent.Wait())
	reaped = true
	require.NoError(t, syscall.Kill(runPID, 0), "the run outlives its agent")
	require.Len(t, holds(), 1)

	require.NoError(t, os.WriteFile(done, nil, 0o600))
	require.Eventually(t, func() bool { return said() != "" || len(holds()) == 0 },
		time.Minute, 20*time.Millisecond, "the run neither released its lock nor said why not")
	require.Empty(t, said(), "the run has nothing to say: its lock is released")
	require.Empty(t, holds())
}
