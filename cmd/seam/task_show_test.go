package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/store"
)

const tsAnswer = `{"project":"example-app","tasks":[{"id":"` + task + `","project":"example-app","status":"in_progress",` +
	`"title":"ship the release","plan":"example-launch","claimed_by":"01KSESSION","lease_expires_at":"2026-11-21T10:30:00.000000000Z",` +
	`"gate":{"who":"owner","what":"sign the release","decision":"this week?","ready_when":"the notes are read","open":true},` +
	`"depends_on":["` + blocker + `","` + stranger + `"],"depends_on_withheld":1,"created_by":"01KSESSION",` +
	`"body":"The plan.\n\n1. build\n2. sign\n3. publish\n"}]}`

// seam task show prints what a reader of one task asks for, the body last, and
// --tail its last lines with how many there are in all. --json is the daemon's
// answer byte for byte. Each reads tasks_list id=<id> as the session it names.
func TestTaskShow_PrintsTheTask(t *testing.T) {
	fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": fixedReply(tsAnswer)}, nil, "")
	head := task + "  [in_progress]  example-app\n" +
		"title:       ship the release\n" +
		"plan:        example-launch\n" +
		"gate:        open, owner: sign the release\n" +
		"decision:    this week?\n" +
		"ready when:  the notes are read\n" +
		"depends on:  " + blocker + ", " + stranger + ", 1 this connection may not read\n" +
		"claimed:     by 01KSESSION, lease until 2026-11-21T10:30:00.000000000Z\n"

	stdout, stderr, code := fx.run(t, "task", "show", task, "--session", "cc/example")
	require.Equal(t, 0, code, stderr)
	require.Equal(t, head+"\nThe plan.\n\n1. build\n2. sign\n3. publish\n", stdout)
	call := fx.lastCall(t)
	require.Equal(t, "tasks_list", call.name)
	require.Equal(t, map[string]any{"id": task, "session": "cc/example"}, call.args)

	stdout, stderr, code = fx.run(t, "task", "show", "--tail", "2", task)
	require.Equal(t, 0, code, stderr)
	require.Equal(t, head+"body:        the last 2 of 5 lines\n\n2. sign\n3. publish\n", stdout)
	stdout, _, code = fx.run(t, "task", "show", "--tail", "5", task)
	require.Equal(t, 0, code)
	require.Equal(t, head+"\nThe plan.\n\n1. build\n2. sign\n3. publish\n", stdout, "a body no longer than the tail is whole")

	stdout, stderr, code = fx.run(t, "task", "show", task, "--json")
	require.Equal(t, 0, code, stderr)
	require.Equal(t, tsAnswer+"\n", stdout)
}

// What an answer leaves out is left out: a plain open task is its title and
// body, a cleared gate says when and with which note, and a row of metadata
// alone (tmRow) prints what it has.
func TestTaskShow_PrintsWhatTheAnswerHas(t *testing.T) {
	for name, tc := range map[string]struct{ row, want string }{
		"a plain task": {`{"id":"` + task + `","project":"","status":"open","title":"tidy up"}`,
			task + "  [open]  -\ntitle:       tidy up\n"},
		"a gate task, cleared": {`{"id":"` + task + `","project":"example-app","status":"done","title":"sign-off","kind":"gate",` +
			`"gate":{"who":"owner","what":"sign","open":false,"cleared_at":"2026-11-21T09:00:00.000000000Z","note":"signed"}}`,
			task + "  [done]  example-app\ntitle:       sign-off\nkind:        gate\n" +
				"gate:        cleared 2026-11-21T09:00:00.000000000Z, owner: sign\ngate note:   signed\n"},
		"metadata alone": {tmRow, "01KTASKTASKTASKTASKTASKTAS  [open]  example-app\nkind:        step\nplan:        example-launch\n" +
			"gate:        not open\ndepends on:  01KDEPDEPDEPDEPDEPDEPDEPDE done\napproval:    approved\n"},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": fixedReply(`{"tasks":[` + tc.row + `]}`)}, nil, "")
			stdout, stderr, code := fx.run(t, "task", "show", task)
			require.Equal(t, 0, code, stderr)
			require.Equal(t, tc.want, stdout)
		})
	}
}

