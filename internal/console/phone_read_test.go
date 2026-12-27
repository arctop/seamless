package console

// The owner API over the real console (phone_read.go, phone_read_item.go;
// plan:phone-app, step A8): a real edge, a real session, the real reach and a
// real unlock signed by the phone's own key. internal/ownerapi's own tests
// run against a fake of this package; these are the ones that say the two
// fit.

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/notify"
	"github.com/arctop/seamless/internal/ownerapi"
	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// apiServer is the owner API as the daemon serves it: the edge with the
// phones feature on, the handler behind it, and the locked console as its
// backend.
type apiServer struct {
	t *testing.T
	// lc is the locked console behind it, nil for a server over another
	// console (apiServe).
	lc  *lockedConsole
	db  *sql.DB
	srv *httptest.Server
	api *ownerapi.Handler
}

// apiPhone is a paired phone with an open session and both its keys.
type apiPhone struct {
	id       string
	approver *ecdsa.PrivateKey
	token    string
}

func newAPIServer(t *testing.T) *apiServer {
	t.Helper()
	lc := unlockPhoneConsole(t)
	// Under peer_auth every TCP request carries the owner's view, outside
	// the edge (cmd/seamlessd's ownerHandler).
	s := apiServe(t, lc.db, lc.rec, lc.cs, func(ctx context.Context) context.Context {
		return access.WithView(ctx, lc.policy.OwnerView())
	})
	s.lc = lc
	return s
}

// apiServe serves the owner API over the console cs, as the daemon does: the
// edge with the phones feature on, the handler behind it, one watch of the
// wake signals. view, when set, is what the daemon puts on every TCP request
// outside the edge.
func apiServe(t *testing.T, db *sql.DB, rec *events.Recorder, cs *Service, view func(context.Context) context.Context) *apiServer {
	t.Helper()
	quiet := slog.New(slog.DiscardHandler)
	ctx, stop := context.WithCancel(context.Background())
	watch := notify.New(ctx, notify.Config{DB: db, Events: rec, Sources: cs.PhoneSources, Logger: quiet})
	edge := devices.New(devices.Config{DB: db, Events: rec, Phones: &devices.PhonesConfig{}, Logger: quiet})
	api, err := ownerapi.New(ownerapi.Config{Backend: cs, Watch: watch, Paired: edge.PhonePaired, Logger: quiet})
	require.NoError(t, err)
	mux := http.NewServeMux()
	api.Register(mux)
	routes := edge.Edge(mux)
	s := &apiServer{t: t, db: db, api: api}
	s.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if view != nil {
			r = r.WithContext(view(r.Context()))
		}
		routes.ServeHTTP(w, r)
	}))
	s.srv.TLS = &tls.Config{ClientAuth: tls.RequestClientCert}
	s.srv.StartTLS()
	edge.ServeLeaf(s.srv.Certificate().Raw)
	t.Cleanup(func() {
		s.srv.Close()
		stop()
		watch.Wait()
	})
	return s
}

// send makes one request, as p when p is not nil.
func (s *apiServer) send(p *apiPhone, method, path, body string) (int, []byte) {
	s.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, s.srv.URL+ownerapi.Prefix+"/"+path, rd)
	require.NoError(s.t, err)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if p != nil {
		req.Header.Set("Authorization", "Bearer "+p.token)
	}
	resp, err := s.srv.Client().Do(req)
	require.NoError(s.t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(s.t, err)
	return resp.StatusCode, raw
}

// get reads an answer as p into out, and returns its bytes.
func (s *apiServer) get(p *apiPhone, path string, out any) string {
	s.t.Helper()
	status, raw := s.send(p, http.MethodGet, path, "")
	require.Equal(s.t, 200, status, "%s: %s", path, raw)
	if out != nil {
		require.NoError(s.t, json.Unmarshal(raw, out), string(raw))
	}
	return string(raw)
}

// refused requires that the request is refused with the word.
func (s *apiServer) refused(p *apiPhone, method, path string, status int, reason string) string {
	s.t.Helper()
	got, raw := s.send(p, method, path, "")
	var problem ownerapi.Problem
	require.NoError(s.t, json.Unmarshal(raw, &problem), string(raw))
	require.Equal(s.t, reason, problem.Reason, "%s: %s", path, raw)
	require.Equal(s.t, status, got, "%s: %s", path, raw)
	return string(raw)
}

