//go:build darwin || linux

package main

// A paired phone's unlock of a locked project, on serve's own TCP stack
// (plan:phone-app, step A12): the Host guard, the owner's view, the device
// edge with the phones feature on, the relay judge and the real routes, on a
// TLS listener. A phone pairs through the real flow (its two keys' signed
// request, the terminal step's write, a session its transport key opens) and
// unlocks with a signature of its approver key.
//
// The owner API is step A8's and is not built here. unlockdOwnerAPI stands in
// for it under devices.OwnerAPIPrefix: it does what that API does with a
// phone's request, which is to ask the edge who the phone is (devices.PhoneOf)
// and call the console's phone methods. The tests here hold what an unlock
// opens and for whom, whatever serves it; they run again on the real API when
// it is merged.

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/a2a"
	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/console"
	"github.com/arctop/seamless/internal/console/browserproof"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/hooks"
	"github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// unlockdRepo is the repository mapped to the locked project: a hook that
// starts a session there asks for the project.
const unlockdRepo = "/work/finance"

// unlockdDaemon is the relay matrix's daemon (relayvDaemon, whose helpers it
// keeps) with the phones feature on and the stand-in owner API mounted.
type unlockdDaemon struct {
	*relayvDaemon
	console *console.Service
	rec     *events.Recorder
	// leaf is the certificate the listener serves, as a phone names it.
	leaf string
}

// unlockdOptions change the daemon a test builds.
type unlockdOptions struct {
	// keptOut is the file's setting that keeps phones away from locked
	// projects.
	keptOut bool
}

func newUnlockdDaemon(t *testing.T, opts unlockdOptions) *unlockdDaemon {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "seam.db")
	db, err := storetest.OpenFresh(t, dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, store.AdoptLocalHost(ctx, db, relayvHost))
	for _, slug := range []string{relayvFin, relayvOpen} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	require.NoError(t, store.SetProjectIsolation(ctx, db, relayvFin, core.IsolationConfidential))
	require.NoError(t, store.AddRepoMapping(ctx, db, unlockdRepo, relayvFin))

	cfg := config.Defaults()
	cfg.PeerAuth = config.PeerAuth{
		Enabled: true, Owner: "owner",
		Socket:      config.PeerSocket{Path: "/opt/seamless/run/seamlessd.sock"},
		ForceLocked: []string{relayvFin},
		Relays:      map[string]config.PeerRelay{relayvLaptop: {OwnerUID: relayvOwnerUID}},
	}
	require.NoError(t, cfg.Validate())
	policy, err := access.New(cfg.PeerAuth, func(name string) (access.Account, error) {
		if name == "owner" {
			return access.Account{UID: relayvOwnerUID, Name: "owner", Home: "/Users/owner"}, nil
		}
		return access.Account{}, fmt.Errorf("no such account %q", name)
	})
	require.NoError(t, err)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr, err := files.NewManager(dir, db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	ret := retrieve.New(db, nil, config.Defaults().Budgets, nil)
	ret.SetBodyReader(mgr.Store())
	rec := events.NewRecorder(db)
	garden := gardener.New(db, mgr, nil, rec, gardener.Config{}, nil)
	screen := screening.New(screening.Config{DB: db, Files: mgr, Events: rec, Gardener: garden,
		Enabled: func(context.Context) bool { return false }})
	rpID, origins := cfg.RelyingParty()
	verifier, err := passkey.New(passkey.Config{RPID: rpID, Origins: origins})
	require.NoError(t, err)
	svc := approval.New(approval.Config{
		DB: db, Passkeys: verifier, Origins: origins, UserName: "owner", UserDisplayName: "Seamless owner on " + relayvHost,
		Events: rec, Host: relayvHost, LeaseCap: cfg.PeerAuth.LeaseCap(), Programs: relayvPrograms, Logger: logger,
		// The one place this rig turns the phones feature on for the approval
		// service (Config.Phones).
		Phones: true, PhonesKeptOut: opts.keptOut,
	})
	mcpSrv := mcp.New(mcp.Config{
		DB: db, Files: mgr, Retrieve: ret, Events: rec, Gardener: garden, Screening: screen,
		APIKey: relayvKey, LocalHost: relayvHost, Logger: logger, Approvals: svc, OfferAccessRequest: policy.HasLocked(),
	})
	a2aSrv, err := a2a.New(a2a.Config{Retrieve: ret, Events: rec, APIKey: relayvKey, Version: "test",
		Endpoint: "https://127.0.0.1/api/a2a", Logger: logger})
	require.NoError(t, err)
	hooksH := hooks.NewHandler(hooks.Config{DB: db, Retrieve: ret, Events: rec, Files: mgr, APIKey: relayvKey,
		LocalHost: relayvHost, Logger: logger, Screening: screen, RevokeSessionLeases: svc.RevokeSession, Approvals: svc,
		Timeout: paHookTimeout, ToolRulesTimeout: paHookTimeout})
	views, err := store.OpenViews(dbPath, policy.OwnerLocked())
	require.NoError(t, err)
	t.Cleanup(func() { _ = views.Close() })
	base, err := views.For(nil)
	require.NoError(t, err)
	deviceApprovals, err := approval.NewDeviceApprovals(svc)
	require.NoError(t, err)
	// The phones feature on: the edge serves pairing and sessions under
	// devices.OwnerAPIPrefix and marks a phone's requests there.
	pairing := devices.New(devices.Config{DB: db, Events: rec, PeerAuth: true, LocalHost: relayvHost,
		Server: devices.ServerFacts{URL: "https://127.0.0.1", TLS: true}, Logger: logger,
		Approver: deviceApprovals, RelayMapped: relayMappedIn(cfg.PeerAuth), Phones: &devices.PhonesConfig{}})
	consoleSrv, err := console.New(console.Config{
		DB: base, WriteDB: db, Files: mgr, Gardener: garden, Events: rec.ReadingFrom(base), Screening: screen,
		Retrieve: ret, APIKey: relayvKey, DataDir: dir, Approvals: svc, Views: views, Devices: pairing, Logger: logger,
	})
	require.NoError(t, err)
	mux := daemonRoutes{
		healthz: healthzHandler(db, "instance", nil), mcp: mcpSrv.Handler(), a2a: a2aSrv.Handler(),
		agentCard: a2aSrv.CardHandler(), hooks: hooksH, console: consoleSrv,
	}.mux()
	mux.Handle(devices.OwnerAPIPrefix+"/", unlockdOwnerAPI(consoleSrv))

	routes := refusalWatch(screen, ownerHandler(policy, pairing.Edge(relayHandler(policy, storeLeases(db), logger, mux))))
	cert, pool := deviceServerCert(t)
	pairing.ServeLeaf(cert.Certificate[0])
	ts := httptest.NewUnstartedServer(daemonHandler("127.0.0.1:8081", nil, newActivityTracker(time.Now), routes))
	ts.TLS = devices.WithRelayClientAuth(&tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}})
	ts.StartTLS()
	t.Cleanup(func() { closeServer(ts) })

	d := &unlockdDaemon{
		relayvDaemon: &relayvDaemon{db: db, mgr: mgr, policy: policy, svc: svc, pairing: pairing, mux: mux, tcp: ts, pool: pool, logger: logger},
		console:      consoleSrv, rec: rec, leaf: phonemsg.Leaf(cert.Certificate[0]),
	}
	d.finMem = d.plant(t, relayvFin, relayvSecret)
	d.openMem = d.plant(t, relayvOpen, relayvOpenToken)
	return d
}