// A shortened id is refused with the reason, and --json with --tail as a pair
// that contradicts itself, before anything is dialed.
func TestTaskShow_CommandLine(t *testing.T) {
	fx := newDaemonFixture(t, map[string]toolFunc{"tasks_list": fixedReply(tsAnswer)}, nil, "")
	for _, tc := range []struct {
		argv []string
		code int
		want string
	}{
		{[]string{"01KDDDDD"}, 1, `"01KDDDDD" is not a whole task id, which has 26 characters: tasks made close together share the first ones`},
		{[]string{task, "--json", "--tail", "3"}, 1, "pass one of them"},
		{[]string{task, "--tail", "0"}, 2, "must be a positive integer"},
		{nil, 2, "missing argument: seam task show requires <id>"},
		{[]string{task, blocker}, 2, "takes at most 1 positional argument"},
	} {
		stdout, stderr, code := fx.run(t, append([]string{"task", "show"}, tc.argv...)...)
		require.Equal(t, tc.code, code, "%v", tc.argv)
		require.Empty(t, stdout)
		require.Contains(t, stderr, tc.want)
	}
	require.Zero(t, fx.callCount(), "nothing was asked")
}

// seam task add prints the new task's whole id, --json the daemon's answer,
// and --body-file sends a file's or stdin's text as it is, quotes, dollars,
// lines and all; seam task append takes it the same way.
func TestTaskBodyFile_AddAndAppend(t *testing.T) {
	added := `{"id":"` + task + `","project":"example-app","status":"open","title":"ship it","created_by":""}`
	fx := newDaemonFixture(t, map[string]toolFunc{
		"tasks_add":    fixedReply(added),
		"tasks_update": fixedReply(`{"id":"` + task + `","status":"open"}`),
	}, nil, "")
	text := "Don't expand $HOME or `date`.\n\n- a \"quoted\" line\n"
	path := filepath.Join(t.TempDir(), "plan.md")
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	run := func(stdin string, argv ...string) (string, string, int) {
		e, out, errb := fx.env()
		e.stdin = strings.NewReader(stdin)
		code := dispatch(context.Background(), e, argv)
		return out.String(), errb.String(), code
	}

	stdout, stderr, code := run("", "task", "add", "--title", "ship it", "--body-file", path)
	require.Equal(t, 0, code, stderr)
	require.Equal(t, "added task "+task+" \"ship it\"\n", stdout, "the whole id: the first characters name no task")
	require.Equal(t, text, fx.lastCall(t).args["body"])

	stdout, stderr, code = run(text, "task", "add", "--title", "ship it", "--body-file", "-", "--json")
	require.Equal(t, 0, code, stderr)
	require.Equal(t, added+"\n", stdout)
	require.Equal(t, text, fx.lastCall(t).args["body"])

	for _, tc := range []struct {
		stdin, file string
	}{{"", path}, {text, "-"}} {
		stdout, stderr, code = run(tc.stdin, "task", "append", task, "--body-file", tc.file, "--session", "cc/example")
		require.Equal(t, 0, code, stderr)
		require.Equal(t, "task 01KDDDDD: line added to the body\n", stdout)
		call := fx.lastCall(t)
		require.Equal(t, "tasks_update", call.name)
		require.Equal(t, map[string]any{"id": task, "session": "cc/example", "body_append": strings.TrimRight(text, "\n")}, call.args)
	}
	require.Equal(t, "seam task append [--body-file PATH] [--session NAME] <id> [<text>...]", synopsis(taskAppendCmd))
}

