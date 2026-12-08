//go:build darwin || linux

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// wr6DoctorCatalog is the executor's catalog the doctor rows read.
const wr6DoctorCatalog = `{"type":"seamless.warrant-catalog/1","name":"example-deploy","executor":"example-deploy",
"description":"d","actions":[
{"name":"open_change","kind":"action","title":"t","description":"d","params":{"type":"object","additionalProperties":false,"properties":{}},
 "target":[],"objects":[],"preconditions":[],"tiers":["automatic","passkey","sshsig"],"batchable":true,"max_ttl_s":3600},
{"name":"deploy","kind":"action","title":"t","description":"d","params":{"type":"object","additionalProperties":false,"properties":{}},
 "target":[],"objects":[],"preconditions":[],"tiers":["passkey","sshsig"],"batchable":false,"max_ttl_s":3600},
{"name":"standing","kind":"scope","title":"t","description":"d","params":{"type":"object","additionalProperties":false,"properties":{}},
 "target":[],"objects":[],"preconditions":[],"tiers":["passkey"],"batchable":false,"max_ttl_s":172800,"renewal_grace_s":3600}]}`

// Doctor's peer_auth section renders the warrants block as serve would load
// it: the feature's state, each requester with its kind and uid, the executor
// resolved to its account, each catalog with its actions and requesters, each
// tier against the catalog, and the pinned keys -- and not one row fails.
func TestPeerAuthChecks_WarrantRows(t *testing.T) {
	l, cfg := newPALayout(t, "  restricted: [_example_agent]\n"+
		"features:\n  warrants: true\n"+
		"warrants:\n"+
		"  requesters:\n"+
		"    - account: _example_agent\n      catalogs: [example-deploy]\n"+
		"    - account: owner\n      catalogs: [example-deploy]\n      actions: [example-deploy/open_change]\n"+
		"  executors:\n"+
		"    - account: _example_executor\n      name: example-deploy\n      catalogs: [example-deploy]\n      cleared_for: [example-app]\n"+
		"  tiers:\n    example-deploy/open_change: automatic\n")
	ownerUID := uint32(os.Geteuid()) + 1000
	env := paTestEnv(l, ownerUID)
	base := env.resolve
	env.resolve = func(name string) (access.Account, error) {
		switch name {
		case "_example_agent":
			return access.Account{UID: 4702, Name: "_example_agent"}, nil
		case "_example_executor":
			return access.Account{UID: 4703, Name: "_example_executor"}, nil
		}
		return base(name)
	}
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = store.DeclareWarrantCatalog(ctx, db, store.WarrantCatalog{Hash: strings.Repeat("cd", 32), Name: "example-deploy",
		Executor: "example-deploy", Canonical: []byte(wr6DoctorCatalog)}, time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	require.NoError(t, err)

	var b strings.Builder
	for _, r := range peerAuthChecks(ctx, cfg, db, env) {
		if strings.HasPrefix(r.name, "warrants") {
			require.NotEqual(t, statusFail, r.status, "%s: %s", r.name, r.detail)
		}
		fmt.Fprintf(&b, "%s %s\n", r.name, r.detail)
	}
	out := b.String()
	for _, want := range []string{
		"warrants on: the warrant tools answer the requesters and executors below",
		"warrants.requesters _example_agent (restricted account, uid 4702) may request from [example-deploy]",
		fmt.Sprintf("warrants.requesters owner (the owner's own agents, uid %d) may request from [example-deploy], "+
			"actions [example-deploy/open_change] only", ownerUID),
		"warrants.executors example-deploy, account _example_executor (uid 4703); catalogs example-deploy: declared, version cdcdcdcdcdcd; " +
			"control none (it reads no project's tasks); cleared for [example-app]",
		"warrants.catalogs example-deploy (executor example-deploy): version cdcdcdcdcdcd, declared 2026-12-07 12:00 UTC; " +
			"actions open_change (automatic, passkey, sshsig; batchable), deploy (passkey, sshsig), standing (scope; passkey); " +
			"requested by [_example_agent, owner]",
		"warrants.tiers example-deploy/open_change: automatic, within its catalog's [automatic, passkey, sshsig]",
		"warrants.keys_export never exported, and no passkey is enrolled under localhost",
	} {
		require.Contains(t, out, want)
	}
}
