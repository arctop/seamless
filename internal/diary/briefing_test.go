package diary

import (
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/store"
)

// briefNow is the moment every briefing of these tests is told at.
var briefNow = time.Date(2026, 11, 18, 18, 0, 0, 0, time.UTC)

// briefText is a briefing's sentences as plain text, its times worded the way
// a screen words them.
func briefText(b Brief) []string {
	clock := func(at time.Time, ago bool) string {
		d := briefNow.Sub(at)
		words := fmt.Sprintf("%dh", int(d.Hours()))
		if d >= 48*time.Hour {
			words = fmt.Sprintf("%dd", int(d.Hours())/24)
		}
		if ago {
			words += " ago"
		}
		return words
	}
	out := []string{}
	for _, s := range b.Sentences {
		out = append(out, s.Text(clock))
	}
	if b.More != nil {
		out = append(out, "more: "+b.More.Text(clock))
	}
	return out
}

func hoursAgo(n int) time.Time { return briefNow.Add(-time.Duration(n) * time.Hour) }

func planRef(project, slug string) store.PlanRef { return store.PlanRef{Project: project, Slug: slug} }

// briefPlan is a plan's change as Since makes one, its Line composed.
func briefPlan(slug string, start, end Count, at time.Time, steps ...TaskChange) PlanChange {
	c := PlanChange{Project: "example-ops", Slug: slug, Start: start, End: end, At: at, Steps: steps}
	c.New = start.Total == 0
	c.Line = SinceLine(c)
	return c
}

// The owner's week in one briefing: what waits on them first, the longest
// wait leading and each with what it asks; then what moved, from where to
// where; then what stalled; then the tasks outside plans; then who works.
func TestBriefing_TellsWhatWaitsThenWhatMovedThenWhatStalled(t *testing.T) {
	moved := Changes{From: hoursAgo(72), To: briefNow, Plans: []PlanChange{
		briefPlan("rollout", Count{Closed: 2, Total: 5}, Count{Closed: 3, Total: 5}, hoursAgo(3),
			TaskChange{ID: "t1", Title: "Write the migration", Plan: "rollout", Closed: true},
			TaskChange{ID: "t2", Title: "Benchmark the replay", Plan: "rollout", Claimed: true}),
		briefPlan("storage", Count{Closed: 1, Total: 4}, Count{Closed: 2, Total: 4}, hoursAgo(5),
			TaskChange{ID: "t3", Title: "Copy the archive", Plan: "storage", Closed: true},
			TaskChange{ID: "t4", Title: "Pick the window", Plan: "storage", Waits: "owner"}),
	}, Tasks: []TaskChange{
		{ID: "t5", Title: "Rotate the staging key", Closed: true},
		{ID: "t6", Title: "Read the crash report", Closed: true},
	}}
	b := Briefing(News{
		Moved: moved,
		Waits: []Waiting{
			{ID: "gates:x", What: "Renew the vendor contract", Project: "example-ops", Since: hoursAgo(30)},
			{ID: "gates:t4", What: "Pick the window", Project: "example-ops", Plan: "storage", Since: hoursAgo(5)},
		},
		Loose: []LooseEnd{{What: "Drain the queue", Project: "example-web", Plan: "search-v2", Lapsed: true, Since: hoursAgo(26)}},
		Plans: []PlanStands{
			{Plan: planRef("example-web", "search-v2"), Steps: Count{Closed: 4, Total: 9}, Last: hoursAgo(200), StalledAt: hoursAgo(32)},
			{Plan: planRef("example-ops", "rollout"), Steps: Count{Closed: 3, Total: 5}, Last: hoursAgo(3)},
		},
		Crew: &Crew{Live: 3, OnPlans: 1},
	})
	require.False(t, b.Quiet)
	require.Nil(t, b.More, "it all fits")
	require.Equal(t, []string{
		"plan:storage in example-ops has waited on you for 5h: Pick the window; Copy the archive closed, 1 of 4 to 2 of 4.",
		"1 more thing waits on you outside a plan for 30h: Renew the vendor contract.",
		"plan:rollout in example-ops: Write the migration closed, 2 of 5 to 3 of 5; Benchmark the replay was claimed.",
		"plan:search-v2 in example-web: the claim on Drain the queue lapsed 26h ago; nothing has moved for 8d, 4 of 9 closed.",
		"2 tasks closed outside a plan: Rotate the staging key and Read the crash report.",
		"3 agents work now, 1 on a plan; 1 task in progress has nobody on it.",
	}, briefText(b))
	for _, s := range b.Sentences {
		links := 0
		for _, p := range s.Pieces {
			if p.Link {
				links++
				require.True(t, p.At.IsZero())
			}
		}
		require.Equal(t, 1, links, "one link a sentence: %+v", s)
	}
	require.Equal(t, planRef("example-ops", "storage"), *b.Sentences[0].Plan)
	require.Equal(t, "gates:x", b.Sentences[1].Item, "the thing that waited longest is the one linked")
}

