package diary

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// sincePlan is the change of the plan slug in project, which must be there.
func sincePlan(t *testing.T, c Changes, project, slug string) PlanChange {
	t.Helper()
	for _, p := range c.Plans {
		if p.Project == project && p.Slug == slug {
			return p
		}
	}
	require.Failf(t, "no change", "plan %s in %s did not move: %+v", slug, project, c.Plans)
	return PlanChange{}
}

// sinceTask is the change of the task id, and whether it moved.
func sinceTask(c Changes, id string) (TaskChange, bool) {
	for _, tc := range c.Tasks {
		if tc.ID == id {
			return tc, true
		}
	}
	return TaskChange{}, false
}

// gate sets a task's gate on its row and records the transition that set it.
func (f *dmFixture) gate(task string, at time.Time, who string) {
	f.tb.Helper()
	var project string
	require.NoError(f.tb, f.ex.QueryRowContext(f.ctx, `SELECT project_slug FROM tasks WHERE id = ?`, task).Scan(&project))
	f.exec(`UPDATE tasks SET gate_who = ?, gate_what = 'answer', gate_cleared_at = NULL WHERE id = ?`, who, task)
	f.event(core.EventTaskTransition, at, "", project, task, map[string]any{"to": "open", "from": "open", "gate": "set"})
}

// A plan that moved since the stamp says what moved: the steps that closed
// and where the plan stands now, the claim, the gate that now waits on the
// owner and the step that was added, each from the task's status at the
// stamp against its row now. What happened before the stamp is not news.
func TestSince_APlanThatMovedSaysWhat(t *testing.T) {
	f := dmOpen(t, time.UTC)
	stamp := f.at(2026, 11, 18, 9, 0)
	before, now := stamp.Add(-48*time.Hour), stamp.Add(9*time.Hour)
	s := f.session(dmSession{Project: "example-ops", Created: before, Updated: now})

	steps := make([]string, 5)
	for i, title := range []string{"Draft the schema", "Write the migration", "Benchmark the replay", "Ask about retention", "Ship the rollout"} {
		steps[i] = f.task("example-ops", "rollout", title, before, "-")
	}
	// Before the stamp: the first step closed. It is not news.
	f.move(steps[0], stamp.Add(-time.Hour), s, "open", "done")
	// Since: the second closed, the third was claimed, the fourth now waits
	// on the owner, and a sixth was added.
	f.move(steps[1], stamp.Add(time.Hour), s, "open", "done")
	f.move(steps[2], stamp.Add(2*time.Hour), s, "", "in_progress")
	f.gate(steps[3], stamp.Add(3*time.Hour), "owner")
	added := f.task("example-ops", "rollout", "Write the runbook", stamp.Add(4*time.Hour), s)
	// A task outside any plan closed too.
	loose := f.task("example-ops", "", "Rotate the staging key", before, "-")
	f.move(loose, stamp.Add(5*time.Hour), s, "open", "done")

	c, err := Since(f.ctx, f.db, stamp, now)
	require.NoError(t, err)
	require.Len(t, c.Plans, 1)
	p := sincePlan(t, c, "example-ops", "rollout")
	require.Equal(t, Count{Closed: 1, Total: 5}, p.Start, "one of five closed at the stamp")
	require.Equal(t, Count{Closed: 2, Total: 6}, p.End, "two of six now: the plan card's own count")
	require.False(t, p.Shipped)
	require.False(t, p.New)
	require.Equal(t, "Write the migration closed, 2 of 6 now; Benchmark the replay was claimed; "+
		"Ask about retention now waits on you; Write the runbook was added", p.Line)
	require.True(t, p.At.Equal(stamp.Add(4*time.Hour)), "the plan last changed when its last step did")
	var ids []string
	for _, st := range p.Steps {
		ids = append(ids, st.ID)
	}
	require.Equal(t, []string{steps[1], steps[2], steps[3], added}, ids, "its steps that moved, in the order they last changed")

	require.Len(t, c.Tasks, 5, "the four steps and the task outside the plan")
	require.Equal(t, loose, c.Tasks[0].ID, "most recent change first")
	_, moved := sinceTask(c, steps[0])
	require.False(t, moved, "the step that closed before the stamp did not move since")
	for id, want := range map[string]string{
		steps[1]: "closed", steps[2]: "claimed", steps[3]: "now waits on you", added: "created", loose: "closed",
	} {
		tc, ok := sinceTask(c, id)
		require.True(t, ok, id)
		require.Equal(t, want, tc.What(), tc.Title)
	}
	claimed, _ := sinceTask(c, steps[2])
	require.Equal(t, "open", claimed.From, "a claim records no from: the task was open before its first transition")
	require.Equal(t, "in_progress", claimed.To)
	created, _ := sinceTask(c, added)
	require.Empty(t, created.From, "created since the stamp: it had no status then")

	raw, err := json.Marshal(c)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"line":"Write the migration closed, 2 of 6 now;`)
	require.NotContains(t, string(raw), "token", "the span since a moment carries no usage figure")
	require.NotContains(t, string(raw), "minutes")
}

