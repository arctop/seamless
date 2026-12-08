package main

import (
	"context"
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
