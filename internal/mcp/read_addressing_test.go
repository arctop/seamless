package mcp_test

import (
	"context"
	"strings"
	"testing"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// memory_read accepts id as an alternative address: agents legitimately hold
// memory ULIDs from events, recall results, and gardener proposal payloads,
// and were sending them to memory_read (the gardener's tool-error evidence).
func TestMemoryRead_ByID(t *testing.T) {
	ctx := context.Background()
	url, _ := newServer(t)
	cli := dialClient(t, ctx, url, testKey)

	w := callJSON(t, ctx, cli, "memory_write", map[string]any{
		"name": "id-addressed", "kind": "reference", "description": "d",
		"body": "read me by id", "project": "global",
	})
	id, _ := w["id"].(string)
	require.NotEmpty(t, id)

	r := callJSON(t, ctx, cli, "memory_read", map[string]any{"id": id})
	require.Equal(t, "id-addressed", r["name"])
	require.Contains(t, r["body"], "read me by id")

	// A missing id is a loud, specific error.
	isErr, txt := callErr(t, ctx, cli, "memory_read", map[string]any{"id": "01AAAAAAAAAAAAAAAAAAAAAAAA"})
	require.True(t, isErr)
	require.Contains(t, txt, "no memory with id")

	// name and id together are ambiguous, not a precedence guess.
	isErr, txt = callErr(t, ctx, cli, "memory_read", map[string]any{"id": id, "name": "id-addressed"})
	require.True(t, isErr)
	require.Contains(t, txt, "exactly one of name or id")

	// Neither name nor id names both addresses in the rejection.
	isErr, txt = callErr(t, ctx, cli, "memory_read", map[string]any{})
	require.True(t, isErr)
	require.Contains(t, txt, "name or id is required")
}

// A by-name miss answers the two causes behind the gardener's recurring
// memory_read error: a memory the agent knew but asked for in the wrong project
// gets that project named, and any other miss says that a name out of the
// client's own MEMORY.md is a local file, not a Seamless memory.
func TestMemoryRead_MissNamesTheProjectThatHasIt(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	isolate(t, ctx, db, "client-work", core.IsolationConfidential)
	isolate(t, ctx, db, "vault", core.IsolationSealed)

	only := map[string]string{"site": "alpha", "docs": "beta", "client-work": "gamma", "vault": "delta"}
	clients := map[string]*mcpclient.Client{}
	for p, name := range only {
		w := bindClient(t, ctx, db, url, p)
		clients[p] = w
		callJSON(t, ctx, w, "memory_write", map[string]any{
			"name": name, "kind": "gotcha", "description": "d", "body": "b",
		})
		callJSON(t, ctx, w, "memory_write", map[string]any{
			"name": "everywhere", "kind": "gotcha", "description": "d", "body": "b",
		})
	}

	cli := bindClient(t, ctx, db, url, "raise")

	isErr, txt := callErr(t, ctx, cli, "memory_read", map[string]any{"name": "alpha"})
	require.True(t, isErr)
	require.Contains(t, txt, `no memory named "alpha" in project "raise"`)
	require.Contains(t, txt, "it is in project site: pass project=site")
	require.NotContains(t, txt, "MEMORY.md", "a found scope is the whole answer")
	require.Equal(t, "site", callJSON(t, ctx, cli, "memory_read",
		map[string]any{"name": "alpha", "project": "site"})["project"])

	isErr, txt = callErr(t, ctx, cli, "memory_read", map[string]any{"name": "everywhere"})
	require.True(t, isErr)
	require.Contains(t, txt, "that name is in projects docs, site: pass project=<slug>")

	// A fenced project's names never surface: from outside, its memory reads
	// as a plain miss with the generic advice.
	for _, fenced := range []string{"client-work", "vault"} {
		isErr, txt = callErr(t, ctx, cli, "memory_read", map[string]any{"name": only[fenced]})
		require.True(t, isErr)
		require.NotContains(t, txt, fenced, txt)
		require.Contains(t, txt, "MEMORY.md", txt)
	}

	// A name that is nowhere gets the client-memory hint.
	isErr, txt = callErr(t, ctx, cli, "memory_read", map[string]any{"name": "two-claude-accounts-design-on-3k"})
	require.True(t, isErr)
	require.Contains(t, txt, "check the name")
	require.Contains(t, txt, "a name listed in your client's own MEMORY.md (Claude Code's file-based auto-memory) is a local file, not a Seamless memory")

	// A sealed caller reads nothing outside itself, so it is never pointed out.
	isErr, txt = callErr(t, ctx, clients["vault"], "memory_read", map[string]any{"name": "alpha"})
	require.True(t, isErr)
	require.NotContains(t, txt, "project=site", txt)
	require.NotContains(t, txt, "project=global", txt)
	require.Contains(t, txt, "MEMORY.md", txt)
}

// A by-name miss that is no memory's anywhere the caller may read offers the
// nearest name it may read: the gardener's recurring memory_read error
// 01M8M99KDJ1PAW2BX39636AGMN, four sessions sent a global runbook's misspelled
// pointer to arctop-ops's memory. Hyphens do not count, the caller's own scope
// wins a tie, project= is named only where memory_read needs it, and a fenced
// project's names never surface, however near.
func TestMemoryRead_MissOffersTheNearestName(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	isolate(t, ctx, db, "client-work", core.IsolationConfidential)
	isolate(t, ctx, db, "vault", core.IsolationSealed)

	// bindClient opens one session per project, so each project's client is kept.
	clients := map[string]*mcpclient.Client{}
	client := func(project string) *mcpclient.Client {
		if clients[project] == nil {
			clients[project] = bindClient(t, ctx, db, url, project)
		}
		return clients[project]
	}
	write := func(project, name string) {
		args := map[string]any{"name": name, "kind": "gotcha", "description": "d", "body": "b"}
		bound := project
		if project == "global" {
			args["project"], bound = "global", "seamless"
		}
		callJSON(t, ctx, client(bound), "memory_write", args)
	}
	write("arctop-ops", "headless-chrome-wakes-google-updater")
	// Nearer to the miss than arctop-ops's memory, and fenced.
	write("client-work", "headless-chrome-wakes-owner-googleupdatr")
	write("seamless", "deploy-runbook-v2")
	write("docs", "deploy-runbook-v3")
	write("vault", "vault-key-rotation")
	write("global", "release-checklist")

	cli := client("seamless")
	miss := func(c *mcpclient.Client, args map[string]any) string {
		t.Helper()
		isErr, txt := callErr(t, ctx, c, "memory_read", args)
		require.True(t, isErr, txt)
		return txt
	}

	txt := miss(cli, map[string]any{"name": "headless-chrome-wakes-owner-googleupdater"})
	require.Contains(t, txt, `no memory named "headless-chrome-wakes-owner-googleupdater" in project "seamless" (also searched global)`+
		"; did you mean headless-chrome-wakes-google-updater? read it with "+
		"memory_read name=headless-chrome-wakes-google-updater project=arctop-ops; check the name", txt)
	require.NotContains(t, txt, "client-work", txt)
	require.NotContains(t, txt, "googleupdatr", txt)
	require.Contains(t, txt, "MEMORY.md", "the suggestion may be wrong, so the generic advice stays")
	require.Equal(t, "arctop-ops", callJSON(t, ctx, cli, "memory_read", map[string]any{
		"name": "headless-chrome-wakes-google-updater", "project": "arctop-ops",
	})["project"])

	// A tie goes to the caller's own scope, which needs no project=.
	txt = miss(cli, map[string]any{"name": "deploy-runbook-v1"})
	require.Contains(t, txt, "; did you mean deploy-runbook-v2? read it with memory_read name=deploy-runbook-v2; check the name", txt)
	// The global scope is reached by the bare read's fallback.
	txt = miss(cli, map[string]any{"name": "release-checklst"})
	require.Contains(t, txt, "; did you mean release-checklist? read it with memory_read name=release-checklist; check the name", txt)
	// A read that named its project keeps project= when that is not the caller's.
	txt = miss(cli, map[string]any{"name": "headless-chrome-wakes-google-updatr", "project": "arctop-ops"})
	require.Contains(t, txt, `no memory named "headless-chrome-wakes-google-updatr" in project "arctop-ops"`+
		" (also searched global); did you mean headless-chrome-wakes-google-updater? read it with "+
		"memory_read name=headless-chrome-wakes-google-updater project=arctop-ops;", txt)

	// A name near nothing gets the generic advice alone.
	txt = miss(cli, map[string]any{"name": "two-claude-accounts-design-on-3k"})
	require.NotContains(t, txt, "did you mean", txt)
	require.Contains(t, txt, "check the name", txt)

	// A sealed caller reads nothing outside itself: it is offered its own
	// names only, and never another project's or a global one.
	vault := client("vault")
	txt = miss(vault, map[string]any{"name": "headless-chrome-wakes-owner-googleupdater"})
	require.NotContains(t, txt, "did you mean", txt)
	require.NotContains(t, txt, "arctop-ops", txt)
	txt = miss(vault, map[string]any{"name": "release-checklst"})
	require.NotContains(t, txt, "did you mean", txt)
	txt = miss(vault, map[string]any{"name": "vault-key-rotations"})
	require.Contains(t, txt, "the global scope is not searched; did you mean vault-key-rotation? "+
		"read it with memory_read name=vault-key-rotation; check the name", txt)
}

// A by-slug notes_read miss points the way memory_read's does: a note that is
// in another project the caller may read gets that project named, and a plan's
// slug -- held from a briefing, tried as a note -- gets the plan's narrative.
func TestNotesRead_MissNamesTheProjectOrThePlan(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	isolate(t, ctx, db, "client-work", core.IsolationConfidential)

	for p, title := range map[string]string{"series-b": "Kickoff Plan", "client-work": "Client Notes"} {
		callJSON(t, ctx, bindClient(t, ctx, db, url, p), "notes_create", map[string]any{
			"title": title, "body": "b",
		})
	}
	tools := bindClient(t, ctx, db, url, "tools")
	callJSON(t, ctx, tools, "notes_create", map[string]any{
		"title": "Move The Repo To Its New Home", "body": "the narrative", "tags": []string{"plan:move-home"},
	})
	callJSON(t, ctx, tools, "notes_create", map[string]any{
		"title": "Supporting research", "body": "later", "tags": []string{"plan:move-home"},
	})

	cli := bindClient(t, ctx, db, url, "ops")

	isErr, txt := callErr(t, ctx, cli, "notes_read", map[string]any{"slug": "kickoff-plan"})
	require.True(t, isErr)
	require.Contains(t, txt, `no note named "kickoff-plan" in project "ops"`)
	require.Contains(t, txt, "it is in project series-b: pass project=series-b")

	isErr, txt = callErr(t, ctx, cli, "notes_read", map[string]any{"slug": "move-home"})
	require.True(t, isErr)
	require.Contains(t, txt, "that is a plan's slug, not a note's: read the plan's narrative with "+
		"slug=move-the-repo-to-its-new-home project=tools, and its steps with tasks_list plan=move-home")
	require.Contains(t, callJSON(t, ctx, cli, "notes_read", map[string]any{
		"slug": "move-the-repo-to-its-new-home", "project": "tools",
	})["body"], "the narrative")

	// Inside the plan's own project the plan's slug answers with its narrative,
	// saying so and naming the plan back: no wider a read than the slug asked for.
	r := callJSON(t, ctx, tools, "notes_read", map[string]any{"slug": "move-home"})
	require.Equal(t, "move-the-repo-to-its-new-home", r["slug"])
	require.Contains(t, r["body"], "the narrative")
	require.Equal(t, "move-home", r["plan"])
	require.Equal(t, "move-home is a plan's slug, not a note's: this is the plan's narrative note "+
		"(slug move-the-repo-to-its-new-home); its steps are tasks_list plan=move-home", r["note"])
	// A note that IS named by its slug carries neither.
	r = callJSON(t, ctx, tools, "notes_read", map[string]any{"slug": "move-the-repo-to-its-new-home"})
	require.NotContains(t, r, "plan")
	require.NotContains(t, r, "note")

	// A note holding the plan's slug itself in a project the caller may read is
	// the miss's to name: the slug is never answered with a different note.
	callJSON(t, ctx, cli, "notes_create", map[string]any{
		"title": "Move Home", "body": "a note of that very slug", "project": "series-b",
	})
	isErr, txt = callErr(t, ctx, tools, "notes_read", map[string]any{"slug": "move-home"})
	require.True(t, isErr)
	require.Contains(t, txt, "it is in project series-b: pass project=series-b")

	// A global narrative answers a project-bound caller, whose by-slug lookup
	// falls back to the global scope anyway.
	callJSON(t, ctx, cli, "notes_create", map[string]any{
		"title": "Shared Runbook Plan", "body": "global narrative", "tags": []string{"plan:shared-runbook"}, "project": "global",
	})
	r = callJSON(t, ctx, cli, "notes_read", map[string]any{"slug": "shared-runbook"})
	require.Contains(t, r["body"], "global narrative")
	require.Equal(t, "shared-runbook", r["plan"])

	// A fenced project's notes never surface.
	isErr, txt = callErr(t, ctx, cli, "notes_read", map[string]any{"slug": "client-notes"})
	require.True(t, isErr)
	require.NotContains(t, txt, "client-work", txt)
	require.Contains(t, txt, "check the slug")
}

// A note's id sent as slug= reads that note (the gardener's recurring notes_read
// error 01M82YJC5T5PNJK0CY2W91CYZC): agents hold note ids from task bodies and
// plan tables, and the slug lookup lowercased the id into a slug no note has.
// It answers exactly as id= does, fence and all, and a note whose slug is
// ULID-shaped still answers by that slug.
func TestNotesRead_NoteIDAsSlugReadsByID(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	isolate(t, ctx, db, "vault", core.IsolationSealed)

	tools := bindClient(t, ctx, db, url, "tools")
	id, _ := callJSON(t, ctx, tools, "notes_create", map[string]any{
		"title": "Held By Id", "body": "read me by my id",
	})["id"].(string)
	require.NotEmpty(t, id)

	// As ulid prints it, lowercased, under the name alias, and from another
	// project: an id resolves no scope.
	ops := bindClient(t, ctx, db, url, "ops")
	for _, args := range []map[string]any{
		{"slug": id},
		{"slug": strings.ToLower(id)},
		{"name": id},
		{"slug": id, "project": "ops"},
	} {
		r := callJSON(t, ctx, ops, "notes_read", args)
		require.Equal(t, id, r["id"], args)
		require.Equal(t, "held-by-id", r["slug"], args)
		require.Contains(t, r["body"], "read me by my id", args)
	}

	// A ULID that is no note's id is an id miss, not a slug one.
	missing := "01BX5ZZKBKACTAV9WEVGEMMVRZ"
	isErr, txt := callErr(t, ctx, ops, "notes_read", map[string]any{"slug": missing})
	require.True(t, isErr)
	require.Contains(t, txt, `no note with id "`+missing+`"`)

	// The slug lookup runs first: a note titled with a ULID keeps its slug.
	callJSON(t, ctx, ops, "notes_create", map[string]any{"title": missing, "body": "a ulid-shaped slug"})
	require.Contains(t, callJSON(t, ctx, ops, "notes_read", map[string]any{"slug": missing})["body"],
		"a ulid-shaped slug")

	// The fence holds exactly as for id=: a sealed session reads no other
	// project's note, whichever argument carries the id.
	vault := bindClient(t, ctx, db, url, "vault")
	byIDErr, byIDTxt := callErr(t, ctx, vault, "notes_read", map[string]any{"id": id})
	require.True(t, byIDErr, byIDTxt)
	bySlugErr, bySlugTxt := callErr(t, ctx, vault, "notes_read", map[string]any{"slug": id})
	require.Equal(t, byIDErr, bySlugErr)
	require.Equal(t, byIDTxt, bySlugTxt)
}

// A memory's name sent to notes_read is pointed at memory_read (the gardener's
// recurring notes_read error 01M82YJC5T5PNJK0CY2W91CYZC: a plan note named a
// decision memory bare, and agents read it as a note's slug). The pointer
// carries project= only where memory_read needs it, and never names a project
// or a global memory the caller may not read.
func TestNotesRead_MissPointsAMemoryNameAtMemoryRead(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	isolate(t, ctx, db, "client-work", core.IsolationConfidential)
	isolate(t, ctx, db, "vault", core.IsolationSealed)

	ops := bindClient(t, ctx, db, url, "ops")
	write := func(cli *mcpclient.Client, name, project string) {
		args := map[string]any{"name": name, "kind": "decision", "description": "d", "body": "b"}
		if project != "" {
			args["project"] = project
		}
		callJSON(t, ctx, cli, "memory_write", args)
	}
	write(ops, "approval-design", "")
	write(ops, "global-rule", "global")
	for _, p := range []string{"site", "docs"} {
		cli := bindClient(t, ctx, db, url, p)
		write(cli, "shared-rule", "")
		if p == "site" {
			write(cli, "site-rule", "")
		}
	}
	write(bindClient(t, ctx, db, url, "client-work"), "client-rule", "")

	for slug, want := range map[string]string{
		"approval-design": "memory_read name=approval-design",
		"global-rule":     "memory_read name=global-rule",
		"site-rule":       "memory_read name=site-rule project=site",
		"shared-rule":     "memory_read name=shared-rule project=<slug> (it is in projects docs, site)",
	} {
		isErr, txt := callErr(t, ctx, ops, "notes_read", map[string]any{"slug": slug})
		require.True(t, isErr, slug)
		require.Contains(t, txt, `no note named "`+slug+`" in project "ops"`)
		require.True(t, strings.HasSuffix(txt, "; that is a memory's name, not a note's: read it with "+want), txt)
	}
	require.Equal(t, "site", callJSON(t, ctx, ops, "memory_read",
		map[string]any{"name": "site-rule", "project": "site"})["project"])

	// A read that named the memory's project keeps project= in the pointer: a
	// bare memory_read would search the caller's own scope instead.
	isErr, txt := callErr(t, ctx, ops, "notes_read", map[string]any{"slug": "site-rule", "project": "site"})
	require.True(t, isErr)
	require.True(t, strings.HasSuffix(txt, "; that is a memory's name, not a note's: read it with "+
		"memory_read name=site-rule project=site"), txt)

	// A fenced project's memory names never surface.
	isErr, txt = callErr(t, ctx, ops, "notes_read", map[string]any{"slug": "client-rule"})
	require.True(t, isErr)
	require.NotContains(t, txt, "client-work", txt)
	require.NotContains(t, txt, "memory_read", txt)
	require.Contains(t, txt, "check the slug")

	// A sealed session reaches neither the global scope nor another project,
	// so it is pointed at neither.
	vault := bindClient(t, ctx, db, url, "vault")
	for _, slug := range []string{"global-rule", "site-rule"} {
		isErr, txt = callErr(t, ctx, vault, "notes_read", map[string]any{"slug": slug})
		require.True(t, isErr)
		require.NotContains(t, txt, "memory_read", txt)
		require.Contains(t, txt, "the global scope is not searched", txt)
	}
}

// query= on memory_read is an agent trying to search; the rejection points at
// recall instead of leaving it to guess which parameter to respell.
func TestMemoryRead_QueryRedirectsToRecall(t *testing.T) {
	ctx := context.Background()
	url, _ := newServer(t)
	cli := dialClient(t, ctx, url, testKey)

	isErr, txt := callErr(t, ctx, cli, "memory_read", map[string]any{"query": "anything"})
	require.True(t, isErr)
	require.Contains(t, txt, `unknown parameter "query"`)
	require.Contains(t, txt, "use the recall tool")
}

// notes_read accepts slug (with a name alias): briefings, plan compositions,
// and notes_create responses all name notes by slug, so slug is the vocabulary
// agents actually hold -- id-only was the asymmetry behind the recurring
// unknown-parameter errors.
func TestNotesRead_BySlug(t *testing.T) {
	ctx := context.Background()
	url, _ := newServer(t)
	cli := dialClient(t, ctx, url, testKey)

	nc := callJSON(t, ctx, cli, "notes_create", map[string]any{
		"title": "Slug Addressed Note", "body": "note body here", "project": "global",
	})
	slug, _ := nc["slug"].(string)
	require.NotEmpty(t, slug)

	r := callJSON(t, ctx, cli, "notes_read", map[string]any{"slug": slug, "project": "global"})
	require.Contains(t, r["body"], "note body here")

	// The name alias lands on the slug parameter.
	r = callJSON(t, ctx, cli, "notes_read", map[string]any{"name": slug, "project": "global"})
	require.Contains(t, r["body"], "note body here")

	// A miss names the scope searched and the other address forms.
	isErr, txt := callErr(t, ctx, cli, "notes_read", map[string]any{"slug": "no-such-note", "project": "global"})
	require.True(t, isErr)
	require.Contains(t, txt, "no note named")
	require.Contains(t, txt, "recall")

	// id and slug together are ambiguous, not a precedence guess.
	id, _ := nc["id"].(string)
	require.NotEmpty(t, id)
	isErr, txt = callErr(t, ctx, cli, "notes_read", map[string]any{"id": id, "slug": slug})
	require.True(t, isErr)
	require.Contains(t, txt, "exactly one of id or slug")

	// Neither id nor slug names both addresses in the rejection.
	isErr, txt = callErr(t, ctx, cli, "notes_read", map[string]any{})
	require.True(t, isErr)
	require.Contains(t, txt, "id or slug is required")
}

// tasks_list declares no query. A query holding one task id is the direct
// lookup it names (the gardener's recurring tool error
// 01M7X4PRQSC29J9C58S6Q476HX); any other query is text, which tasks_list cannot
// search, so it is refused with recall's tasks scope named.
func TestTasksList_QueryIDLoadsTheTaskAndTextRedirects(t *testing.T) {
	ctx := context.Background()
	url, _ := newServer(t)
	cli := dialClient(t, ctx, url, testKey)
	callJSON(t, ctx, cli, "session_start", map[string]any{"cwd": "/work/demo"})
	task := callJSON(t, ctx, cli, "tasks_add", map[string]any{"title": "load me by id"})
	id, _ := task["id"].(string)
	require.NotEmpty(t, id)

	got := callJSON(t, ctx, cli, "tasks_list", map[string]any{"query": id})
	tasks, _ := got["tasks"].([]any)
	require.Len(t, tasks, 1)
	require.Equal(t, id, tasks[0].(map[string]any)["id"])

	isErr, txt := callErr(t, ctx, cli, "tasks_list", map[string]any{"query": "load me", "plan": "p"})
	require.True(t, isErr)
	require.Contains(t, txt, `unknown parameter "query"`)
	require.Contains(t, txt, "recall query=<text>; add scope=<memories|notes|tasks|trials|sessions>")
}
