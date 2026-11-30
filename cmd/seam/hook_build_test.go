package main

// The build headers a hook carries (plan:client-updates): every hook names
// this seam's build, so the daemon can say when the seam a computer's hooks
// run has fallen behind it; and a session start hands its follow-ups the
// server's build without ever blocking the agent on them.

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/update"
)

func TestRunHook_EveryHookNamesThisSeamsBuild(t *testing.T) {
	for _, event := range []string{"session-start", "user-prompt-submit", "stop"} {
		t.Run(event, func(t *testing.T) {
			e, got := captureHookServer(t, `{"session_id":"abc","cwd":`+quote(t.TempDir())+`,"user_prompt":"hi"}`)
			o := &hookOpts{spawnExe: func(string, []string) error { return nil }}
			require.NoError(t, runHook(context.Background(), e, o, []string{event}))
			require.NotNil(t, *got)
			require.Equal(t, buildToken(), (*got).Header.Get(update.SeamBuildHeader))
		})
	}
}

// A test build is a source build: its token is never read as a release, so
// no daemon ever counts it as a seam that is behind or ahead.
func TestBuildToken_TestBinaryIsASourceBuild(t *testing.T) {
	require.False(t, isReleaseBuild())
	_, ok := update.ParseBuild(buildToken())
	require.False(t, ok, buildToken())
}
