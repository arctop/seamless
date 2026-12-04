//go:build windows

package main

// TestMain on Windows, where lock_check_hooks_test.go's (!windows) is not
// built. It stubs the hook's two real spawners as that one does, so a test
// that forgets to pass its own fails with the stub's words, whatever
// spawnDetached does on Windows now or later. The repo-lock wrapper half of
// that TestMain is not here: its end-to-end tests are not built on Windows.

import (
	"errors"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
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
