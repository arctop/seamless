package mcp_test

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/files"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// FF7b (plan family-fences-board-warrants; owner decision F10): access
// requests are on while isolation.requests is, or while family_fences is,
// read live per call. The daemon here is serve's without peer_auth: the read
// grants always wired, isolation.requests as the file says, and the feature
// switched in the console's stored override with no restart. Generic names
// only.

const (
	f7Co     = "example-co"
	f7App    = "example-co-app"   // the family's plain member (open inside)
	f7Vault  = "example-co-vault" // its confidential compartment
	f7Ledger = "example-ledger"   // standalone confidential, outside the family
	f7Ops    = "example-ops"      // open, outside every family
)

// f7Base is the rig's file/env features; the console's override adds
// family_fences over it (setFences).
var f7Base = config.Features{Research: true, MessageBoard: true}

type f7Rig struct {
	t     *testing.T
	ctx   context.Context
	db    *sql.DB
	url   string
	notes map[string]string
	procs int32
}

// newF7Rig is serve's MCP server without peer_auth: requests is the file's
// isolation.requests, and fences turns family_fences on in the console's
// stored override before the first call.
func newF7Rig(t *testing.T, requests, fences bool) *f7Rig {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	storetest.FenceFamily(t, db, f7Co, core.IsolationConfidential, map[string]core.Isolation{
		f7App: core.IsolationOpen, f7Vault: core.IsolationConfidential})
	for slug, iso := range map[string]core.Isolation{f7Ledger: core.IsolationConfidential, f7Ops: core.IsolationOpen} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		require.NoError(t, store.SetProjectIsolation(ctx, db, slug, iso))
	}
	rec := events.NewRecorder(db)
	ret := retrieve.New(db, nil, config.Budgets{MaxBriefingTokens: 1500, RecallBudgetTokens: 1000}, nil)
	ret.SetBodyReader(mgr.Store())
	srv := mcpserver.New(mcpserver.Config{DB: db, Files: mgr, Retrieve: ret, Events: rec, APIKey: testKey,
		Features: f7Base, Grants: approval.NewGrants(approval.GrantsConfig{DB: db, Events: rec, LeaseCap: 8 * time.Hour}),
		IsolationRequests: requests, OfferAccessRequest: mcpserver.OffersAccessRequest(false, false, requests)})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	r := &f7Rig{t: t, ctx: ctx, db: db, url: ts.URL, notes: map[string]string{}}
	for _, p := range []string{f7Ledger, f7Vault} {
		id, err := core.NewID()
		require.NoError(t, err)
		now := time.Now().UTC()
		_, err = mgr.WriteNote(ctx, core.Note{ID: id, Title: "Planted " + p, Slug: "planted-" + p, Project: p,
			Body: p + " planted note", Created: now, Updated: now})
		require.NoError(t, err)
		r.notes[p] = id
	}
	r.setFences(fences)
	return r
}

// setFences turns family_fences on or off as Settings does: the console's
// stored override, read by the next call.
func (r *f7Rig) setFences(on bool) {
	r.t.Helper()
	f := f7Base
	f.FamilyFences = on
	require.NoError(r.t, store.SetFeaturesConfig(r.ctx, r.db, f))
}

// agent is an agent conversation homed in home, its ambient row stamped with
// its process as the SessionStart hook leaves it, dialed as its bridge dials.
func (r *f7Rig) agent(name, home string) *mcpclient.Client {
	r.t.Helper()
	r.procs++
	proc := access.ProcessToken{PID: 6100 + r.procs, Version: uint64(71 + r.procs), Boot: "ff7bboot"}.AgentID()
	seedAgentAmbient(r.t, r.ctx, r.db, name, home, "/work/"+home, proc)
	return dialAgent(r.t, r.ctx, r.url, proc)
}

// call is one tool call's text items and whether it was a tool error.
func (r *f7Rig) call(cli *mcpclient.Client, tool string, args map[string]any) ([]string, bool) {
	r.t.Helper()
	res, err := cli.CallTool(r.ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: tool, Arguments: args}})
	require.NoError(r.t, err, tool)
	var items []string
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			items = append(items, tc.Text)
		}
	}
	return items, res.IsError
}

func (r *f7Rig) count(q string, args ...any) int {
	r.t.Helper()
	var n int
	require.NoError(r.t, r.db.QueryRowContext(r.ctx, q, args...).Scan(&n))
	return n
}

// f7Listed is the tools/list as cli sees it now, by name.
func f7Listed(t *testing.T, ctx context.Context, cli *mcpclient.Client) map[string]mcp.Tool {
	t.Helper()
	res, err := cli.ListTools(ctx, mcp.ListToolsRequest{})
	require.NoError(t, err)
	out := map[string]mcp.Tool{}
	for _, tool := range res.Tools {
		out[tool.Name] = tool
	}
	return out
}