// unlockdOwnerAPI stands in for the owner API (step A8) behind the edge: a
// phone's session or nothing, and for a phone, the console's own methods.
//
//	POST unlock/{project}/begin   -> PhoneUnlockBegin
//	POST unlock/{project}         -> PhoneUnlockFinish {"unlock","signature"}
//	POST unlock/{project}/end     -> PhoneUnlockEnd
//	GET  unlocks                  -> PhoneUnlocks
//	GET  read?project=&name=      -> WithPhone, then one memory's description
//	                                 through the handle it chose
func unlockdOwnerAPI(cs *console.Service) http.Handler {
	answer := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	refuse := func(w http.ResponseWriter, err error) {
		var paused *approval.PhonePausedError
		status, reason := http.StatusInternalServerError, "server"
		switch {
		case errors.Is(err, approval.ErrPhoneNotLocked):
			status, reason = http.StatusNotFound, "not_locked"
		case errors.Is(err, approval.ErrPhoneKeptOut):
			status, reason = http.StatusForbidden, "kept_out"
		case errors.As(err, &paused):
			status, reason = http.StatusTooManyRequests, "paused"
		case errors.Is(err, approval.ErrPhoneTicket):
			status, reason = http.StatusForbidden, "ticket"
		case errors.Is(err, approval.ErrPhoneSignature):
			status, reason = http.StatusForbidden, "signature"
		}
		answer(w, status, map[string]string{"reason": reason, "error": err.Error()})
	}
	phone := func(h func(http.ResponseWriter, *http.Request, devices.Phone)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			p, ok := devices.PhoneOf(r.Context())
			if !ok {
				answer(w, http.StatusUnauthorized, map[string]string{"reason": "session"})
				return
			}
			h(w, r, p)
		}
	}
	mux := http.NewServeMux()
	pre := devices.OwnerAPIPrefix
	mux.HandleFunc("POST "+pre+"/unlock/{project}/begin", phone(func(w http.ResponseWriter, r *http.Request, p devices.Phone) {
		tk, err := cs.PhoneUnlockBegin(r.Context(), p, r.PathValue("project"))
		if err != nil {
			refuse(w, err)
			return
		}
		answer(w, http.StatusOK, map[string]string{"unlock": tk.Unlock, "challenge": phonemsg.Bytes(tk.Challenge), "credential": tk.Credential,
			"device": tk.Device, "project": tk.Project})
	}))
	mux.HandleFunc("POST "+pre+"/unlock/{project}", phone(func(w http.ResponseWriter, r *http.Request, p devices.Phone) {
		var in struct{ Unlock, Signature string }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
			answer(w, http.StatusBadRequest, map[string]string{"reason": "input"})
			return
		}
		sig, _ := base64.RawURLEncoding.DecodeString(in.Signature)
		got, err := cs.PhoneUnlockFinish(r.Context(), p, r.PathValue("project"), in.Unlock, sig)
		if err != nil {
			refuse(w, err)
			return
		}
		answer(w, http.StatusOK, map[string]string{"unlock": got.Unlock, "project": got.Project, "expires_at": got.ExpiresAt.UTC().Format(time.RFC3339)})
	}))
	mux.HandleFunc("POST "+pre+"/unlock/{project}/end", phone(func(w http.ResponseWriter, r *http.Request, p devices.Phone) {
		if err := cs.PhoneUnlockEnd(r.Context(), p, r.PathValue("project")); err != nil {
			refuse(w, err)
			return
		}
		answer(w, http.StatusOK, map[string]string{"locked": r.PathValue("project")})
	}))
	mux.HandleFunc("GET "+pre+"/unlocks", phone(func(w http.ResponseWriter, r *http.Request, p devices.Phone) {
		rows, err := cs.PhoneUnlocks(r.Context(), p)
		if err != nil {
			refuse(w, err)
			return
		}
		open := []string{}
		for _, u := range rows {
			open = append(open, u.Project)
		}
		answer(w, http.StatusOK, map[string]any{"open": open})
	}))
	mux.HandleFunc("GET "+pre+"/read", phone(func(w http.ResponseWriter, r *http.Request, p devices.Phone) {
		ctx, reach, err := cs.WithPhone(r.Context(), p)
		if err != nil {
			refuse(w, err)
			return
		}
		out := map[string]any{"open": reach.Open, "locked": reach.Locked, "text": ""}
		var text string
		err = reach.DB.QueryRowContext(ctx, `SELECT description FROM memories_index WHERE project = ? AND name = ?`,
			r.URL.Query().Get("project"), r.URL.Query().Get("name")).Scan(&text)
		if err == nil {
			out["text"] = text
		}
		answer(w, http.StatusOK, out)
	}))
	// read-as is a fault an owner API could have: it reads for the phone its
	// caller names, not for the one whose session it is.
	mux.HandleFunc("GET "+pre+"/read-as", phone(func(w http.ResponseWriter, r *http.Request, _ devices.Phone) {
		q := r.URL.Query()
		ctx, reach, err := cs.WithPhone(r.Context(), devices.Phone{DeviceID: q.Get("device"), KeyHash: q.Get("key")})
		if err != nil {
			answer(w, http.StatusForbidden, map[string]string{"reason": "phone"})
			return
		}
		var text string
		_ = reach.DB.QueryRowContext(ctx, `SELECT description FROM memories_index WHERE project = ? AND name = ?`,
			q.Get("project"), q.Get("name")).Scan(&text)
		answer(w, http.StatusOK, map[string]any{"open": reach.Open, "text": text})
	}))
	return mux
}

