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

// Doctor's row for a family-shaped entry with open_read (plan dispatcher-hub,
// DA-T1): "open (read only) [...]" with each project's state now -- read, or
// not reached and why -- a WARN for a slug that does not exist, is locked or
// is not open, and open_read= in the startup log. An entry without the key
// keeps the row and the log line it had.
func TestPeerAuthChecks_OpenReadRow(t *testing.T) {
	l, cfg := newPALayout(t, `  force_locked: [example-docs]
  restricted:
    - account: _example_dispatch
      family: example-co
      control: [example-ledger]
      open_read: [example-tracker, example-wiki, example-docs, example-gone]
      tighten: true
`)
	env := paTestEnv(l, uint32(os.Geteuid())+1000)
	base := env.resolve
	env.resolve = func(name string) (access.Account, error) {
		if name == "_example_dispatch" {
			return access.Account{UID: 4902, Name: name}, nil
		}
		return base(name)
	}
	cfg.Features.FamilyFences = true
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for slug, iso := range map[string]core.Isolation{"example-co-app": core.IsolationOpen, "example-tracker": core.IsolationOpen,
		"example-wiki": core.IsolationConfidential, "example-docs": core.IsolationConfidential, "example-ledger": core.IsolationConfidential} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		require.NoError(t, store.SetProjectIsolation(ctx, db, slug, iso))
	}
	fence := store.FamilyChange{Kind: store.FamilyChangeFence, Family: "example-co", Level: core.IsolationConfidential,
		Members: []string{"example-co-app"}}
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
	row := func(status checkStatus, detail string) string {
		return fmt.Sprintf("%v peer_auth.restricted %s", status, detail)
	}
	require.Contains(t, out, row(statusOK, "_example_dispatch (uid 4902): restricted, family example-co (confidential) -- "+
		"the socket only; reads and writes its plain members that are not locked (now [example-co-app]); compartments "+
		"(content) none; control (task metadata only) [example-ledger] (now [example-ledger]); open none; open (read only) "+
		"[example-docs, example-gone, example-tracker, example-wiki] (now example-docs (locked, not reached), example-gone "+
		"(does not exist, not reached), example-tracker (open), example-wiki (confidential, not reached)): reads them, "+
		"never writes them, and starts no session in them; excludes none; reads global;"))
	for _, warn := range []string{
		`peer_auth.restricted _example_dispatch names project "example-gone" under open_read, which does not exist`,
		`peer_auth.restricted _example_dispatch names project "example-docs" under open_read, which is locked`,
		`peer_auth.restricted _example_dispatch names project "example-wiki" under open_read, which is confidential now: ` +
			`the account reads an open_read list's projects only while they are open`,
	} {
		require.Contains(t, out, row(statusWarn, warn))
	}
	require.NotContains(t, out, `"example-tracker" under open_read`, "an open project is read")
	require.Contains(t, out, "preflight passes: serve will start with the boundary up")

	// Without a database the row names the list and checks no slug.
	b.Reset()
	for _, r := range peerAuthChecks(ctx, cfg, nil, env) {
		fmt.Fprintf(&b, "%v %s %s\n", r.status, r.name, r.detail)
	}
	require.Contains(t, b.String(), "; open none; open (read only) [example-docs, example-gone, example-tracker, example-wiki]: "+
		"reads them, never writes them, and starts no session in them; excludes none;")

	// The startup log carries open_read=.
	rt, err := preparePeerAuth(cfg, env)
	require.NoError(t, err)
	b.Reset()
	rt.logPolicy(slog.New(slog.NewTextHandler(&b, nil)))
	require.Contains(t, b.String(), "user=_example_dispatch uid=4902 family=example-co control=example-ledger "+
		"open_read=example-docs,example-gone,example-tracker,example-wiki tighten=true")
}
