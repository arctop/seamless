package mcp_test

// DA-T7b review (plan dispatcher-hub, task 01M9VC9WYW8DCM0ZAY46FQPW1T): tests
// that each prove one finding of the fresh-context security review of board
// conversations (DA-T4) at da-hub/t4-conversations. Each fails on the
// reviewed tree and states the behavior the fix should give. This file lives
// on the review branch da-hub/t7b-review-tests only, which is never merged.
// Generic names only.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// bcSecret is a sealed project outside the family: no conversation the
// requester takes part in was ever opened into it.
const bcSecret = "example-secret"

func (r *bcRig) sealedOutsider() {
	r.t.Helper()
	_, err := store.EnsureProject(r.ctx, r.db, bcSecret, bcSecret)
	require.NoError(r.t, err)
	require.NoError(r.t, store.SetProjectIsolation(r.ctx, r.db, bcSecret, core.IsolationSealed))
}

// C1: the owner's release ("the requester may write what it hears into its
// own home's unit", design note S4: "clears C -> family for this
// conversation") is recorded as a flow from EVERY entry the sender's message
// held into the requester's unit, not from the conversation's project alone.
// So content of a sealed project the owner never released -- here one the
// counterpart heard in another conversation the owner opened WITHOUT a
// release -- is laundered into the requester's family by a release the owner
// gave for the vault.
func TestDAT7bReview_ReleaseClearsOnlyTheConversationsProject(t *testing.T) {
	r := newBCRig(t, true, true, bcDefaultLimits(), config.Board{})
	r.sealedOutsider()
	hub := r.agent(bcHub, "hub-a", bcApp)
	vault := r.agent("owner", "owner-vault", bcVault)
	secret := r.agent("owner", "owner-secret", bcSecret)

	// The owner lets the vault's session hear the secret project's session,
	// with no release: the vault is confined to what the secret may reach.
	inner := r.request(vault, bcSecret, nil)
	r.open(inner, secret, false)
	r.say(secret, inner, "SECRETWORD the merger terms")
	require.Len(t, r.read(vault), 1)

	// The owner then opens the hub's conversation with the vault, releasing
	// what the hub hears from the vault into its home's unit.
	outer := r.request(hub, bcVault, nil)
	r.open(outer, vault, true)
	r.say(vault, outer, "the vault's own answer")
	require.Len(t, r.read(hub), 1)

	landed, text := r.memoryWrite(hub, bcApp, "after-the-vault")
	require.False(t, landed, "the release covers the vault (the conversation's project), never the secret project "+
		"its counterpart held: %s", text)
}

// C2: a conversation is "between exactly two sessions" (design note S4: "a
// third session is refused to read or post"), but a post into it is judged
// by the session the call acts as, never by the process that makes it: any
// other agent of the same account that can name the party session with
// session= posts free text across the fence the owner opened for the party
// alone. The requester's agent process is recorded at the request
// (requester_process) and never read again.
func TestDAT7bReview_AnotherTabCannotPostAsTheParty(t *testing.T) {
	r := newBCRig(t, true, true, bcDefaultLimits(), config.Board{})
	hub := r.agent(bcHub, "hub-a", bcApp)
	other := r.agent(bcHub, "hub-b", bcApp) // another tab of the same account
	vault := r.agent("owner", "owner-vault", bcVault)
	id := r.request(hub, bcVault, nil)
	r.open(id, vault, false)

	isErr, text := callErr(t, r.ctx, other.cli, "board_post", map[string]any{"session": hub.sess.Name,
		"to": "conversation:" + id, "text": "OTHERTAB words into the compartment"})
	got := r.read(vault)
	for _, m := range got {
		require.NotContains(t, m["text"], "OTHERTAB", "another tab's words reached the compartment")
	}
	require.True(t, isErr, "a post from a process outside the party's tree is refused as a missing "+
		"conversation's: %s", text)
}

// C2 (read side): the same tab, acting as the party session, takes the
// counterpart's reply off the party's queue: delivery refuses it there (the
// chain holds no hop of the party's agent), and the message is spent unshown,
// so the party never reads it.
func TestDAT7bReview_AnotherTabCannotSwallowThePartysMessages(t *testing.T) {
	r := newBCRig(t, true, true, bcDefaultLimits(), config.Board{})
	hub := r.agent(bcHub, "hub-a", bcApp)
	other := r.agent(bcHub, "hub-b", bcApp)
	vault := r.agent("owner", "owner-vault", bcVault)
	id := r.request(hub, bcVault, nil)
	r.open(id, vault, false)
	r.say(vault, id, "the reply the hub waits for")

	_, _ = callErr(t, r.ctx, other.cli, "board_read", map[string]any{"session": hub.sess.Name})
	got := r.read(hub)
	require.Len(t, got, 1, "the party's own read still finds the counterpart's reply")
}

