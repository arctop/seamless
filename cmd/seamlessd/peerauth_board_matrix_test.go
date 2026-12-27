package main

// The message board end to end under peer_auth (plan
// family-fences-board-warrants, MB6): one daemon -- the real MCP server and
// hooks, wired as serve wires them, behind the real peer handler -- with test
// agents in two restricted accounts and the owner's, each on the socket under
// its own uid. Every edge class store.BoardEdge gives (free, typed, control,
// status, none) is driven across two accounts, allowed and refused; each
// allowed message reaches its recipient at its next tool call, once, and a
// refused one nowhere; a waiter is woken by the count a seam call is answered
// with; each limit refuses in its own words and records its reason; and with
// the feature off the daemon behaves exactly as it does without a board.
//
// The agents:
//
//	agent  _example_agent, a family-shaped restricted account (family
//	       example-co, no chain: its plain members only), in example-co-app
//	peer   _example_peer, a bare restricted account, in example-open
//	peer2  _example_peer's second session, in example-open
//	owner  the owner's account: example-co-web (plain), example-co-vault (a
//	       confidential compartment), example-co-safe (a sealed one),
//	       example-open, and example-conf (a standalone confidential project)
//
// The one-account edges, each of design note MB1's table, are
// internal/mcp's TestBoardEdge_*; this matrix is their run across accounts
// through the transport, the hooks and the waits.

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/hooks"
	"github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/mcp/mcpversion"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

const (
	bmOpen  = "example-open"
	bmApp   = "example-co-app"   // plain member of example-co
	bmWeb   = "example-co-web"   // plain member of example-co
	bmVault = "example-co-vault" // confidential compartment of example-co
	bmSafe  = "example-co-safe"  // sealed compartment of example-co
	bmConf  = "example-conf"     // standalone confidential

	// The agents' processes, one per session.
	bmAgentProc = "8100.81000" // _example_agent, in example-co-app
	bmPeerProc  = "8300.83000" // _example_peer, in example-open
	bmPeer2Proc = "8310.83100" // _example_peer's second session, in example-open
	bmWebProc   = "8400.84000" // the owner, in example-co-web
	bmVaultProc = "8410.84100" // the owner, in example-co-vault
	bmSafeProc  = "8420.84200" // the owner, in example-co-safe
	bmOpenProc  = "8430.84300" // the owner, in example-open
	bmConfProc  = "8440.84400" // the owner, in example-conf
)

// bmRig is a board daemon (bdDaemon's sockets) with the fixture's sessions
// started and their connections dialed.
type bmRig struct {
	*bdDaemon
	sess    map[string]core.Session
	clients map[string]*mcpclient.Client
}

// bmAgents are the fixture's agents: the socket each dials, its process and
// the directory its session starts in.
var bmAgents = map[string]struct{ socket, proc, cwd string }{
	"agent": {"agent", bmAgentProc, "/work/app"},
	"peer":  {"peer", bmPeerProc, "/work/open"},
	"peer2": {"peer", bmPeer2Proc, "/work/open"},
	"web":   {"owner", bmWebProc, "/work/web"},
	"vault": {"owner", bmVaultProc, "/work/vault"},
	"safe":  {"owner", bmSafeProc, "/work/safe"},
	"open":  {"owner", bmOpenProc, "/work/open"},
	"conf":  {"owner", bmConfProc, "/work/conf"},
}

