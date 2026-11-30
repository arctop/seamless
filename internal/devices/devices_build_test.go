package devices

// The builds a paired computer reports (plan:client-updates): the relay's
// own report survives only under its credential, on every listener, and the
// edge records both builds per device, rate-limited.

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/update"
)

// devBuildSeen is what a route behind the edge saw of one request's build
// headers.
type devBuildSeen struct {
	relay []string
	seam  string
	cred  Credential
}

// devBuildServer is the edge in front of a route that reports the build
// headers it was handed, on a TLS listener that asks relays for their
// certificate; with guard, RelayBuildGuard sits between them, as it does in
// the daemon.
func devBuildServer(t *testing.T, f *pairFixture, guard bool) (*httptest.Server, chan devBuildSeen, *x509.CertPool) {
	t.Helper()
	seen := make(chan devBuildSeen, 16)
	cert, pool := deviceServerCert(t)
	route := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := devBuildSeen{seam: r.Header.Get(update.SeamBuildHeader)}
		for name, v := range r.Header {
			if http.CanonicalHeaderKey(name) == update.RelayBuildHeader {
				s.relay = append(s.relay, v...)
			}
		}
		s.cred, _ = CredentialOf(r.Context())
		seen <- s
		w.WriteHeader(http.StatusOK)
	})
	var inner http.Handler = route
	if guard {
		inner = RelayBuildGuard(route)
	}
	ts := httptest.NewUnstartedServer(f.svc.Edge(inner))
	ts.TLS = WithRelayClientAuth(&tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}})
	ts.StartTLS()
	t.Cleanup(ts.Close)
	return ts, seen, pool
}

// devBuildDo sends one GET with header and returns the status and what the
// route saw (ok false when nothing reached it).
func devBuildDo(t *testing.T, client *http.Client, target string, header http.Header, seen <-chan devBuildSeen) (int, devBuildSeen, bool) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, target, nil)
	require.NoError(t, err)
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := client.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	select {
	case s := <-seen:
		return resp.StatusCode, s, true
	default:
		return resp.StatusCode, devBuildSeen{}, false
	}
}

// devBuildDevice reads a device back.
func devBuildDevice(t *testing.T, f *pairFixture, id string) store.Device {
	t.Helper()
	d, err := store.DeviceByID(context.Background(), f.db, id)
	require.NoError(t, err)
	return d
}

