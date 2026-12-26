package mcp_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/llm"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// gpChat stands in for the chat model behind gardener_request and
// gardener_split. Its answer names memories as "@name"; like the model it
// reads the numbered candidate list out of the prompt and answers with each
// memory's [N].
type gpChat struct{ answer string }

var gpCandidate = regexp.MustCompile(`(?m)^\[(\d+)\] (\S+) \(`)

func (c gpChat) Model() string { return "example-chat" }

func (c gpChat) Complete(_ context.Context, _, user string) (string, error) {
	out := c.answer
	for _, m := range gpCandidate.FindAllStringSubmatch(user, -1) {
		out = strings.ReplaceAll(out, `"@`+m[2]+`"`, m[1])
	}
	if strings.Contains(out, `"@`) {
		return "", fmt.Errorf("the prompt lists no candidate for a memory the answer names: %s", out)
	}
	return out, nil
}

var _ llm.Chat = gpChat{}

// gpServer is the shared MCP fixture; with an answer, its gardener has a chat
// client that gives it, and without one it has none.
func gpServer(t *testing.T, answer string) (string, *sql.DB) {
	t.Helper()
	return newServerCfg(t, func(c *mcpserver.Config) {
		if answer != "" {
			c.Gardener = gardener.New(c.DB, c.Files, nil, gpChat{answer: answer}, c.Events, gardener.Config{}, nil)
		}
	})
}

// gpMem is one memory a scenario seeds: its name and its project ("" is the
// global scope).
type gpMem struct {
	name, project string
	kind          string
}

// gpSeed writes mems through memory_write and returns each one's id by name.
func gpSeed(t *testing.T, ctx context.Context, cli *mcpclient.Client, mems ...gpMem) map[string]string {
	t.Helper()
	ids := map[string]string{}
	for _, m := range mems {
		project := m.project
		if project == "" {
			project = "global"
		}
		kind := m.kind
		if kind == "" {
			kind = "gotcha"
		}
		out := callJSON(t, ctx, cli, "memory_write", map[string]any{
			"name": m.name, "kind": kind, "description": m.name + " description", "body": "body of " + m.name + "\n", "project": project,
		})
		ids[m.name], _ = out["id"].(string)
		require.NotEmpty(t, ids[m.name])
	}
	return ids
}

// gpQueue is every pending proposal as kind and payload, with each memory id
// written as its name, so the queues of two stores compare. strip names the
// payload fields the comparison leaves out.
func gpQueue(t *testing.T, ctx context.Context, db *sql.DB, ids map[string]string, strip ...string) map[string]string {
	t.Helper()
	ps, err := store.PendingProposals(ctx, db, "")
	require.NoError(t, err)
	out := map[string]string{}
	for _, p := range ps {
		for _, k := range strip {
			delete(p.Payload, k)
		}
		raw, err := json.Marshal(map[string]any{"kind": p.Kind, "payload": p.Payload})
		require.NoError(t, err)
		text := string(raw)
		for name, id := range ids {
			text = strings.ReplaceAll(text, id, "<"+name+">")
		}
		key, _ := p.Payload["key"].(string)
		for name, id := range ids {
			key = strings.ReplaceAll(key, id, "<"+name+">")
		}
		out[p.Kind+" "+key] = text
	}
	return out
}

