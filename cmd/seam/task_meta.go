package main

// seam task meta -- a task's metadata row, for a warrant executor's control
// list (plan family-fences-board-warrants, FF5b): a broker outside Seamless,
// running as its executor's own account, reads whether a task is ready to
// start -- its status, kind, open gate, dependencies' statuses and approval --
// without ever reading what an agent wrote. It wraps tasks_list: id= for one
// task, project= [plan=] [status=] for a project's. The daemon decides what
// the account may read, never a flag; any other principal gets its own
// answer to the same call.

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/arctop/seamless/internal/core"
)

var taskMetaCmd = spec("task meta", groupTasks, "a task's metadata row: status, kind, open gate, dependencies, approval",
	between(0, 1, "id").withHint("name one task by id, or a project with --project"),
	bindTaskMeta, runTaskMeta).withLong(`Calls tasks_list id=<id>, or with --project tasks_list project=<slug>
[plan=<slug>] [status=<status>]. Run as a warrant executor whose control list
names the project, the answer is the executor's fixed row a task: id,
project, plan, status, kind, gate {open}, depends_on [{id, status}],
approval {state, hash}, updated_at and the withheld marker -- never a title,
body or the gate's words. A project the control list does not name is
refused exactly as one that does not exist. --json prints the daemon's
answer as-is. tasks_ready's groups (seam ready --project <slug> --json)
judge every dependency, readable or not.`)

type taskMetaOpts struct {
	project *string
	plan    *string
	status  *string
	asJSON  *bool
}

func bindTaskMeta(fs *flag.FlagSet) *taskMetaOpts {
	return &taskMetaOpts{
		project: fs.String("project", "", "every task of project `SLUG` (its tasks outside a plan, or --plan's steps)"),
		plan:    fs.String("plan", "", "with --project: the steps of plan `SLUG`"),
		status:  enumFlag(fs, "status", "", "with --project: only tasks in `STATUS`", enumOf(core.TaskStatuses)),
		asJSON:  jsonFlag(fs, jsonUsage),
	}
}

func runTaskMeta(ctx context.Context, e *env, o *taskMetaOpts, pos []string) error {
	project := strings.TrimSpace(*o.project)
	args := map[string]any{}
	switch {
	case len(pos) == 1 && project != "":
		return fmt.Errorf("name one task by id, or a project with --project: not both")
	case len(pos) == 1:
		if *o.plan != "" || *o.status != "" {
			return fmt.Errorf("--plan and --status narrow --project's list: a task named by id needs neither")
		}
		args["id"] = pos[0]
	case project != "":
		args["project"] = project
		if *o.plan != "" {
			args["plan"] = *o.plan
		}
		if *o.status != "" {
			args["status"] = *o.status
		}
	default:
		return fmt.Errorf("name one task by id, or a project with --project")
	}
	cli, _, err := e.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	if *o.asJSON {
		return printToolJSON(ctx, e, cli, "tasks_list", args)
	}
	out, err := callTaskRows(ctx, cli, "tasks_list", args)
	if err != nil {
		return err
	}
	tasks, _ := out["tasks"].([]any)
	if len(tasks) == 0 {
		fmt.Fprintln(e.stdout, "(no tasks)")
		return nil
	}
	for _, t := range tasks {
		m, _ := t.(map[string]any)
		fmt.Fprintln(e.stdout, taskMetaLine(m, str(out["project"])))
	}
	return nil
}

// taskMetaLine renders one row on one line: its id, project, plan, status,
// kind, gate, approval and dependencies. It reads only those fields, from an
// executor's row or any other task answer alike.
func taskMetaLine(m map[string]any, project string) string {
	if p := str(m["project"]); p != "" {
		project = p
	}
	kind := str(m["kind"])
	if kind == "" {
		kind = string(core.TaskKindStep)
	}
	gate := "none"
	if g, ok := m["gate"].(map[string]any); ok {
		if g["open"] == true {
			gate = "open"
		} else {
			gate = "closed"
		}
	}
	line := fmt.Sprintf("%s  %s  [%s] %s  gate %s", str(m["id"]), project, str(m["status"]), kind, gate)
	if plan := str(m["plan"]); plan != "" {
		line += "  plan " + plan
	}
	if a, ok := m["approval"].(map[string]any); ok {
		line += "  approval " + str(a["state"])
		if h := str(a["hash"]); h != "" {
			line += " at " + h
		}
	}
	deps, _ := m["depends_on"].([]any)
	if len(deps) > 0 {
		parts := make([]string, 0, len(deps))
		for _, d := range deps {
			switch v := d.(type) {
			case map[string]any:
				parts = append(parts, str(v["id"])+" "+str(v["status"]))
			default:
				parts = append(parts, str(v))
			}
		}
		line += "  depends on " + strings.Join(parts, ", ")
	}
	return line
}
