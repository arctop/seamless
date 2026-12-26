package console

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Every row of Help's Keys tab sits in one of its sections' lists. Two rows
// added beside the sheet's card instead (p, then Enter) rendered as stray
// text in the overlay, outside every <dl>.
func TestKeysSheet_EveryRowSitsInItsList(t *testing.T) {
	sheet := lvBetween(t, lvTemplate(t, "help.html"), `<div class="help-tab" role="tabpanel" tabindex="0" id="help-keys"`, "{{end}}")
	// The rows are the registry's, drawn when Help opens (keys.js fill): the
	// template writes none, and the "Go to" part is a list for each place.
	require.NotContains(t, sheet, "<dt>", "the template writes no key row of its own")
	require.Equal(t, 1, strings.Count(sheet, `<div id="keys-goto"></div>`), "help.js puts a list per place in it")
	require.Contains(t, sheet, `<div class="keys-body" id="keys-list">`)
	require.Contains(t, string(helpJS), "var list = S.el('dl', links.map(function (a) {", "each place's rows are in a list of their own")
}

// While the read-in-place panel is open, the keys that act on the page
// behind it leave that page alone: the Gardener's a and x (library.js asks
// shellHoldsKey) and the / that focuses the page's filter (search.js).
func TestReadPanel_KeysBehindItStayPut(t *testing.T) {
	// The panel is a layer scope: a key of the page's scope (the default)
	// waits while it is open (keys.js allows).
	keys := string(keysJS)
	require.Contains(t, keys, "def.scope = def.scope || 'page';")
	require.Contains(t, keys, "return name === s.name || name === 'shell';")
	require.Contains(t, string(panelJS), "K.scope({ name: 'panel', rank: 30, kind: 'layer', typing: false, isOpen: isOpen, close: close });")
	lib := string(libraryJS)
	at := strings.Index(lib, "function decide(key, label) {")
	require.GreaterOrEqual(t, at, 0)
	body := lib[at : at+strings.Index(lib[at:], "\n  }\n")]
	require.NotContains(t, body, "scope:", "an open panel holds the Gardener's a and x")

	search := string(searchJS)
	slash := strings.Index(search, `key: '/',`)
	require.GreaterOrEqual(t, slash, 0)
	branch := search[slash : slash+strings.Index(search[slash:], "run: function")]
	require.NotContains(t, branch, "scope:", "an open panel keeps / from focusing the filter behind it")
}

// A peek fragment, what the panel draws, gets the hint-id pass a page
// gets: two equal hints in it are two tooltips, each its own button's.
func TestPeekFragment_RepeatedHintsGetTheirOwnIDs(t *testing.T) {
	_, svc := newTestService(t)
	frag := template.Must(template.New("peek_zz").Funcs(funcs).Parse(
		`{{define "peek-body"}}<p>{{hint "Same words."}}</p><p>{{hint "Same words."}}</p>{{end}}`))
	svc.fragments["zz-hints"] = frag
	rec := httptest.NewRecorder()
	svc.renderFragment(rec, httptest.NewRequest(http.MethodGet, "/console/memories/x?peek=1", nil), "zz-hints", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	id := hintID("", "Same words.")
	require.Equal(t, 1, strings.Count(body, `id="`+id+`"`), "the first hint keeps its id")
	require.Equal(t, 1, strings.Count(body, `id="`+id+`-2"`), "the second hint gets its own")
	require.Equal(t, 1, strings.Count(body, `aria-describedby="`+id+`-2"`), "and its button points at it")
}