// The scenarios of the two old tools' own tests (internal/gardener's
// request_test.go and split_test.go): the memories, the model's answer, the
// old tool call, and the same change as gardener_propose operations.
func gpScenarios() []struct {
	name     string
	mems     []gpMem
	projects []string
	answer   string
	oldTool  string
	oldArgs  map[string]any
	// propose builds the gardener_propose arguments from the seeded ids.
	propose func(ids map[string]string) map[string]any
} {
	type scenario = struct {
		name     string
		mems     []gpMem
		projects []string
		answer   string
		oldTool  string
		oldArgs  map[string]any
		propose  func(ids map[string]string) map[string]any
	}
	three := []gpMem{{name: "keep-me"}, {name: "drop-me"}, {name: "stale-thing", kind: "reference"}}
	return []scenario{
		{
			name:     "TestRequest_ReprojectMovesToExistingProject",
			mems:     []gpMem{{name: "ios-dfu", project: "example-app", kind: "runbook"}},
			projects: []string{"example-ios"},
			answer:   `{"ops":[{"op":"reproject","target":"@ios-dfu","to":"example-ios","reason":"iOS-specific"}]}`,
			oldTool:  "gardener_request",
			oldArgs:  map[string]any{"request": "the ios-dfu memory belongs in example-ios", "project": "all"},
			propose: func(ids map[string]string) map[string]any {
				return map[string]any{"request": "the ios-dfu memory belongs in example-ios", "ops": []any{
					map[string]any{"op": "reproject", "target": ids["ios-dfu"], "to": "example-ios", "reason": "iOS-specific"},
				}}
			},
		},
		{
			name:    "TestRequest_RekindReclassifiesKind",
			mems:    []gpMem{{name: "wordmark-rule", project: "example-site", kind: "constraint"}},
			answer:  `{"ops":[{"op":"rekind","target":"@wordmark-rule","kind":"convention","reason":"project-local branding fact"}]}`,
			oldTool: "gardener_request",
			oldArgs: map[string]any{"request": "the wordmark memory is a convention, not a constraint", "project": "all"},
			propose: func(map[string]string) map[string]any {
				// By name, looked up in the project the call names.
				return map[string]any{"request": "the wordmark memory is a convention, not a constraint", "project": "example-site",
					"ops": []any{map[string]any{"op": "rekind", "target": "wordmark-rule", "kind": "convention", "reason": "project-local branding fact"}}}
			},
		},
		{
			name:    "TestRequest_CreatesMergeAndArchive",
			mems:    three,
			answer:  `{"ops":[{"op":"merge","keep":"@keep-me","drop":"@drop-me"},{"op":"archive","target":"@stale-thing","reason":"obsolete"}]}`,
			oldTool: "gardener_request",
			oldArgs: map[string]any{"request": "keep-me and drop-me are duplicates; retire stale-thing", "project": "all"},
			propose: func(ids map[string]string) map[string]any {
				// Global memories by name: the session's project misses, the
				// global scope answers.
				return map[string]any{"request": "keep-me and drop-me are duplicates; retire stale-thing", "ops": []any{
					map[string]any{"op": "merge", "keep": "keep-me", "drop": ids["drop-me"]},
					map[string]any{"op": "archive", "target": "stale-thing", "reason": "obsolete"},
				}}
			},
		},
		{
			name: "TestRequest_CreatesConsolidate",
			mems: three,
			answer: `{"ops":[{"op":"consolidate","name":"unified","kind":"runbook","description":"one flow","body":"# Unified\ncombined",` +
				`"sources":["@keep-me","@drop-me","@stale-thing"]}]}`,
			oldTool: "gardener_request",
			oldArgs: map[string]any{"request": "the three memories are really one -- consolidate them", "project": "all"},
			propose: func(ids map[string]string) map[string]any {
				return map[string]any{"request": "the three memories are really one -- consolidate them", "ops": []any{
					map[string]any{"op": "consolidate", "name": "unified", "kind": "runbook", "description": "one flow",
						"body": "# Unified\ncombined", "sources": []any{ids["keep-me"], "drop-me", ids["stale-thing"]}},
				}}
			},
		},
		{
			name: "TestSplit_CreatesSetupAndReprojects",
			mems: []gpMem{{name: "ios-thing", project: "example-app"}, {name: "android-thing", project: "example-app"},
				{name: "shared-thing", project: "example-app", kind: "reference"}},
			answer: `{"children":[{"slug":"example-ios","label":"Example iOS"},{"slug":"example-android","label":"Example Android"}],` +
				`"shared":{"slug":"example-mobile-apps","label":"Example Mobile"},` +
				`"assignments":[{"memory":"@ios-thing","to":"example-ios","rationale":"iOS"},` +
				`{"memory":"@android-thing","to":"example-android","rationale":"Android"},` +
				`{"memory":"@shared-thing","to":"example-mobile-apps","rationale":"shared"}]}`,
			oldTool: "gardener_split",
			oldArgs: map[string]any{"source": "example-app", "instruction": "split into ios and android, keep cross-platform shared"},
			propose: func(ids map[string]string) map[string]any {
				// Assignments by name are memories of the source, whatever
				// project the session is in.
				return map[string]any{"request": "split into ios and android, keep cross-platform shared", "ops": []any{map[string]any{
					"op": "split", "source": "example-app",
					"children": []any{map[string]any{"slug": "example-ios", "label": "Example iOS"},
						map[string]any{"slug": "example-android", "label": "Example Android"}},
					"shared": map[string]any{"slug": "example-mobile-apps", "label": "Example Mobile"},
					"assignments": []any{
						map[string]any{"memory": "ios-thing", "to": "example-ios", "reason": "iOS"},
						map[string]any{"memory": ids["android-thing"], "to": "example-android", "reason": "Android"},
						map[string]any{"memory": "shared-thing", "to": "example-mobile-apps", "reason": "shared"},
					},
				}}}
			},
		},
	}
}

