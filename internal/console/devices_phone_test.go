package console

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/qr"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The Devices page's phone section (plan:phone-app, step A4).

// pairPhLeaf is the certificate the test server serves, as a phone names it.
var pairPhLeaf = strings.Repeat("ab", 32)

// pairPhConsole builds a console that pairs devices, with the phones feature
// on or off, and returns its database, its pairing, its service and its mux.
// terminal says how the daemon's account is reached (peer_auth), nil when it
// is the owner's own.
func pairPhConsole(t *testing.T, phones bool, terminal *TerminalApprover) (*sql.DB, *devices.Service, *Service, *http.ServeMux) {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	rec := events.NewRecorder(db)
	dc := devices.Config{DB: db, Events: rec, LocalHost: "example-server",
		Server: devices.ServerFacts{URL: "https://example-server.example.ts.net:8081", TLS: true, CertFingerprint: "AB:CD"}}
	if phones {
		dc.Phones = &devices.PhonesConfig{}
	}
	pairing, err := devices.NewChecked(dc)
	require.NoError(t, err)
	pairing.ServeLeafFingerprint(pairPhLeaf)
	svc, err := New(Config{DB: db, Events: rec, APIKey: testKey, Retrieve: retrieve.New(db, nil, config.Defaults().Budgets, nil),
		Devices: pairing, Terminal: terminal})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	return db, pairing, svc, mux
}

// pairPhAsk posts a phone's pairing of name from addr, with keys of its own,
// and returns the waiting phone and its code.
func pairPhAsk(t *testing.T, db *sql.DB, pairing *devices.Service, name, addr string) (store.Phone, string) {
	t.Helper()
	transport, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	approver, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	spki, err := x509.MarshalPKIXPublicKey(&transport.PublicKey)
	require.NoError(t, err)
	point, err := approver.PublicKey.Bytes()
	require.NoError(t, err)
	msg, err := phonemsg.Pairing{TransportKey: spki, ApproverKey: point, Leaf: pairPhLeaf, Name: name}.Message()
	require.NoError(t, err)
	digest := sha256.Sum256(msg)
	sigT, err := ecdsa.SignASN1(rand.Reader, transport, digest[:])
	require.NoError(t, err)
	sigA, err := ecdsa.SignASN1(rand.Reader, approver, digest[:])
	require.NoError(t, err)
	answer, err := pairing.PairPhone(context.Background(), devices.PhonePairInput{Name: name, TransportKey: spki, ApproverKey: point,
		Leaf: pairPhLeaf, SigTransport: sigT, SigApprover: sigA, App: "com.example.owner", Version: "1.2.3",
		Security: store.PhoneSecurityStrongBox, From: addr})
	require.NoError(t, err)
	p, err := store.PhoneByID(context.Background(), db, answer.Device)
	require.NoError(t, err)
	return p, answer.Code
}

// pairPhApprove is the terminal step's write.
func pairPhApprove(t *testing.T, db *sql.DB, code string) store.Phone {
	t.Helper()
	ctx := context.Background()
	shown, err := store.PhoneByCode(ctx, db, code, time.Now())
	require.NoError(t, err)
	p, _, err := devices.ApprovePhone(ctx, db, events.NewRecorder(db), code, shown, time.Now())
	require.NoError(t, err)
	return p
}

// A server without the phones feature, holding no phone, shows no word of
// phones: the page and its JSON are as they were.
func TestDevicesPhones_OffShowsNoWordOfThem(t *testing.T) {
	_, _, _, mux := pairPhConsole(t, false, nil)
	page := getPeek(t, mux, "/console/settings?s=devices")
	require.Equal(t, http.StatusOK, page.Code)
	body := page.Body.String()
	for _, word := range []string{"data-phones", "Phones", "phone", "seamless-pair", "QR code", "crispEdges"} {
		require.NotContains(t, body, word)
	}
	var data map[string]any
	require.NoError(t, json.Unmarshal([]byte(getPeekJSON(t, mux, "/console/devices")), &data))
	require.NotContains(t, data, "phones")
}