// The step's own example: a claim and nothing else reads "... was claimed;
// nothing closed".
func TestSince_AClaimAndNothingClosed(t *testing.T) {
	f := dmOpen(t, time.UTC)
	stamp := f.at(2026, 11, 18, 9, 0)
	s := f.session(dmSession{Project: "example-ops", Created: stamp, Updated: stamp})
	bench := f.task("example-ops", "search-v2", "The benchmark", stamp.Add(-24*time.Hour), "-")
	f.task("example-ops", "search-v2", "The index", stamp.Add(-24*time.Hour), "-")
	f.move(bench, stamp.Add(time.Hour), s, "", "in_progress")

	c, err := Since(f.ctx, f.db, stamp, stamp.Add(2*time.Hour))
	require.NoError(t, err)
	require.Equal(t, "The benchmark was claimed; nothing closed", sincePlan(t, c, "example-ops", "search-v2").Line)
}

// A task the span changed and changed back, a claim that was only renewed
// and an update that moved no status are not moves: no mark, no line.
func TestSince_AChangeAndBackIsNoMove(t *testing.T) {
	f := dmOpen(t, time.UTC)
	stamp := f.at(2026, 11, 18, 9, 0)
	before := stamp.Add(-24 * time.Hour)
	s := f.session(dmSession{Project: "example-ops", Created: before, Updated: stamp})

	back := f.task("example-ops", "rollout", "claimed and released", before, "-")
	f.move(back, stamp.Add(time.Hour), s, "", "in_progress")
	f.event(core.EventTaskTransition, stamp.Add(2*time.Hour), s, "example-ops", back, map[string]any{"to": "open", "released": true})
	f.exec(`UPDATE tasks SET status = 'open' WHERE id = ?`, back)

	held := f.task("example-ops", "rollout", "held throughout", before, "-")
	f.move(held, stamp.Add(-time.Hour), s, "", "in_progress")
	f.move(held, stamp.Add(time.Hour), s, "", "in_progress") // the claim renewed

	edited := f.task("example-ops", "rollout", "edited", before, "-")
	f.move(edited, stamp.Add(time.Hour), s, "open", "open")

	// A gate set and cleared again by its task closing is the close alone.
	gated := f.task("example-ops", "", "gated then dropped", before, "-")
	f.gate(gated, stamp.Add(time.Hour), "owner")
	f.move(gated, stamp.Add(2*time.Hour), s, "open", "dropped")

	c, err := Since(f.ctx, f.db, stamp, stamp.Add(3*time.Hour))
	require.NoError(t, err)
	require.Empty(t, c.Plans, "nothing of the plan is where it was not: %+v", c.Plans)
	require.Len(t, c.Tasks, 1)
	require.Equal(t, gated, c.Tasks[0].ID)
	require.Equal(t, "dropped", c.Tasks[0].What())
	require.Empty(t, c.Tasks[0].Waits, "a closed task waits on nobody")
}