// newBMRig builds the daemon with feats as the file's features and board as
// its limits, and starts every agent's session through its SessionStart hook.
func newBMRig(t *testing.T, feats config.Features, board config.Board) *bmRig {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, store.AdoptLocalHost(ctx, db, paHost))
	for slug, iso := range map[string]core.Isolation{bmOpen: core.IsolationOpen, bmApp: core.IsolationOpen,
		bmWeb: core.IsolationOpen, bmVault: core.IsolationConfidential, bmSafe: core.IsolationSealed,
		bmConf: core.IsolationConfidential} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		if iso != core.IsolationOpen {
			require.NoError(t, store.SetProjectIsolation(ctx, db, slug, iso))
		}
	}
	fence := store.FamilyChange{Kind: store.FamilyChangeFence, Family: "example-co", Level: core.IsolationConfidential,
		Members: []string{bmApp, bmWeb, bmVault, bmSafe}}
	p, err := store.PreviewFamilyChange(ctx, db, fence, time.Now())
	require.NoError(t, err)
	_, err = store.ApplyFamilyChange(ctx, db, fence, store.FamilyDecision{Hash: p.Hash, Proof: store.FamilyProofConfirm,
		DecidedBy: store.FamilyDecidedByOwner}, time.Now())
	require.NoError(t, err)
	for path, slug := range map[string]string{"/work/open": bmOpen, "/work/app": bmApp, "/work/web": bmWeb,
		"/work/vault": bmVault, "/work/safe": bmSafe, "/work/conf": bmConf} {
		require.NoError(t, store.AddRepoMapping(ctx, db, path, slug))
	}

	cfg := raPolicy()
	cfg.Restricted = []config.RestrictedAccount{{Account: raAccount, Family: "example-co"}, {Account: raPeerAccount}}
	policy, err := access.New(cfg, raResolve)
	require.NoError(t, err)
	mgr, err := files.NewManager(dir, db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	ret := retrieve.New(db, nil, config.Defaults().Budgets, nil)
	ret.SetBodyReader(mgr.Store())
	rec := events.NewRecorder(db)
	mcpSrv := mcp.New(mcp.Config{DB: db, Files: mgr, Retrieve: ret, Events: rec, APIKey: raKey, LocalHost: paHost,
		Features: feats, Board: board})
	hooksH := hooks.NewHandler(hooks.Config{RecordsFirst: true, DB: db, Retrieve: ret, Events: rec, Files: mgr, APIKey: raKey,
		LocalHost: paHost, Features: feats, Timeout: paHookTimeout, ToolRulesTimeout: paHookTimeout, BoardMessages: mcpSrv.BoardHookDelivery})
	mux := daemonRoutes{healthz: http.NotFoundHandler(), mcp: mcpSrv.Handler(), a2a: http.NotFoundHandler(),
		agentCard: http.NotFoundHandler(), hooks: hooksH, console: bdNoRoutes{}}.mux()
	leases := storeLeasesWith(db, feats)
	socket := func(uid uint32) *httptest.Server {
		logger := slog.New(slog.NewTextHandler(io.Discard, nil))
		h := injectPeer(uid, peerHandler(policy, leases, logger, mux))
		if uid == raUIDAgent {
			// Its entry is family-shaped, so its sessions are its process
			// trees': the kernel's chain says which, not what the client names.
			h = injectNamedTree(uid, peerHandler(policy, leases, logger, mux))
		}
		srv := httptest.NewServer(h)
		t.Cleanup(func() { closeServer(srv) })
		return srv
	}
	r := &bmRig{bdDaemon: &bdDaemon{db: db, agent: socket(raUIDAgent), peer: socket(raUIDPeer), owner: socket(raUIDOwner)},
		sess: map[string]core.Session{}, clients: map[string]*mcpclient.Client{}}
	for name, a := range bmAgents {
		r.start(t, r.base(name), a.proc, "bm-"+name, a.cwd)
		r.sess[name] = r.session(t, a.proc)
	}
	require.Equal(t, raAccount, r.sess["agent"].Account)
	require.Equal(t, bmApp, r.sess["agent"].ProjectSlug)
	require.Equal(t, raPeerAccount, r.sess["peer"].Account)
	require.Equal(t, bmVault, r.sess["vault"].ProjectSlug)
	require.Empty(t, r.sess["vault"].Account, "the owner's account")
	return r
}

