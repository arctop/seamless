package mcp_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// Family fences at the tool surface (plan family-fences-board-warrants, FF4;
// FF1 section 6, one test per channel). The fixture is one confidential
// family, example-co: two plain members (app, web), a confidential
// compartment (vault) and a sealed one (safe); and an open project outside it
// (out).
const (
	ffApp   = "example-co-app"
	ffWeb   = "example-co-web"
	ffVault = "example-co-vault"
	ffSafe  = "example-co-safe"
	ffOut   = "example-out"
	ffCo    = "example-co"
)

// ffFence fences the fixture's family in db and registers the outsider.
func ffFence(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	_, err := store.EnsureProject(ctx, db, ffOut, ffOut)
	require.NoError(t, err)
	storetest.FenceFamily(t, db, ffCo, core.IsolationConfidential, map[string]core.Isolation{
		ffApp: core.IsolationOpen, ffWeb: core.IsolationOpen, ffVault: core.IsolationConfidential, ffSafe: core.IsolationSealed,
	})
}

// ffClients binds one client in each of the fixture's projects.
func ffClients(t *testing.T, ctx context.Context, db *sql.DB, url string) map[string]*mcpclient.Client {
	t.Helper()
	out := map[string]*mcpclient.Client{}
	for _, p := range []string{ffApp, ffWeb, ffVault, ffSafe, ffOut} {
		out[p] = bindClient(t, ctx, db, url, p)
	}
	return out
}

// ffItems writes a memory, a note and a task in project through cli, each
// carrying marker, and returns their ids.
func ffItems(t *testing.T, ctx context.Context, cli *mcpclient.Client, project, marker string) (mem, note, task string) {
	t.Helper()
	mem = callJSON(t, ctx, cli, "memory_write", map[string]any{"name": project + "-mem", "kind": "reference",
		"description": "about " + marker, "body": marker + "\n"})["id"].(string)
	note = callJSON(t, ctx, cli, "notes_create", map[string]any{"title": project + " note", "body": marker})["id"].(string)
	task = callJSON(t, ctx, cli, "tasks_add", map[string]any{"title": project + " task", "body": marker})["id"].(string)
	return mem, note, task
}

func ffJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return string(raw)
}

// TestFamilyFence_ByIDReadsFollowUnits is row 1: a by-id read (memory, note,
// task) asks CanRead on the item's project. Plain members read each other's
// items; a confidential compartment reads its plain siblings' and no one
// reads into a compartment from beside it; a sealed compartment reads nothing
// outside itself; an outsider reads nothing of the family.
func TestFamilyFence_ByIDReadsFollowUnits(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	ffFence(t, ctx, db)
	c := ffClients(t, ctx, db, url)
	type ids struct{ mem, note, task string }
	items := map[string]ids{}
	for _, p := range []string{ffApp, ffWeb, ffVault, ffSafe} {
		m, n, k := ffItems(t, ctx, c[p], p, "MARKER-"+p)
		items[p] = ids{m, n, k}
	}
	reads := func(caller, owner string) bool {
		it := items[owner]
		results := []bool{}
		for _, call := range []struct {
			tool string
			args map[string]any
		}{
			{"memory_read", map[string]any{"id": it.mem}},
			{"notes_read", map[string]any{"id": it.note}},
			{"tasks_list", map[string]any{"id": it.task}},
		} {
			isErr, txt := callErr(t, ctx, c[caller], call.tool, call.args)
			if isErr {
				require.NotContains(t, txt, "MARKER-"+owner, "a refusal never echoes content")
			}
			results = append(results, !isErr)
		}
		require.Equal(t, results[0], results[1], "%s reading %s: one rule for every item", caller, owner)
		require.Equal(t, results[0], results[2], "%s reading %s: one rule for every item", caller, owner)
		return results[0]
	}
	for _, tc := range []struct {
		caller, owner string
		want          bool
	}{
		{ffApp, ffWeb, true}, {ffWeb, ffApp, true},
		{ffApp, ffVault, false}, {ffApp, ffSafe, false},
		{ffVault, ffApp, true}, {ffVault, ffSafe, false},
		{ffSafe, ffApp, false}, {ffSafe, ffVault, false},
		{ffOut, ffApp, false}, {ffOut, ffVault, false},
		{ffVault, ffVault, true}, {ffSafe, ffSafe, true},
	} {
		require.Equal(t, tc.want, reads(tc.caller, tc.owner), "%s reads %s", tc.caller, tc.owner)
	}
}

