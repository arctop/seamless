package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// access.reach_changed at serve's start: the first start records every
// non-empty control, converse and grantable list as the baseline, a start
// with the same lists records nothing, a changed list records one event, a
// relay's account is audited beside this computer's, and a record that fails
// leaves the stored lists alone so the next start records the change again.
func TestRecordReachChanges(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	rec := events.NewRecorder(db)
	uids := map[string]uint32{"owner": 501, "_example_dispatch": 541, "dispatch": 504}
	policy := func(converse []string) *access.Policy {
		t.Helper()
		p, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner",
			Restricted: []config.RestrictedAccount{{Account: "_example_dispatch", Family: "example-co",
				Control: []string{"example-co-vault"}, Converse: converse}},
			Relays: map[string]config.PeerRelay{"example-laptop": {OwnerUID: 501, Restricted: map[string]config.RelayRestricted{
				"dispatch": {UID: 504, Family: "example-co", Grantable: []string{"example-co-ledger"}}}}},
		}, func(name string) (access.Account, error) {
			if uid, ok := uids[name]; ok {
				return access.Account{UID: uid, Name: name}, nil
			}
			return access.Account{}, fmt.Errorf("unknown account %q", name)
		})
		require.NoError(t, err)
		return p
	}
	reached := func() []core.Event {
		t.Helper()
		evs, err := rec.ByKinds(ctx, []core.EventKind{core.EventAccessReachChanged}, "", "", 100)
		require.NoError(t, err)
		return evs
	}

	n, err := recordReachChanges(ctx, db, rec.Record, policy([]string{"example-safe"}))
	require.NoError(t, err)
	require.Equal(t, 3, n, "control and converse here, grantable on the relay")
	for _, e := range reached() {
		require.Equal(t, true, e.Payload["baseline"])
	}
	require.ElementsMatch(t, []string{"_example_dispatch", "_example_dispatch", "dispatch@example-laptop"},
		accountsOf(reached()))

	n, err = recordReachChanges(ctx, db, rec.Record, policy([]string{"example-safe"}))
	require.NoError(t, err)
	require.Zero(t, n, "the same lists")
	require.Len(t, reached(), 3)

	// A record that fails stores nothing: the next start records it.
	failing := func(context.Context, core.Event) (string, error) { return "", errors.New("disk full") }
	_, err = recordReachChanges(ctx, db, failing, policy([]string{"example-safe", "example-legal"}))
	require.Error(t, err)
	n, err = recordReachChanges(ctx, db, rec.Record, policy([]string{"example-safe", "example-legal"}))
	require.NoError(t, err)
	require.Equal(t, 1, n)
	var later []core.Event
	for _, e := range reached() {
		if _, ok := e.Payload["baseline"]; !ok {
			later = append(later, e)
		}
	}
	require.Len(t, later, 1, "the failed start recorded nothing")
	last := later[0]
	require.Equal(t, "converse", last.Payload["list"])
	require.ElementsMatch(t, []any{"example-safe"}, last.Payload["old"])
	require.ElementsMatch(t, []any{"example-legal", "example-safe"}, last.Payload["new"])

	// peer_auth off: no restricted account reaches anything.
	n, err = recordReachChanges(ctx, db, rec.Record, nil)
	require.NoError(t, err)
	require.Equal(t, 3, n)
	stored, had, err := store.RecordedReachLists(ctx, db)
	require.NoError(t, err)
	require.True(t, had)
	require.Empty(t, stored)
}

func accountsOf(evs []core.Event) []string {
	out := make([]string, 0, len(evs))
	for _, e := range evs {
		a, _ := e.Payload["entry_account"].(string)
		out = append(out, a)
	}
	return out
}
