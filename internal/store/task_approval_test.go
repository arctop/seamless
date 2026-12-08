package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
)

// Task approval (plan family-fences-board-warrants, FF5): a proposed task is
// a real task held for the owner's approval -- not ready, not claimable, in
// a queue group of its own -- and approval binds it to its content hash, which
// a later content change gives up (F4). Generic names only.

var taNow = time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)

// taTask creates a task in project with the given approval state and returns
// its id; seq orders creation.
func taTask(t *testing.T, db *sql.DB, project, title string, state core.TaskApprovalState, seq int, deps ...string) string {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	at := taNow.Add(time.Duration(seq) * time.Minute)
	require.NoError(t, CreateTask(context.Background(), db, core.Task{ID: id, ProjectSlug: project, Title: title,
		Body: title + " body", Status: core.TaskOpen, DependsOn: deps, Approval: core.TaskApproval{State: state},
		CreatedAt: at, UpdatedAt: at}))
	return id
}

// taApprove previews the tasks ids names and approves them as the owner.
func taApprove(t *testing.T, db *sql.DB, ids ...string) []core.Task {
	t.Helper()
	ctx := context.Background()
	previews, err := PreviewTaskApprovals(ctx, db, ids)
	require.NoError(t, err)
	hashes := map[string]string{}
	for _, p := range previews {
		hashes[p.Task.ID] = p.Hash
	}
	got, err := ApproveTasks(AsOwnerConsole(ctx), db, ids, TaskApprovalDecision{Hashes: hashes}, taNow)
	require.NoError(t, err)
	return got
}

func taGet(t *testing.T, db *sql.DB, id string) core.Task {
	t.Helper()
	got, err := TaskByID(context.Background(), db, id)
	require.NoError(t, err)
	return got
}

// The content hash is SHA-256 over the RFC 8785 form of exactly
// {"v":1,"project","title","body","depends_on":[sorted ids]}: its members in
// code-unit order, the ids sorted, nothing else of the task in it.
func TestTaskContentHash_IsTheCanonicalFormsHash(t *testing.T) {
	task := core.Task{ID: "01T", ProjectSlug: "example-co-vault", Title: "Re-key \"the\" module",
		Body: "Line one.\nLine two: é", DependsOn: []string{"01B", "01A"}}
	canonical := `{"body":"Line one.\nLine two: é","depends_on":["01A","01B"],"project":"example-co-vault",` +
		`"title":"Re-key \"the\" module","v":1}`
	sum := sha256.Sum256([]byte(canonical))
	got, err := TaskContentHash(task)
	require.NoError(t, err)
	require.Equal(t, "sha256:"+hex.EncodeToString(sum[:]), got)

	// Nothing but those four fields moves it.
	other := task
	other.Status, other.PlanSlug, other.ClaimedBy, other.Kind = core.TaskInProgress, "example-plan", "01S", core.TaskKindGate
	other.Gate = core.TaskGate{Who: "owner", What: "sign"}
	other.DependsOn = []string{"01A", "01B"}
	same, err := TaskContentHash(other)
	require.NoError(t, err)
	require.Equal(t, got, same)
	for name, change := range map[string]func(*core.Task){
		"title":   func(c *core.Task) { c.Title += "!" },
		"body":    func(c *core.Task) { c.Body += "!" },
		"project": func(c *core.Task) { c.ProjectSlug = "example-co-app" },
		"deps":    func(c *core.Task) { c.DependsOn = []string{"01A"} },
	} {
		c := task
		change(&c)
		h, err := TaskContentHash(c)
		require.NoError(t, err)
		require.NotEqual(t, got, h, name)
	}
	none, err := TaskContentHash(core.Task{ProjectSlug: "p"})
	require.NoError(t, err)
	sum = sha256.Sum256([]byte(`{"body":"","depends_on":[],"project":"p","title":"","v":1}`))
	require.Equal(t, "sha256:"+hex.EncodeToString(sum[:]), none, "no dependencies is an empty array")
}