// A plan's stage is its sentence's verb, and the Overview's line of the same
// change says the same facts.
func TestBriefing_APlansStage(t *testing.T) {
	step := func(title string) TaskChange { return TaskChange{ID: title, Title: title, Plan: "p", Closed: true} }
	for _, tc := range []struct {
		name   string
		change PlanChange
		want   string
	}{
		{"shipped", func() PlanChange {
			c := briefPlan("p", Count{Closed: 3, Total: 4}, Count{Closed: 4, Total: 4}, hoursAgo(1), step("The last step"))
			c.Shipped = true
			c.Line = SinceLine(c)
			return c
		}(), "plan:p in example-ops shipped: The last step closed, 3 of 4 to 4 of 4."},
		{"approved", func() PlanChange {
			c := briefPlan("p", Count{Total: 4}, Count{Total: 4}, hoursAgo(1))
			c.Drafted = DraftedApproved
			c.Line = SinceLine(c)
			return c
		}(), "plan:p in example-ops was approved; no step moved."},
		{"new", briefPlan("p", Count{}, Count{Closed: 1, Total: 4}, hoursAgo(1), step("The first step")),
			"plan:p in example-ops is new: 4 steps; The first step closed, 1 of 4 now."},
		{"added", briefPlan("p", Count{Total: 3}, Count{Total: 4}, hoursAgo(1), TaskChange{ID: "a", Title: "The runbook", Plan: "p", Created: true}),
			"plan:p in example-ops: The runbook was added; nothing closed."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := Briefing(News{Moved: Changes{From: hoursAgo(24), To: briefNow, Plans: []PlanChange{tc.change}, Tasks: tc.change.Steps}})
			require.Equal(t, []string{tc.want}, briefText(b))
			about := SaysMoved
			if tc.change.Shipped {
				about = SaysShipped
			}
			require.Equal(t, about, b.Sentences[0].About)
		})
	}
}

// The scope of no project is named as every screen names it.
func TestBriefing_AGlobalPlan(t *testing.T) {
	b := Briefing(News{Moved: Changes{From: hoursAgo(9), To: briefNow}, Waits: []Waiting{
		{ID: "plans:x", What: "your approval of it", Plan: "handbook", Since: hoursAgo(8)}}})
	require.Equal(t, []string{"plan:handbook in " + globalLabel + " has waited on you for 8h: your approval of it."}, briefText(b))
}

// At most six sentences whatever moved: who works and what closed outside
// plans keep their place, the plans that wait on the owner come first, and
// the ones with no room are counted on one line.
func TestBriefing_AtMostSixAndTheRestIsCounted(t *testing.T) {
	n := News{Moved: Changes{From: hoursAgo(400), To: briefNow, Tasks: []TaskChange{{ID: "o", Title: "Outside", Closed: true}}},
		Crew: &Crew{Live: 2, OnPlans: 2}}
	n.Waits = append(n.Waits, Waiting{ID: "held:1", What: "A held write", Since: hoursAgo(1)})
	for i := range 2 {
		n.Waits = append(n.Waits, Waiting{ID: fmt.Sprintf("gates:%d", i), What: "Answer", Project: "example-ops",
			Plan: fmt.Sprintf("waits-%d", i), Since: hoursAgo(10 + i)})
	}
	for i := range 4 {
		// The later ones closed more: the Diary's spotlight order puts them first.
		steps := make([]TaskChange, i+1)
		for j := range steps {
			steps[j] = TaskChange{ID: fmt.Sprintf("s%d-%d", i, j), Title: "Step", Plan: "p", Closed: true}
		}
		n.Moved.Plans = append(n.Moved.Plans, briefPlan(fmt.Sprintf("moved-%d", i), Count{Total: 9}, Count{Closed: i + 1, Total: 9}, hoursAgo(2), steps...))
	}
	n.Plans = append(n.Plans, PlanStands{Plan: planRef("example-ops", "stuck"), Steps: Count{Closed: 1, Total: 2}, Last: hoursAgo(200), StalledAt: hoursAgo(32)})
	b := Briefing(n)
	require.Len(t, b.Sentences, BriefingMax)
	require.Equal(t, []string{
		"plan:waits-1 in example-ops has waited on you for 11h: Answer.",
		"plan:waits-0 in example-ops has waited on you for 10h: Answer.",
		"1 more thing waits on you outside a plan for 1h: A held write.",
		"plan:moved-3 in example-ops: 4 steps closed, 0 of 9 to 4 of 9.",
		"1 task closed outside a plan: Outside.",
		"2 agents work now, all on a plan.",
		"more: 4 more plans: 3 moved, 1 stalled.",
	}, briefText(b))

	// More plans wait than there is room for: none that moved takes the place
	// of one that waits, and the line says how many of the rest wait.
	for i := 2; i < 9; i++ {
		n.Waits = append(n.Waits, Waiting{ID: fmt.Sprintf("gates:%d", i), What: "Answer", Project: "example-ops",
			Plan: fmt.Sprintf("waits-%d", i), Since: hoursAgo(10 + i)})
	}
	b = Briefing(n)
	require.Len(t, b.Sentences, BriefingMax)
	for i, want := range []string{SaysWaits, SaysWaits, SaysWaits, SaysWaits, SaysOutside, SaysAgents} {
		require.Equal(t, want, b.Sentences[i].About, i)
	}
	require.Equal(t, "more: 11 more plans: 6 wait on you, 4 moved, 1 stalled.", briefText(b)[BriefingMax])

	// All the rest of one kind is said of the count itself.
	n.Moved.Plans, n.Plans = nil, nil
	require.Equal(t, "more: 6 more plans wait on you.", briefText(Briefing(n))[BriefingMax])
}

