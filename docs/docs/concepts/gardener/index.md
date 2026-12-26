# The gardener

> The background pass that finds duplicates, staleness, and drift - and proposes, because nothing rewrites your knowledge behind your back.

The Seamless gardener is the background pass that keeps an agent-written memory
store from rotting: it detects near-duplicate memories by embedding similarity,
memories gone stale, and captured plans left unapproved (including ones whose
work quietly shipped), and files each finding as a proposal. Nothing changes
until a proposal is applied - by you on the console, by an agent with
`gardener_apply` while you let agents apply, or, for the few kinds you opt in,
by automatic apply - and every decision records who made it. Out of the box the
gardener has no write path of its own.

Any store that agents write to accumulates cruft: two memories saying the same
thing in different words, a runbook for a system that no longer exists, a plan
abandoned three weeks ago with its steps still open.

The gardener finds those. Then it stops and asks.

## Propose-only, unless you opt in

**Every pass the gardener makes ends in a proposal for you to review.** It never
edits, merges, or archives on its own. The one exception is yours to make: four
kinds that only open a task or retag a plan note can be applied by themselves
(automatic apply, below). It is off until you turn it on.

This is not timidity. The entire premise of Seamless is that the knowledge is
yours and legible - a store that quietly rewrites itself while you sleep is
exactly the black box the project exists to avoid. If an automated pass can
decide your constraint is stale and archive it, then you do not actually know
what your agents will be told tomorrow.

So the surface is two tools, not one button: `gardener_proposals` to read what it
found, `gardener_apply` to act on one. Two switches decide who may act, each in
the config file and on the console
([Settings, **Gardener**](https://thereisnospoon.org/docs/reference/console/#settings-gardener)):

```yaml
gardener:
  agents_may_apply: true   # the default: agents may resolve proposals
  auto_apply: []           # the default: nothing applies by itself
```

A choice made on the console wins over the file until you press **Reset** on
the section's source chip, with one exception: `agents_may_apply: false` in the
file or the environment is final, and the console shows the switch locked. Every check reads
the switches when it decides, so a change applies without a restart. The
environment overrides are `SEAMLESS_GARDENER_AGENTS_MAY_APPLY` (true or false)
and `SEAMLESS_GARDENER_AUTO_APPLY` (comma-separated kinds).

### Agents may apply proposals

`gardener.agents_may_apply` is on by default: any agent may apply, dismiss or
hide a proposal with `gardener_apply`, as before the switch existed. Turned off,
every decision is yours:

- `gardener_apply` refuses apply, dismiss and hide alike, before it looks at the
  proposal, in the same owner-curation words a restricted account is refused in;
- `gardener_proposals` still lists the queue, and its answer carries
  `agentsMayApply: false` with a note, so an agent reports what it would decide
  instead of offering to apply;
- the console's Gardener decisions (apply, dismiss, hide, unhide, retarget,
  undo, dismissing a group, applying a plan) refuse a request from an agent's
  process on the peer_auth socket and one from a paired device. Your browser,
  your own terminal and the bearer key keep working.

Filing operations (`gardener_propose`), asking in words (`gardener_request`),
planning a split (`gardener_split`) and
**Run a pass now** stay open: they only propose, apart from the kinds you name
for automatic apply (below), which any pass applies by itself. The switch stops an
agent's ordinary calls; it is not a wall against an agent set on getting in,
since whoever holds the bearer key passes. A restricted account is refused
either way.

### Apply automatically

`gardener.auto_apply` is empty by default. It may name only these four kinds,
each reversible from the console, built without an LLM, and only adding or
retagging:

| Kind | Applying it | Undo |
|---|---|---|
| `memory_wanted` | opens a task to write the memory agents keep searching for | drops the task, while nobody has picked it up |
| `tool_error` | opens a task to fix the error agents keep hitting | drops the task, while nobody has picked it up |
| `abandon_plan` | retags a captured plan nobody approved as abandoned | puts its status back |
| `ship_plan` | retags a captured plan whose work landed in git as shipped | puts its status back |

A config that names any other kind is refused at load, and `seamlessd doctor`
says why; the console's form refuses it too. Every other kind is a judgment
call (archive, merge, digest, reproject, relocate, rekind, merge_plans,
stale_task, settle_plan, add_trigger), and a consolidate or a split cannot be
undone.

A proposal of a kind you named is applied at the end of the pass that raised
it, in the name `auto`. The decision history lists it under **Applied
automatically** with Undo, and the Overview counts what was applied since your
last decision on the Gardener. It waits for you instead, as an ordinary
proposal, when:

- write screening's lockdown is on;
- write screening would hold the text the apply lands (a task's title and body
  come from what agents searched for or the errors they hit);
- a project it touches is locked, or fenced from the daemon's own read (a
  confidential or sealed project), or it cannot be tied to a project at all.