func apiB64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// pair pairs a phone as the terminal step does and opens its session through
// the edge.
func (s *apiServer) pair(name string) *apiPhone {
	s.t.Helper()
	ctx := context.Background()
	gen := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(s.t, err)
		return k
	}
	transport, approver := gen(), gen()
	transportSPKI, err := x509.MarshalPKIXPublicKey(&transport.PublicKey)
	require.NoError(s.t, err)
	approverSPKI, err := x509.MarshalPKIXPublicKey(&approver.PublicKey)
	require.NoError(s.t, err)
	transportPoint, err := transport.PublicKey.Bytes()
	require.NoError(s.t, err)
	approverPoint, err := approver.PublicKey.Bytes()
	require.NoError(s.t, err)
	now := time.Now()
	waiting, code, err := store.BeginPhonePairing(ctx, s.db, store.NewPhone{Name: name, TransportKey: transportSPKI,
		TransportPoint: transportPoint, ApproverKey: approverPoint, ApproverSPKI: approverSPKI, From: "203.0.113.7",
		AppID: "com.example.owner", AppVersion: "1.0.0", AppSecurity: store.PhoneSecurityTEE}, now)
	require.NoError(s.t, err)
	active, _, err := store.ActivatePhone(ctx, s.db, code, waiting, now)
	require.NoError(s.t, err)
	p := &apiPhone{id: active.ID, approver: approver}

	status, raw := s.send(nil, http.MethodPost, "session/begin", `{"device":"`+p.id+`"}`)
	require.Equal(s.t, 200, status, string(raw))
	var begun struct{ Ticket, Challenge string }
	require.NoError(s.t, json.Unmarshal(raw, &begun))
	challenge, err := base64.RawURLEncoding.DecodeString(begun.Challenge)
	require.NoError(s.t, err)
	leaf := phonemsg.Leaf(s.srv.Certificate().Raw)
	msg, err := phonemsg.Session{Challenge: challenge, Device: p.id, Leaf: leaf, Ticket: begun.Ticket}.Message()
	require.NoError(s.t, err)
	digest := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, transport, digest[:])
	require.NoError(s.t, err)
	open, err := json.Marshal(map[string]string{"device": p.id, "ticket": begun.Ticket, "leaf": leaf, "sig": apiB64(sig)})
	require.NoError(s.t, err)
	status, raw = s.send(nil, http.MethodPost, "session", string(open))
	require.Equal(s.t, 200, status, string(raw))
	var opened struct{ Token string }
	require.NoError(s.t, json.Unmarshal(raw, &opened))
	p.token = opened.Token
	return p
}

// unlock opens the locked project for p through the API: begin, the phone's
// own signature over the unlock message, finish.
func (s *apiServer) unlock(p *apiPhone) ownerapi.Unlock {
	s.t.Helper()
	status, raw := s.send(p, http.MethodPost, "unlock/"+lockedSlug+"/begin", "")
	require.Equal(s.t, 200, status, string(raw))
	var tk ownerapi.UnlockTicket
	require.NoError(s.t, json.Unmarshal(raw, &tk))
	challenge, err := base64.RawURLEncoding.DecodeString(string(tk.Challenge))
	require.NoError(s.t, err)
	sig := unlockPhoneSign(s.t, p.approver, approval.PhoneUnlockTicket{Unlock: tk.Unlock, Project: tk.Project, Challenge: challenge,
		Credential: tk.Credential, Device: tk.Device})
	body, err := json.Marshal(map[string]string{"unlock": tk.Unlock, "signature": apiB64(sig)})
	require.NoError(s.t, err)
	status, raw = s.send(p, http.MethodPost, "unlock/"+lockedSlug, string(body))
	require.Equal(s.t, 200, status, string(raw))
	var u ownerapi.Unlock
	require.NoError(s.t, json.Unmarshal(raw, &u))
	return u
}

func apiIDs(n ownerapi.Needs) []string {
	out := []string{}
	for _, it := range n.Items {
		out = append(out, it.ID)
	}
	return out
}

// apiSealed is every item's sealed bytes of a list, decoded and joined: what
// a phone would draw.
func apiSealed(t *testing.T, n ownerapi.Needs) string {
	t.Helper()
	var b bytes.Buffer
	for _, it := range n.Items {
		raw, err := base64.RawURLEncoding.DecodeString(string(it.Sealed))
		require.NoError(t, err)
		sum := sha256.Sum256(raw)
		var parsed struct{ ID string }
		require.NoError(t, json.Unmarshal(raw, &parsed))
		require.Equal(t, it.ID, parsed.ID)
		require.NotZero(t, sum)
		b.Write(raw)
	}
	return b.String()
}

