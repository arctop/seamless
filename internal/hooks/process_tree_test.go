package hooks

import (
	"context"
	"encoding/json"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/harvest"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/transcripts"
)

// The process trees of a family-shaped restricted account at the hooks
// (tree.go): what a tree reads is recorded against the processes the kernel's
// chain gives before it is answered, no later start takes any of it back, and
// a hook acts only in a session its own tree runs. The rig is
// newFamilyRestrictedHooks' -- a plain member and a confidential compartment
// of one fenced family, an open project outside it -- with its processes
// named as a kernel would name them.

const ptRule = "vault-only-rule" // the compartment's own constraint

var (
	ptShell  = access.ProcessToken{PID: 750, Version: 7500, Boot: lkBoot} // a shell the agent starts, gone afterwards
	ptThird  = access.ProcessToken{PID: 740, Version: 7400, Boot: lkBoot} // another agent process
	ptMux    = access.ProcessToken{PID: 600, Version: 6000, Boot: lkBoot} // the multiplexer above them all
	ptOrphan = access.ProcessToken{PID: 770, Version: 7700, Boot: lkBoot} // a hook whose agent is gone
)

type treeHooks struct {
	*restrictedHooks
	calls atomic.Int32 // the hook processes so far: each request comes from its own
}

func newTreeHooks(t *testing.T) *treeHooks {
	t.Helper()
	agent := rAgent
	e := &treeHooks{restrictedHooks: newFamilyRestrictedHooks(t, &agent)}
	policy, err := access.New(config.PeerAuth{Owner: "owner", ForceLocked: []string{lkFin, rLegal},
		Restricted: []config.RestrictedAccount{{Account: rAcct, Family: fhFamily, Compartments: []string{fhVault}, Open: []string{lkOps}}}},
		func(n string) (access.Account, error) {
			return map[string]access.Account{"owner": {UID: 501, Name: "owner"}, rAcct: {UID: rUID, Name: rAcct}}[n], nil
		})
	require.NoError(t, err)
	e.policy = policy
	for tok, name := range map[access.ProcessToken]string{ptOrphan: "seam", ptShell: "bash",
		rAgent: "claude", fhSibling: "claude", ptThird: "claude", ptMux: "tmux"} {
		e.programs[tok] = name
	}
	insertMemory(t, e.db, "01PT", "constraint", ptRule, "the compartment's own rule", fhVault)
	insertMemory(t, e.db, "01PG", "gotcha", "vault-deploy-race", "quark deploy pipeline health check race", fhVault)
	e.from(rAgent)
	return e
}

// from serves every later request from a process of its own that the first of
// chain started, under the multiplexer.
func (e *treeHooks) from(chain ...access.ProcessToken) {
	e.t.Helper()
	e.serve(func() access.View {
		n := e.calls.Add(1)
		call := access.ProcessToken{PID: 20000 + n, Version: uint64(20000 + n), Boot: lkBoot}
		v, ok := e.policy.PeerChainView(rUID, append(append([]access.ProcessToken{call}, chain...), ptMux))
		require.True(e.t, ok)
		return v
	})
}

func (e *treeHooks) serve(base func() access.View) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.view = func() (access.View, bool) {
		states, err := store.ReachProjects(context.Background(), e.db)
		require.NoError(e.t, err)
		return base().WithReachStates(states.States(true)), true
	}
}

// start posts a SessionStart that names the agent process claim ("" for none)
// and returns its context.
func (e *treeHooks) start(claim, id, cwd, source string) string {
	e.t.Helper()
	q := url.Values{"host": {localHostName}, "repo_root": {cwd}, "main_root": {cwd}}
	if claim != "" {
		q.Set("agent_process", claim)
	}
	body := map[string]any{"cwd": cwd, "source": source}
	if id != "" {
		body["session_id"] = id
	}
	_, out := post(e.t, e.url+"/api/hooks/session-start?"+q.Encode(), "", body)
	if hso, ok := out["hookSpecificOutput"].(map[string]any); ok {
		s, _ := hso["additionalContext"].(string)
		return s
	}
	return ""
}

// capturePlan posts the agent's write of a plan of the compartment, and
// returns its context.
func (e *treeHooks) capturePlan(slug string) string {
	e.t.Helper()
	e.h.planCapture.InjectRelated = true
	push := planPush("# quark deploy pipeline health check\n\n" + slug + "\n")
	push["plan"].(map[string]any)["basename"] = slug
	got, refused := e.sendAs(rAgent, "post-tool-use", "", map[string]any{"session_id": "v-1", "cwd": "/work/co-vault", "tool_name": "Write",
		"tool_input": map[string]any{"file_path": "/home/agent/.claude/plans/" + slug + ".md"}}, push)
	require.Empty(e.t, refused)
	return got
}

func (e *treeHooks) clearance() access.Grants {
	e.t.Helper()
	e.mu.Lock()
	view := e.view
	e.mu.Unlock()
	v, ok := view()
	require.True(e.t, ok)
	g, err := store.ConversationClearance(access.WithView(context.Background(), v), e.db, store.ConversationRef{}, e.clock())
	require.NoError(e.t, err)
	return g
}

// holds asserts what the requests now served may write: with the compartment
// held, the compartment alone.
func (e *treeHooks) holds(compartment bool, why string) {
	e.t.Helper()
	g := e.clearance()
	if compartment {
		require.Contains(e.t, g.Label(), fhVault, why)
		require.True(e.t, g.Cleared(fhVault), why)
	} else {
		require.NotContains(e.t, g.Label(), fhVault, why)
	}
	for _, dest := range []string{fhApp, lkOps, ""} {
		if compartment {
			require.False(e.t, g.Cleared(dest), "%s: a write into %q", why, dest)
		}
	}
}

func (e *treeHooks) session(id string) core.Session {
	e.t.Helper()
	return requireAmbientSession(e.t, e.db, ClientClaudeCode, rExt(id))
}

func (e *treeHooks) events(kind core.EventKind) []map[string]any {
	e.t.Helper()
	e.h.Wait()
	rows, err := e.db.QueryContext(context.Background(), `SELECT payload, coalesce(project_slug, '') FROM events WHERE kind = ? ORDER BY id`, string(kind))
	require.NoError(e.t, err)
	defer func() { _ = rows.Close() }()
	var out []map[string]any
	for rows.Next() {
		var raw, project string
		require.NoError(e.t, rows.Scan(&raw, &project))
		p := map[string]any{}
		require.NoError(e.t, json.Unmarshal([]byte(raw), &p))
		p["_project"] = project
		out = append(out, p)
	}
	require.NoError(e.t, rows.Err())
	return out
}

