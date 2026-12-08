package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// tmRow is a warrant executor's control row as the daemon answers tasks_list
// (FF5b): fixed keys, no content.
const tmRow = `{"id":"01KTASKTASKTASKTASKTASKTAS","project":"example-app","plan":"example-launch","status":"open",` +
	`"kind":"step","gate":{"open":false},"depends_on":[{"id":"01KDEPDEPDEPDEPDEPDEPDEPDE","status":"done"}],` +
	`"approval":{"state":"approved","hash":"5d41402abc4b2a76"},"updated_at":"2026-12-08T10:00:00.000000000Z",` +
	`"withheld":{"fields":["title","body"],"reason":"r"}}`

// seam task meta <id> calls tasks_list id=<id>; --json prints the daemon's
// answer byte for byte, the text form one line a task.
func TestTaskMeta_ByID(t *testing.T) {
	answer := `{"project":"example-app","tasks":[` + tmRow + `]}`
	fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": fixedReply(answer)}, nil, "")

	stdout, stderr, code := fx.run(t, "task", "meta", "01KTASKTASKTASKTASKTASKTAS", "--json")
	require.Equal(t, 0, code, stderr)
	require.Equal(t, answer+"\n", stdout)
	call := fx.lastCall(t)
	require.Equal(t, "tasks_list", call.name)
	require.Equal(t, map[string]any{"id": "01KTASKTASKTASKTASKTASKTAS"}, call.args)

	stdout, stderr, code = fx.run(t, "task", "meta", "01KTASKTASKTASKTASKTASKTAS")
	require.Equal(t, 0, code, stderr)
	require.Equal(t, "01KTASKTASKTASKTASKTASKTAS  example-app  [open] step  gate closed  plan example-launch  "+
		"approval approved at 5d41402abc4b2a76  depends on 01KDEPDEPDEPDEPDEPDEPDEPDE done\n", stdout)
}

// --project lists a project's rows, narrowed by --plan and --status.
func TestTaskMeta_ByProject(t *testing.T) {
	fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": fixedReply(`{"project":"example-app","tasks":[]}`)}, nil, "")
	stdout, stderr, code := fx.run(t, "task", "meta", "--project", "example-app", "--plan", "example-launch",
		"--status", "open", "--json")
	require.Equal(t, 0, code, stderr)
	require.Equal(t, `{"project":"example-app","tasks":[]}`+"\n", stdout)
	require.Equal(t, map[string]any{"project": "example-app", "plan": "example-launch", "status": "open"}, fx.lastCall(t).args)

	stdout, _, code = fx.run(t, "task", "meta", "--project", "example-app")
	require.Equal(t, 0, code)
	require.Equal(t, "(no tasks)\n", stdout)
}

// One task or one project, never both or neither, and --plan and --status
// only narrow --project; each is refused before anything is dialed.
func TestTaskMeta_CommandLine(t *testing.T) {
	for _, tc := range []struct {
		argv []string
		code int
		want string
	}{
		{nil, 1, "name one task by id, or a project with --project"},
		{[]string{"01KTASK", "--project", "example-app"}, 1, "not both"},
		{[]string{"01KTASK", "--plan", "example-launch"}, 1, "a task named by id needs neither"},
		{[]string{"01KTASK", "01KOTHER"}, 2, "name one task by id, or a project with --project"},
		{[]string{"--project", "example-app", "--status", "later"}, 2, "status"},
	} {
		e, _, errb := stubEnv()
		require.Equal(t, tc.code, dispatch(context.Background(), e, append([]string{"task", "meta"}, tc.argv...)), tc.argv)
		require.Contains(t, errb.String(), tc.want, tc.argv)
	}
}

// seam task wait reads a warrant executor's row too: metadata only (no
// claim), its plan the slug, its dependencies {id, status}, and its gate only
// open or not -- a closed one reads as none, never as cleared.
func TestTaskWait_ParsesAnExecutorRow(t *testing.T) {
	row, err := twParseRow(map[string]any{"project": "example-app", "tasks": []any{map[string]any{
		"id": "01KTASKTASKTASKTASKTASKTAS", "project": "example-app", "plan": "example-launch", "status": "open",
		"kind": "step", "gate": map[string]any{"open": false},
		"depends_on": []any{map[string]any{"id": "01KDEPDEPDEPDEPDEPDEPDEPDE", "status": "open"}},
		"approval":   map[string]any{"state": "native", "hash": ""}, "updated_at": "2026-12-08T10:00:00.000000000Z",
		"withheld": map[string]any{"fields": []any{"title"}, "reason": "r"},
	}}})
	require.NoError(t, err)
	require.True(t, row.meta)
	require.True(t, row.blockers, "an {id, status} dependency is a blocker to judge")
	require.Equal(t, "example-launch", row.plan)
	require.Equal(t, "example-app", row.project)
	require.Equal(t, twGateNone, row.gate)

	open, err := twParseRow(map[string]any{"tasks": []any{map[string]any{
		"id": "01KTASKTASKTASKTASKTASKTAS", "status": "open", "gate": map[string]any{"open": true},
		"depends_on": []any{}, "withheld": map[string]any{},
	}}})
	require.NoError(t, err)
	require.Equal(t, twGateOpen, open.gate)
	require.False(t, open.blockers)
}