// The relay's report of its build reaches a route only on a request its own
// certificate authenticated, and only once; a bearer request or a key device
// sending one has it removed. A served request records the builds it
// reported: the relay's on every relay request (none, when it named none),
// seam's wherever it is named, each in its recorded form and never as the
// header's text.
func TestDevBuildEdge_TheRelaysReportSurvivesOnlyUnderItsCredential(t *testing.T) {
	f := pairNewFixture(t, false)
	ts, seen, pool := devBuildServer(t, f, true)
	id := pairIdentity(t, "example-laptop")
	relayDev := f.pairRelayDevice(t, "example-laptop", id)
	relayClient := deviceClient(pool, id)

	h := judgeHeaders("1", "501", judgeChainHeader)
	h.Set(update.RelayBuildHeader, "0.12.3")
	h.Set(update.SeamBuildHeader, "0.12.1")
	status, s, ok := devBuildDo(t, relayClient, ts.URL+"/api/hooks/session-start", h, seen)
	require.Equal(t, http.StatusOK, status)
	require.True(t, ok)
	require.Equal(t, relayDev.ID, s.cred.DeviceID)
	require.Equal(t, []string{"0.12.3"}, s.relay, "the relay's own report reaches the route")
	require.Equal(t, "0.12.1", s.seam)
	d := devBuildDevice(t, f, relayDev.ID)
	require.Equal(t, "0.12.3", d.RelayBuild)
	require.Equal(t, "0.12.1", d.SeamBuild)
	require.NotNil(t, d.RelayBuildSeenAt)
	require.NotNil(t, d.SeamBuildSeenAt)

	// Within the minute nothing moves, whatever the request says.
	h.Set(update.RelayBuildHeader, "0.13.0")
	_, s, _ = devBuildDo(t, relayClient, ts.URL+"/api/mcp", h, seen)
	require.Equal(t, []string{"0.13.0"}, s.relay, "the route still reads this request's report")
	require.Equal(t, "0.12.3", devBuildDevice(t, f, relayDev.ID).RelayBuild, "the record waits out its minute")

	// A minute on, a relay naming its build twice names none: the route sees
	// none, and the record says so.
	f.pairAdvance(time.Minute)
	twice := judgeHeaders("1", "501", judgeChainHeader)
	twice[update.RelayBuildHeader] = []string{"0.12.3", "0.99.0"}
	_, s, _ = devBuildDo(t, relayClient, ts.URL+"/api/mcp", twice, seen)
	require.Empty(t, s.relay)
	d = devBuildDevice(t, f, relayDev.ID)
	require.Empty(t, d.RelayBuild, "a relay request that names no single build is a relay naming none")
	require.Equal(t, "0.12.1", d.SeamBuild, "seam's build is not on that request, and stays")

	// A source build's token, and text that names no release, are recorded as
	// source: the header's text is never kept.
	f.pairAdvance(time.Minute)
	odd := judgeHeaders("1", "501", judgeChainHeader)
	odd.Set(update.RelayBuildHeader, "0.12.3+source")
	odd.Set(update.SeamBuildHeader, "<b>0.12.9</b>")
	_, _, _ = devBuildDo(t, relayClient, ts.URL+"/api/hooks/user-prompt-submit", odd, seen)
	d = devBuildDevice(t, f, relayDev.ID)
	require.Equal(t, store.DeviceBuildSource, d.RelayBuild)
	require.Equal(t, store.DeviceBuildSource, d.SeamBuild)

	// A bearer request and a key device: the relay header is removed, unread,
	// by the edge itself (the second server has no guard behind it), and a
	// key device's seam build is recorded, with no relay build.
	keyDev, key := f.pairKeyDevice(t, "example-ci")
	bare, bareSeen, barePool := devBuildServer(t, f, false)
	for name, auth := range map[string]string{"the shared key": "Bearer shared-key", "a key device": "Bearer " + key} {
		for _, srv := range []struct {
			ts   *httptest.Server
			seen chan devBuildSeen
			pool *x509.CertPool
		}{{ts, seen, pool}, {bare, bareSeen, barePool}} {
			hh := http.Header{"Authorization": {auth}}
			hh.Set(update.RelayBuildHeader, "0.12.3")
			hh.Set(update.SeamBuildHeader, "0.12.2")
			status, s, ok := devBuildDo(t, deviceClient(srv.pool, nil), srv.ts.URL+"/api/hooks/session-start", hh, srv.seen)
			require.Equal(t, http.StatusOK, status, name)
			require.True(t, ok, name)
			require.Empty(t, s.relay, "%s: a relay build reaches a route only from a relay", name)
			require.Equal(t, "0.12.2", s.seam, "%s: seam's own header is left for the routes", name)
		}
	}
	k := devBuildDevice(t, f, keyDev.ID)
	require.Equal(t, "0.12.2", k.SeamBuild)
	require.Empty(t, k.RelayBuild)
	require.Nil(t, k.RelayBuildSeenAt, "a key device has no relay")

	// A refused relay credential: nothing reaches a route.
	_, err := f.svc.Revoke(context.Background(), relayDev.ID, store.DeviceByConsole)
	require.NoError(t, err)
	status, _, ok = devBuildDo(t, relayClient, ts.URL+"/api/mcp", h, seen)
	require.Equal(t, http.StatusUnauthorized, status)
	require.False(t, ok)
}