// An agent files, through gardener_propose and with no chat provider, the
// proposals gardener_request and gardener_split file from a model's answer:
// the same kinds, keys and payloads. What its proposals add is who filed
// them: the calling session, by name.
func TestGardenerPropose_FilesWhatTheOldToolsFile(t *testing.T) {
	ctx := context.Background()
	for _, tc := range gpScenarios() {
		t.Run(tc.name, func(t *testing.T) {
			start := func(url string) (*mcpclient.Client, map[string]string, string) {
				cli := dialClient(t, ctx, url, testKey)
				sess := callJSON(t, ctx, cli, "session_start", map[string]any{"cwd": "/work/demo"})
				for _, slug := range tc.projects {
					callJSON(t, ctx, cli, "project_create", map[string]any{"name": slug, "slug": slug})
				}
				return cli, gpSeed(t, ctx, cli, tc.mems...), sess["name"].(string)
			}

			oldURL, oldDB := gpServer(t, tc.answer)
			oldCli, oldIDs, _ := start(oldURL)
			old := callJSON(t, ctx, oldCli, tc.oldTool, tc.oldArgs)
			require.Empty(t, old["skipped"], "the model's answer was taken whole")
			// A consolidated body's model is the chat client's there, and the
			// calling session's here (this fixture's session records none).
			want := gpQueue(t, ctx, oldDB, oldIDs, "model")
			require.NotEmpty(t, want)

			url, db := gpServer(t, "")
			cli, ids, session := start(url)
			isErr, text := callErr(t, ctx, cli, tc.oldTool, tc.oldArgs)
			require.True(t, isErr, "this server has no chat provider: the old tool cannot answer")
			require.Contains(t, text, "gardener_propose", "the refusal names the tool that files it")

			res := callJSON(t, ctx, cli, "gardener_propose", tc.propose(ids))
			require.Empty(t, res["skipped"])
			require.Equal(t, old["total"], res["total"])
			require.Equal(t, old["byKind"], res["byKind"])

			for _, p := range mustPendingProposals(t, ctx, db) {
				require.Equal(t, session, p.Payload[gardener.PayloadProposedBy], "%s names the session that filed it", p.Kind)
				require.NotContains(t, p.Payload, gardener.PayloadOutsideText)
			}
			require.Equal(t, want, gpQueue(t, ctx, db, ids, "model", gardener.PayloadProposedBy))

			// The session that filed them reads them back, and each names it.
			listed := callJSON(t, ctx, cli, "gardener_proposals", nil)
			require.Equal(t, res["total"], listed["count"], "every proposal resolves to a project the caller reads")
		})
	}
}

// gpFixture is a server with no chat provider, a session in project demo, and
// a few memories: two in demo, two global.
type gpFixture struct {
	ctx     context.Context
	url     string
	db      *sql.DB
	cli     *mcpclient.Client
	session string
	ids     map[string]string
}

func newGPFixture(t *testing.T) gpFixture {
	t.Helper()
	ctx := context.Background()
	url, db := newServer(t)
	cli := dialClient(t, ctx, url, testKey)
	sess := callJSON(t, ctx, cli, "session_start", map[string]any{"cwd": "/work/demo"})
	ids := gpSeed(t, ctx, cli,
		gpMem{name: "deploy-runbook", project: "demo", kind: "runbook"}, gpMem{name: "deploy-steps-old", project: "demo"},
		gpMem{name: "port-8080-note"}, gpMem{name: "house-style", kind: "constraint"},
	)
	return gpFixture{ctx: ctx, url: url, db: db, cli: cli, session: sess["name"].(string), ids: ids}
}

// The description's own example, filed as written: a merge and an archive by
// name. Filing changes no memory; the proposals apply through gardener_apply;
// the session that filed them is on each proposal and its event.
func TestGardenerPropose_TheDescriptionsExample(t *testing.T) {
	f := newGPFixture(t)
	ctx := f.ctx
	res := callJSON(t, ctx, f.cli, "gardener_propose", map[string]any{
		"request": "tidy the deploy memories",
		"ops": []any{
			map[string]any{"op": "merge", "keep": "deploy-runbook", "drop": "deploy-steps-old", "reason": "the runbook has every step"},
			map[string]any{"op": "archive", "target": "port-8080-note", "reason": "the service moved to 8081"},
		},
	})
	require.EqualValues(t, 2, res["total"])
	require.Equal(t, "filed 2 pending proposal(s): 1 merge, 1 archive", res["summary"])
	created, _ := res["created"].([]any)
	require.Len(t, created, 2)
	ops, _ := res["ops"].([]any)
	require.Len(t, ops, 2)
	require.Equal(t, []any{created[0]}, ops[0].(map[string]any)["created"])

	for name := range f.ids {
		project := "demo"
		if name == "port-8080-note" || name == "house-style" {
			project = "global"
		}
		read := callJSON(t, ctx, f.cli, "memory_read", map[string]any{"name": name, "project": project})
		require.NotContains(t, read, "warning", "%s is still active: filing changed nothing", name)
	}

	for _, id := range created {
		p, ok, err := store.ProposalByID(ctx, f.db, id.(string))
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, store.ProposalPending, p.Status)
		require.Equal(t, f.session, p.Payload[gardener.PayloadProposedBy])
		require.Equal(t, "request", p.Payload["source"])
		require.Equal(t, "tidy the deploy memories", p.Payload["request_text"])
		var by string
		require.NoError(t, f.db.QueryRowContext(ctx, `SELECT json_extract(payload, '$.by') FROM events
			WHERE kind = 'gardener.action' AND item_id = ? AND json_extract(payload, '$.action') = 'propose'`, id).Scan(&by))
		require.Equal(t, f.session, by)
	}
	merge, _, err := store.ProposalByID(ctx, f.db, created[0].(string))
	require.NoError(t, err)
	require.Equal(t, "the runbook has every step", merge.Payload["rationale"])

	for _, id := range created {
		applied := callJSON(t, ctx, f.cli, "gardener_apply", map[string]any{"id": id})
		require.Equal(t, "applied", applied["status"])
	}
	dropped := callJSON(t, ctx, f.cli, "memory_read", map[string]any{"name": "deploy-steps-old"})
	require.Contains(t, dropped["warning"], "deploy-runbook")
	_, found, err := store.MemoryByName(ctx, f.db, "", "port-8080-note")
	require.NoError(t, err)
	require.False(t, found, "the archived memory left the active index")
}

