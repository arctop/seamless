package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/backup"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/update"
)

// testPreUpdateDeps answers as release 0.12.4, with room to spare, at at.
func testPreUpdateDeps(t *testing.T, out *bytes.Buffer, at time.Time) preUpdateDeps {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "seamlessd")
	require.NoError(t, os.WriteFile(exe, []byte("binary"), 0o755))
	return preUpdateDeps{
		out: out, euid: 501, inspect: inspectPath,
		exe:       func() (string, error) { return exe, nil },
		now:       func() time.Time { return at },
		freeBytes: func(string) (uint64, error) { return 1 << 40, nil },
		version:   "0.12.4", build: "0.12.4+abc1234",
	}
}

// The updater's backup, by hand: its name, place and kind, listed as the
// backup before that version's update, and the newest two kept.
func TestBackupsPreUpdate_TakesTheUpdatersBackup(t *testing.T) {
	in := newRestoreInstance(t)
	at := time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)
	var out bytes.Buffer
	require.NoError(t, backupsPreUpdate(context.Background(), nil, testPreUpdateDeps(t, &out, at)))

	path := filepath.Join(in.dataDir, "backups", "pre-update-v0.12.4-20261210T093000Z.tar.gz")
	require.FileExists(t, path)
	require.Contains(t, out.String(), "backed up v0.12.4: "+path)
	require.Contains(t, out.String(), "schema v")
	m, err := readBackupManifest(path)
	require.NoError(t, err)
	require.Equal(t, "0.12.4+abc1234", m.SeamlessdVersion)
	require.Equal(t, store.LatestSchemaVersion(), m.SchemaVersion)

	listing := captureStdout(t, func() error { return runBackups(nil) })
	require.Contains(t, listing, "before v0.12.4 update")
	require.Contains(t, listing, "pre-update-v0.12.4-20261210T093000Z.tar.gz")

	for i := 1; i <= 2; i++ {
		out.Reset()
		require.NoError(t, backupsPreUpdate(context.Background(), nil, testPreUpdateDeps(t, &out, at.Add(time.Duration(i)*time.Hour))))
	}
	entries, err := os.ReadDir(filepath.Join(in.dataDir, "backups"))
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	require.Equal(t, []string{
		"pre-update-v0.12.4-20261210T103000Z.tar.gz",
		"pre-update-v0.12.4-20261210T113000Z.tar.gz",
	}, names, "the newest two stay, and no staging is left behind")
}

func TestBackupsPreUpdate_JSON(t *testing.T) {
	in := newRestoreInstance(t)
	at := time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)
	var out bytes.Buffer
	require.NoError(t, backupsPreUpdate(context.Background(), []string{"--json"}, testPreUpdateDeps(t, &out, at)))
	var got preUpdateResult
	require.NoError(t, json.Unmarshal(out.Bytes(), &got))
	require.Equal(t, filepath.Join(in.dataDir, "backups", "pre-update-v0.12.4-20261210T093000Z.tar.gz"), got.Path)
	require.Equal(t, "0.12.4", got.Version)
	require.Equal(t, store.LatestSchemaVersion(), got.Schema)
	require.True(t, got.Pruned)
	fi, err := os.Stat(got.Path)
	require.NoError(t, err)
	require.Equal(t, fi.Size(), got.Bytes)
}

