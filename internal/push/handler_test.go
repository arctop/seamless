package push

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/notify"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// phRig is the Handler at Path behind the edge of internal/devices, on a TLS
// listener: phones pair with the service, open their sessions with it, and ask
// over the wire.
type phRig struct {
	db      *sql.DB
	rec     *events.Recorder
	svc     *devices.Service
	ts      *httptest.Server
	dir     string // the data dir
	log     pwLog
	changed atomic.Int64
	// matched, when set, runs once the edge matched a phone, before the Handler.
	matched func()
}

func phNew(t *testing.T, listed ...string) *phRig {
	t.Helper()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	r := &phRig{db: db, rec: events.NewRecorder(db), dir: dir}
	r.svc, err = devices.NewChecked(devices.Config{DB: db, Events: r.rec, LocalHost: "example-server",
		Server: devices.ServerFacts{URL: "https://example-server.example.net", TLS: true}, Phones: &devices.PhonesConfig{}})
	require.NoError(t, err)
	h := NewHandler(HandlerConfig{DB: db, Keys: NewKeys(dir), Hosts: ppHosts(t, listed...),
		Changed: func() { r.changed.Add(1) }, Events: r.rec, Logger: slog.New(slog.NewTextHandler(&r.log, nil))})
	mux := http.NewServeMux()
	mux.HandleFunc(Path, func(w http.ResponseWriter, req *http.Request) {
		if r.matched != nil {
			r.matched()
		}
		h.ServeHTTP(w, req)
	})
	r.ts = httptest.NewUnstartedServer(r.svc.Edge(mux))
	r.ts.TLS = devices.WithRelayClientAuth(&tls.Config{MinVersion: tls.VersionTLS12})
	r.ts.StartTLS()
	t.Cleanup(r.ts.Close)
	r.svc.ServeLeaf(r.ts.TLS.Certificates[0].Certificate[0])
	return r
}

// phPhone is a paired phone with a session.
type phPhone struct {
	id, token string
	push      ppPhone
}

func (r *phRig) phone(t *testing.T, name string) phPhone {
	t.Helper()
	ctx := context.Background()
	newKey := func() (*ecdsa.PrivateKey, []byte) {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		point, err := k.PublicKey.Bytes()
		require.NoError(t, err)
		return k, point
	}
	sign := func(k *ecdsa.PrivateKey, msg []byte, err error) []byte {
		require.NoError(t, err)
		sum := sha256.Sum256(msg)
		sig, err := ecdsa.SignASN1(rand.Reader, k, sum[:])
		require.NoError(t, err)
		return sig
	}
	transport, _ := newKey()
	approver, point := newKey()
	spki, err := x509.MarshalPKIXPublicKey(&transport.PublicKey)
	require.NoError(t, err)
	leaf := phonemsg.Leaf(r.ts.TLS.Certificates[0].Certificate[0])
	msg, err := phonemsg.Pairing{TransportKey: spki, ApproverKey: point, Leaf: leaf, Name: name}.Message()
	paired, err := r.svc.PairPhone(ctx, devices.PhonePairInput{Name: name, TransportKey: spki, ApproverKey: point, Leaf: leaf,
		SigTransport: sign(transport, msg, err), SigApprover: sign(approver, msg, err), App: "com.example.owner", Version: "1.2.3",
		Security: store.PhoneSecurityStrongBox, From: "203.0.113.7"})
	require.NoError(t, err)
	shown, err := store.PhoneByCode(ctx, r.db, paired.Code, time.Now())
	require.NoError(t, err)
	_, _, err = devices.ApprovePhone(ctx, r.db, r.rec, paired.Code, shown, time.Now())
	require.NoError(t, err)
	ticket, err := r.svc.BeginSession(paired.Device)
	require.NoError(t, err)
	challenge, err := b64.DecodeString(ticket.Challenge)
	require.NoError(t, err)
	msg, err = phonemsg.Session{Challenge: challenge, Device: paired.Device, Leaf: leaf, Ticket: ticket.Ticket}.Message()
	opened, err := r.svc.OpenSession(ctx, devices.SessionInput{Device: paired.Device, Ticket: ticket.Ticket, Leaf: leaf,
		Sig: sign(transport, msg, err)})
	require.NoError(t, err)
	return phPhone{id: paired.Device, token: opened.Token, push: ppNewPhone(t)}
}

