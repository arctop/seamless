package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// peerHandler for a tab grant (plan dispatcher-hub, DA-T3): the grant the
// owner gave one agent tab of a family-shaped account is drawn per request
// for the chain that holds it, reaches its compartment while it lives and
// for no other tree, and its end, passed unrevoked, is recorded as
// access.expired at the first judgment after it -- once, not again on the
// next request.
func TestPeerHandler_TabGrantReachAndExpiry(t *testing.T) {
	const boot = "6c2f1a3e-0b7d-4c55-9a51-3d8f00a1b2c3"
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for slug, iso := range map[string]core.Isolation{"example-co-app": core.IsolationOpen,
		"example-co-vault": core.IsolationConfidential} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		require.NoError(t, store.SetProjectIsolation(ctx, db, slug, iso))
	}
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	fence := store.FamilyChange{Kind: store.FamilyChangeFence, Family: "example-co", Level: core.IsolationConfidential,
		Members: []string{"example-co-app", "example-co-vault"}}
	p, err := store.PreviewFamilyChange(ctx, db, fence, now)
	require.NoError(t, err)
	_, err = store.ApplyFamilyChange(ctx, db, fence, store.FamilyDecision{Hash: p.Hash, Proof: store.FamilyProofConfirm,
		DecidedBy: store.FamilyDecidedByOwner}, now)
	require.NoError(t, err)
	policy, err := access.New(config.PeerAuth{Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: "_example_dispatch", Family: "example-co", Grantable: []string{"example-co-vault"}},
	}}, func(name string) (access.Account, error) {
		return access.Account{UID: map[string]uint32{"owner": 501, "_example_dispatch": 4803}[name], Name: name}, nil
	})
	require.NoError(t, err)

	agent := access.ProcessToken{PID: 200, Version: 2000, Boot: boot}
	other := access.ProcessToken{PID: 210, Version: 2100, Boot: boot}
	bridge := access.ProcessToken{PID: 300, Version: 3000, Boot: boot}
	a, err := store.CreateGrantRequest(ctx, db, store.GrantRequest{Project: "example-co-vault", From: "example-co-app",
		Lease: time.Hour, TTL: time.Hour, PeerUID: 4803, PeerPID: agent.PID, ProcessKey: agent.Key(), Program: "claude",
		SessionID: "01SESSAAAAAAAAAAAAAAAAAAAA", SessionName: "_example_dispatch:cc/tab-1", Access: store.GrantAccessWrite,
		Account: "_example_dispatch"}, now)
	require.NoError(t, err)
	g, err := store.GrantAccessApprove(ctx, db, a.ID, a.Challenge, "owner", time.Hour, store.GrantAccessWrite, now)
	require.NoError(t, err)

	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	rec := events.NewRecorder(db)
	clock := now.Add(time.Minute)
	leases := storeLeasesWith(db, config.Features{FamilyFences: true})
	leases.now = func() time.Time { return clock }
	leases.expired = tabExpiryRecorder(db, rec, discard)
	serve := func(agent access.ProcessToken) access.View {
		t.Helper()
		var got access.View
		h := peerHandler(policy, leases, discard, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			v, ok := access.FromContext(r.Context())
			require.True(t, ok)
			got = v
		}))
		hops := []access.ChainHop{{Token: bridge, Name: "seam"}, {Token: agent, Name: "claude"}}
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req = req.WithContext(context.WithValue(req.Context(), peerCredKey{},
			peerCred{uid: 4803, chain: func() ([]access.ChainHop, error) { return hops, nil }}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		return got
	}
	expired := func() []core.Event {
		t.Helper()
		evs, err := rec.ByKinds(ctx, []core.EventKind{core.EventAccessExpired}, "", "", 10)
		require.NoError(t, err)
		return evs
	}

	v := serve(agent)
	require.True(t, v.Visible("example-co-vault"))
	require.True(t, v.Writable("example-co-vault"))
	held := v.TabGrants()
	require.Len(t, held, 1)
	require.Equal(t, g.ID, held[0].ID)
	require.False(t, serve(other).Visible("example-co-vault"), "another tab of the account holds none of it")
	require.Empty(t, expired())

	clock = now.Add(61 * time.Minute)
	require.False(t, serve(agent).Visible("example-co-vault"), "the end passed: out of reach")
	got := expired()
	require.Len(t, got, 1)
	require.Equal(t, g.ApprovalID, got[0].ItemID)
	require.Equal(t, g.ID, got[0].Payload["grant"])
	serve(agent)
	serve(other)
	require.Len(t, expired(), 1, "recorded once, not again at the next judgment")
}
