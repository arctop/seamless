//go:build darwin || linux

package main

import (
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/store"
)

// The relay's half of peerauth_edgebound_test.go: its rig
// (peerauth_relay_helpers_test.go) builds where relays run.

// Through a relay the same bound holds: the owner's lease read and a
// restricted account's reach that run out answer closed.
func TestRelayHandler_TheEdgesReadsShareItsBound(t *testing.T) {
	d := newRelayvDaemon(t)
	_, laptopID := d.pair(t, relayvLaptop)
	var seen []ebServed
	probe := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, _ := access.FromContext(r.Context())
		seen = append(seen, ebServed{reached: true, view: v, ctxErr: r.Context().Err()})
		w.WriteHeader(http.StatusOK)
	})
	var bounded bool
	wait := ebWaitOut(&bounded)
	leases := peerLeases{
		load: func(ctx context.Context, _ []string, _ time.Time) ([]access.Lease, error) {
			return nil, wait(ctx)
		},
		reach: func(ctx context.Context) (store.RestrictedReachStates, error) {
			return store.RestrictedReachStates{Open: []string{relayvOpen}}, wait(ctx)
		},
		bound: ebBound,
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cert, pool := deviceServerCert(t)
	ts := httptest.NewUnstartedServer(ownerHandler(d.policy, d.pairing.Edge(relayHandler(d.policy, leases, logger, probe))))
	ts.TLS = devices.WithRelayClientAuth(&tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}})
	ts.StartTLS()
	t.Cleanup(ts.Close)
	d.pool = pool
	get := func(caller relayvCaller) int {
		t.Helper()
		bounded = false
		req, err := http.NewRequest(http.MethodGet, ts.URL+"/console/?format=json", nil)
		require.NoError(t, err)
		for k, v := range caller.relay2Headers(relay2Named) {
			req.Header.Set(k, v)
		}
		resp, err := d.httpClient(laptopID).Do(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		return resp.StatusCode
	}

	require.Equal(t, http.StatusOK, get(relayvCallerA))
	require.True(t, bounded, "the owner's lease read runs under the edge's bound")
	require.Len(t, seen, 1)
	require.True(t, seen[0].view.Locked(relayvFin), "a lease read that runs out fails closed")
	require.Empty(t, seen[0].view.Leases())
	require.NoError(t, seen[0].ctxErr, "the route is served with the request's context")

	agent := relayvCaller{uid: relay2RestrictedUID, chain: []access.ProcessToken{relayvTok(2710)}}
	require.Equal(t, http.StatusServiceUnavailable, get(agent))
	require.True(t, bounded, "a restricted account's reach runs under the edge's bound")
	require.Len(t, seen, 1, "nothing reached a route")
}
