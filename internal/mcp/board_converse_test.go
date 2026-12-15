package mcp_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
)

// A restricted entry's converse list at the MCP edge: an account whose entry
// lists a project under converse alone may ask the owner for a board
// conversation into it, and gets nothing else of it -- no memories, notes,
// tasks, recall, grant or control message, nothing beyond the slug. A tab
// that heard such a conversation sends nothing on the board anywhere but
// that project, asks for no conversation into another, and stays so after
// the conversation ends; every record of it is filed in the conversation's
// project. Generic names only, over the conversation rig (bcTalker).

// bcVaultContent writes a memory, a note and a task into the vault as the
// owner's agent there, each carrying word.
func (r *bcRig) bcVaultContent(owner bcAgent, word string) string {
	r.t.Helper()
	r.ok(owner, "memory_write", map[string]any{"name": "vault-" + word, "kind": "decision",
		"description": "the " + word + " decision", "body": "the " + word + " body", "project": bcVault})
	r.ok(owner, "notes_create", map[string]any{"title": "vault " + word + " note", "body": "the " + word + " note",
		"project": bcVault})
	task := r.ok(owner, "tasks_add", map[string]any{"title": "vault " + word + " task", "project": bcVault})
	id, _ := task["id"].(string)
	require.NotEmpty(r.t, id)
	return id
}

func TestBoardConverse_ReachesNothingButTheConversation(t *testing.T) {
	r := newBCRig(t, true, true, bcDefaultLimits(), config.Board{})
	r.sealedOutsider()
	talker := r.agent(bcTalker, "talk-a", bcApp)
	vault := r.agent("owner", "owner-vault", bcVault)
	taskID := r.bcVaultContent(vault, "zephyrword")
	isErr, text := callErr(t, r.ctx, vault.cli, "recall", map[string]any{"query": "zephyrword"})
	require.False(t, isErr, text)
	require.Contains(t, text, "zephyrword", "the owner's own agent there finds it")
	vaultProject, found, err := store.ProjectBySlug(r.ctx, r.db, bcVault)
	require.NoError(t, err)
	require.True(t, found)

	nothing := func(phase string) {
		t.Helper()
		for _, call := range []struct {
			tool string
			args map[string]any
		}{
			{"memory_read", map[string]any{"name": "vault-zephyrword", "project": bcVault}},
			{"notes_read", map[string]any{"slug": "vault-zephyrword-note", "project": bcVault}},
			{"tasks_list", map[string]any{"project": bcVault}},
			{"tasks_list", map[string]any{"id": taskID}},
			{"tasks_ready", map[string]any{"project": bcVault}},
			{"recall", map[string]any{"query": "zephyrword", "project": bcVault}},
			{"memory_write", map[string]any{"name": "into-vault", "kind": "decision", "description": "d", "body": "b",
				"project": bcVault}},
			{"tasks_add", map[string]any{"title": "a task", "project": bcVault}},
			{"access_request", map[string]any{"project": bcVault, "reason": "read the vault"}},
		} {
			isErr, text := callErr(t, r.ctx, talker.cli, call.tool, call.args)
			require.NotContains(t, text, "zephyrword", "%s: %s %v", phase, call.tool, call.args)
			if call.tool != "recall" {
				require.True(t, isErr, "%s: %s %v answered: %s", phase, call.tool, call.args, text)
			}
		}
		isErr, text := callErr(t, r.ctx, talker.cli, "recall", map[string]any{"query": "zephyrword"})
		require.False(t, isErr, text)
		require.NotContains(t, text, "zephyrword", "%s: recall across what it reaches", phase)
		// Nothing beyond the slug its owner gave it: project_list does not
		// list the project, its id or its level.
		isErr, text = callErr(t, r.ctx, talker.cli, "project_list", map[string]any{})
		require.False(t, isErr, text)
		require.NotContains(t, text, bcVault, phase)
		require.NotContains(t, text, vaultProject.ID, phase)
		// A control message to the vault's session is no message.
		isErr, text = callErr(t, r.ctx, talker.cli, "board_post", map[string]any{"to": vault.sess.Name,
			"type": "control", "payload": map[string]any{"verb": "reread_task", "task": taskID}})
		require.True(t, isErr, "%s: a control message: %s", phase, text)
	}
	nothing("before")

	id := r.request(talker, bcVault, nil)
	c, err := store.BoardConversationByID(r.ctx, r.db, id)
	require.NoError(t, err)
	require.True(t, c.Converse())
	require.Equal(t, "1h", c.Duration, "1h when the agent names none")
	nothing("requested")

	r.open(id, vault, false)
	r.say(talker, id, "how do the vault's notes read?")
	require.Len(t, r.read(vault), 1)
	r.say(vault, id, "they read well")
	require.Len(t, r.read(talker), 1)
	nothing("open")

	// Every record of it is filed in the vault, none in the talker's home.
	evs, err := events.NewRecorder(r.db).ProjectEvents(r.ctx, bcApp, nil, nil, 500)
	require.NoError(t, err)
	for _, e := range evs {
		require.NotEqual(t, id, e.ItemID, "%s filed in the talker's home", e.Kind)
		if c, _ := e.Payload["conversation"].(string); c == id {
			t.Fatalf("%s about the conversation filed in the talker's home", e.Kind)
		}
	}
	evs, err = events.NewRecorder(r.db).ProjectEvents(r.ctx, bcVault, nil, nil, 500)
	require.NoError(t, err)
	kinds := map[core.EventKind]bool{}
	for _, e := range evs {
		if c, _ := e.Payload["conversation"].(string); c == id || e.ItemID == id {
			kinds[e.Kind] = true
			require.Equal(t, store.BoardConversationReachConverse, e.Payload["reach"], e.Kind)
		}
	}
	for _, k := range []core.EventKind{core.EventBoardConversationRequested, core.EventBoardConversationOpened,
		core.EventBoardPosted} {
		require.True(t, kinds[k], "%s filed in the vault", k)
	}
}

