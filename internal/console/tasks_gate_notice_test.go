package console

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// gnHeldGatedStep is a step in project demo that holder claimed for an hour,
// whose gate the holder then set; kind turns it into another kind after.
func gnHeldGatedStep(t *testing.T, db *sql.DB, holder string, kind core.TaskKind) string {
	t.Helper()
	ctx := context.Background()
	id := tkTask(t, db, "tk held "+string(kind), nil)
	now := time.Now().UTC()
	_, err := store.ClaimTask(ctx, db, id, holder, time.Hour, now)
	require.NoError(t, err)
	who, what := "owner", "approve the copy"
	patch := store.TaskPatch{Gate: &store.TaskGatePatch{Who: &who, What: &what}}
	if kind != core.TaskKindStep {
		patch.Kind = &kind
	}
	_, err = store.UpdateTask(ctx, db, id, patch, holder, now)
	require.NoError(t, err)
	return id
}

// Mark as handled clears the open gate of a step a live claim holds -- the
// gate waits on a person, not on the holder -- leaves the claim alone, and
// the holder is told once. A gate-kind task a claim holds is still refused.
func TestTkMarkAsHandled_AHeldStepsGateTellsItsHolder(t *testing.T) {
	db, mux := newConsole(t)
	ctx := context.Background()
	step := gnHeldGatedStep(t, db, "sessA", core.TaskKindStep)

	page := getHTMLBody(t, mux, "/console/tasks/"+step)
	require.Contains(t, page, "data-held-live", "the page still says who holds it")
	form := between(t, page, `data-gate-handle`, "<form", "</form>")
	require.Contains(t, form, `action="/console/tasks/`+step+`/gate/clear"`, "and offers Mark as handled")
	require.NotContains(t, page, `data-task-act="done"`)

	_, param, msg := tkFlash(t, tkPost(t, mux, "/console/tasks/"+step+"/gate/clear", url.Values{"note": {"signed"}, "mark": {gmMark(t, db, step)}}, false))
	require.Equal(t, "notice", param, msg)
	require.Equal(t, "Marked as handled: the step's gate is cleared.", msg)
	got := tkTaskByID(t, db, step)
	require.False(t, got.Gate.Open())
	require.Equal(t, "owner", got.Gate.ClearedBy)
	require.Equal(t, core.TaskInProgress, got.Status, "the claim is left alone")
	require.Equal(t, "sessA", got.ClaimedBy)
	require.Equal(t, map[string]any{"to": "in_progress", "from": "in_progress", "gate": "cleared", "by": "console"},
		tkTransitions(t, db, step)[0].Payload)

	pending, err := store.PendingClaimNotices(ctx, db, "sessA")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.Equal(t, store.ClaimGateCleared, pending[0].Reason)
	require.Equal(t, step, pending[0].ResourceID)
	require.NotContains(t, pending[0].Text(""), "signed", "never the gate's note")

	gate := gnHeldGatedStep(t, db, "sessB", core.TaskKindGate)
	rr := tkPost(t, mux, "/console/tasks/"+gate+"/gate/clear", nil, true)
	require.Equal(t, http.StatusConflict, rr.Code)
	require.Contains(t, rr.Body.String(), "has a live claim on this task")
	require.True(t, tkTaskByID(t, db, gate).Gate.Open())
	none, err := store.PendingClaimNotices(ctx, db, "sessB")
	require.NoError(t, err)
	require.Empty(t, none)
}