// A proposed task is a real task, held: in no ready, blocked or gated group
// but its own; refused by a claim in its own words, and by a move to in
// progress; counted apart on the board; not claimable in its plan's rollup.
func TestProposedTask_HeldOutOfTheQueue(t *testing.T) {
	db := newTaskDB(t)
	ctx := context.Background()
	native := taTask(t, db, "demo", "native", core.TaskApprovalNative, 1)
	proposed := taTask(t, db, "demo", "proposed", core.TaskApprovalProposed, 2)
	blocked := taTask(t, db, "demo", "proposed and blocked", core.TaskApprovalProposed, 3, native)

	require.Equal(t, []string{"native"}, readyTitles(t, db, "demo"))
	b, err := BlockedTasks(ctx, db, "demo")
	require.NoError(t, err)
	require.Empty(t, b, "a proposal with a blocker is the proposed group's, not blocked")
	got, err := ProposedTasks(ctx, db, "demo")
	require.NoError(t, err)
	require.Equal(t, []string{proposed, blocked}, taskIDs(got))

	_, err = ClaimTask(ctx, db, proposed, "01SESSION", time.Minute, taNow)
	require.ErrorIs(t, err, ErrTaskProposed)
	require.Contains(t, err.Error(), "waiting for the owner's approval")
	require.NotErrorIs(t, err, ErrTaskClaimConflict)
	inProgress := core.TaskInProgress
	_, err = UpdateTask(ctx, db, proposed, TaskPatch{Status: &inProgress}, "", taNow)
	require.ErrorIs(t, err, ErrTaskProposed, "a proposal is not started either")

	counts, err := TaskCountsByProject(ctx, db, taNow)
	require.NoError(t, err)
	require.Equal(t, TaskCounts{Ready: 1, Proposed: 2}, counts["demo"])

	// In a plan: a step of it, counted, never claimable.
	id, err := core.NewID()
	require.NoError(t, err)
	require.NoError(t, CreateTask(ctx, db, core.Task{ID: id, ProjectSlug: "demo", Title: "step", PlanSlug: "example-plan",
		Status: core.TaskOpen, Approval: core.TaskApproval{State: core.TaskApprovalProposed}, CreatedAt: taNow, UpdatedAt: taNow}))
	plans, err := ActivePlans(ctx, db, "demo")
	require.NoError(t, err)
	require.Len(t, plans, 1)
	require.Equal(t, 1, plans[0].Total)
	require.Zero(t, plans[0].Claimable)
	steps, err := ProposedTasksForPlan(ctx, db, "demo", "example-plan")
	require.NoError(t, err)
	require.Equal(t, []string{id}, taskIDs(steps))

	require.ErrorIs(t, CreateTask(ctx, db, core.Task{ID: "01BAD2", ProjectSlug: "demo", Title: "x", Status: core.TaskOpen,
		Approval: core.TaskApproval{State: "maybe"}, CreatedAt: taNow, UpdatedAt: taNow}), ErrTaskApproval)
}

