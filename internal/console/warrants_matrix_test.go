package console

// The warrants matrix (plan family-fences-board-warrants, WR6): warrants end
// to end, in-process. A requester files through the MCP tools as the socket's
// door names it; the owner signs, batches, attaches an SSH signature, revokes
// and renews through the console's own handlers in a signed-in browser; and a
// fake executor -- a program outside Seamless -- lists through the MCP tools,
// verifies offline with the public warrant package's Verifier against the
// keys document the console's Export for executors wrote and an
// allowed_signers file of its own, keeps its own spent-nonce set, claims
// once, checks its live target, and sends a receipt. Each cell is named after
// what it proves.

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/mcp/mcpversion"
	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/sshsig"
	"github.com/arctop/seamless/internal/sshsig/sshsigtest"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/internal/warrants"
	"github.com/arctop/seamless/warrant"
)

// The matrix's principals and its executor's catalog.
const (
	wmRequester = "_example_dispatcher" // uid 502, a requester
	wmExecAcct  = "_example_executor"   // uid 503, the executor's own account
	wmStranger  = "_example_stranger"   // uid 504, a restricted account no requester entry lists
	wmExecutor  = "example-deploy"      // the executor's name and its catalog's
	wmProject   = "example-app"
	wmHead      = "sha1:1111111111111111111111111111111111111111"
	wmBase      = "sha1:2222222222222222222222222222222222222222"
	wmMoved     = "sha1:3333333333333333333333333333333333333333"
)

// wmCatalogDoc is the executor's catalog: open_change may run unsigned and is
// batchable; deploy takes a passkey or an SSH signature; publish_release an
// SSH signature only; standing is a scope action with an hour's grace.
const wmCatalogDoc = `{"type":"seamless.warrant-catalog/1","name":"example-deploy","executor":"example-deploy",
"description":"The example deploy pipeline.","actions":[
{"name":"open_change","kind":"action","title":"Open a change request","description":"Opens a change from head onto base.",
 "params":{"type":"object","additionalProperties":false,"properties":{"title":{"type":"string","maxLength":200}},"required":["title"]},
 "target":["repo"],"objects":["head","base"],"preconditions":[{"id":"head_unchanged","description":"head is still the signed commit"}],
 "tiers":["automatic","passkey","sshsig"],"batchable":true,"max_ttl_s":86400},
{"name":"deploy","kind":"action","title":"Deploy a commit","description":"Deploys one commit to an environment.",
 "params":{"type":"object","additionalProperties":false,"properties":{"environment":{"type":"string","enum":["staging","production"],"maxLength":16}},"required":["environment"]},
 "target":["repo"],"objects":["commit"],"preconditions":[{"id":"checks_green","description":"every required check passed"}],
 "tiers":["passkey","sshsig"],"batchable":false,"max_ttl_s":86400},
{"name":"publish_release","kind":"action","title":"Publish a release","description":"Publishes a release.",
 "params":{"type":"object","additionalProperties":false,"properties":{"version":{"type":"string","maxLength":32}},"required":["version"]},
 "target":["repo"],"objects":["commit"],"preconditions":[],"tiers":["sshsig"],"batchable":false,"max_ttl_s":86400},
{"name":"standing","kind":"scope","title":"Start sessions within a scope","description":"Lets accounts start sessions.",
 "params":{"type":"object","additionalProperties":false,"properties":{}},
 "target":[],"objects":[],"preconditions":[],"tiers":["passkey","sshsig"],"batchable":false,"max_ttl_s":172800,
 "renewal_grace_s":3600}]}`

// wmClock is the warrants service's clock: real time, run ahead by skew, so
// the console (which reads real time) agrees with it until a cell runs it
// ahead past an expiry.
type wmClock struct {
	mu   sync.Mutex
	skew time.Duration
}

func (c *wmClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().UTC().Add(c.skew)
}

func (c *wmClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.skew += d
}

type wmRig struct {
	t     *testing.T
	ctx   context.Context
	db    *sql.DB
	ws    *warrants.Service
	appr  *approval.Service
	clock *wmClock
	mux   http.Handler

	requester, stranger, executorCli *mcpclient.Client
	session, strangerSession         string

	passkey *passkeytest.Authenticator // the owner's, enrolled under the relying party
	sshKey  *sshsigtest.Key            // the owner's security key
	signers []byte                     // the owner's allowed_signers line, as the executor pins it
}

