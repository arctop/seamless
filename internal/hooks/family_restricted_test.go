package hooks

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// A family-shaped restricted account at the hooks (plan
// family-fences-board-warrants, FF5's restricted harvest): its conversation's
// record is placed under its clearance whether or not isolation.requests is
// on, as its MCP calls are judged. A conversation homed in a plain member of
// the account's fenced family that also holds a session in one of the
// family's compartments may have read the compartment, so what it records --
// the SessionEnd harvest, Codex's Stop findings, a plan capture -- never lands
// in the plain home. A conversation of the same account that never held the
// compartment records at home, as before. Generic names only.

const (
	fhFamily = "example-co"
	fhApp    = "example-co-app"   // plain member
	fhVault  = "example-co-vault" // confidential compartment
)

// fhSibling is another agent of the restricted account: a tree that never
// held the compartment.
var fhSibling = access.ProcessToken{PID: 730, Version: 7300, Boot: lkBoot}

// newFamilyRestrictedHooks is newRestrictedHooks with a fenced family --
// example-co-app plain, example-co-vault a confidential compartment, each
// mapped to a repository -- and _example_agent's entry family-shaped
// (family example-co, compartments [example-co-vault]). isolation.requests
// stays off. Requests carry its socket view from the agent process *agent,
// its reach drawn from the projects' states and the fence topology with
// family_fences on, as peerHandler draws it.
func newFamilyRestrictedHooks(t *testing.T, agent *access.ProcessToken) *restrictedHooks {
	t.Helper()
	e := newRestrictedHooks(t)
	ctx := context.Background()
	for slug, repo := range map[string]string{fhApp: "/work/co-app", fhVault: "/work/co-vault"} {
		_, err := store.EnsureProject(ctx, e.db, slug, slug)
		require.NoError(t, err)
		require.NoError(t, store.AddRepoMapping(ctx, e.db, repo, slug))
	}
	require.NoError(t, store.SetProjectIsolation(ctx, e.db, fhVault, core.IsolationConfidential))
	storetest.FamilyChange(t, e.db, store.FamilyChange{Kind: store.FamilyChangeFence, Family: fhFamily,
		Level: core.IsolationConfidential, Members: []string{fhApp, fhVault}})
	policy, err := access.New(config.PeerAuth{Owner: "owner", ForceLocked: []string{lkFin, rLegal},
		Restricted: []config.RestrictedAccount{{Account: rAcct, Family: fhFamily, Compartments: []string{fhVault}}}},
		func(n string) (access.Account, error) {
			switch n {
			case "owner":
				return access.Account{UID: 501, Name: "owner"}, nil
			case rAcct:
				return access.Account{UID: rUID, Name: rAcct}, nil
			}
			return access.Account{}, fmt.Errorf("no account %s", n)
		})
	require.NoError(t, err)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.policy = policy
	e.view = func() (access.View, bool) {
		v, ok := policy.PeerChainView(rUID, []access.ProcessToken{rHookProc, *agent})
		require.True(t, ok)
		states, err := store.ReachProjects(context.Background(), e.db)
		require.NoError(t, err)
		return v.WithReachStates(states.States(true)), true
	}
	return e
}

// linkInto records the session session_start would link to the conversation
// amb is the ambient row of, in project.
func (e *restrictedHooks) linkInto(amb core.Session, project string) {
	e.t.Helper()
	id, err := core.NewID()
	require.NoError(e.t, err)
	now := e.clock().UTC()
	require.NoError(e.t, store.CreateSession(context.Background(), e.db, core.Session{ID: id, Name: "link-" + id,
		ProjectSlug: project, Status: core.SessionActive, Host: localHostName, ExternalClient: amb.ExternalClient,
		ExternalSessionID: amb.ExternalSessionID, Account: amb.Account, CreatedAt: now, UpdatedAt: now.Add(time.Second)}))
}

