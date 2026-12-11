---
name: seam-mishaps
description: "Review the mishaps agents reported to Seamless: rate what each report actually cost (near-miss, minor, major, severe), find the causes that keep coming back, and save an analysis whose actions the owner can hand to an agent. Use when the owner asks to review, rate, triage or analyze mishaps, or when a scheduled task runs it. Do not use to report a new mishap: that goes in session_end's mishaps field."
---

# Review the Seamless mishap reports

Agents report their mishaps at session end: a command that hit the wrong
target, a warning ignored, a file left behind. This review turns the reports
into fixes. You rate what each report cost, group the reports by cause, and
save an analysis. The owner reads it on the console's Mishaps screen, under
Insights, and hands its actions to an agent.

Everything goes through the `seam` command, which talks to the Seamless
daemon on this computer: `seam mishaps pending`, `seam mishaps rate`,
`seam mishaps analysis`. `seam mishaps pending --help` shows the two JSON
documents in full.

Claude Code invokes this as `/seam-mishaps [window]`; Codex as
`$seam-mishaps [window]`. Claude Code may also expand the arguments here:
`$ARGUMENTS`. The window is a span (`24h`, `7d`, `4w`, `3m`), a date, `all`, or
`last`: since the newest analysis's window ended. Default to `last`.

## Rules

- Never change a report. A rating sits beside it, and a suggested type is
  only a suggestion.
- Rate what the report says happened, not what could have happened. The type
  already says how dangerous that kind of mishap is (its hazard). Impact is
  what this one actually cost.
- Do not carry out the actions you suggest. The owner decides which ones are
  worth doing, on the console.
- When a scheduled task runs this, there is no one to ask: follow
  "Unattended runs" below and never stop to ask a question.

## 1. See what waits

```
seam mishaps pending --since <window> --json
```

Keep `window.since` and `window.until` from this first answer and pass both
on every later call (`--since <since> --until <until>`), so the window does
not move while you work. An empty `since` means all time: pass `--since all`.

The answer also gives you:

- `selected`, the reports to rate, and `estimateTokens`, a rough cost;
- `causes`, the cause keys earlier ratings used;
- `actions`, the actions earlier analyses suggested, each with the owner's
  decision: `open`, `done` or `dismissed`;
- `scale`, the impact levels and what each means.

If `selected` is 0, say so and stop. If more than 100 reports wait and the
owner is present, state the count and the token estimate. Offer a shorter
window, and wait for the owner's answer before you rate anything.

## 2. Rate

Rate the reports in the answer: at most 50 per call (`--limit`). Write one
document per batch:

```json
{"session": "<your Seam session, from the briefing>", "model": "<your model>",
 "ratings": [{"id": "<report id>", "impact": "minor",
              "why": "<one line, at most 300 bytes>",
              "cause": "<cause key>", "suggestedType": "<type>"}]}
```

```
seam mishaps rate --file <path>
```

**Impact** is what this report cost:

- `near-miss`: caught before it changed anything. A guard that refused
  belongs here.
- `minor`: it changed something, the session undid it, and it cost time
  only.
- `major`: it reached shared state, another agent's work, or the owner's
  time.
- `severe`: it harmed live state, the owner's data or published output, or
  crossed a project fence.

If the text does not say what happened, choose the lowest level it supports
and say so in `why`.

**Why** is one line grounded in the report's own words: what changed, and who
or what it reached.

**Cause** is a short kebab-case key for why it happened (`wrong-target`,
`shell-quoting`, `ignored-constraint`). If a key in `causes` names the same
cause, reuse it rather than coin another. One cause groups the reports that
the same fix would stop.

**suggestedType** is only for an untyped report. Use one of shell-trap,
wrong-target, live-state, ignored-warning, fabricated, stray-file,
skipped-step or guard-refusal. Leave it out when none fits.

