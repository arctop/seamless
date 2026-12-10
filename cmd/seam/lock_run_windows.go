//go:build windows

package main

import (
	"errors"
	"os"
	"os/exec"
)

// lrSignals are the signals a run forwards: Windows delivers only an
// interrupt to a console program.
var lrSignals = []os.Signal{os.Interrupt}

// lrOwnGroup leaves the command in the run's console group: Windows has no
// process group to signal.
func lrOwnGroup(*exec.Cmd) {}

// lrForward ends the command: Windows cannot send it an interrupt.
func lrForward(c *exec.Cmd, _ os.Signal) {
	if c.Process != nil {
		_ = c.Process.Kill() //nolint:errcheck // already gone is the outcome wanted
	}
}

// lrSignalNumber is SIGINT's number, the one a console interrupt stands for.
func lrSignalNumber(os.Signal) int { return 2 }

// lrStatus is the command's exit code.
func lrStatus(_ *exec.Cmd, err error) int {
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return 1
}
