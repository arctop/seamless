package main

// seam task show -- one task in full, as text: what an agent or a script with
// a shell otherwise pulls out of `seam task list --id ... --json` by hand.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/oklog/ulid/v2"
)

var taskShowCmd = spec("task show", groupTasks, "print one task: status, gate, dependencies and body (--tail for its last lines)",
	exactly(1, "id"), bindTaskShow, runTaskShow).withLong(`Calls tasks_list id=<id>, under the fence seam task list --id meets, and
prints the task's status, title, plan, gate, blockers and claim, then its body.
--tail prints only the body's last lines, and says how many there are in all.

The id is the whole one, 26 characters: a shortened id is refused, since tasks
made close together share their first characters. --json prints the daemon's
answer as-is, body and all, so it takes no --tail.`)

type taskShowOpts struct {
	tail    *int
	asJSON  *bool
	session *string
}

func bindTaskShow(fs *flag.FlagSet) *taskShowOpts {
	return &taskShowOpts{
		tail:    posIntFlag(fs, "tail", 0, "print only the last `N` lines of the body"),
		asJSON:  jsonFlag(fs, jsonUsage),
		session: actorSessionFlag(fs),
	}
}

func runTaskShow(ctx context.Context, e *env, o *taskShowOpts, pos []string) error {
	id := pos[0]
	if err := wholeTaskID(id); err != nil {
		return err
	}
	if *o.asJSON && *o.tail > 0 {
		return errors.New("--tail cuts the text, and --json prints the daemon's answer whole: pass one of them " +
			"(jq -r '.tasks[0].body' reads the body out of the answer)")
	}
	cli, _, err := e.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	args := map[string]any{"id": id, "session": *o.session}
	if *o.asJSON {
		return printToolJSON(ctx, e, cli, "tasks_list", args)
	}
	out, err := callTool(ctx, cli, "tasks_list", args)
	if err != nil {
		return err
	}
	tasks, _ := out["tasks"].([]any)
	if len(tasks) != 1 {
		return fmt.Errorf("unreadable tasks_list response from seamlessd: %d tasks for one id", len(tasks))
	}
	m, _ := tasks[0].(map[string]any)
	printTask(e.stdout, m, str(out["project"]), *o.tail)
	return nil
}

// wholeTaskID refuses a shortened task id before the daemon is asked: it knows
// tasks by their whole ids alone, and would answer that no such task exists.
func wholeTaskID(id string) error {
	if len(id) >= ulid.EncodedSize {
		return nil
	}
	return fmt.Errorf("%q is not a whole task id, which has %d characters: tasks made close together share the first ones, "+
		"so a short id may stand for several (seam task list --json and seam task add print whole ids)", id, ulid.EncodedSize)
}

// printTask prints a task answer's fields, one labeled line each, then its
// body: whole, or with tail its last lines. What the answer leaves out (a
// control view's row carries no title and no body) is left out here.
func printTask(w io.Writer, m map[string]any, project string, tail int) {
	if p := str(m["project"]); p != "" {
		project = p
	}
	fmt.Fprintf(w, "%s  [%s]  %s\n", str(m["id"]), str(m["status"]), orDash(project))
	printField(w, "title", str(m["title"]))
	printField(w, "kind", str(m["kind"]))
	printField(w, "plan", str(m["plan"]))
	printTaskGate(w, m["gate"])
	deps := taskDependencies(m)
	if n := int(num(m["depends_on_withheld"])); n > 0 {
		deps = append(deps, fmt.Sprintf("%d this connection may not read", n))
	}
	printField(w, "depends on", strings.Join(deps, ", "))
	if by := str(m["claimed_by"]); by != "" {
		claim := "by " + by
		if until := str(m["lease_expires_at"]); until != "" {
			claim += ", lease until " + until
		}
		printField(w, "claimed", claim)
	}
	if a, ok := m["approval"].(map[string]any); ok {
		printField(w, "approval", str(a["state"]))
	}
	printField(w, "provenance", writtenBy(str(m["account"])))
	printField(w, "provenance", updatedBy(str(m["updated_account"])))
	printField(w, "provenance", mayContain(m))
	body := strings.TrimRight(str(m["body"]), "\n")
	if lines := strings.Split(body, "\n"); tail > 0 && len(lines) > tail {
		printField(w, "body", fmt.Sprintf("the last %d of %d lines", tail, len(lines)))
		body = strings.Join(lines[len(lines)-tail:], "\n")
	}
	printBody(w, body)
}

// printTaskGate prints a task's gate: whether it is open, who it waits on and
// for what, the question, and once cleared when and with which note.
func printTaskGate(w io.Writer, v any) {
	g, ok := v.(map[string]any)
	if !ok {
		return
	}
	state := "not open" // all an executor's row says of a cleared gate, or of none
	if at := str(g["cleared_at"]); at != "" {
		state = "cleared " + at
	}
	if g["open"] == true {
		state = "open"
	}
	if who := str(g["who"]); who != "" {
		state += ", " + who + ": " + str(g["what"])
	}
	printField(w, "gate", state)
	printField(w, "decision", str(g["decision"]))
	printField(w, "ready when", str(g["ready_when"]))
	printField(w, "gate note", str(g["note"]))
}

// taskDependencies are the blockers a task answer names, each its id, and
// its status beside it where the answer says that (an executor's row).
func taskDependencies(m map[string]any) []string {
	deps, _ := m["depends_on"].([]any)
	out := make([]string, 0, len(deps))
	for _, d := range deps {
		if v, ok := d.(map[string]any); ok {
			out = append(out, str(v["id"])+" "+str(v["status"]))
			continue
		}
		out = append(out, str(d))
	}
	return out
}
