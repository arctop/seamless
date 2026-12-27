package console

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/sshsig"
	"github.com/arctop/seamless/internal/sshsig/sshsigtest"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/internal/warrants"
	"github.com/arctop/seamless/warrant"
)

// The Warrants screen's rig: the owner (uid 501), a requester account (502)
// and an executor (503) under peer_auth, the executor's catalog declared, a
// passkey relying party on localhost, and the console over it all.
const (
	wrtDispatcher = "_example_dispatcher"
	wrtExecAcct   = "_example_executor"
	wrtExecutor   = "example-code-host"
	wrtCatalog    = "example-code-host"
	wrtProject    = "example-app"
	wrtLocked     = "example-legal"
	wrtHead       = "sha1:1111111111111111111111111111111111111111"
	wrtBase       = "sha1:2222222222222222222222222222222222222222"
)

// wrtCatalogDoc is the executor's catalog: create_change is batchable;
// merge_change takes a passkey or an SSHSIG and is not; publish_release takes
// an SSHSIG only.
func wrtCatalogDoc() []byte {
	return []byte(`{"type":"seamless.warrant-catalog/1","name":"example-code-host","executor":"example-code-host",
"description":"The example code host.","actions":[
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
 "tiers":["sshsig"],"batchable":true,"max_ttl_s":86400}
]}`)
}

type wrtRig struct {
	t       *testing.T
	ctx     context.Context
	db      *sql.DB
	ws      *warrants.Service
	appr    *approval.Service
	policy  *access.Policy
	mux     http.Handler
	session string // the dispatcher's session, in wrtProject
	locked  string // the dispatcher's session in wrtLocked
}

// wrtSetup is what a test changes before the rig is built.
type wrtSetup struct {
	features config.Features
	// lock hides wrtLocked from the console, as peer_auth.force_locked does.
	lock bool
	// noService is a console without the warrants service: peer_auth off.
	noService bool
	warrants  func(*config.Warrants)
}

func newWRT(t *testing.T, mutate ...func(*wrtSetup)) *wrtRig {
	t.Helper()
	setup := wrtSetup{features: config.Features{Warrants: true}}
	for _, m := range mutate {
		m(&setup)
	}
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := storetest.OpenFresh(t, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for _, slug := range []string{wrtProject, wrtLocked} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	require.NoError(t, store.SetProjectIsolation(ctx, db, wrtLocked, core.IsolationConfidential))

	accounts := map[string]access.Account{
		"owner":       {UID: 501, Name: "owner", Home: "/home/owner"},
		wrtDispatcher: {UID: 502, Name: wrtDispatcher, Home: "/home/d"},
		wrtExecAcct:   {UID: 503, Name: wrtExecAcct, Home: "/home/e"},
	}
	resolve := func(name string) (access.Account, error) {
		if a, ok := accounts[name]; ok {
			return a, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	}
	policy, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: config.BareRestricted(wrtDispatcher)}, resolve)
	require.NoError(t, err)
	wc := config.Warrants{
		Requesters: []config.WarrantRequester{{Account: wrtDispatcher, Catalogs: []string{wrtCatalog}}},
		Executors: []config.WarrantExecutor{{Account: wrtExecAcct, Name: wrtExecutor, Catalogs: []string{wrtCatalog},
			ClearedFor: []string{wrtProject, wrtLocked}}},
		MaxBatch:            2,
		PendingPerRequester: config.DefaultWarrantPendingPerRequester,
		RequestsPerHour:     config.DefaultWarrantRequestsPerHour,
		DefaultTTL:          config.Duration(config.DefaultWarrantTTL),
		ExpiringLead:        config.Duration(config.DefaultWarrantExpiringLead),
	}
	if setup.warrants != nil {
		setup.warrants(&wc)
	}
	policy, err = policy.WithExecutors(wc.Executors, resolve)
	require.NoError(t, err)
	rec := events.NewRecorder(db)
	ws, err := warrants.New(warrants.Config{DB: db, Events: rec, Warrants: wc, ConsoleURL: approverOrigin})
	require.NoError(t, err)
	v, err := passkey.New(passkey.Config{RPID: "localhost", Origins: []string{approverOrigin}})
	require.NoError(t, err)
	appr := approval.New(approval.Config{DB: db, Passkeys: v, Origins: []string{approverOrigin}, Events: rec})

	r := &wrtRig{t: t, ctx: ctx, db: db, ws: ws, appr: appr, policy: policy}
	r.session = r.newSession(wrtProject)
	r.locked = r.newSession(wrtLocked)
	_, err = ws.DeclareCatalog(r.as(wrtExecAcct), wrtCatalogDoc())
	require.NoError(t, err)

	cfg := Config{DB: db, Events: rec, APIKey: testKey, Level: "advanced", Features: setup.features, PeerAuth: true,
		Approvals: appr, Warrants: ws}
	if setup.noService {
		cfg.Warrants, cfg.Approvals, cfg.PeerAuth = nil, nil, false
	}
	if setup.lock {
		views, err := store.OpenViews(path, []string{wrtLocked})
		require.NoError(t, err)
		t.Cleanup(func() { _ = views.Close() })
		base, err := views.For(nil)
		require.NoError(t, err)
		cfg.DB, cfg.WriteDB, cfg.Views, cfg.Events, cfg.ForceLocked = base, db, views, rec.ReadingFrom(base), []string{wrtLocked}
	}
	cs, err := New(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	cs.Register(mux)
	owner := policy.OwnerView()
	// What the daemon's owner handler does on TCP; a socket request in a
	// test arrives with its view already set.
	r.mux = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if _, ok := access.FromContext(req.Context()); !ok {
			req = req.WithContext(access.WithView(req.Context(), owner))
		}
		mux.ServeHTTP(w, req)
	})
	return r
}

