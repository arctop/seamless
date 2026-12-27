package ownerapi

// The door: a phone's session is the only credential, on every address but
// hello. Each test here is one credential on one address, through the real
// edge where the credential can reach it, and on the handler alone where it
// arrives another way (the Unix socket's listener serves the same routes
// without the edge).

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/devices"
)

// apiServed is every address this package serves behind a session.
func apiServed() []Endpoint {
	var out []Endpoint
	for _, e := range Reference() {
		if !e.Elsewhere && !e.Open {
			out = append(out, e)
		}
	}
	return out
}

// certClient is a client that presents a client certificate, as a relay's
// connection does.
func (r *apiRig) certClient() *http.Client {
	r.t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(r.t, err)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "relay-one"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(r.t, err)
	tr := r.srv.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.Certificates = []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}
	r.t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr}
}

// apiSecrets is what no refusal may hold: the fixture's projects, its ids,
// and words of its content.
var apiSecrets = []string{apiOps, apiFinance, apiGate, apiSecret, apiHeld, apiAccess, "books", "cutover", "sealed"}

// apiStranger is a credential that is no phone's session.
type apiStranger struct {
	name string
	// cert says the connection presents a client certificate.
	cert bool
	// edge says the edge itself answers (internal/devices): a token of a
	// session's form that is not open, a client certificate.
	edge bool
	// edit puts the credential on the request; p is a phone with an open
	// session, for the credentials that misuse one.
	edit   func(p *apiPhone, req *http.Request)
	status int
	reason string
}

var apiStrangers = []apiStranger{
	{name: "no credential", status: 401, reason: "session"},
	{name: "the daemon's key", status: 401, reason: "session",
		edit: func(_ *apiPhone, req *http.Request) {
			req.Header.Set("Authorization", "Bearer seamless_example_static_key")
		}},
	{name: "the console's cookie", status: 401, reason: "session",
		edit: func(_ *apiPhone, req *http.Request) {
			req.AddCookie(&http.Cookie{Name: "seamless_console", Value: "seamless_example_static_key"})
		}},
	{name: "a key device's key", status: 401, reason: "session",
		edit: func(_ *apiPhone, req *http.Request) {
			req.Header.Set("Authorization", "Bearer seamless_dk_example_device_key")
		}},
	{name: "a session that is not open", edge: true, status: 401, reason: "session",
		edit: func(_ *apiPhone, req *http.Request) {
			req.Header.Set("Authorization", "Bearer "+devices.SessionTokenPrefix+strings.Repeat("A", 43))
		}},
	{name: "a session in a cookie", status: 401, reason: "session",
		edit: func(p *apiPhone, req *http.Request) {
			req.AddCookie(&http.Cookie{Name: "seamless_console", Value: p.token})
		}},
	{name: "a session as basic auth", status: 401, reason: "session",
		edit: func(p *apiPhone, req *http.Request) { req.SetBasicAuth("phone", p.token) }},
	{name: "a relay's certificate", cert: true, edge: true, status: 403, reason: "certificate"},
	{name: "a relay's certificate and a session", cert: true, edge: true, status: 403, reason: "certificate",
		edit: func(p *apiPhone, req *http.Request) { as(p)(req) }},
}

// TestDoor_EveryOtherCredentialIsRefusedOnEveryAddress is one test per
// credential and address: the refusal's status and word, nothing read from
// the backend, and nothing of the fixture in the answer.
func TestDoor_EveryOtherCredentialIsRefusedOnEveryAddress(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	r.unlock(p, apiFinance) // the most a stranger could be shown
	r.wake()
	cert := r.certClient()
	require.Len(t, apiServed(), 17)
	for _, who := range apiStrangers {
		for _, e := range apiServed() {
			t.Run(who.name+"/"+e.Method+" "+e.Path, func(t *testing.T) {
				before, pushed := r.fake.count(), r.push.count()
				var body io.Reader
				if e.ExampleBody != "" {
					body = strings.NewReader(e.ExampleBody)
				}
				// A bound of its own: a stream opened for a stranger would
				// otherwise hold this test until the run's deadline.
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				req, err := http.NewRequestWithContext(ctx, e.Method, r.srv.URL+Prefix+"/"+apiPath(e), body)
				require.NoError(t, err)
				if body != nil {
					req.Header.Set("Content-Type", "application/json")
				}
				if who.edit != nil {
					who.edit(p, req)
				}
				client := r.srv.Client()
				if who.cert {
					client = cert
				}
				resp, err := client.Do(req)
				require.NoError(t, err)
				defer func() { _ = resp.Body.Close() }()
				raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
				require.NoError(t, err)
				require.Equal(t, who.status, resp.StatusCode, string(raw))
				require.Equal(t, who.reason, problem(t, raw).Reason)
				require.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
				require.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
				for _, secret := range apiSecrets {
					require.NotContains(t, string(raw), secret)
				}
				require.Equal(t, before, r.fake.count(), "a refused request reads nothing")
				require.Equal(t, pushed, r.push.count(), "and reaches no other package's handler")
				require.Zero(t, r.h.Streams())
			})
		}
	}
}

