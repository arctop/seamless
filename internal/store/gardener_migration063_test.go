package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// Migration 063 widens gardener_proposals' kind check to add_trigger by
// recreating the table, as 023 and 061 did. Every column, default, check and
// index the table had before carries across, the rows (their deciders and
// results included) are copied, the previous release's statements keep
// working, and a record cut back below 063 migrates forward again.
func TestMtMigration063_WidensTheKindCheckAndKeepsTheTable(t *testing.T) {
	ctx := context.Background()
	db := openPartialDB(t, 63)
	v, err := SchemaVersion(db)
	require.NoError(t, err)
	require.Equal(t, 62, v, "the fixture is the previous release's schema")
	before := wgColumns(t, db, "gardener_proposals")
	beforeIndex := wgTableSQL(t, db, "index", "idx_gardener_status")

	at := core.FormatTime(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	_, err = db.ExecContext(ctx, `INSERT INTO gardener_proposals (id, kind, payload, status, created_at, resolved_at, result, resolved_by)
		VALUES ('01M93DECIDEDAAAAAAAAAAAAAA', 'stale_task', '{"key":"stale_task:a:1"}', 'applied', ?, ?, '{"to":"dropped"}', 'owner'),
		       ('01M93PENDINGAAAAAAAAAAAAAA', 'settle_plan', '{"key":"settle_plan:b"}', 'pending', ?, NULL, NULL, '')`, at, at, at)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO gardener_proposals (id, kind, payload, created_at) VALUES ('01M93REFUSEDAAAAAAAAAAAAAA', 'add_trigger', '{}', ?)`, at)
	require.Error(t, err, "before 063 the check refuses the new kind")

	require.NoError(t, migrate(db, migrationList()))
	require.Equal(t, before, wgColumns(t, db, "gardener_proposals"), "every column, type, not-null and default carries across")
	require.Equal(t, beforeIndex, wgTableSQL(t, db, "index", "idx_gardener_status"))
	table := wgTableSQL(t, db, "table", "gardener_proposals")
	require.Contains(t, table, "'stale_task','settle_plan','add_trigger'")
	require.Contains(t, table, "CHECK (status IN ('pending','applied','dismissed','hidden'))")
	require.Contains(t, table, "resolved_by TEXT NOT NULL DEFAULT ''")
	var leftover int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name LIKE 'gardener_proposals_new%'`).Scan(&leftover))
	require.Zero(t, leftover)

	p, ok, err := ProposalByID(ctx, db, "01M93DECIDEDAAAAAAAAAAAAAA")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, ProposalApplied, p.Status)
	require.Equal(t, "owner", p.ResolvedBy, "the decider is copied")
	require.Equal(t, map[string]any{"to": "dropped"}, p.Result)
	pending, err := PendingProposals(ctx, db, "")
	require.NoError(t, err)
	require.Len(t, pending, 1)

	_, err = CreateProposal(ctx, db, ProposalAddTrigger, map[string]any{"key": "add_trigger:1"})
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO gardener_proposals (id, kind, payload, created_at) VALUES ('01M93BOGUSAAAAAAAAAAAAAAAA', 'teleport', '{}', ?)`, at)
	require.Error(t, err, "the check still refuses a kind nobody defined")

	// The previous release names its columns, so it runs on this schema.
	_, err = db.ExecContext(ctx, `INSERT INTO gardener_proposals (id, kind, payload, status, created_at)
		VALUES ('01M93OLDRELEASEAAAAAAAAAAA', 'archive', '{"key":"archive:c"}', 'pending', ?)`, at)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE gardener_proposals SET status = 'dismissed', resolved_at = ? WHERE id = ? AND status = 'pending'`,
		at, "01M93OLDRELEASEAAAAAAAAAAA")
	require.NoError(t, err)

	_, err = db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version >= 63`)
	require.NoError(t, err)
	require.NoError(t, migrate(db, migrationList()), "a cut-back record migrates forward again")
	v, err = SchemaVersion(db)
	require.NoError(t, err)
	require.Equal(t, LatestSchemaVersion(), v)
	var n int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM gardener_proposals`).Scan(&n))
	require.Equal(t, 4, n, "a re-run copies every row again")

	// A fresh database has the same table.
	require.Equal(t, wgColumns(t, db, "gardener_proposals"), wgColumns(t, openTestDB(t), "gardener_proposals"))
}