// A quiet night: nothing at all was recorded, and the briefing still says
// what waits and who works. Anything else that happened is told, and then the
// span is not quiet.
func TestBriefing_AQuietNight(t *testing.T) {
	quiet := News{Moved: Changes{From: hoursAgo(9), To: briefNow}, Other: &store.ActivitySince{}, Crew: &Crew{}}
	b := Briefing(quiet)
	require.True(t, b.Quiet)
	require.Equal(t, []string{"No agent works now."}, briefText(b))

	quiet.Waits = []Waiting{{ID: "gates:a", What: "Which window?", Since: hoursAgo(20)}}
	b = Briefing(quiet)
	require.True(t, b.Quiet, "what waited before the span is no change in it")
	require.Equal(t, []string{"1 thing waits on you outside a plan for 20h: Which window?", "No agent works now."}, briefText(b),
		"a title that ends in its own mark gets no second one")

	quiet.Other = &store.ActivitySince{Sessions: 2, MemoriesWritten: 1, Proposals: 3}
	b = Briefing(quiet)
	require.False(t, b.Quiet)
	require.Contains(t, briefText(b), "No plan and no task moved: 2 sessions started, 1 memory written, 3 proposals raised.")

	// With no crew read, nothing is said of it; and the span is not told
	// quiet or not by what waits.
	require.Empty(t, briefText(Briefing(News{Moved: Changes{From: hoursAgo(9), To: briefNow}})))
}

// Stalling is news in the span it happened in, never every morning after;
// a step somebody left on a plan is told whenever nothing else says more.
func TestBriefing_StalledOnce(t *testing.T) {
	stuck := PlanStands{Plan: planRef("example-ops", "stuck"), Steps: Count{Closed: 1, Total: 2}, Last: hoursAgo(24 * 9), StalledAt: hoursAgo(24 * 2)}
	n := News{Moved: Changes{From: hoursAgo(24 * 3), To: briefNow}, Plans: []PlanStands{stuck}}
	require.Equal(t, []string{"plan:stuck in example-ops: nothing has moved for 9d, 1 of 2 closed."}, briefText(Briefing(n)))
	require.Equal(t, SaysStalled, Briefing(n).Sentences[0].About)
	n.Moved.From = hoursAgo(24)
	require.Empty(t, briefText(Briefing(n)), "it stalled before the span: no news of it")
	n.Loose = []LooseEnd{{What: "Drain it", Project: "example-ops", Plan: "stuck", Since: hoursAgo(30)},
		{What: "Fill it", Project: "example-ops", Plan: "stuck", Lapsed: true, Since: hoursAgo(31)}}
	require.Equal(t, []string{"plan:stuck in example-ops: 2 steps are in progress with no live claim; nothing has moved for 9d, 1 of 2 closed."},
		briefText(Briefing(n)))
}

// A task outside a plan that moved without closing is told, and one that
// closed is named before the count.
func TestBriefing_OutsideAPlan(t *testing.T) {
	tasks := []TaskChange{{ID: "a", Title: "Trim the image", Claimed: true}}
	b := Briefing(News{Moved: Changes{From: hoursAgo(9), To: briefNow, Tasks: tasks}})
	require.Equal(t, []string{"Outside a plan: Trim the image was claimed."}, briefText(b))
	for i := range 4 {
		tasks = append(tasks, TaskChange{ID: fmt.Sprint(i), Title: fmt.Sprintf("Task %d", i), Closed: true})
	}
	b = Briefing(News{Moved: Changes{From: hoursAgo(9), To: briefNow, Tasks: tasks}})
	require.Equal(t, []string{"4 tasks closed outside a plan: Task 0, Task 1 and 2 more."}, briefText(b))
}