// ask sends one request over the wire. body is JSON as it is.
func (r *phRig) ask(t *testing.T, token, method, body string, with ...func(*http.Request)) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, r.ts.URL+Path, strings.NewReader(body))
	require.NoError(t, err)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for _, change := range with {
		change(req)
	}
	resp, err := r.ts.Client().Do(req)
	require.NoError(t, err)
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	return resp.StatusCode, strings.TrimSpace(string(raw)), resp.Header
}

func phBody(t *testing.T, r Registration) string {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"kind": r.Kind, "endpoint": r.Endpoint, "p256dh": r.P256dh, "auth": r.Auth})
	require.NoError(t, err)
	return string(raw)
}

func (r *phRig) stored(t *testing.T, device string) (store.PhonePush, bool) {
	t.Helper()
	reg, ok, err := store.PhonePushOf(context.Background(), r.db, device)
	require.NoError(t, err)
	return reg, ok
}

// The whole way of one phone: it asks for the server's key, which is made then
// and not before, registers, sees what became of a push, registers another
// address, and forgets it. Another phone sees nothing of it.
func TestHandler_APhoneRegistersSeesAndForgets(t *testing.T) {
	r := phNew(t, ppUsual...)
	p, other := r.phone(t, "phone-one"), r.phone(t, "phone-two")
	keyFile := filepath.Join(r.dir, "push", "vapid.pem")
	require.NoFileExists(t, keyFile, "two phones paired, and none has asked")

	status, got, _ := r.ask(t, p.token, http.MethodGet, "")
	require.Equal(t, http.StatusOK, status)
	key, err := NewKeys(r.dir).Public()
	require.NoError(t, err)
	none := `{"registration":null,"last":null,"public_key":"` + key + `","kinds":["fcm","unifiedpush"]}`
	require.Equal(t, none, got)
	require.FileExists(t, keyFile)

	reg := p.push.registration(KindUnifiedPush, "https://push.example.net/up/SECRETPATH?token=SECRETQUERY")
	status, got, _ = r.ask(t, p.token, http.MethodPost, phBody(t, reg))
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, `{"kind":"unifiedpush","host":"push.example.net"}`, got)
	require.EqualValues(t, 1, r.changed.Load())
	row, ok := r.stored(t, p.id)
	require.True(t, ok)
	require.Equal(t, reg, registrationOf(row))

	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	require.NoError(t, NewStore(r.db).RecordPush(t.Context(), row.ID, Result{At: at, Outcome: RegisterAgain, Status: 403}))
	_, got, _ = r.ask(t, p.token, http.MethodGet, "")
	require.Equal(t, `{"registration":{"kind":"unifiedpush","host":"push.example.net"},`+
		`"last":{"at":"2026-12-26T10:00:00Z","outcome":"register-again","status":403},"public_key":"`+key+`","kinds":["fcm","unifiedpush"]}`, got)
	_, got, _ = r.ask(t, other.token, http.MethodGet, "")
	require.Equal(t, none, got, "another phone's is not told")

	// The same again, as an app does at every start.
	status, _, _ = r.ask(t, p.token, http.MethodPost, phBody(t, reg))
	require.Equal(t, http.StatusOK, status)
	require.EqualValues(t, 1, r.changed.Load())

	status, got, _ = r.ask(t, p.token, http.MethodPost, phBody(t, p.push.registration(KindFCM, "https://fcm.googleapis.com/fcm/send/SECRETPATH")))
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, `{"kind":"fcm","host":"fcm.googleapis.com"}`, got)
	require.EqualValues(t, 2, r.changed.Load())
	_, got, _ = r.ask(t, p.token, http.MethodGet, "")
	require.Contains(t, got, `"last":null`, "nothing was pushed there yet")

	status, _, _ = r.ask(t, other.token, http.MethodDelete, "")
	require.Equal(t, http.StatusNoContent, status, "forgetting nothing is no error")
	_, ok = r.stored(t, p.id)
	require.True(t, ok, "and forgets nobody else's")
	status, got, _ = r.ask(t, p.token, http.MethodDelete, "")
	require.Equal(t, http.StatusNoContent, status)
	require.Empty(t, got)
	require.EqualValues(t, 4, r.changed.Load())
	_, ok = r.stored(t, p.id)
	require.False(t, ok)

	log := r.log.String()
	require.Contains(t, log, "host=push.example.net")
	for _, secret := range []string{"SECRET", reg.P256dh, reg.Auth} {
		require.NotContains(t, log, secret)
	}

	// The event log names each new address once, by its host.
	evs, err := r.rec.ByKinds(t.Context(), []core.EventKind{core.EventPhonePush}, "", "", 10)
	require.NoError(t, err)
	require.Len(t, evs, 2, "not the same again, and not the forgetting")
	named := map[string]any{}
	for _, e := range evs {
		require.Equal(t, p.id, e.ItemID)
		require.Len(t, e.Payload, 2)
		named[e.Payload["kind"].(string)] = e.Payload["host"]
	}
	require.Equal(t, map[string]any{KindUnifiedPush: "push.example.net", KindFCM: "fcm.googleapis.com"}, named)
}

