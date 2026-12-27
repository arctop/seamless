package main

// seam task -- add / list / transition / claim / release tasks.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/core"
)

// --- task list ---

var taskListCmd = spec("task list", groupTasks, "list tasks, newest first",
	// `seam task list <id>` is a natural thing to type, and it used to list EVERY
	// task: --id was registered but the bare positional was never checked, so it
	// was dropped. The hint is per-spec because "unexpected argument" is the right
	// generic frame and no amount of arity arithmetic knows to suggest --id.
	noArgs().withHint("to load one task by id, use --id"),
	bindTaskList, runTaskList)

type taskListOpts struct {
	id        *string
	project   *string
	status    *string
	plan      *string
	revisions *bool
	asJSON    *bool
}

func bindTaskList(fs *flag.FlagSet) *taskListOpts {
	return &taskListOpts{
		id:      fs.String("id", "", "load a single task by its globally-unique `ID` (ignores project/status/plan)"),
		project: fs.String("project", "", "project `SLUG`"),
		// Derived from the canonical set, not transcribed. The server validates the
		// same slice (internal/mcp/tools_tasks.go), so the client now agrees at
		// parse time instead of round-tripping to find out.
		status: enumFlag(fs, "status", "", "filter by `STATUS`", enumOf(core.TaskStatuses)),
		plan:   fs.String("plan", "", "list the step tasks of plan `SLUG` instead of the default (non-plan) tasks"),
		revisions: fs.Bool("revisions", false,
			"with --id: also print the task's earlier bodies, newest first (tasks_list body_revisions)"),
		asJSON: jsonFlag(fs, jsonUsage),
	}
}

func runTaskList(ctx context.Context, e *env, o *taskListOpts, _ []string) error {
	cli, _, err := e.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	args := map[string]any{
		"id": *o.id, "project": *o.project, "status": *o.status, "plan": *o.plan,
	}
	if *o.revisions {
		if strings.TrimSpace(*o.id) == "" {
			return fmt.Errorf("--revisions reads one task's earlier bodies: pass --id")
		}
		args["body_revisions"] = true
	}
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
		line := fmt.Sprintf("  %s  [%-11s] %s", shortID(str(m["id"])), str(m["status"]), str(m["title"]))
		if by := writtenBy(str(m["account"])); by != "" {
			line += "  [" + by + "]"
		}
		if by := updatedBy(str(m["updated_account"])); by != "" {
			line += "  [" + by + "]"
		}
		if mc := mayContain(m); mc != "" {
			line += "  [" + mc + "]"
		}
		fmt.Fprintln(e.stdout, line)
		printRevisions(e.stdout, m["body_revisions"])
	}
	return nil
}

// printRevisions prints a task's earlier bodies (tasks_list body_revisions),
// newest first: a header line each, then the body indented.
func printRevisions(w io.Writer, v any) {
	revs, _ := v.([]any)
	for _, r := range revs {
		m, _ := r.(map[string]any)
		how := "replaced"
		if str(m["change"]) == "append" {
			how = "appended to"
		}
		line := fmt.Sprintf("    revision %v, %s %s", m["revision"], how, str(m["replaced_at"]))
		if by := str(m["replaced_by"]); by != "" {
			line += " by " + by
		}
		if by := updatedBy(str(m["updated_account"])); by != "" {
			line += "  [" + by + "]"
		}
		fmt.Fprintln(w, line)
		for l := range strings.SplitSeq(strings.TrimRight(str(m["body"]), "\n"), "\n") {
			fmt.Fprintln(w, "      "+l)
		}
	}
}

// --- task append ---

var taskAppendCmd = spec("task append", groupTasks, "add a line to a task's body, keeping what is there",
	atLeast(1, "id", "text"), bindTaskAppend, runTaskAppend).withLong(`Adds TEXT to the end of the task's body as a UTC-timestamped line
(tasks_update body_append), the line notes_append adds to a note. Everything
already in the body stays, and the body before it is kept as a revision
(seam task list --id <id> --revisions reads them back).

--body-file reads the text from a file instead, or from stdin with -, so a long
or multi-line text needs no shell quoting:
  seam task append <id> --body-file - < report.md`)

