package hooks

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// open_read at the hooks (plan dispatcher-hub, DA-T1): a family-shaped
// account whose cwd maps to a project its entry gives it to read only is
// handled as anywhere outside its reach -- SessionStart records no session
// there, resumes none into it, and nothing the hooks capture lands there --
// and its notice names the read-only reach. Generic names only.

// newOpenReadHooks is newFamilyRestrictedHooks with _example_agent's entry
// reading example-ops (open, mapped to /work/ops) only: family example-co,
// open_read [example-ops].
func newOpenReadHooks(t *testing.T) *restrictedHooks {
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
		Restricted: []config.RestrictedAccount{{Account: rAcct, Family: fhFamily, OpenRead: []string{lkOps}}}},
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
		v, ok := policy.PeerChainView(rUID, []access.ProcessToken{rHookProc, rAgent})
		require.True(t, ok)
		states, err := store.ReachProjects(context.Background(), e.db)
		require.NoError(t, err)
		return v.WithReachStates(states.States(true)), true
	}
	return e
}

func TestOpenReadRecord_NoSessionInAReadOnlyProject(t *testing.T) {
	e := newOpenReadHooks(t)
	want := restrictedReadOnlyNotice(rAcct, lkOps)
	sessions := func() int {
		return e.count(`SELECT count(*) FROM sessions WHERE account = ? AND project_slug = ?`, rAcct, lkOps)
	}

	// Claude Code and Codex alike: no session recorded, the notice names the
	// read-only reach.
	for _, client := range []string{"", "codex"} {
		notice, refused := e.sendAs(rAgent, "session-start", client, map[string]any{"session_id": "or-1" + client,
			"cwd": "/work/ops", "source": "startup"}, nil)
		require.Empty(t, refused)
		require.Equal(t, want, notice, client)
	}
	require.Zero(t, sessions())
	require.Zero(t, e.count(`SELECT count(*) FROM sessions WHERE account = ?`, rAcct), "nor anywhere else")

	// Its session in a plain member is recorded as before, and a resume from
	// the read-only project's clone does not move it there.
	briefing, _ := e.sendAs(rAgent, "session-start", "", map[string]any{"session_id": "or-2", "cwd": "/work/co-app",
		"source": "startup"}, nil)
	require.Contains(t, briefing, "Seam session: "+rAcct+":cc/or-2-")
	amb := requireAmbientSession(t, e.db, ClientClaudeCode, rExt("or-2"))
	require.Equal(t, fhApp, amb.ProjectSlug)
	notice, _ := e.sendAs(rAgent, "session-start", "", map[string]any{"session_id": "or-2", "cwd": "/work/ops",
		"source": "resume"}, nil)
	require.Equal(t, want, notice)
	require.Equal(t, fhApp, requireAmbientSession(t, e.db, ClientClaudeCode, rExt("or-2")).ProjectSlug)
	require.Zero(t, sessions())

	// A plan written from the read-only project's clone lands nowhere there.
	planFile := "/home/agent/.claude/plans/or-plan.md"
	e.sendAs(rAgent, "post-tool-use", "", map[string]any{"session_id": "or-1", "cwd": "/work/ops",
		"tool_name": "Write", "tool_input": map[string]any{"file_path": planFile}}, planPush("# Example plan\n\nREAD-ONLY"))
	require.Zero(t, e.count(`SELECT count(*) FROM notes_index WHERE project = ?`, lkOps))
	require.Zero(t, e.count(`SELECT count(*) FROM notes_index WHERE slug = ? AND project = ?`, plans.NotePrefix+"or-plan", lkOps))
}

// The read-only notice is the shaped entries' neutral wording (B-D9): it
// names the project the account reads, points at project_list, and never
// says "open".
func TestRestrictedReadOnlyNotice(t *testing.T) {
	n := restrictedReadOnlyNotice("_example_dispatch", "example-tracker")
	require.Contains(t, n, "account _example_dispatch reads project example-tracker and does not write it")
	require.Contains(t, n, "this session is not recorded")
	require.Contains(t, n, "project=example-tracker")
	require.Contains(t, n, "project_list")
	require.NotRegexp(t, `\bopen\b`, n)
	require.NotContains(t, n, "request")
}
