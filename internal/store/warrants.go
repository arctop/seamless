package store

// Warrants (migration 066; plan family-fences-board-warrants, design note WR1
// sections 3 and 10): the record of structured requests an agent files, the
// owner signs, and an executor outside Seamless verifies offline, claims once
// and carries out. This file is the record and nothing else: it stores what
// the warrants domain (internal/warrants) built and judged -- canonical
// bytes, hashes, proofs -- and keeps the lifecycle's rules where a race could
// break them, inside one transaction each:
//
//   - every state change is a compare-and-set on the state the caller saw,
//     plus an appended transition row (warrant_transitions), so two racers
//     never both move one warrant;
//   - a claim is final and single: claimed_by is set once, only on a
//     claimable warrant (signed, or requested at the automatic tier), only
//     for its audience, only before its expiry, and only when the caller's
//     hash equals the row's (ClaimWarrant);
//   - a receipt comes once, from the claimer (RecordWarrantReceipt);
//   - a proof moves a warrant to signed, never anything else (SignWarrants).
//
// The tables are append-only (the migration's triggers refuse DELETE and
// every UPDATE a lifecycle does not need), so a bug here fails loudly rather
// than rewriting history.
//
// The requester's session is told once, through a claim notice of resource
// kind warrant (claim_notices_warrant.go), on signed, declined, revoked,
// executed, refused, expired and superseded: recorded in the transaction that
// makes the change, as a lost claim's is.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// Warrant states (WR1 section 3).
const (
	WarrantRequested  = "requested"
	WarrantSigned     = "signed"
	WarrantClaimed    = "claimed"
	WarrantExecuted   = "executed"
	WarrantRefused    = "refused"
	WarrantDeclined   = "declined"
	WarrantWithdrawn  = "withdrawn"
	WarrantRevoked    = "revoked"
	WarrantExpired    = "expired"
	WarrantSuperseded = "superseded"
)

// WarrantStates lists every state, in lifecycle order.
var WarrantStates = []string{WarrantRequested, WarrantSigned, WarrantClaimed, WarrantExecuted, WarrantRefused,
	WarrantDeclined, WarrantWithdrawn, WarrantRevoked, WarrantExpired, WarrantSuperseded}

// WarrantFinal reports whether state is one no warrant ever leaves.
func WarrantFinal(state string) bool {
	switch state {
	case WarrantExecuted, WarrantRefused, WarrantDeclined, WarrantWithdrawn, WarrantRevoked, WarrantExpired, WarrantSuperseded:
		return true
	}
	return false
}

// The tiers a warrant row carries (the canonical object's tier field).
const (
	WarrantTierAutomatic = "automatic"
	WarrantTierSigned    = "signed"
)

// Who made a transition (warrant_transitions.by_kind).
const (
	WarrantByRequester = "requester"
	WarrantByOwner     = "owner"
	WarrantByExecutor  = "executor"
	WarrantBySeamless  = "seamless"
)

// Transition reason codes this layer writes; the domain writes others.
const (
	WarrantReasonRequested     = "requested"
	WarrantReasonChanged       = "changed"
	WarrantReasonTierSwitched  = "tier_switched"
	WarrantReasonCatalogChange = "catalog_changed"
	WarrantReasonExpired       = "expired"
	WarrantReasonProof         = "proof"
)

// Errors. Each wraps the cause in a sentence of its own at the surface.
var (
	ErrWarrantNotFound = errors.New("store: no such warrant")
	// ErrWarrantState: the warrant is not in a state the change leaves from
	// (someone else moved it first, or it was never there).
	ErrWarrantState = errors.New("store: the warrant is not in a state this change leaves from")
	// ErrWarrantHash: the hash a claim named is not the warrant's.
	ErrWarrantHash = errors.New("store: the hash does not match the warrant's")
	// ErrWarrantClaimed: the warrant was already claimed; a claim is final.
	ErrWarrantClaimed = errors.New("store: the warrant was already claimed")
	// ErrWarrantAudience: the warrant is addressed to another executor.
	ErrWarrantAudience = errors.New("store: the warrant is addressed to another executor")
	// ErrWarrantExpired: the warrant's expiry has passed.
	ErrWarrantExpired = errors.New("store: the warrant has expired")
	// ErrWarrantReceipt: a receipt already exists, or the caller is not the
	// claimer.
	ErrWarrantReceipt = errors.New("store: no receipt may be recorded for this warrant")
)