// as is a request context speaking for account, as the socket's door
// builds it.
func (r *wrtRig) as(account string) context.Context {
	r.t.Helper()
	uids := map[string]uint32{wrtDispatcher: 502, wrtExecAcct: 503}
	v, ok := r.policy.PeerView(uids[account])
	require.True(r.t, ok, account)
	if account != wrtExecAcct {
		open, err := store.OpenProjectSlugs(r.ctx, r.db)
		require.NoError(r.t, err)
		v = v.WithOpenProjects(open)
	}
	return access.WithView(r.ctx, v)
}

func (r *wrtRig) newSession(project string) string {
	r.t.Helper()
	id, err := core.NewID()
	require.NoError(r.t, err)
	now := time.Now().UTC()
	require.NoError(r.t, store.CreateSession(r.as(wrtDispatcher), r.db, core.Session{ID: id, Name: "sess/" + strings.ToLower(id[20:]),
		ProjectSlug: project, Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	return id
}

func (r *wrtRig) request(req warrants.Request) warrants.Result {
	r.t.Helper()
	if req.SessionID == "" {
		req.SessionID = r.session
	}
	res, err := r.ws.Request(r.as(wrtDispatcher), req)
	require.NoError(r.t, err)
	return res
}

func wrtCreateChange(title string) warrants.Request {
	return warrants.Request{Catalog: wrtCatalog, Action: "create_change", Params: map[string]any{"title": title},
		Target: map[string]string{"repo": "example/app"}, Objects: map[string]string{"head": wrtHead, "base": wrtBase},
		Justification: "the change is ready"}
}

func wrtMergeChange() warrants.Request {
	return warrants.Request{Catalog: wrtCatalog, Action: "merge_change", Params: map[string]any{"method": "squash"},
		Target: map[string]string{"repo": "example/app", "change": "42"}, Objects: map[string]string{"head": wrtHead},
		Justification: "checks passed"}
}

func wrtPublishRelease() warrants.Request {
	return warrants.Request{Catalog: wrtCatalog, Action: "publish_release", Params: map[string]any{"version": "v1.2.3"},
		Target: map[string]string{"repo": "example/app"}, Objects: map[string]string{"commit": wrtHead}, Justification: "release"}
}

func (r *wrtRig) warrant(id string) store.Warrant {
	r.t.Helper()
	w, ok, err := store.WarrantByID(r.ctx, r.db, id)
	require.NoError(r.t, err)
	require.True(r.t, ok, id)
	return w
}

// browser is a request from the owner's signed-in browser on the passkey
// origin; a write carries the same-origin header a browser sends.
func wrtBrowser(method, path string, form url.Values) *http.Request {
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, approverOrigin+path, body)
	req.AddCookie(consoleCookie())
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	return req
}

// wrtJSON asks for JSON.
func wrtJSON(req *http.Request) *http.Request {
	req.Header.Set("Accept", "application/json")
	return req
}

// wrtBearer is a request with the bearer key, as seam or a script sends.
func wrtBearer(method, path string, form url.Values) *http.Request {
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, approverOrigin+path, body)
	req.Header.Set("Authorization", "Bearer "+testKey)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return req
}

func (r *wrtRig) do(req *http.Request) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	r.mux.ServeHTTP(rr, req)
	return rr
}

// page is a GET's HTML, which must answer 200.
func (r *wrtRig) page(path string) string {
	r.t.Helper()
	rr := r.do(wrtBrowser(http.MethodGet, path, nil))
	require.Equal(r.t, http.StatusOK, rr.Code, rr.Body.String())
	return rr.Body.String()
}

