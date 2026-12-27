package console

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The Approvers page and a paired phone's key (plan:phone-app, step A5): the
// page says what the key is where one is paired, counts it as nothing it is
// not, and no POST of the console enrolls one.

// proofApproversConsole is the Approvers console over an approval service
// with the phones feature as given.
func proofApproversConsole(t *testing.T, phones, keptOut bool) (*sql.DB, *http.ServeMux) {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	v, err := passkey.New(passkey.Config{RPID: "localhost", Origins: []string{approverOrigin}})
	require.NoError(t, err)
	svc, err := New(Config{
		DB: db, Events: events.NewRecorder(db), APIKey: testKey, Level: "advanced",
		Approvals: approval.New(approval.Config{DB: db, Passkeys: v, Origins: []string{approverOrigin}, Phones: phones,
			PhonesKeptOut: keptOut}),
		Terminal: &TerminalApprover{Account: "_seamless", Seamlessd: "/opt/seamless/bin/seamlessd", Config: "/opt/seamless/etc/seamless.yaml"},
	})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	return db, mux
}

// proofPhoneKeys are a phone's two keys, with the forms its pairing records.
type proofPhoneKeys struct {
	approver      *ecdsa.PrivateKey
	approverPoint []byte
	record        store.NewPhone
}

func proofNewPhoneKeys(t *testing.T, name string) proofPhoneKeys {
	t.Helper()
	transport, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	approver, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	transportSPKI, err := x509.MarshalPKIXPublicKey(&transport.PublicKey)
	require.NoError(t, err)
	approverSPKI, err := x509.MarshalPKIXPublicKey(&approver.PublicKey)
	require.NoError(t, err)
	transportPoint, err := transport.PublicKey.Bytes()
	require.NoError(t, err)
	approverPoint, err := approver.PublicKey.Bytes()
	require.NoError(t, err)
	return proofPhoneKeys{approver: approver, approverPoint: approverPoint, record: store.NewPhone{Name: name,
		TransportKey: transportSPKI, TransportPoint: transportPoint, ApproverKey: approverPoint, ApproverSPKI: approverSPKI,
		From: "203.0.113.7", AppID: "com.example.owner", AppVersion: "1.0.0", AppSecurity: store.PhoneSecurityTEE}}
}

// proofPairPhone pairs a phone as the terminal step does.
func proofPairPhone(t *testing.T, db *sql.DB, name string) (store.Phone, store.ApproverCredential, proofPhoneKeys) {
	t.Helper()
	ctx := context.Background()
	keys := proofNewPhoneKeys(t, name)
	now := time.Now()
	p, code, err := store.BeginPhonePairing(ctx, db, keys.record, now)
	require.NoError(t, err)
	active, cred, err := store.ActivatePhone(ctx, db, code, p, now)
	require.NoError(t, err)
	return active, cred, keys
}

func proofApproversPage(t *testing.T, mux *http.ServeMux) string {
	t.Helper()
	rr := do(mux, authedReq(httptest.NewRequest(http.MethodGet, "/console/settings?s=approvers", nil)))
	require.Equal(t, http.StatusOK, rr.Code)
	return rr.Body.String()
}

