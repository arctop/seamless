package mcp_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store/storetest"
)

// A plain member's agent whose clearance refuses a write is told where it may
// still write: the projects cleared for everything it holds that its own
// fences also let it write into. The family's content is cleared for a sealed
// compartment too, but the compartment takes writes only from a conversation
// working in it, so the refusal never offers it (R2, 2026-12-08: the live
// refusal listed it, and the write it invited was refused in turn).
func TestFF7bRequests_ClearanceRefusalOffersOnlyWritableProjects(t *testing.T) {
	const (
		fam   = "example-two"
		app   = "example-two-app"
		vault = "example-two-vault"
		safe  = "example-two-safe"
	)
	r := newF7Rig(t, true, true)
	storetest.FenceFamily(t, r.db, fam, core.IsolationConfidential, map[string]core.Isolation{
		app: core.IsolationOpen, vault: core.IsolationConfidential, safe: core.IsolationSealed})
	cli := r.agent("cc/two-app", app)
	note := callJSON(t, r.ctx, cli, "notes_create", map[string]any{"title": "home note", "body": "b"})
	callJSON(t, r.ctx, cli, "notes_read", map[string]any{"id": note["id"]})

	text, isErr := r.call(cli, "memory_write", map[string]any{"name": "m", "kind": "gotcha", "description": "d",
		"body": "b\n", "project": f7Ops})
	require.True(t, isErr, "%v", text)
	require.Len(t, text, 1)
	require.Contains(t, text[0], "so it writes only into "+app+", "+vault+": a write into project "+f7Ops+" is refused")
	require.NotContains(t, text[0], safe, "the sealed compartment refuses the agent's write, so it is never offered")

	_, isErr = r.call(cli, "notes_create", map[string]any{"title": "into safe", "body": "b", "project": safe})
	require.True(t, isErr, "the compartment the refusal leaves out does refuse the write")
	_, isErr = r.call(cli, "notes_create", map[string]any{"title": "into vault", "body": "b", "project": vault})
	require.False(t, isErr, "a compartment the refusal offers takes the write")
}
