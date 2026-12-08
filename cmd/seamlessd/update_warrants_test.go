package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// uwFile records a requested warrant in the database at dbPath and answers
// its id.
func uwFile(t *testing.T, dbPath string) string {
	t.Helper()
	ctx := context.Background()
	db, err := store.OpenExisting(dbPath)
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	id, err := core.NewID()
	require.NoError(t, err)
	canonical := []byte(`{"id":"` + id + `"}`)
	sum := sha256.Sum256(canonical)
	now := time.Now().UTC()
	require.NoError(t, store.InsertWarrant(ctx, db, store.Warrant{ID: id, Hash: hex.EncodeToString(sum[:]), Canonical: canonical,
		Kind: "action", Catalog: "example-code-host", Action: "create_change", Executor: "example-code-host", CatalogHash: "c0",
		Tier: store.WarrantTierSigned, State: store.WarrantRequested, RequesterAccount: "owner", CreatedAt: now,
		ExpiresAt: now.Add(time.Hour)}, store.WarrantActor{Kind: store.WarrantByRequester, ID: "owner"}))
	return id
}

// A rollback never undoes the warrant record: a warrant filed, or one
// declined, while the new release ran is only in the migrated database, so
// that database stays, and the record says why.
func TestAutoUpdate_ARollbackKeepsTheMigratedDatabaseWhenTheWarrantRecordChanged(t *testing.T) {
	w := newWorld(t, "linux", "amd64", "0.7.2")
	w.publish("0.7.2", releaseOpts{})
	w.publish("0.7.3", releaseOpts{})
	s0 := store.LatestSchemaVersion()
	dbPath := filepath.Join(w.dataDir, "seam.db")
	id := uwFile(t, dbPath)

	a := rollBackAfter(t, w, func(dbPath string) {
		db, err := store.OpenExisting(dbPath)
		require.NoError(t, err)
		_, err = store.TransitionWarrant(context.Background(), db, id, []string{store.WarrantRequested}, store.WarrantDeclined,
			store.WarrantActor{Kind: store.WarrantByOwner}, "", time.Now())
		require.NoError(t, err)
		require.NoError(t, db.Close())
	})
	require.Contains(t, a.Error, fmt.Sprintf("the warrant record changed after the backup, so the migrated database (v%d) "+
		"stays and the rollback target runs on a newer schema", s0+1))
	require.NotContains(t, a.Error, "restored to schema")
	requireDB(t, w, s0+1)
	require.Empty(t, restoreLeftovers(t, w.dataDir), "nothing was moved, so nothing is left aside")
}

// A warrant record unchanged since the backup does not hold the rollback up.
func TestAutoUpdate_ARollbackRestoresABackupHoldingTheSameWarrantRecord(t *testing.T) {
	w := newWorld(t, "linux", "amd64", "0.7.2")
	w.publish("0.7.2", releaseOpts{})
	w.publish("0.7.3", releaseOpts{})
	s0 := store.LatestSchemaVersion()
	uwFile(t, filepath.Join(w.dataDir, "seam.db"))

	a := rollBackAfter(t, w, func(string) {})
	require.Contains(t, a.Error, fmt.Sprintf("the database was restored to schema v%d from the backup", s0))
	require.NotContains(t, a.Error, "warrant")
	requireDB(t, w, s0)
}
