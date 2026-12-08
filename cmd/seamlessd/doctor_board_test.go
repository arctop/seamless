package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// Doctor's board row: the limits and retention while the board is on, a row
// for a non-default block while it is off, and nothing for a default block
// with the board off. The console's stored feature override wins over the
// file.
func TestBoardDoctorChecks(t *testing.T) {
	ctx := context.Background()
	cfg := config.Defaults()
	require.Empty(t, boardDoctorChecks(ctx, cfg, doctorDB{why: "no database yet"}), "off with the defaults: no row")

	cfg.Board.Retention = config.Duration(30 * 24 * time.Hour)
	got := boardDoctorChecks(ctx, cfg, doctorDB{why: "no database yet"})
	require.Len(t, got, 1)
	require.Equal(t, statusInfo, got[0].status)
	require.Equal(t, "message_board", got[0].name)
	require.Contains(t, got[0].detail, "applies once it is on")
	require.Contains(t, got[0].detail, "retention 720h:")

	cfg = config.Defaults()
	cfg.Features.MessageBoard = true
	got = boardDoctorChecks(ctx, cfg, doctorDB{why: "no database yet"})
	require.Len(t, got, 1)
	require.Equal(t, statusOK, got[0].status)
	require.Equal(t, "limits: 60 posts per session and 300 per account in 10m; text 4096 bytes, typed 1024 bytes, "+
		"16 refs; 50 messages waiting per session; 64 members per channel; retention: every message is kept", got[0].detail)

	// The console turned the board off: the stored override wins.
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	off := cfg.Features
	off.MessageBoard = false
	require.NoError(t, store.SetFeaturesConfig(ctx, db, off))
	require.Empty(t, boardDoctorChecks(ctx, cfg, doctorDB{handle: db, current: db}))
}

// A config that still names the retired tell feature loads and gets a
// warning pointing at message_board: the file's key (true or false), its env
// override, and a console override stored before the upgrade that turned
// tells on are each named. With the board on, the warning says it carries
// the messages now. Nothing names it: no row.
func TestBoardDoctorChecks_RetiredTellWarns(t *testing.T) {
	ctx := context.Background()
	noEnv := func(string) (string, bool) { return "", false }
	tellRow := func(rows []check) (check, bool) {
		for _, r := range rows {
			if r.name == "tell" {
				return r, true
			}
		}
		return check{}, false
	}
	_, ok := tellRow(boardDoctorChecksEnv(ctx, config.Defaults(), doctorDB{why: "no database yet"}, noEnv))
	require.False(t, ok, "nothing names it: no row")

	path := filepath.Join(t.TempDir(), "seamless.yaml")
	require.NoError(t, os.WriteFile(path, []byte("features:\n  tell: false\n"), 0o600))
	cfg, err := config.LoadFrom(path)
	require.NoError(t, err)
	row, ok := tellRow(boardDoctorChecksEnv(ctx, cfg, doctorDB{why: "no database yet"}, noEnv))
	require.True(t, ok)
	require.Equal(t, statusWarn, row.status)
	require.Equal(t, "features.tell in "+path+": tells (session_tell, seam tell) are retired, so this switches "+
		"nothing -- turn on message_board instead (Settings -> Features, or features.message_board: true), which "+
		"carries messages between agents' sessions, and remove the tell key", row.detail)

	env := func(name string) (string, bool) { return "1", name == config.RetiredTellEnv }
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, store.SetSetting(ctx, db, store.SettingFeaturesConfig,
		`{"research":false,"repo_locks":false,"tell":true,"message_board":true}`))
	row, ok = tellRow(boardDoctorChecksEnv(ctx, config.Defaults(), doctorDB{handle: db, current: db}, env))
	require.True(t, ok)
	require.Equal(t, "SEAMLESS_FEATURES_TELL in the environment; the console's stored feature settings: tells "+
		"(session_tell, seam tell) are retired, so this switches nothing -- the message board, which is on, carries "+
		"messages between agents' sessions now: remove the tell key", row.detail)

	// A stored row that left tells off names no switch anyone turned on.
	require.NoError(t, store.SetSetting(ctx, db, store.SettingFeaturesConfig, `{"tell":false}`))
	_, ok = tellRow(boardDoctorChecksEnv(ctx, config.Defaults(), doctorDB{handle: db, current: db}, noEnv))
	require.False(t, ok)
}
