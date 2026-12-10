package core

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMemoryDigest_FollowsWhatTheMemorySays(t *testing.T) {
	base := Memory{Kind: KindConstraint, Project: "app", Name: "no-force-push",
		Description: "never force-push main", Body: "Rebase locally instead.\n"}
	d := MemoryDigest(base)
	require.Len(t, d, 64)
	require.Equal(t, d, MemoryDigest(base), "deterministic")

	same := base
	same.Favorite, same.Tags, same.ID, same.FilePath = true, []string{"x"}, "01X", "memory/app/no-force-push.md"
	require.Equal(t, d, MemoryDigest(same), "a star, a tag or a path tells an agent nothing new")

	for name, mut := range map[string]func(*Memory){
		"kind":        func(m *Memory) { m.Kind = KindGotcha },
		"project":     func(m *Memory) { m.Project = "" },
		"name":        func(m *Memory) { m.Name = "no-force-push-2" },
		"description": func(m *Memory) { m.Description += "!" },
		"body":        func(m *Memory) { m.Body += "Unless asked.\n" },
	} {
		m := base
		mut(&m)
		require.NotEqual(t, d, MemoryDigest(m), "changing the %s lapses a confirmation", name)
	}

	// Text cannot be shifted across a field boundary into the same digest.
	a := Memory{Description: "a|b", Body: "c"}
	b := Memory{Description: "a", Body: "b|c"}
	require.NotEqual(t, MemoryDigest(a), MemoryDigest(b))
}

// A memory matches the digest of what it says, and of the same text one final
// newline short (a body written without one gains it in its file); any other
// difference does not match.
func TestMemoryDigestMatches_ToleratesOneFinalNewline(t *testing.T) {
	given := Memory{Kind: KindGotcha, Project: "app", Name: "flaky-boot", Description: "the boot races", Body: "Wait for the socket."}
	digest := MemoryDigest(given)
	inFile := given
	inFile.Body += "\n"
	require.True(t, MemoryDigestMatches(given, digest))
	require.True(t, MemoryDigestMatches(inFile, digest), "the file's final newline still matches")

	twice := given
	twice.Body += "\n\n"
	require.False(t, MemoryDigestMatches(twice, digest), "one newline, not two")
	edited := inFile
	edited.Body = "Wait for the socket, then retry.\n"
	require.False(t, MemoryDigestMatches(edited, digest))
	triggered := inFile
	triggered.Triggers = []MemoryTrigger{{Tool: TriggerToolBash, Command: `make\s+install`, Mode: TriggerModeWarn}}
	require.False(t, MemoryDigestMatches(triggered, digest), "a trigger is part of what the memory says")
	require.False(t, MemoryDigestMatches(given, ""))
}

// A trigger's message is part of what the memory says, so it is part of the
// digest; a trigger without one digests exactly as before messages existed,
// so no confirmation stamped then lapses; and the message's mark keeps text
// from shifting between entries into the same digest.
func TestMemoryDigest_TriggerMessage(t *testing.T) {
	base := Memory{Kind: KindGotcha, Project: "app", Name: "flaky-boot", Description: "the boot races", Body: "Wait.\n",
		Triggers: []MemoryTrigger{{Tool: TriggerToolBash, Command: `make\s+install`}}}

	// The encoding a release before messages digested, written out.
	old := "6:gotcha|3:app|10:flaky-boot|14:the boot races|6:Wait.\n|" +
		"triggers1|4:Bash|14:make\\s+install|4:warn|"
	require.Equal(t, fmt.Sprintf("%x", sha256.Sum256([]byte(old))), MemoryDigest(base),
		"a trigger without a message digests as it always did")

	withMessage := base
	withMessage.Triggers = []MemoryTrigger{{Tool: TriggerToolBash, Command: `make\s+install`,
		Message: "make install replaces the live daemon"}}
	require.NotEqual(t, MemoryDigest(base), MemoryDigest(withMessage), "adding a message lapses a confirmation")
	reworded := withMessage
	reworded.Triggers = []MemoryTrigger{{Tool: TriggerToolBash, Command: `make\s+install`,
		Message: "make install is fine here"}}
	require.NotEqual(t, MemoryDigest(withMessage), MemoryDigest(reworded), "and so does rewording one")
	require.True(t, MemoryDigestMatches(withMessage, MemoryDigest(withMessage)))

	// Two lists whose fields line up once the marks are taken away.
	a := Memory{Triggers: []MemoryTrigger{
		{Tool: TriggerToolBash, Command: "c1", Message: "Bash"},
		{Tool: TriggerToolBash, Command: "warn"},
	}}
	b := Memory{Triggers: []MemoryTrigger{
		{Tool: TriggerToolBash, Command: "c1"},
		{Tool: TriggerToolBash, Command: "Bash", Message: "warn"},
	}}
	require.NotEqual(t, MemoryDigest(a), MemoryDigest(b))
}
