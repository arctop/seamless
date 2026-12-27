package devices

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
)

// The phones feature (plan:phone-app, step A4): pairing begun by the phone,
// the one terminal step, sessions on the owner API, and what a phone's token
// is not.

const pairPhSharedKey = "phone-test-shared-key"

// pairPhProbe is what a route behind the edge saw of one request.
type pairPhProbe struct {
	path string
	// phone and isPhone are PhoneOf; paired is CredentialOf.
	phone   Phone
	isPhone bool
	paired  bool
	// bearer is Bearer against the shared key, and bearerNoKey against none.
	bearer      bool
	bearerNoKey bool
	auth        string
	ctxErr      func() error
}

// pairPhFixture is a service with the phones feature on: the edge in front
// of a probe route, called directly (call) or over a TLS listener (ts).
type pairPhFixture struct {
	*pairFixture
	edge http.Handler
	ts   *httptest.Server
	pool *x509.CertPool
	// leaf is the certificate the listener serves, as a phone names it.
	leaf string
	seen chan pairPhProbe
	hold chan struct{}
	rec  *events.Recorder
}

// pairPhNewFixture builds the fixture; listed are phones.certificates.
func pairPhNewFixture(t *testing.T, listed ...string) *pairPhFixture {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	f := &pairPhFixture{pairFixture: &pairFixture{db: db, at: time.Now().UTC().Truncate(time.Second)},
		seen: make(chan pairPhProbe, 64), hold: make(chan struct{}), rec: events.NewRecorder(db)}
	f.svc = pairPhService(t, f.pairFixture, f.rec, listed...)
	cert, pool := deviceServerCert(t)
	f.pool, f.leaf = pool, phonemsg.Leaf(cert.Certificate[0])
	f.svc.ServeLeaf(cert.Certificate[0])
	f.edge = f.svc.Edge(f.probe())
	f.ts = httptest.NewUnstartedServer(f.edge)
	f.ts.TLS = WithRelayClientAuth(&tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}})
	f.ts.StartTLS()
	t.Cleanup(f.ts.Close)
	t.Cleanup(func() { close(f.hold) })
	return f
}

// pairPhService is a service over the fixture's database and clock with the
// phones feature on: a daemon, and the same daemon started again.
func pairPhService(t *testing.T, f *pairFixture, rec *events.Recorder, listed ...string) *Service {
	t.Helper()
	svc, err := NewChecked(Config{DB: f.db, Events: rec, LocalHost: "example-server",
		Server: ServerFacts{URL: "https://example-server.example.ts.net:8081", TLS: true}, Now: f.pairNow,
		Phones: &PhonesConfig{Certificates: listed}})
	require.NoError(t, err)
	return svc
}

// probe is the route behind the edge: it reports what it saw, and holds a
// request to a path ending in /hold until the test lets go or the request's
// context ends.
func (f *pairPhFixture) probe() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := pairPhProbe{path: r.URL.Path, auth: r.Header.Get("Authorization"), ctxErr: r.Context().Err}
		p.phone, p.isPhone = PhoneOf(r.Context())
		_, p.paired = CredentialOf(r.Context())
		p.bearer, p.bearerNoKey = Bearer(r, pairPhSharedKey), Bearer(r, "")
		f.seen <- p
		if strings.HasSuffix(r.URL.Path, "/hold") {
			select {
			case <-f.hold:
			case <-r.Context().Done():
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// reached returns what the probe saw since the last call, oldest first.
func (f *pairPhFixture) reached() []pairPhProbe {
	var out []pairPhProbe
	for {
		select {
		case p := <-f.seen:
			out = append(out, p)
		default:
			return out
		}
	}
}

// pairPhFrom is the address requests come from unless a test says otherwise.
const pairPhFrom = "203.0.113.7:40000"

// call sends one request straight to the edge, as one that arrived over TLS
// from pairPhFrom, and returns the status, the answer's JSON and its headers.
// body is nil, a string sent as it is, or a value sent as JSON. Each with
// changes the request before it is sent.
func (f *pairPhFixture) call(t *testing.T, method, path string, body any, with ...func(*http.Request)) (int, map[string]any, http.Header) {
	t.Helper()
	var reader io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		reader = strings.NewReader(b)
	case io.Reader:
		reader = b
	default:
		raw, err := json.Marshal(b)
		require.NoError(t, err)
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	req.TLS = &tls.ConnectionState{}
	req.RemoteAddr = pairPhFrom
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, w := range with {
		w(req)
	}
	rr := httptest.NewRecorder()
	f.edge.ServeHTTP(rr, req)
	var out map[string]any
	if raw := bytes.TrimSpace(rr.Body.Bytes()); len(raw) > 0 && raw[0] == '{' {
		require.NoError(t, json.Unmarshal(raw, &out), "%s", raw)
	}
	return rr.Code, out, rr.Header()
}

// pairPhAddr makes a request come from addr.
func pairPhAddr(addr string) func(*http.Request) {
	return func(r *http.Request) { r.RemoteAddr = addr }
}

// pairPhToken makes a request carry token as its bearer token.
func pairPhToken(token string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}

// pairPhPhone is a phone: its name and its two keys.
type pairPhPhone struct {
	name      string
	transport *ecdsa.PrivateKey
	approver  *ecdsa.PrivateKey
}

func pairPhNewPhone(t *testing.T, name string) *pairPhPhone {
	t.Helper()
	transport, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	approver, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	return &pairPhPhone{name: name, transport: transport, approver: approver}
}

// spki is the transport key as the phone posts it.
func (p *pairPhPhone) spki(t *testing.T) []byte {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(&p.transport.PublicKey)
	require.NoError(t, err)
	return der
}

// point is the approver key as the phone posts it.
func (p *pairPhPhone) point(t *testing.T) []byte {
	t.Helper()
	raw, err := p.approver.PublicKey.Bytes()
	require.NoError(t, err)
	return raw
}

// pairPhSign signs msg as a phone's hardware key does.
func pairPhSign(t *testing.T, key *ecdsa.PrivateKey, msg []byte) []byte {
	t.Helper()
	digest := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	require.NoError(t, err)
	return sig
}

// pairBody is the phone's pairing request for the certificate leaf.
func (p *pairPhPhone) pairBody(t *testing.T, leaf string) map[string]any {
	t.Helper()
	msg, err := phonemsg.Pairing{TransportKey: p.spki(t), ApproverKey: p.point(t), Leaf: leaf, Name: p.name}.Message()
	require.NoError(t, err)
	return map[string]any{"v": 1, "name": p.name, "transport_key": phonemsg.Bytes(p.spki(t)), "approver_key": phonemsg.Bytes(p.point(t)),
		"leaf": leaf, "sig_transport": phonemsg.Bytes(pairPhSign(t, p.transport, msg)),
		"sig_approver": phonemsg.Bytes(pairPhSign(t, p.approver, msg)), "app": "com.example.owner", "version": "1.2.3",
		"security": store.PhoneSecurityStrongBox}
}

// pair posts the phone's pairing and returns its device id and code.
func (f *pairPhFixture) pair(t *testing.T, p *pairPhPhone, with ...func(*http.Request)) (string, string) {
	t.Helper()
	status, out, _ := f.call(t, http.MethodPost, PhonePairPath, p.pairBody(t, f.leaf), with...)
	require.Equal(t, http.StatusOK, status, "%v", out)
	return out["device"].(string), out["code"].(string)
}

// approve is the terminal step's write for the phone code names.
func (f *pairPhFixture) approve(t *testing.T, code string) (store.Phone, store.ApproverCredential) {
	t.Helper()
	ctx := context.Background()
	shown, err := store.PhoneByCode(ctx, f.db, code, f.pairNow())
	require.NoError(t, err)
	p, cred, err := ApprovePhone(ctx, f.db, f.rec, code, shown, f.pairNow())
	require.NoError(t, err)
	return p, cred
}

// paired pairs a phone named name all the way and returns it with its device.
func (f *pairPhFixture) paired(t *testing.T, name string, with ...func(*http.Request)) (*pairPhPhone, store.Phone) {
	t.Helper()
	p := pairPhNewPhone(t, name)
	_, code := f.pair(t, p, with...)
	phone, _ := f.approve(t, code)
	return p, phone
}

// openBody draws a ticket for device and returns the session request the
// phone's transport key signs for it, naming the certificate leaf.
func (f *pairPhFixture) openBody(t *testing.T, p *pairPhPhone, device, leaf string, with ...func(*http.Request)) map[string]any {
	t.Helper()
	status, out, _ := f.call(t, http.MethodPost, PhoneSessionBeginPath, map[string]any{"device": device}, with...)
	require.Equal(t, http.StatusOK, status, "%v", out)
	ticket := out["ticket"].(string)
	challenge, ok := binaryMember(out["challenge"].(string))
	require.True(t, ok)
	msg, err := phonemsg.Session{Challenge: challenge, Device: device, Leaf: leaf, Ticket: ticket}.Message()
	require.NoError(t, err)
	return map[string]any{"device": device, "ticket": ticket, "leaf": leaf, "sig": phonemsg.Bytes(pairPhSign(t, p.transport, msg))}
}

// session opens a session for the phone and returns its token.
func (f *pairPhFixture) session(t *testing.T, p *pairPhPhone, device string, with ...func(*http.Request)) string {
	t.Helper()
	status, out, _ := f.call(t, http.MethodPost, PhoneSessionPath, f.openBody(t, p, device, f.leaf, with...), with...)
	require.Equal(t, http.StatusOK, status, "%v", out)
	return out["token"].(string)
}

// eventsOf returns the events of kind, oldest first.
func (f *pairPhFixture) eventsOf(t *testing.T, kind core.EventKind) []core.Event {
	t.Helper()
	got, err := f.rec.ByKinds(context.Background(), []core.EventKind{kind}, "", "", 100)
	require.NoError(t, err)
	for i, j := 0, len(got)-1; i < j; i, j = i+1, j-1 {
		got[i], got[j] = got[j], got[i]
	}
	return got
}

// pairPhHTTP is a client that trusts the fixture's listener.
func (f *pairPhFixture) http(id *RelayIdentity) *http.Client { return deviceClient(f.pool, id) }

// do sends one request over the fixture's TLS listener.
func (f *pairPhFixture) do(t *testing.T, client *http.Client, method, path string, body any, token string) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, f.ts.URL+path, reader)
	require.NoError(t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	require.NoError(t, err)
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	var out map[string]any
	if raw = bytes.TrimSpace(raw); len(raw) > 0 && raw[0] == '{' {
		require.NoError(t, json.Unmarshal(raw, &out), "%s", raw)
	}
	return resp.StatusCode, out
}

// The whole way, over a real TLS listener: the phone posts its pairing and
// waits; the terminal step makes it active and enrolls its approver key; its
// transport key opens a session; and a route behind the edge sees the phone,
// and no credential.
func TestPhone_PairsWaitsIsApprovedAndOpensASession(t *testing.T) {
	f := pairPhNewFixture(t)
	ctx := context.Background()
	client := f.http(nil)
	p := pairPhNewPhone(t, "phone-one")

	status, out := f.do(t, client, http.MethodPost, PhonePairPath, p.pairBody(t, f.leaf), "")
	require.Equal(t, http.StatusOK, status, "%v", out)
	require.Len(t, out, 3, "the answer is the device, the code and the deadline")
	device, code := out["device"].(string), out["code"].(string)
	require.Regexp(t, `^[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}$`, code)
	until, err := time.Parse(time.RFC3339, out["pending_until"].(string))
	require.NoError(t, err)
	require.Equal(t, f.pairNow().Add(store.DevicePendingTTL), until)

	waiting, err := store.PhoneByID(ctx, f.db, device)
	require.NoError(t, err)
	require.Equal(t, store.DevicePending, waiting.Status)
	require.Equal(t, store.ApproverKeyFingerprint(p.spki(t)), waiting.Fingerprint, "the fingerprint the phone shows of its transport key")
	require.Equal(t, store.ApproverKeyFingerprint(p.point(t)), waiting.ApproverFingerprint, "and of its approver key")
	require.Equal(t, "127.0.0.1", waiting.RemoteAddr)
	require.Equal(t, "com.example.owner", waiting.AppID)
	pending := f.eventsOf(t, EventPending)
	require.Len(t, pending, 1)
	require.Equal(t, device, pending[0].ItemID)
	require.Equal(t, map[string]any{"kind": KindPhone}, pending[0].Payload, "the name a caller chose is not in the log before the owner approved it")

	// Until the terminal step, the phone's key opens nothing.
	status, out = f.do(t, client, http.MethodPost, PhoneSessionPath, f.openBody(t, p, device, f.leaf), "")
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, store.DevicePending, out["reason"])

	phone, cred := f.approve(t, code)
	require.Equal(t, store.DeviceActive, phone.Status)
	require.Equal(t, store.DeviceApprovedTerminal, phone.ApprovedBy)
	paired := f.eventsOf(t, EventPaired)
	require.Len(t, paired, 1)
	require.Equal(t, device, paired[0].ItemID)
	require.Equal(t, map[string]any{"kind": KindPhone, "name": "phone-one", "proof": ProofTerminal, "credential": cred.ID}, paired[0].Payload)

	status, out = f.do(t, client, http.MethodPost, PhoneSessionPath, f.openBody(t, p, device, f.leaf), "")
	require.Equal(t, http.StatusOK, status, "%v", out)
	require.Len(t, out, 2)
	token := out["token"].(string)
	require.True(t, isSessionToken(token))
	expires, err := time.Parse(time.RFC3339, out["expires_at"].(string))
	require.NoError(t, err)
	require.Equal(t, f.pairNow().Add(SessionTTL), expires)

	// The phone's own row.
	status, out = f.do(t, client, http.MethodGet, PhoneDevicePath, nil, token)
	require.Equal(t, http.StatusOK, status, "%v", out)
	require.Equal(t, device, out["device"])
	require.Equal(t, "phone-one", out["name"])
	require.Equal(t, phone.Fingerprint, out["fingerprint"])
	require.Equal(t, phone.ApproverFingerprint, out["approver_fingerprint"])
	require.Equal(t, cred.ID, out["credential"])
	require.Equal(t, store.PhoneSecurityStrongBox, out["security"])
	require.NotContains(t, fmt.Sprint(out), token)
	require.Empty(t, f.reached(), "this package's routes are served at the edge")

	// A route behind the edge, under the prefix: the phone, and no credential.
	status, _ = f.do(t, client, http.MethodGet, OwnerAPIPrefix+"/hello", nil, token)
	require.Equal(t, http.StatusNoContent, status)
	got := f.reached()
	require.Len(t, got, 1)
	require.True(t, got[0].isPhone)
	require.Equal(t, device, got[0].phone.DeviceID)
	require.Equal(t, "phone-one", got[0].phone.Name)
	require.Equal(t, PublicKeyHash(p.spki(t)), got[0].phone.KeyHash)
	require.NotEmpty(t, got[0].phone.Session)
	require.NotContains(t, token, got[0].phone.Session, "the session's id tells nothing of its token")
	require.Equal(t, expires, got[0].phone.ExpiresAt.UTC())
	require.False(t, got[0].paired, "a phone's request carries no Credential")
	require.False(t, got[0].bearer, "Bearer is false for a phone")
	require.False(t, got[0].bearerNoKey)

	// Its use is on the record, as a computer's is.
	after, err := store.PhoneByID(ctx, f.db, device)
	require.NoError(t, err)
	require.NotNil(t, after.LastUsedAt)
}

