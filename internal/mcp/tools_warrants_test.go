package mcp_test

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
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
	"github.com/arctop/seamless/warrant"
)

const (
	wrDispatcher = "_example_dispatcher"
	wrExecAcct   = "_example_executor"
	wrExecutor   = "example-code-host"
	wrProject    = "example-app"
)

const wrCatalog = `{"type":"seamless.warrant-catalog/1","name":"example-code-host","executor":"example-code-host",
"description":"Opens changes.","actions":[
{"name":"create_change","kind":"action","title":"Open a change request","description":"Opens a change.",
 "params":{"type":"object","additionalProperties":false,"properties":{"title":{"type":"string","maxLength":200}},"required":["title"]},
 "target":["repo"],"objects":["head"],"preconditions":[],"tiers":["automatic","passkey"],"batchable":true,"max_ttl_s":86400}]}`

// wrScopeCatalog is wrCatalog with a scope action, for the validity read.
var wrScopeCatalog = wrCatalog[:len(wrCatalog)-len("]}")] + `,
{"name":"work_scope","kind":"scope","title":"Work in a scope","description":"Lets accounts start sessions.",
 "params":{"type":"object","additionalProperties":false,"properties":{}},
 "target":[],"objects":[],"preconditions":[],"tiers":["passkey"],"batchable":false,"max_ttl_s":172800}]}`

type wrRig struct {
	t          *testing.T
	ctx        context.Context
	db         *sql.DB
	dispatcher *mcpclient.Client
	executor   *mcpclient.Client
	owner      *mcpclient.Client
	session    string
	svc        *warrants.Service
}

// newWarrantRig serves MCP with a warrants service (peer_auth on) and the
// feature as given, to the dispatcher, the executor and the owner, each
// with the view the socket's door builds for its uid; mutate edits the
// warrants config first.
func newWarrantRig(t *testing.T, on bool, mutate ...func(*config.Warrants)) *wrRig {
	t.Helper()
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = store.EnsureProject(ctx, db, wrProject, wrProject)
	require.NoError(t, err)

	accounts := map[string]access.Account{
		"owner":      {UID: 501, Name: "owner", Home: "/home/owner"},
		wrDispatcher: {UID: 502, Name: wrDispatcher, Home: "/home/d"},
		wrExecAcct:   {UID: 503, Name: wrExecAcct, Home: "/home/e"},
	}
	resolve := func(name string) (access.Account, error) {
		if a, ok := accounts[name]; ok {
			return a, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	}
	policy, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: config.BareRestricted(wrDispatcher)}, resolve)
	require.NoError(t, err)
	wc := config.Warrants{
		Requesters: []config.WarrantRequester{{Account: wrDispatcher, Catalogs: []string{wrExecutor}}},
		Executors: []config.WarrantExecutor{{Account: wrExecAcct, Name: wrExecutor, Catalogs: []string{wrExecutor},
			ClearedFor: []string{wrProject}}},
		Tiers:    map[string]string{wrExecutor + "/create_change": config.WarrantTierAutomatic},
		MaxBatch: 20, PendingPerRequester: 20, RequestsPerHour: 60,
		DefaultTTL: config.Duration(24 * time.Hour), ExpiringLead: config.Duration(6 * time.Hour),
	}
	for _, m := range mutate {
		m(&wc)
	}
	policy, err = policy.WithExecutors(wc.Executors, resolve)
	require.NoError(t, err)
	rec := events.NewRecorder(db)
	svc, err := warrants.New(warrants.Config{DB: db, Events: rec, Warrants: wc})
	require.NoError(t, err)

	h := mcpserver.New(mcpserver.Config{DB: db, Events: rec, APIKey: testKey, Warrants: svc,
		Features: config.Features{Warrants: on}}).Handler()
	serve := func(view func() access.View) string {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			req = req.WithContext(access.WithView(req.Context(), view()))
			h.ServeHTTP(w, req)
		}))
		t.Cleanup(ts.Close)
		return ts.URL
	}
	peer := func(uid uint32) func() access.View {
		return func() access.View {
			v, ok := policy.PeerView(uid)
			require.True(t, ok)
			if uid == 502 {
				open, err := store.OpenProjectSlugs(context.Background(), db)
				require.NoError(t, err)
				v = v.WithOpenProjects(open)
			}
			return v
		}
	}
	r := &wrRig{t: t, ctx: ctx, db: db, svc: svc}
	r.dispatcher = dialClient(t, ctx, serve(peer(502)), testKey)
	r.executor = dialClient(t, ctx, serve(peer(503)), testKey)
	r.owner = dialClient(t, ctx, serve(policy.OwnerView), testKey)

	id, err := core.NewID()
	require.NoError(t, err)
	dctx := access.WithView(ctx, peer(502)())
	require.NoError(t, store.CreateSession(dctx, db, core.Session{ID: id, Name: "sess/warrants", ProjectSlug: wrProject,
		Status: core.SessionActive, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}))
	r.session = id
	return r
}

