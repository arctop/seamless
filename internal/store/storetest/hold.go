package storetest

import (
	"context"
	"database/sql"
	"sync"
	"testing"
)

// HoldWriter takes db's one connection (store.Open caps the writer at one)
// with an open transaction that has written, as a long statement on the
// writer holds it, and returns its release, which cleanup also runs. Until
// then every write sent to db waits, and so does every read that does not go
// through the store's read pool: a test that a read answers beside a busy
// writer holds it and reads.
func HoldWriter(tb testing.TB, db *sql.DB) (release func()) {
	tb.Helper()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		tb.Fatalf("storetest.HoldWriter: begin: %v", err)
	}
	if _, err := tx.Exec(`INSERT INTO settings (key, value) VALUES ('storetest-held-writer', 'uncommitted')`); err != nil {
		_ = tx.Rollback()
		tb.Fatalf("storetest.HoldWriter: write: %v", err)
	}
	var once sync.Once
	release = func() { once.Do(func() { _ = tx.Rollback() }) }
	tb.Cleanup(release)
	return release
}
