package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/harvest"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The phones feature in the daemon (plan:phone-app, step A4): a phone's
// token against every real route, the terminal step, and what the list, the
// revocation and doctor say of a phone.

// pairPhKeys is a phone: its name and its two keys.
type pairPhKeys struct {
	name      string
	transport *ecdsa.PrivateKey
	approver  *ecdsa.PrivateKey
}

func pairPhNewKeys(t *testing.T, name string) *pairPhKeys {
	t.Helper()
	transport, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	approver, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	return &pairPhKeys{name: name, transport: transport, approver: approver}
}

// pairPhSigned signs msg as a phone's hardware key does.
func pairPhSigned(t *testing.T, key *ecdsa.PrivateKey, msg []byte) string {
	t.Helper()
	digest := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	require.NoError(t, err)
	return phonemsg.Bytes(sig)
}

// pairPhInput is the phone's pairing as the service takes it, for the
// certificate leaf, from addr.
func (p *pairPhKeys) pairPhInput(t *testing.T, leaf, addr string) devices.PhonePairInput {
	t.Helper()
	spki, err := x509.MarshalPKIXPublicKey(&p.transport.PublicKey)
	require.NoError(t, err)
	point, err := p.approver.PublicKey.Bytes()
	require.NoError(t, err)
	msg, err := phonemsg.Pairing{TransportKey: spki, ApproverKey: point, Leaf: leaf, Name: p.name}.Message()
	require.NoError(t, err)
	digest := sha256.Sum256(msg)
	sigT, err := ecdsa.SignASN1(rand.Reader, p.transport, digest[:])
	require.NoError(t, err)
	sigA, err := ecdsa.SignASN1(rand.Reader, p.approver, digest[:])
	require.NoError(t, err)
	return devices.PhonePairInput{Name: p.name, TransportKey: spki, ApproverKey: point, Leaf: leaf, SigTransport: sigT, SigApprover: sigA,
		App: "com.example.owner", Version: "1.2.3", Security: store.PhoneSecurityTEE, From: addr}
}

