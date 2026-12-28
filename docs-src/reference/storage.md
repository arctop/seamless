---
title: Storage and file formats
description: The ~/.seamless tree, memory and note frontmatter field by field, what lives only in SQLite, and the rules for hand-editing.
---

Seamless splits its state in two. Markdown files under the data directory are the
**source of truth** for durable knowledge. SQLite is the **record** for
high-churn state and a **rebuildable index** of the files.

Knowing which half a given piece of state lives in tells you whether you can edit
it by hand, and what happens if you delete it.

## The tree

`data_dir` defaults to `~/.seamless`:

<figure class="doc-figure" aria-labelledby="storage-tree-caption">
  <span class="figure-kicker">On-disk layout</span>
  <div class="doc-tree">
    <div class="tree-root"><code>~/.seamless/</code><span class="tree-note">Owner-only local data directory</span></div>
    <div class="tree-branch"><code>seam.db</code><span class="tree-note">Indexes, sessions and their token usage, tasks, trials, events, and embeddings</span></div>
    <div class="tree-branch"><code>seamlessd.lock</code><span class="tree-note">serve's one-daemon lock; holds the holder's PID (never delete it)</span></div>
    <div class="tree-branch"><code>seam.db.pre-rollback-{attempt}</code><span class="tree-note">Only after a rollback restored the database: the one the rolled-back release had migrated (with its -wal and -shm), kept until you delete it</span></div>
    <div class="tree-branch"><code>memory/</code><span class="tree-note">Durable memory tree</span></div>
    <div class="tree-leaf"><code>_global/{name}.md</code><span class="tree-note">Machine-wide memories</span></div>
    <div class="tree-leaf"><code>{project}/{name}.md</code><span class="tree-note">One project memory per file</span></div>
    <div class="tree-branch"><code>notes/</code><span class="tree-note">Durable note tree</span></div>
    <div class="tree-leaf"><code>_global/{slug}.md</code><span class="tree-note">Machine-wide notes</span></div>
    <div class="tree-leaf"><code>{project}/{slug}.md</code><span class="tree-note">One project note per file</span></div>
    <div class="tree-branch"><code>transcripts/</code><span class="tree-note">Flagged sessions' transcript copies, 0700 (files 0600); in every backup that holds the database</span></div>
    <div class="tree-leaf"><code>{session ULID}.jsonl.gz</code><span class="tree-note">One flagged session's whole transcript, gzip; removed when the flag is cleared</span></div>
    <div class="tree-branch"><code>push/</code><span class="tree-note">Only once a phone asked for push: the folder 0700</span></div>
    <div class="tree-leaf"><code>vapid.pem</code><span class="tree-note">The key this install signs its pushes with, 0600. In no backup, and left alone by a restore; without it a new one is made and every phone has to register for push again</span></div>
    <div class="tree-branch"><code>backups/</code><span class="tree-note">Backups: the scheduled ones (unless backup.dir names another folder), the safety backups taken before a restore, and the pre-update archives (pre-update-v{old}-{time}.tar.gz), the newest two</span></div>
    <div class="tree-leaf"><code>.schedule.json</code><span class="tree-note">The schedule's record: the last run, the failure streak, the folder in use and this install's id</span></div>
    <div class="tree-branch"><code>restore/</code><span class="tree-note">Only around a restore: what it staged, and its result</span></div>
    <div class="tree-leaf"><code>pending.json</code><span class="tree-note">A restore staged or under way; while it exists, updates wait</span></div>
    <div class="tree-leaf"><code>last.json</code><span class="tree-note">The last restore's result, shown until dismissed</span></div>
    <div class="tree-leaf"><code>{id}/</code><span class="tree-note">archive.tar.gz (the verified copy of the backup), new/ (the restored data, before the swap), previous/ (the data a replace set aside, until it is saved as a backup)</span></div>
    <div class="tree-branch"><code>update/</code><span class="tree-note">The update check's and the updater's record (release builds only)</span></div>
    <div class="tree-leaf"><code>state.json</code><span class="tree-note">Last check, cached release list, running daemon, automatic-update state</span></div>
    <div class="tree-leaf"><code>update.lock</code><span class="tree-note">The updater's lock; never delete it</span></div>
    <div class="tree-leaf"><code>attempt.json</code><span class="tree-note">The newest update attempt, live and finished</span></div>
    <div class="tree-leaf"><code>attempts.jsonl</code><span class="tree-note">Finished attempts, one line each (compacted to the newest 100)</span></div>
    <div class="tree-leaf"><code>logs/{attempt}.log</code><span class="tree-note">Each attempt's full output, the newest 20</span></div>
    <div class="tree-leaf"><code>test-fail-confirm</code><span class="tree-note">Only during a rollback drill: every update rolls back while it exists</span></div>
  </div>
  <figcaption id="storage-tree-caption">Markdown is durable knowledge; the database combines rebuildable indexes with high-churn operational state.</figcaption>