// count is how many calls the fake has taken.
func (f *apiFake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// apiPolicy is a peer_auth policy with an owner and a restricted account.
func apiPolicy(t *testing.T) *access.Policy {
	t.Helper()
	accounts := map[string]access.Account{"owner": {UID: 501, Name: "owner"}, "_example_agent": {UID: 502, Name: "_example_agent"}}
	p, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: config.BareRestricted("_example_agent")},
		func(n string) (access.Account, error) {
			if a, ok := accounts[n]; ok {
				return a, nil
			}
			return access.Account{}, fmt.Errorf("no %s", n)
		})
	require.NoError(t, err)
	return p
}

// TestDoor_TheHandlerAloneRefusesWhatTheEdgeNeverSaw is the handler without
// the edge, as the Unix socket's listener reaches it: no TLS is refused
// whoever asks, and over TLS a request without the edge's mark is no phone's.
func TestDoor_TheHandlerAloneRefusesWhatTheEdgeNeverSaw(t *testing.T) {
	fake, push := newAPIFake(t), &apiPush{}
	h, err := New(Config{Backend: fake, Wakes: &apiWakes{}, Push: push, Now: func() time.Time { return apiNow }})
	require.NoError(t, err)
	policy := apiPolicy(t)
	owner, ok := policy.PeerView(501)
	require.True(t, ok)
	agent, ok := policy.PeerView(502)
	require.True(t, ok)
	phone := devices.Phone{DeviceID: apiDevice, Name: "phone-one", ExpiresAt: apiNow.Add(time.Minute)}
	marked := func(context.Context) (devices.Phone, bool) { return phone, true }
	for _, who := range []struct {
		name string
		tls  bool
		// forged says the request carries a phone's mark too: more than the
		// edge can produce, refused all the same.
		forged bool
		ctx    func(context.Context) context.Context
		status int
		reason string
	}{
		{name: "the owner on the socket", ctx: func(c context.Context) context.Context { return access.WithView(c, owner) }, status: 403, reason: "tls"},
		{name: "a restricted account on the socket", ctx: func(c context.Context) context.Context { return access.WithView(c, agent) }, status: 403, reason: "tls"},
		{name: "plain http", status: 403, reason: "tls"},
		{name: "a phone's mark over plain http", forged: true, status: 403, reason: "tls"},
		{name: "tls and nothing else", tls: true, status: 401, reason: "session"},
		{name: "the owner's view over tls", tls: true, ctx: func(c context.Context) context.Context { return access.WithView(c, policy.OwnerView()) }, status: 401, reason: "session"},
		{name: "a phone's mark and a socket caller", tls: true, forged: true, ctx: func(c context.Context) context.Context { return access.WithView(c, owner) }, status: 401, reason: "session"},
		{name: "a phone's mark and a restricted account", tls: true, forged: true, ctx: func(c context.Context) context.Context { return access.WithView(c, agent) }, status: 401, reason: "session"},
		{name: "a phone's mark and a paired computer", tls: true, forged: true, ctx: func(c context.Context) context.Context {
			return devices.WithCredential(c, devices.Credential{DeviceID: apiDevice, Kind: devices.KindRelay, Name: "relay-one"})
		}, status: 401, reason: "session"},
	} {
		for _, e := range apiServed() {
			t.Run(who.name+"/"+e.Method+" "+e.Path, func(t *testing.T) {
				h.phoneOf = devices.PhoneOf
				if who.forged {
					h.phoneOf = marked
				}
				var body io.Reader
				if e.ExampleBody != "" {
					body = strings.NewReader(e.ExampleBody)
				}
				req := httptest.NewRequest(e.Method, Prefix+"/"+apiPath(e), body)
				if body != nil {
					req.Header.Set("Content-Type", "application/json")
				}
				if who.tls {
					req.TLS = &tls.ConnectionState{}
				}
				// A bound of its own, as above: a stream served by mistake
				// ends with it.
				ctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
				defer cancel()
				if who.ctx != nil {
					ctx = who.ctx(ctx)
				}
				req = req.WithContext(ctx)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				require.Equal(t, who.status, rec.Code, rec.Body.String())
				require.Equal(t, who.reason, problem(t, rec.Body.Bytes()).Reason)
				require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
				require.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
				for _, secret := range apiSecrets {
					require.NotContains(t, rec.Body.String(), secret)
				}
				require.Zero(t, fake.count(), "a refused request reads nothing")
				require.Zero(t, push.count())
			})
		}
	}
}