// unlockdPhone is a phone as a test holds it: its two keys, and what the
// server told it.
type unlockdPhone struct {
	d                   *unlockdDaemon
	name                string
	device, token       string
	transport, approver *ecdsa.PrivateKey
}

func unlockdSign(t *testing.T, key *ecdsa.PrivateKey, msg []byte) []byte {
	t.Helper()
	digest := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	require.NoError(t, err)
	return sig
}

// post sends one JSON request to the owner API with the bearer token, when
// one is given, and returns the status and the decoded answer.
func (d *unlockdDaemon) post(t *testing.T, method, path, token string, body any) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, d.tcp.URL+path, rd)
	require.NoError(t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := d.httpClient(nil).Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	out := map[string]any{}
	if len(bytes.TrimSpace(raw)) > 0 {
		require.NoError(t, json.Unmarshal(raw, &out), string(raw))
	}
	return resp.StatusCode, out
}

// pairPhone pairs a phone named name through the real flow: its request over
// TLS with both keys' signatures, the terminal step's write (the owner saw
// the phone the code names and said yes), and a session.
func (d *unlockdDaemon) pairPhone(t *testing.T, name string) *unlockdPhone {
	t.Helper()
	ctx := context.Background()
	gen := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		return k
	}
	p := &unlockdPhone{d: d, name: name, transport: gen(), approver: gen()}
	spki, err := x509.MarshalPKIXPublicKey(&p.transport.PublicKey)
	require.NoError(t, err)
	point, err := p.approver.PublicKey.Bytes()
	require.NoError(t, err)
	msg, err := phonemsg.Pairing{TransportKey: spki, ApproverKey: point, Leaf: d.leaf, Name: name}.Message()
	require.NoError(t, err)
	status, out := d.post(t, http.MethodPost, devices.PhonePairPath, "", map[string]any{
		"v": 1, "name": name, "transport_key": phonemsg.Bytes(spki), "approver_key": phonemsg.Bytes(point), "leaf": d.leaf,
		"sig_transport": phonemsg.Bytes(unlockdSign(t, p.transport, msg)), "sig_approver": phonemsg.Bytes(unlockdSign(t, p.approver, msg)),
		"app": "com.example.owner", "version": "1.0.0", "security": store.PhoneSecurityTEE})
	require.Equal(t, http.StatusOK, status, out)
	p.device, _ = out["device"].(string)
	code, _ := out["code"].(string)
	shown, err := store.PhoneByCode(ctx, d.db, code, time.Now())
	require.NoError(t, err)
	_, _, err = devices.ApprovePhone(ctx, d.db, d.rec, code, shown, time.Now())
	require.NoError(t, err)
	p.session(t)
	return p
}

