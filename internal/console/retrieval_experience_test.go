package console

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRetrievalCirculationReport_RendersNarrativeAndWindowState(t *testing.T) {
	_, mux := newConsole(t)
	page := getPeek(t, mux, "/console/gardener?charts=1&w=7d")
	require.Equal(t, http.StatusOK, page.Code)
	body := page.Body.String()

	require.Contains(t, body, `class="retrieval-page" data-retrieval`)
	require.Contains(t, body, `class="mv2-bar"`)
	require.Contains(t, body, `class="retrieval-instrument"`)
	require.Contains(t, body, "Window reach")
	require.Contains(t, body, "est. tokens reached agents")
	require.Contains(t, body, `class="on" aria-current="true" href="/console/gardener?charts=1&amp;w=7d#rv-retrieval"`)

	for _, id := range []string{
		"retrieval-delivery-title",
		"retrieval-pattern-title",
		"retrieval-scopes-title",
		"retrieval-pressure-title",
	} {
		require.Contains(t, body, `aria-labelledby="`+id+`"`)
		require.Contains(t, body, `id="`+id+`"`)
	}

	for _, class := range []string{
		`class="retrieval-flow-panel"`,
		`class="retrieval-analysis-grid"`,
		`class="retrieval-wide-empty"`,
		`class="retrieval-pressure-grid"`,
		`class="retrieval-panel retrieval-stale-panel healthy"`,
	} {
		require.Contains(t, body, class)
	}
}

func TestRetrievalCirculationReport_StylesStayScopedAndResponsive(t *testing.T) {
	css := string(consoleCSS)
	retrievalAt := strings.Index(css, "RETRIEVAL CIRCULATION REPORT")
	require.NotEqual(t, -1, retrievalAt)
	retrievalCSS := css[retrievalAt:]

	for _, selector := range []string{
		".retrieval-instrument {",
		".retrieval-stale-jump {",
		".retrieval-flow {",
		".retrieval-analysis-grid {",
		".retrieval-scope-row {",
		".retrieval-scope-quiet {",
		".retrieval-pressure-grid {",
	} {
		require.Contains(t, retrievalCSS, selector)
	}

	stackAt := strings.Index(retrievalCSS, "@media (max-width: 1080px)")
	require.NotEqual(t, -1, stackAt)
	require.Contains(t, retrievalCSS[stackAt:], ".retrieval-instrument { grid-template-columns: 96px minmax(0, 1fr); }")
	require.Contains(t, retrievalCSS[stackAt:], ".retrieval-analysis-grid, .retrieval-pressure-grid { grid-template-columns: 1fr; }")

	phoneAt := strings.Index(retrievalCSS, "@media (max-width: 540px)")
	require.NotEqual(t, -1, phoneAt)
	require.Contains(t, retrievalCSS[phoneAt:], ".retrieval-instrument { grid-template-columns: 1fr;")
	require.Contains(t, retrievalCSS[phoneAt:], ".retrieval-scope-row { grid-template-columns: 1fr;")
}