// The owner's switch stops agents resolving proposals, never filing them:
// gardener_propose only proposes, so it stays open, as the request tools do.
func TestGardenerPropose_StaysOpenWhileAgentsMayNotApply(t *testing.T) {
	f := newGPFixture(t)
	ctx := f.ctx
	require.NoError(t, store.SetGardenerOverride(ctx, f.db, config.GardenerOverride{
		AgentsMayApply: new(false), AutoApply: &config.GardenerAutoApplyKinds,
	}))
	res := callJSON(t, ctx, f.cli, "gardener_propose", map[string]any{
		"ops": []any{map[string]any{"op": "archive", "target": f.ids["port-8080-note"]}},
	})
	require.EqualValues(t, 1, res["total"])
	id := res["created"].([]any)[0].(string)
	p, _, err := store.ProposalByID(ctx, f.db, id)
	require.NoError(t, err)
	require.Equal(t, store.ProposalPending, p.Status, "filed, and applied by nothing")
	isErr, text := callErr(t, ctx, f.cli, "gardener_apply", map[string]any{"id": id})
	require.True(t, isErr)
	require.Contains(t, text, "the owner has switched agents' applying off")
}

// A call repeated word for word files nothing twice, and says of each
// operation that its proposal already waits.
func TestGardenerPropose_ARepeatedCallIsSkipped(t *testing.T) {
	f := newGPFixture(t)
	args := map[string]any{"ops": []any{map[string]any{"op": "rekind", "target": "house-style", "kind": "convention"}}}
	first := callJSON(t, f.ctx, f.cli, "gardener_propose", args)
	again := callJSON(t, f.ctx, f.cli, "gardener_propose", args)
	require.EqualValues(t, 0, again["total"])
	require.EqualValues(t, 1, first["total"])
	require.Equal(t, []any{"ops[0]: the rekind of house-style to convention is already proposed and waits for review"}, again["skipped"])
	require.Len(t, mustPendingProposals(t, f.ctx, f.db), 1)
}

// A call no session names (the owner's own `seam call` from a terminal) still
// files, by id or by a global name, and is recorded as an agent's: the same
// word an unnamed gardener_apply is recorded under.
func TestGardenerPropose_ACallNoSessionNames(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	cli := dialClient(t, ctx, url, testKey)
	ids := gpSeed(t, ctx, cli, gpMem{name: "old-port-note"}, gpMem{name: "ops-thing", project: "example-ops"})
	res := callJSON(t, ctx, cli, "gardener_propose", map[string]any{"ops": []any{
		map[string]any{"op": "archive", "target": "old-port-note"},
		map[string]any{"op": "rekind", "target": ids["ops-thing"], "kind": "reference"},
	}})
	require.EqualValues(t, 2, res["total"])
	for _, p := range mustPendingProposals(t, ctx, db) {
		require.Equal(t, gardener.ByAgent, p.Payload[gardener.PayloadProposedBy], p.Kind)
	}
	// A project memory's name needs its project when no session supplies one.
	isErr, text := callErr(t, ctx, cli, "gardener_propose", map[string]any{"ops": []any{
		map[string]any{"op": "archive", "target": "ops-thing"}}})
	require.True(t, isErr)
	require.Contains(t, text, `ops[0] (archive): target: no active memory named "ops-thing" in the global scope; name it by its id, or pass project=<slug>`)
	res = callJSON(t, ctx, cli, "gardener_propose", map[string]any{"project": "example-ops", "ops": []any{
		map[string]any{"op": "archive", "target": "ops-thing"}}})
	require.EqualValues(t, 1, res["total"])
}