// Two briefings of one input are the same words, whatever order the maps gave
// the plans in.
func TestBriefing_IsStable(t *testing.T) {
	n := News{Moved: Changes{From: hoursAgo(9), To: briefNow}}
	for i := range 12 {
		n.Moved.Plans = append(n.Moved.Plans, briefPlan(fmt.Sprintf("p-%02d", i), Count{Total: 2}, Count{Closed: 1, Total: 2}, hoursAgo(1),
			TaskChange{ID: fmt.Sprint(i), Title: "Step", Closed: true}))
	}
	first := briefText(Briefing(n))
	for range 20 {
		require.Equal(t, first, briefText(Briefing(n)))
	}
}

// A briefing built from the record itself: Since's own answer over a span
// across midnight, with the sentence of a plan saying the Overview's line of
// it but for the count it started from; and no usage figure anywhere.
func TestBriefing_FromTheRecord(t *testing.T) {
	f := dmOpen(t, time.UTC)
	stamp := f.at(2026, 11, 17, 22, 30)
	before := stamp.Add(-48 * time.Hour)
	s := f.session(dmSession{Project: "example-ops", Created: before, Updated: briefNow})
	steps := make([]string, 4)
	for i, title := range []string{"Draft the schema", "Write the migration", "Benchmark the replay", "Ask about retention"} {
		steps[i] = f.task("example-ops", "rollout", title, before, "-")
	}
	f.move(steps[0], stamp.Add(-time.Hour), s, "open", "done")
	f.move(steps[1], stamp.Add(3*time.Hour), s, "open", "done")
	f.gate(steps[3], stamp.Add(4*time.Hour), "owner")

	moved, err := Since(f.ctx, f.db, stamp, briefNow)
	require.NoError(t, err)
	line := sincePlan(t, moved, "example-ops", "rollout").Line
	require.Equal(t, "Write the migration closed, 2 of 4 now; Ask about retention now waits on you", line)

	b := Briefing(News{Moved: moved, Waits: []Waiting{{ID: "gates:" + steps[3], What: "Ask about retention", Project: "example-ops", Plan: "rollout",
		Since: stamp.Add(4 * time.Hour)}}})
	require.Equal(t, []string{"plan:rollout in example-ops has waited on you for 15h: Ask about retention; Write the migration closed, 1 of 4 to 2 of 4."},
		briefText(b))
	b = Briefing(News{Moved: moved})
	require.Equal(t, []string{"plan:rollout in example-ops: Write the migration closed, 1 of 4 to 2 of 4; Ask about retention now waits on you."},
		briefText(b), "read without its queue, the plan's own change still says that it waits")
	for _, text := range briefText(b) {
		require.NotRegexp(t, regexp.MustCompile(`token|busy|minutes|cost`), text)
	}
}

// Days are the calendar's where the reader is: midnight is a day, the day
// the clocks change is one day whether it has 23 hours or 25, and eight days
// are eight.
func TestSpanDays(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, ny) }
	for _, tc := range []struct {
		name     string
		from, to time.Time
		want     int
	}{
		{"the same evening", at(2026, 11, 18, 20, 0), at(2026, 11, 18, 23, 59), 0},
		{"over midnight", at(2026, 11, 18, 23, 59), at(2026, 11, 19, 0, 1), 1},
		{"the night the clocks go back", at(2026, 10, 31, 23, 30), at(2026, 11, 1, 23, 30), 1},
		{"the night the clocks go forward", at(2027, 3, 13, 23, 30), at(2027, 3, 14, 23, 30), 1},
		{"eight days", at(2026, 11, 10, 9, 0), at(2026, 11, 18, 9, 0), 8},
		{"eight days over the clocks going forward", at(2027, 3, 10, 9, 0), at(2027, 3, 18, 9, 0), 8},
		{"eight days over the clocks going back", at(2026, 10, 28, 9, 0), at(2026, 11, 5, 9, 0), 8},
		{"a stamp in another zone", at(2026, 11, 18, 23, 59).UTC(), at(2026, 11, 19, 0, 1).UTC(), 1},
	} {
		t.Run(tc.name, func(t *testing.T) { require.Equal(t, tc.want, SpanDays(tc.from, tc.to, ny)) })
	}
}
