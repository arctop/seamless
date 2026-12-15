package mcp_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/internal/warrants"
)

// tasks_file (plan dispatcher-hub, S2) on the MCP surface: offered to a
// filing executor alone, one argument, an answer of fixed keys and no text,
// and nothing changes for any install without file_tasks. Example names only.

const (
	tfGuardAcct = "_example_guard"
	tfGuard     = "guard"
	tfCatalog   = "outward"
	tfDispAcct  = "_example_dispatch"
	tfDisp      = "example-dispatch"
	tfHelper    = "_example_helper"
	tfFamily    = "example-co"
	tfHome      = "example-co-app"
	tfTracker   = "example-tracker"
	tfLabel     = "Example guard"
	tfSecret    = "SECRET-TF-WORDS"
)

var tfUIDs = map[string]uint32{"owner": 501, tfHelper: 502, tfDispAcct: 503, tfGuardAcct: 505}

func tfCatalogDoc() []byte {
	return []byte(`{"type":"seamless.warrant-catalog/1","name":"outward","executor":"guard",
"description":"Files tasks in open projects.","actions":[
{"name":"file_task","kind":"action","title":"File a task","description":"Files one task.",
 "params":{"type":"object","additionalProperties":false,"properties":{
  "project":{"type":"string","maxLength":128},"title":{"type":"string","maxLength":200},
  "body":{"type":"string","maxLength":4000},"plan":{"type":"string","maxLength":128}},"required":["project","title"]},
 "target":[],"objects":[],"preconditions":[],"tiers":["automatic","passkey"],"batchable":false,"max_ttl_s":86400}]}`)
}

type tfRig struct {
	t      *testing.T
	ctx    context.Context
	db     *sql.DB
	policy *access.Policy
	svc    *warrants.Service
	srv    *mcpserver.Server
	home   string // the owner's session in the family's plain member
}

// newTFRig builds the rig; offer is the server's OfferTasksFile, files
// whether the guard's entry has file_tasks.
func newTFRig(t *testing.T, offer, files bool) *tfRig {
	t.Helper()
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = store.EnsureProject(ctx, db, tfTracker, tfTracker)
	require.NoError(t, err)
	storetest.FenceFamily(t, db, tfFamily, core.IsolationConfidential, map[string]core.Isolation{tfHome: core.IsolationOpen})

	resolve := func(name string) (access.Account, error) {
		if uid, ok := tfUIDs[name]; ok {
			return access.Account{UID: uid, Name: name}, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	}
	policy, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: config.BareRestricted(tfHelper)}, resolve)
	require.NoError(t, err)
	guard := config.WarrantExecutor{Account: tfGuardAcct, Name: tfGuard, Catalogs: []string{tfCatalog},
		ClearedFor: []string{"family:" + tfFamily}}
	if files {
		guard.FileTasks = &config.WarrantFileTasks{Actions: []string{tfCatalog + "/file_task"}, Into: []string{tfTracker},
			Label: tfLabel}
	}
	wc := config.Warrants{
		Requesters: []config.WarrantRequester{{Account: config.WarrantOwnerRequester, Catalogs: []string{tfCatalog}}},
		Executors: []config.WarrantExecutor{guard,
			{Account: tfDispAcct, Name: tfDisp, Catalogs: []string{tfDisp}, Control: []string{tfTracker}}},
		Tiers:    map[string]string{tfCatalog + "/file_task": config.WarrantTierAutomatic},
		MaxBatch: 20, PendingPerRequester: 20, RequestsPerHour: 60,
		DefaultTTL: config.Duration(24 * time.Hour), ExpiringLead: config.Duration(6 * time.Hour),
	}
	policy, err = policy.WithExecutors(wc.Executors, resolve)
	require.NoError(t, err)
	rec := events.NewRecorder(db)
	svc, err := warrants.New(warrants.Config{DB: db, Events: rec, Warrants: wc})
	require.NoError(t, err)
	r := &tfRig{t: t, ctx: ctx, db: db, policy: policy, svc: svc,
		srv: mcpserver.New(mcpserver.Config{DB: db, Events: rec, APIKey: testKey, Warrants: svc, OfferTasksFile: offer,
			Features: config.Features{Warrants: true}})}
	_, err = svc.DeclareCatalog(r.as(tfGuardAcct), tfCatalogDoc())
	require.NoError(t, err)
	id, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, store.CreateSession(r.as("owner"), db, core.Session{ID: id, Name: "sess/tf-home", ProjectSlug: tfHome,
		Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	r.home = id
	return r
}

func (r *tfRig) view(account string) access.View {
	r.t.Helper()
	if account == "owner" {
		return r.policy.OwnerView()
	}
	v, ok := r.policy.PeerView(tfUIDs[account])
	require.True(r.t, ok, account)
	if account == tfHelper {
		open, err := store.OpenProjectSlugs(r.ctx, r.db)
		require.NoError(r.t, err)
		v = v.WithOpenProjects(open)
	}
	return v
}

func (r *tfRig) as(account string) context.Context { return access.WithView(r.ctx, r.view(account)) }

func (r *tfRig) dial(account string) *mcpclient.Client {
	r.t.Helper()
	h := r.srv.Handler()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		h.ServeHTTP(w, req.WithContext(access.WithView(req.Context(), r.view(account))))
	}))
	r.t.Cleanup(ts.Close)
	return dialClient(r.t, r.ctx, ts.URL, testKey)
}