// TestDoor_ControlAPhoneIsAnswered is the negative control of the two tests
// above: the same requests, from the phone, are answered. Without it a
// handler that refused everyone would pass them.
func TestDoor_ControlAPhoneIsAnswered(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	for _, e := range apiServed() {
		if e.Path == "stream" {
			continue
		}
		t.Run(e.Method+" "+e.Path, func(t *testing.T) {
			r.fake.reset(t)
			if e.Name() == "unlock-project-end" {
				r.unlock(p, apiFinance)
			}
			status, raw := r.do(p, e.Method, apiPath(e), e.ExampleBody)
			if e.Push {
				require.Contains(t, []int{200, 204}, status, string(raw))
				require.Positive(t, r.push.count())
				return
			}
			require.Equal(t, 200, status, string(raw))
			require.Positive(t, r.fake.count())
			require.Zero(t, r.fake.nakedReads(), "every read went through the phone's reach")
		})
	}
	s := r.stream(p, "", nil)
	require.Equal(t, 200, s.status)
	s.want(eventOpen)
}

// nakedReads is how many reads came without WithPhone's context.
func (f *apiFake) nakedReads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.naked
}

// TestDoor_HelloSaysTheVersionsToAnyone: the one open address, and what it
// says is the versions alone, whoever asks.
func TestDoor_HelloSaysTheVersionsToAnyone(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	want := `{"versions":[1],"ending":[]}` + "\n"
	for _, who := range apiStrangers {
		if who.edge {
			// The edge answers before any route: a client certificate, and a
			// token of a session's form that is not open, are refused on
			// hello too. A phone sends hello no credential.
			continue
		}
		t.Run(who.name, func(t *testing.T) {
			status, hdr, raw := r.send(http.MethodGet, "hello", "", func(req *http.Request) {
				if who.edit != nil {
					who.edit(p, req)
				}
			})
			require.Equal(t, 200, status)
			require.Equal(t, want, string(raw))
			require.Equal(t, "no-store", hdr.Get("Cache-Control"))
			require.Equal(t, "nosniff", hdr.Get("X-Content-Type-Options"))
			require.Empty(t, hdr.Get("Server"))
		})
	}
	status, raw := r.do(p, http.MethodGet, "hello", "")
	require.Equal(t, 200, status)
	require.Equal(t, want, string(raw))
	require.Zero(t, r.fake.count(), "hello reads nothing")
	r.refused(p, http.MethodGet, "hello?build=1", "", wordInput)
	r.refused(p, http.MethodPost, "hello", "", wordMethod)
}

// TestDoor_ASessionEndsWithItsPhone: a session of a phone that was revoked,
// and one of a server that restarted, are refused on every address.
func TestDoor_ASessionEndsWithItsPhone(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	other := r.pair("phone-two")
	_, err := r.svc.Revoke(context.Background(), p.id, "terminal")
	require.NoError(t, err)
	before := r.fake.count()
	for _, e := range apiServed() {
		t.Run(e.Method+" "+e.Path, func(t *testing.T) {
			status, _, raw := r.send(e.Method, apiPath(e), e.ExampleBody, as(p))
			require.Equal(t, 401, status, string(raw))
			require.Equal(t, "session", problem(t, raw).Reason)
		})
	}
	require.Equal(t, before, r.fake.count())
	var list Needs
	r.get(other, "needs", &list)
	require.NotEmpty(t, list.Items, "the other phone's session is its own")
}

