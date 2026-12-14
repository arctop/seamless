package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// RestoredAccess counts what ResetRestoredAccess ended.
type RestoredAccess struct {
	Leases, Unlocks, Grants int64
	// SignIns are console sign-ins with a passkey, and Enrollments the
	// passkeys that were waiting for the owner's approval (migration 041).
	SignIns, Enrollments int64
	// Conversations are the board conversations that were open or waiting
	// for the owner (migration 076): a restore ends them (reason reset).
	Conversations int64
}

// Total is how many permissions were ended in all.
func (r RestoredAccess) Total() int64 {
	return r.Leases + r.Unlocks + r.Grants + r.SignIns + r.Enrollments + r.Conversations
}

// ResetRestoredAccess ends every live permission a restored database brings
// back: an agent tree's access leases, a browser's console unlocks (and every
// pending unlock, passkey or terminal), the read grants, a browser's console
// sign-ins and the passkeys waiting for approval. A snapshot holds them
// as they stood when it was taken, including ones revoked since, so a restore
// that kept them would reopen what the owner had closed. It fails closed:
// locked projects' agents and browsers ask again.
//
// It leaves the history alone: a conversation's moves, the flows its
// approvals cleared and the provenance stamps of what it wrote (access_moves,
// access_flows and item_provenance, migration 039). None of them is a
// permission the owner can have closed since the snapshot -- no owner action
// ends one, and revocation and expiry never delete one -- so keeping them
// reopens nothing, while ending one would only shrink a conversation's label
// or strip a stamp: the one direction a restore must never move. Ended grants
// stay too, as revoked rows, so what they confined and implied survives.
//
// Both restores call it: seamlessd import (internal/archive), on a database it
// has migrated forward, and an update rollback that puts the pre-update
// database back (cmd/seamlessd), on one it opened without migrating. The
// rollback's snapshot may predate the access tables, so a table the database
// does not have is skipped, not an error.
func ResetRestoredAccess(ctx context.Context, db *sql.DB, now time.Time) (RestoredAccess, error) {
	const op = "store.ResetRestoredAccess"
	var got RestoredAccess
	steps := []struct {
		table string
		n     *int64
		end   func() (int64, error)
	}{
		{"access_leases", &got.Leases, func() (int64, error) {
			return RevokeAllAccessLeases(ctx, db, LeaseRevokedReset, now)
		}},
		{"console_unlocks", &got.Unlocks, func() (int64, error) {
			return EndAllConsoleUnlocks(ctx, db, ConsoleUnlockEndReset, now)
		}},
		{"access_grants", &got.Grants, func() (int64, error) {
			return RevokeAllAccessGrants(ctx, db, LeaseRevokedReset, now)
		}},
		{"console_signins", &got.SignIns, func() (int64, error) {
			return EndAllConsoleSignIns(ctx, db, SignInEndReset, now)
		}},
		{"passkey_enrollments", &got.Enrollments, func() (int64, error) {
			return EndAllPasskeyEnrollments(ctx, db, SignInEndReset, now)
		}},
		{"board_conversations", &got.Conversations, func() (int64, error) {
			return EndAllBoardConversations(ctx, db, BoardConversationEndReset, now)
		}},
	}
	for _, s := range steps {
		ok, err := tableExists(ctx, db, s.table)
		if err != nil {
			return got, fmt.Errorf("%s: %w", op, err)
		}
		if !ok {
			continue
		}
		n, err := s.end()
		if err != nil {
			return got, fmt.Errorf("%s: %w", op, err)
		}
		*s.n = n
	}
	return got, nil
}

// tableExists reports whether the database has a table named name.
func tableExists(ctx context.Context, db *sql.DB, name string) (bool, error) {
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n); err != nil {
		return false, fmt.Errorf("look for table %s: %w", name, err)
	}
	return n > 0, nil
}
