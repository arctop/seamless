package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
)

// stallReadBound bounds a read that must not wait for the writer. It only
// matters when the read does wait: then it fails at the bound instead of
// hanging, so it is generous for a loaded race run.
const stallReadBound = 20 * time.Second

// stallHoldWriter takes db's one connection with an open transaction that has
// written, as a long upkeep statement holds it, and returns its release (also
// run at cleanup). Until then every statement sent to db waits.
func stallHoldWriter(t *testing.T, db *sql.DB) func() {
	t.Helper()
	tx, err := db.BeginTx(context.Background(), nil)
	require.NoError(t, err)
	_, err = tx.Exec(`INSERT INTO settings (key, value) VALUES ('stall-held', 'uncommitted')`)
	require.NoError(t, err)
	var once sync.Once
	release := func() { once.Do(func() { _ = tx.Rollback() }) }
	t.Cleanup(release)
	return release
}

// stallBounded is a context that ends at stallReadBound.
func stallBounded(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), stallReadBound)
	t.Cleanup(cancel)
	return ctx
}

// A read through the pool runs while the writer's one connection is held, and
// sees the last commit, not the held transaction's write.
func TestReadHandle_ReadsBesideAHeldWriter(t *testing.T) {
	db := openTestDB(t)
	require.NoError(t, SetSetting(context.Background(), db, "stall-committed", "v"))
	release := stallHoldWriter(t, db)

	r := readHandle(db)
	require.NotSame(t, db, r, "a handle Open returned reads through its pool")
	ctx := stallBounded(t)
	got, found, err := GetSetting(ctx, r, "stall-committed")
	require.NoError(t, err, "the read must not wait for the held writer")
	require.True(t, found)
	require.Equal(t, "v", got)
	_, found, err = GetSetting(ctx, r, "stall-held")
	require.NoError(t, err)
	require.False(t, found, "a read sees the last commit, never a held transaction's write")

	release()
	got, found, err = GetSetting(context.Background(), db, "stall-committed")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "v", got)
}

// The pool cannot write: a write sent to it fails and lands nowhere.
func TestReadHandle_CannotWrite(t *testing.T) {
	db := openTestDB(t)
	err := SetSetting(context.Background(), readHandle(db), "stall-write", "x")
	require.Error(t, err)
	_, found, err := GetSetting(context.Background(), db, "stall-write")
	require.NoError(t, err)
	require.False(t, found)
}

// The pool is the handle's: one pool for every read, and closed by the
// handle's Close.
func TestReadHandle_ClosesWithTheHandle(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	r := readHandle(db)
	require.Same(t, r, readHandle(db), "every read shares one pool")
	require.NoError(t, r.Ping())

	require.NoError(t, db.Close())
	require.Error(t, r.Ping(), "closing the handle closes its pool")
	require.Same(t, db, readHandle(db), "a closed handle reads through itself, and says it is closed")
	require.Error(t, db.Ping())
}

// A handle whose pool was open still leaves the file as it did before the
// pool: checkpointed, with no WAL beside it, so a copy of the file alone holds
// every write.
func TestReadHandle_CloseLeavesNoWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	require.NoError(t, SetSetting(context.Background(), db, "stall-before", "v"))
	_, _, err = GetSetting(context.Background(), readHandle(db), "stall-before")
	require.NoError(t, err)
	require.NoError(t, SetSetting(context.Background(), db, "stall-after", "w"))
	require.NoError(t, db.Close())

	_, err = os.Stat(path + "-wal")
	require.ErrorIs(t, err, os.ErrNotExist, "the last connection to close checkpoints and removes the WAL")
	again, err := OpenExisting(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = again.Close() })
	got, found, err := GetSetting(context.Background(), again, "stall-after")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "w", got)
}

