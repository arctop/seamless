package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// wtSign signs w with a stand-in proof.
func wtSign(t *testing.T, db *sql.DB, w Warrant) {
	t.Helper()
	_, err := SignWarrants(context.Background(), db, WarrantProof{Warrant: w.ID, Kind: WarrantProofSSHSIG, Credential: "SHA256:k",
		Proof: []byte(`{"kind":"sshsig"}`), Checked: WarrantProofFormat, AddedAt: wtNow}, nil, WarrantActor{Kind: WarrantByOwner})
	require.NoError(t, err)
}

func wtState(t *testing.T, db *sql.DB, id string) (string, bool) {
	t.Helper()
	w, ok, err := WarrantByID(context.Background(), db, id)
	require.NoError(t, err)
	return w.State, ok
}

func wtCount(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRowContext(context.Background(), q, args...).Scan(&n))
	return n
}

// A restore keeps today's warrant record whole: a warrant revoked, claimed
// or executed since the backup stays so, one filed since is there, one only
// the backup holds is gone, and the append-only triggers are in force again
// afterwards.
func TestApplyKeptState_KeepsTodaysWarrantRecord(t *testing.T) {
	ctx := context.Background()
	today := openTestDB(t)
	revoked := wtWarrant(t, today, WarrantTierSigned, false)
	wtSign(t, today, revoked)
	executed := wtWarrant(t, today, WarrantTierAutomatic, true)
	claimed := wtWarrant(t, today, WarrantTierSigned, false)
	wtSign(t, today, claimed)
	_, err := DeclareWarrantCatalog(ctx, today, WarrantCatalog{Hash: "c0", Name: "example-code-host",
		Executor: "example-code-host", Canonical: []byte(`{"v":1}`)}, wtNow)
	require.NoError(t, err)

	// The backup: a copy of the database as it stood, plus a warrant only
	// it holds (another install's, or one the backup alone recorded).
	path := filepath.Join(t.TempDir(), "backup.db")
	_, err = today.ExecContext(ctx, `VACUUM INTO ?`, path)
	require.NoError(t, err)
	restored, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = restored.Close() })
	backupOnly := wtWarrant(t, restored, WarrantTierSigned, false)
	wtSign(t, restored, backupOnly)

	// Since the backup: the owner revoked one, the executor claimed and
	// receipted another and claimed a third, a new catalog version came,
	// and a new warrant was filed.
	_, err = TransitionWarrant(ctx, today, revoked.ID, []string{WarrantSigned}, WarrantRevoked, WarrantActor{Kind: WarrantByOwner}, "", wtNow)
	require.NoError(t, err)
	_, err = ClaimWarrant(ctx, today, executed.ID, executed.Hash, "example-code-host", wtNow)
	require.NoError(t, err)
	_, err = RecordWarrantReceipt(ctx, today, WarrantReceipt{Warrant: executed.ID, Executor: "example-code-host",
		Outcome: WarrantOutcomeExecuted, Refs: `{}`, At: wtNow})
	require.NoError(t, err)
	_, err = ClaimWarrant(ctx, today, claimed.ID, claimed.Hash, "example-code-host", wtNow)
	require.NoError(t, err)
	_, err = DeclareWarrantCatalog(ctx, today, WarrantCatalog{Hash: "c1", Name: "example-code-host",
		Executor: "example-code-host", Canonical: []byte(`{"v":2}`)}, wtNow)
	require.NoError(t, err)
	filed := wtWarrant(t, today, WarrantTierSigned, false)
	require.NoError(t, SetWarrantSignedActions(ctx, today, []string{"example-code-host/create_change"}))

	kept, err := ReadKeptState(ctx, today)
	require.NoError(t, err)
	_, err = ApplyKeptState(ctx, restored, kept, ApplyKeptOptions{Now: wtNow.Add(time.Hour)})
	require.NoError(t, err)

	for id, want := range map[string]string{revoked.ID: WarrantRevoked, executed.ID: WarrantExecuted,
		claimed.ID: WarrantClaimed, filed.ID: WarrantRequested} {
		got, ok := wtState(t, restored, id)
		require.True(t, ok, id)
		require.Equal(t, want, got, id)
	}
	_, ok := wtState(t, restored, backupOnly.ID)
	require.False(t, ok, "the backup's own record does not come back")
	w, _, err := WarrantByID(ctx, restored, claimed.ID)
	require.NoError(t, err)
	require.Equal(t, "example-code-host", w.ClaimedBy)
	_, err = ClaimWarrant(ctx, restored, claimed.ID, claimed.Hash, "example-code-host", wtNow)
	require.ErrorIs(t, err, ErrWarrantClaimed, "a spent warrant stays spent")
	_, ok, err = WarrantReceiptOf(ctx, restored, executed.ID)
	require.NoError(t, err)
	require.True(t, ok)
	cur, _, err := CurrentWarrantCatalog(ctx, restored, "example-code-host")
	require.NoError(t, err)
	require.Equal(t, "c1", cur.Hash)
	signedActions, err := WarrantSignedActions(ctx, restored)
	require.NoError(t, err)
	require.Equal(t, []string{"example-code-host/create_change"}, signedActions)
	for _, table := range keptWarrantTables {
		require.Equal(t, wtCount(t, today, `SELECT COUNT(*) FROM "`+table+`"`), wtCount(t, restored, `SELECT COUNT(*) FROM "`+table+`"`), table)
	}

	// The triggers are back, all of them, and in force.
	ddl := warrantTriggerDDL()
	require.Len(t, ddl, 16)
	require.Equal(t, len(ddl), wtCount(t, restored, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND tbl_name LIKE 'warrant%'`))
	for _, stmt := range []string{
		`DELETE FROM warrants`, `DELETE FROM warrant_transitions`, `DELETE FROM warrant_proofs`,
		`UPDATE warrants SET canonical = x'00'`,
		`UPDATE warrants SET state = 'signed' WHERE id = '` + revoked.ID + `'`,
		`UPDATE warrants SET claimed_by = '' WHERE id = '` + claimed.ID + `'`,
	} {
		_, err := restored.ExecContext(ctx, stmt)
		require.Error(t, err, stmt)
	}
}

// The restored database may carry triggers of its own on the warrant tables
// (a tampered or older backup): they are dropped, and migration 066's are
// what stands afterwards.
func TestApplyKeptState_WarrantTriggersComeFromTheMigration(t *testing.T) {
	ctx := context.Background()
	today := openTestDB(t)
	w := wtWarrant(t, today, WarrantTierSigned, false)
	restored := openTestDB(t)
	_, err := restored.ExecContext(ctx, `DROP TRIGGER warrants_no_delete`)
	require.NoError(t, err)
	_, err = restored.ExecContext(ctx, `CREATE TRIGGER warrants_extra BEFORE INSERT ON warrants BEGIN SELECT RAISE(ABORT, 'no'); END`)
	require.NoError(t, err)

	kept, err := ReadKeptState(ctx, today)
	require.NoError(t, err)
	_, err = ApplyKeptState(ctx, restored, kept, ApplyKeptOptions{Now: wtNow})
	require.NoError(t, err)
	_, ok := wtState(t, restored, w.ID)
	require.True(t, ok)
	require.Zero(t, wtCount(t, restored, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'warrants_extra'`))
	_, err = restored.ExecContext(ctx, `DELETE FROM warrants`)
	require.ErrorContains(t, err, "append-only")
}