// The section's test, on the real console: what is in a locked project is
// absent without an unlock, present with the phone's own, absent after its
// end, and absent all along for another phone and for a browser. The count
// and the order are the desk's, from the same call.
func TestOwnerAPI_ALockedProjectOverTheRealReach(t *testing.T) {
	s := newAPIServer(t)
	lc := s.lc
	lockedGate := opTask(t, lc.db, lockedSlug, "sign "+lockedSecret, func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign " + lockedSecret, Decision: lockedSecret + "?"}
	})
	openGate := opTask(t, lc.db, openSlug, "sign the open one", func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign", Decision: "now or later?"}
	})
	openTask := opTask(t, lc.db, openSlug, "rotate the staging key", nil)
	one, two := s.pair("phone-one"), s.pair("phone-two")

	// desk is the console's own list for a browser, unlocked or not.
	desk := func(unlock string) niList {
		t.Helper()
		rr := lc.do(lc.browser(http.MethodGet, needsPath+"?format=json", unlock, nil))
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var l niList
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &l))
		return l
	}
	deskIDs := func(l niList) []string {
		out := []string{}
		for _, it := range l.Items {
			out = append(out, it.ID)
		}
		return out
	}
	closed := func(p *apiPhone) {
		t.Helper()
		var n ownerapi.Needs
		raw := s.get(p, "needs", &n)
		require.Contains(t, apiIDs(n), needs.ItemID(needs.Gates, openGate))
		require.NotContains(t, apiIDs(n), needs.ItemID(needs.Gates, lockedGate))
		require.NotContains(t, raw, lockedGate)
		require.NotContains(t, apiSealed(t, n), lockedSecret)
		require.Equal(t, []string{lockedSlug}, n.Locked, "the locked project is named, and nothing of it")
		require.Empty(t, n.Unlocked)
		want := desk("")
		require.Equal(t, deskIDs(want), apiIDs(n), "the desk's list, in the desk's order")
		require.Equal(t, want.Count, n.Count, "the desk's count")
		require.NotNil(t, n.Wake, "the real watch answers")

		s.refused(p, http.MethodGet, "item?id=gates%3A"+lockedGate, 404, "gone")
		s.refused(p, http.MethodGet, "task?id="+lockedGate, 404, "not_found")
		s.refused(p, http.MethodGet, "task?id="+lc.taskID, 404, "not_found")
		for _, path := range []string{"tasks?project=" + lockedSlug, "plans?project=" + lockedSlug, "plan?project=" + lockedSlug + "&plan=" + lc.plan} {
			raw := s.refused(p, http.MethodGet, path, 403, "locked")
			require.NotContains(t, raw, lockedSecret)
		}
		for _, path := range []string{"tasks", "plans", "plans?lens=shipped&window=all", "unlocks", "task?id=" + openTask, "item?id=gates%3A" + openGate} {
			raw := s.get(p, path, nil)
			require.NotContains(t, raw, lockedSecret, path)
			require.NotContains(t, raw, lockedGate, path)
			require.NotContains(t, raw, lc.taskID, path)
		}
	}
	closed(one)
	closed(two)

	u := s.unlock(one)
	require.Equal(t, lockedSlug, u.Project)
	var open ownerapi.Needs
	s.get(one, "needs", &open)
	require.Contains(t, apiIDs(open), needs.ItemID(needs.Gates, lockedGate))
	require.Contains(t, apiSealed(t, open), lockedSecret, "the phone now reads the project's own words")
	require.Empty(t, open.Locked)
	require.Equal(t, []string{lockedSlug}, open.Unlocked)
	var item ownerapi.Item
	s.get(one, "item?id=gates%3A"+lockedGate, &item)
	require.Equal(t, []string{lockedSlug}, item.Unlocked)
	var task ownerapi.Task
	s.get(one, "task?id="+lc.taskID, &task)
	require.Equal(t, lockedSlug, task.Project)
	require.Contains(t, task.Title, lockedSecret)
	var tasks ownerapi.Tasks
	require.Contains(t, s.get(one, "tasks?project="+lockedSlug, &tasks), lc.taskID)
	var plan ownerapi.Plan
	s.get(one, "plan?project="+lockedSlug+"&plan="+lc.plan, &plan)
	require.Equal(t, lc.plan, plan.Plan.Plan)
	var unlocks ownerapi.Unlocks
	s.get(one, "unlocks", &unlocks)
	require.Len(t, unlocks.Unlocks, 1)
	require.Equal(t, u, unlocks.Unlocks[0])

	// It is this phone's alone: not the other phone's, not a browser's.
	closed(two)
	require.NotContains(t, deskIDs(desk("")), needs.ItemID(needs.Gates, lockedGate))
	// And no lease: nothing an agent reads opened.
	var leases int
	require.NoError(t, lc.db.QueryRow(`SELECT COUNT(*) FROM access_leases`).Scan(&leases))
	require.Zero(t, leases)

	status, raw := s.send(one, http.MethodPost, "unlock/"+lockedSlug+"/end", "")
	require.Equal(t, 200, status, string(raw))
	closed(one)
}

