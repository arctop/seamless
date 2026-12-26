package store

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// A gate's mark is its question's: who, what and the decision, each on its
// own line, and nothing else of the gate.
func TestGateMark_IsTheQuestion(t *testing.T) {
	g := core.TaskGate{Who: "owner", What: "decide", Decision: "A or B?"}
	mark := GateMark(g)
	require.Len(t, mark, 12)
	require.Empty(t, GateMark(core.TaskGate{}), "no gate, no mark")
	now := time.Now()
	same := g
	same.ReadyWhen, same.ClearedAt, same.ClearedBy, same.Note = "tonight", &now, "owner", "A"
	require.Equal(t, mark, GateMark(same))
	for _, other := range []core.TaskGate{
		{Who: "hardware", What: "decide", Decision: "A or B?"},
		{Who: "owner", What: "decide now", Decision: "A or B?"},
		{Who: "owner", What: "decide", Decision: "A or C?"},
		{Who: "owner", What: "decide"},
		{Who: "owner", What: "decide A or B?"},
	} {
		require.NotEqual(t, mark, GateMark(other), "%+v", other)
	}
}

// The comparison and the clearing are one step: while an agent changes the
// question and the owner answers the one they read, either the answer landed
// first, on the question it was given to, or it is refused and the new
// question waits. It is never stored under the new one.
func TestUpdateTask_AMarkedClearNeverLandsOnAnotherQuestion(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now().UTC()
	for range 40 {
		id, err := core.NewID()
		require.NoError(t, err)
		require.NoError(t, CreateTask(ctx, db, core.Task{ID: id, ProjectSlug: "example-ops", Title: "Move the data", Status: core.TaskOpen,
			CreatedBy: "test", CreatedAt: now, UpdatedAt: now, Gate: core.TaskGate{Who: "owner", What: "decide", Decision: "first?"}}))
		read, err := TaskByID(ctx, db, id)
		require.NoError(t, err)
		mark := GateMark(read.Gate)

		var clearErr, changeErr error
		var both sync.WaitGroup
		both.Go(func() {
			_, clearErr = UpdateTaskDetailed(ctx, db, id,
				TaskPatch{ClearGate: &TaskGateClear{By: "owner", Note: "yes", Mark: mark}}, "", time.Now().UTC())
		})
		both.Go(func() {
			second := "second?"
			_, changeErr = UpdateTaskDetailed(ctx, db, id, TaskPatch{Gate: &TaskGatePatch{Decision: &second}}, "", time.Now().UTC())
		})
		both.Wait()
		require.NoError(t, changeErr)
		got, err := TaskByID(ctx, db, id)
		require.NoError(t, err)
		require.Equal(t, "second?", got.Gate.Decision)
		require.True(t, got.Gate.Open(), "the new question waits, whoever was first")
		require.Empty(t, got.Gate.Note, "the first question's answer is not under it")
		if clearErr != nil {
			require.ErrorIs(t, clearErr, ErrTaskGateChanged)
			require.False(t, errors.Is(clearErr, ErrTaskGate))
		}
	}
}
