package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// tfRequester is the requesting session's id, as a filed task names it.
const tfRequester = "01KX00000000000000000000AB"

// tfTask is the task a filing executor's warrant w asks for, into project.
func tfTask(t *testing.T, w Warrant, project string) core.Task {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	return core.Task{ID: id, ProjectSlug: project, Title: "Review the example tracker's backlog", Body: "one line",
		Status: core.TaskOpen, Kind: core.TaskKindStep, CreatedBy: "executor:example-code-host",
		CreatedAt: wtNow, UpdatedAt: wtNow,
		Filed: core.TaskFiling{Warrant: w.ID, For: tfRequester, Via: "example-co guard"}}
}

// tfClaimed is a requested warrant its executor claimed.
func tfClaimed(t *testing.T, db *sql.DB) Warrant {
	t.Helper()
	w := wtWarrant(t, db, WarrantTierAutomatic, true)
	_, err := ClaimWarrant(context.Background(), db, w.ID, w.Hash, "example-code-host", wtNow)
	require.NoError(t, err)
	return w
}

// FileTask writes the filed task with its warrant, requester and label and
// its stamps, read back via the warrant; a warrant files one task, once, and
// the unique index holds that even against a write that skips FileTask.
// CreateTask never writes a filing.
func TestFileTask_OncePerWarrantAndStamped(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	_, err := EnsureProject(ctx, db, "example-tracker", "example-tracker")
	require.NoError(t, err)
	w := tfClaimed(t, db)

	want := tfTask(t, w, "example-tracker")
	got, err := FileTask(ctx, db, FileTaskRequest{Task: want, Executor: "example-code-host", Now: wtNow,
		Stamps: []core.Stamp{{Project: "example-co-vault", Via: core.StampViaWarrant, Ref: w.ID},
			{Project: "example-tracker", Via: core.StampViaWarrant, Ref: w.ID}}})
	require.NoError(t, err)
	require.Equal(t, want.Filed, got.Filed)
	require.Equal(t, "executor:example-code-host", got.CreatedBy)
	require.Equal(t, core.TaskOpen, got.Status)
	require.Equal(t, "filed via example-co guard for "+tfRequester, got.Filed.Line())

	stamps, err := ProvenanceForItem(ctx, db, core.ItemKindTask, got.ID)
	require.NoError(t, err)
	require.Len(t, stamps, 1, "the task's own project needs no stamp")
	require.Equal(t, core.Stamp{Project: "example-co-vault", Via: core.StampViaWarrant, Ref: w.ID}, stamps[0].Stamp())

	filed, ok, err := TaskFiledFor(ctx, db, w.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, got.ID, filed)

	_, err = FileTask(ctx, db, FileTaskRequest{Task: tfTask(t, w, "example-tracker"), Executor: "example-code-host", Now: wtNow})
	require.ErrorIs(t, err, ErrTaskFiling)
	require.Equal(t, FilingAlreadyFiled, FilingCode(err))

	// Past the expiry, the filing still answers already_filed, naming the
	// task: a retry after a lost answer learns what it filed.
	_, err = FileTask(ctx, db, FileTaskRequest{Task: tfTask(t, w, "example-tracker"), Executor: "example-code-host",
		Now: w.ExpiresAt.Add(time.Hour)})
	require.Equal(t, FilingAlreadyFiled, FilingCode(err), "%v", err)
	require.Contains(t, err.Error(), got.ID)

	other := core.Task{ID: "01KX0000000000000000000098", ProjectSlug: "example-tracker", Title: "a plain task",
		Status: core.TaskOpen, CreatedBy: "cc/x", CreatedAt: wtNow, UpdatedAt: wtNow}
	require.NoError(t, CreateTask(ctx, db, other))
	_, err = db.ExecContext(ctx, `UPDATE tasks SET filed_warrant = ? WHERE id = ?`, w.ID, other.ID)
	require.Error(t, err, "the unique index holds one filing per warrant")

	err = CreateTask(ctx, db, core.Task{ID: "01KX0000000000000000000097", ProjectSlug: "example-tracker",
		Title: "a forged filing", Status: core.TaskOpen, CreatedBy: "cc/x", CreatedAt: wtNow, UpdatedAt: wtNow, Filed: core.TaskFiling{Warrant: "01KX0000000000000000000099", For: "cc/x", Via: "x"}})
	require.ErrorIs(t, err, ErrTaskFiling, "only FileTask writes a filing")
}