// With the feature on the page says how a phone finds this server, lists the
// phones that wait with what the owner compares and the terminal command,
// and the paired ones. It denies and revokes, and pairs none.
func TestDevicesPhones_SectionListsDeniesAndRevokes(t *testing.T) {
	db, pairing, _, mux := pairPhConsole(t, true, nil)
	ctx := context.Background()
	page := func() string {
		rr := getPeek(t, mux, "/console/settings?s=devices")
		require.Equal(t, http.StatusOK, rr.Code)
		return rr.Body.String()
	}
	body := page()
	require.Contains(t, body, `data-phones`)
	require.Contains(t, body, "<code>seamless-pair:1?url=https%3A%2F%2Fexample-server.example.ts.net%3A8081&amp;leaf="+pairPhLeaf+"</code>")
	require.Contains(t, body, "It is not a secret")
	require.Contains(t, body, "No phone is waiting.")
	require.Contains(t, body, "No phone is paired yet.")
	require.Contains(t, body, "no passkey and no button pairs a phone")

	waiting, _ := pairPhAsk(t, db, pairing, "phone-one", "203.0.113.7")
	_, code := pairPhAsk(t, db, pairing, "phone-two", "203.0.113.8")
	paired := pairPhApprove(t, db, code)
	body = page()
	for _, want := range []string{
		`data-device="` + waiting.ID + `" data-phone="waiting"`, "phone-one", waiting.Fingerprint, waiting.ApproverFingerprint,
		"from 203.0.113.7", "app com.example.owner, version 1.2.3, keys in strongbox",
		`<div class="ap-cmd" id="devices-phone-command" data-phone-command><code>seamlessd devices phone</code>`,
		`action="/console/devices/` + waiting.ID + `/revoke"`,
		`data-device="` + paired.ID + `" data-phone="paired"`, paired.Fingerprint, paired.ApproverFingerprint, "in the terminal",
		`action="/console/devices/` + paired.ID + `/revoke"`,
	} {
		require.Contains(t, body, want)
	}
	// The page offers no way to pair one: no passkey form names a phone, and
	// a phone is not among the computers that wait for a passkey.
	for _, id := range []string{waiting.ID, paired.ID} {
		require.NotContains(t, body, `data-device-approve="`+id+`"`)
	}
	require.Contains(t, body, `aria-label="0 paired"`, "the count of paired computers counts no phone")
	require.Contains(t, body, "No computer is paired yet.")
	// No key and no code is on the page.
	raw, err := json.Marshal(paired.ApproverKey)
	require.NoError(t, err)
	require.NotContains(t, body, strings.Trim(string(raw), `"`))
	require.NotContains(t, body, code)

	var data struct {
		Pending, Paired []json.RawMessage
		Phones          struct {
			On      bool
			Facts   devices.PhoneFacts
			Command string
			Waiting []struct {
				ID, Name, Fingerprint string
				ApproverFingerprint   string `json:"approver_fingerprint"`
				Now                   string `json:"status_now"`
			}
			Paired, Ended []struct{ ID string }
		}
	}
	js := getPeekJSON(t, mux, "/console/devices")
	require.NoError(t, json.Unmarshal([]byte(js), &data))
	require.Empty(t, data.Pending)
	require.Empty(t, data.Paired)
	require.True(t, data.Phones.On)
	require.Equal(t, pairPhLeaf, data.Phones.Facts.Leaf)
	require.Len(t, data.Phones.Waiting, 1)
	require.Equal(t, waiting.ID, data.Phones.Waiting[0].ID)
	require.Equal(t, waiting.ApproverFingerprint, data.Phones.Waiting[0].ApproverFingerprint)
	require.Equal(t, store.DevicePending, data.Phones.Waiting[0].Now)
	require.Len(t, data.Phones.Paired, 1)
	require.NotContains(t, js, "ApproverKey")
	require.NotContains(t, js, "secret")

	// Deny the one that waits, revoke the one that is paired.
	rr := devicePost(t, mux, "/console/devices/"+waiting.ID+"/revoke", url.Values{}, false)
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), url.QueryEscape("Denied the pairing of phone-one."))
	rr = devicePost(t, mux, "/console/devices/"+paired.ID+"/revoke", url.Values{}, false)
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), url.QueryEscape("Revoked phone phone-two: it is refused from its next request, its approver key is removed"))
	for id, want := range map[string]string{waiting.ID: store.DeviceDenied, paired.ID: store.DeviceRevoked} {
		p, err := store.PhoneByID(ctx, db, id)
		require.NoError(t, err)
		require.Equal(t, want, p.Status)
		require.Equal(t, store.DeviceByConsole, p.RevokedBy)
	}
	_, err = store.PhoneApprover(ctx, db, paired.ID)
	require.ErrorIs(t, err, store.ErrApproverNotFound)
	body = page()
	require.Contains(t, body, `data-device="`+paired.ID+`" data-phone="ended"`)
	require.Contains(t, body, `data-device="`+waiting.ID+`" data-phone="ended"`)
	require.Contains(t, body, "from the console")
	require.NotContains(t, body, `action="/console/devices/`+paired.ID+`/revoke"`, "an ended phone has nothing left to revoke")
	rr = devicePost(t, mux, "/console/devices/"+paired.ID+"/revoke", url.Values{}, true)
	require.Equal(t, http.StatusConflict, rr.Code)
}

