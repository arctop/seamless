package gardener

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// A pass whose features read fails keeps the handle's last good override
// (store.LiveFeaturesConfig): the mishap-trigger pass of tool-time rules the
// owner turned on only in the console still runs; a read that succeeds
// replaces it, so the owner's off stops the pass from the next run.
func TestToolRulesOn_AFailedReadKeepsTheLastOverride(t *testing.T) {
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	g := New(db, nil, nil, nil, events.NewRecorder(db), Config{}, slog.Default())
	ctx := context.Background()
	ended, cancel := context.WithCancel(ctx)
	cancel()
	require.NoError(t, store.SetSetting(ctx, db, store.SettingFeaturesConfig, `{"tool_rules":true}`))

	require.False(t, g.toolRulesOn(ended), "with nothing read yet, the file/env config")
	require.True(t, g.toolRulesOn(ctx), "on in the override, off in the file")
	require.True(t, g.toolRulesOn(ended), "a failed read keeps the last override read")

	require.NoError(t, store.SetSetting(ctx, db, store.SettingFeaturesConfig, `{"tool_rules":false}`))
	require.False(t, g.toolRulesOn(ctx), "a read that succeeds replaces it")
	require.False(t, g.toolRulesOn(ended), "and is the one a failed read keeps")

	require.NoError(t, store.SetFeaturesConfig(ctx, db, config.Features{ToolRules: true}))
	require.True(t, g.toolRulesOn(ended), "a save is kept at once")
}
