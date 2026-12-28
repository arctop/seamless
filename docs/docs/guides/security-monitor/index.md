# Feeding a security monitor

> Tell a security monitor what your agents did - a metadata feed of events over a Unix socket and a commit-matching snapshot file, each a small versioned contract, both off by default.

A security monitor can see processes, files and connections. What it cannot see
is what your agents did inside Seamless. Seamless can tell it, in two
independent ways:

1. **A metadata feed of events.** Every event in Seamless's log - a memory
   written, a write held, a read refused, a session started - goes to a Unix
   socket the monitor listens on, as metadata: who, what, where, when and how it
   went, and never the content.
2. **A commit-matching snapshot.** One JSON file, replaced whole every few
   minutes, lists which sessions ran when and in which repository, which tasks a
   commit may name, and the commits agents recorded on each. A monitor watching
   a repository's main branch matches that branch's commits against it: a commit
   pushed from outside every agent session and every task is the one worth a
   look.

Both are optional and off by default, and off is exactly the earlier behavior:
no socket is dialed, no file is written, and no tool changes shape. Each is a
small generic contract, so any program that speaks it can be the monitor. Use
either or both.

| | Metadata feed | Commit-matching snapshot |
|---|---|---|
| Answers | What agents are doing, as it happens | Which commits came from tracked work |
| Delivery | HTTP/1.1 batches pushed to a Unix socket | One JSON file the monitor reads |
| Contract | Wire format `v` 1 | `kind` `seamless_feed`, `version` 1 |
| Carries | Kinds, codes, counts, sizes, flags and ids | Session names, task ids, repository names, times and commit ids |
| Needs | [Write screening](https://thereisnospoon.org/docs/guides/write-screening/) on, and `screening.feed_socket` | `commits.snapshot_file`; `commits.record` adds the commit ids |

## The metadata feed, version 1

With the feed on, the daemon reads its own event log, in the order events
landed, from a cursor it keeps in the spool, so a burst never loses an event.
Each event becomes one **frame**, and frames travel in **batches** to the
**consumer**, the program listening on the socket. The version is the `v` on
every batch header, limits answer and receipt, and it is 1.

Within a version a frame may gain an optional name, one that appears only where
it applies, as `actor.account` did for
[restricted accounts](https://thereisnospoon.org/docs/guides/peer-auth/#restricted-local-accounts). A consumer
ignores a name it does not know. Removing or renaming a name, or changing what
one holds, takes a new version.

### What a frame carries

One JSON object per line on the wire, wrapped here to read:

```json
{"time": "2026-11-02T01:16:54.977Z", "host": "build-host",
 "class": "agent", "activity": "memory_held", "severity": "medium", "outcome": "blocked",
 "actor": {"kind": "agent", "id": "4242.1730000000", "session": "cc/0a1b2c3d-4e5f6a7b"},
 "target": {"system": "seamless", "asset": "myapp", "path_class": "memory"},
 "fields": {"event_id": "01KX0000000000000000000020", "hold_id": "01KX0000000000000000000021",
            "item_kind": "memory", "kind": "constraint", "op": "write",
            "reasons": "instruction.override", "source_seq": 4812, "tool": "memory_write"}}
```

| Field | What it holds |
|---|---|
| `time` | When the event happened, UTC to the millisecond |
| `host` | The daemon's host name, lowercase |
| `class` | `agent`, `auth`, `file`, `config`, `finding` or `health` |
| `activity` | The event's kind as one word: `memory.held` becomes `memory_held` |
| `severity` | `info`, `low`, `medium` or `high` |
| `outcome` | `success`, `failure`, `blocked` or `unknown` |
| `actor` | Who acted: `kind` `agent`, with `session` the session's name and `id` its agent process (pid and start time); `kind` `user` with `id` `owner`; or `kind` `system` with `id` `seamless`. `account` names a restricted account (below) |
| `target.system` | `seamless` |
| `target.asset` | The project: its slug, `global` for the global scope, or a keyed hash (below) |
| `target.path_class` | The item kind, when the event has one |
| `fields` | The event's metadata |

`fields` comes from an allowlist of metadata keys, each with a pattern its value
must fit:

- **Codes and kinds:** `kind`, `item_kind`, `tool`, `op`, `hook`, `via`,
  `reason`, `surface`, `change`, `by`, `action`, `status`, `from`, `to`,
  `where`, `mode`, `step`, `outcome`, `proof`, `msg_type`, `schema`,
  `end_reason`, `reach` (`converse` for a board conversation a restricted
  entry's `converse` list asked for), `process` and `claimed_process` (a
  process as `<pid>.<start time>`).
- **Numbers:** `size`, `bytes`, `memories`, `notes`, `projects`, `added`,
  `failures`, `leases`, `grants`, `unlocks`, `duration_ms`, `repeats`, `items`, `safe`,
  `flagged`, `suppressed`, `item_count`, `emitted_tokens`, `recipients`,
  `dropped`, `message_count` (the messages a board conversation carried),
  `was_days` and `days` (how long the text given to agents was and is kept; 0 is
  for good).
- **Flags:** `held`, `quarantined`, `baseline`, `on`, `updated`, `truncated`,
  `is_error`, `ambient`, `favorite`, `matched`, `needs_owner`, `deletes_more`.
- **Ids:** `hold_id`, `released_hold_id`, `superseded_by`, `credential_id`,
  `to_session_id` (a board message's recipient), `from_session_id` (a board
  message's sender),
  `message_id` (a board message), `conversation_id` and
  `counterpart_session_id` (a board conversation and its counterpart), and
  `item_ids` joined with commas.
- **Lists of codes, joined with commas:** `verdicts`, `reasons`.
- **Versions:** `version`, `current_version`.

Beside those, an event's frame has `event_id` and, when the event names an item,
`item_id`. `access.refused` adds `target_project`, and
`settings.features_changed` adds one `feature_<name>` flag per feature, and
`settings.injected_text_changed` adds `holds_from`, when the choice holds: one
that deletes more waits a day. The
message board's events (`board.posted`, `board.delivered`, `board.refused`,
and a board conversation's `board.conversation_requested`, `_opened`,
`_closed` and `_expired`) and what each frame carries are in the
[board's reference](https://thereisnospoon.org/docs/reference/mcp/board/#events-for-monitors); the warrant
events (`warrant.requested` to `warrant.catalog`), with their class, severity
and fields, are in the [warrants guide](https://thereisnospoon.org/docs/guides/warrants/#events).

Nothing else reaches a frame, and a value that does not fit its pattern (free
text where a code belongs) is dropped. So a frame never carries arguments,
results, bodies, prompts, queries, names or titles.

**A restricted account names itself.** Every event recorded for a
[restricted local account](https://thereisnospoon.org/docs/guides/peer-auth/#restricted-local-accounts)'s
request carries `actor.account`, the account's name, whatever the surface (its
agents' tool calls, hooks and A2A recalls) and whatever the event: writes, held
proposals, task changes, session starts and ends, and refused reaches, its
refusal at the console's door included. In one of its sessions `session` is the
session's qualified name (`_example_agent:cc/...`, the name the console and
`seam` show); with no session bound the actor is `kind` `agent` with `account`
alone. An event filed under one of its sessions names the account even when
you caused it, as when you release or discard one of its proposals (those
frames carry `by` `owner` or `released_hold_id` in `fields`):

```json
{"time": "2026-11-12T09:00:00.000Z", "host": "build-host",
 "class": "auth", "activity": "access_refused", "severity": "medium", "outcome": "blocked",
 "actor": {"kind": "agent", "session": "_example_agent:cc/0a1b2c3d-4e5f6a7b", "account": "_example_agent"},
 "target": {"system": "seamless", "asset": "myapp"},
 "fields": {"event_id": "01KX0000000000000000000R01", "reason": "peer.unreachable", "source_seq": 4813,
            "surface": "mcp", "target_project": "h:401a93d78f42331c657f8eea", "tool": "memory_read"}}
```

Your own events never carry `account`, so your frames are exactly as they
were. An account's name is 1 to
64 of `A-Z a-z 0-9 . _ -`, not starting with `.` or `-`. A name outside that
pattern travels as `h:` and the first 24 hex digits of the name's SHA-256, so
the event still names the account. The hash is not keyed, so the monitor can
compute it from its own configuration, and the snapshot below names such an
account the same way. A session's name is 1 to 128 of
`A-Z a-z 0-9 . _ : / -` starting with a letter or digit, or, for a restricted
account's session, `<account>:` followed by such a name, 128 characters in
all. A session name outside both is left out; the frame still names the
account.

**A fenced project travels as a keyed hash.** A confidential or sealed project,
or one locked under [peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/), appears only as `h:` and 24
hex characters, in `target.asset` and in `target_project` alike. The key is
random and lives in the spool folder as `hash.key`, so a project's hash is
stable across restarts and a monitor can follow one project without learning its
name. Remove the key and every project's hash changes.

### Class, severity and outcome

Most events are class `agent`, severity `info`, outcome `success`. These are
not:

| Event | Class | Severity | Outcome |
|---|---|---|---|
| `corpus.drift` | `file` | `high`; `medium` for a missing file | `blocked`; `unknown` for a missing file |
| `lockdown.changed` | `config` | `high` going on, `medium` going off | `success` |
| `access.console_lock_changed` | `config` | `high` | `success` |
| `access.console_lock_failed` | `auth` | `high` when the ceremony's approval was sent for another project or direction (`reason` `mismatch`), or its passkey's counter did not increase (`counter`); `medium` otherwise | `failure` |
| `access.refused` | `auth` | `medium` | `blocked` |
| `access.device_paired` | `auth` | `high` | `success` |
| `access.device_pending`, `access.device_revoked`, `access.relay_decision` | `auth` | `medium` | `success` |
| `access.device_code` | `auth` | `low` | `success` |
| `access.phone_refused` | `auth` | `medium` | `blocked` |
| `access.phone_decision` | `auth` | `medium` | `success` |
| `access.phone_push` | `auth` | `medium` | `success` |
| `access.expired` | `auth` | `low` | `success` |
| `access.unanchored` | `auth` | `medium` | `success` |
| `access.reach_changed` | `config` | `high` when a list gained a project, `low` for the first start's record, else `medium` | `success` |
| `memory.held` | `agent` | `medium` | `blocked` |
| `settings.features_changed`, `project.isolation.changed` | `config` | `medium` | `success` |
| `settings.injected_text_changed` | `config` | `high` when it deletes more, else `low` | `success` |
| `family.changed` | `config` | `high` for a release, else `medium` | `success` |
| `task.approved` | `auth` | `medium` | `success` |
| `task.filed` | `agent` | `medium` | `success` |
| `update.failed` | `config` | `high` when the owner's signature that `update.release_signers` asks for was missing or wrong, else `medium` | `blocked` for that signature, else `failure` |
| `backup.restored` | `file` | `high` | `success` |
| `backup.failed`, `backup.restore_failed` | `file` | `medium` | `failure` |
| `backup.deleted` | `file` | `low` | `success` |
| `backup.created` | `file` | `info` | `success` |
| `memory.screened` | `agent` | `low` with a verdict, else `info` | `blocked` when held, else `success` |
| `memory.released`, `memory.discarded`, `corpus.confirmed`, `session.tainted`, `session.untainted` | `agent` | `low` | `success` |
| `hook.error` | `agent` | `low` | `failure` |
| `update.started`, `update.applied` | `config` | `low` | `success` |
| `update.available` | `config` | `info` | `success` |
| `corpus.reviewed` | `finding` | `info` | `success` |
| `tool.call` | `agent` | `info` | `failure` on a tool error, else `success` |
| `tool.repeated` | `agent` | `info` | `success` |
| `rule.matched` | `agent` | `medium` when the rule refused the command, else `low` | `blocked` when refused, else `success` |

Write screening's own events, and what each one's payload holds, are in
[its event table](https://thereisnospoon.org/docs/guides/write-screening/#events).

A `tool.repeated` frame stands for `repeats` calls that have no frame of their
own: one caller asked `tool` the same thing again and was answered the same
([repeated calls](https://thereisnospoon.org/docs/reference/console/#repeated-calls)). So a monitor that counts
calls adds `repeats` to the `tool.call` frames. A call that failed or was refused
is never among them, nor one that wrote.

A backup event's item is the backup's file name, which is not an id, so no
frame names the file. What the frames carry:

| Event | Fields |
|---|---|
| `backup.created` | `kind` (`scheduled`, `manual`, `before-restore`), `where` (`folder` or `local`), `bytes`, `memories`, `notes`, `projects` |
| `backup.failed` | `kind`, `where`, `reason` (a fixed word: `no-space`, `export`, `read-back`, `database`, `cancelled`, `unsafe-file`, `internal`, or `folder-` and the folder's state), and `failures`, the automatic streak, for a scheduled backup |
| `backup.deleted` | `kind`, `where`, `by` (`owner`, or `prune` for an old automatic backup) |
| `backup.restored` | `mode` (`replace` or `merge`), `kind`, `memories`, `notes`, `added` for a merge that added something, `by` (`console` or `cli`), `proof` (`owner`, `passkey` or `account`), and `credential_id`, the id of the approver passkey that approved it |
| `backup.restore_failed` | `mode`, `reason` (a fixed word), and `outcome` (`failed`, `expired`, `partial`) with `step` `apply`, or `step` `stage` when the restore could not be prepared |

A console lock change names its project as a keyed hash, as a locked
project's always is. What its frames carry:

| Event | Fields |
|---|---|
| `access.console_lock_changed` | `action` (`lock` or `remove`), `proof` (`passkey`, or `import` for an archive import), `by` `console` for a passkey's change, whose actor is then the owner, the approving passkey's id as `item_id`, and the `leases`, `grants` and `unlocks` a new lock ended |
| `access.console_lock_failed` | `action` and `reason`: `mismatch` (the finish named another project or direction than its ceremony's), `assertion`, `credential` (a passkey that is not enrolled), `counter`, `race` (another use of the passkey came first), `state` (the project changed since the ceremony began) or `error`. Only a ceremony that began records one |

The grant you give one agent tab of a restricted account
([tab grants](https://thereisnospoon.org/docs/guides/family-fences/#tab-grants)) ends at the tab's session
end, recorded as `access.revoked` with reason `session_ended`, or when its
length runs out. That end is recorded as `access.expired`, once per grant:
by the first judgment of the tab's requests after it or by the daemon's
upkeep, whichever comes first. The tab's account is on the frame's actor:

| Event | Fields |
|---|---|
| `access.expired` | `item_id` (the request), its project as the target (a keyed hash, as a fenced project's always is), `grant_id`, and `ended_at`, when the grant's length ran out |

A restricted account's reads are recorded against the processes the kernel
names ([process trees](https://thereisnospoon.org/docs/guides/peer-auth/#process-trees)). Two events
show a caller that does not fit that record; neither carries any text:

| Event | Fields |
|---|---|
| `access.refused`, reason `peer.claim` | A session start named an agent process other than the one the kernel's chain gives. The daemon used its own: `process` is that one, `claimed_process` the one named, with `surface` and `tool`. A script an agent runs that calls `seam` itself names the script, so one now and then is expected |
| `access.unanchored` | A fenced project's text was answered to a process tree with no agent program in it: a job that runs `seam` by itself, or a process that detached itself from its agent. Once for each job and project, however many times the job calls, and once more after the daemon restarts; one that could not be written comes with the job's next answer; `process` is the one at the top of the job. With `surface`, `tool`, and the project as the target |

### A restricted entry's lists {#restricted-entry-lists}

The lists of a [family-shaped entry](https://thereisnospoon.org/docs/guides/family-fences/#restricted-accounts-family-shapes)
that let an account's agents into a project's content or talk with a session
there - `control`, `grantable` and `converse` - are read from the config file
when the daemon starts, which is when one can change. Each start compares
every entry's three lists, a relay's entries included, with the ones the
previous start read, and records `access.reach_changed` once for each list
that differs. The first start that has no earlier record records every list
that is not empty, marked `baseline`. Turning peer_auth off reads as every
list emptied. A list's projects travel as keyed hashes, whatever their
isolation, so a monitor can match one against a conversation's
`target_project` without learning its name:

| Event | Fields |
|---|---|
| `access.reach_changed` | `entry_account` (the entry's account, a relay's as `h:` and its hash, `<name>@<relay>` being outside the pattern), `list` (`control`, `grantable` or `converse`), `old_projects` and `new_projects` (each project's keyed hash, sorted and joined with commas, `""` for none), `old_count`, `new_count`, `added` and `removed`, `baseline` for the first record, and `truncated` when a list was too long for its field, which then leaves the counts alone |

A change to a [fenced family](https://thereisnospoon.org/docs/guides/family-fences/) records
`family.changed`, and approving a proposed task records `task.approved`, one
per task. Their frames carry fixed words, ids and hashes, never a family's
name, a member's project or a task's text:

| Event | Fields |
|---|---|
| `family.changed` | `item_id` (the change), `kind` (`fence`, `attach`, `detach`, `role`, `level`, `flow_add`, `flow_end` or `unfence`), `preview_hash`, the hash the owner approved, `release`, `proof` (`passkey` or `confirm`), `by` (`console`, or `agent` for a tightening one of the owner's agents confirmed in the console), and `credential_id`, the approving passkey's id, for a passkey's change |
| `task.approved` | `item_id` (the task), its project as the target, `content_hash`, the task's hash as approved, `batch_id` and `batch_hash`, the approval's batch, `proof` (`passkey` or `confirm`), `by` `console`, and `credential_id` for a passkey's approval |

A [warrant executor's filing](https://thereisnospoon.org/docs/guides/warrants/#filing-tasks) records
`task.filed`, and every refused filing `access.refused` with surface
`tasks_file`, so a monitor sees attempts as well as filings. Neither frame
carries the task's title or body, or the refusal's sentence:

| Event | Fields |
|---|---|
| `task.filed` | `item_id` (the task), its project as the target, `warrant_id`, `executor`, `label` (the owner's name for the channel), `catalog`, `warrant_action`, `requester_account` and `requester_session_id` (who asked, from the warrant's record), `content_hash`, `title_bytes`, `body_bytes`, and `proposed` when the task landed held for the owner's approval |
| `access.refused`, surface `tasks_file` | `reason`, one of a closed set of codes: `not_claimed`, `receipted`, `expired`, `not_filing_action`, `already_filed`, `destination`, `size`, `params`, `no_valid_chain`, `converse` ([what each means](https://thereisnospoon.org/docs/guides/verify-a-warrant/#filing-tasks)); `tool` `tasks_file`, `executor`, `warrant_id` when the call named a stored warrant (never the executor's argument as sent), and `suppressed` when repeats of the same refusal were left out |

A run of `no_valid_chain` right after setup usually means the standing warrant
`file_tasks.under` names is not signed yet; later, that it lapsed or the owner
revoked it.

A [tool-time rule](https://thereisnospoon.org/docs/reference/hooks/#tool-time-rules) that matched an
agent's command records `rule.matched`, one event per memory the answer
named. Its frame carries `item_ids` (the memory), `tool` (`bash`), `mode`
(the trigger's, `warn` or `refuse`) and `outcome` (`warned`, or `refused` when
the command was refused), never the command.

### The two requests

Both are HTTP/1.1 on the socket, one request to a connection, and the feed waits
up to 30 seconds for an answer.

**`GET /v1/limits`** reads the consumer's limits, when the feed starts and
hourly after:

```json
{"v": 1, "frame_bytes": 16384, "batch_frames": 500, "batch_bytes": 1048576, "heartbeat_s": 300}
```

Those values are also the defaults, used until a consumer says otherwise. A
value that is missing, zero or negative keeps its default, and an answer that is
not status 200 or not version 1 changes nothing.

- **`frame_bytes`, `batch_frames` and `batch_bytes` only narrow what is sent.** A
  value above its default is the default. A `frame_bytes` below 1,024 is 1,024,
  and a `batch_bytes` below 4,096 is 4,096: below those a heartbeat would not
  fit in a frame, or a frame beside the header in a batch.
- **Each batch the feed starts keeps to them.** It holds at most `batch_frames`
  frames and `batch_bytes` bytes, header included. A frame longer than
  `frame_bytes`, or than one batch can carry, is never spooled and counts as
  dropped.
- **A batch spooled before the limits narrowed is sent as it is.** A batch is
  never rebuilt (see [How delivery behaves](#how-delivery-behaves)). A consumer
  that refuses it as too large discards it, and its frames count as dropped.
- **`heartbeat_s` may be any positive number of seconds.**

**`POST /v1/batch`**, with `Content-Type: application/x-ndjson`, sends a header
line and one frame per line, each ending in a newline:

```text
{"v":1,"batch":"<id>","frames":<n>,"dropped":<n>}
{ one frame }
{ one frame }
```

`batch` is 1 to 64 of `A-Z a-z 0-9 . _ : -`, starting with a letter or digit, and
never repeats. `frames` is how many lines follow. `dropped` is how many frames
the feed has lost that the consumer has not yet recorded.

### Receipts

The consumer answers each batch with a JSON receipt, and its `action` decides:

| `action` | HTTP status | What the feed does |
|---|---|---|
| `settle` | 200 | Deletes the batch, and subtracts the receipt's `dropped` from its count of lost frames |
| `retry` | The rule's | Keeps the batch and sends it again after backing off |
| `discard` | The rule's | Deletes the batch and counts its frames as dropped |

A settle carries the `batch` id, a `status` of `stored` or `duplicate`, the whole
numbers `frames`, `accepted`, `refused_count` and `dropped`, and a `refused`
list:

```json
{"v": 1, "action": "settle", "status": "stored", "batch": "<id>",
 "frames": 2, "accepted": 2, "refused_count": 0, "refused": [], "dropped": 0}
```

A retry or a discard names one rule, at that rule's status, and a retry may add
`retry_after_s`:

| `rule` | Status | `action` |
|---|---|---|
| `sender` | 403 | `retry` |
| `path` | 404 | `retry` |
| `method` | 405 | `retry` |
| `type` | 415 | `retry` |
| `version` | 400 | `retry` |
| `store` | 503 | `retry` |
| `size` | 413 | `discard` |
| `newline` | 400 | `discard` |
| `header` | 400 | `discard` |
| `frames` | 400 | `discard` |

Any other reply - no JSON, another version, another batch's id, a number
missing, a status that does not fit the action - counts as a retry: only a
receipt settles or discards a batch. A retry, or a consumer it cannot reach,
backs the feed off from 5 seconds, doubling to 5 minutes; a `retry_after_s` sets
the wait inside those bounds.

### How delivery behaves

- **One batch in flight**, oldest first, resent unchanged, byte for byte, under
  its id until a receipt settles or discards it, across restarts too.
- **A bounded spool.** While the consumer is down the feed spools to
  `feed_spool`: at most 10,000 frames and 8 MiB, the oldest dropped first and
  counted in the next header's `dropped`.
- **Heartbeats.** When nothing else is waiting the feed sends a heartbeat frame
  every third of the consumer's `heartbeat_s`, and never more often than every
  10 seconds: class `health`, activity `heartbeat`, with `interval_s`, `spooled`
  and `dropped_count` in `fields`.
- **A running count.** `fields.source_seq` numbers the frames the spool took, so
  a frame dropped from it shows as a gap.

## The commit-matching snapshot, version 1

One JSON object, whose `kind` and `version` name the contract. (`seamless_feed`
is the contract's name; this file is not the metadata feed.)

```json
{
  "kind": "seamless_feed",
  "version": 1,
  "host": "build-host",
  "taken_at": "2026-11-02T01:16:54.977Z",
  "since": "2026-10-03T01:16:54.977Z",
  "sessions": [
    {"id": "cc/0a1b2c3d-4e5f6a7b", "repo": "myapp", "started_at": "2026-11-01T09:00:00.000Z",
     "ended_at": "2026-11-01T10:30:00.000Z",
     "commits": ["1111111111111111111111111111111111111111"]},
    {"id": "cx/0f0f0f0f-1e1e1e1e", "repo": null, "started_at": "2026-11-02T01:00:00.000Z",
     "ended_at": null},
    {"id": "_example_agent:cc/5a6b7c8d-9e0f1a2b", "account": "_example_agent", "repo": "myapp",
     "started_at": "2026-11-01T11:00:00.000Z", "ended_at": "2026-11-01T11:40:00.000Z",
     "commits": ["3333333333333333333333333333333333333333"]}
  ],
  "tasks": [
    {"id": "01ARZ3NDEKTSV4RRFFQ69G5FAV", "repo": "myapp",
     "commits": ["2222222222222222222222222222222222222222222222222222222222222222"]},
    {"id": "01ARZ3NDEKTSV4RRFFQ69G5FAW", "account": "_example_agent", "repo": "myapp",
     "commits": ["4444444444444444444444444444444444444444"]}
  ]
}
```

| Field | What it holds |
|---|---|
| `host` | The daemon's host name, lowercase |
| `taken_at` | When it was built, UTC to the millisecond |
| `since` | The start of what it covers: `snapshot_window` before `taken_at`, or the start of the first session when that is later. A commit seen before it is outside the snapshot |
| `sessions[].id` | The session's name - the `cc/...` or `cx/...` on a briefing's `Seam session` line, or a `sess/*` name, and for a restricted account's session its qualified name (`_example_agent:cc/...`) - so a commit message that mentions it matches. A name outside the contract's pattern, or one another listed session already took, is replaced by the session's ULID |
| `sessions[].account` | The restricted account that started the session; left out for yours |
| `sessions[].repo` | The repository the session's working directory is in, or `null` |
| `sessions[].started_at`, `ended_at` | When it started, and when it ended - `null` while it is active. A session idle longer than `gardener.session_idle_minutes` and holding no live task claim has ended at its last activity, the end the idle reaper gives it: never at the moment it was reaped, and whether or not the reaper runs. One holding a live claim is still active, as the reaper keeps it |
| `tasks[].id` | A task's ULID, for a commit message that names one |
| `tasks[].account` | The restricted account behind the task: the one whose session recorded one of its commits (the earliest such record), else the one that created it, else the one whose words its text carries. Left out when none is, as for your own tasks |
| `tasks[].repo` | Its project's repository, when the project maps exactly one; left out otherwise |
| `commits` | The ids recorded on the session or task, oldest first; left out when there are none |

Which entries it lists: every session live at some point since `since`, and
every task that is open or in progress or changed since `since` (closing a
task and recording its commits both change it). Up to 100,000 of each: past
that, the sessions that ended earliest are left out and `since` moves past them,
so the snapshot still covers everything it claims to, and the tasks changed
least recently are left out.

It carries identifiers and times only: never a finding, a title, a body, a
path or a project slug.

**Names and patterns.** A session id is 1 to 128 of `A-Z a-z 0-9 . _ : / -`
starting with a letter or digit, or, for a restricted account's session, an
account name and `:` followed by such a name, 128 characters in all. An
`account` is the name, 1 to 64 of `A-Z a-z 0-9 . _ -` not starting with `.` or
`-`, or, for a name outside that, `h:` and the first 24 hex digits of the name's
SHA-256, as the metadata feed sends it.

**`account` within version 1.** `account`, and session ids in the qualified
form, appear only for sessions and tasks of a restricted account, so the
snapshot of an install that lists none under `peer_auth.restricted` (the
default) is exactly as it was. The check below holds every object to its
names, and a consumer that does the same must accept `account` as optional:
one that predates it refuses a snapshot listing a restricted account's work.

The daemon writes the snapshot as it starts and every `snapshot_interval` after.
Each write builds the whole document, checks it against the contract, writes it
beside the file and renames it into place, so a reader never sees half of one.
The check holds it to exactly the names above (the optional ones - `account`,
`commits` and a task's `repo` - may be absent or null), each value of its type
and on its pattern, no list past its bound, and no session id, task id or
commit in one entry given twice. A snapshot that would break the contract is not written, and
the last good file stays.

### Which repository a session is in

A session's repository is found from its working directory through the repo
map, exactly as its project is (the longest mapped path the directory lies
under, on the session's own host). The repository's name is the last segment
of its origin remote - `git@host:owner/myapp.git` gives `myapp` - or, with no
usable origin, the last segment of its path. Configure the monitor with the
same names. A working directory outside every mapped repository gives `null`,
and so does a name outside the contract's pattern.

A confidential or sealed project's repository is never named, and neither is
that of a project locked under [peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/). Their sessions
and tasks are still listed, with their recorded commits: sessions by name, with
their times and a `repo` of `null`, and tasks by id, with `repo` left out. A
monitor that matches by time cannot match those sessions; a recorded commit, or
one whose message names the session or task, still matches.

## Turn on the metadata feed

The feed is part of [write screening](https://thereisnospoon.org/docs/guides/write-screening/), so it needs
that feature on as well as a socket to deliver to:

```yaml
features:
  screening: true
screening:
  feed_socket: /path/to/consumer/ingest.sock
  feed_spool: /path/to/spool               # default <data_dir>/feed
```

`SEAMLESS_SCREENING_FEED_SOCKET` and `SEAMLESS_SCREENING_FEED_SPOOL` override
the two paths, which expand a leading `~` and must be absolute. They are read at
start, so restart the daemon after a change. The feature itself can also be
[turned on from the console](https://thereisnospoon.org/docs/guides/write-screening/#turn-it-on), and takes
effect without a restart.

With no socket set the feed never starts. With a socket set and the feature off
it sends nothing, and turned on again it starts from the newest event rather
than replaying the gap.

The spool folder is the daemon's alone. It is created `0700`, and the feed
refuses one that is a symbolic link and, on macOS and Linux, one its group or
others can reach or another account owns. A feed that cannot start leaves the
daemon serving without it, and the log says `metadata feed not started`.

## Turn on commit records and the snapshot

```yaml
commits:
  record: true                                               # offer the commits argument
  snapshot_file: /path/to/outbox/snapshot-seamless_feed.json # write the snapshot here
  snapshot_interval: 5m                                      # default 5m, from 30s to 24h
  snapshot_window: 720h                                      # default 30 days, from 1h to a year
```

Each key has an environment override: `SEAMLESS_COMMITS_RECORD`,
`SEAMLESS_COMMITS_SNAPSHOT_FILE`, `SEAMLESS_COMMITS_SNAPSHOT_INTERVAL` and
`SEAMLESS_COMMITS_SNAPSHOT_WINDOW`. They are read at start, so restart the
daemon after a change. Neither half needs write screening.

`record` and `snapshot_file` switch on separately: a snapshot without recorded
commits still tells a monitor which sessions ran when, and where. Off, neither
tool offers the argument (a call that sends one is refused as an unknown
parameter, word for word as before), nothing is recorded, and no file is
written.

`snapshot_file` must be absolute (a leading `~` expands), and its directory must
already exist: the daemon creates nothing there but that file (and, for a
moment, a hidden temporary file beside it). The file's mode is `0640`: put it
in a directory only the daemon's account can write and whose group is the
monitor's. Whoever can write that directory can replace the snapshot, and with
it vouch for any commit.

### Recording commits

With `record` on, both tools list `commits` in their schema:

- `session_end commits=[...]` records the ids on the session being ended - the
  same session the call completes, behind the same project fence.
- `tasks_update id=<task> commits=[...]` records them on the task. Recording is
  an update like any other: it lands in the same transaction as the rest of the
  call, and a task another session holds via a live claim refuses it with
  `already claimed`, exactly as it refuses a retitle.

The argument takes an array, or a comma-separated string. Each entry must be a
full commit id - the 40-character SHA-1 or 64-character SHA-256 name
`git rev-parse HEAD` prints. An abbreviation is refused, never expanded: it can
name a different commit once the repository grows a colliding prefix.
Uppercase is read as lowercase, and a repeat counts once - within the call, and
against what the session or task already holds. One call records at most 256
distinct ids, and one session or task holds at most 10,000. Any bad entry
refuses the whole call: a refused `session_end` leaves the session open, and a
refused `tasks_update` changes nothing, its other fields included. The refusal
names every bad entry (up to eight, then a count) and the `git rev-parse`
command that expands the abbreviations among them. Only short hex names go into
that command, never other caller text. The caller can then fix every entry and
resend the call once.

A successful call reports `commits_recorded`, and its event
(`session.ended`, `task.transition`) carries the same count. The ids
themselves live in the record, never in an event.

## What it does not cover

- **The feed has gaps it can only count.** Frames dropped past the spool's bound
  are counted, not kept. Nothing is spooled while write screening is off. If the
  event log is rewritten (a restore from an archive, say) and the event the
  cursor names is gone, the feed resumes at the newest event and logs a warning.
- **A record is an agent's claim.** Seamless checks that an id is a full commit
  id, never that the commit exists or that this session made it. Any caller
  allowed to end a session or update a task can vouch for a commit on it; the
  per-call bound keeps an agent from vouching for a whole history in one paste.
- **Agents must pass the ids.** Nothing reads git on an agent's behalf. A
  session that ends through the client's own hook (most Claude Code sessions)
  records no commits unless the agent called `session_end` with them; its
  times and repository still reach the snapshot.
- **A task's recorder needs a session.** The snapshot learns who recorded a
  task's commit from the session the recording call ran in. A commit a
  restricted account records on a task with no session bound names no recorder,
  so that task's `account` falls back to whoever created or rewrote it.
- **The snapshot is the record's view, not git's.** Commits that never reached a
  session's or task's record are matched, if at all, by the monitor's own
  rules - a message naming a listed session or task, or a commit time inside
  an open session of the same repository.