// data decodes a page's JSON into v.
func (r *wrtRig) data(path string, v any) {
	r.t.Helper()
	rr := r.do(wrtJSON(wrtBrowser(http.MethodGet, path, nil)))
	require.Equal(r.t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoError(r.t, json.Unmarshal(rr.Body.Bytes(), v), rr.Body.String())
}

// postJSON posts a browser form asking for JSON and decodes the answer.
func (r *wrtRig) postJSON(path string, form url.Values) (int, map[string]json.RawMessage) {
	r.t.Helper()
	rr := r.do(wrtJSON(wrtBrowser(http.MethodPost, path, form)))
	var out map[string]json.RawMessage
	require.NoError(r.t, json.Unmarshal(rr.Body.Bytes(), &out), rr.Body.String())
	return rr.Code, out
}

func wrtString(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var s string
	require.NoError(t, json.Unmarshal(raw, &s), string(raw))
	return s
}

func wrtStrings(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var s []string
	require.NoError(t, json.Unmarshal(raw, &s), string(raw))
	return s
}

// enroll adds a passkey under the relying party.
func (r *wrtRig) enroll(name string) *passkeytest.Authenticator {
	r.t.Helper()
	a, err := passkeytest.New(true)
	require.NoError(r.t, err)
	enrollPasskeyByCode(r.t, r.db, r.appr, a, name)
	return a
}

// sign runs the page's passkey ceremony over target (a warrant or a batch)
// and returns finish's answer.
func (r *wrtRig) sign(a *passkeytest.Authenticator, target string) map[string]json.RawMessage {
	r.t.Helper()
	base := warrantsPath + "/" + target + "/passkey"
	status, begun := r.postJSON(base+"/begin", url.Values{})
	require.Equal(r.t, http.StatusOK, status, string(begun["error"]))
	resp, err := a.Get(begun["options"], approverOrigin)
	require.NoError(r.t, err)
	status, done := r.postJSON(base+"/finish", url.Values{"response": {string(resp)}})
	require.Equal(r.t, http.StatusOK, status, string(done["error"]))
	return done
}

// keys is the Approvers page's export, as an executor pins it.
func (r *wrtRig) keys() *warrant.Keys {
	r.t.Helper()
	rr := r.do(wrtBrowser(http.MethodPost, warrantsPath+"/keys", url.Values{}))
	require.Equal(r.t, http.StatusOK, rr.Code, rr.Body.String())
	require.Contains(r.t, rr.Header().Get("Content-Disposition"), "attachment")
	keys, err := warrant.ParseKeys(rr.Body.Bytes())
	require.NoError(r.t, err)
	return keys
}

// verifier is an executor's offline verifier over the rig's catalog.
func wrtVerifier(t *testing.T, keys *warrant.Keys, signers *warrant.SSHSigners) *warrant.Verifier {
	t.Helper()
	cat, err := warrant.ParseCatalog(wrtCatalogDoc())
	require.NoError(t, err)
	return &warrant.Verifier{Audience: wrtExecutor, Catalogs: []*warrant.Catalog{cat}, Keys: keys, Signers: signers,
		Nonces: &warrant.MemoryNonces{}}
}

// proofOf is the one proof stored for warrant id.
func (r *wrtRig) proofOf(id string) store.WarrantProof {
	r.t.Helper()
	proofs, err := store.WarrantProofsOf(r.ctx, r.db, r.warrant(id))
	require.NoError(r.t, err)
	require.Len(r.t, proofs, 1)
	return proofs[0]
}

// wrtNavBadge is Home's badge, where a warrant that waits is counted.
var wrtNavBadge = regexp.MustCompile(`href="/console/" data-key="o"[^>]*>.*?<span class="count" data-badge="queue"[^>]*>(\d+)</span>`)

// The queue lists what waits for a signature, each batchable one with a box
// to choose it into a batch; Home's badge counts them; a signed
// warrant moves to its own section, and a declined one to the history.
func TestWr_QueueAndBadge(t *testing.T) {
	r := newWRT(t)
	a := r.request(wrtCreateChange("one"))
	m := r.request(wrtMergeChange())
	_, err := r.ws.Receipt(r.as(wrtExecAcct), warrants.Receipt{ID: a.ID, Precheck: true, Flags: []string{"large_diff"}})
	require.NoError(t, err)

	body := r.page(warrantsPath)
	require.Contains(t, body, `data-warrants`)
	got := wrtNavBadge.FindStringSubmatch(body)
	require.NotNil(t, got, "what waits is counted on Home's row")
	require.Equal(t, "2", got[1])
	require.Contains(t, body, `data-key="u"`)
	require.Contains(t, body, `value="`+a.ID+`" data-wr-pick`, "create_change is batchable")
	require.NotContains(t, body, `value="`+m.ID+`" data-wr-pick`, "merge_change is not")
	require.Contains(t, body, `data-max="2"`)
	require.Contains(t, body, `data-wr-flag>large_diff<`)
	require.Contains(t, body, `href="/console/warrants/`+m.ID+`"`)
	// A row names its target, which tells two requests for one action apart.
	require.Contains(t, body, `<span class="wr-where-key">change</span> <code>42</code>`)
	require.Contains(t, body, `<span class="wr-where-key">repo</span> <code>example/app</code>`)
	require.Contains(t, body, `aria-label="Review `+wrtCatalog+`/merge_change `, "a row's Review names the warrant it opens")

	var d wrQueueData
	r.data(warrantsPath, &d)
	require.Len(t, d.Awaiting, 2)
	for _, row := range d.Awaiting {
		if row.ID == m.ID {
			require.Equal(t, []wrField{{Name: "change", Value: "42", String: true}, {Name: "repo", Value: "example/app", String: true}}, row.Target)
		}
	}
	require.Equal(t, 2, d.MaxBatch)
	require.Equal(t, 1, d.Batchable)
	require.Empty(t, d.History)

	// Signed, it leaves the queue for "Signed, not yet claimed"; declined,
	// it goes to the history.
	key, err := sshsigtest.NewKey(sshsig.KeyEd25519)
	require.NoError(t, err)
	sig, err := key.Sign(warrant.Namespace, r.warrant(m.ID).Canonical, sshsigtest.Options{})
	require.NoError(t, err)
	_, err = r.ws.AttachSSHSig(r.ctx, warrants.Target{Warrant: m.ID}, sig)
	require.NoError(t, err)
	_, err = r.ws.Decline(r.ctx, a.ID, "console")
	require.NoError(t, err)
	r.data(warrantsPath, &d)
	require.Empty(t, d.Awaiting)
	require.Len(t, d.Signed, 1)
	require.Equal(t, m.ID, d.Signed[0].ID)
	require.Len(t, d.History, 1)
	require.Equal(t, store.WarrantDeclined, d.History[0].State)
	require.Nil(t, wrtNavBadge.FindStringSubmatch(r.page(warrantsPath)), "a queue badge hides while nothing waits")
}

// A warrant's page renders every field from its canonical bytes as
// structured data: the catalog's action, the target and object hashes, the
// preconditions with their descriptions, the expiry relative and absolute,
// the requester, the justification as a labeled quote, the precheck flags
// and the hash in groups -- with markup escaped and invisible characters
// drawn as marked escapes.
func TestWr_WarrantPageFields(t *testing.T) {
	r := newWRT(t)
	req := wrtCreateChange("fix \u200bthe <b>build</b>")
	req.Justification = "line one\nline two <script>alert(1)</script> \u200e"
	req.Mission = "keep the build green"
	res := r.request(req)
	_, err := r.ws.Receipt(r.as(wrtExecAcct), warrants.Receipt{ID: res.ID, Precheck: true, Flags: []string{"touches:ci"}})
	require.NoError(t, err)

	body := r.page(warrantsPath + "/" + res.ID)
	require.Contains(t, body, `data-warrant-page="`+res.ID+`"`)
	require.Contains(t, body, "Open a change request", "the catalog's title for the action")
	require.Contains(t, body, "data-wr-executor")
	require.Contains(t, body, "<code>create_change</code> in catalog <code>example-code-host</code>")
	// Params and target: names and values, escaped.
	require.Contains(t, body, `data-wr-params`)
	require.Contains(t, body, `fix <span class="wr-esc" title="U+200B, an invisible or reordering character, drawn as an escape">\u200b</span>the &lt;b&gt;build&lt;/b&gt;`)
	require.NotContains(t, body, "<b>build</b>")
	require.Contains(t, body, `data-wr-target`)
	require.Contains(t, body, "example/app")
	// Objects: each hash with its algorithm, in groups.
	require.Contains(t, body, `data-wr-objects`)
	require.Contains(t, body, `<span class="badge quiet compact">sha1</span> <code class="wr-hash"><span>11111111</span>`)
	// Preconditions with the catalog's description.
	require.Contains(t, body, `<code>head_unchanged</code> <span>head is still the signed commit</span>`)
	// Expiry: relative and absolute.
	expiry := body[strings.Index(body, "data-wr-expiry"):]
	expiry = expiry[:strings.Index(expiry, "</dl>")]
	require.Contains(t, expiry, "data-left")
	require.Contains(t, expiry, `data-clock="date"`)
	// The requester, as Seamless identified it, and the mission, labeled
	// self-reported.
	require.Contains(t, body, "data-wr-requester")
	require.Contains(t, body, "<code>"+wrtDispatcher+"</code>")
	require.Contains(t, body, "keep the build green <span class=\"faint\">(self-reported)</span>")
	// The justification: a labeled quote, its lines kept, its markup escaped.
	require.Contains(t, body, `<figcaption class="wr-label">The requester's words</figcaption>`)
	require.Contains(t, body, "line one\nline two &lt;script&gt;alert(1)&lt;/script&gt; <span class=\"wr-esc\"")
	require.NotContains(t, body, "<script>alert(1)</script>")
	// The executor's flags.
	require.Contains(t, body, `data-wr-flag>touches:ci<`)
	// The hash, grouped, and the canonical bytes with their download.
	var groups strings.Builder
	for _, g := range wrGroups(res.Hash, 8) {
		groups.WriteString("<span>" + g + "</span>")
	}
	require.Contains(t, body, `<code class="wr-hash" data-wr-hash>`+groups.String()+`</code>`)
	require.Contains(t, body, `href="/console/warrants/`+res.ID+`/bytes" download`)
	require.Contains(t, body, `id="wr-tighten-title"`)
	require.Contains(t, body, `action="/console/warrants/`+res.ID+`/decline"`)
	require.NotContains(t, body, `/revoke"`, "a requested warrant is declined, not revoked")

	var d wrWarrantData
	r.data(warrantsPath+"/"+res.ID, &d)
	require.True(t, d.Parsed)
	require.Equal(t, res.Hash, d.Hash)
	require.Equal(t, wrtExecutor, d.Executor)
	require.Equal(t, []wrField{{Name: "title", Value: "fix \u200bthe <b>build</b>", String: true}}, d.Params)
	require.Equal(t, []wrObject{{Name: "base", Alg: "sha1", Hex: strings.Repeat("2", 40)}, {Name: "head", Alg: "sha1", Hex: strings.Repeat("1", 40)}},
		[]wrObject{{Name: d.Objects[0].Name, Alg: d.Objects[0].Alg, Hex: d.Objects[0].Hex}, {Name: d.Objects[1].Name, Alg: d.Objects[1].Alg, Hex: d.Objects[1].Hex}})
	require.Equal(t, []wrPrecondition{{ID: "head_unchanged", Description: "head is still the signed commit"}}, d.Preconditions)
	require.Len(t, d.Prechecks, 1)
	require.Equal(t, []string{"touches:ci"}, d.Prechecks[0].Flags)
	require.True(t, d.Signing.Open)
	require.ElementsMatch(t, []string{warrant.ProofPasskey, warrant.ProofSSHSIG}, d.Signing.ProofKinds)
	require.Equal(t, string(r.warrant(res.ID).Canonical), d.Canonical)
	require.True(t, d.CanDecline)
	require.False(t, d.CanRevoke)

	// Without a passkey under the relying party, the page sends the owner to
	// Approvers; with one, on the passkey origin, it offers the ceremony.
	require.Contains(t, body, "data-needs-passkey")
	r.enroll("laptop")
	body = r.page(warrantsPath + "/" + res.ID)
	require.Contains(t, body, `id="wr-passkey-form"`)
	require.Contains(t, body, `data-wr-way="sshsig"`)

	rr := r.do(wrtBrowser(http.MethodGet, warrantsPath+"/01JZZZZZZZZZZZZZZZZZZZZZZZ", nil))
	require.Equal(t, http.StatusNotFound, rr.Code)
}

// The page's escapes: controls, bidi marks, separators and format
// characters drawn as marked escapes; invalid bytes as \xNN; markup escaped.
func TestWr_Shown(t *testing.T) {
	require.Equal(t, `a&lt;b&gt;`, string(wrShown("a<b>", false)))
	got := string(wrShown("x\u202ey\u2066z\u200b\u2028\x00\xff", false))
	for _, esc := range []string{`\u202e`, `\u2066`, `\u200b`, `\u2028`, `\u0000`, `\xff`} {
		require.Contains(t, got, `<span class="wr-esc" title="`, esc)
		require.Contains(t, got, `>`+esc+`</span>`, esc)
	}
	require.Equal(t, "a\nb", string(wrShown("a\nb", true)))
	require.Contains(t, string(wrShown("a\nb", false)), `>\n</span>`)
	require.Equal(t, `x\u202ey\t\xff`, wrPlain("x\u202ey\t\xff"))
	require.Equal(t, "plain words", wrPlain("plain words"))
	require.Equal(t, []string{"abcd", "efgh", "ij"}, wrGroups("abcdefghij", 4))
}

// The passkey ceremony: its challenge is the warrant's hash, user
// verification is required, and the assertion it keeps verifies at an
// executor through the warrant library, against the keys document the
// Approvers page exports. Only a browser runs it; a replay signs nothing
// more.
func TestWr_PasskeyCeremonyVerifiesOffline(t *testing.T) {
	r := newWRT(t)
	res := r.request(wrtMergeChange())
	other := r.request(wrtMergeChange())
	a := r.enroll("laptop")

	status, begun := r.postJSON(warrantsPath+"/"+res.ID+"/passkey/begin", url.Values{})
	require.Equal(t, http.StatusOK, status, string(begun["error"]))
	require.Equal(t, res.Hash, wrtString(t, begun["hash"]), "the challenge is the warrant's hash")
	var opts struct {
		PublicKey struct {
			Challenge        string `json:"challenge"`
			UserVerification string `json:"userVerification"`
		} `json:"publicKey"`
	}
	require.NoError(t, json.Unmarshal(begun["options"], &opts))
	require.Equal(t, "required", opts.PublicKey.UserVerification)
	challenge, err := hex.DecodeString(res.Hash)
	require.NoError(t, err)
	require.Equal(t, base64.RawURLEncoding.EncodeToString(challenge), opts.PublicKey.Challenge)

	// A bearer caller is not a browser: refused at both steps.
	for _, step := range []string{"begin", "finish"} {
		rr := r.do(wrtJSON(wrtBearer(http.MethodPost, warrantsPath+"/"+other.ID+"/passkey/"+step, url.Values{"response": {"{}"}})))
		require.Equal(t, http.StatusForbidden, rr.Code, step)
		require.Contains(t, rr.Body.String(), "signed with a passkey in a browser", step)
	}

	done := r.sign(a, res.ID)
	require.Equal(t, []string{res.ID}, wrtStrings(t, done["signed"]))
	require.Equal(t, "laptop", wrtString(t, done["passkey"]))
	require.Equal(t, store.WarrantSigned, r.warrant(res.ID).State)
	proof := r.proofOf(res.ID)
	require.Equal(t, warrant.ProofPasskey, proof.Kind)
	require.Equal(t, store.WarrantProofVerified, proof.Checked)

	got, err := wrtVerifier(t, r.keys(), nil).Verify(r.ctx, warrant.Request{Canonical: r.warrant(res.ID).Canonical,
		Proof: proof.Proof, Now: time.Now()})
	require.NoError(t, err)
	require.Equal(t, res.Hash, got.HashHex())
	require.Equal(t, warrant.ProofPasskey, got.Proof)
	require.Equal(t, warrant.CoversWarrant, got.Covers)

	// The same assertion again, or over the other warrant, signs nothing.
	resp, err := a.Get(begun["options"], approverOrigin)
	require.NoError(t, err)
	status, out := r.postJSON(warrantsPath+"/"+res.ID+"/passkey/finish", url.Values{"response": {string(resp)}})
	require.Equal(t, http.StatusConflict, status, string(out["error"]))
	status, out = r.postJSON(warrantsPath+"/"+other.ID+"/passkey/finish", url.Values{"response": {string(resp)}})
	require.NotEqual(t, http.StatusOK, status, string(out["error"]))
	require.Equal(t, store.WarrantRequested, r.warrant(other.ID).State)

	// The signed page says so, and offers revoke instead of decline.
	body := r.page(warrantsPath + "/" + res.ID)
	require.Contains(t, body, "data-wr-proofs")
	require.Contains(t, body, "<strong>laptop</strong>")
	require.Contains(t, body, `action="/console/warrants/`+res.ID+`/revoke"`)
	require.NotContains(t, body, `id="wr-passkey-form"`)
}

// A passkey under another relying party signs nothing: an executor pins
// only this one's, so the ceremony offers none and the page says to add one.
func TestWr_PasskeyCeremonyNeedsAKeyHere(t *testing.T) {
	r := newWRT(t)
	res := r.request(wrtMergeChange())
	status, out := r.postJSON(warrantsPath+"/"+res.ID+"/passkey/begin", url.Values{})
	require.Equal(t, http.StatusConflict, status)
	require.Contains(t, wrtString(t, out["error"]), "add one on the Approvers page")

	// publish_release takes an SSHSIG only: no ceremony, and no form.
	rel := r.request(wrtPublishRelease())
	r.enroll("laptop")
	status, out = r.postJSON(warrantsPath+"/"+rel.ID+"/passkey/begin", url.Values{})
	require.Equal(t, http.StatusBadRequest, status, string(out["error"]))
	body := r.page(warrantsPath + "/" + rel.ID)
	require.NotContains(t, body, `data-wr-way="passkey"`)
	require.Contains(t, body, `data-wr-way="sshsig"`)
}

// A batch: chosen on the queue, listed on its page with every warrant's
// hash and flags, signed by one assertion over the batch's hash -- which
// covers exactly the warrants it lists, as an executor verifies. The cap,
// and actions their catalog does not mark batchable, are refused.
func TestWr_BatchCoversExactlyItsWarrants(t *testing.T) {
	r := newWRT(t)
	one := r.request(wrtCreateChange("one"))
	two := r.request(wrtCreateChange("two"))
	three := r.request(wrtCreateChange("three"))
	merge := r.request(wrtMergeChange())
	_, err := r.ws.Receipt(r.as(wrtExecAcct), warrants.Receipt{ID: two.ID, Precheck: true, Flags: []string{"large_diff"}})
	require.NoError(t, err)

	status, out := r.postJSON(warrantsPath+"/batch", url.Values{"id": {one.ID, merge.ID}})
	require.Equal(t, http.StatusConflict, status)
	require.Contains(t, wrtString(t, out["error"]), "not batchable")
	status, out = r.postJSON(warrantsPath+"/batch", url.Values{"id": {one.ID, two.ID, three.ID}})
	require.Equal(t, http.StatusConflict, status)
	require.Contains(t, wrtString(t, out["error"]), "1 to 2 warrants")
	status, out = r.postJSON(warrantsPath+"/batch", url.Values{})
	require.Equal(t, http.StatusConflict, status, string(out["error"]))

	// The form's own answer is the batch's page.
	rr := r.do(wrtBrowser(http.MethodPost, warrantsPath+"/batch", url.Values{"id": {one.ID, two.ID}}))
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	page := rr.Header().Get("Location")
	require.True(t, strings.HasPrefix(page, warrantsPath+"/"), page)
	batchID := strings.TrimPrefix(page, warrantsPath+"/")
	b, ok, err := store.WarrantBatchByID(r.ctx, r.db, batchID)
	require.NoError(t, err)
	require.True(t, ok)

	body := r.page(page)
	require.Contains(t, body, `data-batch-page="`+batchID+`"`)
	require.Contains(t, body, `data-warrant="`+one.ID+`"`)
	require.Contains(t, body, `data-warrant="`+two.ID+`"`)
	require.NotContains(t, body, `data-warrant="`+three.ID+`"`)
	require.Contains(t, body, `<code class="wr-hash wr-member-hash"><span>`+one.Hash[:8]+`</span>`)
	require.Contains(t, body, `data-wr-flag>large_diff<`)
	require.Contains(t, body, `<span>`+b.Hash[:8]+`</span>`)
	var d wrBatchData
	r.data(page, &d)
	require.Len(t, d.Members, 2)
	require.Equal(t, b.Hash, d.Hash)
	require.True(t, d.Signing.Open)

	rr = r.do(wrtBrowser(http.MethodGet, page+"/bytes", nil))
	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, b.Canonical, rr.Body.Bytes())

	a := r.enroll("laptop")
	status, begun := r.postJSON(page+"/passkey/begin", url.Values{})
	require.Equal(t, http.StatusOK, status, string(begun["error"]))
	require.Equal(t, b.Hash, wrtString(t, begun["hash"]), "the challenge is the batch's hash")
	done := r.sign(a, batchID)
	require.Equal(t, []string{one.ID, two.ID}, wrtStrings(t, done["signed"]))
	require.Equal(t, store.WarrantRequested, r.warrant(three.ID).State)

	keys := r.keys()
	proof := r.proofOf(one.ID)
	for _, w := range []warrants.Result{one, two} {
		got, err := wrtVerifier(t, keys, nil).Verify(r.ctx, warrant.Request{Canonical: r.warrant(w.ID).Canonical,
			Proof: r.proofOf(w.ID).Proof, Now: time.Now()})
		require.NoError(t, err, w.ID)
		require.Equal(t, warrant.CoversBatch, got.Covers)
		require.Equal(t, []string{one.Hash, two.Hash}, got.Batch.Warrants)
	}
	_, err = wrtVerifier(t, keys, nil).Verify(r.ctx, warrant.Request{Canonical: r.warrant(three.ID).Canonical,
		Proof: proof.Proof, Now: time.Now()})
	require.Equal(t, warrant.CodeNotInBatch, warrant.CodeOf(err), "the batch's signature covers only what it lists")

	// Signed, the batch page offers no second signature.
	body = r.page(page)
	require.Contains(t, body, "This batch&#39;s signature signed its warrants.")
	require.NotContains(t, body, `id="wr-passkey-form"`)
}