// claimed files a filing warrant from the owner's session and claims it as
// the guard, answering its id.
func (r *tfRig) claimed() string {
	r.t.Helper()
	res, err := r.svc.Request(r.as("owner"), warrants.Request{SessionID: r.home, Catalog: tfCatalog, Action: "file_task",
		Params: map[string]any{"project": tfTracker, "title": "Example " + tfSecret, "body": "Body " + tfSecret,
			"plan": "example-launch"}})
	require.NoError(r.t, err)
	_, err = r.svc.Claim(r.as(tfGuardAcct), res.ID, res.Hash)
	require.NoError(r.t, err)
	return res.ID
}

// hidden requires tasks_file to be absent from cli's tools/list and unknown
// to tools/call.
func hiddenTasksFile(t *testing.T, ctx context.Context, cli *mcpclient.Client) {
	t.Helper()
	require.NotContains(t, toolNames(t, ctx, cli), mcpserver.TasksFileTool)
	_, err := cli.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: mcpserver.TasksFileTool,
		Arguments: map[string]any{"warrant": "01KX0000000000000000000099"}}})
	require.Error(t, err)
	require.Contains(t, err.Error(), "not found")
}

// The guard is offered the warrant tools and tasks_file, nothing else; its
// filing answers fixed keys with no text, the task's fields are the
// warrant's params, and an argument the tool does not take is refused.
func TestTasksFile_AnswerShapeAndTheTask(t *testing.T) {
	r := newTFRig(t, true, true)
	g := r.dial(tfGuardAcct)
	want := append(mcpserver.WarrantTools(), mcpserver.TasksFileTool)
	require.ElementsMatch(t, want, toolNames(t, r.ctx, g))

	id := r.claimed()
	isErr, text := callErr(t, r.ctx, g, mcpserver.TasksFileTool, map[string]any{"warrant": id, "project": tfTracker})
	require.True(t, isErr)
	require.Contains(t, text, `unknown parameter "project"`, "the executor passes no content")

	out := callJSON(t, r.ctx, g, mcpserver.TasksFileTool, map[string]any{"warrant": id})
	require.Equal(t, []string{"approval", "filed_for", "filed_via", "hash", "id", "next", "plan", "project", "status", "warrant"},
		cvKeys(out))
	require.Equal(t, tfTracker, out["project"])
	require.Equal(t, "example-launch", out["plan"])
	require.Equal(t, "open", out["status"])
	require.Equal(t, "native", out["approval"])
	require.Equal(t, id, out["warrant"])
	require.Equal(t, tfLabel, out["filed_via"])
	require.Equal(t, r.home, out["filed_for"], "the requesting session by its id, never its chosen name")
	require.Regexp(t, `^sha256:[0-9a-f]{64}$`, out["hash"])
	require.NotContains(t, mustJSON(t, out), tfSecret)

	task, err := store.TaskByID(r.ctx, r.db, out["id"].(string))
	require.NoError(t, err)
	require.Equal(t, "Example "+tfSecret, task.Title)
	require.Equal(t, "Body "+tfSecret, task.Body)

	// The owner's read of the task says how it came.
	o := r.dial("owner")
	got := callJSON(t, r.ctx, o, "tasks_list", map[string]any{"id": task.ID})
	tk := got["tasks"].([]any)[0].(map[string]any)
	require.Equal(t, map[string]any{"via": tfLabel, "for": r.home, "warrant": id, "edited": false,
		"line": "filed via " + tfLabel + " for " + r.home}, tk["filed"])
	require.Equal(t, "executor:"+tfGuard, tk["created_by"])
	require.NotContains(t, mustJSON(t, tk), "tf-home", "the session's name reaches no filed task")

	// Words that change after the filing clear the requester from the mark.
	callJSON(t, r.ctx, o, "tasks_update", map[string]any{"id": task.ID, "body": "The owner's words."})
	got = callJSON(t, r.ctx, o, "tasks_list", map[string]any{"id": task.ID})
	tk = got["tasks"].([]any)[0].(map[string]any)
	require.Equal(t, map[string]any{"via": tfLabel, "for": "", "warrant": id, "edited": true,
		"line": "filed via " + tfLabel + ", edited since filing"}, tk["filed"])

	// A second call is refused, with its code.
	isErr, text = callErr(t, r.ctx, g, mcpserver.TasksFileTool, map[string]any{"warrant": id})
	require.True(t, isErr)
	require.Contains(t, text, "already_filed")
}

