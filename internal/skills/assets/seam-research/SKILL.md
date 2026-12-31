---
name: seam-research
description: "Run a systematic engineering investigation as a shared Seamless research lab. Use for repeated experiments whose expected and actual results must be compared or outlive the session, including flaky races, firmware bring-up, configuration sweeps, and performance tuning. Do not use for ordinary debugging where one fix ends the investigation."
---

# Run a Seamless research lab

A lab is a shared notebook of experiments. Each trial says what was changed,
what was expected and what happened, and it can never be edited or removed.
Three Seamless MCP tools keep it: `lab_open`, `trial_query` and `trial_record`.

The rule that makes it worth keeping: **no experiment starts before you have
looked at what is already known about it**, in this lab, in other labs, and in
the decisions saved in Seamless.

If those three tools are missing, the research feature is off. Tell the user it
is under Settings, then Features, in the Seamless console, and stop. Do not
imitate a lab with notes or memories.

## 1. Name the lab

Codex invokes this skill as `$seam-research <lab-name> <problem>`; Claude Code
invokes it as `/seam-research <lab-name> <problem>`. Use the arguments from the
user's invocation. Claude Code may also expand them here: `$ARGUMENTS`.

- The first word is the lab name when it reads as one, such as `dfu-timeout`
  or `boot-race`. The rest is the goal.
- When the arguments are a sentence ("why does boot hang"), all of it is the
  goal. Make a short, stable name from it and tell the user.
- A lab name alone resumes that lab.
- With no arguments, take both from the conversation and tell the user.

## 2. Open or resume the lab

Call `lab_open` with the name, and with the goal when it is new or has changed.
Read the whole answer before you plan anything:

- `similar_labs`: the lab is empty and one of these may be the one you meant.
  Open that one instead of splitting an investigation in two.
- `goal`, `trial_count`, `outcomes`: what is investigated and how far it got.
- `recent_trials`: the last ten. For a longer history call `trial_query` with
  `brief=true` and `limit=200`, then read the ones that matter in full.
- `prior`: what is recorded about the goal everywhere else. Section 3 says how
  to read it.

Tell the user in a few lines what is settled, what was ruled out and by which
trial, and the most useful next unknown.

## 3. Check what is known before every experiment

Call `trial_query` with `lab`, `brief=true`, and `about`: one sentence with what
you will change and what you expect. Its `prior` answers from all of Seamless:

- `decisions`: decisions, constraints and refuted beliefs. A constraint binds
  you. Do not test again what a decision settled or a memory refuted unless you
  have new evidence, and tell the user first when you do.
- `this_lab` and `other_labs`: trials close to yours. If one already answers
  your question, use its result instead of running it again.
- `knowledge` and `work`: gotchas, notes, tasks and what other sessions found.

The hits are the nearest things recorded, not proof that they apply. Open the
ones that could change your plan: `memory_read` for a memory, `notes_read` for a
note, `tasks_list id=` for a task, `trial_query lab=` for another lab's trials.
When nothing matches but you know another name for the subject, ask `recall`
with that name.

Then choose one:

- **It is answered.** Do not run it. Tell the user which trial or decision
  answers it, and go to the next unknown.
- **It was tried under other conditions.** Run it only if the difference
  matters, and name the difference.
- **It is new.** Run it.

`trial_record` answers with a note when this check was skipped.

## 4. Run the experiment

Settle these before you run it:

- **One change.** Name the variable you isolate and the trial you compare with.
  A new lab's first trial is the baseline: the unchanged system, measured.
- **Prediction.** What you expect, with a number where you can, how sure you
  are, and which result would prove you wrong.
- **Enough runs.** One run says nothing about a failure that comes and goes.
  To see a failure that comes once in N runs, plan about 3N runs: that many in
  a row without it is good evidence that it is gone. A trial is the whole set
  of runs, not one of them.

Then record it once, with `trial_record`, always passing `lab`: a subagent
shares your connection and may have opened another one.

- `title`: short and specific.
- `changes`: exact files, settings, commands or hardware changes, and the
  earlier trials or decisions it builds on, by title or name.
- `expected`: the prediction as you stated it before the run, unchanged.
- `actual`: what you observed, with measurements and the log lines that matter.
- `outcome`: `pass`, `fail`, `partial` or `inconclusive`.
- `metrics`: numbers and settings as an object, such as
  `{"runs": 90, "failures": 0, "delay_ms": 40}`. Use the same keys in every
  trial of the lab, since the filter matches exact values.

Record only after the result is in. If you give an experiment up, record it as
`inconclusive` with what blocked it. Compare expected and actual at once, and
tell the user about a surprise when you see it, not at the end.

## 5. Know when to stop

Agree on a limit with the user when runs are slow or cost money. Stop and say
where things stand when:

- the evidence answers the goal;
- three trials in a row did not change what you believe: the next step is a new
  hypothesis or a better measurement, not another run;
- the next useful trial needs something only the user can give.

## 6. Save what was settled

The next investigation finds your conclusions through the check in section 3,
so save them with `memory_write` as soon as the evidence settles something:

- `kind=decision` for a direction chosen, with the reasons and the alternatives
  you rejected;
- `kind=refuted` for a belief the trials disproved;
- `kind=gotcha` for a failure mechanism you found.

Name the lab and the supporting trials in the body, and put the words somebody
would search for in the description. When a trial overturns an earlier memory,
pass `supersedes`. Do not copy the trial log: it stays queryable in the lab.

## 7. Work with other agents

When the hypotheses can be listed, add one task for each with `tasks_add` and
`plan=<lab-name>`, which keeps them out of the project's main queue. Call
`tasks_claim` before testing one, so no two agents run the same experiment. If
Seamless reports an ambiguous actor, pass this session's `cc/...` or `cx/...`
handle from the briefing.

## 8. Leave it ready to resume

Close with what is settled, what is still unknown and the next trial worth
running. Use `session_end` with those findings when a handoff is needed. The lab
stays open: resume it with `/seam-research <lab-name>` in Claude Code or
`$seam-research <lab-name>` in Codex.
