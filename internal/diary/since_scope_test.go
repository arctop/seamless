package diary

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// sinceWhole is what the span since a moment says, read the long way: every
// event of the span and every transition of every task and step it names,
// replayed. SinceIn reads less and must say the same.
func sinceWhole(ctx context.Context, db *sql.DB, from, now time.Time) (Changes, error) {
	out := Changes{From: from, To: now, Plans: []PlanChange{}, Tasks: []TaskChange{}}
	if !from.Before(now) {
		return out, nil
	}
	kinds := []core.EventKind{core.EventTaskTransition, core.EventPlanCaptured, core.EventPlanPresented, core.EventPlanApproved}
	s := &span{lo: from, hi: now, loc: time.Local}
	var err error
	if s.events, err = store.DiaryEvents(ctx, db, from, now, kinds); err != nil {
		return Changes{}, fmt.Errorf("diary: %w", err)
	}
	if len(s.events) == 0 {
		return out, nil
	}
	// Each task's last transition in the span, in the order they last changed.
	last := map[string]time.Time{}
	for _, e := range s.events {
		if e.Kind == core.EventTaskTransition && e.ItemID != "" {
			last[e.ItemID] = e.At
		}
	}
	order := slices.SortedFunc(maps.Keys(last), func(a, b string) int {
		return cmp.Or(last[a].Compare(last[b]), cmp.Compare(a, b))
	})
	if s.tasks, err = store.DiaryTasksByIDs(ctx, db, order); err != nil {
		return Changes{}, fmt.Errorf("diary: %w", err)
	}
	if err := s.readPlans(ctx, db); err != nil {
		return Changes{}, err
	}
	gates, err := store.GateMovesBetween(ctx, db, order, from, now)
	if err != nil {
		return Changes{}, fmt.Errorf("diary: %w", err)
	}

	plans := map[store.PlanRef]*PlanChange{}
	plan := func(p store.PlanRef) *PlanChange {
		pc, ok := plans[p]
		if !ok {
			pc = &PlanChange{Project: p.Project, Slug: p.Slug, Steps: []TaskChange{}}
			plans[p] = pc
		}
		return pc
	}
	for _, id := range order {
		c, moved := s.taskChange(id, last[id], gates[id])
		if !moved {
			continue
		}
		out.Tasks = append(out.Tasks, c)
		if c.Plan != "" {
			pc := plan(store.PlanRef{Project: c.Project, Slug: c.Plan})
			pc.Steps = append(pc.Steps, c)
			pc.At = c.At
		}
	}
	for _, e := range s.events {
		var drafted string
		switch e.Kind {
		case core.EventPlanCaptured:
			drafted = DraftedCaptured
		case core.EventPlanPresented:
			drafted = DraftedPresented
		case core.EventPlanApproved:
			drafted = DraftedApproved
		}
		if drafted == "" || e.PlanSlug == "" {
			continue
		}
		pc := plan(store.PlanRef{Project: e.Project, Slug: e.PlanSlug})
		if draftedRank(drafted) > draftedRank(pc.Drafted) {
			pc.Drafted = drafted
		}
		if e.At.After(pc.At) {
			pc.At = e.At
		}
	}
	for p, pc := range plans {
		if steps := s.steps[p]; len(steps) > 0 {
			pc.Start = s.progressAt(steps, from)
			if st := s.standing(steps); st != nil {
				pc.End = Count{Closed: st.Closed, Total: st.Total}
			}
			pc.New = pc.Start.Total == 0 && pc.End.Total > 0
			pc.Shipped = pc.End.Total > 0 && pc.End.Closed == pc.End.Total && s.shippedOn(p, s.events, from)
		}
		pc.Line = SinceLine(*pc)
		out.Plans = append(out.Plans, *pc)
	}
	slices.SortFunc(out.Plans, func(a, b PlanChange) int {
		return cmp.Or(b.At.Compare(a.At), cmp.Compare(a.Project, b.Project), cmp.Compare(a.Slug, b.Slug))
	})
	slices.Reverse(out.Tasks) // most recent change first
	return out, nil
}

