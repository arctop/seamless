package console

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The console as serve wires it (FF7b, owner decision F10): the read grants
// always built, isolation.requests off in the file, and access requests
// following the family_fences switch at the next request -- the Access
// requests page and the Privacy page's words -- with no restart.
func TestFF7bConsole_RequestsFollowFamilyFencesLive(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	rec := events.NewRecorder(db)
	cs, err := New(Config{DB: db, Events: rec, APIKey: testKey, Level: "advanced",
		Grants:     approval.NewGrants(approval.GrantsConfig{DB: db, Events: rec, LeaseCap: 8 * time.Hour}),
		Deployment: Deployment{PeerAuth: true, Owner: "alice", DaemonUser: "_seamless"}})
	require.NoError(t, err)
	mux := http.NewServeMux()
	cs.Register(mux)
	const on = "with access requests on an agent Seamless identifies asks you before it works in one"
	state := func(stage string, want bool) {
		t.Helper()
		access := getPeek(t, mux, "/console/access?format=json")
		privacy := getPeek(t, mux, "/console/settings?s=privacy")
		require.Equal(t, http.StatusOK, privacy.Code, stage)
		if want {
			require.Equal(t, http.StatusOK, access.Code, "%s: %s", stage, access.Body.String())
			require.Contains(t, privacy.Body.String(), on, stage)
			return
		}
		require.Equal(t, http.StatusNotFound, access.Code, "%s: %s", stage, access.Body.String())
		require.NotContains(t, privacy.Body.String(), on, stage)
	}

	state("off", false)
	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{FamilyFences: true}))
	state("family_fences on", true)
	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{}))
	state("off again", false)
}
