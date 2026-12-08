package store

// Scope warrants' renewal chains (WR5; design note WR1 section 6). A scope
// warrant names its chain -- the chain's first warrant, its own id for the
// first -- and a renewal names the warrant it renews. The rules a race could
// break live here, each inside one transaction:
//
//   - a renewal renews the newest signed warrant of its chain, which is
//     signed or expired (never revoked), and a chain has at most one renewal
//     waiting for the owner (InsertRenewal, ReplaceRenewal);
//   - signing a renewal supersedes the warrant it renews in the same
//     transaction, and is refused when that warrant was revoked meanwhile
//     (supersedeRenewedTx, from SignWarrants).
//
// The chain's newest signed warrant, its validity and the console's chain list
// are the domain's reading of WarrantChain (internal/warrants renewal.go).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// WarrantKindScope is a scope warrant's kind (the canonical object's kind
// field): in force while valid, renewed, never claimed.
const WarrantKindScope = "scope"

// Transition reasons of a renewal chain.
const (
	// WarrantReasonRenewal is a renewal's first transition.
	WarrantReasonRenewal = "renewal"
	// WarrantReasonRenewed supersedes the warrant a signed renewal renews.
	WarrantReasonRenewed = "renewed"
	// WarrantReasonRefreshed supersedes a renewal whose bytes were made
	// again just before the owner signed, so its expiry runs from the
	// signature (and its digest note's hash is the body the owner read).
	WarrantReasonRefreshed = "renewal_refreshed"
)

// ErrWarrantRenewal is a renewal the chain's state refuses: the warrant it
// names is not the chain's newest signed one, was revoked, or a renewal of
// the chain already waits for the owner. The message says which.
var ErrWarrantRenewal = errors.New("store: the warrant cannot be renewed")

// WarrantChainLink is one warrant of a chain, and whether it was ever signed.
type WarrantChainLink struct {
	Warrant
	// Signed says a proof signed it at some point: its state is signed now,
	// or it moved on from signed (superseded by a renewal, expired, revoked).
	Signed bool
}

// WarrantChain lists the warrants of chain, oldest first, each with whether it
// was ever signed. An unknown chain is an empty list.
func WarrantChain(ctx context.Context, db *sql.DB, chain string) ([]WarrantChainLink, error) {
	return warrantChainTx(ctx, db, chain)
}