// TestFamilyFence_RecallScopeNeverSpansCompartment is row 2: recall's
// default scope stays the project's own and the global scope (owner answer
// F9), an explicit project= across plain members is allowed, and a
// compartment is never in a sibling's scope, whether asked for or not.
func TestFamilyFence_RecallScopeNeverSpansCompartment(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	ffFence(t, ctx, db)
	c := ffClients(t, ctx, db, url)
	for _, p := range []string{ffApp, ffWeb, ffVault} {
		callJSON(t, ctx, c[p], "memory_write", map[string]any{"name": p + "-zebracorn", "kind": "reference",
			"description": "zebracorn findings of " + p, "body": "zebracorn\n"})
	}
	names := func(out map[string]any) []string {
		var got []string
		hits, _ := out["hits"].([]any)
		for _, h := range hits {
			got = append(got, h.(map[string]any)["name"].(string))
		}
		return got
	}
	require.Equal(t, []string{ffApp + "-zebracorn"}, names(callJSON(t, ctx, c[ffApp], "recall", map[string]any{"query": "zebracorn"})),
		"the default scope is the project's own")
	require.Equal(t, []string{ffWeb + "-zebracorn"}, names(callJSON(t, ctx, c[ffApp], "recall",
		map[string]any{"query": "zebracorn", "project": ffWeb})), "an explicit read across plain members is allowed")
	isErr, txt := callErr(t, ctx, c[ffApp], "recall", map[string]any{"query": "zebracorn", "project": ffVault})
	require.True(t, isErr, "a compartment is never in a sibling's scope")
	require.NotContains(t, txt, "zebracorn findings")
	require.Equal(t, []string{ffVault + "-zebracorn"}, names(callJSON(t, ctx, c[ffVault], "recall", map[string]any{"query": "zebracorn"})))
	require.Empty(t, names(callJSON(t, ctx, c[ffOut], "recall", map[string]any{"query": "zebracorn"})))

	// Lists follow the same rule.
	callJSON(t, ctx, c[ffApp], "tasks_list", map[string]any{"project": ffWeb})
	isErr, _ = callErr(t, ctx, c[ffApp], "tasks_list", map[string]any{"project": ffVault})
	require.True(t, isErr)
}

// TestFamilyFence_WriteIntoCompartmentAnswersTrimmed is row 3a: a plain
// member writes into its family's compartment (the family's content may
// enter it), but the answer is trimmed to the fixed fields, since it may not
// read what it wrote into. Between plain members nothing is trimmed.
func TestFamilyFence_WriteIntoCompartmentAnswersTrimmed(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	ffFence(t, ctx, db)
	c := ffClients(t, ctx, db, url)
	_, vaultNote, vaultTask := ffItems(t, ctx, c[ffVault], ffVault, "the vault's key ceremony")
	_, webNote, webTask := ffItems(t, ctx, c[ffWeb], ffWeb, "the web release plan")

	for _, tc := range []struct {
		tool    string
		args    map[string]any
		content []string
	}{
		{"notes_update", map[string]any{"id": vaultNote, "description": "edited by a sibling"}, []string{"title"}},
		{"notes_append", map[string]any{"id": vaultNote, "body": "appended by a sibling"}, []string{"title"}},
		{"tasks_update", map[string]any{"id": vaultTask, "title": "retitled by a sibling"}, []string{"title", "body"}},
	} {
		out := callJSON(t, ctx, c[ffApp], tc.tool, tc.args)
		raw := ffJSON(t, out)
		require.Equal(t, tc.args["id"], out["id"], "%s lands in the compartment: %s", tc.tool, raw)
		require.NotContains(t, raw, "key ceremony", "%s answered with the compartment's content: %s", tc.tool, raw)
		reason, named := withheldMarker(t, out)
		require.Contains(t, reason, "project "+ffVault+" is confidential")
		require.Contains(t, reason, "the write landed")
		for _, f := range tc.content {
			require.Contains(t, named, f)
			require.NotContains(t, out, f)
		}
	}
	out := callJSON(t, ctx, c[ffApp], "notes_create", map[string]any{"title": "into the vault", "body": "b", "project": ffVault})
	require.Equal(t, ffVault, out["project"], "a plain member creates in its compartment")

	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"notes_append", map[string]any{"id": webNote, "body": "appended by a sibling"}},
		{"tasks_update", map[string]any{"id": webTask, "title": "retitled by a sibling"}},
	} {
		out := callJSON(t, ctx, c[ffApp], tc.tool, tc.args)
		require.NotContains(t, out, "withheld", "one unit reads what it writes: %s", ffJSON(t, out))
	}
}