func TestFamilyRestrictedRecord_CompartmentStaysOutOfThePlainHome(t *testing.T) {
	agent := rAgent
	e := newFamilyRestrictedHooks(t, &agent)
	const secret = "VAULT-INFORMED"
	planFile := "/home/agent/.claude/plans/example-plan.md"

	// Claude Code: homed in the plain member, bound into the compartment.
	e.sendAs(rAgent, "session-start", "", map[string]any{"session_id": "fam-1", "cwd": "/work/co-app", "source": "startup"},
		map[string]any{"version": 1})
	amb := requireAmbientSession(t, e.db, ClientClaudeCode, rExt("fam-1"))
	require.Equal(t, fhApp, amb.ProjectSlug)
	e.linkInto(amb, fhVault)
	dest, err := store.RecordDestinationOf(context.Background(), e.db, amb.ExternalClient, amb.ExternalSessionID)
	require.NoError(t, err)
	home, ok := dest.Home()
	require.True(t, ok)
	require.Equal(t, fhApp, home, "the store keeps a fenced home's record at home: the clearance is what refuses it")

	_, refused := e.sendAs(rAgent, "post-tool-use", "", map[string]any{"session_id": "fam-1", "cwd": "/work/co-app",
		"tool_name": "Write", "tool_input": map[string]any{"file_path": planFile}}, planPush("# Example plan\n\n"+secret))
	require.Contains(t, refused, "did not record this plan")
	require.Zero(t, e.count(`SELECT count(*) FROM notes_index WHERE slug = ?`, plans.NotePrefix+"example-plan"))

	_, refused = e.sendAs(rAgent, "session-end", "", map[string]any{"session_id": "fam-1"},
		map[string]any{"version": 1, "findings": "(auto-harvested) " + secret, "tokens": pushTokens})
	require.Contains(t, refused, "did not record this conversation's findings")
	require.Contains(t, refused, fhVault)
	amb = requireAmbientSession(t, e.db, ClientClaudeCode, rExt("fam-1"))
	require.Equal(t, core.SessionCompleted, amb.Status)
	require.NotContains(t, amb.Findings, secret)
	require.Zero(t, e.count(`SELECT count(*) FROM sessions WHERE project_slug = ? AND findings LIKE ?`, fhApp, "%"+secret+"%"))

	// Codex: the Stop findings of the same shape of conversation, refused too.
	e.sendAs(rAgent, "session-start", "codex", map[string]any{"session_id": "fam-cx", "cwd": "/work/co-app", "source": "startup"}, nil)
	cx := requireAmbientSession(t, e.db, ClientCodex, rExt("fam-cx"))
	e.linkInto(cx, fhVault)
	_, refused = e.sendAs(rAgent, "stop", "codex", map[string]any{"session_id": "fam-cx", "cwd": "/work/co-app",
		"last_assistant_message": "PAYLOAD"}, map[string]any{"version": 1, "findings": "(auto-harvested) CODEX " + secret})
	require.Contains(t, refused, "did not record this turn's findings")
	cx = requireAmbientSession(t, e.db, ClientCodex, rExt("fam-cx"))
	require.NotContains(t, cx.Findings, secret)

	// Another tree of the account, homed in the plain member and never in
	// the compartment, records at home as before.
	agent = fhSibling
	e.sendAs(fhSibling, "session-start", "", map[string]any{"session_id": "fam-2", "cwd": "/work/co-app", "source": "startup"},
		map[string]any{"version": 1})
	_, refused = e.sendAs(fhSibling, "session-end", "", map[string]any{"session_id": "fam-2"},
		map[string]any{"version": 1, "findings": "(auto-harvested) PLAIN-FINDINGS", "tokens": pushTokens})
	require.Empty(t, refused)
	require.Equal(t, "(auto-harvested) PLAIN-FINDINGS", requireAmbientSession(t, e.db, ClientClaudeCode, rExt("fam-2")).Findings)
}