// injectNamedTree is injectPeer with a process tree: a call of the agent
// process the request names, as the kernel reports a seam an agent runs.
func injectNamedTree(uid uint32, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cred := peerCred{uid: uid}
		named := cmp.Or(r.Header.Get(mcp.AgentProcessHeader), r.URL.Query().Get("agent_process"))
		var pid int32
		var start uint64
		if _, err := fmt.Sscanf(named, "%d.%d", &pid, &start); err == nil {
			const boot = "bmboot"
			cred.chain = func() ([]access.ChainHop, error) {
				return []access.ChainHop{{Token: access.ProcessToken{PID: pid + 1, Version: start + 1, Boot: boot}},
					{Token: access.ProcessToken{PID: pid, Version: start, Boot: boot}}}, nil
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), peerCredKey{}, cred)))
	})
}

// base is the socket name's agent dials.
func (r *bmRig) base(name string) string {
	switch bmAgents[name].socket {
	case "agent":
		return r.agent.URL
	case "peer":
		return r.peer.URL
	}
	return r.owner.URL
}

// as is name's MCP connection, bound to its session by its process.
func (r *bmRig) as(t *testing.T, name string) *mcpclient.Client {
	t.Helper()
	if cli, ok := r.clients[name]; ok {
		return cli
	}
	cli := bdDial(t, r.base(name), bmAgents[name].proc)
	r.clients[name] = cli
	return cli
}

// seamCLI is a connection that names itself as the seam CLI does, from
// name's socket and bound to its session by its process, as the seam a
// waiting agent runs in its shell is.
func (r *bmRig) seamCLI(t *testing.T, name string) *mcpclient.Client {
	t.Helper()
	ctx := context.Background()
	cli, err := mcpclient.NewStreamableHttpClient(r.base(name)+"/api/mcp", transport.WithHTTPHeaders(map[string]string{
		mcp.AgentProcessHeader: bmAgents[name].proc, mcp.HostHeader: paHost}))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	require.NoError(t, cli.Start(ctx))
	var init mcpgo.InitializeRequest
	init.Params.ProtocolVersion = mcpversion.Client
	init.Params.ClientInfo = mcpgo.Implementation{Name: "seam-cli", Version: "0"}
	_, err = cli.Initialize(ctx, init)
	require.NoError(t, err)
	return cli
}

// bmOK calls a tool that must succeed and decodes its answer: the first text
// item, before any notice or message the call carries after it.
func bmOK(t *testing.T, cli *mcpclient.Client, name string, args map[string]any) map[string]any {
	t.Helper()
	res, err := cli.CallTool(context.Background(), mcpgo.CallToolRequest{Params: mcpgo.CallToolParams{Name: name, Arguments: args}})
	require.NoError(t, err)
	require.NotEmpty(t, res.Content)
	first, ok := res.Content[0].(mcpgo.TextContent)
	require.True(t, ok)
	require.False(t, res.IsError, "%s failed: %s", name, first.Text)
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(first.Text), &out), "%s: %s", name, first.Text)
	return out
}

