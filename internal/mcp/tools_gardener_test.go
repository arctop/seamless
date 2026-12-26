package mcp_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

func TestGardenerProposalsAndApply(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	cli := dialClient(t, ctx, url, testKey)

	// Create a memory through the tool so it exists on disk + index; an archive
	// apply then retires it.
	wrote := callJSON(t, ctx, cli, "memory_write", map[string]any{
		"name": "stale-thing", "kind": "gotcha",
		"description": "an old memory", "body": "body text", "project": "global",
	})
	memID, _ := wrote["id"].(string)
	require.NotEmpty(t, memID)

	// Seed archive + digest proposals directly.
	arch, err := store.CreateProposal(ctx, db, store.ProposalArchive, map[string]any{
		"key": "archive:" + memID, "id": memID, "name": "stale-thing",
	})
	require.NoError(t, err)
	dig, err := store.CreateProposal(ctx, db, store.ProposalDigest, map[string]any{
		"key": "digest:demo:2026-07", "project": "",
		"title": "Session digest -- 2026-07", "body": "- did work",
	})
	require.NoError(t, err)

	// gardener_proposals lists both; the kind filter narrows.
	all := callJSON(t, ctx, cli, "gardener_proposals", nil)
	require.Equal(t, float64(2), all["count"])
	archives := callJSON(t, ctx, cli, "gardener_proposals", map[string]any{"kind": "archive"})
	require.Equal(t, float64(1), archives["count"])

	// Apply the archive: the memory is retired (leaves the active index).
	applied := callJSON(t, ctx, cli, "gardener_apply", map[string]any{"id": arch.ID})
	require.Equal(t, "applied", applied["status"])
	require.Equal(t, "archive", applied["kind"])
	_, found, err := store.MemoryByName(ctx, db, "", "stale-thing")
	require.NoError(t, err)
	require.False(t, found, "archived memory must leave the active index")

	// Dismiss the digest: no side effect, just resolved.
	dismissed := callJSON(t, ctx, cli, "gardener_apply", map[string]any{"id": dig.ID, "action": "dismiss"})
	require.Equal(t, "dismissed", dismissed["status"])

	// Nothing pending now.
	none := callJSON(t, ctx, cli, "gardener_proposals", nil)
	require.Equal(t, float64(0), none["count"])

	// Applying an already-resolved proposal is a tool error, not a transport error.
	res, err := cli.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{
		Name: "gardener_apply", Arguments: map[string]any{"id": arch.ID},
	}})
	require.NoError(t, err)
	require.True(t, res.IsError)

	// No session names this connection, so both decisions are an agent's.
	for _, id := range []string{arch.ID, dig.ID} {
		p, ok, err := store.ProposalByID(ctx, db, id)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, "agent", p.ResolvedBy, p.Kind)
	}
}

// An agent's decision is recorded in its session's name, on the proposal and
// on the decision's event, whichever tier it took.
func TestGardenerApply_RecordsTheSessionsName(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	cli := dialClient(t, ctx, url, testKey)
	started := callJSON(t, ctx, cli, "session_start", map[string]any{"cwd": "/work/demo"})
	name, _ := started["name"].(string)
	require.NotEmpty(t, name)

	for _, action := range []string{"apply", "dismiss", "hide"} {
		p, err := store.CreateProposal(ctx, db, store.ProposalDigest, map[string]any{
			"key": "digest:demo:" + action, "project": "demo",
			"title": "Session digest -- " + action, "body": "- did work",
		})
		require.NoError(t, err)
		callJSON(t, ctx, cli, "gardener_apply", map[string]any{"id": p.ID, "action": action})
		got, ok, err := store.ProposalByID(ctx, db, p.ID)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, name, got.ResolvedBy, action)
		var by string
		require.NoError(t, db.QueryRowContext(ctx, `SELECT json_extract(payload, '$.by') FROM events
			WHERE kind = 'gardener.action' AND item_id = ? AND json_extract(payload, '$.action') = ?`,
			p.ID, action).Scan(&by))
		require.Equal(t, name, by, action)
	}
}

