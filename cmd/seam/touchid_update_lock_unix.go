//go:build unix

package main

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// lockTouchIDUpdate takes flock(2)'s exclusive lock on the file at path,
// creating it 0600, without waiting: errTouchIDUpdateBusy when another seam
// holds it. The lock belongs to the open file, so a run that dies in any way
// drops it with its descriptors, and nothing is ever stale; for the same
// reason the file is never removed (cmd/seamlessd/filelock.go says why at
// length). unlock releases it.
func lockTouchIDUpdate(path string) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errTouchIDUpdateBusy
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	// Closing the only descriptor of the open file releases its lock: Go
	// opens files close-on-exec, so no program this run starts holds it.
	return func() { _ = f.Close() }, nil
}
