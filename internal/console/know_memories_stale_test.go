package console

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
)

// knStaleStarRe finds the stars the Knowledge sky marks as going stale.
var knStaleStarRe = regexp.MustCompile(`<g id="s-([0-9A-Z]+)"[^>]*data-s="1"`)

// The sky's stale filter listed 80 memories and said "64 more not listed",
// and its one link opened the unfiltered Memories list. The list now takes
// the same filter (?stale=1): the rows it draws are the stars the sky marks,
// every control keeps the filter, and Clear and the chip drop it.
func TestKnowMemories_StaleFilterListsWhatTheSkyMarks(t *testing.T) {
	db, mgr, mux := newConsoleWithFiles(t)
	ctx := context.Background()
	now := time.Now().UTC()
	rec := events.NewRecorder(db)
	old := now.AddDate(0, 0, -200)
	write := func(kind core.MemoryKind, project, name string, updated time.Time) core.Memory {
		m, err := mgr.WriteMemory(ctx, core.Memory{
			ID: mustID(t), Kind: kind, Name: name, Description: "d", Project: project,
			Body: "b", Created: old, Updated: updated, ValidFrom: old,
		})
		require.NoError(t, err)
		return m
	}
	inject := func(m core.Memory, at time.Time) {
		_, err := rec.Record(ctx, core.Event{Kind: core.EventInjected, TS: at, Payload: map[string]any{"item_ids": []any{m.ID}, "hook": "session-start"}})
		require.NoError(t, err)
	}
	inject(write(core.KindGotcha, "pay", "reached-today", old), now.Add(-2*time.Hour))
	quiet := write(core.KindGotcha, "pay", "quiet-for-four-months", old)
	inject(quiet, now.AddDate(0, 0, -120))
	never := write(core.KindRunbook, "web", "never-and-old", old)
	write(core.KindGotcha, "web", "updated-this-week", now.AddDate(0, 0, -5))
	_, err := rec.Record(ctx, core.Event{Kind: core.EventMemoryRead, TS: now.AddDate(0, 0, -3), ItemID: write(core.KindGotcha, "pay", "read-this-week", old).ID})
	require.NoError(t, err)

	// The sky marks two stars; the list under the filter draws those two.
	var marked []string
	for _, m := range knStaleStarRe.FindAllStringSubmatch(getPeek(t, mux, skyPath+"?chart=1").Body.String(), -1) {
		marked = append(marked, m[1])
	}
	require.ElementsMatch(t, []string{quiet.ID, never.ID}, marked, "the fixture: the sky's going-stale stars")

	body := getHTMLBody(t, mux, "/console/library?stale=1&type=memories")
	require.ElementsMatch(t, marked, mlRows(body), "the list is the sky's set")
	require.Contains(t, body, "<strong>2</strong>of 5 active", "the head says it is filtered")
	require.Contains(t, body, `<a class="lib-flag on" href="/console/library?type=memories" title="Show every memory again">`, "the chip is on, and its link drops the filter")
	require.Contains(t, body, `Going stale<span class="n">2</span>`)
	require.Contains(t, body, `<a class="lib-clear" href="/console/library?type=memories"`, "Clear drops it too")
	require.Contains(t, body, `<input type="hidden" name="stale" value="1">`, "typing in the filter keeps it")

	// A row names no list: the place query does not know this filter.
	require.Equal(t, "/console/memories/"+quiet.ID, mlRowHref(t, body, quiet.ID))

	// Every other control keeps the filter.
	chips := mlChips(body)
	require.Equal(t, mlChipRow{Href: "/console/library?kind=runbook&stale=1&type=memories", Count: "1"}, chips["runbook"])
	require.Equal(t, mlChipRow{Href: "/console/library?kind=gotcha&stale=1&type=memories", Count: "1"}, chips["gotcha"])
	require.Contains(t, body, `href="/console/library?sort=name&amp;stale=1&amp;type=memories"`, "a sort keeps it")
	require.Contains(t, body, `href="/console/library?fav=1&amp;stale=1&amp;type=memories"`, "Starred keeps it")
	require.Contains(t, body, `href="/console/library?stale=1&amp;surfaced=never&amp;type=memories"`, "Never surfaced keeps it")
	require.Contains(t, body, `href="/console/library?project=web&amp;stale=1&amp;type=memories"`, "the project switcher keeps it")

	// With a project and a kind, as the sky's link carries them.
	require.Equal(t, []string{never.ID}, mlRows(getHTMLBody(t, mux, "/console/library?kind=runbook&project=web&stale=1&type=memories")))
	require.Empty(t, mlRows(getHTMLBody(t, mux, "/console/library?kind=gotcha&project=web&stale=1&type=memories")))

	// Unfiltered, the chip offers the filter with what it would show.
	body = getHTMLBody(t, mux, "/console/library?type=memories")
	require.Len(t, mlRows(body), 5)
	title := fmt.Sprintf("Show only memories going stale: not updated, not read and reaching no agent for %d days", stDefaultStaleDays)
	require.Contains(t, body, `<a class="lib-flag" href="/console/library?stale=1&amp;type=memories" title="`+title+`">`)
	require.Contains(t, body, `Going stale<span class="n">2</span>`)
	require.Equal(t, "/console/memories/"+quiet.ID+"?sort=recent", mlRowHref(t, body, quiet.ID), "an unfiltered row still names its list")

	// The JSON answer is filtered alike, and says so.
	var data memoriesData
	getJSON(t, mux, "/console/memories?stale=1&format=json", &data)
	require.True(t, data.Stale)
	require.Equal(t, 2, data.ActiveCount)
	require.Equal(t, 5, data.Total)
	getJSON(t, mux, "/console/memories?format=json", &data)
	require.Equal(t, 5, data.ActiveCount)

	// A value the list cannot read is refused, never taken for a default.
	rr := getPeek(t, mux, "/console/library?stale=yes&type=memories")
	require.Equal(t, http.StatusBadRequest, rr.Code)
	require.Contains(t, rr.Body.String(), "valid values are 1 (or omit)")

	// A stale memory's own page still opens from the list's link.
	page := getHTMLBody(t, mux, "/console/memories/"+quiet.ID)
	require.True(t, strings.Contains(page, `data-item="memory"`))
}

// With nothing going stale the chip is not drawn, and the filter says that
// nothing matches instead of looking like an empty library.
func TestKnowMemories_StaleFilterWithNothingStale(t *testing.T) {
	_, mgr, mux := newConsoleWithFiles(t)
	mlMemoryAt(t, mgr, core.KindGotcha, "pay", "fresh", time.Now().UTC().Add(-time.Hour))

	body := getHTMLBody(t, mux, "/console/library?type=memories")
	require.NotContains(t, body, "Going stale")

	body = getHTMLBody(t, mux, "/console/library?stale=1&type=memories")
	require.Empty(t, mlRows(body))
	require.Contains(t, body, "Going stale", "the chip stays while its filter is on")
	require.Contains(t, body, "memories match these filters")
}
