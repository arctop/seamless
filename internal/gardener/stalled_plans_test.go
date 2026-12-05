package gardener

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
)

// narrative writes a composed plan's narrative note (no cc-plan tag: it never
// came through the capture hook) in project, last updated at at.
func (e *wgEnv) narrative(t *testing.T, project, slug, title string, at time.Time, tags ...string) core.Note {
	t.Helper()
	n, err := e.mgr.WriteNote(e.ctx, core.Note{
		ID: mustID(t), Slug: "plan-" + slug, Title: title, Project: project,
		Description: "composed plan", Body: "# " + title + "\n\nThe narrative.",
		Tags:    append([]string{plans.SlugTag(slug), "created-by:agent"}, tags...),
		Created: at, Updated: at,
	})
	require.NoError(t, err)
	return n
}

// step creates one step of plan slug in project, last touched at at.
func (e *wgEnv) step(t *testing.T, project, slug, title string, status core.TaskStatus, at time.Time, mods ...func(*core.Task)) core.Task {
	t.Helper()
	return e.task(t, project, title, at, append([]func(*core.Task){func(tk *core.Task) {
		tk.PlanSlug, tk.Status = slug, status
		if status.Closed() {
			closed := at
			tk.ClosedAt = &closed
		}
	}}, mods...)...)
}

// elevenOfTwelve is a plan one step from shipped: eleven steps done, one
// open, nothing touched since at.
func (e *wgEnv) elevenOfTwelve(t *testing.T, project, slug string, at time.Time) core.Task {
	t.Helper()
	e.narrative(t, project, slug, "Roll out the export", at)
	for i := range 11 {
		e.step(t, project, slug, "done step "+strconv.Itoa(i), core.TaskDone, at)
	}
	return e.step(t, project, slug, "the last step", core.TaskOpen, at)
}

func (e *wgEnv) noteBySlug(t *testing.T, project, slug string) core.Note {
	t.Helper()
	idx, ok, err := store.NoteBySlug(e.ctx, e.db, project, slug)
	require.NoError(t, err)
	require.True(t, ok)
	n, err := e.mgr.Store().ReadNote(idx.FilePath)
	require.NoError(t, err)
	return n
}

// A plan at eleven of twelve steps, idle past the threshold, with no live
// claim and no open gate, is proposed; applying drops the open step with a
// transition by the gardener and mints no plan.shipped; undo reopens it.
func TestWgStalledPlan_ElevenOfTwelveProposedAppliedUndone(t *testing.T) {
	e := newWgEnv(t)
	last := e.elevenOfTwelve(t, "example-ops", "rollout", e.days(40))

	require.Equal(t, 1, e.run(t, e.g.proposeStalledPlans))
	props := e.pending(t, store.ProposalSettlePlan)
	require.Len(t, props, 1)
	p := props[0]
	require.Equal(t, variantStalled, p.Payload["variant"])
	require.Equal(t, "example-ops", p.Payload["project"])
	require.Equal(t, "rollout", p.Payload["slug"])
	require.Equal(t, "Roll out the export", p.Payload["title"])
	require.EqualValues(t, 11, p.Payload["done"])
	require.EqualValues(t, 12, p.Payload["total"])
	require.Equal(t, []any{map[string]any{
		"id": last.ID, "title": "the last step", "status": "open", "updated_at": core.FormatTime(e.days(40)),
	}}, p.Payload["steps"])
	require.Equal(t, core.FormatTime(e.days(40)), p.Payload["last_activity"])
	require.Equal(t, "11 of 12 steps closed and 1 open, none claimed or waiting on people, nothing moved in 40d", p.Payload["reason"])
	require.Equal(t, settlePlanKey("example-ops", "rollout", e.days(40)), p.Payload["key"])

	result, err := e.g.Apply(e.ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, "applied", result["status"])
	got := e.reload(t, last.ID)
	require.Equal(t, core.TaskDropped, got.Status)
	require.Contains(t, got.Body, "Dropped by the gardener with plan rollout (proposal "+p.ID+"): nothing in the plan moved since "+
		e.days(40).Format("2006-01-02")+".")
	require.Equal(t, []map[string]any{{"to": "dropped", "from": "open", "by": "gardener", "settled": "settle_plan"}},
		e.transitions(t, last.ID))
	shipped, err := e.rec.ByKinds(e.ctx, []core.EventKind{core.EventPlanShipped}, "", "", 10)
	require.NoError(t, err)
	require.Empty(t, shipped, "a drop completes the plan without shipping it")

	require.NoError(t, e.g.Undo(e.ctx, p.ID))
	require.Equal(t, core.TaskOpen, e.reload(t, last.ID).Status)
	require.Equal(t, "restored", lastKey(e.transitions(t, last.ID)))
}

