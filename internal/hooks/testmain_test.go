package hooks

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The bounds NewHandler gave a Config that sets none before TestMain raised
// them: the daemon's own.
var productionTimeout, productionToolRulesTimeout time.Duration

// TestMain raises the hooks' default bounds (defaultTimeout,
// defaultToolRulesTimeout) to a minute for every test here. A hook that runs
// past its bound answers fail-open, so with the daemon's 2 seconds and half
// second a test that pins what a hook did -- a harvest kept, a rule shown --
// went red whenever make check's parallel race suites slowed the store enough
// (a session-end's write past 2 seconds failed
// TestFencedRoute_UnlinkedAndNativeUnchanged). The tests of a bound set their
// own Config.Timeout or Config.ToolRulesTimeout.
func TestMain(m *testing.M) {
	productionTimeout, productionToolRulesTimeout = defaultTimeout, defaultToolRulesTimeout
	defaultTimeout, defaultToolRulesTimeout = time.Minute, time.Minute
	os.Exit(m.Run())
}

// The daemon's bounds are the ones its hooks were sized for: TestMain raises
// only this package's copies, and a Config's own bound wins over either.
func TestNewHandler_DefaultBounds(t *testing.T) {
	require.Equal(t, hookTimeout, productionTimeout)
	require.Equal(t, ToolRulesHookTimeout, productionToolRulesTimeout)

	h := NewHandler(Config{})
	require.Equal(t, defaultTimeout, h.timeout)
	require.Equal(t, defaultToolRulesTimeout, h.toolRulesTimeout)

	h = NewHandler(Config{Timeout: 3 * time.Second, ToolRulesTimeout: 300 * time.Millisecond})
	require.Equal(t, 3*time.Second, h.timeout)
	require.Equal(t, 300*time.Millisecond, h.toolRulesTimeout)
}
