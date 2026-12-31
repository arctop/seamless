---
title: Lab, gardener & usage
description: Research trials, the gardener (propose-only unless you opt in), the usage summary, and favorites - the eight tools for keeping the store honest.
generate: mcp-tools
tools:
  - lab_open
  - trial_record
  - trial_query
  - gardener_proposals
  - gardener_propose
  - gardener_apply
  - usage_summary
  - favorite_set
---

## The research lab

A lab is a shared workspace for a systematic investigation: a hypothesis, a
series of trials, and what each one actually did. `lab_open` binds a lab to the
connection, so `trial_record` inherits it the way memory inherits a session's
project, for as long as it is the only lab opened there. `trial_query` reads the
trials back: `total` counts every match, `more` says how many the list leaves
out, and `brief=true` answers a long history without its prose.

Both also answer the question an experiment starts with, whether it was already
tried or decided. `trial_query about=` and `lab_open` return `prior`: matching
decisions, trials of this lab and the others, memories, notes, tasks and session
findings ([Check what is known first](/guides/research-trials/#prior-work)). A
check that could not run says `unavailable` rather than answering that nothing
is known.

The point is **parallel agents collaborating on one investigation**. Several
agents chasing the same bug can open the same lab, record what they tried, and
see each other's dead ends instead of re-walking them. When the investigation
resolves, distill the finding into a memory - the lab is the working record, not
the conclusion.

## The gardener proposes; you decide who acts

The gardener runs periodically over the store looking for drift. Every pass it
makes ends in a **proposal row for you to review** - it never rewrites your
knowledge behind your back. That is the contract, and it is why the tool
surface has both `gardener_proposals` (read them) and `gardener_apply` (act on
one) instead of a single "tidy up" button.

Two switches, both yours, say who may act on a proposal
([The gardener](/concepts/gardener/#propose-only-unless-you-opt-in)).
`gardener.agents_may_apply` is on by default; turned off, `gardener_apply`
refuses an agent's apply, dismiss and hide, and `gardener_proposals` says so.
`gardener.auto_apply` is empty by default; it may name any of `memory_wanted`,
`tool_error`, `abandon_plan` and `ship_plan` - kinds that only open a task or
retag a plan note, each undoable from the console - and a pass then applies a
new proposal of a named kind by itself, recorded as `auto`.

Its passes. Each is computed; none asks a model:

| Pass | What it looks for |
|---|---|
| dedup | Two memories that say the same thing, above `gardener.dedup_threshold` similarity. Proposes a **merge**: one is kept, the other superseded and pointed at it. |
| staleness | Memories untouched for `gardener.staleness_days`. Proposes an **archive**: marked invalid, still readable. |
| stale-stage | A `stage` memory whose gate is done, missing, or unparseable, unchanged for `gardener.stale_stage_days`. Proposes an **archive**. |
| dead-weight | A memory briefings keep injecting with zero recall hits, prompt matches, or reads. Proposes an **archive**. |
| stale-plan | A captured plan still unapproved after `gardener.stale_plan_days`. Proposes settling it: **ship_plan** when commits show the work landed, **merge_plans** when another composition holds its steps, **abandon_plan** otherwise. |
| stale-copy | A memory with a [provenance stamp](/concepts/project-isolation/#provenance-stamps) whose cited source in another project changed after the memory was written. Proposes an **archive**. |
| memory-wanted | The same recall query missing across sessions. Proposes a **memory_wanted**: applying opens a task to write the knowledge agents keep searching for. |
| tool-error | The same normalized tool or hook error recurring (tool errors across 2+ sessions). Proposes a **tool_error**: applying opens an investigation task with the observed evidence. |
| copy-relocate | A stamped memory whose stamps and source references all name one other project. Proposes a **relocate** into that project. |
| stalled-plan | A composed plan nothing moved in for `gardener.stalled_plan_days`: open steps none claimed, starred or waiting on people, or a plan note with no steps. Proposes a **settle_plan**: applying drops the open steps, or marks the empty plan's note abandoned. At most three a run. |
| stale-task | An open, ready step untouched for `gardener.stale_task_days`. Proposes a **stale_task**: applying drops it, or marks it done when commits recorded on the task or a mapped repository's commit subjects name it. At most five a run. |

Two kinds have no pass any more: a **digest** note and an **add_trigger** (one
`warn` trigger for a memory). One an older release filed can still be listed,
applied, dismissed and hidden.

A `stale_task` or `settle_plan` whose task or plan was claimed, touched, starred
or closed since it was raised is moot: `gardener_apply` settles it as dismissed
and says why under `settled`. Each applied close adds one line to the task's
body naming the proposal, and Undo on the console reopens it. So is an
`add_trigger` whose memory gained a trigger by another route. An agent's apply
of an `add_trigger`, a `rekind`, a `reproject` or a `relocate` lets an owner
confirmation of the memory lapse, as any change does, and its answer says so
(`confirmation_lapsed`). With write screening and tool-time rules both on, a
`rekind`, `reproject` or `relocate` of a memory with a refuse trigger is held
for the owner instead (`trigger.refuse`), and the proposal waits. While
tool-time rules are off, an `add_trigger` apply is refused and the proposal
waits.

Constraints and pinned stages are never age-filtered or staleness-archived. A
constraint does not become less true by sitting still.

`gardener_propose` is how an agent asks for a cleanup: it files exact
operations as the same reviewable proposals. The agent reads the memories first
(`recall`, `memory_read`), then sends the operations, naming each memory by its
id or by its name:

| Operation | Takes | Files |
|---|---|---|
| `merge` | `keep`, `drop` | a **merge**: `drop` is superseded by `keep`, which stays as it is |
| `archive` | `target` | an **archive** |
| `reproject` | `target`, `to` | a **reproject** to a project that already exists |
| `rekind` | `target`, `kind` | a **rekind**, in place |
| `consolidate` | `sources` (two or more), `name`, `kind`, `description`, `body` | a **consolidate**: one new memory, whose body the agent writes, supersedes every source |
| `split` | `source`, `children` (two or more), `shared`, `assignments` | a **split** setup plus one **reproject** per assignment, reviewed as plan `split-<source>` |

```json
{"request": "tidy the deploy memories",
 "ops": [{"op": "merge", "keep": "deploy-runbook", "drop": "deploy-steps-old",
          "reason": "the runbook has every step"},
         {"op": "archive", "target": "port-8080-note",
          "reason": "the service moved to 8081"}]}
```

It calls no model and needs no provider. A call is all or nothing: when one
operation is refused - an unknown memory, a project the session may not reach,
two operations that contradict each other - the answer names every refused
operation and why, and nothing is filed. An operation whose proposal already
waits, or was decided before, files nothing and is listed under `skipped`, so
repeating a call is safe. A move is decided for its destination only: after a
dismissed move to one project, a move to another may be filed, one at a time.
Every proposal it files names the session that filed it (`proposed_by`).

A name is looked up in `project` (the session's project when omitted) and then
in the global scope; a split's assignments are looked up in its source. The
session must be able to read and write each memory where it sits, and to write
into a move's destination: a project it may not reach is refused by that
project's own rule. An operation that would write a memory of a name that is
taken is refused, whether another operation of the call, a waiting
consolidation or a memory of that project has it; for a destination the session
may write but not read, a taken name is reported to the owner when the move is
applied instead. Every operation but `split` takes an optional `reason`, one
line for you to read on the proposal, and `request` says in one line what the
whole call is for.

## Splits are a different thing

Moving a memory into a project that does not exist yet is not a reproject - it is
a split, and `gardener_propose` files it as one operation, `split`: the children,
the shared parent, and where each memory goes. Splitting one project into new
children creates those projects and a shared parent, so it is planned as a unit
rather than as a pile of individual moves.

A project is split once. A split that assigned only some of its source's
memories says how many it left, and the same split filed again, with the same
children and shared parent, adds the moves that were missing. One with other
projects is refused, as is a split that was dismissed: the memories can then be
moved with `reproject`, into projects `project_create` makes. A split is also
refused when it could not link its projects: a child that is retired, isolated
or already has another parent, a shared parent that sits under one of the
children, or a shared slug that is the name of a fenced family.

## usage_summary

`usage_summary` reports what the store actually contains and what retrieval has
been doing: memory counts, retrieval statistics including the highest-utility
memories by decayed demand, events by kind. It answers "is
this thing working, and on how much?" - the same question the console's Knowledge
sky answers, for an agent that cannot open a browser.

## favorite_set

`favorite_set` stars or unstars an item - a memory, note, project, plan, task,
session, or trial. A starred memory keeps a pinned place in its project's
briefings, inside its own section: a starred constraint or convention heads
that section, any other starred memory heads the Memories list, and no trim or
budget drops it. It also gets a mild recall rank boost; in the console, favorites
carry a star, sort first, and can be filtered. For memories and notes the flag
lives in the file's frontmatter (`favorite: true`), so it survives an index
rebuild and can be hand-edited. A plan's favorite lives on its primary note, so
a task-only plan (no note) cannot be starred. Starring never bumps an item's
updated time - it is metadata, not authorship.

## Applying is an explicit boundary

`gardener_apply` accepts `apply`, `dismiss`, or `hide`. Both rejections close
the proposal without changing its target; they differ in how long the answer
holds. `dismiss` settles the evidence in front of you, so a pattern that keeps
recurring is raised again later - reach for it by default. `hide` blocks the
pattern permanently, for a suggestion that is wrong in principle rather than
wrong for now; the owner can lift it from the console's **Hidden forever** list.
Apply performs the proposal's typed action and
returns that real outcome; it never substitutes a plausible dummy when the
target disappeared or a file/store mutation failed. Memory-changing actions
route through the lifecycle/files services, so supersession, atomic Markdown
writes, and occupied-path protections remain the same as direct tools.
