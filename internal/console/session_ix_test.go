package console

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
)

// TestSessionDetail_InteractionsSurface verifies the session timeline renders as
// the shared IX feed: server-rendered .ix-row rows, the kind-filter segments and
// the wall-clock strip, fetched by the page when the fold opens; a row's request
// and answer are its event's, fetched when the row opens.
func TestSessionDetail_InteractionsSurface(t *testing.T) {
	db, mux := newConsole(t)
	ctx := context.Background()
	rec := events.NewRecorder(db)

	id, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, store.CreateSession(ctx, db, core.Session{
		ID: id, Name: "cc/ixsurface", ProjectSlug: "seamless", Status: core.SessionCompleted,
		CreatedAt: now.Add(-time.Hour), UpdatedAt: now,
	}))

	// Two interaction-kind events (recorded oldest first) plus one non-interaction
	// event (memory.read) that the IX surface excludes but the counts still tally.
	_, err = rec.Record(ctx, core.Event{
		Kind: core.EventToolCall, SessionID: id,
		Payload: map[string]any{"tool": "memory_write", "args": map[string]any{"name": "watcher-race"}, "result": "ok"},
	})
	require.NoError(t, err)
	_, err = rec.Record(ctx, core.Event{
		Kind: core.EventMemoryRead, SessionID: id, ItemID: "01ABC", Payload: map[string]any{"name": "watcher-race"},
	})
	require.NoError(t, err)
	_, err = rec.Record(ctx, core.Event{
		Kind: core.EventHookPrompt, SessionID: id,
		Payload: map[string]any{"hook": "user-prompt-submit", "prompt": "why does the watcher race"},
	})
	require.NoError(t, err)

	// JSON projection: interaction rows are the two interaction-kind events, newest
	// first; the memory.read still counts under Reads and stays in the full Timeline.
	var d sessionDetail
	getJSON(t, mux, "/console/sessions/"+id+"?format=json", &d)
	require.Len(t, d.Interactions, 2, "only interaction-kind events become IX rows")
	require.Equal(t, "hook.prompt", d.Interactions[0].Kind, "IX rows are newest first")
	require.Len(t, d.Timeline, 3, "the full timeline still carries every event kind")
	require.Equal(t, 1, d.Reads, "the excluded memory.read is still counted")

	// The page folds the timeline and carries none of it: a long session has
	// hundreds of rows. ?part=timeline is what the fold fetches when it opens.
	page := getPeek(t, mux, "/console/sessions/"+id)
	require.Equal(t, http.StatusOK, page.Code)
	require.Contains(t, page.Body.String(), `data-timeline="/console/sessions/`+id+`?part=timeline"`)
	require.NotContains(t, page.Body.String(), "ix-row")
	bad := getPeek(t, mux, "/console/sessions/"+id+"?part=rows")
	require.Equal(t, http.StatusBadRequest, bad.Code)

	rr := getPeek(t, mux, "/console/sessions/"+id+"?part=timeline")
	require.Equal(t, http.StatusOK, rr.Code)
	body := rr.Body.String()
	require.NotContains(t, body, "<html", "a fragment, not a page")
	require.Contains(t, body, `id="ix-sfeed"`, "renders the shared IX feed container")
	require.Contains(t, body, `id="ix-skinds"`, "renders the kind-filter segments")
	require.Contains(t, body, `class="ptl-track"`, "renders the proportional wall-clock strip")
	require.NotContains(t, body, `class="ix-volume`, "the uniform-slice histogram is gone")
	require.Contains(t, body, "memory_write", "the tool label shows on its row")
	require.Contains(t, body, `<span class="ix-sum">watcher-race</span>`, "the row says what the call was about")
	require.NotContains(t, body, "why does the watcher race", "a row's own words come from its event when it opens")
	require.Contains(t, body, `data-event="/console/events/`+d.Interactions[0].ID+`?peek=1"`)
	require.Contains(t, body, `data-id="`, "rendered rows expose their event id to bucket navigation")
	require.Contains(t, body, `data-ts="`, "rendered rows expose precise timestamps for bucket matching")
	require.Contains(t, body, `data-ptl-anchor="`, "a block carries the trace row it jumps to")
}