// The ceremony posts to the page's own address, read from its markup: a batch
// page drawn in place over the queue is wired before the browser's address
// moves to it, so an address read from location was the queue's, and signing
// a batch right after choosing it failed.
func TestWr_CeremonyPostsToThePagesOwnAddress(t *testing.T) {
	r := newWRT(t)
	r.enroll("laptop")
	one, two := r.request(wrtCreateChange("one")), r.request(wrtCreateChange("two"))
	status, out := r.postJSON(warrantsPath+"/batch", url.Values{"id": {one.ID, two.ID}})
	require.Equal(t, http.StatusOK, status, string(out["error"]))
	for _, page := range []string{wrtString(t, out["url"]), warrantsPath + "/" + one.ID} {
		body := cspInlined(t, r.page(page))
		require.Contains(t, body, `id="wr-passkey-form" data-wr-passkey data-base="`+page+`"`)
		require.Contains(t, body, "var base = form.getAttribute('data-base');")
	}
}

// An external SSH signature: the page shows the bytes and their download,
// and takes a pasted .sig, which the service checks against those bytes
// before it signs.
func TestWr_SSHSigAttach(t *testing.T) {
	r := newWRT(t)
	res := r.request(wrtPublishRelease())
	canonical := r.warrant(res.ID).Canonical

	body := r.page(warrantsPath + "/" + res.ID)
	require.Contains(t, body, `action="/console/warrants/`+res.ID+`/sshsig"`)
	require.Contains(t, body, "seam warrant sign "+res.ID+" --key &lt;your key&gt;")
	require.Contains(t, body, "ssh-keygen -Y sign -n seamless-warrant -f &lt;your key&gt; warrant-"+res.ID+".json")

	rr := r.do(wrtBrowser(http.MethodGet, warrantsPath+"/"+res.ID+"/bytes", nil))
	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, canonical, rr.Body.Bytes(), "exactly the bytes, nothing added")
	require.Equal(t, `attachment; filename="warrant-`+res.ID+`.json"`, rr.Header().Get("Content-Disposition"))

	key, err := sshsigtest.NewKey(sshsig.KeySKEd25519)
	require.NoError(t, err)
	wrong, err := key.Sign(warrant.Namespace, []byte("other bytes"), sshsigtest.Options{})
	require.NoError(t, err)
	rr = r.do(wrtBrowser(http.MethodPost, warrantsPath+"/"+res.ID+"/sshsig", url.Values{"signature": {string(wrong)}}))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), "?error=")
	status, out := r.postJSON(warrantsPath+"/"+res.ID+"/sshsig", url.Values{"signature": {"  "}})
	require.Equal(t, http.StatusBadRequest, status)
	require.Contains(t, wrtString(t, out["error"]), "BEGIN SSH SIGNATURE")
	require.Equal(t, store.WarrantRequested, r.warrant(res.ID).State)

	good, err := key.Sign(warrant.Namespace, canonical, sshsigtest.Options{})
	require.NoError(t, err)
	rr = r.do(wrtBrowser(http.MethodPost, warrantsPath+"/"+res.ID+"/sshsig", url.Values{"signature": {string(good)}}))
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	require.Contains(t, rr.Header().Get("Location"), "?notice=")
	require.Equal(t, store.WarrantSigned, r.warrant(res.ID).State)
	proof := r.proofOf(res.ID)
	require.Equal(t, key.Fingerprint(), proof.Credential)
	signers, err := warrant.ParseSSHSigners([]byte(key.SignersLine("owner", warrant.Namespace) + "\n"))
	require.NoError(t, err)
	_, err = wrtVerifier(t, nil, signers).Verify(r.ctx, warrant.Request{Canonical: canonical, Proof: proof.Proof, Now: time.Now()})
	require.NoError(t, err)
	body = r.page(warrantsPath + "/" + res.ID)
	require.Contains(t, body, "SSH key <code>"+strings.ReplaceAll(key.Fingerprint(), "+", "&#43;")+"</code>")
	require.Contains(t, body, "checked for form: executors verify the key")
}