// A handle Open did not return reads through itself: OpenExisting's, a
// filtered view, and the pool's own.
func TestReadHandle_OtherHandlesReadThemselves(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	existing, err := OpenExisting(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = existing.Close() })
	require.Same(t, existing, readHandle(existing))

	view, err := OpenView(path, []string{"stall-hidden"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	require.Same(t, view, readHandle(view), "a view's reads stay filtered")

	r := readHandle(db)
	require.Same(t, r, readHandle(r))
}

// A pool that cannot open leaves its reads to the writer, and tries again
// only after readPoolRetry.
func TestReadPool_CannotOpenLeavesReadsToTheWriter(t *testing.T) {
	p := &readPool{dsn: readDSN(filepath.Join(t.TempDir(), "absent.db"))}
	require.Nil(t, p.handle(), "mode=ro never creates the file")
	failed := p.failedAt
	require.False(t, failed.IsZero())
	require.Nil(t, p.handle())
	require.Equal(t, failed, p.failedAt, "no new attempt before readPoolRetry")
	used, err := p.close()
	require.NoError(t, err)
	require.False(t, used)
	require.Nil(t, p.handle())
}

// What the hooks read on every call reads beside a held writer: the features
// override and the repo map.
func TestReadHandle_HookLookupsDoNotWaitForTheWriter(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	require.NoError(t, AdoptLocalHost(ctx, db, "stall-host"))
	require.NoError(t, AddRepoMapping(ctx, db, "/work/stall", "stall-project"))
	require.NoError(t, SetFeaturesConfig(ctx, db, config.Features{ToolRules: true}))
	stallHoldWriter(t, db)

	bounded := stallBounded(t)
	f, overridden, err := FeaturesConfig(bounded, db, config.Features{})
	require.NoError(t, err, "the override read must not wait for the held writer")
	require.True(t, overridden)
	require.True(t, f.ToolRules)

	slug, err := ResolveProjectForCWD(bounded, db, "stall-host", "/work/stall/sub")
	require.NoError(t, err, "the repo map read must not wait for the held writer")
	require.Equal(t, "stall-project", slug)

	rows, err := RepoMapRows(bounded, db)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	roots, err := RepoRootsForProject(bounded, db, "stall-host")
	require.NoError(t, err)
	require.Equal(t, []string{"/work/stall"}, roots["stall-project"])
}

// Without the pool the same read waits for the writer until its context ends:
// the control for the tests above.
func TestReadHandle_TheWriterAloneMakesAReadWait(t *testing.T) {
	db := openTestDB(t)
	stallHoldWriter(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, _, err := getSettingTx(ctx, db, "stall-committed")
	require.True(t, errors.Is(err, context.DeadlineExceeded), "got %v", err)
}

// Closing the handle closes both read pools, and leaves no WAL beside the file.
func TestReadPools_CloseWithTheirHandle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	pools := map[string]*sql.DB{"short reads": readHandle(db), "long reads": walkHandle(db)}
	for name, p := range pools {
		require.NotSame(t, db, p, name)
		require.NoError(t, p.Ping(), name)
	}
	require.NoError(t, db.Close())
	for name, p := range pools {
		require.ErrorContains(t, p.Ping(), "database is closed", name)
	}
	require.NoFileExists(t, path+"-wal")
}

// The search for old lock renewals reads every lock event that is kept, so it
// never waits for the writer, nor holds it.
func TestLockRenewalsBefore_DoesNotNeedTheWriter(t *testing.T) {
	db := openTestDB(t)
	at := time.Date(2026, 7, 10, 0, 0, 0, 0, time.UTC)
	for id, action := range map[string]string{"01A": core.RepoLockActionAcquired, "01B": core.RepoLockActionHeartbeat} {
		_, err := db.Exec(`INSERT INTO events (id, ts, kind, payload) VALUES (?, ?, ?, json_object('action', ?))`,
			id, core.FormatTime(at), string(core.EventRepoLockChanged), action)
		require.NoError(t, err)
	}
	stallHoldWriter(t, db)
	ids, err := LockRenewalsBefore(stallBounded(t), db, at.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, []string{"01B"}, ids)
}

// As many long reads as the hooks' pool has connections leave every one of
// them free: they take turns on their own, and a command's rules check beside
// them is answered at once.
func TestWalkHandle_LongReadsLeaveTheHookLookupsTheirConnections(t *testing.T) {
	db := openTestDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	walks := walkHandle(db)
	require.NotSame(t, db, walks)
	require.NotSame(t, readHandle(db), walks, "a pool of their own")

	// Every connection the long reads have is busy, as a walk over a large log
	// keeps it.
	held := make([]*sql.Conn, walkPoolConns)
	for i := range held {
		conn, err := walks.Conn(ctx)
		require.NoError(t, err)
		held[i] = conn
	}
	long := map[string]func() error{
		"usage totals":       func() error { _, err := GetUsageSummary(ctx, db); return err },
		"retrieval rebuild":  func() error { return RebuildRetrievalStats(ctx, db) },
		"backup counts":      func() error { _, err := ProjectContentCounts(ctx, db); return err },
		"backup fingerprint": func() error { _, err := ContentFingerprint(ctx, db); return err },
		"failed hooks":       func() error { _, err := HookFailuresSince(ctx, db, time.Now().Add(-time.Hour)); return err },
		"failed calls":       func() error { _, err := ToolErrorsSince(ctx, db, time.Now().Add(-time.Hour)); return err },
		"usage totals again": func() error { _, err := GetUsageSummary(ctx, db); return err },
	}
	require.Greater(t, len(long), readPoolConns)
	type end struct {
		name string
		err  error
	}
	done := make(chan end, len(long))
	for name, read := range long {
		go func() { done <- end{name, read()} }()
	}
	require.Eventually(t, func() bool { return walks.Stats().WaitCount >= int64(len(long)) }, stallReadBound, time.Millisecond,
		"every long read waits for a connection of the long reads' own")

	bounded := stallBounded(t)
	for range 20 {
		_, _, err := AmbientSessionByExternalIdentity(bounded, db, "claude-code", "walk-1")
		require.NoError(t, err, "a hook's look-up never waits for a long read")
		_, err = Unmarked(bounded, db, "_example_agent", []string{"1.1"}, []string{"demo"})
		require.NoError(t, err, "nor does the one before a process tree is marked")
	}
	select {
	case e := <-done:
		require.Failf(t, "a long read used a hook's connection", "%s: %v", e.name, e.err)
	default:
	}

	for _, conn := range held {
		require.NoError(t, conn.Close())
	}
	for range long {
		e := <-done
		require.NoError(t, e.err, e.name)
	}
}
