//go:build !unix

package main

import "errors"

// lockTouchIDUpdate takes no lock here: seam touchid update stops at
// errTouchIDNotMac before it would, since the Touch ID approver is macOS only.
func lockTouchIDUpdate(string) (func(), error) {
	return nil, errors.New("the Touch ID approver exists only on macOS")
}
