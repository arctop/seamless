package approval

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
)

func TestTreeOf(t *testing.T) {
	tok := func(pid int32) access.ProcessToken {
		return access.ProcessToken{PID: pid, Version: uint64(pid) * 10, Boot: "boot-1"}
	}
	const claude = "/home/a/.local/share/claude/versions/2.1.0"
	cases := []struct {
		name      string
		programs  []string // the caller first
		hint      int      // index of the hop the client names, -1 for none, 99 for one outside the chain
		wantHops  int      // 0: nothing to mark
		wantAgent int
		noAgent   bool
	}{
		{"an agent's hook", []string{"seam", claude, "zsh", "tmux"}, 1, 2, 1, false},
		{"an agent's short-lived shell names itself", []string{"curl", "bash", claude, "zsh", "tmux"}, 1, 3, 2, false},
		{"a claim outside the chain", []string{"curl", "bash", claude, "zsh"}, 99, 3, 2, false},
		{"no claim at all", []string{"seam", claude, "zsh"}, -1, 2, 1, false},
		{"an agent started inside another agent's shell", []string{"seam", claude, "bash", "codex", "zsh", "sshd"}, 1, 4, 1, false},
		{"a job, its interpreter named", []string{"seam", "python3", "bash", "sshd"}, 1, 3, 1, true},
		{"a job, a shell alone above the caller", []string{"seam", "bash", "tmux"}, -1, 2, 1, true},
		{"a job that claims the multiplexer", []string{"seam", "zsh", "tmux"}, 2, 2, 1, true},
		{"a runtime that hosts an agent, named by the client", []string{"seam", "node", "zsh", "iTerm2"}, 1, 3, 1, true},
		{"unnamed hops are marked", []string{"", ""}, 1, 2, 1, true},
		{"only broad ancestors", []string{"tmux", "launchd"}, -1, 0, 0, false},
		{"no chain", nil, -1, 0, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			chain := make([]access.ProcessToken, len(c.programs))
			names := map[access.ProcessToken]string{}
			for i, p := range c.programs {
				chain[i] = tok(int32(100 + i))
				names[chain[i]] = p
			}
			hint := ""
			switch {
			case c.hint == 99:
				hint = tok(999).AgentID()
			case c.hint >= 0:
				hint = chain[c.hint].AgentID()
			}
			tree, ok := TreeOf(chain, func(t access.ProcessToken) string { return names[t] }, hint)
			require.Equal(t, c.wantHops > 0, ok)
			if !ok {
				return
			}
			require.Equal(t, chain[:c.wantHops], tree.Hops, "every hop from the caller up to the top one, no other")
			require.Equal(t, chain[c.wantAgent], tree.Agent)
			require.Len(t, tree.Keys(), c.wantHops)
			require.Equal(t, c.noAgent, tree.NoAgent)
			require.Equal(t, hint == "" || hint == chain[c.wantAgent].AgentID(), tree.Claimed(hint))
		})
	}
}

func TestTreeOf_PidOneIsNeverMarked(t *testing.T) {
	chain := []access.ProcessToken{{PID: 50, Version: 5, Boot: "b"}, {PID: 1, Version: 1, Boot: "b"}}
	tree, ok := TreeOf(chain, func(access.ProcessToken) string { return "" }, "")
	require.True(t, ok)
	require.Equal(t, chain[:1], tree.Hops)
}

func TestStampKeyAndEnded(t *testing.T) {
	local := access.ProcessToken{PID: 710, Version: 7100, Boot: "boot-1"}
	who := access.Principal{Socket: true, HasProcess: true, Chain: []access.ProcessToken{{PID: 700, Version: 7000, Boot: "boot-1"}, local}}
	require.Equal(t, local.Key(), StampKey(who, local.AgentID()))
	for _, bad := range []string{"", "710", "710.", ".7100", "0.5", "7x.1", "710.7100.1", "0710.7100"} {
		require.Empty(t, StampKey(who, bad), bad)
		require.False(t, StampEnded(who, bad, func(access.ProcessToken) bool { return true }), "%q names no process that ended", bad)
	}
	require.Empty(t, StampKey(access.Principal{}, local.AgentID()))

	ended := func(tok access.ProcessToken) bool { return tok != local }
	require.False(t, StampEnded(who, local.AgentID(), ended))
	require.True(t, StampEnded(who, "999.9", ended), "the kernel lists no such process")
	require.False(t, StampEnded(access.Principal{}, "999.9", ended), "no chain, no computer to ask")
	relay := access.Principal{Socket: true, HasProcess: true, Chain: []access.ProcessToken{{PID: 5, Version: 50, Boot: "b2", Relay: "01RELAY"}}}
	require.False(t, StampEnded(relay, "999.9", ended), "another computer's process is not known to have ended")
}

// TreeFor names a relay's chain by the relay's own report, and marks nothing
// when no report names it.
func TestTreeFor(t *testing.T) {
	agent := access.ProcessToken{PID: 710, Version: 7100, Boot: "boot-1"}
	chain := []access.ProcessToken{{PID: 700, Version: 7000, Boot: "boot-1"}, agent, {PID: 720, Version: 7200, Boot: "boot-1"}}
	names := func(tok access.ProcessToken) string {
		return map[int32]string{700: "seam", 710: "claude", 720: "zsh"}[tok.PID]
	}
	who := access.Principal{Socket: true, HasProcess: true, Chain: chain}
	tree, ok := TreeFor(who, names, "")
	require.True(t, ok)
	require.Equal(t, chain[:2], tree.Hops)
	require.Equal(t, agent, tree.Agent)
	require.False(t, tree.NoAgent)

	who.Socket = false
	_, ok = TreeFor(who, names, "")
	require.False(t, ok, "only a socket's chain is the kernel's")

	relayed := make([]access.ProcessToken, len(chain))
	for i, h := range chain {
		h.Relay = "01RELAY"
		relayed[i] = h
	}
	silent := access.Principal{Socket: true, HasProcess: true, Relay: "01RELAY", Chain: relayed}
	_, ok = TreeFor(silent, names, "")
	require.False(t, ok, "a relay that names no programs")
}