// Decline and revoke take nothing back but a click: no proof. Each is
// refused where it does not apply.
func TestWr_DeclineAndRevoke(t *testing.T) {
	r := newWRT(t)
	declined := r.request(wrtMergeChange())
	signed := r.request(wrtMergeChange())

	rr := r.do(wrtBrowser(http.MethodPost, warrantsPath+"/"+declined.ID+"/decline", url.Values{}))
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	require.Contains(t, rr.Header().Get("Location"), "?notice=Declined")
	require.Equal(t, store.WarrantDeclined, r.warrant(declined.ID).State)
	body := r.page(warrantsPath + "/" + declined.ID)
	require.NotContains(t, body, "/decline\"")
	require.NotContains(t, body, `id="wr-tighten-title"`)
	require.Contains(t, body, "only a warrant waiting for a signature is signed")

	status, out := r.postJSON(warrantsPath+"/"+signed.ID+"/revoke", url.Values{})
	require.Equal(t, http.StatusConflict, status, "a requested warrant is declined, not revoked: %s", out["error"])

	key, err := sshsigtest.NewKey(sshsig.KeyEd25519)
	require.NoError(t, err)
	sig, err := key.Sign(warrant.Namespace, r.warrant(signed.ID).Canonical, sshsigtest.Options{})
	require.NoError(t, err)
	_, err = r.ws.AttachSSHSig(r.ctx, warrants.Target{Warrant: signed.ID}, sig)
	require.NoError(t, err)
	status, out = r.postJSON(warrantsPath+"/"+signed.ID+"/decline", url.Values{})
	require.Equal(t, http.StatusConflict, status, string(out["error"]))
	status, out = r.postJSON(warrantsPath+"/"+signed.ID+"/revoke", url.Values{})
	require.Equal(t, http.StatusOK, status, string(out["error"]))
	require.Equal(t, store.WarrantRevoked, wrtString(t, out["state"]))
	require.Equal(t, store.WarrantRevoked, r.warrant(signed.ID).State)
	_, err = r.ws.Claim(r.as(wrtExecAcct), signed.ID, signed.Hash)
	require.Error(t, err, "a revoked warrant is not claimable")
}

