package console

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
)

// knHeadRe reads the Gardener head's count: pending, asked by you, background.
var knHeadRe = regexp.MustCompile(`<strong>(\d+)</strong>pending<small>(\d+) asked by you &middot; (\d+) background</small>`)

// Under a Source filter the head counted what the filter showed: "0 pending,
// 0 asked by you, 0 background" while every proposal waited. It counts the
// queue under every filter, and the rail counts what is shown.
func TestKnowGardener_TheHeadCountsTheQueueUnderEveryFilter(t *testing.T) {
	ctx, db, _, mux := newConsoleWithGardener(t)
	seeded := seedQueue(t, ctx, db) // four proposals, one of them asked for

	for _, path := range []string{
		"/console/gardener",
		"/console/gardener?src=you",
		"/console/gardener?src=auto",
		"/console/gardener?group=errors",
		"/console/gardener?group=errors&src=you", // matches nothing
		"/console/gardener/" + seeded[store.ProposalArchive].ID + "?src=you",
	} {
		body := getHTMLBody(t, mux, path)
		m := knHeadRe.FindStringSubmatch(body)
		require.NotNil(t, m, path)
		require.Equal(t, []string{"4", "1", "3"}, m[1:], path)
		require.Contains(t, body, `aria-label="4 proposals awaiting your decision"`, path)
	}

	// The filter still narrows the rail and the JSON's cards.
	require.Equal(t, 1, strings.Count(getHTMLBody(t, mux, "/console/gardener?src=you"), `class="rail-item gardener-row`))
	var asked gardenerData
	getJSON(t, mux, "/console/gardener?src=you&format=json", &asked)
	require.Len(t, asked.Cards, 1)
	require.Equal(t, 4, asked.PendingCount)
	require.Equal(t, 1, asked.RequestedCount)
	require.Equal(t, 3, asked.BackgroundCount)

	// The case the report saw: only background proposals, filtered to "you".
	ctx2, db2, _, mux2 := newConsoleWithGardener(t)
	_, err := store.CreateProposal(ctx2, db2, store.ProposalArchive, map[string]any{
		"key": "archive:KN1", "id": "KN1", "name": "old-note", "project": "seamless", "kind": "reference",
	})
	require.NoError(t, err)
	body := getHTMLBody(t, mux2, "/console/gardener?src=you")
	require.Equal(t, []string{"1", "0", "1"}, knHeadRe.FindStringSubmatch(body)[1:])
	require.Contains(t, body, "No proposal matches this filter")
}

// With no chat model the ask line linked to Settings, where no section sets
// one. It is one line with no link.
func TestKnowGardener_TheAskLineHasNoDeadLink(t *testing.T) {
	ctx, db, _, mux := newConsoleWithGardener(t)
	seedQueue(t, ctx, db)
	body := getHTMLBody(t, mux, "/console/gardener")
	at := strings.Index(body, `<p class="gardener-ask-off">`)
	require.NotEqual(t, -1, at)
	line := body[at : at+strings.Index(body[at:], "</p>")]
	require.Contains(t, line, "Asking for a cleanup in words needs a chat model.")
	require.NotContains(t, line, "<a ")
}

// The decision bar is pinned by the stylesheet alone; its markup keeps what
// the scripts and the keys bind to: the forms' routes, the next proposal's
// id, and the a and x keys on Apply and Dismiss.
func TestKnowGardener_ThePinnedBarKeepsWhatScriptsBindTo(t *testing.T) {
	ctx, db, _, mux := newConsoleWithGardener(t)
	seeded := seedQueue(t, ctx, db)
	id := seeded[store.ProposalToolError].ID
	frag := getHTMLBody(t, mux, "/console/gardener/"+id+"?reader=1")

	at := strings.Index(frag, `<footer class="gardener-reader-actions">`)
	require.NotEqual(t, -1, at)
	bar := frag[at:]
	end := strings.Index(bar, "</footer>")
	require.NotEqual(t, -1, end)
	require.Equal(t, "</article>", strings.TrimSpace(bar[end+len("</footer>"):]), "the bar is the sheet's last child: it sticks inside the sheet")
	bar = bar[:end]
	for _, want := range []string{
		`<form method="post" action="/console/gardener/` + id + `/dismiss">`,
		`<form method="post" action="/console/gardener/` + id + `/hide">`,
		`<form method="post" action="/console/gardener/` + id + `/apply">`,
		`data-reader-key="x" aria-keyshortcuts="x"`,
		`data-reader-key="a" aria-keyshortcuts="a"`,
	} {
		require.Contains(t, bar, want)
	}
	require.Equal(t, 3, strings.Count(bar, `<input type="hidden" name="next" value="`))
	require.Contains(t, frag, `<article class="reader-sheet gardener-sheet tone-`)

	css := knStatic(t, "console.css")
	// Two classes: .reader-sheet's own overflow: hidden comes later in the
	// file, and would make the sheet the bar's scroller.
	require.Contains(t, css, ".reader-sheet.gardener-sheet { overflow: clip; }")
	require.Contains(t, css, ".gardener-sheet > .gardener-reader-actions { position: sticky; bottom: 12px;")
}
