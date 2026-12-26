package console

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// A reported mishap raises a toast as its event arrives, in fixed words that
// link to the screen that acts on it: never the event's own text, so an
// agent's words are not what the toast says. The screen is a real route. What
// waits on the owner toasts the same way from the badges' counts, not from
// events (attention_test.go).
func TestChToastsLinkWhatWaitsOnTheOwner(t *testing.T) {
	js := lvLiveScript(t)
	asks := lvBetween(t, js, "  var ASKS = {", "  };")
	want := map[core.EventKind]string{
		core.EventAgentMishap: "'agent.mishap': { text: 'An agent reported a mishap.', href: '/console/mishaps', label: 'Review mishaps' }",
	}
	for _, line := range want {
		require.Contains(t, asks, line)
	}
	require.Len(t, regexp.MustCompile(`(?m)^    '[a-z_.]+': \{`).FindAllString(asks, -1), len(want), "the mishap alone")

	routes := consoleGETRoutes(t)
	for _, href := range regexp.MustCompile(`href: '([^']+)'`).FindAllStringSubmatch(asks, -1) {
		require.Contains(t, routes, href[1], "the toast links to a screen that exists")
	}

	onmessage := lvBody(t, js, "es.onmessage = function (ev) {")
	lvInOrder(t, onmessage,
		"if (Object.prototype.hasOwnProperty.call(ASKS, k)) tell(ASKS[k]);",
		"if (window.SEAM_NO_LIVE_REFRESH) return;") // a page that keeps its own view live still toasts
	// The toast is navigation.js's (toast_owner_test.go): the link is built,
	// never parsed, and stays as long as an action does.
	flash := lvBody(t, string(navigationJS), "function flash(message, tone, action, event) {")
	require.NotContains(t, flash, "innerHTML", "the link is built, never parsed")
	lvInOrder(t, flash,
		"toast.textContent = message;",
		"link.href = action.href;", "link.textContent = action.label;",
		"holdToast(toast, button || (event && event.href) ? ACTION_MS : TOAST_MS);")

	css := string(consoleCSS)
	require.Contains(t, css, "#live-toast:has(a) { pointer-events: auto; }", "a linked toast takes the pointer; a plain one lets clicks through")

	// Served as written.
	_, mux := newConsole(t)
	page := cspInlined(t, getPeek(t, mux, "/console/").Body.String())
	for _, line := range want {
		require.Contains(t, page, line)
	}
}
