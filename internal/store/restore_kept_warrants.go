package store

// The warrant record across a restore (the warrants optional feature). The
// warrant tables are append-only (migration 066): a revocation, a claim, a
// receipt or a new catalog version is never undone in place, so today's
// record is the backup's plus everything since. A restore that brought the
// backup's record back would loosen it -- a warrant the owner revoked would
// be signed again, a claimed or executed one claimable again -- so a restore
// keeps today's warrant tables whole, as it keeps today's locks: the restored
// rows are replaced by today's, never merged with them.
//
// The append-only triggers refuse the DELETE that replacement needs, so
// applyKeptWarrantsTx drops every trigger on the warrant tables, replaces the
// rows and creates the triggers again from migration 066's own statements,
// all inside the one transaction applyKeptRows writes the kept state in, on
// the restored database (ApplyKeptState's db, never a live one). A failure
// rolls the whole step back, triggers included.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

// keptWarrantTables are the warrant tables a restore keeps whole. The
// warrant_signed_actions setting goes with them (RestoreKeptSettings).
var keptWarrantTables = []string{"warrant_catalogs", "warrants", "warrant_batches", "warrant_proofs",
	"warrant_transitions", "warrant_receipts", "warrant_prechecks"}

// warrantTriggerRe finds one CREATE TRIGGER statement of migration 066. No
// trigger body there contains "END;" before its own end.
var warrantTriggerRe = regexp.MustCompile(`(?s)CREATE TRIGGER IF NOT EXISTS [a-z_]+\b.*?\bEND;`)

// warrantTriggerDDL returns migration 066's CREATE TRIGGER statements: the
// append-only rules, from the migration itself rather than from the restored
// database, whose own schema is whatever the backup carried.
func warrantTriggerDDL() []string {
	return warrantTriggerRe.FindAllString(migration066, -1)
}

// readKeptWarrants reads today's warrant tables.
func readKeptWarrants(ctx context.Context, db *sql.DB) (map[string]tableRows, error) {
	out := make(map[string]tableRows, len(keptWarrantTables))
	for _, table := range keptWarrantTables {
		t, err := readTableRows(ctx, db, table)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", table, err)
		}
		out[table] = t
	}
	return out, nil
}

// applyKeptWarrantsTx replaces the restored warrant tables with today's
// inside tx: the triggers on them dropped, the rows replaced, migration
// 066's triggers created again.
func applyKeptWarrantsTx(ctx context.Context, tx *sql.Tx, kept map[string]tableRows) error {
	ddl := warrantTriggerDDL()
	if len(ddl) == 0 {
		return fmt.Errorf("warrant triggers: none found in migration 066")
	}
	names, err := warrantTriggerNamesTx(ctx, tx)
	if err != nil {
		return err
	}
	for _, name := range names {
		if _, err := tx.ExecContext(ctx, `DROP TRIGGER IF EXISTS "`+strings.ReplaceAll(name, `"`, `""`)+`"`); err != nil {
			return fmt.Errorf("drop trigger %s: %w", name, err)
		}
	}
	for _, table := range keptWarrantTables {
		if _, err := tx.ExecContext(ctx, `DELETE FROM "`+table+`"`); err != nil {
			return fmt.Errorf("%s: %w", table, err)
		}
		if err := insertTableRows(ctx, tx, table, kept[table], "INSERT"); err != nil {
			return fmt.Errorf("%s: %w", table, err)
		}
	}
	for _, stmt := range ddl {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("warrant triggers: %w", err)
		}
	}
	return nil
}

// warrantTriggerNamesTx lists every trigger on a warrant table.
func warrantTriggerNamesTx(ctx context.Context, tx *sql.Tx) ([]string, error) {
	args := make([]any, len(keptWarrantTables))
	for i, t := range keptWarrantTables {
		args[i] = t
	}
	rows, err := tx.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'trigger' AND tbl_name IN (?`+
		strings.Repeat(", ?", len(args)-1)+`) ORDER BY name`, args...)
	if err != nil {
		return nil, fmt.Errorf("warrant triggers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("warrant triggers: %w", err)
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// WarrantRecordDigest sums up db's warrant record: every warrant's id, state
// and claim, which catalog versions are current, and how many rows each
// warrant table holds. The tables are append-only and every change to a
// warrant adds a transition, so two databases with the same digest hold the
// same record. empty reports a record with no rows at all, which a database
// from before the warrant tables (migration 066) also reads as. The
// updater's rollback compares the migrated database's digest with the
// backup's before putting the backup in place: a different record means a
// change since the backup, which the restore would undo.
func WarrantRecordDigest(ctx context.Context, db *sql.DB) (digest string, empty bool, err error) {
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'warrants'`).Scan(&n); err != nil {
		return "", false, fmt.Errorf("store.WarrantRecordDigest: %w", err)
	}
	if n == 0 {
		return "", true, nil
	}
	h := sha256.New()
	total := 0
	for _, table := range keptWarrantTables {
		var rows int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM "`+table+`"`).Scan(&rows); err != nil {
			return "", false, fmt.Errorf("store.WarrantRecordDigest: %s: %w", table, err)
		}
		total += rows
		fmt.Fprintf(h, "%s=%d\n", table, rows)
	}
	for _, q := range []string{
		`SELECT id || ':' || state || ':' || claimed_by FROM warrants ORDER BY id`,
		`SELECT hash || ':' || name || ':' || current FROM warrant_catalogs ORDER BY hash`,
	} {
		lines, err := warrantIDs(ctx, db, q)
		if err != nil {
			return "", false, fmt.Errorf("store.WarrantRecordDigest: %w", err)
		}
		fmt.Fprintf(h, "%s\n", strings.Join(lines, "\n"))
	}
	return hex.EncodeToString(h.Sum(nil)), total == 0, nil
}