// TestFamilyFence_DedupHintSkipsCompartment is row 3b: memory_write's dedup
// hint never names a memory the writer may not read. Writing into its
// compartment, a plain member gets no hint naming the compartment's memory;
// writing at home it is offered nothing of the compartment either.
func TestFamilyFence_DedupHintSkipsCompartment(t *testing.T) {
	ctx := context.Background()
	url, db := newServerCfg(t, func(cfg *mcpserver.Config) {
		cfg.Retrieve = retrieve.New(cfg.DB, stubEmbedder{}, config.Budgets{MaxBriefingTokens: 1500, RecallBudgetTokens: 1000}, nil)
	})
	ffFence(t, ctx, db)
	vault := bindClient(t, ctx, db, url, ffVault)
	memID := callJSON(t, ctx, vault, "memory_write", map[string]any{"name": "vault-topology", "kind": "reference",
		"description": "the vault's hardware module layout", "body": "b\n"})["id"].(string)
	require.NoError(t, store.UpsertEmbedding(ctx, db, memID, "memory", "test-embed", []float32{1, 0, 0}))

	in := callJSON(t, ctx, vault, "memory_write", map[string]any{"name": "vault-second", "kind": "reference",
		"description": "d", "body": "b\n"})
	require.Equal(t, "vault-topology", in["similar"].(map[string]any)["name"], "the control: the hint fires inside")

	app := bindClient(t, ctx, db, url, ffApp)
	out := callJSON(t, ctx, app, "memory_write", map[string]any{"name": "from-a-sibling", "kind": "reference",
		"description": "d", "body": "b\n", "project": ffVault})
	raw := ffJSON(t, out)
	require.Equal(t, ffVault, out["project"])
	require.NotContains(t, out, "similar")
	require.NotContains(t, raw, "vault-topology")
	require.NotContains(t, raw, "hardware module")
	_, named := withheldMarker(t, out)
	require.Contains(t, named, "similar")

	home := callJSON(t, ctx, app, "memory_write", map[string]any{"name": "at-home", "kind": "reference", "description": "d", "body": "b\n"})
	require.NotContains(t, ffJSON(t, home), "vault-topology", "the hint's scope at home holds nothing of the compartment")
}

// TestFamilyFence_UsageSummaryNamedRowsFenced is row 6: usage_summary's
// counts stay machine-wide, and its named rows pass CanRead one by one, with
// no withheld marker: a plain member's agent sees its sibling's names and
// never a compartment's; an outsider sees none of the family's.
func TestFamilyFence_UsageSummaryNamedRowsFenced(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	ffFence(t, ctx, db)
	c := ffClients(t, ctx, db, url)
	for p, n := range map[string]int{ffVault: 5, ffWeb: 3, ffOut: 2} {
		id := callJSON(t, ctx, c[p], "memory_write", map[string]any{"name": p + "-ranked", "kind": "reference",
			"description": "ranked", "body": "b\n"})["id"].(string)
		seedInjections(t, ctx, db, id, n)
	}
	app := callJSON(t, ctx, c[ffApp], "usage_summary", nil)
	require.ElementsMatch(t, []string{ffWeb + "-ranked", ffOut + "-ranked"}, topNames(t, app, "topInjected"))
	out := callJSON(t, ctx, c[ffOut], "usage_summary", nil)
	require.Equal(t, []string{ffOut + "-ranked"}, topNames(t, out, "topInjected"))
	for _, s := range []map[string]any{app, out} {
		raw := ffJSON(t, s)
		require.NotContains(t, raw, ffVault+"-ranked")
		require.NotContains(t, raw, "withheld")
		require.Equal(t, float64(10), s["retrieval"].(map[string]any)["injections"], "counts stay machine-wide: %s", raw)
	}
}

