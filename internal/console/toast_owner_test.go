package console

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The toast has one owner and one timer, navigation.js. Two scripts drove it,
// each with a timer of its own: an Undo offered six seconds after an event's
// toast was gone in two, and an event took an Undo down at once.

// No other script and no template writes the toast or keeps a timer for it.
func TestToastOwner_NavigationAlone(t *testing.T) {
	require.Equal(t, 1, strings.Count(string(navigationJS), "toastTimer = setTimeout("))
	entries, err := fs.ReadDir(templateFS, "templates")
	require.NoError(t, err)
	for _, e := range entries {
		src := lvTemplate(t, e.Name())
		for _, own := range []string{"toastTimer", "toast.textContent", "toast.hidden =", "toast.classList"} {
			require.NotContains(t, src, own, "%s writes the toast itself: call SeamConsole.flash or SeamConsole.tell", e.Name())
		}
	}
	require.NotContains(t, string(attentionJS), "seam:ask")
	require.Contains(t, string(attentionJS), "shell.tell(ASKS[due.shift()]);")
	require.Contains(t, lvLiveScript(t), "function tell(event) { if (window.SeamConsole) window.SeamConsole.tell(event); }")
	// What left the Library's selection is news of the page's own: it waits for
	// a decision's Undo to go, and says nothing of the rows the decision wrote.
	restore := lvBody(t, string(staticFiles["page-library.js"].body), "function restore() {")
	lvInOrder(t, restore, "if (deciding) return;", "window.SeamConsole.tell({ text: ")
	require.NotContains(t, restore, "flash(")
}

// An event waits while a toast is up, the same words once, and shows when it
// is down, in the order it came. It never takes the Undo a decision's answer
// named, and one that the owner's own line took down early is said again.
func TestToastOwner_AnEventWaitsItsTurn(t *testing.T) {
	js := string(navigationJS)
	lvInOrder(t, lvBody(t, js, "function tell(event) {"),
		"if (!unsaid.some(function (other) { return other.text === event.text; })) unsaid.push(event);",
		"sayNext();")
	lvInOrder(t, lvBody(t, js, "function sayNext() {"),
		"if (!toast || !toast.hidden || !unsaid.length) return;",
		"var event = unsaid.shift();",
		"event.href && location.pathname !== event.href ? event : null, event);")
	lvInOrder(t, lvBody(t, js, "function dropToast(toast) {"),
		"if (toast.classList.contains('show')) return;", "toast.hidden = true;", "sayNext();")
	lvInOrder(t, lvBody(t, js, "function flash(message, tone, action, event) {"),
		"if (!event) {", "if (!action && tone !== 'error') action = offered;", "offered = earlier = null;", "}",
		"if (saying && !toast.hidden && Date.now() - saying.at < TOAST_MS) unsaid.unshift(saying.event);",
		"toast.textContent = message;")
	require.Contains(t, js, "    tell: tell,\n")
}