// The pairing text is a QR code too, beside it: that text's own symbol, dark
// on white whatever the theme, with a name for who cannot see it, and nothing
// of it in the JSON. A text no code holds is shown alone, in the words for it.
func TestDevicesPhones_TheTextIsACodeToScan(t *testing.T) {
	db, _, _, mux := pairPhConsole(t, true, nil)
	body := getPeek(t, mux, "/console/settings?s=devices").Body.String()
	text := devices.PairingText("https://example-server.example.ts.net:8081", pairPhLeaf)
	require.Contains(t, body, "<code>"+strings.ReplaceAll(text, "&", "&amp;")+"</code>")
	code, err := qr.Encode(text)
	require.NoError(t, err)
	require.Equal(t, 57, code.Side())
	require.Contains(t, body, `<svg id="devices-phone-qr" viewBox="0 0 57 57" width="285" height="285" shape-rendering="crispEdges" role="img" `+
		`aria-label="QR code of this server's pairing text">`+
		`<path d="`+code.Path()+`"/></svg>`)
	css := string(coreCSS)
	require.Contains(t, css, ".phone-find > svg { flex: none; max-width: 100%; height: auto; border-radius: var(--radius-xs); background: var(--scan-ground); fill: var(--scan-ink); }")
	for _, token := range []string{"--scan-ink:       #000000;", "--scan-ground:    #ffffff;"} {
		name, _, _ := strings.Cut(token, " ")
		require.Contains(t, css, token)
		require.Equal(t, 1, strings.Count(css, name), "no theme gives %s another color", name)
	}
	require.Contains(t, body, "scan this code in the app, or type or paste the text.")
	js := getPeekJSON(t, mux, "/console/devices")
	require.NotContains(t, js, code.Path())
	require.NotContains(t, strings.ToLower(js), `"qr"`)

	long, err := devices.NewChecked(devices.Config{DB: db, Events: events.NewRecorder(db), LocalHost: "example-server", Phones: &devices.PhonesConfig{},
		Server: devices.ServerFacts{URL: "https://" + strings.Repeat("a", qr.MaxBytes) + ".example.ts.net", TLS: true}})
	require.NoError(t, err)
	long.ServeLeafFingerprint(pairPhLeaf)
	svc, err := New(Config{DB: db, Events: events.NewRecorder(db), APIKey: testKey, Retrieve: retrieve.New(db, nil, config.Defaults().Budgets, nil),
		Devices: long})
	require.NoError(t, err)
	mux = http.NewServeMux()
	svc.Register(mux)
	body = getPeek(t, mux, "/console/settings?s=devices").Body.String()
	require.Contains(t, body, "<code>seamless-pair:1?url=https%3A%2F%2Faaaa")
	require.Contains(t, body, "In the app, type or paste this to find this server.")
	require.NotContains(t, body, "devices-phone-qr")
	require.NotContains(t, body, "scan this code")
}