// session opens a session with the transport key and keeps its token.
func (p *unlockdPhone) session(t *testing.T) {
	t.Helper()
	status, out := p.d.post(t, http.MethodPost, devices.PhoneSessionBeginPath, "", map[string]any{"device": p.device})
	require.Equal(t, http.StatusOK, status, out)
	ticket, _ := out["ticket"].(string)
	challenge, err := base64.RawURLEncoding.DecodeString(out["challenge"].(string))
	require.NoError(t, err)
	msg, err := phonemsg.Session{Challenge: challenge, Device: p.device, Leaf: p.d.leaf, Ticket: ticket}.Message()
	require.NoError(t, err)
	status, out = p.d.post(t, http.MethodPost, devices.PhoneSessionPath, "", map[string]any{"device": p.device, "ticket": ticket,
		"leaf": p.d.leaf, "sig": phonemsg.Bytes(unlockdSign(t, p.transport, msg))})
	require.Equal(t, http.StatusOK, status, out)
	p.token, _ = out["token"].(string)
	require.NotEmpty(t, p.token)
}

// begin begins an unlock of project and returns the answer.
func (p *unlockdPhone) begin(t *testing.T, project string) (int, map[string]any) {
	t.Helper()
	return p.d.post(t, http.MethodPost, devices.OwnerAPIPrefix+"/unlock/"+url.PathEscape(project)+"/begin", p.token, nil)
}

// sign is the approver key's signature over the unlock a begin answered,
// built from the answer's own members as a phone builds it.
func (p *unlockdPhone) sign(t *testing.T, begun map[string]any) string {
	t.Helper()
	s := func(k string) string { v, _ := begun[k].(string); return v }
	challenge, err := base64.RawURLEncoding.DecodeString(s("challenge"))
	require.NoError(t, err)
	msg, err := phonemsg.Unlock{Challenge: challenge, Credential: s("credential"), Device: s("device"), Project: s("project"),
		Unlock: s("unlock")}.Message()
	require.NoError(t, err)
	return phonemsg.Bytes(unlockdSign(t, p.approver, msg))
}

// finish posts signature for unlock id of project.
func (p *unlockdPhone) finish(t *testing.T, project, id, signature string) (int, map[string]any) {
	t.Helper()
	return p.d.post(t, http.MethodPost, devices.OwnerAPIPrefix+"/unlock/"+url.PathEscape(project), p.token,
		map[string]any{"unlock": id, "signature": signature})
}

// unlock opens project on the phone: begin, sign, finish.
func (p *unlockdPhone) unlock(t *testing.T, project string) string {
	t.Helper()
	status, begun := p.begin(t, project)
	require.Equal(t, http.StatusOK, status, begun)
	id, _ := begun["unlock"].(string)
	status, out := p.finish(t, project, id, p.sign(t, begun))
	require.Equal(t, http.StatusOK, status, out)
	return id
}

// read reads the locked project's memory as the phone, and returns the
// status and the text it got ("" when the phone's handle does not hold it).
func (p *unlockdPhone) read(t *testing.T) (int, string) {
	t.Helper()
	status, out := p.d.post(t, http.MethodGet, devices.OwnerAPIPrefix+"/read?project="+relayvFin+"&name="+p.d.finMem, p.token, nil)
	text, _ := out["text"].(string)
	return status, text
}

// unlockdOpened is a daemon on which the phone phone-one has opened the
// locked project and reads it: where every test of who else reads it starts.
func unlockdOpened(t *testing.T) (*unlockdDaemon, *unlockdPhone) {
	t.Helper()
	d := newUnlockdDaemon(t, unlockdOptions{})
	one := d.pairPhone(t, "phone-one")
	status, text := one.read(t)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, text, "before its unlock the phone reads nothing of the locked project")
	one.unlock(t, relayvFin)
	status, text = one.read(t)
	require.Equal(t, http.StatusOK, status)
	require.Contains(t, text, relayvSecret, "the phone that unlocked the project reads it")
	return d, one
}

// stillOpen holds that the unlock is live and its own phone reads through
// it: a test that found the project locked for someone else did not find it
// locked for everyone.
func (p *unlockdPhone) stillOpen(t *testing.T) {
	t.Helper()
	status, text := p.read(t)
	require.Equal(t, http.StatusOK, status)
	require.Contains(t, text, relayvSecret, "the unlock is still live for its own phone")
}

