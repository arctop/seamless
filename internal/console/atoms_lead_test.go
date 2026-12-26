package console

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

func TestBodyOpensWithDescription(t *testing.T) {
	desc := "Touch the cache only through the README, never by hand."
	for _, tc := range []struct {
		name, body, description string
		want                    bool
	}{
		{"the sentence, then more", desc + "\n\nNext step: redeploy the cache.", desc, true},
		{"the sentence in one paragraph with more", desc + " Then watch the canary.", desc, true},
		{"emphasis, case and punctuation aside", "**touch the cache** only through the `README`, never by hand: then watch it", desc, true},
		{"the same sentence alone", desc, desc, true},
		{"a body that says something else first", "# Why\n\n" + desc, desc, false},
		{"another sentence", "The cache is rebuilt nightly.", desc, false},
		{"a word that only starts alike", "deployments are frozen on Fridays", "deploy", false},
		{"the word, then a break", "deploy: frozen on Fridays", "deploy", true},
		{"no description", "anything", "", false},
		{"no body", "", desc, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, bodyOpensWithDescription(tc.body, tc.description))
		})
	}
}

func TestLeadOf(t *testing.T) {
	desc := "One line about it."
	require.Equal(t, "", leadOf(desc, desc+"\n\nAnd the rest.", true), "the body says it itself")
	require.Equal(t, desc, leadOf(desc, "Something else.\n\n"+desc, true))
	require.Equal(t, desc, leadOf(desc, desc, true), "an echo keeps its lead: no body is printed for it")
	require.Equal(t, desc, leadOf(desc, "", true))
	require.Equal(t, desc, leadOf(desc, desc+" More.", false), "a body that was not read hides nothing")
}

// A body that opens with its description printed the sentence twice in the
// panel: as the lead under the title, and again as the first paragraph. The
// panel and a note's page now print it once, and the JSON keeps both fields.
func TestLead_ADescriptionTheBodyOpensWithIsPrintedOnce(t *testing.T) {
	_, mgr, mux := newConsoleWithFiles(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Hour)
	desc := "Touch the cache only through the README, never by hand."
	write := func(name, body string) core.Memory {
		m, err := mgr.WriteMemory(ctx, core.Memory{
			ID: mustID(t), Kind: core.KindConstraint, Name: name, Description: desc, Project: "pay",
			Body: body, Created: at, Updated: at, ValidFrom: at,
		})
		require.NoError(t, err)
		return m
	}
	opens := write("opens-with-it", desc+"\n\nNext step: redeploy the cache.")
	other := write("says-more", "The cache is rebuilt nightly.")
	echo := write("only-the-sentence", desc)

	frag := getHTMLBody(t, mux, "/console/memories/"+opens.ID+"?peek=1")
	require.Equal(t, 1, strings.Count(frag, desc), "once, in the body")
	require.NotContains(t, frag, `class="peek-desc"`)
	require.Contains(t, frag, "Next step: redeploy the cache.")

	frag = getHTMLBody(t, mux, "/console/memories/"+other.ID+"?peek=1")
	require.Contains(t, frag, `<p class="peek-desc">`+desc+`</p>`, "a body that says something else keeps the lead")

	frag = getHTMLBody(t, mux, "/console/memories/"+echo.ID+"?peek=1")
	require.Contains(t, frag, `<p class="peek-desc">`+desc+`</p>`)
	require.Contains(t, frag, "No body beyond the description yet.")

	var d memoryDetail
	getJSON(t, mux, "/console/memories/"+opens.ID+"?format=json", &d)
	require.Equal(t, desc, d.Description, "the JSON keeps the description as stored")

	// A note: its panel and its own page.
	n, err := mgr.WriteNote(ctx, core.Note{
		ID: mustID(t), Title: "Cache rules", Slug: "cache-rules", Project: "pay", Description: desc,
		Body: desc + "\n\n## Why\n\nBecause the owner reviews it there.\n\n## How\n\nOpen the README.", Created: at, Updated: at,
	})
	require.NoError(t, err)
	frag = getHTMLBody(t, mux, "/console/notes/"+n.ID+"?peek=1")
	require.Equal(t, 1, strings.Count(frag, desc))
	require.NotContains(t, frag, `class="peek-desc"`)
	page := getHTMLBody(t, mux, "/console/notes/"+n.ID)
	require.NotContains(t, page, `class="item-lead"`)
	require.Equal(t, 1, strings.Count(page, desc), "the note's page prints it once too")
}

// The read panel had no star; the item's page had one. The panel's fragment
// of a memory and of a note now carries the star, posting the favorites
// route and coming back to the item.
func TestLead_ThePanelCarriesTheStar(t *testing.T) {
	_, mgr, mux := newConsoleWithFiles(t)
	at := time.Now().UTC().Add(-time.Hour)
	m := libMemory(t, mgr, core.KindGotcha, "pay", "pay-trap", at)
	n := libNote(t, mgr, "pay", "pay-notes", "Pay notes", at, nil)

	for _, tc := range []struct{ kind, path, id, noun string }{
		{"memory", "/console/memories/", m.ID, "memory"},
		{"note", "/console/notes/", n.ID, "note"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			frag := getHTMLBody(t, mux, tc.path+tc.id+"?peek=1")
			require.Contains(t, frag, `<form class="star-form" method="post" action="/console/favorites/`+tc.kind+`/`+tc.id+`">`)
			require.Contains(t, frag, `<input type="hidden" name="favorite" value="1">`)
			require.Contains(t, frag, `<input type="hidden" name="next" value="`+tc.path+tc.id+`">`)
			require.Contains(t, frag, `<button class="star" type="submit" aria-pressed="false" title="Star this `+tc.noun+`">`)

			require.Equal(t, http.StatusSeeOther, postFavorite(mux, tc.kind, tc.id, url.Values{"favorite": {"1"}}).Code)
			frag = getHTMLBody(t, mux, tc.path+tc.id+"?peek=1")
			require.Contains(t, frag, `<input type="hidden" name="favorite" value="0">`)
			require.Contains(t, frag, `<button class="star on" type="submit" aria-pressed="true" title="Unstar this `+tc.noun+`">`)
		})
	}
}

// The memory's own page and both library readers, once itempage.go and the
// two templates take the lead (the hub snippet of wave cn1226's agent know).
func TestLead_TheMemoryPageAndTheReadersPrintItOnce(t *testing.T) {
	_, mgr, mux := newConsoleWithFiles(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Hour)
	desc := "Touch the cache only through the README, never by hand."
	m, err := mgr.WriteMemory(ctx, core.Memory{
		ID: mustID(t), Kind: core.KindConstraint, Name: "opens-with-it", Description: desc, Project: "pay",
		Body: desc + "\n\nNext step: redeploy the cache.", Created: at, Updated: at, ValidFrom: at,
	})
	require.NoError(t, err)
	n, err := mgr.WriteNote(ctx, core.Note{
		ID: mustID(t), Title: "Cache rules", Slug: "cache-rules", Project: "pay", Description: desc,
		Body: desc + "\n\nAnd the rest.", Created: at, Updated: at,
	})
	require.NoError(t, err)

	page := getHTMLBody(t, mux, "/console/memories/"+m.ID)
	require.NotContains(t, page, `class="item-lead"`)
	require.Equal(t, 1, strings.Count(page, desc))
	for _, path := range []string{"/console/memories/" + m.ID + "?reader=1", "/console/notes/" + n.ID + "?reader=1"} {
		frag := getHTMLBody(t, mux, path)
		require.NotContains(t, frag, `class="reader-desc"`, path)
		require.Equal(t, 1, strings.Count(frag, desc), path)
	}
}