// TestFamilyFence_ProposalListingFenced is row 7d: a proposal is listed, and
// applied, only by a caller that may read every project it names
// (ResolveProposalScope): a plain member sees its sibling's and never a
// compartment's, and may not resolve the compartment's.
func TestFamilyFence_ProposalListingFenced(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	ffFence(t, ctx, db)
	c := ffClients(t, ctx, db, url)
	webMem := callJSON(t, ctx, c[ffWeb], "memory_write", map[string]any{"name": "web-thing", "kind": "gotcha",
		"description": "web", "body": "b\n"})["id"].(string)
	vaultMem := callJSON(t, ctx, c[ffVault], "memory_write", map[string]any{"name": "vault-thing", "kind": "gotcha",
		"description": "the vault's secret", "body": "b\n"})["id"].(string)
	web := seedProposal(t, ctx, db, store.ProposalArchive, map[string]any{"id": webMem, "name": "web-thing", "project": ffWeb})
	vault := seedProposal(t, ctx, db, store.ProposalArchive, map[string]any{"id": vaultMem, "name": "vault-thing", "project": ffVault})

	require.Equal(t, []string{web}, proposalIDs(t, callJSON(t, ctx, c[ffApp], "gardener_proposals", nil)))
	require.Empty(t, proposalIDs(t, callJSON(t, ctx, c[ffOut], "gardener_proposals", nil)))
	require.ElementsMatch(t, []string{web, vault}, proposalIDs(t, callJSON(t, ctx, c[ffVault], "gardener_proposals", nil)))
	isErr, txt := callErr(t, ctx, c[ffApp], "gardener_apply", map[string]any{"id": vault, "action": "dismiss"})
	require.True(t, isErr)
	require.NotContains(t, txt, "the vault's secret")
	require.Equal(t, "applied", callJSON(t, ctx, c[ffApp], "gardener_apply", map[string]any{"id": web})["status"],
		"one unit resolves its own")
}

// TestFamilyFence_TellRefusesCompartmentNoteToSibling is row 8a: a tell
// points at a note only where the told session's project may read it, and
// the sender may write into that project. A compartment's note never reaches
// a plain sibling's session; a plain member's note reaches its sibling and
// its compartment; nothing is recorded for a refused tell, and notices carry
// ids, never the note.
func TestFamilyFence_TellRefusesCompartmentNoteToSibling(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	ffFence(t, ctx, db)
	seedAgentAmbient(t, ctx, db, "cc/vault", ffVault, "/work/vault", "100.1")
	seedAgentAmbient(t, ctx, db, "cc/app", ffApp, "/work/app", "200.2")
	seedAgentAmbient(t, ctx, db, "cc/web", ffWeb, "/work/web", "300.3")
	vault, app := dialAgent(t, ctx, url, "100.1"), dialAgent(t, ctx, url, "200.2")
	vaultNote := callJSON(t, ctx, vault, "notes_create", map[string]any{"title": "vault", "body": tlSecret})["id"].(string)
	appNote := callJSON(t, ctx, app, "notes_create", map[string]any{"title": "app", "body": tlSecret})["id"].(string)

	got := tlRefused(t, vault, map[string]any{"to": "cc/app", "note": vaultNote})
	require.Contains(t, got, "session_tell:")
	require.Zero(t, tlCount(t, db, `SELECT COUNT(*) FROM events WHERE kind = ?`, string(core.EventSessionTold)))

	for _, to := range []string{"cc/web", "cc/vault"} {
		out := callJSON(t, ctx, app, "session_tell", map[string]any{"to": to, "note": appNote})
		require.Equal(t, "told", out["status"], to)
		require.NotContains(t, ffJSON(t, out), tlSecret)
	}
	notices := clNoticeTexts(clNoticeCall(t, ctx, vault, "tasks_ready", map[string]any{}))
	require.Len(t, notices, 1)
	require.Contains(t, notices[0], appNote)
	require.NotContains(t, notices[0], tlSecret)
}

