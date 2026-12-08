package store

// Warrant proofs, batches and catalogs (migration 066). A proof is the only
// thing that moves a warrant to signed (SignWarrants), and it is stored
// beside it, insert-only, so an executor fetches exactly what the owner
// signed. A catalog is an executor's declaration; a new version supersedes
// the warrants still waiting under an older one (DeclareWarrantCatalog).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// How far Seamless checked a proof before storing it (warrant_proofs.checked).
const (
	// WarrantProofVerified: verified against a pinned key -- an enrolled
	// passkey's assertion, or an SSHSIG by a key warrants.ssh_signers allows.
	WarrantProofVerified = "verified"
	// WarrantProofFormat: an SSHSIG that parses, names the namespace and
	// verifies under its own embedded key, with no ssh_signers to check the
	// key against. Executors verify independently in every case.
	WarrantProofFormat = "format"
)

// Proof kinds.
const (
	WarrantProofPasskey = "passkey"
	WarrantProofSSHSIG  = "sshsig"
)

// WarrantProof is one warrant_proofs row: a proof of one warrant, or of one
// batch (exactly one of Warrant and Batch is set).
type WarrantProof struct {
	ID         string
	Warrant    string
	Batch      string
	Kind       string // passkey or sshsig
	Credential string // an approver credential's id, or an SSH key's SHA256 fingerprint
	Proof      []byte // the proof record (seamless.warrant-proof/1)
	Checked    string // verified or format
	AddedAt    time.Time
}

// WarrantBatch is one warrant_batches row.
type WarrantBatch struct {
	ID        string
	Hash      string
	Canonical []byte
	CreatedAt time.Time
}

// ErrWarrantBatch is a batch that cannot be signed: unknown, or a member that
// is not waiting for a signature.
var ErrWarrantBatch = errors.New("store: the batch cannot be signed")

// InsertWarrantBatch records a batch object.
func InsertWarrantBatch(ctx context.Context, db *sql.DB, b WarrantBatch) error {
	if _, err := db.ExecContext(ctx, `INSERT INTO warrant_batches (id, hash, canonical, created_at) VALUES (?, ?, ?, ?)`,
		b.ID, b.Hash, b.Canonical, core.FormatTime(b.CreatedAt)); err != nil {
		return fmt.Errorf("store.InsertWarrantBatch: %w", err)
	}
	return nil
}

// WarrantBatchByID loads a batch.
func WarrantBatchByID(ctx context.Context, db *sql.DB, id string) (WarrantBatch, bool, error) {
	var b WarrantBatch
	var at string
	err := db.QueryRowContext(ctx, `SELECT id, hash, canonical, created_at FROM warrant_batches WHERE id = ?`, id).
		Scan(&b.ID, &b.Hash, &b.Canonical, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return WarrantBatch{}, false, nil
	}
	if err != nil {
		return WarrantBatch{}, false, fmt.Errorf("store.WarrantBatchByID: %w", err)
	}
	if b.CreatedAt, err = core.ParseTime(at); err != nil {
		return WarrantBatch{}, false, err
	}
	return b, true, nil
}

// SignWarrants stores p and moves what it covers from requested to signed,
// all or nothing: for a warrant proof, that warrant; for a batch proof, every
// member (memberIDs, the warrants whose hashes the batch lists, each then
// carrying the batch's id). Each must be requested, at the signed tier,
// unclaimed and unexpired at p.AddedAt, else ErrWarrantState (ErrWarrantBatch
// for an unknown batch) and nothing is written. Each requester is told. It
// answers the signed warrants.
func SignWarrants(ctx context.Context, db *sql.DB, p WarrantProof, memberIDs []string, by WarrantActor) ([]Warrant, error) {
	if (p.Warrant == "") == (p.Batch == "") {
		return nil, fmt.Errorf("store.SignWarrants: a proof covers one warrant or one batch")
	}
	if p.ID == "" {
		id, err := core.NewID()
		if err != nil {
			return nil, err
		}
		p.ID = id
	}
	ids := memberIDs
	if p.Warrant != "" {
		ids = []string{p.Warrant}
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("%w: it lists no warrant", ErrWarrantBatch)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store.SignWarrants: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if p.Batch != "" {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM warrant_batches WHERE id = ?`, p.Batch).Scan(&n); err != nil {
			return nil, fmt.Errorf("store.SignWarrants: %w", err)
		}
		if n == 0 {
			return nil, fmt.Errorf("%w: no batch %s", ErrWarrantBatch, p.Batch)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO warrant_proofs (id, warrant, batch, kind, credential, proof, checked, added_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, p.ID, p.Warrant, p.Batch, p.Kind, p.Credential, p.Proof, p.Checked,
		core.FormatTime(p.AddedAt)); err != nil {
		return nil, fmt.Errorf("store.SignWarrants: %w", err)
	}
	var out []Warrant
	for _, id := range ids {
		w, ok, err := warrantByIDTx(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		switch {
		case !ok:
			return nil, fmt.Errorf("%w: %s", ErrWarrantNotFound, id)
		case w.Tier != WarrantTierSigned:
			return nil, fmt.Errorf("%w: warrant %s is at the %s tier, which takes no proof", ErrWarrantState, id, w.Tier)
		case !p.AddedAt.Before(w.ExpiresAt):
			return nil, fmt.Errorf("%w: warrant %s expired at %s", ErrWarrantExpired, id, core.FormatTime(w.ExpiresAt))
		}
		signed, err := transitionTx(ctx, tx, id, []string{WarrantRequested}, WarrantSigned, p.AddedAt, by, WarrantReasonProof, "")
		if err != nil {
			return nil, err
		}
		// A renewal supersedes the warrant it renews (WR5, warrants_chain.go).
		if err := supersedeRenewedTx(ctx, tx, signed, p.AddedAt, by); err != nil {
			return nil, err
		}
		if p.Batch != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE warrants SET batch = ? WHERE id = ?`, p.Batch, id); err != nil {
				return nil, fmt.Errorf("store.SignWarrants: %w", err)
			}
			signed.Batch = p.Batch
		}
		out = append(out, signed)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("store.SignWarrants: commit: %w", err)
	}
	return out, nil
}