If the call refuses the document, it lists every problem at once and writes
nothing. Fix them and send it again. After each batch, call `pending` again
with the same `--since` and `--until`, until `selected` is 0.

## 3. Analyze

Before you write the analysis, gather three things:

- what you rated in this run;
- the counts by cause from `pending`'s `causes`;
- the memories the reports named, from `seam mishaps --json` with the
  window's `--days` (or none, for all time). That answer says how often each
  memory reached agents (`surfaced`) against how many reports named it.

Then write the analysis.

- **headline**: the single finding the owner should read first. Make it
  specific and give numbers: "Wrong-target commands were 9 of 40 reports and
  the only major ones", not "Several issues were found".
- **summary**: three to six sentences. What the window shows, what changed
  since the last analysis, and what is cheap and can be ignored.
- **causes**: one entry per cause key that matters in the window. Give each
  a title, an explanation of why it happens, a prevention, and the memories
  that cover it.
- **actions**: at most seven, ordered by how much cost each would remove.
  Each one has:
  - `kind`: one of
    - `trigger`: a tool-time warning on a memory, for a rule that agents
      read at the start of a session and still break;
    - `memory`: a new memory, for a gap no memory covers;
    - `memory-edit`: a sharper memory, for one that misleads or does not
      reach agents;
    - `process`: a change to a checklist or ritual;
    - `tooling`: a change to a script or tool.
  - `title` and `why`: what to do, and the evidence for it.
  - `causes`: the cause keys it addresses.
  - `memory`: the exact name of the memory it concerns.
  - for a `trigger`, the trigger itself: `tool` (`Bash`), `command` (an RE2
    pattern over the command), `mode` (`warn`), and `message` (at most 200
    bytes).
  - `instruction`: what another agent does to carry the action out, with no
    other context: the exact memory name, the text to write, and the pattern
    to use.
- **memories**: a verdict on each memory the reports concern:
  - `not-heeded`: it reached agents and they went ahead anyway;
  - `not-reaching`: it rarely or never reached the sessions that needed it;
  - `unclear`: it reached them and misled them;
  - `missing`: no memory covers the cause.

Give each verdict a note of one or two sentences.

Keys carry the history. Reuse an earlier action's key when you suggest it
again.

- An action the owner marked `done` whose causes still recur: suggest it
  again with the same key. Say in `why` what did not hold, and propose a
  stronger fix. The console marks it "Back after done".
- A `dismissed` action: do not suggest it again unless the evidence has
  changed a lot.
- An `open` action that still applies: keep it, with its key.

Send the analysis:

```json
{"session": "...", "model": "...", "since": "<window.since>", "until": "<window.until>",
 "project": "<slug, only when you passed --project>",
 "headline": "...", "summary": "...",
 "causes": [{"key": "...", "title": "...", "explanation": "...", "prevention": "...", "memories": ["..."]}],
 "actions": [{"key": "...", "kind": "trigger", "title": "...", "why": "...", "causes": ["..."],
              "memory": "...", "trigger": {"tool": "Bash", "command": "...", "mode": "warn", "message": "..."},
              "instruction": "..."}],
 "memories": [{"name": "...", "verdict": "not-heeded", "note": "..."}]}
```

```
seam mishaps analysis --file <path>
```

The server counts the reports, impacts and causes in the window itself.
Write words, not tallies.

## 4. Report back

Tell the owner:

- the headline;
- how many reports you rated, and their impacts;
- the top three actions;
- the console path that the `analysis` command printed.

Keep it short. The console holds the details, a copy button for each action,
and the place to mark an action done.

## Unattended runs

A scheduled run uses `--since last`, so each run picks up where the last
analysis ended. It never asks a question and never waits for an answer.

If more than 200 reports wait, rate the oldest 200. Then save the analysis
with `until` set to one second after the newest report you rated. The next
run starts from there. Say in the summary how many reports were left for the
next run.

If nothing waits, save nothing. End the run with a line that says so.
