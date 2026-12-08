package console

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/internal/warrants"
	"github.com/arctop/seamless/warrant"
)

// The renewal pages' fixture (WR5): a requester account, an executor whose
// catalog has a scope action with a day's grace and a plain action, a project
// the console shows and one it may hide (a locked project).
const (
	wrcDispatcher = "_example_dispatcher"
	wrcExecAcct   = "_example_executor"
	wrcExecutor   = "example-code-host"
	wrcProject    = "example-app"
	wrcLocked     = "example-legal"
)

func wrcCatalogDoc() []byte {
	return []byte(`{"type":"seamless.warrant-catalog/1","name":"example-code-host","executor":"example-code-host",
"description":"v1","actions":[
{"name":"ping","kind":"action","title":"Ping","description":"Pings.",
 "params":{"type":"object","additionalProperties":false,"properties":{}},
 "target":[],"objects":[],"preconditions":[],"tiers":["passkey"],"batchable":false,"max_ttl_s":86400},
{"name":"work_scope","kind":"scope","title":"Work in a scope","description":"Lets accounts start sessions.",
 "params":{"type":"object","additionalProperties":false,"properties":{}},
 "target":[],"objects":[],"preconditions":[],"tiers":["passkey"],"batchable":false,"max_ttl_s":172800,
 "renewal_grace_s":3600}
]}`)
}

type wrcClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *wrcClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *wrcClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type wrcFixture struct {
	t       *testing.T
	ctx     context.Context
	dir     string
	db      *sql.DB
	mgr     *files.Manager
	svc     *warrants.Service
	policy  *access.Policy
	clock   *wrcClock
	key     *passkeytest.Key
	session string // the dispatcher's session, home wrcProject
	ownerL  string // the owner's session, home wrcLocked
}

func newWRCFixture(t *testing.T) *wrcFixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for _, slug := range []string{wrcProject, wrcLocked} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	mgr, err := files.NewManager(filepath.Join(dir, "data"), db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })

	accounts := map[string]access.Account{
		"owner":       {UID: 501, Name: "owner", Home: "/home/owner"},
		wrcDispatcher: {UID: 502, Name: wrcDispatcher, Home: "/home/d"},
		wrcExecAcct:   {UID: 503, Name: wrcExecAcct, Home: "/home/e"},
	}
	resolve := func(name string) (access.Account, error) {
		if a, ok := accounts[name]; ok {
			return a, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	}
	policy, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: config.BareRestricted(wrcDispatcher)}, resolve)
	require.NoError(t, err)
	wc := config.Warrants{
		Requesters: []config.WarrantRequester{
			{Account: wrcDispatcher, Catalogs: []string{wrcExecutor}},
			{Account: config.WarrantOwnerRequester, Catalogs: []string{wrcExecutor}},
		},
		Executors: []config.WarrantExecutor{{Account: wrcExecAcct, Name: wrcExecutor, Catalogs: []string{wrcExecutor},
			ClearedFor: []string{wrcProject}}},
		MaxBatch:            config.DefaultWarrantMaxBatch,
		PendingPerRequester: config.DefaultWarrantPendingPerRequester,
		RequestsPerHour:     config.DefaultWarrantRequestsPerHour,
		DefaultTTL:          config.Duration(config.DefaultWarrantTTL),
		ExpiringLead:        config.Duration(config.DefaultWarrantExpiringLead),
	}
	policy, err = policy.WithExecutors(wc.Executors, resolve)
	require.NoError(t, err)
	clock := &wrcClock{now: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	svc, err := warrants.New(warrants.Config{DB: db, Events: events.NewRecorder(db), Warrants: wc,
		ConsoleURL: "https://localhost:8081", Now: clock.Now})
	require.NoError(t, err)
	svc.SetNotes(warrants.FilesNotes(db, mgr.Store()))
	key, err := passkeytest.ES256Key(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)

	f := &wrcFixture{t: t, ctx: ctx, dir: dir, db: db, mgr: mgr, svc: svc, policy: policy, clock: clock, key: key}
	f.session = f.newSession(wrcDispatcher, wrcProject)
	f.ownerL = f.newSession("owner", wrcLocked)
	_, err = svc.DeclareCatalog(f.as(wrcExecAcct), wrcCatalogDoc())
	require.NoError(t, err)
	return f
}