Each of those, and an apply that fails, is recorded on a `gardener.action`
event (`kept_for_review`, with a reason code). Only a pass's own new proposals
are applied by themselves: turning automatic apply on does not sweep the queue,
and a proposal you undo comes back to you, never to automatic apply.

## What it looks for

| Pass | Trigger | Proposes |
|---|---|---|
| **dedup** | Two memories more similar than `gardener.dedup_threshold` (0.88) | **merge**: one is kept as-is, the other superseded and pointed at it |
| **staleness** | A memory untouched for `gardener.staleness_days` (90) | **archive**: marked invalid, still readable |
| **digest** | Enough recent activity over `gardener.digest_days` (30) | a **digest** note summarizing it |
| **stale-plan** | A captured plan still unapproved after `gardener.stale_plan_days` (14) | settling it deliberately rather than by neglect: **merge_plans** when the capture owns no steps and another composition in the project holds the steps for the same work (fold it in there), **ship_plan** when commits since the capture's git stamp match the plan (the work landed without the approval ceremony), **abandon_plan** otherwise |
| **stale-stage** | A `stage` memory whose `Status:` header is done, missing, or unrecognized, unchanged for `gardener.stale_stage_days` (14) | **archive**: a stage that gates nothing should not hold a permanent briefing pin |
| **dead-weight** | A memory briefings injected 20+ times in 30 days without a single recall hit, prompt match, or read | **archive**: exposure without demand means it costs tokens and steers nothing |
| **stale-copy** | A memory with a [provenance stamp](https://thereisnospoon.org/docs/concepts/project-isolation/#provenance-stamps) whose body cites another project's memory, note or task (`<project>:<id>`) that changed after the memory was last written | **archive**: the copy may be out of date; the proposal names the changed sources by project and id, never their content |
| **memory-wanted** | The same recall query returned zero hits in 2+ sessions inside 14 days | **memory_wanted**: write the knowledge agents keep searching for; applying opens a task in the queue |
| **tool-error** | The same normalized tool or hook error, 3+ times inside 14 days and still recent; tool errors must span 2+ sessions | **tool_error**: investigate and fix the recurring failure; applying opens a task with the observed error evidence |
| **copy-relocate** | A stamped memory that cites at least one item, whose stamps and [source references](https://thereisnospoon.org/docs/concepts/project-isolation/#source-references) all name one other project | **relocate** into that project, the one the copy is about |
| **stalled-plan** | A composed plan nothing moved in for `gardener.stalled_plan_days` (30): open steps, none claimed, starred or waiting on people; or a plan note with no steps | **settle_plan**: a stalled plan's open steps are dropped (a drop never counts as shipping it); an empty plan's note is marked abandoned, which takes it off the active board |
| **stale-task** | An open, ready step (no unfinished blocker, no open gate, not starred) untouched for `gardener.stale_task_days` (60) | **stale_task**: dropped, or marked done when commits recorded on the task, or a commit subject in one of this computer's mapped repositories, name it |
| **mishap-trigger** | Only while [tool-time rules](https://thereisnospoon.org/docs/concepts/memory/#triggers) are on: an active memory with no trigger that `gardener.trigger_mishaps` (3) mishap reports of the last `gardener.trigger_mishap_days` (30) named | **add_trigger**: one warn trigger whose pattern, and the line the agent is shown when it matches, the chat model drafted from the memory and the reports |

The memory-wanted pass is the one place the gardener asks *for* knowledge
instead of curating what exists: recurring zero-hit `recall` queries are demand
for a memory nobody wrote, grouped per project so a one-off miss never fires.
A miss filed away from the project it searched (`filed_away`: the caller could
not write there, so its query went to its own project) never counts.
Applying the proposal opens a task ("Write a memory: ...") in the ready queue -
the memory itself is only ever written by whoever picks the task up.

The tool-error pass closes the other side of that loop. A single failure may be
a typo; the same normalized error again and again is evidence of a broken
workflow. It also watches hook errors, which are swallowed fail-open and never
reach an agent - recurrence here is the one place they surface. Applying its
proposal opens a repair task rather than pretending the gardener can fix code
or configuration itself.

The stalled-plan and stale-task passes read the work record rather than
knowledge. Tasks get created faster than they get closed, and a ready one
nobody picks up sits on every agent's ready queue as if it were wanted; a plan
one step from shipped for months reads as work in progress. Each pass proposes
a few at a time, the longest idle first (three plans and five tasks a run), and
a step of a plan a pending **settle_plan** covers is asked about once, as part
of its plan. Applying closes each task with one line in its body naming the
proposal and the day it was last touched, recorded as the gardener's change;
Undo reopens what the apply closed and puts an abandoned note's status back. A
task or plan someone claimed, touched, starred or closed since the proposal was
raised makes it moot: it is settled as dismissed, and that holds until the task
or plan moves and goes idle again. The Plans board's **Stalled** group uses the
same stalled rule with its own seven days. A captured plan nobody approved
stays the stale-plan pass's, and `0` turns either pass off.

The mishap-trigger pass reads the mishap reports agents file at `session_end`.
A memory named in report after report is one that did not prevent what it
warns about: it was in the briefing, or a recall away, and the agent ran the
command anyway. A [tool-time rule](https://thereisnospoon.org/docs/concepts/memory/#triggers) puts the memory
in front of the agent when it runs that command, so the pass asks the chat
model for one RE2 pattern over the Bash command line, and one line written to
the agent who runs a matching command (what is wrong with it and what to do
instead), from the memory and up to ten of the newest reports. It checks the
pattern before proposing anything: it must be a valid trigger, must match
neither an empty command nor a bare `ls` or `pwd` (one that did would match
nearly every command), and must match at least one of the shell commands
the reports quote in backticks, when they quote any. A quote whose first word
is one of Seamless's MCP tools (`tasks_update commits=[...]`) is a tool call,
which the Bash hook never sees, so a pattern that matches only such quotes is
dropped; `seam call tasks_update ...` runs in the shell and counts. The card
shows the pattern, the model's line, how often the memory was named and how
often briefings and recall surfaced it in the same window, the reports, and
each quoted command with whether the pattern matches it.

- Applying adds the trigger with mode `warn`, whatever the proposal says: a
  `refuse` takes effect only on a memory you confirmed, and stays yours to
  write. The model's line becomes the trigger's `message`, which the agent
  sees in place of the memory's description. Undo removes exactly that
  trigger (its message may have been reworded since) and leaves any other;
  once that trigger was removed or its pattern or mode changed by another
  route, Undo refuses and leaves the memory as it is.
- Applied or undone by you on the console, a memory that read as
  [owner-confirmed](https://thereisnospoon.org/docs/guides/write-screening/) stays confirmed; an agent's
  apply lets the confirmation lapse, as any change does, and its answer says so.
- A memory that gained a trigger by another route since makes the proposal
  moot: it is settled as dismissed.
- A report counts for a memory only when its project may write into the
  memory's: its own project's always, and an open project's for a global
  memory or for another project's that is not sealed. A confidential or sealed
  project's reports never shape, or appear in, a proposal about a memory
  outside it, and a report from a session bound to no project counts for
  nothing.
- At most three proposals and five drafts a run, the most-named memories first.
  A dismissal holds until a newer report names the memory, and so does a
  draft that came to nothing usable (or until the daemon restarts); a hide
  holds for good.
- A trigger removed with `memory_edit`'s `triggers_clear` holds its memory
  back as a dismissal made at the removal does: the reports from before it
  propose nothing, and a newer report, from a session other than the one that
  removed it, proposes again. That holds for a trigger an applied proposal
  added too, whose applied proposal otherwise holds the memory for good. A
  trigger removed by editing the memory's file leaves no record: an applied
  proposal then keeps holding the memory, and the older reports can propose
  again for a trigger no proposal added.

The pass exists only while tool-time rules are on (off, it neither runs nor
shows as skipped), and runs only with a chat model; `0` in either key turns it
off.

Four more proposal types come from an action rather than the timer:

- **reproject** - a memory filed under the wrong project, moved to a project that
  **already exists**.
- **rekind** - a memory filed under the wrong kind, reclassified in place (same
  identity, project, and body). The most common correction is constraint vs
  convention: a systemic rule any agent must follow stays a constraint, while a
  project-local choice or layout fact belongs under convention.
- **split** - one project divided into new child projects. This creates projects
  and a shared parent, so it is planned as a unit, not as a pile of moves. That
  is why it is a separate tool (`gardener_split`) and not just a reproject to a
  name that does not exist yet.
- **relocate** - filed when a project is tightened to confidential or sealed
  (see [Project isolation](https://thereisnospoon.org/docs/concepts/project-isolation/)). Raising a fence does
  nothing about knowledge that already escaped, so the tighten audits the global
  scope for memories whose source session belonged to the project and proposes
  moving each one behind the fence. Dismiss to leave it global. This is the only
  proposal an owner action files rather than a request or the timer; the
  copy-relocate pass above files the same kind on the timer.

A memory's kind and project are part of what an [owner
confirmation](https://thereisnospoon.org/docs/guides/write-screening/#refuse-triggers-need-your-confirmation)
covers. Applied or undone by you on the console, a rekind, reproject or
relocate of a memory that read as owner-confirmed keeps it confirmed; an
agent's apply lets the confirmation lapse, and its answer says so
(`confirmation_lapsed`). With write screening and tool-time rules both on, an
agent's apply of one on a memory with a refuse trigger is held for you
instead, and your release confirms the memory it leaves.

## Constraints and stages are exempt from staleness

Age-filtering and staleness-archiving never touch `constraint` or `stage`
memories.

A constraint does not become less true by sitting still. "Never use CGO" is not
stale at 90 days - it is *settled*, and the absence of recent edits is evidence
it is working, not evidence it is rotting. Time-based archival encodes the
opposite assumption, so the pass simply skips the kinds where that assumption is
wrong.

Stages get their own pass instead, because staleness cannot see them at all:
a pinned stage is re-injected into every briefing, so by the activity metric it
never goes quiet. The stale-stage pass keys off the *update* time and the
`Status:` header - a stage still carrying a live gate
(`open`/`in_progress`/`blocked`) is never proposed at any age, while one that is
done, headerless, or unparseable is proposed for archiving once it has sat
unchanged for `gardener.stale_stage_days`. Both passes respect `[[links]]`: a
memory another body points at is not proposed.

## Filing a cleanup as exact operations

```text
gardener_propose ops=[{"op": "merge", "keep": "console-theme", "drop": "console-theme-old"}]
```

An agent that has read the memories can say exactly what should change.
`gardener_propose` takes a list of operations - merge, archive, reproject,
rekind, consolidate, split - checks every one, and files them as the same
reviewable proposals the timed passes raise, each naming the session that filed
it. It calls no model, so it works with no provider configured. One operation
it cannot file refuses the whole call and names every refused operation, so a
cleanup is never half filed; an operation whose proposal already waits, or that
you already decided, is skipped. What comes back is still a proposal: nothing
changes until it is applied. The [tool
reference](https://thereisnospoon.org/docs/reference/mcp/lab-gardener-usage/#gardener_propose) lists what each
operation takes.

## Asking for it in words

```text
gardener_request "fold the two console theme memories together"
```

`gardener_request` takes natural language and turns it into the same reviewable
proposals as the timed passes. It is a way to *aim* the gardener, not a way to
bypass the review step - what comes back is still a proposal.

## Where you review

- **The console** - `/console/gardener` is an inbox: one line per proposal in
  the rail, the full evidence and the decision gate in the reader. A merge
  shows both memories' bodies side by side with how agents use them, and
  **Swap** keeps the other one. A whole group can be dismissed at once, and a
  section whose every proposal can be undone can be applied at once (**Apply
  all**); a consolidation or a split never takes part. `a` applies the
  proposal in focus and `x` dismisses it, only while its row or the reader
  holds the keyboard focus, and the toast that follows offers **Undo** for
  eight seconds. Every decision lands in **Recently decided**
  and in the **decision history** (`/console/gardener/decisions`), where Undo
  puts it back in the queue and reverses what applying it did. Applying a
  consolidation or a project split is the exception - both create things that
  immediately accrue content, so they ask for a confirm instead and cannot be
  undone from the console.
- **`gardener_proposals`** - the same, for an agent.

## Who decided

A proposal is resolved on the console, by an agent through `gardener_apply`, by
automatic apply for a kind you opted in, or by the gardener itself when the
memory it was about has already gone inactive, or the task or plan it was about
has moved on.
Each decision records who made it, on the proposal and on its `gardener.action`
event (`by`):

| Recorded | Who |
|---|---|
| `owner` | you, on the console (the event says `console`); a held agent apply you release from **Held** counts as yours |
| a session's name | an agent, through `gardener_apply`; `agent` when no session names the call |
| `gardener` | the gardener's upkeep, settling a proposal whose memory went inactive or whose task or plan moved on |
| `auto` | automatic apply (`gardener.auto_apply`), applying a new proposal of a kind you named |
| unknown | a decision made before Seamless recorded this, or by an older release |

The decision history shows it on every row, with the outcome and a link to the
note or task an apply produced.

## Saying no, twice

Rejecting has two strengths, because "not this one" and "not ever" are
different answers:

- **Dismiss** settles the proposal and the evidence behind it. It is not a
  verdict on the pattern: if the same thing happens *again* after you decided -
  agents keep hitting that error, keep searching for that missing memory - the
  gardener raises it once more, under the same key, with the new evidence. This
  is the one to reach for by default.
- **Hide forever** blocks the pattern outright. No recurrence gets past it.

For the passes with no recurrence clock (merge, archive, digest, and the
request-driven kinds), a dismissal already lasts until the underlying content
changes - their key encodes what they propose, so a changed world asks a new
question rather than repeating the old one. The distinction bites on the error
and knowledge-gap passes, whose key is the *pattern's* identity and stays put
while evidence piles up under it.

Both are reversible, and the two exits are not the same:

- **Undo**, from Recently decided, puts that proposal back in the queue.
- **Unhide**, from **Hidden forever** in the rail, lifts the block and leaves
  the proposal resolved. Nothing returns on the spot - the next recurrence is
  what brings the pattern back, and if it has stopped recurring, nothing does.

`gardener_apply` carries the same two tiers for agents: `action=dismiss` and
`action=hide`.

## When it runs

Every `gardener.interval_minutes` (60) the gardener does two things. First the
**upkeep**, which the daemon always needs: it reaps idle sessions and returns
their claims, reads the token usage Claude Code conversations still owe -
those it reaps, and those whose agent ended them with `session_end` - where
the daemon may read their transcripts ([owed usage](https://thereisnospoon.org/docs/reference/hooks/#owed-usage)),
prunes old transport events, refreshes the retrieval stats, counts each
project's demand (the progress the console's Settings shows) and latches utility
ranking where it has matured, and settles proposals
whose memory is gone. Then, when `gardener.enabled` is on, the
**proposal passes** above.

`gardener.enabled: false` turns off only the proposal passes: no background
pass proposes anything, while the upkeep keeps its schedule and your requests
still propose. The Gardener screen says which: its status line shows when the
last pass ran and when the next is due, each pass that was skipped and why
(dedup without embeddings, digest and mishap-trigger without a chat model, a
pass the config turns off), and any that failed. **Run a pass now** runs the
proposal passes without waiting; it is refused while one runs.

Everything in this page is tunable - see
[Configuration](https://thereisnospoon.org/docs/reference/configuration/).
