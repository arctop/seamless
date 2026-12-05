package console

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
)

// wgPlanRow is the board's JSON row for one plan, or nil.
func wgPlanRow(data plansData, project, slug string) *planRow {
	for i := range data.Rows {
		if data.Rows[i].Project == project && data.Rows[i].Slug == slug {
			return &data.Rows[i]
		}
	}
	return nil
}

// A composed plan with a narrative and no steps is on the active board; once
// its narrative is marked abandoned -- the stalled-plan pass's empty-plan
// settlement -- it leaves the board for the Shipped fold, and back again when
// the tag is taken off (the undo).
func TestWgPlansBoard_AbandonedNarrativeLeavesTheActiveBoard(t *testing.T) {
	db, mgr, mux := newConsoleWithFiles(t)
	quiet := time.Now().UTC().AddDate(0, 0, -60)
	n := pvbNote(t, mgr, "example-ops", "plan-idea", "An idea nobody started", "idea", quiet)

	var data plansData
	getJSON(t, mux, "/console/plans?format=json&w=all", &data)
	row := wgPlanRow(data, "example-ops", "idea")
	require.NotNil(t, row)
	require.NotEqual(t, planStateShipped, row.State, "a narrative with no steps is active")

	retag := func(tags func([]string) []string) {
		t.Helper()
		idx, ok, err := store.NoteByID(context.Background(), db, n.ID)
		require.NoError(t, err)
		require.True(t, ok)
		_, err = mgr.MutateNote(context.Background(), idx.FilePath, func(_ context.Context, note core.Note) (core.Note, error) {
			note.Tags = tags(note.Tags)
			note.Updated = time.Now().UTC()
			return note, nil
		})
		require.NoError(t, err)
	}
	retag(func(tags []string) []string { return plans.SetStatusTag(tags, plans.StatusAbandoned) })
	data = plansData{}
	getJSON(t, mux, "/console/plans?format=json&w=all", &data)
	row = wgPlanRow(data, "example-ops", "idea")
	require.NotNil(t, row)
	require.Equal(t, planStateShipped, row.State, "settled: off the active board")
	page := getHTMLBody(t, mux, "/console/plans")
	require.Equal(t, planStateShipped, pvbGroupOf(t, page, "example-ops", "idea"))

	retag(func(tags []string) []string {
		out := plans.SetStatusTag(tags, "")
		return out[:len(out)-1]
	})
	data = plansData{}
	getJSON(t, mux, "/console/plans?format=json&w=all", &data)
	row = wgPlanRow(data, "example-ops", "idea")
	require.NotNil(t, row)
	require.NotEqual(t, planStateShipped, row.State, "the undo puts it back")
}

// A pending settle_plan proposal marks its plan on the board, as the other
// plan settlements do.
func TestWgPlansBoard_PendingSettlePlanMarksThePlan(t *testing.T) {
	db, mgr, mux := newConsoleWithFiles(t)
	quiet := time.Now().UTC().AddDate(0, 0, -40)
	pvbNote(t, mgr, "example-ops", "plan-rollout", "Roll out", "rollout", quiet)
	pvbStep(t, db, "example-ops", "rollout", "the last step", quiet, nil)
	page := getHTMLBody(t, mux, "/console/plans")
	require.NotContains(t, pvbCard(t, page, "example-ops", "rollout"), ">stale?</a>")

	_, err := store.CreateProposal(context.Background(), db, store.ProposalSettlePlan, map[string]any{
		"key": "settle_plan:example-ops:rollout:1", "variant": "stalled", "project": "example-ops", "slug": "rollout",
	})
	require.NoError(t, err)
	page = getHTMLBody(t, mux, "/console/plans")
	require.Contains(t, pvbCard(t, page, "example-ops", "rollout"), ">stale?</a>")
}