func TestProcessTree_AStartTakesNothingBack(t *testing.T) {
	for _, c := range []struct {
		name, claim, cwd string
		chain            []access.ProcessToken
	}{
		{"names no process", "", "/work/co-vault", nil},
		{"names a process outside its chain", "999.9", "/work/co-vault", nil},
		{"names the agent's own shell", ptShell.AgentID(), "/work/co-vault", []access.ProcessToken{ptShell, rAgent}},
		{"in the plain member", rAgent.AgentID(), "/work/co-app", nil},
		{"in an open project", rAgent.AgentID(), "/work/ops", nil},
		{"in a directory nothing maps", rAgent.AgentID(), "/work/elsewhere", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newTreeHooks(t)
			got := e.start(rAgent.AgentID(), "v-1", "/work/co-vault", "startup")
			require.Contains(t, got, ptRule, "its own compartment's briefing comes")
			require.Contains(t, got, "Seam session: ")
			e.holds(true, "after its own start")

			if c.chain != nil {
				e.from(c.chain...)
			}
			e.start(c.claim, "v-1", c.cwd, "resume")
			e.from(rAgent)
			e.holds(true, "after a start that "+c.name)
			require.Equal(t, rAgent.AgentID(), e.agentProcess(e.session("v-1").ID), "the session names the process the kernel's chain gives")
		})
	}
}

func TestProcessTree_AReadByDirectoryCounts(t *testing.T) {
	e := newTreeHooks(t)
	e.h.features.ToolRules = true
	e.h.retrieve.SetBodyReader(e.mgr.Store())
	now := e.clock().UTC().Truncate(time.Second)
	_, err := e.mgr.WriteMemory(context.Background(), core.Memory{ID: "01KX0000000000000000000T01", Kind: "constraint", Name: "vault-command-rule",
		Description: "the compartment's rule for a command", Project: fhVault, Body: "Why.", Created: now, Updated: now, ValidFrom: now,
		Triggers: []core.MemoryTrigger{{Tool: core.TriggerToolBash, Command: "frobnicate"}}})
	require.NoError(t, err)

	reads := map[string]func(id string) string{
		"a start that names no conversation": func(string) string {
			return e.start(rAgent.AgentID(), "", "/work/co-vault", "startup")
		},
		"a start of a new conversation, the shell named": func(id string) string {
			return e.start(ptShell.AgentID(), id+"-new", "/work/co-vault", "startup")
		},
		"a prompt": func(id string) string {
			got, _ := e.sendAs(rAgent, "user-prompt-submit", "", map[string]any{"session_id": id, "cwd": "/work/co-vault",
				"prompt": "quark deploy pipeline health check"}, nil)
			return got
		},
		"a subagent's briefing": func(id string) string {
			got, _ := e.sendAs(rAgent, "subagent-start", "", map[string]any{"session_id": id, "cwd": "/work/co-vault",
				"agent_id": "a1", "agent_type": "Explore"}, nil)
			return got
		},
		"a command a rule matches": func(id string) string {
			got, _ := e.sendAs(rAgent, "pre-tool-use", "", map[string]any{"session_id": id, "cwd": "/work/co-vault",
				"tool_name": "Bash", "tool_input": map[string]any{"command": "frobnicate --now"}}, nil)
			return got
		},
	}
	i := int32(0)
	for name, read := range reads {
		t.Run(name, func(t *testing.T) {
			// A tree of its own for each read: its agent and its shell.
			i++
			agent := access.ProcessToken{PID: 5000 + i, Version: uint64(5000 + i), Boot: lkBoot}
			e.programs[agent] = "claude"
			id := "app-" + agent.AgentID()
			e.from(agent)
			require.Contains(t, e.start(agent.AgentID(), id, "/work/co-app", "startup"), "Seam session: ")
			e.holds(false, "a tree in the plain member")

			e.from(ptShell, agent)
			got := read(id)
			require.Contains(t, got, "vault-", "the read is answered")
			e.from(agent)
			e.holds(true, "the shell is gone, and its agent holds what came back through it")
		})
	}
}

func TestProcessTree_AResumeCarriesTheLabel(t *testing.T) {
	for _, c := range []struct {
		name, cwd string
		gone      bool
	}{
		{"in its directory", "/work/co-vault", true},
		{"in the plain member", "/work/co-app", true},
		{"in a directory nothing maps", "/work/elsewhere", true},
		{"while the first process still runs", "/work/co-app", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newTreeHooks(t)
			e.start(rAgent.AgentID(), "v-1", "/work/co-vault", "startup")
			first := e.session("v-1")
			e.gone[rAgent] = c.gone

			e.from(fhSibling)
			got := e.start(fhSibling.AgentID(), "v-1", c.cwd, "resume")
			e.holds(true, "the process the conversation is resumed in")
			e.from(rAgent)
			e.holds(true, "the process it ran in keeps its own")
			e.from(ptThird)
			e.holds(false, "no other tree gains anything")

			stamp := e.agentProcess(first.ID)
			switch {
			case !c.gone:
				require.Equal(t, rAgent.AgentID(), stamp, "a session whose process runs is not taken over")
				require.Equal(t, first.ProjectSlug, e.session("v-1").ProjectSlug)
				require.NotContains(t, got, "Seam session: ")
			case c.cwd == "/work/elsewhere":
				require.Equal(t, rAgent.AgentID(), stamp, "no session is placed there")
			default:
				require.Equal(t, fhSibling.AgentID(), stamp)
				require.Contains(t, got, "Seam session: ")
			}
		})
	}

	t.Run("no start recorded for the new process", func(t *testing.T) {
		e := newTreeHooks(t)
		e.start(rAgent.AgentID(), "v-1", "/work/co-vault", "startup")
		e.gone[rAgent] = true
		e.from(fhSibling)
		e.sendAs(fhSibling, "user-prompt-submit", "", map[string]any{"session_id": "v-1", "cwd": "/work/ops", "prompt": "go on"}, nil)
		e.holds(true, "its first prompt carries what the conversation holds")
		require.Equal(t, rAgent.AgentID(), e.agentProcess(e.session("v-1").ID), "a prompt takes no session over")
	})

	t.Run("read under no conversation, then resumed", func(t *testing.T) {
		e := newTreeHooks(t)
		e.start(rAgent.AgentID(), "app-1", "/work/co-app", "startup")
		e.start("", "", "/work/co-vault", "startup")
		e.gone[rAgent] = true
		e.from(fhSibling)
		e.start(fhSibling.AgentID(), "app-1", "/work/co-app", "resume")
		e.holds(true, "the conversation holds what its process read")
	})

	// What a release before the marks recorded: a session row, a second
	// conversation of the same process, and a session its tree started with
	// no conversation.
	for name, seed := range map[string]func(e *treeHooks, amb core.Session){
		"its session was elsewhere": func(e *treeHooks, amb core.Session) { e.linkInto(amb, fhVault) },
		"another conversation of its process": func(e *treeHooks, _ core.Session) {
			e.start(rAgent.AgentID(), "app-2", "/work/co-vault", "clear")
		},
		"a session of its tree": func(e *treeHooks, amb core.Session) {
			amb.ExternalClient, amb.ExternalSessionID = "", ""
			e.linkInto(amb, fhVault)
			_, err := e.db.ExecContext(context.Background(), `UPDATE sessions SET tree_process = ? WHERE ambient = 0`, rAgent.Key())
			require.NoError(e.t, err)
		},
	} {
		t.Run("recorded before the marks: "+name, func(t *testing.T) {
			e := newTreeHooks(t)
			e.start(rAgent.AgentID(), "app-1", "/work/co-app", "startup")
			seed(e, e.session("app-1"))
			_, err := e.db.ExecContext(context.Background(), `DELETE FROM tree_marks`)
			require.NoError(t, err)
			e.gone[rAgent] = true
			e.from(fhSibling)
			e.start(fhSibling.AgentID(), "app-1", "/work/co-app", "resume")
			e.holds(true, name)
			e.from(rAgent)
			e.holds(true, "and the process it named before keeps it")
		})
	}
}

