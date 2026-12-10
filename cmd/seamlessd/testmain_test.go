package main

import (
	"os"
	"testing"
)

// TestMain keeps every test in this package off the machine's real Claude Code
// managed settings. A developer machine can carry them (an agent guard writes
// /Library/Application Support/ClaudeCode/managed-settings.json), and doctor and
// install-hooks read them, so without this a hooks test would judge or skip
// events by what happens to be installed on the host. A test that wants managed
// settings points claudeManagedSettingsDir at a temp dir (useManagedSettingsDir).
//
// It also raises the peer_auth edge's read bound (edgeReadBound) to the hook
// rigs' own (paHookTimeout): on a machine other suites load, a quarter second
// can pass before a lease read runs, and the rigs' leased views would close
// at random. The tests of the bound set peerLeases.bound themselves.
func TestMain(m *testing.M) {
	claudeManagedSettingsDir = func() string { return "" }
	edgeReadBound = paHookTimeout
	os.Exit(m.Run())
}