// lockedFor holds that the lock itself refuses cli, bound as an agent binds
// to the project it works in. A read from a connection bound to no session is
// refused by the project's fence whether or not the lock is open to it, so it
// says nothing of the lock.
func unlockdLockedFor(t *testing.T, cli *mcpclient.Client, who string) {
	t.Helper()
	text, refused := paCall(t, cli, "session_start", map[string]any{"project": relayvFin, "name": "bound-" + who})
	require.True(t, refused, "%s: %s", who, text)
	require.Contains(t, text, "is locked", "%s: the lock refuses, not the fence", who)
	require.NotContains(t, text, relayvSecret)
}

// One phone's unlock opens nothing for another phone: not its reads, not its
// list of what is open, and not the first phone's unlock, which the second
// can neither finish nor end.
func TestPhoneUnlockDaemon_AnotherPhoneReadsNothing(t *testing.T) {
	d, one := unlockdOpened(t)
	two := d.pairPhone(t, "phone-two")

	status, text := two.read(t)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, text)
	status, out := d.post(t, http.MethodGet, devices.OwnerAPIPrefix+"/unlocks", two.token, nil)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, out["open"])
	status, out = d.post(t, http.MethodGet, devices.OwnerAPIPrefix+"/read?project="+relayvFin+"&name="+d.finMem, two.token, nil)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, []any{relayvFin}, out["locked"], "it is told the project's name, as a browser is")

	// The first phone begins another unlock; the second cannot finish it,
	// with its own signature or with the first one's.
	status, begun := one.begin(t, relayvFin)
	require.Equal(t, http.StatusOK, status, begun)
	id, _ := begun["unlock"].(string)
	for name, sig := range map[string]string{"its own signature": two.sign(t, begun), "the first phone's signature": one.sign(t, begun)} {
		status, out = two.finish(t, relayvFin, id, sig)
		require.Equal(t, http.StatusForbidden, status, name)
		require.Equal(t, "ticket", out["reason"], name)
	}
	// Nor read as the first phone, should a route ever read for the phone its
	// caller names: the reach is for the phone whose session it is.
	spki, err := x509.MarshalPKIXPublicKey(&one.transport.PublicKey)
	require.NoError(t, err)
	as := devices.OwnerAPIPrefix + "/read-as?project=" + relayvFin + "&name=" + d.finMem + "&device=" + one.device + "&key=" + devices.PublicKeyHash(spki)
	status, out = d.post(t, http.MethodGet, as, two.token, nil)
	require.Equal(t, http.StatusForbidden, status, out)
	require.NotContains(t, fmt.Sprint(out), relayvSecret)
	status, out = d.post(t, http.MethodGet, as, one.token, nil)
	require.Equal(t, http.StatusOK, status, "the control: the same address reads for the phone itself")
	require.Contains(t, fmt.Sprint(out["text"]), relayvSecret)
	// Nor end the first one's: Lock again from a phone is its own.
	status, _ = d.post(t, http.MethodPost, devices.OwnerAPIPrefix+"/unlock/"+relayvFin+"/end", two.token, nil)
	require.Equal(t, http.StatusOK, status)
	one.stillOpen(t)
	status, text = two.read(t)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, text)
}

// unlockdBrowser is a browser signed in to the console over the TLS listener
// with the key, holding a browser key of its own.
func (d *unlockdDaemon) unlockdBrowser(t *testing.T) (*http.Client, *ecdsa.PrivateKey) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := d.httpClient(nil)
	client.Jar = jar
	status, body := d.do(t, client, http.MethodPost, "/console/login", url.Values{"key": {relayvKey}, "next": {"/console/"}},
		map[string]string{"Origin": d.tcp.URL})
	require.Equal(t, http.StatusSeeOther, status, body)
	key, err := browserproof.NewKey()
	require.NoError(t, err)
	return client, key
}

// A browser signed in to the console reads nothing through a phone's unlock,
// whatever it sends as its unlock cookie: the phone's token hash, its device
// id, the unlock's id.
func TestPhoneUnlockDaemon_ABrowserReadsNothing(t *testing.T) {
	d, one := unlockdOpened(t)
	client, key := d.unlockdBrowser(t)
	var unlockID string
	live, err := store.AllLiveConsoleUnlocks(context.Background(), d.db, time.Now())
	require.NoError(t, err)
	require.Len(t, live, 1)
	unlockID = live[0].ID
	// The search asks for a word of the planted memory, never the secret: the
	// page says the query back.
	targets := []string{"/console/projects/" + relayvFin, "/console/memories?project=" + relayvFin, "/console/search?q=ledger"}
	for _, cookie := range []string{"", live[0].TokenHash, one.device, unlockID} {
		for _, target := range targets {
			proof, err := browserproof.Sign(key, time.Now())
			require.NoError(t, err)
			headers := map[string]string{browserproof.Header: proof}
			if cookie != "" {
				headers["Cookie"] = "seamless_unlock=" + cookie
			}
			status, body := d.do(t, client, http.MethodGet, target, nil, headers)
			require.Less(t, status, 500, "%s: %s", target, body)
			require.NotContains(t, body, relayvSecret, "GET %s with unlock cookie %q", target, cookie)
		}
	}
	status, body := d.do(t, client, http.MethodGet, "/console/projects/"+relayvFin, nil, nil)
	require.Equal(t, http.StatusForbidden, status, body)
	require.Contains(t, body, `"locked": true`)
	one.stillOpen(t)
}