// The agent surface carries both rejection tiers, and they resolve to different
// statuses. It also has to refuse an action it does not know rather than
// falling through to the apply default -- resolving a proposal is not something
// to guess at.
func TestGardenerApply_RejectionTiers(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	cli := dialClient(t, ctx, url, testKey)

	mk := func(key string) string {
		t.Helper()
		p, err := store.CreateProposal(ctx, db, store.ProposalToolError, map[string]any{
			"key": key, "project": "", "surface": "tool", "name": "tasks_add",
			"suggested_title": "tasks_add: " + key,
		})
		require.NoError(t, err)
		return p.ID
	}

	dismissed := callJSON(t, ctx, cli, "gardener_apply", map[string]any{"id": mk("err:a"), "action": "dismiss"})
	require.Equal(t, store.ProposalDismissed, dismissed["status"])

	hideID := mk("err:b")
	hidden := callJSON(t, ctx, cli, "gardener_apply", map[string]any{"id": hideID, "action": "hide"})
	require.Equal(t, store.ProposalHidden, hidden["status"])

	got, ok, err := store.ProposalByID(ctx, db, hideID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, store.ProposalHidden, got.Status)

	// An unknown action names the ones that exist instead of silently applying.
	isErr, txt := callErr(t, ctx, cli, "gardener_apply", map[string]any{"id": mk("err:c"), "action": "ignore"})
	require.True(t, isErr)
	require.Contains(t, txt, "hide")
	require.Equal(t, 1, len(mustPendingProposals(t, ctx, db)), "the refused proposal is untouched")
}

func mustPendingProposals(t *testing.T, ctx context.Context, db *sql.DB) []store.Proposal {
	t.Helper()
	ps, err := store.PendingProposals(ctx, db, "")
	require.NoError(t, err)
	return ps
}

// gardener_propose's project argument passes the scope guards every other tool's
// does, and names one project: a slug nothing registered and an unsafe one are
// refused (TestGardenerPropose_RefusalsNameTheOperationAndFileNothing), "all"
// is refused as everywhere else, and both spellings of the global scope and a
// real project are taken.
func TestGardenerProposeProjectArgument(t *testing.T) {
	f := newGPFixture(t)
	ops := []any{map[string]any{"op": "archive", "target": f.ids["port-8080-note"]}}
	isErr, txt := callErr(t, f.ctx, f.cli, "gardener_propose", map[string]any{"ops": ops, "project": "all"})
	require.True(t, isErr)
	require.Contains(t, txt, `project "all" is reserved`)
	require.Empty(t, mustPendingProposals(t, f.ctx, f.db))

	for i, project := range []string{"global", "_global", "demo"} {
		res := callJSON(t, f.ctx, f.cli, "gardener_propose", map[string]any{"ops": ops, "project": project})
		require.EqualValues(t, 1, len(res["created"].([]any))+len(res["skipped"].([]any)), project)
		require.Equal(t, i == 0, len(res["created"].([]any)) == 1, "the first call files it, the others find it filed")
	}
}

// TestProjectCreateRejectsAllToken pins the reservation of "all": every other
// surface refuses the word where a project is named (validateProjectArg), so
// a project created under it could never be named again.
func TestProjectCreateRejectsAllToken(t *testing.T) {
	ctx := context.Background()
	url, _ := newServer(t)
	cli := dialClient(t, ctx, url, testKey)

	isErr, txt := callErr(t, ctx, cli, "project_create", map[string]any{"name": "All", "slug": "all"})
	require.True(t, isErr, `slug "all" must be reserved`)
	require.Contains(t, txt, `slug "all" is reserved: it says every project`)
	require.Empty(t, projectSlugs(callJSON(t, ctx, cli, "project_list", nil)))
}

// seedProposal files a proposal row directly, standing in for a pass that ran
// before the fence question is asked.
func seedProposal(t *testing.T, ctx context.Context, db *sql.DB, kind string, payload map[string]any) string {
	t.Helper()
	payload["key"] = kind + ":" + t.Name() + ":" + payloadKeySuffix(payload)
	p, err := store.CreateProposal(ctx, db, kind, payload)
	require.NoError(t, err)
	return p.ID
}

// payloadKeySuffix keeps two seeded proposals in one test from colliding on the
// dedup key.
func payloadKeySuffix(payload map[string]any) string {
	if id, ok := payload["id"].(string); ok {
		return id
	}
	return "x"
}

// pendingIDs lists the still-pending proposal ids, for asserting that a refused
// resolve left the queue exactly as it found it.
func pendingIDs(t *testing.T, ctx context.Context, db *sql.DB) []string {
	t.Helper()
	ps, err := store.PendingProposals(ctx, db, "")
	require.NoError(t, err)
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.ID)
	}
	return out
}

// proposalIDs pulls the ids out of a gardener_proposals result.
func proposalIDs(t *testing.T, out map[string]any) []string {
	t.Helper()
	rows, ok := out["proposals"].([]any)
	require.True(t, ok, "proposals is a list")
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		obj, ok := row.(map[string]any)
		require.True(t, ok, "each proposal is an object")
		id, _ := obj["id"].(string)
		ids = append(ids, id)
	}
	return ids
}