// The kinds an app is told: Google's only while the owner lists its host, so
// that an app tells Google nothing for a server that would not take it.
func TestHandler_TheKindsItTakes(t *testing.T) {
	for _, c := range []struct {
		listed []string
		kinds  string
	}{
		{nil, `"kinds":["unifiedpush"]`},
		{[]string{"push.example.lan"}, `"kinds":["unifiedpush"]`},
		{[]string{"FCM.googleapis.com"}, `"kinds":["fcm","unifiedpush"]`},
	} {
		r := phNew(t, c.listed...)
		status, got, _ := r.ask(t, r.phone(t, "phone-one").token, http.MethodGet, "")
		require.Equal(t, http.StatusOK, status)
		require.Contains(t, got, c.kinds)
	}
}

// A registration that breaks a rule is refused with a word the phone can go
// by, and nothing of it is kept, quoted or logged.
func TestHandler_RefusesARegistration(t *testing.T) {
	r := phNew(t, "push.example.lan:8443", "push.example.net", "10.20.0.7")
	p := r.phone(t, "phone-one")
	good := p.push.registration(KindUnifiedPush, "https://push.example.net/SECRET")
	with := func(change func(*Registration)) string {
		reg := good
		change(&reg)
		return phBody(t, reg)
	}
	members := `"auth":"` + good.Auth + `","endpoint":"https://push.example.net/SECRET","p256dh":"` + good.P256dh + `"`
	for name, c := range map[string]struct{ body, reason string }{
		"another kind":            {with(func(r *Registration) { r.Kind = "SECRETKIND" }), "kind"},
		"http":                    {with(func(r *Registration) { r.Endpoint = "http://push.example.net/SECRET" }), "endpoint"},
		"a user in it":            {with(func(r *Registration) { r.Endpoint = "https://SECRET@push.example.net/" }), "endpoint"},
		"a private address":       {with(func(r *Registration) { r.Endpoint = "https://10.0.0.7/SECRET" }), "host"},
		"a public address":        {with(func(r *Registration) { r.Endpoint = "https://93.184.216.34/SECRET" }), "host"},
		"another port":            {with(func(r *Registration) { r.Endpoint = "https://push.example.net:8443/SECRET" }), "host"},
		"google, not listed":      {with(func(r *Registration) { r.Kind, r.Endpoint = KindFCM, "https://fcm.googleapis.com/wp/SECRET" }), "host"},
		"google's kind elsewhere": {with(func(r *Registration) { r.Kind = KindFCM }), "host"},
		"no key":                  {with(func(r *Registration) { r.P256dh = strings.Repeat("A", 87) }), "key"},
		"a short auth":            {with(func(r *Registration) { r.Auth = "SECRET" }), "key"},
		"too long an endpoint":    {with(func(r *Registration) { r.Endpoint += strings.Repeat("a", maxEndpoint) }), "endpoint"},
		"too long a body":         {with(func(r *Registration) { r.Endpoint += strings.Repeat("a", maxBody) }), "input"},
		"no JSON":                 {"SECRET", "input"},
		"no object":               {`["SECRET"]`, "input"},
		"a member missing":        {`{` + members + `}`, "input"},
		"a member too many":       {`{` + members + `,"kind":"unifiedpush","SECRET":"x"}`, "input"},
		"another member":          {`{` + members + `,"SECRET":"unifiedpush"}`, "input"},
		"a member twice":          {`{` + members + `,"kind":"unifiedpush","kind":"fcm"}`, "input"},
		"a member that is none":   {`{` + members + `,"kind":null}`, "input"},
		"two objects":             {phBody(t, good) + phBody(t, good), "input"},
		"nothing":                 {"", "input"},
	} {
		status, got, _ := r.ask(t, p.token, http.MethodPost, c.body, func(req *http.Request) { req.Header.Set("Content-Type", "application/json") })
		require.Equal(t, http.StatusBadRequest, status, name)
		var refused refusalView
		require.NoError(t, json.Unmarshal([]byte(got), &refused), name)
		require.Equal(t, c.reason, refused.Reason, "%s: %s", name, got)
		require.NotContains(t, got, "SECRET", name)
	}
	status, _, _ := r.ask(t, p.token, http.MethodPost, phBody(t, good), func(req *http.Request) { req.Header.Set("Content-Type", "text/plain") })
	require.Equal(t, http.StatusBadRequest, status, "a form or a page without a preflight")
	_, ok := r.stored(t, p.id)
	require.False(t, ok)
	require.Zero(t, r.changed.Load())
	require.Empty(t, r.log.String())

	// What the owner lists is taken.
	for _, endpoint := range []string{"https://push.example.lan:8443/up", "https://10.20.0.7/up"} {
		status, got, _ := r.ask(t, p.token, http.MethodPost, with(func(r *Registration) { r.Endpoint = endpoint }))
		require.Equal(t, http.StatusOK, status, got)
	}
}

