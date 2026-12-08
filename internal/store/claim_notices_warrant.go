package store

// Warrant notices (the warrants optional feature): a requester's session is
// told once, on its next prompt or Seamless tool call, when a warrant it
// filed was signed, declined, revoked, executed, refused, expired or
// superseded. They ride claim_notices with no migration of their own, as a
// cleared gate and a tell do (claim_notices.go's table):
//
//	reason        resource_kind  resource_id    resource_label    new_holder
//	<new state>   warrant        the warrant's  catalog/action    the replacement warrant ("" for none)
//
// The notice carries identifiers, a state and a time: never params, target
// values or the justification. It is recorded in the transaction that makes
// the change (recordWarrantNoticeTx), so it exists exactly when the change
// does.

import (
	"context"
	"database/sql"
	"time"

	"github.com/arctop/seamless/internal/access"
)

// ClaimResourceWarrant is the kind of a warrant notice: its resource id is
// the warrant's, its label "catalog/action", its reason the state the warrant
// moved to.
const ClaimResourceWarrant = "warrant"

// warrantNoticeStates are the states a requester is told of.
var warrantNoticeStates = []string{WarrantSigned, WarrantDeclined, WarrantRevoked, WarrantExecuted, WarrantRefused,
	WarrantExpired, WarrantSuperseded}

// warrantNoticeReason reports whether reason is a warrant notice's.
func warrantNoticeReason(reason string) bool {
	for _, s := range warrantNoticeStates {
		if s == reason {
			return true
		}
	}
	return false
}

// recordWarrantNoticeTx records the requester's notice for w's move from
// from to w.State, when it is a state the requester is told of and w names
// the session it was filed from. replacement is the warrant that superseded
// it, "" for none.
func recordWarrantNoticeTx(ctx context.Context, tx *sql.Tx, w Warrant, from, replacement string, now time.Time) error {
	if w.RequesterSession == "" || !warrantNoticeReason(w.State) || from == w.State {
		return nil
	}
	return RecordClaimNotice(ctx, tx, ClaimNotice{
		SessionID: w.RequesterSession, Kind: ClaimResourceWarrant, ResourceID: w.ID, Label: w.Catalog + "/" + w.Action,
		Project: w.Project, NewHolder: replacement, Reason: w.State, LostAt: now,
	})
}

// warrantText is a warrant notice as its requester reads it: which warrant,
// what happened and when, and how to read it now.
func (n ClaimNotice) warrantText() string {
	what := "Warrant " + n.ResourceID
	if n.Label != "" {
		what += " (" + n.Label + ")"
	}
	what += " " + n.where()
	at := access.Clock(n.LostAt)
	read := " Read it with warrant_list id=" + n.ResourceID + "."
	switch n.Reason {
	case WarrantSigned:
		return "Warrant signed: " + what + " was signed at " + at + "; its executor may claim it now." + read
	case WarrantDeclined:
		return "Warrant declined: the owner declined to sign " + what + " at " + at + ". File a new one only if the reason still stands." + read
	case WarrantRevoked:
		return "Warrant revoked: the owner revoked " + what + " at " + at + ", before any claim; it will not run." + read
	case WarrantExecuted:
		return "Warrant executed: its executor reports that " + what + " ran, at " + at + "." + read
	case WarrantRefused:
		return "Warrant refused: its executor refused " + what + " at " + at + "; the receipt says why." + read
	case WarrantExpired:
		return "Warrant expired: " + what + " expired at " + at + " unclaimed; file a new one if it is still needed." + read
	case WarrantSuperseded:
		if n.NewHolder != "" {
			return "Warrant superseded: " + what + " was replaced by warrant " + n.NewHolder + " at " + at +
				". Read the new one with warrant_list id=" + n.NewHolder + "."
		}
		return "Warrant superseded: " + what + " was superseded at " + at + " (its catalog changed); file a new one if it is still needed." + read
	}
	return "Warrant " + n.Reason + ": " + what + " at " + at + "." + read
}
