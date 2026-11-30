//go:build unix

package main

import "golang.org/x/sys/unix"

// dirWritableQuiet reports whether this account may create files in dir
// with one access(2) call: doctor's client.update row judges the install the
// follower would update without creating a probe file in it, as
// dirWritable does.
func dirWritableQuiet(dir string) bool {
	return unix.Access(dir, unix.W_OK) == nil
}