// Warrant is one warrants row.
type Warrant struct {
	ID        string
	Hash      string // lowercase hex SHA-256 of Canonical
	Canonical []byte
	Kind      string // action or scope
	Catalog   string
	Action    string
	Executor  string // the audience
	// CatalogHash is the catalog version the warrant was made against.
	CatalogHash string
	Tier        string // automatic or signed
	State       string
	// Project is the requesting session's home project ("" the global scope).
	Project string
	// RequesterAccount is the requester principal (owner, a restricted
	// account's label); RequesterSession the session it filed from.
	RequesterAccount string
	RequesterSession string
	Mission          string
	Chain, Renews    string
	// ReissueOf is the warrant this one replaced: a change while requested,
	// or a reissue after a tier switch.
	ReissueOf string
	// Batch is the batch whose signature signed it, "" otherwise.
	Batch string
	// Cleared says the executor's cleared_for covered the requesting
	// conversation when the warrant was filed: it may see the warrant before
	// a signature (prechecks), and run it unsigned at the automatic tier.
	Cleared   bool
	CreatedAt time.Time
	ExpiresAt time.Time
	UpdatedAt time.Time
	ClaimedBy string
	ClaimedAt *time.Time
	// Held is the label the requesting conversation held when the warrant
	// was filed (migration 074): its fenced projects and family labels,
	// sorted, none for a conversation that held nothing fenced. HeldRecorded
	// is false for a warrant filed before the column existed, whose label
	// was never recorded.
	Held         []string
	HeldRecorded bool
}

// Claimable reports whether the warrant may be claimed now: signed, or
// requested at the automatic tier from a conversation its executor is cleared
// for; unclaimed; not expired.
func (w Warrant) Claimable(now time.Time) bool {
	// A scope warrant is in force while valid and never claimed (WR5): its
	// executor reads it with the chain's validity read.
	if w.ClaimedBy != "" || !now.Before(w.ExpiresAt) || w.Kind == WarrantKindScope {
		return false
	}
	return w.State == WarrantSigned || (w.State == WarrantRequested && w.Tier == WarrantTierAutomatic && w.Cleared)
}

// NoReceipt reports the console's "no receipt" flag: claimed, past its
// expiry, and still no receipt.
func (w Warrant) NoReceipt(now time.Time) bool {
	return w.State == WarrantClaimed && !now.Before(w.ExpiresAt)
}

// AwaitsSignature reports whether the warrant waits for the owner's signature
// now: requested at the signed tier, not expired. It is the one predicate
// behind the console's Warrants queue, its sidebar badge, the Overview's
// warrant-signature item and the WARRANTS line of the owner's briefing.
func (w Warrant) AwaitsSignature(now time.Time) bool {
	return w.State == WarrantRequested && w.Tier == WarrantTierSigned && now.Before(w.ExpiresAt)
}

// FiledByConsole reports whether the owner filed w from the console (a
// renewal, warrants.RenewByOwner): the one way a warrant is filed with no
// requester session, since every requester files from a session of its own.
// No requester changes such a warrant; it waits for the owner's decision.
func (w Warrant) FiledByConsole() bool { return w.RequesterSession == "" }

// WarrantsAwaitingSignature lists the warrants waiting for the owner's
// signature now (AwaitsSignature), newest first, through db. On the console's
// filtered handle a locked project's are already absent; a caller on the main
// handle (the briefing) judges each one's project against its own view.
func WarrantsAwaitingSignature(ctx context.Context, db *sql.DB, now time.Time) ([]Warrant, error) {
	rows, err := ListWarrants(ctx, db, WarrantFilter{States: []string{WarrantRequested}, Limit: -1})
	if err != nil {
		return nil, err
	}
	out := rows[:0]
	for _, w := range rows {
		if w.AwaitsSignature(now) {
			out = append(out, w)
		}
	}
	return out, nil
}

// WarrantActor is who made a transition: by_kind (WarrantBy*) and by_id (an
// account, a session, an executor's name, a credential).
type WarrantActor struct {
	Kind, ID string
}