// pairPhJSON sends one JSON request to the daemon and returns the status and
// the answer.
func (d *deviceDaemon) pairPhJSON(t *testing.T, method, path string, body any, token string) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, d.srv.URL+path, reader)
	require.NoError(t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := d.deviceHTTP(nil).Do(req)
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

// pairPhLeaf is the certificate the daemon serves, as a phone names it.
func (d *deviceDaemon) pairPhLeaf() string { return phonemsg.Leaf(d.srv.Certificate().Raw) }

// pairPhSession pairs a phone with the daemon over its listener, approves it
// as the terminal step does, opens a session, and returns the phone and its
// token: the whole way a real phone goes.
func (d *deviceDaemon) pairPhSession(t *testing.T, name string) (store.Phone, string) {
	t.Helper()
	ctx := context.Background()
	p := pairPhNewKeys(t, name)
	in := p.pairPhInput(t, d.pairPhLeaf(), "")
	status, out := d.pairPhJSON(t, http.MethodPost, devices.PhonePairPath, map[string]any{"v": 1, "name": in.Name,
		"transport_key": phonemsg.Bytes(in.TransportKey), "approver_key": phonemsg.Bytes(in.ApproverKey), "leaf": in.Leaf,
		"sig_transport": phonemsg.Bytes(in.SigTransport), "sig_approver": phonemsg.Bytes(in.SigApprover), "app": in.App,
		"version": in.Version, "security": in.Security}, "")
	require.Equal(t, http.StatusOK, status, "%v", out)
	code := out["code"].(string)
	shown, err := store.PhoneByCode(ctx, d.db, code, time.Now())
	require.NoError(t, err)
	phone, _, err := devices.ApprovePhone(ctx, d.db, events.NewRecorder(d.db), code, shown, time.Now())
	require.NoError(t, err)

	status, out = d.pairPhJSON(t, http.MethodPost, devices.PhoneSessionBeginPath, map[string]any{"device": phone.ID}, "")
	require.Equal(t, http.StatusOK, status, "%v", out)
	ticket := out["ticket"].(string)
	challenge, err := base64.RawURLEncoding.DecodeString(out["challenge"].(string))
	require.NoError(t, err)
	msg, err := phonemsg.Session{Challenge: challenge, Device: phone.ID, Leaf: d.pairPhLeaf(), Ticket: ticket}.Message()
	require.NoError(t, err)
	status, out = d.pairPhJSON(t, http.MethodPost, devices.PhoneSessionPath, map[string]any{"device": phone.ID, "ticket": ticket,
		"leaf": d.pairPhLeaf(), "sig": pairPhSigned(t, p.transport, msg)}, "")
	require.Equal(t, http.StatusOK, status, "%v", out)
	return phone, out["token"].(string)
}

// pairPhDaemon is the daemon's real routes behind the edge with the phones
// feature on, and a paired phone's live token.
func pairPhDaemon(t *testing.T) (*deviceDaemon, store.Phone, string) {
	t.Helper()
	d := deviceNewDaemonWith(t, false, &devices.PhonesConfig{})
	require.True(t, d.pairing.PhonesOn())
	phone, token := d.pairPhSession(t, "phone-one")
	return d, phone, token
}

// pairPhLive asserts the token is a live session right now, so a refusal
// beside it is the place's and not a dead token's.
func (d *deviceDaemon) pairPhLive(t *testing.T, phone store.Phone, token string) {
	t.Helper()
	status, out := d.pairPhJSON(t, http.MethodGet, devices.PhoneDevicePath, nil, token)
	require.Equal(t, http.StatusOK, status, "%v", out)
	require.Equal(t, phone.ID, out["device"])
}

// pairPhPlace returns the bearer places of devicePlaces whose name starts
// with prefix.
func pairPhPlaces(t *testing.T, prefix string) []devicePlace {
	t.Helper()
	var out []devicePlace
	for _, p := range devicePlaces() {
		if strings.HasPrefix(p.name, prefix) {
			out = append(out, p)
		}
	}
	require.NotEmpty(t, out, prefix)
	return out
}

// A phone's token fails on MCP: the route answers the shared key, and a
// phone's live session as it answers a key never paired.
func TestPhoneToken_FailsOnMCP(t *testing.T) {
	d, phone, token := pairPhDaemon(t)
	client := d.deviceHTTP(nil)
	for _, p := range pairPhPlaces(t, "mcp") {
		require.Equal(t, http.StatusOK, d.deviceDo(t, client, p, "Bearer "+deviceSharedKey), p.name)
		require.Equal(t, http.StatusUnauthorized, d.deviceDo(t, client, p, "Bearer "+token), "%s: a phone's token is no key", p.name)
	}
	d.pairPhLive(t, phone, token)
}

// A phone's token fails on every hook route, the socket-only ones included.
func TestPhoneToken_FailsOnTheHooks(t *testing.T) {
	d, phone, token := pairPhDaemon(t)
	client := d.deviceHTTP(nil)
	places := append(pairPhPlaces(t, "hooks"),
		devicePlace{"hooks transcript", http.MethodPost, harvest.TranscriptEndpoint + "?client=claude-code&session_id=device-test-session",
			"", http.Header{"Content-Type": {"application/gzip"}}},
		devicePlace{"hooks usage", http.MethodPost, harvest.UsageEndpoint + "?client=claude-code",
			`{"session_id":"device-test-session"}`, http.Header{"Content-Type": {"application/json"}}})
	for _, p := range places {
		require.NotEqual(t, http.StatusUnauthorized, d.deviceDo(t, client, p, "Bearer "+deviceSharedKey), "%s: the shared key passes the check", p.name)
		require.Equal(t, http.StatusUnauthorized, d.deviceDo(t, client, p, "Bearer "+token), "%s: a phone's token is no key", p.name)
	}
	d.pairPhLive(t, phone, token)
}

// A phone's token fails on A2A.
func TestPhoneToken_FailsOnA2A(t *testing.T) {
	d, phone, token := pairPhDaemon(t)
	client := d.deviceHTTP(nil)
	for _, p := range pairPhPlaces(t, "a2a") {
		require.Equal(t, http.StatusOK, d.deviceDo(t, client, p, "Bearer "+deviceSharedKey), p.name)
		require.Equal(t, http.StatusUnauthorized, d.deviceDo(t, client, p, "Bearer "+token), "%s: a phone's token is no key", p.name)
	}
	d.pairPhLive(t, phone, token)
}

// pairPhNoFollow is a client that trusts the daemon and follows no redirect.
func (d *deviceDaemon) pairPhNoFollow() *http.Client {
	c := d.deviceHTTP(nil)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c
}

// A phone's token opens no console page: as a bearer key, as the console's
// cookie, and as the key the login form takes.
func TestPhoneToken_FailsOnConsolePages(t *testing.T) {
	d, phone, token := pairPhDaemon(t)
	client := d.pairPhNoFollow()
	for _, path := range []string{"/console/", "/console/devices", "/console/settings", "/console/tasks"} {
		asJSON := devicePlace{"console " + path, http.MethodGet, path + "?format=json", "", http.Header{"Accept": {"application/json"}}}
		require.Equal(t, http.StatusOK, d.deviceDo(t, client, asJSON, "Bearer "+deviceSharedKey), asJSON.name)
		require.Equal(t, http.StatusUnauthorized, d.deviceDo(t, client, asJSON, "Bearer "+token), "%s: a phone's token is no key", asJSON.name)
		page := devicePlace{"console page " + path, http.MethodGet, path, "", http.Header{"Accept": {"text/html"}}}
		require.Equal(t, http.StatusSeeOther, d.deviceDo(t, client, page, "Bearer "+token), "%s: sent to the login page, as anyone", page.name)
		// The token as the cookie's value, and as the value the cookie holds
		// for a key spelled as the token is.
		for _, value := range []string{token, pairPhConsoleCookie(token)} {
			cookie := page.withHeaders(http.Header{"Cookie": {"seamless_console=" + value}})
			require.Equal(t, http.StatusSeeOther, d.deviceDo(t, client, cookie, ""), "%s: no cookie made of a token signs a browser in", page.name)
		}
	}
	d.pairPhLive(t, phone, token)
}

// pairPhConsoleCookie is the console cookie's value for key (console.go's
// consoleToken).
func pairPhConsoleCookie(key string) string {
	sum := sha256.Sum256([]byte("seamless-console\x00" + key))
	return hex.EncodeToString(sum[:])
}

// A phone's token makes no console POST: no code is minted, no device is
// revoked, and the login form signs no browser in for it.
func TestPhoneToken_FailsOnConsolePosts(t *testing.T) {
	d, phone, token := pairPhDaemon(t)
	client := d.pairPhNoFollow()
	form := http.Header{"Content-Type": {"application/x-www-form-urlencoded"}, "Accept": {"application/json"}}
	for _, p := range []devicePlace{
		{"mint a pairing code", http.MethodPost, "/console/devices/code", "", form},
		{"revoke the phone itself", http.MethodPost, "/console/devices/" + phone.ID + "/revoke", "", form},
		{"sign out", http.MethodPost, "/console/logout", "", form},
	} {
		require.Equal(t, http.StatusUnauthorized, d.deviceDo(t, client, p, "Bearer "+token), "%s: a phone's token is no key", p.name)
	}
	// The same POST with the shared key is the owner's: the place is live.
	require.Equal(t, http.StatusOK, d.deviceDo(t, client, devicePlace{"mint", http.MethodPost, "/console/devices/code", "", form},
		"Bearer "+deviceSharedKey))
	var codes int
	require.NoError(t, d.db.QueryRow(`SELECT COUNT(*) FROM device_pairing_codes`).Scan(&codes))
	require.Equal(t, 1, codes, "the token minted none")

	// The login form: the token is not the key.
	req, err := http.NewRequest(http.MethodPost, d.srv.URL+"/console/login", strings.NewReader(url.Values{"key": {token}}.Encode()))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", d.srv.URL)
	resp, err := client.Do(req)
	require.NoError(t, err)
	_, _ = io.Copy(io.Discard, resp.Body)
	require.NoError(t, resp.Body.Close())
	require.Empty(t, resp.Cookies(), "no cookie for a phone's token")
	require.NotEqual(t, http.StatusSeeOther, resp.StatusCode, "and no way into the console")

	still, err := store.PhoneByID(context.Background(), d.db, phone.ID)
	require.NoError(t, err)
	require.Equal(t, store.DeviceActive, still.Status)
	d.pairPhLive(t, phone, token)
}

// A phone's token opens no event stream.
func TestPhoneToken_FailsOnTheEventStream(t *testing.T) {
	d, phone, token := pairPhDaemon(t)
	client := d.pairPhNoFollow()
	stream := func(auth string) (int, string) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.srv.URL+"/console/events", nil)
		require.NoError(t, err)
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Authorization", "Bearer "+auth)
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode, resp.Header.Get("Content-Type")
	}
	status, kind := stream(deviceSharedKey)
	require.Equal(t, http.StatusOK, status, "the shared key opens the stream")
	require.Contains(t, kind, "text/event-stream")
	status, kind = stream(token)
	require.NotEqual(t, http.StatusOK, status, "a phone's token opens no stream")
	require.NotContains(t, kind, "text/event-stream")
	// The one-shot counts feed is the same route.
	counts := devicePlace{"counts", http.MethodGet, "/console/events?feed=counts", "", http.Header{"Accept": {"application/json"}}}
	require.Equal(t, http.StatusUnauthorized, d.deviceDo(t, client, counts, "Bearer "+token))
	d.pairPhLive(t, phone, token)
}

