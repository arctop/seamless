package gardener

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// wgEnv is a gardener over a throwaway store with the work record's passes
// at their defaults (stale_task_days 60, stalled_plan_days 30), a fixed
// clock, and an event recorder whose milestone layer is armed, so a close
// that completes a plan mints plan.shipped as the daemon's would.
type wgEnv struct {
	ctx context.Context
	g   *Service
	db  *sql.DB
	mgr *files.Manager
	rec *events.Recorder
	now time.Time
}

func newWgEnv(t *testing.T) *wgEnv {
	t.Helper()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, slog.Default())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	rec := events.NewRecorder(db)
	rec.ArmMilestones()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	g := New(db, mgr, nil, nil, rec, Config{StaleTaskDays: 60, StalledPlanDays: 30}, slog.Default())
	g.now = func() time.Time { return now }
	return &wgEnv{ctx: context.Background(), g: g, db: db, mgr: mgr, rec: rec, now: now}
}

// days is now minus n days.
func (e *wgEnv) days(n int) time.Time { return e.now.Add(-time.Duration(n) * 24 * time.Hour) }

// task creates a task in project, created and last touched at at; mods adjust
// it before it is written.
func (e *wgEnv) task(t *testing.T, project, title string, at time.Time, mods ...func(*core.Task)) core.Task {
	t.Helper()
	tk := core.Task{
		ID: mustID(t), ProjectSlug: project, Title: title, Status: core.TaskOpen,
		CreatedBy: "agent", CreatedAt: at, UpdatedAt: at,
	}
	for _, m := range mods {
		m(&tk)
	}
	require.NoError(t, store.CreateTask(e.ctx, e.db, tk))
	return tk
}

// run runs one pass with the store's suppression set, as Propose would.
func (e *wgEnv) run(t *testing.T, pass func(context.Context, seenKeys) (int, error)) int {
	t.Helper()
	seen, err := loadSeen(e.ctx, e.db)
	require.NoError(t, err)
	n, err := pass(e.ctx, seen)
	require.NoError(t, err)
	return n
}

func (e *wgEnv) pending(t *testing.T, kind string) []store.Proposal {
	t.Helper()
	ps, err := store.PendingProposals(e.ctx, e.db, kind)
	require.NoError(t, err)
	return ps
}

func (e *wgEnv) reload(t *testing.T, id string) core.Task {
	t.Helper()
	tk, err := store.TaskByID(e.ctx, e.db, id)
	require.NoError(t, err)
	return tk
}

// transitions are the task.transition events about one task, oldest first.
func (e *wgEnv) transitions(t *testing.T, id string) []map[string]any {
	t.Helper()
	evs, err := e.rec.ByKinds(e.ctx, []core.EventKind{core.EventTaskTransition}, "", "", 500)
	require.NoError(t, err)
	var out []map[string]any
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].ItemID == id {
			out = append(out, evs[i].Payload)
		}
	}
	return out
}

func proposedIDs(ps []store.Proposal) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, payloadString(p.Payload, "id"))
	}
	return out
}