// C3: a delivery appends the counterpart's words to the result of the
// recipient's call (claimNoticeMiddleware, inside logMiddleware), and
// logMiddleware files that result in the call's tool.call event under the
// recipient's home. The clearance PR #103 checks is judged when the call
// starts, before the delivery grows the label, so the delivering call's
// event keeps the compartment's text in the requester's home's record.
func TestDAT7bReview_DeliveringCallKeepsNoConversationTextInItsEvent(t *testing.T) {
	for _, path := range []string{"project_list", "board_read"} {
		t.Run(path, func(t *testing.T) {
			r := newBCRig(t, true, true, bcDefaultLimits(), config.Board{})
			hub := r.agent(bcHub, "hub-a", bcApp)
			vault := r.agent("owner", "owner-vault", bcVault)
			id := r.request(hub, bcVault, nil)
			r.open(id, vault, false)
			r.say(vault, id, "VAULTWORD the rotation schedule")

			res := bddCall(t, r.ctx, hub.cli, path, map[string]any{})
			shown := strings.Join(append([]string{resultText(t, res)}, bddExtras(res)...), "\n")
			require.Contains(t, shown, "VAULTWORD", "the hub was shown the vault's words")

			for _, e := range eventsOf(t, r.db, core.EventToolCall) {
				if e["_project"] == bcVault {
					continue
				}
				require.NotContains(t, e["_raw"], "VAULTWORD", "tool.call %v filed under %q keeps the vault's "+
					"words", e["tool"], e["_project"])
			}
		})
	}
}

// resume re-dials a's session from a new agent process, as claude --resume
// (or a restart after a crash) does: the SessionStart hook stamps the
// session's row with the process running it now (store.SetSessionAgentProcess:
// "a session resumed in a new process moves to that process").
func (r *bcRig) resume(account string, a bcAgent) bcAgent {
	r.t.Helper()
	r.next++
	n := r.next
	bridge := access.ProcessToken{PID: int32(10 + n), Version: uint64(100 + n), Boot: bcBoot}
	proc := access.ProcessToken{PID: int32(1000 + n), Version: uint64(2000 + n), Boot: bcBoot}
	require.NoError(r.t, store.SetSessionAgentProcess(r.ctx, r.db, a.sess.ID, proc.AgentID()))
	h := r.srv.Handler()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		v, ok := r.pol.PeerChainView(bcUIDs[account], []access.ProcessToken{bridge, proc})
		require.True(r.t, ok)
		if account != "owner" {
			states, err := store.ReachProjects(req.Context(), r.db)
			require.NoError(r.t, err)
			v = v.WithReachStates(states.States(true))
		}
		h.ServeHTTP(w, req.WithContext(access.WithView(req.Context(), v)))
	}))
	r.t.Cleanup(ts.Close)
	return bcAgent{cli: dialAgent(r.t, r.ctx, ts.URL, proc.AgentID()), sess: a.sess}
}

// C4: under peer_auth the clearance reads what a conversation delivered only
// from the process holders of the caller's chain (clearanceHoldersOf,
// restrictedClearanceHolders), and boardHeard records it there on the one
// process the session was stamped with at the delivery. The same Claude Code
// session resumed in a new process -- its transcript still holding the
// compartment's words -- holds none of it: the "spent" requester writes into
// its family again. boardHeard also records the label on the session and its
// Claude Code conversation, holders the peer_auth clearance never reads.
func TestDAT7bReview_LabelSurvivesAResumeInANewProcess(t *testing.T) {
	for _, account := range []string{bcHub, "owner"} {
		t.Run(account, func(t *testing.T) {
			r := newBCRig(t, true, true, bcDefaultLimits(), config.Board{})
			req := r.agent(account, "req-a", bcApp)
			vault := r.agent("owner", "owner-vault", bcVault)
			id := r.request(req, bcVault, nil)
			r.open(id, vault, false)
			r.say(vault, id, "the rotation schedule")
			require.Len(t, r.read(req), 1)
			landed, _ := r.memoryWrite(req, bcApp, "before-the-resume")
			require.False(t, landed, "confined while its process runs")

			resumed := r.resume(account, req)
			landed, text := r.memoryWrite(resumed, bcApp, "after-the-resume")
			require.False(t, landed, "the resumed session still holds what it heard: %s", text)
		})
	}
}