func warrantToolNames(t *testing.T, cli *mcpclient.Client) []string {
	t.Helper()
	listed, err := cli.ListTools(context.Background(), mcp.ListToolsRequest{})
	require.NoError(t, err)
	var out []string
	for _, tl := range listed.Tools {
		out = append(out, tl.Name)
	}
	return out
}

// Without a warrants service -- every install without peer_auth -- the
// tools do not exist and the count is today's; with one they are
// registered, and ToolCountFor says so.
func TestWarrantTools_Registration(t *testing.T) {
	plain := mcpserver.New(mcpserver.Config{})
	require.Equal(t, mcpserver.ToolCount, plain.NumTools())
	require.Equal(t, mcpserver.ToolCount, mcpserver.ToolCountFor(false, false))
	for _, name := range mcpserver.WarrantTools() {
		require.False(t, slices.ContainsFunc(mcpserver.Catalog(), func(tl mcp.Tool) bool { return tl.Name == name }),
			"%s stays out of the catalog", name)
	}
	with := mcpserver.New(mcpserver.Config{Warrants: new(warrants.Service)})
	require.Equal(t, mcpserver.ToolCountFor(false, true), with.NumTools())
	require.Equal(t, mcpserver.ToolCount+6, with.NumTools())
	locked := mcpserver.New(mcpserver.Config{Warrants: new(warrants.Service), OfferAccessRequest: true})
	require.Equal(t, mcpserver.ToolCountFor(true, true), locked.NumTools())
}

// The feature off: no one is offered a warrant tool, and an executor is
// offered nothing at all. On: everyone else sees them beside the rest, and
// an executor sees them alone and is refused every other tool.
func TestWarrantTools_FeatureGateAndExecutorSurface(t *testing.T) {
	off := newWarrantRig(t, false)
	for _, name := range warrantToolNames(t, off.dispatcher) {
		require.NotContains(t, mcpserver.WarrantTools(), name)
	}
	require.Empty(t, warrantToolNames(t, off.executor))
	requireToolNotFound(t, off.dispatcher, mcpserver.WarrantListTool)

	on := newWarrantRig(t, true)
	names := warrantToolNames(t, on.dispatcher)
	for _, name := range mcpserver.WarrantTools() {
		require.Contains(t, names, name)
	}
	require.Contains(t, names, "memory_write")
	require.ElementsMatch(t, mcpserver.WarrantTools(), warrantToolNames(t, on.executor))
	requireToolNotFound(t, on.executor, "project_list")
}

// requireToolNotFound calls name and expects the not-found answer a gated
// tool gets (exposedTools filters tools/call too).
func requireToolNotFound(t *testing.T, cli *mcpclient.Client, name string) {
	t.Helper()
	_, err := cli.CallTool(context.Background(), mcp.CallToolRequest{Params: mcp.CallToolParams{Name: name,
		Arguments: map[string]any{}}})
	require.Error(t, err)
	require.Contains(t, err.Error(), "not found")
}