// newWMRig builds the daemon's parts as serve wires them under peer_auth,
// with tiers as the owner's warrants.tiers.
func newWMRig(t *testing.T, tiers map[string]string) *wmRig {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = store.EnsureProject(ctx, db, wmProject, wmProject)
	require.NoError(t, err)

	accounts := map[string]access.Account{
		"owner":     {UID: 501, Name: "owner", Home: "/home/owner"},
		wmRequester: {UID: 502, Name: wmRequester, Home: "/home/d"},
		wmExecAcct:  {UID: 503, Name: wmExecAcct, Home: "/home/e"},
		wmStranger:  {UID: 504, Name: wmStranger, Home: "/home/s"},
	}
	resolve := func(name string) (access.Account, error) {
		if a, ok := accounts[name]; ok {
			return a, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	}
	policy, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner",
		Restricted: config.BareRestricted(wmRequester, wmStranger)}, resolve)
	require.NoError(t, err)

	// The owner's SSH key is a security key made with verify-required; the
	// daemon checks a pasted signature against the same allowed_signers line
	// the executor pins (warrants.ssh_signers).
	sshKey, err := sshsigtest.NewKey(sshsig.KeySKEd25519)
	require.NoError(t, err)
	signers := []byte(sshKey.SignersLine("owner", warrant.Namespace) + "\n")
	signersPath := filepath.Join(dir, "allowed_signers")
	require.NoError(t, os.WriteFile(signersPath, signers, 0o600))

	wc := config.Warrants{
		Requesters: []config.WarrantRequester{{Account: wmRequester, Catalogs: []string{wmExecutor}}},
		Executors: []config.WarrantExecutor{{Account: wmExecAcct, Name: wmExecutor, Catalogs: []string{wmExecutor},
			ClearedFor: []string{wmProject}}},
		Tiers: tiers, SSHSigners: signersPath,
		MaxBatch: config.DefaultWarrantMaxBatch, PendingPerRequester: config.DefaultWarrantPendingPerRequester,
		RequestsPerHour: config.DefaultWarrantRequestsPerHour, DefaultTTL: config.Duration(config.DefaultWarrantTTL),
		ExpiringLead: config.Duration(config.DefaultWarrantExpiringLead),
	}
	policy, err = policy.WithExecutors(wc.Executors, resolve)
	require.NoError(t, err)
	rec := events.NewRecorder(db)
	clock := &wmClock{}
	ws, err := warrants.New(warrants.Config{DB: db, Events: rec, Warrants: wc, ConsoleURL: approverOrigin, Now: clock.Now})
	require.NoError(t, err)
	v, err := passkey.New(passkey.Config{RPID: "localhost", Origins: []string{approverOrigin}})
	require.NoError(t, err)
	appr := approval.New(approval.Config{DB: db, Passkeys: v, Origins: []string{approverOrigin}, Events: rec})

	cs, err := New(Config{DB: db, Events: rec, APIKey: testKey, Level: "advanced", Features: config.Features{Warrants: true},
		PeerAuth: true, Approvals: appr, Warrants: ws, WarrantRenewals: ws})
	require.NoError(t, err)
	consoleMux := http.NewServeMux()
	cs.Register(consoleMux)
	owner := policy.OwnerView()
	r := &wmRig{t: t, ctx: ctx, db: db, ws: ws, appr: appr, clock: clock, sshKey: sshKey, signers: signers,
		mux: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			req = req.WithContext(access.WithView(req.Context(), owner)) // the owner's TCP handler
			consoleMux.ServeHTTP(w, req)
		})}

	// MCP, as the socket's door serves each kernel-named uid.
	h := mcp.New(mcp.Config{DB: db, Events: rec, APIKey: testKey, Warrants: ws, Features: config.Features{Warrants: true}}).Handler()
	peer := func(uid uint32) access.View {
		v, ok := policy.PeerView(uid)
		require.True(t, ok, "uid %d", uid)
		if uid != 503 {
			open, err := store.OpenProjectSlugs(ctx, db)
			require.NoError(t, err)
			v = v.WithOpenProjects(open)
		}
		return v
	}
	dial := func(uid uint32) *mcpclient.Client {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			h.ServeHTTP(w, req.WithContext(access.WithView(req.Context(), peer(uid))))
		}))
		t.Cleanup(ts.Close)
		cli, err := mcpclient.NewStreamableHttpClient(ts.URL, transport.WithHTTPHeaders(map[string]string{"Authorization": "Bearer " + testKey}))
		require.NoError(t, err)
		t.Cleanup(func() { _ = cli.Close() })
		require.NoError(t, cli.Start(ctx))
		var init mcpgo.InitializeRequest
		init.Params.ProtocolVersion = mcpversion.Client
		init.Params.ClientInfo = mcpgo.Implementation{Name: "wm", Version: "0"}
		_, err = cli.Initialize(ctx, init)
		require.NoError(t, err)
		return cli
	}
	r.requester, r.executorCli, r.stranger = dial(502), dial(503), dial(504)
	session := func(uid uint32) string {
		id, err := core.NewID()
		require.NoError(t, err)
		now := time.Now().UTC()
		require.NoError(t, store.CreateSession(access.WithView(ctx, peer(uid)), db, core.Session{ID: id,
			Name: "sess/" + strings.ToLower(id[20:]), ProjectSlug: wmProject, Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
		return id
	}
	r.session, r.strangerSession = session(502), session(504)

	// The executor declares its catalog through its own tool.
	declared := r.call(r.executorCli, mcp.WarrantCatalogTool, map[string]any{"catalog": wmCatalogDoc})
	require.Equal(t, true, declared["changed"])

	// The owner enrolls a passkey under the relying party.
	r.passkey, err = passkeytest.New(true)
	require.NoError(t, err)
	enrollPasskeyByCode(t, db, appr, r.passkey, "example-laptop")
	return r
}

// call runs a tool and decodes its answer, which must not be an error.
func (r *wmRig) call(cli *mcpclient.Client, name string, args map[string]any) map[string]any {
	r.t.Helper()
	text, isErr := r.callRaw(cli, name, args)
	require.False(r.t, isErr, "%s failed: %s", name, text)
	var out map[string]any
	require.NoError(r.t, json.Unmarshal([]byte(text), &out), text)
	return out
}

// refused runs a tool that must answer an error, and returns its text.
func (r *wmRig) refused(cli *mcpclient.Client, name string, args map[string]any) string {
	r.t.Helper()
	text, isErr := r.callRaw(cli, name, args)
	require.True(r.t, isErr, "%s must be refused, answered %s", name, text)
	return text
}

func (r *wmRig) callRaw(cli *mcpclient.Client, name string, args map[string]any) (string, bool) {
	r.t.Helper()
	res, err := cli.CallTool(r.ctx, mcpgo.CallToolRequest{Params: mcpgo.CallToolParams{Name: name, Arguments: args}})
	require.NoError(r.t, err, "%s transport error", name)
	for _, c := range res.Content {
		if tc, ok := c.(mcpgo.TextContent); ok {
			return tc.Text, res.IsError
		}
	}
	r.t.Fatalf("%s answered no text", name)
	return "", false
}

// request files a warrant through warrant_request, as the requester's
// session, and returns its id.
func (r *wmRig) request(args map[string]any) map[string]any {
	r.t.Helper()
	args["session"] = r.session
	return r.call(r.requester, mcp.WarrantRequestTool, args)
}

func wmDeploy() map[string]any {
	return map[string]any{"catalog": wmExecutor, "action": "deploy", "params": map[string]any{"environment": "production"},
		"target": map[string]any{"repo": "example/app"}, "objects": map[string]any{"commit": wmHead},
		"justification": "every required check passed"}
}

func wmOpenChange(title string) map[string]any {
	return map[string]any{"catalog": wmExecutor, "action": "open_change", "params": map[string]any{"title": title},
		"target": map[string]any{"repo": "example/app"}, "objects": map[string]any{"head": wmHead, "base": wmBase},
		"justification": "the change is ready"}
}

func wmPublish() map[string]any {
	return map[string]any{"catalog": wmExecutor, "action": "publish_release", "params": map[string]any{"version": "v1.2.3"},
		"target": map[string]any{"repo": "example/app"}, "objects": map[string]any{"commit": wmHead},
		"justification": "the release notes are written"}
}

func wmStanding() map[string]any {
	return map[string]any{"catalog": wmExecutor, "action": "standing", "params": map[string]any{},
		"scope": map[string]any{"accounts": []any{wmRequester}, "projects": []any{wmProject}, "plans": []any{"example-plan"},
			"session_budget": 4, "urgent": false, "renewal_period_s": 86400},
		"justification": "a night's work"}
}

// browser is a request from the owner's signed-in browser on the passkey
// origin, asking for JSON.
func (r *wmRig) browser(method, path string, form url.Values) *httptest.ResponseRecorder {
	r.t.Helper()
	rr := httptest.NewRecorder()
	r.mux.ServeHTTP(rr, wrtJSON(wrtBrowser(method, path, form)))
	return rr
}

// sign is the warrant page's passkey ceremony over target, a warrant or a
// batch: begin, the authenticator's assertion over the challenge it was
// given, finish. It returns the warrants it signed.
func (r *wmRig) sign(target string) []string {
	r.t.Helper()
	base := warrantsPath + "/" + target + "/passkey"
	rr := r.browser(http.MethodPost, base+"/begin", url.Values{})
	require.Equal(r.t, http.StatusOK, rr.Code, rr.Body.String())
	var begun struct {
		Options json.RawMessage `json:"options"`
	}
	require.NoError(r.t, json.Unmarshal(rr.Body.Bytes(), &begun))
	resp, err := r.passkey.Get(begun.Options, approverOrigin)
	require.NoError(r.t, err)
	rr = r.browser(http.MethodPost, base+"/finish", url.Values{"response": {string(resp)}})
	require.Equal(r.t, http.StatusOK, rr.Code, rr.Body.String())
	var done struct {
		Signed []string `json:"signed"`
	}
	require.NoError(r.t, json.Unmarshal(rr.Body.Bytes(), &done))
	return done.Signed
}

// sshSign is the owner's terminal: an SSHSIG over the warrant's canonical
// bytes in namespace seamless-warrant, attached on the warrant's page.
func (r *wmRig) sshSign(id string) {
	r.t.Helper()
	sig, err := r.sshKey.Sign(warrant.Namespace, r.stored(id).Canonical, sshsigtest.Options{})
	require.NoError(r.t, err)
	rr := r.browser(http.MethodPost, warrantsPath+"/"+id+"/sshsig", url.Values{"signature": {string(sig)}})
	require.Equal(r.t, http.StatusOK, rr.Code, rr.Body.String())
}

func (r *wmRig) stored(id string) store.Warrant {
	r.t.Helper()
	w, ok, err := store.WarrantByID(r.ctx, r.db, id)
	require.NoError(r.t, err)
	require.True(r.t, ok, id)
	return w
}

// executor is a fake executor: it pins the keys the console's Export for
// executors wrote and the owner's allowed_signers line, its own catalog and
// a nonce set of its own, and reads its clock from the rig's.
func (r *wmRig) executor() *wmFake {
	r.t.Helper()
	rr := r.browser(http.MethodPost, warrantsPath+"/keys", url.Values{})
	require.Equal(r.t, http.StatusOK, rr.Code, rr.Body.String())
	keys, err := warrant.ParseKeys(rr.Body.Bytes())
	require.NoError(r.t, err)
	require.Len(r.t, keys.Passkeys, 1, "the owner's passkey is pinned")
	signers, err := warrant.ParseSSHSigners(r.signers)
	require.NoError(r.t, err)
	cat, err := warrant.ParseCatalog([]byte(wmCatalogDoc))
	require.NoError(r.t, err)
	return &wmFake{r: r, live: map[string]string{"commit": wmHead, "head": wmHead, "base": wmBase},
		v: &warrant.Verifier{Audience: wmExecutor, Catalogs: []*warrant.Catalog{cat}, Keys: keys, Signers: signers,
			Nonces: &warrant.MemoryNonces{}}}
}

type wmFake struct {
	r *wmRig
	v *warrant.Verifier
	// live is the target as it stands: each object's current hash.
	live map[string]string
}

// wmHeld is what the executor holds of a warrant: its bytes and proof.
type wmHeld struct {
	ID        string
	Canonical []byte
	Proof     []byte // nil for an automatic warrant
}

// fetch reads warrant id as warrant_list answers its executor.
func (e *wmFake) fetch(id string) wmHeld {
	e.r.t.Helper()
	text, isErr := e.r.callRaw(e.r.executorCli, mcp.WarrantListTool, map[string]any{"id": id})
	require.False(e.r.t, isErr, text)
	var out struct {
		Warrants []struct {
			Canonical string          `json:"canonical"`
			Proof     json.RawMessage `json:"proof"`
		} `json:"warrants"`
	}
	require.NoError(e.r.t, json.Unmarshal([]byte(text), &out), text)
	require.Len(e.r.t, out.Warrants, 1, "the executor sees warrant %s", id)
	b, err := base64.RawURLEncoding.DecodeString(out.Warrants[0].Canonical)
	require.NoError(e.r.t, err)
	return wmHeld{ID: id, Canonical: b, Proof: out.Warrants[0].Proof}
}

// verify runs checks 1 to 10 at the rig's clock: "" when every check
// passed, else the refusal's code.
func (e *wmFake) verify(h wmHeld) (*warrant.Verified, warrant.Code) {
	e.r.t.Helper()
	got, err := e.v.Verify(e.r.ctx, warrant.Request{Canonical: h.Canonical, Proof: h.Proof, Now: e.r.clock.Now()})
	if err != nil {
		code := warrant.CodeOf(err)
		require.NotEmpty(e.r.t, code, "a local failure, not a refusal: %v", err)
		return nil, code
	}
	return got, ""
}

// wmOutcome is how far a run got.
type wmOutcome struct {
	Refused  warrant.Code // the verification's refusal code
	Claim    string       // the claim's refusal, when Seamless refused it
	Receipt  string       // the receipt sent: executed, or refused
	Reason   string       // a refused receipt's reason
	Verified *warrant.Verified
}

// run is the spec's whole flow for what the executor holds: verify, claim
// with the hash it computed, spend the nonce, check the objects against the
// live target, act, receipt. It stops at the first step that refuses, and
// never acts past one.
func (e *wmFake) run(h wmHeld) wmOutcome {
	e.r.t.Helper()
	got, code := e.verify(h)
	if code != "" {
		return wmOutcome{Refused: code}
	}
	out := wmOutcome{Verified: got}
	text, isErr := e.r.callRaw(e.r.executorCli, mcp.WarrantClaimTool, map[string]any{"id": h.ID, "hash": got.HashHex()})
	if isErr {
		out.Claim = text
		return out
	}
	require.NoError(e.r.t, e.v.Nonces.Spend(e.r.ctx, got.Warrant.Nonce, got.KeepNonceUntil))
	for name, hash := range got.Warrant.Objects {
		if e.live[name] != hash {
			out.Receipt, out.Reason = store.WarrantOutcomeRefused, "object_mismatch"
			e.r.call(e.r.executorCli, mcp.WarrantReceiptTool, map[string]any{"id": h.ID, "outcome": out.Receipt, "reason": out.Reason,
				"detail": name + " moved since the warrant was signed"})
			return out
		}
	}
	out.Receipt = store.WarrantOutcomeExecuted
	e.r.call(e.r.executorCli, mcp.WarrantReceiptTool, map[string]any{"id": h.ID, "outcome": out.Receipt,
		"refs": map[string]any{"run": "example-run-1"}})
	return out
}

// validity is the validity read an executor makes of a scope warrant's chain.
func (e *wmFake) validity(chain string) (status string, held wmHeld, renews string) {
	e.r.t.Helper()
	text, isErr := e.r.callRaw(e.r.executorCli, mcp.WarrantListTool, map[string]any{"chain": chain})
	require.False(e.r.t, isErr, text)
	var out struct {
		Status  string `json:"status"`
		Warrant struct {
			ID        string          `json:"id"`
			Canonical string          `json:"canonical"`
			Proof     json.RawMessage `json:"proof"`
			Renews    string          `json:"renews"`
		} `json:"warrant"`
	}
	require.NoError(e.r.t, json.Unmarshal([]byte(text), &out), text)
	b, err := base64.RawURLEncoding.DecodeString(out.Warrant.Canonical)
	require.NoError(e.r.t, err)
	return out.Status, wmHeld{ID: out.Warrant.ID, Canonical: b, Proof: out.Warrant.Proof}, out.Warrant.Renews
}

// wmForge flips one bit of a passkey proof's signature.
func wmForge(t *testing.T, proof []byte) []byte {
	t.Helper()
	var p map[string]any
	require.NoError(t, json.Unmarshal(proof, &p))
	sig, err := base64.RawURLEncoding.DecodeString(p["signature"].(string))
	require.NoError(t, err)
	sig[len(sig)/2] ^= 0x01
	p["signature"] = base64.RawURLEncoding.EncodeToString(sig)
	out, err := json.Marshal(p)
	require.NoError(t, err)
	return out
}

func TestWarrantsMatrix(t *testing.T) {
	cells := []struct {
		name  string
		tiers map[string]string
		run   func(t *testing.T, r *wmRig)
	}{
		{name: "valid_passkey_warrant", run: func(t *testing.T, r *wmRig) {
			res := r.request(wmDeploy())
			require.Equal(t, "signed", res["tier"])
			id := res["id"].(string)
			require.Equal(t, []string{id}, r.sign(id))
			e := r.executor()
			out := e.run(e.fetch(id))
			require.Empty(t, out.Refused)
			require.Empty(t, out.Claim)
			require.Equal(t, res["hash"], out.Verified.HashHex(), "the hash it computed is the one Seamless filed")
			require.Equal(t, warrant.ProofPasskey, out.Verified.Proof)
			require.Equal(t, store.WarrantOutcomeExecuted, out.Receipt)
			require.Equal(t, store.WarrantExecuted, r.stored(id).State)
		}},
		{name: "forged_signature", run: func(t *testing.T, r *wmRig) {
			id := r.request(wmDeploy())["id"].(string)
			r.sign(id)
			e := r.executor()
			h := e.fetch(id)
			h.Proof = wmForge(t, h.Proof)
			require.Equal(t, wmOutcome{Refused: warrant.CodeBadSignature}, e.run(h))
			require.Equal(t, store.WarrantSigned, r.stored(id).State, "a forgery is never claimed")
		}},
		{name: "replayed_nonce", run: func(t *testing.T, r *wmRig) {
			id := r.request(wmDeploy())["id"].(string)
			r.sign(id)
			e := r.executor()
			h := e.fetch(id)
			require.Equal(t, store.WarrantOutcomeExecuted, e.run(h).Receipt)
			// The same bytes and proof again, captured and resent: the
			// executor's own nonce set refuses them before any claim.
			require.Equal(t, wmOutcome{Refused: warrant.CodeReplayed}, e.run(h))
		}},
		{name: "expired_warrant", run: func(t *testing.T, r *wmRig) {
			args := wmDeploy()
			args["expires_in_s"] = 600
			id := r.request(args)["id"].(string)
			r.sign(id)
			e := r.executor()
			h := e.fetch(id)
			r.clock.advance(time.Hour)
			require.Equal(t, wmOutcome{Refused: warrant.CodeExpired}, e.run(h))
			// Seamless refuses the claim too, and settles the warrant.
			text := r.refused(r.executorCli, mcp.WarrantClaimTool, map[string]any{"id": id, "hash": r.stored(id).Hash})
			require.Contains(t, text, "do not act on it")
			require.Equal(t, store.WarrantExpired, r.stored(id).State)
		}},
		{name: "mismatched_object_hash", run: func(t *testing.T, r *wmRig) {
			id := r.request(wmDeploy())["id"].(string)
			r.sign(id)
			e := r.executor()
			h := e.fetch(id)
			// Bytes whose object hash was changed after the signature are
			// no longer what the passkey signed.
			tampered := h
			tampered.Canonical = []byte(strings.Replace(string(h.Canonical), wmHead, wmMoved, 1))
			require.NotEqual(t, h.Canonical, tampered.Canonical)
			require.Equal(t, wmOutcome{Refused: warrant.CodeWrongChallenge}, e.run(tampered))
			// The live target moved since the signature: verified and
			// claimed, then refused at the object check, before acting.
			e.live["commit"] = wmMoved
			out := e.run(h)
			require.Empty(t, out.Refused)
			require.Empty(t, out.Claim)
			require.Equal(t, store.WarrantOutcomeRefused, out.Receipt)
			require.Equal(t, "object_mismatch", out.Reason)
			require.Equal(t, store.WarrantRefused, r.stored(id).State)
		}},
		{name: "batch", run: func(t *testing.T, r *wmRig) {
			one := r.request(wmOpenChange("one"))["id"].(string)
			two := r.request(wmOpenChange("two"))["id"].(string)
			outside := r.request(wmOpenChange("outside"))["id"].(string)
			rr := r.browser(http.MethodPost, warrantsPath+"/batch", url.Values{"id": {one, two}})
			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
			var batch struct {
				Batch string `json:"batch"`
			}
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &batch))
			require.ElementsMatch(t, []string{one, two}, r.sign(batch.Batch), "one signature signs exactly the batch's warrants")
			e := r.executor()
			for _, id := range []string{one, two} {
				h := e.fetch(id)
				out := e.run(h)
				require.Empty(t, out.Refused, id)
				require.Equal(t, warrant.CoversBatch, out.Verified.Covers)
				require.Equal(t, store.WarrantOutcomeExecuted, out.Receipt)
			}
			// The batch's proof does not cover a warrant it does not list.
			stray := e.fetch(one)
			stray.Canonical = r.stored(outside).Canonical
			_, code := e.verify(stray)
			require.Equal(t, warrant.CodeNotInBatch, code)
			require.Equal(t, store.WarrantRequested, r.stored(outside).State)
		}},
		{name: "external_detached_sshsig", run: func(t *testing.T, r *wmRig) {
			id := r.request(wmPublish())["id"].(string)
			r.sshSign(id)
			e := r.executor()
			out := e.run(e.fetch(id))
			require.Empty(t, out.Refused)
			require.Equal(t, warrant.ProofSSHSIG, out.Verified.Proof)
			require.Equal(t, store.WarrantOutcomeExecuted, out.Receipt)
			// An executor that pins another key refuses the same proof.
			other, err := sshsigtest.NewKey(sshsig.KeySKEd25519)
			require.NoError(t, err)
			e.v.Signers, err = warrant.ParseSSHSigners([]byte(other.SignersLine("owner", warrant.Namespace) + "\n"))
			require.NoError(t, err)
			e.v.Nonces = &warrant.MemoryNonces{}
			_, code := e.verify(e.fetch(id))
			require.Equal(t, warrant.CodeSSHUnlisted, code)
		}},
		{name: "unauthorized_requester", run: func(t *testing.T, r *wmRig) {
			args := wmDeploy()
			args["session"] = r.strangerSession
			text := r.refused(r.stranger, mcp.WarrantRequestTool, args)
			require.Contains(t, text, "not a requester")
			n, err := store.ListWarrants(r.ctx, r.db, store.WarrantFilter{Limit: -1})
			require.NoError(t, err)
			require.Empty(t, n, "nothing was filed")
			var refusals int
			require.NoError(t, r.db.QueryRowContext(r.ctx, `SELECT COUNT(*) FROM events WHERE kind = ? AND payload LIKE ?`,
				string(core.EventAccessRefused), "%"+warrants.SurfaceRequest+"%").Scan(&refusals))
			require.Equal(t, 1, refusals, "the refusal is recorded, surface warrant_request")
			listed := r.call(r.executorCli, mcp.WarrantListTool, map[string]any{})
			require.EqualValues(t, 0, listed["count"])
		}},
		{name: "second_claim", run: func(t *testing.T, r *wmRig) {
			id := r.request(wmDeploy())["id"].(string)
			r.sign(id)
			e := r.executor()
			h := e.fetch(id)
			require.Equal(t, store.WarrantOutcomeExecuted, e.run(h).Receipt)
			// Another run of the executor that lost its nonce set (a restart
			// with nothing kept) verifies the same warrant -- and Seamless's
			// single claim refuses it, so it does not act.
			again := r.executor()
			out := again.run(h)
			require.Empty(t, out.Refused)
			require.Contains(t, out.Claim, "already claimed")
			require.Empty(t, out.Receipt)
			require.Equal(t, store.WarrantExecuted, r.stored(id).State)
		}},
		{name: "scope_renewal_chain_and_expiry", run: func(t *testing.T, r *wmRig) {
			first := r.request(wmStanding())
			chain := first["id"].(string)
			require.Equal(t, chain, first["chain"])
			e := r.executor()
			status, _, _ := e.validity(chain)
			require.Equal(t, warrants.ValidityNone, status, "nothing is in force until the owner signs")
			r.sign(chain)
			status, held, _ := e.validity(chain)
			require.Equal(t, warrants.ValidityValid, status)
			require.Equal(t, chain, held.ID)
			firstHeld := held
			got, code := e.verify(held)
			require.Empty(t, code)
			require.Equal(t, warrant.KindScope, got.Warrant.Kind)
			require.Contains(t, r.refused(r.executorCli, mcp.WarrantClaimTool, map[string]any{"id": chain, "hash": got.HashHex()}),
				"never claimed")

			// The requester renews; the owner reads the renewal page, readies
			// it and signs it. The read then answers the renewal.
			renewal := r.call(r.requester, mcp.WarrantRequestTool, map[string]any{"renews": chain, "session": r.session})
			require.Equal(t, chain, renewal["chain"])
			status, held, _ = e.validity(chain)
			require.Equal(t, warrants.ValidityValid, status)
			require.Equal(t, chain, held.ID, "a renewal waiting for the owner changes nothing")
			rr := r.browser(http.MethodGet, warrantsPath+"/"+renewal["id"].(string)+"/renewal", nil)
			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
			rr = r.browser(http.MethodPost, warrantsPath+"/"+renewal["id"].(string)+"/renewal/sign", url.Values{})
			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
			var ready struct {
				ID string `json:"id"`
			}
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &ready))
			r.sign(ready.ID)
			status, held, renews := e.validity(chain)
			require.Equal(t, warrants.ValidityValid, status)
			require.Equal(t, ready.ID, held.ID)
			require.Equal(t, chain, renews)
			_, code = e.verify(held)
			require.Empty(t, code)
			require.Equal(t, store.WarrantSuperseded, r.stored(chain).State)
			_, code = e.verify(firstHeld)
			require.Empty(t, code, "the warrant it renews still verifies offline until its own expiry")

			// No renewal in time: the chain reads expired, and its newest
			// warrant no longer verifies.
			r.clock.advance(26 * time.Hour)
			status, held, _ = e.validity(chain)
			require.Equal(t, warrants.ValidityExpired, status)
			_, code = e.verify(held)
			require.Equal(t, warrant.CodeExpired, code)
		}},
		{name: "automatic_tier", tiers: map[string]string{
			wmExecutor + "/open_change": config.WarrantTierAutomatic,
			// The catalog does not list automatic for deploy: the
			// executor's declared tiers cap the owner's choice.
			wmExecutor + "/deploy": config.WarrantTierAutomatic,
		}, run: func(t *testing.T, r *wmRig) {
			auto := r.request(wmOpenChange("automatic"))
			require.Equal(t, "automatic", auto["tier"])
			e := r.executor()
			h := e.fetch(auto["id"].(string))
			require.Empty(t, h.Proof, "an automatic warrant carries no proof")
			out := e.run(h)
			require.Empty(t, out.Refused)
			require.Equal(t, store.WarrantOutcomeExecuted, out.Receipt)

			capped := r.request(wmDeploy())
			require.Equal(t, "signed", capped["tier"], "deploy stays signed: its catalog does not accept automatic")
			id := capped["id"].(string)
			text := r.refused(r.executorCli, mcp.WarrantClaimTool, map[string]any{"id": id, "hash": capped["hash"]})
			require.Contains(t, text, "not claimable")
			_, code := e.verify(e.fetch(id))
			require.Equal(t, warrant.CodeTierNotAccepted, code, "signed bytes with no proof")
		}},
		{name: "revoked_refused_at_claim", run: func(t *testing.T, r *wmRig) {
			id := r.request(wmDeploy())["id"].(string)
			r.sign(id)
			e := r.executor()
			h := e.fetch(id)
			_, code := e.verify(h)
			require.Empty(t, code, "offline, a revocation cannot show")
			rr := r.browser(http.MethodPost, warrantsPath+"/"+id+"/revoke", url.Values{})
			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
			out := e.run(h)
			require.Empty(t, out.Refused)
			require.Contains(t, out.Claim, "do not act on it")
			require.Empty(t, out.Receipt, "it never acted")
			require.Equal(t, store.WarrantRevoked, r.stored(id).State)
		}},
	}
	for _, c := range cells {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			c.run(t, newWMRig(t, c.tiers))
		})
	}
}