</figure>

A memory's project is its directory. An empty `project` field means global, and
the file lands in `memory/_global/`. Notes work the same way, under
`notes/_global/`. A memory's filename is its `name`; a note's is its `slug`.

## Memory frontmatter

One memory per file, YAML frontmatter plus a markdown body:

```yaml
---
id: 01K...
kind: gotcha
name: chroma-boot-race
description: one line, <=150 chars -- the ONLY text shown in indexes
project: seam
created: 2026-07-10T18:00:00Z
updated: 2026-07-10T18:00:00Z
valid_from: 2026-07-10T18:00:00Z
invalid_at: null
superseded_by: null
source_session: 01K...
model: claude-fable-5
tags: [x, y]
---
body markdown
```

Field by field:

| Field | Set by | Meaning |
|---|---|---|
| `id` | system | ULID. Never a UUID. The identity every other reference points at. |
| `kind` | author | One of the nine kinds below. Kinds are pinned and filtered differently during briefing assembly. |
| `name` | author | The filename stem, and how agents address the memory. Unique per project only among active memories - a superseded memory coexists with a replacement that reuses its name. |
| `description` | author | One line, ≤150 chars. **The only text shown in indexes** - write it for an agent deciding whether to read the body. Longer text is **silently truncated** by `memory_write`, not rejected, so write to the limit deliberately. |
| `project` | author | Project slug. Empty means global, and the file lives under `memory/_global/`. Omitted from the frontmatter when empty. |
| `created` | system | RFC3339. First write. |
| `updated` | system | RFC3339. Last write. |
| `valid_from` | system | RFC3339. Start of the validity window. |
| `invalid_at` | **system only** | RFC3339 or `null`. `null` means active. Set on supersession or archive; a memory with it set leaves every active index. |
| `superseded_by` | **system only** | ULID of the replacement, or `null`. |
| `source_session` | system | Provenance - the ULID of the session that first wrote the memory, whether its calls were bound to an ambient session or by `session_start`. A rewrite keeps it. Consumers also resolve a session name (`cc/...`, `cx/...`) here; treat names as opaque. Omitted when no session was bound. |
| `model` | system | The model that produced the content, verbatim as the provider names it (`claude-fable-5`, `gpt-5.5`). Stamped from the writing session; a rewrite by a known model re-attributes, an unknown one preserves the prior value. Omitted when unknown. |
| `account` | system | The [restricted local account](/guides/peer-auth/#restricted-local-accounts) that wrote the current content, as the kernel named it. Omitted for the owner and on every install without restricted accounts. |
| `favorite` | author | `true` when starred (console, `seam fav`, or `favorite_set`). A starred memory is pinned within its section of its project's briefings and boosted in recall. Omitted when false; hand-editing it works - the watcher reindexes. Starring never bumps `updated`. |
| `tags` | author | Flow-style list. Omitted when empty. Also the `plan:<slug>` composition key. |
| `may_contain` | system | [Provenance stamps](/concepts/project-isolation/#provenance-stamps): one entry per confidential or sealed project whose content the writing conversation held, naming the grant or move that let it in (`grant:` or `move:` and its id), or the conversation's own session in a fenced home (`session:`). A write a [fenced family's standing flow](/guides/family-fences/#standing-flows) carried out of the family names the family's label and the flow instead (`project: family:example-co`, `flow:` its id). Written only with `isolation.requests` on, or for a family-shaped restricted account, and no write removes one. |
| `triggers` | author | [Tool-time rules](/reference/hooks/#tool-time-rules): a block list of entries, each `tool: Bash`, `command:` an RE2 pattern over the command (at most 512 bytes), `mode: warn` or `refuse` (warn when omitted), and an optional `message:`, the one line (at most 200 bytes) the agent is shown when it matches, in place of the description; at most 8. A release before `message` reads an entry carrying one as an unknown key and skips that trigger, never the memory. Omitted when empty. `memory_write` and `memory_edit` set it while the feature is on, and refuse an invalid entry naming its field; a hand-edited entry the index cannot apply is skipped, the memory stays indexed, and `seamlessd doctor` names it. A rewrite that does not name them keeps them; a supersede copies none, and a gardener merge keeps the survivor's. See [triggers](/concepts/memory/#triggers). |

Timestamps are RFC3339 strings on disk. Any key not in that set is preserved
verbatim through a parse/render round-trip (Obsidian plugin fields and the like
survive), but is not mirrored to the index.

### The nine kinds

| Kind | Meaning |
|---|---|
| `constraint` | A hard rule that must hold on any task. |
| `convention` | A project-local choice or layout fact. |
| `runbook` | A procedure to follow. |
| `protocol` | An interaction or coordination contract. |
| `gotcha` | A surprising pitfall. |
| `decision` | A choice and its rationale. |
| `refuted` | A claim investigated and found false. |
| `reference` | A durable pointer or fact. |
| `stage` | A gated stage with status and gate lines. |

### Validity

`invalid_at` is the whole lifecycle in one field. `nil` means active. Anything
else means the memory has left the briefing, prompt, and recall indexes - while
staying on disk and readable, as provenance.

A superseded memory is never deleted. It is stamped `invalid_at` and
`superseded_by`, and keeps a tombstone line in its file body, so the on-disk
truth stays honest about what replaced what. Its file keeps occupying
`memory/{project}/{name}.md`; a new memory cannot silently overwrite it (that
would destroy readable supersession history) and must free the name or pick
another.

## Note frontmatter

A note is a work artifact - research finding, decision record, meeting summary.
Unlike a memory it has **no lifecycle and no validity window**:

```yaml
---
id: 01K...
title: Human-facing title
slug: human-facing-title
description: one line
project: seam
created: 2026-07-10T18:00:00Z
updated: 2026-07-10T18:00:00Z
source_url: https://example.com/page
model: claude-fable-5
tags: [research, plan:my-feature]
---
body markdown
```

`id`, `title`, `created`, and `updated` are always emitted. `slug`,
`description`, `project`, `source_url`, `model`, `favorite`, and `tags` are
omitted when empty (or, for `favorite`, false). `source_url` is set when the
note came from `capture_url`; `model` is the producing model, stamped exactly
as for memories; `favorite` marks a starred note, exactly as for memories.
`account` and `may_contain` appear on notes exactly as on memories, and only
when set. Empty `project` means `notes/_global/`. Unknown keys round-trip
losslessly, same as memories.

## What lives only in SQLite

`seam.db` holds two categories of data with very different recovery stories.

**Rebuildable mirrors of the files.** Delete these and they come back:

- `memories_index` - frontmatter mirror, plus `content_hash` and `file_path`.
- `notes_index` - the same for notes.
- `fts` - the FTS5 virtual table over both, indexing title, name, description,
  and body. Self-contained, managed directly by the files layer.
- `embeddings` - one float32 BLOB vector per item (little-endian), with its model
  and dims. Brute-force cosine; there is no vector database.
- `memory_triggers` - each memory's [triggers](/concepts/memory/#triggers) as
  the index read them: tool, pattern, effective mode and message for an entry
  the [tool-time rules](/reference/hooks/#tool-time-rules) matcher applies,
  and the reason for one it skips. Written whether or not the feature is on.

**DB-of-record state that exists nowhere else.** These have no file behind them,
so losing `seam.db` loses them:

- `sessions` - ambient and explicit sessions, findings, cwd, status, and the
  agent process that owns an ambient session (what binds the agent's tool calls
  to it).
- `session_usage` - the usage ledger: each session's model token usage by
  quarter-hour (UTC), model and thread (`main` for the agent's own turns,
  `subagent` for the subagents it launched), with how many model messages it
  counts and which minutes of the quarter-hour a message landed in. A row holds
  a session id, a model id, counts and a time: no text. It is written whether
  or not the [Diary](/reference/console/#diary) is on: Claude Code's
  `SessionEnd` replaces a session's rows from its transcript, each Codex `Stop`
  adds what the session's token counter grew by, a Claude Code conversation
  ended without its `SessionEnd` has its transcript read later
  ([owed usage](/reference/hooks/#owed-usage)), and while the Diary is on a
  Claude Code prompt, subagent or edit keeps a live session's rows current
  ([mid-session usage](/reference/hooks/#mid-session-usage)). A session's
  token totals are always the sum of its rows. It travels in backups and
  restores with the database; a merge into another instance carries a
  session's rows only with a session the merge adds. `session_run` keeps a
  Claude Code session's [run time](/reference/console/#diary-run-time) by the
  same quarter-hours: how many seconds of each it was working, and how many
  of those only its background commands were running. Every Claude Code read
  that writes the ledger writes it too, in the same transaction; a session
  harvested before run time was recorded, or a Codex session, has none. It
  holds a session id, a time and two counts, travels with the database as the
  ledger does, and a merge carries it only with a session the merge adds.
  `session_usage_owed`
  holds one row per conversation whose usage is owed: when it was owed, the
  transcript's last change at the last read, and under peer_auth how often it
  was asked for; a merge leaves it out.
- `tasks` and `task_deps` - the ready-queue, plan slugs, claims, and leases.
  `task_body_revisions` keeps the bodies a `tasks_update` replaced or appended
  to, at most 20 for a task; a merge carries them only with a task it adds.
- `repo_locks`, `repo_lock_aliases`, `repo_lock_projects`,
  `repo_lock_waiters`, `repo_lock_holds` and `repo_lock_entries` - the [repo locks](/concepts/repo-locks/):
  each lock's kind (`repo`, or `host` with its machine and slots), name,
  guarded refs, state, holder, since and until; the repository identities that
  resolve to it (a normalized origin URL, or a host and a checkout root); the
  projects whose restricted accounts may hold it; its queue, one row per
  waiting session with when it joined and when its place lapses unless it asks
  again; a host lock's holds, one row per holding session with since and
  until; and a repo lock's landing queue, one row per submitted change with its
  ref, commit ids, task, submitting and taking sessions, state, reason code and
  times (a settled one is deleted a week after it settled). An archive carries them, but a merge into
  another instance does not: a lock is that server's declaration, and its
  holder and its waiters that server's sessions.
- `trials` - research lab records with queryable JSON metrics.
- `events` - the append-only log behind telemetry, the console feed, and
  retrieval stats. A `rule.matched` event (tool-time rules) names the memory,
  the tool, the trigger's mode and the outcome, never the command, and is kept
  like the rest: only the transport events and lock renewals are pruned
  (`gardener.tool_event_retention_days`). The text
  that reached an agent - a session's or a subagent's briefing, and what a
  prompt matched - is kept too, until you choose an age for it in
  [Settings > Backups](/reference/console/#text-given-to-agents) or set
  `gardener.injected_text_days`. Older text is then deleted: the event keeps
  the ids of the memories it held, their number, its size and the prompt. One
  that was cut short to fit keeps its text, which alone says what got through,
  and so does one that lists no memories. The space is used again rather than
  given back, so the database file stops growing by it instead of shrinking; a
  backup is smaller from the next one. A tool call that repeats its caller's
  last one and is answered the same is [counted, not
  logged](/reference/console/#repeated-calls).
- `retrieval_stats` - inject/read counters plus the per-memory time-decayed
  utility score with its per-signal demand breakdown, rebuilt from events.
- `projects` - slugs, parent topology, retirement.
- `gardener_proposals` - pending proposals, one row per kind-and-key
  (merge, consolidate, archive, digest, reproject, rekind, split, relocate,
  abandon-plan, ship-plan, merge-plans, memory-wanted, tool-error, stale-task,
  settle-plan, add-trigger). Nothing files a digest or an add-trigger any more;
  rows an older release filed stay.
- `settings` - `repo_project_map`, project families, the runtime briefing
  overrides the console writes, the console's update override (checks and
  automatic updates), the per-scope utility-activation latch with the
  gardener's last count of each scope's demand (the progress Settings shows),
  and the embedder on/off switch.
- `jobs` - an empty table from the first schema; nothing uses it.

The split is deliberate: durable knowledge is yours in plain markdown, and
high-churn state that would be miserable as files stays in the database.

WAL mode means `seam.db` is normally accompanied by `seam.db-wal` and
`seam.db-shm`. They are part of the database; copy all three or none - a `cp` of
just `seam.db` under a live writer is a torn snapshot, not a backup. The way not
to think about any of that is
[`seamlessd export`](/reference/cli-seamlessd/#seamlessd_export), which takes the
snapshot with SQLite's `VACUUM INTO` inside a read transaction and is safe to run
against a running daemon.

### The update records {#the-update-records}

`update/state.json` is the [automatic update check's](/updating/#automatic-update-checks)
memory between restarts: when it last asked GitHub, the cached release list and
its `ETag`, when it asks next, the current error streak, the newest release it
has told you about, the daemon that wrote it (version, install kind, process
and instance id), and the last version change it saw. On an install that
[updates itself](/updating/#automatic-updates) it also keeps what automatic
updates have decided: the pending update and when it began waiting, the update
it started, the last attempt it settled, blocked releases, a hold, a pause, a
backoff, and a fingerprint of Codex's `hooks.json`. Only a daemon from a release
build writes it - a build from source never creates the directory - and
`seamlessd doctor` and `seamlessd update --check` only read it, with
`attempt.json` and `attempts.jsonl` beside it. It is private (mode `0600` in a
`0700` directory) and safe to delete: the next start rebuilds it. That costs
one "version changed" notice it can no longer tell, and everything automatic
updates had decided. A release that rolled back here is then a candidate again,
and a hold or a pause is gone. A file that does not parse is moved aside to
`state.json.corrupt-<time>` and the daemon starts fresh.

The updater, `seamlessd update`, keeps its own records next to it. It writes
them; the daemon only reads them. It holds `update/update.lock` for its whole
run, an OS lock released however the process ends. Never delete that file:
removed while an updater holds it, it lets a second updater lock a new file of
the same name. `attempt.json` is the newest attempt, rewritten every 30
seconds while it runs, and `attempts.jsonl` gets each finished attempt as one
line. A line that does not parse is skipped, never fatal. `logs/<attempt>.log`
holds an attempt's every step and its installer's output, and the newest 20
logs are kept. Each release reads the records of releases older and newer than
itself, so their format only ever gains fields. The updater runs only on an
install the installer made, so a build from source writes none of these.

Before an update on such an install, the updater archives the instance to
`backups/pre-update-v<old>-<time>.tar.gz` with
[`seamlessd export`](/reference/cli-seamlessd/#seamlessd_export)'s machinery,
and keeps the newest two. When an update is rolled back after the new release
had already migrated the database, the backup's database is put back. The
migrated one, with its `-wal` and `-shm`, stays beside it as
`seam.db.pre-rollback-<attempt>` until you delete it. A backup's database that
lacks a console lock the migrated one holds is not put back: the migrated
database stays in place, so a rollback never unlocks a project; so does one whose
warrant record differs from the migrated one's, so a rollback never undoes a
revocation or a claim. Memories, notes and
transcript copies are never rolled back. Creating `update/test-fail-confirm` rehearses a rollback on
a real install: while it exists, every update fails its confirmation on purpose
and rolls back, and `seamlessd doctor` warns. Delete it afterwards.

A client computer has no data directory, so what its own updates keep goes in
the user cache folder instead (`~/Library/Caches/seamless` on macOS,
`$XDG_CACHE_HOME/seamless` or `~/.cache/seamless` on Linux):
`client-update/follow.json`, `follow.log` and `update.lock` for
[following the server's release](/updating/#client-computers), and on a Mac
`touchid-update.json`, `touchid-update.log` and `touchid-update.lock` for
[keeping the Touch ID app current](/reference/cli-seam/#seam_touchid_update),
which any Mac's `seam` keeps, a server owner's too. A lost record costs one
early retry at most. They stay through an uninstall;
[`seamlessd uninstall --purge`](/reference/cli-seamlessd/#seamlessd_uninstall)
deletes them, and nothing else in that folder.

A client computer's [relay](/concepts/networked/#the-relay) that updates
itself keeps its record beside the binary it swaps, in
`/opt/seamless/bin`: `.seamlessd.update.json` (readable by any account, so
`seamlessd doctor` run as you shows it), its lock `.seamlessd.update.lock`, and
during a swap `.seamlessd.new` and `.seamlessd.rollback`
([how](/guides/network-install/#the-relays-root-step)).

### The backup records {#the-backup-records}

[Scheduled backups](/guides/data/#backups-in-the-console) go to
`<data_dir>/backups` unless `backup.dir` or the console names another folder.
Their names say what they are: `seamless-<host>-<UTC time>-auto.tar.gz` for an
automatic backup, `seamless-<host>-<UTC time>-before-restore.tar.gz` for the
safety backup a restore takes, which always stays in `<data_dir>/backups`, and
`seamless-<host>-<UTC time>.tar.gz` for one made with **Back up now**, the name
`seamlessd export` gives too. Each one is an export archive whose manifest also
says why it was written, which install wrote it, what each project held and how
many transcript copies it carries. A
backup is written to a dot-prefixed temporary file in its folder, synced,
renamed into place and read back. Listings skip dot files.

`backups/.schedule.json` is the scheduler's record: when it last ran, confirmed
the backups current and succeeded, the newest backup, the failure streak and its
last reason, the automatic backups it wrote (so it can still prune its own after
a cloud folder turned them into placeholders), the folder in use and this
install's id. It lives beside the backups rather than in the database, so a
restore that replaces the database keeps the schedule's history. `seamlessd
backups` reads its folder from there.

`restore/` exists only around a restore. `pending.json` is the staged restore:
the backup, its SHA-256, the mode, who asked and with what proof, and the stage
it has reached (`staged`, `swapping`, `applied`, or `merging` for a merge). It
is created exclusively, so only one restore waits at a time. `restore/<id>/`
holds the verified copy of the backup and, for a replace, `new/` (the restored
data, prepared while the daemon served) and `previous/` (today's data, once the
swap set it aside, until it is saved as a before-restore backup and read back).
`last.json` is the result the console and `seamlessd restore` report. Never
delete anything under `restore/` by hand while `pending.json` exists: the next
start reads it to finish or undo the swap.

### Reconciliation

At startup the files layer walks both trees and reconciles them against the
index: changed and new files are re-indexed, and index rows whose file has been
deleted are dropped. A watcher then keeps up with out-of-band edits, debounced
(editors emit several writes per save) and with the application's own writes
suppressed so there is no re-index loop.

This is why the index is genuinely rebuildable, and why editing a memory in your
editor works without telling Seamless about it.

## Hand-editing rules

Files are the source of truth, so **hand-editing is allowed and expected**. Open
a memory in your editor, fix the body, save. The watcher picks it up and
re-indexes it. Adding tags, tightening a description, correcting a fact - all
fine.

Two fields are the exception.

**Never hand-stamp `invalid_at` or `superseded_by`.**

These are the lifecycle, and the supersede path enforces invariants a text editor
cannot:

- `invalid_at` is stamped exactly once. Re-stamping an already-invalid memory
  rewrites supersession history and is rejected.
- A `superseded_by` edge must point at an **active** memory. Pointing at an
  inactive one can form a cycle or a dangling chain, and is rejected.
- A memory cannot supersede itself.

Use the supersede path instead - `memory_write` with `supersedes` - which stamps
both fields on the old memory, writes the tombstone line, and points the edge at
the replacement, atomically and with the invariants checked. Archival goes
through the same path.

Hand-stamping these fields does not produce an error. It produces a store that
disagrees with itself: a memory out of the indexes with no valid replacement, or
a supersession chain that loops. Both are quiet, and both are exactly the kind of
thing a future agent will trust anyway.

The rest of the rules are mechanical:

- **`id` is identity.** Changing it makes a new memory and orphans every
  reference to the old one.
- **`name` and `slug` are filenames.** Rename the file and the field together, or
  the watcher will treat it as a delete plus an add.
- **`project` is the directory.** Move the file and change the field together.

## Related

- [Configuration](/reference/configuration/) - `data_dir` and the rest of the key
  set.
- [MCP API overview](/reference/mcp/) - the tools that write these files,
  including `memory_write`'s `supersedes`.
- [MCP: tasks](/reference/mcp/tasks/) - the ready-queue whose state lives only in
  `seam.db`.