// No MCP call reads through a phone's unlock: not the owner's key on TCP, and
// not the phone's own session token, which is no credential there.
func TestPhoneUnlockDaemon_MCPReadsNothing(t *testing.T) {
	d, one := unlockdOpened(t)
	cli := d.mcpVia(t, nil, relayvKey, nil)
	unlockdLockedFor(t, cli, "tcp-key")
	text, refused := relayvRead(t, cli, relayvFin, d.finMem)
	require.True(t, refused, text)
	require.NotContains(t, text, relayvSecret)
	text, _ = paCall(t, cli, "recall", map[string]any{"query": "ledger " + relayvSecret, "project": relayvFin})
	require.NotContains(t, text, relayvSecret)
	// The open project reads: the probe can tell a read from a refusal.
	text, refused = relayvRead(t, cli, relayvOpen, d.openMem)
	require.False(t, refused, text)
	require.Contains(t, text, relayvOpenToken)
	require.NotEqual(t, http.StatusOK, d.initStatus(t, d.httpClient(nil), map[string]string{"Authorization": "Bearer " + one.token}),
		"a phone's session token opens no MCP connection")
	one.stillOpen(t)
}

// unlockdHook posts one hook event over the TLS listener with the key and
// returns its status and body.
func (d *unlockdDaemon) unlockdHook(t *testing.T, event string, headers map[string]string, body map[string]any) (int, string) {
	t.Helper()
	q := url.Values{"host": {relayvHost}}
	if event == "session-start" {
		q.Set("repo_root", unlockdRepo)
		q.Set("main_root", unlockdRepo)
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, d.tcp.URL+"/api/hooks/"+event+"?"+q.Encode(), bytes.NewReader(raw))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := d.httpClient(nil).Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(out)
}

// No hook reads through a phone's unlock: a session started in the locked
// project's repository is told the project is locked, and its prompt recalls
// nothing of it. The phone's session token is no credential for a hook.
func TestPhoneUnlockDaemon_AHookReadsNothing(t *testing.T) {
	d, one := unlockdOpened(t)
	key := map[string]string{"Authorization": "Bearer " + relayvKey}
	status, out := d.unlockdHook(t, "session-start", key, map[string]any{"session_id": "claude-u", "cwd": unlockdRepo, "source": "startup"})
	require.Equal(t, http.StatusOK, status, out)
	require.Contains(t, out, "is locked", "the hook asked for the locked project, and was told so")
	require.NotContains(t, out, relayvSecret)
	status, out = d.unlockdHook(t, "user-prompt-submit", key, map[string]any{"session_id": "claude-u", "cwd": unlockdRepo,
		"prompt": "what is the ledger rule in " + d.finMem + "?"})
	require.Equal(t, http.StatusOK, status, out)
	require.NotContains(t, out, relayvSecret)
	status, out = d.unlockdHook(t, "session-start", map[string]string{"Authorization": "Bearer " + one.token},
		map[string]any{"session_id": "claude-p", "cwd": unlockdRepo, "source": "startup"})
	require.NotEqual(t, http.StatusOK, status, out)
	require.NotContains(t, out, relayvSecret)
	one.stillOpen(t)
}

// Nothing on the socket reads through a phone's unlock: the owner's agent
// there, on MCP and on the console's pages, finds the project locked.
func TestPhoneUnlockDaemon_TheSocketReadsNothing(t *testing.T) {
	d, one := unlockdOpened(t)
	agent, bridge := relayvLocalTok(5200), relayvLocalTok(5210)
	sock := d.socket(t, relayvOwnerUID, bridge, agent)
	cli := paClientHeaders(t, sock.URL, "", map[string]string{"X-Seamless-Agent-Process": agent.AgentID()})
	unlockdLockedFor(t, cli, "socket")
	text, refused := relayvRead(t, cli, relayvFin, d.finMem)
	require.True(t, refused, text)
	require.NotContains(t, text, relayvSecret)
	for _, target := range []string{"/console/projects/" + relayvFin, "/console/memories?project=" + relayvFin, "/console/search?q=ledger"} {
		req, err := http.NewRequest(http.MethodGet, sock.URL+target, nil)
		require.NoError(t, err)
		req.Header.Set("Accept", "application/json")
		resp, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Less(t, resp.StatusCode, 500, "%s: %s", target, body)
		require.NotContains(t, string(body), relayvSecret, "GET %s on the socket", target)
	}
	// The stand-in owner API on the socket sees no phone: the edge marks one
	// on the TLS listener alone.
	req, err := http.NewRequest(http.MethodGet, sock.URL+devices.OwnerAPIPrefix+"/read?project="+relayvFin+"&name="+d.finMem, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+one.token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode, string(body))
	require.NotContains(t, string(body), relayvSecret)
	one.stillOpen(t)
}