// TestFamilyFence_DependencyEdgeIDAndStatusOnly is row 9: a blocker the
// caller may not read shows its id and status to a caller in the same
// family -- the metadata class, never its title -- and today's sentence,
// with no id, to anyone outside it. depends_on and the claim refusal follow
// the same rule.
func TestFamilyFence_DependencyEdgeIDAndStatusOnly(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	ffFence(t, ctx, db)
	c := ffClients(t, ctx, db, url)
	now := time.Now().UTC()
	newTask := func(project, title string, deps ...string) string {
		id, err := core.NewID()
		require.NoError(t, err)
		require.NoError(t, store.CreateTask(ctx, db, core.Task{ID: id, ProjectSlug: project, Title: title,
			Status: core.TaskOpen, DependsOn: deps, CreatedAt: now, UpdatedAt: now}))
		now = now.Add(time.Second)
		return id
	}
	const secret = "re-key the vault hardware module"
	blocker := newTask(ffVault, secret)
	appTask := newTask(ffApp, "app waits on the vault", blocker)
	outTask := newTask(ffOut, "out waits on the vault", blocker)

	ready := callJSON(t, ctx, c[ffApp], "tasks_ready", nil)
	raw := ffJSON(t, ready)
	require.NotContains(t, raw, secret)
	blocked := ready["blocked"].([]any)
	require.Len(t, blocked, 1)
	require.Equal(t, []any{map[string]any{"id": blocker, "status": "open",
		"withheld": "a task across this family's fence blocks this one: only its id and status are shown"}},
		blocked[0].(map[string]any)["blockers"])
	task := callJSON(t, ctx, c[ffApp], "tasks_list", map[string]any{"id": appTask})["tasks"].([]any)[0].(map[string]any)
	require.Equal(t, []any{blocker}, task["depends_on"])
	require.NotContains(t, task, "depends_on_withheld")
	isErr, txt := callErr(t, ctx, c[ffApp], "tasks_claim", map[string]any{"id": appTask})
	require.True(t, isErr)
	require.Contains(t, txt, blocker+" (open)")
	require.NotContains(t, txt, secret)

	ready = callJSON(t, ctx, c[ffOut], "tasks_ready", nil)
	raw = ffJSON(t, ready)
	require.NotContains(t, raw, secret)
	require.NotContains(t, raw, blocker, "outside the family the edge carries no id")
	require.Contains(t, raw, "a task in a project this connection may not reach blocks this one")
	task = callJSON(t, ctx, c[ffOut], "tasks_list", map[string]any{"id": outTask})["tasks"].([]any)[0].(map[string]any)
	require.NotContains(t, task, "depends_on")
	require.Equal(t, float64(1), task["depends_on_withheld"])
	isErr, txt = callErr(t, ctx, c[ffOut], "tasks_claim", map[string]any{"id": outTask})
	require.True(t, isErr)
	require.NotContains(t, txt, blocker)
}