// lastKey says whether the last transition settled or restored.
func lastKey(tr []map[string]any) string {
	if len(tr) == 0 {
		return ""
	}
	for _, k := range []string{"settled", "restored"} {
		if _, ok := tr[len(tr)-1][k]; ok {
			return k
		}
	}
	return ""
}

// The same plan is not proposed while it waits on people (a gate of its own,
// a step's own gate, or a gate elsewhere it depends on), while a live claim
// holds a step, while a step is starred, while it moves, at exactly the
// threshold, or while its narrative is a capture awaiting approval.
func TestWgStalledPlan_NotProposed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, e *wgEnv)
	}{
		{"an open gate in the plan", func(t *testing.T, e *wgEnv) {
			e.elevenOfTwelve(t, "example-ops", "rollout", e.days(40))
			e.step(t, "example-ops", "rollout", "sign-off", core.TaskOpen, e.days(40), func(tk *core.Task) {
				tk.Kind, tk.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign off the export"}
			})
		}},
		{"the open step's own gate", func(t *testing.T, e *wgEnv) {
			e.narrative(t, "example-ops", "rollout", "Roll out the export", e.days(40))
			e.step(t, "example-ops", "rollout", "done", core.TaskDone, e.days(40))
			e.step(t, "example-ops", "rollout", "gated", core.TaskOpen, e.days(40), func(tk *core.Task) {
				tk.Gate = core.TaskGate{Who: "legal", What: "clear the license"}
			})
		}},
		{"a gate elsewhere the open step waits on", func(t *testing.T, e *wgEnv) {
			gate := e.task(t, "example-ops", "vendor answer", e.days(40), func(tk *core.Task) {
				tk.Kind, tk.Gate = core.TaskKindGate, core.TaskGate{Who: "vendor", What: "answer the quote"}
			})
			e.narrative(t, "example-ops", "rollout", "Roll out the export", e.days(40))
			e.step(t, "example-ops", "rollout", "waits", core.TaskOpen, e.days(40), func(tk *core.Task) { tk.DependsOn = []string{gate.ID} })
		}},
		{"a live claim", func(t *testing.T, e *wgEnv) {
			lease := e.now.Add(time.Hour)
			e.narrative(t, "example-ops", "rollout", "Roll out the export", e.days(40))
			e.step(t, "example-ops", "rollout", "held", core.TaskInProgress, e.days(40), func(tk *core.Task) {
				tk.ClaimedBy, tk.LeaseExpiresAt = "cc/worker", &lease
			})
		}},
		{"a starred step", func(t *testing.T, e *wgEnv) {
			st := e.elevenOfTwelve(t, "example-ops", "rollout", e.days(40))
			require.NoError(t, store.SetTaskFavorite(e.ctx, e.db, st.ID, true))
		}},
		{"moving", func(t *testing.T, e *wgEnv) { e.elevenOfTwelve(t, "example-ops", "rollout", e.days(29)) }},
		{"exactly at the threshold is still moving", func(t *testing.T, e *wgEnv) {
			e.elevenOfTwelve(t, "example-ops", "rollout", e.days(30))
		}},
		{"every step closed", func(t *testing.T, e *wgEnv) {
			e.narrative(t, "example-ops", "rollout", "Roll out the export", e.days(40))
			e.step(t, "example-ops", "rollout", "done", core.TaskDone, e.days(40))
		}},
		{"a capture awaiting approval", func(t *testing.T, e *wgEnv) {
			writePlanNote(t, e.mgr, "cc-plan-rollout", "rollout", "Roll out the export", plans.StatusPresented, e.days(40))
			e.step(t, "demo", "rollout", "open", core.TaskOpen, e.days(40))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newWgEnv(t)
			tc.setup(t, e)
			require.Zero(t, e.run(t, e.g.proposeStalledPlans))
			require.Empty(t, e.pending(t, store.ProposalSettlePlan))
		})
	}
}

