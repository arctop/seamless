package mcp_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/gardener"
)

// gardener_request and gardener_split stay listed until they are removed, and
// a daemon builds no chat client, so every call of either is this answer: a
// refusal that says why and names gardener_propose with the operations it
// takes. It files nothing, and the same change filed through gardener_propose
// is accepted in the next call.
func TestNochat_OldGardenerToolsRefuseAndNameGardenerPropose(t *testing.T) {
	f := newGPFixture(t)
	for tool, args := range map[string]map[string]any{
		"gardener_request": {"request": "archive the port 8080 note"},
		"gardener_split":   {"source": "demo", "instruction": "split by platform"},
	} {
		isErr, text := callErr(t, f.ctx, f.cli, tool, args)
		require.True(t, isErr, "%s refuses", tool)
		require.Equal(t, tool+": "+gardener.ErrNoChat.Error(), text)
		require.Contains(t, text, "runs no chat model", tool)
		require.Contains(t, text, "gardener_propose", tool)
		for _, op := range gardener.OpNames {
			require.Contains(t, text, op, "%s names the %s operation", tool, op)
		}
		require.NotContains(t, text, "need an LLM", "%s: no key turns it on", tool)
	}
	require.Empty(t, mustPendingProposals(t, f.ctx, f.db), "a refusal files nothing")

	res := callJSON(t, f.ctx, f.cli, "gardener_propose", map[string]any{
		"request": "archive the port 8080 note",
		"ops":     []any{map[string]any{"op": "archive", "target": "port-8080-note", "reason": "the service moved to 8081"}},
	})
	require.EqualValues(t, 1, res["total"])
	require.Len(t, mustPendingProposals(t, f.ctx, f.db), 1)
}