// A body that must not be read: a refusal that reads it fails the test.
type pairPhUnread struct{ t *testing.T }

func (b pairPhUnread) Read([]byte) (int, error) {
	b.t.Error("the request's body was read")
	return 0, io.EOF
}

// Nothing under the owner API crosses plain http, loopback included: such a
// request is refused before anything of it is read, and no route behind the
// edge sees it.
func TestPhone_NothingCrossesPlainHTTP(t *testing.T) {
	f := pairPhNewFixture(t)
	p, phone := f.paired(t, "phone-one")
	token := f.session(t, p, phone.ID)
	plain := func(r *http.Request) { r.TLS = nil }
	for _, path := range []string{PhonePairPath, PhoneSessionBeginPath, PhoneSessionPath, PhoneDevicePath, PhoneRevokePath,
		OwnerAPIPrefix + "/hello", OwnerAPIPrefix, OwnerAPIPrefix + "/"} {
		for _, addr := range []string{"127.0.0.1:5000", "[::1]:5000", "203.0.113.7:5000"} {
			for _, method := range []string{http.MethodPost, http.MethodGet} {
				status, out, _ := f.call(t, method, path, pairPhUnread{t}, plain, pairPhAddr(addr), pairPhToken(token), func(r *http.Request) {
					// What a proxy says of the connection it took is not TLS here.
					r.Header.Set("X-Forwarded-Proto", "https")
					r.Header.Set("Forwarded", "proto=https")
				})
				require.Equal(t, http.StatusForbidden, status, "%s %s from %s", method, path, addr)
				require.Equal(t, "tls", out["reason"])
			}
		}
	}
	require.Empty(t, f.reached(), "no route behind the edge saw a plain request")
	still, err := store.PhoneByID(context.Background(), f.db, phone.ID)
	require.NoError(t, err)
	require.Equal(t, store.DeviceActive, still.Status, "a plain revoke revoked nothing")

	// Over the wire as well: a listener without TLS.
	ts := httptest.NewServer(f.edge)
	defer ts.Close()
	resp, err := http.Post(ts.URL+PhonePairPath, "application/json", strings.NewReader(`{"v":1}`))
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	phones, err := store.ListPhones(context.Background(), f.db)
	require.NoError(t, err)
	require.Len(t, phones, 1)
}

