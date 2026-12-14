package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// seam approve C-XXXX (plan dispatcher-hub, DA-T4): the conversation's facts,
// the requester's words labeled as its own, the sessions to pick from, the
// duration and the release (no unless the owner says yes), then the commit
// through sudo -k as the daemon's account, naming exactly what was chosen.
// Generic names only.

const (
	convID    = "01M9VCONVERSATION000007F3K"
	convHub   = "01M9VSESSIONHUB00000000001"
	convSafe  = "01M9VSESSIONSAFE0000000001"
	convSafe2 = "01M9VSESSIONSAFE0000000002"
)

func convOneJSON(t *testing.T, state string) string {
	t.Helper()
	one := conversationOne{Terminal: testTerminal, Page: "https://seamless.example.org/console/board/conversations/" + convID}
	one.Conversation = conversationFacts{ID: convID, Short: "C-7F3K", State: state, Project: "example-co-safe",
		Isolation: "sealed", Reason: "compare the rotation notes", Duration: "session", Durations: []string{"session", "1h", "4h"},
		MaxLease: "8h0m0s", Requester: conversationParty{Session: convHub, Name: "_example_hub:cc/hub-a",
			Account: "_example_hub", Home: "example-co-app"},
		Suggested: convSafe2,
		Candidates: []conversationParty{{Session: convSafe, Name: "cc/safe-a", Home: "example-co-safe", Started: fixedNow},
			{Session: convSafe2, Name: "cc/safe-b", Home: "example-co-safe", Started: fixedNow}},
		ReleaseLine: "the requester's session may also write what it hears into its own home's unit",
		Line: "this lets _example_hub:cc/hub-a (account _example_hub) and a session working in example-co-safe send each " +
			"other free text across the fence between their projects, and nothing else",
		ExpiresAt: fixedNow.Add(15 * time.Minute), Digest: "sha256:" + strings.Repeat("ab", 32)}
	one.Conversation.Limits.MaxMessages, one.Conversation.Limits.MaxBytes, one.Conversation.Limits.MaxTextBytes = 200, 262144, 4096
	return mustJSON(t, one)
}

func convArgv(tail ...string) []string {
	return append([]string{"/usr/bin/sudo", "-k", "-u", "_seamless", "/usr/bin/env",
		"SEAMLESS_CONFIG=/opt/seamless/seamless.yaml", "/opt/seamless/bin/seamlessd", "approve"}, tail...)
}

func TestApprove_BoardConversation(t *testing.T) {
	table := map[string]string{"GET /console/board/conversations/C-7F3K": convOneJSON(t, "requested")}
	digest := "sha256:" + strings.Repeat("ab", 32)

	// Enter picks the requester's suggestion, Enter the default duration, y
	// the release, y the opening.
	rig := newApproveRig(t, routes(t, table), "\n\ny\ny\n")
	require.Equal(t, 0, rig.run("C-7F3K"), rig.errb.String())
	out := rig.out.String()
	require.Contains(t, out, "The agent's own words: \"compare the rotation notes\"")
	require.Contains(t, out, "  2  cc/safe-b, started ")
	require.Contains(t, out, "(the requester's suggestion)")
	require.Contains(t, out, "If approved: this lets _example_hub:cc/hub-a (account _example_hub) and cc/safe-b send each other")
	require.Contains(t, out, "With the release: ")
	require.Equal(t, append(slices.Clone(passwordlessProbe), convArgv(convID, "--session", convSafe2, "--for", "session",
		"--digest", digest, "--release")), rig.runner.recorded())

	// Session 1, 1h, no release (the default): no --release on the commit.
	rig = newApproveRig(t, routes(t, table), "1\n1h\n\ny\n")
	require.Equal(t, 0, rig.run("C-7F3K"), rig.errb.String())
	require.Equal(t, convArgv(convID, "--session", convSafe, "--for", "1h", "--digest", digest), rig.runner.recorded()[2])
	require.NotContains(t, rig.out.String(), "With the release")

	// d at the pick denies it; anything else at the end changes nothing.
	rig = newApproveRig(t, routes(t, table), "d\n")
	require.Equal(t, 0, rig.run("C-7F3K"), rig.errb.String())
	require.Equal(t, convArgv(convID, "--deny"), rig.runner.recorded()[2])
	rig = newApproveRig(t, routes(t, table), "\n\n\nno\n")
	require.Equal(t, 0, rig.run("C-7F3K"), rig.errb.String())
	require.Empty(t, rig.runner.recorded())
	require.Contains(t, rig.out.String(), "Nothing changed.")

	// One that is not waiting is not decided; --access is a grant's.
	rig = newApproveRig(t, routes(t, map[string]string{"GET /console/board/conversations/C-7F3K": convOneJSON(t, "open")}), "")
	require.NotEqual(t, 0, rig.run("C-7F3K"))
	require.Contains(t, rig.errb.String(), "is open, not waiting for a decision")
	rig = newApproveRig(t, routes(t, table), "")
	require.NotEqual(t, 0, rig.run("C-7F3K", "--access", "read-write"))
	require.Contains(t, rig.errb.String(), "--access is a grant's")
	require.Empty(t, rig.runner.recorded())
}