func warrantChainTx(ctx context.Context, q warrantQueryer, chain string) ([]WarrantChainLink, error) {
	if chain == "" {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT `+warrantCols+`, EXISTS (SELECT 1 FROM warrant_transitions t
		WHERE t.warrant = warrants.id AND t.to_state = ?) FROM warrants WHERE chain = ? ORDER BY created_at, id`,
		WarrantSigned, chain)
	if err != nil {
		return nil, fmt.Errorf("store.WarrantChain: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []WarrantChainLink
	for rows.Next() {
		var signed int
		w, err := scanWarrant(func(dest ...any) error { return rows.Scan(append(dest, &signed)...) })
		if err != nil {
			return nil, fmt.Errorf("store.WarrantChain: %w", err)
		}
		out = append(out, WarrantChainLink{Warrant: w, Signed: signed != 0})
	}
	return out, rows.Err()
}

// NewestSigned is the chain's newest warrant that was ever signed, false when
// none was.
func NewestSigned(chain []WarrantChainLink) (WarrantChainLink, bool) {
	for i := len(chain) - 1; i >= 0; i-- {
		if chain[i].Signed {
			return chain[i], true
		}
	}
	return WarrantChainLink{}, false
}

// PendingRenewal is the renewal of the chain that waits for the owner
// (requested), false when none does.
func PendingRenewal(chain []WarrantChainLink) (Warrant, bool) {
	for i := len(chain) - 1; i >= 0; i-- {
		if w := chain[i].Warrant; w.Renews != "" && w.State == WarrantRequested {
			return w, true
		}
	}
	return Warrant{}, false
}

// checkRenewableTx holds w, a new renewal, to its chain's rules: the warrant
// it renews is a scope warrant of the same chain, catalog, action and
// audience, the chain's newest signed warrant, and signed or expired; and no
// renewal of the chain other than replacing waits for the owner.
func checkRenewableTx(ctx context.Context, tx *sql.Tx, w Warrant, replacing string) error {
	if w.Kind != WarrantKindScope || w.Renews == "" || w.Chain == "" {
		return fmt.Errorf("%w: a renewal is a scope warrant naming its chain and the warrant it renews", ErrWarrantRenewal)
	}
	prev, ok, err := warrantByIDTx(ctx, tx, w.Renews)
	if err != nil {
		return err
	}
	switch {
	case !ok:
		return fmt.Errorf("%w: %s", ErrWarrantNotFound, w.Renews)
	case prev.Kind != WarrantKindScope || prev.Chain != w.Chain:
		return fmt.Errorf("%w: warrant %s is not of chain %s", ErrWarrantRenewal, prev.ID, w.Chain)
	case prev.Catalog != w.Catalog || prev.Action != w.Action || prev.Executor != w.Executor:
		return fmt.Errorf("%w: a renewal keeps the catalog, action and audience of the warrant it renews (%s/%s for %s)",
			ErrWarrantRenewal, prev.Catalog, prev.Action, prev.Executor)
	}
	chain, err := warrantChainTx(ctx, tx, w.Chain)
	if err != nil {
		return err
	}
	newest, signed := NewestSigned(chain)
	switch {
	case !signed:
		return fmt.Errorf("%w: chain %s has no signed warrant yet; change the waiting one instead (replaces)", ErrWarrantRenewal, w.Chain)
	case newest.State == WarrantRevoked:
		return fmt.Errorf("%w: the owner revoked warrant %s, the newest signed one of chain %s: a revoked chain stays revoked; "+
			"file a new scope warrant", ErrWarrantRenewal, newest.ID, w.Chain)
	case newest.ID != prev.ID:
		return fmt.Errorf("%w: warrant %s is not the newest signed warrant of chain %s (%s is): renew that one", ErrWarrantRenewal,
			prev.ID, w.Chain, newest.ID)
	case prev.State != WarrantSigned && prev.State != WarrantExpired:
		return fmt.Errorf("%w: warrant %s is %s: only a signed or expired scope warrant is renewed", ErrWarrantRenewal, prev.ID, prev.State)
	}
	if pending, ok := PendingRenewal(chain); ok && pending.ID != replacing {
		if pending.FiledByConsole() {
			return fmt.Errorf("%w: warrant %s, the owner's renewal from the console, already renews chain %s and waits for "+
				"the owner's decision; no requester changes it, so the chain is renewed again once it is signed or declined",
				ErrWarrantRenewal, pending.ID, w.Chain)
		}
		return fmt.Errorf("%w: warrant %s already renews chain %s and waits for the owner; change it with replaces=%s", ErrWarrantRenewal,
			pending.ID, w.Chain, pending.ID)
	}
	return nil
}

// InsertRenewal records w, a new requested renewal, after checking its chain
// (checkRenewableTx), in one transaction: nothing is written when it is
// refused (ErrWarrantRenewal, ErrWarrantNotFound).
func InsertRenewal(ctx context.Context, db *sql.DB, w Warrant, by WarrantActor) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store.InsertRenewal: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := checkRenewableTx(ctx, tx, w, ""); err != nil {
		return err
	}
	if err := insertWarrantTx(ctx, tx, w, by, WarrantReasonRenewal); err != nil {
		return err
	}
	return tx.Commit()
}

// ReplaceRenewal is ReplaceWarrant for a renewal: w replaces old, a renewal
// still requested, after checking the chain as InsertRenewal does (old aside
// as the one waiting renewal). reason is WarrantReasonChanged (a requester's
// change) or WarrantReasonRefreshed (the bytes made again before signing).
func ReplaceRenewal(ctx context.Context, db *sql.DB, old string, w Warrant, by WarrantActor, reason string) (Warrant, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Warrant{}, fmt.Errorf("store.ReplaceRenewal: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := checkRenewableTx(ctx, tx, w, old); err != nil {
		return Warrant{}, err
	}
	w.ReissueOf = old
	if err := insertWarrantTx(ctx, tx, w, by, reason); err != nil {
		return Warrant{}, err
	}
	prev, err := transitionTx(ctx, tx, old, []string{WarrantRequested}, WarrantSuperseded, w.CreatedAt, by, reason, w.ID)
	if err != nil {
		return Warrant{}, err
	}
	if err := tx.Commit(); err != nil {
		return Warrant{}, fmt.Errorf("store.ReplaceRenewal: commit: %w", err)
	}
	return prev, nil
}

// supersedeRenewedTx is the second half of signing renewal w, inside the
// signature's transaction: the warrant it renews moves from signed to
// superseded (its requester told, with w as the replacement), or stays
// expired. Any other state -- the owner revoked it meanwhile -- refuses the
// signature (ErrWarrantState), so a revoked chain is never signed back into
// force.
func supersedeRenewedTx(ctx context.Context, tx *sql.Tx, w Warrant, at time.Time, by WarrantActor) error {
	if w.Renews == "" {
		return nil
	}
	prev, ok, err := warrantByIDTx(ctx, tx, w.Renews)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: %s, which warrant %s renews", ErrWarrantNotFound, w.Renews, w.ID)
	}
	switch prev.State {
	case WarrantExpired:
		return nil
	case WarrantSigned:
		_, err := transitionTx(ctx, tx, prev.ID, []string{WarrantSigned}, WarrantSuperseded, at, by, WarrantReasonRenewed, w.ID)
		return err
	}
	return fmt.Errorf("%w: warrant %s, which warrant %s renews, is %s: a renewal is signed only while the warrant it renews "+
		"is signed or expired", ErrWarrantState, prev.ID, w.ID, prev.State)
}

// ExpiredWarrant is a warrant ExpireWarrantsFrom settled, and the state it
// expired from (requested or signed).
type ExpiredWarrant struct {
	Warrant
	From string
}

// ExpireWarrantsFrom is ExpireWarrants answering, beside each warrant, the
// state it left: the warrant.expired event's from.
func ExpireWarrantsFrom(ctx context.Context, db *sql.DB, now time.Time) ([]ExpiredWarrant, error) {
	ids, err := warrantIDs(ctx, db, `SELECT id FROM warrants WHERE state IN (?, ?) AND claimed_by = '' AND expires_at <= ?`,
		WarrantRequested, WarrantSigned, core.FormatTime(now))
	if err != nil {
		return nil, fmt.Errorf("store.ExpireWarrants: %w", err)
	}
	var out []ExpiredWarrant
	for _, id := range ids {
		e, ok, err := expireOne(ctx, db, id, now)
		if err != nil {
			return out, err
		}
		if ok {
			out = append(out, e)
		}
	}
	return out, nil
}

// expireOne moves warrant id to expired, false when it moved meanwhile
// (signed, claimed or settled by someone else).
func expireOne(ctx context.Context, db *sql.DB, id string, now time.Time) (ExpiredWarrant, bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return ExpiredWarrant{}, false, fmt.Errorf("store.ExpireWarrants: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	before, ok, err := warrantByIDTx(ctx, tx, id)
	if err != nil || !ok {
		return ExpiredWarrant{}, false, err
	}
	from := []string{WarrantRequested, WarrantSigned}
	if !slices.Contains(from, before.State) || before.ClaimedBy != "" || now.Before(before.ExpiresAt) {
		return ExpiredWarrant{}, false, nil
	}
	w, err := transitionTx(ctx, tx, id, from, WarrantExpired, now, WarrantActor{Kind: WarrantBySeamless}, WarrantReasonExpired, "")
	if errors.Is(err, ErrWarrantState) {
		return ExpiredWarrant{}, false, nil
	}
	if err != nil {
		return ExpiredWarrant{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return ExpiredWarrant{}, false, fmt.Errorf("store.ExpireWarrants: commit: %w", err)
	}
	return ExpiredWarrant{Warrant: w, From: before.State}, true, nil
}