// A tab that heard a converse conversation sends nothing on the board
// anywhere but the conversation's project -- not to a session at home, not
// to a channel, not into another conversation -- asks for no conversation
// into another project, and writes nowhere the sealed project's content may
// not go; all of it holds after the conversation ends. Another tab of the
// account is untouched.
func TestBoardConverse_HeardTabStaysConfined(t *testing.T) {
	r := newBCRig(t, true, true, bcDefaultLimits(), config.Board{})
	r.sealedOutsider()
	talker := r.agent(bcTalker, "talk-a", bcApp)
	home := r.agent(bcTalker, "talk-home", bcApp) // another tab of the account, at home
	vault := r.agent("owner", "owner-vault", bcVault)
	r.agent("owner", "owner-secret", bcSecret)
	r.ok(home, "board_channel", map[string]any{"action": "open", "name": "ops"})
	r.ok(talker, "board_channel", map[string]any{"action": "join", "name": "ops"})

	// Before it hears anything, the edges are the matrix's.
	r.ok(talker, "board_post", map[string]any{"to": home.sess.Name, "text": "before"})

	id := r.request(talker, bcVault, nil)
	r.open(id, vault, false)
	r.say(vault, id, "the vault's answer")
	require.Len(t, r.read(talker), 1)

	confined := func(phase string) {
		t.Helper()
		for _, to := range []string{home.sess.Name, "channel:ops"} {
			text := r.refused(talker, "board_post", map[string]any{"to": to, "text": "what the vault said"})
			require.Contains(t, text, "converse", "%s: to %s", phase, to)
		}
		text := r.refused(talker, mcpserver.BoardConversationTool, map[string]any{"action": "request",
			"project": bcSecret, "reason": "and the secret project"})
		require.Contains(t, text, "converse", phase)
		landed, text := r.memoryWrite(talker, bcApp, "after-"+phase)
		require.False(t, landed, "%s: %s", phase, text)
	}
	confined("open")
	refusals, err := events.NewRecorder(r.db).ProjectEvents(r.ctx, bcApp, []core.EventKind{core.EventBoardRefused}, nil, 50)
	require.NoError(t, err)
	require.True(t, slicesContainsReason(refusals, "converse"), "board.refused records the converse reason")
	var request []core.Event
	for _, e := range refusals {
		if e.Payload["tool"] == mcpserver.BoardConversationTool {
			request = append(request, e)
		}
	}
	require.Len(t, request, 1, "the refused conversation request is recorded apart from the refused posts")
	require.Equal(t, "converse", request[0].Payload["reason"])

	r.say(talker, id, "thanks")
	_, err = r.svc.CloseConversation(r.ctx, id, "daemon", "", nil)
	require.NoError(t, err)
	confined("ended")

	// Another tab of the same account heard nothing.
	other := r.agent(bcTalker, "talk-b", bcApp)
	r.ok(other, "board_post", map[string]any{"to": home.sess.Name, "text": "a new tab"})
	r.request(other, bcSecret, nil)
}

// slicesContainsReason reports whether an event of evs carries reason.
func slicesContainsReason(evs []core.Event, reason string) bool {
	for _, e := range evs {
		if r, _ := e.Payload["reason"].(string); strings.EqualFold(r, reason) {
			return true
		}
	}
	return false
}
