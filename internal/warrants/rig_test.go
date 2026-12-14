package warrants

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/warrant"
)

// The rig's principals: the owner (uid 501), a requester account (502), a
// restricted account no requester entry lists (504) and the executor (503).
const (
	rigDispatcher = "_example_dispatcher"
	rigOther      = "_example_other"
	rigExecAcct   = "_example_executor"
	rigGuardAcct  = "_example_guard" // a filing executor's account (filing_test.go)
	rigExecutor   = "example-code-host"
	rigCatalog    = "example-code-host"
	rigProject    = "example-app"
	rigFenced     = "example-legal"
)

// rigCatalogDoc is the executor's catalog: create_change may run unsigned
// (automatic) and is batchable; merge_change takes a passkey or an SSHSIG;
// publish_release an SSHSIG only; work_scope is a scope action.
func rigCatalogDoc(description string) []byte {
	return []byte(`{"type":"seamless.warrant-catalog/1","name":"example-code-host","executor":"example-code-host",
"description":"` + description + `","actions":[
{"name":"create_change","kind":"action","title":"Open a change request","description":"Opens a change.",
 "params":{"type":"object","additionalProperties":false,"properties":{"title":{"type":"string","maxLength":200},"draft":{"type":"boolean"}},"required":["title"]},
 "target":["repo"],"objects":["head","base"],"preconditions":[{"id":"head_unchanged","description":"head is still the signed commit"}],
 "tiers":["automatic","passkey","sshsig"],"batchable":true,"max_ttl_s":86400},
{"name":"merge_change","kind":"action","title":"Merge a change request","description":"Merges a change.",
 "params":{"type":"object","additionalProperties":false,"properties":{"method":{"type":"string","enum":["merge","squash"],"maxLength":8}},"required":["method"]},
 "target":["repo","change"],"objects":["head"],"preconditions":[{"id":"checks_green","description":"every required check passed"}],
 "tiers":["passkey","sshsig"],"batchable":false,"max_ttl_s":86400},
{"name":"publish_release","kind":"action","title":"Publish a release","description":"Publishes a release.",
 "params":{"type":"object","additionalProperties":false,"properties":{"version":{"type":"string","maxLength":32}},"required":["version"]},
 "target":["repo"],"objects":["commit"],"preconditions":[],
 "tiers":["sshsig"],"batchable":true,"max_ttl_s":86400},
{"name":"work_scope","kind":"scope","title":"Work in a scope","description":"Lets accounts start sessions.",
 "params":{"type":"object","additionalProperties":false,"properties":{}},
 "target":[],"objects":[],"preconditions":[],"tiers":["passkey"],"batchable":false,"max_ttl_s":172800}
]}`)
}

const (
	rigHead = "sha1:1111111111111111111111111111111111111111"
	rigBase = "sha1:2222222222222222222222222222222222222222"
)

type rig struct {
	t       *testing.T
	ctx     context.Context
	db      *sql.DB
	svc     *Service
	cfg     config.Warrants
	policy  *access.Policy
	clock   *rigClock
	session string // the dispatcher's session, home rigProject
	fenced  string // the dispatcher's session homed in a confidential project
	owner   string // the owner's session
}

type rigClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *rigClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *rigClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func rigWarrantsConfig() config.Warrants {
	return config.Warrants{
		Requesters: []config.WarrantRequester{
			{Account: rigDispatcher, Catalogs: []string{rigCatalog}},
			{Account: config.WarrantOwnerRequester, Catalogs: []string{rigCatalog}},
		},
		Executors: []config.WarrantExecutor{{Account: rigExecAcct, Name: rigExecutor, Catalogs: []string{rigCatalog},
			ClearedFor: []string{rigProject}}},
		Tiers:               map[string]string{rigCatalog + "/create_change": config.WarrantTierAutomatic},
		MaxBatch:            config.DefaultWarrantMaxBatch,
		PendingPerRequester: config.DefaultWarrantPendingPerRequester,
		RequestsPerHour:     config.DefaultWarrantRequestsPerHour,
		DefaultTTL:          config.Duration(config.DefaultWarrantTTL),
		ExpiringLead:        config.Duration(config.DefaultWarrantExpiringLead),
	}
}

func newRig(t *testing.T, mutate ...func(*config.Warrants)) *rig {
	t.Helper()
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for _, slug := range []string{rigProject, rigFenced} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	require.NoError(t, store.SetProjectIsolation(ctx, db, rigFenced, core.IsolationConfidential))

	accounts := map[string]access.Account{
		"owner":       {UID: 501, Name: "owner", Home: "/home/owner"},
		rigDispatcher: {UID: 502, Name: rigDispatcher, Home: "/home/d"},
		rigExecAcct:   {UID: 503, Name: rigExecAcct, Home: "/home/e"},
		rigOther:      {UID: 504, Name: rigOther, Home: "/home/o"},
		rigGuardAcct:  {UID: 505, Name: rigGuardAcct, Home: "/home/g"},
	}
	resolve := func(name string) (access.Account, error) {
		if a, ok := accounts[name]; ok {
			return a, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	}
	policy, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner",
		Restricted: config.BareRestricted(rigDispatcher, rigOther)}, resolve)
	require.NoError(t, err)
	wc := rigWarrantsConfig()
	for _, m := range mutate {
		m(&wc)
	}
	policy, err = policy.WithExecutors(wc.Executors, resolve)
	require.NoError(t, err)

	clock := &rigClock{now: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	svc, err := New(Config{DB: db, Events: events.NewRecorder(db), Warrants: wc, ConsoleURL: "https://localhost:8081",
		Now: clock.Now})
	require.NoError(t, err)
	r := &rig{t: t, ctx: ctx, db: db, svc: svc, cfg: wc, policy: policy, clock: clock}
	r.session = r.newSession(r.as(rigDispatcher), rigProject)
	r.fenced = r.newSession(r.as(rigDispatcher), rigFenced)
	r.owner = r.newSession(r.as("owner"), rigProject)
	_, err = svc.DeclareCatalog(r.as(rigExecAcct), rigCatalogDoc("v1"))
	require.NoError(t, err)
	return r
}