// Only a paired phone's session gets anywhere: no other request reads, writes
// or makes the key.
func TestHandler_OnlyAPhonesSession(t *testing.T) {
	r := phNew(t, ppUsual...)
	p := r.phone(t, "phone-one")
	body := phBody(t, p.push.registration(KindFCM, "https://fcm.googleapis.com/fcm/send/x"))
	refused := func(what, token string) {
		t.Helper()
		for method, body := range map[string]string{http.MethodGet: "", http.MethodPost: body, http.MethodDelete: ""} {
			status, got, _ := r.ask(t, token, method, body)
			require.Equal(t, http.StatusUnauthorized, status, "%s: %s", what, method)
			require.Contains(t, got, `"reason":"session"`, what)
		}
	}
	refused("nobody", "")
	refused("another key", "the shared key")
	refused("no session of this server's", devices.SessionTokenPrefix+strings.Repeat("a", 43))
	require.NoDirExists(t, filepath.Join(r.dir, "push"))

	status, _, header := r.ask(t, p.token, http.MethodPut, body)
	require.Equal(t, http.StatusMethodNotAllowed, status)
	require.Equal(t, "DELETE, GET, POST", header.Get("Allow"))
	status, _, _ = r.ask(t, p.token, http.MethodHead, "")
	require.Equal(t, http.StatusMethodNotAllowed, status)
	require.NoDirExists(t, filepath.Join(r.dir, "push"))

	status, _, _ = r.ask(t, p.token, http.MethodPost, body)
	require.Equal(t, http.StatusOK, status)
	_, err := r.svc.Revoke(t.Context(), p.id, store.DeviceByConsole)
	require.NoError(t, err)
	_, ok := r.stored(t, p.id)
	require.False(t, ok)
	refused("a revoked phone", p.token)
	var rows int
	require.NoError(t, r.db.QueryRow(`SELECT COUNT(*) FROM phone_push`).Scan(&rows))
	require.Zero(t, rows)

	// Called past the edge, there is no phone, whatever the request says.
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, Path, nil)
	req.Header.Set("Authorization", "Bearer "+p.token)
	NewHandler(HandlerConfig{DB: r.db, Keys: NewKeys(r.dir)}).ServeHTTP(rr, req)
	require.Equal(t, http.StatusUnauthorized, rr.Code)
	require.NoDirExists(t, filepath.Join(r.dir, "push"))
}