// Shipping, a new plan, a release, a reopening and a capture's approval, each
// in its plan's line.
func TestSince_ShippedNewReleasedReopenedApproved(t *testing.T) {
	f := dmOpen(t, time.UTC)
	stamp := f.at(2026, 11, 18, 9, 0)
	before, now := stamp.Add(-24*time.Hour), stamp.Add(8*time.Hour)
	s := f.session(dmSession{Project: "example-web", Created: before, Updated: now})

	// shipping: two steps, one closed before, the last closes since.
	a := f.task("example-web", "shipping", "First", before, "-")
	b := f.task("example-web", "shipping", "Last", before, "-")
	f.move(a, stamp.Add(-time.Hour), s, "open", "done")
	f.move(b, stamp.Add(time.Hour), s, "open", "done")

	// fresh: every step created since, one of them claimed.
	f.task("example-web", "fresh", "One", stamp.Add(2*time.Hour), s)
	two := f.task("example-web", "fresh", "Two", stamp.Add(2*time.Hour), s)
	f.move(two, stamp.Add(3*time.Hour), s, "", "in_progress")

	// churn: a step in progress at the stamp was released, a closed one
	// reopened, and one was dropped.
	rel := f.task("example-web", "churn", "Released step", before, "-")
	f.move(rel, stamp.Add(-2*time.Hour), s, "", "in_progress")
	f.event(core.EventTaskTransition, stamp.Add(time.Hour), s, "example-web", rel, map[string]any{"to": "open", "released": true})
	f.exec(`UPDATE tasks SET status = 'open' WHERE id = ?`, rel)
	reo := f.task("example-web", "churn", "Reopened step", before, "-")
	f.move(reo, stamp.Add(-2*time.Hour), s, "open", "done")
	f.move(reo, stamp.Add(2*time.Hour), s, "done", "open")
	drop := f.task("example-web", "churn", "Dropped step", before, "-")
	f.move(drop, stamp.Add(3*time.Hour), s, "open", "dropped")

	// drafted: captured, then approved, with no step; and a plan with steps
	// whose capture was presented while none of them moved.
	f.event(core.EventPlanCaptured, stamp.Add(time.Hour), s, "example-web", "", map[string]any{"plan_slug": "drafted", "title": "Drafted"})
	f.event(core.EventPlanApproved, stamp.Add(2*time.Hour), s, "example-web", "", map[string]any{"plan_slug": "drafted", "title": "Drafted"})
	f.event(core.EventPlanCaptured, stamp.Add(3*time.Hour), s, "example-web", "", map[string]any{"plan_slug": "drafted", "title": "Drafted"})
	f.task("example-web", "waiting", "Untouched", before, "-")
	f.event(core.EventPlanPresented, stamp.Add(4*time.Hour), s, "example-web", "", map[string]any{"plan_slug": "waiting"})

	c, err := Since(f.ctx, f.db, stamp, now)
	require.NoError(t, err)

	ship := sincePlan(t, c, "example-web", "shipping")
	require.True(t, ship.Shipped)
	require.Equal(t, "Shipped: Last closed, 2 of 2 now", ship.Line)

	fresh := sincePlan(t, c, "example-web", "fresh")
	require.True(t, fresh.New)
	require.Equal(t, Count{}, fresh.Start)
	require.Equal(t, "New plan: 2 steps; Two was claimed", fresh.Line)

	churn := sincePlan(t, c, "example-web", "churn")
	require.Equal(t, "Dropped step was dropped; Reopened step was reopened; Released step was released; nothing closed", churn.Line)
	require.Equal(t, Count{Closed: 1, Total: 3}, churn.Start, "the reopened step was closed at the stamp")
	require.Equal(t, Count{Closed: 1, Total: 3}, churn.End, "the dropped step is closed now")

	require.Equal(t, DraftedApproved, sincePlan(t, c, "example-web", "drafted").Drafted, "the furthest stage, whatever came after")
	require.Equal(t, "Approved", sincePlan(t, c, "example-web", "drafted").Line)
	require.Equal(t, "Presented for your approval; no step moved", sincePlan(t, c, "example-web", "waiting").Line)

	var order []string
	for _, p := range c.Plans {
		order = append(order, p.Slug)
	}
	require.Equal(t, []string{"waiting", "churn", "drafted", "fresh", "shipping"}, order, "most recent change first; a tie by slug")
}