// How large a code is drawn: a whole number of pixels to a module, wide
// enough for a camera and, to the largest there is, within a phone's screen.
func TestNewPhoneQR_Size(t *testing.T) {
	require.Nil(t, newPhoneQR(""))
	require.Nil(t, newPhoneQR(strings.Repeat("a", qr.MaxBytes+1)))
	for n := 1; n <= qr.MaxBytes; n += 7 {
		code := newPhoneQR(strings.Repeat("a", n))
		require.NotNil(t, code)
		require.Zero(t, code.Px%code.Side, "%d bytes", n)
		require.GreaterOrEqual(t, code.Px/code.Side, 3, "%d bytes", n)
		require.LessOrEqual(t, code.Px, 320, "%d bytes", n)
		require.GreaterOrEqual(t, code.Px, 220, "%d bytes", n)
	}
}

// Under peer_auth the command is the daemon account's, through sudo -k, as
// the unlock page shows its own.
func TestDevicesPhones_CommandIsTheDaemonAccounts(t *testing.T) {
	db, pairing, _, mux := pairPhConsole(t, true, &TerminalApprover{Account: "_seamless", Seamlessd: "/opt/seamless/bin/seamlessd",
		Config: "/opt/seamless/etc/seamless.yaml"})
	pairPhAsk(t, db, pairing, "phone-one", "203.0.113.7")
	body := getPeek(t, mux, "/console/settings?s=devices").Body.String()
	require.Contains(t, body, "/usr/bin/sudo -k -u _seamless /usr/bin/env SEAMLESS_CONFIG=/opt/seamless/etc/seamless.yaml "+
		"/opt/seamless/bin/seamlessd devices phone</code>")
}

// No passkey approves a phone: under peer_auth, with a passkey enrolled and
// the owner's browser signed in, both approval routes refuse a waiting
// phone's id in the page's words, and the phone still waits, its key
// enrolled nowhere.
func TestDevicesPhones_NoPasskeyApprovesOne(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	v, err := passkey.New(passkey.Config{RPID: "localhost", Origins: []string{approverOrigin}})
	require.NoError(t, err)
	rec := events.NewRecorder(db)
	appr := approval.New(approval.Config{DB: db, Passkeys: v, Origins: []string{approverOrigin}, Events: rec})
	approvals, err := approval.NewDeviceApprovals(appr)
	require.NoError(t, err)
	pairing, err := devices.NewChecked(devices.Config{DB: db, Events: rec, PeerAuth: true, Approver: approvals, LocalHost: "example-server",
		Server: devices.ServerFacts{URL: "https://example-server.example.ts.net:8081", TLS: true}, Phones: &devices.PhonesConfig{}})
	require.NoError(t, err)
	pairing.ServeLeafFingerprint(pairPhLeaf)
	svc, err := New(Config{DB: db, Events: rec, APIKey: testKey, Approvals: appr, Devices: pairing})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	key, err := passkeytest.New(true)
	require.NoError(t, err)
	enrollPasskeyByCode(t, db, appr, key, "key")

	waiting, _ := pairPhAsk(t, db, pairing, "phone-one", "203.0.113.7")
	base := "/console/devices/" + waiting.ID + "/approve"
	for _, req := range []*http.Request{
		ipBrowser(base+"/begin", url.Values{}),
		ipBrowser(base+"/finish", url.Values{"ticket": {"v1.1.AAAAAAAAAAAAAAAAAAAAAA"}, "response": {"{}"}}),
	} {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		require.Equal(t, http.StatusConflict, rr.Code, "%s: %s", req.URL.Path, rr.Body.String())
		require.Contains(t, rr.Body.String(), "seamlessd devices phone", req.URL.Path)
		require.NotContains(t, rr.Body.String(), "challenge", "no ceremony begins for a phone")
	}
	still, err := store.PhoneByID(ctx, db, waiting.ID)
	require.NoError(t, err)
	require.Equal(t, store.DevicePending, still.Status)
	_, err = store.PhoneApprover(ctx, db, waiting.ID)
	require.ErrorIs(t, err, store.ErrApproverNotFound)

	// The page offers no passkey for it either: the phone is listed with Deny
	// alone, and not among the computers that wait for one.
	page := ipPage(t, mux)
	require.Empty(t, page.Pending)
	require.Empty(t, page.InPlace)
	require.NotNil(t, page.Phones)
	require.Len(t, page.Phones.Waiting, 1)
	body := getPeek(t, mux, "/console/settings?s=devices").Body.String()
	require.NotContains(t, body, `/console/devices/`+waiting.ID+`/approve`)
}