// WarrantProofsOf lists the proofs that cover warrant w: its own, and its
// batch's when a batch signed it, oldest first.
func WarrantProofsOf(ctx context.Context, db *sql.DB, w Warrant) ([]WarrantProof, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, warrant, batch, kind, credential, proof, checked, added_at FROM warrant_proofs
		WHERE warrant = ? OR (batch <> '' AND batch = ?) ORDER BY added_at, id`, w.ID, w.Batch)
	if err != nil {
		return nil, fmt.Errorf("store.WarrantProofsOf: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []WarrantProof
	for rows.Next() {
		var p WarrantProof
		var at string
		if err := rows.Scan(&p.ID, &p.Warrant, &p.Batch, &p.Kind, &p.Credential, &p.Proof, &p.Checked, &at); err != nil {
			return nil, fmt.Errorf("store.WarrantProofsOf: %w", err)
		}
		if p.AddedAt, err = core.ParseTime(at); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// WarrantCatalog is one warrant_catalogs row.
type WarrantCatalog struct {
	Hash       string
	Name       string
	Executor   string
	Canonical  []byte
	DeclaredAt time.Time
	Current    bool
}

// CatalogDeclaration is what DeclareWarrantCatalog did.
type CatalogDeclaration struct {
	// Changed is false when the catalog was already current with this hash.
	Changed bool
	// Superseded are the unsigned warrants the new version superseded.
	Superseded []Warrant
}

// DeclareWarrantCatalog makes c its name's current catalog. When the name's
// current catalog already has c's hash nothing changes. Otherwise the older
// version stops being current and every unsigned (requested) warrant of the
// catalog made against another version is superseded with reason
// catalog_changed, its requester told; signed warrants are left alone, for
// the executor to honor or refuse under the old hash. A catalog that belongs
// to another executor is refused.
func DeclareWarrantCatalog(ctx context.Context, db *sql.DB, c WarrantCatalog, now time.Time) (CatalogDeclaration, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return CatalogDeclaration{}, fmt.Errorf("store.DeclareWarrantCatalog: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	cur, ok, err := currentCatalogTx(ctx, tx, c.Name)
	if err != nil {
		return CatalogDeclaration{}, err
	}
	if ok && cur.Executor != c.Executor {
		return CatalogDeclaration{}, fmt.Errorf("store.DeclareWarrantCatalog: catalog %q is executor %s's", c.Name, cur.Executor)
	}
	if ok && cur.Hash == c.Hash {
		return CatalogDeclaration{}, nil
	}
	if ok {
		if _, err := tx.ExecContext(ctx, `UPDATE warrant_catalogs SET current = 0 WHERE name = ? AND current = 1`, c.Name); err != nil {
			return CatalogDeclaration{}, fmt.Errorf("store.DeclareWarrantCatalog: %w", err)
		}
	}
	var existing int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM warrant_catalogs WHERE hash = ?`, c.Hash).Scan(&existing); err != nil {
		return CatalogDeclaration{}, fmt.Errorf("store.DeclareWarrantCatalog: %w", err)
	}
	if existing > 0 {
		// A version declared before comes back.
		if _, err := tx.ExecContext(ctx, `UPDATE warrant_catalogs SET current = 1 WHERE hash = ? AND name = ?`, c.Hash, c.Name); err != nil {
			return CatalogDeclaration{}, fmt.Errorf("store.DeclareWarrantCatalog: %w", err)
		}
	} else if _, err := tx.ExecContext(ctx, `INSERT INTO warrant_catalogs (hash, name, executor, canonical, declared_at, current)
		VALUES (?, ?, ?, ?, ?, 1)`, c.Hash, c.Name, c.Executor, c.Canonical, core.FormatTime(now)); err != nil {
		return CatalogDeclaration{}, fmt.Errorf("store.DeclareWarrantCatalog: %w", err)
	}
	ids, err := warrantIDs(ctx, tx, `SELECT id FROM warrants WHERE catalog = ? AND state = ? AND claimed_by = '' AND catalog_hash <> ?`,
		c.Name, WarrantRequested, c.Hash)
	if err != nil {
		return CatalogDeclaration{}, fmt.Errorf("store.DeclareWarrantCatalog: %w", err)
	}
	decl := CatalogDeclaration{Changed: true}
	for _, id := range ids {
		w, err := transitionTx(ctx, tx, id, []string{WarrantRequested}, WarrantSuperseded, now,
			WarrantActor{Kind: WarrantByExecutor, ID: c.Executor}, WarrantReasonCatalogChange, "")
		if err != nil {
			return CatalogDeclaration{}, err
		}
		decl.Superseded = append(decl.Superseded, w)
	}
	if err := tx.Commit(); err != nil {
		return CatalogDeclaration{}, fmt.Errorf("store.DeclareWarrantCatalog: commit: %w", err)
	}
	return decl, nil
}