const warrantCols = `id, hash, canonical, kind, catalog, action, executor, catalog_hash, tier, state, project,
	requester_account, requester_session, mission, chain, renews, reissue_of, batch, cleared,
	created_at, expires_at, updated_at, claimed_by, claimed_at, held`

// queryer is the read subset of *sql.DB and *sql.Tx.
type warrantQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func scanWarrant(scan func(dest ...any) error) (Warrant, error) {
	var w Warrant
	var cleared int
	var created, expires, updated string
	var claimedAt sql.NullString
	var held string
	if err := scan(&w.ID, &w.Hash, &w.Canonical, &w.Kind, &w.Catalog, &w.Action, &w.Executor, &w.CatalogHash, &w.Tier,
		&w.State, &w.Project, &w.RequesterAccount, &w.RequesterSession, &w.Mission, &w.Chain, &w.Renews, &w.ReissueOf,
		&w.Batch, &cleared, &created, &expires, &updated, &w.ClaimedBy, &claimedAt, &held); err != nil {
		return Warrant{}, err
	}
	w.Cleared = cleared != 0
	if held != "" {
		if err := json.Unmarshal([]byte(held), &w.Held); err != nil {
			return Warrant{}, fmt.Errorf("warrant %s held: %w", w.ID, err)
		}
		w.HeldRecorded = true
	}
	var err error
	if w.CreatedAt, err = core.ParseTime(created); err != nil {
		return Warrant{}, err
	}
	if w.ExpiresAt, err = core.ParseTime(expires); err != nil {
		return Warrant{}, err
	}
	if w.UpdatedAt, err = core.ParseTime(updated); err != nil {
		return Warrant{}, err
	}
	if claimedAt.Valid && claimedAt.String != "" {
		t, err := core.ParseTime(claimedAt.String)
		if err != nil {
			return Warrant{}, err
		}
		w.ClaimedAt = &t
	}
	return w, nil
}