// Every rule FileTask judges inside its transaction refuses with its code
// and writes nothing: the warrant claimed by this executor and not
// receipted, a registered destination, open and in no fenced family at this
// request, and the caller's check.
func TestFileTask_RefusalsInTheTransaction(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	for _, slug := range []string{"example-tracker", "example-legal"} {
		_, err := EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	require.NoError(t, SetProjectIsolation(ctx, db, "example-legal", core.IsolationConfidential))

	unclaimed := wtWarrant(t, db, WarrantTierAutomatic, true)
	receipted := tfClaimed(t, db)
	_, err := RecordWarrantReceipt(ctx, db, WarrantReceipt{Warrant: receipted.ID, Executor: "example-code-host",
		Outcome: WarrantOutcomeExecuted, Refs: `{}`, At: wtNow})
	require.NoError(t, err)
	claimed := tfClaimed(t, db)

	errCheck := errors.New("the standing warrant was revoked")
	for _, tt := range []struct {
		name     string
		w        Warrant
		project  string
		executor string
		check    func(context.Context, *sql.Tx) error
		code     string
		err      error
	}{
		{"not claimed", unclaimed, "example-tracker", "example-code-host", nil, FilingNotClaimed, nil},
		{"another executor", claimed, "example-tracker", "example-other", nil, FilingNotClaimed, nil},
		{"receipted", receipted, "example-tracker", "example-code-host", nil, FilingReceipted, nil},
		{"expired", claimed, "example-tracker", "example-code-host", nil, FilingExpired, nil},
		{"no such project", claimed, "example-nowhere", "example-code-host", nil, FilingDestination, nil},
		{"a confidential project", claimed, "example-legal", "example-code-host", nil, FilingDestination, nil},
		{"the global scope", claimed, "", "example-code-host", nil, FilingDestination, nil},
		{"the check refuses", claimed, "example-tracker", "example-code-host",
			func(context.Context, *sql.Tx) error { return errCheck }, "", errCheck},
	} {
		t.Run(tt.name, func(t *testing.T) {
			now := wtNow
			if tt.code == FilingExpired {
				now = tt.w.ExpiresAt // the expiry itself files nothing
			}
			_, err := FileTask(ctx, db, FileTaskRequest{Task: tfTask(t, tt.w, tt.project), Executor: tt.executor,
				Check: tt.check, Now: now})
			if tt.err != nil {
				require.ErrorIs(t, err, tt.err)
			} else {
				require.ErrorIs(t, err, ErrTaskFiling)
				require.Equal(t, tt.code, FilingCode(err))
			}
			_, ok, err := TaskFiledFor(ctx, db, tt.w.ID)
			require.NoError(t, err)
			require.False(t, ok, "a refused filing writes nothing")
		})
	}

	// A filing is a plain step, native or proposed, never approved at its
	// filing; and it names its warrant, requester and label.
	bad := tfTask(t, claimed, "example-tracker")
	bad.Approval.State = core.TaskApprovalApproved
	_, err = FileTask(ctx, db, FileTaskRequest{Task: bad, Executor: "example-code-host", Now: wtNow})
	require.Error(t, err)
	bad = tfTask(t, claimed, "example-tracker")
	bad.Filed.Via = ""
	_, err = FileTask(ctx, db, FileTaskRequest{Task: bad, Executor: "example-code-host", Now: wtNow})
	require.Error(t, err)

	proposed := tfTask(t, claimed, "example-tracker")
	proposed.Approval.State = core.TaskApprovalProposed
	got, err := FileTask(ctx, db, FileTaskRequest{Task: proposed, Executor: "example-code-host", Now: wtNow})
	require.NoError(t, err)
	require.Equal(t, core.TaskApprovalProposed, got.Approval.State)
}

// A filed task's mark vouches only for the warrant's words: an open filed
// proposal refuses a change of its title or body, from any writer, unless the
// patch closes it; any other change of its words clears the requester
// (Edited), and a change that moves none keeps the mark. Only the words
// count: the filing's warrant stays, so the warrant still filed its task.
func TestUpdateTask_FiledWordsAndTheMark(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	_, err := EnsureProject(ctx, db, "example-tracker", "example-tracker")
	require.NoError(t, err)
	file := func(approval core.TaskApprovalState) core.Task {
		t.Helper()
		task := tfTask(t, tfClaimed(t, db), "example-tracker")
		task.Approval.State = approval
		got, err := FileTask(ctx, db, FileTaskRequest{Task: task, Executor: "example-code-host", Now: wtNow})
		require.NoError(t, err)
		return got
	}
	at := wtNow.Add(time.Minute)
	title, body, line := "Rewritten", "Other words.", "A line."

	proposal := file(core.TaskApprovalProposed)
	for name, patch := range map[string]TaskPatch{
		"title": {Title: &title}, "body": {Body: &body}, "append": {AppendBody: &line},
	} {
		_, err := UpdateTaskDetailed(ctx, db, proposal.ID, patch, "", at)
		require.ErrorIs(t, err, ErrTaskFiledProposal, name)
		_, err = UpdateTaskDetailed(AsOwnerConsole(ctx), db, proposal.ID, patch, "", at)
		require.ErrorIs(t, err, ErrTaskFiledProposal, name+" by the owner's console")
	}
	got, err := TaskByID(ctx, db, proposal.ID)
	require.NoError(t, err)
	require.Equal(t, proposal.Title, got.Title)
	require.Equal(t, proposal.Body, got.Body)
	require.Equal(t, proposal.Filed, got.Filed)
	same := proposal.Title
	_, err = UpdateTaskDetailed(ctx, db, proposal.ID, TaskPatch{Title: &same}, "", at)
	require.NoError(t, err, "the same words are no change")
	dropped := core.TaskDropped
	res, err := UpdateTaskDetailed(ctx, db, proposal.ID, TaskPatch{Status: &dropped, AppendBody: &line}, "", at)
	require.NoError(t, err, "a patch that closes a proposal may append its closing line")
	require.True(t, res.Task.Filed.Edited())
	require.Equal(t, core.TaskFiling{Warrant: proposal.Filed.Warrant, Via: "example-co guard"}, res.Task.Filed)
	require.Equal(t, "filed via example-co guard, edited since filing", res.Task.Filed.Line())

	native := file(core.TaskApprovalNative)
	done := core.TaskDone
	res, err = UpdateTaskDetailed(ctx, db, native.ID, TaskPatch{Status: &done}, "", at)
	require.NoError(t, err)
	require.False(t, res.Task.Filed.Edited(), "a status change moves no words")
	res, err = UpdateTaskDetailed(ctx, db, native.ID, TaskPatch{Body: &body}, "", at)
	require.NoError(t, err)
	require.True(t, res.Task.Filed.Edited())
	got, err = TaskByID(ctx, db, native.ID)
	require.NoError(t, err)
	require.Equal(t, res.Task.Filed, got.Filed, "the cleared mark is stored")
	filed, ok, err := TaskFiledFor(ctx, db, native.Filed.Warrant)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, native.ID, filed, "the warrant still filed its one task")

	plain := core.Task{ID: "01KX0000000000000000000096", ProjectSlug: "example-tracker", Title: "a plain task",
		Status: core.TaskOpen, CreatedBy: "cc/x", CreatedAt: wtNow, UpdatedAt: wtNow}
	require.NoError(t, CreateTask(ctx, db, plain))
	res, err = UpdateTaskDetailed(ctx, db, plain.ID, TaskPatch{Title: &title}, "", at)
	require.NoError(t, err)
	require.False(t, res.Task.Filed.Set(), "a task no executor filed carries no mark")
}
