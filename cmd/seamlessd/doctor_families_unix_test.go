//go:build darwin || linux

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/relay"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The whole doctor prints the families rows in the server report, read from
// the data dir's database, and an install that never fenced a family prints
// none. The home, PATH and relay layout hold nothing, and the address is one
// nothing listens on.
func TestDoctor_ShowsFencedFamilies(t *testing.T) {
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	machine := doctorMachine{goos: runtime.GOOS, sharedConfig: defaultSharedConfigEnv(), peerAuth: defaultPeerAuthEnv(),
		relay: relayDoctorEnv{layout: relay.Layout{DataDir: filepath.Join(dir, "relay")}, env: relay.HostEnv()}}
	path := filepath.Join(dir, "seamless.yaml")
	base := "data_dir: " + dir + "\naddr: 127.0.0.1:1\nmcp:\n  api_key: k\n"
	require.NoError(t, os.WriteFile(path, []byte(base), 0o600))
	out, _ := drDoctorOutput(t, path, machine)
	require.Contains(t, out, "database:", "the report reached the database")
	require.NotContains(t, out, "families:", "no family fenced and the switch off: no families row")

	storetest.FenceFamily(t, db, "example-co", core.IsolationConfidential, map[string]core.Isolation{
		"example-app": core.IsolationOpen, "example-vault": core.IsolationConfidential})
	require.NoError(t, db.Close())
	require.NoError(t, os.WriteFile(path, []byte(base+"features:\n  family_fences: true\n"), 0o600))
	out, _ = drDoctorOutput(t, path, machine)
	require.Contains(t, out, "[ok  ] families: example-co (confidential): plain members [example-app]; compartments "+
		"[example-vault (confidential)]; no standing flows\n")
	require.Contains(t, out, "[info] families: isolation.requests is off in the config and turned on by family_fences")
	require.NotContains(t, out, "[warn] families: isolation.requests is off")
	require.Contains(t, out, fmt.Sprintf("[ok  ] mcp_tools: %d tools registered", mcp.LockedToolCount),
		"without peer_auth access_request is registered, listed only while access requests are on")
	require.Contains(t, out, "[info] families: without peer_auth a release")
}

// A relay's family-shaped restricted entry gets its own row, as this
// machine's does (familyReachRow): the family and its level, what it reaches
// now, its lists, and a FAIL while family_fences is off.
func TestPeerAuthChecks_RelayFamilyShapeRow(t *testing.T) {
	l, cfg := newPALayout(t, `  relays:
    example-laptop:
      owner_uid: 501
      restricted:
        _example_agent:
          uid: 520
          family: example-co
          compartments: [example-co-vault]
          open: [example-tracker]
          tighten: true
`)
	env := paTestEnv(l, uint32(os.Geteuid())+1000)
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	storetest.FenceFamily(t, db, "example-co", core.IsolationConfidential, map[string]core.Isolation{
		"example-co-app": core.IsolationOpen, "example-co-vault": core.IsolationConfidential})
	_, err = store.EnsureProject(ctx, db, "example-tracker", "example-tracker")
	require.NoError(t, err)

	report := func() string {
		var b strings.Builder
		for _, r := range peerAuthChecks(ctx, cfg, db, env) {
			fmt.Fprintf(&b, "%v %s %s\n", r.status, r.name, r.detail)
		}
		return b.String()
	}
	want := "_example_agent@example-laptop (uid 520 there): restricted, family example-co (confidential) -- through relay example-laptop " +
		"only; reads and writes its plain members that are not locked (now [example-co-app]); compartments (content) " +
		"[example-co-vault] (now [example-co-vault]); control (task metadata only) none; open [example-tracker] (now " +
		"[example-tracker]); excludes none; reads global; each agent tree writes only where everything it read is cleared; " +
		"may confirm the family's pure tightenings (family_change), never a release; its writes are labeled with its name, " +
		"and its constraints, conventions, protocols and stages wait for the owner's promotion"
	out := report()
	require.Contains(t, out, fmt.Sprintf("%v peer_auth.relays.restricted %s -- family_fences is off, so this entry reaches "+
		"nothing", statusFail, want))

	cfg.Features.FamilyFences = true
	require.Contains(t, report(), fmt.Sprintf("%v peer_auth.relays.restricted %s\n", statusOK, want))
}
