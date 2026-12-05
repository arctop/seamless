package feed

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// A mishap's attribution (who a report relayed for a subagent is about) is the
// agent's own words, as its description is: no frame carries it, whatever the
// report's type, while the metadata beside it still rides.
func TestFrames_MishapCarriesNoAttribution(t *testing.T) {
	m := testMapper()
	e := core.Event{ID: "01KX0000000000000000000040", TS: time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC),
		Kind: core.EventAgentMishap, SessionID: "S1", Payload: map[string]any{
			"description": "skipped-step (SECRET-WHO-TEXT): SECRET-DESCRIPTION-TEXT", "type": "skipped-step",
			"attribution": "SECRET-WHO-TEXT", "item_ids": []any{"01KX0000000000000000000041"}}}
	f := m.frame(e, session{name: "cc/ab12cd34", agentProcess: "4242.1730000000"})
	require.NoError(t, f.validate())
	raw, err := json.Marshal(f)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "SECRET-WHO-TEXT")
	require.NotContains(t, string(raw), "SECRET-DESCRIPTION-TEXT")
	require.NotContains(t, string(raw), "attribution")
	require.Contains(t, string(raw), `"item_ids":"01KX0000000000000000000041"`)
}
