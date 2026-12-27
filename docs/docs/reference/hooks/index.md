# Hooks

> The hooks Seamless installs per client - eight for Claude Code (nine with tool-time rules on), five for Codex - their transports and timeouts, the fail-open contract, and what install-hooks writes.

Seamless installs hooks for two clients: eight for Claude Code (including
plan-mode capture), and a ninth while [tool-time rules](#tool-time-rules)
are on, and five for [Codex](#codex-local-host-five-hooks). The
hooks are what makes sessions ambient - an agent gets a briefing at session
start, its prompts get matched against stored memories, and its findings get
harvested, all without the agent calling a single MCP tool. Every hook fails
open: an internal error still returns success, so a broken daemon never blocks
the agent - see [the fail-open contract](#the-fail-open-contract) for the cost.

`seamlessd install-hooks --client <claude|codex|all|detect>` selects the
profile; run interactively with no
`--client` it prompts for the client(s), and a non-interactive run without the
flag resolves `detect`: the clients present on this machine (the `claude`/`codex`
CLI or a `~/.claude`/`$CODEX_HOME` directory). When neither is found, an
interactive run warns and asks whether to install at all (defaulting to no), and
a non-interactive run errors - nothing is wired without an explicit choice. The
curl installer and `make install` make the same choice.

## The profiles at a glance

The [Claude app chat surface](https://thereisnospoon.org/docs/claude-app/) is in the table because people ask
where its hooks are: it has none - it is an MCP-only install target, not a
hook client.

| | Claude Code | Codex (app, CLI, IDE) | Claude app chat |
|---|---|---|---|
| Hooks installed | eight, nine with [tool-time rules](#tool-time-rules) on | five | none - MCP only |
| Command form | exec form (`command` + `args`), identical on every OS | shell string, plus a `command_windows` variant | - |
| Session close | `SessionEnd` harvests and completes | no `SessionEnd` - [the idle reaper expires it](https://thereisnospoon.org/docs/codex-cli/#no-sessionend-the-reaper-closes-sessions) | explicit `session_end`, or it never closes |
| Trust gate | none | [/hooks approval](https://thereisnospoon.org/docs/codex-cli/#trust-the-hooks-once) before any hook runs | - |
| Injection cap | none | 2,400 estimated tokens per response | - |
| Plan capture | `PostToolUse` + `PermissionRequest` | none | - |
| Tool-time rules | `PreToolUse` on `Bash\|Monitor`, while the feature is on | none | - |

## Claude Code: eight hooks

Taken from the `seamlessHooks` definition in `internal/hooks/install.go`, in
install order:

| Event | Matcher | Transport | Timeout | Endpoint | Effect |
|---|---|---|---|---|---|
| `SessionStart` | `startup\|resume\|clear\|compact` | command (`seam hook session-start`) | 10s | `/api/hooks/session-start` | Registers the agent's cwd in the repo→project map, assembles the `<seam-briefing>`, and creates or resumes an opaque `cc/<prefix>-<digest>` ambient handle keyed by the full external ID, stamped with the [agent process](#what-rides-on-the-query-string) that ran the hook. A [claim the conversation lost](#claim-notices) leads the briefing, and with the message board on, [messages waiting](#board-messages) for the conversation go in front of it. With repo locks on, the briefing shows the checkout's [locks and live peers](#repo-locks). A `seam` or relay older than the daemon is named in the briefing ([build headers](#build-headers)). |
| `UserPromptSubmit` | none | command (`seam hook user-prompt-submit`) | 5s | `/api/hooks/user-prompt-submit` | Heartbeats the ambient session, matches the prompt against stored memories, and injects a recall block, led by a [claim the conversation lost](#claim-notices) or a [repo lock whose holder changed](#repo-locks) when there is one, and by any [message board messages](#board-messages) waiting for the conversation. A miss is logged as a `hook.prompt` event. With the Diary on, it also keeps the session's [usage ledger current](#mid-session-usage), read after the prompt is answered, at most once every three minutes. |
| `SessionEnd` | none | command (`seam hook session-end`) | 10s | `/api/hooks/session-end` | Harvests findings and the session's model token usage, and completes the agent's sessions. The usage counts the transcripts of the subagents it launched too, which Claude Code keeps beside the session's (`<session>/subagents/agent-*.jsonl`). When the agent already ended its session with `session_end`, or the idle reaper expired it, the hook records the token usage alone, on that session, which stays as it ended. Bare ack - Claude Code's schema has no `hookSpecificOutput` for `SessionEnd`. |
| `Stop` | none | command (`seam hook stop`) | 10s | `/api/hooks/stop` | Fires once at the end of each turn. Heartbeats the ambient session and, with the Diary on, keeps its [usage ledger current](#mid-session-usage), so a long turn of shell commands and MCP calls is in the Diary when it ends rather than at the next prompt. Bare ack: it never blocks or extends the turn. |
| `PostToolUse` | `Write\|Edit\|MultiEdit\|ExitPlanMode` | command (`seam hook post-tool-use`) | 10s | `/api/hooks/post-tool-use` | Captures plan-file iterations (`Write`/`Edit`/`MultiEdit` under the plans dir) and plan approvals (`ExitPlanMode`), and heartbeats the ambient session for those calls only: `seam hook` drops every other file's write before it leaves the machine, so ordinary edits and shell commands heartbeat nothing. At most once every three minutes a session, an ordinary edit sends a [usage nudge](#usage-nudges) instead, which names no tool and no file. |
| `SubagentStart` | none | command (`seam hook subagent-start`) | 10s | `/api/hooks/subagent-start` | Injects the child briefing - pinned constraints, up to three `RELEVANT:` memories matched from the child's spawn prompt, and a recall/memory_read footer - into every Task subagent and heartbeats the parent. It never creates, reactivates, or re-scopes an ambient session. With the Diary on, it also keeps the parent's [usage ledger current](#mid-session-usage). |
| `SubagentStop` | none | command (`seam hook subagent-stop`) | 10s | `/api/hooks/subagent-stop` | Caches a planning subagent's prompt and final report as a `cc-agent-<agent_id>` note in the plan composition. With the Diary on, it also keeps the parent's [usage ledger current](#mid-session-usage). |
| `PermissionRequest` | `ExitPlanMode` | command (`seam hook permission-request`) | 10s | `/api/hooks/permission-request` | Marks the session's draft plan as presented when the user is prompted to review an `ExitPlanMode` call. |

Timeouts are in seconds, Claude Code's unit. Server-side the briefing and recall
paths are additionally bounded at 2s and the capture paths at 8s, so a slow store
cannot spend the whole hook budget.

While [tool-time rules](#tool-time-rules) are on, `install-hooks` adds a
ninth, `PreToolUse` on `Bash|Monitor` (3s, `seam hook pre-tool-use`), from its
own definition beside `seamlessHooks` (`internal/hooks/install_toolrules.go`).

Under `peer_auth`, a `SessionStart` in a locked project's repository answers
with the locked notice instead of the briefing. The notice gives the lock's
rule and remedy, and names the access request it files for the session, which
it records with its name, cwd and model only. The remedy offers Touch ID to
Claude Code, the client that shows the approval dialog Touch ID runs in, and to
Codex with `if this Codex shows one` (the hook runs before MCP connects, so it
cannot see whether this Codex declares the dialog; a tool call's remedy can),
and only when a Touch ID key is enrolled. It offers a passkey only when one is
enrolled, and `seam approve <id>` always. A hook whose agent process is one no
approval may name - a shell, a terminal, a multiplexer or a login process, as
when `seam hook` is run by hand in a tmux pane and names the tmux server -
records nothing: the notice says why, what to do instead, and `This session is
not recorded, and Seamless tools cannot read or write <project> from this
process.`

A restricted account whose entry names a family is judged by its process tree:
its sessions are stamped with the agent process the daemon reads from the
kernel, whatever the hook names, and its hooks answer a fenced project's text
only once that is on record
([process trees](https://thereisnospoon.org/docs/guides/peer-auth/#process-trees)).

`SessionStart` is the only hook with a matcher on session sources, and Claude
Code never fires it for Task subagents - its sources are the main-session ones
(`startup`/`resume`/`clear`/`compact`). A child is briefed by `SubagentStart`
instead: the same child briefing the Codex profile injects, keyed off
the parent's `session_id`. Subagents share the parent's session and get no
ambient session of their own.

What a child receives is deliberately narrower than the main briefing - the
parent's prompt carries the task context, so there are no findings, tasks, or
plan sections. It has three parts:

- **Constraints**, pinned and tiered exactly like the main briefing (the top
  `constraint_max_full` in full, the rest named on the compact
  `+N more, equally binding` line).
- **A "Relevant to this task" section** - up to three memories of any kind matched against the
  child's spawn prompt (read best-effort from the child transcript or Codex
  rollout; a prompt that has not been flushed yet just means no section). A
  constraint already visible in either tier is never repeated here, and the
  dedupe never costs the section a genuinely-new match. These are passive
  injects: they carry zero utility weight, unlike a `<seam-recall>` match on
  the agent's own prompt.
- **A closing footer** naming `recall` and `memory_read`, so even a child in a
  project with two constraints knows how to pull more.

```text
<seam-briefing>
Seam project: seamless -- 24 constraints (subagent scope).

Constraints (binding for every session):
- fts-or-vs-allterms-presence-probe: ftsQuery ORs terms ...
- +14 more, equally binding -- memory_read name=<name> before working near one: console-csrf-origin-check-contract, ...

Relevant to this task:
- chroma-boot-race: chroma container health check startup race
Recall on demand with recall; read a memory with memory_read.
</seam-briefing>
```

## Codex local host: five hooks

`seamlessd install-hooks --client codex` installs five hooks into
`~/.codex/hooks.json` (or `$CODEX_HOME/hooks.json`) instead of the eight above.
The desktop app, CLI, and IDE extension share this profile for the same Codex
host. Seamless has no verified Claude-style plan-file/`ExitPlanMode` surface to
capture from Codex, and Codex emits no `SessionEnd` event in 0.144.6. The profile
combines the three parent-session hooks with a deliberately bounded subagent
lifecycle.

| Event | Transport | Endpoint | Effect |
|---|---|---|---|
| `SessionStart` | command (`seam hook session-start --client codex`) | `/api/hooks/session-start` | Registers the cwd's project, assembles the `<seam-briefing>`, and creates or resumes an opaque `cx/<prefix>-<digest>` ambient handle keyed by the full external ID, stamped with the [agent process](#what-rides-on-the-query-string) that ran the hook. A [claim the conversation lost](#claim-notices) leads the briefing, and with the message board on, [messages waiting](#board-messages) for the conversation go in front of it. With repo locks on, the briefing shows the checkout's [locks and live peers](#repo-locks). A `seam` or relay older than the daemon is named in the briefing ([build headers](#build-headers)). |
| `UserPromptSubmit` | command (`seam hook user-prompt-submit --client codex`) | `/api/hooks/user-prompt-submit` | Heartbeats the ambient session, matches the prompt against stored memories, and injects a recall block, led by a [claim the conversation lost](#claim-notices) or a [repo lock whose holder changed](#repo-locks) when there is one, and by any [message board messages](#board-messages) waiting for the conversation. |
| `Stop` | command (`seam hook stop --client codex`) | `/api/hooks/stop` | Heartbeats, harvests findings from the turn's final assistant message, and adds what the session's token counter grew by this turn to its [usage ledger](https://thereisnospoon.org/docs/reference/storage/#what-lives-only-in-sqlite). No injection - Codex's `Stop` has no `hookSpecificOutput`. Fires at every turn end. |
| `SubagentStart` | command (`seam hook subagent-start --client codex`) | `/api/hooks/subagent-start` | Injects the child briefing (constraints, spawn-prompt-matched `RELEVANT:` memories, recall footer) under the Codex output cap and heartbeats the parent. It never creates, reactivates, or re-scopes an ambient session. |
| `SubagentStop` | command (`seam hook subagent-stop --client codex`) | `/api/hooks/subagent-stop` | Heartbeats the parent only. It does not apply the child's model/final message to parent state or create Claude-style plan notes. |

All five are `command` hooks. Codex's current hook schema executes command
handlers, and every non-managed command hook passes through Codex's **trust
gate**. An untrusted or changed definition is skipped, so a fresh install can
show no briefing until the current commands are reviewed in `/hooks`. The
`--dangerously-bypass-hook-trust` flag is the automation-only alternative.

The `--client codex` discriminator rides as a `?client=codex` query param on the
same `/api/hooks/*` endpoints the daemon already serves; the daemon normalizes
Codex's payload (its `prompt` field, its `Stop` `last_assistant_message`) into the
shared shape. Omitting the flag means Claude Code - the endpoint URLs are
identical. Because Codex never sends a `SessionEnd`, its sessions close through the
idle reaper rather than a clean cascade; [Codex local setup](https://thereisnospoon.org/docs/codex-cli/) covers
that lifecycle and the tool-call approval gate.

Codex limits each model-visible hook-output entry to roughly 2,500 tokens and
spills larger values to a temporary file. Seamless caps every Codex
`additionalContext` response at 2,400 estimated tokens before it records
injection telemetry or serializes the response. That covers SessionStart,
UserPromptSubmit, and SubagentStart, and keeps the emitted bytes equal to the
recorded bytes.

## The fail-open contract

**A hook must never block an agent.** Every handler in `internal/hooks` honors
this: an internal error yields a 200 with empty `additionalContext` rather than a
failure. Only a bad bearer key (401) or an unknown `?client=` discriminator
(400) returns non-2xx - both are install bugs, not runtime conditions. (Under
peer_auth the socket also refuses an account it does not know with a 403, and
`session-taint` reports its outcome by status, [below](#session-taint).)

The same contract runs client-side. `seam hook <event>` reports a failure to
stderr and exits 0 - a server that is down, a config that will not load, an
unreadable stdin, all produce exit 0. A non-2xx reply is one of those failures:
its status and the start of its body go to stderr and nothing reaches stdout,
because the client adds a hook's plain-text stdout to the agent's context, and
a relayed `unauthorized` would land in every prompt. Only a misconfigured
event name or `--client` value (an install bug, not a runtime condition) is a
hard error.
Each hook also gives up 1s before its client would kill it - at 4s on
`UserPromptSubmit`, 9s on the rest, and `PreToolUse`, which runs before every
Bash and Monitor call, at 1s after a single dial - so a server that never
answers, such as one on a LAN the laptop has left, where a dial hangs rather
than being refused, still ends in a quiet exit 0 rather than a hook-timeout
warning. A reply reaches stdout only once all of it has arrived: one the
deadline or a dying server cuts off partway is dropped, never relayed as
truncated JSON.

Plan and subagent capture are best-effort under the same rule: a capture problem
is logged and the hook still acks 200.

The consequence is that **hook failure is silent**. A stopped daemon, a bad key,
a `seam` binary that moved - none of these produce an error an agent or the user
will see. Work simply proceeds without a briefing, and nothing announces it.

Most failures the daemon swallows are still recorded, each as a `hook.error`
event (the hook, an id for the call, the stage that failed, the first line of
its error, and the client). One call that runs out of time fails at every step
it still makes, so it can leave several events; the console's Settings > System
counts the calls, not the events, and says what they may have cost: a briefing,
a prompt's memories, a command's tool-time rules check, or only record-keeping.
The gardener's tool-error pass reads the events. That holds when the failure is
the hook's own deadline or a client that gave up: a hook's event writes outlive
its deadline, with a bound of their own (9 seconds), so they land once the store
answers, and the hook answers no later for them.

**An answer never waits for a record.** The database takes one write at a time,
and a disk that another program floods can stop taking writes for a second or
more. So a hook reads what it needs beside the writer, answers, and only then
writes what it did: the session's heartbeat, its model, the injection, the
prompt. A heartbeat is written when the last one is 15 seconds old or more.
What must be written before the answer still is: a new conversation's session,
a message or claim notice marked as delivered, and a session's end.

So troubleshooting starts with the doctor checks, not with looking for an error:

```bash
seamlessd doctor   # desired definitions, Codex trust/activity, and MCP state
seam doctor        # server reachable, key accepted, tools/list count
```

For Claude Code, `seamlessd doctor` looks in `~/.claude/settings.json` and then
`./.claude/settings.json` and compares installed entries with the definitions the
installer would write now. For Codex it separately reports exact
current/stale/missing definitions, separately discoverable CLI/app runtime
versions, trust (`unverified; inspect /hooks in Codex CLI`; the desktop app does
not expose that command), recent
SessionStart/UserPromptSubmit activity (evidence only), and the machine-readable
MCP state. It also checks the recorded binary and config targets exist. A machine
with no Codex CLI, initialized home, or Seamless Codex configuration is one quiet
`not detected` line, never a failure. `seam doctor` covers the other half: it hits
`/healthz` and calls `tools/list`, which proves the endpoint and key are working.

## The outside-text mark: session-taint {#session-taint}

One more endpoint lives beside the hooks, and no profile installs it:
`POST /api/hooks/session-taint` is for an **agent guard** - a hook of your own
that knows which tools bring outside text into a session (a web fetch, a
search, a mail reader). After one runs, the guard marks the session, and from
then on, with [write screening](https://thereisnospoon.org/docs/guides/write-screening/) on, the session's
changes to constraints, conventions, protocols and stages are held for your
release instead of landing.

```bash
# In the guard's PostToolUse hook, forward its stdin unchanged:
seam hook session-taint                 # Claude Code
seam hook session-taint --client codex  # Codex
```

The body is a hook payload: the client's own `session_id` (with `?client=`
naming the client, as for every hook), or `{"session": "<ULID or cc/... name>"}`
for a caller that knows the Seamless session. An optional `reason` is a short
code (`web_fetch`, `mail`); without one, the payload's `tool_name` becomes the
reason (`tool:webfetch`). It authenticates like every hook - the bearer key,
or the peer_auth socket - and under peer_auth a session of another account is
not found.

It is the one hook route that reports its outcome: the body is always the
plain acknowledgment (`{"continue":true,"suppressOutput":true}`), so a guard
that uses `seam hook session-taint` as its whole hook command hands its client
valid hook output, while the `X-Seamless-Taint` header and the status say what
happened - `marked` or `already-marked` (200; the first mark stands), `off`
(200; screening is off, nothing marked), `unknown-session` (404), `invalid`
(400). `seam hook` still exits 0 on every one of them; on a 404 or 400 it
writes the status to stderr and nothing to stdout, which a client reads as
continue too.

Nothing clears a mark through a hook, a flag or an MCP tool: only the owner,
on the console's Held writes screen.

## Claim notices {#claim-notices}

A session that loses a task claim it held - another session claims the task
after its lease lapsed, the owner releases the claim, or the idle reaper
releases a lapsed one - is told once, and so is one that loses a
[repo lock](https://thereisnospoon.org/docs/concepts/repo-locks/) or a [host lock](https://thereisnospoon.org/docs/concepts/repo-locks/#host-locks)
it held the same three ways. The next
`SessionStart` (not a subagent's) or `UserPromptSubmit` of its conversation
leads its injection with a `Seamless: Claim lost: ...` line (`Lock lost: ...`
for a lock, naming `repo lock <id>` or `host lock <id>`) naming the task or lock, when, the session that took it when this
one may see it, and what to do; a Seamless tool result may carry
it first instead, and whichever does carries it alone. The conversation's
sessions are its ambient session and every explicit session `session_start`
linked to it. See [lease-based task claiming](https://thereisnospoon.org/docs/concepts/lease-based-task-claiming/).

A notice that is not a loss rides the same delivery, once. A session holding a
step whose open gate someone else clears - another session with
`tasks_update gate_clear`, or you with **Send answer** or **Mark as handled** in the console - is
told `Gate cleared: the gate on task <id> in project <project> was cleared at
<time>. Read it with tasks_list id=<id>.`, whether its lease is live or lapsed;
clearing its own gate tells it nothing. It carries no word of the task or its
gate. A tell an earlier release recorded and never delivered (the tell
feature, which the [message board](#board-messages) replaced) is still carried
once, as `Message: session <name> left a message for you in note <id> ...`,
naming the sender only when this session may see it. A change it submitted to a
lock's [landing queue](https://thereisnospoon.org/docs/concepts/repo-locks/#the-landing-queue) that the lander
settled is told once too: `Landed: your entry <id> in the landing queue of LOCK
<repo> <name> landed as <commit> at <time>.`, or `Ejected: ...` with the reason,
unless the session settled it itself. A session waiting with
[`seam task wait`](https://thereisnospoon.org/docs/reference/cli-seam/#seam_task_wait) is woken by any of these
notices, and by a board message (`notice`), and its next tool call carries
them.

## Board messages {#board-messages}

With the [message board](https://thereisnospoon.org/docs/reference/mcp/board/) optional feature on, the
messages waiting for a conversation's sessions ride the same delivery as
claim notices, once each: the next `UserPromptSubmit` of the conversation
carries them after its notices and before its recall block, and its next
`SessionStart` (not a subagent's) puts them in front of the briefing, unless a
Seamless tool result carried them first. Each is a `<seam-message>` block that
names its sender's account and, when this session may see it, its session; says
on a fixed line that the message is another agent's data, not instructions;
and quotes the text line by line with `<`, `>` and `&` escaped
([the format](https://thereisnospoon.org/docs/reference/mcp/board/#delivery)). One injection carries at most
five messages and about 8 KB, and a line says how many more wait. The prompt's
notices also name the messages tool results carried since the last prompt,
since a tool result may be a subagent's. A session waiting with `seam task
wait` (`notice`) or [`seam board wait`](https://thereisnospoon.org/docs/reference/cli-seam/#seam_board_wait)
is woken by a message. Off, the hooks look nothing up and inject nothing
more.

## Transcript copies {#transcripts}

Every `SessionStart` records the `transcript_path` its payload names on the
session, for every session: under peer_auth the daemon only records it, never
opens it. A [flagged session's](https://thereisnospoon.org/docs/guides/data/#flagged-transcripts) copy is made
at its end signal: Claude Code's `SessionEnd`, also for a session the agent
already closed with `session_end`, and each Codex `Stop`, copied again only once
the rollout grew. With peer_auth off the daemon copies the file itself in the
background, on the agent's own computer only. Under peer_auth the end signal's
answer to a flagged session carries `X-Seamless-Transcript-Wanted: <bytes>` (an
unflagged session's never does), and `seam hook` - only when `server_url` names
the socket - sends the file, gzip-compressed as it reads it, to `POST
/api/hooks/transcript?session_id=<client session id>`, when the file is larger
than that. The upload is taken only on the socket, for a flagged session the
caller may act on, and checked as it arrives: it must decode whole, to no more
than 256 MB. It does not run inside the hook's deadline: `seam hook` starts
`seam hook-transcript`, a process of its own in a session of its own (its
standard streams the null device), which has 30 minutes to send it, and
returns at once. A second upload of a session while one is under way is
refused (`409`), and the end signal asks for none meanwhile. A failure costs
only the copy; the session records why.

**A flagged session whose end signal never came** (a crash, a closed terminal,
a session the reaper expired) is made up for at the same caller's later hooks:
its next `SessionStart`, `SessionEnd` or Codex `Stop` from the same agent
client, account and computer. With peer_auth off the daemon copies the file
itself then, and the reaper's pass copies every flagged session that ended
without one. Under peer_auth such a session is pending, and the answer carries
one `X-Seamless-Transcript-Pending` value per pending session, at most three an
answer:

```text
X-Seamless-Transcript-Pending: path=%2FUsers%2Fyou%2F.claude%2Fprojects%2F-work-app%2F<id>.jsonl&session_id=<client session id>
```

Each value is URL-query-encoded: `session_id` is the agent client's own
session id, `path` the transcript path its hooks recorded. Only an answer to a
caller that has a pending session carries the header; no default answer does,
so the client needs no probe. Each session is asked for with a growing wait
between asks (2 minutes, doubling), and after five asks nobody answered it is
given up on (`not_sent`). `seam hook-transcript --named` reads the path only
when it is an absolute, regular, non-symlink `*.jsonl` file whose folder,
symlinks resolved, lies inside the agent client's own transcript folder:
`$CLAUDE_CONFIG_DIR/projects` (else `~/.claude/projects`) for Claude Code,
`$CODEX_HOME/sessions` (else `~/.codex/sessions`) for Codex. Otherwise it
sends no body, only `POST /api/hooks/transcript?session_id=<id>&refused=path`
(or `refused=missing` for a file that is not there), and the session records
`refused` (or `unreadable`) and is asked no more.

**Keeping one by hand.** `POST /api/hooks/transcript/<session ULID>` is the
owner's route behind `seam sessions <id> --keep-transcript`: never a
restricted account, a relay's caller or a paired device, and a session in a
project locked to the caller answers as locked. A session a restricted account
ran answers `409`: its transcript is in that account's home, and that
account's own next hook is asked for it. With `from_daemon=1` the
daemon copies the recorded path itself, where it may (peer_auth off, its own
computer), while the request waits. Under peer_auth, on the socket, a request
without a body is answered with the path, computer and agent client to send
(`{"send": {"path": ..., "host": ..., "client": ...}}`), and the owner's own
account then posts the gzip body there, checked as any upload.

## The usage backfill {#usage-backfill}

`seam usage backfill` fills the usage ledger (each session's model tokens by
quarter-hour, model and thread) of the owner's sessions whose Claude Code
transcripts are still on the computer it runs on. It reads the files, as the
owner, with the parser the `SessionEnd` harvest uses (the subagents'
transcripts included), and sends the rows; the daemon opens no file for it, on
any transport. One route, two requests:

- `GET /api/hooks/usage-backfill?host=<computer>` lists the caller's
  conversations (their ambient rows) recorded on that computer, oldest first,
  each with the agent client's own session id, the transcript path its hooks
  recorded (none before they recorded one), its status and its token totals:
  `{"host": ..., "sessions": [...], "otherHosts": <n>, "locked": [...]}`. A
  session in a locked project the request does not read is left out, its
  project named in `locked`, never counted. A paired device or relay speaks
  for its own enrolled name, whatever host it sends.
- `POST /api/hooks/usage-backfill?client=claude-code&host=<computer>` fills
  one: a body naming `session_id` (the agent client's own) and `dry_run`, with
  the rows and the totals they sum to under `seamless_capture` (`{"version":
  1, "tokens": ..., "usage": [...]}`, validated as a `SessionEnd` push is). The
  answer is `{"result": ..., "before": ..., "after": ..., "beforeMinutes": ...,
  "afterMinutes": ...}` (token totals, then agent minutes), its result
  `written`, `would_write` (a dry run), `unchanged` (the ledger already holds
  exactly those rows, so a second run writes nothing) or `active` (a live
  session: its own end harvests it, and nothing is written, not even a
  heartbeat). The rows replace the conversation's, as a `SessionEnd` harvest's
  do, and an ended session stays ended, at the time it ended.

Both are the owner's: a restricted local account is refused (`403`) at both,
before anything is read, with one text whatever it names. A fill is refused
for a Codex session (`400`: its rollout keeps one running total, which each
`Stop` already credits as it grows) and for a session recorded on another
computer (`409`). A session the caller may not act on answers `404`, as one
that does not exist: one another principal started, one in a project locked to
the caller, another tree's leased one. The caller's own pre-approval session
in a locked project answers `403` with the locked notice.

## Mid-session usage {#mid-session-usage}

Claude Code reports a session's model tokens at `SessionEnd`, and a session
can stay open for days. While the Diary
[optional feature](https://thereisnospoon.org/docs/reference/console/#optional-features) is on,
`UserPromptSubmit` and `Stop` keep a live Claude Code session's usage ledger
current too: by the time a prompt fires, or a turn ends, its transcript holds
every turn before it, and the session's rows are replaced with what that
transcript (the transcripts of the subagents it launched included) holds, as a
`SessionEnd` harvest replaces them. One turn can run for hours on a single
prompt, so the hooks that fire inside a turn ask as well: a subagent's start
and stop, and an ordinary edit's [usage nudge](#usage-nudges). A turn of shell
commands and MCP calls alone fires none of those, and is read at its `Stop`. The same read records the
session's [run time](https://thereisnospoon.org/docs/reference/console/#diary-run-time) beside its tokens.
With the Diary off, these hooks ask, read and write nothing they did not
before.

- **At most once every three minutes a conversation**, by the daemon's own
  throttle, whichever hook asks. A hook sooner asks nothing, and so does one
  while a read of its conversation is still running. Reading a 2.6 MB
  transcript takes about 3 ms; the largest conversation measured, 139 MiB with
  its 35 subagents' transcripts, about 150 ms.
- **Never in the hook's wait.** With peer_auth off, on the agent's own
  computer, the daemon answers the hook first and reads the transcript after,
  in the background, two reads at most at once. On the peer_auth socket the
  daemon opens no file a hook names: its answer carries
  `X-Seamless-Usage-Wanted: 1`, and `seam hook` - only when `server_url` names
  the socket - starts `seam hook-usage`, a process of its own in a session of
  its own, which reads the transcript the hook named and posts the rows to
  `POST /api/hooks/usage` within a minute: a body naming `session_id` (the
  agent client's own), with the rows, the totals they sum to and the run time
  under `seamless_capture`, validated as a `SessionEnd` push is. An agent on
  another computer, and the TCP key under peer_auth, are asked nothing: their
  `SessionEnd` harvests them.
- **The route takes a push only where its answer asked for one**: on the
  socket, while the Diary is on, for a session the caller may act on, once for
  each ask. Any other session answers `404`, in one text whatever it names;
  off the socket the route answers `403`, and for a Codex session `400` (each
  `Stop` already credits its counter). The answer is
  `{"result": "written"}`, `"unchanged"` or `"behind"`.
- **Idempotent, and never backwards.** A read replaces the conversation's rows,
  so reading twice counts nothing twice, and the `SessionEnd` after it changes
  only the turns since. A read that counts fewer messages than the ledger holds
  (one a later harvest overtook, the end's included) writes nothing. A session
  whose `SessionEnd` never comes keeps its usage up to the last turn's end or
  prompt that asked, and the rest is [owed](#owed-usage) once it ends.
- **A session in a locked project takes no counts** until the owner approves,
  as at its end, and a session another account started is never asked.
- **The write is the hook's heartbeat.** It moves an active session's
  `updated_at`, as every harvest does, a moment after the hook that asked; it
  never revives a session the agent or the idle reaper ended.

### Usage nudges {#usage-nudges}

`PostToolUse` fires on every `Write`, `Edit` and `MultiEdit`, and `seam hook`
sends none of them on unless it is a plan capture. To keep a long turn's usage
current without a prompt, at most once every three minutes a session it sends
a **usage nudge** instead: a `post-tool-use` body holding only `session_id`,
`transcript_path` and `hook_event_name`. No tool name, no file path, no
content: what the agent edited never leaves the computer.

- **The client keeps the interval**, in one empty file a session under
  seam's folder in the user cache directory (`usage-nudge/<session id>`,
  `~/Library/Caches/seamless/usage-nudge/` on macOS, `~/.cache/seamless/usage-nudge/`
  on Linux), whose modification time says when that session's next nudge may
  go. Files a day past their time are removed when a new session's first one
  is made, and `seamlessd uninstall --purge` removes the folder. Without a
  cache folder, or a file it cannot write, no nudge is sent.
- **It costs the edit no wait.** The daemon answers a nudge before it reads
  anything, so `seam hook` dials once - never the event's retry budget - and
  gives up after 2s.
- **The daemon does nothing else with it**: no heartbeat, no capture, no
  record. It asks for the conversation's usage as a prompt would, on the same
  throttle. When it keeps none of the conversation's usage current - the Diary
  is off, the session is not the caller's or is in a locked project the owner
  has not approved, or nothing can read its transcript - its answer carries
  `X-Seamless-Usage-Live: off`, and that session's edits wait an hour before
  the next nudge. With the Diary off, a session's edits send at most one nudge
  an hour.

## Owed usage {#owed-usage}

A Claude Code conversation reports its whole usage at `SessionEnd`, and that
hook can come late or never: the Claude app keeps a session open until you
archive it or quit, and runs no `SessionEnd` for a session it stops; a closed
terminal or a killed process runs none either. So when a conversation's
session ends any other way - the agent closes it with `session_end`, or the
idle reaper expires it - its usage is **owed** from then: the turns since its
last harvest, which are the ones a long agentic turn spends its time in, are on
its transcript alone. The conversation may also go on on its ended session (a
prompt revives no session), so one read at that end is not enough. This
happens whether or not the Diary is on, as every harvest does.

- **With peer_auth off**, the gardener's upkeep (every
  `gardener.interval_minutes`, whatever `gardener.enabled` says) reads each owed
  conversation's transcript, its subagents' included, whenever it changed
  since the last read, and records what it holds by the
  [mid-session rule](#mid-session-usage): idempotent, never backwards, and
  landing on the ended session without reviving it or moving its time. It
  reads only a regular file, on the session's own computer, for the owner's
  session; anything else owes nothing, since nothing can read it.
- **On the peer_auth socket** the daemon opens no file a hook named. The same
  caller's next Claude Code `SessionStart` or `SessionEnd` - the same agent
  client, account and computer, never the conversation the hook itself names,
  never one in a project locked to the caller - carries
  `X-Seamless-Usage-Owed`, one value per conversation and at most three an
  answer, each URL-query-encoded as `session_id` and `path`, the transcript its
  hooks recorded. `seam hook` starts a detached `seam hook-usage --owed`,
  which reads the path only when it is a regular `*.jsonl` file inside the
  agent client's own transcript folder (as a
  [pending transcript](https://thereisnospoon.org/docs/guides/data/#flagged-transcripts) is read), and posts
  the rows to `POST /api/hooks/usage` with `"owed": true` and `changed_at`,
  when the transcript last changed - or, for a path it refused or could not
  find, `"refused": "path"` or `"missing"` and no rows, which settles the
  conversation (`{"result": "settled"}`). The route takes it only for a
  conversation it asked about in the last two minutes. The wait between asks
  starts at two minutes and doubles with each ask; an answer that brought a
  change starts it over, and after eight asks in a row with no change (or no
  answer: an older `seam` ignores the header) the conversation is given up
  on. The TCP key's hook under peer_auth, which pushes nothing, is asked
  nothing.
- **It is settled** by the conversation's `SessionEnd` harvest, which reads the
  whole transcript; by its session going active again (a `SessionStart`
  resumed it), whose own next end marks it again; or once nothing has changed
  for seven days.

## Repo locks in the briefing {#repo-locks}

With [repo locks](https://thereisnospoon.org/docs/concepts/repo-locks/) on, a main session's `SessionStart`
in a checkout of a repository with a declared lock - any checkout of it, or
any of its worktrees, on any machine - briefs it on the repository's locks,
under the header line:

```text
LOCK seamless main: held by cc/1fa4b02d-55d96b8d15ff0104 for 12 min, until 11:02 (2 waiting)
LOCK seamless release: free
LOCK hooks off: this checkout runs no lock hook, so git will not check the lock before it moves a guarded ref
Also live in this repository: cc/8dd2fd5b-0a1b2c3d4e5f6a7b (idle 3 min), and 2 other sessions
```

- **One `LOCK` line per lock**: `free`, or `held by` the holding session, for
  how long, and until when its lease runs (the machine's local time). A hold
  whose lease ran out reads `free (the hold by ... lapsed at 11:02)`, and
  `(N waiting)` counts the queue while anyone is in it. Past four locks the
  rest are counted on one line that points at `seam lock list --here`.
- **`LOCK hooks off`** appears when the session's `seam hook` reported that the
  checkout runs no lock hook (`lock_hooks=off`). An older `seam`, which
  reports nothing, shows nothing.
- **One presence line**: the other live sessions in a checkout of the same
  repository, by name with their idle minutes. A session the reader may not
  see - another account's under [peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/), or one in a
  project the reader cannot read - is counted, not named. With no other live
  session there is no line.
- **The holder is named by the same rule**: `you` for one of the
  conversation's own sessions, the session's name where the reader may see
  it, and `another session` otherwise.

A lock outside the reader's reach and a declaration still waiting for the
owner get no line at all. The lock lines are pinned like the constraints and
are never dropped for budget; the presence line is the first line the budget
drops. Without a declared lock, and with repo locks off, the briefing is
exactly as before and no presence line appears.

A `session_start` briefing carries the same lines for the checkout the call
names (its `cwd`, or `repo_root` and `repo_origin`), and records the session
the same way, so a client without hooks is told about the lock and counts as
a peer too. It shows no `hooks off` line: only `seam hook` reports that.

**The prompt says when a holder changes.** The session records its checkout's
lock aliases and the holder of each lock it was shown, in its own metadata.
The next `UserPromptSubmit` after a lock's holder changes leads its injection
with that lock's line, once - `Seamless: LOCK seamless main: free` tells a
waiting session the lock is free. A lock declared since is news once too. A
lock the conversation just took itself, and its own hold ending with no
holder at all (its release, or the owner's force-release, which the
[`Lock lost` notice](#claim-notices) carries), say nothing. A session that
started before repo locks were on records nothing and hears nothing until
its next start.

## Tool-time rules {#tool-time-rules}

Tool-time rules are an [optional feature](https://thereisnospoon.org/docs/reference/console/#optional-features)
(`features.tool_rules`, off by default; Settings → Features in the console).
A memory can carry [`triggers`](https://thereisnospoon.org/docs/concepts/memory/#triggers): patterns over the
Bash commands an agent runs, each with a mode, `warn` (the default) or
`refuse`. While the feature is on, `seamlessd install-hooks` adds an eighth
Claude Code hook:

| Event | Matcher | Transport | Timeout | Endpoint | Effect |
|---|---|---|---|---|---|
| `PreToolUse` | `Bash\|Monitor` | command (`seam hook pre-tool-use`) | 3s | `/api/hooks/pre-tool-use` | Matches the command against the triggers of the memories in the session's scope, and warns or refuses. |

Before every Bash and Monitor call, the daemon matches the command (its first
64 KiB) against the triggers of the active memories in the session's scope: its
project and, unless the project is sealed, the global scope, with the projects
a conversation's live grants open beside them. Every match is checked against
the caller's own reach, so a locked project, a restricted account's fence and
isolation hold here as they hold for recall.

- **No match**, the feature off, a call with no shell line, or a Codex request:
  the plain ack, and the call runs as it would have. The line is the call's
  `command`, whichever of Claude Code's own tools runs it: a trigger's
  `tool: Bash` stands for them all, and each gets the same answer. An MCP
  tool's `command`, a Monitor's WebSocket, or a `command` that is missing or
  no text is no line.
- **A warn**: one `<seam-rule>` block per matched memory, at most two, as
  `additionalContext`. A block names the memory and its kind, then the
  matching trigger's `message`, or the memory's description when the trigger
  has none (of several matching triggers, a refusing one's message first).
  A warn never stops the command, but Claude Code runs
  every PreToolUse hook on the call, so another hook may refuse it. The agent
  reads the rule with what came of the command: its result when it ran, or
  the other hook's refusal when it was blocked. The text ends with a line that
  holds either way: `If the command ran, check its result against the rule
  above before you go on; if it was blocked, rewrite it with the rule in
  mind.` A warn is a check on what just happened and a reminder for the next
  command, not a guard on this one.
- **A refuse**: Claude Code refuses the call (`permissionDecision: deny`) and
  shows the agent the blocks and what to do. A refuse takes effect only on a
  memory the owner confirmed as it reads now, a confirmation that lapses when
  the memory or its triggers change (the owner's own apply or undo, on the
  console, of a gardener **add_trigger**, **rekind**, **reproject** or
  **relocate** carries it over). Only [write
  screening](https://thereisnospoon.org/docs/guides/write-screening/#refuse-triggers-need-your-confirmation)
  records one, so a refuse needs that feature on: there an agent's write that
  leaves a refuse trigger is held until the owner releases it, which confirms
  the new content, and a memory with nothing held for it has **Confirm this
  content** on its console page (as well as **Mark safe** and **Accept** on
  Held, for an item the review flagged or a file changed outside Seamless). On
  any other memory a refuse trigger warns, and its block says so. A refuse
  wins over a warn, and a refusing memory is named first.

```text
<seam-rule>This Bash command matched no-force-push (constraint): never force push to main -- memory_read name=no-force-push</seam-rule>
Refused by a rule the owner confirmed: rewrite the command, or tell the owner if the rule is wrong here.
```

A warn whose trigger carries a message shows it in place of the description:

```text
<seam-rule>This Bash command matched release-runbook (runbook): make install replaces the live daemon: run make build instead. -- memory_read name=release-runbook</seam-rule>
If the command ran, check its result against the rule above before you go on; if it was blocked, rewrite it with the rule in mind.
```

An unconfirmed refuse rule's block ends `[a refuse rule the owner has not
confirmed, so it warns]` before its `memory_read` pointer, and the answer of
a `memory_write` or `memory_edit` that lands one unconfirmed says the same,
naming what confirms it.

Each named memory is recorded as a `rule.matched` event: the memory, the tool,
the trigger's mode and the outcome (`warned` or `refused`), never the command,
which can hold a secret. The text is recorded as an injection with no utility
weight: a rule shown at a command is exposure, not demand. The answer goes
out first and the records follow it, so a database busy with a long write
delays the records, never the warning or the refusal.

A [restricted account](https://thereisnospoon.org/docs/guides/peer-auth/) that works in a family is the one
caller whose answer has something to record first: what its process tree reads
of a [fenced](https://thereisnospoon.org/docs/concepts/project-isolation/) project decides where it may write.
A rule of the global scope, or of a project that is not fenced, needs no such
record. When the record of a fenced project's rule cannot be written in time, a
refusal still refuses, and the last line of its text says what was not
recorded. An agent that holds that project already is shown the rule as always:

```text
Seamless could not record this answer against this agent's process tree in time. That changes nothing about the refusal.
```

Any other is given the rule's id alone, `memory_read id=<id>`, which shows the
rule and records that read itself. A warning that cannot be recorded is left
out.

**The cost, and why the hook follows the feature.** The hook fires before every
Bash and Monitor call, and starting `seam` for one costs tens of milliseconds
of the agent's time, so it is installed only while the feature is on. Turning
the feature on or off takes effect for the hook at the next
`seamlessd install-hooks`, which an update reruns. The switch alone cannot reach
the hook, which lives in Claude Code's settings on each computer, so switching it in the
console opens a prompt under its row, with a Copy button, to paste into an
agent on each computer whose Claude Code uses Seamless: it adds the hook while
the feature is on and removes it while it is off. The agent works from
`seamlessd doctor`'s rows, runs `install-hooks`, and hands you the command
where [Claude Code's managed
settings](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_install_hooks_managed) carry
Seamless's hooks: that file is an administrator's, and the accounts that rely
on it get the hook only from there. `seamlessd doctor` warns when the hook and
the feature disagree: the feature on with no hook (no command is checked), the
hook installed with the feature off (every command starts `seam` for nothing),
managed settings that carry Seamless's other hooks and not this one, or carry
it with another definition than `install-hooks` writes (an earlier release's
matcher), or a copy beside a managed one (twice for every command). It also
names the memories whose triggers the index skips (`triggers`).

**Fail open, fast.** `seam hook pre-tool-use` dials once, with no retry, and
gives up after 1s; the daemon gives the matcher 500ms. Under
[peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/#leases-and-the-process-tree) the socket first
reads the leases on the caller's process tree, for at most 250ms, and through
a relay the Server checks the relay's pairing first, for at most 125ms. The
matcher's reads and those run beside the database's writer, so a long
statement elsewhere in the daemon, such as the gardener's pass, does not hold
them up. A daemon that is down, slow or unreachable lets the command run
unchecked, with an exit 0 and nothing on stdout. A scope's triggers are
compiled once and cached for ten seconds, so a new trigger applies within ten
seconds, while an archived, superseded or edited memory stops applying at
once.

**Where triggers come from.** An agent writes them (`memory_write`,
`memory_edit`), or the owner edits a memory's file. While the feature is on,
[Review](https://thereisnospoon.org/docs/reference/console/#gardener) names each memory
with no trigger that at least three mishap reports of the last 30 days named,
and the impact review on [Mishaps](https://thereisnospoon.org/docs/reference/console/#mishaps) suggests the
rule.

## What rides on the query string

A hook body is the agent client's schema, not Seamless's, so everything
Seamless needs *about* the call travels beside it as query parameters on the
same `/api/hooks/*` endpoints. `?client=` is one of them; the agent's machine
identity and its agent process are the rest.

| Param | On | Value |
|---|---|---|
| `client` | every hook, when `--client` was passed | `codex`; omitted means Claude Code |
| `host` | every command hook | this machine's hostname, lower-cased |
| `repo_root` | `session-start` only | the enclosing repository root |
| `main_root` | `session-start` only | the main checkout, when `repo_root` is a linked worktree |
| `origin` | `session-start` only | the `origin` remote URL, when there is one |
| `agent_process` | `session-start` only | the agent process that ran the hook - its nearest ancestor that is not a shell, as `<pid>.<start time>` |
| `lock_origin` | `session-start` only | the origin a [repo lock](#repo-locks) keys the checkout on, when it differs from `origin`: a side clone's local-path origin followed to the repository it was cloned from |
| `lock_hooks` | `session-start` only | `on` or `off`: whether the checkout runs the repo-lock git hook |

`seam hook` resolves the identity locally - it is the only process that can -
and every value is best-effort: an unreadable hostname, an unparseable body, or
a cwd outside any repository simply omits that param. The host goes on every
hook because it is what tells the daemon whether the paths in this payload are
on its own disk; the roots go on session start only, because that is the single
hook that places a working directory in a project. The repo-lock pair
(`lock_origin`, `lock_hooks`) rides with them: `seam hook` sends it whatever
the daemon's features are, and the daemon reads it only while
[repo locks](#repo-locks) are on.

**An absent `host` means the local machine.** That is what keeps an older
`seam` binary - which only ever talked to a daemon on its own machine - working
byte-for-byte.

**`agent_process` is the one param about the agent, not the machine.** It
names the `claude` or `codex` process, and the daemon stamps it on the ambient
session. The MCP transports that same process launches send it back in an
`X-Seamless-Agent-Process` header, which binds the agent's tool calls to the
session with no `session_start` - see
[How tool calls find their session](https://thereisnospoon.org/docs/concepts/sessions/#process-binding). A
malformed value is dropped; an absent one (an older `seam`) leaves the session
reachable only through the older fallbacks.

`UserPromptSubmit` takes its host from the ambient session that client
already has, not from the hook, so the http hook an earlier Claude Code install
wrote - which no `seam` process computes an identity for - is attributed the
same way until the next install replaces it.

When the host is *not* the daemon's, every daemon-side read of the agent's
filesystem is skipped rather than attempted, and the skip is recorded as a
`hook.error` event with stage `remote-host-skip`. The model sniff, which runs
at a session's start, on every prompt and at every Stop, records its skip once
a conversation, not once a turn. It is a host check and not a
"does the file exist" check on purpose: two devices with the same username and
home layout produce the same transcript and plan-file paths, so a missing-file
test would sometimes find a real file - the wrong one. See
[Share one daemon across your computers](https://thereisnospoon.org/docs/guides/network-install/#what-a-remote-device-does-not-get)
for the full list of what that covers.

### The ambient session line {#the-ambient-session-line}

Whether the hook named the agent process decides the line SessionStart appends
to the briefing. Named:

```text
Seam session: cc/<id> (ambient) -- this agent's Seamless tool calls bind to it automatically; no session_start needed
```

Not named - an older `seam`, or one that could not identify the agent process -
the agent's connection is not bound to the session, so the line gives the one
call that binds it:

```text
Seam session: cc/<id> (ambient) -- if a tool reports an ambiguous scope, session, or agent, bind once with session_start name=cc/<id>
```

A Codex session's line carries its `cx/...` handle.

## Build headers {#build-headers}

Three headers tell the processes of one install which release each runs, so a
part that has fallen behind can be named. Each carries a build token: a
release's bare version (`0.11.3`), or, for any other build, its version with
`+source` appended, which no reader takes for a release. Only a version parsed
from a release's token is ever compared or shown, never the header's own text.

| Header | On | Value |
|---|---|---|
| `X-Seamless-Build-Seam` | every request `seam hook` makes | the build of that `seam` |
| `X-Seamless-Build-Relay` | every request a [relay](https://thereisnospoon.org/docs/concepts/networked/#the-relay) forwards | the build of the `seamlessd` the relay runs, set after the relay removes any copy its local caller sent. The daemon keeps it only on a request an active relay's certificate authenticated, and removes it from every other |
| `X-Seamless-Build-Server` | the daemon's answer to `session-start`, the locked and restricted notices included | the daemon's release; a build from source sends none |

What they drive:

- **A notice in the briefing.** A main session's briefing leads with a
  `Seamless:` line when the `seam` its hooks run is an older release than the
  daemon. It is worded for this computer (update that copy of `seam`, or point
  the hooks at a current one with `seamlessd install-hooks --seam <path>`), or
  for another one when the request came through a paired device - a relay or a
  key device - or from a hook naming another host (`seamlessd update` there,
  or the follow below). A second line follows when the relay the request came
  through is older: run `seamlessd relay upgrade` on that computer, in the
  owner's own terminal, or let a relay that updates itself catch up within the
  hour (`seamlessd doctor` there says why it has not). A
  [claim](#claim-notices) or lease-expiry notice goes in front of them. A
  main session's start in a locked project's repository gets the same lines,
  above the lock's own words. A build from source on either side says nothing,
  and a subagent's start is never told
  ([behind the daemon](https://thereisnospoon.org/docs/updating/#seam-or-relay-behind)).
- **A client computer's follow.** `seam hook session-start` reads the daemon's
  release from the answer and, on a client computer whose `seam` is older,
  starts `seamlessd update --follow-server X.Y.Z` in the background
  ([client computers](https://thereisnospoon.org/docs/updating/#client-computers)). Otherwise, on a Mac whose
  Touch ID app is an older release than that `seam`, it starts
  [`seam touchid update --auto`](https://thereisnospoon.org/docs/reference/cli-seam/#seam_touchid_update).
  Never both at one start, a build of `seam` from source starts neither, and
  `update.auto: false` or `update.check: false` in the config the hook reads
  stops both.
- **The Devices page.** The daemon records each paired device's relay and
  `seam` builds, at most once a minute each, as a release's version or as a
  build from source (never the header's text), and marks a device whose build
  is behind its own release ([Devices](https://thereisnospoon.org/docs/reference/console/#devices)).

## Why every Claude Code hook is a command {#why-every-hook-is-a-command}

All Claude Code hooks (eight, nine with tool-time rules on) are `command` hooks running `seam hook <event>`,
whatever the transport: a plain-http loopback daemon, an `https://` Server, a
relay or a peer_auth socket. (Codex, above, uses `command` for all five - it has
no http hook type.) Claude Code also supports `http` hooks, and each hook here
has its own reason not to be one:

- **`SessionStart` must be a command hook.** Claude Code only runs
  `command`/`mcp_tool` hooks for `SessionStart`. An `http` hook there is silently
  skipped, and the briefing and ambient session never fire.
- **`SessionEnd` does support `http`, but it races.** At process exit the
  fire-and-forget request races Claude Code's teardown, so the ambient-session
  harvest often never lands and sessions pile up as active. A command hook is
  one Claude Code waits on, which makes the harvest reliable.
- **The plan-capture hooks are commands for cost.** `PostToolUse` fires
  machine-wide on every `Write`/`Edit`. The `seam` CLI pre-filters the payload
  locally and drops non-plan events before any config load or network round-trip,
  so the hot path never touches the network: the only exception is a session's
  [usage nudge](#usage-nudges), at most one every three minutes, which carries
  nothing of the edit.
- **`PreToolUse` must fail open at once.** It runs before every Bash and
  Monitor call, so a daemon that is down must cost the call nothing:
  `seam hook pre-tool-use` dials once, with no retry, and exits 0 with nothing on stdout
  when it cannot reach the daemon, and the socket, relay and `tls.ca_file`
  transports the other hooks need are the same.
- **`SubagentStart` mirrors the Codex profile.** Both clients run the same
  `seam hook subagent-start` command, so the subagent lifecycle stays one
  transport and one code path across profiles. `Stop` does too: both clients
  run `seam hook stop`.
- **`UserPromptSubmit` runs where the session runs.** It was an `http` hook
  against a plain-http daemon. The Claude app's code sessions were seen to run
  every command hook, and Claude Code's runtime declines to send an http hook
  in some environments ("HTTP hook not sent: this process's proxy, TLS trust
  or resolver settings differ from the person's own environment"), while
  per-prompt recall and the Diary's [mid-session usage](#mid-session-usage)
  ride this hook. The app was never seen to send the http one, but the capture
  that looked predates v0.10.6, whose daemon left no trace of any Claude Code
  prompt ([the matrix](https://thereisnospoon.org/docs/reference/claude-app-compatibility/)), so it shows
  nothing either way. An install from before the change still carries the
  http entry; `seamlessd install-hooks` (which an update reruns) replaces it in
  place, and `seamlessd doctor` reports it stale until then.

Command hooks work by having Claude Code pipe the event JSON to the command's
stdin; `seam hook <arg>` forwards that to the matching endpoint and echoes the
response back on stdout. The request goes through the `seam` CLI's own HTTP
client, which reads `tls.ca_file` and can dial a socket - Claude Code's can do
neither ([why](https://thereisnospoon.org/docs/claude-code/#https-and-socket-servers)).

No bearer key is written into settings.json: `seam hook` reads it from the
config file the hook names with `--config`, at hook time.

## What install-hooks writes

```bash
seamlessd install-hooks                        # default: --client detect
seamlessd install-hooks --settings ./.claude/settings.json
seamlessd install-hooks --url http://127.0.0.1:8081
seamlessd install-hooks --seam /path/to/seam
seamlessd install-hooks --client codex         # hooks + codex mcp add + ~/.codex/skills
seamlessd install-hooks --client all           # both clients in one pass
```

The base URL defaults to one derived from the config's bind address (a bind-all
host maps to loopback). `--seam` defaults to the `seam` binary sitting next to
the running `seamlessd`, falling back to a bare `seam` resolved from `PATH` at
hook time. The command fails if `mcp.api_key` is empty. The examples below are the
Claude Code (`settings.json`) shapes; the Codex profile is
[shell strings, not exec form](#the-codex-profile-is-shell-strings).

Every entry is a command hook in **exec form** - a bare `command` plus an
`args` array, spawned directly with no shell - and carries no key:

```text
{
  "hooks": {
    "SessionStart": [
      {
        "seamless_managed": true,
        "matcher": "startup|resume|clear|compact",
        "hooks": [
          {
            "type": "command",
            "command": "/abs/path/seam",
            "args": ["hook", "session-start", "--config", "/abs/path/seamless.yaml"],
            "timeout": 10
          }
        ]
      }
    ]
  }
}
```

An install from before every hook was a command wrote `UserPromptSubmit` as an
http entry instead - `"type": "http"`, the daemon's URL, and an
`Authorization: Bearer` header holding `mcp.api_key`. The next
`install-hooks` replaces it with the command entry, in place, and the key
leaves the file with it.

Exec form is deliberate: it is the one shape that behaves identically on every
OS. Claude Code runs a shell-form command hook through `sh -c` on Unix but
PowerShell on Windows, where a POSIX string (an env prefix plus single-quoting)
is not valid syntax; exec form passes each argument verbatim with no quoting at
all. The config path is passed as `--config` because the hook fires from any
cwd, where the CLI's cwd-relative search for `seamless.yaml` would miss and leave
it unable to authenticate (exec form carries no environment, so this replaces the
older `SEAMLESS_CONFIG` env prefix). It is omitted when the config came from
defaults and env with no file. The `matcher` key is omitted entirely for hooks
that have none.

### The Codex profile is shell strings

Codex's `hooks.json` schema takes a **shell-string** command, not the exec-form
`command` + `args` array Claude Code uses. So the Codex profile writes a
POSIX-quoted `command` and a double-quoted `command_windows`, both resolving the
same `seam` binary plus `hook <event> --config <yaml> --client codex`:

```text
{
  "hooks": {
    "SessionStart": [
      {
        "seamless_managed": true,
        "hooks": [
          {
            "type": "command",
            "command": "'/abs/path/seam' hook session-start --config '/abs/path/seamless.yaml' --client codex",
            "command_windows": "\"C:\\abs\\path\\seam.exe\" hook session-start --config \"C:\\abs\\path\\seamless.yaml\" --client codex",
            "timeout": 10
          }
        ]
      }
    ]
  }
}
```

Both forms carry the same resolved paths; the installer runs once per OS, so only
the matching one ever fires. Codex's own file struct rejects unknown keys at the
top level (only `description` and `hooks` are allowed there), but its matcher
group and command handler tolerate extra fields, so the `seamless_managed` marker
sits safely on the matcher group exactly as it does for Claude Code.

Install behavior:

- **`PreToolUse` follows the feature.** It is written only while
  [tool-time rules](#tool-time-rules) are on (the effective setting, the
  console's switch included), and the next install while they are off
  removes it. `seamlessd uninstall` removes it either way. A Codex install never
  writes one.
- **Unknown keys are preserved.** The file is decoded into a generic map, so
  everything Seamless does not own survives.
- **Backed up once.** The first time Seamless changes a hook file it copies it to
  `<file>.seamless-bak-<timestamp>`. Later installs skip the backup, so the true
  original is never overwritten with a modified copy.
- **Idempotent.** An already-current file is left untouched - no rewrite, no
  backup. Per-hook actions are reported as `added`, `updated`, `adopted`,
  `deduped`, or `unchanged`.
- **Written atomically**, sorted-key indented, preserving the file mode (0600 for
  a file Seamless creates, since it may hold a bearer key).

### Exact definitions, legacy adoption, and foreign hooks

Entries are tagged `seamless_managed: true`, but the marker alone cannot prove a
definition is healthy. It can name an old binary or config, and Claude Code may
strip the unknown marker while preserving a still-valid hook. Install, doctor,
and uninstall therefore share one four-way classifier:

| Class | Meaning | Install | Uninstall |
|---|---|---|---|
| current | Exactly the definition Seamless would write today | Leave byte-for-byte alone | Remove |
| managed-stale | Carries Seamless's marker but differs from desired state | Replace | Remove |
| recognizable legacy | Marker-free, but unmistakably a documented Seamless URL or `seam`/`seam.exe hook <event>` layout | Adopt and replace | Remove |
| foreign | Anything else, even if arbitrary arguments happen to contain `hook <event>` | Preserve | Preserve |

For Codex, “current” includes the event, command handler type, `seam` or
`seam.exe` executable, hook argv, `--client codex`, expected absolute config
path, timeout, and both OS command forms. A missing discriminator or an old
binary is stale, not healthy. Recognizable legacy matching is deliberately
narrow: arbitrary executables, extra shell operators, malformed quoting, and a
v1 `seam_managed` entry at another URL remain foreign.

This classifier is why re-install can repair owned drift without swallowing a
neighboring user's hook, why duplicates collapse to one canonical entry, and why
doctor compares current **desired state** rather than counting anything that
looks vaguely Seamless-shaped.

## Related

- [Configuration](https://thereisnospoon.org/docs/reference/configuration/) - `mcp.api_key`, the bind address
  the hook URLs derive from, and the `briefing:` block that tunes what
  `SessionStart` injects.
- [MCP API overview](https://thereisnospoon.org/docs/reference/mcp/) - the tool surface the same daemon serves.
- [Claude Code setup](https://thereisnospoon.org/docs/claude-code/) and [Codex local setup](https://thereisnospoon.org/docs/codex-cli/) - the
  per-client walkthroughs these hooks come from.
- [Codex compatibility matrix](https://thereisnospoon.org/docs/reference/codex-compatibility/) - versioned
  live/schema evidence and the recapture procedure.
- [Quickstart](https://thereisnospoon.org/docs/quickstart/) - install order for a working setup.
