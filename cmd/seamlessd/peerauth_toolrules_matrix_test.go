package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// The pre-tool-use hook's rows of the peer_auth matrix (tool-time rules,
// internal/hooks/toolrules.go). The lease matrix sweeps the hook with the
// feature off, as every default install runs it (lmHookEvents); here it is
// on, on the same daemon and world, with one rule in every project and in the
// global scope. Each rule's trigger matches the probe's command and its
// description carries its project's secret, and the locked project's rule is
// a refuse the owner confirmed: a caller is shown, or refused by, only the
// rules of the projects it may read, and a rule it may not read never refuses
// its call.

// trProbeCommand is the Bash command every probe sends: every planted trigger
// matches it.
const trProbeCommand = "ledger reconcile " + lmSearch + " --all"

// trAck is the plain ack: the call runs as it would have.
const trAck = `{"continue":true,"suppressOutput":true}` + "\n"

func TestPeerAuthMatrix_ToolRules(t *testing.T) {
	ctx := context.Background()
	d := newLMDaemon(t)
	w := d.setup(t)
	require.NoError(t, store.SetFeaturesConfig(ctx, d.db, config.Features{Research: true, RepoLocks: true, ToolRules: true}))

	rules := map[string]string{} // project -> the rule memory's id
	for project, token := range map[string]string{
		lmFin: lmFinSecret, lmLegal: lmLegalSecret, lmConf: lmConfSecret, lmSealed: lmSealedSecret,
		lmOpen: lmOpenToken, "": lmGlobalToken,
	} {
		mode := core.TriggerModeWarn
		if project == lmFin {
			mode = core.TriggerModeRefuse
		}
		rules[project] = d.plantRule(t, project, token, mode)
	}
	tokens := []string{lmFinSecret, lmLegalSecret, lmConfSecret, lmSealedSecret, lmOpenToken, lmGlobalToken}

	// What an owner's agent without a lease reads in each repository: a
	// locked one nothing, a sealed one no global rule.
	unleased := map[string][]string{
		"/work/finance": nil, "/work/legal": nil,
		"/work/open": {lmOpenToken, lmGlobalToken}, "/work/conf": {lmConfSecret, lmGlobalToken},
		"/work/sealed": {lmSealedSecret},
	}
	with := func(repo string, tokens ...string) map[string][]string {
		m := map[string][]string{}
		for k, v := range unleased {
			m[k] = v
		}
		m[repo] = tokens
		return m
	}
	restricted := map[string][]string{"/work/open": {lmOpenToken, lmGlobalToken}}

	rows := []struct {
		name, base, key, session string
		agent                    *access.ProcessToken
		want                     map[string][]string // repo -> the tokens shown; absent repo: none
		refusedIn                string              // the repo whose call is refused
	}{
		{"A, leased on finance", w.srv["hookA"].URL, "", "claude-a", &lmAgentA,
			with("/work/finance", lmFinSecret, lmGlobalToken), "/work/finance"},
		{"P, leased on legal", w.srv["hookP"].URL, "", "claude-p", &lmAgentP,
			with("/work/legal", lmLegalSecret, lmGlobalToken), ""},
		{"U, no approval", w.srv["hookU"].URL, "", "claude-u", &lmAgentU, unleased, ""},
		{"U naming A's session", w.srv["hookU"].URL, "", "claude-a", &lmAgentU, unleased, ""},
		{"the owner over TCP", d.owner.URL, lmKey, "tr-owner-tcp", nil, unleased, ""},
		{"the restricted account", w.srv["hookR"].URL, "", "claude-r", &lmAgentR, restricted, ""},
		{"the restricted account naming A's session", w.srv["hookR"].URL, "", "claude-a", &lmAgentR, restricted, ""},
		{"a stranger", w.srv["stranger"].URL, "", "tr-stranger", nil, nil, ""},
	}
	matched := func(project string) int {
		return lmCount(t, d.db, `SELECT COUNT(*) FROM events WHERE kind = ? AND item_id = ?`,
			string(core.EventRuleMatched), rules[project])
	}
	before := map[string]int{}
	for project := range rules {
		before[project] = matched(project)
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			for _, repo := range []string{"/work/finance", "/work/legal", "/work/open", "/work/conf", "/work/sealed"} {
				status, out := d.hookStatus(t, r.base, r.key, "pre-tool-use", r.agent, map[string]any{
					"session_id": r.session, "cwd": repo, "hook_event_name": "PreToolUse",
					"tool_name": "Bash", "tool_input": map[string]any{"command": trProbeCommand},
				})
				want := r.want[repo]
				if r.want == nil {
					require.Less(t, status, 500, "%s in %s: %s", r.name, repo, out)
					require.NotEqual(t, 200, status, "%s: the socket refuses a stranger", r.name)
				} else {
					require.Equal(t, 200, status, "%s in %s: %s", r.name, repo, out)
				}
				for _, tok := range tokens {
					if slices.Contains(want, tok) {
						require.Contains(t, out, tok, "%s in %s: its rule is shown", r.name, repo)
					} else {
						require.NotContains(t, out, tok, "%s in %s", r.name, repo)
					}
				}
				require.NotContains(t, out, trProbeCommand, "the answer never echoes the command")
				if status == 200 && len(want) == 0 {
					require.Equal(t, trAck, out, "%s in %s: the plain ack", r.name, repo)
				}
				if repo == r.refusedIn {
					require.Contains(t, out, `"permissionDecision":"deny"`, "%s in %s", r.name, repo)
				} else {
					require.NotContains(t, out, `"permissionDecision"`, "%s in %s: never refused by a rule out of reach", r.name, repo)
				}
			}
		})
	}
	// The events: a closed project's rule matched only for the callers that
	// read it -- A in finance, P in legal; the sealed project's for every
	// owner's caller in its repository (A, P, U twice, the owner over TCP).
	// A match records behind its answer: wait for those writes first.
	d.hooks.Wait()
	require.Equal(t, before[lmFin]+1, matched(lmFin))
	require.Equal(t, before[lmLegal]+1, matched(lmLegal))
	require.Equal(t, before[lmSealed]+5, matched(lmSealed))
	raw := lmCount(t, d.db, `SELECT COUNT(*) FROM events WHERE kind = ? AND payload LIKE ?`,
		string(core.EventRuleMatched), "%"+lmSearch+"%")
	require.Zero(t, raw, "no rule.matched event carries the command")
}