// TestGardenerProposalsOmitsWhatTheCallerMayNotRead is the listing half of the
// gardener fence. A proposal row carries no project column, so before this the
// whole pending queue -- payloads included, with every memory name, description
// and similarity score in them -- went to any caller that asked.
//
// The drop is silent by design: no "1 withheld" count, since that is itself a
// report of how much a fenced project has going on.
func TestGardenerProposalsOmitsWhatTheCallerMayNotRead(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	isolate(t, ctx, db, "vault", core.IsolationSealed)

	vault := bindClient(t, ctx, db, url, "vault")
	vaultMem := callJSON(t, ctx, vault, "memory_write", map[string]any{
		"name": "vault-thing", "kind": "gotcha", "description": "fenced", "body": "b\n",
	})["id"].(string)

	outside := bindClient(t, ctx, db, url, "demo")
	openMem := callJSON(t, ctx, outside, "memory_write", map[string]any{
		"name": "open-thing", "kind": "gotcha", "description": "open", "body": "b\n",
	})["id"].(string)

	fenced := seedProposal(t, ctx, db, store.ProposalArchive,
		map[string]any{"id": vaultMem, "name": "vault-thing", "project": "vault"})
	open := seedProposal(t, ctx, db, store.ProposalArchive,
		map[string]any{"id": openMem, "name": "open-thing", "project": "demo"})
	require.Len(t, pendingIDs(t, ctx, db), 2, "both rows exist in the store")

	seen := callJSON(t, ctx, outside, "gardener_proposals", nil)
	require.Equal(t, float64(1), seen["count"])
	require.Equal(t, []string{open}, proposalIDs(t, seen), "the sealed project's row is not listed")

	// The kind filter does not become a way around it.
	filtered := callJSON(t, ctx, outside, "gardener_proposals", map[string]any{"kind": "archive"})
	require.Equal(t, []string{open}, proposalIDs(t, filtered))

	// The fenced project's own session still sees its own row -- and, being
	// sealed, nothing else.
	mine := callJSON(t, ctx, vault, "gardener_proposals", nil)
	require.Equal(t, []string{fenced}, proposalIDs(t, mine))
}

// TestGardenerApplyRefusesAcrossTheFence is the resolve half. Apply AND dismiss
// are both refused: dismissing settles a fenced project's review queue, and the
// call's own outcome would report that the proposal exists.
func TestGardenerApplyRefusesAcrossTheFence(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	isolate(t, ctx, db, "vault", core.IsolationSealed)

	vault := bindClient(t, ctx, db, url, "vault")
	vaultMem := callJSON(t, ctx, vault, "memory_write", map[string]any{
		"name": "vault-thing", "kind": "gotcha", "description": "fenced", "body": "b\n",
	})["id"].(string)
	fenced := seedProposal(t, ctx, db, store.ProposalArchive,
		map[string]any{"id": vaultMem, "name": "vault-thing", "project": "vault"})

	outside := bindClient(t, ctx, db, url, "demo")
	for _, action := range []string{"apply", "dismiss"} {
		isErr, txt := callErr(t, ctx, outside, "gardener_apply", map[string]any{"id": fenced, "action": action})
		require.True(t, isErr, "%s across the fence must be refused", action)
		require.Contains(t, txt, "vault", "the refusal names the project, which it never hides")
		require.Contains(t, txt, string(core.IsolationSealed), "and the rule that refused")
		require.NotContains(t, txt, "fenced", "no proposal content is echoed")
	}
	require.Equal(t, []string{fenced}, pendingIDs(t, ctx, db), "a refused resolve leaves the queue untouched")

	// The project's own session resolves it normally: the fence is about who is
	// outside, not about disabling the proposal.
	applied := callJSON(t, ctx, vault, "gardener_apply", map[string]any{"id": fenced})
	require.Equal(t, "applied", applied["status"])
}

// TestGardenerApplyRechecksIsolationAtApplyTime is the stale-proposal case: a
// reproject raised while its source project was open, applied after the project
// was tightened. The proposal's evidence predates the fence, so the check that
// matters is the one made NOW -- otherwise a pre-tighten row is a standing
// instruction to carry a memory out of a project that has since closed.
func TestGardenerApplyRechecksIsolationAtApplyTime(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	_, err := store.EnsureProject(ctx, db, "client-work", "Client work")
	require.NoError(t, err)

	work := bindClient(t, ctx, db, url, "client-work")
	memID := callJSON(t, ctx, work, "memory_write", map[string]any{
		"name": "deploy-topology", "kind": "reference", "description": "how it deploys", "body": "b\n",
	})["id"].(string)
	stale := seedProposal(t, ctx, db, store.ProposalReproject, map[string]any{
		"id": memID, "name": "deploy-topology", "from": "client-work", "to": "demo",
	})

	// Before the tighten the outside caller sees it and could resolve it: without
	// this the test would pass on a proposal that was never visible at all.
	outside := bindClient(t, ctx, db, url, "demo")
	require.Equal(t, []string{stale}, proposalIDs(t, callJSON(t, ctx, outside, "gardener_proposals", nil)))

	require.NoError(t, store.SetProjectIsolation(ctx, db, "client-work", core.IsolationConfidential))

	require.Empty(t, proposalIDs(t, callJSON(t, ctx, outside, "gardener_proposals", nil)),
		"the tighten retroactively withdraws the proposal from outside callers")
	isErr, txt := callErr(t, ctx, outside, "gardener_apply", map[string]any{"id": stale})
	require.True(t, isErr, "a pre-tighten proposal must not still move a memory out of the fence")
	require.Contains(t, txt, "client-work")
	require.Contains(t, txt, string(core.IsolationConfidential))
	require.Equal(t, []string{stale}, pendingIDs(t, ctx, db))
}

