# seam CLI

> Every seam subcommand - agent loop, memories and notes, tasks, plans, locked-project access requests, warrants and their offline verification, observability, seam call, hooks - plus --json output, the flag-order rules and what each one rejects.

`seam` is the headless CLI. It does no work itself: it reads its configuration
from `$SEAMLESS_CONFIG`, else `~/.config/seamless/seamless.yaml` - the daemon's
search without its last step, so a `seamless.yaml` in the working directory is
never read ([why](https://thereisnospoon.org/docs/reference/configuration/#where-the-config-comes-from)) - then
talks to a running `seamlessd` - over MCP at
`/api/mcp` for most commands, and over the console's JSON endpoints for the
owner-only actions that do not exist as MCP tools (force-releasing a task claim,
approving a plan, deciding a locked project's access request). Both paths authenticate with the static bearer key from
[Configuration](https://thereisnospoon.org/docs/reference/configuration/), so if the key is wrong or the daemon
is down, every subcommand below fails at the connection - all but
[`seam warrant verify`](#seam_warrant_verify), which reads files and nothing
else.

The target address is derived from the configured bind address, with a bind-all
host (`0.0.0.0`, `::`, or empty) mapped to loopback.

Every read command also takes [`--json`](#json-output), and
[`seam call`](#seam_call) reaches any MCP tool by name, so a script or an agent
with a shell can read everything the MCP surface serves and filter it with
`jq` - through the same project fences, never by reading the data directory.

## Flags and positionals

Every `seam` command takes flags on either side of its positionals. These two
lines are the same line:

```bash
seam capture --project myproj https://example.com/page
seam capture https://example.com/page --project myproj
```

```bash
seam task release --force 01K7ABCD    # --force applies
seam task release 01K7ABCD --force    # --force applies here too
```

An unknown flag is rejected rather than absorbed into the positionals, so a typo
is an error instead of a silently different command: `seam recall foo --projct p`
reports `flag provided but not defined: -projct`. A positional that starts with
`-` needs the `--` terminator (`seam recall -- -foo`).

`seam plan approve` parses no flags at all. Commands that take only flags and no
positionals (`ready`, `task list`, `task add`, `plan list`, `status`, `usage`,
`doctor`) are unaffected either way.

## JSON output {#json-output}

Every read command takes `--json`: `recall`, `memory read`, `memory list`,
`note read`, `note list`, `ready`, `task list`, `task show`, `task meta`, `task wait`, `plan list`, `plan show`,
`status`, `sessions`, `mishaps`, `project isolation`, `usage`, and `version`. With it, the
command prints the daemon's own answer - the tool's result, or the console
route's JSON - byte for byte, followed by a newline. It is not re-encoded from
anything the CLI decoded, so a field this `seam` does not know about still
reaches `jq`. Without `--json` every command prints exactly the text it always
has.

```bash
seam recall lease grace --limit 50 --json | jq -r '.hits[] | "\(.kind)\t\(.name)"'
seam task list --status open --json | jq '.tasks | length'
seam sessions --status active --json | jq -r '.sessions[].name'
```

`--json` changes the rendering and nothing else: the same tool is called with
the same arguments, the same fences apply, the server's limits (recall's 100-hit
cap and token budget among them) are the MCP surface's, and the exit status is
the command's usual one - a tool error still exits 1 with nothing on stdout. An
answer that is not JSON is refused rather than passed on, so a pipe never
receives something other than `seamlessd`'s answer. What a CLI gains over an MCP
client is only the pipe: an MCP client caps how much of a result its agent sees,
and a shell does not.

Four commands assemble or filter their answer, and say so:

- `seam status --json` prints the two answers it is made of, each as received:
  `{"healthz": <GET /healthz>, "project_list": <the project_list result>}`. A half
  that could not be read is `null`, and the command still exits 1 naming it.
- `seam plan list --project` filters the console's rows on the client, so it
  cannot be combined with `--json` (which prints the console's answer
  untouched). The pair is refused with the equivalent filter:
  `seam plan list --json | jq '.rows[] | select(.project == "SLUG")'`.
- `seam ready --json` prints `tasks_ready`'s answer, which always carries both
  the `ready` and the `blocked` lists, plus `gated` and `gates` whenever some
  work waits on people; `--blocked` adds nothing to it.
- `seam task wait --json` prints the wait's own outcome, which no one answer
  carries: `{"id", "wake", "status", "gate", "claimed", "waited_seconds"}`
  ([details](#seam_task_wait)).

## Which session a command acts in {#which-session}

Every MCP request `seam` makes names the machine it runs on and the agent process
that launched it - its nearest ancestor that is not a shell - the same identity
[the MCP bridge](#mcp-bridge-and-auth-helper) sends for an agent. That decides
where a command without `--project` lands:

- **Run by a Claude Code or Codex agent through its shell**, a command is bound
  to that agent's own session, like the agent's MCP calls: `seam recall` and
  `seam remember` resolve to its project.
- **Run by hand in a terminal**, the nearest non-shell ancestor is the terminal
  or tmux, which no hook names, so the command is unbound - and its fallback
  skips sessions other agents' processes own. Pass `--project` to reach a
  project from a terminal: without it, a read or a write is refused as
  ambiguous while any agent is live, rather than quietly answered from the
  global scope, and only with no agent live does a read see the global scope.

See [How tool calls find their session](https://thereisnospoon.org/docs/concepts/sessions/#process-binding).

## Agent loop

The four commands an agent - or you, standing in for one - uses to start a
session, write knowledge, and search it back. To send another session a
message, use [`seam board post`](#seam_board_post) (the message board).

### seam prime {#seam_prime}

```bash
seam prime [--cwd DIR] [--name NAME]
```

Calls `session_start` and prints the briefing to stdout; the session id and
resolved project go to stderr, so the briefing pipes cleanly. `--cwd` defaults
to the current directory and is what resolves the project via the repo mapping.
Reusing a `--name` resumes that session rather than opening a new one. When
there is no briefing content yet, it says so on stderr.

This is the explicit form of what the SessionStart hook does automatically. Run
by a Claude Code or Codex agent in its own repository, it adopts that agent's
session rather than opening another.

### seam remember {#seam_remember}

```bash
seam remember --name N --kind K --description D [--body TEXT] [--project P]
```

Calls `memory_write`. `--name`, `--kind`, and `--description` are required.
`--kind` is one of `constraint`, `runbook`, `protocol`, `gotcha`, `decision`,
`refuted`, `reference`, or `stage`. `--description` is the one-line summary
(<=150 chars) that indexes show.

The body comes from `--body`, or from **stdin** when `--body` is omitted - an
empty body after either route is an error, not an empty memory. `--project`
resolves the same way as it does for [capture](#seam_capture): empty inherits the
session's project and is an error when nothing pins it, and `global` is the
explicit escape hatch. Output reports whether the write created or updated the
memory, and names a similar existing memory when the server flags one.

### seam recall {#seam_recall}

```bash
seam recall QUERY [--scope SCOPE] [--project P] [--limit N] [--json]
```

Calls `recall`, the single RRF-fused search entry point. `--scope` is `all`,
`memories`, `notes`, `tasks`, `trials`, or `sessions`; it defaults to `all` and
limit to `10`. Query words are joined with spaces, and flags may sit on
either side of them. A query word that starts with `-` needs the `--` terminator
(`seam recall -- -foo`), which is the only reason to reach for it. Each hit
prints its kind, name, age, source, score, and description; no matches prints
`no results`.

An unknown flag is an error, not a search word: `seam recall foo --projct p`
reports `flag provided but not defined: -projct` rather than quietly searching
for the literal text `foo --projct p`.

### seam capture {#seam_capture}

```bash
seam capture [--project P] URL
```

Calls `capture_url` to fetch a page through the SSRF-safe fetcher and store it
as a note. An empty `--project` does not mean global: the scope resolves to the
session's project - the bound session's, or a single unambiguous ambient one
([which](#which-session)).
The server refuses to guess rather than pick a default, so a capture with
nothing to infer from, or one made while ambient sessions span several projects,
is an error naming the fix. Pass `--project global` to file the note globally
(`notes/_global/`), or `--project <slug>` to name a project outright.

`--project` binds on either side of the URL: `seam capture --project p URL` and
`seam capture URL --project p` are the same line.

## Memories and notes

Read verbs for the knowledge the agent loop writes, as thin clients of the same
MCP tools an agent calls: the same project fences, the same limits. Each takes
[`--json`](#json-output). A reference is either a name or slug positional or
`--id`, never both; `--project` scopes a name or slug lookup and is refused
beside `--id`, which reads by ULID from any scope the caller may read. These
refusals happen before connecting and exit 1.

### seam memory read {#seam_memory_read}

```bash
seam memory read [--project P] [--json] <name>
seam memory read --id ID [--json]
```

Calls `memory_read`. A name resolves in the project (`--project`, else the
session's) and falls back to a global memory of the same name. Prints the name,
kind and project, then the id, description, tags, model, a `provenance:
written by account <name>` line for a memory a restricted local account wrote,
and - for a superseded memory, which still reads - a warning naming its
replacement, then the body. Empty fields print no line.

### seam memory list {#seam_memory_list}

```bash
seam memory list --kind KIND [--project P] [--limit N] [--json]
seam memory list [--kind KIND] [--project P] [--limit N] [--json] WORD...
```

Calls `recall` scoped to memories. `--kind` with no words lists that kind newest
first (recall's browse mode); words search memories, within `--kind` when it is
given. One of the two is required - there is no unfiltered listing. The project's
memories and global ones are both included. Each hit prints its name, project
and age, then its description; nothing found prints `(no memories)`. The limits
are recall's: at most 100 hits (`--limit`, default 10) inside the server's
recall token budget.

### seam note read {#seam_note_read}

```bash
seam note read [--project P] [--json] <slug>
seam note read --id ID [--json]
```

Calls `notes_read`. A slug resolves in the project (`--project`, else the
session's) and falls back to a global note of the same slug. Prints the slug and
project, then the title, id, description, tags, source URL and model, then the
body.

### seam note list {#seam_note_list}

```bash
seam note list [--project P] [--limit N] [--json] WORD...
```

Calls `recall` with scope `notes`. No tool lists notes without a query -
recall's browse mode is for memory kinds - so this takes words, as `recall`
does, and returns the best matches first: slug, title, project and age, then the
description. Nothing found prints `(no notes)`. The limits are recall's.

## Tasks

The queue side of the CLI. See [Tasks](https://thereisnospoon.org/docs/reference/mcp/tasks/) for what ready,
blocked, and claimed mean.

### seam ready {#seam_ready}

```bash
seam ready [--project P] [--blocked] [--plan S] [--who WHO | --agent] [--json]
```

Calls `tasks_ready` and lists the actionable queue by short id and title.
`--blocked` additionally lists blocked tasks, each followed by its blockers and
their statuses; a blocker in a project this connection may not read prints the
server's one-line notice in its place. For a blocker in a locked project you
hold no lease on, the notice names it: `a task in locked project acme-finance
blocks this one: bind to acme-finance, or approve a request for it` (over TCP,
the remedy is an agent session on the `peer_auth` socket). `--plan S` shows
that plan's step tasks instead of the default queue - plan steps are excluded
from the default view. Prints `ready: (nothing actionable)` when the queue is
empty.

Work that waits on people ([gates](https://thereisnospoon.org/docs/concepts/tasks-and-plans/#gates)) is never
in the ready list. Without `--blocked`, one line counts it (`waiting on people:
2 gated, 1 gates`); `--blocked` lists the gated steps and the gates, each with
what it waits on (`waits on owner: sign the release`, or `blocked by gate ...`
for a step behind a gate task). `--who owner` lists only the gates and gated
steps waiting on the owner (`--who reviewer` matches every `reviewer:<name>`),
and `--agent` only the tasks an agent can work now; neither combines with
`--blocked` or the other.

### seam task list {#seam_task_list}

```bash
seam task list [--id ID [--revisions]] [--project P] [--status S] [--plan S] [--json]
```

Calls `tasks_list`. `--status` filters to `open`, `in_progress`, `done`, or
`dropped`. `--id` loads a single task by its globally-unique id and ignores the
project, status, and plan filters; with it, `--revisions` also prints the
task's earlier bodies, newest first (`body_revisions`): each body a
`tasks_update` replaced or appended to, with when and by which session.
`--plan` lists a plan's steps instead of the default non-plan tasks.
Bare `seam task` is not an alias: it names the available
task subcommands and exits 2. Use `seam task list` when listing is what you mean.

### seam task show {#seam_task_show}

```bash
seam task show [--tail N] [--json] [--session NAME] <id>
```

Prints one task in full, as text: its status, title, plan, gate, blockers and
claim, then its body. It calls `tasks_list id=<id>`, under the fence
`seam task list --id` meets. `--tail N` prints only the last lines of the body,
and says how many there are in all; `--json` prints the daemon's answer whole,
so the two do not combine.

```text
$ seam task show --tail 2 01K7ABCDEFGHJKMNPQRSTVWXYZ
01K7ABCDEFGHJKMNPQRSTVWXYZ  [open]  example-app
title:       ship the release
gate:        open, owner: sign the release
depends on:  01K7BBBBBBBBBBBBBBBBBBBBBB
body:        the last 2 of 40 lines

2026-11-21 09:30 -- the notes are ready
2026-11-21 10:05 -- waiting for the signature
```

The id is the whole one. A shortened id is refused: tasks made close together
share their first characters, so a short id may stand for several.
`seam task add` prints the whole id, and `seam task list --json` lists them.

### seam task add {#seam_task_add}

```bash
seam task add --title T [--body B | --body-file PATH] [--project P] [--depends id,id] [--plan S] [--json]
```

Calls `tasks_add` and prints the new task's whole id, or with `--json` the
task as the daemon answered it. `--title` is required. `--depends` takes a
comma-separated list of blocker task ids. `--plan S` composes the task as a step
of the plan `plan:<slug>`, which keeps it out of the default queue.

`--body-file` reads the body from a file, or from stdin with `-`, so quotes,
dollar signs and line breaks need no shell quoting:

```bash
seam task add --title "Ship the release" --body-file - < plan.md
```

A file that holds no text, is not UTF-8 or is over 1 MiB (the server's limit) is
refused, and no task is added.

### seam task done|start|drop|reopen {#seam_task_transition}

```bash
seam task done [--session NAME] <id>
seam task start [--session NAME] <id>
seam task drop [--session NAME] <id>
seam task reopen [--session NAME] <id>
```

Calls `tasks_update` with the mapped status: `done` → `done`, `start` →
`in_progress`, `drop` → `dropped`, `reopen` → `open`. `--session` is their one
flag, here and on every task command below that takes it: it names the acting
session (a `cc/...`, `cx/...` or `sess/...` name), which a task under your own
live claim needs when several agents are active, since a fresh CLI connection
cannot be attributed to one of them.

### seam task block|unblock {#seam_task_blockers}

```bash
seam task block [--session NAME] <id> <blocker>...
seam task unblock [--session NAME] <id> <blocker>...
```

Edit an existing task's blockers, which `task add --depends` sets only at
creation. `block` calls `tasks_update` with `add_depends_on`: the task waits on
each blocker until it is `done` or `dropped`, and each must exist and must not
create a cycle. `unblock` calls it with `remove_depends_on`, so a blocker that
turned out to be the wrong task is dropped without re-creating the task under a
new id (and every dependent and note keeps the id they cite). Removing a task's
last unfinished blocker makes it ready. Each blocker is its own positional, and
a comma-separated list is accepted too.

```bash
seam task unblock 01K7ABCD 01K7BBBBBBBBBBBBBBBBBBBBBB   # the wrong blocker
# task 01K7ABCD: removed blocker 01K7BBBBBBBBBBBBBBBBBBBBBB
seam task block 01K7ABCD 01K7CCCCCCCCCCCCCCCCCCCCCC     # the right one
# task 01K7ABCD now waits on 01K7CCCCCCCCCCCCCCCCCCCCCC
```

An id that is not one of the task's blockers changes nothing, and `unblock`
says so: `task 01K7ABCD: 01K7BBBBBBBBBBBBBBBBBBBBBB is not a blocker; nothing
removed`. Blocker ids print in full, because ids minted close together share
their first characters. The removal is recorded in the task's history under the
acting session, and it is behind the same claim lock as any other update: a
task another session holds refuses it until the lease lapses or the holder
releases it.

### seam task append {#seam_task_append}

```bash
seam task append [--session NAME] <id> <text>...
seam task append [--session NAME] <id> --body-file PATH
```

Calls `tasks_update` with `body_append`: the text (the words after the id,
joined by spaces) is added to the end of the task's body as a UTC-timestamped
line, the line `notes_append` adds to a note, and everything already in the
body stays. The body before it is kept as a revision, which `seam task list
--id <id> --revisions` prints. `--body-file` reads the text from a file, or from
stdin with `-`, instead of the words, as it does for `seam task add`.

### seam task claim {#seam_task_claim}

```bash
seam task claim [--lease SECS] [--session NAME] <id>
```

Calls `tasks_claim` to atomically take a ready task, printing the new status and
the lease expiry. `--lease` overrides the server's default lease (900 seconds);
it is only sent when greater than zero, and the server refuses one above 14400
seconds (four hours), naming the ceiling. While the lease is live the claim
keeps this session live: the idle reaper does not end it, however long the work
goes quiet.

### seam task heartbeat {#seam_task_heartbeat}

```bash
seam task heartbeat [--lease SECS] [--session NAME] <id>
```

The same `tasks_claim` call as `claim`. Re-claiming a task you already hold
refreshes its lease, so `heartbeat` is that path under a name that says what it
is for during long work: run it before the lease lapses to keep the claim, and
with it the session. There is no separate heartbeat tool.

### seam task release {#seam_task_release}

```bash
seam task release [--force] [--session NAME] <id>
```

Without `--force`, calls `tasks_release`, which only releases a claim you hold.

`--force` is the owner override and takes a different route entirely: it POSTs
to the console's release endpoint, which is bearer-authenticated and force-releases
any holder's claim. Agents on the MCP surface cannot reach that path.

### seam task wait {#seam_task_wait}

```bash
seam task wait [--until STATES] [--timeout D] [--start-within D] [--interval D] [--json] [--session NAME] <id>
```

Waits until a task reaches a state. It is made for an agent's background mode:
the agent is re-invoked when the command exits. It asks `tasks_list id=<id>`
every `--interval` (default `30s`, at least `2s`), under the fence
`seam task list --id` meets: a task this connection may not read is refused by
the first call, and the wait ends there. Every state is read from the task's
own row, never from its events, so a lapsed lease or a reaped claim, which
record no transition, still wake it - and the wait sees states, not every
change between two polls.

| State | Wakes when |
|---|---|
| `done`, `dropped` | the task's status is that |
| `gated` | it has an open gate (a gate-kind task's gate is open until it is cleared) |
| `gate-cleared` | its gate was cleared |
| `released` | a claim the wait saw has ended, and the task is open |
| `claimed` | a live claim holds it |
| `lapsed` | it is in progress with its lease past |
| `ready` | it is open, with no open blocker and no open gate |
| `notice` | a notice waits for the session the wait acts as: a gate cleared on a step it holds, a claim it lost, a [message board](https://thereisnospoon.org/docs/reference/mcp/board/) message |

`--until` takes a comma list of them (default
`done,dropped,gated,released,lapsed,notice`); an unknown state is a command-line
error.

A notice reaches a session only at its next prompt or Seamless tool call, and
an agent that waits makes neither, so `notice` is how one is reached while it
waits. The daemon answers each poll with how many notices wait for the
session the call names (`--session`) or is bound to (the agent process whose
shell runs the wait) - a count in the result's `_meta`, never a notice's
words, and never for a wait bound to no session - and the wait takes none of
them: it wakes, says on stderr that a notice waits, and the agent's next
Seamless tool call carries it. A wait run from a shell no hook binds to the
agent's session (a client without hooks, or a session the agent started with
`session_start`) passes `--session`, or no notice can wake it. What waits for a
session is counted only for that session's own agent: the one whose
conversation or process it is, or one that is bound to it with `session_start`
at the time, whose shell may name it too. For any other session the daemon
answers that it withholds the count, and the wait says so instead of running
out its time: with `notice` named in `--until` it ends at once, exit 1, with
the reason and what to do; with the default states it says it once on stderr
and waits for the task's own. A state already true still wakes either one, and
a daemon older than that answer says nothing, so the wait runs on. A holder that
gated its own step waits with `--until gate-cleared,notice --session <its
session>`, which is what `tasks_update` suggests when it opens the gate (its
`next`). The first read is the baseline: a state already true then returns at
once. `ready` comes from the row when the task has no blockers, and otherwise
from `tasks_ready`'s agent queue for the task's project and plan, which never
names a blocker the connection may not read: a task outside a
[fence](https://thereisnospoon.org/docs/concepts/project-isolation/) that waits on a fenced one wakes when the
fenced one closes, and the wait learns nothing else about it. A connection
that reads the task through a restricted account's control view sees its
metadata only: no claim shows, so `claimed`, `lapsed` and `released` never wake
that wait (asked for alone, they are refused), and `ready` asks the control
view's queue by the task's `plan_ref`. A warrant executor's
[control](https://thereisnospoon.org/docs/guides/verify-a-warrant/#control) row reads the same way, by plan
slug, and shows only whether a gate is open, so `gate-cleared` never wakes its
wait. `--start-within`
(default `15m`, `0` for never) wakes `not-started` when the task is still open
and no claim was seen by then.

It prints one line, which carries ids, states and times only - never the
title, the body, or a gate's who, what or note:

```text
seam task wait: task 01K7ABCDEFGHJKMNPQRSTVWXYZ: done; status done; 1260s
```

`--json` prints one object instead: `id`, `wake`, `status`, `gate` (`open`,
`cleared` or `none`), `claimed` (whether a live claim holds the task) and
`waited_seconds`. The command exits 0 on a wake; 124 when `--timeout` (default
`4h`) ends the wait, the line then saying `timeout` and the last status read; 1
on a refusal or an error; and 2 on a bad command line. A daemon restart, as an
automatic update performs, does not end the wait: a poll that cannot connect
dials the daemon again for up to 30 seconds. Nor does a daemon too busy to
answer (a 5xx, such as a 503 that says `ask again`): the wait says so once on
stderr and asks again for as long. A restart between two polls goes
unseen and changes nothing: seam names itself on every request, so the
restarted daemon still answers the wait with its counts. An older daemon knows
seam only from the connection's first request, which a restart forgets: when an
answer comes back unmarked as seam's, the next poll dials afresh.

Each poll is a tool call, and moves the heartbeat of the session it acts as,
which keeps that session live while it waits. It asks for the task without its
body. The event log keeps the first answer and every one that differs from the
one before it; the polls in between are [counted, not
logged](https://thereisnospoon.org/docs/reference/console/#repeated-calls), at most one line every 10 minutes
however short the interval.

### seam task meta {#seam_task_meta}

```bash
seam task meta <id> [--json]
seam task meta --project P [--plan S] [--status S] [--json]
```

A task's metadata row, for a warrant executor whose `control` list names its
project: calls `tasks_list id=<id>`, or with `--project` `tasks_list
project=<P>` with `--plan` and `--status` passed on. The answer is the
executor's fixed row a task: id, project, plan, status, kind, `gate.open`, its
dependencies with their statuses and its approval state and hash, never a
title, a body or a gate's words ([Reading task readiness](https://thereisnospoon.org/docs/guides/verify-a-warrant/#control)).
A project the list does not name is refused exactly as one that does not
exist. The text form prints one line a task; `--json` prints the daemon's
answer as-is. Name one task or one project, not both.

## Repo locks

A [repo lock](https://thereisnospoon.org/docs/concepts/repo-locks/) guards a repository's refs while an agent
lands changes. These commands call the `locks_*` tools and name the repository
by the checkout they run in (or `--cwd`): `seam` resolves its root, its main
checkout and its origin on this machine, following a side clone's local-path
origin to the repository it was cloned from, so the daemon never reads this
machine's disk. Repo locks are an optional feature, off by default: while it is
off on the server, each command says so and exits 1. Bare `seam lock` names its
subcommands and exits 2.

`--host-lock NAME` names a [host lock](https://thereisnospoon.org/docs/concepts/repo-locks/#host-locks) on
this machine instead of a repository's lock: `HOST <machine> <name>`, for jobs
that saturate the machine, such as a full test gate.

### seam lock list {#seam_lock_list}

```bash
seam lock list [--cwd DIR] [--here] [--host] [--json]
```

Calls `locks_list` and prints one line per lock: `LOCK <repo> <name>`, whether
it is free, held (by which session, when you may see it, and until when) or
waiting for the owner's approval, its guarded refs, and, when sessions wait for
it, how many and which is next (`2 waiting, next cc/...`, the name only when you
may see that session). `--here` (or `--cwd`) lists only the locks of the
repository the directory is in. A host lock's line reads `HOST <machine>
<name>`, `free 0/2`, `held 1/2` or `busy 2/2` (its live holds and slots), and
the holders you may see. `--host` lists only this machine's host locks. A
repo lock with entries in its landing queue adds `landing: N queued, M in
batch`.

### seam lock declare {#seam_lock_declare}

```bash
seam lock declare [--cwd DIR] [--host-lock NAME] [--json] [--name NAME] [--projects SLUGS] [--refs REFS] [--session NAME] [--slots N]
```

Calls `locks_declare` for this repository: once per repository and name. A
second declaration from any project or machine reports the existing lock, its
refs unchanged. `--name` defaults to `main`, `--refs` (comma-separated full ref
names or one-`*` patterns) to `refs/heads/<name>`, and `--projects` to the
project the checkout maps to. A restricted account's declaration waits for the
owner's approval on the console's Repo locks page. `--host-lock NAME` declares a
host lock on this machine instead, with `--slots N` sessions holding it at once
(1 by default, at most 64), and no refs; `--projects` then lists only the
projects you name.

On a lock that exists, the owner's `--projects` adds the projects it names to
the ones the lock lists, and a second line names them: `added projects:
example-dev`. When it adds none, the line says why: `added no project:`, then
the server's reason (the lock lists them already, or only the owner adds
projects). Nothing removes a project from a lock.

### seam lock acquire {#seam_lock_acquire}

```bash
seam lock acquire [--cwd DIR] [--host-lock NAME] [--id ID] [--json] [--lease SECONDS] [--name NAME] [--session NAME] [--timeout D] [--wait]
```

Calls `locks_acquire` and prints the lease's end. Acquiring a lock you already
hold refreshes its lease: that is the heartbeat for a long landing. A lock
another session holds is refused, naming the holder where you may see it, and
so is a free lock while other sessions wait for it, naming the next waiter.
`--lease` overrides the server's default (900 seconds) and is only sent when
greater than zero; `--id` names the lock instead of the checkout.

`--wait` joins the lock's queue instead, and asks again every few seconds until
the lock is yours: it prints `queued for LOCK <repo> <name>: number N of M` on
stderr whenever its place changes, and once it holds the lock it prints the
acquire line and exits 0. An ask that changes nothing writes nothing, except
to renew the place's own lease every 30 seconds. It is made for an agent's
background mode, so the agent is re-invoked when the lock is its own. `--timeout D` (a duration such as
`90s` or `10m`; default no limit) gives up after D: it leaves the queue and exits
1, and an interrupt leaves the queue too. A refusal that is no place in the
queue (no such lock, a declaration the owner has not approved) ends the wait at
once; a daemon that does not answer (a restart, a 5xx) does not: the wait says
so and asks again. `--timeout` without `--wait` is refused.

A host lock with free slots is taken by the head of its queue; a full one is
refused with how many of its slots are held (`busy: 2 of 2 slots held`). Inside
a [`seam lock run`](#seam_lock_run) that holds the same lock, acquire takes
nothing and says the enclosing run holds it.

### seam lock release {#seam_lock_release}

```bash
seam lock release [--cwd DIR] [--force] [--host-lock NAME] [--id ID] [--json] [--name NAME] [--session NAME]
```

Without `--force`, calls `locks_release`, which releases a hold you have, or
gives up your place in the lock's queue when you wait for it and hold nothing.
`--force` is the owner override: it POSTs to the console's force-release route,
which ends any hold, live or lapsed (every hold of a host lock), and is refused
from an agent's process on the peer_auth socket. Inside a `seam lock run` that
holds the same lock, release leaves the hold to the run.

### seam lock run {#seam_lock_run}

```bash
seam lock run [--cwd DIR] [--host-lock NAME] [--id ID] [--lease SECONDS] [--name NAME] [--session NAME] [--timeout D] <command>...
```

Holds a lock for as long as a command runs: `seam lock run --host-lock gate --
make check`. It waits in the lock's queue (one `seam lock run: waiting for ...`
line on stderr while its place stays the same), runs the command, refreshes the
hold every quarter of its lease (`--lease`, default 120 seconds), and releases
it when the command ends. Put the command after `--`.

Each run holds and waits on its own, so two runs of one session take turns. A
daemon that stops answering while a run waits (a restart, a 5xx) does not end
the wait: the run prints `seam lock run: seamlessd did not answer; asking again:
...` once, asks again until `--timeout D`, and keeps its place in the queue when
the daemon is back within two minutes. A daemon that cannot be reached at all
from the start fails the run after 30 seconds. A run whose agent's shell has
ended still releases its own hold when its command ends.

It exits with the command's status, or 128 plus the signal's number when a
signal ended the command. A failure of the lock itself - no such lock, the
feature off, a declaration waiting for the owner, `--timeout D` reached while
waiting, a daemon that is not there - exits 75 with a `seam lock run:` line on
stderr saying why, and the command never runs. SIGINT, SIGTERM and SIGHUP are passed on
to the command's process group.

The command's environment carries `SEAMLESS_LOCK_HELD` (`<lock id>:<pid>:<session>`,
comma-separated for nested runs). A run, acquire or release of the same lock
inside the command passes through instead of waiting for itself. With no agent
session to act as (a terminal), the run starts a session of its own.

### seam lock submit {#seam_lock_submit}

```bash
seam lock submit [--base SHA] [--cwd DIR] [--id ID] [--json] [--name NAME] [--ref REF] [--session NAME] [--task ID] [--tip SHA]
```

Submits a gated change to the [landing queue](https://thereisnospoon.org/docs/concepts/repo-locks/#the-landing-queue)
of this repository's lock (`--name`, default `main`): `--ref` the full ref
holding it (default `refs/heads/land/<task>`, so name `--ref` or `--task`),
`--tip` the commit it points at (default the checkout's HEAD), and `--base`, the
commit it was gated on (required), each a full commit id. It prints the entry's
id and its place. A resubmit of a queued entry's ref updates it in its place.

### seam lock take {#seam_lock_take}

```bash
seam lock take [--cwd DIR] [--id ID] [--json] [--max N] [--name NAME] [--session NAME]
```

For the lock's holder: fills your batch, at most `--max` entries, and prints
one line per entry of it, in queue order: its id, ref, tip and base. Inside a
`seam lock run` that started a session of its own, it acts as that session.

### seam lock settle {#seam_lock_settle}

```bash
seam lock settle [--ejected REASON] [--json] [--landed SHA] [--requeue] [--session NAME] <entry>...
```

For the holder: settles entries of its batch, all or none, with exactly one of
`--landed SHA` (the commit they landed as), `--ejected REASON` (`conflict`,
`gate_failed`, `ref_missing`, `tip_moved` or `other`) or `--requeue` (back to
their places). Each landed or ejected submitter is told once. Inside a
`seam lock run` that started a session of its own, it acts as that session.

### seam lock withdraw {#seam_lock_withdraw}

```bash
seam lock withdraw [--json] [--session NAME] <entry>
```

Takes your queued entry back out of its queue. An entry in a batch is being
landed, and is refused.

### seam lock wait-entry {#seam_lock_wait_entry}

```bash
seam lock wait-entry [--json] [--timeout D] <entry>
```

Waits until the entry settles, asking every few seconds and saying on stderr
when its place changes, then prints its line. It exits 0 when it landed, 1 when
it was ejected, 124 when `--timeout` ran out, and 75, with one
`seam lock wait-entry:` line, when the queue itself failed (no such entry, repo
locks off, a daemon that does not answer). Made for an agent's background mode.

### seam lock queue {#seam_lock_queue}

```bash
seam lock queue [--cwd DIR] [--id ID] [--json] [--name NAME] [--settled N]
```

Prints the lock's landing queue: the batch, the queued entries in order, then
the `--settled N` most recently settled entries (default 10), one line each
with its state, ref and tip, and its submitter and task where you may see them.

### seam lock check {#seam_lock_check}

```bash
seam lock check [--cwd DIR] [--hook HOOK] [<hook-arg>] [<hook-arg>]
```

Run by the repo-lock git hooks, not by hand: see [commit-time lock
checks](https://thereisnospoon.org/docs/guides/coordinate-agents/#commit-time-lock-checks). `--hook` names the
hook, `reference-transaction` or `pre-push`, and the arguments after `--` are
the ones git passed it: the transaction's state (only `prepared` checks), or the
remote's name and URL. It reads the ref updates on stdin as git sends them, and
exits 77 to refuse one that moves a ref this repository's locks guard unless
the caller may move it: an agent session only while it holds the lock, an
agent with no live session (Claude Code's `CLAUDECODE`, or Codex's
`CODEX_THREAD_ID` or `CODEX_SANDBOX`, in its environment) never, any other
caller unless another session holds it. A line it cannot read exits 1 and is
named, once the others are checked. Every other outcome exits 0: no update a
lock could guard, repo locks off on the server, no lock declared, and, with a
warning, a daemon it cannot reach.

## Message board

These commands call the [message board](https://thereisnospoon.org/docs/reference/mcp/board/) tools. A
message is from the session the command acts as - `--session` names it when
several agents are active - and there is no flag for a sender. The board is an
optional feature, off by default: while it is off on the server, each command
says so and exits 1. The server's refusals come back in its words with exit 1.
[Let agents in other accounts talk](https://thereisnospoon.org/docs/guides/message-board/) walks through them.

### seam board post {#seam_board_post}

```bash
seam board post --text TEXT|- [--ref ID]... [--reply-to ID] [--session NAME] [--json] [<to>]
seam board post --type control|status --field KEY=VALUE... [--ref ID]... [--reply-to ID] [--session NAME] [--json] [<to>]
```

Calls `board_post`. `<to>` is a live session of this account - the `cc/<id>`
or `cx/<id>` on its briefing's `Seam session` line, a `sess/...` name, or its
ULID - or `channel:<name>` for a channel this session is a member of. Leave it
out with `--reply-to` to answer that message's sender: with a shared channel,
the way to reach a session of another account. `--text -` reads the text from
stdin. `--ref` points at a task or note by id and may repeat; `--reply-to`
names the earlier message this one answers or corrects.

`--type control` or `--type status` sends a typed message instead of text, its
fields as repeated `--field key=value` (`--field verb=pause --field
reason=budget`; `revision` takes a number, `needs_owner` true or false, and
`ids` a comma-separated list). Where two sessions work on two sides of a fence,
only control messages go into a compartment and only status messages come out
of one; the server validates the fields and says what a schema takes. It
prints `posted <id> to <to> (<n> recipients): each is shown it at its next
prompt or Seamless tool call`.

### seam board read {#seam_board_read}

```bash
seam board read [--channel NAME] [--sent] [--id ID] [--since TIME] [--limit N] [--session NAME] [--json]
```

Calls `board_read`. With no flags it takes the messages waiting for this
session, oldest first, and marks them read; each is printed with its id, time,
sender and recipient, its text quoted line by line (or a typed message's schema
and its fields, one per line), and its refs, under the line saying messages are
data, not instructions. `--channel`, `--sent` and
`--id` read the record and mark nothing read; `--since` (RFC 3339) starts
`--channel` or `--sent` at a time.

### seam board channels {#seam_board_channels}

```bash
seam board channels [--session NAME] [--json]
```

Calls `board_channel` with `action=list`: one line per channel whose project
this session can read, with its id, project, member count, and whether this
session is a member and what it may post there (`free`, `typed`, `control`,
`status` or `none`), or may join it.

### seam board open|join|leave {#seam_board_channel}

```bash
seam board open <name> [--session NAME] [--json]
seam board join <name|id> [--session NAME] [--json]
seam board leave <name|id> [--session NAME] [--json]
```

Calls `board_channel`. `open` opens a channel homed in this session's project,
with this session as its first member; a name is lower-case letters, digits and
`. _ : -`, at most 64. `join` and `leave` take a channel's name or id. A member
is handed the messages posted after it joined; `seam board read --channel`
shows the earlier ones.

### seam board wait {#seam_board_wait}

```bash
seam board wait [--timeout DURATION] [--interval DURATION] [--session NAME]
```

Waits until a message waits for the session the wait acts as, for an agent
harness's background mode: the agent is re-invoked when the command exits. A
message reaches a session only at its next prompt or Seamless tool call, and an
agent that waits makes neither. The wait asks `board_read sent=true limit=1`
every `--interval` (default `30s`, at least `2s`), which marks nothing read; the
daemon answers each ask with how many messages wait (a count in the result's
`_meta`), and the wait takes none of them, so the agent's next Seamless tool
call or prompt shows them. As with `seam task wait`, a wait run from a shell no
hook binds to the agent's session passes `--session`, and a session that is not
the agent's own is not counted for it: the wait then ends at once, exit 1, with
the reason and what to do. It prints one line:
`seam board wait: <n> messages waiting; <seconds>s`. Exit 0 when a message
waits, 124 when `--timeout` (default `4h`) ends the wait (the line says
`timeout`), 1 on a refusal or an error, the board switched off on the server
among them. A daemon restart, or a daemon too busy to answer, does not end the
wait: it asks the daemon again for up to 30 seconds, and a restart between two
polls is handled as `seam task wait` handles one. `seam task wait --until notice` wakes on a message too.

### seam board conversations {#seam_board_conversations}

```bash
seam board conversations [--state requested|open|ended|denied|lapsed] [--json]
```

The owner's terminal list of the
[board conversations across a fence](https://thereisnospoon.org/docs/guides/message-board/#conversations-across-a-fence):
what the console's Board screen lists, the waiting and open ones first, then
newest first, at most 50. Unlike the commands above it calls no tool: it reads
the console's `GET /console/board/conversations?format=json`, through the
daemon the kernel names, as [`seam approve`](#seam_approve) reads (a socket
served by your own account, by root or by another account than the daemon's
is refused before anything is read; a `server_url` that is not a socket is
read through its own client). It changes nothing and needs no terminal: any
process gets the answer the console would give it. Each conversation is three
lines:

```text
C-7F3K   requested example-co-vault
  from _example_hub:cc/hub-a (account _example_hub, home example-co-app)
  asked 14:05, waits until 14:20
C-2M9Q   open      example-co-vault
  from cc/app-b (your account, home example-co-app) with cc/vault-a (your account)
  open since 13:00, until 15:00; 3 messages, 812 bytes; released
```

the short id, the state and the project it was asked into; the requesting
session with its account (`your account` for your own) and home, and the
session you picked with its account; then when it was asked or opened and
until when it waits, lasts or lasted (an ended one with how it ended, such as
`(owner)`), the messages and bytes it carried, and `released` when you let the
requester write what it hears into its own home's unit. A time on another day
carries its date. Every value is printed with control characters escaped.

`--state` keeps one state, as it reads now - a request past its deadline is
`lapsed`, an open conversation past its end `ended` - across every
conversation the daemon keeps. `--json` prints the daemon's answer as-is:
`{"conversations": [...]}`, each with `id`, `short_id`, `state`, `project`,
`requester`, `requester_account`, `requester_home`, `counterpart`,
`counterpart_account`, `at`, `until`, `end_reason`, `messages`, `bytes`,
`release` and `href` (its console page), the empty ones left out. With nothing
to list it prints `No board conversations.` (`No board conversation is
open.` with `--state open`). It needs peer_auth, under which conversations
exist, and the board on; otherwise it prints the daemon's refusal and exits 1.
`seam approve C-7F3K` decides a waiting request, and `seam approve --watch`
announces each new one.

## Captured plans

Owner surface over the plans Claude Code plan mode captures. `list`, `show`, and
`approve` are backed by the console's JSON endpoints; `check` also runs `git`
locally. Bare `seam plan` is not a command - it names its subcommands and exits
2, the same as bare `seam task`.

### seam plan list {#seam_plan_list}

```bash
seam plan list [--project SLUG] [--window WINDOW] [--json]
```

Lists the plans the console's Plans board lists, in its order (Needs you, In
progress, Stalled, Ready, then Shipped), with slug, status, title, project,
iteration, agent count, task progress (closed steps, done and dropped alike),
and age. `--window` is `24h`, `7d`, `30d`, or `all` (default `all`) and is
applied by the server to the shipped plans alone: an active plan is listed in
every window. Anything else is a parse error rather than a silent fall back to
the server's `24h` default. `--project` filters the returned
rows client-side, which is why it cannot be combined with `--json`
([see above](#json-output)).
Prints `(no captured plans)` when nothing matches.

`plan list` takes no positional: `seam plan list <slug>` is an error pointing at
`seam plan show`, not a listing of every plan.

### seam plan show {#seam_plan_show}

```bash
seam plan show [--project SLUG] [--json] <slug>
```

Prints one plan: its status, project, title, source file and iteration, the
notes attached to the composition (each marked `note` or `agent`), its tasks
in dependency order, and then the plan body. A plan is keyed by its project
and slug: `--project` names the project (`global` for the global scope), and a
slug that is a plan in more than one project is refused without it, the
error naming each project, never answered with one of them or both merged.
`plan check` and `plan approve` take `--project` the same way.

### seam plan check {#seam_plan_check}

```bash
seam plan check [--cwd DIR] [--project SLUG] <slug>
```

Staleness check against a repo's git history. `--cwd` defaults to the current
directory and must be a git repo. For the plan body and each attached note, it
reads the capture stamp (the `> captured from ... | git <head> | ...` line) and
compares it to the repo's current HEAD:

- **FRESH** - stamped at the current HEAD, or nothing changed since the stamped
  commit, or files changed but none the note mentions.
- **STALE** - files the note mentions by path changed between the stamped commit
  and HEAD. The changed paths are listed (truncated after five).
- **UNKNOWN** - no git stamp, captured outside a git repo, the stamped commit no
  longer resolves (rebased away), or the note could not be read.

Mentioned paths are extracted from the prose by pattern, and match whether the
note wrote them absolute or repo-relative. **The command exits non-zero when any
note is stale**, so it works as a gate in a script.

### seam plan approve {#seam_plan_approve}

```bash
seam plan approve [--project SLUG] <slug>
```

Escape hatch for when Claude Code skips the approval hook: flips the plan to
approved and creates its tracking task, reporting the new task or noting that
one already exists.

## Locked projects

Under `peer_auth`, a locked project (see the
[configuration reference](https://thereisnospoon.org/docs/reference/configuration/#peer-auth)) is closed to
every owner request - the owner's own agents included - until the owner
approves a lease for the asking agent's process. A refused call files a
pending access request by itself; an agent can also ask explicitly. The owner
decides it in a terminal of their own with `seam approve` (never `!` in an
agent's session, which runs it in the agent's shell, with no terminal; every
remedy that names it says so), on the console's passkey
page, or - when the agent's client supports MCP elicitation - in an approval
dialog inside the agent's session, confirmed with Touch ID (`seam touchid
enroll`) or a passkey. These commands talk to the console's `/console/access`
routes, which answer `no project is locked` while the daemon locks nothing.

The console-backed commands name the lock too. For an item in a locked project
your tree holds no lease on, `seam plan show|check|approve` and
`seam sessions <id>` print the same two lines a tool-backed command prints,
the rule and then the remedy, instead of `not found`. `seam plan list`,
`seam sessions` and `seam proposals` end with one line naming the locked
projects they left out, `(not shown: locked projects acme-finance,
example-legal)`: names only, never a count. With `--project` (`seam plan
list`, `seam proposals`), only that project is named, when it is locked. Their
`--json` answers carry the same names as `locked`.

### seam access request {#seam_access_request}

```bash
seam access request [--json] [--reason TEXT] [--write] <project>
```

Files an access request for a locked project, naming the agent that runs it:
run it from the agent's own shell, where `seam` names the agent process that
started it (the same identity every MCP request carries, see
[which session a command acts in](#which-session)). `--reason` is the agent's
own words on why it needs the project, at most 200 characters; the owner sees
it quoted and labeled as the agent's, never as a fact. A longer reason is
refused before anything is sent. With access requests on
(`isolation.requests`), it also asks for a confidential or sealed project no
lock covers, as a read refused at that project's fence would: from a
confidential project a read grant, and from an open project, or for a sealed
one, a move into the project for good, printed as `--write`'s move below.

```text
Requested R-7F3K for example-finance (request). The owner approves it with: seam approve R-7F3K
or with a passkey: https://seamless.example.org/console/access/01K...
```

The second line appears only when a passkey can approve the request there:
passkeys are set up and at least one is enrolled. Asking again while a request
is pending finds that same request (`R-7F3K for example-finance (request) was
already waiting. ...`), and `--reason` then fills in the reason of one a refused
call filed without any (`Your reason was added to it.`) or is not used when the
request already has one (`It already had a reason, so yours was not used.`). It
always files, even right
after the owner denied the agent's last request: a refused call files nothing
after a denial, so this is how the agent asks again once the owner tells it
to. An agent that already holds the
project's lease (or, with read grants on, a live read grant from its project)
is answered with it, and nothing is filed, until 30 minutes before it ends,
when the expiry notices start; from then on asking again files a new approval
(a `refresh` of a lease, or a new read grant request). `--json` prints the
console's answer as received ([JSON output](#json-output)), including `filed`
and `reason`, as the `access_request` tool's are. The console's
refusal is printed as it is: the project is not locked; the project is already
open to this agent until `HH:MM` (a grant: already readable from its project),
so nothing was filed; or the connection has no agent process the daemon could
verify, or the process asking is not an agent's (a shell, a terminal, a
multiplexer such as tmux, or a login process), so nothing was filed - run it
from the agent's own shell.

`--write` (with read grants on, `isolation.requests`) asks to change the
project as well as read it, and files what the agent's home and the project
call for, never a kind the agent picks. From a confidential project it asks
for a grant of another confidential project that reads and writes; the owner
may still approve it read-only:

```text
Requested read and write access to example-payroll for example-hr (R-7F3K; the owner may approve it read-only). The owner approves it with: seam approve R-7F3K
```

From an open project (or the global scope), or for a sealed project from
anywhere, it asks to move the conversation into the project for good. After
the move the agent can no longer write where it works now, so it records what
belongs there first:

```text
Requested a move into example-hr from example-ops (R-7F3K). The owner approves it with: seam approve R-7F3K
Record what belongs in example-ops now: once the move is approved, this agent cannot write there.
```

One request waits per agent and project, whichever kind: asking again finds
it. For the project the agent already works in, a lock's request is filed as
without `--write`, since a lock's approval reads and writes already; without
read grants `--write` changes nothing.

### seam access withdraw {#seam_access_withdraw}

```bash
seam access withdraw [--json] <id>
```

Takes back a request the agent filed and did not mean to, before the owner
decides. A call refused at a locked project or a fence files a request by
itself, and the refusal names it; when the agent never meant to ask, this
takes that request out of the owner's queue. `<id>` is the request's id or its
short id (`R-7F3K`), and the agent runs it from its own shell, as
[`seam access request`](#seam_access_request):

```text
Withdrew R-7F3K for example-finance: the owner is no longer asked.
```

Only the agent that filed a request withdraws it, and only while the request
waits. One the owner already approved or denied, and one that expired, is
refused with what became of it. Another agent's request is refused in the same
words as an id that names none. The request stays on record as withdrawn,
never as denied, so the agent's next refused call for the project files a new
one. `--json` prints the console's answer: `id`, `short_id`, `project`, `kind`
and `status` (`withdrawn`).

An agent tab of a [restricted account](https://thereisnospoon.org/docs/guides/family-fences/#tab-grants)
withdraws with the `access_request` tool's `withdraw` instead, since the
console refuses its account.

### seam approve {#seam_approve}

```bash
seam approve [--access ACCESS] [--for DURATION] [<request>]
seam approve --passkey [--access ACCESS] [--for DURATION] [<request>]
seam approve --watch
```

The owner's terminal path. It needs a terminal on both stdin and stdout and
refuses otherwise (`!` in an agent's session included: it runs the command in
the agent's shell), in one line naming the other ways: an agent asks with
`seam access request <project>`; the owner decides in a terminal of their own,
or with Touch ID or a passkey where one is enrolled. `<request>` is the short id
(`R-7F3K`) or the full id; without one, `seam approve` lists what is waiting
(short id, project, session, warning count, and when each stops waiting),
takes the only request, or asks which one by number or short id. With nothing
waiting it prints `Nothing is waiting: no access request is pending (seam
approve --watch prints each new one).`

A request no longer pending is refused in one line that says what became of
it: `R-7F3K expired at 14:05 without a decision: nothing to decide (the agent
asks again with its next call to example-finance)`, `R-7F3K was denied: ...`,
`R-7F3K is already approved: nothing to decide`.

It then shows the request's facts - the daemon's warnings first, most serious first, each on its
own line behind `!`, then the project with its isolation and access, the
agent the daemon names (`Claude Code 2.1.319`) when it names one, the
asking program with its pid and uid, the session and model, the working
directory, the agent's reason (quoted, and labeled as the agent's own words),
whether this is a first request or a refresh, and until when it waits. The
warnings are indented like the facts, and every value lines up in one column.
Only the warnings are colored, and not with `NO_COLOR` set or `TERM=dumb`.
Every value is printed with control characters escaped, so nothing an agent
wrote can repaint the terminal.

Next it lists the durations the daemon offers by name (`session`, the
default: until the asking session ends, at most `peer_auth.max_lease`; `1h`;
`4h`), and takes a name or the start of one, in any case: `1` is `1h`, `s` is
`session`. The list is not numbered, so a digit always means hours. Enter
takes the default; an answer that names none of them, or more than one, asks
again. `--for` skips the question, and takes only a duration the daemon
offers. Then it says in one line what an approval grants - for a fixed
duration, until what time - and asks:

```text
For how long?
  session  until the session ends, at most 10h (the default)
  1h       for 1 hour
  4h       for 4 hours
Duration [session, 1h, 4h; Enter for session]: 1
If approved: Claude Code 2.1.319 (pid 4242) may read and write example-finance for 1 hour, until 15:05.
Approve R-7F3K? [y/N/d=deny]
```

`y` approves and `d` denies; any other answer prints `Nothing changed.` and
exits 0. Either decision runs [`seamlessd approve`](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_approve)
as the daemon's account, with the account, executable and config the daemon
names in its answer:

```bash
/usr/bin/sudo -k -u _seamless /usr/bin/env SEAMLESS_CONFIG=<config> <seamlessd> approve <id> --for <duration> --digest <facts digest>
/usr/bin/sudo -k -u _seamless /usr/bin/env SEAMLESS_CONFIG=<config> <seamlessd> approve <id> --deny
```

`sudo` and the `env` it runs are named by absolute path, never looked up on
your `PATH`, which can lead through a directory your own processes write
(`~/.local/bin` among them): a planted `sudo` would take your password, a
planted `env` would run as the daemon's account.

Before sudo runs it says what the prompt is for (`sudo asks for your Touch ID
or password next: it commits the approval as _seamless.`), unless the probe
below found that sudo asks for nothing.

`sudo -k` asks for your Touch ID or password every time and leaves no cached
ticket behind; that authentication is the proof, not `seam approve`. The
command runs on your terminal, so the prompt shows there, and `seamlessd`'s
own answer (`Approved R-7F3K: Claude Code 2.1.319 (pid 4242) may read and
write example-finance until 14:53.`) is what you read; when it fails,
`seam approve` says `the approval of R-7F3K did not complete: nothing was
approved (sudo exited with status 1)` and exits 1. The digest is that of the
facts you were shown: when they changed in the meantime, the approval is
refused and you look again.

Before running it, `seam approve` drops sudo's cached ticket and tries
`/usr/bin/sudo -n -u <account> true`, which succeeds only under a sudoers rule that asks
for no authentication. When it does, it warns that the approval proves nothing
while the rule stands - any process running as you could run the same command
unasked - and goes ahead. A rule scoped to `seamlessd` alone is not seen by
that probe.

When the daemon's answer does not say how to reach the terminal path (its
account, executable or config file is unknown), the facts are still shown and
the command points at the request's passkey page instead.

On a client computer (`role: client`), whose relay serves `server_url`'s
socket and forwards to the server, no daemon runs and nothing runs sudo:
`seamlessd approve` is a server command. The socket is checked as on the
server (the relay's account must be the one root pinned, or a system
account), the facts are shown and the questions asked as above, and one line
before `Approve R-7F3K? [y/N/d=deny]` says what `y` and `d` do there. `d`
denies over the relay (`POST /console/access/<id>/deny`), and the server
takes a deny only from your own hands on that computer: a terminal of yours
with no agent above it, through a relay it maps
([Your own decisions through a relay](https://thereisnospoon.org/docs/guides/peer-auth/#your-own-decisions-through-a-relay)).
It refuses any other caller and says why (a relay of an earlier release, an
agent in the chain, a chain that may be cut), and `seam approve` shows that
refusal as it came (`the decision on R-7F3K did not complete: ...`) and exits
1. `y` opens the request's passkey page with the duration you chose, as
`--passkey` does, and approves nothing itself; on a Mac, Touch ID approves
from the agent's dialog instead (never a move, and a grant only read-only).
When the daemon names no passkey page, `y` says so, names Touch ID where it
applies and a terminal on the server, and exits 1. A client whose
`server_url` is not a socket (a key device's address) is refused as before.

A socket `server_url` is a client computer's only when that computer's relay
is set up: its data directory, `/opt/seamless/relay`, is there. Your own
config on a peer_auth server is `role: client` too
([Connect the owner](https://thereisnospoon.org/docs/guides/peer-auth/#connect-the-owner)), on the socket
its daemon serves on that same computer, at the same path; with no relay
there, `seam approve` decides through sudo as above.

`--passkey` opens the request's passkey page (the `page` the daemon names) in
the default browser - `open` on macOS, `xdg-open` on Linux, `rundll32` on
Windows - or prints the address when no browser could be opened. With `--for`
(a duration the daemon offers), the page opens with it selected
(`/console/access/<id>?for=1h`) among the durations it offers; without
`--for`, the first, until the session ends, is selected. A grant that offers
read and write opens with its access chosen only with `--access`: without it
the page asks the access, with the duration selected, so no passkey ever signs
read-only by default (the in-session dialog's passkey link works the same way).
The passkey signs the duration, the access and the facts shown, so its approval
binds all three. A daemon that offers
no passkey approval names no page, and the command says so.

`--watch` polls the pending list every 3 seconds, prints each new request once
(with its warnings and `Claude Code asks; decide it with: seam approve
R-7F3K`), and raises a notification - `osascript` on macOS, titled `Seamless
access request`; a terminal bell elsewhere - whose text names the agent
without its version (`An agent` when the daemon names none), the project and
the command (`Claude Code asks for example-finance: seam approve R-7F3K`),
never the agent's reason. Ctrl-C ends it. It decides nothing; it takes no
request, `--for` or `--passkey`.

It watches the [board conversation](https://thereisnospoon.org/docs/guides/message-board/#conversations-across-a-fence)
requests waiting for you the same way, where the daemon lists them (under
peer_auth, with the board on): each new one is printed once, in the same
columns, with `conversation` and when it stops waiting, then `An agent of
_example_hub, working in example-co-app, asks to talk with a session there;
decide it with: seam approve C-7F3K`, and raises a notification titled
`Seamless conversation request` (`An agent of _example_hub asks to talk into
example-co-vault: seam approve C-7F3K`), never the agent's reason. Its first
line says what it watches: `Watching for access requests and board
conversation requests every 3s (Ctrl-C to stop).`, or, when the daemon lists
no conversations, `Watching for access requests every 3s (Ctrl-C to stop); not
for board conversation requests:` and the daemon's reason.

With read grants on (`isolation.requests`), two more kinds of request come
here. Their facts add what the request carries: `Holds` (every fenced project
the agent holds once approved) and `May write to` (every project it may write
to once approved), and the line that says where content may go, among the
warnings.

- A grant between confidential projects asks `Which access?` before the
  duration: `read-only` (the default, Enter: `content from <project> may be
  copied into <its home and the other projects it may write to>`) or
  `read-write` (that line, and that it may change the project's tasks,
  memories and notes, with everything it holds copied into it). `It asks for:
  read and write` marks a request that asked for write; read-only stays the
  default. `--access read-only|read-write` answers the question, and is
  refused for a request that offers no choice. An approval with `read-write`
  adds `--access read-write` to the `seamlessd approve` command line.
- A move request (`Move request R-7F3K`) says where the agent worked, what it
  read, that it works in the project from now on, and that it can no longer
  write where it was before. It asks no duration (`If approved: Claude Code
  2.1.319 (pid 4242) moves from example-ops into example-hr for good.`),
  unless the project is locked: then the duration is that of its lock, which
  the same approval opens.

`--passkey` opens the page with `--access`'s choice (`?access=read-write`) as
well as `--for`'s. A move is approved here or with a passkey; Touch ID does
not approve one.

A board conversation request (`C-7F3K`, from an agent's
[`board_conversation`](https://thereisnospoon.org/docs/guides/message-board/#conversations-across-a-fence))
is decided here too: `seam approve C-7F3K` shows its facts, lists the live
sessions working in the project to pick from, and then offers its own
durations: `session`, `1h`, `2h` and `4h`, capped by `peer_auth.max_lease` as
above. Enter takes what the agent asked, `2h` unless it asked otherwise, or the
longest the cap leaves when it asked for more. `--for` takes any of the four.
An access request keeps its three, `session`, `1h` and `4h`. It then asks
whether to release what the requester hears into its own home's unit (no
unless you answer yes), and opens it through `sudo` as above
(`seamlessd approve <id> --session <session id> --for <duration> --digest
<facts digest> [--release]`).

Exit status: 0 when a request was approved or denied, when nothing changed,
and when nothing is waiting; 1 on any error, including a request that is no
longer pending (and 2, as everywhere, for a command line it cannot parse).

### seam touchid enroll {#seam_touchid_enroll}

```bash
seam touchid enroll [--app PATH] [--name NAME]
```

Installs the Touch ID approver, Seamless Approve, and enrolls its key. macOS
only, in the owner's own terminal, with `server_url: unix:///path` naming the
`peer_auth` socket; nothing installs or launches the app unless you run this.

A release build of `seam` fetches its own version's
`seamless-approve_<version>_darwin.zip` and checks its SHA-256 against the
release's `checksums.txt`, which must carry the release workflow's Sigstore
signature for that version, as an update's does; a source build passes
`--app` with a local `.app` or zip. Either way the app must pass `codesign
--verify --strict --deep`, be named `com.arctop.seamless.approve`, and chain
to Apple for the same Developer ID team as `seam` itself; a release asset
must also pass Gatekeeper. When `seam` itself is unsigned (a `go install`),
a release asset is held to the team that signed it, and a local build's team
is shown for you to confirm. It is installed at
`~/Applications/Seamless Approve.app`, replacing an existing copy only after
a y/N. A local build given with `--app` is checked first, so a bad one is
refused before anything is asked; if you then keep the installed copy, `seam`
says the `--app` build was not used and enrolls with the installed app.

It then opens the app at once. The app makes the new key, and its window shows
the key's fingerprint and the command that mints a one-time enrollment code for
that key, as the daemon's account, to run in another terminal:

```bash
/usr/bin/sudo -k -u _seamless /usr/bin/env SEAMLESS_CONFIG=<config> <seamlessd> approvers enroll-code touchid --key XXXX-XXXX-XXXX-XXXX
```

Type the code into the app's window and touch the sensor: the app signs with its
new key and registers it, while the first terminal waits for the app to close. A
code enrolls only the key it was minted for. The key
lives in the Secure Enclave, in a keychain group only the signed app can use,
and needs your presence - finger, Apple Watch or login password - for every
approval. `seam touchid enroll` finishes by confirming that the daemon lists
the new key. `--name` labels it (default `Touch ID on <host>`; 1-64 printable
characters, not starting with `-`).

Enrolling the same Mac again replaces its key: the app deletes the earlier key
from the keychain, and that key signs its own retirement, so the daemon removes
its credential in the same transaction that stores the new one, and
`seam touchid enroll` names the key it retired. Only a credential whose own key
signs is retired, so another Mac's Touch ID key and a passkey are never
removed this way. If the earlier key does not sign (its prompt is canceled),
the daemon keeps it, and the app's closing alert gives the
`seamlessd approvers remove` command for it.

On a client computer (`role: client`), `server_url` names the relay's socket
and the key enrolls with the server through it. The daemon's account, its
`seamlessd` and its config are the server's, so the window's command, and the
`seamlessd approvers remove` line for an older key, run in a terminal on the
server (there, or over SSH), not on the client. `seam touchid enroll` and the
app both say so: `seam` opens the app with `--role client` (as `seam mcp-proxy`
does for an approval from the agent's dialog), and the app labels each command
as the server's. An app older than v0.10.4 does not take `--role`: on a
client, `seam touchid enroll` refuses to open one you kept at its y/N and says
to run it again and answer `y`, which replaces it; an approval from the agent's
dialog opens such an app without `--role`, as apps before v0.10.4 were opened,
until it is replaced. Neither looks the server's account up on the
client: the socket's peer is the client's relay, held to the account root
pinned there (the relay's), as `seam approve` holds it on a client.

A computer is a client here only when its relay is set up
(`/opt/seamless/relay` is there), as for `seam approve`. On a peer_auth
server your own `role: client` config dials the daemon's socket on that
computer: there the app is opened with no `--role`, and the commands it
shows run on the same Mac.

Once enrolled, accepting an access request's dialog with Touch ID opens the
app for that request: it reads the request's facts from the daemon itself,
shows them in the Touch ID prompt, and signs over the request and the
duration you chose. A Touch ID approval is accepted on the `peer_auth` socket
only. If you cancel the Touch ID prompt, the agent's waiting call answers at
once that Touch ID was canceled and the request is still pending.

### seam touchid update {#seam_touchid_update}

```bash
seam touchid update [--auto]
```

Replaces Seamless Approve at `~/Applications/Seamless Approve.app` with this
`seam`'s own release of it, and keeps its Touch ID key. It asks nothing and
never enrolls: the key lives in the keychain group of the app's Developer ID
team, which the new app reaches as the old one did, so the daemon sees no
change. macOS only.

It acts only when all of these hold: the app is installed; its version
(`SeamlessVersion` in its `Contents/Info.plist`) is a release older than this
`seam`'s; this `seam` is signed with a Developer ID, and the installed app by
the same team; and Seamless Approve is not open (`pgrep`, before the download
and again just before the swap). It fetches
`seamless-approve_<version>_darwin.zip` and checks it as
[`seam touchid enroll`](#seam_touchid_enroll) checks a release asset. The new
app must also name this `seam`'s version and be signed by the same team; then
it is renamed into place, and the old one is put back if that fails. It never
installs an app where none is, never replaces a newer one, and leaves a local or
development build alone. When it does nothing, it says why.

At a session start, a release build of `seam` on a Mac runs it in the
background as `seam touchid update --auto` when it finds the installed app
older than itself. When the same session start begins a
[client update](https://thereisnospoon.org/docs/updating/#client-computers) instead, the next session's `seam`,
the new one, refreshes the app. `--auto` prints nothing and appends one line
per run to `touchid-update.log` in `~/Library/Caches/seamless`, beside
`touchid-update.lock` and `touchid-update.json`, the record of the last
attempt. After a failure, or a refusal it would only repeat (a `seam` with no
Developer ID, an app of another team), session starts leave that release alone
for 6 hours; a newer `seam`, or running the command yourself, tries at once.
The app being open is not recorded: the next session start tries again. A
build of `seam` from source never runs it at a session start, and neither does
a `seam` whose config sets `update.auto: false` or `update.check: false`.

Exit status: 0 when it updated the app or had nothing to do; 1 when an attempt
failed.

### seam touchid status {#seam_touchid_status}

```bash
seam touchid status
```

Says whether the app is installed and how it is signed, its version beside
this `seam`'s and how the last `seam touchid update` went, whether `server_url`
names the socket, and which Touch ID keys the daemon has enrolled.

## Restricted accounts' proposals

A [restricted local account](https://thereisnospoon.org/docs/guides/peer-auth/#restricted-local-accounts)
(`peer_auth.restricted`) cannot change a constraint, convention, protocol or
stage on its own: each such change waits as a **proposal** on the console's
Held writes screen, out of every briefing, recall and gardener pass, until you promote
it. These commands are yours, over the console's JSON endpoints with the bearer
key; the account has no console, so it cannot run them. A proposal is named by
its full id or a unique prefix of it.

### seam proposals {#seam_proposals}

```bash
seam proposals [--project P] [--json]
```

Lists the proposals waiting for you, newest first: the id, what it changes,
the project and name, "proposed by account <name>", and its age. `--json`
prints `{"proposals": [...]}`, each row as the console sent it. A daemon with
no restricted accounts (and write screening off) keeps no proposals and says
so.

### seam promote {#seam_promote}

```bash
seam promote <proposal>
```

Shows the proposal and the text as an agent would read it, then asks you to
confirm. Yes lands it exactly as written, still labeled "written by account
<name>", and superseding what it replaces when it was proposed that way. It
refuses a write that write screening held (decide that one on the console) and
a proposal whose target changed since it was filed (discard it; the account
writes again). It needs a terminal: run from an agent, with no TTY, it refuses
before reaching the daemon.

### seam proposals discard {#seam_proposals_discard}

```bash
seam proposals discard <proposal>
```

Confirms, then discards the proposal: nothing lands and its text is erased; the
row stays as the record. The same refusals and the same terminal requirement as
`seam promote`.

## Warrants

A warrant is a structured request to run one action of an executor's catalog:
an agent requests it, the owner signs it (or the owner's configuration lets the
action run unsigned), and an executor, a program outside Seamless, verifies it
offline, claims it once and carries it out. It is an optional feature that needs
peer_auth (`features.warrants` and the `warrants:` block in
[Configuration](https://thereisnospoon.org/docs/reference/configuration/)); while it is off these commands say
so and exit 1. The daemon tells who may run which from the account the command
runs as and its session, never from a flag: a requester's commands are refused
to an account `warrants.requesters` does not list, an executor's to one
`warrants.executors` does not.

### seam warrant request {#seam_warrant_request}

```bash
seam warrant request --catalog NAME --action NAME [--params JSON] [--target KEY=VALUE ...]
                     [--object KEY=sha1:HEX ...] [--justification TEXT] [--mission TEXT]
                     [--expires DURATION] [--scope JSON] [--replaces ID] [--session NAME] [--json]
seam warrant request --renews ID [--attach NOTE] [--scope JSON] [--justification TEXT] [--json]
```

Calls `warrant_request`. `--params` is the action's parameters as a JSON object;
`--target` and `--object` give exactly the keys the action declares. `--mission`
is the only self-reported part, and the owner sees it labeled so. It prints the
warrant's id, tier (`automatic` or `signed`), expiry, hash and the owner's
console page. `--replaces` changes a warrant still waiting for the owner: the new
one supersedes it.

`--renews` renews a scope warrant: the newest signed (or expired) warrant of
its chain. The catalog, action, scope, params, target and objects default to
the renewed warrant's; a `--scope` wider than it is filed and flagged to the
owner, and the answer names the widened fields and the renewal's console page.
`--attach` binds a digest note, by the SHA-256 of its body, that the owner reads
before signing. A scope warrant is always signed, never claimed, and lives its
`renewal_period_s` plus the catalog's grace, so `--expires` is refused for one.
A revoked chain is not renewed, and while one renewal waits for the owner a
second is refused: change the waiting one with `--replaces`.

### seam warrant list {#seam_warrant_list}

```bash
seam warrant list [--state STATE] [--limit N] [--json]
seam warrant list --chain ID [--pending] [--json]
```

Calls `warrant_list`: a requester's own warrants, or an executor's, the ones
addressed to it that it may claim or claimed plus the requested ones its
`cleared_for` covers. Each carries its canonical bytes (base64url) and, once
signed, its proof record. A requester also sees the scope warrants of the
actions it is listed for, in projects its session may read. An executor's
requested warrant says `re-check asked` (`recheck_asked_at` in `--json`) while
its page is open in front of the owner and waits for
[fresh prechecks](https://thereisnospoon.org/docs/guides/warrants/#executors).

`--chain` is the validity read of a scope warrant's renewal chain instead, open
to the chain's executor and the requesters listed for its catalog: `valid` (until
`valid_until`), `expired`, `revoked` or `none`, and the chain's newest signed
warrant, whose canonical bytes and proof `--json` prints for verifying
([how](https://thereisnospoon.org/docs/guides/verify-a-warrant/#scope-warrants)). `--pending` adds what became
of the chain's newest request that was never signed and is newer than its
newest signed warrant: `requested`, `declined`, `withdrawn`, `expired`,
`superseded` or `none` (`request`, and `request_id` unless `none`, in
`--json`). Without it the answer is exactly the plain read.

### seam warrant show {#seam_warrant_show}

```bash
seam warrant show <id> [--canonical FILE] [--proof FILE] [--json]
```

One warrant with its receipt and transitions. `--canonical` and `--proof` write
its canonical bytes and its proof record to files, the inputs
[`seam warrant verify`](#seam_warrant_verify) takes.

### seam warrant withdraw {#seam_warrant_withdraw}

```bash
seam warrant withdraw <id> [--session NAME]
```

Withdraws a warrant you requested while it still waits for the owner. Once the
owner signs or declines it, it no longer changes.

### seam warrant wait {#seam_warrant_wait}

```bash
seam warrant wait <id> [--timeout DURATION] [--interval DURATION]
```

Asks for the warrant every `--interval` (10 seconds by default, at least 2) and
exits 0 when its state changes, printing the new one; exits 1 at `--timeout`
(an hour by default). The requester's session is also told once, at its next
prompt or Seamless tool call, when the warrant is signed, declined, executed,
refused, expired or superseded.

### seam warrant claim {#seam_warrant_claim}

```bash
seam warrant claim <id> --hash HASH [--json]
```

An executor's single, final claim, after `seam warrant verify` passed: `--hash`
is the hash it printed. A claim of other bytes, a second claim, an expired
warrant or one that is neither signed nor automatic is refused, and exits 1: do
not act. There is no lease and no reclaim.

### seam warrant receipt {#seam_warrant_receipt}

```bash
seam warrant receipt <id> --outcome executed|refused [--reason CODE] [--detail TEXT] [--ref KEY=VALUE ...]
seam warrant receipt <id> --precheck --flag CODE [--flag CODE ...]
```

An executor's receipt, once, after its claim: `executed`, or `refused` with a
reason code (a verification code, `precondition:<id>`, `object_mismatch`).
`--precheck` posts flags on a requested warrant the executor may see instead,
for the owner to read before signing.

### seam warrant catalog {#seam_warrant_catalog}

```bash
seam warrant catalog <file>
```

Declares or replaces the executor's catalog from a `seamless.warrant-catalog/1`
document. It must name the executor and be one of the catalogs
`warrants.executors` lists for it. A new version supersedes the warrants made
under an older one that the owner has not signed; the same document again
changes nothing.

### seam warrant sign {#seam_warrant_sign}

```bash
seam warrant sign <id> --key FILE [--yes] [--json]
```

The owner's: signs a warrant, or a batch made on the console's
[Warrants](https://thereisnospoon.org/docs/reference/console/#warrants) screen, with an SSH key of your own.
It fetches the canonical bytes from the console (a batch's, and those of every
warrant it lists, each checked against the hash the batch lists), prints every
field read from those very bytes, asks, then runs `ssh-keygen -Y sign -n
seamless-warrant -f FILE` over exactly them and attaches the signature, which
Seamless checks before the warrant is signed. A console page that lied could
not change what you approve here: the fields come from the bytes you sign.

A security key (`sk-ssh-ed25519`, `sk-ecdsa`) must have been made with
`ssh-keygen -O verify-required`, so its signature records your PIN; one without
user verification is refused. With `warrants.ssh_signers` set the key must be one
that file allows; the executor verifies the signature in every case. `--yes`
signs without asking, once the fields are printed. Run it in your own terminal:
the console refuses a process an agent started.

### For executors that cannot link the Go package

An executor verifies each warrant offline, against keys it pinned;
[Verify a warrant (for executors)](https://thereisnospoon.org/docs/guides/verify-a-warrant/) is the
specification. `seam warrant verify` is for an executor that cannot link the Go
package.

### seam warrant verify {#seam_warrant_verify}

```bash
seam warrant verify --audience NAME --catalog FILE [--catalog FILE ...] --canonical FILE
                    [--keys FILE] [--signers FILE] [--proof FILE] [--spent FILE]
                    [--now TIME] [--json]
```

Runs the specification's checks 1 to 10 over one warrant, in order, from files
alone. It loads no config and never contacts a daemon, so it runs on the
executor's host whether or not Seamless is installed there.

- `--audience`: the executor's own name; a warrant for any other is refused.
- `--catalog`: the executor's catalog document. Repeat it for each older version
  the executor still accepts.
- `--keys`: the pinned-keys document
  [`seamlessd approvers export --warrants`](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_approvers)
  printed. Without it, no passkey proof verifies.
- `--signers`: an OpenSSH `allowed_signers` file whose keys may sign in
  namespace `seamless-warrant`. Without it, no SSHSIG proof verifies.
- `--canonical`: the warrant's canonical bytes, raw; `-` reads them from stdin.
- `--proof`: the proof record. Leave it out for an automatic warrant.
- `--spent`: the executor's spent nonces, one per line. Without it the nonce is
  checked against nothing, and the output says so.
- `--now`: the time to judge expiry against, RFC 3339; the clock by default.

On success it prints the warrant's id, catalog, action and hash, who signed it
and what the signature covered, and the nonce with the time to keep it until:

```
ok: warrant 01M9AWR4V00000000000000001 (code-host/create_change for code-host), hash 73bbc8ab...
proof: passkey by WV2S-930V-77KC-HMF4 (example-laptop), over the warrant
nonce: Kq0b..., not spent; record it before acting and keep it until 2026-12-08T23:17:00Z
```

`--json` prints one object instead: `result` (`ok`), `id`, `hash`, `audience`,
`catalog`, `action`, `kind`, `tier`, `nonce`, `keep_nonce_until`,
`nonce_checked`, `expires_at`, and for a signed warrant `proof`, `covers`,
`signer`, `signer_name` and `sign_count` (with `batch` and `batch_hash` for a
batch proof). A refusal prints `{"result": "refused", "code": ..., "detail":
...}`.

It exits 0 when every check passed, 3 when the warrant was refused (the code is
on stderr as `warrant refused: <code>: ...`), 1 when it could not judge the
warrant (a file missing or invalid: a catalog, keys or allowed_signers file it
will not use), and 2 for a bad command line. Act only on 0: then claim the
warrant with the printed hash, record the nonce, and act.

## Observability

### seam status {#seam_status}

```bash
seam status [--json]
```

Server health from the unauthenticated `/healthz` endpoint (status and version),
the configured data directory, then the project count and slugs via
`project_list` - which doubles as proof the static key works. When the daemon's
[update check](https://thereisnospoon.org/docs/updating/#automatic-update-checks) has seen a newer release, an
`update:` line names it and points at `seamlessd update --check` on the daemon's
machine, which knows how that install updates.

**`seam status` exits non-zero if any check failed**, so it works as a scripted
health gate. A partial answer is still printed - if MCP is unavailable it reports
health and names the failure on the projects line - but the command fails rather
than reporting success. The printed lines are its output; the exit code is its
result. Exit 1 means the server had a problem, not that the command line did
(that is exit 2). `--json` prints `/healthz` and `project_list` as one object
under the same rule ([JSON output](#json-output)).

### seam features {#seam_features}

```bash
seam features [--json]
```

Each [optional feature](https://thereisnospoon.org/docs/reference/console/#optional-features), on or off,
as the daemon resolves it: the config file and its environment variables,
then the console's stored override (Settings → Features). That is the state
every gate reads, whatever this computer's own config file says. One line a
feature: its key, `on` or `off`, and its name.

`--json` prints the daemon's `featuresConfig` as one line of JSON, an object
of booleans by key (`{"research":false,...,"tool_rules":true}`), for a
script: an administrator's install of Claude Code's managed settings, for
one, can write the [tool-time rules hook](https://thereisnospoon.org/docs/reference/hooks/#tool-time-rules)
only while `tool_rules` is on. It reads the console's settings, which answer
the owner alone (under [peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/), no restricted
account and no root process). Exit 1 when the daemon cannot be asked,
refuses, or answers without the features (a daemon older than optional
features); exit 2 for a usage error.

### seam sessions {#seam_sessions}

```bash
seam sessions [--status STATUS] [--flagged] [--verdict VERDICT] [--json] [<id>]
seam sessions --transcript <id>
seam sessions --keep-transcript <id>
```

With no positional, lists sessions with name (or short id), project, status, age,
an ambient marker and a flagged session's verdict, under a total/active count.
With an id, prints that session's detail: status, project, its flag, tool calls,
memory writes and reads, the read-after-inject ratio, and findings when present.
Both read the console's JSON endpoint.

`--flagged` lists the [flagged sessions](https://thereisnospoon.org/docs/guides/data/#flagged-transcripts) of
all time (`--verdict good|bad|notable`, one verdict's): each with its verdict
and reason, the transcript file the agent client wrote and whether it is still
there (looked for on this computer; a session from another computer says which),
and whether a copy is kept. `--transcript <id>` writes that session's copy to
stdout, decompressed - the JSONL the client wrote - through the daemon, so it
works under peer_auth, where the daemon's data directory is not yours to read.
It is the owner's alone, and fails rather than end early when the daemon could
not read the copy whole.

`--keep-transcript <id>` keeps a flagged session's transcript now, by hand,
when its end signal never sent it (a crash, a closed terminal) and you would
rather not wait for the agent's next hook to be
[asked for it](https://thereisnospoon.org/docs/guides/data/#flagged-transcripts). With `server_url` naming
an http(s) address the daemon copies the file itself, where it may: with
peer_auth off, for a session that ran on the daemon's own computer. With
`server_url` naming the peer_auth socket the daemon names the path the
session's hooks recorded, and `seam` - your account, on this computer - reads
it, only when it is a regular `*.jsonl` file inside the agent client's own
transcript folder, and sends it over the socket. It prints where to read the
copy, and fails with the reason when none was kept. Like `--transcript` it is
the owner's alone: a restricted account, a relay's caller and a paired device
are refused. A session a restricted account ran is that account's to send,
from its own home, which its next hook does when asked.

`--status` is `active`, `completed`, or `expired`; anything else is a parse
error. The console rejects an unrecognized `?status=` too, so a direct URL cannot
silently list everything either.

### seam fav {#seam_fav}

```bash
seam fav <kind> <id> [--off] [--project SLUG]
```

Stars (or with `--off`, unstars) an item via `favorite_set`. `kind` is one of
`memory`, `note`, `project`, `plan`, `task`, `session`, or `trial`; `id` is the
kind's natural identifier - a memory name, note id or slug, project slug, plan
slug, task id, session id or name, or trial id. `--project` scopes memory-name
and note-slug resolution when the ambient scope is not the right one.

Favorites sort first in the console, can be filtered there, and starred
memories are pinned into every session briefing and rank-boosted in recall. A
plan's star lives on its primary note, so a task-only plan cannot be starred.

### seam project isolation {#seam_project_isolation}

```bash
seam project isolation [--yes] [--json] <slug> [<state>]
```

Shows or sets a project's [isolation](https://thereisnospoon.org/docs/concepts/project-isolation/) state.
`state` is one of `open`, `confidential`, or `sealed`; omit it to print the
current state and its promise line. Unlike most subcommands this one talks to
the console's JSON endpoint rather than an MCP tool - there is deliberately no
tool to change isolation, because tightening detaches family and parent links
and is an owner decision.

**Tightening requires `--yes`.** Without it, the command prints exactly the
consequences the console's confirm panel shows - the family and parent it would
detach from - applies nothing, and exits non-zero, so a script cannot mistake an
unconfirmed tighten for a fence that went up. **Loosening is immediate** and
ignores `--yes`.

With `--json` the console's answer is printed in place of the text, and the exit
status is unchanged: an unconfirmed tighten still exits non-zero.

A project with children refuses to tighten until they are re-parented; the
refusal names them. Promise text is echoed from the server rather than
transcribed here, so the console and the CLI cannot drift apart.

### seam mishaps {#seam_mishaps}

```
seam mishaps [--days N] [--hazard HAZARD] [--impact IMPACT] [--json] [--project SLUG] [--type TYPE]
```

Lists the mishaps agents reported at `session_end`, newest first, under tables
of how many there are of each hazard and each type (each type with its hazard)
and of the memories the reports named. Hazard is how much harm a kind of
mishap can do, read from its type alone: `low`, `moderate`, `high` or
`critical`; `other` and untyped reports are `unrated`
([the console's Mishaps screen](https://thereisnospoon.org/docs/reference/console/#mishaps) says which type
has which). All time unless `--days` narrows it; `--type` keeps one type's
reports (`untyped`: those that named none), `--hazard` one hazard's (`unrated`:
`other` and untyped), `--impact` one impact's (`near-miss`, `minor`, `major`,
`severe`, or `unrated`: the reports no impact review rated yet) and
`--project` one project's (`global`: the global scope's); the filters combine.
Once an impact review rated any listed report, each report's line says its
impact (`-` for one not rated). The hazard and type tables always count every report in the
scope and window; with `--days`, once the reports reach back far enough, the
total and each hazard also say how many the window of the same length before
it held (`(was 4)`). It reads `/console/mishaps?format=json`; `--json` prints
that answer as-is, the reports over time and by project included.
Each memory's line reads `named in 3 reports, surfaced 41 times`: the reports
that named it, and the times it reached agents in the window. All time,
that is the retrieval statistics as of their last rebuild, the count the
memory's console page shows; with `--days`, it is counted from the event log.
A report relayed for a subagent ends with who it is for,
`(cc/quiet-otter, for agent x)`: the name its prefix gave in parentheses before
the colon ([attribution](https://thereisnospoon.org/docs/concepts/sessions/#mishaps)).

### seam mishaps pending {#seam_mishaps_pending}

```
seam mishaps pending [--all] [--json] [--limit N] [--project SLUG] [--since WHEN] [--until TIME]
```

The first step of an impact review (the `seam-mishaps` skill): the mishap
reports not rated yet in a window, oldest first, each with the id a rating
names, and how many the window holds, how many are rated, and a rough count of
the model tokens rating the rest and writing the analysis takes. It also lists
the cause keys earlier ratings used and the actions earlier analyses
suggested, with your decision on each. `--since` takes a span (`24h`, `7d`,
`4w`, `3m`), a date, an RFC 3339 time, `all`, or `last` (since the newest
analysis's window ended: a scheduled run's choice); `--until` ends the window
(now by default). Pass the window the first call answered to every later call
of the same review, so it does not move. `--all` lists rated reports too,
`--limit` caps the list (50 by default, at most 200), and `--project` keeps
one project's reports. It reads `/console/mishaps/pending`; `--json` prints
that answer, with the impact scale and the document formats' vocabulary. Its
`--help` walks through the whole review.

### seam mishaps rate {#seam_mishaps_rate}

```
seam mishaps rate [--file PATH] [--json]
```

Sends ratings from `--file` (`-` reads stdin): a JSON document
`{"session", "model", "ratings": [{"id", "impact", "why", "cause",
"suggestedType"}]}`. Impact is `near-miss`, `minor`, `major` or `severe`;
`why` is one line; `cause` a kebab-case key shared by the reports the same fix
would stop. Every rating is checked and every problem answered at once, and
nothing is written unless all pass. A report rated before is rated again; the
report itself never changes. Prints how many it rated.

### seam mishaps analysis {#seam_mishaps_analysis}

```
seam mishaps analysis [--file PATH] [--json]
```

Saves an analysis from `--file` (`-` reads stdin): the window it read (`since`
and `until` as `pending` answered them, and `project` when scoped), a
`headline`, a `summary`, the recurring `causes`, the suggested `actions` (each
a `trigger`, `memory`, `memory-edit`, `process` or `tooling` action with the
instruction an agent follows to carry it out) and the `memories` verdicts.
The daemon counts the window's reports, impacts and causes from the ratings.
Prints the analysis's id and its console path, the Mishaps screen's
[Insights tab](https://thereisnospoon.org/docs/reference/console/#mishaps).

### seam mishaps action {#seam_mishaps_action}

```
seam mishaps action [--analysis ID] [--json] <KEY> <STATE>
```

Records your decision on an action an analysis suggested: `done`, `dismissed`,
or `open` to undo either, by the action's key, with `--analysis` the analysis
that suggested it. The instruction **Copy for your agent** copies ends with
this command, so the agent that carries an action out marks it done.

### seam usage {#seam_usage}

```bash
seam usage [--json]
```

Activity roll-up from `usage_summary`: active memories broken down by kind, note
count, session and task counts by status, retrieval injections and reads with a
read-after-inject percentage, the most-injected items, the highest-utility
memories by decayed demand, and pending gardener proposals.

### seam usage backfill {#seam_usage_backfill}

```bash
seam usage backfill [--dry-run] [--json]
```

Fills the usage ledger - each session's model tokens by quarter-hour, model and
thread - for your sessions recorded on this computer whose Claude Code
transcript is still here: the sessions from before the ledger existed, those
whose end never harvested them, and those recorded before each subagent's
agent minutes were counted apart (their tokens stay the same; their
[agent time](https://thereisnospoon.org/docs/reference/console/#diary-usage) grows). Each session's rows come
from its whole transcript and the transcripts of the subagents it launched,
read by this command, as you, and sent to the daemon, which opens no file for
it. It works
over any `server_url`: the key over TCP, or the peer_auth socket.

A session's transcript is the one its hooks recorded, read only when it is a
regular `*.jsonl` file inside Claude Code's own transcript folder
(`$CLAUDE_CONFIG_DIR/projects`, else `~/.claude/projects`), else the file
there named after the session's id: that is how sessions from before the daemon
recorded transcript paths are found. A session whose transcript is gone is left
as it is.

Nothing is written for a session that is still live (its own end harvests it),
a Codex session (each `Stop` already credits its rollout's running total), or
one whose ledger already holds exactly what its transcript says, so a second
run writes nothing. A session recorded on another computer is only counted:
run the command there. It is the owner's alone: a restricted account is
refused. `--dry-run` writes nothing and prints what a run would write:

```text
usage backfill on example-host (dry run: nothing written)
  sessions on this computer: 41 (3 more recorded on other computers)
  with a transcript here:    37 (2 missing)
  skipped:                   1 live, 1 Codex
  already filled:            8
  would fill:                29
  model tokens of those:     1200000 before, 5400000 after
  agent minutes of those:    310 before, 1495 after
  would fill cc/3f9a2b1c-5d0e8f7a6b4c3d2e 0 -> 182934 tokens, 0 -> 41 agent minutes
```

`--json` prints every session with what became of it (`written`,
`would_write`, `unchanged`, `active`, `codex`, `missing`, `no_usage`,
`too_many_rows`, `refused`) and its token totals and agent minutes before and
after. A session the
daemon refused, or a daemon that did not answer, makes the command exit 1. The
route it uses is in the [hooks reference](https://thereisnospoon.org/docs/reference/hooks/#usage-backfill).

### seam doctor {#seam_doctor}

```bash
seam doctor
```

Client-side checks, each reported `ok` or `FAIL`, exiting non-zero if any failed:

1. **config** - the file loaded, or `defaults + env` when there is none. A
   `note` line follows when a `seamless.yaml` in the working directory was not
   read, with the `SEAMLESS_CONFIG=` that would use it.
2. **server** - `/healthz` reachable and reporting `ok`.
3. **mcp_tools** - `tools/list` returns the tool count this CLI was built to
   expect, minus the tools of any [optional
   feature](https://thereisnospoon.org/docs/reference/console/#optional-features) that is switched off (the
   line reads `<all> registered, <offered> exposed (research, repo_locks,
   message_board disabled)`), and judged against one more registered tool when the list
   carries `access_request`. A mismatch that feature state does not explain
   means the running daemon is a different build.
   When the feature state cannot be read - the daemon is older than optional
   features, or its settings endpoint did not answer - the check judges the
   plausible range instead and names the reason rather than failing a healthy
   daemon.
4. **projects** - `project_list` answers.
5. **repo_lock_hooks** - only while repo locks are on and the working
   directory's repository declares a lock: `ok` when the checkout runs the
   repo-lock reference-transaction hook, else a `note` saying **hooks off**,
   with the guide that has the hook lines. A note, not a failure: the hooks are
   opt-in.

This is the client-side view. `seamlessd doctor` checks config, database, and
credentials on the server side; they are different commands answering different
questions.

### seam version {#seam_version}

```bash
seam version [--json]
seam -v
seam --version
```

Prints the version of the daemon this CLI is configured to talk to, in the same
form as `seamlessd version`, then this `seam`'s own build when it differs from
the daemon's:

```
seamlessd 0.3.8 (commit 6d664d2, built 2026-07-18T09:12:04Z, release build)
seam 0.3.7 (commit 1f0e2d3, built 2026-07-02T16:40:11Z, release build)
```

A daemon from before the distribution was reported leaves `, release build`
off its line. When the daemon's [update check](https://thereisnospoon.org/docs/updating/#automatic-update-checks)
has seen a newer release, a last line says so:

```
update available: v0.3.9 (seamlessd update --check on the daemon's machine shows how to update)
```

The daemon's line comes from its `/healthz`, because only the daemon can report
what is actually *running*: a daemon nobody restarted still serves its old
version beside newer binaries. `seam` adds its own line because the binaries of
one install do not always move together. A client computer's `seam` follows its
server at a session start ([client computers](https://thereisnospoon.org/docs/updating/#client-computers)),
and a copy the hooks run - your own beside your `seamlessd` under peer_auth,
root's, one on your `PATH` - moves only when that copy is updated. The line is
left out when `seam`'s version, commit and distribution are the daemon's; the
build date is not compared, since each half of a release is built on its own
clock. It describes the `seam` you ran: `seamlessd install-hooks --seam` names
the one the hooks run.

`seam` is stamped as `seamlessd` is: the release pipeline stamps its version,
commit, build date and distribution, and the Makefile all but the distribution.
A build no stamp touched reports what the Go toolchain recorded, as
[`seamlessd version`](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_version) does.

When the daemon cannot be reached, or what answered is not a health answer,
`seam` still prints its own line, labeled as `seam`'s, and the command fails.
`seamlessd version` accepts the same three spellings and answers from the
binary directly, without a running server. `--json` prints the daemon's
`/healthz` answer itself, and nothing of `seam`'s.

## Any MCP tool

### seam call {#seam_call}

```bash
seam call <tool> [<json> | -]
```

Calls one MCP tool by name and prints its result to stdout exactly as the
daemon returned it - a JSON object, ready for `jq`. It dials the way every other
command does: the bearer key (or the [peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/) socket when
`server_url` names one), plus the `X-Seamless-Host` and
`X-Seamless-Agent-Process` headers, so a call an agent runs through its shell is
[bound to that agent's session](#which-session) like its MCP calls. A third,
`X-Seamless-Client: seam-cli`, tells the daemon the call is seam's: it hands
seam no notice or board message, which the agent's own next call shows instead.

```bash
seam call recall '{"query":"lease grace","scope":"notes","limit":50}' | jq -r '.hits[].name'
echo '{"name":"lease-steal-window"}' | seam call memory_read -
seam call session_end '{"findings":"..."}'
```

The arguments are one JSON object, given inline or as `-` to read it from stdin;
none means `{}`. Anything else - an array, a string, `null`, two objects, text
after the object, an empty stdin - is refused before connecting. Numbers travel
as written. Each tool's arguments are in the [MCP tool
reference](https://thereisnospoon.org/docs/reference/mcp/), and `seam call --help` lists the tool names.

A tool error exits 1 with the tool's own message on stderr and nothing on
stdout. A name the daemon does not serve is refused by the daemon - `seam` does
not gate names itself, since a newer daemon may serve tools the CLI predates -
and an [optional feature](https://thereisnospoon.org/docs/reference/console/#optional-features) that is off
serves none of its tools. A missing tool name or a second positional is a usage
error (exit 2): quote the JSON object as one argument.

## MCP bridge and auth helper

```bash
seam mcp-proxy [--config PATH]
seam mcp-headers [--config PATH]
```

These are client-launched helpers, not interactive commands.

- `mcp-proxy` speaks MCP over stdio to its parent and forwards frames to
  Seamless's Streamable HTTP `/api/mcp`, preserving `Mcp-Session-Id` and naming
  the process that launched it in an `X-Seamless-Agent-Process` header - which
  binds an agent's calls to the session its hook opened. The Codex
  installer registers it as Seamless's default policy so the bearer key remains
  in the 0600 Seamless config. Current Codex also supports direct Streamable
  HTTP; the bridge is a key-handling choice, not a Codex transport requirement.
  It rides out a daemon restart: while seamlessd cannot be dialed it retries a
  request for up to 30s, then answers it with a JSON-RPC error. A request that
  may already have reached the daemon is never re-sent - it is answered with an
  error - and the bridge keeps serving either way, since a stdio client does not
  restart a server that exits.
- `mcp-headers` prints the request headers as a JSON object for Claude Code's
  `headersHelper`: the Authorization header, plus this machine's hostname and
  the agent process that launched it (`X-Seamless-Host`,
  `X-Seamless-Agent-Process`). That keeps the key out of `claude mcp add` argv
  and stored client configuration, and binds the agent's calls to its session.

`--config` selects the exact `seamless.yaml` both helpers read. Installers bake
an absolute path into the client registration so it works from every repository.

## Hooks

```bash
seam hook session-start|user-prompt-submit|session-end|stop
seam hook subagent-start|subagent-stop|post-tool-use|permission-request
seam hook session-taint
seam hook-transcript --session-id ID --path PATH [--wanted BYTES] [--named] [--client CLIENT] [--config PATH]
seam hook-usage --session-id ID --path PATH [--owed] [--client CLIENT] [--config PATH]
```

Invoked by Claude Code or Codex, not by hand. Each reads the hook payload from stdin,
forwards it to the matching `/api/hooks/...` endpoint with the bearer key, and
copies the JSON response to stdout - so a `command` hook drives the same server
logic an `http` hook would. Claude Code requires a command hook for SessionStart;
Codex's profile uses command hooks throughout and passes `--client codex` so the
daemon selects its payload adapter.

A few behaviors matter if you are debugging a hook:

- **Failures do not block the session.** A missing config, an unreachable
  daemon, or an unreadable stdin is reported on stderr and exits 0. A daemon
  that cannot be dialed - restarting after an update - is retried first: for up
  to 5s, or 1s on `user-prompt-submit`, `stop` and Codex's `subagent-stop`,
  where losing one to a restart costs a single prompt's recall or a heartbeat
  the next turn repeats. A payload that may already have reached it is never
  sent twice. Whatever the network does - a dial that hangs because the
  server's host drops packets, a daemon that accepts the request and never
  answers - the hook gives up 1s inside the timeout its client gives it: at 4s
  on `user-prompt-submit`, which both clients kill at 5s, and at 9s on every
  other event. An unknown event name or
  present-but-invalid `--client` value is an install/configuration bug and
  exits 1; it never silently becomes Claude Code.
- **`post-tool-use` pre-filters locally.** It fires machine-wide on every
  `Write`/`Edit`, so the CLI drops everything that is not an `ExitPlanMode`
  approval or a write to a file directly under `~/.claude/plans` before loading
  config or touching the network. The daemon re-validates the path anyway. At
  most once every three minutes a session, an ordinary edit sends a
  [usage nudge](https://thereisnospoon.org/docs/reference/hooks/#usage-nudges) instead: the session's id and
  its transcript's path, nothing of the edit, dialed once and given up after
  2s. The interval is kept in one empty file a session under
  `usage-nudge/` in seam's folder of the user cache directory.
- **On the peer_auth socket the hook makes the captures.** With `server_url`
  naming the socket the daemon opens none of the agent's files, so `seam hook`
  reads them and sends what it found beside the payload: the transcript's
  findings, token usage for the
  [usage ledger](https://thereisnospoon.org/docs/reference/storage/#what-lives-only-in-sqlite) (its
  subagents' transcripts beside it included) and model, the plan file, a
  subagent's prompt and report (waiting up to 3s for its final message), and
  the git head. A capture
  the daemon refuses (a locked project the owner has not approved) is named in
  one line on stderr and not retried. When the daemon's answer to a
  [flagged session's](https://thereisnospoon.org/docs/guides/data/#flagged-transcripts) `session-end` (or
  Codex's `stop`) asks for it, or a later answer asks for a pending one whose
  end signal never sent it, the hook starts `seam hook-transcript` to send the
  whole transcript, gzip-compressed, in a request of its own, and returns at
  once. With the Diary on, an answer to a Claude Code `user-prompt-submit`,
  `subagent-start` or `subagent-stop`, or to a usage nudge, may ask for the
  session's usage, and the hook starts `seam hook-usage` the same way; an answer to a `session-start` or `session-end` may ask for the
  [owed usage](https://thereisnospoon.org/docs/reference/hooks/#owed-usage) of a conversation that ended
  without its SessionEnd harvest, and the hook starts `seam hook-usage --owed`.
  On any other `server_url` the payload is forwarded exactly as the client
  wrote it, and no transcript or usage is sent.
- **Every hook names its build, and a session start may start a follow-up.**
  Each request carries this `seam`'s build
  ([`X-Seamless-Build-Seam`](https://thereisnospoon.org/docs/reference/hooks/#build-headers)), and the
  daemon's answer to `session-start` names the daemon's release. After writing
  the reply, `session-start` starts at most one detached process: on a client
  computer whose server runs a newer release, `seamlessd update
  --follow-server X.Y.Z` from beside this `seam`
  ([client computers](https://thereisnospoon.org/docs/updating/#client-computers)); otherwise, on a Mac whose
  Touch ID app is an older release than this `seam`,
  [`seam touchid update --auto`](#seam_touchid_update). A build of `seam` from
  source starts neither, and one that cannot start is a line on stderr.

Install these with `seamlessd install-hooks`. The one exception is
`session-taint`, which no installer wires: an agent guard's own PostToolUse
hook pipes its stdin to it after a tool that read outside text, and the daemon
marks the session for [write screening](https://thereisnospoon.org/docs/guides/write-screening/#the-outside-text-mark).
It retries and gives up like the others (5s, 9s).

`seam hook-transcript` is not wired either, and not run by hand: `seam hook`
starts it, detached from the agent (a session of its own, its standard
streams the null device), to send a flagged session's transcript over the
peer_auth socket, and only there. It gives up after 30 minutes. `--wanted`
sends the file only when it is larger than that many bytes (the copy already
kept). `--named` marks a path the daemon named for a pending session: it is
read only when it is a regular `*.jsonl` file inside the agent client's own
transcript folder, and any other is reported to the daemon unread
([transcript copies](https://thereisnospoon.org/docs/reference/hooks/#transcripts)).

`seam hook-usage` is the same kind of helper, for a live Claude Code
session's usage: `seam hook` starts it, detached, when the daemon's answer to
a prompt, a subagent's start or stop, or a usage nudge asks for it (the Diary
is on, and the daemon's own throttle says the session's usage ledger is due).
It reads the transcript the hook named, the transcripts of the subagents it
launched included, and sends the session's usage ledger rows and run time
over the peer_auth socket, and only there. It gives up after
a minute, and a transcript with no usage in it yet sends nothing
([mid-session usage](https://thereisnospoon.org/docs/reference/hooks/#mid-session-usage)). `--owed` marks a
path the daemon named for a conversation whose usage is
[owed](https://thereisnospoon.org/docs/reference/hooks/#owed-usage): read only when it is a regular `*.jsonl`
file inside the agent client's own transcript folder, and sent with when the
transcript last changed; any other is reported to the daemon unread.