// A waiting phone's pairing is no item, for a phone or for anyone: only the
// terminal step on the server pairs a phone, so nothing offers a decision on
// it. A waiting computer's pairing is one, and what it offers is the
// reader's own row for that device.
func TestPhoneRead_AWaitingPhoneIsNoItem(t *testing.T) {
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	v, err := passkey.New(passkey.Config{RPID: "localhost", Origins: []string{approverOrigin}})
	require.NoError(t, err)
	rec := events.NewRecorder(db)
	appr := approval.New(approval.Config{DB: db, Passkeys: v, Origins: []string{approverOrigin}, Events: rec})
	approvals, err := approval.NewDeviceApprovals(appr)
	require.NoError(t, err)
	pairing := devices.New(devices.Config{DB: db, Events: rec, PeerAuth: true, Approver: approvals, LocalHost: "example-server",
		Server:      devices.ServerFacts{URL: "https://example-server:8081", TLS: true},
		RelayMapped: func(name string) bool { return name == "example-laptop" }, Phones: &devices.PhonesConfig{}})
	svc, err := New(Config{DB: db, Events: rec, APIKey: testKey, Approvals: appr, Devices: pairing})
	require.NoError(t, err)

	laptop := ipCodeOnly(t, db, "example-laptop")
	one := unlockPhonePair(t, db, "phone-one")
	waiting := apiWaitingPhone(t, db, "phone-two")

	ctx, _, err := svc.WithPhone(context.Background(), one.dev)
	require.NoError(t, err)
	items, err := svc.PhoneItems(ctx)
	require.NoError(t, err)
	var kinds []string
	for _, it := range items {
		kinds = append(kinds, it.Kind)
		require.NotEqual(t, waiting.ID, it.Thing, "a waiting phone is no item")
		require.NotEqual(t, one.dev.DeviceID, it.Thing)
		sealed, err := it.Sealed()
		require.NoError(t, err)
		require.NotContains(t, string(sealed), waiting.ID)
		require.NotContains(t, string(sealed), "phone-two")
	}
	require.Equal(t, []string{needs.Device}, kinds, "the control: the computer's pairing waits")
	require.Equal(t, laptop.ID, items[0].Thing)
	_, err = svc.PhoneItem(ctx, needs.ItemID(needs.Device, waiting.ID))
	require.ErrorIs(t, err, approval.ErrPhoneGone)
	// And asked to decide it all the same, the server refuses: it does not
	// wait.
	_, err = svc.PhoneDecideBegin(ctx, one.dev, approval.PhoneAsk{
		Items:    []phonemsg.Item{{ID: needs.ItemID(needs.Device, waiting.ID), Hash: "sha256:" + strings.Repeat("0", 64)}},
		Decision: needs.Approve, Params: phonemsg.Values{}})
	require.ErrorIs(t, err, approval.ErrPhoneGone)
	still, err := store.DeviceByID(context.Background(), db, waiting.ID)
	require.NoError(t, err)
	require.Equal(t, store.DevicePending, still.Status)
}

// apiWaitingPhone begins a phone's pairing and leaves it waiting for the
// terminal step.
func apiWaitingPhone(t *testing.T, db *sql.DB, name string) store.Phone {
	t.Helper()
	gen := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		return k
	}
	transport, approver := gen(), gen()
	transportSPKI, err := x509.MarshalPKIXPublicKey(&transport.PublicKey)
	require.NoError(t, err)
	approverSPKI, err := x509.MarshalPKIXPublicKey(&approver.PublicKey)
	require.NoError(t, err)
	transportPoint, err := transport.PublicKey.Bytes()
	require.NoError(t, err)
	approverPoint, err := approver.PublicKey.Bytes()
	require.NoError(t, err)
	waiting, _, err := store.BeginPhonePairing(context.Background(), db, store.NewPhone{Name: name, TransportKey: transportSPKI,
		TransportPoint: transportPoint, ApproverKey: approverPoint, ApproverSPKI: approverSPKI, From: "203.0.113.7",
		AppID: "com.example.owner", AppVersion: "1.0.0", AppSecurity: store.PhoneSecurityTEE}, time.Now())
	require.NoError(t, err)
	return waiting
}

