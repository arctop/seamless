package access

import (
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// Signal 0 through a pidfd: EPERM is a live process of another account (a
// relay or a peer_auth daemon judging the owner's agents), never a gone one.
func TestPidfdGone(t *testing.T) {
	require.False(t, pidfdGone(nil), "delivered: alive")
	require.False(t, pidfdGone(unix.EPERM), "another account's live process")
	require.True(t, pidfdGone(unix.ESRCH), "gone")
	require.True(t, pidfdGone(unix.EBADF), "anything else is not proof of life")
}
