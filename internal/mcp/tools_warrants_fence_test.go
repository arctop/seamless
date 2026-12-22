package mcp_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
)

// The warrant tools hold an account's warrants apart by project as the
// service does (warrants.follows): the session a call acts as decides which
// of its account's warrants it lists, reads by id, withdraws and changes.
// The owner's agents all file as one requester, so two of their sessions,
// one at home in a confidential project and one in an open one, are the
// case: the open one sees and touches nothing of the confidential one's,
// a call that acts as no session likewise, and the filing session keeps
// everything.
func TestWarrantTools_HeldApartByProject(t *testing.T) {
	const fenced = "example-fenced"
	r := newWarrantRig(t, true, func(w *config.Warrants) {
		w.Requesters = append(w.Requesters, config.WarrantRequester{Account: config.WarrantOwnerRequester, Catalogs: []string{wrExecutor}})
	})
	isolate(t, r.ctx, r.db, fenced, core.IsolationConfidential)
	callJSON(t, r.ctx, r.executor, mcpserver.WarrantCatalogTool, map[string]any{"catalog": wrCatalog})
	session := func(project string) string {
		id, err := core.NewID()
		require.NoError(t, err)
		now := time.Now().UTC()
		require.NoError(t, store.CreateSession(r.ctx, r.db, core.Session{ID: id, Name: "sess/" + project, ProjectSlug: project,
			Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
		return id
	}
	inside, outside := session(fenced), session(wrProject)
	request := func(sess, title string, more map[string]any) map[string]any {
		args := map[string]any{
			"catalog": wrExecutor, "action": "create_change", "params": map[string]any{"title": title},
			"target": map[string]any{"repo": "example/app"}, "objects": map[string]any{"head": "sha1:" + fmt.Sprintf("%040d", 1)},
			"justification": "ready", "session": sess,
		}
		for k, v := range more {
			args[k] = v
		}
		return args
	}
	ids := func(args map[string]any) []string {
		out := []string{}
		for _, w := range callJSON(t, r.ctx, r.owner, mcpserver.WarrantListTool, args)["warrants"].([]any) {
			out = append(out, w.(map[string]any)["id"].(string))
		}
		return out
	}
	state := func(id string) string {
		w, ok, err := store.WarrantByID(r.ctx, r.db, id)
		require.NoError(t, err)
		require.True(t, ok)
		return w.State
	}

	filed := callJSON(t, r.ctx, r.owner, mcpserver.WarrantRequestTool, request(inside, "written in the fenced project", nil))
	id := filed["id"].(string)
	open := callJSON(t, r.ctx, r.owner, mcpserver.WarrantRequestTool, request(outside, "written in the open project", nil))
	openID := open["id"].(string)
	var before int
	require.NoError(t, r.db.QueryRowContext(r.ctx, `SELECT COUNT(*) FROM warrants`).Scan(&before))

	// From the open project's session, and from no session: only the open
	// project's warrant, and the fenced one answers as none.
	for _, who := range []map[string]any{{"session": outside}, {}} {
		require.Equal(t, []string{openID}, ids(who), "%v", who)
		byID := map[string]any{"id": id}
		for k, v := range who {
			byID[k] = v
		}
		isErr, text := callErr(t, r.ctx, r.owner, mcpserver.WarrantListTool, byID)
		require.True(t, isErr, text)
		require.NotContains(t, text, "written in the fenced project")
		isErr, text = callErr(t, r.ctx, r.owner, mcpserver.WarrantWithdrawTool, byID)
		require.True(t, isErr, text)
		require.Contains(t, text, "no warrant "+id+" of yours")
	}
	isErr, text := callErr(t, r.ctx, r.owner, mcpserver.WarrantRequestTool, request(outside, "changed from outside", map[string]any{"replaces": id}))
	require.True(t, isErr, text)
	require.Contains(t, text, "no warrant "+id+" of yours to change")
	require.Equal(t, store.WarrantRequested, state(id))
	var after int
	require.NoError(t, r.db.QueryRowContext(r.ctx, `SELECT COUNT(*) FROM warrants`).Scan(&after))
	require.Equal(t, before, after, "the refused change filed nothing")

	// The filing session: both projects' warrants (a confidential project
	// reads an open one), the fenced one by id, changed and withdrawn.
	require.ElementsMatch(t, []string{id, openID}, ids(map[string]any{"session": inside}))
	require.Equal(t, []string{id}, ids(map[string]any{"session": inside, "id": id}))
	next := callJSON(t, r.ctx, r.owner, mcpserver.WarrantRequestTool, request(inside, "changed in place", map[string]any{"replaces": id}))
	require.Equal(t, store.WarrantSuperseded, state(id))
	out := callJSON(t, r.ctx, r.owner, mcpserver.WarrantWithdrawTool, map[string]any{"id": next["id"], "session": inside})
	require.Equal(t, store.WarrantWithdrawn, out["state"])

	// The open project's own warrant is withdrawn from it as before, and
	// the executor's list is the executor's: it never asked a project.
	out = callJSON(t, r.ctx, r.owner, mcpserver.WarrantWithdrawTool, map[string]any{"id": openID, "session": outside})
	require.Equal(t, store.WarrantWithdrawn, out["state"])
	callJSON(t, r.ctx, r.executor, mcpserver.WarrantListTool, map[string]any{})
}