// Every Warrants route is the owner's alone: a process an agent started is
// refused, reads included, and nothing changes; the owner's own terminal
// passes.
func TestWr_AgentRefused(t *testing.T) {
	r := newWRT(t)
	res := r.request(wrtCreateChange("one"))
	r.enroll("laptop")
	// The owner's uid on the socket, where the kernel names the caller and
	// the process chain says whether an agent started it.
	socket, ok := r.policy.PeerView(501)
	require.True(t, ok)
	agent := access.WithAgentChain(access.WithView(r.ctx, socket), func() bool { return true })
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, warrantsPath},
		{http.MethodGet, warrantsPath + "/" + res.ID},
		{http.MethodGet, warrantsPath + "/" + res.ID + "/bytes"},
		{http.MethodPost, warrantsPath + "/batch"},
		{http.MethodPost, warrantsPath + "/keys"},
		{http.MethodPost, warrantsPath + "/" + res.ID + "/passkey/begin"},
		{http.MethodPost, warrantsPath + "/" + res.ID + "/passkey/finish"},
		{http.MethodPost, warrantsPath + "/" + res.ID + "/sshsig"},
		{http.MethodPost, warrantsPath + "/" + res.ID + "/decline"},
		{http.MethodPost, warrantsPath + "/" + res.ID + "/revoke"},
	} {
		req := wrtBearer(tc.method, tc.path, url.Values{"id": {res.ID}, "signature": {"x"}, "response": {"{}"}}).WithContext(agent)
		rr := r.do(req)
		require.Equal(t, http.StatusForbidden, rr.Code, "%s %s: %s", tc.method, tc.path, rr.Body.String())
		require.Contains(t, rr.Body.String(), "came from a process an agent started", tc.path)
	}
	require.Equal(t, store.WarrantRequested, r.warrant(res.ID).State)
	_, recorded, err := warrants.LastExport(r.ctx, r.db)
	require.NoError(t, err)
	require.False(t, recorded, "a refused export records nothing")

	terminal := access.WithAgentChain(access.WithView(r.ctx, socket), func() bool { return false })
	rr := r.do(wrtBearer(http.MethodGet, warrantsPath, nil).WithContext(terminal))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
}