// Under the owner API the daemon's own routes have nothing: a phone's
// session reaches the routes behind the edge, which today hold none there,
// and the token never turns into the owner's key on the way.
func TestPhoneToken_OwnerAPIBehindTheEdgeIsEmptyToday(t *testing.T) {
	d, phone, token := pairPhDaemon(t)
	status, _ := d.pairPhJSON(t, http.MethodGet, devices.OwnerAPIPrefix+"/hello", nil, token)
	require.Equal(t, http.StatusNotFound, status, "no route is mounted there yet")
	status, _ = d.pairPhJSON(t, http.MethodGet, devices.OwnerAPIPrefix+"/hello", nil, deviceSharedKey)
	require.Equal(t, http.StatusNotFound, status)
	d.pairPhLive(t, phone, token)

	// With the feature off, on the same routes, the prefix is nothing at all.
	off := deviceNewDaemon(t, false)
	require.False(t, off.pairing.PhonesOn())
	for _, path := range []string{devices.PhonePairPath, devices.PhoneSessionBeginPath, devices.PhoneSessionPath, devices.PhoneDevicePath,
		devices.PhoneRevokePath} {
		status, _ := off.pairPhJSON(t, http.MethodPost, path, map[string]any{"v": 1}, "")
		require.Equal(t, http.StatusNotFound, status, path)
	}
	phones, err := store.ListPhones(context.Background(), off.db)
	require.NoError(t, err)
	require.Empty(t, phones)
}

// pairPhConfig is a server's config with TLS from a fresh certificate in dir
// and the phones feature on, and that certificate's leaf.
func pairPhConfig(t *testing.T, dir string) (config.Config, string) {
	t.Helper()
	cert, _ := deviceServerCert(t)
	certPath := filepath.Join(dir, "cert.pem")
	require.NoError(t, os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0o600))
	cfg := config.Defaults()
	cfg.Addr = "0.0.0.0:8081"
	cfg.AdvertisedURL = "https://example-server.example.ts.net:8081"
	cfg.TLS.CertFile, cfg.TLS.KeyFile = certPath, filepath.Join(dir, "key.pem")
	cfg.Features.Phones = true
	return cfg, phonemsg.Leaf(cert.Certificate[0])
}

// pairPhTerminalRig is the terminal step's fixture: a database, a config with
// the feature on, and a service a phone pairs through.
type pairPhTerminalRig struct {
	db   *sql.DB
	cfg  config.Config
	leaf string
	svc  *devices.Service
	now  time.Time
}

