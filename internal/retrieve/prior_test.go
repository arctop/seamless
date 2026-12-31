package retrieve

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

func priorIDs(group []PriorHit) []string {
	out := make([]string, 0, len(group))
	for _, h := range group {
		out = append(out, h.ID)
	}
	return out
}

// An experiment's check reaches every part of the corpus, each in a group of
// its own: what was settled, this lab, the other labs, what else is known, and
// the work record.
func TestPriorWork_GroupsTheWholeCorpus(t *testing.T) {
	db := setupDB(t)
	ctx := context.Background()
	seedWorkRecord(t, db, "seam") // task, trial in lab "flywheel", findings
	insMem(t, db, "01DEC", "decision", "flywheel-watcher", "the flywheel poller gives way to the watcher", "seam")
	insMem(t, db, "01REF", "refuted", "flywheel-is-slow", "the flywheel was never the slow part", "")
	insMem(t, db, "01GOT", "gotcha", "flywheel-drift", "the flywheel drifts after an hour", "seam")
	insMem(t, db, "01OUT", "decision", "flywheel-elsewhere", "another project's flywheel", "other")
	now := time.Now().UTC()
	require.NoError(t, store.CreateTrial(ctx, db, core.Trial{
		ID: "01OTHERLAB", Lab: "gearbox", Title: "flywheel under load", ProjectSlug: "seam", CreatedAt: now}))
	require.NoError(t, store.CreateTrial(ctx, db, core.Trial{
		ID: "01SHOWN", Lab: "flywheel", Title: "flywheel at rest", ProjectSlug: "seam", CreatedAt: now}))
	svc := New(db, nil, budgets(), nil)

	got, err := svc.PriorWork(ctx, PriorInput{
		Query: "flywheel poller", Project: "seam", Lab: "flywheel", Shown: map[string]bool{"01SHOWN": true}})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"01DEC", "01REF"}, priorIDs(got.Decisions), "global in, another project's out")
	require.Equal(t, []string{"01WTRIAL"}, priorIDs(got.ThisLab), "a trial already shown is left out")
	require.Equal(t, []string{"01OTHERLAB"}, priorIDs(got.OtherLabs))
	require.Equal(t, []string{"01GOT"}, priorIDs(got.Knowledge))
	require.ElementsMatch(t, []string{"01WTASK", "01WSESS"}, priorIDs(got.Work))
	require.Len(t, got.IDs(), 7)
	for _, h := range got.Decisions {
		require.NotEmpty(t, h.MemoryKind, "the kind says how binding it is")
	}

	none, err := svc.PriorWork(ctx, PriorInput{Query: "zzqq", Project: "seam"})
	require.NoError(t, err)
	require.Empty(t, none.IDs())
	_, err = svc.PriorWork(ctx, PriorInput{Project: "seam"})
	require.Error(t, err)
}

// One group never crowds out another: a decision is found behind more notes and
// memories than recall would return, and another lab's trial behind a hundred
// of the asking lab's own.
func TestPriorWork_NoGroupCrowdsOutAnother(t *testing.T) {
	db := setupDB(t)
	ctx := context.Background()
	for i := range 40 {
		insMem(t, db, fmt.Sprintf("01R%03d", i), "reference", fmt.Sprintf("widget-fact-%d", i), "widget widget widget", "seam")
	}
	insMem(t, db, "01DEC", "decision", "settled", "a long line about many things which names the widget once near its end", "seam")
	now := time.Now().UTC()
	for i := range 100 {
		require.NoError(t, store.CreateTrial(ctx, db, core.Trial{
			ID: fmt.Sprintf("01T%03d", i), Lab: "widget", Title: "widget widget", ProjectSlug: "seam", CreatedAt: now}))
	}
	require.NoError(t, store.CreateTrial(ctx, db, core.Trial{
		ID: "01FAR", Lab: "gearbox", Title: "a sweep of everything", Actual: "the widget held, among much else that was seen",
		ProjectSlug: "seam", CreatedAt: now}))

	got, err := New(db, nil, budgets(), nil).PriorWork(ctx, PriorInput{Query: "widget", Project: "seam", Lab: "widget"})
	require.NoError(t, err)
	require.Equal(t, []string{"01DEC"}, priorIDs(got.Decisions))
	require.Equal(t, []string{"01FAR"}, priorIDs(got.OtherLabs))
	require.Len(t, got.ThisLab, priorGroupMax)
	require.Len(t, got.Knowledge, priorGroupMax)
}

// The work record has no embeddings, so one check asks the provider once.
func TestPriorWork_EmbedsOnce(t *testing.T) {
	db := setupDB(t)
	seedWorkRecord(t, db, "seam")
	calls := 0
	_, err := New(db, countingEmbedder{vec: []float32{1, 0}, calls: &calls}, budgets(), nil).
		PriorWork(context.Background(), PriorInput{Query: "flywheel", Project: "seam"})
	require.NoError(t, err)
	require.Equal(t, 1, calls)
}
