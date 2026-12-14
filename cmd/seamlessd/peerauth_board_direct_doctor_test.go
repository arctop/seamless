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

// Doctor's row for a family-shaped entry that sets board_direct (plan
// dispatcher-hub, DA-T5) says so, and an entry without it reads as before; the
// startup log adds board_direct=true to the one entry that sets it.
func TestPeerAuthChecks_BoardDirectRow(t *testing.T) {
	l, cfg := newPALayout(t, `  restricted:
    - account: _example_hub
      family: example-co
      board_direct: true
    - account: _example_member
      family: example-co
`)
	cfg.Features.FamilyFences = true
	env := paTestEnv(l, uint32(os.Geteuid())+1000)
	base := env.resolve
	uids := map[string]uint32{"_example_hub": 4810, "_example_member": 4811}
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
	for _, slug := range []string{"example-co-app", "example-co-web"} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	fence := store.FamilyChange{Kind: store.FamilyChangeFence, Family: "example-co", Level: core.IsolationConfidential,
		Members: []string{"example-co-app", "example-co-web"}}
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
	tail := "its writes are labeled with its name, and its constraints, conventions, protocols and stages wait for the owner's promotion"
	row := func(account string, uid int, extra string) string {
		return fmt.Sprintf("%v peer_auth.restricted %s (uid %d): restricted, family example-co (confidential) -- the socket "+
			"only; reads and writes its plain members that are not locked (now [example-co-app, example-co-web]); "+
			"compartments (content) none; control (task metadata only) none; open none; excludes none; reads global; each "+
			"agent tree writes only where everything it read is cleared%s; %s\n", statusOK, account, uid, extra, tail)
	}
	require.Contains(t, out, row("_example_hub", 4810, "; board_direct: its sessions and any account's address each other "+
		"by name on the message board while both work in plain members of family example-co, each message still judged by "+
		"the board's edge"))
	require.Contains(t, out, row("_example_member", 4811, ""), "an entry without board_direct reads as before")

	rt, err := preparePeerAuth(cfg, env)
	require.NoError(t, err)
	var log strings.Builder
	rt.logPolicy(slog.New(slog.NewTextHandler(&log, nil)))
	require.Contains(t, log.String(), "user=_example_hub uid=4810 family=example-co tighten=false board_direct=true\n")
	require.Contains(t, log.String(), "user=_example_member uid=4811 family=example-co tighten=false\n")
}