// bmMessages counts the board's messages.
func bmMessages(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM board_messages`).Scan(&n))
	return n
}

// bmTypes are the three message types, and bmPost one valid post of each.
var bmTypes = []string{"text", "control", "status"}

func bmPost(to, typ string) map[string]any {
	switch typ {
	case "control":
		return map[string]any{"to": to, "type": "control", "fields": map[string]any{"verb": "pause", "reason": "budget"}}
	case "status":
		return map[string]any{"to": to, "type": "status", "fields": map[string]any{"state": "working", "reason": "none"}}
	}
	return map[string]any{"to": to, "text": "the integration build is green"}
}

// edge drives from's posts into channel (whose only other member is to) and
// requires that exactly the types in pass go: each one reaches to at its next
// tool call, once, as a block of its type from from's account, and every
// other type is refused in the words of its reason (a type refusal: a
// channel's edge here is never none, or from could not have joined it), with
// nothing written and nothing delivered.
func (r *bmRig) edge(t *testing.T, from, to, channel string, pass ...string) {
	t.Helper()
	account := r.sess[from].Account
	if account == "" {
		account = "an agent in the owner's account"
	}
	for _, typ := range bmTypes {
		before := bmMessages(t, r.db)
		text, refused := paCall(t, r.as(t, from), "board_post", bmPost("channel:"+channel, typ))
		var blocks []string
		if !refused || len(pass) > 0 {
			blocks = bdBlocks(t, r.as(t, to), "project_list", nil)
		}
		if !containsStr(pass, typ) {
			require.True(t, refused, "%s -> %s: %s must be refused: %s", from, to, typ, text)
			require.Equal(t, before, bmMessages(t, r.db), "a refusal writes nothing")
			require.Contains(t, text, "channel:"+channel+" takes only typed ", "%s -> %s: %s", from, to, typ)
			require.Empty(t, blocks, "%s -> %s: a refused %s delivers nothing", from, to, typ)
			continue
		}
		require.False(t, refused, "%s -> %s: %s must pass: %s", from, to, typ, text)
		require.Len(t, blocks, 1, "%s -> %s: %s reaches its recipient at its next tool call", from, to, typ)
		schema := typ
		if typ != "text" {
			schema += "/1"
		}
		require.Contains(t, blocks[0], `from="agent" account="`+account+`"`, blocks[0])
		require.Contains(t, blocks[0], `type="`+schema+`" to="channel `+channel+`"`, blocks[0])
		require.Empty(t, bdBlocks(t, r.as(t, to), "project_list", nil), "%s -> %s: %s once", from, to, typ)
	}
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// channel opens name from opener's session and joins each member to it.
func (r *bmRig) channel(t *testing.T, name, opener string, members ...string) {
	t.Helper()
	bmOK(t, r.as(t, opener), "board_channel", map[string]any{"action": "open", "name": name})
	for _, m := range members {
		bmOK(t, r.as(t, m), "board_channel", map[string]any{"action": "join", "name": name})
	}
}

// refusedEvents counts the board.refused events whose reason is reason.
func (r *bmRig) refusedEvents(t *testing.T, reason string) int {
	t.Helper()
	var n int
	require.NoError(t, r.db.QueryRow(`SELECT COUNT(*) FROM events WHERE kind = ? AND json_extract(payload, '$.reason') = ?`,
		string(core.EventBoardRefused), reason).Scan(&n))
	return n
}

// Every edge class across two accounts, allowed and refused, each allowed
// message delivered at the recipient's next tool call and once.
func TestBoardMatrix_EveryEdgeAcrossAccounts(t *testing.T) {
	r := newBMRig(t, config.Features{MessageBoard: true, FamilyFences: true}, config.Board{})

	// Free: plain to plain in one family, the restricted account and the
	// owner's both ways; open to open, the bare account and the owner's.
	r.channel(t, "m-co", "agent", "web")
	r.edge(t, "agent", "web", "m-co", bmTypes...)
	r.edge(t, "web", "agent", "m-co", bmTypes...)
	r.channel(t, "m-open", "peer", "open")
	r.edge(t, "peer", "open", "m-open", bmTypes...)
	r.edge(t, "open", "peer", "m-open", bmTypes...)

	// Control in, status out: a plain member and a confidential compartment
	// of its family, across the two accounts.
	r.channel(t, "m-vault", "agent", "vault")
	r.edge(t, "agent", "vault", "m-vault", "control")
	r.edge(t, "vault", "agent", "m-vault", "status")
	// A sealed compartment reads nothing outside it, so a channel homed on
	// the plain side is no channel to its session, and another account's
	// session cannot name it: across accounts it is reached by nothing.
	require.Contains(t, paRefusedText(t, r.as(t, "safe"), "board_channel", map[string]any{"action": "join", "name": "m-vault"}),
		`no channel "m-vault"`)

	// Typed: the owner's open-project session whose conversation also worked
	// in a confidential project sends typed messages only; the bare account's
	// text still reaches it (the recipient's holdings are its own affair).
	now := time.Now().UTC().Add(-time.Minute)
	held, err := core.NewID()
	require.NoError(t, err)
	open := r.sess["open"]
	require.NoError(t, store.CreateSession(context.Background(), r.db, core.Session{ID: held, Name: "bm-open-in-conf",
		ProjectSlug: bmConf, Status: core.SessionCompleted, ExternalSessionID: open.ExternalSessionID,
		ExternalClient: open.ExternalClient, CreatedAt: now, UpdatedAt: now}))
	r.edge(t, "open", "peer", "m-open", "control", "status")
	r.edge(t, "peer", "open", "m-open", bmTypes...)
	text := paRefusedText(t, r.as(t, "open"), "board_post", bmPost("channel:m-open", "text"))
	require.Contains(t, text, "this conversation holds content that may not be written where it goes")

	// None: a session across a fence from a channel's project cannot join it
	// -- the owner's standalone confidential project into the bare account's
	// open channel, a plain member out of its family into it -- and posts
	// nothing there; the restricted account sees no channel homed where it
	// cannot read.
	for _, who := range []string{"conf", "web"} {
		require.Contains(t, paRefusedText(t, r.as(t, who), "board_channel", map[string]any{"action": "join", "name": "m-open"}),
			"this session may not join channel m-open: it works on the other side of a fence from the channel's project")
	}
	require.Contains(t, paRefusedText(t, r.as(t, "conf"), "board_post", bmPost("channel:m-open", "control")), "m-open")
	require.Contains(t, paRefusedText(t, r.as(t, "peer"), "board_channel", map[string]any{"action": "join", "name": "m-co"}),
		"m-co")
	list := bmOK(t, r.as(t, "peer"), "board_channel", map[string]any{"action": "list"})
	for _, c := range list["channels"].([]any) {
		require.Equal(t, "m-open", c.(map[string]any)["name"], "the bare account sees only the channel homed where it reads")
	}
	// Another account's session by name is no session at all, whatever the
	// edge between them would be.
	missing := paRefusedText(t, r.as(t, "agent"), "board_post", map[string]any{"to": "cc/nobody-here", "text": "x"})
	for _, ref := range []string{r.sess["web"].Name, r.sess["web"].ID, r.sess["vault"].Name} {
		got := paRefusedText(t, r.as(t, "agent"), "board_post", map[string]any{"to": ref, "text": "x"})
		require.Equal(t, strings.ReplaceAll(missing, "cc/nobody-here", ref), got, "%s answers as a missing session", ref)
	}
	require.Positive(t, r.refusedEvents(t, "fence"), "a fence refusal is recorded")
	require.Positive(t, r.refusedEvents(t, "type"), "a type refusal is recorded")

	// A reply crosses the accounts back, judged afresh: the compartment's
	// session answers the control message it was sent with a status ack,
	// and could not answer in text.
	post := bmOK(t, r.as(t, "agent"), "board_post", bmPost("channel:m-vault", "control"))
	id, _ := post["id"].(string)
	require.Len(t, bdBlocks(t, r.as(t, "vault"), "project_list", nil), 1)
	bmOK(t, r.as(t, "vault"), "board_post", map[string]any{"reply_to": id, "type": "status",
		"fields": map[string]any{"state": "ack", "reason": "control_received"}})
	blocks := bdBlocks(t, r.as(t, "agent"), "project_list", nil)
	require.Len(t, blocks, 1)
	require.Contains(t, blocks[0], `account="an agent in the owner's account" session="hidden" type="status/1" to="you"`)
	require.Contains(t, blocks[0], "reply_to: "+id)
	require.Contains(t, paRefusedText(t, r.as(t, "vault"), "board_post", map[string]any{"reply_to": id, "text": "done"}),
		"takes only typed status messages")

	// The prompt delivers too: the next prompt of the restricted account's
	// conversation leads with the waiting message, and its tool call after
	// it carries nothing.
	bmOK(t, r.as(t, "web"), "board_post", bmPost("channel:m-co", "text"))
	ac := r.prompt(t, r.agent.URL, bmAgentProc, "bm-agent", "/work/app")
	require.Contains(t, ac, `<seam-message id="`)
	require.Contains(t, ac, `account="an agent in the owner's account" session="hidden" type="text" to="channel m-co"`)
	require.Empty(t, bdBlocks(t, r.as(t, "agent"), "project_list", nil))

	for name, s := range r.sess {
		n, err := store.PendingBoardCount(context.Background(), r.db, s.ID)
		require.NoError(t, err)
		require.Zero(t, n, "%s has nothing left waiting", name)
	}
}