// Approval records the content hash the owner was shown, when and by whom,
// and makes the task ready once nothing else holds it. A batch is all or
// nothing: one task that moved since the preview, one that is not proposed,
// one with no hash, or a restricted account asking, approves none.
func TestApproveTasks_RecordsTheHash(t *testing.T) {
	db := newTaskDB(t)
	ctx := context.Background()
	a := taTask(t, db, "demo", "a", core.TaskApprovalProposed, 1)
	b := taTask(t, db, "demo", "b", core.TaskApprovalProposed, 2)
	native := taTask(t, db, "demo", "native", core.TaskApprovalNative, 3)
	previews, err := PreviewTaskApprovals(ctx, db, []string{a, b})
	require.NoError(t, err)
	hashes := map[string]string{a: previews[0].Hash, b: previews[1].Hash}
	batch, err := TaskApprovalBatchHash(previews)
	require.NoError(t, err)
	reversed, err := TaskApprovalBatchHash([]TaskApprovalPreview{previews[1], previews[0]})
	require.NoError(t, err)
	require.Equal(t, batch, reversed, "a batch's hash does not depend on its order")

	stale := map[string]string{a: hashes[a], b: "sha256:" + hex.EncodeToString(make([]byte, 32))}
	owner := AsOwnerConsole(ctx)
	restricted := access.WithView(ctx, taRestrictedView(t))
	for name, tc := range map[string]struct {
		ctx context.Context
		ids []string
		d   TaskApprovalDecision
	}{
		"a hash the preview did not show": {owner, []string{a, b}, TaskApprovalDecision{Hashes: stale}},
		"a task with no hash":             {owner, []string{a, b}, TaskApprovalDecision{Hashes: map[string]string{a: hashes[a]}}},
		"a native task":                   {owner, []string{a, native}, TaskApprovalDecision{Hashes: map[string]string{a: hashes[a], native: "sha256:x"}}},
		"a task named twice":              {owner, []string{a, a}, TaskApprovalDecision{Hashes: hashes}},
		"no task":                         {owner, nil, TaskApprovalDecision{Hashes: hashes}},
		// The owner's own account runs ordinary agents (owner answer M2): a
		// call that is not the console's owner path -- an MCP tool, a seam
		// command, the gardener -- approves nothing, whatever account it is.
		"the owner's account off the console": {ctx, []string{a, b}, TaskApprovalDecision{Hashes: hashes}},
		"a restricted account":                {restricted, []string{a, b}, TaskApprovalDecision{Hashes: hashes}},
		"a restricted account, marked":        {AsOwnerConsole(restricted), []string{a, b}, TaskApprovalDecision{Hashes: hashes}},
	} {
		_, err := ApproveTasks(tc.ctx, db, tc.ids, tc.d, taNow)
		require.ErrorIs(t, err, ErrTaskApproval, name)
		require.True(t, taGet(t, db, a).Approval.Proposed(), "%s: nothing of the batch is approved", name)
	}

	// The world moves: b's body changes after the preview.
	body := "b's new body"
	_, err = UpdateTask(ctx, db, b, TaskPatch{Body: &body}, "", taNow)
	require.NoError(t, err)
	_, err = ApproveTasks(owner, db, []string{a, b}, TaskApprovalDecision{Hashes: hashes}, taNow)
	require.ErrorIs(t, err, ErrTaskApproval)
	require.Contains(t, err.Error(), "preview it again")
	require.True(t, taGet(t, db, b).Approval.Proposed(), "an adjusted proposal stays proposed")

	got := taApprove(t, db, a, b)
	require.Len(t, got, 2)
	for _, task := range got {
		want, err := TaskContentHash(task)
		require.NoError(t, err)
		require.Equal(t, core.TaskApprovalApproved, task.Approval.State)
		require.Equal(t, want, task.Approval.Hash)
		require.Equal(t, TaskApprovedByOwner, task.Approval.By)
		require.NotNil(t, task.Approval.At)
		require.True(t, task.Approval.At.Equal(taNow))
		read, err := TaskApprovalOf(ctx, db, task.ID)
		require.NoError(t, err)
		require.Equal(t, TaskApprovalRead{ID: task.ID, Project: "demo", State: core.TaskApprovalApproved, Hash: want}, read)
	}
	require.ElementsMatch(t, []string{"a", "b", "native"}, readyTitles(t, db, "demo"), "approval makes them ready")
	res, err := ClaimTask(ctx, db, a, "01SESSION", time.Minute, taNow)
	require.NoError(t, err)
	require.Equal(t, core.TaskInProgress, res.Task.Status)

	_, err = ApproveTasks(owner, db, []string{b}, TaskApprovalDecision{Hashes: map[string]string{b: got[1].Approval.Hash}}, taNow)
	require.ErrorIs(t, err, ErrTaskApproval, "an approved task is not approved twice")
	read, err := TaskApprovalOf(ctx, db, native)
	require.NoError(t, err)
	require.Equal(t, TaskApprovalRead{ID: native, Project: "demo"}, read, "a native task is not approved at any hash")
	_, err = TaskApprovalOf(ctx, db, "01MISSING")
	require.ErrorIs(t, err, ErrTaskNotFound)
}

// taRestrictedView is a restricted account's view, for the owner-only
// refusal.
func taRestrictedView(t *testing.T) access.View {
	t.Helper()
	p, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: config.BareRestricted("_example_agent")},
		func(n string) (access.Account, error) {
			switch n {
			case "owner":
				return access.Account{UID: 501, Name: n}, nil
			case "_example_agent":
				return access.Account{UID: 540, Name: n}, nil
			}
			return access.Account{}, fmt.Errorf("unknown account %q", n)
		})
	require.NoError(t, err)
	v, ok := p.PeerView(540)
	require.True(t, ok)
	return v
}

