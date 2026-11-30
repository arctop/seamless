package main

// A client computer's own binaries follow the server it dials
// (plan:client-updates, decision D-1): when the server's answer to a session
// start names a newer release than this seam, the hook starts an unattended
// update of this computer's seamlessd and seam to exactly that release.

import (
	"context"

	"github.com/arctop/seamless/internal/config"
)

// clientUpdateJob decides, at a session start, whether this computer's own
// binaries should follow the server: it returns the program to start detached
// (the seamlessd beside this seam) and its arguments, or "" and nil when there
// is nothing to do. serverBuild is the update.ServerBuildHeader the daemon
// answered with, "" when it sent none. It runs on every session start, so it
// must stay cheap: no network, a few file reads at most.
//
// Placeholder until step C of plan:client-updates: it never starts anything.
func clientUpdateJob(_ context.Context, _ *env, _ config.Config, _ string) (exe string, args []string) {
	return "", nil
}