// sinceHistory writes one random history of a few plans and loose tasks in
// two projects and the global scope: creations with and without an event,
// claims, releases, closes, drops, reopens, renewals, edits that name no
// status, gates set, cleared and removed, and captures. Every row ends as its
// last transition left it, as the store leaves it.
func sinceHistory(f *dmFixture, r *rand.Rand, start time.Time, span time.Duration) (ids []string) {
	at := func() time.Time { return start.Add(time.Duration(r.Int64N(int64(span)))) }
	projects := []string{"example-ops", "example-web", ""}
	for range 40 {
		project := projects[r.IntN(len(projects))]
		plan := []string{"", "rollout", "schema", "docs"}[r.IntN(4)]
		created := at()
		session := "S1"
		if r.IntN(4) == 0 {
			session = "-" // seeded: no creation is recorded
		}
		id := f.task(project, plan, fmt.Sprintf("Task %d", len(ids)), created, session)
		ids = append(ids, id)
		status, when := "open", created
		for range r.IntN(7) {
			when = when.Add(time.Duration(1 + r.Int64N(int64(span/6))))
			if when.After(start.Add(span)) {
				break
			}
			event := func(payload map[string]any) {
				f.event(core.EventTaskTransition, when, "S1", project, id, payload)
			}
			switch r.IntN(8) {
			case 0, 1: // a claim, or its renewal
				if status == "open" || status == "in_progress" {
					f.move(id, when, "S1", "", "in_progress")
					status = "in_progress"
				}
			case 2:
				if status == "in_progress" {
					event(map[string]any{"to": "open", "released": true})
					f.exec(`UPDATE tasks SET status = 'open' WHERE id = ?`, id)
					status = "open"
				}
			case 3, 4: // more plans close than would by chance
				f.move(id, when, "S1", status, "done")
				status = "done"
			case 5:
				to := []string{"dropped", "open"}[r.IntN(2)]
				f.move(id, when, "S1", status, to)
				status = to
			case 6:
				event(map[string]any{"title": "renamed"}) // names no status
			case 7:
				who := []string{"owner", "hardware"}[r.IntN(2)]
				event(map[string]any{"to": status, "from": status, "gate": "set"})
				f.exec(`UPDATE tasks SET gate_who = ?, gate_what = 'answer', gate_cleared_at = NULL WHERE id = ?`, who, id)
				when = when.Add(time.Duration(1 + r.Int64N(int64(span/6))))
				if when.After(start.Add(span)) {
					break
				}
				switch r.IntN(3) {
				case 0:
					event(map[string]any{"to": status, "from": status, "gate": "cleared"})
					f.exec(`UPDATE tasks SET gate_cleared_at = ? WHERE id = ?`, core.FormatTime(when), id)
				case 1:
					event(map[string]any{"to": status, "from": status, "gate": "removed"})
					f.exec(`UPDATE tasks SET gate_who = '', gate_what = '', gate_cleared_at = NULL WHERE id = ?`, id)
				}
			}
		}
	}
	for range r.IntN(5) {
		kind := []core.EventKind{core.EventPlanCaptured, core.EventPlanPresented, core.EventPlanApproved}[r.IntN(3)]
		slug := []string{"rollout", "schema", "idea"}[r.IntN(3)]
		f.event(kind, at(), "S1", projects[r.IntN(3)], f.id("NOTE"), map[string]any{"plan_slug": slug})
	}
	if r.IntN(2) == 0 { // a task the database no longer holds
		f.exec(`DELETE FROM tasks WHERE id = ?`, ids[r.IntN(len(ids))])
	}
	return ids
}

// scoped is what a scope keeps of the whole span's changes.
func scoped(c Changes, scope store.SinceScope) Changes {
	in := func(project, plan, id string) bool {
		switch {
		case len(scope.Tasks) > 0:
			return slices.Contains(scope.Tasks, id)
		case len(scope.Plans) > 0:
			return plan != "" && slices.Contains(scope.Plans, store.PlanRef{Project: project, Slug: plan})
		case len(scope.Projects) > 0:
			return slices.Contains(scope.Projects, project)
		}
		return true
	}
	out := Changes{From: c.From, To: c.To, Plans: []PlanChange{}, Tasks: []TaskChange{}}
	for _, p := range c.Plans {
		if len(scope.Tasks) == 0 && in(p.Project, p.Slug, "") {
			out.Plans = append(out.Plans, p)
		}
	}
	for _, t := range c.Tasks {
		if in(t.Project, t.Plan, t.ID) {
			out.Tasks = append(out.Tasks, t)
		}
	}
	return out
}