// apiHashOf is the content hash of an item's sealed bytes, as a phone
// computes it from what it was served.
func apiHashOf(t *testing.T, sealed ownerapi.Bytes) string {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(string(sealed))
	require.NoError(t, err)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// decide makes a signed decision through the API as the phone does: begin,
// the approver key's signature over the decision message built from the
// ticket's own members, then the answer. sign may spoil the signature.
func (s *apiServer) decide(p *apiPhone, id, hash, decision string, params map[string]string, spoil bool) (int, []byte) {
	s.t.Helper()
	ask := map[string]any{"items": []map[string]string{{"id": id, "hash": hash}}, "decision": decision, "params": params}
	body, err := json.Marshal(ask)
	require.NoError(s.t, err)
	status, raw := s.send(p, http.MethodPost, "decide/begin", string(body))
	if status != 200 {
		return status, raw
	}
	var tk ownerapi.Ticket
	require.NoError(s.t, json.Unmarshal(raw, &tk))
	challenge, err := base64.RawURLEncoding.DecodeString(string(tk.Challenge))
	require.NoError(s.t, err)
	bind, values := phonemsg.Values{}, phonemsg.Values{}
	for name, v := range tk.Bind {
		bind[name] = v
	}
	for name, v := range params {
		values[name] = v
	}
	msg, err := phonemsg.Decision{Bind: bind, Challenge: challenge, Credential: tk.Credential, Decision: decision, Device: tk.Device,
		Items: []phonemsg.Item{{ID: id, Hash: hash}}, Params: values, Ticket: tk.Ticket}.Message()
	require.NoError(s.t, err)
	if spoil {
		msg = append(msg, '!')
	}
	digest := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, p.approver, digest[:])
	require.NoError(s.t, err)
	ask["ticket"], ask["signature"] = tk.Ticket, apiB64(sig)
	body, err = json.Marshal(ask)
	require.NoError(s.t, err)
	return s.send(p, http.MethodPost, "decide", string(body))
}

// An access approval from the first byte to the lease: an agent's request on a
// locked project, drawn by the phone from the canonical facts it was served,
// signed over the ticket's own bind, taken by the approve core in that
// phone's session, and a live lease in the store. The same proof is nobody
// else's: a spoiled signature and the same ask from another phone write
// nothing.
func TestOwnerAPI_AnAccessApprovalOverTheRealConsole(t *testing.T) {
	s := newAPIServer(t)
	ctx := context.Background()
	tok := access.ProcessToken{PID: 341, Version: 3041, Boot: accessBoot}
	a, err := store.CreateAccessApproval(ctx, s.db, store.AccessRequest{
		Project: lockedSlug, Kind: store.AccessKindRequest, Lease: time.Hour, TTL: 15 * time.Minute,
		PeerUID: 501, PeerPID: tok.PID, ProcessKey: tok.Key(), Program: "/Users/owner/.local/share/claude/versions/2.1.319",
		SessionName: "cc/ledger-close", CWD: "/work/ledger", Repo: "ledger", Model: "example-model-7", Reason: "reconcile the ledger",
	}, time.Now())
	require.NoError(t, err)
	one, two := s.pair("phone-one"), s.pair("phone-two")
	id := needs.ItemID(needs.Access, a.ID)
	draw := func(p *apiPhone) (hash string, params map[string]string) {
		var it ownerapi.Item
		s.get(p, "item?id="+strings.Replace(id, ":", "%3A", 1), &it)
		raw, err := base64.RawURLEncoding.DecodeString(string(it.Facts))
		require.NoError(t, err)
		var f struct{ Access string }
		require.NoError(t, json.Unmarshal(raw, &f))
		return apiHashOf(t, it.Sealed), map[string]string{needs.ParamAccess: f.Access, needs.ParamDuration: approval.For1h}
	}
	leases := func() int {
		var n int
		require.NoError(t, s.db.QueryRow(`SELECT COUNT(*) FROM access_leases`).Scan(&n))
		return n
	}
	hash, params := draw(one)

	status, raw := s.decide(one, id, hash, needs.Approve, params, true)
	require.Equal(t, 403, status, string(raw))
	require.Contains(t, string(raw), `"reason":"signature"`)
	require.Zero(t, leases())

	status, raw = s.decide(one, id, hash, needs.Approve, params, false)
	require.Equal(t, 200, status, string(raw))
	var done ownerapi.Done
	require.NoError(t, json.Unmarshal(raw, &done))
	require.Equal(t, needs.Approve, done.Decision)
	lease, err := store.AccessLeaseByID(ctx, s.db, done.Result["lease"])
	require.NoError(t, err)
	require.Equal(t, a.ID, lease.ApprovalID)
	require.Nil(t, lease.RevokedAt)
	require.Equal(t, 1, leases())
	cred, err := store.PhoneApprover(ctx, s.db, one.id)
	require.NoError(t, err)
	decided, err := store.AccessApprovalByID(ctx, s.db, a.ID)
	require.NoError(t, err)
	require.Equal(t, cred.ID, decided.DecidedBy, "the phone's own key approved it")

	// Made once, and not by another phone either.
	status, raw = s.decide(two, id, hash, needs.Approve, params, false)
	require.Equal(t, 404, status, string(raw))
	require.Equal(t, 1, leases())
}