// A body that cannot be what the caller meant is refused before anything is
// sent: no task is written without its body, or with half of one.
func TestTaskBodyFile_Refusals(t *testing.T) {
	fx := newDaemonFixture(t, map[string]toolFunc{"tasks_add": fixedReply(`{}`), "tasks_update": fixedReply(`{}`)}, nil, "")
	dir := t.TempDir()
	file := func(name, content string) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
		return p
	}
	good, blank := file("good.md", "text"), file("blank.md", " \n\n")
	binary, large := file("binary", "\xff\xfe\x00"), file("large.md", strings.Repeat("a", taskBodyMax+1))
	add := []string{"task", "add", "--title", "t"}
	for _, tc := range []struct {
		argv []string
		code int
		want string
	}{
		{append(add, "--body", "b", "--body-file", good), 1, "pass --body or --body-file, not both"},
		{append(add, "--body-file", blank), 1, "it holds no text"},
		{append(add, "--body-file", "-"), 1, "--body-file -: it holds no text"},
		{append(add, "--body-file", binary), 1, "not UTF-8 text"},
		{append(add, "--body-file", large), 1, "over " + strconv.Itoa(taskBodyMax) + " bytes"},
		{append(add, "--body-file", filepath.Join(dir, "missing.md")), 1, "missing.md"},
		{append(add, "--body-file", ""), 2, "must be a file's path, or - for stdin"},
		{[]string{"task", "append", task, "a", "word", "--body-file", good}, 1, "pass the text as words or with --body-file, not both"},
		{[]string{"task", "append", task, "--body-file", blank}, 1, "it holds no text"},
		{[]string{"task", "append", task}, 1, "no text given: pass it as words, or with --body-file"},
		{[]string{"task", "append"}, 2, "missing argument: seam task append requires <id> [<text>...]"},
	} {
		stdout, stderr, code := fx.run(t, tc.argv...)
		require.Equal(t, tc.code, code, "%v: %s", tc.argv, stderr)
		require.Empty(t, stdout)
		require.Contains(t, stderr, tc.want)
	}
	require.Zero(t, fx.callCount(), "nothing was sent")
}

// Against the daemon itself: the id task add prints is the one task show
// takes, the body comes back as it was in the file, and a task behind a fence
// is refused as seam task list --id refuses it.
func TestTaskShow_AgainstTheDaemon(t *testing.T) {
	db, cfg := twdDaemon(t)
	seam := func(stdin string, argv ...string) (string, string, int) {
		e, out, errb := stubEnv()
		e.stdin = strings.NewReader(stdin)
		e.dial = func(ctx context.Context) (*mcpclient.Client, config.Config, error) { return dialWith(ctx, cfg) }
		code := dispatch(context.Background(), e, argv)
		return out.String(), errb.String(), code
	}
	body := "First line.\n\n    indented, with \"quotes\"\nlast line\n"
	stdout, stderr, code := seam(body, "task", "add", "--title", "from a file", "--project", twdOpen, "--body-file", "-")
	require.Equal(t, 0, code, stderr)
	id := strings.Fields(stdout)[2]
	got, err := store.TaskByID(t.Context(), db, id)
	require.NoError(t, err, "task add printed %q", stdout)
	require.Equal(t, body, got.Body)

	stdout, stderr, code = seam("", "task", "show", id)
	require.Equal(t, 0, code, stderr)
	require.Equal(t, id+"  [open]  "+twdOpen+"\ntitle:       from a file\n\n"+body, stdout)

	_, listed, code := seam("", "task", "list", "--id", twdFenced)
	require.Equal(t, 1, code)
	stdout, stderr, code = seam("", "task", "show", twdFenced)
	require.Equal(t, 1, code)
	require.Empty(t, stdout)
	require.Equal(t, listed, stderr)
	stdout, _, code = seam("", "task", "show", twdOuter)
	require.Equal(t, 0, code)
	require.Contains(t, stdout, "depends on:  1 this connection may not read\n")
	require.NotContains(t, stdout, twdFenced)
}
