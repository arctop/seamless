package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// reachListsOf is the restricted entries' audited lists (control, converse,
// grantable) as policy holds them: this computer's accounts and every mapped
// relay's. A nil policy (peer_auth off) has none: no restricted account
// reaches anything then.
func reachListsOf(policy *access.Policy) store.ReachLists {
	out := store.ReachLists{}
	if policy == nil {
		return out
	}
	add := func(e access.RestrictedEntry) {
		out[e.Account.Name] = map[string][]string{
			"control": e.Control, "converse": e.Converse, "grantable": e.Grantable,
		}
	}
	for _, e := range policy.RestrictedEntries() {
		add(e)
	}
	for _, name := range policy.Relays() {
		for _, e := range policy.RelayRestrictedEntries(name) {
			add(e)
		}
	}
	return store.NormalizeReachLists(out)
}

// recordReachChanges records access.reach_changed for every restricted
// entry's control, converse or grantable list that differs from the one the
// last serve start read, then stores this start's. The config is read once,
// at serve's start, so a start is when a list can change. The record comes
// first: when one fails, the lists stay as they were and the next start
// records the change again.
func recordReachChanges(ctx context.Context, db *sql.DB, record func(context.Context, core.Event) (string, error),
	policy *access.Policy) (int, error) {
	prev, had, err := store.RecordedReachLists(ctx, db)
	if err != nil {
		// A row that does not decode is no record: the lists as they stand
		// are recorded as a fresh baseline, and the row replaced.
		prev, had = store.ReachLists{}, false
	}
	cur := reachListsOf(policy)
	changes := store.ReachChanges(prev, cur, !had)
	for _, e := range changes {
		if _, err := record(ctx, e); err != nil {
			return 0, fmt.Errorf("record %s: %w", e.Kind, err)
		}
	}
	if had && len(changes) == 0 {
		return 0, nil
	}
	if err := store.SetRecordedReachLists(ctx, db, cur); err != nil {
		return len(changes), fmt.Errorf("store the lists: %w", err)
	}
	return len(changes), nil
}

// logReachChanges runs recordReachChanges at serve's start. A failure is
// logged, never fatal: the next start records the change.
func logReachChanges(ctx context.Context, db *sql.DB, record func(context.Context, core.Event) (string, error),
	policy *access.Policy, logger *slog.Logger) {
	n, err := recordReachChanges(ctx, db, record, policy)
	switch {
	case err != nil:
		logger.Error("peer_auth: record the restricted entries' list changes (access.reach_changed); the next start "+
			"records them again", "error", err)
	case n > 0:
		logger.Info("peer_auth: a restricted entry's control, converse or grantable list changed since the last start; "+
			"recorded as access.reach_changed", "changes", n)
	}
}
