package main

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// ff7Report renders familyDoctorChecks as doctor prints its rows, one a line.
func ff7Report(t *testing.T, cfg config.Config, d doctorDB) string {
	t.Helper()
	var b strings.Builder
	for _, r := range familyDoctorChecks(context.Background(), cfg, d) {
		fmt.Fprintf(&b, "%v %s %s\n", r.status, r.name, r.detail)
	}
	return b.String()
}

// ff7DoctorDB is a fresh, current database as doctor opens it.
func ff7DoctorDB(t *testing.T) (*sql.DB, doctorDB) {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db, doctorDB{handle: db, current: db}
}

// Doctor's families rows (plan family-fences-board-warrants, FF7): nothing
// while the switch is off and no family is fenced; with it on and none, a
// pointer to the family page; then a row per fenced family -- level, plain
// members, compartments with their levels, open standing flows -- a warning
// while fences hold with the switch off, a warning while access requests are
// off (isolation.requests off and the switch off), an INFO while the switch
// turns them on (FF7b, owner decision F10), and the proof a release takes.
func TestFamilyDoctorChecks_Rows(t *testing.T) {
	ctx := context.Background()
	db, d := ff7DoctorDB(t)
	cfg := config.Defaults()
	line := func(status checkStatus, detail string) string {
		return fmt.Sprintf("%v %s %s", status, familiesCheckName, detail)
	}

	require.Empty(t, ff7Report(t, cfg, d), "off with no fenced family: no row")
	require.Empty(t, ff7Report(t, cfg, doctorDB{why: "no database yet"}), "off and no database: no row")

	cfg.Features.FamilyFences = true
	out := ff7Report(t, cfg, d)
	require.Contains(t, out, line(statusInfo, "family_fences is on and no family is fenced yet: fence one on the console's "+
		"family page (/console/families)"))
	require.Contains(t, out, line(statusInfo, "isolation.requests is off in the config and turned on by family_fences: while "+
		"the switch is on, each conversation is judged by everything it read, and a refusal at a fence asks you instead; "+
		"turning it off returns access requests to the config's value\n"))
	require.NotContains(t, out, fmt.Sprintf("%v %s isolation.requests is off:", statusWarn, familiesCheckName))
	require.Contains(t, out, line(statusInfo, "without peer_auth a release (a change that lets content reach a place it "+
		"could not before) and the approval of proposed tasks take your confirm on the console"))
	require.Equal(t, []check{{statusInfo, familiesCheckName, "skipped: the database is at schema v1, behind this binary's v2"}},
		familyDoctorChecks(ctx, cfg, doctorDB{handle: db, why: "the database is at schema v1, behind this binary's v2"}),
		"a schema behind this binary's: on, the row says it was skipped")

	storetest.FenceFamily(t, db, "example-co", core.IsolationConfidential, map[string]core.Isolation{
		"example-app": core.IsolationOpen, "example-web": core.IsolationOpen,
		"example-vault": core.IsolationConfidential, "example-safe": core.IsolationSealed})
	storetest.FenceFamily(t, db, "example-lab", core.IsolationSealed, map[string]core.Isolation{"example-bench": core.IsolationOpen})
	_, err := store.EnsureProject(ctx, db, "example-tracker", "example-tracker")
	require.NoError(t, err)
	storetest.FamilyChange(t, db, store.FamilyChange{Kind: store.FamilyChangeFlowAdd, Family: "example-co",
		Project: "example-tracker", Kinds: []string{"task", "note"}})
	flows, err := store.FamilyFlows(ctx, db, "example-co")
	require.NoError(t, err)
	require.Len(t, flows, 1)

	out = ff7Report(t, cfg, d)
	require.Contains(t, out, line(statusOK, "example-co (confidential): plain members [example-app, example-web]; "+
		"compartments [example-safe (sealed), example-vault (confidential)]; standing flows into example-tracker for note, "+
		"task (flow "+flows[0].ID+")\n"))
	require.Contains(t, out, line(statusOK, "example-lab (sealed): plain members [example-bench]; compartments none; "+
		"no standing flows\n"))
	require.NotContains(t, out, "no family is fenced yet")
	require.NotContains(t, out, "family_fences is off")

	// Off while the fences hold: a warning, never a failure.
	cfg.Features.FamilyFences = false
	out = ff7Report(t, cfg, d)
	require.Contains(t, out, line(statusWarn, "family_fences is off and 2 fenced families still hold: their fences keep "+
		"holding, the family page shows them read-only, and nothing changes them until it is on again (the console's "+
		"Settings > Features)"))
	require.Contains(t, out, "example-co (confidential)", "the families still show")
	require.NotContains(t, out, fmt.Sprintf("%v %s", statusFail, familiesCheckName))
	// And with it off, access requests are the config's: off, so the
	// binding warning is back, naming both ways to turn them on.
	require.Contains(t, out, line(statusWarn, "isolation.requests is off: the fences judge the session each call is bound to"))
	require.Contains(t, out, "turn family_fences or isolation.requests on so each conversation is judged by everything it read")
	require.NotContains(t, out, "turned on by family_fences")

	// The console's stored override is what serve reads: on there, on here,
	// and access requests with it.
	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{FamilyFences: true}))
	out = ff7Report(t, cfg, d)
	require.NotContains(t, out, "family_fences is off")
	require.Contains(t, out, "turned on by family_fences")
	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{}))

	// isolation.requests on: no row about the binding, in either state.
	cfg.Features.FamilyFences = true
	cfg.Isolation.Requests = true
	require.NotContains(t, ff7Report(t, cfg, d), "isolation.requests is off")
	cfg.Features.FamilyFences = false
	require.NotContains(t, ff7Report(t, cfg, d), "isolation.requests is off")
	cfg.Features.FamilyFences = true

	// Under peer_auth a release takes the owner's passkey: none enrolled warns.
	cfg.PeerAuth.Enabled = true
	out = ff7Report(t, cfg, d)
	require.Contains(t, out, line(statusWarn, "under peer_auth a release of a fenced family and the approval of proposed "+
		"tasks take your passkey, and no passkey is enrolled, so neither can be done until one is"))
	require.NotContains(t, out, "without peer_auth")
	k, err := passkeytest.ES256Key(exportSeed("ff7 doctor"))
	require.NoError(t, err)
	cose, err := k.COSEKey()
	require.NoError(t, err)
	rpID, _ := cfg.RelyingParty()
	enrollTestApprover(t, db, store.ApproverCredential{Kind: store.ApproverPasskey, CredentialID: exportSeed("ff7 credential")[:16],
		PublicKey: cose, Alg: k.Alg, Name: "example-key", UserHandle: exportSeed("owner")[:16], RPID: rpID}, time.Now())
	require.Contains(t, ff7Report(t, cfg, d), line(statusOK, "under peer_auth a release of a fenced family and the approval "+
		"of proposed tasks take your passkey (1 passkey enrolled), from the browser you sign in to the console with, on the "+
		"passkey origin; pure tightenings take a confirm"))
}
