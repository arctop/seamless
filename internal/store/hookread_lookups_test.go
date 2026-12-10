package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// What Bash's pre-tool-use reads on its way to an answer reads beside a held
// writer: under peer_auth the edge's leases and a restricted account's reach,
// then the sessions the hook's id names and what they hold, the
// conversation's clearance and the fences, and, on a match, the memory, its
// triggers and its provenance. Each read finds what the fixture committed,
// so it ran, and none waits for the held transaction (stallReadBound would
// end it with context.DeadlineExceeded).
func TestReadHandle_PreToolUseLookupsDoNotWaitForTheWriter(t *testing.T) {
	ctx := context.Background()
	db := crDB(t)
	c := crStart(t, db, crData)
	link := c.link(crLegal)
	require.NoError(t, SetSessionAgentProcess(ctx, db, c.amb.ID, "claude:4242"))
	grant := c.grant(crFin, false)
	req := leaseReq(crFin, fenceProc)
	req.SessionID = c.amb.ID
	a, err := CreateAccessApproval(ctx, db, req, crNow)
	require.NoError(t, err)
	lease, err := ApproveAccess(ctx, db, a.ID, a.Challenge, "cred-1", crNow)
	require.NoError(t, err)
	stamp := core.FormatTime(crNow)
	insertMemory(t, db, "01RULE", "constraint", "no-force-push", "never force push", crData, "b", stamp, "")
	require.NoError(t, MirrorMemoryTriggers(ctx, db, "01RULE",
		[]TriggerRow{{Position: 0, Tool: "Bash", Command: `git\s+push\s+--force`, Mode: "refuse"}}))
	require.NoError(t, UpsertOwnerConfirmation(ctx, db, "01RULE", "digest-1", ConfirmedViaRelease, crNow))
	_, err = db.ExecContext(ctx, `INSERT INTO events (id, ts, kind, session_id, project_slug, item_id, payload)
		VALUES ('01WRITTEN', ?, ?, ?, ?, '01RULE', '{}')`, stamp, string(core.EventMemoryWritten), c.amb.ID, crData)
	require.NoError(t, err)

	stallHoldWriter(t, db)
	bounded := stallBounded(t)
	at := crNow.Add(time.Minute)

	// The peer_auth edge, before the hook's budget starts.
	leases, err := ActiveAccessLeasesFor(bounded, db, []string{fenceOther.Key(), fenceProc.Key()}, at)
	require.NoError(t, err, "the edge's lease read must not wait for the held writer")
	require.Equal(t, []string{lease.ID}, leaseIDs(leases))
	reach, err := ReachProjects(bounded, db)
	require.NoError(t, err, "a restricted account's reach must not wait for the held writer")
	require.Contains(t, reach.Open, crOps)
	require.Contains(t, reach.Fenced, crFin)

	// The sessions the hook's id names (sessionReachOf, ambientRow) and what
	// they hold (holdsAccess, sessionInChain).
	amb, found, err := AmbientSessionByExternalIdentity(bounded, db, crClient, c.ext)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, c.amb.ID, amb.ID)
	active, err := ActiveSessionsByExternalIdentity(bounded, db, crClient, c.ext)
	require.NoError(t, err)
	require.Equal(t, []string{c.amb.ID, link.ID}, sessionIDs(active), "ambient first")
	held, err := AccessLeasesForSession(bounded, db, c.amb.ID, at)
	require.NoError(t, err)
	require.Equal(t, []string{lease.ID}, leaseIDs(held))
	grants, err := LiveAccessGrants(bounded, db, at)
	require.NoError(t, err)
	require.Len(t, grants, 1)
	require.Equal(t, grant.ID, grants[0].ID)
	procs, err := SessionAgentProcesses(bounded, db, []string{c.amb.ID})
	require.NoError(t, err)
	require.Equal(t, "claude:4242", procs[c.amb.ID].AgentProcess)

	// The conversation's clearance (conversationScope) and the fences
	// (toolRuleScopes).
	clearance, err := ConversationClearance(bounded, db, c.ref(), at)
	require.NoError(t, err)
	require.Len(t, clearance.Live(), 1)
	require.Equal(t, grant.ID, clearance.Live()[0].ID)
	readable, err := CanRead(bounded, db, crData, "")
	require.NoError(t, err)
	require.True(t, readable)
	readable, err = CanRead(bounded, db, crVault, "")
	require.NoError(t, err)
	require.False(t, readable, "a sealed project reads nothing outside itself")

	// A match (buildToolRuleSet, currentToolRuleHit) and a refuse's
	// provenance (retrieve.MemoryProvenance).
	scoped, err := ActiveTriggersForScopes(bounded, db, []string{crData, ""})
	require.NoError(t, err)
	require.Len(t, scoped, 1)
	m, found, err := MemoryByID(bounded, db, "01RULE")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "no-force-push", m.Name)
	rows, err := MemoryTriggerRows(bounded, db, "01RULE")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "refuse", rows[0].Mode)
	confirmed, err := OwnerConfirmations(bounded, db, []string{"01RULE"})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"01RULE": "digest-1"}, confirmed)
	writers, err := ContentWriters(bounded, db, []string{"01RULE"})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"01RULE": c.amb.ID}, writers)
	refs, err := SessionRefs(bounded, db, []string{c.amb.ID})
	require.NoError(t, err)
	require.Equal(t, SessionRef{Name: c.amb.Name, Project: crData}, refs[c.amb.ID])
}