// A ready step untouched past the threshold is proposed; one that is gated,
// blocked, claimed, starred, a gate itself, closed or touched inside the
// threshold is not. The boundary is inclusive: at exactly the threshold the
// step is stale.
func TestWgStaleTask_ProposesOnlyReadyUntouchedSteps(t *testing.T) {
	e := newWgEnv(t)
	stale := e.task(t, "example-ops", "stale and ready", e.days(61))
	boundary := e.task(t, "example-ops", "exactly at the threshold", e.days(60))
	e.task(t, "example-ops", "touched inside the threshold", e.days(59))
	e.task(t, "example-ops", "its own gate is open", e.days(90), func(tk *core.Task) {
		tk.Gate = core.TaskGate{Who: "owner", What: "approve the copy"}
	})
	gate := e.task(t, "example-ops", "a gate", e.days(90), func(tk *core.Task) {
		tk.Kind, tk.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign the contract"}
	})
	e.task(t, "example-ops", "waits on the gate", e.days(90), func(tk *core.Task) { tk.DependsOn = []string{gate.ID} })
	blocker := e.task(t, "example-ops", "recent blocker", e.days(1))
	e.task(t, "example-ops", "blocked by unfinished work", e.days(90), func(tk *core.Task) { tk.DependsOn = []string{blocker.ID} })
	lapsed := e.days(80).Add(time.Hour)
	e.task(t, "example-ops", "claimed, lease lapsed", e.days(80), func(tk *core.Task) {
		tk.Status, tk.ClaimedBy, tk.LeaseExpiresAt = core.TaskInProgress, "cc/holder", &lapsed
	})
	starred := e.task(t, "example-ops", "starred", e.days(90))
	require.NoError(t, store.SetTaskFavorite(e.ctx, e.db, starred.ID, true))
	closedAt := e.days(70)
	e.task(t, "example-ops", "already done", e.days(70), func(tk *core.Task) { tk.Status, tk.ClosedAt = core.TaskDone, &closedAt })

	require.Equal(t, 2, e.run(t, e.g.proposeStaleTasks))
	props := e.pending(t, store.ProposalStaleTask)
	require.ElementsMatch(t, []string{stale.ID, boundary.ID}, proposedIDs(props))

	for _, p := range props {
		if payloadString(p.Payload, "id") != stale.ID {
			continue
		}
		require.Equal(t, "stale and ready", p.Payload["title"])
		require.Equal(t, "example-ops", p.Payload["project"])
		require.Equal(t, settleDrop, p.Payload["settle"])
		require.Equal(t, core.FormatTime(stale.UpdatedAt), p.Payload["updated_at"])
		require.Equal(t, "open and ready, untouched for 61d", p.Payload["reason"])
		require.EqualValues(t, 61, p.Payload["idle_days"])
		require.NotContains(t, p.Payload, "plan_slug", "not a plan step")
		require.NotContains(t, p.Payload, "plan", "the console reads plan as a request's batch")
		require.Equal(t, staleTaskKey(stale), p.Payload["key"])
	}
}

// 0 turns the pass off: called directly it finds nothing, and a run names it
// as skipped with that reason.
func TestWgStaleTask_ZeroThresholdIsOff(t *testing.T) {
	e := newWgEnv(t)
	e.task(t, "example-ops", "ancient", e.days(400))
	e.g.cfg.StaleTaskDays = 0
	require.Zero(t, e.run(t, e.g.proposeStaleTasks))
	res, err := e.g.Propose(e.ctx)
	require.NoError(t, err)
	require.Contains(t, res.Skipped, SkippedPass{Pass: PassStaleTask, Reason: "off in the config"})
	require.Zero(t, res.StaleTasks)
	require.Empty(t, e.pending(t, store.ProposalStaleTask))
}

// A dismissal holds for the stretch of idleness it answered: the next runs
// leave the task alone until it is touched, and once it has gone stale again
// it is proposed again under a new key.
func TestWgStaleTask_DismissalHoldsUntilTouchedAndStaleAgain(t *testing.T) {
	e := newWgEnv(t)
	tk := e.task(t, "example-ops", "nobody wants this", e.days(70))
	require.Equal(t, 1, e.run(t, e.g.proposeStaleTasks))
	first := e.pending(t, store.ProposalStaleTask)[0]
	require.NoError(t, e.g.Dismiss(e.ctx, first.ID))

	require.Zero(t, e.run(t, e.g.proposeStaleTasks), "the dismissal holds")

	// Someone touches it (an edit bumps updated_at) ...
	title := "nobody wants this, edited"
	_, err := store.UpdateTask(e.ctx, e.db, tk.ID, store.TaskPatch{Title: &title}, "cc/editor", e.days(5))
	require.NoError(t, err)
	require.Zero(t, e.run(t, e.g.proposeStaleTasks), "touched inside the threshold")

	// ... and it goes stale again.
	later := e.now.AddDate(0, 0, 60)
	e.g.now = func() time.Time { return later }
	require.Equal(t, 1, e.run(t, e.g.proposeStaleTasks), "stale again, a new stretch")
	again := e.pending(t, store.ProposalStaleTask)[0]
	require.NotEqual(t, first.Payload["key"], again.Payload["key"])
	require.Equal(t, tk.ID, again.Payload["id"])
}