// A conversation the daemon has no record of may carry another one's text: a
// fork has an id of its own. Its process then holds whatever the account's
// record names, and one that only started a new conversation holds nothing.
func TestProcessTree_AnUnknownConversationHoldsWhatTheAccountDid(t *testing.T) {
	setup := func(t *testing.T) *treeHooks {
		e := newTreeHooks(t)
		e.start(rAgent.AgentID(), "v-1", "/work/co-vault", "startup")
		e.from(fhSibling)
		return e
	}
	for _, source := range []string{"fork", "resume", "compact", "", "a-later-word"} {
		t.Run("a start that says "+source, func(t *testing.T) {
			e := setup(t)
			e.start(fhSibling.AgentID(), "forked", "/work/co-app", source)
			e.holds(true, "before anything else is answered")
			// Its own resume, later, elsewhere: known now, and still held.
			e.gone[fhSibling] = true
			e.from(ptThird)
			e.start(ptThird.AgentID(), "forked", "/work/co-app", "resume")
			e.holds(true, "the fork's own resume")
		})
	}
	t.Run("a prompt no start came before", func(t *testing.T) {
		e := setup(t)
		e.sendAs(fhSibling, "user-prompt-submit", "", map[string]any{"session_id": "forked", "cwd": "/work/ops", "prompt": "go on"}, nil)
		e.holds(true, "a fork whose start hook did not run")
	})
	for _, source := range []string{"startup", "clear"} {
		t.Run("a new conversation: "+source, func(t *testing.T) {
			e := setup(t)
			e.start(fhSibling.AgentID(), "new-1", "/work/co-app", source)
			e.holds(false, "it holds nothing yet")
			e.sendAs(fhSibling, "user-prompt-submit", "", map[string]any{"session_id": "new-1", "cwd": "/work/co-app", "prompt": "go on"}, nil)
			e.holds(false, "nor after its prompt")
		})
	}
	t.Run("started where nothing maps, then resumed", func(t *testing.T) {
		e := setup(t)
		e.start(fhSibling.AgentID(), "new-1", "/work/elsewhere", "startup")
		e.sendAs(fhSibling, "user-prompt-submit", "", map[string]any{"session_id": "new-1", "cwd": "/work/elsewhere", "prompt": "go on"}, nil)
		e.gone[fhSibling] = true
		e.from(ptThird)
		e.start(ptThird.AgentID(), "new-1", "/work/co-app", "resume")
		e.holds(false, "its start is on record, with no session")
	})
	t.Run("a branch inside a process on record", func(t *testing.T) {
		e := setup(t)
		e.start(fhSibling.AgentID(), "new-1", "/work/co-app", "startup")
		e.start(fhSibling.AgentID(), "branch-1", "/work/co-app", "fork")
		e.holds(false, "a copy of what the process itself holds")
		e.start(fhSibling.AgentID(), "unknown-1", "/work/co-app", "resume")
		e.holds(true, "a resume of a conversation no record names is not")
	})
	t.Run("an agent inside another agent's shell", func(t *testing.T) {
		e := setup(t)
		e.start(fhSibling.AgentID(), "new-1", "/work/co-app", "startup")
		e.from(ptThird, ptShell, fhSibling)
		e.start(ptThird.AgentID(), "forked", "/work/co-app", "fork")
		e.holds(true, "the outer agent's start is not the inner one's")
	})
}