func pairPhNewTerminalRig(t *testing.T) *pairPhTerminalRig {
	t.Helper()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	r := &pairPhTerminalRig{db: db, now: time.Now().UTC().Truncate(time.Second)}
	r.cfg, r.leaf = pairPhConfig(t, dir)
	r.svc, err = newPairing(r.cfg, db, events.NewRecorder(db), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	require.True(t, r.svc.PhonesOn())
	r.svc.ServeLeafFingerprint(r.leaf)
	return r
}

// begin posts a pairing for a phone of name from addr, and returns its
// waiting row and its code.
func (r *pairPhTerminalRig) begin(t *testing.T, name, addr string) (store.Phone, string) {
	t.Helper()
	answer, err := r.svc.PairPhone(context.Background(), pairPhNewKeys(t, name).pairPhInput(t, r.leaf, addr))
	require.NoError(t, err)
	p, err := store.PhoneByID(context.Background(), r.db, answer.Device)
	require.NoError(t, err)
	return p, answer.Code
}

// run is `seamlessd devices phone` with typed at the terminal (interactive)
// or with no terminal at all.
func (r *pairPhTerminalRig) run(code, typed string, interactive bool) (string, error) {
	var out bytes.Buffer
	err := pairPhone(context.Background(), r.db, r.cfg, unlockTerminal{in: strings.NewReader(typed), out: &out, interactive: interactive},
		code, func() time.Time { return r.now })
	return out.String(), err
}

// The terminal step shows the phone a code names and asks; on a yes, and on
// nothing else, the phone is paired and its approver key enrolled.
func TestDevicesPhone_ShowsThePhoneAsksAndPairs(t *testing.T) {
	r := pairPhNewTerminalRig(t)
	ctx := context.Background()
	p, code := r.begin(t, "phone-one", "203.0.113.7")

	// Without a code: what a phone scans, and nothing asked without a terminal.
	said, err := r.run("", "", false)
	require.NoError(t, err)
	require.Contains(t, said, "seamless-pair:1?url=https%3A%2F%2Fexample-server.example.ts.net%3A8081&leaf="+r.leaf)
	require.Contains(t, said, "type or paste this to find this server (the console's Devices page shows it as a code to scan)")
	require.Contains(t, said, "It is not a secret")
	require.Contains(t, said, "seamlessd devices phone --code <code>")
	require.NotContains(t, said, "[y/N]")

	// Any answer but yes changes nothing.
	for _, typed := range []string{"n\n", "\n", "maybe\n", "yes please\n", "Y E S\n"} {
		said, err = r.run(code, typed, true)
		require.NoError(t, err, typed)
		require.Contains(t, said, "Not paired. Nothing changed, and the phone waits on until ", typed)
	}
	said, err = r.run(code, "", true)
	require.Error(t, err, "no answer at all")
	require.NotContains(t, said, "Paired phone")
	still, err := store.PhoneByID(ctx, r.db, p.ID)
	require.NoError(t, err)
	require.Equal(t, store.DevicePending, still.Status)

	// What the owner compares is on screen before the question.
	said, err = r.run(strings.ToLower(strings.ReplaceAll(code, "-", "")), "y\n", true)
	require.NoError(t, err)
	question := strings.Index(said, "[y/N]")
	require.Positive(t, question)
	for _, shown := range []string{`Phone "phone-one"`, "transport key " + p.Fingerprint, "approver key " + p.ApproverFingerprint,
		"from 203.0.113.7", "waits until " + p.PendingUntil.Local().Format("15:04"), "app com.example.owner", "version 1.2.3",
		"keys in tee", "its own report"} {
		require.Contains(t, said[:question], shown)
	}
	require.NotContains(t, said, "seamless-pair:", "with a code the step goes straight to the phone")
	require.Contains(t, said, `Paired phone "phone-one" (`+p.ID+`)`)
	require.Contains(t, said, "seamlessd devices revoke "+p.ID)
	active, err := store.PhoneByID(ctx, r.db, p.ID)
	require.NoError(t, err)
	require.Equal(t, store.DeviceActive, active.Status)
	require.Equal(t, store.DeviceApprovedTerminal, active.ApprovedBy)
	cred, err := store.PhoneApprover(ctx, r.db, p.ID)
	require.NoError(t, err)
	require.Contains(t, said, cred.ID)
	paired, err := events.NewRecorder(r.db).ByKinds(ctx, []core.EventKind{devices.EventPaired}, "", "", 10)
	require.NoError(t, err)
	require.Len(t, paired, 1)
	require.Equal(t, map[string]any{"kind": devices.KindPhone, "name": "phone-one", "proof": devices.ProofTerminal, "credential": cred.ID},
		paired[0].Payload)

	// The code works once.
	_, err = r.run(code, "y\n", true)
	require.ErrorIs(t, err, store.ErrPhoneCode)
	var words *ownerError
	require.ErrorAs(t, err, &words)
	require.Contains(t, words.msg, "no phone is waiting for code "+code)
	require.Contains(t, words.msg, "Nothing changed")

	// The code typed at the prompt, after the text.
	p2, code2 := r.begin(t, "phone-two", "203.0.113.8")
	said, err = r.run("", code2+"\ny\n", true)
	require.NoError(t, err)
	require.Contains(t, said, "seamless-pair:1?")
	require.Contains(t, said, "Code the phone shows")
	require.Contains(t, said, `Paired phone "phone-two" (`+p2.ID+`)`)
	said, err = r.run("", "\n", true)
	require.NoError(t, err, "Enter stops there")
	require.NotContains(t, said, "[y/N]")

	for _, bad := range []string{"ABCD", "ABCD-EFG!", "not a code at all"} {
		_, err = r.run(bad, "y\n", true)
		require.ErrorIs(t, err, store.ErrPhoneCode, bad)
		require.ErrorContains(t, err, "is not a code")
	}
}

// No terminal, no approval: with a code and nothing to ask, the step refuses
// and changes nothing, whatever is piped to it.
func TestDevicesPhone_NoTerminalNoApproval(t *testing.T) {
	r := pairPhNewTerminalRig(t)
	ctx := context.Background()
	p, code := r.begin(t, "phone-one", "203.0.113.7")
	for _, piped := range []string{"", "y\n", "yes\n", "y\ny\ny\n"} {
		said, err := r.run(code, piped, false)
		require.ErrorIs(t, err, errPhoneNoTerminal, "%q", piped)
		require.NotContains(t, said, "Paired")
	}
	// A code on standard input is no terminal either.
	said, err := r.run("", code+"\ny\n", false)
	require.NoError(t, err)
	require.NotContains(t, said, "Paired")
	still, err := store.PhoneByID(ctx, r.db, p.ID)
	require.NoError(t, err)
	require.Equal(t, store.DevicePending, still.Status)
	_, err = store.PhoneApprover(ctx, r.db, p.ID)
	require.ErrorIs(t, err, store.ErrApproverNotFound)
	require.ErrorContains(t, errPhoneNoTerminal, "ssh -t")

	// The verb has no flag that answers its question.
	for _, flag := range []string{"--yes", "-y", "--force", "--approve", "--no-prompt"} {
		_, err := parseDevices([]string{"phone", "--code", code, flag})
		require.Error(t, err, flag)
	}
	cmd, err := parseDevices([]string{"phone", "--code", code})
	require.NoError(t, err)
	require.Equal(t, devicesCmd{verb: "phone", code: code}, cmd)
	_, err = parseDevices([]string{"phone", code})
	require.Error(t, err)
}

// A deadline that passes while the owner compares pairs nothing.
func TestDevicesPhone_TheDeadlineIsReadAgainAtTheApproval(t *testing.T) {
	r := pairPhNewTerminalRig(t)
	p, code := r.begin(t, "phone-one", "203.0.113.7")
	var out bytes.Buffer
	calls := 0
	clock := func() time.Time {
		calls++
		if calls == 1 {
			return r.now
		}
		return r.now.Add(store.DevicePendingTTL + time.Second)
	}
	err := pairPhone(context.Background(), r.db, r.cfg, unlockTerminal{in: strings.NewReader("y\n"), out: &out, interactive: true}, code, clock)
	require.ErrorIs(t, err, store.ErrPhoneCode)
	require.ErrorContains(t, err, "stopped waiting before it was paired")
	lapsed, err := store.PhoneByID(context.Background(), r.db, p.ID)
	require.NoError(t, err)
	require.Equal(t, store.DeviceExpired, lapsed.StatusAt(r.now.Add(store.DevicePendingTTL+time.Second)), "the phone lapsed")
	_, err = store.PhoneApprover(context.Background(), r.db, p.ID)
	require.ErrorIs(t, err, store.ErrApproverNotFound, "and nothing was enrolled")
}

// The terminal step takes the name: when another device has it the step
// refuses, changes nothing, leaves the phone waiting, and says which device
// has the name and the two ways on.
func TestDevicesPhone_ATakenNameIsRefusedAtTheTerminal(t *testing.T) {
	r := pairPhNewTerminalRig(t)
	ctx := context.Background()
	minted, err := r.svc.MintCode(ctx, store.DeviceByTerminal)
	require.NoError(t, err)
	secret, err := devices.NewSecret()
	require.NoError(t, err)
	holder, err := r.svc.Pair(ctx, devices.PairInput{Code: minted.Code, Kind: devices.KindKey, Name: "example-ci", Secret: secret})
	require.NoError(t, err)
	p, code := r.begin(t, "example-ci", "203.0.113.7")

	said, err := r.run(code, "y\n", true)
	require.ErrorIs(t, err, store.ErrDeviceNameTaken)
	var words *ownerError
	require.ErrorAs(t, err, &words)
	for _, want := range []string{`the name "example-ci" is taken`, "key device example-ci (" + holder.Device.ID + ") has it, active",
		"Nothing changed, and the phone still waits until " + p.PendingUntil.Local().Format("15:04"),
		"seamlessd devices revoke " + holder.Device.ID, "under another name"} {
		require.Contains(t, words.msg, want)
	}
	require.NotContains(t, said, "Paired")
	still, err := store.PhoneByID(ctx, r.db, p.ID)
	require.NoError(t, err)
	require.Equal(t, store.DevicePending, still.Status)
	kept, err := store.DeviceByID(ctx, r.db, holder.Device.ID)
	require.NoError(t, err)
	require.Equal(t, store.DeviceActive, kept.Status)

	// The first way on: revoke that one with the command it named, then run
	// the same command again.
	var out bytes.Buffer
	cmd, err := parseDevices([]string{"revoke", holder.Device.ID})
	require.NoError(t, err)
	require.NoError(t, cmd.run(ctx, r.db, r.cfg, &out))
	said, err = r.run(code, "y\n", true)
	require.NoError(t, err)
	require.Contains(t, said, `Paired phone "example-ci"`)
}

// `devices list` shows phones, and `devices revoke` takes one by its name or
// its id: a phone no list showed could not be revoked.
func TestDevicesCommand_ListsAndRevokesPhones(t *testing.T) {
	r := pairPhNewTerminalRig(t)
	ctx := context.Background()
	list := func(args ...string) string {
		var out bytes.Buffer
		cmd, err := parseDevices(append([]string{"list"}, args...))
		require.NoError(t, err)
		require.NoError(t, cmd.run(ctx, r.db, r.cfg, &out))
		return out.String()
	}
	revoke := func(ref string) (string, error) {
		var out bytes.Buffer
		cmd, err := parseDevices([]string{"revoke", ref})
		require.NoError(t, err)
		err = cmd.run(ctx, r.db, r.cfg, &out)
		return out.String(), err
	}
	require.Equal(t, "No device is paired. Mint a code with `seamlessd devices code`.\n", list(), "with no phone the list reads as before")
	require.Equal(t, "[]\n", list("--json"))

	one, code := r.begin(t, "phone-one", "203.0.113.7")
	_, err := r.run(code, "y\n", true)
	require.NoError(t, err)
	two, _ := r.begin(t, "phone-two", "203.0.113.8")
	twin, _ := r.begin(t, "phone-two", "203.0.113.9")

	text := list()
	for _, want := range []string{one.ID, "phone-one", "active", one.Fingerprint, one.ApproverFingerprint, two.ID, twin.ID, "pending",
		"seamlessd devices phone --code"} {
		require.Contains(t, text, want)
	}
	var rows []map[string]any
	require.NoError(t, json.Unmarshal([]byte(list("--json")), &rows))
	require.Len(t, rows, 3)
	for _, row := range rows {
		require.Equal(t, store.DevicePhoneKind, row["kind"])
		require.NotEmpty(t, row["approver_fingerprint"])
		require.NotContains(t, row, "ApproverKey")
	}

	// By name: one live phone of that name. Two that wait under one name are
	// told apart by their ids.
	_, err = revoke("phone-two")
	require.ErrorContains(t, err, `2 devices are named "phone-two"`)
	require.ErrorContains(t, err, two.ID)
	require.ErrorContains(t, err, twin.ID)
	said, err := revoke(twin.ID)
	require.NoError(t, err)
	require.Contains(t, said, "Denied the pairing of phone-two ("+twin.ID+")")
	said, err = revoke("phone-two")
	require.NoError(t, err, "now one phone has the name")
	require.Contains(t, said, two.ID)
	said, err = revoke("phone-one")
	require.NoError(t, err)
	require.Contains(t, said, "Revoked phone phone-one ("+one.ID+")")
	require.Contains(t, said, "its approver key is removed")
	gone, err := store.PhoneByID(ctx, r.db, one.ID)
	require.NoError(t, err)
	require.Equal(t, store.DeviceRevoked, gone.Status)
	require.Equal(t, store.DeviceByTerminal, gone.RevokedBy)
	_, err = store.PhoneApprover(ctx, r.db, one.ID)
	require.ErrorIs(t, err, store.ErrApproverNotFound)
	_, err = revoke(one.ID)
	require.ErrorIs(t, err, store.ErrDeviceEnded)
	require.Contains(t, list(), "revoked", "an ended phone stays on the list")
}

// `approvers` and a phone's key: the list shows it apart from the passkeys and
// Touch ID keys, `remove` refuses it and names the command that revokes
// its phone, and `reset` revokes every phone and says how many.
func TestApproversCommand_APhonesKeyEndsWithItsPhone(t *testing.T) {
	r := pairPhNewTerminalRig(t)
	ctx := context.Background()
	approvers := func(args ...string) (string, error) {
		tty, out := signinTTY("", false)
		err := signinRun(t, r.db, r.cfg, tty, r.now, args...)
		return out.String(), err
	}
	one, code := r.begin(t, "phone-one", "203.0.113.7")
	_, err := r.run(code, "y\n", true)
	require.NoError(t, err)
	two, _ := r.begin(t, "phone-two", "203.0.113.8")
	cred, err := store.PhoneApprover(ctx, r.db, one.ID)
	require.NoError(t, err)

	said, err := approvers("list")
	require.NoError(t, err)
	require.Contains(t, said, "No approver credentials are enrolled.")
	apart, phones, ok := strings.Cut(said, "Paired phones' keys (1):")
	require.True(t, ok, said)
	require.NotContains(t, apart, cred.ID, "it is no credential of the list itself")
	require.Contains(t, phones, cred.ID)
	require.Contains(t, phones, "seamlessd devices revoke")

	_, err = approvers("remove", cred.ID)
	require.ErrorIs(t, err, store.ErrApproverOfPhone)
	require.ErrorContains(t, err, "seamlessd devices revoke "+one.ID)
	still, err := store.PhoneApprover(ctx, r.db, one.ID)
	require.NoError(t, err)
	require.Equal(t, cred.ID, still.ID, "the refused removal removed nothing")

	said, err = approvers("reset", "--yes")
	require.NoError(t, err)
	require.Contains(t, said, "Removed 0 credential(s) and revoked 0 live lease(s).\n")
	require.Contains(t, said, "Revoked 2 phone(s), paired or waiting")
	for id, status := range map[string]string{one.ID: store.DeviceRevoked, two.ID: store.DeviceDenied} {
		p, err := store.PhoneByID(ctx, r.db, id)
		require.NoError(t, err)
		require.Equal(t, status, p.Status, "the paired phone is revoked, the waiting one denied")
		_, err = store.PhoneApprover(ctx, r.db, id)
		require.ErrorIs(t, err, store.ErrApproverNotFound)
	}
	said, err = approvers("reset", "--yes")
	require.NoError(t, err)
	require.Equal(t, "Removed 0 credential(s) and revoked 0 live lease(s).\n", said, "no word of phones when there was none")
}

// The feature is on only where a phone can be served: asked for and unable
// to start, the daemon says why, in doctor and in one line as it starts.
func TestPhones_OnOnlyWhereAPhoneCanBeServed(t *testing.T) {
	dir := t.TempDir()
	on, _ := pairPhConfig(t, dir)
	require.True(t, phonesOn(on))
	require.Empty(t, phonesWhyOff(on))

	def := config.Defaults()
	require.False(t, phonesOn(def), "a default install has no phones")
	require.Empty(t, phonesWhyOff(def), "and nothing to explain: nobody asked")
	require.Empty(t, phoneChecks(context.Background(), def, nil), "nor a doctor row")
	require.Contains(t, phonesOffRefusal(def), "Set features.phones: true")

	asked := config.Defaults()
	asked.Features.Phones = true
	require.False(t, phonesOn(asked), "features.phones alone starts nothing: the daemon serves no TLS")
	require.Contains(t, phonesWhyOff(asked), "tls.cert_file and tls.key_file")
	require.Contains(t, phonesWhyOff(asked), "a proxy that ends TLS must dial this daemon over TLS too")
	require.Contains(t, phonesOffRefusal(asked), "did not start")
	// A proxy in front of a plain listener does not turn it on, whatever
	// certificates are listed.
	proxied := asked
	proxied.AdvertisedURL = "https://example-server.example.ts.net"
	proxied.Phones.Certificates = []string{strings.Repeat("ab", 32)}
	require.True(t, pairingOn(proxied))
	require.False(t, phonesOn(proxied))
	client := on
	client.Role = config.RoleClient
	require.False(t, phonesOn(client))
	require.Contains(t, phonesWhyOff(client), "no server of its own")

	// The daemon's start: the service has the feature exactly when phonesOn
	// says so, and one line says why not.
	var logged bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logged, nil))
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	svc, err := newPairing(proxied, db, events.NewRecorder(db), nil, logger)
	require.NoError(t, err)
	require.NotNil(t, svc)
	require.False(t, svc.PhonesOn())
	require.Equal(t, 1, strings.Count(logged.String(), "features.phones is on, but the feature did not start"))
	logged.Reset()
	svc, err = newPairing(asked, db, events.NewRecorder(db), nil, logger)
	require.NoError(t, err)
	require.Nil(t, svc, "no pairing at all on a loopback install")
	require.Contains(t, logged.String(), "did not start")
	logged.Reset()
	svc, err = newPairing(on, db, events.NewRecorder(db), nil, logger)
	require.NoError(t, err)
	require.True(t, svc.PhonesOn())
	require.Contains(t, logged.String(), "phones: on")
	logged.Reset()
	off := on
	off.Features.Phones = false
	svc, err = newPairing(off, db, events.NewRecorder(db), nil, logger)
	require.NoError(t, err)
	require.False(t, svc.PhonesOn())
	require.Empty(t, logged.String(), "a server without the feature logs no word of it")
	bad := on
	bad.Phones.Certificates = []string{"not a fingerprint"}
	require.Error(t, bad.Validate())

	// The console's stored override cannot turn it on or off: the key is not
	// part of the row.
	raw, err := json.Marshal(config.Features{Phones: true})
	require.NoError(t, err)
	require.NotContains(t, string(raw), "phones")
	var back config.Features
	require.NoError(t, json.Unmarshal([]byte(`{"phones":true,"Phones":true}`), &back))
	require.False(t, back.Phones)
	require.True(t, features.Enabled(config.Features{Phones: true}, features.Phones))
	require.False(t, features.Enabled(config.Features{}, features.Phones))
	_, listed := features.Get(features.Phones)
	require.False(t, listed, "it is no registry feature: no Settings row and no first-run line")
}