// What a pairing is checked for, in the words a phone gets.
func TestPhone_PairingIsCheckedBeforeAnythingIsRecorded(t *testing.T) {
	f := pairPhNewFixture(t)
	p, other := pairPhNewPhone(t, "phone-one"), pairPhNewPhone(t, "phone-two")
	good := func() map[string]any { return p.pairBody(t, f.leaf) }
	sigOver := func(key *ecdsa.PrivateKey, pairing phonemsg.Pairing) string {
		msg, err := pairing.Message()
		require.NoError(t, err)
		return phonemsg.Bytes(pairPhSign(t, key, msg))
	}
	mine := phonemsg.Pairing{TransportKey: p.spki(t), ApproverKey: p.point(t), Leaf: f.leaf, Name: "phone-one"}
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	p384SPKI, err := x509.MarshalPKIXPublicKey(&p384.PublicKey)
	require.NoError(t, err)
	edPub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	edSPKI, err := x509.MarshalPKIXPublicKey(edPub)
	require.NoError(t, err)
	transportPoint, err := p.transport.PublicKey.Bytes()
	require.NoError(t, err)
	offCurve := bytes.Clone(p.point(t))
	offCurve[64] ^= 0x01
	// The same key in bytes of its own: an element after the key inside the
	// SubjectPublicKeyInfo, which Go's parser lets pass.
	padded := append(bytes.Clone(p.spki(t)), 0x05, 0x00)
	padded[1] += 2
	reparsed, err := x509.ParsePKIXPublicKey(padded)
	require.NoError(t, err, "the parser takes the padded form: the server's own check is what refuses it")
	require.True(t, p.transport.PublicKey.Equal(reparsed))

	for name, c := range map[string]struct {
		change func(b map[string]any)
		status int
		reason string
	}{
		"a certificate this server does not serve": {func(b map[string]any) {
			wrong := strings.Repeat("ab", 32)
			b["leaf"] = wrong
			b["sig_transport"] = sigOver(p.transport, phonemsg.Pairing{TransportKey: p.spki(t), ApproverKey: p.point(t), Leaf: wrong, Name: "phone-one"})
			b["sig_approver"] = sigOver(p.approver, phonemsg.Pairing{TransportKey: p.spki(t), ApproverKey: p.point(t), Leaf: wrong, Name: "phone-one"})
		}, http.StatusForbidden, RefusedLeaf},
		"the leaf in another spelling": {func(b map[string]any) { b["leaf"] = strings.ToUpper(f.leaf) }, http.StatusForbidden, RefusedLeaf},
		"the transport signature by another phone's key": {func(b map[string]any) {
			b["sig_transport"] = sigOver(other.transport, mine)
		}, http.StatusForbidden, RefusedSignature},
		"the approver signature by another phone's key": {func(b map[string]any) {
			b["sig_approver"] = sigOver(other.approver, mine)
		}, http.StatusForbidden, RefusedSignature},
		"both signatures by another key pair": {func(b map[string]any) {
			b["sig_transport"], b["sig_approver"] = sigOver(other.transport, mine), sigOver(other.approver, mine)
		}, http.StatusForbidden, RefusedSignature},
		"the two signatures swapped": {func(b map[string]any) {
			b["sig_transport"], b["sig_approver"] = b["sig_approver"], b["sig_transport"]
		}, http.StatusForbidden, RefusedSignature},
		"signatures over another approver key: a key paired with another phone's": {func(b map[string]any) {
			// This phone's transport key with the other phone's approver key,
			// each signature as its own phone made it.
			b["approver_key"] = phonemsg.Bytes(other.point(t))
			b["sig_approver"] = sigOver(other.approver, phonemsg.Pairing{TransportKey: other.spki(t), ApproverKey: other.point(t), Leaf: f.leaf, Name: "phone-one"})
		}, http.StatusForbidden, RefusedSignature},
		"signatures over another name": {func(b map[string]any) { b["name"] = "phone-won" }, http.StatusForbidden, RefusedSignature},
		"a signature for a session, not a pairing": {func(b map[string]any) {
			msg, err := phonemsg.Session{Challenge: []byte("c"), Device: "d", Leaf: f.leaf, Ticket: "t"}.Message()
			require.NoError(t, err)
			b["sig_transport"] = phonemsg.Bytes(pairPhSign(t, p.transport, msg))
		}, http.StatusForbidden, RefusedSignature},
		"a transport key on another curve": {func(b map[string]any) { b["transport_key"] = phonemsg.Bytes(p384SPKI) }, http.StatusBadRequest, "key"},
		"a transport key of another kind":  {func(b map[string]any) { b["transport_key"] = phonemsg.Bytes(edSPKI) }, http.StatusBadRequest, "key"},
		"a transport key as a raw point":   {func(b map[string]any) { b["transport_key"] = phonemsg.Bytes(transportPoint) }, http.StatusBadRequest, "key"},
		"a transport key with bytes after it": {func(b map[string]any) {
			b["transport_key"] = phonemsg.Bytes(append(p.spki(t), 0))
		}, http.StatusBadRequest, "key"},
		"a transport key in another encoding of the same key": {func(b map[string]any) {
			// Signed as posted, so the key's encoding is all that is wrong:
			// taken, one key would have two hashes and could pair twice.
			again := phonemsg.Pairing{TransportKey: padded, ApproverKey: p.point(t), Leaf: f.leaf, Name: "phone-one"}
			b["transport_key"] = phonemsg.Bytes(padded)
			b["sig_transport"], b["sig_approver"] = sigOver(p.transport, again), sigOver(p.approver, again)
		}, http.StatusBadRequest, "key"},
		"an approver key as a SubjectPublicKeyInfo": {func(b map[string]any) {
			b["approver_key"] = phonemsg.Bytes(other.spki(t))
		}, http.StatusBadRequest, "key"},
		"an approver key off the curve": {func(b map[string]any) { b["approver_key"] = phonemsg.Bytes(offCurve) }, http.StatusBadRequest, "key"},
		"one key in both roles": {func(b map[string]any) {
			b["approver_key"] = phonemsg.Bytes(transportPoint)
		}, http.StatusBadRequest, "key"},
		"a name no device may have":      {func(b map[string]any) { b["name"] = "Phone One" }, http.StatusBadRequest, "input"},
		"a security word nobody defined": {func(b map[string]any) { b["security"] = "software" }, http.StatusBadRequest, "input"},
		"an app id with an escape in it": {func(b map[string]any) { b["app"] = "com.example\x1b[2J" }, http.StatusBadRequest, "input"},
		"another version":                {func(b map[string]any) { b["v"] = 2 }, http.StatusBadRequest, "input"},
		"the version as a string":        {func(b map[string]any) { b["v"] = "1" }, http.StatusBadRequest, "input"},
		"a member too many":              {func(b map[string]any) { b["trust"] = "pinned" }, http.StatusBadRequest, "input"},
		"a member missing":               {func(b map[string]any) { delete(b, "security") }, http.StatusBadRequest, "input"},
		"a member that is no string":     {func(b map[string]any) { b["name"] = []string{"phone-one"} }, http.StatusBadRequest, "input"},
		"a key in padded base64":         {func(b map[string]any) { b["approver_key"] = b["approver_key"].(string) + "=" }, http.StatusBadRequest, "input"},
		"an empty signature":             {func(b map[string]any) { b["sig_approver"] = "" }, http.StatusBadRequest, "input"},
	} {
		body := good()
		c.change(body)
		// Each from its own address: the limit per address is another test's.
		status, out, _ := f.call(t, http.MethodPost, PhonePairPath, body, pairPhAddr(fmt.Sprintf("198.51.100.%d:4000", len(name))))
		require.Equal(t, c.status, status, "%s: %v", name, out)
		require.Equal(t, c.reason, out["reason"], name)
	}

	// The body's own form.
	raw, err := json.Marshal(good())
	require.NoError(t, err)
	for name, c := range map[string]struct {
		body string
		with func(*http.Request)
	}{
		"a member twice":       {body: `{"name":"phone-zero",` + string(raw[1:])},
		"two objects":          {body: string(raw) + string(raw)},
		"no object":            {body: `[` + string(raw) + `]`},
		"more than 4096 bytes": {body: `{"name":"` + strings.Repeat("a", 4096) + `"}`},
		"another content type": {body: string(raw), with: func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }},
		"no content type":      {body: string(raw), with: func(r *http.Request) { r.Header.Del("Content-Type") }},
		"a form":               {body: "v=1", with: func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }},
	} {
		with := []func(*http.Request){pairPhAddr(fmt.Sprintf("192.0.2.%d:4000", len(name)))}
		if c.with != nil {
			with = append(with, c.with)
		}
		status, out, _ := f.call(t, http.MethodPost, PhonePairPath, c.body, with...)
		require.Equal(t, http.StatusBadRequest, status, "%s: %v", name, out)
		require.Equal(t, "input", out["reason"], name)
	}
	status, _, hdr := f.call(t, http.MethodGet, PhonePairPath, nil)
	require.Equal(t, http.StatusMethodNotAllowed, status)
	require.Equal(t, http.MethodPost, hdr.Get("Allow"))

	phones, err := store.ListPhones(context.Background(), f.db)
	require.NoError(t, err)
	require.Empty(t, phones, "no refused pairing recorded a phone")
	require.Empty(t, f.eventsOf(t, EventPending))

	// The same body, unchanged, pairs: every refusal above was its change.
	_, code := f.pair(t, p, pairPhAddr("192.0.2.200:4000"))
	require.NotEmpty(t, code)
	// A key twice: the same keys again, and each of them with a new partner.
	status, out, _ := f.call(t, http.MethodPost, PhonePairPath, good(), pairPhAddr("192.0.2.201:4000"))
	require.Equal(t, http.StatusConflict, status, "%v", out)
	require.Equal(t, "key", out["reason"])
	mixed := &pairPhPhone{name: "phone-three", transport: p.transport, approver: other.approver}
	status, out, _ = f.call(t, http.MethodPost, PhonePairPath, mixed.pairBody(t, f.leaf), pairPhAddr("192.0.2.202:4000"))
	require.Equal(t, http.StatusConflict, status, "the transport key again: %v", out)
	mixed = &pairPhPhone{name: "phone-three", transport: other.transport, approver: p.approver}
	status, out, _ = f.call(t, http.MethodPost, PhonePairPath, mixed.pairBody(t, f.leaf), pairPhAddr("192.0.2.203:4000"))
	require.Equal(t, http.StatusConflict, status, "the approver key again: %v", out)
	// The approver key posted as a transport key, and the other way round.
	swapped := &pairPhPhone{name: "phone-three", transport: p.approver, approver: other.approver}
	status, out, _ = f.call(t, http.MethodPost, PhonePairPath, swapped.pairBody(t, f.leaf), pairPhAddr("192.0.2.204:4000"))
	require.Equal(t, http.StatusConflict, status, "the approver key as a transport key: %v", out)
	swapped = &pairPhPhone{name: "phone-three", transport: other.transport, approver: p.transport}
	status, out, _ = f.call(t, http.MethodPost, PhonePairPath, swapped.pairBody(t, f.leaf), pairPhAddr("192.0.2.205:4000"))
	require.Equal(t, http.StatusConflict, status, "the transport key as an approver key: %v", out)
	phones, err = store.ListPhones(context.Background(), f.db)
	require.NoError(t, err)
	require.Len(t, phones, 1)
}