// A waiter is woken: the seam a waiting agent runs answers each poll with how
// many messages wait for its session -- under the notices' key, so seam task
// wait --until notice wakes, and under the messages' own, so seam board wait
// does -- and takes none of them; the agent's next tool call carries them.
func TestBoardMatrix_AMessageFromAnotherAccountWakesAWaiter(t *testing.T) {
	r := newBMRig(t, config.Features{MessageBoard: true, FamilyFences: true}, config.Board{})
	ctx := context.Background()
	now := time.Now().UTC()
	task := "01KBM00000000000000000TSK1"
	require.NoError(t, store.CreateTask(ctx, r.db, core.Task{ID: task, ProjectSlug: bmApp, Title: "the work",
		Status: core.TaskOpen, CreatedAt: now, UpdatedAt: now}))
	r.channel(t, "m-co", "agent", "web")
	waiter := r.seamCLI(t, "agent")
	poll := func(tool string, args map[string]any) (notices, messages any) {
		t.Helper()
		res, err := waiter.CallTool(ctx, mcpgo.CallToolRequest{Params: mcpgo.CallToolParams{Name: tool, Arguments: args}})
		require.NoError(t, err)
		require.False(t, res.IsError)
		if res.Meta == nil {
			return nil, nil
		}
		return res.Meta.AdditionalFields[mcp.PendingNoticesMetaKey], res.Meta.AdditionalFields[mcp.PendingMessagesMetaKey]
	}
	boardWait := map[string]any{"sent": true, "limit": 1} // seam board wait's ask
	taskWait := map[string]any{"id": task}                // seam task wait's ask
	n, m := poll("board_read", boardWait)
	require.Nil(t, n, "nothing waits: no wake")
	require.Nil(t, m)

	bmOK(t, r.as(t, "web"), "board_post", bmPost("channel:m-co", "status"))
	for range 2 {
		n, m = poll("board_read", boardWait)
		require.EqualValues(t, 1, n, "seam task wait --until notice wakes")
		require.EqualValues(t, 1, m, "seam board wait wakes")
		n, _ = poll("tasks_list", taskWait)
		require.EqualValues(t, 1, n)
	}
	pending, err := store.PendingBoardCount(ctx, r.db, r.sess["agent"].ID)
	require.NoError(t, err)
	require.Equal(t, 1, pending, "the waiter took nothing")
	blocks := bdBlocks(t, r.as(t, "agent"), "project_list", nil)
	require.Len(t, blocks, 1, "the agent's next tool call carries it")
	require.Contains(t, blocks[0], `type="status/1"`)
	n, _ = poll("board_read", boardWait)
	require.Nil(t, n, "taken: the next poll counts nothing")
}

