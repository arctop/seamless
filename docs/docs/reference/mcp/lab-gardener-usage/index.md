# Lab, gardener & usage

> Research trials, the gardener (propose-only unless you opt in), the usage summary, and favorites - the eight tools for keeping the store honest.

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
findings ([Check what is known first](https://thereisnospoon.org/docs/guides/research-trials/#prior-work)). A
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
([The gardener](https://thereisnospoon.org/docs/concepts/gardener/#propose-only-unless-you-opt-in)).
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
| stale-copy | A memory with a [provenance stamp](https://thereisnospoon.org/docs/concepts/project-isolation/#provenance-stamps) whose cited source in another project changed after the memory was written. Proposes an **archive**. |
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

## lab_open {#lab_open}

Open a research lab: its goal, how many trials it holds and how they came out, the most recent of them -- including trials other agents recorded, so parallel agents can share one investigation -- and prior, what is already recorded about the goal elsewhere (decisions, other labs' trials, notes, tasks, findings). Use a lab for systematic investigations whose expected-vs-actual results must outlive the session. Binds the lab to this connection, so later trial_record calls inherit it while it is the only lab opened there. A lab is just a label -- a new one needs no setup; it exists once its first trial is recorded, and similar_labs names any it may be a misspelling of.

**Optional** - part of *Research labs &amp; trials*, hidden when the `research` feature is disabled: the tool leaves `tools/list` and a call to it is refused as an unknown tool, while its stored data stays exactly where it was. See [Optional features](https://thereisnospoon.org/docs/reference/console/#optional-features).

| Parameter | Type | Required | Description |
|---|---|---|---|
| `lab` | string | **yes** | lab name (a stable label for a line of investigation) |
| `goal` | string | no | what this lab is investigating: searched for prior work, kept with the next trial recorded in the lab, and returned to whoever opens it later. Omit it to resume a lab under the goal it has |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |

## trial_record {#trial_record}

Record one experiment in a research lab: what changed, expected vs actual, outcome, and optional structured metrics for later querying. A trial cannot be changed or removed once recorded. Before the experiment, check what is already known: trial_query about=&lt;what you will change and expect&gt;. Inherits the lab from lab_open unless you pass one.

**Optional** - part of *Research labs &amp; trials*, hidden when the `research` feature is disabled: the tool leaves `tools/list` and a call to it is refused as an unknown tool, while its stored data stays exactly where it was. See [Optional features](https://thereisnospoon.org/docs/reference/console/#optional-features).

| Parameter | Type | Required | Description |
|---|---|---|---|
| `title` | string | **yes** | short trial title |
| `actual` | string | no | observed result |
| `changes` | string | no | what was changed for this trial |
| `expected` | string | no | expected result |
| `goal` | string | no | optional: what the lab is investigating, when it changed or lab_open was not told; a goal given to lab_open is recorded for you |
| `lab` | string | no | lab name; defaults to the lab opened on this connection, and is required once several were (an agent shares its connection with its subagents) |
| `metrics` | object | no | optional object of structured metrics, e.g. {"hz":497,"err_pct":0.2} (a JSON-object string is also accepted) |
| `outcome` | string | no | suggested values pass\|fail\|partial\|inconclusive; free text accepted |
| `project` | string | no | project slug; defaults to the bound/ambient session's project. An unknown slug CREATES that project -- naming a new one is normal and never an error. Pass project=global ONLY for knowledge that belongs in EVERY project's briefing; it is not a neutral default. With no session and no explicit project the call is rejected as ambiguous. A session bound to a confidential or sealed project can write ONLY into that project. |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |

## trial_query {#trial_query}

Query recorded trials, newest first, filtered by lab, outcome, and/or an exact-match metrics filter over the metrics recorded by trial_record; total counts every match. With about, it is also the check to make before an experiment: prior returns what is already recorded about it -- decisions, this lab's and other labs' trials, memories, notes, tasks and session findings -- whatever the other filters are.

**Optional** - part of *Research labs &amp; trials*, hidden when the `research` feature is disabled: the tool leaves `tools/list` and a call to it is refused as an unknown tool, while its stored data stays exactly where it was. See [Optional features](https://thereisnospoon.org/docs/reference/console/#optional-features).

| Parameter | Type | Required | Description |
|---|---|---|---|
| `about` | string | no | what you are about to try, in a sentence: what you will change and what you expect. Adds prior, the matching work across Seamless: its hits are the nearest recorded, not proof that they apply |
| `brief` | boolean | no | true: each trial's title, outcome, metrics and time alone, for reading a long history |
| `lab` | string | no | lab name; defaults to the lab opened on this connection, and is required once several were. With no lab open, every lab's trials are answered, and labs lists the labs |
| `limit` | integer | no | max results (default 20, max 200) |
| `metrics_filter` | object | no | optional object; trials whose metrics equal every given key match, e.g. {"hz":497} (a JSON-object string is also accepted) |
| `outcome` | string | no | filter by outcome (e.g. fail) |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |

## gardener_proposals {#gardener_proposals}

List pending gardener proposals (merge/consolidate duplicate memories, archive stale memories, write a monthly session digest, reproject a memory to another project, rekind a memory to a different kind, set up a project split, abandon a never-approved captured plan, fold a stranded captured plan into the composition that carries its steps, write a memory agents keep searching for in vain, fix an error agents keep hitting, settle a ready task nobody has touched in months, settle a composed plan that stalled or never got steps, or add a warn trigger to a memory agents' mishap reports keep naming). Review, then apply, dismiss or hide each with gardener_apply. Read-only.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `kind` | string | no | filter by proposal kind (default: all pending). One of: `merge`, `archive`, `digest`, `consolidate`, `reproject`, `split`, `abandon_plan`, `memory_wanted`, `tool_error`, `rekind`, `ship_plan`, `relocate`, `merge_plans`, `stale_task`, `settle_plan`, `add_trigger`. |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |

## gardener_propose {#gardener_propose}

File a reorganization of memory as exact operations: how an agent asks for a cleanup or a project split. Read the memories first (recall, memory_read), decide the operations, and this tool checks them and files each as a pending gardener proposal, like the ones the gardener's own passes raise. It NEVER changes a memory or creates a project, and it calls no model: review what it filed with gardener_proposals and resolve each with gardener_apply, or leave the decision to the owner on the console's Review screen. If the intended change is ambiguous, ask the user first. Operations: merge {keep, drop} -- drop is superseded by keep, which stays as it is; archive {target} -- retire a memory that no longer holds (it stays readable); reproject {target, to} -- move a memory to a project that ALREADY exists; rekind {target, kind} -- change a memory's kind in place; consolidate {sources, name, kind, description, body} -- replace two or more memories with ONE new memory whose body you write from theirs (once applied it cannot be undone); split {source, children, shared, assignments} -- divide a project into two or more new child projects, with an optional shared parent: it files one setup proposal plus one move per assignment, reviewed together as plan split-&lt;source&gt; (the applied setup cannot be undone and retires the source, so assign every memory of it). Every operation but split also takes reason, one line for the owner. Name a memory by its id (the ULID recall and memory_read return) or by its name, looked up in project and then in the global scope. All or nothing: if any operation is refused -- an unknown memory, a project you may not reach, two operations that contradict each other -- the answer names every refused operation and why, and nothing is filed. An operation already proposed, or already decided, files nothing and is named under skipped, so repeating a call is safe. Example: {"request": "tidy the deploy memories", "ops": [{"op": "merge", "keep": "deploy-runbook", "drop": "deploy-steps-old", "reason": "the runbook has every step"}, {"op": "archive", "target": "port-8080-note", "reason": "the service moved to 8081"}]}.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `ops` | array | **yes** | the operations to file: one object each, {op, ...} with the fields that op takes, as the description lists them. A field the operation does not take is refused. |
| `project` | string | no | where memory NAMES are looked up: a project slug (its memories, then the global ones) or "global". Omit to use the session's project. A memory named by id needs none. |
| `request` | string | no | what was asked for, in one line of at most 500 characters: every proposal of the call shows it to the owner as where it came from |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |

## gardener_apply {#gardener_apply}

Resolve a gardener proposal. action=apply carries out the effect (archive -&gt; retire the memory; merge -&gt; supersede the older by the newer; consolidate -&gt; write a unified memory superseding its sources; digest -&gt; save the summary as a note; reproject -&gt; move the memory to another project; rekind -&gt; reclassify the memory's kind in place; split -&gt; create the child/shared projects, link the family, parent the children, retire the source; memory_wanted -&gt; open a task to write the missing memory; tool_error -&gt; open a task to fix the recurring error; merge_plans -&gt; retag a stranded captured plan's notes onto the plan that holds the steps and settle the capture as merged; stale_task -&gt; drop the task, or mark it done when commits name it; settle_plan -&gt; drop a stalled plan's open steps, or mark an empty plan's note abandoned; add_trigger -&gt; add the drafted warn trigger to the memory). A proposal whose memory has gone inactive or gained a trigger, or whose task or plan was claimed, touched or closed, since it was raised is settled as dismissed instead, with the reason under settled. Rejecting has two strengths: action=dismiss discards this proposal and the evidence behind it, so a pattern that keeps recurring is raised again later; action=hide blocks the pattern permanently, so no recurrence re-raises it. Prefer dismiss unless the suggestion is wrong in principle rather than wrong for now. Both are reversible by the owner from the console. The owner can switch agents' applying off (gardener.agents_may_apply): gardener_proposals then says so, and this tool refuses apply, dismiss and hide alike, leaving every decision to the owner on the console.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `id` | string | **yes** | proposal id (ULID) |
| `action` | string | no | apply (default), dismiss (until it recurs), or hide (forever). One of: `apply`, `dismiss`, `hide`. |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |

## usage_summary {#usage_summary}

Report a roll-up of activity: memory/note/session/task counts, retrieval totals with the most-injected memories, pending gardener proposals, and events by kind. Every count is machine-wide and identical for every caller; only the named memory lists (topInjected, topUtility) are fenced, so memories this session may not read under project isolation are dropped from them and those lists can come back shorter than the counts imply. Read-only.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |

## favorite_set {#favorite_set}

Star or unstar an item. Favorites sort first in the console, are pinned into session briefings (memories), and get a mild recall rank boost. For memories and notes the flag is stored in the file's frontmatter; starring never bumps an item's updated time.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `kind` | string | **yes** | what kind of item to star. One of: `memory`, `note`, `project`, `plan`, `task`, `session`, `trial`. |
| `id` | string | **yes** | the item's identifier: memory name, note id (or slug), project slug, plan slug, task id, session id (or name), trial id |
| `favorite` | boolean | **yes** | true to star, false to unstar |
| `project` | string | no | project scope for memory-name/note-slug resolution; defaults to the bound session's project |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |
