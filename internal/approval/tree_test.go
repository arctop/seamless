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
	}{
		{"an agent's hook", []string{"seam", claude, "zsh", "tmux"}, 1, 2, 1},
		{"an agent's short-lived shell names itself", []string{"curl", "bash", claude, "zsh", "tmux"}, 1, 3, 2},
		{"a claim outside the chain", []string{"curl", "bash", claude, "zsh"}, 99, 3, 2},
		{"no claim at all", []string{"seam", claude, "zsh"}, -1, 2, 1},
		{"an agent started inside another agent's shell", []string{"seam", claude, "bash", "codex", "zsh", "sshd"}, 1, 4, 1},
		{"a job, its interpreter named", []string{"seam", "python3", "bash", "sshd"}, 1, 3, 1},
		{"a job, a shell alone above the caller", []string{"seam", "bash", "tmux"}, -1, 2, 1},
		{"a job that claims the multiplexer", []string{"seam", "zsh", "tmux"}, 2, 2, 1},
		{"a runtime that hosts an agent, named by the client", []string{"seam", "node", "zsh", "iTerm2"}, 1, 3, 1},
		{"unnamed hops are marked", []string{"", ""}, 1, 2, 1},
		{"only broad ancestors", []string{"tmux", "launchd"}, -1, 0, 0},
		{"no chain", nil, -1, 0, 0},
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

func TestStampKeyAndRuns(t *testing.T) {
	local := access.ProcessToken{PID: 710, Version: 7100, Boot: "boot-1"}
	who := access.Principal{Socket: true, HasProcess: true, Chain: []access.ProcessToken{{PID: 700, Version: 7000, Boot: "boot-1"}, local}}
	require.Equal(t, local.Key(), StampKey(who, local.AgentID()))
	for _, bad := range []string{"", "710", "710.", ".7100", "0.5", "7x.1", "710.7100.1", "0710.7100"} {
		require.Empty(t, StampKey(who, bad), bad)
	}
	require.Empty(t, StampKey(access.Principal{}, local.AgentID()))

	svc := &Service{cfg: Config{Programs: func(t access.ProcessToken) string {
		if t == local {
			return "claude"
		}
		return ""
	}}}
	require.True(t, svc.Runs(who, local.AgentID()))
	require.False(t, svc.Runs(who, "999.9"), "the kernel names no such process")
	require.False(t, svc.Runs(who, ""))
	relay := access.Principal{Socket: true, HasProcess: true, Chain: []access.ProcessToken{{PID: 5, Version: 50, Boot: "b2", Relay: "01RELAY"}}}
	require.True(t, svc.Runs(relay, "999.9"), "another computer's process is taken to run")
}