// One refused operation refuses the call: the answer names the operation and
// the reason, and the valid operation beside it files nothing.
func TestGardenerPropose_RefusalsNameTheOperationAndFileNothing(t *testing.T) {
	f := newGPFixture(t)
	ctx := f.ctx
	valid := map[string]any{"op": "archive", "target": f.ids["port-8080-note"]}
	split := func(change func(map[string]any)) map[string]any {
		op := map[string]any{
			"op": "split", "source": "demo",
			"children": []any{map[string]any{"slug": "demo-api"}, map[string]any{"slug": "demo-web"}},
			"assignments": []any{
				map[string]any{"memory": "deploy-runbook", "to": "demo-api"},
				map[string]any{"memory": "deploy-steps-old", "to": "demo-web"},
			},
		}
		change(op)
		return op
	}
	nowhere := "01JTESTMEM0000000000000099"
	for _, tc := range []struct {
		name string
		op   map[string]any
		want string
	}{
		{"an unknown op", map[string]any{"op": "delete", "target": "house-style"},
			`ops[1] (delete): unknown op "delete": valid values are merge, archive, reproject, rekind, consolidate, split`},
		{"no op", map[string]any{"target": "house-style"}, "ops[1]: op is required: one of merge, archive,"},
		{"a field the op does not take", map[string]any{"op": "archive", "target": "house-style", "to": "demo"},
			`ops[1] (archive): unknown field "to": archive takes target, reason`},
		{"a misspelled field", map[string]any{"op": "merge", "keep": "deploy-runbook", "dorp": "deploy-steps-old"},
			`ops[1] (merge): unknown field "dorp": merge takes keep, drop, reason`},
		{"a field of the wrong type", map[string]any{"op": "archive", "target": 7}, "ops[1] (archive): target: expected a string, got number"},
		{"sources that are no list", map[string]any{"op": "consolidate", "sources": "house-style"},
			"ops[1] (consolidate): sources: expected an array of strings, got string"},

		{"a name that is no memory", map[string]any{"op": "archive", "target": "no-such-memory"},
			`ops[1] (archive): target: no active memory named "no-such-memory" in project demo or the global scope; name it by its id, ` +
				`or pass project=<slug> to look names up in another project`},
		{"an id that is no memory", map[string]any{"op": "archive", "target": nowhere}, `ops[1] (archive): target: no memory with id "` + nowhere + `"`},
		{"a memory left out", map[string]any{"op": "merge", "keep": "deploy-runbook"}, "ops[1] (merge): drop is required: the memory's id"},
		{"one memory twice", map[string]any{"op": "merge", "keep": "deploy-runbook", "drop": f.ids["deploy-runbook"]},
			"ops[1] (merge): keep and drop are the same memory (demo/deploy-runbook)"},
		{"the memory the other operation retires", map[string]any{"op": "rekind", "target": "port-8080-note", "kind": "reference"},
			"ops[1] (rekind): port-8080-note is retired by ops[0], so no other operation of this call may name it"},

		{"a move to a project that does not exist", map[string]any{"op": "reproject", "target": "deploy-runbook", "to": "demo-nowhere"},
			`ops[1] (reproject): to: "demo-nowhere" is not an existing project -- create it first with project_create, or file a split`},
		{"a move to an unsafe slug", map[string]any{"op": "reproject", "target": "deploy-runbook", "to": "../notes/_global"},
			`ops[1] (reproject): to: invalid project "../notes/_global"`},
		{"a move with no destination", map[string]any{"op": "reproject", "target": "deploy-runbook"}, "ops[1] (reproject): to is required: a project slug"},
		{"a kind that is none", map[string]any{"op": "rekind", "target": "house-style", "kind": "rule"}, `ops[1] (rekind): unknown kind "rule": valid values are constraint,`},

		{"a consolidate of one memory", map[string]any{"op": "consolidate", "name": "deploys", "kind": "runbook", "description": "d", "body": "b",
			"sources": []any{"deploy-runbook"}}, "ops[1] (consolidate): sources needs two or more memories to consolidate (got 1)"},
		{"a consolidate onto a name in use", map[string]any{"op": "consolidate", "name": "deploy-runbook", "kind": "runbook", "description": "d",
			"body": "b", "sources": []any{"deploy-runbook", "deploy-steps-old"}},
			`ops[1] (consolidate): name "deploy-runbook" is already an active memory in demo`},

		{"a split into one project", split(func(op map[string]any) { op["children"] = []any{map[string]any{"slug": "demo-api"}} }),
			"ops[1] (split): children needs two or more projects to split demo into (got 1)"},
		{"a split that names a project twice", split(func(op map[string]any) {
			op["children"] = []any{map[string]any{"slug": "demo-api"}, map[string]any{"slug": "demo-api"}}
		}), "ops[1] (split): children[1].slug: demo-api is also children[0]"},
		{"a split that moves another project's memory", split(func(op map[string]any) {
			op["assignments"] = []any{map[string]any{"memory": f.ids["house-style"], "to": "demo-api"}}
		}), "ops[1] (split): assignments[0].memory: house-style is not in demo, the project being split"},
		{"a split that names a memory the source lacks", split(func(op map[string]any) {
			op["assignments"] = []any{map[string]any{"memory": "house-style", "to": "demo-api"}}
		}), `ops[1] (split): assignments[0].memory: no active memory named "house-style" in project demo; name it by its id`},
		{"a split that moves a memory outside itself", split(func(op map[string]any) {
			op["assignments"] = []any{map[string]any{"memory": "deploy-runbook", "to": "demo-cli"}}
		}), "ops[1] (split): assignments[0].to: demo-cli is not one of this split's projects (demo-api, demo-web)"},
		{"a split of the global scope", split(func(op map[string]any) { op["source"] = "global" }),
			"ops[1] (split): source: the global scope is not a project, so it cannot be split"},
		{"a split child with an unknown field", split(func(op map[string]any) {
			op["children"] = []any{map[string]any{"slug": "demo-api", "name": "API"}, map[string]any{"slug": "demo-web"}}
		}), `ops[1] (split): unknown field "name": children[0] takes slug, label`},
		{"a split with a reason", split(func(op map[string]any) { op["reason"] = "tidier" }),
			`ops[1] (split): unknown field "reason": split takes source, children, shared, assignments`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isErr, text := callErr(t, ctx, f.cli, "gardener_propose", map[string]any{"ops": []any{valid, tc.op}})
			require.True(t, isErr, text)
			require.True(t, strings.HasPrefix(text, "gardener_propose: nothing was filed: 1 of 2 operation(s) refused -- "), text)
			require.Contains(t, text, tc.want)
			require.Empty(t, mustPendingProposals(t, ctx, f.db), "the valid archive beside it was not filed")
		})
	}

	// Refused before any operation is read: no operations, and a project the
	// call names that is none, or unsafe.
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"ops": []any{}}, "ops"},
		{map[string]any{}, "ops"},
		{map[string]any{"ops": []any{valid}, "project": "typoed"}, `gardener_propose: unknown project "typoed"`},
		{map[string]any{"ops": []any{valid}, "project": "../notes/_global"}, "invalid project"},
		{map[string]any{"ops": []any{valid}, "request": strings.Repeat("x", gardener.MaxOpTextRunes+1)}, "request is 501 characters"},
		{map[string]any{"ops": []any{valid}, "reason": "misplaced"}, "reason"},
	} {
		isErr, text := callErr(t, ctx, f.cli, "gardener_propose", tc.args)
		require.True(t, isErr, "%v: %s", tc.args, text)
		require.Contains(t, text, tc.want)
		require.Empty(t, mustPendingProposals(t, ctx, f.db))
	}

	// Every refused operation is named in the one answer.
	isErr, text := callErr(t, ctx, f.cli, "gardener_propose", map[string]any{"ops": []any{
		map[string]any{"op": "archive", "target": "no-such-memory"}, valid, map[string]any{"op": "rekind", "target": "house-style", "kind": "rule"},
	}})
	require.True(t, isErr)
	require.Contains(t, text, "nothing was filed: 2 of 3 operation(s) refused -- ops[0] (archive): target: no active memory named")
	require.Contains(t, text, `; ops[2] (rekind): unknown kind "rule"`)
}