// The answer to a pairing says nothing of the names in use: it is the same
// for a free name and a taken one, and a waiting phone never blocks a relay
// or a key device of its name.
func TestPhone_PairingSaysNothingOfNames(t *testing.T) {
	f := pairPhNewFixture(t)
	ctx := context.Background()
	f.pairKeyDevice(t, "example-ci")
	relay := f.pairRelayDevice(t, "example-laptop", pairIdentity(t, "example-laptop"))

	shape := func(name string, i int) (int, []string) {
		status, out, _ := f.call(t, http.MethodPost, PhonePairPath, pairPhNewPhone(t, name).pairBody(t, f.leaf),
			pairPhAddr(fmt.Sprintf("198.51.100.%d:4000", i)))
		var members []string
		for k := range out {
			members = append(members, k)
		}
		require.ElementsMatch(t, []string{"device", "code", "pending_until"}, members, name)
		return status, members
	}
	free, _ := shape("phone-free", 1)
	for i, taken := range []string{"example-laptop", "example-ci", "example-server", "phone-free"} {
		status, _ := shape(taken, i+2)
		require.Equal(t, free, status, "a pairing under %q is answered as one under a free name", taken)
	}
	require.Equal(t, http.StatusOK, free)

	// A waiting phone holds no name: a computer pairs under it.
	_, code := f.pair(t, pairPhNewPhone(t, "example-desk"), pairPhAddr("198.51.100.50:4000"))
	f.pairKeyDevice(t, "example-desk")
	// And the terminal step, which does take the name, is refused for it.
	shown, err := store.PhoneByCode(ctx, f.db, code, f.pairNow())
	require.NoError(t, err)
	_, _, err = ApprovePhone(ctx, f.db, f.rec, code, shown, f.pairNow())
	var taken *store.PhoneNameTakenError
	require.ErrorAs(t, err, &taken)
	require.Equal(t, store.DeviceKeyKind, taken.Holder.Kind)
	for _, e := range f.eventsOf(t, EventPaired) {
		require.NotEqual(t, KindPhone, e.Payload["kind"], "a refused approval records no pairing")
	}
	require.Equal(t, store.DeviceActive, relay.Status)
}

// Nothing but the terminal step approves a phone: no passkey ceremony takes
// one, and no file but the terminal command's calls the write.
func TestPhone_OnlyTheTerminalStepApproves(t *testing.T) {
	f := pairPhNewFixture(t)
	ctx := context.Background()
	p := pairPhNewPhone(t, "phone-one")
	device, _ := f.pair(t, p)

	// With no approver configured, and with one: never a passkey.
	_, err := f.svc.BeginApproval(ctx, device)
	require.ErrorIs(t, err, ErrNoApprover)
	approver := &pairPhApprover{}
	withPasskeys, err := NewChecked(Config{DB: f.db, Events: f.rec, PeerAuth: true, Approver: approver, LocalHost: "example-server",
		Server: ServerFacts{URL: "https://example-server.example.ts.net:8081", TLS: true}, Now: f.pairNow, Phones: &PhonesConfig{}})
	require.NoError(t, err)
	_, err = withPasskeys.BeginApproval(ctx, device)
	require.ErrorIs(t, err, ErrPhoneApproval)
	_, err = withPasskeys.FinishApproval(ctx, device, "ticket", []byte(`{}`))
	require.ErrorIs(t, err, ErrPhoneApproval)
	require.Zero(t, approver.calls, "the passkey ceremony was never reached")
	require.False(t, withPasskeys.InPlace(store.Device{Kind: KindPhone, Status: store.DeviceActive}))
	still, err := store.PhoneByID(ctx, f.db, device)
	require.NoError(t, err)
	require.Equal(t, store.DevicePending, still.Status)

	// The one write that activates a phone has one caller in the tree: the
	// terminal command. No handler, and nothing a request reaches, names it.
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	callers := map[string][]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); path != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		for _, name := range []string{"ActivatePhone(", "ApprovePhone(", "insertPhoneApproverTx("} {
			for _, line := range strings.Split(string(src), "\n") {
				if code, _, _ := strings.Cut(line, "//"); strings.Contains(code, name) && !strings.Contains(code, "func "+name) {
					callers[name] = append(callers[name], filepath.ToSlash(rel))
				}
			}
		}
		return nil
	}))
	require.Equal(t, map[string][]string{
		"ActivatePhone(":         {"internal/devices/phone.go"},
		"ApprovePhone(":          {"cmd/seamlessd/devices_phone.go"},
		"insertPhoneApproverTx(": {"internal/store/devices_phone.go"},
	}, callers, "a phone's pairing is approved by the terminal command alone")
}

// pairPhApprover is a passkey approver that counts what reaches it.
type pairPhApprover struct{ calls int }

func (a *pairPhApprover) BeginDeviceApproval(context.Context, string) (Ceremony, error) {
	a.calls++
	return Ceremony{}, nil
}

func (a *pairPhApprover) FinishDeviceApproval(context.Context, string, string, []byte) (store.Device, error) {
	a.calls++
	return store.Device{}, nil
}

func (a *pairPhApprover) BeginInPlaceApproval(context.Context, string) (Ceremony, error) {
	a.calls++
	return Ceremony{}, nil
}

func (a *pairPhApprover) FinishInPlaceApproval(context.Context, string, string, []byte) (store.Device, error) {
	a.calls++
	return store.Device{}, nil
}

func (a *pairPhApprover) PasskeysOn() bool { return true }
func (a *pairPhApprover) Origins() []string {
	return []string{"https://example-server.example.ts.net:8081"}
}

// A session is opened for a signature by the stored transport key over the
// ticket, the challenge, the device and the certificate the phone saw, and a
// phone's status is told to nothing less.
func TestPhone_SessionOpenIsCheckedInOrder(t *testing.T) {
	f := pairPhNewFixture(t)
	p, phone := f.paired(t, "phone-one")
	other, otherPhone := f.paired(t, "phone-two", pairPhAddr("198.51.100.1:4000"))
	waiting := pairPhNewPhone(t, "phone-three")
	waitingID, _ := f.pair(t, waiting, pairPhAddr("198.51.100.2:4000"))
	denied := pairPhNewPhone(t, "phone-four")
	deniedID, _ := f.pair(t, denied, pairPhAddr("198.51.100.3:4000"))
	_, err := f.svc.Revoke(context.Background(), deniedID, store.DeviceByConsole)
	require.NoError(t, err)
	_, err = f.svc.Revoke(context.Background(), otherPhone.ID, store.DeviceByConsole)
	require.NoError(t, err)
	const unknown = "01ARZ3NDEKTSV4RRFFQ69G5FAV"

	n := 0
	open := func(body map[string]any) (int, string) {
		n++
		status, out, _ := f.call(t, http.MethodPost, PhoneSessionPath, body, pairPhAddr(fmt.Sprintf("192.0.2.%d:4000", n)))
		reason, _ := out["reason"].(string)
		return status, reason
	}
	// Begin answers for any id, a phone's or nobody's, in one shape.
	for _, id := range []string{phone.ID, waitingID, unknown} {
		status, out, _ := f.call(t, http.MethodPost, PhoneSessionBeginPath, map[string]any{"device": id})
		require.Equal(t, http.StatusOK, status)
		require.Len(t, out, 2)
		require.Regexp(t, `^v1\.\d+\.[A-Za-z0-9_-]{22}$`, out["ticket"])
		require.Len(t, out["challenge"], 43)
	}
	var rows int
	require.NoError(t, f.db.QueryRow(`SELECT COUNT(*) FROM devices`).Scan(&rows))
	require.Equal(t, 4, rows, "begin stored nothing")

	// The signature, before the status: a caller that proves no key learns
	// nothing of any phone, and an id that names none fails the same way.
	for name, c := range map[string]struct {
		key    *pairPhPhone
		device string
	}{
		"another phone's key":               {other, phone.ID},
		"a waiting phone, by another key":   {p, waitingID},
		"a denied phone, by another key":    {p, deniedID},
		"a revoked phone, by another key":   {p, otherPhone.ID},
		"an id that names no phone":         {p, unknown},
		"an id that names a computer's row": {p, f.pairKeyDeviceID(t)},
	} {
		status, reason := open(f.openBody(t, c.key, c.device, f.leaf))
		require.Equal(t, http.StatusForbidden, status, name)
		require.Equal(t, RefusedSignature, reason, name)
	}
	// With its own key's signature, and only then, a phone is told its status.
	for name, c := range map[string]struct {
		key    *pairPhPhone
		device string
		status string
	}{
		"a waiting phone": {waiting, waitingID, store.DevicePending},
		"a denied phone":  {denied, deniedID, store.DeviceDenied},
		"a revoked phone": {other, otherPhone.ID, store.DeviceRevoked},
	} {
		status, reason := open(f.openBody(t, c.key, c.device, f.leaf))
		require.Equal(t, http.StatusForbidden, status, name)
		require.Equal(t, c.status, reason, name)
	}

	// The certificate the phone saw must be the one served.
	wrong := strings.Repeat("cd", 32)
	status, reason := open(f.openBody(t, p, phone.ID, wrong))
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, RefusedLeaf, reason, "a session signed for another certificate: a relaying impostor's")
	// A good signature whose request then names the served certificate is a
	// signature over another message.
	body := f.openBody(t, p, phone.ID, wrong)
	body["leaf"] = f.leaf
	status, reason = open(body)
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, RefusedSignature, reason)

	// The ticket is bound to the device it was drawn for.
	body = f.openBody(t, p, otherPhone.ID, f.leaf)
	body["device"] = phone.ID
	status, reason = open(body)
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, RefusedSignature, reason, "a ticket drawn for another device makes another challenge")

	// And so is its challenge: one drawn for another device, signed into a
	// request that names this one throughout, is another challenge here.
	status, drawn, _ := f.call(t, http.MethodPost, PhoneSessionBeginPath, map[string]any{"device": unknown}, pairPhAddr("192.0.2.250:4000"))
	require.Equal(t, http.StatusOK, status)
	foreign, ok := binaryMember(drawn["challenge"].(string))
	require.True(t, ok)
	msg, err := phonemsg.Session{Challenge: foreign, Device: phone.ID, Leaf: f.leaf, Ticket: drawn["ticket"].(string)}.Message()
	require.NoError(t, err)
	status, reason = open(map[string]any{"device": phone.ID, "ticket": drawn["ticket"], "leaf": f.leaf,
		"sig": phonemsg.Bytes(pairPhSign(t, p.transport, msg))})
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, RefusedSignature, reason, "the challenge is made of the device it was drawn for")

	// A ticket's form and its deadline.
	body = f.openBody(t, p, phone.ID, f.leaf)
	for _, bad := range []string{"", "v2." + strings.SplitN(body["ticket"].(string), ".", 2)[1], body["ticket"].(string) + "A",
		"v1.99999999999.AAAAAAAAAAAAAAAAAAAAAA", "v1.0.AAAAAAAAAAAAAAAAAAAAAA", "v1.+1.AAAAAAAAAAAAAAAAAAAAAA"} {
		changed := map[string]any{"device": phone.ID, "ticket": bad, "leaf": f.leaf, "sig": body["sig"]}
		status, reason = open(changed)
		require.Equal(t, http.StatusForbidden, status, bad)
		require.Equal(t, RefusedTicket, reason, bad)
	}
	f.pairAdvance(sessionTicketTTL)
	status, reason = open(body)
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, RefusedTicket, reason, "a ticket is good for a minute")

	// And the phone itself, with everything in order.
	status, reason = open(f.openBody(t, p, phone.ID, f.leaf))
	require.Equal(t, http.StatusOK, status, reason)

	// A body in another form is refused before anything is checked.
	for name, bad := range map[string]any{
		"a member too many":       map[string]any{"device": phone.ID, "ticket": "t", "leaf": f.leaf, "sig": "AA", "v": 1},
		"a device that is no id":  map[string]any{"device": "phone-one", "ticket": "t", "leaf": f.leaf, "sig": "AA"},
		"a signature in base64":   map[string]any{"device": phone.ID, "ticket": "t", "leaf": f.leaf, "sig": "+/+/"},
		"begin with a name":       nil,
		"begin with a lower case": nil,
	} {
		path := PhoneSessionPath
		if bad == nil {
			path, bad = PhoneSessionBeginPath, map[string]any{"device": map[string]string{"begin with a name": "phone-one",
				"begin with a lower case": strings.ToLower(phone.ID)}[name]}
		}
		status, out, _ := f.call(t, http.MethodPost, path, bad)
		require.Equal(t, http.StatusBadRequest, status, name)
		require.Equal(t, "input", out["reason"], name)
	}
}