// A run creates at most five, the longest untouched first; the next run
// takes the rest.
func TestWgStaleTask_AtMostFiveARunOldestFirst(t *testing.T) {
	e := newWgEnv(t)
	var ids []string
	for i := range 7 {
		ids = append(ids, e.task(t, "example-ops", "stale "+string(rune('a'+i)), e.days(100-i)).ID)
	}
	require.Equal(t, staleTaskMaxPerRun, e.run(t, e.g.proposeStaleTasks))
	require.ElementsMatch(t, ids[:5], proposedIDs(e.pending(t, store.ProposalStaleTask)), "the five oldest")
	require.Equal(t, 2, e.run(t, e.g.proposeStaleTasks))
	require.ElementsMatch(t, ids, proposedIDs(e.pending(t, store.ProposalStaleTask)))
}

// Apply drops the task with a transition by the gardener and one body line
// naming the proposal and the day it was last touched; undo reopens it.
func TestWgStaleTask_ApplyDropsAndUndoReopens(t *testing.T) {
	e := newWgEnv(t)
	tk := e.task(t, "example-ops", "forgotten", e.days(75), func(tk *core.Task) { tk.Body = "the original body" })
	require.Equal(t, 1, e.run(t, e.g.proposeStaleTasks))
	p := e.pending(t, store.ProposalStaleTask)[0]

	result, err := e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
	require.NoError(t, err)
	require.Equal(t, "applied", result["status"])
	require.Equal(t, string(core.TaskDropped), result["to"])

	got := e.reload(t, tk.ID)
	require.Equal(t, core.TaskDropped, got.Status)
	require.True(t, strings.HasPrefix(got.Body, "the original body\n\n"), "the body is kept: %q", got.Body)
	wantLine := "Dropped by the gardener (proposal " + p.ID + "): it sat open and ready, untouched since " +
		e.days(75).Format("2006-01-02") + "."
	require.True(t, strings.HasSuffix(got.Body, wantLine+"\n"), "one appended line: %q", got.Body)
	require.Equal(t, 1, strings.Count(got.Body, "gardener"), "exactly one line")

	tr := e.transitions(t, tk.ID)
	require.Len(t, tr, 1)
	require.Equal(t, map[string]any{"to": "dropped", "from": "open", "by": "gardener", "settled": "stale_task"}, tr[0])

	require.NoError(t, e.g.Undo(e.ctx, p.ID))
	back := e.reload(t, tk.ID)
	require.Equal(t, core.TaskOpen, back.Status)
	tr = e.transitions(t, tk.ID)
	require.Len(t, tr, 2)
	require.Equal(t, map[string]any{"to": "open", "from": "dropped", "by": "gardener", "restored": "stale_task"}, tr[1])
	reopened, _, err := store.ProposalByID(e.ctx, e.db, p.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalPending, reopened.Status)

	// The undo touched the task, so the reopened proposal is moot at the next
	// upkeep, and a later stretch of idleness raises a new one.
	e.g.settleMootProposals(WithActor(e.ctx, ByGardener))
	settled, _, err := store.ProposalByID(e.ctx, e.db, p.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalDismissed, settled.Status)
}

// Undo refuses a task that moved on from the status the apply gave it.
func TestWgStaleTask_UndoRefusesATaskReopenedSince(t *testing.T) {
	e := newWgEnv(t)
	tk := e.task(t, "example-ops", "forgotten", e.days(75))
	require.Equal(t, 1, e.run(t, e.g.proposeStaleTasks))
	p := e.pending(t, store.ProposalStaleTask)[0]
	_, err := e.g.Apply(e.ctx, p.ID)
	require.NoError(t, err)

	open := core.TaskOpen
	_, err = store.UpdateTask(e.ctx, e.db, tk.ID, store.TaskPatch{Status: &open}, "console", e.now)
	require.NoError(t, err)
	require.ErrorContains(t, e.g.Undo(e.ctx, p.ID), "is now open, not the dropped this proposal set")
	still, _, err := store.ProposalByID(e.ctx, e.db, p.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalApplied, still.Status, "a refused undo leaves the proposal applied")
}