// A memory that was superseded or archived is refused by name and by id, and
// an ops argument sent as a JSON string is read as the array it spells.
func TestGardenerPropose_InactiveMemoriesAndStringifiedOps(t *testing.T) {
	f := newGPFixture(t)
	ctx := f.ctx
	raw, err := json.Marshal([]any{map[string]any{"op": "archive", "target": "port-8080-note", "reason": "moved"}})
	require.NoError(t, err)
	res := callJSON(t, ctx, f.cli, "gardener_propose", map[string]any{"ops": string(raw)})
	require.EqualValues(t, 1, res["total"])
	callJSON(t, ctx, f.cli, "gardener_apply", map[string]any{"id": res["created"].([]any)[0]})

	for _, ref := range []string{"port-8080-note", f.ids["port-8080-note"]} {
		isErr, text := callErr(t, ctx, f.cli, "gardener_propose", map[string]any{"ops": []any{
			map[string]any{"op": "merge", "keep": "house-style", "drop": ref},
		}})
		require.True(t, isErr)
		require.Contains(t, text, `ops[0] (merge): drop: memory "`+ref+`" is no longer active (superseded or archived)`)
	}
}

// The fence: an operation names only memories the caller may read and write
// where they sit, and writes only into projects it may write into. A refusal
// says the rule and the project, never anything of the memory.
func TestGardenerPropose_Fences(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	isolate(t, ctx, db, "example-vault", core.IsolationSealed)
	isolate(t, ctx, db, "example-legal", core.IsolationConfidential)
	_, err := store.EnsureProject(ctx, db, "example-ops", "example-ops")
	require.NoError(t, err)

	vault := bindClient(t, ctx, db, url, "example-vault")
	legal := bindClient(t, ctx, db, url, "example-legal")
	outside := bindClient(t, ctx, db, url, "demo")
	vaultIDs := gpSeed(t, ctx, vault, gpMem{name: "vault-secret-thing", project: "example-vault"}, gpMem{name: "vault-other", project: "example-vault"})
	legalIDs := gpSeed(t, ctx, legal, gpMem{name: "legal-secret-thing", project: "example-legal"}, gpMem{name: "legal-other", project: "example-legal"})
	openIDs := gpSeed(t, ctx, outside, gpMem{name: "open-thing", project: "demo"}, gpMem{name: "open-other", project: "demo"},
		gpMem{name: "global-thing"}, gpMem{name: "global-other"})
	archive := func(ref string) map[string]any {
		return map[string]any{"ops": []any{map[string]any{"op": "archive", "target": ref}}}
	}

	// From outside, a fenced project's memory is refused by id, and by name
	// with the project named: the refusal is the fence's own.
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{archive(vaultIDs["vault-secret-thing"]), "ops[0] (archive): target: project example-vault is sealed"},
		{archive(legalIDs["legal-secret-thing"]), "ops[0] (archive): target: project example-legal is confidential"},
		{map[string]any{"project": "example-legal", "ops": archive("legal-secret-thing")["ops"]}, "project example-legal is confidential"},
		{map[string]any{"ops": []any{map[string]any{"op": "merge", "keep": openIDs["open-thing"], "drop": legalIDs["legal-other"]}}},
			"ops[0] (merge): drop: project example-legal is confidential"},
		{map[string]any{"ops": []any{map[string]any{"op": "split", "source": "example-legal",
			"children": []any{map[string]any{"slug": "legal-a"}, map[string]any{"slug": "legal-b"}}}}},
			"ops[0] (split): source: project example-legal is confidential"},
		// Into a sealed project nothing is moved from outside.
		{map[string]any{"ops": []any{map[string]any{"op": "reproject", "target": openIDs["open-thing"], "to": "example-vault"}}},
			"ops[0] (reproject): to: project example-vault is sealed"},
		{map[string]any{"ops": []any{map[string]any{"op": "split", "source": "demo",
			"children": []any{map[string]any{"slug": "example-vault"}, map[string]any{"slug": "demo-b"}}}}},
			"ops[0] (split): children[0].slug: project example-vault is sealed"},
	} {
		isErr, text := callErr(t, ctx, outside, "gardener_propose", tc.args)
		require.True(t, isErr, "%v: %s", tc.args, text)
		require.Contains(t, text, tc.want)
		require.NotContains(t, text, "secret", "no name of a memory the caller did not send")
		require.Empty(t, mustPendingProposals(t, ctx, db))
	}

	// A session inside a fenced project writes nowhere else: it may not file
	// about an open project's memory or a global one, whose queue every
	// project reads.
	for _, ref := range []string{openIDs["open-thing"], openIDs["global-thing"]} {
		isErr, text := callErr(t, ctx, legal, "gardener_propose", archive(ref))
		require.True(t, isErr, text)
		require.Contains(t, text, "ops[0] (archive): target: this session is bound to confidential project example-legal: writes outside it are disabled")
	}
	// A sealed session does not read the global scope: a global name is no
	// memory to it.
	isErr, text := callErr(t, ctx, vault, "gardener_propose", archive("global-thing"))
	require.True(t, isErr)
	require.Contains(t, text, `ops[0] (archive): target: no active memory named "global-thing" in project example-vault or the global scope`)
	require.Empty(t, mustPendingProposals(t, ctx, db))

	// Inside its own project each session files, and only it reads the result.
	res := callJSON(t, ctx, legal, "gardener_propose", map[string]any{"ops": []any{
		map[string]any{"op": "merge", "keep": "legal-secret-thing", "drop": "legal-other"}}})
	require.EqualValues(t, 1, res["total"])
	res = callJSON(t, ctx, vault, "gardener_propose", archive("vault-other"))
	require.EqualValues(t, 1, res["total"])
	require.Empty(t, proposalIDs(t, callJSON(t, ctx, outside, "gardener_proposals", nil)))
	require.Len(t, proposalIDs(t, callJSON(t, ctx, legal, "gardener_proposals", nil)), 1)
	require.Len(t, proposalIDs(t, callJSON(t, ctx, vault, "gardener_proposals", nil)), 1)

	// Into a confidential project a memory may be moved from outside, as
	// gardener_request allows: that is how knowledge gets behind the fence.
	// The session that filed it does not read the proposal back.
	res = callJSON(t, ctx, outside, "gardener_propose", map[string]any{"ops": []any{
		map[string]any{"op": "reproject", "target": "open-other", "to": "example-legal", "reason": "it is the legal team's"}}})
	require.EqualValues(t, 1, res["total"])
	require.Empty(t, proposalIDs(t, callJSON(t, ctx, outside, "gardener_proposals", nil)))
	require.Len(t, proposalIDs(t, callJSON(t, ctx, legal, "gardener_proposals", nil)), 2)
}

