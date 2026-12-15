package console

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// A task a warrant executor filed (tasks_file) says so on its reader and its
// peek: "filed via <label> for <session id>" while its words are the
// warrant's, and "filed via <label>, edited since filing", with a title that
// no longer claims the warrant's words, once its title or body changed.
func TestTaskFiledChip_VouchesOnlyForTheWarrantsWords(t *testing.T) {
	db, mux := newConsole(t)
	ctx := context.Background()
	_, err := store.EnsureProject(ctx, db, "example-tracker", "example-tracker")
	require.NoError(t, err)
	now := time.Now().UTC()
	id, err := core.NewID()
	require.NoError(t, err)
	require.NoError(t, store.CreateTask(ctx, db, core.Task{ID: id, ProjectSlug: "example-tracker",
		Title: "Example follow-up", Status: core.TaskOpen, CreatedBy: "executor:guard", CreatedAt: now, UpdatedAt: now}))
	// The filing's record as store.FileTask writes it; this test needs no
	// warrant behind it.
	const session = "01KX00000000000000000000S1"
	_, err = db.ExecContext(ctx, `UPDATE tasks SET filed_warrant = ?, filed_for = ?, filed_via = ? WHERE id = ?`,
		"01KX00000000000000000000W1", session, "Example guard", id)
	require.NoError(t, err)

	paths := []string{"/console/tasks/" + id + "?reader=1", "/console/tasks/" + id + "?peek=1"}
	for _, path := range paths {
		body := getPeek(t, mux, path).Body.String()
		require.Contains(t, body, ">filed via Example guard for "+session+"</span>", path)
		require.Contains(t, body, "from the warrant's own words (tasks_file)", path)
		require.NotContains(t, body, "data-filed-edited", path)
	}

	words := "Other words."
	_, err = store.UpdateTask(ctx, db, id, store.TaskPatch{Body: &words}, "", now)
	require.NoError(t, err)
	for _, path := range paths {
		body := getPeek(t, mux, path).Body.String()
		require.Contains(t, body, "data-filed data-filed-edited", path)
		require.Contains(t, body, ">filed via Example guard, edited since filing</span>", path)
		require.Contains(t, body, "its words are no longer only the warrant's", path)
		require.NotContains(t, body, session, path)
		require.NotContains(t, body, "from the warrant's own words", path)
	}
}