// The line counts when more than one step did the same thing, quotes a long
// title cut, shows an agent's " -- " as the console does, and counts what
// does not fit.
func TestSinceLine_Composition(t *testing.T) {
	step := func(title string, set func(*TaskChange)) TaskChange {
		c := TaskChange{Title: title}
		set(&c)
		return c
	}
	closedStep := func(c *TaskChange) { c.Closed = true }
	claimedStep := func(c *TaskChange) { c.Claimed = true }
	long := "Benchmark the replay protection and the dedupe store under load -- phase two"
	for _, tc := range []struct {
		name string
		in   PlanChange
		want string
	}{
		{"two closed", PlanChange{End: Count{Closed: 5, Total: 7}, Steps: []TaskChange{step("a", closedStep), step("b", closedStep), step("c", claimedStep)}},
			"2 steps closed, 5 of 7 now; c was claimed"},
		{"two claimed", PlanChange{End: Count{Closed: 0, Total: 4}, Steps: []TaskChange{step("a", claimedStep), step("b", claimedStep)}},
			"2 steps claimed; nothing closed"},
		{"a long title", PlanChange{End: Count{Closed: 0, Total: 1}, Steps: []TaskChange{step(long, claimedStep)}},
			"Benchmark the replay protection and the dedupe… was claimed; nothing closed"},
		{"an agent's dash", PlanChange{End: Count{Closed: 1, Total: 1}, Steps: []TaskChange{step("Schema -- events", closedStep)}},
			"Schema: events closed, 1 of 1 now"},
		{"waits on someone else", PlanChange{End: Count{Total: 2}, Steps: []TaskChange{step("the review", func(c *TaskChange) { c.Waits = "reviewer:dana" })}},
			"The review now waits on reviewer:dana; nothing closed"},
		{"waits on several", PlanChange{End: Count{Total: 3}, Steps: []TaskChange{
			step("a", func(c *TaskChange) { c.Waits = "owner" }), step("b", func(c *TaskChange) { c.Waits = "owner" }),
			step("c", func(c *TaskChange) { c.Waits = "reviewer:dana" }), step("d", func(c *TaskChange) { c.Waits = "ci" })}},
			"2 steps now wait on you; 2 steps now wait on other people; nothing closed"},
		{"a gate cleared", PlanChange{End: Count{Total: 2}, Steps: []TaskChange{step("the review", func(c *TaskChange) { c.Answered = true })}},
			"The gate on the review was cleared; nothing closed"},
		{"more than fits", PlanChange{End: Count{Closed: 1, Total: 9}, Steps: []TaskChange{
			step("a", closedStep), step("b", func(c *TaskChange) { c.Dropped = true }), step("c", func(c *TaskChange) { c.Reopened = true }),
			step("d", claimedStep), step("e", func(c *TaskChange) { c.Created = true }), step("f", func(c *TaskChange) { c.Released = true })}},
			"A closed, 1 of 9 now; b was dropped; c was reopened; 3 more changes"},
		{"captured only", PlanChange{Drafted: DraftedCaptured}, "Captured"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, SinceLine(tc.in))
		})
	}
	require.LessOrEqual(t, len([]rune(sinceTitle(long))), sinceTitleRunes)

	// Tasks outside a plan read the same way, with no plan to stand anywhere.
	require.Empty(t, SinceTasksLine(nil))
	require.Equal(t, "Rotate the staging key closed", SinceTasksLine([]TaskChange{step("Rotate the staging key", closedStep)}))
	require.Equal(t, "2 tasks closed; c was claimed", SinceTasksLine([]TaskChange{step("a", closedStep), step("b", closedStep), step("c", claimedStep)}))
	require.Equal(t, "2 tasks claimed", SinceTasksLine([]TaskChange{step("a", claimedStep), step("b", claimedStep)}), "no \"nothing closed\" outside a plan")
}