// as is a request context speaking for account, as the socket's door
// builds it from the kernel-named uid.
func (r *rig) as(account string) context.Context {
	r.t.Helper()
	if account == "owner" {
		return access.WithView(r.ctx, r.policy.OwnerView())
	}
	uids := map[string]uint32{rigDispatcher: 502, rigExecAcct: 503, rigOther: 504, rigGuardAcct: 505}
	v, ok := r.policy.PeerView(uids[account])
	require.True(r.t, ok, account)
	if account != rigExecAcct && account != rigGuardAcct {
		open, err := store.OpenProjectSlugs(r.ctx, r.db)
		require.NoError(r.t, err)
		v = v.WithOpenProjects(open)
	}
	return access.WithView(r.ctx, v)
}

func (r *rig) newSession(ctx context.Context, project string) string {
	r.t.Helper()
	id, err := core.NewID()
	require.NoError(r.t, err)
	now := r.clock.Now()
	require.NoError(r.t, store.CreateSession(ctx, r.db, core.Session{ID: id, Name: "sess/" + strings.ToLower(id[20:]),
		ProjectSlug: project, Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	return id
}

// createChange is a valid create_change request from the dispatcher.
func (r *rig) createChange(title string) Request {
	return Request{SessionID: r.session, Catalog: rigCatalog, Action: "create_change",
		Params: map[string]any{"title": title}, Target: map[string]string{"repo": "example/app"},
		Objects: map[string]string{"head": rigHead, "base": rigBase}, Justification: "the change is ready"}
}

// mergeChange is a valid merge_change request (signed tier only).
func (r *rig) mergeChange() Request {
	return Request{SessionID: r.session, Catalog: rigCatalog, Action: "merge_change",
		Params: map[string]any{"method": "squash"}, Target: map[string]string{"repo": "example/app", "change": "42"},
		Objects: map[string]string{"head": rigHead}, Justification: "checks passed"}
}

func (r *rig) request(req Request) Result {
	r.t.Helper()
	res, err := r.svc.Request(r.as(rigDispatcher), req)
	require.NoError(r.t, err)
	return res
}

func (r *rig) warrant(id string) store.Warrant {
	r.t.Helper()
	w, ok, err := store.WarrantByID(r.ctx, r.db, id)
	require.NoError(r.t, err)
	require.True(r.t, ok, id)
	return w
}

// eventKinds lists the events of kinds starting with prefix, in order.
func (r *rig) eventKinds(prefix string) []string {
	r.t.Helper()
	rows, err := r.db.QueryContext(r.ctx, `SELECT kind FROM events WHERE kind LIKE ? ORDER BY rowid`, prefix+"%")
	require.NoError(r.t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var k string
		require.NoError(r.t, rows.Scan(&k))
		out = append(out, k)
	}
	require.NoError(r.t, rows.Err())
	return out
}

// refusedPayloads are the access.refused events' payloads.
func (r *rig) refusedPayloads() []map[string]any {
	r.t.Helper()
	rows, err := r.db.QueryContext(r.ctx, `SELECT payload FROM events WHERE kind = ? ORDER BY rowid`, string(core.EventAccessRefused))
	require.NoError(r.t, err)
	defer func() { _ = rows.Close() }()
	var out []map[string]any
	for rows.Next() {
		var raw string
		require.NoError(r.t, rows.Scan(&raw))
		var m map[string]any
		require.NoError(r.t, json.Unmarshal([]byte(raw), &m))
		out = append(out, m)
	}
	require.NoError(r.t, rows.Err())
	return out
}

// notices are the dispatcher session's undelivered warrant notices'
// reasons, in order.
func (r *rig) notices(session string) []string {
	r.t.Helper()
	rows, err := r.db.QueryContext(r.ctx, `SELECT reason FROM claim_notices WHERE session_id = ? AND resource_kind = ? ORDER BY rowid`,
		session, store.ClaimResourceWarrant)
	require.NoError(r.t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var reason string
		require.NoError(r.t, rows.Scan(&reason))
		out = append(out, reason)
	}
	require.NoError(r.t, rows.Err())
	return out
}

// verifier is an executor's offline verifier over the rig's catalog.
func (r *rig) verifier(keys *warrant.Keys, signers *warrant.SSHSigners) *warrant.Verifier {
	r.t.Helper()
	cat, err := warrant.ParseCatalog(rigCatalogDoc("v1"))
	require.NoError(r.t, err)
	return &warrant.Verifier{Audience: rigExecutor, Catalogs: []*warrant.Catalog{cat}, Keys: keys, Signers: signers,
		Nonces: &warrant.MemoryNonces{}}
}