// Each limit refuses in its own words, records its reason, and writes nothing
// -- the rates per session and per account, the sizes (text, typed and refs),
// the pending cap (a direct post refused, a full channel member skipped and
// told once), and the channel's member cap -- across the accounts.
func TestBoardMatrix_EachLimit(t *testing.T) {
	t.Run("rates", func(t *testing.T) {
		r := newBMRig(t, config.Features{MessageBoard: true, FamilyFences: true},
			config.Board{RatePerSession: 3, RatePerAccount: 4, RateWindow: config.Duration(time.Hour)})
		r.channel(t, "m-open", "peer", "peer2", "open")
		for range 3 {
			bmOK(t, r.as(t, "peer"), "board_post", bmPost("channel:m-open", "text"))
		}
		before := bmMessages(t, r.db)
		got := paRefusedText(t, r.as(t, "peer"), "board_post", bmPost("channel:m-open", "text"))
		require.Contains(t, got, "this session posted 3 messages in the last 1h, the most the board takes")
		bmOK(t, r.as(t, "peer2"), "board_post", bmPost("channel:m-open", "status"))
		got = paRefusedText(t, r.as(t, "peer2"), "board_post", bmPost("channel:m-open", "status"))
		require.Contains(t, got, "this account's sessions posted 4 messages in the last 1h, the most the board takes from one account")
		require.Equal(t, before+1, bmMessages(t, r.db))
		// Another account's rate is its own.
		bmOK(t, r.as(t, "open"), "board_post", bmPost("channel:m-open", "text"))
		require.Equal(t, 2, r.refusedEvents(t, "rate"), "each refused sender session's refusal is recorded")
		paRefusedText(t, r.as(t, "peer"), "board_post", bmPost("channel:m-open", "text"))
		require.Equal(t, 2, r.refusedEvents(t, "rate"), "a refusal within 10 seconds of its sender's last is coalesced")
	})

	t.Run("sizes and pending", func(t *testing.T) {
		r := newBMRig(t, config.Features{MessageBoard: true, FamilyFences: true},
			config.Board{MaxTextBytes: 32, MaxTypedBytes: 1024, MaxRefs: 1, MaxPending: 2})
		r.channel(t, "m-open", "peer", "open", "peer2")

		before := bmMessages(t, r.db)
		got := paRefusedText(t, r.as(t, "peer"), "board_post", map[string]any{"to": "channel:m-open",
			"text": strings.Repeat("x", 33)})
		require.Contains(t, got, "33 bytes")
		require.Contains(t, got, "put the rest in a note and add its id to refs")
		ctx := context.Background()
		now := time.Now().UTC()
		var refs []any
		for _, id := range []string{"01KBM0000000000000000TASK1", "01KBM0000000000000000TASK2"} {
			require.NoError(t, store.CreateTask(ctx, r.db, core.Task{ID: id, ProjectSlug: bmOpen, Title: "a step",
				Status: core.TaskOpen, CreatedAt: now, UpdatedAt: now}))
			refs = append(refs, id)
		}
		got = paRefusedText(t, r.as(t, "peer"), "board_post", map[string]any{"to": "channel:m-open", "text": "see",
			"refs": refs})
		require.Contains(t, got, "refs names 2 items, at most 1")
		require.Equal(t, before, bmMessages(t, r.db))
		require.Equal(t, 1, r.refusedEvents(t, "size"), "coalesced: the second size refusal counts as suppressed")

		// A typed message's canonical form has its own cap.
		typed := newBMRig(t, config.Features{MessageBoard: true, FamilyFences: true}, config.Board{MaxTypedBytes: 40})
		typed.channel(t, "m-open", "peer", "open")
		got = paRefusedText(t, typed.as(t, "peer"), "board_post", bmPost("channel:m-open", "control"))
		require.Contains(t, got, "more than the 40 a typed message holds")
		require.Zero(t, bmMessages(t, typed.db))
		require.Equal(t, 1, typed.refusedEvents(t, "size"))

		// The pending cap: peer2 never reads, so after two posts it is full.
		// A third channel post still reaches the owner's session, skips
		// peer2 and tells it once; a direct post to it is refused.
		bmOK(t, r.as(t, "peer"), "board_post", bmPost("channel:m-open", "text"))
		bmOK(t, r.as(t, "peer"), "board_post", bmPost("channel:m-open", "status"))
		out := bmOK(t, r.as(t, "open"), "board_post", bmPost("channel:m-open", "control"))
		require.EqualValues(t, 1, out["dropped"], "the full member is skipped")
		require.EqualValues(t, 1, out["recipients"], "and the one with room handed it")
		got = paRefusedText(t, r.as(t, "peer"), "board_post", map[string]any{"to": r.sess["peer2"].Name, "text": "x"})
		require.Contains(t, got, "already has 2 messages waiting")
		require.Equal(t, 1, r.refusedEvents(t, "pending"))
		res, err := r.as(t, "peer2").CallTool(ctx, mcpgo.CallToolRequest{Params: mcpgo.CallToolParams{Name: "project_list"}})
		require.NoError(t, err)
		var extras []string
		for _, c := range res.Content[1:] {
			extras = append(extras, c.(mcpgo.TextContent).Text)
		}
		joined := strings.Join(extras, "\n")
		require.Equal(t, 2, strings.Count(joined, "<seam-message "), "its two waiting messages")
		require.Contains(t, joined, "channel m-open", "and the post it missed, said once")
		require.Contains(t, joined, "1 post")

	})

	t.Run("members", func(t *testing.T) {
		r := newBMRig(t, config.Features{MessageBoard: true, FamilyFences: true}, config.Board{MaxChannelMembers: 2})
		r.channel(t, "m-open", "peer", "open")
		got := paRefusedText(t, r.as(t, "peer2"), "board_channel", map[string]any{"action": "join", "name": "m-open"})
		require.Contains(t, got, "m-open")
		require.Contains(t, got, "2 members")
		require.Equal(t, 1, r.refusedEvents(t, "members"))
		var members int
		require.NoError(t, r.db.QueryRow(`SELECT COUNT(*) FROM board_members`).Scan(&members))
		require.Equal(t, 2, members, "the refused join added nothing")
	})
}