// TestFamilyFence_PlanCompositionShowsCompartmentStepsAsIDs is row 10: a
// family member asking for a compartment's plan gets its steps as {id,
// status} in every group, with the fixed withheld marker; the compartment's
// plan notes stay refused; outside the family the plan is refused outright.
// (The briefing's plan lines, counts only, are retrieve's
// TestFamilyFence_PlanCompositionBriefingLinesAreCountsOnly.)
func TestFamilyFence_PlanCompositionShowsCompartmentStepsAsIDs(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	ffFence(t, ctx, db)
	c := ffClients(t, ctx, db, url)
	const secret = "re-key the vault hardware module"
	step := callJSON(t, ctx, c[ffVault], "tasks_add", map[string]any{"title": secret, "body": secret, "plan": "example-launch"})["id"].(string)
	done := callJSON(t, ctx, c[ffVault], "tasks_add", map[string]any{"title": "audit the vault", "plan": "example-launch"})["id"].(string)
	callJSON(t, ctx, c[ffVault], "tasks_update", map[string]any{"id": done, "status": "done"})
	gated := callJSON(t, ctx, c[ffVault], "tasks_add", map[string]any{"title": "sign the vault", "plan": "example-launch",
		"depends_on": []string{step}})["id"].(string)
	note := callJSON(t, ctx, c[ffVault], "notes_create", map[string]any{"title": "launch narrative", "body": secret,
		"tags": []string{"plan:example-launch"}})["id"].(string)

	for _, member := range []string{ffApp, ffWeb} {
		out := callJSON(t, ctx, c[member], "tasks_ready", map[string]any{"project": ffVault, "plan": "example-launch"})
		raw := ffJSON(t, out)
		require.NotContains(t, raw, secret)
		require.NotContains(t, raw, "sign the vault")
		require.Equal(t, []any{map[string]any{"id": step, "status": "open"}}, out["ready"], raw)
		require.Equal(t, []any{map[string]any{"id": gated, "status": "open"}}, out["blocked"], raw)
		require.Equal(t, []any{}, out["gated"])
		require.Equal(t, []any{}, out["gates"])
		reason, fields := withheldMarker(t, out)
		require.Contains(t, reason, "project "+ffVault+" is a confidential compartment of family "+ffCo)
		require.Equal(t, []string{"title", "body", "depends_on", "blockers", "kind", "gate", "claimed_by", "created_by"}, fields)
		isErr, txt := callErr(t, ctx, c[member], "notes_read", map[string]any{"id": note})
		require.True(t, isErr, "a compartment's narrative notes are withheld")
		require.NotContains(t, txt, secret)
	}
	isErr, txt := callErr(t, ctx, c[ffOut], "tasks_ready", map[string]any{"project": ffVault, "plan": "example-launch"})
	require.True(t, isErr, "outside the family the plan is refused")
	require.NotContains(t, txt, step)
	isErr, _ = callErr(t, ctx, c[ffApp], "tasks_ready", map[string]any{"project": ffVault})
	require.True(t, isErr, "only a plan's steps are offered as metadata")
	own := callJSON(t, ctx, c[ffVault], "tasks_ready", map[string]any{"plan": "example-launch"})
	require.Contains(t, ffJSON(t, own), secret, "the compartment reads its own plan whole")
}

// TestFamilyFence_AmbientFallbackNeverGuessesIntoFamily is row 14: an
// unbound connection never infers its way into a project whose Outer level
// is fenced -- a plain member included -- however unambiguous its ambient
// session.
func TestFamilyFence_AmbientFallbackNeverGuessesIntoFamily(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	ffFence(t, ctx, db)
	seedAmbient(t, ctx, db, "cc/app00000", ffApp)
	cli := dialClient(t, ctx, url, testKey)
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"memory_write", map[string]any{"name": "x", "kind": "reference", "description": "d", "body": "b"}},
		{"recall", map[string]any{"query": "anything"}},
		{"tasks_list", map[string]any{}},
	} {
		isErr, txt := callErr(t, ctx, cli, tc.tool, tc.args)
		require.True(t, isErr, "%s must not inherit a family member by inference", tc.tool)
		require.Contains(t, txt, "project "+ffApp+" is confidential: start a session bound to it", "%s: %s", tc.tool, txt)
	}
}