// F4: an approved task returns to proposed when its title or body is
// replaced, its dependencies change, its project moves, or a line is
// appended by anyone but the console acting as the owner (AsOwnerConsole) or
// a session homed in its project.
// Status, gate, claim and commit changes never demote, and neither does
// resending the text it has.
func TestTaskApproval_DemotionRules(t *testing.T) {
	str := func(s string) *string { return &s }
	status := func(s core.TaskStatus) *core.TaskStatus { return &s }
	tests := []struct {
		name    string
		patch   func(blocker string) TaskPatch
		actor   string // "home", "elsewhere", "unknown" (no session row) or "" (no session)
		account bool   // a restricted account's request
		owner   bool   // the console's owner write path (AsOwnerConsole)
		demotes bool
	}{
		{name: "title replaced", patch: func(string) TaskPatch { return TaskPatch{Title: str("a new title")} }, demotes: true},
		{name: "body replaced", patch: func(string) TaskPatch { return TaskPatch{Body: str("a new body")} }, demotes: true},
		{name: "a dependency added", patch: func(b string) TaskPatch { return TaskPatch{AddDependsOn: []string{b}} }, demotes: true},
		{name: "a dependency removed", patch: func(b string) TaskPatch { return TaskPatch{RemoveDependsOn: []string{taDep}} }, demotes: true},
		{name: "moved to another project", patch: func(string) TaskPatch { return TaskPatch{ProjectSlug: str("elsewhere")} }, demotes: true},
		{name: "a line from a session homed elsewhere", patch: func(string) TaskPatch { return TaskPatch{AppendBody: str("a line")} },
			actor: "elsewhere", demotes: true},
		{name: "a line from a restricted account", patch: func(string) TaskPatch { return TaskPatch{AppendBody: str("a line")} },
			account: true, demotes: true},
		// No session says nothing about who wrote the line: an MCP caller no
		// session names and a seam command run with no session demote, as
		// the gardener's actor (no session row) does.
		{name: "a line with no session", patch: func(string) TaskPatch { return TaskPatch{AppendBody: str("a line")} },
			demotes: true},
		{name: "a line from an actor no session row names", patch: func(string) TaskPatch { return TaskPatch{AppendBody: str("a line")} },
			actor: "unknown", demotes: true},
		{name: "a line from the console as the owner", patch: func(string) TaskPatch { return TaskPatch{AppendBody: str("a line")} },
			owner: true},
		{name: "the console's mark under a restricted account", patch: func(string) TaskPatch { return TaskPatch{AppendBody: str("a line")} },
			owner: true, account: true, demotes: true},
		{name: "a line from a session homed in its project", patch: func(string) TaskPatch { return TaskPatch{AppendBody: str("a line")} },
			actor: "home"},
		{name: "the same title resent", patch: func(string) TaskPatch { return TaskPatch{Title: str("approved")} }},
		{name: "the same body resent", patch: func(string) TaskPatch { return TaskPatch{Body: str("approved body")} }},
		{name: "a dependency it already has added", patch: func(string) TaskPatch { return TaskPatch{AddDependsOn: []string{taDep}} }},
		{name: "a status change", patch: func(string) TaskPatch { return TaskPatch{Status: status(core.TaskInProgress)} }},
		{name: "closed", patch: func(string) TaskPatch { return TaskPatch{Status: status(core.TaskDone)} }},
		{name: "a gate set", patch: func(string) TaskPatch {
			return TaskPatch{Gate: &TaskGatePatch{Who: str("owner"), What: str("sign the release")}}
		}},
		{name: "a commit recorded", patch: func(string) TaskPatch {
			return TaskPatch{AddCommits: []string{"0123456789abcdef0123456789abcdef01234567"}}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := newTaskDB(t)
			ctx := context.Background()
			dep := taTask(t, db, "demo", "dep", core.TaskApprovalNative, 1)
			_, err := db.ExecContext(ctx, `UPDATE tasks SET id = ? WHERE id = ?`, taDep, dep)
			require.NoError(t, err)
			blocker := taTask(t, db, "demo", "blocker", core.TaskApprovalNative, 2)
			id := taTask(t, db, "demo", "approved", core.TaskApprovalProposed, 3, taDep)
			approved := taApprove(t, db, id)[0]
			for slug, sid := range map[string]string{"demo": "01HOME", "other": "01ELSEWHERE"} {
				require.NoError(t, CreateSession(ctx, db, core.Session{ID: sid, Name: "sess/" + sid, ProjectSlug: slug,
					Status: core.SessionActive, CreatedAt: taNow, UpdatedAt: taNow}))
			}
			actor := map[string]string{"home": "01HOME", "elsewhere": "01ELSEWHERE", "unknown": "gardener"}[tc.actor]
			uctx := ctx
			if tc.account {
				uctx = access.WithView(uctx, taRestrictedView(t))
			}
			if tc.owner {
				uctx = AsOwnerConsole(uctx)
			}
			res, err := UpdateTaskDetailed(uctx, db, id, tc.patch(blocker), actor, taNow.Add(time.Hour))
			require.NoError(t, err)
			require.Equal(t, tc.demotes, res.Demoted)
			got := taGet(t, db, id)
			want := core.TaskApprovalApproved
			if tc.demotes {
				want = core.TaskApprovalProposed
			}
			require.Equal(t, want, got.Approval.State)
			require.Equal(t, approved.Approval.Hash, got.Approval.Hash, "the record of the approval stays")
			read := ApprovalReadOf(got)
			if tc.demotes {
				require.Empty(t, read.Hash, "a proposed task is approved at no hash")
				_, err := ClaimTask(ctx, db, id, "01CLAIMER", time.Minute, taNow.Add(2*time.Hour))
				require.True(t, errors.Is(err, ErrTaskProposed) || errors.Is(err, ErrTaskClosed), "%v", err)
			} else {
				require.Equal(t, approved.Approval.Hash, read.Hash)
			}
		})
	}

	// A claim and its release never demote.
	db := newTaskDB(t)
	ctx := context.Background()
	id := taTask(t, db, "demo", "claimed", core.TaskApprovalProposed, 1)
	taApprove(t, db, id)
	_, err := ClaimTask(ctx, db, id, "01HOLDER", time.Minute, taNow)
	require.NoError(t, err)
	_, err = ReleaseTask(ctx, db, id, "01HOLDER", taNow)
	require.NoError(t, err)
	require.Equal(t, core.TaskApprovalApproved, taGet(t, db, id).Approval.State)
}

