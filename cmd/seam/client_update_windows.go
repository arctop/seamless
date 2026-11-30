//go:build windows

package main

import "os"

// dirWritableByMe reports whether this account may create files in dir.
// Windows answers with ACLs that no permission bit shows, so it creates and
// removes a probe file. A session start reaches it only once every cheaper
// gate has passed, and never while clientFollowSpawns is false on Windows.
func dirWritableByMe(dir string) bool {
	f, err := os.CreateTemp(dir, ".seamless-write-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return false
	}
	return os.Remove(name) == nil
}
