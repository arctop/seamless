package store

// Tab grants (plan dispatcher-hub, DA-T3; migration 075): the owner's grant
// of one compartment, or standalone fenced project, to one agent tab of a
// family-shaped restricted account. Its request and its grant are a grant's
// rows (kind grant, keyed on the tab's agent process), marked with the account
// (AccessApproval.Account, AccessGrant.Account). The access layer judges them
// on every request (access.View.WithTabGrants, access.JudgeConversation), so a
// row here is never trusted on its own.
//
// A tab grant ends at the tab's SessionEnd (RevokeAccessGrantsForSession,
// reason session_ended) or at its expiry, never extended. An expiry the owner
// did not cut short is recorded once as access.expired (TabExpiredEvent): by
// the gardener's sweep (ExpireTabGrants) or at the first judgment after the
// end (MarkTabGrantExpired), whichever comes first. The marker is
// access_grants.expiry_recorded_at, set in one guarded UPDATE, so two
// recorders racing for one grant record it once.

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// TabGrantsFor returns every tab grant any of processKeys holds -- live,
// expired and revoked alike, newest first, at most maxGrantRows -- for the
// transport to judge (access.View.WithTabGrants) and to find the ones whose
// end passed unrecorded. With no key it returns none. It reads through the
// read pool (readHandle): the socket's edge asks it for a family-shaped
// account's request before any route runs.
func TabGrantsFor(ctx context.Context, db *sql.DB, processKeys []string) ([]AccessGrant, error) {
	var keys []any
	for _, k := range processKeys {
		if k != "" {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	rows, err := readHandle(db).QueryContext(ctx, `SELECT `+grantCols+` FROM access_grants
		WHERE account <> '' AND process_key IN (`+placeholders(len(keys))+`)
		ORDER BY granted_at DESC, id DESC LIMIT `+fmt.Sprint(maxGrantRows), keys...)
	if err != nil {
		return nil, fmt.Errorf("store.TabGrantsFor: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out, err := scanGrants(rows)
	if err != nil {
		return nil, fmt.Errorf("store.TabGrantsFor: %w", err)
	}
	return out, nil
}

// TabGrantExpiryDue reports whether g is a tab grant whose end passed at now
// with no revocation and no access.expired recorded yet.
func TabGrantExpiryDue(g AccessGrant, now time.Time) bool {
	return g.Account != "" && g.RevokedAt == nil && g.ExpiryRecordedAt == nil && !g.ExpiresAt.After(now)
}

// MarkTabGrantExpired records at now that access.expired is being recorded
// for tab grant id, when its end passed with no revocation and none was
// recorded yet: marked is true for the one caller that set the marker, which
// then records the event, and false for every other (a grant still live,
// revoked, not a tab grant, or already marked).
func MarkTabGrantExpired(ctx context.Context, db *sql.DB, id string, now time.Time) (marked bool, err error) {
	now = now.UTC()
	res, err := db.ExecContext(ctx, `UPDATE access_grants SET expiry_recorded_at = ?
		WHERE id = ? AND account <> '' AND revoked_at IS NULL AND expiry_recorded_at IS NULL AND expires_at <= ?`,
		core.FormatTime(now), id, core.FormatTime(now))
	if err != nil {
		return false, fmt.Errorf("store.MarkTabGrantExpired: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store.MarkTabGrantExpired: %w", err)
	}
	return n == 1, nil
}

// ExpireTabGrants marks, at now, every tab grant whose end passed with no
// revocation and no access.expired recorded (MarkTabGrantExpired), and
// returns the ones this call marked, oldest end first: the gardener's sweep
// records an access.expired event for each.
func ExpireTabGrants(ctx context.Context, db *sql.DB, now time.Time) ([]AccessGrant, error) {
	due, err := dueTabGrants(ctx, db, now)
	if err != nil {
		return nil, fmt.Errorf("store.ExpireTabGrants: %w", err)
	}
	var out []AccessGrant
	for _, g := range due {
		marked, err := MarkTabGrantExpired(ctx, db, g.ID, now)
		if err != nil {
			return out, fmt.Errorf("store.ExpireTabGrants: %w", err)
		}
		if marked {
			out = append(out, g)
		}
	}
	return out, nil
}

// dueTabGrants reads the tab grants whose end passed at now unrevoked and
// unrecorded, its rows closed before the caller marks any of them.
func dueTabGrants(ctx context.Context, db *sql.DB, now time.Time) ([]AccessGrant, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+grantCols+` FROM access_grants
		WHERE account <> '' AND revoked_at IS NULL AND expiry_recorded_at IS NULL AND expires_at <= ?
		ORDER BY expires_at, id LIMIT `+fmt.Sprint(maxGrantRows), core.FormatTime(now.UTC()))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanGrants(rows)
}

// TabExpiredEvent is the access.expired event for tab grant g, whose end
// passed with no revocation: the request (item_id), the tab's session, the
// project, and the grant, the account and when it ended. It carries no
// content: the feed frames it as metadata.
func TabExpiredEvent(g AccessGrant) core.Event {
	return core.Event{Kind: core.EventAccessExpired, ItemID: g.ApprovalID, SessionID: g.SessionID, ProjectSlug: g.Project,
		Payload: map[string]any{"grant": g.ID, "account": g.Account, "ended_at": core.FormatTime(g.ExpiresAt.UTC())}}
}