// A task claimed, touched, starred, closed or deleted between proposal and
// apply makes the proposal moot: the apply settles it as dismissed and leaves
// the task alone, and so does the upkeep.
func TestWgStaleTask_MovedOnSinceIsMoot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, e *wgEnv, id string)
		want   string
	}{
		{"claimed", func(t *testing.T, e *wgEnv, id string) {
			_, err := store.ClaimTask(e.ctx, e.db, id, "cc/worker", time.Hour, e.now)
			require.NoError(t, err)
		}, "is in_progress now"},
		{"touched", func(t *testing.T, e *wgEnv, id string) {
			body := "more detail"
			_, err := store.UpdateTask(e.ctx, e.db, id, store.TaskPatch{AppendBody: &body}, "cc/editor", e.days(1))
			require.NoError(t, err)
		}, "was touched since this was proposed"},
		{"starred", func(t *testing.T, e *wgEnv, id string) {
			require.NoError(t, store.SetTaskFavorite(e.ctx, e.db, id, true))
		}, "was starred since this was proposed"},
		{"done", func(t *testing.T, e *wgEnv, id string) {
			done := core.TaskDone
			_, err := store.UpdateTask(e.ctx, e.db, id, store.TaskPatch{Status: &done}, "cc/worker", e.days(1))
			require.NoError(t, err)
		}, "is done now"},
		{"deleted", func(t *testing.T, e *wgEnv, id string) {
			_, err := e.db.ExecContext(e.ctx, `DELETE FROM tasks WHERE id = ?`, id)
			require.NoError(t, err)
		}, "the task no longer exists"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newWgEnv(t)
			tk := e.task(t, "example-ops", "forgotten", e.days(75))
			require.Equal(t, 1, e.run(t, e.g.proposeStaleTasks))
			p := e.pending(t, store.ProposalStaleTask)[0]
			tc.change(t, e, tk.ID)
			before, _ := store.TaskByID(e.ctx, e.db, tk.ID)

			result, err := e.g.Apply(e.ctx, p.ID)
			require.NoError(t, err)
			require.Equal(t, store.ProposalDismissed, result["status"])
			require.Contains(t, result["settled"], tc.want)
			after, _ := store.TaskByID(e.ctx, e.db, tk.ID)
			require.Equal(t, before, after, "a moot apply leaves the task alone")
			require.Empty(t, e.transitions(t, tk.ID), "no transition by the gardener")
		})
	}

	t.Run("the upkeep settles it too", func(t *testing.T) {
		e := newWgEnv(t)
		tk := e.task(t, "example-ops", "forgotten", e.days(75))
		require.Equal(t, 1, e.run(t, e.g.proposeStaleTasks))
		_, err := store.ClaimTask(e.ctx, e.db, tk.ID, "cc/worker", time.Hour, e.now)
		require.NoError(t, err)
		e.g.settleMootProposals(WithActor(e.ctx, ByGardener))
		require.Empty(t, e.pending(t, store.ProposalStaleTask))
	})
}

// The apply's own re-check: called directly, past the upkeep's moot pass, an
// apply that finds the task claimed returns errWentMoot (which Apply settles
// as moot), never a plain error that keeps the proposal pending, and leaves
// the claim alone. A claim taken in the instant between that re-check and the
// write meets the store's holder lock instead, which settleTask maps to
// errWentMoot as well; only a race reaches it, so no test here does.
func TestWgStaleTask_ClaimUnderTheApplyIsMoot(t *testing.T) {
	e := newWgEnv(t)
	tk := e.task(t, "example-ops", "forgotten", e.days(75))
	require.Equal(t, 1, e.run(t, e.g.proposeStaleTasks))
	p := e.pending(t, store.ProposalStaleTask)[0]
	_, err := store.ClaimTask(e.ctx, e.db, tk.ID, "cc/worker", time.Hour, e.now)
	require.NoError(t, err)

	_, err = e.g.applyStaleTask(e.ctx, p, e.now)
	var moot errWentMoot
	require.ErrorAs(t, err, &moot)
	require.Equal(t, core.TaskInProgress, e.reload(t, tk.ID).Status)
}