// f7CatalogTool is the Catalog's definition of name.
func f7CatalogTool(t *testing.T, name string) mcp.Tool {
	t.Helper()
	i := slices.IndexFunc(mcpserver.Catalog(), func(tool mcp.Tool) bool { return tool.Name == name })
	require.GreaterOrEqual(t, i, 0, name)
	return mcpserver.Catalog()[i]
}

// With isolation.requests off in the file, family_fences turns access
// requests on and off at the next call, no restart: the tool list (through
// the tool filter), the refusal that files a request, and access_request
// itself. Off, every answer is the one a server without read grants gives.
func TestFF7bRequests_FamilyFencesTurnThemOnLive(t *testing.T) {
	r := newF7Rig(t, false, false)
	cli := r.agent("cc/ff7b-ops", f7Ops)
	catalogStart := f7CatalogTool(t, "session_start")
	off := func(stage string) {
		t.Helper()
		listed := f7Listed(t, r.ctx, cli)
		require.NotContains(t, listed, mcpserver.AccessRequestTool, "%s: access_request is not listed", stage)
		require.NotContains(t, listed["tasks_update"].InputSchema.Properties, "reference", "%s: no receipt reference", stage)
		require.Equal(t, catalogStart.Description, listed["session_start"].Description, "%s: the Catalog's words", stage)
		require.Len(t, listed, mcpserver.ToolCount-len(features.HiddenTools(f7Base)), "%s: the default list", stage)

		items, isErr := r.call(cli, "notes_read", map[string]any{"id": r.notes[f7Ledger]})
		require.True(t, isErr, stage)
		require.Len(t, items, 1, "%s: %v", stage, items)
		require.Equal(t, "notes_read: project "+f7Ledger+" is confidential: reads require a session bound to it -- if your "+
			"task is about "+f7Ledger+", bind this connection to it with session_start project="+f7Ledger+"; otherwise "+
			"leave it alone", items[0], "%s: word for word as without read grants", stage)
		require.NotContains(t, items[0], f7Ledger+" planted note")

		// The validator judges against the list: no reference while off.
		task := callJSON(t, r.ctx, cli, "tasks_add", map[string]any{"title": "ff7b " + stage})
		items, isErr = r.call(cli, "tasks_update", map[string]any{"id": task["id"], "status": "done",
			"reference": f7Ops + ":" + task["id"].(string)})
		require.True(t, isErr, "%s: %v", stage, items)
		require.Contains(t, items[0], "reference", stage)

		_, err := cli.CallTool(r.ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: mcpserver.AccessRequestTool,
			Arguments: map[string]any{"project": f7Ledger}}})
		require.ErrorContains(t, err, "not found", "%s: access_request is not callable", stage)
	}

	off("off")
	require.Zero(t, r.count(`SELECT COUNT(*) FROM access_approvals`))
	require.Zero(t, r.count(`SELECT COUNT(*) FROM events WHERE kind LIKE 'access.%'`))

	// On in the console: the next call has access requests.
	r.setFences(true)
	listed := f7Listed(t, r.ctx, cli)
	ask, ok := listed[mcpserver.AccessRequestTool]
	require.True(t, ok, "access_request is listed")
	require.True(t, strings.HasPrefix(ask.Description, "Ask the owner for a confidential or sealed project. Present with read "+
		"grants on (isolation.requests, or the family_fences feature) on a server without peer_auth."), ask.Description)
	require.Contains(t, ask.InputSchema.Properties, "session", "the live words keep the session= handle")
	require.Contains(t, listed["tasks_update"].InputSchema.Properties, "reference")
	require.Len(t, listed, mcpserver.ToolCount-len(features.HiddenTools(f7Base))+1, "the default list and access_request")
	require.True(t, strings.HasPrefix(listed["session_start"].Description, catalogStart.Description+" With access requests on "+
		"(isolation.requests, or the family_fences feature), as on this server,"), listed["session_start"].Description)

	items, isErr := r.call(cli, "notes_read", map[string]any{"id": r.notes[f7Ledger]})
	require.True(t, isErr)
	text := strings.Join(items, "\n")
	require.Contains(t, text, "\nRemedy: move request R-", "from an open home, the refusal files a move and names it")
	require.NotContains(t, text, f7Ledger+" planted note")
	short := gShort.FindString(text)
	require.NotEmpty(t, short, text)
	require.Equal(t, 1, r.count(`SELECT COUNT(*) FROM access_approvals WHERE kind = 'move' AND status = 'pending' AND project_slug = ?`, f7Ledger))

	// The explicit ask finds the same request waiting.
	got := callJSON(t, r.ctx, cli, mcpserver.AccessRequestTool, map[string]any{"project": f7Ledger})
	require.Equal(t, short, got["short_id"])
	require.Equal(t, store.AccessKindMove, got["kind"])
	require.Equal(t, false, got["filed"])

	// Off again: every answer is the default one, and nothing more is filed.
	r.setFences(false)
	off("off again")
	require.Equal(t, 1, r.count(`SELECT COUNT(*) FROM access_approvals`), "the waiting request is kept, and nothing new filed")
}