// A step whose holder's lease lapsed is no live claim: the plan stalls, and
// the apply drops the step it left in progress. A task-only plan (no
// narrative) is a plan too, titled by its slug.
func TestWgStalledPlan_LapsedClaimAndTaskOnlyPlan(t *testing.T) {
	e := newWgEnv(t)
	lapsed := e.days(40).Add(time.Hour)
	st := e.step(t, "example-ops", "cleanup", "half done", core.TaskInProgress, e.days(40), func(tk *core.Task) {
		tk.ClaimedBy, tk.LeaseExpiresAt = "cc/gone", &lapsed
	})
	require.Equal(t, 1, e.run(t, e.g.proposeStalledPlans))
	p := e.pending(t, store.ProposalSettlePlan)[0]
	require.Equal(t, "cleanup", p.Payload["title"])
	require.NotContains(t, p.Payload, "note")

	_, err := e.g.Apply(e.ctx, p.ID)
	require.NoError(t, err)
	got := e.reload(t, st.ID)
	require.Equal(t, core.TaskDropped, got.Status)
	require.Empty(t, got.ClaimedBy, "closing releases the lapsed claim")
	require.Equal(t, "in_progress", e.transitions(t, st.ID)[0]["from"])
}

// A run creates at most three, the longest idle first.
func TestWgStalledPlan_AtMostThreeARunLongestIdleFirst(t *testing.T) {
	e := newWgEnv(t)
	for i, slug := range []string{"p1", "p2", "p3", "p4"} {
		e.step(t, "example-ops", slug, "open", core.TaskOpen, e.days(100-10*i))
	}
	require.Equal(t, stalledPlanMaxPerRun, e.run(t, e.g.proposeStalledPlans))
	var slugs []string
	for _, p := range e.pending(t, store.ProposalSettlePlan) {
		slugs = append(slugs, payloadString(p.Payload, "slug"))
	}
	require.ElementsMatch(t, []string{"p1", "p2", "p3"}, slugs)
	require.Equal(t, 1, e.run(t, e.g.proposeStalledPlans))
}

// A stalled plan whose steps moved since the proposal is moot: a step touched,
// a step added, a step claimed.
func TestWgStalledPlan_MovedOnSinceIsMoot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, e *wgEnv, open core.Task)
		want   string
	}{
		{"a step touched", func(t *testing.T, e *wgEnv, open core.Task) {
			title := "the last step, renamed"
			_, err := store.UpdateTask(e.ctx, e.db, open.ID, store.TaskPatch{Title: &title}, "cc/editor", e.days(2))
			require.NoError(t, err)
		}, "something in the plan moved since this was proposed"},
		{"a step added", func(t *testing.T, e *wgEnv, _ core.Task) {
			e.step(t, "example-ops", "rollout", "one more", core.TaskOpen, e.days(2))
		}, "something in the plan moved since this was proposed"},
		{"a step claimed", func(t *testing.T, e *wgEnv, open core.Task) {
			_, err := store.ClaimTask(e.ctx, e.db, open.ID, "cc/worker", time.Hour, e.now)
			require.NoError(t, err)
		}, "the plan changed: a step is claimed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newWgEnv(t)
			open := e.elevenOfTwelve(t, "example-ops", "rollout", e.days(40))
			require.Equal(t, 1, e.run(t, e.g.proposeStalledPlans))
			p := e.pending(t, store.ProposalSettlePlan)[0]
			tc.change(t, e, open)

			result, err := e.g.Apply(e.ctx, p.ID)
			require.NoError(t, err)
			require.Equal(t, store.ProposalDismissed, result["status"])
			require.Contains(t, result["settled"], tc.want)
			require.NotEqual(t, core.TaskDropped, e.reload(t, open.ID).Status)
		})
	}
}