// done needs evidence the work landed: commits recorded on the task, or a
// commit subject in a mapped repo naming its id. Without either it is a drop,
// and a subject that names another task is no evidence.
func TestWgStaleTask_DoneOnlyOnEvidence(t *testing.T) {
	e := newWgEnv(t)
	recorded := e.task(t, "demo", "recorded commits", e.days(90))
	const commit = "1234567890abcdef1234567890abcdef12345678"
	_, err := store.UpdateTask(e.ctx, e.db, recorded.ID, store.TaskPatch{AddCommits: []string{commit}}, "cc/worker", e.days(90))
	require.NoError(t, err)
	named := e.task(t, "demo", "named in a commit subject", e.days(85))
	other := e.task(t, "demo", "nothing names it", e.days(80))

	const (
		hashA = "aaaa000000000000000000000000000000000000"
		hashB = "bbbb000000000000000000000000000000000000"
		hashC = "cccc000000000000000000000000000000000000"
	)
	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	require.NoError(t, os.MkdirAll(filepath.Join(gitDir, "logs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte(hashC+"\n"), 0o644))
	reflog := "0000000000000000000000000000000000000000 " + hashA + " A <a@b.c> 1720000000 +0000\tcommit (initial): first\n" +
		hashA + " " + hashB + " A <a@b.c> 1720000100 +0000\tcommit: fix the export (" + strings.ToLower(named.ID) + ")\n" +
		hashB + " " + hashC + " A <a@b.c> 1720000200 +0000\tcheckout: moving from main to " + other.ID + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(gitDir, "logs", "HEAD"), []byte(reflog), 0o644))
	require.NoError(t, store.AddRepoMapping(e.ctx, e.db, repo, "demo"))

	require.Equal(t, 3, e.run(t, e.g.proposeStaleTasks))
	byTask := map[string]store.Proposal{}
	for _, p := range e.pending(t, store.ProposalStaleTask) {
		byTask[payloadString(p.Payload, "id")] = p
	}

	p := byTask[recorded.ID]
	require.Equal(t, settleDone, p.Payload["settle"])
	require.Equal(t, []any{commit[:12]}, p.Payload["recorded_commits"])
	require.EqualValues(t, 1, p.Payload["recorded_count"])
	require.Equal(t, "open and ready, untouched for 90d, but 1 commit(s) name it", p.Payload["reason"])

	p = byTask[named.ID]
	require.Equal(t, settleDone, p.Payload["settle"])
	require.NotEmpty(t, p.Payload["repo"])
	require.Equal(t, []any{hashB[:12] + " commit: fix the export (" + strings.ToLower(named.ID) + ")"}, p.Payload["commits"])

	p = byTask[other.ID]
	require.Equal(t, settleDrop, p.Payload["settle"], "a checkout is no landed commit")
	require.NotContains(t, p.Payload, "commits")

	// Applying the evidenced one marks it done.
	_, err = e.g.Apply(e.ctx, byTask[named.ID].ID)
	require.NoError(t, err)
	got := e.reload(t, named.ID)
	require.Equal(t, core.TaskDone, got.Status)
	require.Contains(t, got.Body, "Marked done by the gardener (proposal "+byTask[named.ID].ID+")")
	require.Equal(t, "done", e.transitions(t, named.ID)[0]["to"])
}

// A step of a plan a pending settle_plan proposal covers is that proposal's,
// so the stale-task pass leaves it alone.
func TestWgStaleTask_LeavesAPlanBeingSettledToItsProposal(t *testing.T) {
	e := newWgEnv(t)
	step := e.task(t, "example-ops", "a plan step", e.days(90), func(tk *core.Task) { tk.PlanSlug = "rollout" })
	loose := e.task(t, "example-ops", "a loose task", e.days(90))
	_, err := store.CreateProposal(e.ctx, e.db, store.ProposalSettlePlan, map[string]any{
		"key": "settle_plan:example-ops:rollout:1", "project": "example-ops", "slug": "rollout", "variant": variantStalled,
	})
	require.NoError(t, err)

	require.Equal(t, 1, e.run(t, e.g.proposeStaleTasks))
	require.Equal(t, []string{loose.ID}, proposedIDs(e.pending(t, store.ProposalStaleTask)))

	// The same step in another project's plan of that slug is not covered.
	other := e.task(t, "example-app", "same slug elsewhere", e.days(90), func(tk *core.Task) { tk.PlanSlug = "rollout" })
	require.Equal(t, 1, e.run(t, e.g.proposeStaleTasks))
	require.ElementsMatch(t, []string{loose.ID, other.ID}, proposedIDs(e.pending(t, store.ProposalStaleTask)))
	require.NotContains(t, proposedIDs(e.pending(t, store.ProposalStaleTask)), step.ID)
	for _, p := range e.pending(t, store.ProposalStaleTask) {
		if p.Payload["id"] == other.ID {
			require.Equal(t, "rollout", p.Payload["plan_slug"])
		}
	}
}