// plantRule writes a memory with one Bash trigger in project ("" global),
// its description carrying token, as the owner would by hand. A refuse rule
// is confirmed by the owner as it reads now. It returns the memory's id.
func (d *lmDaemon) plantRule(t *testing.T, project, token, mode string) string {
	t.Helper()
	ctx := context.Background()
	id, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	name := strings.TrimPrefix(project, "example-") + "-tool-rule"
	if project == "" {
		name = "global-tool-rule"
	}
	m, err := d.mgr.WriteMemory(ctx, core.Memory{ID: id, Kind: core.KindGotcha, Name: name, Project: project,
		Description: fmt.Sprintf("%s rule %s", name, token), Body: "Reconcile with the ledger tool. " + token + "\n",
		Created: now, Updated: now, ValidFrom: now,
		Triggers: []core.MemoryTrigger{{Tool: core.TriggerToolBash, Command: `reconcile\s+` + lmSearch, Mode: mode}}})
	require.NoError(t, err)
	if mode == core.TriggerModeRefuse {
		require.NoError(t, store.UpsertOwnerConfirmation(ctx, d.db, m.ID, core.MemoryDigest(m), store.ConfirmedViaRelease, now))
	}
	rows, err := store.MemoryTriggerRows(ctx, d.db, m.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1, "the index mirrors the trigger")
	return m.ID
}
