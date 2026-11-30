//go:build !windows

package main

import "golang.org/x/sys/unix"

// dirWritableByMe reports whether this account may create files in dir: one
// access(2) call, which a session start can afford, never a probe file.
func dirWritableByMe(dir string) bool {
	return unix.Access(dir, unix.W_OK) == nil
}