// Everyone else is never offered tasks_file: the owner's agents, a
// requester, a restricted account, and an executor whose entry has no
// file_tasks. The guard itself still reads no project content.
func TestTasksFile_HiddenFromEveryoneElse(t *testing.T) {
	r := newTFRig(t, true, true)
	for _, account := range []string{"owner", tfHelper, tfDispAcct} {
		t.Run(account, func(t *testing.T) {
			hiddenTasksFile(t, r.ctx, r.dial(account))
		})
	}
	g := r.dial(tfGuardAcct)
	for _, tool := range []string{"memory_read", "notes_read", "recall", "tasks_list", "tasks_add"} {
		_, err := g.CallTool(r.ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: tool,
			Arguments: map[string]any{"project": tfTracker}}})
		require.Error(t, err, tool)
		require.Contains(t, err.Error(), "not found", tool)
	}
}

// With warrants off, the guard is offered nothing at all.
func TestTasksFile_OffWithTheFeature(t *testing.T) {
	r := newTFRig(t, true, true)
	r.srv = mcpserver.New(mcpserver.Config{DB: r.db, APIKey: testKey, Warrants: r.svc, OfferTasksFile: true})
	hiddenTasksFile(t, r.ctx, r.dial(tfGuardAcct))
}

// The opt-in rule: without an executor's file_tasks the tool does not exist
// -- not registered, not counted, not offered, even to the guard -- and with
// it, it is registered beyond the catalog's count without moving it.
func TestTasksFile_OptIn(t *testing.T) {
	without := newTFRig(t, false, false)
	require.Equal(t, mcpserver.ToolCountFor(false, true), without.srv.NumTools())
	hiddenTasksFile(t, without.ctx, without.dial(tfGuardAcct))
	require.ElementsMatch(t, mcpserver.WarrantTools(), toolNames(t, without.ctx, without.dial(tfGuardAcct)))

	unfiled := newTFRig(t, true, false)
	hiddenTasksFile(t, unfiled.ctx, unfiled.dial(tfGuardAcct))

	with := newTFRig(t, true, true)
	require.Equal(t, mcpserver.ToolCountFor(false, true)+1, with.srv.NumTools())
	require.False(t, slices.ContainsFunc(mcpserver.Catalog(), func(tool mcp.Tool) bool {
		return tool.Name == mcpserver.TasksFileTool
	}), "never part of the catalog")

	noWarrants := mcpserver.New(mcpserver.Config{DB: with.db, APIKey: testKey, OfferTasksFile: true})
	require.Equal(t, mcpserver.ToolCount, noWarrants.NumTools(), "no warrants service, no tool")
}