// Each refusal leaves nothing behind.
func TestBackupsPreUpdate_Refusals(t *testing.T) {
	at := time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)
	ctx := context.Background()
	noBackups := func(t *testing.T, dataDir string) {
		t.Helper()
		matches, err := filepath.Glob(filepath.Join(dataDir, "backups", "pre-update-*"))
		require.NoError(t, err)
		require.Empty(t, matches)
	}

	t.Run("a development build", func(t *testing.T) {
		in := newRestoreInstance(t)
		var out bytes.Buffer
		d := testPreUpdateDeps(t, &out, at)
		d.version, d.build = "0.0.0-dev", "0.0.0-dev"
		err := backupsPreUpdate(ctx, nil, d)
		require.ErrorContains(t, err, "development build (0.0.0-dev)")
		require.ErrorContains(t, err, "seamlessd export")
		noBackups(t, in.dataDir)
	})

	t.Run("an argument", func(t *testing.T) {
		newRestoreInstance(t)
		var out bytes.Buffer
		err := backupsPreUpdate(ctx, []string{"now"}, testPreUpdateDeps(t, &out, at))
		require.ErrorContains(t, err, `unexpected argument "now"`)
	})

	t.Run("an update running", func(t *testing.T) {
		in := newRestoreInstance(t)
		require.NoError(t, os.MkdirAll(update.StateDir(in.dataDir), 0o700))
		lock, err := tryLockFile(update.LockPath(in.dataDir))
		require.NoError(t, err)
		defer func() { require.NoError(t, lock.Close()) }()
		var out bytes.Buffer
		err = backupsPreUpdate(ctx, nil, testPreUpdateDeps(t, &out, at))
		require.ErrorContains(t, err, "an update is running")
		noBackups(t, in.dataDir)
	})

	t.Run("a restore waiting", func(t *testing.T) {
		in := newRestoreInstance(t)
		require.NoError(t, os.MkdirAll(backup.RestoreRoot(in.dataDir), 0o700))
		require.NoError(t, os.WriteFile(backup.PendingPath(in.dataDir), []byte(`{"stage":"staged"}`), 0o600))
		var out bytes.Buffer
		err := backupsPreUpdate(ctx, nil, testPreUpdateDeps(t, &out, at))
		require.ErrorContains(t, err, "a restore is waiting to finish")
		noBackups(t, in.dataDir)
	})

	t.Run("no database yet", func(t *testing.T) {
		in := newRestoreInstance(t)
		empty := filepath.Join(t.TempDir(), "empty")
		require.NoError(t, os.MkdirAll(empty, 0o700))
		t.Setenv("SEAMLESS_DATA_DIR", empty)
		var out bytes.Buffer
		err := backupsPreUpdate(ctx, nil, testPreUpdateDeps(t, &out, at))
		require.ErrorContains(t, err, "no database at "+filepath.Join(empty, "seam.db"))
		noBackups(t, in.dataDir)
		noBackups(t, empty)
	})

	t.Run("a client", func(t *testing.T) {
		root := t.TempDir()
		cfgPath := filepath.Join(root, "seamless.yaml")
		require.NoError(t, os.WriteFile(cfgPath, []byte("role: client\nserver_url: http://127.0.0.1:8081\nmcp:\n  api_key: k\n"), 0o600))
		t.Setenv("SEAMLESS_CONFIG", cfgPath)
		t.Setenv("HOME", root)
		var out bytes.Buffer
		err := backupsPreUpdate(ctx, nil, testPreUpdateDeps(t, &out, at))
		require.ErrorContains(t, err, "role: client keeps no data here")
	})
}

// Under peer_auth the backup is the daemon's account's to take: root's file
// in the data dir is one the daemon could neither prune nor restore.
func TestDaemonAccountCheck_NamesTheCommand(t *testing.T) {
	cfg := config.Config{DataDir: "/opt/seamless/data"}
	facts := func(uid uint32) func(string) (fileFacts, error) {
		return func(string) (fileFacts, error) { return fileFacts{uid: uid, mode: 0o700, isDir: true}, nil }
	}
	err := daemonAccountCheck(cfg, 0, facts(0), "backups pre-update")
	require.ErrorContains(t, err, "never as root")
	require.ErrorContains(t, err, "-u <account> seamlessd backups pre-update ...")
	err = daemonAccountCheck(cfg, 501, facts(260), "backups pre-update")
	require.ErrorContains(t, err, "not the daemon's account")
	require.True(t, strings.HasSuffix(err.Error(), "seamlessd backups pre-update ...)"), err.Error())
	require.NoError(t, daemonAccountCheck(cfg, 260, facts(260), "backups pre-update"))
}