// pairKeyDeviceID pairs a key device and returns its id.
func (f *pairPhFixture) pairKeyDeviceID(t *testing.T) string {
	t.Helper()
	d, _ := f.pairKeyDevice(t, "example-ci")
	return d.ID
}

// A session open is used once: the same request again, signature and all, is
// refused, whoever sends it.
func TestPhone_AReplayedSessionOpenIsRefused(t *testing.T) {
	f := pairPhNewFixture(t)
	p, phone := f.paired(t, "phone-one")
	body := f.openBody(t, p, phone.ID, f.leaf)
	status, out, _ := f.call(t, http.MethodPost, PhoneSessionPath, body)
	require.Equal(t, http.StatusOK, status, "%v", out)
	first := out["token"].(string)
	for _, from := range []string{pairPhFrom, "198.51.100.9:4000"} {
		status, out, _ = f.call(t, http.MethodPost, PhoneSessionPath, body, pairPhAddr(from))
		require.Equal(t, http.StatusForbidden, status, "%v", out)
		require.Equal(t, RefusedTicket, out["reason"])
		require.NotContains(t, out, "token")
	}
	status, _, _ = f.call(t, http.MethodGet, PhoneDevicePath, nil, pairPhToken(first))
	require.Equal(t, http.StatusOK, status, "the session the first open made stands")
}

// A phone holds at most four sessions, each for fifteen minutes and never
// longer, however it is used.
func TestPhone_SessionsAreCappedAndNeverRenewed(t *testing.T) {
	f := pairPhNewFixture(t)
	p, phone := f.paired(t, "phone-one")
	device := func(token string) int {
		status, _, _ := f.call(t, http.MethodGet, PhoneDevicePath, nil, pairPhToken(token))
		return status
	}
	var tokens []string
	for range maxPhoneSessions {
		tokens = append(tokens, f.session(t, p, phone.ID))
		f.pairAdvance(time.Second)
	}
	for _, token := range tokens {
		require.Equal(t, http.StatusOK, device(token))
	}
	fifth := f.session(t, p, phone.ID)
	require.Equal(t, http.StatusUnauthorized, device(tokens[0]), "a fifth session displaces the oldest")
	for _, token := range append(tokens[1:], fifth) {
		require.Equal(t, http.StatusOK, device(token))
	}
	require.NotEqual(t, tokens[1], tokens[2])

	// Used every minute, a session still ends when it was said to.
	f.pairAdvance(SessionTTL - time.Minute)
	require.Equal(t, http.StatusOK, device(fifth))
	f.pairAdvance(time.Minute)
	status, out, _ := f.call(t, http.MethodGet, PhoneDevicePath, nil, pairPhToken(fifth))
	require.Equal(t, http.StatusUnauthorized, status)
	require.Equal(t, "session", out["reason"])
	for _, token := range tokens {
		require.Equal(t, http.StatusUnauthorized, device(token))
	}
	f.svc.phones.mu.Lock()
	f.svc.phones.expire(f.pairNow())
	left := len(f.svc.phones.sessions) + len(f.svc.phones.byDevice)
	f.svc.phones.mu.Unlock()
	require.Zero(t, left, "an ended session is kept nowhere")
	// The server keeps a token's hash, never the token.
	token := f.session(t, p, phone.ID)
	f.svc.phones.mu.Lock()
	for hash := range f.svc.phones.sessions {
		require.NotContains(t, token, hash)
		require.Equal(t, sessionTokenHash(token), hash)
	}
	f.svc.phones.mu.Unlock()
}

// A restart forgets every session and every ticket: the daemon that starts
// again has another secret and no token.
func TestPhone_ARestartForgetsTokensAndTickets(t *testing.T) {
	f := pairPhNewFixture(t)
	p, phone := f.paired(t, "phone-one")
	token := f.session(t, p, phone.ID)
	drawn := f.openBody(t, p, phone.ID, f.leaf)

	// The same database, the same certificate, a new process.
	again := pairPhService(t, f.pairFixture, f.rec)
	again.phones.served.Store(&f.leaf)
	edge := again.Edge(f.probe())
	call := func(method, path string, body any, token string) (int, map[string]any) {
		var reader io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			require.NoError(t, err)
			reader = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, reader)
		req.TLS, req.RemoteAddr = &tls.ConnectionState{}, pairPhFrom
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rr := httptest.NewRecorder()
		edge.ServeHTTP(rr, req)
		var out map[string]any
		if rr.Body.Len() > 0 {
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
		}
		return rr.Code, out
	}
	status, out := call(http.MethodGet, PhoneDevicePath, nil, token)
	require.Equal(t, http.StatusUnauthorized, status)
	require.Equal(t, "session", out["reason"])
	status, _ = call(http.MethodGet, OwnerAPIPrefix+"/hello", nil, token)
	require.Equal(t, http.StatusUnauthorized, status, "a token no session answers to is refused at the edge, for every route")
	require.Empty(t, f.reached())
	status, out = call(http.MethodPost, PhoneSessionPath, drawn, "")
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, RefusedSignature, out["reason"], "a ticket of the process before makes another challenge here")

	// The phone opens another, silently: its pairing is in the database.
	status, out = call(http.MethodPost, PhoneSessionBeginPath, map[string]any{"device": phone.ID}, "")
	require.Equal(t, http.StatusOK, status)
	challenge, _ := binaryMember(out["challenge"].(string))
	msg, err := phonemsg.Session{Challenge: challenge, Device: phone.ID, Leaf: f.leaf, Ticket: out["ticket"].(string)}.Message()
	require.NoError(t, err)
	status, out = call(http.MethodPost, PhoneSessionPath, map[string]any{"device": phone.ID, "ticket": out["ticket"], "leaf": f.leaf,
		"sig": phonemsg.Bytes(pairPhSign(t, p.transport, msg))}, "")
	require.Equal(t, http.StatusOK, status, "%v", out)
}

