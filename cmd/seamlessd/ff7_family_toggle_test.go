package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The family_fences switch as the socket reads it (plan
// family-fences-board-warrants, FF7): the console's stored override is read
// on every request, so turning the feature on in Settings gives a
// family-shaped restricted account its reach at its next request, and turning
// it off again takes all of it away (fail closed) -- while the fence itself,
// which never reads the switch, keeps holding, and a bare entry's reach is
// the same in every state.
func TestPeerHandler_FamilyFencesToggleLive(t *testing.T) {
	const boot = "0d6b3c1e-7f2a-4b8e-9c13-5a7e2f4d6b80"
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	storetest.FenceFamily(t, db, "example-co", core.IsolationConfidential, map[string]core.Isolation{
		"example-co-app": core.IsolationOpen, "example-co-vault": core.IsolationConfidential})
	_, err = store.EnsureProject(ctx, db, "example-tracker", "example-tracker")
	require.NoError(t, err)

	uids := map[string]uint32{"owner": 501, "_example_agent": 4902, "_example_bare": 4904}
	policy, err := access.New(config.PeerAuth{Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: "_example_agent", Family: "example-co", Compartments: []string{"example-co-vault"}, Open: []string{"example-tracker"}},
		{Account: "_example_bare"},
	}}, func(name string) (access.Account, error) { return access.Account{UID: uids[name], Name: name}, nil })
	require.NoError(t, err)
	// serve's own leases: the file's base off, the console's override on top.
	leases := storeLeasesWith(db, config.Features{})
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	hops := []access.ChainHop{{Token: access.ProcessToken{PID: 300, Version: 3000, Boot: boot}, Name: "seam"},
		{Token: access.ProcessToken{PID: 200, Version: 2000, Boot: boot}, Name: "claude"}}
	reach := func(uid uint32) []string {
		t.Helper()
		var got access.View
		h := peerHandler(policy, leases, discard, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			v, ok := access.FromContext(r.Context())
			require.True(t, ok)
			got = v
		}))
		cred := peerCred{uid: uid, chain: func() ([]access.ChainHop, error) { return hops, nil }}
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req = req.WithContext(context.WithValue(req.Context(), peerCredKey{}, cred))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		var out []string
		for _, slug := range []string{"example-co-app", "example-co-vault", "example-tracker"} {
			if got.Visible(slug) {
				out = append(out, slug)
			}
		}
		return out
	}
	held := func() bool {
		t.Helper()
		ok, err := store.CanRead(ctx, db, "example-tracker", "example-co-app")
		require.NoError(t, err)
		return !ok
	}

	require.Empty(t, reach(4902), "off: a family-shaped entry reaches nothing")
	require.Equal(t, []string{"example-tracker"}, reach(4904))
	require.True(t, held(), "the fence holds with the switch off")

	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{FamilyFences: true}))
	require.Equal(t, []string{"example-co-app", "example-co-vault", "example-tracker"}, reach(4902),
		"on in the console: the next request reaches the family")
	require.Equal(t, []string{"example-tracker"}, reach(4904), "a bare entry never reaches a fenced family's member")
	require.True(t, held())

	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{}))
	require.Empty(t, reach(4902), "off again: nothing, at the next request")
	require.Equal(t, []string{"example-tracker"}, reach(4904))
	require.True(t, held(), "and the fence still holds")
}