// TestDoor_PathsAndMethods: an address is its exact path and its one method.
func TestDoor_PathsAndMethods(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	for _, path := range []string{"nope", "needs/x", "item/gates:" + apiGate, "unlock", "unlock/" + apiFinance + "/begin/x",
		"%6eeeds", "unlock/a%2Fb/begin/x", "hello/x", "unlock/%FF/begin"} {
		status, raw := r.do(p, http.MethodGet, path, "")
		require.Equal(t, 404, status, "%q: %s", path, raw)
		require.Equal(t, "path", problem(t, raw).Reason, path)
	}
	// A path that is not clean never reaches a route: the edge answers it.
	for _, path := range []string{"", "needs/", "unlock//begin", "decide/begin/", "needs%2F", "unlock/../begin", "unlock/%2E%2E/begin"} {
		status, _, raw := r.send(http.MethodGet, path, "", as(p))
		require.Equal(t, 404, status, "%q: %s", path, raw)
		require.Equal(t, "path", problem(t, raw).Reason, path)
	}
	for _, e := range apiServed() {
		wrong := http.MethodPost
		if e.Method == http.MethodPost {
			wrong = http.MethodGet
		}
		if e.Path == "unlock/{project}" || e.Push {
			// GET unlock/x is no address at all, and the push address takes
			// three methods (TestDoor_ThePushAddress).
			continue
		}
		status, hdr, raw := r.send(wrong, apiPath(e), "", as(p))
		require.Equal(t, 405, status, "%s %s: %s", wrong, e.Path, raw)
		require.Equal(t, "method", problem(t, raw).Reason)
		require.Equal(t, e.Method, hdr.Get("Allow"))
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodHead, http.MethodOptions} {
		status, hdr, _ := r.send(method, "needs", "", as(p))
		require.Equal(t, 405, status, method)
		require.Empty(t, hdr.Get("Access-Control-Allow-Origin"), "no cross-origin answer")
	}
	// A project a path names is a name a project can have, and nothing else.
	for _, name := range []string{"a%2Fb", "%00", "%2Ehidden", "a%5Cb", "a%0Ab", strings.Repeat("a", 200)} {
		r.refused(p, http.MethodPost, "unlock/"+name+"/begin", "", wordInput)
	}
	require.Zero(t, r.fake.count())
}

// TestDoor_ThePushAddress: the push package's handler is served behind this
// door like every other address (the session, the headers, the deadline, the
// phone's bound), sees the phone the edge marked, and is no address at all
// on a server without push.
func TestDoor_ThePushAddress(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	status, raw := r.do(p, http.MethodGet, "push", "")
	require.Equal(t, 200, status)
	require.JSONEq(t, `{"registration":null,"last":null,"public_key":"BExample","kinds":["fcm","unifiedpush"]}`, string(raw))
	status, raw = r.do(p, http.MethodPost, "push", `{"auth":"AA","endpoint":"https://push.example.org/wake/abc","kind":"unifiedpush","p256dh":"BA"}`)
	require.Equal(t, 200, status, string(raw))
	status, raw = r.do(p, http.MethodDelete, "push", "")
	require.Equal(t, 204, status)
	require.Empty(t, raw)
	require.Equal(t, []string{p.id, p.id, p.id}, r.push.phones, "the handler reads the phone the edge marked")
	require.True(t, r.push.deadline, "the request's deadline is the door's")
	require.Zero(t, r.fake.count(), "the console is not asked")
	r.refused(p, http.MethodPut, "push", "", wordMethod)
	_, hdr, _ := r.send(http.MethodPatch, "push", "", as(p))
	require.Equal(t, "GET, POST, DELETE", hdr.Get("Allow"))
	r.refused(p, http.MethodGet, "push?endpoint=1", "", wordInput)
	r.refused(p, http.MethodGet, "push/x", "", wordPath)
	require.Equal(t, 3, r.push.count())

	// A server without push: no method of the address is one, for a phone or
	// for anyone, and it is not told from a path nobody serves.
	r.h.cfg.Push = nil
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete, http.MethodPut} {
		r.refused(p, method, "push", "", wordPath)
		status, _, raw := r.send(method, "push", "", nil)
		require.Equal(t, 404, status)
		require.Equal(t, "path", problem(t, raw).Reason)
	}
	require.Equal(t, 3, r.push.count())
}
