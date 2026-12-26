package console

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// With no dead weight the panel drew a green hero check ("No dead weight")
// on a page that opens on its reach: 3% in the review, and with nothing
// briefed in the window the check said nothing at all. The panel is quiet
// now: no hero mark, no green tile, no green border.
func TestRetrievalQuiet_NoDeadWeightIsNoHeroCheck(t *testing.T) {
	_, mux := newConsole(t)
	body := getHTMLBody(t, mux, "/console/gardener?charts=1")

	at := strings.Index(body, `<article class="retrieval-panel retrieval-deadweight-panel quiet">`)
	require.NotEqual(t, -1, at, "the panel with nothing in it is the quiet one")
	panel := body[at:]
	panel = panel[:strings.Index(panel, "</article>")]
	require.NotContains(t, panel, "retrieval-healthy-mark", "no hero check")
	require.NotContains(t, panel, "retrieval-healthy-state")
	require.Contains(t, panel, `<span class="retrieval-panel-icon">`, "the head's tile is neutral, not the ok tone")
	require.Contains(t, panel, `<p class="retrieval-quiet">`)
	require.NotContains(t, body, "retrieval-deadweight-panel healthy")

	// Quiet knowledge beside it keeps its own state: that one counts every
	// active memory, whatever the window.
	require.Contains(t, body, `class="retrieval-panel retrieval-stale-panel healthy"`)
}
