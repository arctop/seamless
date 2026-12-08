package warrants

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/warrant"
)

// R5: whether a requested warrant reaches its executor before a signature is
// the clearance rule (access.Grants.ClearsExecutor) -- the conversation's
// label cleared into executor:<name> for kind warrant, cleared_for read as
// standing flows into it -- for a conversation the request carries judged,
// or one its session's project alone describes.
func TestDefaultCleared_IsTheClearanceRule(t *testing.T) {
	r := newRig(t)
	storetest.FenceFamily(t, r.db, "example-co", core.IsolationConfidential, map[string]core.Isolation{
		"example-co-app": core.IsolationOpen, "example-co-web": core.IsolationOpen, "example-co-vault": core.IsolationConfidential})
	cleared := DefaultCleared(r.db)
	exec := func(clearedFor ...string) config.WarrantExecutor {
		return config.WarrantExecutor{Account: rigExecAcct, Name: rigExecutor, Catalogs: []string{rigCatalog}, ClearedFor: clearedFor}
	}
	ctx := r.as(rigDispatcher)
	for _, tc := range []struct {
		name       string
		project    string
		clearedFor []string
		want       bool
	}{
		{"an open project holds nothing fenced", rigProject, nil, true},
		{"the global scope holds nothing fenced", "", nil, true},
		{"a fenced project its cleared_for lists", rigFenced, []string{rigFenced}, true},
		{"a fenced project its cleared_for does not list", rigFenced, []string{rigProject}, false},
		{"a plain member, its family listed", "example-co-app", []string{"family:example-co"}, true},
		{"a plain member, only its own slug listed", "example-co-app", []string{"example-co-app"}, false},
		{"a compartment, its slug and its family listed", "example-co-vault", []string{"example-co-vault", "family:example-co"}, true},
		{"a compartment, its family alone listed", "example-co-vault", []string{"family:example-co"}, false},
	} {
		got, err := cleared(ctx, exec(tc.clearedFor...), tc.project)
		require.NoError(t, err, tc.name)
		require.Equal(t, tc.want, got, tc.name)
	}

	// A conversation the request carries judged is judged by everything it
	// holds: here a fenced project read earlier, though its session's
	// project is open.
	topo := access.Topology{}
	judged := access.WithGrants(ctx, access.HeldGrants([]string{rigFenced}, topo))
	got, err := cleared(judged, exec(rigProject), rigProject)
	require.NoError(t, err)
	require.False(t, got, "an uncleared conversation waits for a signature")
	got, err = cleared(judged, exec(rigProject, rigFenced), rigProject)
	require.NoError(t, err)
	require.True(t, got)
	// ... and its session's fenced project joins what it holds.
	got, err = cleared(access.WithGrants(ctx, access.HeldGrants(nil, topo)), exec(rigProject), rigFenced)
	require.NoError(t, err)
	require.False(t, got)
}

// Through the service: a dispatcher in a plain member files an automatic
// action; with the family in cleared_for it runs unsigned, with only the
// member's slug it waits for a signature.
func TestRequest_ClearedByFamilyLabel(t *testing.T) {
	for _, tc := range []struct {
		clearedFor []string
		tier       string
	}{
		{[]string{"family:example-co"}, warrant.TierAutomatic},
		{[]string{"example-co-app"}, warrant.TierSigned},
	} {
		r := newRig(t, func(w *config.Warrants) { w.Executors[0].ClearedFor = tc.clearedFor })
		storetest.FenceFamily(t, r.db, "example-co", core.IsolationConfidential, map[string]core.Isolation{
			"example-co-app": core.IsolationOpen})
		req := r.createChange("from a plain member")
		req.SessionID = r.newSession(r.as(rigDispatcher), "example-co-app")
		res := r.request(req)
		require.Equal(t, tc.tier, res.Tier, tc.clearedFor)
		require.Equal(t, tc.tier == warrant.TierAutomatic, r.warrant(res.ID).Cleared, tc.clearedFor)
	}
}