// A warrant is not an access request: the access routes, which the
// in-session Touch ID dialog and seam approve answer, know nothing of it,
// and approving its id there signs nothing.
func TestWr_NotAnAccessRequest(t *testing.T) {
	r := newWRT(t)
	res := r.request(wrtMergeChange())
	rr := r.do(wrtBrowser(http.MethodGet, "/console/access/"+res.ID, nil))
	require.Equal(t, http.StatusNotFound, rr.Code)
	for _, proof := range []string{"touchid", "terminal", "passkey"} {
		rr = r.do(wrtJSON(wrtBrowser(http.MethodPost, "/console/access/"+res.ID+"/approve", url.Values{"proof": {proof}, "response": {"{}"}})))
		require.NotEqual(t, http.StatusOK, rr.Code, proof)
	}
	require.Equal(t, store.WarrantRequested, r.warrant(res.ID).State)
	proofs, err := store.WarrantProofsOf(r.ctx, r.db, r.warrant(res.ID))
	require.NoError(t, err)
	require.Empty(t, proofs)
}

// With the feature off the screen is the switched-off page and nothing else
// shows: no sidebar entry, no export on Approvers, no decision lands. With
// peer_auth off there is no such screen at all.
func TestWr_OffShowsNothing(t *testing.T) {
	r := newWRT(t, func(s *wrtSetup) { s.features = config.Features{} })
	res := r.request(wrtMergeChange())
	body := r.page(warrantsPath)
	require.Contains(t, body, `data-feature-off="warrants"`)
	require.NotContains(t, body, `href="/console/warrants"`)
	require.NotContains(t, r.page("/console/settings?s=approvers"), "data-warrant-keys")
	rr := r.do(wrtJSON(wrtBrowser(http.MethodPost, warrantsPath+"/"+res.ID+"/decline", url.Values{})))
	require.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	require.Equal(t, store.WarrantRequested, r.warrant(res.ID).State)

	off := newWRT(t, func(s *wrtSetup) { s.noService = true })
	res = off.request(wrtMergeChange())
	for _, path := range []string{warrantsPath, warrantsPath + "/" + res.ID, warrantsPath + "/" + res.ID + "/bytes"} {
		rr := off.do(wrtBrowser(http.MethodGet, path, nil))
		require.Equal(t, http.StatusNotFound, rr.Code, path)
	}
	rr = off.do(wrtJSON(wrtBrowser(http.MethodPost, warrantsPath+"/"+res.ID+"/decline", url.Values{})))
	require.Equal(t, http.StatusNotFound, rr.Code)
	require.Equal(t, store.WarrantRequested, off.warrant(res.ID).State)
	require.NotContains(t, off.page("/console/"), `href="/console/warrants"`)
}

