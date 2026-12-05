package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// wgTableSQL is the schema SQLite keeps for one table or index.
func wgTableSQL(t *testing.T, db *sql.DB, typ, name string) string {
	t.Helper()
	var s string
	require.NoError(t, db.QueryRowContext(context.Background(),
		`SELECT sql FROM sqlite_master WHERE type = ? AND name = ?`, typ, name).Scan(&s))
	return s
}

// wgColumns is a table's columns as pragma_table_info reports them: name,
// type, not-null, default and primary-key position, in order.
func wgColumns(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(),
		`SELECT name, type, "notnull", COALESCE(dflt_value, ''), pk FROM pragma_table_info(?) ORDER BY cid`, table)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name, typ, dflt string
		var notNull, pk int
		require.NoError(t, rows.Scan(&name, &typ, &notNull, &dflt, &pk))
		out = append(out, strings.Join([]string{name, typ, map[int]string{0: "null", 1: "not null"}[notNull], dflt,
			map[bool]string{true: "pk", false: ""}[pk > 0]}, "|"))
	}
	require.NoError(t, rows.Err())
	return out
}

// Migration 061 widens gardener_proposals' kind check to the work record's
// two kinds by recreating the table, as 023 did. Every column, default, check
// and index the table had before carries across, the rows (their deciders
// included) are copied, the previous release's statements keep working, and
// a record cut back below 061 migrates forward again.
func TestWgMigration061_WidensTheKindCheckAndKeepsTheTable(t *testing.T) {
	ctx := context.Background()
	db := openPartialDB(t, 61)
	v, err := SchemaVersion(db)
	require.NoError(t, err)
	require.Equal(t, 60, v, "the fixture is the previous release's schema")
	before := wgColumns(t, db, "gardener_proposals")
	beforeIndex := wgTableSQL(t, db, "index", "idx_gardener_status")

	at := core.FormatTime(time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC))
	_, err = db.ExecContext(ctx, `INSERT INTO gardener_proposals (id, kind, payload, status, created_at, resolved_at, result, resolved_by)
		VALUES ('01M90DECIDEDAAAAAAAAAAAAAA', 'merge_plans', '{"key":"merge_plans:a"}', 'applied', ?, ?, '{"into":"x"}', 'owner'),
		       ('01M90PENDINGAAAAAAAAAAAAAA', 'archive', '{"key":"archive:b"}', 'pending', ?, NULL, NULL, '')`, at, at, at)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO gardener_proposals (id, kind, payload, created_at) VALUES ('01M90REFUSEDAAAAAAAAAAAAAA', 'stale_task', '{}', ?)`, at)
	require.Error(t, err, "before 061 the check refuses the new kinds")

	require.NoError(t, migrate(db, migrationList()))
	require.Equal(t, before, wgColumns(t, db, "gardener_proposals"), "every column, type, not-null and default carries across")
	require.Equal(t, beforeIndex, wgTableSQL(t, db, "index", "idx_gardener_status"))
	table := wgTableSQL(t, db, "table", "gardener_proposals")
	require.Contains(t, table, "'merge_plans','stale_task','settle_plan'")
	require.Contains(t, table, "CHECK (status IN ('pending','applied','dismissed','hidden'))")
	require.Contains(t, table, "resolved_by TEXT NOT NULL DEFAULT ''")
	require.Equal(t, "gardener_proposals", func() string {
		var name string
		require.NoError(t, db.QueryRowContext(ctx, `SELECT tbl_name FROM sqlite_master WHERE name = 'idx_gardener_status'`).Scan(&name))
		return name
	}())
	var leftover int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name LIKE 'gardener_proposals_new%'`).Scan(&leftover))
	require.Zero(t, leftover)

	p, ok, err := ProposalByID(ctx, db, "01M90DECIDEDAAAAAAAAAAAAAA")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, ProposalApplied, p.Status)
	require.Equal(t, "owner", p.ResolvedBy, "the decider is copied")
	require.Equal(t, map[string]any{"into": "x"}, p.Result)
	pending, err := PendingProposals(ctx, db, "")
	require.NoError(t, err)
	require.Len(t, pending, 1)

	for _, kind := range []string{ProposalStaleTask, ProposalSettlePlan} {
		_, err := CreateProposal(ctx, db, kind, map[string]any{"key": kind + ":1"})
		require.NoError(t, err, kind)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO gardener_proposals (id, kind, payload, created_at) VALUES ('01M90BOGUSAAAAAAAAAAAAAAAA', 'teleport', '{}', ?)`, at)
	require.Error(t, err, "the check still refuses a kind nobody defined")

	// The previous release names its columns, so it runs on this schema.
	_, err = db.ExecContext(ctx, `INSERT INTO gardener_proposals (id, kind, payload, status, created_at)
		VALUES ('01M90OLDRELEASEAAAAAAAAAAA', 'archive', '{"key":"archive:c"}', 'pending', ?)`, at)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE gardener_proposals SET status = 'dismissed', resolved_at = ? WHERE id = ? AND status = 'pending'`,
		at, "01M90OLDRELEASEAAAAAAAAAAA")
	require.NoError(t, err)

	_, err = db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version >= 61`)
	require.NoError(t, err)
	require.NoError(t, migrate(db, migrationList()), "a cut-back record migrates forward again")
	v, err = SchemaVersion(db)
	require.NoError(t, err)
	require.Equal(t, LatestSchemaVersion(), v)
	var n int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM gardener_proposals`).Scan(&n))
	require.Equal(t, 5, n, "a re-run copies every row again")

	// A fresh database has the same table.
	require.Equal(t, wgColumns(t, db, "gardener_proposals"), wgColumns(t, openTestDB(t), "gardener_proposals"))
}