// taDep is the dependency the demotion fixture's approved task starts with.
const taDep = "01TADEPENDENCY0000000000000"

// A demoted task in progress keeps its claim but no longer heartbeats: the
// claim is refused in the proposal's words.
func TestTaskApproval_DemotedWhileRunning(t *testing.T) {
	db := newTaskDB(t)
	ctx := context.Background()
	id := taTask(t, db, "demo", "running", core.TaskApprovalProposed, 1)
	taApprove(t, db, id)
	_, err := ClaimTask(ctx, db, id, "01HOLDER", time.Hour, taNow)
	require.NoError(t, err)
	title := "rewritten by its holder"
	res, err := UpdateTaskDetailed(ctx, db, id, TaskPatch{Title: &title}, "01HOLDER", taNow)
	require.NoError(t, err)
	require.True(t, res.Demoted)
	require.Equal(t, core.TaskInProgress, res.Task.Status)
	_, err = ClaimTask(ctx, db, id, "01HOLDER", time.Hour, taNow.Add(time.Minute))
	require.ErrorIs(t, err, ErrTaskProposed)
}

// The control view's plan_ref: an HMAC under this install's secret, minted
// once and kept, stable per (project, plan), different across either, and ""
// for no plan.
func TestOpaquePlanRef(t *testing.T) {
	db := newTaskDB(t)
	ctx := context.Background()
	secret, err := PlanRefSecret(ctx, db)
	require.NoError(t, err)
	require.Len(t, secret, 32)
	again, err := PlanRefSecret(ctx, db)
	require.NoError(t, err)
	require.Equal(t, secret, again, "minted once")
	ref := OpaquePlanRef(secret, "example-co-vault", "example-launch")
	require.Len(t, ref, 32)
	require.Equal(t, ref, OpaquePlanRef(secret, "example-co-vault", "example-launch"))
	require.NotEqual(t, ref, OpaquePlanRef(secret, "example-co-app", "example-launch"))
	require.NotEqual(t, ref, OpaquePlanRef(secret, "example-co-vault", "example-other"))
	require.NotEqual(t, ref, OpaquePlanRef([]byte("another install's secret, 32 b!"), "example-co-vault", "example-launch"))
	require.NotContains(t, ref, "launch")
	require.Empty(t, OpaquePlanRef(secret, "example-co-vault", ""))
}