// as is a request context speaking for account, as the socket's door builds
// it from the kernel-named uid.
func (f *wrcFixture) as(account string) context.Context {
	f.t.Helper()
	if account == "owner" {
		return access.WithView(f.ctx, f.policy.OwnerView())
	}
	uids := map[string]uint32{wrcDispatcher: 502, wrcExecAcct: 503}
	v, ok := f.policy.PeerView(uids[account])
	require.True(f.t, ok, account)
	if account != wrcExecAcct {
		open, err := store.OpenProjectSlugs(f.ctx, f.db)
		require.NoError(f.t, err)
		v = v.WithOpenProjects(open)
	}
	return access.WithView(f.ctx, v)
}

func (f *wrcFixture) newSession(account, project string) string {
	f.t.Helper()
	id, err := core.NewID()
	require.NoError(f.t, err)
	now := f.clock.Now()
	require.NoError(f.t, store.CreateSession(f.as(account), f.db, core.Session{ID: id, Name: "sess/" + strings.ToLower(id[20:]),
		ProjectSlug: project, Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	return id
}

// console builds a console over the fixture: feats its features, svc the
// warrants service it is given (nil: no peer_auth), hidden the projects its
// handle does not show (locked ones).
func (f *wrcFixture) console(feats config.Features, svc *warrants.Service, hidden ...string) (*Service, *http.ServeMux) {
	f.t.Helper()
	read := f.db
	if len(hidden) > 0 {
		view, err := store.OpenView(filepath.Join(f.dir, "seam.db"), hidden)
		require.NoError(f.t, err)
		f.t.Cleanup(func() { _ = view.Close() })
		read = view
	}
	cfg := Config{DB: read, WriteDB: f.db, Events: events.NewRecorder(f.db).ReadingFrom(read), Files: f.mgr,
		APIKey: testKey, DataDir: f.dir, Features: feats, Level: "advanced", WarrantRenewals: svc}
	if svc != nil {
		cfg.Warrants = svc // the Warrants screen too, as serve wires both (never a nil pointer in the interface)
	}
	c, err := New(cfg)
	require.NoError(f.t, err)
	mux := http.NewServeMux()
	c.Register(mux)
	return c, mux
}

func (f *wrcFixture) on(hidden ...string) (*Service, *http.ServeMux) {
	return f.console(config.Features{Warrants: true}, f.svc, hidden...)
}

func wrcScope() warrant.Scope {
	return warrant.Scope{Accounts: []string{wrcDispatcher}, Projects: []string{wrcProject}, Plans: []string{"example-plan"},
		SessionBudget: 4, RenewalPeriodS: 86400}
}

// request files r as account from session: a work_scope warrant when r names
// no action and renews nothing.
func (f *wrcFixture) request(account, session string, r warrants.Request) warrants.Result {
	f.t.Helper()
	r.SessionID = session
	if r.Renews == "" && r.Action == "" {
		r.Catalog, r.Action = wrcExecutor, "work_scope"
		r.Params = map[string]any{}
	}
	res, err := f.svc.Request(f.as(account), r)
	require.NoError(f.t, err)
	return res
}

// signed files and signs a first scope warrant from session, as account.
func (f *wrcFixture) signed(account, session string) warrants.Result {
	f.t.Helper()
	sc := wrcScope()
	res := f.request(account, session, warrants.Request{Scope: &sc, Justification: "a night's work"})
	f.sign(res.ID)
	return res
}

// sign signs warrant id with the fixture's passkey, as WR3's ceremony does.
func (f *wrcFixture) sign(id string) {
	f.t.Helper()
	target := warrants.Target{Warrant: id}
	challenge, err := f.svc.Challenge(f.ctx, target)
	require.NoError(f.t, err)
	ad := passkeytest.AuthenticatorData("localhost", 0x05, 0)
	cd := passkeytest.ClientDataJSON("webauthn.get", challenge[:], "https://localhost:8081")
	sig, err := f.key.Sign(ad, cd)
	require.NoError(f.t, err)
	_, err = f.svc.AttachPasskeyProof(f.ctx, target, "approver-wrc", warrants.PasskeyAssertion{CredentialID: []byte("cred-wrc"),
		AuthenticatorData: ad, ClientDataJSON: cd, Signature: sig})
	require.NoError(f.t, err)
}

// note writes a digest note in project.
func (f *wrcFixture) note(project, title, body string) core.Note {
	f.t.Helper()
	id, err := core.NewID()
	require.NoError(f.t, err)
	now := f.clock.Now()
	n, err := f.mgr.WriteNote(f.ctx, core.Note{ID: id, Slug: "digest-" + strings.ToLower(id[20:]), Title: title, Project: project,
		Body: body, Created: now, Updated: now})
	require.NoError(f.t, err)
	return n
}

func (f *wrcFixture) rewrite(n core.Note, body string) {
	f.t.Helper()
	n.Body, n.Updated = body, f.clock.Now()
	_, err := f.mgr.WriteNote(f.ctx, n)
	require.NoError(f.t, err)
}

func (f *wrcFixture) warrant(id string) store.Warrant {
	f.t.Helper()
	w, ok, err := store.WarrantByID(f.ctx, f.db, id)
	require.NoError(f.t, err)
	require.True(f.t, ok, id)
	return w
}

func (f *wrcFixture) attachments(id string) []warrant.Attachment {
	f.t.Helper()
	pw, err := warrant.ParseWarrant(f.warrant(id).Canonical)
	require.NoError(f.t, err)
	return pw.Attachments
}

func wrcGet(mux *http.ServeMux, path string) *httptest.ResponseRecorder {
	return do(mux, authedReq(httptest.NewRequest(http.MethodGet, path, nil)))
}

func wrcPost(mux *http.ServeMux, path string, form url.Values) *httptest.ResponseRecorder {
	return do(mux, authedReq(formPost(path, form)))
}

// wrcFlash is the location's notice or error.
func wrcFlash(t *testing.T, rr *httptest.ResponseRecorder) (path, notice, errMsg string) {
	t.Helper()
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	u, err := url.Parse(rr.Header().Get("Location"))
	require.NoError(t, err)
	return u.Path, u.Query().Get("notice"), u.Query().Get("error")
}

// A requester's renewal page: the scope it renews beside the renewal's, the
// diff with the widening flagged, the digest note rendered through the
// sanitizer and labeled with the requester that attached it, the form that
// carries the body hash the owner read, and the chain.
func TestWarrantRenewalPage_RequesterRenewal(t *testing.T) {
	f := newWRCFixture(t)
	_, mux := f.on()
	first := f.signed(wrcDispatcher, f.session)
	body := "## Yesterday\n\nTwo sessions, **both** within budget.\n\n<script>alert('x')</script>\n"
	n := f.note(wrcProject, "Nightly digest", body)
	wide := wrcScope()
	wide.SessionBudget, wide.Plans = 8, []string{"example-plan", "example-other-plan"}
	ren := f.request(wrcDispatcher, f.session, warrants.Request{Renews: first.ID, Attach: n.ID, Scope: &wide,
		Justification: "the plan grew"})
	require.ElementsMatch(t, []string{"plans", "session_budget"}, ren.Widens)

	rr := wrcGet(mux, "/console/warrants/"+ren.ID+"/renewal")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	page := rr.Body.String()
	for _, want := range []string{
		`data-warrant-renewal="` + ren.ID + `"`, `data-scope="previous"`, `data-scope="renewal"`, `data-widening`,
		`data-widens="session_budget"`, `data-widens="plans"`, `data-change="session_budget"`, `data-change="plans"`,
		`<code>example-other-plan</code>`, `data-attached-note="` + n.ID + `"`, `data-attached-by>` + wrcDispatcher + `</span>`,
		`<strong>both</strong>`, `name="note.` + n.ID + `" value="` + warrants.NoteBodyHash(body) + `"`, `data-renewal-sign`,
		`action="/console/warrants/` + ren.ID + `/renewal/sign"`, `data-warrant-chain="` + first.ID + `"`,
		`data-chain-status="valid"`, `data-chain-link="` + first.ID + `"`, `data-chain-link="` + ren.ID + `"`,
		`data-renewal-pending`, "the plan grew",
	} {
		require.Contains(t, page, want)
	}
	require.NotContains(t, page, "<script>alert", "the digest is the attacher's text: the sanitizer drops its script")
	require.NotContains(t, page, "data-note-changed")
	require.NotContains(t, page, "you, the owner")

	// The JSON answer is the same page.
	var got wrPage
	getJSON(t, mux, "/console/warrants/"+ren.ID+"/renewal", &got)
	require.Equal(t, first.ID, got.PreviousID)
	require.True(t, got.Widening)
	require.True(t, got.CanSign)
	require.False(t, got.Stale)
	require.Len(t, got.Notes, 1)
	require.True(t, got.Notes[0].Matches)
	require.Equal(t, wrcDispatcher, got.Requester)

	// A narrowing renewal flags nothing.
	narrow := wrcScope()
	narrow.SessionBudget = 2
	nr := f.request(wrcDispatcher, f.session, warrants.Request{Replaces: ren.ID, Scope: &narrow})
	page = wrcGet(mux, "/console/warrants/"+nr.ID+"/renewal").Body.String()
	require.NotContains(t, page, "data-widening")
	require.Contains(t, page, `data-change="session_budget"`)
	require.Contains(t, page, "narrower")
	require.Contains(t, page, `data-attached-note="`+n.ID+`"`, "a change carries the renewal's digest note")
}

// Readying a renewal for the signature: a fresh renewal goes on to its own
// warrant page; a stale one is made again so its expiry runs from the
// signature; a hash other than the body's sends the owner back to read the
// note again; a note changed since it was attached is flagged and rebound to
// the body read; and a signed renewal is not readied again.
func TestWarrantRenewalSign(t *testing.T) {
	f := newWRCFixture(t)
	_, mux := f.on()
	first := f.signed(wrcDispatcher, f.session)
	body := "## Yesterday\n\nTwo sessions.\n"
	n := f.note(wrcProject, "Nightly digest", body)
	ren := f.request(wrcDispatcher, f.session, warrants.Request{Renews: first.ID, Attach: n.ID})
	signPath := "/console/warrants/" + ren.ID + "/renewal/sign"

	// A hash other than the body's: back to the page, nothing changed.
	path, _, errMsg := wrcFlash(t, wrcPost(mux, signPath, url.Values{"note." + n.ID: {strings.Repeat("0", 64)}}))
	require.Equal(t, "/console/warrants/"+ren.ID+"/renewal", path)
	require.Contains(t, errMsg, "changed while you read it")
	require.Equal(t, store.WarrantRequested, f.warrant(ren.ID).State)

	// Fresh: the same warrant, on to its page.
	path, notice, _ := wrcFlash(t, wrcPost(mux, signPath, url.Values{"note." + n.ID: {warrants.NoteBodyHash(body)}}))
	require.Equal(t, "/console/warrants/"+ren.ID, path)
	require.Contains(t, notice, "is ready")
	require.Equal(t, store.WarrantRequested, f.warrant(ren.ID).State)

	// Stale: made again, expiring a renewal period and the grace from now.
	f.clock.advance(warrants.RenewalFresh + time.Minute)
	page := wrcGet(mux, "/console/warrants/"+ren.ID+"/renewal").Body.String()
	require.Contains(t, page, "made again now")
	path, notice, _ = wrcFlash(t, wrcPost(mux, signPath, url.Values{"note." + n.ID: {warrants.NoteBodyHash(body)}}))
	again := strings.TrimPrefix(path, "/console/warrants/")
	require.NotEqual(t, ren.ID, again)
	require.Contains(t, notice, "made again")
	require.Equal(t, store.WarrantSuperseded, f.warrant(ren.ID).State)
	re := f.warrant(again)
	require.Equal(t, store.WarrantRequested, re.State)
	require.Equal(t, first.ID, re.Renews)
	require.Equal(t, f.clock.Now().Add(86400*time.Second+3600*time.Second), re.ExpiresAt)

	// The note changed since it was attached: flagged, and readying the
	// renewal binds the body the owner read.
	edited := body + "\nOne more line.\n"
	f.rewrite(n, edited)
	page = wrcGet(mux, "/console/warrants/"+again+"/renewal").Body.String()
	require.Contains(t, page, "data-note-changed")
	require.Contains(t, page, `value="`+warrants.NoteBodyHash(edited)+`"`)
	path, _, _ = wrcFlash(t, wrcPost(mux, "/console/warrants/"+again+"/renewal/sign",
		url.Values{"note." + n.ID: {warrants.NoteBodyHash(edited)}}))
	bound := strings.TrimPrefix(path, "/console/warrants/")
	require.NotEqual(t, again, bound)
	require.Equal(t, []warrant.Attachment{{Note: n.ID, SHA256: warrants.NoteBodyHash(edited)}}, f.attachments(bound))

	// JSON: the warrant to sign.
	f.sign(bound)
	page = wrcGet(mux, "/console/warrants/"+bound+"/renewal").Body.String()
	require.NotContains(t, page, "data-renewal-sign", "a signed renewal has no sign form")
	req := authedReq(formPost("/console/warrants/"+bound+"/renewal/sign", url.Values{"note." + n.ID: {warrants.NoteBodyHash(edited)}}))
	req.Header.Set("Accept", "application/json")
	rr := do(mux, req)
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "only a requested renewal is signed")
	require.Equal(t, store.WarrantSuperseded, f.warrant(first.ID).State, "signing the renewal superseded the first")
}

// The owner's renewal from the console: the form prefilled with the scope,
// filing it (narrower, with a digest note) leads to its renewal page labeled
// as the owner's, a renewal that waits is where the form goes instead, and a
// second renewal while one waits is refused.
func TestWarrantRenew_OwnerFromConsole(t *testing.T) {
	f := newWRCFixture(t)
	_, mux := f.on()
	first := f.signed(wrcDispatcher, f.session)
	n := f.note(wrcProject, "Owner's digest", "Fine so far.\n")

	rr := wrcGet(mux, "/console/warrants/"+first.ID+"/renew")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	page := rr.Body.String()
	for _, want := range []string{`data-renew-form`, `name="accounts" rows="3">` + wrcDispatcher + `</textarea>`,
		`name="session_budget" min="0" value="4"`, `name="renewal_period_s" min="1" value="86400"`,
		`data-warrant-chain="` + first.ID + `"`, `data-renew`} {
		require.Contains(t, page, want)
	}

	form := url.Values{"accounts": {wrcDispatcher}, "projects": {wrcProject}, "plans": {"example-plan"},
		"session_budget": {"2"}, "renewal_period_s": {"86400"}, "attach": {strings.ToLower(n.ID)}, "justification": {"keep it going"}}
	path, notice, errMsg := wrcFlash(t, wrcPost(mux, "/console/warrants/"+first.ID+"/renew", form))
	require.Empty(t, errMsg)
	require.True(t, strings.HasSuffix(path, "/renewal"), path)
	id := strings.TrimSuffix(strings.TrimPrefix(path, "/console/warrants/"), "/renewal")
	require.Contains(t, notice, "filed")
	w := f.warrant(id)
	require.Equal(t, first.ID, w.Renews)
	require.Equal(t, config.WarrantOwnerRequester, w.RequesterAccount)
	require.Equal(t, []warrant.Attachment{{Note: n.ID, SHA256: warrants.NoteBodyHash("Fine so far.\n")}}, f.attachments(id))

	page = wrcGet(mux, path).Body.String()
	require.Contains(t, page, "Filed by you, the owner, from the console")
	require.Contains(t, page, "Attached by you, the owner")
	require.NotContains(t, page, "data-widening")
	require.Contains(t, page, "data-renewal-sign")

	// The form goes to the renewal that waits; a second renewal is refused.
	rr = wrcGet(mux, "/console/warrants/"+first.ID+"/renew")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Equal(t, "/console/warrants/"+id+"/renewal", rr.Header().Get("Location"))
	_, _, errMsg = wrcFlash(t, wrcPost(mux, "/console/warrants/"+first.ID+"/renew", url.Values{"renewal_period_s": {"86400"}}))
	require.Contains(t, errMsg, "the owner's renewal from the console, already renews chain")
	require.NotContains(t, errMsg, "replaces=", "the console changes no renewal, so it is never pointed at replaces")

	// A widening owner renewal is filed and flagged.
	f.sign(id)
	wide := url.Values{"accounts": {wrcDispatcher}, "projects": {wrcProject}, "plans": {"example-plan"},
		"session_budget": {"9"}, "renewal_period_s": {"86400"}}
	_, notice, errMsg = wrcFlash(t, wrcPost(mux, "/console/warrants/"+id+"/renew", wide))
	require.Empty(t, errMsg)
	require.Contains(t, notice, "widens the scope in session_budget")

	// A revoked chain cannot be renewed: the form says so.
	g := newWRCFixture(t)
	_, gmux := g.on()
	other := g.signed(wrcDispatcher, g.session)
	_, err := g.svc.Revoke(g.ctx, other.ID, "console")
	require.NoError(t, err)
	page = wrcGet(gmux, "/console/warrants/"+other.ID+"/renew").Body.String()
	require.Contains(t, page, "data-renew-closed")
	require.Contains(t, page, "a revoked chain stays revoked")
	require.Contains(t, page, `data-chain-status="revoked"`)
	require.NotContains(t, page, "data-renew-form")
}

// The gates: the warrants feature, the warrants service, a warrant that has
// no renewal page or is no scope warrant, and an unknown id.
func TestWarrantRenewal_Gates(t *testing.T) {
	f := newWRCFixture(t)
	first := f.signed(wrcDispatcher, f.session)
	ping := f.request(wrcDispatcher, f.session, warrants.Request{Catalog: wrcExecutor, Action: "ping", Params: map[string]any{}})
	renewPath := "/console/warrants/" + first.ID + "/renew"

	_, off := f.console(config.Features{}, f.svc)
	rr := wrcGet(off, renewPath)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Contains(t, rr.Body.String(), `data-feature-off="warrants"`)
	rr = wrcPost(off, renewPath, url.Values{"renewal_period_s": {"86400"}})
	require.NotEqual(t, http.StatusSeeOther, rr.Code, "a switched-off feature files nothing")

	_, none := f.console(config.Features{Warrants: true}, nil)
	require.Equal(t, http.StatusNotFound, wrcGet(none, renewPath).Code)

	_, mux := f.on()
	require.Equal(t, http.StatusNotFound, wrcGet(mux, "/console/warrants/"+first.ID+"/renewal").Code,
		"a first warrant renews nothing")
	require.Equal(t, http.StatusNotFound, wrcGet(mux, "/console/warrants/01M00000000000000000000000/renewal").Code)
	require.Equal(t, http.StatusNotFound, wrcGet(mux, "/console/warrants/"+ping.ID+"/renew").Code,
		"only a scope warrant is renewed")
	require.Equal(t, http.StatusOK, wrcGet(mux, renewPath).Code)
}

// A locked project stays out: its scope warrant's pages are 404s and filing
// a renewal of it is refused, and a renewal of a shown warrant whose digest
// note is a locked project's cannot be signed here, nor can the owner attach
// such a note.
func TestWarrantRenewal_LockedProject(t *testing.T) {
	f := newWRCFixture(t)
	locked := f.signed("owner", f.ownerL)
	lockedRen := f.request("owner", f.ownerL, warrants.Request{Renews: locked.ID})
	shown := f.signed(wrcDispatcher, f.session)
	secret := f.note(wrcLocked, "Locked digest", "confidential words\n")
	ren := f.request(wrcDispatcher, f.session, warrants.Request{Renews: shown.ID, Attach: secret.ID})

	_, mux := f.on(wrcLocked)
	require.Equal(t, http.StatusNotFound, wrcGet(mux, "/console/warrants/"+locked.ID+"/renew").Code)
	require.Equal(t, http.StatusNotFound, wrcGet(mux, "/console/warrants/"+lockedRen.ID+"/renewal").Code)
	require.Equal(t, http.StatusNotFound, wrcPost(mux, "/console/warrants/"+locked.ID+"/renew",
		url.Values{"renewal_period_s": {"86400"}}).Code)
	require.Equal(t, http.StatusNotFound, wrcPost(mux, "/console/warrants/"+lockedRen.ID+"/renewal/sign", url.Values{}).Code)

	rr := wrcGet(mux, "/console/warrants/"+ren.ID+"/renewal")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	page := rr.Body.String()
	require.Contains(t, page, "data-note-hidden")
	require.NotContains(t, page, "confidential words")
	require.NotContains(t, page, "data-renewal-sign")
	_, _, errMsg := wrcFlash(t, wrcPost(mux, "/console/warrants/"+ren.ID+"/renewal/sign",
		url.Values{"note." + secret.ID: {warrants.NoteBodyHash("confidential words\n")}}))
	require.Contains(t, errMsg, "not one this console shows")
	require.Equal(t, store.WarrantRequested, f.warrant(ren.ID).State)

	// The owner cannot attach the locked note from this console either.
	_, err := f.svc.Decline(f.ctx, ren.ID, "console")
	require.NoError(t, err)
	_, _, errMsg = wrcFlash(t, wrcPost(mux, "/console/warrants/"+shown.ID+"/renew",
		url.Values{"renewal_period_s": {"86400"}, "accounts": {wrcDispatcher}, "attach": {secret.ID}}))
	require.Contains(t, errMsg, "this console shows to attach")

	// Without the lock the same pages open.
	_, open := f.on()
	require.Equal(t, http.StatusOK, wrcGet(open, "/console/warrants/"+lockedRen.ID+"/renewal").Code)
}

// The WR5 hook: a scope warrant's chain box, newest first, with the current
// warrant marked and the way to renew the newest signed one; a plain warrant
// answers none.
func TestWarrantChainBox(t *testing.T) {
	f := newWRCFixture(t)
	c, _ := f.on()
	first := f.signed(wrcDispatcher, f.session)
	ren := f.request(wrcDispatcher, f.session, warrants.Request{Renews: first.ID})
	ping := f.request(wrcDispatcher, f.session, warrants.Request{Catalog: wrcExecutor, Action: "ping", Params: map[string]any{}})

	box, err := c.warrantChainBox(f.ctx, first.ID)
	require.NoError(t, err)
	require.NotNil(t, box)
	require.Equal(t, first.ID, box.Chain)
	require.Equal(t, warrants.ValidityValid, box.Status)
	require.Equal(t, "/console/warrants/"+ren.ID+"/renewal", box.PendingHref)
	require.Empty(t, box.RenewHref, "a renewal waits: no second one")
	require.Len(t, box.Links, 2)
	require.Equal(t, ren.ID, box.Links[0].ID, "newest first")
	require.Equal(t, "/console/warrants/"+ren.ID+"/renewal", box.Links[0].RenewalHref)
	require.True(t, box.Links[1].Current)

	f.sign(ren.ID)
	box, err = c.warrantChainBox(f.ctx, ren.ID)
	require.NoError(t, err)
	require.Equal(t, "/console/warrants/"+ren.ID+"/renew", box.RenewHref)
	require.Empty(t, box.PendingHref)
	require.Equal(t, store.WarrantSuperseded, box.Links[1].State)
	require.NotNil(t, box.ValidUntil)
	require.Equal(t, f.warrant(ren.ID).ExpiresAt, *box.ValidUntil)

	box, err = c.warrantChainBox(f.ctx, ping.ID)
	require.NoError(t, err)
	require.Nil(t, box, "a plain warrant has no chain")
}

// The warrant page draws a scope warrant's renewal chain and its Renew link
// in its "warrant-renewal" block, beside the ?notice= flash a renewal's
// readying sends back to it; a renewal waiting for the owner links its
// renewal page instead, and a plain warrant's page draws no chain.
func TestWarrantPage_DrawsTheChainBox(t *testing.T) {
	f := newWRCFixture(t)
	_, mux := f.on()
	first := f.signed(wrcDispatcher, f.session)

	const flash = "Renewal 01ABCDEF is ready: sign it here."
	rr := wrcGet(mux, "/console/warrants/"+first.ID+"?notice="+url.QueryEscape(flash))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	page := rr.Body.String()
	for _, want := range []string{`data-warrant-chain="` + first.ID + `"`, `data-chain-link="` + first.ID + `"`,
		`href="/console/warrants/` + first.ID + `/renew" data-renew`, flash} {
		require.Contains(t, page, want)
	}

	ren := f.request(wrcDispatcher, f.session, warrants.Request{Renews: first.ID})
	page = wrcGet(mux, "/console/warrants/"+ren.ID).Body.String()
	require.Contains(t, page, `data-warrant-chain="`+first.ID+`"`)
	require.Contains(t, page, `href="/console/warrants/`+ren.ID+`/renewal" data-renewal-pending`)
	require.NotContains(t, page, `data-renew>`, "a renewal waits: no second one")

	ping := f.request(wrcDispatcher, f.session, warrants.Request{Catalog: wrcExecutor, Action: "ping", Params: map[string]any{}})
	rr = wrcGet(mux, "/console/warrants/"+ping.ID)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NotContains(t, rr.Body.String(), "data-warrant-chain", "a plain warrant has no chain")
}
