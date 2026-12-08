package mcp_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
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

// bwWeb is the second open project of the board's warrant tests, beside
// wrProject.
const bwWeb = "example-web"

// bwRig is WR2's warrant rig (newWarrantRig) with the message board on: the
// dispatcher (a restricted account) and the owner both request warrants of
// the executor's catalog, and each works in sessions of its own.
type bwRig struct {
	t   *testing.T
	ctx context.Context
	db  *sql.DB
	// dispatcher, owner and bare are the dispatcher's socket connection,
	// the owner's, and one that carries no peer_auth view at all.
	dispatcher, owner, bare *mcpclient.Client
	// sessions are the session ids by name: the dispatcher's d-app and
	// d-reader and the owner's o-app and o-reader in wrProject, the
	// dispatcher's d-web and d-web-reader and the owner's o-web and
	// o-web-reader in bwWeb. A session belongs to its account: each
	// principal posts to its own.
	sessions map[string]string
}

func newBoardWarrantRig(t *testing.T) *bwRig {
	t.Helper()
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for _, slug := range []string{wrProject, bwWeb} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}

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
		Requesters: []config.WarrantRequester{{Account: wrDispatcher, Catalogs: []string{wrExecutor}},
			{Account: config.WarrantOwnerRequester, Catalogs: []string{wrExecutor}}},
		Executors: []config.WarrantExecutor{{Account: wrExecAcct, Name: wrExecutor, Catalogs: []string{wrExecutor},
			ClearedFor: []string{wrProject, bwWeb}}},
		Tiers:    map[string]string{wrExecutor + "/create_change": config.WarrantTierAutomatic},
		MaxBatch: 20, PendingPerRequester: 20, RequestsPerHour: 60,
		DefaultTTL: config.Duration(24 * time.Hour), ExpiringLead: config.Duration(6 * time.Hour),
	}
	policy, err = policy.WithExecutors(wc.Executors, resolve)
	require.NoError(t, err)
	rec := events.NewRecorder(db)
	svc, err := warrants.New(warrants.Config{DB: db, Events: rec, Warrants: wc})
	require.NoError(t, err)

	h := mcpserver.New(mcpserver.Config{DB: db, Events: rec, APIKey: testKey, Warrants: svc,
		Features: config.Features{Warrants: true, MessageBoard: true}}).Handler()
	serve := func(view func() (access.View, bool)) string {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if v, ok := view(); ok {
				req = req.WithContext(access.WithView(req.Context(), v))
			}
			h.ServeHTTP(w, req)
		}))
		t.Cleanup(ts.Close)
		return ts.URL
	}
	peer := func(uid uint32) func() (access.View, bool) {
		return func() (access.View, bool) {
			v, ok := policy.PeerView(uid)
			require.True(t, ok)
			if uid == 502 {
				open, err := store.OpenProjectSlugs(context.Background(), db)
				require.NoError(t, err)
				v = v.WithOpenProjects(open)
			}
			return v, true
		}
	}
	owner := func() (access.View, bool) { return policy.OwnerView(), true }
	none := func() (access.View, bool) { return access.View{}, false }
	r := &bwRig{t: t, ctx: ctx, db: db, sessions: map[string]string{}}
	r.dispatcher = dialClient(t, ctx, serve(peer(502)), testKey)
	r.owner = dialClient(t, ctx, serve(owner), testKey)
	r.bare = dialClient(t, ctx, serve(none), testKey)
	executor := dialClient(t, ctx, serve(peer(503)), testKey)
	callJSON(t, ctx, executor, mcpserver.WarrantCatalogTool, map[string]any{"catalog": wrCatalog})

	dview, _ := peer(502)()
	for _, s := range []struct {
		name, project string
		ctx           context.Context
	}{
		{"d-app", wrProject, access.WithView(ctx, dview)}, {"d-reader", wrProject, access.WithView(ctx, dview)},
		{"d-web", bwWeb, access.WithView(ctx, dview)}, {"d-web-reader", bwWeb, access.WithView(ctx, dview)},
		{"o-app", wrProject, ctx}, {"o-reader", wrProject, ctx}, {"o-web", bwWeb, ctx}, {"o-web-reader", bwWeb, ctx},
	} {
		id, err := core.NewID()
		require.NoError(t, err)
		now := time.Now().UTC()
		require.NoError(t, store.CreateSession(s.ctx, db, core.Session{ID: id, Name: "sess/" + s.name,
			ProjectSlug: s.project, Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
		r.sessions[s.name] = id
	}
	return r
}

// request files a warrant through warrant_request, as cli from session, and
// returns its id.
func (r *bwRig) request(cli *mcpclient.Client, session string) string {
	r.t.Helper()
	res := callJSON(r.t, r.ctx, cli, mcpserver.WarrantRequestTool, map[string]any{
		"catalog": wrExecutor, "action": "create_change", "params": map[string]any{"title": "a change"},
		"target": map[string]any{"repo": "example/app"}, "objects": map[string]any{"head": "sha1:" + fmt.Sprintf("%040d", 1)},
		"justification": "ready", "session": r.sessions[session],
	})
	id, _ := res["id"].(string)
	require.NotEmpty(r.t, id)
	return id
}

// expiring is a warrant_expiring control naming warrant, from session to the
// session named to.
func (r *bwRig) expiring(from, to, warrant string) map[string]any {
	return map[string]any{"session": r.sessions[from], "to": "sess/" + to, "type": "control",
		"fields": map[string]any{"verb": "warrant_expiring", "warrant": warrant, "expires_at": "2026-12-09T00:00:00Z"}}
}

// bwUnseen is the refusal of a warrant the sender may not see.
func bwUnseen(id string) string {
	return "board_post: control/1 warrant_expiring's warrant (" + id + ") names no warrant this session can see"
}

// (a) Under peer_auth a warrant the sender's own principal requested, in a
// project the sender may read, is one a warrant_expiring control may name:
// the dispatcher's, from its session in the warrant's project, and the
// owner's likewise.
func TestBoardPost_WarrantExpiringNamesItsOwnPrincipalsWarrant(t *testing.T) {
	r := newBoardWarrantRig(t)
	mine := r.request(r.dispatcher, "d-app")
	out := callJSON(t, r.ctx, r.dispatcher, "board_post", r.expiring("d-app", "d-reader", mine))
	m, ok, err := store.BoardMessageByID(r.ctx, r.db, out["id"].(string))
	require.NoError(t, err)
	require.True(t, ok)
	require.Contains(t, m.Body, `"warrant":"`+mine+`"`)
	require.Equal(t, wrDispatcher, m.Sender.Account)

	owners := r.request(r.owner, "o-app")
	callJSON(t, r.ctx, r.owner, "board_post", r.expiring("o-app", "o-reader", owners))
}

// (b) A warrant another principal requested is refused, whichever way round:
// the owner names the dispatcher's, and the dispatcher the owner's, each from
// a session in the warrant's own project. Nothing is written.
func TestBoardPost_WarrantExpiringRefusesAnotherPrincipalsWarrant(t *testing.T) {
	r := newBoardWarrantRig(t)
	dispatchers := r.request(r.dispatcher, "d-app")
	owners := r.request(r.owner, "o-app")
	require.Equal(t, bwUnseen(dispatchers), bdRefused(t, r.owner, "board_post", r.expiring("o-app", "o-reader", dispatchers)))
	require.Equal(t, bwUnseen(owners), bdRefused(t, r.dispatcher, "board_post", r.expiring("d-app", "d-reader", owners)))
	require.Zero(t, bdCount(t, r.db, `SELECT COUNT(*) FROM board_messages`))
}

// (c) A warrant in a project the sender may not read is refused, though its
// own principal requested it: once the warrant's project is confidential,
// the owner's session in another project cannot read across its fence, and
// the dispatcher, for which the confidential project is closed, sees nothing
// of it from anywhere. The owner's session in the warrant's own project
// still may name it.
func TestBoardPost_WarrantExpiringRefusesAWarrantInAnUnreadableProject(t *testing.T) {
	r := newBoardWarrantRig(t)
	owners := r.request(r.owner, "o-app")
	dispatchers := r.request(r.dispatcher, "d-app")
	callJSON(t, r.ctx, r.owner, "board_post", r.expiring("o-web", "o-web-reader", owners))
	callJSON(t, r.ctx, r.dispatcher, "board_post", r.expiring("d-web", "d-web-reader", dispatchers))

	require.NoError(t, store.SetProjectIsolation(r.ctx, r.db, wrProject, core.IsolationConfidential))
	require.Equal(t, bwUnseen(owners), bdRefused(t, r.owner, "board_post", r.expiring("o-web", "o-web-reader", owners)))
	require.Equal(t, bwUnseen(dispatchers), bdRefused(t, r.dispatcher, "board_post",
		r.expiring("d-web", "d-web-reader", dispatchers)))
	callJSON(t, r.ctx, r.owner, "board_post", r.expiring("o-app", "o-reader", owners))
	require.Equal(t, 3, bdCount(t, r.db, `SELECT COUNT(*) FROM board_messages`))
}

// (d) Without peer_auth no principal is named, so no warrant id is one a
// warrant_expiring control may name, whoever requested it, from the
// warrant's project or another. (A connection with no peer_auth view reaches
// only the sessions of no restricted account: the owner's.)
func TestBoardPost_WarrantExpiringRefusesEveryWarrantWithoutPeerAuth(t *testing.T) {
	r := newBoardWarrantRig(t)
	dispatchers := r.request(r.dispatcher, "d-app")
	owners := r.request(r.owner, "o-app")
	for _, c := range []struct{ from, to, warrant string }{
		{"o-app", "o-reader", owners}, {"o-app", "o-reader", dispatchers},
		{"o-web", "o-web-reader", owners}, {"o-web", "o-web-reader", dispatchers},
	} {
		require.Equal(t, bwUnseen(c.warrant), bdRefused(t, r.bare, "board_post", r.expiring(c.from, c.to, c.warrant)),
			"%s naming %s", c.from, c.warrant)
	}
	require.Zero(t, bdCount(t, r.db, `SELECT COUNT(*) FROM board_messages`))
}