// f7Norm drops what differs between two rigs from an answer: request short
// ids and ULIDs.
func f7Norm(s string) string {
	s = gShort.ReplaceAllString(s, "R-XXXX")
	return regexp.MustCompile(`[0-9A-HJKMNP-TV-Z]{26}`).ReplaceAllString(s, "<id>")
}

// The rebind FF8 found (an owner conversation homed in a fenced family's
// compartment binds to a plain member, then writes there) is held with
// family_fences on and isolation.requests off in the file exactly as with
// isolation.requests on: the same clearance rule judges the conversation by
// everything it holds, so session_start into the plain member binds nothing,
// and a write there is refused, word for word as the switch's own answers --
// each naming the one write grant the refusal files for the owner.
// With both off it is what doctor's warning says: the fences judge the
// session each call is bound to.
func TestFF7bRequests_CompartmentRebindHeldAsWithRequestsOn(t *testing.T) {
	type answer struct {
		start, write, after []string
		startErr, writeErr  bool
		afterErr            bool
	}
	run := func(t *testing.T, requests, fences bool) (answer, *f7Rig) {
		t.Helper()
		r := newF7Rig(t, requests, fences)
		cli := r.agent("cc/ff7b-vault", f7Vault)
		// The conversation reads its compartment, as its work does.
		callJSON(t, r.ctx, cli, "notes_read", map[string]any{"id": r.notes[f7Vault]})
		var a answer
		a.start, a.startErr = r.call(cli, "session_start", map[string]any{"project": f7App})
		a.write, a.writeErr = r.call(cli, "notes_create", map[string]any{"project": f7App, "title": "ff7b copied",
			"body": f7Vault + " planted note"})
		a.after, a.afterErr = r.call(cli, "notes_create", map[string]any{"title": "ff7b unscoped", "body": f7Vault + " planted note"})
		return a, r
	}
	norm := func(items []string) []string {
		out := make([]string, len(items))
		for i, s := range items {
			out[i] = f7Norm(s)
		}
		return out
	}

	withRequests, rr := run(t, true, true)
	withFences, rf := run(t, false, true)
	require.True(t, withRequests.startErr, "isolation.requests on: the rebind binds nothing: %v", withRequests.start)
	require.True(t, withRequests.writeErr, "isolation.requests on: the write is refused: %v", withRequests.write)
	require.True(t, strings.HasPrefix(withFences.start[0], "session_start: nothing was bound: project "+f7App+" is a plain member of "+
		"family "+f7Co+", and this conversation works in confidential project "+f7Vault+", a compartment of family "+f7Co+
		", which stays its home: it reads "+f7App+" already, and writes there only with the owner's grant\nRemedy: read-and-write "+
		"request R-"), withFences.start[0])
	require.Len(t, withFences.write, 1)
	rule, remedy, _ := strings.Cut(withFences.write[0], "\n")
	require.Equal(t, "notes_create: this session holds content from "+f7Vault+", family:"+f7Co+", so it writes "+
		"only into "+f7Vault+": a write into project "+f7App+" is refused", rule)
	require.True(t, strings.HasPrefix(remedy, "Remedy: read-and-write request "+gShort.FindString(withFences.start[0])+" is waiting"),
		"the write names the request session_start filed: %s", remedy)
	require.False(t, withFences.afterErr, "%v", withFences.after)
	require.Contains(t, withFences.after[0], `"project":"`+f7Vault+`"`, "an unscoped write stays at home")
	require.Equal(t, norm(withRequests.start), norm(withFences.start), "the rebind is answered as with isolation.requests on")
	require.Equal(t, norm(withRequests.write), norm(withFences.write), "the write is refused as with isolation.requests on")
	require.Equal(t, withRequests.afterErr, withFences.afterErr)
	require.Equal(t, norm(withRequests.after), norm(withFences.after), "an unscoped write lands where it would with isolation.requests on")
	for _, r := range []*f7Rig{rr, rf} {
		require.Zero(t, r.count(`SELECT COUNT(*) FROM notes_index WHERE project = ?`, f7App), "nothing landed in the plain member")
	}

	// Both off: the fences judge the binding, so the rebind and the write
	// go through (doctor's families warning names exactly this).
	bothOff, ro := run(t, false, false)
	require.False(t, bothOff.startErr, "%v", bothOff.start)
	require.False(t, bothOff.writeErr, "%v", bothOff.write)
	require.Equal(t, 1, ro.count(`SELECT COUNT(*) FROM notes_index WHERE project = ? AND title = 'ff7b copied'`, f7App))
}