// With the feature off, the daemon is exactly the one without a board: no
// board tool is listed or callable (and no session_tell, which is gone), a
// message already stored is shown to no one at a tool call or a prompt, and a
// seam call's answer counts nothing.
func TestBoardMatrix_FeatureOffIsTodaysBehavior(t *testing.T) {
	r := newBMRig(t, config.Features{FamilyFences: true}, config.Board{})
	ctx := context.Background()
	_, err := store.PostBoardMessage(ctx, r.db, store.BoardMessage{CreatedAt: time.Now().UTC(),
		Sender: store.BoardSender{Session: r.sess["web"].ID, Project: bmWeb}, ToKind: store.BoardToSession,
		ToSession: r.sess["agent"].ID, Type: store.BoardText, Body: "stored before the switch went off"})
	require.NoError(t, err)

	for _, name := range []string{"agent", "peer", "web"} {
		tools, err := r.as(t, name).ListTools(ctx, mcpgo.ListToolsRequest{})
		require.NoError(t, err)
		for _, tool := range tools.Tools {
			require.False(t, strings.HasPrefix(tool.Name, "board_"), "%s lists %s", name, tool.Name)
			require.NotEqual(t, "session_tell", tool.Name)
		}
		for _, tool := range []string{"board_post", "board_read", "board_channel", "session_tell"} {
			res, err := r.as(t, name).CallTool(ctx, mcpgo.CallToolRequest{Params: mcpgo.CallToolParams{Name: tool,
				Arguments: map[string]any{"to": "channel:m", "text": "x", "action": "list"}}})
			if err == nil {
				require.True(t, res.IsError, "%s: %s is no tool", name, tool)
			}
		}
	}
	require.Empty(t, bdBlocks(t, r.as(t, "agent"), "project_list", nil))
	require.NotContains(t, r.prompt(t, r.agent.URL, bmAgentProc, "bm-agent", "/work/app"), "<seam-message")
	res, err := r.seamCLI(t, "agent").CallTool(ctx, mcpgo.CallToolRequest{Params: mcpgo.CallToolParams{Name: "project_list"}})
	require.NoError(t, err)
	require.NotNil(t, res.Meta)
	require.Equal(t, map[string]any{mcp.SeamCLIMetaKey: true}, res.Meta.AdditionalFields, "no count while off")
	n, err := store.PendingBoardCount(ctx, r.db, r.sess["agent"].ID)
	require.NoError(t, err)
	require.Equal(t, 1, n, "off delivers nothing and deletes nothing")
	var events int
	require.NoError(t, r.db.QueryRow(`SELECT COUNT(*) FROM events WHERE kind LIKE 'board.%'`).Scan(&events))
	require.Zero(t, events, "and records nothing")
}