// CanPropose: a control view proposes into its family's compartments while
// its clearance clears them, and into a standalone fenced project only
// through an open standing flow of kind task; nothing else.
func TestCanPropose(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	const ledger = "example-ledger"
	ffRegister(t, db, map[string]core.Isolation{ledger: core.IsolationConfidential})
	accounts := map[string]access.Account{"owner": {UID: 501, Name: "owner"}, "_example_dispatch": {UID: 541, Name: "_example_dispatch"}}
	p, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: "_example_dispatch", Family: ffCo, Compartments: []string{ffSafe}, Control: []string{ffVault, ffConf, ledger}},
	}}, func(n string) (access.Account, error) {
		if a, ok := accounts[n]; ok {
			return a, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", n)
	})
	require.NoError(t, err)
	agent := access.ProcessToken{PID: 20, Version: 200, Boot: rcBoot}
	request := func() context.Context {
		v, ok := p.PeerChainView(541, []access.ProcessToken{agent})
		require.True(t, ok)
		states, err := ReachProjects(ctx, db)
		require.NoError(t, err)
		rctx := access.WithView(ctx, v.WithReachStates(states.States(true)))
		g, err := ConversationClearance(rctx, db, ConversationRef{}, crNow)
		require.NoError(t, err)
		return access.WithGrants(rctx, g)
	}
	propose := func(rctx context.Context, target string) ProposeRefusal {
		ok, why, err := CanPropose(rctx, db, ffCoA, target)
		require.NoError(t, err)
		require.Equal(t, ok, why == ProposeAllowed)
		return why
	}
	rcAmbient(t, db, "_example_dispatch", "conv-d", ffCoA, agent)
	rctx := request()
	require.Equal(t, ProposeAllowed, propose(rctx, ffVault), "a compartment of its family")
	require.Equal(t, ProposeAllowed, propose(rctx, ffConf), "a standalone project a task flow reaches")
	require.Equal(t, ProposeNoFlow, propose(rctx, ledger), "a standalone project no flow reaches")
	require.Equal(t, ProposeNotControlled, propose(rctx, ffCoB), "a plain member is read and written outright")
	require.Equal(t, ProposeNotControlled, propose(ctx, ffVault), "the owner has no control view")

	ffApply(t, db, FamilyChange{Kind: FamilyChangeFlowAdd, Family: ffCo, Project: ledger, Kinds: []string{access.FlowKindTask}})
	require.Equal(t, ProposeAllowed, propose(request(), ledger), "with the flow, allowed")

	// Its tree reads a compartment: from then on it proposes nothing the
	// compartment is not cleared for.
	rcLink(t, db, "_example_dispatch", "conv-d", ffSafe)
	rctx = request()
	require.Equal(t, ProposeNotCleared, propose(rctx, ffVault))
	require.Equal(t, ProposeNotCleared, propose(rctx, ledger))
}

// Migration 067 is additive: every task already there is native.
func TestMigration067_EveryTaskIsNative(t *testing.T) {
	dbPath := t.TempDir() + "/seam.db"
	db, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=foreign_keys(1)")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	all := migrationList()
	cut := -1
	for i, m := range all {
		if m.Version == 67 {
			cut = i
		}
	}
	require.Positive(t, cut)
	require.NoError(t, migrate(db, all[:cut]))
	ctx := context.Background()
	_, err = db.ExecContext(ctx, `INSERT INTO tasks (id, project_slug, title, body, status, created_by, created_at, updated_at)
		VALUES ('01OLD', 'demo', 'old', '', 'open', '', ?, ?)`, core.FormatTime(taNow), core.FormatTime(taNow))
	require.NoError(t, err)
	require.NoError(t, migrate(db, all))
	got := taGet(t, db, "01OLD")
	require.Equal(t, core.TaskApproval{}, got.Approval)
	require.Equal(t, []string{"old"}, readyTitles(t, db, "demo"))
	_, err = db.ExecContext(ctx, `UPDATE tasks SET approval_state = 'maybe' WHERE id = '01OLD'`)
	require.Error(t, err, "the column holds the three states alone")
}

// Nothing but the console reaches an approval: outside the store and the
// console, no non-test Go file of the module calls ApproveTasks or marks a
// context as the console's owner path (AsOwnerConsole) -- so no MCP tool, no
// seam command, no hook and no gardener pass approves a task or keeps an
// approval with a line of its own. The owner's account runs ordinary agents
// (owner answer M2): being that account is not being the console.
func TestApproveTasks_OnlyTheConsoleReachesIt(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(root, "go.mod"))
	require.NoError(t, err, "the module root")
	allowed := []string{filepath.Join(root, "internal", "store") + string(filepath.Separator),
		filepath.Join(root, "internal", "console") + string(filepath.Separator)}
	var offenders []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// Dot-dirs hold other trees (worktrees, tool state), never this one's code.
			if path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		for _, a := range allowed {
			if strings.HasPrefix(path, a) {
				return nil
			}
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, call := range []string{"ApproveTasks(", "AsOwnerConsole("} {
			if strings.Contains(string(src), call) {
				rel, _ := filepath.Rel(root, path)
				offenders = append(offenders, rel+": "+call)
			}
		}
		return nil
	})
	require.NoError(t, err)
	require.Empty(t, offenders, "only the console approves tasks or acts as the owner's console path")
}