// What a caller sends without a credential is limited by the address it
// comes from, never by the phone it names: a peer on the network cannot lock
// the owner's phone out.
func TestPhone_LimitsArePerSourceNeverPerPhone(t *testing.T) {
	f := pairPhNewFixture(t)
	p, phone := f.paired(t, "phone-one", pairPhAddr("203.0.113.99:4000"))
	const peer, owner = "198.51.100.66:4000", "203.0.113.99:4000"

	// A peer fails to open the owner's phone, over and over.
	forged := pairPhNewPhone(t, "phone-forged")
	for i := range maxFailedOpenPerSource {
		status, out, _ := f.call(t, http.MethodPost, PhoneSessionPath, f.openBody(t, forged, phone.ID, f.leaf, pairPhAddr(peer)), pairPhAddr(peer))
		require.Equal(t, http.StatusForbidden, status, "try %d: %v", i, out)
	}
	// Its next is refused unread, even a body nobody could fault.
	status, out, hdr := f.call(t, http.MethodPost, PhoneSessionPath, pairPhUnread{t}, pairPhAddr(peer))
	require.Equal(t, http.StatusTooManyRequests, status)
	require.Equal(t, RefusedLimit, out["reason"])
	require.Equal(t, "60", hdr.Get("Retry-After"))
	// Another port of that address is that address.
	status, _, _ = f.call(t, http.MethodPost, PhoneSessionPath, pairPhUnread{t}, pairPhAddr("198.51.100.66:9"))
	require.Equal(t, http.StatusTooManyRequests, status)
	// The owner's phone, from its own address, opens as ever.
	require.NotEmpty(t, f.session(t, p, phone.ID, pairPhAddr(owner)))
	// A minute on the peer may try again.
	f.pairAdvance(phoneLimitWindow)
	status, _, _ = f.call(t, http.MethodPost, PhoneSessionPath, f.openBody(t, forged, phone.ID, f.leaf, pairPhAddr(peer)), pairPhAddr(peer))
	require.Equal(t, http.StatusForbidden, status)

	// A phone told its status is not counted: it proved its key.
	waiting := pairPhNewPhone(t, "phone-two")
	waitingID, _ := f.pair(t, waiting, pairPhAddr(owner))
	f.pairAdvance(phoneLimitWindow)
	for range maxFailedOpenPerSource + 3 {
		status, out, _ := f.call(t, http.MethodPost, PhoneSessionPath, f.openBody(t, waiting, waitingID, f.leaf, pairPhAddr(owner)), pairPhAddr(owner))
		require.Equal(t, http.StatusForbidden, status)
		require.Equal(t, store.DevicePending, out["reason"])
	}

	// Pairings: six a minute from one address, an IPv6 /64 being one.
	f.pairAdvance(phoneLimitWindow)
	const v6 = "[2001:db8:7:7::%x]:4000"
	for i := range maxPairPerSource {
		status, out, _ := f.call(t, http.MethodPost, PhonePairPath, pairPhNewPhone(t, "phone-v6").pairBody(t, f.leaf), pairPhAddr(fmt.Sprintf(v6, i+1)))
		require.Equal(t, http.StatusOK, status, "%v", out)
	}
	status, out, _ = f.call(t, http.MethodPost, PhonePairPath, pairPhUnread{t}, pairPhAddr(fmt.Sprintf(v6, 0xffff)))
	require.Equal(t, http.StatusTooManyRequests, status)
	require.Equal(t, RefusedLimit, out["reason"])
	_, code := f.pair(t, pairPhNewPhone(t, "phone-three"), pairPhAddr("[2001:db8:7:8::1]:4000"))
	require.NotEmpty(t, code, "the next /64 is another address")

	// Tickets: sixty a minute from one address.
	for i := range maxBeginPerSource {
		status, _, _ := f.call(t, http.MethodPost, PhoneSessionBeginPath, map[string]any{"device": phone.ID}, pairPhAddr(peer))
		require.Equal(t, http.StatusOK, status, "ticket %d", i)
	}
	status, _, _ = f.call(t, http.MethodPost, PhoneSessionBeginPath, pairPhUnread{t}, pairPhAddr(peer))
	require.Equal(t, http.StatusTooManyRequests, status)
	status, _, _ = f.call(t, http.MethodPost, PhoneSessionBeginPath, map[string]any{"device": phone.ID}, pairPhAddr(owner))
	require.Equal(t, http.StatusOK, status)

	// The limiter's table is bounded by its own size, not by who calls.
	st := f.svc.phones
	for i := range maxLimitSources + 50 {
		st.allow("pair", fmt.Sprintf("192.0.%d.%d", i/250, i%250), maxPairPerSource, f.pairNow())
	}
	st.mu.Lock()
	size := len(st.limits)
	st.mu.Unlock()
	require.LessOrEqual(t, size, maxLimitSources)
}

// A refusal is on the record as a fixed word and a count, at most once a
// minute for each word, and never with anything a caller sent.
func TestPhone_RefusalsAreRecordedCoalesced(t *testing.T) {
	f := pairPhNewFixture(t)
	p, phone := f.paired(t, "phone-one")
	forged := pairPhNewPhone(t, "phone-forged")
	bad := func(i int) {
		status, _, _ := f.call(t, http.MethodPost, PhoneSessionPath, f.openBody(t, forged, phone.ID, f.leaf),
			pairPhAddr(fmt.Sprintf("198.51.100.%d:4000", i)))
		require.Equal(t, http.StatusForbidden, status)
	}
	for i := range 5 {
		bad(i)
	}
	got := f.eventsOf(t, EventPhoneRefused)
	require.Len(t, got, 1, "five refusals in a minute are one event")
	require.Equal(t, map[string]any{"reason": RefusedSignature, "count": float64(1)}, got[0].Payload)
	require.Empty(t, got[0].ItemID, "an id a caller merely claimed is not recorded")
	f.pairAdvance(refusedEvery)
	bad(6)
	got = f.eventsOf(t, EventPhoneRefused)
	require.Len(t, got, 2)
	require.Equal(t, map[string]any{"reason": RefusedSignature, "count": float64(5)}, got[1].Payload, "the next one carries those in between")

	// Each word has its own event.
	status, _, _ := f.call(t, http.MethodPost, PhoneSessionPath, f.openBody(t, p, phone.ID, strings.Repeat("ab", 32)))
	require.Equal(t, http.StatusForbidden, status)
	status, _, _ = f.call(t, http.MethodPost, PhoneSessionPath, map[string]any{"device": phone.ID, "ticket": "v1.1.AAAAAAAAAAAAAAAAAAAAAA",
		"leaf": f.leaf, "sig": "AA"})
	require.Equal(t, http.StatusForbidden, status)
	words := map[string]int{}
	for _, e := range f.eventsOf(t, EventPhoneRefused) {
		words[e.Payload["reason"].(string)]++
		require.Len(t, e.Payload, 2)
	}
	require.Equal(t, map[string]int{RefusedSignature: 2, RefusedLeaf: 1, RefusedTicket: 1}, words)

	// Another package's refusal is recorded the same way, with the phone its
	// session proved.
	f.svc.NotePhoneRefusal(context.Background(), phone.ID, "paused")
	f.svc.NotePhoneRefusal(context.Background(), phone.ID, "paused")
	var paused []core.Event
	for _, e := range f.eventsOf(t, EventPhoneRefused) {
		if e.Payload["reason"] == "paused" {
			paused = append(paused, e)
		}
	}
	require.Len(t, paused, 1)
	require.Equal(t, phone.ID, paused[0].ItemID)
}

// Revoking a phone ends, together, its approver credential and what that key
// approved; then its sessions, and the request it is making right now.
func TestPhone_RevocationEndsItsSessionsAndARunningRequest(t *testing.T) {
	f := pairPhNewFixture(t)
	ctx := context.Background()
	p, phone := f.paired(t, "phone-one")
	client := f.http(nil)
	status, out := f.do(t, client, http.MethodPost, PhoneSessionPath, f.openBody(t, p, phone.ID, f.leaf), "")
	require.Equal(t, http.StatusOK, status, "%v", out)
	token := out["token"].(string)
	second := f.session(t, p, phone.ID)

	done := make(chan error, 1)
	req, err := http.NewRequest(http.MethodGet, f.ts.URL+OwnerAPIPrefix+"/hold", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	go func() {
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		done <- err
	}()
	var held pairPhProbe
	select {
	case held = <-f.seen:
	case <-time.After(5 * time.Second):
		t.Fatal("the held request never reached the route")
	}
	require.True(t, held.isPhone)
	require.NoError(t, held.ctxErr())

	_, err = f.svc.Revoke(ctx, phone.ID, store.DeviceByConsole)
	require.NoError(t, err)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("revoking the phone did not end its request")
	}
	require.ErrorIs(t, held.ctxErr(), context.Canceled)

	for _, tok := range []string{token, second} {
		status, out = f.do(t, client, http.MethodGet, PhoneDevicePath, nil, tok)
		require.Equal(t, http.StatusUnauthorized, status)
		require.Equal(t, "session", out["reason"])
		status, _ = f.do(t, client, http.MethodGet, OwnerAPIPrefix+"/hello", nil, tok)
		require.Equal(t, http.StatusUnauthorized, status)
	}
	require.Empty(t, f.reached(), "no route saw the revoked phone again")
	_, err = store.PhoneApprover(ctx, f.db, phone.ID)
	require.ErrorIs(t, err, store.ErrApproverNotFound, "its approver key went in the same transaction")
	revoked := f.eventsOf(t, EventRevoked)
	require.Len(t, revoked, 1)
	require.Equal(t, phone.ID, revoked[0].ItemID)
	require.Equal(t, map[string]any{"kind": KindPhone, "name": "phone-one", "action": "revoke", "by": store.DeviceByConsole,
		"requests": float64(1), "credentials": float64(1), "sessions": float64(2)}, revoked[0].Payload)

	// Its key opens nothing more, and is told why.
	status, out = f.do(t, client, http.MethodPost, PhoneSessionPath, f.openBody(t, p, phone.ID, f.leaf), "")
	require.Equal(t, http.StatusForbidden, status)
	require.Equal(t, store.DeviceRevoked, out["reason"])
}

// A phone unpairs itself: its own access, and nothing else.
func TestPhone_UnpairsItselfAndNothingElse(t *testing.T) {
	f := pairPhNewFixture(t)
	ctx := context.Background()
	p, phone := f.paired(t, "phone-one")
	_, other := f.paired(t, "phone-two", pairPhAddr("198.51.100.1:4000"))
	relay := f.pairRelayDevice(t, "example-laptop", pairIdentity(t, "example-laptop"))
	token := f.session(t, p, phone.ID)

	// The request names no device: one that tries is refused.
	status, out, _ := f.call(t, http.MethodPost, PhoneRevokePath, map[string]any{"device": other.ID}, pairPhToken(token))
	require.Equal(t, http.StatusBadRequest, status, "%v", out)
	status, _, _ = f.call(t, http.MethodPost, PhoneRevokePath, nil)
	require.Equal(t, http.StatusUnauthorized, status, "no session, no revocation")
	status, _, _ = f.call(t, http.MethodPost, PhoneRevokePath, nil, pairPhToken(pairPhSharedKey))
	require.Equal(t, http.StatusUnauthorized, status, "a key is no session")
	status, _, _ = f.call(t, http.MethodGet, PhoneRevokePath, nil, pairPhToken(token))
	require.Equal(t, http.StatusMethodNotAllowed, status)

	status, out, _ = f.call(t, http.MethodPost, PhoneRevokePath, nil, pairPhToken(token))
	require.Equal(t, http.StatusOK, status, "%v", out)
	require.Equal(t, map[string]any{"device": phone.ID, "status": store.DeviceRevoked}, out)
	gone, err := store.DeviceByID(ctx, f.db, phone.ID)
	require.NoError(t, err)
	require.Equal(t, store.DeviceRevoked, gone.Status)
	require.Equal(t, store.DeviceByPhone, gone.RevokedBy)
	for _, id := range []string{other.ID, relay.ID} {
		d, err := store.DeviceByID(ctx, f.db, id)
		require.NoError(t, err)
		require.Equal(t, store.DeviceActive, d.Status, "another device is untouched")
	}
	status, _, _ = f.call(t, http.MethodPost, PhoneRevokePath, nil, pairPhToken(token))
	require.Equal(t, http.StatusUnauthorized, status, "the session ended with the phone")
}