// The span since a moment is the day model's task and plan half alone: it
// reads no usage, so it answers with the ledger's tables gone, where a day
// does not.
func TestSince_ReadsNoUsage(t *testing.T) {
	f := dmOpen(t, time.UTC)
	stamp := f.at(2026, 11, 18, 0, 0)
	s := f.session(dmSession{Project: "example-ops", Created: stamp, Updated: stamp.Add(time.Hour)})
	f.work(s, stamp.Add(time.Hour), 30, 9_000, "claude-x", core.UsageThreadMain)
	step := f.task("example-ops", "rollout", "The step", stamp.Add(-time.Hour), "-")
	f.move(step, stamp.Add(time.Hour), s, "open", "done")

	f.exec(`DROP TABLE session_usage`)
	f.exec(`DROP TABLE session_run`)
	c, err := Since(f.ctx, f.db, stamp, stamp.Add(24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, "The step closed, 1 of 1 now", sincePlan(t, c, "example-ops", "rollout").Line[len("Shipped: "):])
	_, err = dayAt(f.ctx, f.db, stamp, stamp.Add(24*time.Hour), time.UTC)
	require.Error(t, err, "the control: a day reads the ledger")
}

// Over a span that is one whole day, read at its end, a plan's progress is
// the day's own: one replay rule tells both.
func TestSince_AgreesWithTheDay(t *testing.T) {
	f := dmOpen(t, time.UTC)
	day := f.at(2026, 11, 18, 0, 0)
	end := day.AddDate(0, 0, 1)
	before := day.Add(-48 * time.Hour)
	s := f.session(dmSession{Project: "example-ops", Created: day, Updated: day.Add(4 * time.Hour)})
	f.work(s, day.Add(time.Hour), 60, 60_000, "claude-x", core.UsageThreadMain)
	steps := make([]string, 4)
	for i := range steps {
		steps[i] = f.task("example-ops", "rollout", "step", before, "-")
	}
	f.move(steps[0], day.Add(-time.Hour), s, "open", "done")
	f.move(steps[1], day.Add(time.Hour), s, "open", "done")
	f.move(steps[2], day.Add(2*time.Hour), s, "", "in_progress")
	f.task("example-ops", "rollout", "added", day.Add(3*time.Hour), s)

	e, err := dayAt(f.ctx, f.db, day, end, time.UTC)
	require.NoError(t, err)
	thread := dmThread(t, e, "plan:example-ops:rollout")
	c, err := Since(f.ctx, f.db, day, end)
	require.NoError(t, err)
	p := sincePlan(t, c, "example-ops", "rollout")
	require.Equal(t, thread.Progress.Start, p.Start)
	require.Equal(t, thread.Progress.End, p.End)
	require.Equal(t, thread.Shipped, p.Shipped)
	moved := 0
	for _, m := range thread.Moved {
		if m.From != m.To {
			moved++
		}
	}
	require.Len(t, p.Steps, moved, "the steps the day moved are the steps that moved since its start")
}

// Through the console's filtered handle a locked project's plan and tasks
// are absent from the read itself; and a span that has not begun reads
// nothing.
func TestSince_LockedProjectIsAbsent(t *testing.T) {
	f := dmOpen(t, time.UTC)
	stamp := f.at(2026, 11, 18, 9, 0)
	f.project("example-finance", false)
	f.project("example-ops", false)
	s := f.session(dmSession{Project: "example-ops", Created: stamp, Updated: stamp})
	hidden := f.task("example-finance", "audit", "The ledger review", stamp.Add(-time.Hour), "-")
	shown := f.task("example-ops", "rollout", "The step", stamp.Add(-time.Hour), "-")
	f.move(hidden, stamp.Add(time.Hour), s, "open", "done")
	f.move(shown, stamp.Add(time.Hour), s, "open", "done")

	all, err := Since(f.ctx, f.db, stamp, stamp.Add(2*time.Hour))
	require.NoError(t, err)
	require.Len(t, all.Plans, 2)

	view, err := store.OpenView(f.path, []string{"example-finance"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	c, err := Since(f.ctx, view, stamp, stamp.Add(2*time.Hour))
	require.NoError(t, err)
	require.Len(t, c.Plans, 1)
	require.Equal(t, "rollout", c.Plans[0].Slug)
	raw, err := json.Marshal(c)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "audit")
	require.NotContains(t, string(raw), "ledger review")

	none, err := Since(f.ctx, f.db, stamp.Add(2*time.Hour), stamp)
	require.NoError(t, err)
	require.Empty(t, none.Plans)
	require.Empty(t, none.Tasks)
	require.NotNil(t, none.Plans, "never a null in the JSON")
}