// Nothing a paired computer carries reads through a phone's unlock: a relay's
// agent, and a key device, find the project locked, and neither is a phone to
// the owner API.
func TestPhoneUnlockDaemon_ARelayAndAKeyDeviceReadNothing(t *testing.T) {
	d, one := unlockdOpened(t)
	_, id := d.pair(t, relayvLaptop)
	caller := relayvCaller{uid: relayvOwnerUID, chain: []access.ProcessToken{relayvBridgeA, relayvAgentA, relayvTerm}}
	cli := d.mcpVia(t, id, "", caller.relayvHeaders())
	unlockdLockedFor(t, cli, "relay")
	text, refused := relayvRead(t, cli, relayvFin, d.finMem)
	require.True(t, refused, text)
	require.NotContains(t, text, relayvSecret)

	deviceKey := d.pairKey(t, "example-ci")
	keyCli := d.mcpVia(t, nil, deviceKey, nil)
	unlockdLockedFor(t, keyCli, "key-device")
	text, refused = relayvRead(t, keyCli, relayvFin, d.finMem)
	require.True(t, refused, text)
	require.NotContains(t, text, relayvSecret)

	// The owner API through the relay's connection, with the phone's own
	// token: the edge refuses a connection that presents a certificate.
	status, body := d.do(t, d.httpClient(id), http.MethodGet, devices.OwnerAPIPrefix+"/read?project="+relayvFin+"&name="+d.finMem, nil,
		map[string]string{"Authorization": "Bearer " + one.token})
	require.Equal(t, http.StatusForbidden, status, body)
	require.NotContains(t, body, relayvSecret)
	// And with the device key in place of a session: no phone, no read.
	status, body = d.do(t, d.httpClient(nil), http.MethodGet, devices.OwnerAPIPrefix+"/read?project="+relayvFin+"&name="+d.finMem, nil,
		map[string]string{"Authorization": "Bearer " + deviceKey})
	require.Equal(t, http.StatusUnauthorized, status, body)
	require.NotContains(t, body, relayvSecret)
	one.stillOpen(t)
}

func unlockdRows(t *testing.T, d *unlockdDaemon, where string) int {
	t.Helper()
	var n int
	require.NoError(t, d.db.QueryRow(`SELECT COUNT(*) FROM console_unlocks WHERE `+where).Scan(&n))
	return n
}

// Revoking the phone ends its unlock at once, on the Devices page's own
// service and when the phone unpairs itself: its session is over, its rows
// are ended, and the same name paired again, with new keys, inherits nothing.
func TestPhoneUnlockDaemon_ARevokedPhoneAndItsSuccessorReadNothing(t *testing.T) {
	for name, revoke := range map[string]func(*testing.T, *unlockdDaemon, *unlockdPhone){
		"the owner revokes it": func(t *testing.T, d *unlockdDaemon, p *unlockdPhone) {
			_, err := d.pairing.Revoke(context.Background(), p.device, store.DeviceByConsole)
			require.NoError(t, err)
		},
		"the phone unpairs itself": func(t *testing.T, d *unlockdDaemon, p *unlockdPhone) {
			status, out := d.post(t, http.MethodPost, devices.PhoneRevokePath, p.token, nil)
			require.Equal(t, http.StatusOK, status, out)
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, one := unlockdOpened(t)
			// It also began one it has not signed yet.
			status, begun := one.begin(t, relayvFin)
			require.Equal(t, http.StatusOK, status, begun)
			waiting, _ := begun["unlock"].(string)
			sig := one.sign(t, begun)
			require.Equal(t, 1, unlockdRows(t, d, `status = 'live'`))
			require.Equal(t, 1, unlockdRows(t, d, `status = 'pending'`))

			revoke(t, d, one)
			require.Zero(t, unlockdRows(t, d, `status IN ('live', 'pending')`), "the revocation ended the unlock and the one that waited")
			require.Equal(t, 2, unlockdRows(t, d, `status = 'ended' AND ended_reason = 'device_revoked' AND challenge IS NULL`))
			status, text := one.read(t)
			require.Equal(t, http.StatusUnauthorized, status, "its session is over")
			require.Empty(t, text)
			status, out := one.finish(t, relayvFin, waiting, sig)
			require.Equal(t, http.StatusUnauthorized, status, out)

			// Its keys open no session any more.
			status, out = d.post(t, http.MethodPost, devices.PhoneSessionBeginPath, "", map[string]any{"device": one.device})
			require.Equal(t, http.StatusOK, status, out)
			ticket, _ := out["ticket"].(string)
			challenge, err := base64.RawURLEncoding.DecodeString(out["challenge"].(string))
			require.NoError(t, err)
			msg, err := phonemsg.Session{Challenge: challenge, Device: one.device, Leaf: d.leaf, Ticket: ticket}.Message()
			require.NoError(t, err)
			status, out = d.post(t, http.MethodPost, devices.PhoneSessionPath, "", map[string]any{"device": one.device, "ticket": ticket,
				"leaf": d.leaf, "sig": phonemsg.Bytes(unlockdSign(t, one.transport, msg))})
			require.Equal(t, http.StatusForbidden, status, out)

			// Paired again under the same name: a new device with new keys.
			again := d.pairPhone(t, "phone-one")
			require.NotEqual(t, one.device, again.device)
			status, text = again.read(t)
			require.Equal(t, http.StatusOK, status)
			require.Empty(t, text, "a phone paired again inherits nothing")
			status, out = d.post(t, http.MethodGet, devices.OwnerAPIPrefix+"/unlocks", again.token, nil)
			require.Equal(t, http.StatusOK, status)
			require.Empty(t, out["open"])
			// The old phone's signature over the unlock it began is no way in
			// for the new one.
			status, out = again.finish(t, relayvFin, waiting, sig)
			require.Equal(t, http.StatusForbidden, status, out)
			status, text = again.read(t)
			require.Equal(t, http.StatusOK, status)
			require.Empty(t, text)
			// Its own unlock is its own.
			again.unlock(t, relayvFin)
			again.stillOpen(t)
		})
	}
}