type taskAppendOpts struct {
	bodyFile *string
	session  *string
}

func bindTaskAppend(fs *flag.FlagSet) *taskAppendOpts {
	return &taskAppendOpts{
		bodyFile: bodyFileFlag(fs, "read the text to add from `PATH` (- reads stdin) instead of the words"),
		session:  actorSessionFlag(fs),
	}
}

func runTaskAppend(ctx context.Context, e *env, o *taskAppendOpts, pos []string) error {
	id, text := pos[0], strings.Join(pos[1:], " ")
	switch {
	case *o.bodyFile != "" && len(pos) > 1:
		return errors.New("seam task append: pass the text as words or with --body-file, not both")
	case *o.bodyFile != "":
		var err error
		if text, err = readBodyFile(e, *o.bodyFile); err != nil {
			return err
		}
		text = strings.TrimRight(text, "\n") // the line it becomes ends in one of its own
	case strings.TrimSpace(text) == "":
		return errors.New("seam task append: no text given: pass it as words, or with --body-file")
	}
	cli, _, err := e.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	if _, err := callTool(ctx, cli, "tasks_update", map[string]any{"id": id, "body_append": text, "session": *o.session}); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "task %s: line added to the body\n", shortID(id))
	return nil
}

// --- a body from a file ---

// taskBodyMax bounds what --body-file reads: the server takes no request over
// 1 MiB.
const taskBodyMax = 1 << 20

// bodyFileValue is --body-file's path. An empty one is refused at parse time:
// it is a shell variable that was never set, and the task would be written
// without the body it was meant to have.
type bodyFileValue struct{ path *string }

func (v *bodyFileValue) String() string {
	if v.path == nil {
		return "" // flag reflects a zero value to detect a default
	}
	return *v.path
}

func (v *bodyFileValue) Set(s string) error {
	if s == "" {
		return errors.New("must be a file's path, or - for stdin")
	}
	*v.path = s
	return nil
}

// bodyFileFlag declares --body-file.
func bodyFileFlag(fs *flag.FlagSet, usage string) *string {
	p := new(string)
	fs.Var(&bodyFileValue{path: p}, "body-file", usage)
	return p
}

