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
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// peerHandler for a family-shaped restricted account (plan
// family-fences-board-warrants, FF3): the reach is drawn per request from the
// projects' states and the fence topology, with the family_fences feature
// read live; the kernel's chain is attached, so the compartments and the open
// list are reached; without a chain only the plain members are; with the
// feature off nothing is. A bare entry's view carries no chain, as before.
func TestPeerHandler_FamilyShapedReach(t *testing.T) {
	const boot = "6c2f1a3e-0b7d-4c55-9a51-3d8f00a1b2c3"
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for slug, iso := range map[string]core.Isolation{"example-co-app": core.IsolationOpen,
		"example-co-vault": core.IsolationConfidential, "example-co-safe": core.IsolationSealed,
		"example-tracker": core.IsolationOpen, "example-ledger": core.IsolationConfidential} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		require.NoError(t, store.SetProjectIsolation(ctx, db, slug, iso))
	}
	fence := store.FamilyChange{Kind: store.FamilyChangeFence, Family: "example-co", Level: core.IsolationConfidential,
		Members: []string{"example-co-app", "example-co-vault", "example-co-safe"}}
	p, err := store.PreviewFamilyChange(ctx, db, fence, time.Now())
	require.NoError(t, err)
	_, err = store.ApplyFamilyChange(ctx, db, fence, store.FamilyDecision{Hash: p.Hash, Proof: store.FamilyProofConfirm,
		DecidedBy: store.FamilyDecidedByOwner}, time.Now())
	require.NoError(t, err)

	uids := map[string]uint32{"owner": 501, "_example_agent": 4802, "_example_dispatch": 4803, "_example_bare": 4804}
	resolve := func(name string) (access.Account, error) {
		return access.Account{UID: uids[name], Name: name}, nil
	}
	policy, err := access.New(config.PeerAuth{Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: "_example_agent", Family: "example-co", Compartments: []string{"example-co-vault"}, Open: []string{"example-tracker"}},
		{Account: "_example_dispatch", Family: "example-co", Control: []string{"example-co-safe", "example-ledger"}},
		{Account: "_example_bare"},
	}}, resolve)
	require.NoError(t, err)
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	serve := func(t *testing.T, leases peerLeases, cred peerCred) access.View {
		t.Helper()
		var got access.View
		h := peerHandler(policy, leases, discard, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			v, ok := access.FromContext(r.Context())
			require.True(t, ok)
			got = v
		}))
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req = req.WithContext(context.WithValue(req.Context(), peerCredKey{}, cred))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		return got
	}
	agent := access.ProcessToken{PID: 200, Version: 2000, Boot: boot}
	bridge := access.ProcessToken{PID: 300, Version: 3000, Boot: boot}
	hops := []access.ChainHop{{Token: bridge, Name: "seam"}, {Token: agent, Name: "claude"}}
	chained := func(uid uint32) peerCred {
		return peerCred{uid: uid, chain: func() ([]access.ChainHop, error) { return hops, nil }}
	}
	reachOf := func(v access.View) []string {
		var out []string
		for _, slug := range []string{"example-co-app", "example-co-vault", "example-co-safe", "example-tracker", "example-ledger"} {
			if v.Visible(slug) {
				require.True(t, v.Writable(slug), slug)
				out = append(out, slug)
			}
		}
		return out
	}

	on := storeLeasesWith(db, config.Features{FamilyFences: true})
	v := serve(t, on, chained(4802))
	require.Equal(t, access.Tokens(hops), v.Principal().Chain, "the chain holds the clearance")
	require.True(t, v.ChainHolds())
	require.Equal(t, []string{"example-co-app", "example-co-vault", "example-tracker"}, reachOf(v))

	v = serve(t, on, peerCred{uid: 4802})
	require.False(t, v.ChainHolds())
	require.Equal(t, []string{"example-co-app"}, reachOf(v), "without a chain: the plain members alone")

	v = serve(t, on, chained(4803))
	require.Equal(t, []string{"example-co-app"}, reachOf(v))
	require.Equal(t, []string{"example-co-safe", "example-ledger"}, v.Controlled())
	for _, slug := range []string{"example-co-safe", "example-ledger"} {
		require.True(t, v.Controls(slug), slug)
		require.False(t, v.Visible(slug), slug)
		require.False(t, v.Writable(slug), slug)
	}

	off := storeLeasesWith(db, config.Features{})
	v = serve(t, off, chained(4802))
	require.Empty(t, reachOf(v), "family_fences off: the entry reaches nothing")
	require.Empty(t, serve(t, off, chained(4803)).Controlled())

	v = serve(t, on, chained(4804))
	require.False(t, v.Principal().HasProcess, "a bare entry's view carries no chain, as before")
	require.Equal(t, []string{"example-tracker"}, reachOf(v), "a bare entry reaches open standalone projects only")
}
