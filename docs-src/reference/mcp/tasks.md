---
title: Tasks
description: The six task tools - the dependency-aware ready queue and lease-based claiming that lets parallel agents divide work safely.
generate: mcp-tools
tools:
  - tasks_add
  - tasks_update
  - tasks_ready
  - tasks_list
  - tasks_claim
  - tasks_release
---

Tasks are how agents hand work to each other. A task is **ready** when it has no
unfinished blocker and no open gate; `tasks_ready` returns exactly those, so an
agent asking "what can I do now?" never has to reason about the dependency graph
itself.

## How claiming works

Claiming is the concurrency control. Two agents that both see the same ready task
will both try to take it, and exactly one wins:

1. `tasks_claim` atomically moves a ready task to `in_progress` and stamps a
   lease: 900 seconds by default, and `lease_seconds` may ask for up to 14400
   (four hours). A longer lease is refused, and the refusal names the ceiling.
   The loser gets an error naming the holder.
2. Re-claiming a task you already hold **refreshes** the lease - that is the
   heartbeat for long work. While its lease is live, a claim also keeps its
   session live: the idle reaper does not end a session that holds one, however
   long its work goes quiet (see [Liveness](/concepts/sessions/#liveness)).
3. An **expired** lease is reclaimable *by id* - but the task stays
   `in_progress`, so `tasks_ready` does not show it. Only releasing it (by hand,
   or by the gardener's session reaper expiring the holder's session once none
   of its claims is live) sets the status back to `open` and returns it to the
   queue. See [the two clocks](/concepts/tasks-and-plans/).
4. `tasks_release`, closing the task (`tasks_update` to `done`/`dropped`), or
   `session_end` frees the claim.
5. A session that **loses** a claim it held - another session claims the task
   after its lease lapsed, the owner releases it, or the reaper releases it from
   the idle session after the lease lapsed - is told once. Its next tool result
   carries a `Claim lost:` notice as an extra text item after the answer: the
   task, when, the session that took it when this one may see that session
   (`another session` otherwise), and what to do. Through the hooks the same
   notice can lead the next prompt or session-start injection instead;
   whichever comes first carries it. A call from the `seam` CLI, which prints
   only the answer, never carries one.

A lease is not a lock on the files - it is a coordination signal between
cooperating agents. Nothing stops a determined agent from working on a task it
did not claim; the point is that well-behaved agents do not collide.

## Plan steps are not queue items

A task created with `plan=<slug>` is a **step of a plan**, and is excluded from
the default `tasks_ready` and `tasks_list`. That keeps a twelve-step plan from
burying the handful of tasks that are actually loose work. Pass `plan=<slug>` to
either tool to see that plan's steps instead.

`tasks_list` lists; it does not search. A `query` holding exactly one task id
is read as `id=<that id>`: the direct lookup, which ignores project, status and
plan. Any other `query` is refused with a pointer to `recall query=<text>
scope=tasks`.

## Gates

A task that waits on a person, or on an event outside Seamless, carries a gate
([Tasks & plans](/concepts/tasks-and-plans/#gates) explains the two forms):

- `tasks_add` and `tasks_update` take `gate_who` and `gate_what` (both, one line
  each; `gate_who` at most 100 characters, the others 500), plus the optional
  `gate_decision` and `gate_ready_when`, and `kind`: `step` (the default) or
  `gate`. A task of kind `gate` must carry a gate. On `tasks_update`, setting any
  `gate_*` field (re)opens the gate as it then reads, keeping the fields the
  call does not name; setting `gate_who` and `gate_what` to empty strings
  removes a step's gate without clearing it.
- `tasks_update gate_clear=true` clears an open gate, with an optional
  `gate_note`. It records when, the acting session (`cleared_by`) and the note.
  A step keeps its status; a task of kind `gate` closes as `done` (a
  `gate_clear` that also asks for another status is refused). Reopening a
  cleared gate task opens its gate again.
- Clearing a step's gate passes the holder's claim. A step another live
  session holds refuses every other update, but a call whose only change is
  `gate_clear` (with `gate_note`) clears it anyway, because the gate waits on a
  person, not on the holder: the reviewer who signs off should not have to
  wait for the agent's lease to lapse. The claim, the lease and the status stay
  as they were, and the holder is told once, as a lost claim is (below): its
  next tool result, prompt or session start carries `Gate cleared: the gate on
  task <id> in project <p> was cleared at <clock>. Read it with tasks_list
  id=<id>.` - never the note, which `tasks_list` shows it. The holder's own
  clear tells no one. A `gate_clear` that also changes anything else - the
  status, the text, the blockers, the gate's own lines - is held to the claim
  like any other update. The console's **Send answer** and **Mark as handled**
  follow the same rule: they are offered on a held step whose gate is open, and
  nowhere else a live claim holds the task.
- Every task answer carries the gate as `gate` - `who`, `what`, `open`, the
  optional lines, and once cleared `cleared_at`, `cleared_by` and `note` - and
  a gate task says `"kind": "gate"`. A task without a gate carries neither key.
- `tasks_ready` adds `gated` (steps whose own gate is open, or that an open
  gate blocks) and `gates` (gate tasks open or in progress, ordered by who) to
  its answer when either holds anything. Their entries come without `body`, and
  each lists its unfinished blockers; a blocker that is a gate carries its
  `kind` and `gate`. `agent=true` answers `ready` alone with `omitted: {blocked,
  gated, gates}` counts; `who=<who>` answers only the `gates` and `gated` tasks
  waiting on that person (case-insensitive; `reviewer` matches `reviewer:dana`).
  The two filters cannot be combined, and a blank `who` is refused.
- The `task.transition` record of a call that set, cleared or removed a gate
  carries `gate: set|cleared|removed`, and of one that changed the kind,
  `kind`.

A caller outside a confidential project that writes one of its tasks gets no
gate back, like the rest of the task's content, and a `task gated` claim
refusal names no one.

## Changing a task's blockers

`tasks_update` edits an existing task's schedule: `add_depends_on` adds blockers
(each must exist and must not create a cycle) and `remove_depends_on` removes
them, so a blocker that turned out to be the wrong task is dropped without
re-creating the task under a new id - its dependents, and every note that cites
it, keep the id they have. Removing a task's last unfinished blocker makes it
ready. One call may not both add and remove the same id.

The answer lists the ids it removed under `removed_depends_on`. An id that is
not one of the task's blockers - another task, or no task at all - changes
nothing and is listed under `not_depends_on`; a call whose only ask was such
removals writes nothing, not even the task's `updated_at`. A removal is recorded
in the task's history as a `task.transition` event under the acting session,
with `removed_depends_on` beside `to` and `from` - every `tasks_update` event
carries `from`, the status before the call, so an edit reads as an edit rather
than a status move - and it never changes the task's `updated_account`. It is behind the
same claim lock as every other update.

A blocker the caller may not reach - under `peer_auth`, a task in a project the
connection does not reach, the rule `add_depends_on` applies - is not one it can
remove, and is listed under `not_depends_on` exactly as an id that names nothing
would be. A caller that may write the task but not read it (outside a
confidential project) may remove its blockers, but its answer is withheld like
any other, with neither list: which ids were blockers is that project's
dependency graph.

## Results and refusal modes

Every successful task mutation returns the resulting task row, including its id,
status, dependency state, claim holder, and lease fields when present.

No task answer names a task its caller may not read: one in a confidential
project, read from a session bound elsewhere, or in a locked project without a
lease. Where such a task blocks another, `tasks_ready` lists the blocker as
`{"withheld": "..."}` in its place, so the count stays true; `depends_on` lists
only the ids the caller may read, and `depends_on_withheld` counts the rest; and
the claim's "task blocked" refusal names the readable blockers and counts the
others. With nothing isolated or locked, every answer reads as it always has.

The owner's own connection at a locked project it holds no lease on is told
which one: the withheld entry reads `a task in locked project acme-finance
blocks this one: <remedy>`, and the claim refusal names the project, with a
`Remedy:` line. Every other caller, and every blocker an isolation fence alone
withholds, gets the generic words.

| Call | Refuses when |
|---|---|
| `tasks_add` | A blocker is missing, the new dependency would create a cycle, or the gate breaks the [gate rules](#gates) |
| `tasks_update` | Nothing was supplied to change, a new dependency is invalid, one id is both added and removed, a `commits` entry is not a full commit id, the gate would break the [gate rules](#gates), one call both edits and clears the gate, `gate_clear` finds no open gate, `gate_note` comes without `gate_clear`, or another live session holds the task (unless the call only clears a step's gate: [Gates](#gates)); with `isolation.requests` on, a [receipt](#receipts) that breaks its rule |
| `tasks_claim` | The task is blocked, gated (a gate task, or a step whose own gate is open: `task gated`, naming who and what), closed, or held by another live claimant; each error names the actual cause. Also `lease_seconds` that is not positive, or above the 14400-second ceiling (the refusal names it) |
| `tasks_release` | The acting session is not the holder; force release exists only on the owner console/CLI surface |

An expired claim is not reported as live. Claiming that task by id succeeds at
the exact lease boundary, even while its status remains `in_progress`.

## Commit records

On a server that records commits (`commits.record`, off by default),
`tasks_update` also takes `commits`: the full ids of the commits that did the
task's work, recorded on the task in the same transaction as the rest of the
call and behind the same claim lock. Off, the argument does not exist. See
[Feeding a security monitor](/guides/security-monitor/#recording-commits).

## Receipts

With `isolation.requests` on, a conversation the owner has
[moved](/concepts/project-isolation/#moves) into another project can no longer
write where it worked before, so a task its pre-move session claimed there
would stay in progress for good. A **receipt** closes it: `tasks_update` with
`status` `done` or `dropped` on a task whose claim, live or lapsed, that
pre-move session still holds. It may name one `reference`, an item in the new
home written `<project>:<id>` (a memory, note, task, trial or session there),
and nothing else: a title, body, project, dependency, kind, gate or commit is
refused with the rule, and so is a reference that names no item in the home. It sets the
status alone, as that pre-move session, and releases the claim. The task's
`task.transition` record carries `receipt` and `reference` beside `to` and
`from`, and the answer carries `receipt: true`. A conversation whose home is
sealed sends none. Off, the argument does not exist. See
[Project isolation](/concepts/project-isolation/#receipts).
