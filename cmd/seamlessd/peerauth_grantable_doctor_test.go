//go:build darwin || linux

package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// Doctor's row for a family-shaped entry's grantable list (plan
// dispatcher-hub, DA-T3): each project with its state now -- a compartment, a
// standalone confidential project, locked where the grant opens the lock too
// -- and a warning for one no grant opens (missing, sealed, a plain member).
// The startup log adds grantable=.
func TestPeerAuthChecks_GrantableRow(t *testing.T) {
	l, cfg := newPALayout(t, `  force_locked: [example-legal]
  restricted:
    - account: _example_hub
      family: example-co
      grantable: [example-co-vault, example-co-safe, example-co-app, example-ledger, example-legal, example-gone]
`)
	cfg.Features.FamilyFences = true
	env := paTestEnv(l, uint32(os.Geteuid())+1000)
	base := env.resolve
	env.resolve = func(name string) (access.Account, error) {
		if name == "_example_hub" {
			return access.Account{UID: 4806, Name: name}, nil
		}
		return base(name)
	}
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for slug, iso := range map[string]core.Isolation{"example-co-app": core.IsolationOpen,
		"example-co-vault": core.IsolationConfidential, "example-co-safe": core.IsolationSealed,
		"example-ledger": core.IsolationConfidential, "example-legal": core.IsolationConfidential} {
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

	var b strings.Builder
	for _, r := range peerAuthChecks(ctx, cfg, db, env) {
		fmt.Fprintf(&b, "%v %s %s\n", r.status, r.name, r.detail)
	}
	out := b.String()
	require.Contains(t, out, "; grantable [example-co-app (never granted: a plain member of family example-co), "+
		"example-co-safe (never granted: sealed (a sealed project is reached only by its own sessions)), example-co-vault "+
		"(compartment), example-gone (missing), example-ledger (standalone confidential), example-legal (standalone "+
		"confidential, locked: the grant opens the lock too)] -- each reached, read and write, only by the owner's grant to "+
		"the one agent tab that asks (a passkey or seam approve), until that tab's session ends or the grant's end;")
	warn := func(text string) string {
		return fmt.Sprintf("%v peer_auth.restricted peer_auth.restricted _example_hub names project %s", statusWarn, text)
	}
	require.Contains(t, out, warn(`"example-co-safe" under grantable, which is sealed (a sealed project is reached only by its `+
		`own sessions) now: no grant opens it to the account's agents`))
	require.Contains(t, out, warn(`"example-co-app" under grantable, which is a plain member of family example-co now`))
	require.Contains(t, out, warn(`"example-gone" under grantable, which does not exist`))
	for _, fine := range []string{"example-co-vault", "example-ledger", "example-legal"} {
		require.NotContains(t, out, `"`+fine+`" under grantable`, "%s is granted", fine)
	}

	rt, err := preparePeerAuth(cfg, env)
	require.NoError(t, err)
	var log strings.Builder
	rt.logPolicy(slog.New(slog.NewTextHandler(&log, nil)))
	require.Contains(t, log.String(), "user=_example_hub uid=4806 family=example-co "+
		"grantable=example-co-app,example-co-safe,example-co-vault,example-gone,example-ledger,example-legal tighten=false")
}
