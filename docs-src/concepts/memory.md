---
title: Memory & notes
description: What a memory is, the nine kinds, how supersession keeps the store honest, and when to write a note instead.
---

In Seamless, a memory is one markdown file with YAML frontmatter holding one
durable piece of knowledge an agent should not have to rediscover. The files
are the source of truth - the SQLite database is a rebuildable index over them -
and the frontmatter carries a lifecycle: a memory can be superseded or archived,
and an invalid memory leaves every index while staying readable. A memory is for
what is *true*; work artifacts belong in [notes](#memory-or-note) instead.

That the store is plain markdown is not an implementation detail - it is the
design. You can read it, `grep` it, edit it, and put it in git, and no part of
the system needs your permission to be inspected.

```yaml
---
id: 01K...                 # ULID, assigned once, stable forever
kind: gotcha               # what sort of knowledge this is (see below)
name: chroma-boot-race     # kebab-case, unique within the project
description: one line, <=150 chars -- the ONLY text shown in indexes
project: seamless          # empty = global
created: 2026-07-10T18:00:00Z
updated: 2026-07-10T18:00:00Z
valid_from: 2026-07-10T18:00:00Z
invalid_at: null           # set on supersession/archive; invalid memories leave indexes
superseded_by: null        # ULID of the replacement
source_session: 01K...     # ULID of the session that first wrote it
model: claude-fable-5      # the model that produced the content, as the provider names it
favorite: true             # present only while the memory is starred
tags: [x, y]
---
body markdown
```

Three more keys appear only with optional features: `account` names the
[restricted local account](/guides/peer-auth/#restricted-local-accounts) that
wrote the content, `may_contain` lists
[provenance stamps](/concepts/project-isolation/#provenance-stamps) naming the
fenced projects whose content the writing conversation held, and `triggers`
ties the memory to the commands it is about ([below](#triggers)).
[Storage](/reference/storage/#memory-frontmatter) has every field.

## The description is the product

Everything above the body is bookkeeping except one field. **The `description` is
the only text an index ever shows** - the briefing, the memory list, the recall
result. An agent decides whether to read the body based on nothing but that line.

A description that says "notes about the console" is invisible: no future agent
can tell whether it matters. One that says "Console: a trailing note inside a
`.card h2` must use `.h2-meta`, never `.count` - header is flex space-between"
does the whole job without the body being opened at all.

Write the description for a future agent deciding whether to read further. That
is its entire purpose.

## The nine kinds

| Kind | What it holds | Never forget |
|---|---|---|
| `constraint` | A rule any agent must follow regardless of task | Pinned into every briefing, never dropped for budget, never staleness-archived; the top `briefing.constraint_max_full` render in full, the rest as names on the compact `+N more, equally binding` line |
| `convention` | A project-local choice or layout fact - naming, branding, where things live and deploy | Binding but topically triggered: its own budget-competing Conventions section (the top `briefing.convention_max_full` in full, the rest behind an always-rendered count line pointing at `recall kind=convention`); filing it as `constraint` crowds the briefing head |
| `runbook` | A procedure that works | The steps, in order, that actually ran |
| `protocol` | An agreed way of doing something | Why the agreement exists |
| `gotcha` | A trap and how to avoid it | The symptom, so it is recognizable next time |
| `decision` | A choice and its reasoning | The alternatives rejected, or it will be relitigated |
| `refuted` | Something believed that turned out false | Keeping this is what stops the fleet re-deriving it |
| `reference` | A pointer to something external | The URL and what is at it |
| `stage` | Where a piece of multi-session work stands | The body must open with `Status: open\|in_progress\|blocked\|done` (plus `Gate: human\|ai`) - the pin belongs to the gate, not the kind |

Choosing the kind is not filing paperwork. `constraint` and `stage` are
**pinned**: they survive budget pressure and are never age-filtered or
staleness-archived. Marking a preference as a constraint crowds out real
constraints; filing a real constraint as a `reference` means agents will violate
it.

A stage's pin is conditional on it actually gating something. `Status: done`
unpins it immediately; a missing or unparseable header renders as
`status unknown (no Status: header)` for a grace window
(`briefing.stage_unknown_max_age_days`, default 7 days since last update) and
then leaves the briefing, and the gardener proposes archiving gateless stages
after `gardener.stale_stage_days` (14). A milestone breadcrumb ("X landed") is
a note or a finding, not a stage - written as a stage without a live gate, it
now expires instead of pinning forever.

Update a stage's status with `memory_edit` (replace the `Status:` line) or by
re-writing it with `memory_write` (same name, in place) - `memory_append` adds
below the existing body and cannot change the header, which is parsed from the
top of the body. And the rule of thumb that
keeps stages out of the task queue: a task is work someone here can claim and
finish; a stage is a state of the world you wait on that every session must
know while it holds.

`refuted` deserves special mention. A store that only records what is true keeps
paying for the same wrong turn: the fleet re-derives the dead end, tries it,
finds it dead, and moves on - every time. Recording the refutation makes that
cost one-time.

## Supersession: how the store stays honest

Memories are not appended forever, and they are not silently overwritten. When
something stops being true, the replacement **supersedes** it:

<figure class="doc-figure" data-tone="warn" aria-labelledby="supersession-caption">
  <span class="figure-kicker">Explicit supersession</span>
  <div class="doc-flow">
    <div class="flow-node"><span class="flow-step">memory_write</span><strong>new-truth supersedes old-truth</strong><small>The replacement is written first.</small></div>
    <div class="flow-node warn"><span class="flow-step">old-truth</span><strong>Invalid, preserved</strong><small><code>invalid_at = now</code><br><code>superseded_by = new id</code><br>Leaves briefing and recall; remains readable on disk.</small></div>
    <div class="flow-node success"><span class="flow-step">new-truth</span><strong>Active and indexed</strong><small>Eligible for recall and the next briefing.</small></div>
  </div>
  <figcaption id="supersession-caption">Replacement changes which memory is active without erasing the historical record.</figcaption>
</figure>

The old memory leaves every index but stays readable. An agent following an old
reference lands on it, sees that it is invalid, and finds the pointer to what
replaced it. That is provenance: the store can tell you not just what it believes
but what it used to believe and what changed its mind.

Contrast the two failure modes this avoids. **Append-only** means recall returns
three contradictory answers and the agent picks one. **Destructive overwrite**
means the reasoning is gone and the same argument happens again in six weeks.
[Memory supersession](/concepts/memory-supersession/) defines the idea on its
own and contrasts it with decay-style forgetting as well.

## Edit, update, append, supersede, or delete

| You want to | Use |
|---|---|
| Fix part of *this* memory without resending it - a typo, a stale path, a stage's `Status`, its description or tags | `memory_edit` (exact search/replace; returns a diff) |
| Correct or extend what *this* memory says | `memory_write`, same `name` (updated in place, id stable) |
| Add to the end without rereading it | `memory_append` |
| Replace a **different**, now-outdated memory | `memory_write` with `supersedes` |
| Remove something written by mistake | `memory_delete` |

The line that matters: **delete is for things that were never true; supersede is
for things that stopped being true.** Deleting the latter destroys the history
that explains the current state. `memory_edit` has a line of its own: it is
for changes that carry no new claim. When what the memory says changes, write
the new memory with `supersedes`, so the old one stays readable as history.

Never hand-stamp `invalid_at` or `superseded_by` in a file. They are set by the
supersede path, which also updates the indexes; editing them by hand leaves the
database disagreeing with the disk.

## Triggers: a memory at the command it is about {#triggers}

A briefing and recall bring a memory in when a session starts or a prompt
mentions its topic. A gotcha about a command is most useful at the moment an
agent runs that command, which can be hours later. With
[tool-time rules](/reference/hooks/#tool-time-rules) on (an optional feature,
off by default), a memory can carry triggers: patterns over the Bash commands
agents run.

```yaml
triggers:
  - tool: Bash
    command: '^git\s+push\b.*--force'
    mode: refuse
  - tool: Bash
    command: 'make\s+install'
    message: 'make install replaces the live daemon: run make build instead.'
```

- `tool` is `Bash`, the one tool a trigger reads today, and `command` an
  [RE2](https://github.com/google/re2/wiki/Syntax) pattern matched anywhere
  in the command (anchor it with `^` and `$` to match the whole), at most 512
  bytes. A memory carries at most 8.
- `mode` is `warn` (the default) or `refuse`. A warn never stops the
  command: it shows the agent the memory with what came of it, its result, or
  another hook's refusal when one blocked it. A refuse stops
  the command, but only on a memory the owner confirmed as it reads now; on
  any other memory it warns, and says so. Only
  [write screening](/guides/write-screening/#refuse-triggers-need-your-confirmation)
  records a confirmation, so a refuse needs it on: there an agent's write that
  leaves a refuse trigger is held until the owner releases it, which confirms
  it, and a memory with nothing held for it has **Confirm this content** on
  its console page. With write screening off, a refuse trigger warns.
- `message` (optional) is the one line the agent is shown when that trigger
  matches, in place of the memory's description: what is wrong with the
  command and what to do instead. At most 200 bytes, with no line break. A
  broad memory (a protocol, a runbook) needs one most: its description says
  what the memory covers, not what is wrong with this command. A message is
  part of what the owner confirms, so changing it lapses a confirmation as
  changing the pattern does.

Agents set them with `memory_write` and `memory_edit` (`triggers`, and
`triggers_clear` to remove them all), arguments that exist only while the
feature is on; `memory_read` returns them. An invalid entry is refused naming
its field (`invalid triggers: triggers[0].command: ...`), and nothing is
written. A trigger written by hand that the index cannot apply is skipped,
never the memory: it stays indexed, `memory_read` and the memory's console
page name the skipped entry, and `seamlessd doctor` lists it. A supersede
copies no trigger to the replacement, and a gardener merge keeps the
survivor's, so a retired memory's rules stop with it.

The gardener proposes triggers too. While the feature is on, its
[mishap-trigger pass](/concepts/gardener/#what-it-looks-for) finds a memory
with no trigger that agents' mishap reports keep naming, has the chat model
draft one pattern and the line the agent is shown from the memory and the
reports, and proposes it as an **add_trigger**. Applying it adds that one
trigger, always as `warn`, with that line as its `message`; Undo removes it.
Once `triggers_clear` removes a memory's triggers, the reports from before
the removal propose none for it again; a newer report can.

## Memory or note?

The single most common confusion:

| | Memory | Note |
|---|---|---|
| Answers | "What is true about this project?" | "What did we produce?" |
| Size | One idea, led by a one-line description | However long the artifact needs |
| Reaches a briefing | Yes | No - found via [recall](/concepts/recall/) |
| Examples | A constraint, a gotcha, a decision | Research findings, a meeting summary, a design record |

The test: **would a future agent need this injected before it starts working?**
If yes, it is a memory, and it has to earn its line in the budget. If it is
something you would want to *find* and read in full when the topic comes up, it
is a note.

Journaling into memory is the classic mistake. It is too long to inject, too
specific to generalize, and it pushes real constraints out of the briefing.

## Global vs. project

A memory with an empty `project` is global: every agent in every repo sees it.
That is a strong claim, so writes **fail closed** - with no session and no
explicit project, a write is rejected as ambiguous rather than quietly landing in
the global scope. Pass `project: global` to mean it on purpose. See
[Projects & scope](/concepts/projects/).