// Approvers' Export for executors: the passkeys under the relying party with
// their fingerprints; the export is recorded, and the page says when the
// passkeys changed since.
func TestWr_ExportForExecutors(t *testing.T) {
	r := newWRT(t)
	body := r.page("/console/settings?s=approvers")
	require.Contains(t, body, "data-warrant-keys")
	require.NotContains(t, body, "data-keys-current")
	require.NotContains(t, body, "data-keys-changed")

	a := r.enroll("laptop")
	body = r.page("/console/settings?s=approvers")
	require.Contains(t, body, `id="warrant-keys-form"`)
	keys := r.keys()
	require.Equal(t, "localhost", keys.RPID)
	require.Equal(t, []string{approverOrigin}, keys.Origins)
	require.Len(t, keys.Passkeys, 1)
	require.Equal(t, "laptop", keys.Passkeys[0].Name)
	require.True(t, bytes.Equal(a.CredentialID(), keys.Passkeys[0].CredentialID))
	body = r.page("/console/settings?s=approvers")
	require.Contains(t, body, "data-keys-current")
	require.Contains(t, body, keys.Passkeys[0].Fingerprint)

	r.enroll("desk")
	body = r.page("/console/settings?s=approvers")
	require.Contains(t, body, "data-keys-changed")
	require.Len(t, r.keys().Passkeys, 2)
	require.Contains(t, r.page("/console/settings?s=approvers"), "data-keys-current")

	// The bearer export is a POST like the browser's, under the same
	// origin rules.
	rr := r.do(wrtBearer(http.MethodPost, warrantsPath+"/keys", url.Values{}))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	rr = r.do(wrtBearer(http.MethodGet, warrantsPath+"/keys", nil))
	require.NotEqual(t, http.StatusOK, rr.Code, "an export is recorded, so it is never a GET")
}

// A warrant filed from a locked project is absent from the queue, its page,
// its bytes and its decisions, as everything else of that project is.
func TestWr_LockedProjectIsAbsent(t *testing.T) {
	r := newWRT(t, func(s *wrtSetup) { s.lock = true })
	open := r.request(wrtMergeChange())
	req := wrtMergeChange()
	req.SessionID = r.locked
	hidden := r.request(req)

	var d wrQueueData
	r.data(warrantsPath, &d)
	require.Len(t, d.Awaiting, 1)
	require.Equal(t, open.ID, d.Awaiting[0].ID)
	body := r.page(warrantsPath)
	require.NotContains(t, body, hidden.ID)
	got := wrtNavBadge.FindStringSubmatch(body)
	require.NotNil(t, got)
	require.Equal(t, "1", got[1], "the badge counts what the page shows")
	for _, path := range []string{warrantsPath + "/" + hidden.ID, warrantsPath + "/" + hidden.ID + "/bytes"} {
		rr := r.do(wrtBrowser(http.MethodGet, path, nil))
		require.Equal(t, http.StatusNotFound, rr.Code, path)
	}
	status, _ := r.postJSON(warrantsPath+"/"+hidden.ID+"/decline", url.Values{})
	require.Equal(t, http.StatusNotFound, status)
	status, _ = r.postJSON(warrantsPath+"/batch", url.Values{"id": {hidden.ID}})
	require.Equal(t, http.StatusNotFound, status)
	require.Equal(t, store.WarrantRequested, r.warrant(hidden.ID).State)
}
