package backup

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/archive"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

var rwNow = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

// rwWarrant records a requested warrant with stand-in canonical bytes.
func rwWarrant(t *testing.T, db *sql.DB, tier string, cleared bool) store.Warrant {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	canonical := []byte(`{"id":"` + id + `"}`)
	sum := sha256.Sum256(canonical)
	w := store.Warrant{ID: id, Hash: hex.EncodeToString(sum[:]), Canonical: canonical, Kind: "action",
		Catalog: "example-code-host", Action: "create_change", Executor: "example-code-host", CatalogHash: "c0", Tier: tier,
		State: store.WarrantRequested, Project: "alpha", RequesterAccount: "owner", Cleared: cleared,
		CreatedAt: rwNow, ExpiresAt: time.Now().Add(24 * time.Hour)}
	require.NoError(t, store.InsertWarrant(context.Background(), db, w, store.WarrantActor{Kind: store.WarrantByRequester, ID: "owner"}))
	return w
}

func rwSign(t *testing.T, db *sql.DB, w store.Warrant) {
	t.Helper()
	_, err := store.SignWarrants(context.Background(), db, store.WarrantProof{Warrant: w.ID, Kind: store.WarrantProofSSHSIG,
		Credential: "SHA256:k", Proof: []byte(`{}`), Checked: store.WarrantProofFormat, AddedAt: rwNow},
		nil, store.WarrantActor{Kind: store.WarrantByOwner})
	require.NoError(t, err)
}

// A replace restore from before a revocation, a claim and a receipt keeps
// today's warrant record: nothing the owner revoked, and nothing an executor
// spent, comes back runnable; a warrant filed since is there; the
// append-only triggers hold on the restored data.
func TestRestore_ReplaceKeepsTodaysWarrantRecord(t *testing.T) {
	ctx := context.Background()
	dataDir, db := seedDataDir(t)
	revoked := rwWarrant(t, db, store.WarrantTierSigned, false)
	rwSign(t, db, revoked)
	executed := rwWarrant(t, db, store.WarrantTierAutomatic, true)
	claimed := rwWarrant(t, db, store.WarrantTierSigned, false)
	rwSign(t, db, claimed)
	backup := exportTo(t, dataDir, filepath.Join(t.TempDir(), "folder"), "seamless-test-host-20261207T030000Z.tar.gz", false)

	_, err := store.TransitionWarrant(ctx, db, revoked.ID, []string{store.WarrantSigned}, store.WarrantRevoked,
		store.WarrantActor{Kind: store.WarrantByOwner}, "", rwNow)
	require.NoError(t, err)
	_, err = store.ClaimWarrant(ctx, db, executed.ID, executed.Hash, "example-code-host", time.Now())
	require.NoError(t, err)
	_, err = store.RecordWarrantReceipt(ctx, db, store.WarrantReceipt{Warrant: executed.ID, Executor: "example-code-host",
		Outcome: store.WarrantOutcomeExecuted, Refs: `{}`, At: time.Now()})
	require.NoError(t, err)
	_, err = store.ClaimWarrant(ctx, db, claimed.ID, claimed.Hash, "example-code-host", time.Now())
	require.NoError(t, err)
	filed := rwWarrant(t, db, store.WarrantTierSigned, false)

	st := Stager{DataDir: dataDir, DB: db, Version: "0.8.1", Host: "test-host", Log: quiet,
		FreeBytes: func(string) (uint64, error) { return 1 << 40, nil }}
	_, err = st.Stage(ctx, StageRequest{Path: backup, Backup: BackupRef{Name: filepath.Base(backup), Where: WhereFolder},
		Mode: ModeReplace, RequestedBy: "test", Proof: "owner"})
	require.NoError(t, err)
	require.NoError(t, db.Close())
	out, err := applier(dataDir).Apply(ctx)
	require.NoError(t, err)
	require.Equal(t, RestoreDone, out.Result.Outcome)

	restored, err := store.OpenExisting(filepath.Join(dataDir, archive.DBName))
	require.NoError(t, err)
	defer func() { _ = restored.Close() }()
	for id, want := range map[string]string{revoked.ID: store.WarrantRevoked, executed.ID: store.WarrantExecuted,
		claimed.ID: store.WarrantClaimed, filed.ID: store.WarrantRequested} {
		w, ok, err := store.WarrantByID(ctx, restored, id)
		require.NoError(t, err)
		require.True(t, ok, id)
		require.Equal(t, want, w.State, id)
	}
	_, err = store.ClaimWarrant(ctx, restored, claimed.ID, claimed.Hash, "example-code-host", time.Now())
	require.ErrorIs(t, err, store.ErrWarrantClaimed)
	_, err = restored.ExecContext(ctx, `DELETE FROM warrants`)
	require.ErrorContains(t, err, "append-only")
	_, err = restored.ExecContext(ctx, `UPDATE warrants SET state = 'signed' WHERE id = ?`, revoked.ID)
	require.Error(t, err, "a revoked warrant stays revoked")
}