// A phone revoked by another process (the terminal) is stopped at its next
// request, and a request it is making is ended by the sweep.
func TestPhone_RevokedElsewhereStopsTheNextRequest(t *testing.T) {
	f := pairPhNewFixture(t)
	ctx := context.Background()
	p, phone := f.paired(t, "phone-one")
	token := f.session(t, p, phone.ID)
	running, done := f.svc.track(ctx, phone.ID)
	defer done()

	_, err := store.RevokeDevice(ctx, f.db, phone.ID, store.DeviceByTerminal, f.pairNow())
	require.NoError(t, err)
	f.svc.sweep(ctx)
	require.ErrorIs(t, running.Err(), context.Canceled, "the sweep ends what it is making")
	f.svc.phones.mu.Lock()
	left := len(f.svc.phones.sessions)
	f.svc.phones.mu.Unlock()
	require.Zero(t, left, "and drops its sessions")

	// Without the sweep, the next request reads the row and stops there.
	p2, phone2 := f.paired(t, "phone-two", pairPhAddr("198.51.100.1:4000"))
	token2 := f.session(t, p2, phone2.ID)
	_, err = store.RevokeDevice(ctx, f.db, phone2.ID, store.DeviceByTerminal, f.pairNow())
	require.NoError(t, err)
	for _, path := range []string{OwnerAPIPrefix + "/hello", PhoneDevicePath} {
		status, out, _ := f.call(t, http.MethodGet, path, nil, pairPhToken(token2))
		require.Equal(t, http.StatusUnauthorized, status, path)
		require.Equal(t, "session", out["reason"])
	}
	status, _, _ := f.call(t, http.MethodGet, OwnerAPIPrefix+"/hello", nil, pairPhToken(token))
	require.Equal(t, http.StatusUnauthorized, status)
	require.Empty(t, f.reached())
}

// The session is bound to the phone's row as it was when the session opened:
// a row that is another phone's by now answers to no token of the first.
func TestPhone_SessionIsBoundToTheRowItWasOpenedFor(t *testing.T) {
	f := pairPhNewFixture(t)
	p, phone := f.paired(t, "phone-one")
	token := f.session(t, p, phone.ID)
	other := pairPhNewPhone(t, "phone-two")
	_, err := f.db.Exec(`UPDATE devices SET public_key = ?, key_hash = ? WHERE id = ?`, other.spki(t), PublicKeyHash(other.spki(t)), phone.ID)
	require.NoError(t, err)
	status, _, _ := f.call(t, http.MethodGet, OwnerAPIPrefix+"/hello", nil, pairPhToken(token))
	require.Equal(t, http.StatusUnauthorized, status)
	require.Empty(t, f.reached())
}

// The edge of the owner API: no certificate, no odd path, and a token that
// is not an open session never passes on as an unknown key.
func TestPhone_OwnerAPIEdge(t *testing.T) {
	f := pairPhNewFixture(t)
	p, phone := f.paired(t, "phone-one")
	token := f.session(t, p, phone.ID)

	// A relay's connection is no way in, paired or not, token or not.
	id := pairIdentity(t, "example-laptop")
	f.pairRelayDevice(t, "example-laptop", id)
	relay := f.http(id)
	for _, path := range []string{PhonePairPath, PhoneDevicePath, OwnerAPIPrefix + "/hello"} {
		status, out := f.do(t, relay, http.MethodPost, path, p.pairBody(t, f.leaf), token)
		require.Equal(t, http.StatusForbidden, status, path)
		require.Equal(t, "certificate", out["reason"], path)
	}
	require.Empty(t, f.reached())

	// A path that is not in its clean form reaches nothing.
	for _, path := range []string{PhonePairPath + "/", OwnerAPIPrefix + "//pair", OwnerAPIPrefix + "/./device", OwnerAPIPrefix + "/x/../device"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL.Path = path
		req.TLS, req.RemoteAddr = &tls.ConnectionState{}, pairPhFrom
		req.Header.Set("Authorization", "Bearer "+token)
		rr := httptest.NewRecorder()
		f.edge.ServeHTTP(rr, req)
		require.Equal(t, http.StatusNotFound, rr.Code, path)
	}
	require.Empty(t, f.reached())

	// A token of a session token's shape that is no open session is refused
	// here, for every path under the prefix.
	never := SessionTokenPrefix + strings.Repeat("A", 43)
	require.True(t, isSessionToken(never))
	for _, path := range []string{PhoneDevicePath, PhoneRevokePath, OwnerAPIPrefix + "/hello", OwnerAPIPrefix} {
		for _, tok := range []string{never, SessionTokenPrefix, SessionTokenPrefix + "short", token + "A"} {
			status, out, _ := f.call(t, http.MethodGet, path, nil, pairPhToken(tok))
			require.Equal(t, http.StatusUnauthorized, status, "%s with %s", path, tok)
			require.Equal(t, "session", out["reason"])
		}
	}
	require.Empty(t, f.reached())

	// No session at all: this package's routes refuse, and any other path
	// passes on unmarked, so the route behind decides (a phone's route asks
	// PhoneOf, and refuses).
	key := f.pairKeyDeviceKey(t)
	for _, auth := range []string{"", pairPhSharedKey, key} {
		with := []func(*http.Request){}
		if auth != "" {
			with = append(with, pairPhToken(auth))
		}
		status, _, _ := f.call(t, http.MethodGet, PhoneDevicePath, nil, with...)
		require.Equal(t, http.StatusUnauthorized, status)
		status, _, _ = f.call(t, http.MethodGet, OwnerAPIPrefix+"/hello", nil, with...)
		require.Equal(t, http.StatusNoContent, status)
		got := f.reached()
		require.Len(t, got, 1)
		require.False(t, got[0].isPhone, "no session, no phone")
		require.False(t, got[0].paired, "under the owner API a device key is no credential either")
	}

	// The relay attribute headers never reach a route under the prefix.
	seen := false
	edge := f.svc.Edge(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen = true
		for name := range r.Header {
			require.False(t, hasRelayPrefix(name), name)
		}
	}))
	req := httptest.NewRequest(http.MethodGet, OwnerAPIPrefix+"/hello", nil)
	req.TLS = &tls.ConnectionState{}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(RelayUIDHeader, "0")
	edge.ServeHTTP(httptest.NewRecorder(), req)
	require.True(t, seen)
}

// pairKeyDeviceKey pairs a key device and returns its key.
func (f *pairPhFixture) pairKeyDeviceKey(t *testing.T) string {
	t.Helper()
	_, key := f.pairKeyDevice(t, "example-ci")
	return key
}

// A phone's token is a credential under the owner API and nowhere else: on
// every other path the edge marks nothing, and Bearer, the one verifier MCP,
// the hooks, A2A and the console share, is false for it.
func TestPhone_TokenIsNoCredentialOffTheOwnerAPI(t *testing.T) {
	f := pairPhNewFixture(t)
	p, phone := f.paired(t, "phone-one")
	token := f.session(t, p, phone.ID)
	for _, path := range []string{"/api/mcp", "/api/hooks/session-start", "/api/a2a", "/console/", "/console/devices", "/console/events",
		"/healthz", "/api/pair", "/api/owner", "/api/owner/v10/device", "/api/owner/v1x", "/API/OWNER/V1/device"} {
		status, _, _ := f.call(t, http.MethodPost, path, nil, pairPhToken(token))
		if path == "/api/pair" {
			require.Empty(t, f.reached(), "the pairing endpoint is the edge's own")
			continue
		}
		require.Equal(t, http.StatusNoContent, status, path)
		got := f.reached()
		require.Len(t, got, 1, path)
		require.False(t, got[0].isPhone, "%s: the token marks no request outside the owner API", path)
		require.False(t, got[0].paired, path)
		require.False(t, got[0].bearer, "%s: Bearer is false for a phone's token", path)
		require.False(t, got[0].bearerNoKey, path)
	}
	// The shared key on the same paths is the owner's, as before.
	status, _, _ := f.call(t, http.MethodPost, "/api/mcp", nil, pairPhToken(pairPhSharedKey))
	require.Equal(t, http.StatusNoContent, status)
	require.True(t, f.reached()[0].bearer)
}