// What the page says when no phone can find the server, and on a server that
// turned the feature off while it still holds a phone.
func TestDevicesPhones_NothingToScanAndFeatureOff(t *testing.T) {
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	rec := events.NewRecorder(db)
	build := func(url string, phones bool) (*devices.Service, *http.ServeMux) {
		dc := devices.Config{DB: db, Events: rec, LocalHost: "example-server", Server: devices.ServerFacts{URL: url, TLS: true}}
		if phones {
			dc.Phones = &devices.PhonesConfig{}
		}
		pairing, err := devices.NewChecked(dc)
		require.NoError(t, err)
		svc, err := New(Config{DB: db, Events: rec, APIKey: testKey, Retrieve: retrieve.New(db, nil, config.Defaults().Budgets, nil),
			Devices: pairing})
		require.NoError(t, err)
		mux := http.NewServeMux()
		svc.Register(mux)
		return pairing, mux
	}
	_, mux := build("https://example-server.example.ts.net:8081", true)
	body := getPeek(t, mux, "/console/settings?s=devices").Body.String()
	require.Contains(t, body, `id="devices-phone-why"`)
	require.Contains(t, body, "no server certificate is known yet")
	require.NotContains(t, body, "seamless-pair:")
	require.NotContains(t, body, "devices-phone-qr")

	loop, mux := build("https://127.0.0.1:8081", true)
	loop.ServeLeafFingerprint(pairPhLeaf)
	body = getPeek(t, mux, "/console/settings?s=devices").Body.String()
	require.Contains(t, body, `id="devices-phone-loopback"`)
	require.Contains(t, body, `id="devices-phone-qr"`, "the code is where the text is")

	// A phone paired while the feature was on, and the feature off since.
	on, _ := build("https://example-server.example.ts.net:8081", true)
	on.ServeLeafFingerprint(pairPhLeaf)
	_, code := pairPhAsk(t, db, on, "phone-one", "203.0.113.7")
	paired := pairPhApprove(t, db, code)
	asked, _ := pairPhAsk(t, db, on, "phone-two", "203.0.113.8")
	_, mux = build("https://example-server.example.ts.net:8081", false)
	body = getPeek(t, mux, "/console/settings?s=devices").Body.String()
	require.Contains(t, body, `id="devices-phones-off"`)
	require.Contains(t, body, `action="/console/devices/`+paired.ID+`/revoke"`, "a phone the server still holds can be revoked")
	require.NotContains(t, body, "devices-phone-command", "none can be paired, so no command is shown")
	require.NotContains(t, body, "seamless-pair:")
	require.NotContains(t, body, "devices-phone-qr")
	// One that asked before the feature went off cannot be paired now: it is
	// not offered as waiting, and is listed with the phones that ended.
	require.NotContains(t, body, `data-phone="waiting"`)
	require.NotContains(t, body, "devices-phones-waiting-title")
	require.Contains(t, body, `data-device="`+asked.ID+`" data-phone="ended"`)
	rr := devicePost(t, mux, "/console/devices/"+paired.ID+"/revoke", url.Values{}, false)
	require.Equal(t, http.StatusSeeOther, rr.Code)
}

// The settings list's word for Devices counts a paired phone and never one
// that waits: nothing on the page pairs it, so it does not wait on the owner
// there.
func TestDevicesPhones_TheSettingsListCountsAPairedPhone(t *testing.T) {
	db, pairing, svc, _ := pairPhConsole(t, true, nil)
	require.Equal(t, "None yet", svc.devicesState(context.Background(), time.Now()).Word)
	_, code := pairPhAsk(t, db, pairing, "phone-one", "203.0.113.7")
	require.Equal(t, "None yet", svc.devicesState(context.Background(), time.Now()).Word, "a waiting phone is none")
	pairPhApprove(t, db, code)
	require.Equal(t, "1 paired", svc.devicesState(context.Background(), time.Now()).Word)
}
