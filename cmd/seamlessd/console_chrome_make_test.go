//go:build !windows

package main

// `make console-chrome` and the check that keeps it to the desktop session of
// the account it runs as (_own-desktop). No row can start a browser: BIN_DIR is
// the test's own folder, where a stand-in seamlessd logs what it is asked, and
// GO is a stand-in that logs the build. uname and launchctl are stand-ins too,
// so every row runs the same on macOS and Linux.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMakeConsoleChromeNeedsTheAccountsOwnDesktop(t *testing.T) {
	makeBin, err := exec.LookPath("make")
	if err != nil {
		t.Skip("no make on PATH")
	}
	uid := strconv.Itoa(os.Getuid())

	for _, tc := range []struct {
		name, uname, session, owner string
		opens                       bool
	}{
		{name: "the account's own desktop", uname: "Darwin", session: "Aqua", owner: uid, opens: true},
		{name: "an account nobody logs in to", uname: "Darwin", session: "System", owner: "0"},
		{name: "an ssh login", uname: "Darwin", session: "Background", owner: uid},
		{name: "sudo -u from another account's desktop", uname: "Darwin", session: "Aqua", owner: uid + "1"},
		{name: "launchctl does not answer", uname: "Darwin"},
		{name: "not a Mac, where console-open answers", uname: "Linux", opens: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			log := filepath.Join(dir, "log")
			stub := func(name, body string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755))
			}
			stub("seamlessd", `echo "seamlessd $*" >>"$CC_LOG"`)
			stub("go", `echo "go $1" >>"$CC_LOG"`)
			stub("uname", "echo "+tc.uname)
			if tc.session == "" {
				stub("launchctl", "exit 1")
			} else {
				stub("launchctl", `case "$1" in managername) echo `+tc.session+` ;; manageruid) echo `+tc.owner+` ;; *) exit 2 ;; esac`)
			}

			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, makeBin, "-C", "../..", "console-chrome",
				"BIN_DIR="+dir, "GO="+filepath.Join(dir, "go"))
			// A test run that make started inherits its flags and overrides.
			for _, kv := range os.Environ() {
				if k, _, _ := strings.Cut(kv, "="); !strings.HasPrefix(k, "MAKE") && k != "MFLAGS" {
					cmd.Env = append(cmd.Env, kv)
				}
			}
			cmd.Env = append(cmd.Env, "PATH="+dir+":/usr/bin:/bin", "CC_LOG="+log)
			out, err := cmd.CombinedOutput()

			logged, readErr := os.ReadFile(log)
			if tc.opens {
				require.NoError(t, err, "%s", out)
				require.NoError(t, readErr)
				require.Equal(t, "go build\ngo build\nseamlessd console-open --browser Google Chrome\n", string(logged))
				return
			}
			require.Error(t, err, "%s", out)
			require.Contains(t, string(out), "not this account's own desktop session")
			require.ErrorIs(t, readErr, os.ErrNotExist, "refused, but built or opened first: %s", logged)
		})
	}
}
