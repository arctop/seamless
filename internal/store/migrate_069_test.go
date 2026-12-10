package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// Migration 069: memory_triggers gains message. A database from before it
// keeps every row, each with no message; the previous release's statements
// (which name their columns) keep working on the new schema; the mirror
// writes and reads a message; and a database whose migration record was cut
// back below 069 migrates forward again instead of failing on the duplicate
// column.
func TestMigration069_TriggerMessage(t *testing.T) {
	ctx := context.Background()
	db := openPartialDB(t, 69)
	v, err := SchemaVersion(db)
	require.NoError(t, err)
	require.Equal(t, 68, v, "the fixture is the previous release's schema")
	_, err = db.ExecContext(ctx, `INSERT INTO memory_triggers (memory_id, position, tool, command, mode, problem)
		VALUES ('01OLDRULE', 0, 'Bash', 'make\s+install', 'warn', '')`)
	require.NoError(t, err)

	require.NoError(t, migrate(db, migrationList()))
	rows, err := MemoryTriggerRows(ctx, db, "01OLDRULE")
	require.NoError(t, err)
	require.Equal(t, []TriggerRow{{MemoryID: "01OLDRULE", Position: 0, Tool: "Bash", Command: `make\s+install`,
		Mode: "warn"}}, rows, "an old row reads with no message")

	// The previous release, on the new schema: its insert names its columns,
	// so the default fills the new one.
	_, err = db.ExecContext(ctx, `INSERT INTO memory_triggers (memory_id, position, tool, command, mode, problem)
		VALUES ('01OLDRULE', 1, 'Bash', 'git\s+push', 'refuse', '')`)
	require.NoError(t, err)

	require.NoError(t, MirrorMemoryTriggers(ctx, db, "01NEWRULE", []TriggerRow{
		{Position: 0, Tool: "Bash", Command: `rm\s+-rf`, Mode: "warn", Message: "rm -rf here deletes the shared cache"},
	}))
	rows, err = MemoryTriggerRows(ctx, db, "01NEWRULE")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "rm -rf here deletes the shared cache", rows[0].Message)

	_, err = db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version >= 69`)
	require.NoError(t, err)
	require.NoError(t, migrate(db, migrationList()), "a cut-back record migrates forward again")
	v, err = SchemaVersion(db)
	require.NoError(t, err)
	require.Equal(t, LatestSchemaVersion(), v)

	// A fresh database has the same table.
	require.Equal(t, wgColumns(t, db, "memory_triggers"), wgColumns(t, openTestDB(t), "memory_triggers"))
}
