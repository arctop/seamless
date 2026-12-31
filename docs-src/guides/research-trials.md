---
title: Run research trials
description: The lab loop for systematic debugging - recording what was tried, letting parallel agents share dead ends, and distilling the result into memory.
---

Some problems are not solved by thinking harder; they are solved by trying twelve
things and keeping track. Firmware that boots sometimes. A race that reproduces
one time in thirty. A config that works on one machine.

Agents are bad at this in a specific way: each one starts fresh, re-derives the
same first three hypotheses, and tries them again. A **lab** is where that stops.

## Turn it on first

Labs and trials are an
[optional feature](/reference/console/#optional-features), and optional features
ship **off**. On a fresh install the screens and the three tools below are not
there until you enable research, in any one of three places:

- **The console** - Settings → Features, the fastest route. It applies to the
  console immediately; agents pick it up on their next session.
- **The config file** - `features: research: true` in `seamless.yaml`.
- **The environment** - `SEAMLESS_FEATURES_RESEARCH=1`.

A console toggle stores an override that wins over the file and the environment
until you reset it, so if the YAML says one thing and the tools disagree, check
the console first. An installation that was already recording trials before this
became optional keeps it on across the upgrade - the feature is never switched
off underneath existing data, and switching it off later hides the screens and
the tools without deleting a single trial. See
[Configuration](/reference/configuration/#precedence).

## The loop

<figure class="doc-figure" data-tone="ok" aria-labelledby="research-loop-caption">
  <span class="figure-kicker">Evidence loop</span>
  <div class="doc-flow cols-4">
    <div class="flow-node"><span class="flow-step">1 · lab_open</span><strong>Name the investigation and its goal</strong><small>Several sessions can share the same lab.</small></div>
    <div class="flow-node"><span class="flow-step">2 · trial_query about=</span><strong>Check what is known</strong><small>This lab, the other labs, and what was already decided.</small></div>
    <div class="flow-node emphasis"><span class="flow-step">3 · trial_record</span><strong>Expected vs actual</strong><small>Record the change, outcome, evidence, and metrics; check again before the next trial.</small></div>
    <div class="flow-node success"><span class="flow-step">4 · memory_write</span><strong>Distill the durable finding</strong><small>Close the loop with a gotcha, decision, or protocol.</small></div>
  </div>
  <figcaption id="research-loop-caption">Trials are the working evidence; memory is the compact conclusion that future agents need.</figcaption>
</figure>

`lab_open` binds the lab to the connection the same way `session_start` binds a
project, so `trial_record` inherits it without you naming the lab every time.
An agent shares its connection with its subagents, so once a second lab is
opened there, neither is inherited: a call that names no lab is refused rather
than filed in the wrong one, since a trial cannot be moved afterwards. The lab
stays open when `session_start` moves the connection to another project, unless
[isolation](/concepts/project-isolation/) keeps the new project from reading the
one the lab was opened in: then neither its name nor its goal goes along.

The **goal** you give `lab_open` is kept with the next trial recorded in the lab
and returned to whoever opens the lab later. Open a lab that has no trials under
a name close to one that does, and `similar_labs` names it: a misspelling would
otherwise split one investigation in two.

## Check what is known first {#prior-work}

The cheapest experiment is the one somebody already ran, and the most expensive
is the one that tests a decision you already made. So the check comes before the
experiment, and it covers more than the lab:

```text
trial_query lab=dfu-timeout brief=true
            about="raise the USB timeout to 5 s and expect the flash to finish"
```

`about` adds `prior` to the answer, in groups, so that no kind of result hides
another:

| Group | What it holds |
|---|---|
| `decisions` | Memories that settle something: a `decision`, a `refuted` belief, a `constraint`. |
| `this_lab` | This lab's trials that match, however old. |
| `other_labs` | Matching trials of every other lab. |
| `knowledge` | The other memories, and notes. |
| `work` | Tasks and what other sessions found. |

It is [`recall`](/concepts/recall/)'s search with recall's
scope: the current project and the global items, and nothing a
[fence](/concepts/project-isolation/) keeps from the caller. The hits are the
nearest things recorded, not proof that they apply.

`lab_open` makes the same check for the lab's goal, so an agent that opens a lab
starts with it. `trial_record` says so in its answer when neither came before
the trial. It records the trial all the same.

## Record the expectation, not just the result

The field that earns its keep is **what you expected**. A trial that says "tried
X, it failed" is worth little. One that says "expected the firmware to enumerate
after DFU because the descriptor changed; it enumerated but with the old PID"
tells the next agent which model of the system was wrong - and that is the actual
product of debugging.

Record trials that *succeeded* too. "This worked" is what stops the next agent
from redesigning a thing that already works.

## Parallel agents in one lab

This is the reason the lab exists rather than a scratch note.

Several agents can open the **same lab** and work the same problem concurrently.
Each one calls `trial_query` first and sees what the others have already
eliminated, with who recorded each trial and when. Where a fleet of independent agents would explore the same three
obvious hypotheses three times, a fleet sharing a lab divides the space.

Pair it with the [ready queue](/concepts/tasks-and-plans/) when the trials are
enumerable up front: one task per hypothesis, `tasks_claim` to avoid two agents
testing the same one. See [Coordinate multiple
agents](/guides/coordinate-agents/).

## Watching a lab

The console has a twin for this surface:
[`/console/labs`](/reference/console/#labs) lists each investigation with its
trial and outcome counts, its trials under it, and opens
[a trial](/reference/console/#trials) with expected and actual side by side -
which is where a mis-predicted expectation is easiest to spot. Watch there
while a fleet works a lab; nothing on the screen writes.

## Distill, then stop {#distil-then-stop}

A lab is a working record, not a conclusion. When the investigation resolves,
write **one memory** that captures what is now known:

- The thing that was wrong, as a `gotcha` - with the symptom in the description,
  so the next agent recognizes it before diagnosing it.
- The thing you decided, as a `decision` - with the alternatives you rejected.
- The thing you believed that turned out false, as `refuted` - this is the kind
  people skip, and it is what stops the fleet re-deriving the dead end.

Do not copy the trial log into memory. The trials stay in the lab, queryable; the
memory carries the conclusion. A briefing has a token budget, and twelve trials
of a solved problem are not what an agent needs injected before it starts work.
See [Write memories that get recalled](/guides/write-good-memories/).

## The skill

While the feature is on, the installer drops the portable `seam-research`
package into the selected client's skill home - and while it is off, `seamlessd
install-hooks` skips it and removes a copy it previously delivered, so no agent
reads about tools its server will refuse. A toggle in the console cannot reach a
client's skill home on its own, so `seamlessd doctor` raises an info line until
the next install run reconciles the two. From a clone, use
`make install-research-skill
CLIENT=claude` for Claude Code or `make install-research-skill CLIENT=codex` for
Codex (`CLIENT=detect` is the default). It wraps this loop
- open the lab, check what is known before each experiment, predict before
running, record once with the outcome, distill decisions into memory - and can
activate when an investigation becomes repeated experiments. Start or resume one explicitly with
`/seam-research <lab-name> <problem>` in Claude Code or
`$seam-research <lab-name> <problem>` in Codex.

## The tools

`lab_open`, `trial_record`, and `trial_query` are documented in
[Lab, gardener & usage](/reference/mcp/lab-gardener-usage/).