// Doctor says what a phone is, how many are paired and how many wait, and,
// when the file asks for phones and they cannot start, why.
func TestPhoneChecks(t *testing.T) {
	r := pairPhNewTerminalRig(t)
	ctx := context.Background()
	rows := func(cfg config.Config, db *sql.DB) map[checkStatus][]string {
		out := map[checkStatus][]string{}
		for _, c := range devicePairingChecks(ctx, cfg, db) {
			if c.name == phoneCheckName {
				out[c.status] = append(out[c.status], c.detail)
			}
		}
		return out
	}
	one, code := r.begin(t, "phone-one", "203.0.113.7")
	_, err := r.run(code, "y\n", true)
	require.NoError(t, err)
	r.begin(t, "phone-two", "203.0.113.8")

	got := rows(r.cfg, r.db)
	require.Len(t, got[statusOK], 1)
	require.Contains(t, got[statusOK][0], "`seamlessd devices phone`")
	require.Contains(t, got[statusOK][0], devices.OwnerAPIPrefix)
	require.Equal(t, []string{"1 phone(s) paired; 1 waiting for `seamlessd devices phone`",
		"no phone is registered for push: nothing is sent, and an app learns what waits when it asks"}, got[statusInfo])
	require.Empty(t, got[statusWarn])
	require.Empty(t, got[statusFail])
	// The computers' row counts no phone: a waiting phone is not a pairing a
	// passkey answers.
	for _, c := range devicePairingChecks(ctx, r.cfg, r.db) {
		if c.name == "device pairing" && c.status == statusInfo {
			require.Equal(t, "0 relay(s) and 0 key device(s) paired", c.detail)
		}
	}
	_ = one

	listed := r.cfg
	listed.Phones.Certificates = []string{strings.Repeat("ab", 32)}
	require.Contains(t, strings.Join(rows(listed, nil)[statusInfo], "\n"), "1 certificate(s) listed in phones.certificates")
	loop := r.cfg
	loop.AdvertisedURL = "https://127.0.0.1:8081"
	require.Contains(t, strings.Join(rows(loop, nil)[statusWarn], "\n"), "which no phone reaches")

	// Asked for and unable to start: one warning that says why, with pairing
	// on and with pairing off.
	for _, cfg := range []config.Config{
		func() config.Config { c := config.Defaults(); c.Features.Phones = true; return c }(),
		func() config.Config {
			c := config.Defaults()
			c.Features.Phones = true
			c.Addr = "0.0.0.0:8081"
			return c
		}(),
	} {
		got := rows(cfg, nil)
		require.Len(t, got[statusWarn], 1)
		require.Contains(t, got[statusWarn][0], "features.phones is on, but the feature did not start")
		require.Empty(t, got[statusOK])
	}
	// Not asked for: no row, with pairing on or off.
	off := r.cfg
	off.Features.Phones = false
	require.Empty(t, rows(off, r.db))
	require.Empty(t, rows(config.Defaults(), nil))
}