// The refusals name the fence they are (fenceReadQuiet, fenceWriteQuietKind):
// a plain member's write leaves its family, a compartment's leaves itself,
// and a project is named by the fence it presents to the caller.
func TestFamilyFence_RefusalsNameTheFence(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	ffFence(t, ctx, db)
	c := ffClients(t, ctx, db, url)
	appMem, _, _ := ffItems(t, ctx, c[ffApp], ffApp, "app content")
	vaultMem, _, _ := ffItems(t, ctx, c[ffVault], ffVault, "vault content")
	write := func(project string) map[string]any {
		return map[string]any{"name": "probe", "kind": "reference", "description": "d", "body": "b\n", "project": project}
	}
	for _, tc := range []struct {
		name, caller, tool string
		args               map[string]any
		want               string
	}{
		{"a plain member writes out of its family", ffApp, "memory_write", write(ffOut),
			"this session is bound to project " + ffApp + ", a member of confidential family " + ffCo +
				": writes outside the family are disabled (a standing flow the owner approved carries only the item kinds it names)"},
		{"a compartment writes into its sibling", ffVault, "memory_write", write(ffApp),
			"this session is bound to confidential project " + ffVault + ", a compartment of family " + ffCo + ": writes outside it are disabled"},
		{"an outsider writes into a sealed compartment", ffOut, "memory_write", write(ffSafe),
			"project " + ffSafe + " is sealed, a compartment of family " + ffCo + ": writes into it require a session bound to it"},
		{"a plain member reads its compartment", ffApp, "memory_read", map[string]any{"id": vaultMem},
			"project " + ffVault + " is a confidential compartment of family " + ffCo + ": reads require a session bound to it"},
		{"an outsider reads a plain member", ffOut, "memory_read", map[string]any{"id": appMem},
			"project " + ffApp + " is a member of confidential family " + ffCo + ": reads require a session bound to it"},
		{"a sealed compartment reads its sibling", ffSafe, "memory_read", map[string]any{"id": appMem},
			"this session is bound to sealed project " + ffSafe + ", a compartment of family " + ffCo + ": reads outside it are disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isErr, txt := callErr(t, ctx, c[tc.caller], tc.tool, tc.args)
			require.True(t, isErr)
			require.Contains(t, txt, tc.want)
			require.False(t, strings.Contains(txt, "app content") || strings.Contains(txt, "vault content"), txt)
		})
	}
}

// session_start follows the level each side presents to the other (FF1
// section 7, D4): a conversation homed in a plain member binds to its plain
// sibling with no request at all (one unit), asks for a grant of its
// confidential compartment and a move into its sealed one, and refuses to go
// back to an open project once it holds the family's content.
func TestFamilyFence_SessionStartFollowsFacing(t *testing.T) {
	r := newGrantRig(t, true)
	ctx := context.Background()
	ffFence(t, ctx, r.db)
	seedAgentAmbient(t, ctx, r.db, "cc/app-agent", ffApp, "/work/app", "6161.1")
	cli := dialAgent(t, ctx, r.url, "6161.1")
	pending := func() []store.AccessApproval {
		rows, err := store.PendingAccessApprovals(ctx, r.db, r.clock())
		require.NoError(t, err)
		return rows
	}

	start := r.ok(cli, "session_start", map[string]any{"project": ffWeb, "name": "cc/app-agent-web"})
	require.Equal(t, ffWeb, start["project"], "a plain sibling binds with no request")
	require.Empty(t, pending())

	text := r.refused(cli, "session_start", map[string]any{"project": ffVault})
	require.Contains(t, text, "nothing was bound: project "+ffVault+" is a confidential compartment of family "+ffCo)
	require.Contains(t, text, "this conversation works in project "+ffApp+", a member of confidential family "+ffCo)
	rows := pending()
	require.Len(t, rows, 1)
	require.Equal(t, store.AccessKindGrant, rows[0].Kind, "a confidential compartment is a grant from a plain member")

	text = r.refused(cli, "session_start", map[string]any{"project": ffSafe})
	require.Contains(t, text, "nothing was bound: project "+ffSafe+" is a sealed compartment of family "+ffCo)
	rows = pending()
	require.Len(t, rows, 2)
	kinds := []string{rows[0].Kind, rows[1].Kind}
	require.ElementsMatch(t, []string{store.AccessKindGrant, store.AccessKindMove}, kinds)
}
