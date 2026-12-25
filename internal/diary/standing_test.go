package diary

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// A plan thread carries its plan as it stands when the day is read, beside
// the progress of the day it tells: a past day's Progress stops at that day's
// end, and Now counts the steps as their rows are, the ones that moved or
// were added since included. A project thread has no plan and carries none.
func TestDay_APlanThreadCarriesItsPlanAsItStandsNow(t *testing.T) {
	f := dmOpen(t, time.UTC)
	day := f.at(2026, 11, 18, 9, 0)
	before, later := day.AddDate(0, 0, -2), day.AddDate(0, 0, 2)
	s := f.session(dmSession{Project: "example-ops", Created: day, Updated: day.Add(4 * time.Hour)})
	f.work(s, day, 60, 60_000, "claude-x", core.UsageThreadMain)

	// rollout: five steps before the day. The day closes one and claims one;
	// two days later a second closes, a third is dropped and a sixth is added.
	steps := make([]string, 5)
	for i := range steps {
		steps[i] = f.task("example-ops", "rollout", "step", before, "-")
	}
	f.move(steps[0], day.Add(10*time.Minute), s, "open", "done")
	f.move(steps[1], day.Add(20*time.Minute), s, "", "in_progress")
	f.move(steps[2], later, s, "open", "done")
	f.move(steps[3], later.Add(time.Minute), s, "open", "dropped")
	f.task("example-ops", "rollout", "added later", later.Add(2*time.Minute), "-")
	// A task outside any plan moved too: a project thread.
	loose := f.task("example-ops", "", "loose", before, "-")
	f.move(loose, day.Add(30*time.Minute), s, "open", "done")

	e := f.day(day)
	plan := dmThread(t, e, "plan:example-ops:rollout")
	require.Equal(t, &Progress{Start: Count{0, 5}, End: Count{1, 5}}, plan.Progress, "the day's own progress stops at its end")
	require.Equal(t, &Standing{Closed: 3, Total: 6, InProgress: 1, Open: 2}, plan.Now,
		"now: three closed (two done, one dropped), the claimed step in progress, the fifth and the added one open")
	require.Equal(t, plan.Now.Total, plan.Now.Closed+plan.Now.InProgress+plan.Now.Open)

	require.Nil(t, dmThread(t, e, "project:example-ops").Now, "a project thread has no plan to stand anywhere")
	raw, err := json.Marshal(dmThread(t, e, "project:example-ops"))
	require.NoError(t, err)
	require.NotContains(t, string(raw), `"now"`, "and its JSON carries no now, never a null")
	raw, err = json.Marshal(plan)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"now":{"closed":3,"total":6,"inProgress":1,"open":2}`)
}

// Through a handle that holds none of a plan's steps there is nothing to
// count: no standing, never a zeroed one.
func TestStanding_NoStepsHeldIsNil(t *testing.T) {
	s := &span{tasks: map[string]store.DiaryTask{"a": {ID: "a", Status: core.TaskOpen}}}
	require.Nil(t, s.standing(nil))
	require.Nil(t, s.standing([]string{"gone"}))
	require.Equal(t, &Standing{Total: 1, Open: 1}, s.standing([]string{"a", "gone"}))
}