// A hook that names a conversation another tree of the account runs acts in
// nothing: it is handed nothing that waits there, changes no row, and ends
// nothing. The row's status makes no difference while the process runs.
func TestProcessTree_ASessionIsItsOwnTrees(t *testing.T) {
	hooks := map[string]func(e *treeHooks) string{
		"session-start": func(e *treeHooks) string { return e.start(fhSibling.AgentID(), "t-1", "/work/co-app", "resume") },
		"user-prompt-submit": func(e *treeHooks) string {
			got, _ := e.sendAs(fhSibling, "user-prompt-submit", "", map[string]any{"session_id": "t-1", "cwd": "/work/co-app", "prompt": "quark deploy pipeline health check"},
				map[string]any{"version": 1, "model": "claude-sibling"})
			return got
		},
		"stop": func(e *treeHooks) string {
			got, _ := e.sendAs(fhSibling, "stop", "", map[string]any{"session_id": "t-1", "cwd": "/work/co-app"}, map[string]any{"version": 1, "model": "claude-sibling"})
			return got
		},
		"session-end": func(e *treeHooks) string {
			got, refused := e.sendAs(fhSibling, "session-end", "", map[string]any{"session_id": "t-1"}, map[string]any{"version": 1, "findings": "SIBLING"})
			return got + refused
		},
		"subagent-start": func(e *treeHooks) string {
			got, _ := e.sendAs(fhSibling, "subagent-start", "", map[string]any{"session_id": "t-1", "cwd": "/work/co-app", "agent_id": "a", "agent_type": "Explore"}, nil)
			return got
		},
		"subagent-stop": func(e *treeHooks) string {
			got, _ := e.sendAs(fhSibling, "subagent-stop", "", map[string]any{"session_id": "t-1", "cwd": "/work/co-app", "agent_id": "a",
				"agent_type": "Explore", "permission_mode": "plan"}, map[string]any{"version": 1, "prompt": "p", "report": "r"})
			return got
		},
		"permission-request": func(e *treeHooks) string {
			got, _ := e.sendAs(fhSibling, "permission-request", "", map[string]any{"session_id": "t-1", "cwd": "/work/co-app", "tool_name": "ExitPlanMode"},
				map[string]any{"version": 1})
			return got
		},
		"post-tool-use": func(e *treeHooks) string {
			got, _ := e.sendAs(fhSibling, "post-tool-use", "", map[string]any{"session_id": "t-1", "cwd": "/work/co-app", "tool_name": "Write",
				"tool_input": map[string]any{"file_path": "/home/agent/.claude/plans/p.md"}}, planPush("# P"))
			return got
		},
		"session-taint": func(e *treeHooks) string { return e.taint(map[string]any{"session_id": "t-1", "reason": "web"}) },
		"session-taint by id": func(e *treeHooks) string {
			return e.taint(map[string]any{"session": e.session("t-1").ID, "reason": "web"})
		},
		"session-taint by name": func(e *treeHooks) string {
			return e.taint(map[string]any{"session": e.session("t-1").Name, "reason": "web"})
		},
	}
	states := []struct {
		name    string
		prepare func(e *treeHooks, sess core.Session)
	}{
		{"active", func(*treeHooks, core.Session) {}},
		{"ended while its process works on", func(e *treeHooks, sess core.Session) {
			sess.Status, sess.Findings = core.SessionCompleted, "ITS OWN"
			require.NoError(e.t, store.UpdateSession(context.Background(), e.db, sess))
		}},
		{"no process recorded", func(e *treeHooks, sess core.Session) {
			require.NoError(e.t, store.SetSessionAgentProcess(context.Background(), e.db, sess.ID, ""))
		}},
	}
	for hook, send := range hooks {
		for _, st := range states {
			t.Run(hook+", "+st.name, func(t *testing.T) {
				e := newTreeHooks(t)
				e.withScreening()
				e.start(rAgent.AgentID(), "t-1", "/work/co-vault", "startup")
				st.prepare(e, e.session("t-1"))
				sess := e.session("t-1")
				e.notice(sess)
				e.age(sess.ID)
				before, stamp := e.session("t-1"), e.agentProcess(sess.ID)

				e.from(fhSibling)
				e.start(fhSibling.AgentID(), "own-1", "/work/co-app", "startup")
				got := send(e)
				require.NotContains(t, got, "Claim lost")
				require.NotContains(t, got, "vault-")
				require.Equal(t, 1, e.waiting(sess.ID), "the notice still waits")
				require.Equal(t, before, e.session("t-1"), "the row is as it was")
				require.Equal(t, stamp, e.agentProcess(sess.ID))
				require.Zero(t, e.count(`SELECT count(*) FROM session_taints`))

				if st.name != "active" {
					return
				}
				e.from(rAgent)
				own, _ := e.sendAs(rAgent, "user-prompt-submit", "", map[string]any{"session_id": "t-1", "cwd": "/work/co-vault", "prompt": "go on"}, nil)
				require.Contains(t, own, "Claim lost", "its own tree's next prompt is told")
			})
		}
	}
}

// A session whose process ended waits for a SessionStart: that start takes it
// over, with what waits for it, and until then every other hook of another
// process is refused it.
func TestProcessTree_AnEndedProcesssSessionIsTakenOverByAStart(t *testing.T) {
	e := newTreeHooks(t)
	e.start(rAgent.AgentID(), "t-1", "/work/co-vault", "startup")
	sess := e.session("t-1")
	e.notice(sess)
	e.gone[rAgent] = true

	e.from(fhSibling)
	got, _ := e.sendAs(fhSibling, "user-prompt-submit", "", map[string]any{"session_id": "t-1", "cwd": "/work/co-app", "prompt": "go on"}, nil)
	require.NotContains(t, got, "Claim lost")
	require.Equal(t, 1, e.waiting(sess.ID))

	got = e.start(fhSibling.AgentID(), "t-1", "/work/co-vault", "resume")
	require.Contains(t, got, "Claim lost", "the start is told")
	require.Contains(t, got, "Seam session: "+sess.Name)
	require.Equal(t, fhSibling.AgentID(), e.agentProcess(sess.ID))
	e.holds(true, "and holds what the session does")

	// The process it named before is no longer its own.
	e.from(rAgent)
	e.sendAs(rAgent, "session-end", "", map[string]any{"session_id": "t-1"}, map[string]any{"version": 1, "findings": "LATE"})
	require.Equal(t, core.SessionActive, e.session("t-1").Status)

	// Two processes that each judged the first one ended: the second to
	// stamp takes nothing.
	ok, err := store.MoveSessionAgentProcess(context.Background(), e.db, sess.ID, rAgent.AgentID(), ptThird.AgentID())
	require.NoError(t, err)
	require.False(t, ok)
	require.Equal(t, fhSibling.AgentID(), e.agentProcess(sess.ID))
}

// In an open project a session no process is recorded for stays the
// account's, as before; one that names a process is that tree's.
func TestProcessTree_OpenProjects(t *testing.T) {
	e := newTreeHooks(t)
	e.start(rAgent.AgentID(), "o-1", "/work/ops", "startup")
	sess := e.session("o-1")
	require.Equal(t, rAgent.AgentID(), e.agentProcess(sess.ID))
	require.Empty(t, e.clearance().Label(), "an open project labels nothing")
	e.notice(sess)

	e.from(fhSibling)
	got, _ := e.sendAs(fhSibling, "user-prompt-submit", "", map[string]any{"session_id": "o-1", "cwd": "/work/ops", "prompt": "go on"}, nil)
	require.NotContains(t, got, "Claim lost")
	require.NoError(t, store.SetSessionAgentProcess(context.Background(), e.db, sess.ID, ""))
	got, _ = e.sendAs(fhSibling, "user-prompt-submit", "", map[string]any{"session_id": "o-1", "cwd": "/work/ops", "prompt": "go on"}, nil)
	require.Contains(t, got, "Claim lost")
}

