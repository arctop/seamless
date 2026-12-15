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

// Doctor's row for a family-shaped entry's converse list: each project with
// its level now, or why no conversation can be asked into it (missing, open,
// a plain member of the account's own family), a warning for each of those,
// and none for a sealed or locked one, which a conversation crosses into by
// the owner's own opening. The startup log adds converse=.
func TestPeerAuthChecks_ConverseRow(t *testing.T) {
	l, cfg := newPALayout(t, `  force_locked: [example-legal]
  restricted:
    - account: _example_talker
      family: example-co
      converse: [example-co-vault, example-co-safe, example-co-app, example-tracker, example-legal, example-gone]
`)
	cfg.Features.FamilyFences = true
	env := paTestEnv(l, uint32(os.Geteuid())+1000)
	base := env.resolve
	env.resolve = func(name string) (access.Account, error) {
		if name == "_example_talker" {
			return access.Account{UID: 4807, Name: name}, nil
		}
		return base(name)
	}
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for slug, iso := range map[string]core.Isolation{"example-co-app": core.IsolationOpen,
		"example-co-vault": core.IsolationConfidential, "example-co-safe": core.IsolationSealed,
		"example-tracker": core.IsolationOpen, "example-legal": core.IsolationConfidential} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
		if iso != core.IsolationOpen {
			require.NoError(t, store.SetProjectIsolation(ctx, db, slug, iso))
		}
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
	require.Contains(t, out, "; converse [example-co-app (never: a plain member of family example-co, the account's "+
		"own unit), example-co-safe (sealed), example-co-vault (confidential), example-gone (missing), example-legal "+
		"(confidential), example-tracker (never: open (converse reaches a confidential or sealed project))] -- a board "+
		"conversation with a session of your own account there, opened by you each time (a passkey or seam approve), at "+
		"most 2h, with no release, and nothing else of the project; the tab that talked stays confined to it;")
	warn := func(text string) string {
		return fmt.Sprintf("%v peer_auth.restricted peer_auth.restricted _example_talker names project %s", statusWarn, text)
	}
	require.Contains(t, out, warn(`"example-co-app" under converse, which is a plain member of family example-co, the `+
		`account's own unit now: no conversation can be asked into it`))
	require.Contains(t, out, warn(`"example-tracker" under converse, which is open (converse reaches a confidential or `+
		`sealed project) now: no conversation can be asked into it`))
	require.Contains(t, out, warn(`"example-gone" under converse, which does not exist`))
	for _, fine := range []string{"example-co-vault", "example-co-safe", "example-legal"} {
		require.NotContains(t, out, `"`+fine+`" under converse`, "%s is asked into", fine)
	}

	rt, err := preparePeerAuth(cfg, env)
	require.NoError(t, err)
	var log strings.Builder
	rt.logPolicy(slog.New(slog.NewTextHandler(&log, nil)))
	require.Contains(t, log.String(), "user=_example_talker uid=4807 family=example-co "+
		"converse=example-co-app,example-co-safe,example-co-vault,example-gone,example-legal,example-tracker tighten=false")
}