// Bearer is false for a phone by construction (the edge never marks one with
// a Credential) and by refusal (it says no to everything a phone could be
// taken for).
func TestBearer_NeverAPhone(t *testing.T) {
	req := func(auth string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/mcp", nil)
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		return r
	}
	phone := Phone{DeviceID: "01PHONE", Name: "phone-one", KeyHash: strings.Repeat("a", 64), Session: "s"}
	token := SessionTokenPrefix + strings.Repeat("A", 43)

	// A request the edge marked as a phone's: false, whatever else it carries.
	marked := req("shared-key")
	marked = marked.WithContext(withPhone(marked.Context(), phone))
	require.False(t, Bearer(marked, "shared-key"), "a phone's request is never the owner's key, even beside the key itself")
	both := marked.WithContext(WithCredential(marked.Context(), Credential{DeviceID: "01DEV", Kind: KindKey, Name: "example-ci"}))
	require.False(t, Bearer(both, ""), "nor beside a device's credential")
	_, credential := CredentialOf(both.Context())
	require.False(t, credential, "and it carries no Credential for the places that read one directly (the console's classify)")

	// A Credential of kind phone cannot be carried, and is refused if it were.
	carried := req("")
	carried = carried.WithContext(WithCredential(carried.Context(), Credential{DeviceID: "01PHONE", Kind: KindPhone, Name: "phone-one"}))
	require.Nil(t, carried.Context().Value(credentialKey{}), "WithCredential carries no phone")
	_, ok := CredentialOf(carried.Context())
	require.False(t, ok)
	require.False(t, Bearer(carried, ""))
	forced := req("")
	forced = forced.WithContext(context.WithValue(forced.Context(), credentialKey{}, Credential{DeviceID: "01PHONE", Kind: KindPhone}))
	_, ok = CredentialOf(forced.Context())
	require.False(t, ok, "CredentialOf returns no phone")
	require.False(t, Bearer(forced, ""), "Bearer refuses the kind outright")

	// A bearer token of a session token's shape matches nothing, not even a
	// shared key spelled the same, nor through a paired computer's request.
	require.False(t, Bearer(req(token), "shared-key"))
	require.False(t, Bearer(req(token), token))
	relayed := req(token)
	relayed = relayed.WithContext(WithCredential(relayed.Context(), Credential{DeviceID: "01DEV", Kind: KindRelay, Name: "example-laptop"}))
	require.False(t, Bearer(relayed, ""), "a session token gets nowhere through a relay's connection either")

	// Everything else is as it was.
	require.True(t, Bearer(req("shared-key"), "shared-key"))
	require.True(t, Bearer(req(SessionTokenPrefix+"not-a-token"), SessionTokenPrefix+"not-a-token"), "only the exact shape is a session token")
	paired := req("")
	paired = paired.WithContext(WithCredential(paired.Context(), Credential{DeviceID: "01DEV", Kind: KindKey, Name: "example-ci"}))
	require.True(t, Bearer(paired, ""))
	_, isPhone := PhoneOf(context.WithValue(context.Background(), phoneKey{}, Phone{}))
	require.False(t, isPhone, "a Phone that names no device is none")
}

// Bearer's own refusal of the kind, apart from the two that stand in front of
// it (WithCredential carries no phone, CredentialOf returns none): a
// Credential of kind phone, however it came to be on the request, is not the
// owner's key.
func TestBearer_RefusesThePhoneKindItself(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/api/mcp", nil)
	r = r.WithContext(context.WithValue(r.Context(), credentialKey{}, Credential{DeviceID: "01PHONE", Kind: KindPhone, Name: "phone-one"}))
	require.False(t, Bearer(r, ""))
	require.False(t, Bearer(r, "shared-key"))
	carried := httptest.NewRequest(http.MethodGet, "/api/mcp", nil)
	carried = carried.WithContext(WithCredential(carried.Context(), Credential{DeviceID: "01PHONE", Kind: KindPhone, Name: "phone-one"}))
	require.False(t, Bearer(carried, ""))
}

// With the feature off the owner API's prefix is a path like any other, and
// nothing of a phone exists.
func TestPhone_FeatureOffNothingExists(t *testing.T) {
	f := pairNewFixture(t, false)
	require.False(t, f.svc.PhonesOn())
	reached := 0
	edge := f.svc.Edge(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		_, isPhone := PhoneOf(r.Context())
		require.False(t, isPhone)
		http.NotFound(w, r)
	}))
	for _, path := range []string{PhonePairPath, PhoneSessionBeginPath, PhoneSessionPath, PhoneDevicePath, PhoneRevokePath} {
		for _, tlsState := range []*tls.ConnectionState{nil, {}} {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"v":1}`))
			req.TLS = tlsState
			req.Header.Set("Authorization", "Bearer "+SessionTokenPrefix+strings.Repeat("A", 43))
			rr := httptest.NewRecorder()
			edge.ServeHTTP(rr, req)
			require.Equal(t, http.StatusNotFound, rr.Code, "%s: the routes behind the edge answer, and have no such route", path)
		}
	}
	require.Equal(t, 10, reached)

	ctx := context.Background()
	_, err := f.svc.PairPhone(ctx, PhonePairInput{Name: "phone-one"})
	require.ErrorIs(t, err, ErrPhonesOff)
	_, err = f.svc.BeginSession("01ARZ3NDEKTSV4RRFFQ69G5FAV")
	require.ErrorIs(t, err, ErrPhonesOff)
	_, err = f.svc.OpenSession(ctx, SessionInput{})
	require.ErrorIs(t, err, ErrPhonesOff)
	_, on := f.svc.PhoneFacts()
	require.False(t, on)
	f.svc.ServeLeaf([]byte("certificate"))
	f.svc.NotePhoneRefusal(ctx, "", RefusedSignature)
	got, err := events.NewRecorder(f.db).ByKinds(ctx, []core.EventKind{EventPhoneRefused}, "", "", 10)
	require.NoError(t, err)
	require.Empty(t, got)
}

// What a phone scans to find the server: the https origin and the
// certificate, the first one listed when a proxy ends TLS.
func TestPhoneFacts_TheTextAPhoneScans(t *testing.T) {
	f := pairPhNewFixture(t)
	facts, on := f.svc.PhoneFacts()
	require.True(t, on)
	require.Equal(t, "https://example-server.example.ts.net:8081", facts.URL)
	require.Equal(t, f.leaf, facts.Leaf)
	require.Equal(t, "seamless-pair:1?url=https%3A%2F%2Fexample-server.example.ts.net%3A8081&leaf="+f.leaf, facts.Text)
	require.Empty(t, facts.Why)
	require.False(t, facts.Loopback)

	// A proxy ends TLS: the listed certificates are accepted beside the
	// daemon's own, and the first one is what the text names.
	proxy, next := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	colons := strings.ToUpper(strings.Join(strings.Split(strings.Repeat("cd ", 32), " ")[:32], ":"))
	g := pairPhNewFixture(t, proxy, colons, proxy)
	facts, _ = g.svc.PhoneFacts()
	require.Equal(t, proxy, facts.Leaf)
	require.Equal(t, []string{proxy, next, g.leaf}, g.svc.phones.leaves(), "each once, the listed ones first")
	for _, leaf := range []string{proxy, next, g.leaf} {
		p := pairPhNewPhone(t, "phone-one")
		status, out, _ := g.call(t, http.MethodPost, PhonePairPath, p.pairBody(t, leaf), pairPhAddr("198.51.100."+fmt.Sprint(len(leaf)%200)+":1"))
		require.Equal(t, http.StatusOK, status, "%v", out)
	}
	_, err := NewChecked(Config{Phones: &PhonesConfig{Certificates: []string{"not a fingerprint"}}})
	require.Error(t, err)
	require.Panics(t, func() { New(Config{Phones: &PhonesConfig{Certificates: []string{"abcd"}}}) })

	// Nothing to show: no certificate yet, an address that is not https, one
	// that names a user.
	for name, c := range map[string]struct {
		url   string
		serve bool
		why   string
	}{
		"no certificate known":   {"https://example-server.example.ts.net:8081", false, "no server certificate is known yet"},
		"an http address":        {"http://example-server.example.ts.net:8081", true, "not https"},
		"an address with a user": {"https://owner@example-server.example.ts.net:8081", true, "names a user"},
	} {
		svc, err := NewChecked(Config{Server: ServerFacts{URL: c.url, TLS: true}, Phones: &PhonesConfig{}})
		require.NoError(t, err)
		if c.serve {
			svc.ServeLeaf([]byte("certificate"))
		}
		facts, on := svc.PhoneFacts()
		require.True(t, on)
		require.Empty(t, facts.Text, name)
		require.Contains(t, facts.Why, c.why, name)
	}
	svc, err := NewChecked(Config{Server: ServerFacts{URL: "https://127.0.0.1:8081", TLS: true}, Phones: &PhonesConfig{}})
	require.NoError(t, err)
	svc.ServeLeaf([]byte("certificate"))
	facts, _ = svc.PhoneFacts()
	require.True(t, facts.Loopback, "a loopback address is one no phone reaches")
	require.NotEmpty(t, facts.Text)
	svc.ServeLeafFingerprint(proxy)
	facts, _ = svc.PhoneFacts()
	require.Equal(t, proxy, facts.Leaf)
}

// The address a limit counts by, and the one the record shows.
func TestPhoneSource(t *testing.T) {
	for addr, want := range map[string]string{
		"203.0.113.7:4000":         "203.0.113.7",
		"203.0.113.7":              "203.0.113.7",
		"127.0.0.1:1":              "loopback",
		"127.9.9.9:1":              "loopback",
		"[::1]:1":                  "loopback",
		"[::ffff:127.0.0.1]:1":     "loopback",
		"[::ffff:203.0.113.7]:1":   "203.0.113.7",
		"[2001:db8:1:2:3:4:5:6]:1": "2001:db8:1:2::/64",
		"[fe80::1%en0]:1":          "fe80::/64",
		"":                         "text ",
		"not an address":           "text not an address",
	} {
		require.Equal(t, want, phoneSource(addr), addr)
	}
	require.Equal(t, "203.0.113.7", peerAddr("203.0.113.7:4000"))
	require.Equal(t, "2001:db8::1", peerAddr("[2001:db8::1%en0]:4000"))
	require.Equal(t, "203.0.113.7", peerAddr("[::ffff:203.0.113.7]:4000"))
	require.Equal(t, "odd", peerAddr("odd"))
}