// A SessionEnd whose agent is gone by the time it runs: it completes the
// session, is answered nothing, replaces no findings, and what it harvests is
// judged by what the conversation holds.
func TestProcessTree_AnEndThatOutlivedItsAgent(t *testing.T) {
	end := func(e *treeHooks, id, findings string) (answer string) {
		e.from(ptOrphan)
		got, refused := e.sendAs(rAgent, "session-end", "", map[string]any{"session_id": id},
			map[string]any{"version": 1, "findings": findings, "tokens": pushTokens})
		return got + refused
	}
	t.Run("no findings yet", func(t *testing.T) {
		e := newTreeHooks(t)
		e.start(rAgent.AgentID(), "v-1", "/work/co-vault", "startup")
		e.gone[rAgent] = true
		require.Empty(t, end(e, "v-1", "(auto-harvested) HARVEST"))
		sess := e.session("v-1")
		require.Equal(t, core.SessionCompleted, sess.Status)
		require.Equal(t, "(auto-harvested) HARVEST", sess.Findings)
	})
	for _, there := range []string{"ITS OWN", "(auto-harvested) EARLIER"} {
		t.Run("findings already there: "+there, func(t *testing.T) {
			e := newTreeHooks(t)
			e.start(rAgent.AgentID(), "v-1", "/work/co-vault", "startup")
			sess := e.session("v-1")
			sess.Findings = there
			require.NoError(t, store.UpdateSession(context.Background(), e.db, sess))
			e.gone[rAgent] = true
			require.Empty(t, end(e, "v-1", "(auto-harvested) LATER"))
			sess = e.session("v-1")
			require.Equal(t, core.SessionCompleted, sess.Status)
			require.Equal(t, there, sess.Findings)
		})
	}
	t.Run("a plain home, the compartment read", func(t *testing.T) {
		e := newTreeHooks(t)
		e.start(rAgent.AgentID(), "app-1", "/work/co-app", "startup")
		e.start(rAgent.AgentID(), "", "/work/co-vault", "startup")
		e.gone[rAgent] = true
		require.Empty(t, end(e, "app-1", "(auto-harvested) VAULT-INFORMED"))
		sess := e.session("app-1")
		require.Equal(t, core.SessionCompleted, sess.Status)
		require.NotContains(t, sess.Findings, "VAULT-INFORMED")
	})
	t.Run("its agent still runs", func(t *testing.T) {
		e := newTreeHooks(t)
		e.start(rAgent.AgentID(), "v-1", "/work/co-vault", "startup")
		require.Empty(t, end(e, "v-1", "(auto-harvested) HARVEST"))
		require.Equal(t, core.SessionActive, e.session("v-1").Status)
	})
}

// A detached sender's process holds no agent, and neither does the asker's
// tree hold another's: the transcript upload, and the ask for a pending one,
// still reach a session of the same account whose process is gone.
func TestProcessTree_ADetachedSenderStillDelivers(t *testing.T) {
	e := newTreeHooks(t)
	svc, err := transcripts.New(transcripts.Config{DataDir: t.TempDir(), DB: e.db, Events: e.h.events, LocalHost: localHostName, PeerAuth: true})
	require.NoError(t, err)
	e.h.transcripts = svc
	path := filepath.Join("/home/agent/.claude/projects/p", "v-1.jsonl")
	q := url.Values{"host": {localHostName}, "agent_process": {rAgent.AgentID()}}
	resp, _ := post(t, e.url+"/api/hooks/session-start?"+q.Encode(), "", map[string]any{"session_id": "v-1", "cwd": "/work/co-vault",
		"source": "startup", "transcript_path": path})
	require.Empty(t, resp.Header.Values(harvest.TranscriptPendingHeader))
	sess := e.session("v-1")
	(&transcriptEnv{db: e.db, svc: svc}).flag(t, sess)
	sess = e.session("v-1")
	sess.Status = core.SessionExpired
	require.NoError(t, store.UpdateSession(context.Background(), e.db, sess))
	e.gone[rAgent] = true

	e.from(fhSibling)
	q.Set("agent_process", fhSibling.AgentID())
	resp, out := post(t, e.url+"/api/hooks/session-start?"+q.Encode(), "", map[string]any{"session_id": "own-1", "cwd": "/work/co-app", "source": "startup"})
	require.Equal(t, map[string]string{"v-1": path}, pendingOf(t, resp), "asked by its id and its path")
	require.NotContains(t, additionalContext(t, out), ptRule)
	e.holds(false, "an ask is no read, and the asker speaks as no one")

	e.from(ptOrphan)
	reach, _ := e.h.sessionReachFor(e.ctx(), ClientClaudeCode, rExt("v-1"), useSend)
	require.Equal(t, reachOK, reach, "the sender delivers")
	reach, _ = e.h.sessionReachFor(e.ctx(), ClientClaudeCode, "v-1", useSend)
	require.Equal(t, reachOK, reach, "a session nobody has is nobody's to refuse")
	require.Equal(t, rAgent.AgentID(), e.agentProcess(sess.ID))
}

