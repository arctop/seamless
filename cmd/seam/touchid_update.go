package main

// The Touch ID app follows seam (plan:client-updates, decision A): when the
// installed Seamless Approve is older than this seam, a session start
// refreshes it to this seam's release, with no re-enrollment.

import (
	"context"

	"github.com/arctop/seamless/internal/config"
)

// touchIDUpdateJob decides, at a session start, whether the installed Touch ID
// app should be refreshed: it returns the arguments of a detached run of this
// seam, or nil when there is nothing to do. It runs on every session start, so
// it must stay cheap: no network, a stat and a small file read at most.
//
// Placeholder until step A of plan:client-updates: it never starts anything.
func touchIDUpdateJob(_ context.Context, _ *env, _ config.Config) []string {
	return nil
}
