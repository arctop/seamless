---
title: Tasks & plans
description: The dependency-aware ready queue, lease-based claiming that lets parallel agents divide work, and plans as compositions rather than primitives.
---

Seamless gives coding agents a shared task queue that is dependency-aware and
claimed under leases: a task becomes ready when its `depends_on` blockers
finish, `tasks_claim` takes it atomically so two parallel agents never work the
same task, and a crashed agent's lease expires instead of stranding the work.
A plan is deliberately not a primitive - it is a composition of a narrative
note and step tasks keyed by `plan:<slug>`.

Tasks are how agents hand work to each other. Plans are how a design survives the
agent that wrote it.

Not everything that blocks work belongs in the queue. A task is work someone
here can claim and finish; a state of the world you wait on - a PR awaiting
maintainer review, hardware in the mail - is a [`stage` memory](/concepts/memory/)
instead, which pins into the briefing while it gates rather than sitting in the
ready queue as forever-claimable work. When the wait holds back particular
steps, give those steps a [gate](#gates) instead: they then leave the ready
queue until a person clears it.

## The ready queue

A task is **ready** when it has no unfinished blocker and no open
[gate](#gates). `tasks_ready` returns exactly those, so an agent asking "what
can I do now?" never reasons about the dependency graph itself - it asks, and
gets an actionable list.

`depends_on` names the tasks that must finish first. Either `done` or `dropped`
unblocks a dependent: work that was abandoned deliberately should not wedge the
queue forever. Cycles are rejected at creation, not discovered at scheduling
time.

## Gates: work that waits on people {#gates}

Some steps cannot go ahead until a person acts, or something happens outside
Seamless: the owner signs off, a reviewer approves a design, a security sitting runs
a drill, hardware arrives. Agents cannot clear those, so a step that waits on
one should not read as ready. A **gate** says so, in two forms:

- **A step's own gate.** `gate_who` names who must act (`owner`,
  `reviewer:<name>`, `sitting:<name>`, `hardware`, `sealed:<project>`, or free
  text) and `gate_what` what must happen, each one line; `gate_decision` (the
  open question the person answers) and `gate_ready_when` are optional. While the
  gate is open the step is not ready and cannot be claimed.
- **A gate task** (`kind: gate`). One gate that holds many steps: the steps
  that wait on it depend on it through `depends_on`, as on any blocker. A gate
  task is never ready and never claimed; its `gate_who` and `gate_what` describe
  the gate.

When the person has acted, an agent clears the gate with `tasks_update
gate_clear=true`, optionally with `gate_note` (what they decided). The gate
keeps who, what and the clearance - when, by which session, the note. A step
keeps its status, so an open step becomes ready the moment nothing else holds
it; a gate task closes as `done`, which unblocks every step behind it.

A step can gain a gate while an agent holds it - the agent reached a point
only the owner can decide. Clearing that gate passes the holder's claim, the
one update another session may make to a held task: the gate waits on a
person, not on the holder, so whoever records the decision should not wait for
the agent's lease to lapse. The call may carry `gate_note` and nothing else;
the claim, the lease and the status stay as they were, and the holder is told
once, at its next tool call, prompt or session start, that the gate was
cleared and to read the task (never the note itself). Clearing its own gate
tells it nothing. The console's **Send answer** and **Mark as handled** pass the
claim the same way. So an agent whose held step needs a person gates the step and keeps its
claim, rather than releasing it and leaving the question in the body; the
`tasks_update` that opens the gate answers with the wait to run
(`next`):
[`seam task wait <id> --until gate-cleared,notice`](/reference/cli-seam/#seam_task_wait)
in its background mode, which re-invokes it when the gate clears or any other
notice reaches it. It then reads the `gate_note` with `tasks_list id=<id>` and
claims the step again.

Work that should wait for a date or an event is parked the same way: a gate
whose `gate_ready_when` says when, rather than a "later" in the title. An open,
ready step nobody touches for `gardener.stale_task_days` is one the gardener
[proposes to settle](/concepts/gardener/#what-it-looks-for); a gated one is not.

`tasks_ready` lists the work that waits on people apart from the ready queue,
and only when there is some: `gated` holds the steps whose own gate is open or
that an open gate blocks, and `gates` the gate tasks, ordered by who must act -
the people's queue, which an orchestrator can show the owner as one list. Both
come without bodies; `tasks_list id=<id>` loads one. Two filters narrow the
answer:

| Call | Answers |
|---|---|
| `tasks_ready agent=true` | Only `ready`, with the other groups' sizes under `omitted` - the queue a fan-out dispatches from |
| `tasks_ready who=owner` | Only the `gates` and `gated` tasks waiting on the owner; `who=reviewer` matches every `reviewer:<name>` |

A task without a gate reads and behaves exactly as before.

## A task's body keeps its history {#body-history}

A task's body holds what the work is: its acceptance criteria, then the notes
and findings agents add as they go. `tasks_update` changes it in one of two
ways:

- **`body` replaces the whole body.** Use it to rewrite the text.
- **`body_append` adds a line at the end** and keeps everything already
  there: a blank line, the UTC minute, ` -- ` and the text, the same line
  `notes_append` adds to a note. Two agents that append at once both land,
  because each line is added inside the update's own transaction.

One call takes one or the other: `body` and `body_append` together are
refused.

The body a change replaces is kept as a revision: when, by which session, and
whether the change was a replacement or an append. So a body wiped by mistake
can be read back and restored:

| Call | Answers |
|---|---|
| `tasks_list id=<id>` | The task, exactly as before |
| `tasks_list id=<id> body_revisions=true` | The task, plus `body_revisions`: its earlier bodies, newest first |

A status, title, gate, dependency or project change keeps no revision, and
neither does replacing an empty body. A task keeps its newest 20 revisions.
Past that, the oldest revision an append made goes first, since the body
after it still holds its text, then the oldest replaced one; the newest is
always kept.

A revision is as visible as its task, and no more. It is read only where the
task's own body is read, behind the same isolation fences and locks, and it
moves with its task to another project.

## Claiming: the part that makes parallelism safe

Two agents that both call `tasks_ready` see the same task. Both will try to take
it. Exactly one wins:

<figure class="doc-figure" data-tone="ok" aria-labelledby="claim-race-caption">
  <span class="figure-kicker">Atomic claim race</span>
  <div class="flow-split">
    <section class="flow-lane">
      <div class="flow-lane-head">Agent A</div>
      <div class="flow-node"><span class="flow-step">tasks_claim 01K…</span><strong>Claim wins</strong><small><code>ready → in_progress</code><br>lease expires at now + 900s</small></div>
      <div class="flow-node success"><span class="flow-step">while working</span><strong>Heartbeat or finish</strong><small>Re-claim refreshes the lease; release, close, or session end frees it.</small></div>
    </section>
    <section class="flow-lane">
      <div class="flow-lane-head">Agent B</div>
      <div class="flow-node error"><span class="flow-step">tasks_claim 01K…</span><strong>Claim is refused</strong><small>Error names Agent A as the live holder.</small></div>
      <div class="flow-node"><span class="flow-step">next action</span><strong>Take another ready task</strong><small>If A crashes, the expired lease makes this task reclaimable by id.</small></div>
    </section>
  </div>
  <figcaption id="claim-race-caption"><strong>Both agents may see the same ready row; only one can own it.</strong> The loser pivots without duplicating work.</figcaption>
</figure>

Four rules carry the whole model:

1. **Claiming is atomic.** The loser gets an error naming the holder, not a
   corrupted second claim.
2. **Re-claiming refreshes the lease.** That is the heartbeat for long work - an
   agent still working keeps its claim by claiming again.
3. **An expired lease is reclaimable - but it does not re-queue itself.** See
   the two clocks below. This is the subtlety most likely to bite you.
4. **Closing frees it.** `tasks_release`, `tasks_update` to `done`/`dropped`, or
   `session_end` (which releases all of a session's claims).

An agent that hands a task to another and needs to know when it moves does not
have to poll by hand: `seam task wait <id>` exits when the task is done,
dropped, gated, released or its lease lapses, or a notice waits for the
waiting agent itself (`--until` picks the states), and is made for an agent's
background mode ([details](/reference/cli-seam/#seam_task_wait)).

([Lease-based task claiming](/concepts/lease-based-task-claiming/) defines the
primitive on its own; the
[two-agents scenario](/scenarios/task-collision/) shows a live claim collision.)

### The two clocks

When an agent dies holding a task, two different timers matter, and conflating
them is how a fleet quietly stalls.

| | Lease expiry | Session reaper |
|---|---|---|
| Controls | `lease_seconds` (default 900, at most 14400) | `gardener.session_idle_minutes` (default 45), counted only once none of the session's claims is live |
| Enforced | Lazily, inside `tasks_claim` | By the gardener's periodic pass |
| Effect | The task becomes **stealable by id** | The task's status returns to `open` |
| Visible in `tasks_ready`? | **No** | **Yes** |

`tasks_ready` returns tasks whose status is `open`. A task with an expired lease
is still `in_progress`, so it is **invisible to the queue** - an agent polling
`tasks_ready` will never see it, even though a `tasks_claim` on that specific id
would now succeed.

What actually puts it back in the queue is the reaper: it expires the dead
agent's idle session and releases its claims, flipping the task back to `open`.
The clocks run in that order: a live claim keeps its session
[live](/concepts/sessions/#liveness), so the reaper never ends a session while
one of its leases runs, and ends it on its first pass after the last lease
lapses and the session has been quiet past `session_idle_minutes`. The holder
is told once, on its next call or prompt, of each claim it lost that way, to
another session's claim, or to the owner's release.

Two consequences worth internalizing:

- The lease is not the recovery mechanism; the reaper is. The lease only decides
  whether a claim *can* be taken.
- **The reaper runs on the gardener's schedule**, once every
  `gardener.interval_minutes`, whether or not `gardener.enabled` is on: that key
  turns off the gardener's suggestions, never task recovery.

A lease is **not a lock on the files**. Nothing physically stops an agent from
working on a task it did not claim. It is a coordination signal between
cooperating agents - the point is that well-behaved agents do not collide, not
that misbehaving ones cannot.

## Plans are a composition, not a primitive

There is no `plan` object in Seamless. A plan is everything keyed by
`plan:<slug>`:

| Piece | How | Why |
|---|---|---|
| **Narrative** | A note tagged `plan:<slug>` | The design and the reasoning behind it |
| **Supporting context** | More notes, same tag | The research that informed it |
| **Steps** | Tasks created with `plan=<slug>` | The work, with dependencies |
| **Progress** | The steps' statuses | Rolled into the briefing automatically |

This composition is the reason a plan survives its author. The next agent
inherits not just a checklist but *why* the checklist looks like that - which is
the thing that usually evaporates between sessions.

**Plan steps are excluded from the default queue.** `tasks_ready` and
`tasks_list` skip them, so a twelve-step plan does not bury the handful of tasks
that are genuinely loose work. Pass `plan=<slug>` to either tool to see that
plan's steps instead.

The briefing surfaces each active plan as one rolled-up row of its Plans
section:

```text
Plans:
- marketing -- 2/3 done, 1 claimable, 0 in flight
(steps: tasks_ready plan=<slug>; claim: tasks_claim id=<task id>; attach work via the plan:<slug> tag)
```

That is enough for an agent to decide whether to pick something up, without
spending briefing budget listing every step. A plan with open [gates](#gates)
says how many wait on people - `- launch -- 3/9 done, 1 claimable, 0 in flight,
2 gates waiting on people` - and `claimable` never counts a gated step.

## Claude Code plan mode feeds this automatically

You do not have to build the composition by hand. Claude Code's plan mode is
captured:

- Saving a plan file upserts a `cc-plan-<basename>` note, tagged with its status
  (`plan-status:draft|presented|approved|abandoned|shipped|merged`).
- Planning subagents are cached as `cc-agent-<id>` notes in the same composition.
- Approving the plan creates the tracking task.
- Unapproved captures appear in the briefing's Plans section as
  `awaiting approval` rows, so a plan that was designed and then forgotten is
  visible rather than lost.

See the [tasks reference](/reference/mcp/tasks/) for the tool surface.