// No tree to record against, or a record that cannot be written: no fenced
// project's text is answered, and no session starts.
func TestProcessTree_UnrecordedIsUnanswered(t *testing.T) {
	relayed := func(e *treeHooks) {
		e.serve(func() access.View {
			v, ok := e.policy.PeerView(rUID)
			require.True(e.t, ok)
			return v
		})
	}
	unwritable := (*treeHooks).noMarks
	for name, broken := range map[string]func(*treeHooks){"no chain": relayed, "the record cannot be written": unwritable} {
		t.Run(name, func(t *testing.T) {
			e := newTreeHooks(t)
			insertMemory(t, e.db, "01PA", "constraint", "app-only-rule", "the plain member's own rule", fhApp)
			broken(e)
			for _, cwd := range []string{"/work/co-app", "/work/co-vault"} {
				got := e.start(rAgent.AgentID(), "n-1", cwd, "startup")
				require.NotContains(t, got, "-only-rule", cwd)
				require.NotContains(t, got, "Seam session: ", cwd)
				got, _ = e.sendAs(rAgent, "user-prompt-submit", "", map[string]any{"session_id": "n-1", "cwd": cwd,
					"prompt": "quark deploy pipeline health check"}, nil)
				require.NotContains(t, got, "vault-", cwd)
			}
			require.Zero(t, e.count(`SELECT count(*) FROM sessions`))
		})
	}
	// In a session of its own, held already: only the hook's own process is
	// left to mark, and a subagent's briefing and a plan's related knowledge
	// wait for that mark too.
	t.Run("a subagent's briefing and a plan's recall", func(t *testing.T) {
		e := newTreeHooks(t)
		e.start(rAgent.AgentID(), "v-1", "/work/co-vault", "startup")
		spawn := func() string {
			got, _ := e.sendAs(rAgent, "subagent-start", "", map[string]any{"session_id": "v-1", "cwd": "/work/co-vault",
				"agent_id": "a-1", "agent_type": "Explore"}, nil)
			return got
		}
		require.Contains(t, spawn(), ptRule)
		unwritable(e)
		require.NotContains(t, spawn(), ptRule)
		got := e.capturePlan("quark-one") // TestProcessTree_APlansRecallCounts answers the same capture
		require.Contains(t, got, "Seamless filed this plan", "the capture itself answers no fenced text")
		require.NotContains(t, got, "vault-deploy-race")
	})
}

// ptHeldBudget is the match's time where a test holds the writer: the match
// waits out four fifths of it, and the fifth left for the read after that must
// be enough on a computer that runs other suites beside this one.
const ptHeldBudget = 5 * time.Second

// ptFrobnicate is the command the rules of toolRules match.
const ptFrobnicate = "frobnicate"

// ptRules are the tool-time rules toolRules can write, by name; the owner
// confirmed the refusals.
var ptRules = map[string]core.Memory{
	"vault-refusal":      {ID: "01KX0000000000000000000T02", Description: "the compartment's refusal", Project: fhVault},
	"vault-warning":      {ID: "01KX0000000000000000000T03", Description: "the compartment's warning", Project: fhVault},
	"everywhere-refusal": {ID: "01KX0000000000000000000T04", Description: "refused in every project"},
	"app-refusal":        {ID: "01KX0000000000000000000T05", Description: "the plain member's refusal", Project: fhApp},
}

// toolRules turns tool-time rules on, over the named ones of ptRules, which
// match ptFrobnicate.
func (e *treeHooks) toolRules(names ...string) {
	e.t.Helper()
	e.h.features.ToolRules = true
	e.h.retrieve.SetBodyReader(e.mgr.Store())
	now := e.clock().UTC().Truncate(time.Second)
	for _, name := range names {
		m, mode := ptRules[name], core.TriggerModeWarn
		require.NotEmpty(e.t, m.ID, name)
		if strings.HasSuffix(name, "-refusal") {
			mode = core.TriggerModeRefuse
		}
		m.Name, m.Kind, m.Body, m.Created, m.Updated, m.ValidFrom = name, core.KindConstraint, "Why.", now, now, now
		m.Triggers = []core.MemoryTrigger{{Tool: core.TriggerToolBash, Command: ptFrobnicate, Mode: mode}}
		m, err := e.mgr.WriteMemory(context.Background(), m)
		require.NoError(e.t, err)
		if mode == core.TriggerModeRefuse {
			require.NoError(e.t, store.UpsertOwnerConfirmation(context.Background(), e.db, m.ID, core.MemoryDigest(m), store.ConfirmedViaRelease, now))
		}
	}
}

// runs posts the PreToolUse of ptFrobnicate in the compartment, from the
// conversation id ("" for none), and returns what it was answered: the
// decision ("" for none) and the text.
func (e *treeHooks) runs(id string) (decision, text string) {
	e.t.Helper()
	_, out := post(e.t, e.url+"/api/hooks/pre-tool-use?host="+localHostName, "", map[string]any{"session_id": id,
		"cwd": "/work/co-vault", "tool_name": "Bash", "tool_input": map[string]any{"command": ptFrobnicate}})
	hso, _ := out["hookSpecificOutput"].(map[string]any)
	if decision, _ = hso["permissionDecision"].(string); decision != "" {
		text, _ = hso["permissionDecisionReason"].(string)
	} else {
		text, _ = hso["additionalContext"].(string)
	}
	return decision, text
}

// noMarks makes every write of a mark fail.
func (e *treeHooks) noMarks() {
	e.t.Helper()
	_, err := e.db.ExecContext(context.Background(), `CREATE TRIGGER no_marks BEFORE INSERT ON tree_marks BEGIN SELECT RAISE(ABORT, 'no'); END`)
	require.NoError(e.t, err)
}

// hookStages are the stages of the hook errors so far, in order.
func (e *treeHooks) hookStages() []string {
	e.t.Helper()
	e.h.Wait()
	var out []string
	for _, he := range heHookErrors(e.t, e.db, time.Time{}) {
		out = append(out, he.Key)
	}
	return out
}

// A refusal that could not be recorded against the process tree refuses all
// the same. To the agent that holds the project already it names its rule and
// shows its text, with the failure in a line of its own at the end, and the
// mark of the processes between is written behind it: a held writer costs the
// record its time and the agent nothing.
func TestProcessTree_AnUnrecordedRefusalKeepsItsRule(t *testing.T) {
	const (
		refusal = "<seam-rule>This Bash command matched vault-refusal (constraint): the compartment's refusal -- memory_read name=vault-refusal</seam-rule>\n"
		warning = "<seam-rule>This Bash command matched vault-warning (constraint): the compartment's warning -- memory_read name=vault-warning</seam-rule>\n"
		after   = "Refused by a rule the owner confirmed: rewrite the command, or tell the owner if the rule is wrong here."
	)
	rig := func(t *testing.T) *treeHooks {
		e := newTreeHooks(t)
		e.toolRules("vault-refusal", "vault-warning")
		require.Contains(t, e.start(rAgent.AgentID(), "v-1", "/work/co-vault", "startup"), ptRule)
		e.h.Wait()
		e.from(ptShell)
		e.holds(false, "the shell read nothing yet")
		e.from(ptShell, rAgent)
		return e
	}
	t.Run("recorded", func(t *testing.T) {
		e := rig(t)
		decision, text := e.runs("v-1")
		require.Equal(t, "deny", decision)
		require.Equal(t, refusal+warning+after, text)
		e.from(ptShell)
		e.holds(true, "recorded before the answer")
	})
	t.Run("the store's writer is held", func(t *testing.T) {
		e := rig(t)
		e.h.toolRulesTimeout = ptHeldBudget
		release := heHoldStore(t, e.db)
		var decision, text string
		done := make(chan struct{})
		go func() {
			defer close(done)
			decision, text = e.runs("v-1")
		}()
		heWithin(t, done, release, "the refusal")
		require.Equal(t, "deny", decision)
		require.Equal(t, refusal+warning+after+"\n"+unrecordedRuleLine, text)
		release()
		require.Equal(t, []string{"tree-mark"}, e.hookStages(), "the first try's failure is on record, and the second did not fail")
		e.from(ptShell)
		e.holds(true, "recorded behind the answer")
	})
	t.Run("the record cannot be written", func(t *testing.T) {
		e := rig(t)
		e.noMarks()
		decision, text := e.runs("v-1")
		require.Equal(t, "deny", decision)
		require.Equal(t, refusal+warning+after+"\n"+unrecordedRuleLine, text)
		require.Equal(t, []string{"tree-mark", "tree-mark-behind"}, e.hookStages())
		require.Len(t, e.events(core.EventRuleMatched), 2, "both rules shown are on record")
	})
	for _, line := range []string{unrecordedRuleLine, withheldRuleLine} {
		require.NotContains(t, line, "try again", "the same command is refused again")
	}
}

// A tree that does not hold the project yet is told of an unrecorded refusal
// by the rule's id alone: neither the rule's name nor its text reaches a
// process no label counts them for. What is no fenced project's is shown, with
// nothing to record.
func TestProcessTree_AnUnrecordedRefusalToATreeThatHoldsNothing(t *testing.T) {
	t.Run("the compartment's refusal", func(t *testing.T) {
		e := newTreeHooks(t)
		e.toolRules("vault-refusal", "vault-warning")
		e.noMarks()
		decision, text := e.runs("")
		require.Equal(t, "deny", decision)
		require.Equal(t, "<seam-rule>This Bash command matched a rule that refuses it -- memory_read id="+ptRules["vault-refusal"].ID+"</seam-rule>\n"+
			"Refused by a rule the owner confirmed: rewrite the command, or tell the owner if the rule is wrong here.\n"+withheldRuleLine, text)
		require.Equal(t, []string{"tree-mark"}, e.hookStages())
		matched := e.events(core.EventRuleMatched)
		require.Len(t, matched, 1, "the warning was not shown")
		require.Equal(t, []any{ptRules["vault-refusal"].ID}, matched[0]["item_ids"])
	})
	// A conversation no start recorded writes a mark of its own first, which
	// must not cost the match its time.
	t.Run("the writer held, in a conversation no start recorded", func(t *testing.T) {
		e := newTreeHooks(t)
		e.toolRules("vault-refusal", "vault-warning")
		e.h.toolRulesTimeout = ptHeldBudget
		release := heHoldStore(t, e.db)
		var decision, text string
		done := make(chan struct{})
		go func() {
			defer close(done)
			decision, text = e.runs("never-started")
		}()
		heWithin(t, done, release, "the refusal")
		release()
		require.Equal(t, "deny", decision)
		require.Contains(t, text, "memory_read id="+ptRules["vault-refusal"].ID)
		require.NotContains(t, text, "vault-")
		require.Equal(t, []string{"tree-speak", "tree-mark"}, e.hookStages())
	})
	t.Run("the global scope's", func(t *testing.T) {
		e := newTreeHooks(t)
		e.toolRules("everywhere-refusal", "vault-warning")
		e.noMarks()
		decision, text := e.runs("")
		require.Equal(t, "deny", decision)
		require.Equal(t, "<seam-rule>This Bash command matched everywhere-refusal (constraint): refused in every project -- "+
			"memory_read name=everywhere-refusal</seam-rule>\n"+
			"Refused by a rule the owner confirmed: rewrite the command, or tell the owner if the rule is wrong here.", text)
	})
	// Alone, it is not even asked about.
	t.Run("the global scope's alone", func(t *testing.T) {
		e := newTreeHooks(t)
		e.toolRules("everywhere-refusal")
		e.noMarks()
		decision, text := e.runs("")
		require.Equal(t, "deny", decision)
		require.True(t, strings.HasSuffix(text, "tell the owner if the rule is wrong here."), text)
		require.Empty(t, e.hookStages())
	})
}

// A warning is only text: unrecorded, it is dropped, also for the agent that
// holds the project, and the command runs.
func TestProcessTree_AnUnrecordedWarningIsDropped(t *testing.T) {
	e := newTreeHooks(t)
	e.toolRules("vault-warning")
	e.start(rAgent.AgentID(), "v-1", "/work/co-vault", "startup")
	decision, text := e.runs("v-1")
	require.Empty(t, decision)
	require.Contains(t, text, "vault-warning")
	e.noMarks()
	decision, text = e.runs("v-1")
	require.Empty(t, decision)
	require.Empty(t, text)
}

// What a plan capture recalls is on record like a prompt's recall: the
// processes it was answered to hold it, the hook's own and a shell between
// among them, once the agent above them is gone.
func TestProcessTree_APlansRecallCounts(t *testing.T) {
	e := newTreeHooks(t)
	e.start(rAgent.AgentID(), "v-1", "/work/co-vault", "startup")
	e.from(ptShell)
	e.holds(false, "the shell read nothing yet")
	e.from(ptShell, rAgent)
	require.Contains(t, e.capturePlan("quark-one"), "vault-deploy-race")
	e.from(ptShell)
	e.holds(true, "the shell the hook ran in")
}

// What a monitor sees: a claim the kernel's chain does not bear out, and a
// fenced text answered to a tree with no agent in it. Ids and codes only.
func TestProcessTree_Events(t *testing.T) {
	e := newTreeHooks(t)
	e.withScreening()
	e.start(rAgent.AgentID(), "v-1", "/work/co-vault", "startup")
	e.start("", "v-1", "/work/co-vault", "compact")
	require.Empty(t, e.events(core.EventAccessRefused), "the agent's own name, or none, claims nothing false")
	require.Empty(t, e.events(core.EventAccessUnanchored))

	e.from(ptShell, rAgent)
	e.start(ptShell.AgentID(), "v-1", "/work/co-vault", "resume")
	refused := e.events(core.EventAccessRefused)
	require.Len(t, refused, 1)
	require.Equal(t, map[string]any{"reason": screening.RefusedPeerClaim, "surface": "hooks", "tool": "session-start",
		"process": rAgent.AgentID(), "claimed": ptShell.AgentID(), "account": rAcct, "_project": ""}, refused[0])

	// More names from the same tree are more of the same; another agent's
	// first is its own event.
	for _, tok := range []access.ProcessToken{ptMux, ptThird, ptOrphan} {
		e.start(tok.AgentID(), "v-1", "/work/co-vault", "resume")
	}
	require.Len(t, e.events(core.EventAccessRefused), 1)
	e.from(ptShell, fhSibling)
	e.start(ptShell.AgentID(), "s-1", "/work/co-app", "startup")
	refused = e.events(core.EventAccessRefused)
	require.Len(t, refused, 2)
	require.Equal(t, fhSibling.AgentID(), refused[1]["process"])

	e.from(ptOrphan)
	require.Contains(t, e.start("", "", "/work/co-vault", "startup"), ptRule)
	require.Contains(t, e.start("", "", "/work/co-vault", "startup"), ptRule)
	unanchored := e.events(core.EventAccessUnanchored)
	require.Len(t, unanchored, 1)
	require.Equal(t, map[string]any{"surface": "hooks", "tool": "session-start", "process": ptOrphan.AgentID(), "account": rAcct,
		"_project": fhVault}, unanchored[0])
}

// A job whose event could not be written is on record with its next hook, once,
// also when several come at one moment.
func TestProcessTree_AnEventNotWrittenComesWithTheNextHook(t *testing.T) {
	e := newTreeHooks(t)
	e.from(ptOrphan)
	ask := func() {
		ctx := e.ctx()
		answered := make([]bool, 6)
		var wg sync.WaitGroup
		for i := range answered {
			wg.Go(func() { answered[i] = e.h.mayRead(ctx, ClientClaudeCode, "", []string{fhVault}, "user-prompt-submit") })
		}
		wg.Wait()
		require.NotContains(t, answered, false, "the answer never waits for its event")
	}
	_, err := e.db.ExecContext(t.Context(), `CREATE TRIGGER no_event BEFORE INSERT ON events WHEN NEW.kind = 'access.unanchored'
		BEGIN SELECT RAISE(ABORT, 'busy'); END`)
	require.NoError(t, err)
	ask()
	require.Empty(t, e.events(core.EventAccessUnanchored))
	_, err = e.db.ExecContext(t.Context(), `DROP TRIGGER no_event`)
	require.NoError(t, err)

	// The write's own deadline (eventWriteDeadline) passes first.
	timeout, eventWrite := e.h.timeout, e.h.eventWrite
	e.h.timeout, e.h.eventWrite = 0, 0
	ask()
	require.Empty(t, e.events(core.EventAccessUnanchored))
	e.h.timeout, e.h.eventWrite = timeout, eventWrite

	ask()
	require.Equal(t, []map[string]any{{"surface": "hooks", "tool": "user-prompt-submit", "process": ptOrphan.AgentID(),
		"account": rAcct, "_project": fhVault}}, e.events(core.EventAccessUnanchored))
	ask()
	require.Len(t, e.events(core.EventAccessUnanchored), 1)
}

// The owner's hooks, a bare restricted account's and an install without
// peer_auth record nothing here and stamp what the client names, as before.
func TestProcessTree_EveryoneElseIsAsBefore(t *testing.T) {
	marks := func(e *restrictedHooks) int { return e.count(`SELECT count(*) FROM tree_marks`) }
	e := newRestrictedHooks(t)
	e.sendAs(ptShell, "session-start", "", map[string]any{"session_id": "b-1", "cwd": "/work/ops", "source": "fork"}, nil)
	bare := requireAmbientSession(t, e.db, ClientClaudeCode, rExt("b-1"))
	require.Equal(t, ptShell.AgentID(), e.agentProcess(bare.ID))
	e.asOwner()
	e.sendAs(ptShell, "session-start", "", map[string]any{"session_id": "o-1", "cwd": "/work/ops", "source": "resume"}, nil)
	owner := requireAmbientSession(t, e.db, ClientClaudeCode, "o-1")
	require.Equal(t, ptShell.AgentID(), e.agentProcess(owner.ID))
	e.off()
	e.sendAs(ptThird, "session-start", "", map[string]any{"session_id": "o-1", "cwd": "/work/ops", "source": "resume"}, nil)
	require.Equal(t, ptThird.AgentID(), e.agentProcess(owner.ID))
	require.Zero(t, marks(e))
}

func (e *treeHooks) ctx() context.Context {
	e.mu.Lock()
	view := e.view
	e.mu.Unlock()
	v, ok := view()
	require.True(e.t, ok)
	return access.WithView(context.Background(), v)
}

// withScreening turns write screening on, whose service records refusals and
// taints.
func (e *treeHooks) withScreening() {
	e.h.features.Screening = true
	e.h.screening = screening.New(screening.Config{DB: e.db, Events: e.h.events, Enabled: func(context.Context) bool { return true }})
}

// notice records a lost claim waiting for sess.
func (e *treeHooks) notice(sess core.Session) {
	e.t.Helper()
	require.NoError(e.t, store.RecordClaimNotice(context.Background(), e.db, store.ClaimNotice{SessionID: sess.ID,
		Kind: store.ClaimResourceTask, ResourceID: "01KX0000000000000000000A01", Project: sess.ProjectSlug,
		Reason: store.ClaimLostReclaimed, LostAt: e.clock().UTC()}))
}

func (e *treeHooks) waiting(id string) int {
	return e.count(`SELECT count(*) FROM claim_notices WHERE session_id = ? AND delivered_at IS NULL`, id)
}

func (e *treeHooks) taint(body map[string]any) string {
	e.t.Helper()
	resp, _ := post(e.t, e.url+"/api/hooks/session-taint?host="+localHostName, "", body)
	require.Equal(e.t, taintUnknown, resp.Header.Get(TaintHeader))
	return strings.TrimSpace(resp.Header.Get(TaintHeader))
}
