package console

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// A status move is a decision that can be taken back (the decision contract,
// follow.go): its notice names the task, and the answer the in-place client
// follows names its undo, the same route with the status the task had. Mark
// done and Drop are undone by Reopen; Reopen by the status the task was
// closed with. A move that changed nothing offers none, and neither does an
// answer to a request that does not follow.
func TestDcTasks_AStatusMoveNamesTheTaskAndItsUndo(t *testing.T) {
	for _, tc := range []struct {
		name     string
		from, to core.TaskStatus
		did      string
		back     core.TaskStatus
	}{
		{"mark done", core.TaskOpen, core.TaskDone, "Marked done", core.TaskOpen},
		{"drop", core.TaskOpen, core.TaskDropped, "Dropped", core.TaskOpen},
		{"reopen a done task", core.TaskDone, core.TaskOpen, "Reopened", core.TaskDone},
		{"reopen a dropped task", core.TaskDropped, core.TaskOpen, "Reopened", core.TaskDropped},
		{"mark done a task in progress with no claim", core.TaskInProgress, core.TaskDone, "Marked done", core.TaskOpen},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mux := newConsole(t)
			id := tkTask(t, db, "Rotate the keys", func(k *core.Task) {
				k.Status = tc.from
				if tc.from.Closed() {
					k.ClosedAt = &k.UpdatedAt
				}
			})
			next := "/console/tasks#tl-" + id

			rr := dcFollow(mux, "/console/tasks/"+id+"/status", url.Values{"to": {string(tc.to)}, "next": {next}}.Encode())
			_, notice := dcNotice(t, rr)
			require.Equal(t, tc.did+": Rotate the keys.", notice)
			require.Equal(t, tc.to, tkTaskByID(t, db, id).Status)

			undo, err := url.Parse(rr.Header().Get(undoHeader))
			require.NoError(t, err)
			require.Equal(t, "/console/tasks/"+id+"/status", undo.Path)
			require.Equal(t, url.Values{"to": {string(tc.back)}, "next": {next}}, undo.Query())
			_, pattern := mux.Handler(httptest.NewRequest(http.MethodPost, undo.Path, nil))
			require.Equal(t, "POST /console/tasks/{id}/status", pattern, "the undo is a registered POST")

			back := dcFollow(mux, undo.Path, undo.RawQuery)
			path, _ := dcNotice(t, back)
			require.Equal(t, "/console/tasks", path, "the undo returns to the surface the decision was made on")
			require.Equal(t, tc.back, tkTaskByID(t, db, id).Status, "the task is back where it was")

			// The same move again changes nothing, and offers nothing.
			again := dcFollow(mux, "/console/tasks/"+id+"/status", url.Values{"to": {string(tc.back)}}.Encode())
			require.Equal(t, http.StatusNoContent, again.Code)
			require.Empty(t, again.Header().Get(undoHeader))
		})
	}

	db, mux := newConsole(t)
	id := tkTask(t, db, "Rotate the keys", nil)
	plain := tkPost(t, mux, "/console/tasks/"+id+"/status", url.Values{"to": {"done"}}, false)
	require.Equal(t, http.StatusSeeOther, plain.Code)
	require.Empty(t, plain.Header().Get(undoHeader), "without script there is no toast to carry it")
}
