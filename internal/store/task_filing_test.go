package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// tfTask is the task a filing executor's warrant w asks for, into project.
func tfTask(t *testing.T, w Warrant, project string) core.Task {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	return core.Task{ID: id, ProjectSlug: project, Title: "Review the example tracker's backlog", Body: "one line",
		Status: core.TaskOpen, Kind: core.TaskKindStep, CreatedBy: "executor:example-code-host",
		CreatedAt: wtNow, UpdatedAt: wtNow,
		Filed: core.TaskFiling{Warrant: w.ID, For: "cc/ab12cd34", Via: "example-co guard"}}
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
	require.Equal(t, "filed via example-co guard for cc/ab12cd34", got.Filed.Line())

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
		{"no such project", claimed, "example-nowhere", "example-code-host", nil, FilingDestination, nil},
		{"a confidential project", claimed, "example-legal", "example-code-host", nil, FilingDestination, nil},
		{"the global scope", claimed, "", "example-code-host", nil, FilingDestination, nil},
		{"the check refuses", claimed, "example-tracker", "example-code-host",
			func(context.Context, *sql.Tx) error { return errCheck }, "", errCheck},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := FileTask(ctx, db, FileTaskRequest{Task: tfTask(t, tt.w, tt.project), Executor: tt.executor,
				Check: tt.check, Now: wtNow})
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