// The per-step re-check inside the apply: a step that is not the one the
// proposal listed refuses the whole settlement, the steps already dropped
// reopen, and the proposal is settled as moot rather than left pending.
func TestWgStalledPlan_RefusedStepRollsBackAndIsMoot(t *testing.T) {
	e := newWgEnv(t)
	e.narrative(t, "example-ops", "rollout", "Roll out the export", e.days(40))
	first := e.step(t, "example-ops", "rollout", "first", core.TaskOpen, e.days(45))
	second := e.step(t, "example-ops", "rollout", "second", core.TaskOpen, e.days(40))
	require.Equal(t, 1, e.run(t, e.g.proposeStalledPlans))
	p := e.pending(t, store.ProposalSettlePlan)[0]
	steps := payloadObjects(p.Payload, "steps")
	require.Len(t, steps, 2)
	require.Equal(t, first.ID, steps[0]["id"], "oldest created first")
	steps[1]["updated_at"] = core.FormatTime(e.days(41)) // not what the step says
	p.Payload["steps"] = steps
	require.NoError(t, store.UpdateProposalPayload(e.ctx, e.db, p.ID, p.Payload))

	result, err := e.g.Apply(e.ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalDismissed, result["status"])
	require.Contains(t, result["settled"], `task "second" was touched since this was proposed`)
	require.Equal(t, core.TaskOpen, e.reload(t, first.ID).Status, "the step already dropped reopened")
	require.Equal(t, core.TaskOpen, e.reload(t, second.ID).Status)
	require.Equal(t, []string{"settled", "restored"}, []string{lastKey(e.transitions(t, first.ID)[:1]), lastKey(e.transitions(t, first.ID))})
}

// Undo reopens only the steps still dropped, and refuses when none is.
func TestWgStalledPlan_UndoReopensOnlyStepsStillDropped(t *testing.T) {
	e := newWgEnv(t)
	e.narrative(t, "example-ops", "rollout", "Roll out the export", e.days(40))
	a := e.step(t, "example-ops", "rollout", "a", core.TaskOpen, e.days(45))
	b := e.step(t, "example-ops", "rollout", "b", core.TaskOpen, e.days(40))
	require.Equal(t, 1, e.run(t, e.g.proposeStalledPlans))
	p := e.pending(t, store.ProposalSettlePlan)[0]
	_, err := e.g.Apply(e.ctx, p.ID)
	require.NoError(t, err)

	done := core.TaskDone
	_, err = store.UpdateTask(e.ctx, e.db, b.ID, store.TaskPatch{Status: &done}, "console", e.now)
	require.NoError(t, err)
	require.NoError(t, e.g.Undo(e.ctx, p.ID))
	require.Equal(t, core.TaskOpen, e.reload(t, a.ID).Status)
	require.Equal(t, core.TaskDone, e.reload(t, b.ID).Status, "a step closed since stays closed")

	// Applied again (the plan moved, so a fresh proposal), then every dropped
	// step picked up: nothing to restore, so the undo refuses.
	_, err = store.UpdateTask(e.ctx, e.db, b.ID, store.TaskPatch{Status: &done}, "console", e.now)
	require.NoError(t, err)
	later := e.now.AddDate(0, 0, 40)
	e.g.now = func() time.Time { return later }
	require.Equal(t, 1, e.run(t, e.g.proposeStalledPlans))
	var fresh store.Proposal
	for _, q := range e.pending(t, store.ProposalSettlePlan) {
		if q.ID != p.ID {
			fresh = q
		}
	}
	require.NotEmpty(t, fresh.ID)
	_, err = e.g.Apply(e.ctx, fresh.ID)
	require.NoError(t, err)
	open := core.TaskOpen
	_, err = store.UpdateTask(e.ctx, e.db, a.ID, store.TaskPatch{Status: &open}, "console", later)
	require.NoError(t, err)
	require.ErrorContains(t, e.g.Undo(e.ctx, fresh.ID), "nothing to reopen")
}

