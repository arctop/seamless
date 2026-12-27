package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/console"
	"github.com/arctop/seamless/internal/hooks"
	"github.com/arctop/seamless/internal/ownerapi"
	"github.com/arctop/seamless/internal/push"
)

// apiMountMux is the daemon's real route table with the owner API as given:
// nil is the phones feature off.
func apiMountMux(t *testing.T, ownerAPI routeRegistrar) *http.ServeMux {
	t.Helper()
	svc, err := console.New(console.Config{})
	require.NoError(t, err)
	return daemonRoutes{
		healthz: http.NotFoundHandler(), mcp: http.NotFoundHandler(),
		a2a: http.NotFoundHandler(), agentCard: http.NotFoundHandler(),
		hooks:    hooks.NewHandler(hooks.Config{PlansDir: t.TempDir()}),
		console:  svc,
		ownerAPI: ownerAPI,
	}.mux()
}

// With the phones feature off no route of the owner API exists: every
// address under its prefix is answered exactly as a path nobody serves is,
// hello included, so a default install says nothing of the feature.
func TestOwnerAPIMount_OffIsAnUnknownPath(t *testing.T) {
	mux := apiMountMux(t, nil)
	ask := func(method, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec
	}
	for _, e := range ownerapi.Reference() {
		t.Run(e.Method+" "+e.Path, func(t *testing.T) {
			req := httptest.NewRequest(e.Method, e.Address(), nil)
			_, pattern := mux.Handler(req)
			require.Empty(t, pattern, "no route is registered")
			got, want := ask(e.Method, e.Address()), ask(e.Method, "/api/nobody/serves/this")
			require.Equal(t, http.StatusNotFound, got.Code)
			require.Equal(t, want.Code, got.Code)
			require.Equal(t, want.Body.String(), got.Body.String())
			require.Equal(t, want.Header(), got.Header())
		})
	}
	for _, path := range []string{ownerapi.Prefix, ownerapi.Prefix + "/", "/api/owner", "/api/owner/v2/hello"} {
		_, pattern := mux.Handler(httptest.NewRequest(http.MethodGet, path, nil))
		require.Empty(t, pattern, path)
	}
}

// The control: with the feature on, the same table routes the prefix to the
// owner API, and nothing else moved.
func TestOwnerAPIMount_OnRoutesThePrefix(t *testing.T) {
	svc, err := console.New(console.Config{})
	require.NoError(t, err)
	api, err := ownerapi.New(ownerapi.Config{Backend: svc})
	require.NoError(t, err)
	on, off := apiMountMux(t, api), apiMountMux(t, nil)
	for _, e := range ownerapi.Reference() {
		_, pattern := on.Handler(httptest.NewRequest(e.Method, e.Address(), nil))
		require.Equal(t, ownerapi.Prefix+"/", pattern, e.Path)
	}
	_, pattern := on.Handler(httptest.NewRequest(http.MethodGet, ownerapi.Prefix, nil))
	require.Equal(t, ownerapi.Prefix, pattern, "the bare prefix is answered here, with no redirect of the mux's")
	for _, path := range []string{"/", "/healthz", "/api/mcp", "/api/a2a", "/console/", "/api/owner", "/api/owner/v2/hello", "/api/hooks/session-start"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			req := httptest.NewRequest(method, path, nil)
			_, with := on.Handler(req)
			_, without := off.Handler(req)
			require.Equal(t, without, with, "%s %s", method, path)
		}
	}
	// Without the edge in front, the mounted handler answers nobody: this
	// table is also the Unix socket's.
	rec := httptest.NewRecorder()
	on.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, ownerapi.Prefix+"/needs", nil))
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.JSONEq(t, `{"error":"the owner API is served over TLS only","reason":"tls"}`, rec.Body.String())
}

// The two halves meet: with no pushes there is no owner API, and the address
// internal/push serves is the one the owner API hands it.
func TestOwnerAPIRoutes_FollowThePushes(t *testing.T) {
	api, err := ownerAPIRoutes(nil, nil, nil, pushQuiet())
	require.NoError(t, err)
	require.Nil(t, api, "a nil interface: daemonRoutes registers nothing")
	require.Equal(t, ownerapi.Prefix+"/push", push.Path)
}