// A decision over the real console: the phone hashes the bytes it was
// served, signs the message it builds from the ticket, and the gate clears.
// A hash that is not the item's answers 409 with the item as it is; a
// signature over other bytes is refused and writes nothing; a decision made
// is not made twice.
func TestOwnerAPI_ADecisionOverTheRealConsole(t *testing.T) {
	s := newAPIServer(t)
	lc := s.lc
	gate := opTask(t, lc.db, openSlug, "sign the open one", func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign", Decision: "now or later?"}
	})
	one := s.pair("phone-one")
	id := needs.ItemID(needs.Gates, gate)
	var it ownerapi.Item
	s.get(one, "item?id="+strings.Replace(id, ":", "%3A", 1), &it)
	hash := apiHashOf(t, it.Sealed)
	open := func() bool {
		t.Helper()
		task, err := store.TaskByID(context.Background(), lc.db, gate)
		require.NoError(t, err)
		return ownerGateOpen(task)
	}
	require.True(t, open())

	// Not what the phone showed: nothing is written, and the fresh item comes back.
	status, raw := s.decide(one, id, "sha256:"+strings.Repeat("0", 64), needs.Clear, map[string]string{"note": "Go ahead."}, false)
	require.Equal(t, 409, status, string(raw))
	var changed ownerapi.Problem
	require.NoError(t, json.Unmarshal(raw, &changed))
	require.Equal(t, "changed", changed.Reason)
	require.Equal(t, []string{id}, changed.Changed)
	require.Len(t, changed.Items, 1)
	require.Equal(t, hash, apiHashOf(t, changed.Items[0].Sealed), "the item as it is now, with the hash a phone computes")

	// Params that are not the row's.
	status, raw = s.decide(one, id, hash, needs.Clear, map[string]string{}, false)
	require.Equal(t, 400, status, string(raw))
	require.Contains(t, string(raw), `"reason":"params"`)
	// A decision the item does not offer.
	status, raw = s.decide(one, id, hash, needs.Approve, map[string]string{}, false)
	require.Contains(t, []int{400, 403}, status, string(raw))

	// A signature over other bytes.
	status, raw = s.decide(one, id, hash, needs.Clear, map[string]string{"note": "Go ahead."}, true)
	require.Equal(t, 403, status, string(raw))
	require.Contains(t, string(raw), `"reason":"signature"`)
	require.True(t, open(), "a refused signature writes nothing")

	status, raw = s.decide(one, id, hash, needs.Clear, map[string]string{"note": "Go ahead."}, false)
	require.Equal(t, 200, status, string(raw))
	var done ownerapi.Done
	require.NoError(t, json.Unmarshal(raw, &done))
	require.Equal(t, needs.Gates, done.Kind)
	require.Equal(t, needs.Clear, done.Decision)
	require.Equal(t, []string{id}, done.Items)
	require.False(t, open(), "the gate is cleared")
	var n ownerapi.Needs
	s.get(one, "needs", &n)
	require.NotContains(t, apiIDs(n), id)

	// Made once: the item no longer waits.
	status, raw = s.decide(one, id, hash, needs.Clear, map[string]string{"note": "Go ahead."}, false)
	require.Equal(t, 404, status, string(raw))
	require.Contains(t, string(raw), `"reason":"gone"`)
}