// 0 turns the pass off with the stated reason.
func TestWgStalledPlan_ZeroThresholdIsOff(t *testing.T) {
	e := newWgEnv(t)
	e.elevenOfTwelve(t, "example-ops", "rollout", e.days(400))
	e.g.cfg.StalledPlanDays = 0
	require.Zero(t, e.run(t, e.g.proposeStalledPlans))
	res, err := e.g.Propose(e.ctx)
	require.NoError(t, err)
	require.Contains(t, res.Skipped, SkippedPass{Pass: PassStalledPlan, Reason: "off in the config"})
	require.Empty(t, e.pending(t, store.ProposalSettlePlan))
}

// An empty plan -- a narrative note, no steps, nothing in it updated inside
// the threshold -- is proposed; applying tags the note abandoned, undo
// restores the status it had.
func TestWgEmptyPlan_ProposedAppliedUndone(t *testing.T) {
	for _, prior := range []string{"", plans.StatusApproved} {
		t.Run("prior "+statusWord(prior), func(t *testing.T) {
			e := newWgEnv(t)
			var extra []string
			if prior != "" {
				extra = append(extra, "plan-status:"+prior)
			}
			n := e.narrative(t, "example-ops", "idea", "An idea nobody started", e.days(50), extra...)
			require.Equal(t, 1, e.run(t, e.g.proposeStalledPlans))
			p := e.pending(t, store.ProposalSettlePlan)[0]
			require.Equal(t, variantEmpty, p.Payload["variant"])
			require.Equal(t, n.ID, p.Payload["note"])
			require.Equal(t, prior, p.Payload["plan_status"])
			require.Equal(t, "a plan note and no steps, no note of the plan updated in 50d", p.Payload["reason"])
			require.Equal(t, settlePlanKey("example-ops", "idea", e.days(50)), p.Payload["key"])

			_, err := e.g.Apply(e.ctx, p.ID)
			require.NoError(t, err)
			got := e.noteBySlug(t, "example-ops", n.Slug)
			require.Equal(t, plans.StatusAbandoned, plans.StatusFromTags(got.Tags))
			require.Equal(t, "idea", plans.SlugFromTags(got.Tags), "it stays the plan's narrative")

			require.NoError(t, e.g.Undo(e.ctx, p.ID))
			back := e.noteBySlug(t, "example-ops", n.Slug)
			require.Equal(t, prior, plans.StatusFromTags(back.Tags))
			require.Equal(t, len(n.Tags), len(back.Tags), "no tag gained or lost: %v", back.Tags)
		})
	}
}