// A phone revoked between the edge and the write is told that, and leaves no
// row. (That no order of the two leaves one is the store's:
// TestPhonePush_RacesARevocation.)
func TestHandler_ARevocationWinsOverARegistration(t *testing.T) {
	r := phNew(t, ppUsual...)
	p := r.phone(t, "phone-one")
	r.matched = func() {
		if _, err := store.RevokeDevice(context.Background(), r.db, p.id, store.DeviceByConsole, time.Now()); err != nil {
			t.Error(err)
		}
	}
	status, got, _ := r.ask(t, p.token, http.MethodPost, phBody(t, p.push.registration(KindFCM, "https://fcm.googleapis.com/fcm/send/x")))
	require.Equal(t, http.StatusUnauthorized, status)
	require.Contains(t, got, "no longer paired")
	_, ok := r.stored(t, p.id)
	require.False(t, ok)
}

// A key file that is not this install's own is no key: the phone is told to try
// again, the log names the file, and neither says what is in it.
func TestHandler_AKeyFileThatCannotBeUsed(t *testing.T) {
	r := phNew(t, ppUsual...)
	p := r.phone(t, "phone-one")
	require.NoError(t, os.Mkdir(filepath.Join(r.dir, "push"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, "push", "vapid.pem"), []byte("SECRET"), 0o600))
	status, got, _ := r.ask(t, p.token, http.MethodGet, "")
	require.Equal(t, http.StatusInternalServerError, status)
	require.Contains(t, got, `"reason":"server"`)
	require.NotContains(t, got+r.log.String(), "SECRET")
	require.Contains(t, r.log.String(), "vapid.pem")
}

// All of it at once: two phones register over the edge and one is revoked;
// something begins to wait, and the push service gets one message, which the
// other phone can read.
func TestHandler_ARegisteredPhoneIsWoken(t *testing.T) {
	r := phNew(t, ppUsual...)
	service := ppNewRig(t, ppUsual...)
	ctx, stop := context.WithCancel(context.Background())
	watch := notify.New(ctx, notify.Config{DB: r.db, Events: r.rec, Sources: func(context.Context) ownerneeds.Sources {
		return ownerneeds.Sources{Access: true}
	}})
	w := New(Config{Watch: watch, Store: NewStore(r.db), Sender: service.Sender})
	w.Run(ctx)
	defer func() { stop(); w.Wait(); watch.Wait() }()
	p, revoked := r.phone(t, "phone-one"), r.phone(t, "phone-two")
	for _, phone := range []phPhone{p, revoked} {
		status, _, _ := r.ask(t, phone.token, http.MethodPost, phBody(t, phone.push.registration(KindFCM, "https://fcm.googleapis.com/wp/x")))
		require.Equal(t, http.StatusOK, status)
	}
	w.Changed()
	started := func(id string) func() bool {
		return func() bool { row, _ := r.stored(t, id); return row.Cursor != "" }
	}
	require.Eventually(t, started(p.id), time.Minute, 10*time.Millisecond)
	require.Eventually(t, started(revoked.id), time.Minute, 10*time.Millisecond)
	_, err := r.svc.Revoke(t.Context(), revoked.id, store.DeviceByConsole)
	require.NoError(t, err)

	_, err = store.EnsureProject(t.Context(), r.db, pwLocked, pwLocked)
	require.NoError(t, err)
	a, err := store.CreateAccessApproval(t.Context(), r.db, store.AccessRequest{Project: pwLocked, Kind: store.AccessKinds[0],
		Lease: time.Hour, TTL: 15 * time.Minute, ProcessKey: "501:1:1", PeerUID: 501, PeerPID: 41}, time.Now().UTC())
	require.NoError(t, err)
	_, err = r.rec.Record(t.Context(), core.Event{Kind: core.EventAccessRequested, ProjectSlug: pwLocked, ItemID: a.ID})
	require.NoError(t, err)
	select {
	case <-service.svc.seen:
	case <-time.After(time.Minute):
		t.Fatal("no push came")
	}
	require.Eventually(t, func() bool { row, _ := r.stored(t, p.id); return row.Last.Outcome == string(Sent) }, time.Minute, 10*time.Millisecond)
	require.Len(t, service.svc.requests(), 1)
	require.Contains(t, string(p.push.open(t, service.svc.requests()[0].body)), `"kind":"access"`)
	_, ok := r.stored(t, revoked.id)
	require.False(t, ok)
}