// Reading from the tasks that moved, with one transition deciding each task's
// status at the stamp, says what replaying every event says: over random
// histories, for stamps across the span, for everything and for each scope a
// page asks with.
func TestSinceIn_SaysWhatTheWholeReplaySays(t *testing.T) {
	start := time.Date(2026, 11, 2, 8, 0, 0, 0, time.UTC)
	const span = 40 * 24 * time.Hour
	now := start.Add(span)
	shipped, moved := 0, 0
	for seed := range uint64(12) {
		f := dmOpen(t, time.UTC)
		f.project("example-ops", false)
		f.project("example-web", false)
		r := rand.New(rand.NewPCG(seed, 7))
		var ids []string
		f.inTx(func() { ids = sinceHistory(f, r, start, span) })
		for _, days := range []int{0, 1, 5, 15, 30, 39, 41} {
			from := now.AddDate(0, 0, -days)
			whole, err := sinceWhole(f.ctx, f.db, from, now)
			require.NoError(t, err)
			moved += len(whole.Tasks)
			for _, p := range whole.Plans {
				if p.Shipped {
					shipped++
				}
			}
			for name, scope := range map[string]store.SinceScope{
				"everything":       {},
				"a project":        {Projects: []string{"example-ops"}},
				"the global scope": {Projects: []string{""}},
				"a plan":           {Plans: []store.PlanRef{{Project: "example-web", Slug: "rollout"}}},
				"plans": {Plans: []store.PlanRef{{Project: "example-web", Slug: "schema"}, {Slug: "rollout"},
					{Project: "example-ops", Slug: "idea"}, {Project: "example-ops", Slug: "nothing-here"}}},
				"tasks": {Tasks: ids[:17]},
			} {
				got, err := SinceIn(f.ctx, f.db, from, now, scope)
				require.NoError(t, err)
				require.Equal(t, scoped(whole, scope), got, "seed %d, %d days, %s", seed, days, name)
			}
		}
	}
	require.Greater(t, moved, 500, "the histories move tasks")
	require.Greater(t, shipped, 5, "and ship plans, which alone needs a whole history")
}

// The read is bounded by what it is asked: the payload that decides a task's
// status at the stamp, and at most the one before it, however many
// transitions the task and the span hold, and none of another project's.
// A payload that is no JSON fails whatever reads it, so it tells which are
// read.
func TestSinceIn_ReadsWhatDecidesAlone(t *testing.T) {
	f := dmOpen(t, time.UTC)
	f.project("example-ops", false)
	f.project("example-web", false)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	from := now.AddDate(0, 0, -30)
	broken := func(project, task string, at time.Time) {
		f.exec(`INSERT INTO events (id, ts, kind, session_id, project_slug, item_id, payload) VALUES (?, ?, ?, '', ?, ?, 'no JSON')`,
			f.id("EVNT"), core.FormatTime(at), string(core.EventTaskTransition), project, task)
	}
	step := f.task("example-ops", "rollout", "Write the schema", from.AddDate(0, 0, -2), "S1")
	f.task("example-ops", "rollout", "Ship it", from.AddDate(0, 0, -2), "S1")
	for hour := range 20 { // long before the one that decides
		broken("example-ops", step, from.AddDate(0, 0, -2).Add(time.Duration(hour+1)*time.Hour))
	}
	f.move(step, from.Add(-3*time.Hour), "S1", "", "in_progress")
	f.move(step, from.Add(-2*time.Hour), "S1", "", "in_progress")
	for day := range 25 { // renewals: nobody asks what they said
		broken("example-ops", step, from.AddDate(0, 0, day+1))
	}
	f.move(step, now.Add(-time.Hour), "S1", "in_progress", "done")
	other := f.task("example-web", "site", "Draw the page", from.AddDate(0, 0, -2), "-")
	broken("example-web", other, now.Add(-time.Hour))

	_, err := sinceWhole(f.ctx, f.db, from, now)
	require.Error(t, err, "the whole replay reads every payload")
	_, err = Since(f.ctx, f.db, from, now)
	require.Error(t, err, "everything takes in the other project")
	for name, scope := range map[string]store.SinceScope{
		"the project": {Projects: []string{"example-ops"}},
		"the plan":    {Plans: []store.PlanRef{{Project: "example-ops", Slug: "rollout"}}},
	} {
		got, err := SinceIn(f.ctx, f.db, from, now, scope)
		require.NoError(t, err, name)
		require.Equal(t, "Write the schema closed, 1 of 2 now", sincePlan(t, got, "example-ops", "rollout").Line)
	}
}