// readBodyFile reads --body-file: the file at path, or stdin for -. One that
// holds nothing, more than the server takes or no text is refused: sent
// anyway, it would write a task without its body or with a damaged one.
func readBodyFile(e *env, path string) (string, error) {
	r := e.stdin
	if path != "-" {
		f, err := os.Open(path) //nolint:gosec // the caller's own file, named on the command line
		if err != nil {
			return "", fmt.Errorf("--body-file: %w", err)
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	raw, err := io.ReadAll(io.LimitReader(r, taskBodyMax+1))
	switch {
	case err != nil:
		return "", fmt.Errorf("--body-file %s: %w", path, err)
	case len(raw) > taskBodyMax:
		return "", fmt.Errorf("--body-file %s: over %d bytes, more than the server takes", path, taskBodyMax)
	case !utf8.Valid(raw):
		return "", fmt.Errorf("--body-file %s: not UTF-8 text", path)
	case strings.TrimSpace(string(raw)) == "":
		return "", fmt.Errorf("--body-file %s: it holds no text", path)
	}
	return string(raw), nil
}

// --- task add ---

var taskAddCmd = spec("task add", groupTasks, "add a task to the ready queue",
	noArgs().withHint("the title is a flag, not a positional: seam task add --title \"...\""),
	bindTaskAdd, runTaskAdd).withLong(`Calls tasks_add and prints the new task's whole id, or with --json the task as
the daemon answered it. --body-file reads the body from a file, or from stdin
with -, so it needs no shell quoting:
  seam task add --title "..." --body-file - < plan.md`)

type taskAddOpts struct {
	title    *string
	body     *string
	bodyFile *string
	project  *string
	depends  *string
	plan     *string
	asJSON   *bool
}

func bindTaskAdd(fs *flag.FlagSet) *taskAddOpts {
	return &taskAddOpts{
		title:    fs.String("title", "", "task `TITLE` (required)"),
		body:     fs.String("body", "", "optional details: `TEXT`"),
		bodyFile: bodyFileFlag(fs, "read the details from `PATH` (- reads stdin) instead of --body"),
		project:  fs.String("project", "", "project `SLUG`"),
		depends:  fs.String("depends", "", "comma-separated blocker task `IDS`"),
		plan:     fs.String("plan", "", "plan `SLUG`: compose this task as a step of a plan (plan:<slug>)"),
		asJSON:   jsonFlag(fs, jsonUsage),
	}
}

func runTaskAdd(ctx context.Context, e *env, o *taskAddOpts, _ []string) error {
	if strings.TrimSpace(*o.title) == "" {
		return fmt.Errorf("--title is required")
	}
	body := *o.body
	if *o.bodyFile != "" {
		if body != "" {
			return errors.New("pass --body or --body-file, not both")
		}
		var err error
		if body, err = readBodyFile(e, *o.bodyFile); err != nil {
			return err
		}
	}
	cli, _, err := e.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	args := map[string]any{
		"title": *o.title, "body": body, "project": *o.project,
		"depends_on": *o.depends, "plan": *o.plan,
	}
	if *o.asJSON {
		return printToolJSON(ctx, e, cli, "tasks_add", args)
	}
	out, err := callTool(ctx, cli, "tasks_add", args)
	if err != nil {
		return err
	}
	// The id in full: it is what every later command on the task takes, and
	// nothing else here would say it.
	fmt.Fprintf(e.stdout, "added task %s %q\n", str(out["id"]), str(out["title"]))
	return nil
}

// --- task done / start / drop / reopen ---

// actorSessionFlag declares --session on the identity-sensitive task commands.
// Every seam invocation dials a fresh connection, so it never has a bound
// session; with several agents active the server refuses to guess the actor
// (errAmbiguousActor), and this flag is how the caller names itself -- the
// cc/... or cx/... on its briefing's 'Seam session' line, or a sess/* name.
func actorSessionFlag(fs *flag.FlagSet) *string {
	return fs.String("session", "",
		"act as session `NAME` (a cc/..., cx/..., or sess/... name); required when several agents are active, since a fresh CLI connection cannot be attributed automatically")
}

// taskActorOpts carries --session for the commands whose only option it is.
type taskActorOpts struct {
	session *string
}

func bindTaskActor(fs *flag.FlagSet) *taskActorOpts {
	return &taskActorOpts{session: actorSessionFlag(fs)}
}

// taskTransitionSpec builds the four one-word status changes from one declaration.
// They differ only in the status they send, so each stays a real command with its
// own name in the help rather than a hidden alias -- and the status comes from the
// spec, replacing a map lookup that yielded "" for anything unrecognized.
func taskTransitionSpec(sub, status, summary string) cmd {
	return spec("task "+sub, groupTasks, summary, exactly(1, "id"), bindTaskActor,
		func(ctx context.Context, e *env, o *taskActorOpts, pos []string) error {
			return runTaskTransition(ctx, e, o, sub, status, pos[0])
		})
}

var (
	taskDoneCmd   = taskTransitionSpec("done", "done", "mark a task done (unblocks its dependents)")
	taskStartCmd  = taskTransitionSpec("start", "in_progress", "mark a task in_progress")
	taskDropCmd   = taskTransitionSpec("drop", "dropped", "drop a task (unblocks its dependents)")
	taskReopenCmd = taskTransitionSpec("reopen", "open", "reopen a closed task")
)

func runTaskTransition(ctx context.Context, e *env, o *taskActorOpts, sub, status, id string) error {
	cli, _, err := e.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	out, err := callTool(ctx, cli, "tasks_update", map[string]any{"id": id, "status": status, "session": *o.session})
	if err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "task %s %s -> %s\n", shortID(id), sub, str(out["status"]))
	return nil
}

// --- task block / unblock ---

// taskBlockerSpec builds `task block` and `task unblock` from one declaration:
// both are a tasks_update of the task's blockers, differing only in the
// argument that carries the ids. unblock is how a blocker that turned out to be
// the wrong task is dropped without re-creating the task under a new id, and
// block is how the right one is then added; together they edit an existing
// task's schedule, which `task add --depends` sets only at creation.
//
// "unblock" means what it means in done's and drop's summaries: the blocker no
// longer holds the task back.
func taskBlockerSpec(sub, param, summary, long string) cmd {
	return spec("task "+sub, groupTasks, summary, atLeast(2, "id", "blocker"), bindTaskActor,
		func(ctx context.Context, e *env, o *taskActorOpts, pos []string) error {
			return runTaskBlockers(ctx, e, o, sub, param, pos[0], pos[1:])
		}).withLong(long)
}

var (
	taskBlockCmd = taskBlockerSpec("block", "add_depends_on", "make a task wait on more blockers",
		`Adds each blocker id to the task's dependencies (tasks_update add_depends_on):
the task is not ready until every one of them is done or dropped. Each must be
an existing task and must not create a cycle; one already a blocker is kept.`)
	taskUnblockCmd = taskBlockerSpec("unblock", "remove_depends_on", "remove blockers from a task",
		`Removes each blocker id from the task's dependencies (tasks_update
remove_depends_on), so a wrong blocker is dropped without re-creating the task.
Removing its last unfinished blocker makes the task ready. An id that is not
one of its blockers changes nothing, and is named as such.`)
)

func runTaskBlockers(ctx context.Context, e *env, o *taskActorOpts, sub, param, id string, blockers []string) error {
	ids := blockerIDs(blockers)
	if len(ids) == 0 {
		return fmt.Errorf("seam task %s: no blocker id given", sub)
	}
	cli, _, err := e.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	out, err := callTool(ctx, cli, "tasks_update", map[string]any{"id": id, param: ids, "session": *o.session})
	if err != nil {
		return err
	}
	// Blocker ids print in full: ids minted close together share their leading
	// characters, so short ones would not tell two blockers apart.
	removed, absent := strs(out["removed_depends_on"]), strs(out["not_depends_on"])
	switch {
	case sub == "block":
		fmt.Fprintf(e.stdout, "task %s now waits on %s\n", shortID(id), strings.Join(ids, ", "))
	case len(removed) == 0 && len(absent) == 0:
		// A task this connection may write but not read: the answer withholds
		// its dependencies, so there is nothing to report but the update.
		fmt.Fprintf(e.stdout, "task %s %s -> %s\n", shortID(id), sub, str(out["status"]))
	}
	if len(removed) > 0 {
		noun := "blocker"
		if len(removed) > 1 {
			noun = "blockers"
		}
		fmt.Fprintf(e.stdout, "task %s: removed %s %s\n", shortID(id), noun, strings.Join(removed, ", "))
	}
	if len(absent) > 0 {
		verb := "is not a blocker"
		if len(absent) > 1 {
			verb = "are not blockers"
		}
		fmt.Fprintf(e.stdout, "task %s: %s %s; nothing removed\n", shortID(id), strings.Join(absent, ", "), verb)
	}
	return nil
}

// blockerIDs reads the blocker positionals: each is an id, and a
// comma-separated list is ids too, as `task add --depends` takes them. Blanks
// are dropped; the server drops repeats.
func blockerIDs(args []string) []string {
	var ids []string
	for _, a := range args {
		for id := range strings.SplitSeq(a, ",") {
			if id = strings.TrimSpace(id); id != "" {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// --- task claim / heartbeat ---

// taskClaimSpec builds `task claim` and `task heartbeat` from one declaration:
// they are the same tasks_claim call -- it claims a ready task, or refreshes the
// lease when the caller already holds it -- and each gets its own name in the help.
func taskClaimSpec(sub, summary string) cmd {
	return spec("task "+sub, groupTasks, summary, exactly(1, "id"), bindTaskClaim,
		func(ctx context.Context, e *env, o *taskClaimOpts, pos []string) error {
			return runTaskClaim(ctx, e, o, sub, pos[0])
		})
}

var (
	taskClaimCmd     = taskClaimSpec("claim", "claim a ready task, leasing it for this session (a live claim keeps the session live)")
	taskHeartbeatCmd = taskClaimSpec("heartbeat", "refresh the lease on a task you already hold, before it lapses")
)

type taskClaimOpts struct {
	lease   *int
	session *string
}

// taskLeaseUsage is the --lease help: how long a claim lasts, the server's
// ceiling (core.MaxClaimLease), and what a live claim does for its session.
var taskLeaseUsage = func() string {
	ceiling := core.MaxClaimLease.String()
	if core.MaxClaimLease%time.Hour == 0 {
		ceiling = fmt.Sprintf("%d hours", core.MaxClaimLease/time.Hour)
	}
	return fmt.Sprintf("lease `SECONDS` before the claim lapses (default: the server's 900; at most %d, %s); "+
		"while the lease is live the claim keeps its session live, so the idle reaper leaves it alone",
		int64(core.MaxClaimLease/time.Second), ceiling)
}()

func bindTaskClaim(fs *flag.FlagSet) *taskClaimOpts {
	// posIntFlag, so --lease 0 and --lease -5 are parse errors rather than a
	// silent fall-through to the server's 900s default. That is what makes the 0
	// default unambiguous below: 0 can now only mean absent. A lease above the
	// ceiling is the server's to refuse, in words that name it.
	return &taskClaimOpts{
		lease:   posIntFlag(fs, "lease", 0, taskLeaseUsage),
		session: actorSessionFlag(fs),
	}
}

func runTaskClaim(ctx context.Context, e *env, o *taskClaimOpts, sub, id string) error {
	cli, _, err := e.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	call := map[string]any{"id": id, "session": *o.session}
	if *o.lease > 0 {
		call["lease_seconds"] = *o.lease
	}
	out, err := callTool(ctx, cli, "tasks_claim", call)
	if err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "task %s %s -> %s (lease until %s)\n",
		shortID(id), sub, str(out["status"]), str(out["lease_expires_at"]))
	return nil
}

// --- task release ---

var taskReleaseCmd = spec("task release", groupTasks,
	"release a task you hold, reopening it for another agent",
	exactly(1, "id"), bindTaskRelease, runTaskRelease)

type taskReleaseOpts struct {
	force   *bool
	session *string
}

func bindTaskRelease(fs *flag.FlagSet) *taskReleaseOpts {
	return &taskReleaseOpts{
		force: fs.Bool("force", false,
			"owner override: release the claim even if you do not hold it (routes through the console owner surface, not the agent claim path)"),
		session: actorSessionFlag(fs),
	}
}

func runTaskRelease(ctx context.Context, e *env, o *taskReleaseOpts, pos []string) error {
	id := pos[0]

	// --force is the owner override: it force-releases any holder's claim via the
	// console POST route (bearer-authenticated), which agents cannot reach. The
	// plain path is holder-checked: tasks_release only releases a claim you hold.
	if *o.force {
		cfg, err := e.loadConfig()
		if err != nil {
			return err
		}
		var out struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		}
		if err := consolePOST(cfg, "/console/tasks/"+id+"/release?format=json", &out); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "task %s force-released -> %s\n", shortID(id), out.Status)
		return nil
	}

	cli, _, err := e.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	out, err := callTool(ctx, cli, "tasks_release", map[string]any{"id": id, "session": *o.session})
	if err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "task %s released -> %s\n", shortID(id), str(out["status"]))
	return nil
}