// Not an empty plan: a captured plan (the stale-plan pass's), a slug with
// steps in another project, a composition whose agent cache changed inside
// the threshold, one already settled, or agent caches alone.
func TestWgEmptyPlan_NotProposed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, e *wgEnv)
	}{
		{"a captured plan", func(t *testing.T, e *wgEnv) {
			writePlanNote(t, e.mgr, "cc-plan-idea", "idea", "An idea", plans.StatusPresented, e.days(50))
		}},
		{"steps in another project", func(t *testing.T, e *wgEnv) {
			e.narrative(t, "example-ops", "idea", "An idea", e.days(50))
			e.step(t, "example-app", "idea", "work", core.TaskDone, e.days(50))
		}},
		{"a supporting note updated inside the threshold", func(t *testing.T, e *wgEnv) {
			e.narrative(t, "example-ops", "idea", "An idea", e.days(50))
			_, err := e.mgr.WriteNote(e.ctx, core.Note{
				ID: mustID(t), Slug: "cc-agent-x1", Title: "[Explore] notes", Project: "example-ops",
				Description: "cached subagent run", Body: "report",
				Tags:    []string{plans.SlugTag("idea"), plans.TagAgent},
				Created: e.days(5), Updated: e.days(5),
			})
			require.NoError(t, err)
		}},
		{"already abandoned", func(t *testing.T, e *wgEnv) {
			e.narrative(t, "example-ops", "idea", "An idea", e.days(50), "plan-status:abandoned")
		}},
		{"agent caches alone", func(t *testing.T, e *wgEnv) {
			_, err := e.mgr.WriteNote(e.ctx, core.Note{
				ID: mustID(t), Slug: "cc-agent-x1", Title: "[Explore] notes", Project: "example-ops",
				Description: "cached subagent run", Body: "report",
				Tags:    []string{plans.SlugTag("idea"), plans.TagAgent},
				Created: e.days(50), Updated: e.days(50),
			})
			require.NoError(t, err)
		}},
		{"exactly at the threshold", func(t *testing.T, e *wgEnv) {
			e.narrative(t, "example-ops", "idea", "An idea", e.days(30))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newWgEnv(t)
			tc.setup(t, e)
			require.Zero(t, e.run(t, e.g.proposeStalledPlans))
		})
	}
}

// An empty plan that gained a step, or whose note changed, since the proposal
// is moot, and the note keeps its tags.
func TestWgEmptyPlan_MovedOnSinceIsMoot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, e *wgEnv, n core.Note)
		want   string
	}{
		{"a step added", func(t *testing.T, e *wgEnv, _ core.Note) {
			e.step(t, "example-ops", "idea", "first step", core.TaskOpen, e.now)
		}, "the plan changed: it has steps"},
		{"the note edited", func(t *testing.T, e *wgEnv, n core.Note) {
			idx, ok, err := store.NoteByID(e.ctx, e.db, n.ID)
			require.NoError(t, err)
			require.True(t, ok)
			_, err = e.mgr.MutateNote(e.ctx, idx.FilePath, func(_ context.Context, note core.Note) (core.Note, error) {
				note.Body += "\nMore thoughts."
				note.Updated = e.days(1)
				return note, nil
			})
			require.NoError(t, err)
		}, "a note of the plan was updated since this was proposed"},
		{"the note settled by hand", func(t *testing.T, e *wgEnv, n core.Note) {
			idx, _, err := store.NoteByID(e.ctx, e.db, n.ID)
			require.NoError(t, err)
			_, err = e.mgr.MutateNote(e.ctx, idx.FilePath, func(_ context.Context, note core.Note) (core.Note, error) {
				note.Tags = plans.SetStatusTag(note.Tags, plans.StatusShipped)
				return note, nil
			})
			require.NoError(t, err)
		}, "the plan note is shipped now"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newWgEnv(t)
			n := e.narrative(t, "example-ops", "idea", "An idea nobody started", e.days(50))
			require.Equal(t, 1, e.run(t, e.g.proposeStalledPlans))
			p := e.pending(t, store.ProposalSettlePlan)[0]
			tc.change(t, e, n)
			result, err := e.g.Apply(e.ctx, p.ID)
			require.NoError(t, err)
			require.Equal(t, store.ProposalDismissed, result["status"])
			require.Contains(t, result["settled"], tc.want)
			require.NotEqual(t, plans.StatusAbandoned, plans.StatusFromTags(e.noteBySlug(t, "example-ops", n.Slug).Tags))
		})
	}
}
