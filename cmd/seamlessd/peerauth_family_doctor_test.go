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

// Doctor's row for a family-shaped restricted entry (plan
// family-fences-board-warrants, FF3; FF1 section 4.2): the family and its
// level, the plain members it reaches now, the compartments it works in, what
// it controls, its open list and its exclusions; a FAIL while family_fences
// is off. A family or a listed slug that does not stand as the entry says only
// warns, since each fails closed. The startup log carries every key.
func TestPeerAuthChecks_FamilyShapeRows(t *testing.T) {
	l, cfg := newPALayout(t, `  restricted:
    - account: _example_agent
      family: example-co
      compartments: [example-co-vault, example-co-web]
      exclude: [example-co-docs]
      open: [example-tracker, example-ledger]
    - account: _example_dispatch
      family: example-co
      control: [example-co-safe, example-ledger, example-co-app]
      tighten: true
    - account: _example_lost
      family: example-nowhere
    - account: _example_mixed
      only: [example-co-app, example-tracker]
`)
	env := paTestEnv(l, uint32(os.Geteuid())+1000)
	base := env.resolve
	uids := map[string]uint32{"_example_agent": 4802, "_example_dispatch": 4803, "_example_lost": 4804, "_example_mixed": 4805}
	env.resolve = func(name string) (access.Account, error) {
		if uid, ok := uids[name]; ok {
			return access.Account{UID: uid, Name: name}, nil
		}
		return base(name)
	}
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for slug, iso := range map[string]core.Isolation{"example-co-app": core.IsolationOpen, "example-co-web": core.IsolationOpen,
		"example-co-docs": core.IsolationOpen, "example-co-vault": core.IsolationConfidential,
		"example-co-safe": core.IsolationSealed, "example-tracker": core.IsolationOpen, "example-ledger": core.IsolationConfidential} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		require.NoError(t, store.SetProjectIsolation(ctx, db, slug, iso))
	}
	fence := store.FamilyChange{Kind: store.FamilyChangeFence, Family: "example-co", Level: core.IsolationConfidential,
		Members: []string{"example-co-app", "example-co-web", "example-co-docs", "example-co-vault", "example-co-safe"}}
	p, err := store.PreviewFamilyChange(ctx, db, fence, time.Now())
	require.NoError(t, err)
	_, err = store.ApplyFamilyChange(ctx, db, fence, store.FamilyDecision{Hash: p.Hash, Proof: store.FamilyProofConfirm,
		DecidedBy: store.FamilyDecidedByOwner}, time.Now())
	require.NoError(t, err)

	report := func() string {
		var b strings.Builder
		for _, r := range peerAuthChecks(ctx, cfg, db, env) {
			fmt.Fprintf(&b, "%v %s %s\n", r.status, r.name, r.detail)
		}
		return b.String()
	}
	row := func(status checkStatus, detail string) string {
		return fmt.Sprintf("%v peer_auth.restricted %s", status, detail)
	}
	tail := "its writes are labeled with its name, and its constraints, conventions, protocols and stages wait for the owner's promotion"
	agentRow := "_example_agent (uid 4802): restricted, family example-co (confidential) -- the socket only; reads and writes " +
		"its plain members that are not locked (now [example-co-app, example-co-web]); compartments (content) [example-co-vault, " +
		"example-co-web] (now [example-co-vault]); control (task metadata only) none; open [example-ledger, example-tracker] " +
		"(now [example-tracker]); excludes [example-co-docs]; reads global; each agent tree writes only where everything it " +
		"read is cleared; " + tail

	// family_fences off: each family row FAILs, saying the entry reaches nothing.
	out := report()
	require.Contains(t, out, row(statusFail, agentRow+" -- family_fences is off, so this entry reaches nothing"))
	require.Contains(t, out, "turn it on in the console (Settings > Features) or remove the entry")

	cfg.Features.FamilyFences = true
	out = report()
	require.Contains(t, out, row(statusOK, agentRow+"\n"))
	require.Contains(t, out, row(statusOK, "_example_dispatch (uid 4803): restricted, family example-co (confidential) -- the "+
		"socket only; reads and writes its plain members that are not locked (now [example-co-app, example-co-docs, "+
		"example-co-web]); compartments (content) none; control (task metadata only) [example-co-app, example-co-safe, "+
		"example-ledger] (now [example-co-safe, example-ledger]); open none; excludes none; reads global; each agent tree "+
		"writes only where everything it read is cleared; may confirm the family's pure tightenings (family_change), never a "+
		"release; "+tail))
	require.Contains(t, out, row(statusOK, "_example_lost (uid 4804): restricted, family example-nowhere (not fenced)"))

	for _, warn := range []string{
		`peer_auth.restricted _example_lost names family "example-nowhere", which is not a fenced family`,
		`peer_auth.restricted _example_agent names project "example-co-web" under compartments, which is not a compartment of family example-co now`,
		`peer_auth.restricted _example_agent names project "example-ledger" under open, which is confidential now`,
		`peer_auth.restricted _example_dispatch names project "example-co-app" under control, which is neither a compartment`,
	} {
		require.Contains(t, out, row(statusWarn, warn))
	}
	// A fenced family's plain member presents the family's level, so an only
	// list of several projects does not reach it, whatever its own isolation.
	require.Contains(t, out, row(statusWarn, `peer_auth.restricted _example_mixed names project "example-co-app" under only `+
		`beside other projects, and it is a member of fenced family example-co, presenting confidential`))
	require.NotContains(t, out, `"example-tracker" under only`, "an open project outside the family is reached")
	require.Contains(t, out, row(statusOK, "_example_mixed (uid 4805): restricted, only [example-co-app, example-tracker]"))
	require.Contains(t, out, "(now example-tracker (open))")
	require.NotContains(t, out, `"example-co-safe" under control`, "a compartment of the family is controlled")
	require.NotContains(t, out, `"example-ledger" under control`, "a standalone confidential project is controlled")
	require.Contains(t, out, "preflight passes: serve will start with the boundary up")

	// The startup log carries the new keys beside the old.
	rt, err := preparePeerAuth(cfg, env)
	require.NoError(t, err)
	var b strings.Builder
	rt.logPolicy(slog.New(slog.NewTextHandler(&b, nil)))
	log := b.String()
	require.Contains(t, log, "user=_example_agent uid=4802 exclude=example-co-docs family=example-co "+
		"compartments=example-co-vault,example-co-web open=example-ledger,example-tracker tighten=false")
	require.Contains(t, log, "user=_example_dispatch uid=4803 family=example-co control=example-co-app,example-co-safe,example-ledger "+
		"tighten=true")
	require.Contains(t, log, "user=_example_lost uid=4804 family=example-nowhere tighten=false")
}
