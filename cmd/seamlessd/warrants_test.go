package main

import (
	"context"
	"fmt"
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
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

func wdResolve(name string) (access.Account, error) {
	accounts := map[string]access.Account{
		"owner":               {UID: 501, Name: "owner"},
		"_example_dispatcher": {UID: 502, Name: "_example_dispatcher"},
		"_example_executor":   {UID: 503, Name: "_example_executor"},
	}
	if a, ok := accounts[name]; ok {
		return a, nil
	}
	return access.Account{}, fmt.Errorf("unknown account %q", name)
}

func wdConfig() config.Config {
	cfg := config.Defaults()
	cfg.PeerAuth = config.PeerAuth{Enabled: true, Owner: "owner", Restricted: config.BareRestricted("_example_dispatcher")}
	cfg.Warrants.Requesters = []config.WarrantRequester{{Account: "_example_dispatcher", Catalogs: []string{"example-code-host"}}}
	cfg.Warrants.Executors = []config.WarrantExecutor{{Account: "_example_executor", Name: "example-code-host",
		Catalogs: []string{"example-code-host"}, ClearedFor: []string{"example-app"}, Control: []string{"example-app", "example-ledger"}}}
	cfg.Warrants.Tiers = map[string]string{
		"example-code-host/create_change": config.WarrantTierAutomatic,
		"example-code-host/merge_change":  config.WarrantTierAutomatic,
	}
	return cfg
}

// The socket's door admits a warrant executor to the MCP endpoint alone, a
// control list included: its task reads are MCP tools (FF5b).
func TestPeerHandler_ExecutorReachesMCPOnly(t *testing.T) {
	cfg := wdConfig()
	policy, err := access.New(cfg.PeerAuth, wdResolve)
	require.NoError(t, err)
	policy, err = policy.WithExecutors(cfg.Warrants.Executors, wdResolve)
	require.NoError(t, err)
	var reached []string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, _ := access.FromContext(r.Context())
		reached = append(reached, r.URL.Path+" "+v.Principal().Kind.String())
	})
	h := peerHandler(policy, peerLeases{}, slog.New(slog.NewTextHandler(io.Discard, nil)), next)
	for path, want := range map[string]int{"/api/mcp": http.StatusOK, "/console/": http.StatusForbidden,
		"/api/hooks/session-start": http.StatusForbidden, "/healthz": http.StatusForbidden} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req = req.WithContext(context.WithValue(req.Context(), peerCredKey{}, peerCred{uid: 503}))
		h.ServeHTTP(rec, req)
		require.Equal(t, want, rec.Code, path)
		if want == http.StatusForbidden {
			require.Contains(t, rec.Body.String(), "reaches /api/mcp only", path)
		}
	}
	require.Equal(t, []string{"/api/mcp executor"}, reached)
}

// doctor's warrants rows: none without a warrants block; with one, the
// requesters, the executor resolved, and each tier against the declared
// catalog's bound.
func TestWarrantChecks(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.Empty(t, warrantChecks(ctx, config.Defaults(), db, nil))

	cfg := wdConfig()
	policy, err := access.New(cfg.PeerAuth, wdResolve)
	require.NoError(t, err)
	policy, err = policy.WithExecutors(cfg.Warrants.Executors, wdResolve)
	require.NoError(t, err)
	rows := warrantChecks(ctx, cfg, db, policy)
	text := checksText(rows)
	require.Contains(t, text, "warrants: configured, but the feature is off")
	require.Contains(t, text, "warrants.requesters: _example_dispatcher may request from [example-code-host]")
	require.Contains(t, text, "example-code-host, account _example_executor (uid 503)")
	require.Contains(t, text, "[warn] warrants.executors: example-code-host, account _example_executor (uid 503)")
	require.Contains(t, text, "; control [example-app, example-ledger] (task metadata only), no project yet: example-app, "+
		"example-ledger; cleared for [example-app]")
	for _, slug := range []string{"example-app", "example-ledger"} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	require.Contains(t, checksText(warrantChecks(ctx, cfg, db, policy)),
		"; control [example-app, example-ledger] (task metadata only); cleared for [example-app]")
	require.Contains(t, text, "not declared yet")

	_, err = store.DeclareWarrantCatalog(ctx, db, store.WarrantCatalog{Hash: strings.Repeat("ab", 32), Name: "example-code-host",
		Executor: "example-code-host", Canonical: []byte(`{"type":"seamless.warrant-catalog/1","name":"example-code-host",
"executor":"example-code-host","description":"d","actions":[
{"name":"create_change","kind":"action","title":"t","description":"d","params":{"type":"object","additionalProperties":false,"properties":{}},
 "target":[],"objects":[],"preconditions":[],"tiers":["automatic","passkey"],"batchable":true,"max_ttl_s":3600},
{"name":"merge_change","kind":"action","title":"t","description":"d","params":{"type":"object","additionalProperties":false,"properties":{}},
 "target":[],"objects":[],"preconditions":[],"tiers":["passkey"],"batchable":false,"max_ttl_s":3600}]}`)}, time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	cfg.Features.Warrants = true
	text = checksText(warrantChecks(ctx, cfg, db, policy))
	require.Contains(t, text, "warrants: on")
	require.Contains(t, text, "example-code-host/create_change: automatic, within its catalog's [automatic, passkey]")
	require.Contains(t, text, "[warn] warrants.tiers: example-code-host/merge_change: automatic is beyond what its catalog allows")
	require.Contains(t, text, "declared, version abababababab")
}

// A peer_auth daemon registers the warrant tools; doctor counts them.
func TestMCPToolsCheck_CountsWarrantToolsUnderPeerAuth(t *testing.T) {
	c := mcpToolsCheck(context.Background(), config.Defaults(), nil)
	require.Equal(t, fmt.Sprintf("%d tools registered", mcp.ToolCount), c.detail)
	cfg := config.Defaults()
	cfg.PeerAuth.Enabled = true
	c = mcpToolsCheck(context.Background(), cfg, nil)
	require.Equal(t, statusOK, c.status)
	require.Equal(t, fmt.Sprintf("%d tools registered", mcp.ToolCountFor(false, true)), c.detail)
}

func checksText(rows []check) string {
	var b strings.Builder
	for _, r := range rows {
		label := "ok"
		switch r.status {
		case statusWarn:
			label = "warn"
		case statusFail:
			label = "fail"
		case statusInfo:
			label = "info"
		}
		fmt.Fprintf(&b, "[%s] %s: %s\n", label, r.name, r.detail)
	}
	return b.String()
}
