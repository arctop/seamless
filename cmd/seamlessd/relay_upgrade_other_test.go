//go:build !darwin && !linux

package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/relay"
)

// The relay runs on macOS and Linux only, and so does its upgrade: here
// `seamlessd relay upgrade` refuses with the relay's own line, --print too.
func TestRelayUpgrade_RunsOnMacOSAndLinuxOnly(t *testing.T) {
	for _, args := range [][]string{{"upgrade"}, {"upgrade", "--print"}} {
		err := runRelay(args)
		require.ErrorIs(t, err, relay.ErrUnsupported, "%v", args)
		require.Contains(t, err.Error(), "macOS and Linux only")
	}
}