// The half of a pairing that stands alone is a warning with what ends it, also
// on a server that turned the phones feature off; a server with none reads as
// it did. Only an earlier release leaves one, so the statements are its own.
func TestPhoneChecks_AHalfPairingIsSaid(t *testing.T) {
	r := pairPhNewTerminalRig(t)
	ctx := context.Background()
	rows := func(cfg config.Config) []string {
		var out []string
		for _, c := range devicePairingChecks(ctx, cfg, r.db) {
			if c.name == phoneCheckName && c.status == statusWarn {
				out = append(out, c.detail)
			}
		}
		return out
	}
	exec := func(q string, args ...any) {
		_, err := r.db.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	off, client, noTLS := r.cfg, config.Defaults(), r.cfg
	off.Features.Phones = false
	noTLS.TLS = config.TLS{}
	now := time.Now()

	one, _ := proofCmdPairPhone(t, r.db, "phone-one", now)
	require.Empty(t, rows(r.cfg), "a whole pairing is no finding")
	require.Empty(t, rows(off))

	exec(`DELETE FROM approver_credentials WHERE device_id = ?`, one.ID)
	const left = " An earlier release of Seamless left this, run on this database: revoke every phone before you go back to one"
	keyless := "1 paired phone(s) without an approver key: phone-one (" + one.ID + "). Such a phone opens no session. " +
		"End it with `seamlessd devices revoke " + one.ID + "`, then pair it again from its app."
	require.Equal(t, []string{keyless + left}, rows(r.cfg))
	require.Equal(t, []string{keyless + left}, rows(off), "the feature off: what is left is said all the same")
	started := rows(noTLS)
	require.Len(t, started, 2, "asked for and not started: why, and what is left")
	require.Equal(t, keyless+left, started[1])
	require.Empty(t, rows(client), "an install that serves no other computer has no `devices` verb to name")

	two, key := proofCmdPairPhone(t, r.db, "phone-two", now)
	exec(`UPDATE devices SET status = 'revoked' WHERE id = ?`, two.ID)
	orphan := " 1 approver key(s) of a phone that is not paired: phone-two (" + key.ID + "). Such a key approves nothing here and " +
		"can stay. Only `seamlessd approvers reset --yes` removes it, with every passkey, Touch ID key and phone."
	require.Equal(t, []string{keyless + orphan + left}, rows(r.cfg))

	// It names the first three, and how many more there are.
	for _, name := range []string{"phone-a", "phone-b", "phone-c", "phone-d"} {
		p, _ := proofCmdPairPhone(t, r.db, name, now)
		exec(`DELETE FROM approver_credentials WHERE device_id = ?`, p.ID)
	}
	got := rows(r.cfg)
	require.Len(t, got, 1)
	require.Contains(t, got[0], "5 paired phone(s) without an approver key: phone-one (")
	require.Contains(t, got[0], ", and 2 more. Such a phone")

	// The commands it names end what it says they end.
	halves, _, err := store.PhoneHalves(ctx, r.db)
	require.NoError(t, err)
	for _, p := range halves {
		_, err := store.RevokeDevice(ctx, r.db, p.ID, store.DeviceByTerminal, now)
		require.NoError(t, err)
	}
	require.Equal(t, []string{orphan[1:] + left}, rows(r.cfg))
	require.NoError(t, approvers(ctx, r.db, r.cfg, io.Discard, []string{"reset", "--yes"}, now))
	require.Empty(t, rows(r.cfg))
	require.Empty(t, rows(off))
}