// RelayBuildGuard, on every listener the edge does not front (the peer_auth
// socket, TCP with pairing off): the header survives only on a request whose
// context carries a relay's Credential, whatever its spelling.
func TestDevBuildRelayBuildGuard(t *testing.T) {
	var got http.Header
	h := RelayBuildGuard(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.Header.Clone() }))
	serve := func(cred *Credential, header http.Header) http.Header {
		r := httptest.NewRequest(http.MethodPost, "/api/hooks/session-start", nil)
		for k, v := range header {
			r.Header[k] = v
		}
		if cred != nil {
			r = r.WithContext(WithCredential(r.Context(), *cred))
		}
		got = nil
		h.ServeHTTP(httptest.NewRecorder(), r)
		return got
	}
	planted := http.Header{update.RelayBuildHeader: {"0.12.3"}, "x-seamless-build-relay": {"0.12.4"},
		update.SeamBuildHeader: {"0.12.1"}}
	for name, cred := range map[string]*Credential{
		"no credential (the socket, a bearer request)": nil,
		"a key device": {DeviceID: "01KEY", Kind: KindKey, Name: "example-ci"},
	} {
		out := serve(cred, planted)
		for k := range out {
			require.False(t, strings.EqualFold(update.RelayBuildHeader, k), "%s: %s survived", name, k)
		}
		require.Equal(t, "0.12.1", out.Get(update.SeamBuildHeader), "%s: seam's header is not the guard's", name)
	}
	out := serve(&Credential{DeviceID: "01RELAY", Kind: KindRelay, Name: "example-laptop"},
		http.Header{update.RelayBuildHeader: {"0.12.3"}})
	require.Equal(t, []string{"0.12.3"}, out.Values(update.RelayBuildHeader), "a relay's request keeps its report")
}

// What the table records of a token: a release's version, source for any
// other value, nothing for none.
func TestDevBuildRecordedBuild(t *testing.T) {
	for token, want := range map[string]string{
		"": "", "  ": "", "0.12.3": "0.12.3", " 0.12.3 ": "0.12.3", "0.12.3+source": store.DeviceBuildSource,
		"0.0.0-dev+source": store.DeviceBuildSource, "v0.12.3": store.DeviceBuildSource, "0.12": store.DeviceBuildSource,
		"<script>": store.DeviceBuildSource,
	} {
		got := recordedBuild(token)
		require.Equal(t, want, got, "%q", token)
		require.True(t, store.ValidDeviceBuild(got), "%q", token)
	}
}

// A relay's own request that forwards no caller and names no build (its
// startup probe of /healthz, doctor's) reports nothing, so a relay that just
// started never reads as one of an earlier release; a forwarded request that
// names none does read so.
func TestDevBuildEdge_ARelaysOwnProbeReportsNothing(t *testing.T) {
	f := pairNewFixture(t, false)
	ts, seen, pool := devBuildServer(t, f, true)
	id := pairIdentity(t, "example-laptop")
	relayDev := f.pairRelayDevice(t, "example-laptop", id)
	relayClient := deviceClient(pool, id)

	status, _, ok := devBuildDo(t, relayClient, ts.URL+HealthPath, nil, seen)
	require.Equal(t, http.StatusOK, status)
	require.True(t, ok)
	require.Nil(t, devBuildDevice(t, f, relayDev.ID).RelayBuildSeenAt, "the relay's own probe reports no build")

	h := judgeHeaders("1", "501", judgeChainHeader)
	h.Set(update.RelayBuildHeader, "0.12.3")
	_, _, _ = devBuildDo(t, relayClient, ts.URL+"/api/mcp", h, seen)
	require.Equal(t, "0.12.3", devBuildDevice(t, f, relayDev.ID).RelayBuild)

	f.pairAdvance(time.Minute)
	_, _, _ = devBuildDo(t, relayClient, ts.URL+HealthPath, nil, seen)
	require.Equal(t, "0.12.3", devBuildDevice(t, f, relayDev.ID).RelayBuild, "a probe a minute on still reports nothing")

	_, _, _ = devBuildDo(t, relayClient, ts.URL+"/api/mcp", judgeHeaders("1", "501", judgeChainHeader), seen)
	d := devBuildDevice(t, f, relayDev.ID)
	require.Empty(t, d.RelayBuild, "a forwarded request that names no build is an earlier release's relay")
	require.NotNil(t, d.RelayBuildSeenAt)
}