// What an unlock refuses, on the wire: a project that is not locked (and no
// row for it), no session, a replayed signature, another unlock's signature,
// and the pause after five bad ones. On a server that keeps phones out,
// nothing begins.
func TestPhoneUnlockDaemon_Refusals(t *testing.T) {
	d := newUnlockdDaemon(t, unlockdOptions{})
	one := d.pairPhone(t, "phone-one")

	for _, project := range []string{relayvOpen, "example-no-such"} {
		status, out := one.begin(t, project)
		require.Equal(t, http.StatusNotFound, status, out)
		require.Equal(t, "not_locked", out["reason"])
	}
	require.Zero(t, unlockdRows(t, d, `1 = 1`), "a project that is not locked makes no row")
	status, out := d.post(t, http.MethodPost, devices.OwnerAPIPrefix+"/unlock/"+relayvFin+"/begin", "", nil)
	require.Equal(t, http.StatusUnauthorized, status, out)
	status, out = d.post(t, http.MethodPost, devices.OwnerAPIPrefix+"/unlock/"+relayvFin+"/begin", relayvKey, nil)
	require.Equal(t, http.StatusUnauthorized, status, "the owner's key is no phone: %v", out)
	require.Zero(t, unlockdRows(t, d, `1 = 1`))

	// A signature opens once.
	status, begun := one.begin(t, relayvFin)
	require.Equal(t, http.StatusOK, status, begun)
	id, _ := begun["unlock"].(string)
	sig := one.sign(t, begun)
	status, out = one.finish(t, relayvFin, id, sig)
	require.Equal(t, http.StatusOK, status, out)
	status, out = one.finish(t, relayvFin, id, sig)
	require.Equal(t, http.StatusForbidden, status, out)
	require.Equal(t, "ticket", out["reason"], "replayed")
	status, out = d.post(t, http.MethodPost, devices.OwnerAPIPrefix+"/unlock/"+relayvFin+"/end", one.token, nil)
	require.Equal(t, http.StatusOK, status, out)
	status, text := one.read(t)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, text, "Lock again from the phone")
	status, out = one.finish(t, relayvFin, id, sig)
	require.Equal(t, http.StatusForbidden, status, "and the signature that opened it opens nothing again: %v", out)

	// Five bad signatures pause the phone: then the right one is refused too.
	status, begun = one.begin(t, relayvFin)
	require.Equal(t, http.StatusOK, status, begun)
	fresh, _ := begun["unlock"].(string)
	for i := range approval.PhonePauseFailures {
		status, out = one.finish(t, relayvFin, fresh, sig)
		require.Equal(t, http.StatusForbidden, status, "bad signature %d: %v", i+1, out)
		require.Equal(t, "signature", out["reason"])
	}
	status, out = one.finish(t, relayvFin, fresh, one.sign(t, begun))
	require.Equal(t, http.StatusTooManyRequests, status, out)
	status, out = one.begin(t, relayvFin)
	require.Equal(t, http.StatusTooManyRequests, status, out)
	status, text = one.read(t)
	require.Equal(t, http.StatusOK, status, "reads go on")
	require.Empty(t, text)
	evs, err := d.rec.ByKinds(context.Background(), []core.EventKind{devices.EventPhoneRefused}, "", "", 20)
	require.NoError(t, err)
	reasons := map[string]bool{}
	for _, e := range evs {
		reasons[fmt.Sprint(e.Payload["reason"])] = true
		require.Equal(t, one.device, e.ItemID)
	}
	require.True(t, reasons["signature"] && reasons["ticket"] && reasons["paused"], "the refusals are recorded, by their reason: %v", reasons)
	unlocked, err := d.rec.ByKinds(context.Background(), []core.EventKind{approval.EventConsoleUnlocked}, "", "", 20)
	require.NoError(t, err)
	require.Len(t, unlocked, 1)
	require.Equal(t, approval.ProofPhone, unlocked[0].Payload["proof"])
	require.Equal(t, one.device, unlocked[0].Payload["device"])

	kept := newUnlockdDaemon(t, unlockdOptions{keptOut: true})
	phone := kept.pairPhone(t, "phone-one")
	status, out = phone.begin(t, relayvFin)
	require.Equal(t, http.StatusForbidden, status, out)
	require.Equal(t, "kept_out", out["reason"])
	require.Zero(t, unlockdRows(t, kept, `1 = 1`), "nothing is stored where phones are kept out")
	status, text = phone.read(t)
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, text)
}