// Through MCP: the dispatcher files, the executor lists, verifies the
// canonical bytes it was handed, claims and receipts; the requester's tool
// call event keeps no arguments, and an unlisted principal is refused.
func TestWarrantTools_EndToEnd(t *testing.T) {
	r := newWarrantRig(t, true)
	cat := callJSON(t, r.ctx, r.executor, mcpserver.WarrantCatalogTool, map[string]any{"catalog": wrCatalog})
	require.Equal(t, true, cat["changed"])

	res := callJSON(t, r.ctx, r.dispatcher, mcpserver.WarrantRequestTool, map[string]any{
		"catalog": wrExecutor, "action": "create_change", "params": map[string]any{"title": "secret title"},
		"target": map[string]any{"repo": "example/app"}, "objects": map[string]any{"head": "sha1:" + fmt.Sprintf("%040d", 1)},
		"justification": "ready", "session": r.session,
	})
	require.Equal(t, "automatic", res["tier"])
	id, hash := res["id"].(string), res["hash"].(string)

	listed := callJSON(t, r.ctx, r.executor, mcpserver.WarrantListTool, map[string]any{})
	ws, _ := listed["warrants"].([]any)
	require.Len(t, ws, 1)
	w0, _ := ws[0].(map[string]any)
	require.Equal(t, true, w0["claimable_unsigned"])
	canonical, err := base64.RawURLEncoding.DecodeString(w0["canonical"].(string))
	require.NoError(t, err)
	c, err := warrant.ParseCatalog([]byte(wrCatalog))
	require.NoError(t, err)
	v := &warrant.Verifier{Audience: wrExecutor, Catalogs: []*warrant.Catalog{c}, Nonces: &warrant.MemoryNonces{}}
	got, err := v.Verify(r.ctx, warrant.Request{Canonical: canonical, Now: time.Now()})
	require.NoError(t, err)
	require.Equal(t, hash, got.HashHex())

	isErr, _ := callErr(t, r.ctx, r.dispatcher, mcpserver.WarrantClaimTool, map[string]any{"id": id, "hash": hash})
	require.True(t, isErr, "a requester does not claim")
	claimed := callJSON(t, r.ctx, r.executor, mcpserver.WarrantClaimTool, map[string]any{"id": id, "hash": hash})
	require.Equal(t, "claimed", claimed["state"])
	isErr, text := callErr(t, r.ctx, r.executor, mcpserver.WarrantClaimTool, map[string]any{"id": id, "hash": hash})
	require.True(t, isErr)
	require.Contains(t, text, "do not act")
	done := callJSON(t, r.ctx, r.executor, mcpserver.WarrantReceiptTool, map[string]any{"id": id, "outcome": "executed",
		"refs": map[string]any{"change": "7"}})
	require.Equal(t, "executed", done["state"])

	// The owner's agents are no requester here.
	isErr, _ = callErr(t, r.ctx, r.owner, mcpserver.WarrantListTool, map[string]any{})
	require.True(t, isErr)

	// No warrant tool's tool.call event carries its arguments or result.
	rows, err := r.db.QueryContext(r.ctx, `SELECT payload FROM events WHERE kind = ?`, string(core.EventToolCall))
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	n := 0
	for rows.Next() {
		var raw string
		require.NoError(t, rows.Scan(&raw))
		var p map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &p))
		if tool, _ := p["tool"].(string); slices.Contains(mcpserver.WarrantTools(), tool) {
			n++
			require.NotContains(t, p, "args", raw)
			require.NotContains(t, p, "result", raw)
			require.NotContains(t, raw, "secret title")
		}
	}
	require.NoError(t, rows.Err())
	require.Positive(t, n)
	var sessions int
	require.NoError(t, r.db.QueryRowContext(r.ctx, `SELECT COUNT(*) FROM events WHERE kind = ? AND session_id <> '' AND payload LIKE '%warrant_claim%'`,
		string(core.EventToolCall)).Scan(&sessions))
	require.Zero(t, sessions, "an executor's call is credited to no session")
}