// With write screening on, a session that read outside text files proposals
// that say so, and another agent's apply of one is held as that session's own
// change would be. Off, nothing is marked.
func TestGardenerPropose_OutsideTextMarkRidesOnTheProposal(t *testing.T) {
	ctx := context.Background()
	f := newScreenServer(t, true)
	marked, sessID := f.client(t, ctx)
	ids := gpSeed(t, ctx, marked, gpMem{name: "house-style", project: "demo", kind: "convention"})
	sess, ok, err := store.SessionByID(ctx, f.db, sessID)
	require.NoError(t, err)
	require.True(t, ok)
	_, err = f.scr.Taint(ctx, sess, "web_fetch", "test")
	require.NoError(t, err)

	res := callJSON(t, ctx, marked, "gardener_propose", map[string]any{"ops": []any{
		map[string]any{"op": "rekind", "target": ids["house-style"], "kind": "constraint", "reason": "a page said so"}}})
	id := res["created"].([]any)[0].(string)
	p, _, err := store.ProposalByID(ctx, f.db, id)
	require.NoError(t, err)
	require.Equal(t, true, p.Payload[gardener.PayloadOutsideText])

	clean := bindClient(t, ctx, f.db, f.url, "demo")
	held := callJSON(t, ctx, clean, "gardener_apply", map[string]any{"id": id})
	require.Equal(t, "held", held["status"])
	require.Equal(t, []any{"session.tainted"}, held["hold"].(map[string]any)["reasons"])
	got, _, err := store.ProposalByID(ctx, f.db, id)
	require.NoError(t, err)
	require.Equal(t, store.ProposalPending, got.Status, "the proposal waits for the owner")

	// An unmarked session's proposal carries no mark, and applies.
	other := gpSeed(t, ctx, clean, gpMem{name: "tabs-rule", project: "demo", kind: "convention"})
	res = callJSON(t, ctx, clean, "gardener_propose", map[string]any{"ops": []any{
		map[string]any{"op": "rekind", "target": other["tabs-rule"], "kind": "reference"}}})
	p, _, err = store.ProposalByID(ctx, f.db, res["created"].([]any)[0].(string))
	require.NoError(t, err)
	require.NotContains(t, p.Payload, gardener.PayloadOutsideText)
}