// TestGardenerFailsClosedOnAnUnattributableProposal pins the direction an
// undecidable payload fails in. A digest with no project key is not "probably
// global" -- "" is a real scope, so an absent key leaves nothing to check a fence
// against, and the row leaves the agent surface entirely. The console is exempt
// and still shows it to the owner.
func TestGardenerFailsClosedOnAnUnattributableProposal(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	cli := dialClient(t, ctx, url, testKey)

	unattributable := seedProposal(t, ctx, db, store.ProposalDigest,
		map[string]any{"month": "2026-07", "title": "Session digest", "body": "- did work"})

	require.Empty(t, proposalIDs(t, callJSON(t, ctx, cli, "gardener_proposals", nil)),
		"an unattributable proposal is listed to nobody, the global scope included")
	isErr, txt := callErr(t, ctx, cli, "gardener_apply", map[string]any{"id": unattributable})
	require.True(t, isErr)
	require.Contains(t, txt, "names no project")
	require.Contains(t, txt, "console", "the refusal names the remedy")
	require.Equal(t, []string{unattributable}, pendingIDs(t, ctx, db))
}

// A proposal's payload may record provenance stamps, and a stamp names another
// project than the ones the listing's fence judges. The listing names them as
// memory_read names a memory's own: a restricted account is told how many it
// may not be told about, the owner's sessions read them all, and what is
// stored stays whole, since the apply writes it onto the memory.
func TestGardenerProposals_StampsAreNarrowedToTheCallersView(t *testing.T) {
	r := newKARig(t, kaOpts{})
	src := func(name string) map[string]any {
		id, err := core.NewID()
		require.NoError(t, err)
		now := time.Now().UTC()
		m, err := r.mgr.WriteMemory(r.ctx, core.Memory{ID: id, Kind: core.KindGotcha, Name: name, Project: kaOpen,
			Description: name, Body: "b\n", Created: now, Updated: now, ValidFrom: now})
		require.NoError(t, err)
		return map[string]any{"id": m.ID, "name": m.Name}
	}
	filed, err := store.CreateProposal(r.ctx, r.db, store.ProposalConsolidate, map[string]any{
		"key": "consolidate:stamped", "name": "unified", "kind": "runbook", "project": kaOpen, "description": "one", "body": "b",
		"sources":     []any{src("part-a"), src("part-b")},
		"may_contain": []core.Stamp{{Project: kaConf, Via: core.StampViaGrant, Ref: "01JTESTGRANT0000000000001"}},
	})
	require.NoError(t, err)
	unread, err := store.CreateProposal(r.ctx, r.db, store.ProposalDigest, map[string]any{
		"key": "digest:unreadable", "project": kaOpen, "title": "t", "body": "b", "may_contain": "from " + kaConf})
	require.NoError(t, err)
	payloads := func(out map[string]any) map[string]map[string]any {
		got := map[string]map[string]any{}
		for _, p := range out["proposals"].([]any) {
			got[p.(map[string]any)["id"].(string)] = p.(map[string]any)["payload"].(map[string]any)
		}
		require.Len(t, got, 2)
		return got
	}

	listed := r.call(r.agent, "gardener_proposals", map[string]any{})
	require.NotContains(t, mustJSON(t, listed), kaConf)
	got := payloads(listed)
	require.NotContains(t, got[filed.ID], "may_contain")
	require.EqualValues(t, 1, got[filed.ID]["may_contain_withheld"])
	require.NotContains(t, got[unread.ID], "may_contain", "what does not read as stamps is not shown")

	got = payloads(r.call(r.owner, "gardener_proposals", map[string]any{}))
	require.Equal(t, []any{map[string]any{"project": kaConf, "grant": "01JTESTGRANT0000000000001"}}, got[filed.ID]["may_contain"])
	require.NotContains(t, got[filed.ID], "may_contain_withheld")

	stored, _, err := store.ProposalByID(r.ctx, r.db, filed.ID)
	require.NoError(t, err)
	require.Contains(t, mustJSON(t, map[string]any{"p": stored.Payload["may_contain"]}), kaConf)
}
