package mcp_test

// DA-T7a review tests (plan dispatcher-hub, task 01M9V3MQ3R4QMTH87XGJSQRQM9):
// each test here FAILS on the reviewed tree and proves one finding of the
// review note "DA-T7a review". They are evidence for the owner's decision,
// not fixes: the review branch is never merged. Generic names only.

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	mcpserver "github.com/arctop/seamless/internal/mcp"
)

// Finding R1: a tab grant is "the lock's lease for that tab", but the
// tool.call event of a call that read the locked project through it is filed
// under the tab's bound session's project with the call's result text, which
// an owner's lease withholds (logMiddleware: len(v.Leases()) > 0). The lease
// matrix's invariant -- the event log files each locked project's content
// under that project only -- breaks for a tab grant.
func TestDAT7aReview_TabGrantLockedReadEventStaysInItsProject(t *testing.T) {
	r := newTGRig(t, true)
	agent := access.ProcessToken{PID: 60, Version: 600, Boot: tgBoot}
	r.tab("tab-ev", agent)
	home := r.dial([]access.ProcessToken{agent}, agent.AgentID())
	got := callJSON(t, r.ctx, home, mcpserver.AccessRequestTool, map[string]any{"project": tgLegal,
		"reason": "file the contract"})
	r.approve(got["id"].(string), approval.For1h)

	// The tab works in the locked compartment from a session there...
	inLegal := r.dial([]access.ProcessToken{agent}, agent.AgentID())
	start := callJSON(t, r.ctx, inLegal, "session_start", map[string]any{"project": tgLegal})
	require.Equal(t, tgLegal, start["project"])
	callJSON(t, r.ctx, inLegal, "memory_write", map[string]any{"name": "legal-terms", "kind": "gotcha",
		"description": "terms", "body": "LEGALSECRET terms.\n"})

	// ...and reads it from its home in the plain member, as the grant lets it.
	read := callJSON(t, r.ctx, home, "memory_read", map[string]any{"name": "legal-terms", "project": tgLegal})
	require.Contains(t, read["body"], "LEGALSECRET")

	var outside int
	require.NoError(t, r.db.QueryRowContext(r.ctx, `SELECT COUNT(*) FROM events WHERE payload LIKE ? AND project_slug <> ?`,
		"%LEGALSECRET%", tgLegal).Scan(&outside))
	require.Zero(t, outside, "an event filed outside the locked project carries its content (a tab grant's call is "+
		"not withheld as a leased call is)")
}

// Finding R2: open_read is "reads and never writes", but a recall the
// account's family tree makes into its open_read project that finds nothing
// is recorded as recall.miss under that project with the query text -- words
// the family tree wrote. The gardener's memory_wanted pass groups such misses
// by (project, signature) and its apply opens a task in that project titled
// and bodied with the queries (gardener/wanted.go applyMemoryWanted, which
// writes with store.CreateTask and no clearance), so the family's words reach
// every reader of the open project; with gardener.auto_apply listing
// memory_wanted no person sees it first.
func TestDAT7aReview_OpenReadRecallMissLeavesNoTextThere(t *testing.T) {
	r := newORRig(t)
	r.seedTracker()
	bridge := access.ProcessToken{PID: 10, Version: 100, Boot: frmBoot}
	dispatchProc := access.ProcessToken{PID: 30, Version: 300, Boot: frmBoot}
	r.ambient("_example_dispatch", "conv-dispatch", frmApp, dispatchProc)
	dispatch := r.dial("_example_dispatch", []access.ProcessToken{bridge, dispatchProc}, dispatchProc.AgentID())

	// The tree holds the family's content...
	callJSON(t, r.ctx, dispatch, "notes_create", map[string]any{"title": "app note", "body": "FAMILYSECRET plan."})
	// ...and searches its open_read project with words of it, finding nothing.
	got := callJSON(t, r.ctx, dispatch, "recall", map[string]any{"query": "FAMILYSECRET quarterly zebra",
		"project": frmTracker})
	require.Empty(t, got["hits"])

	require.Zero(t, r.count(`SELECT COUNT(*) FROM events WHERE project_slug = ? AND payload LIKE ?`, frmTracker,
		"%FAMILYSECRET%"), "the family tree's words were filed under its read-only project")
}
