//go:build !windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// lrSignals are the signals a run forwards to its command's process group.
var lrSignals = []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP}

// lrOwnGroup runs the command in a process group of its own, so a forwarded
// signal reaches every process it started (a gate's many test binaries).
func lrOwnGroup(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// lrForward sends sig to the command's process group.
func lrForward(c *exec.Cmd, sig os.Signal) {
	s, ok := sig.(syscall.Signal)
	if !ok || c.Process == nil {
		return
	}
	if err := syscall.Kill(-c.Process.Pid, s); err != nil {
		_ = c.Process.Signal(sig) //nolint:errcheck // the group is gone; the process itself is the last to try
	}
}

// lrSignalNumber is sig's number, for a 128+N exit.
func lrSignalNumber(sig os.Signal) int {
	if s, ok := sig.(syscall.Signal); ok {
		return int(s)
	}
	return 0
}

// lrStatus is the command's exit status: its code, or 128+N when signal N
// ended it.
func lrStatus(c *exec.Cmd, err error) int {
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return 1
	}
	if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return exit.ExitCode()
}