func proofPhoneKeyCount(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM approver_credentials WHERE kind = ?`, store.ApproverPhone).Scan(&n))
	return n
}

// With the phones feature off the page says nothing of phones, whatever the
// tables hold: not a word, not a row.
func TestApproversPage_SaysNothingOfPhonesWhileTheFeatureIsOff(t *testing.T) {
	db, mux := proofApproversConsole(t, false, false)
	before := proofApproversPage(t, mux)
	_, cred, _ := proofPairPhone(t, db, "phone-one")
	after := proofApproversPage(t, mux)
	for _, body := range []string{before, after} {
		require.NotContains(t, body, "paired phone")
		require.NotContains(t, body, "phone's key")
		require.NotContains(t, body, "data-approver-phones")
		require.Contains(t, body, "Nothing is enrolled yet. Until something is, only the terminal path approves")
	}
	require.NotContains(t, after, cred.ID)

	// On, with no phone paired: the same.
	_, on := proofApproversConsole(t, true, false)
	body := proofApproversPage(t, on)
	require.NotContains(t, body, "paired phone")
	require.NotContains(t, body, "data-approver-phones")
	require.Contains(t, body, "Nothing is enrolled yet. Until something is, only the terminal path approves")
}

// With a phone paired the page says what its key is: what it approves, what
// it never does, and that it ends with its phone, by which command. It is
// not counted among the keys added here.
func TestApproversPage_SaysWhatAPairedPhonesKeyIs(t *testing.T) {
	db, mux := proofApproversConsole(t, true, false)
	phone, cred, _ := proofPairPhone(t, db, "phone-one")
	body := proofApproversPage(t, mux)

	require.Contains(t, body, `data-approver-phones`)
	require.Contains(t, body, `data-approver="`+cred.ID+`" data-kind="phone"`)
	require.Contains(t, body, "<strong>phone-one</strong>")
	require.Contains(t, body, "A paired phone's key approves what waits on Home, from that phone alone and with a fingerprint each time.")
	require.Contains(t, body, "It does not sign you in to this console, change a lock, restore a backup, sign a warrant or add a key")
	require.Contains(t, body, "It ends with its phone")
	require.Contains(t, body, "/usr/bin/sudo -k -u _seamless /usr/bin/env SEAMLESS_CONFIG=/opt/seamless/etc/seamless.yaml "+
		"/opt/seamless/bin/seamlessd devices revoke "+phone.ID)
	require.NotContains(t, body, "approvers remove "+cred.ID, "a phone's key is not removed by itself")
	require.NotContains(t, body, "keeps phones away from locked projects")

	// Not counted with the keys this page adds, and the empty state stays
	// true: a paired phone approves beside the terminal.
	require.Contains(t, body, `aria-label="0 added"><strong>0</strong>added`)
	require.Contains(t, body, "No passkey or Touch ID key is enrolled yet. Until one is, a paired phone and the terminal path approve")
	require.NotContains(t, body, "only the terminal path approves")

	// The owner's switch is said beside the phones.
	kdb, kept := proofApproversConsole(t, true, true)
	proofPairPhone(t, kdb, "phone-one")
	require.Contains(t, proofApproversPage(t, kept),
		"This server keeps phones away from locked projects: a phone approves no access to one and opens none.")

	// A revoked phone's key is gone from the page with its phone.
	_, _, err := store.RevokeDeviceEndingAccess(context.Background(), db, phone.ID, "console", time.Now())
	require.NoError(t, err)
	gone := proofApproversPage(t, mux)
	require.NotContains(t, gone, cred.ID)
	require.NotContains(t, gone, "data-approver-phones")
}

// No POST of the Approvers page enrolls a phone's key: the passkey ceremony
// makes passkeys, and the Touch ID route, offered a phone's key with a valid
// signature and a code minted for it, makes a Touch ID key or nothing. A key
// that is a paired phone's is not enrolled a second time under another kind.
func TestApprovers_NoPostEnrollsAPhonesKey(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	sign := func(key *ecdsa.PrivateKey, msg []byte) string {
		return touchKey{priv: key}.sign(t, msg)
	}

	// A phone's key that is not paired, offered to every enrolling route in
	// every shape a phone could give it, a kind "phone" beside it.
	loose := proofNewPhoneKeys(t, "phone-loose")
	pub := base64.StdEncoding.EncodeToString(loose.approverPoint)
	junk := "AAAA-BBBB-CCCC-DDDD"
	for _, path := range []string{"/console/approvers/passkey/begin", "/console/approvers/passkey/finish",
		"/console/approvers/passkey/confirm", "/console/approvers/touchid/enroll"} {
		form := url.Values{"kind": {store.ApproverPhone}, "name": {"phone-loose"}, "code": {junk}, "id": {"x"}, "response": {"{}"},
			"public_key": {pub}, "approver_key": {pub}, "device": {"01JDEVICE"},
			"signature": {sign(loose.approver, approval.TouchIDEnrollMessage(junk, loose.approverPoint))}}
		for _, req := range []*http.Request{f.asOwnerTCP(formPost(path, form)), f.asOwnerSocket(t, formPost(path, form))} {
			f.jsonDo(t, req)
		}
	}
	require.Zero(t, proofPhoneKeyCount(t, f.db), "no route made a credential of kind phone")
	n, err := store.CountApprovers(ctx, f.db)
	require.NoError(t, err)
	require.Zero(t, n, "and none of any kind without a code minted on the server")

	// No code is minted for the kind, by the store's own rule.
	_, _, err = store.MintEnrollCode(ctx, f.db, store.ApproverPhone, store.ApproverKeyFingerprint(loose.approverPoint), time.Now())
	require.Error(t, err)
	_, err = store.EnrollApprover(ctx, f.db, store.ApproverCredential{Kind: store.ApproverPhone, CredentialID: []byte{1},
		PublicKey: loose.approverPoint, Alg: -7, Name: "phone-loose"}, junk, time.Now())
	require.Error(t, err)

	// A paired phone's key, with a Touch ID code the owner minted for that
	// very key and the phone's own valid signature: it is enrolled already,
	// as a phone's, and gets no second row that would sign from the socket.
	_, cred, paired := proofPairPhone(t, f.db, "phone-one")
	code, _, err := store.MintEnrollCode(ctx, f.db, store.ApproverTouchID, store.ApproverKeyFingerprint(paired.approverPoint), time.Now())
	require.NoError(t, err)
	status, out := f.socketJSON(t, formPost("/console/approvers/touchid/enroll", url.Values{
		"code": {code}, "name": {"phone as touch id"}, "public_key": {base64.StdEncoding.EncodeToString(paired.approverPoint)},
		"signature": {sign(paired.approver, approval.TouchIDEnrollMessage(code, paired.approverPoint))},
	}))
	require.NotEqual(t, http.StatusOK, status, string(out["error"]))
	require.Equal(t, 1, proofPhoneKeyCount(t, f.db))
	n, err = store.CountApprovers(ctx, f.db)
	require.NoError(t, err)
	require.Zero(t, n, "the phone's key is no Touch ID key")
	still, err := store.ApproverByID(ctx, f.db, cred.ID)
	require.NoError(t, err)
	require.Equal(t, store.ApproverPhone, still.Kind)
}

// Every POST route the console registers is in this list of what it may
// call: none reaches the one function that enrolls a phone's key. The
// routes are read from Register, the calls from the package's sources.
func TestConsole_NoRouteReachesThePhoneEnrollment(t *testing.T) {
	require.NotEmpty(t, ktPostRoutes(t))
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		require.NoError(t, err)
		src := string(raw)
		for _, call := range []string{"ActivatePhone(", "ApprovePhone(", "BeginPhonePairing(", "insertPhoneApproverTx("} {
			require.NotContains(t, src, call, "%s: the console enrolls no phone's key and pairs none", name)
		}
	}
}