const warrantCatalogCols = `hash, name, executor, canonical, declared_at, current`

func scanWarrantCatalog(scan func(dest ...any) error) (WarrantCatalog, error) {
	var c WarrantCatalog
	var at string
	var current int
	if err := scan(&c.Hash, &c.Name, &c.Executor, &c.Canonical, &at, &current); err != nil {
		return WarrantCatalog{}, err
	}
	c.Current = current != 0
	var err error
	c.DeclaredAt, err = core.ParseTime(at)
	return c, err
}

func currentCatalogTx(ctx context.Context, q warrantQueryer, name string) (WarrantCatalog, bool, error) {
	c, err := scanWarrantCatalog(q.QueryRowContext(ctx, `SELECT `+warrantCatalogCols+` FROM warrant_catalogs WHERE name = ? AND current = 1`, name).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return WarrantCatalog{}, false, nil
	}
	if err != nil {
		return WarrantCatalog{}, false, fmt.Errorf("store.CurrentWarrantCatalog: %w", err)
	}
	return c, true, nil
}

// CurrentWarrantCatalog loads name's current catalog.
func CurrentWarrantCatalog(ctx context.Context, db *sql.DB, name string) (WarrantCatalog, bool, error) {
	return currentCatalogTx(ctx, db, name)
}

// WarrantCatalogByHash loads one catalog version.
func WarrantCatalogByHash(ctx context.Context, db *sql.DB, hash string) (WarrantCatalog, bool, error) {
	c, err := scanWarrantCatalog(db.QueryRowContext(ctx, `SELECT `+warrantCatalogCols+` FROM warrant_catalogs WHERE hash = ?`, hash).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return WarrantCatalog{}, false, nil
	}
	if err != nil {
		return WarrantCatalog{}, false, fmt.Errorf("store.WarrantCatalogByHash: %w", err)
	}
	return c, true, nil
}

// Settings key for the actions the console moved back to the signed tier.
const SettingWarrantSignedActions = "warrant_signed_actions"

// WarrantSignedActions returns the "catalog/action" names the owner moved
// back to the signed tier from the console (WR1 Q1): they stay signed whatever
// the config's tiers say, until the owner clears the list.
func WarrantSignedActions(ctx context.Context, db *sql.DB) ([]string, error) {
	raw, found, err := GetSetting(ctx, db, SettingWarrantSignedActions)
	if err != nil || !found || raw == "" {
		return nil, err
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("store.WarrantSignedActions: decode: %w", err)
	}
	return out, nil
}

// SetWarrantSignedActions stores the list WarrantSignedActions reads.
func SetWarrantSignedActions(ctx context.Context, db *sql.DB, actions []string) error {
	if actions == nil {
		actions = []string{}
	}
	raw, err := json.Marshal(actions)
	if err != nil {
		return fmt.Errorf("store.SetWarrantSignedActions: %w", err)
	}
	return SetSetting(ctx, db, SettingWarrantSignedActions, string(raw))
}