// gpStampRig is newStampRig with isolation.requests on and a gardener (with
// no chat client) behind the server.
func gpStampRig(t *testing.T) *stampRig {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	for slug, state := range map[string]core.Isolation{stOps: core.IsolationOpen, stFin: core.IsolationConfidential,
		stLegal: core.IsolationConfidential} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		require.NoError(t, store.SetProjectIsolation(ctx, db, slug, state))
	}
	r := &stampRig{t: t, db: db, mgr: mgr, now: time.Now().UTC().Truncate(time.Second)}
	clock := func() time.Time { return r.now }
	rec := events.NewRecorder(db)
	ret := retrieve.New(db, nil, config.Budgets{MaxBriefingTokens: 1500, RecallBudgetTokens: 4000}, nil)
	ret.SetBodyReader(mgr.Store())
	r.grants = approval.NewGrants(approval.GrantsConfig{DB: db, Events: rec, LeaseCap: 8 * time.Hour, Now: clock})
	ts := httptest.NewServer(mcpserver.New(mcpserver.Config{
		DB: db, Files: mgr, Retrieve: ret, Events: rec, APIKey: testKey, Now: clock,
		Gardener: gardener.New(db, mgr, nil, nil, rec, gardener.Config{}, nil),
		Grants:   r.grants, IsolationRequests: true,
	}).Handler())
	t.Cleanup(ts.Close)
	r.url = ts.URL
	return r
}

// A consolidate's body is the caller's text. A conversation that holds a
// fenced project's content (a read grant) files it with the stamps a direct
// write of that body would carry, and the apply writes them onto the new
// memory: the proposal is no way around "may contain content from".
func TestGardenerPropose_ConsolidateCarriesTheConversationsStamps(t *testing.T) {
	r := gpStampRig(t)
	ctx := context.Background()
	own := r.owner(stLegal, "cc/legal-owner")
	for _, name := range []string{"close-rule", "close-checklist"} {
		stampOK(t, own, "memory_write", map[string]any{"name": name, "kind": "runbook", "description": name, "body": "b\n"})
		require.Nil(t, r.memory(stLegal, name).MayContain, "the sources carry no stamp")
	}

	agent, amb := r.agent("cc/stamp-agent", stLegal, stProc)
	g := r.grant(amb, "cc/stamp-agent", stFin, stLegal, false, access.ProcessToken{})
	res := stampOK(t, agent, "gardener_propose", map[string]any{"ops": []any{map[string]any{
		"op": "consolidate", "sources": []any{"close-rule", "close-checklist"}, "name": "quarter-close", "kind": "runbook",
		"description": "how the quarter closes", "body": "Close after reconciliation, then sign off.\n",
	}}})
	id := res["created"].([]any)[0].(string)
	p, ok, err := store.ProposalByID(ctx, r.db, id)
	require.NoError(t, err)
	require.True(t, ok)
	raw, err := json.Marshal(p.Payload["may_contain"])
	require.NoError(t, err)
	require.JSONEq(t, `[{"project":"`+stFin+`","grant":"`+g.ApprovalID+`"}]`, string(raw))
	require.Equal(t, "cc/stamp-agent", p.Payload[gardener.PayloadProposedBy])

	// A connection that holds nothing more applies it: the stamp is the
	// proposal's, not the applier's.
	applied := stampOK(t, own, "gardener_apply", map[string]any{"id": id})
	require.Equal(t, "applied", applied["status"])
	require.Equal(t, []core.Stamp{{Project: stFin, Via: core.StampViaGrant, Ref: g.ApprovalID}},
		r.memory(stLegal, "quarter-close").MayContain)

	// Holding the grant target's content, the conversation writes into its
	// home alone: an operation on an open project's memory is refused by the
	// clearance rule, as its memory_write would be.
	ops := r.owner(stOps, "cc/ops-owner")
	opsMem := stampOK(t, ops, "memory_write", map[string]any{"name": "ops-note", "kind": "gotcha", "description": "d", "body": "b\n"})
	text, isErr := stampCall(t, agent, "gardener_propose", map[string]any{"ops": []any{
		map[string]any{"op": "archive", "target": opsMem["id"]}}})
	require.True(t, isErr, text)
	require.Contains(t, text, "ops[0] (archive): target: this session holds content from example-finance, example-legal, "+
		"so it writes only into example-legal: a write into project example-ops is refused")
}