// The digest the updater's rollback compares: empty with no record, and
// different after any change to it.
func TestWarrantRecordDigest(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	d0, empty, err := WarrantRecordDigest(ctx, db)
	require.NoError(t, err)
	require.True(t, empty)

	w := wtWarrant(t, db, WarrantTierSigned, false)
	d1, empty, err := WarrantRecordDigest(ctx, db)
	require.NoError(t, err)
	require.False(t, empty)
	require.NotEqual(t, d0, d1)
	again, _, err := WarrantRecordDigest(ctx, db)
	require.NoError(t, err)
	require.Equal(t, d1, again, "the same record, the same digest")

	_, err = TransitionWarrant(ctx, db, w.ID, []string{WarrantRequested}, WarrantDeclined, WarrantActor{Kind: WarrantByOwner}, "", wtNow)
	require.NoError(t, err)
	d2, _, err := WarrantRecordDigest(ctx, db)
	require.NoError(t, err)
	require.NotEqual(t, d1, d2)

	for _, hash := range []string{"c0", "c1", "c0"} {
		_, err = DeclareWarrantCatalog(ctx, db, WarrantCatalog{Hash: hash, Name: "example-code-host", Executor: "example-code-host",
			Canonical: []byte(`{"h":"` + hash + `"}`)}, wtNow)
		require.NoError(t, err)
	}
	d3, _, err := WarrantRecordDigest(ctx, db)
	require.NoError(t, err)
	_, err = DeclareWarrantCatalog(ctx, db, WarrantCatalog{Hash: "c1", Name: "example-code-host", Executor: "example-code-host",
		Canonical: []byte(`{"h":"c1"}`)}, wtNow)
	require.NoError(t, err)
	d4, _, err := WarrantRecordDigest(ctx, db)
	require.NoError(t, err)
	require.NotEqual(t, d3, d4, "which catalog version is current is part of the record")
}