func warrantByIDTx(ctx context.Context, q warrantQueryer, id string) (Warrant, bool, error) {
	w, err := scanWarrant(q.QueryRowContext(ctx, `SELECT `+warrantCols+` FROM warrants WHERE id = ?`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Warrant{}, false, nil
	}
	if err != nil {
		return Warrant{}, false, fmt.Errorf("store.WarrantByID: %w", err)
	}
	return w, true, nil
}

// WarrantByID loads one warrant.
func WarrantByID(ctx context.Context, db *sql.DB, id string) (Warrant, bool, error) {
	return warrantByIDTx(ctx, db, id)
}

// WarrantByHash loads the warrant whose hash is hash.
func WarrantByHash(ctx context.Context, db *sql.DB, hash string) (Warrant, bool, error) {
	w, err := scanWarrant(db.QueryRowContext(ctx, `SELECT `+warrantCols+` FROM warrants WHERE hash = ?`, hash).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Warrant{}, false, nil
	}
	if err != nil {
		return Warrant{}, false, fmt.Errorf("store.WarrantByHash: %w", err)
	}
	return w, true, nil
}

// ListWarrants' page sizes.
const (
	DefaultWarrantList = 50
	MaxWarrantList     = 500
)

// WarrantFilter selects warrants for ListWarrants. Every set field narrows.
type WarrantFilter struct {
	ID               string
	RequesterAccount string
	Executor         string
	Catalog          string
	Chain            string
	// ScopeCatalogs widens RequesterAccount (WR5): besides its own, every
	// scope warrant of these catalogs, which every requester configured for
	// its action may read (and change until the owner signs or declines it).
	ScopeCatalogs []string
	States        []string
	// ClearedOnly keeps what an executor may see: the warrants its
	// cleared_for covered when they were filed, and every warrant the owner
	// signed (signed, claimed, executed, refused, revoked, or expired after
	// a signature). A request it was not cleared for that never got a
	// signature -- withdrawn, declined, superseded, expired unsigned -- it
	// never sees.
	ClearedOnly bool
	// Limit is the page size: 0 is DefaultWarrantList, at most
	// MaxWarrantList; negative is every match (Seamless's own sweeps).
	Limit int
}

// ListWarrants lists warrants, newest first.
func ListWarrants(ctx context.Context, db *sql.DB, f WarrantFilter) ([]Warrant, error) {
	var where []string
	var args []any
	add := func(clause string, a ...any) {
		where = append(where, clause)
		args = append(args, a...)
	}
	if f.ID != "" {
		add("id = ?", f.ID)
	}
	switch {
	case f.RequesterAccount != "" && len(f.ScopeCatalogs) > 0:
		add("(requester_account = ? OR (kind = ? AND catalog IN ("+strings.TrimSuffix(strings.Repeat("?,", len(f.ScopeCatalogs)), ",")+")))",
			append([]any{f.RequesterAccount, WarrantKindScope}, stringsToAny(f.ScopeCatalogs)...)...)
	case f.RequesterAccount != "":
		add("requester_account = ?", f.RequesterAccount)
	}
	if f.Executor != "" {
		add("executor = ?", f.Executor)
	}
	if f.Catalog != "" {
		add("catalog = ?", f.Catalog)
	}
	if f.Chain != "" {
		add("chain = ?", f.Chain)
	}
	if len(f.States) > 0 {
		add("state IN ("+strings.TrimSuffix(strings.Repeat("?,", len(f.States)), ",")+")", stringsToAny(f.States)...)
	}
	if f.ClearedOnly {
		add(`(cleared = 1 OR state IN (?, ?, ?, ?, ?) OR (state = ? AND EXISTS (SELECT 1 FROM warrant_transitions t
			WHERE t.warrant = warrants.id AND t.to_state = ?)))`, WarrantSigned, WarrantClaimed, WarrantExecuted,
			WarrantRefused, WarrantRevoked, WarrantExpired, WarrantSigned)
	}
	q := `SELECT ` + warrantCols + ` FROM warrants`
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, " AND ")
	}
	q += ` ORDER BY created_at DESC, id DESC`
	limit := f.Limit
	switch {
	case limit == 0:
		limit = DefaultWarrantList
	case limit > MaxWarrantList:
		limit = MaxWarrantList
	}
	if limit > 0 {
		q += fmt.Sprintf(` LIMIT %d`, limit)
	}
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store.ListWarrants: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Warrant
	for rows.Next() {
		w, err := scanWarrant(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("store.ListWarrants: %w", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func stringsToAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// CountPendingWarrants counts a requester's warrants still waiting
// (requested): the pending_per_requester cap's input.
func CountPendingWarrants(ctx context.Context, db *sql.DB, account string) (int, error) {
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM warrants WHERE requester_account = ? AND state = ?`,
		account, WarrantRequested).Scan(&n); err != nil {
		return 0, fmt.Errorf("store.CountPendingWarrants: %w", err)
	}
	return n, nil
}

// CountWarrantsSince counts the warrants a requester filed at or after since:
// the requests_per_hour cap's input. A replacement counts as a request.
func CountWarrantsSince(ctx context.Context, db *sql.DB, account string, since time.Time) (int, error) {
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM warrants WHERE requester_account = ? AND created_at >= ?`,
		account, core.FormatTime(since)).Scan(&n); err != nil {
		return 0, fmt.Errorf("store.CountWarrantsSince: %w", err)
	}
	return n, nil
}

// insertWarrantTx inserts w, which must be in state requested, and its first
// transition.
func insertWarrantTx(ctx context.Context, tx *sql.Tx, w Warrant, by WarrantActor, reason string) error {
	if w.ID == "" || w.Hash == "" || len(w.Canonical) == 0 || w.State != WarrantRequested {
		return fmt.Errorf("store.InsertWarrant: a new warrant needs an id, a hash, its canonical bytes and state requested")
	}
	cleared := 0
	if w.Cleared {
		cleared = 1
	}
	created := core.FormatTime(w.CreatedAt)
	// A warrant whose label was never recorded (one filed before migration
	// 074, reissued now) keeps saying so.
	heldJSON := []byte{}
	if w.HeldRecorded {
		held := w.Held
		if held == nil {
			held = []string{}
		}
		var err error
		if heldJSON, err = json.Marshal(held); err != nil {
			return fmt.Errorf("store.InsertWarrant: held: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO warrants (`+warrantCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', NULL, ?)`,
		w.ID, w.Hash, w.Canonical, w.Kind, w.Catalog, w.Action, w.Executor, w.CatalogHash, w.Tier, w.State, w.Project,
		w.RequesterAccount, w.RequesterSession, w.Mission, w.Chain, w.Renews, w.ReissueOf, w.Batch, cleared,
		created, core.FormatTime(w.ExpiresAt), created, string(heldJSON)); err != nil {
		return fmt.Errorf("store.InsertWarrant: %w", err)
	}
	return appendTransitionTx(ctx, tx, w.ID, "", WarrantRequested, w.CreatedAt, by, reason)
}

// InsertWarrant records a new requested warrant and its first transition.
func InsertWarrant(ctx context.Context, db *sql.DB, w Warrant, by WarrantActor) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store.InsertWarrant: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := insertWarrantTx(ctx, tx, w, by, WarrantReasonRequested); err != nil {
		return err
	}
	return tx.Commit()
}

// ReplaceWarrant records w, a new requested warrant replacing old, and moves
// old to superseded, in one transaction: old must still be in one of from
// and unclaimed (else ErrWarrantState, and nothing is written). reason is the
// replacement's (WarrantReasonChanged, WarrantReasonTierSwitched); w.ReissueOf
// is set to old. old's requester is told.
func ReplaceWarrant(ctx context.Context, db *sql.DB, old string, from []string, w Warrant, by WarrantActor, reason string) (Warrant, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Warrant{}, fmt.Errorf("store.ReplaceWarrant: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	w.ReissueOf = old
	if err := insertWarrantTx(ctx, tx, w, by, reason); err != nil {
		return Warrant{}, err
	}
	prev, err := transitionTx(ctx, tx, old, from, WarrantSuperseded, w.CreatedAt, by, reason, w.ID)
	if err != nil {
		return Warrant{}, err
	}
	if err := tx.Commit(); err != nil {
		return Warrant{}, fmt.Errorf("store.ReplaceWarrant: commit: %w", err)
	}
	return prev, nil
}

// TransitionWarrant moves warrant id from one of from to to, appending its
// transition (and the requester's notice, for the states it is told of). It
// answers the warrant as it is now; ErrWarrantState when it was not in from
// (or is claimed, for any change but a receipt's), ErrWarrantNotFound when
// there is none.
func TransitionWarrant(ctx context.Context, db *sql.DB, id string, from []string, to string, by WarrantActor, reason string, now time.Time) (Warrant, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Warrant{}, fmt.Errorf("store.TransitionWarrant: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	w, err := transitionTx(ctx, tx, id, from, to, now, by, reason, "")
	if err != nil {
		return Warrant{}, err
	}
	if err := tx.Commit(); err != nil {
		return Warrant{}, fmt.Errorf("store.TransitionWarrant: commit: %w", err)
	}
	return w, nil
}

// transitionTx is TransitionWarrant inside tx. replacement names the warrant
// that superseded this one, for its notice.
func transitionTx(ctx context.Context, tx *sql.Tx, id string, from []string, to string, now time.Time, by WarrantActor,
	reason, replacement string) (Warrant, error) {
	w, ok, err := warrantByIDTx(ctx, tx, id)
	if err != nil {
		return Warrant{}, err
	}
	if !ok {
		return Warrant{}, fmt.Errorf("%w: %s", ErrWarrantNotFound, id)
	}
	// Only a receipt moves a claimed warrant, and it goes through
	// RecordWarrantReceipt; here a claim blocks every change.
	if !slices.Contains(from, w.State) || w.ClaimedBy != "" {
		return w, fmt.Errorf("%w: warrant %s is %s", ErrWarrantState, id, w.State)
	}
	nowStr := core.FormatTime(now)
	res, err := tx.ExecContext(ctx, `UPDATE warrants SET state = ?, updated_at = ? WHERE id = ? AND state = ? AND claimed_by = ''`,
		to, nowStr, id, w.State)
	if err != nil {
		return Warrant{}, fmt.Errorf("store.TransitionWarrant: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return w, fmt.Errorf("%w: warrant %s moved under this change", ErrWarrantState, id)
	}
	if err := appendTransitionTx(ctx, tx, id, w.State, to, now, by, reason); err != nil {
		return Warrant{}, err
	}
	from0 := w.State
	w.State, w.UpdatedAt = to, now
	if err := recordWarrantNoticeTx(ctx, tx, w, from0, replacement, now); err != nil {
		return Warrant{}, err
	}
	return w, nil
}

// appendTransitionTx appends one transition row, numbered after the last.
func appendTransitionTx(ctx context.Context, tx *sql.Tx, id, from, to string, at time.Time, by WarrantActor, reason string) error {
	var seq int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM warrant_transitions WHERE warrant = ?`, id).Scan(&seq); err != nil {
		return fmt.Errorf("store.warrant transition: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO warrant_transitions (warrant, seq, from_state, to_state, at, by_kind, by_id, reason)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, seq, from, to, core.FormatTime(at), by.Kind, by.ID, reason); err != nil {
		return fmt.Errorf("store.warrant transition: %w", err)
	}
	return nil
}

// ClaimWarrant is the single, final claim (WR1 Q5): executor claims warrant
// id, naming the hash it verified. It succeeds only when the row is
// claimable (signed, or requested at the automatic tier from a conversation
// the executor is cleared for), unclaimed, addressed to executor, unexpired
// at now, and its hash is hash -- all judged in one compare-and-set. There is
// no lease and no reclaim: a claimed warrant stays claimed whatever becomes
// of the executor. The refusal says which rule failed: ErrWarrantNotFound,
// ErrWarrantAudience, ErrWarrantHash, ErrWarrantClaimed, ErrWarrantExpired,
// ErrWarrantState.
func ClaimWarrant(ctx context.Context, db *sql.DB, id, hash, executor string, now time.Time) (Warrant, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Warrant{}, fmt.Errorf("store.ClaimWarrant: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	w, ok, err := warrantByIDTx(ctx, tx, id)
	if err != nil {
		return Warrant{}, err
	}
	switch {
	case !ok:
		return Warrant{}, fmt.Errorf("%w: %s", ErrWarrantNotFound, id)
	case w.Executor != executor:
		return Warrant{}, fmt.Errorf("%w: %s", ErrWarrantAudience, id)
	case w.Hash != hash:
		return w, fmt.Errorf("%w: warrant %s", ErrWarrantHash, id)
	case w.ClaimedBy != "":
		return w, fmt.Errorf("%w: warrant %s, by %s", ErrWarrantClaimed, id, w.ClaimedBy)
	case !now.Before(w.ExpiresAt):
		return w, fmt.Errorf("%w: warrant %s expired at %s", ErrWarrantExpired, id, core.FormatTime(w.ExpiresAt))
	case !w.Claimable(now):
		return w, fmt.Errorf("%w: warrant %s is %s (tier %s)", ErrWarrantState, id, w.State, w.Tier)
	}
	nowStr := core.FormatTime(now)
	res, err := tx.ExecContext(ctx, `UPDATE warrants SET state = ?, claimed_by = ?, claimed_at = ?, updated_at = ?
		WHERE id = ? AND hash = ? AND executor = ? AND claimed_by = '' AND expires_at > ?
		  AND (state = ? OR (state = ? AND tier = ? AND cleared = 1))`,
		WarrantClaimed, executor, nowStr, nowStr, id, hash, executor, nowStr,
		WarrantSigned, WarrantRequested, WarrantTierAutomatic)
	if err != nil {
		return Warrant{}, fmt.Errorf("store.ClaimWarrant: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Warrant{}, fmt.Errorf("store.ClaimWarrant: rows affected: %w", err)
	}
	if n != 1 {
		return w, fmt.Errorf("%w: warrant %s moved under the claim", ErrWarrantState, id)
	}
	if err := appendTransitionTx(ctx, tx, id, w.State, WarrantClaimed, now, WarrantActor{Kind: WarrantByExecutor, ID: executor}, ""); err != nil {
		return Warrant{}, err
	}
	if err := tx.Commit(); err != nil {
		return Warrant{}, fmt.Errorf("store.ClaimWarrant: commit: %w", err)
	}
	w.State, w.ClaimedBy, w.ClaimedAt, w.UpdatedAt = WarrantClaimed, executor, &now, now
	return w, nil
}

// Receipt outcomes.
const (
	WarrantOutcomeExecuted = "executed"
	WarrantOutcomeRefused  = "refused"
)

// WarrantReceipt is an executor's one receipt for a warrant it claimed.
type WarrantReceipt struct {
	Warrant  string
	Executor string
	Outcome  string // WarrantOutcomeExecuted or WarrantOutcomeRefused
	Reason   string // a code; required for refused
	Detail   string // at most 500 characters
	Refs     string // a JSON object of strings
	At       time.Time
}

// RecordWarrantReceipt records r and moves the warrant from claimed to its
// outcome, accepted from the claimer at any time, once (ErrWarrantReceipt
// otherwise). The requester is told.
func RecordWarrantReceipt(ctx context.Context, db *sql.DB, r WarrantReceipt) (Warrant, error) {
	if r.Outcome != WarrantOutcomeExecuted && r.Outcome != WarrantOutcomeRefused {
		return Warrant{}, fmt.Errorf("store.RecordWarrantReceipt: outcome %q: valid values are executed and refused", r.Outcome)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Warrant{}, fmt.Errorf("store.RecordWarrantReceipt: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	w, ok, err := warrantByIDTx(ctx, tx, r.Warrant)
	if err != nil {
		return Warrant{}, err
	}
	switch {
	case !ok:
		return Warrant{}, fmt.Errorf("%w: %s", ErrWarrantNotFound, r.Warrant)
	case w.Executor != r.Executor:
		return Warrant{}, fmt.Errorf("%w: %s", ErrWarrantAudience, r.Warrant)
	case w.State != WarrantClaimed || w.ClaimedBy != r.Executor:
		return w, fmt.Errorf("%w: warrant %s is %s, and a receipt follows the claimer's claim, once", ErrWarrantReceipt, r.Warrant, w.State)
	}
	refs := r.Refs
	if refs == "" {
		refs = "{}"
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO warrant_receipts (warrant, executor, outcome, reason, detail, refs, at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, r.Warrant, r.Executor, r.Outcome, r.Reason, r.Detail, refs, core.FormatTime(r.At)); err != nil {
		return Warrant{}, fmt.Errorf("store.RecordWarrantReceipt: %w", err)
	}
	nowStr := core.FormatTime(r.At)
	res, err := tx.ExecContext(ctx, `UPDATE warrants SET state = ?, updated_at = ? WHERE id = ? AND state = ?`,
		r.Outcome, nowStr, r.Warrant, WarrantClaimed)
	if err != nil {
		return Warrant{}, fmt.Errorf("store.RecordWarrantReceipt: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return w, fmt.Errorf("%w: warrant %s moved under the receipt", ErrWarrantReceipt, r.Warrant)
	}
	if err := appendTransitionTx(ctx, tx, r.Warrant, WarrantClaimed, r.Outcome, r.At,
		WarrantActor{Kind: WarrantByExecutor, ID: r.Executor}, r.Reason); err != nil {
		return Warrant{}, err
	}
	w.State, w.UpdatedAt = r.Outcome, r.At
	if err := recordWarrantNoticeTx(ctx, tx, w, WarrantClaimed, "", r.At); err != nil {
		return Warrant{}, err
	}
	if err := tx.Commit(); err != nil {
		return Warrant{}, fmt.Errorf("store.RecordWarrantReceipt: commit: %w", err)
	}
	return w, nil
}

// WarrantReceiptOf loads a warrant's receipt.
func WarrantReceiptOf(ctx context.Context, db *sql.DB, id string) (WarrantReceipt, bool, error) {
	var r WarrantReceipt
	var at string
	err := db.QueryRowContext(ctx, `SELECT warrant, executor, outcome, reason, detail, refs, at FROM warrant_receipts WHERE warrant = ?`, id).
		Scan(&r.Warrant, &r.Executor, &r.Outcome, &r.Reason, &r.Detail, &r.Refs, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return WarrantReceipt{}, false, nil
	}
	if err != nil {
		return WarrantReceipt{}, false, fmt.Errorf("store.WarrantReceiptOf: %w", err)
	}
	if r.At, err = core.ParseTime(at); err != nil {
		return WarrantReceipt{}, false, err
	}
	return r, true, nil
}

// WarrantPrecheck is flags an executor posted on a requested warrant.
type WarrantPrecheck struct {
	ID       string
	Warrant  string
	Executor string
	Flags    string // a JSON array of codes
	At       time.Time
}

// AddWarrantPrecheck records an executor's prechecks on a warrant still
// requested.
func AddWarrantPrecheck(ctx context.Context, db *sql.DB, p WarrantPrecheck) error {
	if p.ID == "" {
		id, err := core.NewID()
		if err != nil {
			return err
		}
		p.ID = id
	}
	flags := p.Flags
	if flags == "" {
		flags = "[]"
	}
	res, err := db.ExecContext(ctx, `INSERT INTO warrant_prechecks (id, warrant, executor, flags, at)
		SELECT ?, id, executor, ?, ? FROM warrants WHERE id = ? AND executor = ? AND state = ?`,
		p.ID, flags, core.FormatTime(p.At), p.Warrant, p.Executor, WarrantRequested)
	if err != nil {
		return fmt.Errorf("store.AddWarrantPrecheck: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("%w: prechecks go on a requested warrant addressed to the executor", ErrWarrantState)
	}
	return nil
}

// WarrantExecutorPrechecks reports whether executor has ever posted prechecks,
// on any warrant.
func WarrantExecutorPrechecks(ctx context.Context, db *sql.DB, executor string) (bool, error) {
	var posted bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM warrant_prechecks WHERE executor = ?)`, executor).Scan(&posted); err != nil {
		return false, fmt.Errorf("store.WarrantExecutorPrechecks: %w", err)
	}
	return posted, nil
}

// WarrantPrechecksOf lists a warrant's prechecks, oldest first.
func WarrantPrechecksOf(ctx context.Context, db *sql.DB, id string) ([]WarrantPrecheck, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, warrant, executor, flags, at FROM warrant_prechecks WHERE warrant = ? ORDER BY at, id`, id)
	if err != nil {
		return nil, fmt.Errorf("store.WarrantPrechecksOf: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []WarrantPrecheck
	for rows.Next() {
		var p WarrantPrecheck
		var at string
		if err := rows.Scan(&p.ID, &p.Warrant, &p.Executor, &p.Flags, &at); err != nil {
			return nil, fmt.Errorf("store.WarrantPrechecksOf: %w", err)
		}
		if p.At, err = core.ParseTime(at); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// WarrantTransition is one warrant_transitions row.
type WarrantTransition struct {
	Seq      int
	From, To string
	At       time.Time
	By       WarrantActor
	Reason   string
}

// WarrantTransitionsOf lists a warrant's transitions in order.
func WarrantTransitionsOf(ctx context.Context, db *sql.DB, id string) ([]WarrantTransition, error) {
	rows, err := db.QueryContext(ctx, `SELECT seq, from_state, to_state, at, by_kind, by_id, reason
		FROM warrant_transitions WHERE warrant = ? ORDER BY seq`, id)
	if err != nil {
		return nil, fmt.Errorf("store.WarrantTransitionsOf: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []WarrantTransition
	for rows.Next() {
		var t WarrantTransition
		var at string
		if err := rows.Scan(&t.Seq, &t.From, &t.To, &at, &t.By.Kind, &t.By.ID, &t.Reason); err != nil {
			return nil, fmt.Errorf("store.WarrantTransitionsOf: %w", err)
		}
		if t.At, err = core.ParseTime(at); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ExpireWarrants moves every requested or signed warrant whose expiry is at
// or before now to expired, telling each requester, and answers them. A
// claimed warrant never expires: it keeps its claim and, past its expiry,
// reads as "no receipt" (Warrant.NoReceipt).
func ExpireWarrants(ctx context.Context, db *sql.DB, now time.Time) ([]Warrant, error) {
	expired, err := ExpireWarrantsFrom(ctx, db, now)
	out := make([]Warrant, 0, len(expired))
	for _, e := range expired {
		out = append(out, e.Warrant)
	}
	return out, err
}

// warrantIDs runs a query whose one column is an id and answers the ids,
// the rows closed before it returns (so the caller may write on the same
// connection next).
func warrantIDs(ctx context.Context, q warrantQueryer, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