// warrant_list chain=<id> answers the plain validity read, key for key, and
// with pending=true adds request and request_id -- to an executor whose
// cleared_for is empty, too; pending goes with chain alone.
func TestWarrantTools_ValidityPending(t *testing.T) {
	r := newWarrantRig(t, true, func(c *config.Warrants) { c.Executors[0].ClearedFor = nil })
	callJSON(t, r.ctx, r.executor, mcpserver.WarrantCatalogTool, map[string]any{"catalog": wrScopeCatalog})
	res := callJSON(t, r.ctx, r.dispatcher, mcpserver.WarrantRequestTool, map[string]any{
		"catalog": wrExecutor, "action": "work_scope", "params": map[string]any{},
		"scope": map[string]any{"accounts": []any{wrDispatcher}, "projects": []any{wrProject}, "plans": []any{"example-plan"},
			"session_budget": 4, "renewal_period_s": 86400},
		"justification": "a night's work", "session": r.session,
	})
	id, _ := res["id"].(string)
	require.Equal(t, id, res["chain"], "a first scope warrant is its own chain")

	for _, who := range []struct {
		name string
		cli  *mcpclient.Client
		args map[string]any
	}{{"executor", r.executor, map[string]any{}}, {"requester", r.dispatcher, map[string]any{"session": r.session}}} {
		plain := map[string]any{"chain": id}
		pending := map[string]any{"chain": id, "pending": true}
		maps.Copy(plain, who.args)
		maps.Copy(pending, who.args)
		require.Equal(t, map[string]any{"chain": id, "status": "none"},
			callJSON(t, r.ctx, who.cli, mcpserver.WarrantListTool, plain), who.name)
		require.Equal(t, map[string]any{"chain": id, "status": "none", "request": "requested", "request_id": id},
			callJSON(t, r.ctx, who.cli, mcpserver.WarrantListTool, pending), who.name)
	}

	callJSON(t, r.ctx, r.dispatcher, mcpserver.WarrantWithdrawTool, map[string]any{"id": id, "session": r.session})
	require.Equal(t, map[string]any{"chain": id, "status": "none", "request": "withdrawn", "request_id": id},
		callJSON(t, r.ctx, r.executor, mcpserver.WarrantListTool, map[string]any{"chain": id, "pending": true}))
	unknown := "01M99AG755W5MAGJSTJA26GZT6"
	require.Equal(t, map[string]any{"chain": unknown, "status": "none", "request": "none"},
		callJSON(t, r.ctx, r.executor, mcpserver.WarrantListTool, map[string]any{"chain": unknown, "pending": true}))

	isErr, text := callErr(t, r.ctx, r.executor, mcpserver.WarrantListTool, map[string]any{"pending": true})
	require.True(t, isErr)
	require.Contains(t, text, "pending goes with chain")
}

// A sign page's re-check reaches the executor's list alone, as
// recheck_asked_at, and is gone once the executor posts prechecks, the same
// flags included.
func TestWarrantTools_RecheckAskedAt(t *testing.T) {
	r := newWarrantRig(t, true, func(c *config.Warrants) { c.Tiers = nil })
	callJSON(t, r.ctx, r.executor, mcpserver.WarrantCatalogTool, map[string]any{"catalog": wrCatalog})
	res := callJSON(t, r.ctx, r.dispatcher, mcpserver.WarrantRequestTool, map[string]any{
		"catalog": wrExecutor, "action": "create_change", "params": map[string]any{"title": "a title"},
		"target": map[string]any{"repo": "example/app"}, "objects": map[string]any{"head": "sha1:" + fmt.Sprintf("%040d", 1)},
		"justification": "ready", "session": r.session,
	})
	id, _ := res["id"].(string)
	precheck := map[string]any{"id": id, "precheck": true, "flags": []any{"large_diff"}}
	mark := func(cli *mcpclient.Client) any {
		t.Helper()
		ws, _ := callJSON(t, r.ctx, cli, mcpserver.WarrantListTool, map[string]any{})["warrants"].([]any)
		require.Len(t, ws, 1)
		w, _ := ws[0].(map[string]any)
		return w["recheck_asked_at"]
	}
	callJSON(t, r.ctx, r.executor, mcpserver.WarrantReceiptTool, precheck)
	require.Nil(t, mark(r.executor), "no page is open")

	w, ok, err := store.WarrantByID(r.ctx, r.db, id)
	require.NoError(t, err)
	require.True(t, ok)
	at, asked, err := r.svc.AskRecheck(r.ctx, []store.Warrant{w})
	require.NoError(t, err)
	require.Equal(t, 1, asked)
	require.Nil(t, mark(r.dispatcher))
	require.Equal(t, at.Format(time.RFC3339Nano), mark(r.executor))
	callJSON(t, r.ctx, r.executor, mcpserver.WarrantReceiptTool, precheck)
	require.Nil(t, mark(r.executor))
	_, ok = r.svc.Rechecked(id, at)
	require.True(t, ok)
}
