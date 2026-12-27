package hooks

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/store"
)

// gtRig is a tab of the restricted account that holds a grant of the
// compartment, and a second agent running under it, in a conversation of its
// own at home in the plain member. under and alone serve the later requests
// from that agent with the tab above it, and once the tab is gone; label is
// what its tree may be answered and where it may write.
type gtRig struct {
	*treeHooks
	chain []access.ProcessToken
}

const gtConversation = "n-1"

func newGrantedTree(t *testing.T) *gtRig {
	t.Helper()
	e, ctx := &gtRig{treeHooks: newTreeHooks(t), chain: []access.ProcessToken{rHookProc, rAgent}}, context.Background()
	policy, err := access.New(config.PeerAuth{Owner: "owner",
		Restricted: []config.RestrictedAccount{{Account: rAcct, Family: fhFamily, Grantable: []string{fhVault}}}},
		func(n string) (access.Account, error) {
			return map[string]access.Account{"owner": {UID: 501, Name: "owner"}, rAcct: {UID: rUID, Name: rAcct}}[n], nil
		})
	require.NoError(t, err)
	e.policy = policy
	e.toolRules("vault-refusal")
	e.h.readGrants = true
	insertMemory(t, e.db, "01HA", "constraint", "app-own-rule", "the app's own rule", fhApp)
	e.mu.Lock()
	e.view = func() (access.View, bool) {
		v, ok := e.policy.PeerChainView(rUID, e.chain)
		require.True(t, ok)
		rows, err := store.TabGrantsFor(ctx, e.db, v.Principal().ChainKeys())
		require.NoError(t, err)
		states, err := store.ReachProjects(ctx, e.db)
		require.NoError(t, err)
		return v.WithTabGrants(e.clock(), store.AccessGrants(rows)).WithReachStates(states.States(true)), true
	}
	e.mu.Unlock()

	e.sendAs(rAgent, "session-start", "", map[string]any{"session_id": "tab-1", "cwd": "/work/co-app", "source": "startup"}, nil)
	grants := approval.NewGrants(approval.GrantsConfig{DB: e.db, Approvals: e.svc, Host: localHostName, Now: e.clock})
	v, _ := e.view()
	a, err := grants.RequestTab(access.WithView(ctx, v), approval.TabInput{Project: fhVault,
		SessionID: requireAmbientSession(t, e.db, ClientClaudeCode, rExt("tab-1")).ID, Reason: "r", Via: approval.ViaRequest})
	require.NoError(t, err)
	facts, err := grants.Facts(ctx, a.ID)
	require.NoError(t, err)
	_, err = grants.Approve(ctx, approval.Decision{ID: a.ID, Duration: approval.ForSession, Digest: facts.Digest,
		Proof: approval.Proof{Kind: approval.ProofDaemon}})
	require.NoError(t, err)

	e.under()
	e.sendAs(fhSibling, "session-start", "", map[string]any{"session_id": gtConversation, "cwd": "/work/co-app", "source": "startup"}, nil)
	return e
}

func (e *gtRig) under() { e.chain = []access.ProcessToken{rHookProc, fhSibling, rAgent} }
func (e *gtRig) alone() { e.chain = []access.ProcessToken{rHookProc, fhSibling} }

func (e *gtRig) label() access.Grants {
	e.t.Helper()
	v, _ := e.view()
	g, err := store.ConversationClearance(access.WithView(context.Background(), v), e.db, store.ConversationRef{}, e.clock())
	require.NoError(e.t, err)
	return g
}

// answered sends hook from the nested agent and returns the text it is given.
func (e *gtRig) answered(hook string) string {
	e.t.Helper()
	const words = "quark deploy pipeline health check race" // the compartment's vault-deploy-race
	body := map[string]any{"session_id": gtConversation, "cwd": "/work/co-app"}
	switch hook {
	case "user-prompt-submit":
		body["prompt"] = words
		got, _ := e.sendAs(fhSibling, hook, "", body, nil)
		return got
	case "subagent-start":
		body["agent_id"], body["agent_type"] = "a1", "general"
		got, _ := e.sendAs(fhSibling, hook, "", body, map[string]any{"version": 1, "prompt": words})
		return got
	}
	body["tool_name"], body["tool_input"] = "Bash", map[string]any{"command": ptFrobnicate}
	_, out := post(e.t, e.url+"/api/hooks/pre-tool-use?host="+localHostName, "", body)
	hso, _ := out["hookSpecificOutput"].(map[string]any)
	require.Equal(e.t, "deny", hso["permissionDecision"])
	got, _ := hso["permissionDecisionReason"].(string)
	return got
}

// A grant is in an agent's label only while the tab that holds it is above
// the agent. So a hook that shows the agent the granted project's text records
// that project against its tree, beside the home: once the tab is gone, the
// text still counts against where the agent may write.
func TestProcessTree_AGrantedProjectsTextIsRecorded(t *testing.T) {
	t.Run("nothing of it was shown", func(t *testing.T) {
		e := newGrantedTree(t)
		require.Contains(t, e.label().Held(), fhVault, "the tab's grant counts while the tab is there")
		e.alone()
		require.NotContains(t, e.label().Held(), fhVault)
		require.True(t, e.label().Cleared(fhApp))
	})
	for hook, shown := range map[string]string{"user-prompt-submit": "vault-deploy-race", "subagent-start": "vault-deploy-race",
		"pre-tool-use": "vault-refusal"} {
		t.Run(hook, func(t *testing.T) {
			e := newGrantedTree(t)
			require.Contains(t, e.answered(hook), shown)
			e.alone()
			require.Contains(t, e.label().Held(), fhVault)
			require.False(t, e.label().Cleared(fhApp), "it may not carry the text into the plain member")
		})
		t.Run(hook+", the record cannot be written", func(t *testing.T) {
			e := newGrantedTree(t)
			e.noMarks()
			got := e.answered(hook)
			require.NotContains(t, got, "vault-", "neither a name nor a text of the compartment")
			require.Equal(t, []string{"tree-mark"}, e.hookStages())
			if hook == "pre-tool-use" {
				require.Contains(t, got, "memory_read id="+ptRules["vault-refusal"].ID)
				require.Contains(t, got, withheldRuleLine)
			}
			e.alone()
			require.True(t, e.label().Cleared(fhApp))
		})
	}
}
