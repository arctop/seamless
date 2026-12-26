# Notes, projects & capture

> Work artifacts, project scope, SSRF-safe URL capture, and asking for a locked project - the tools around the edges of memory.

## A note is not a memory

This is the most common confusion in the whole system, so it is worth being blunt
about it.

|  | Memory | Note |
|---|---|---|
| Answers | "What is true about this project?" | "What did we produce?" |
| Length | One idea, one line of `description` | However long the artifact is |
| Lifecycle | Superseded and archived | Written, occasionally updated |
| Reaches a briefing | Yes - this is what agents get injected | No; found via `recall` |
| Good examples | A constraint, a gotcha, a decision | Research findings, a meeting summary, a design record |

The test: **would a future agent need this injected into its context before it
starts working?** If yes, it is a memory, and it needs to fit in a `description`.
If it is something you'd want to *find* and read in full when the topic comes up,
it is a note.

Writing a journal entry into memory is the classic failure: it is too long to
inject, too specific to generalize, and it pushes real constraints out of the
briefing's budget.

Agent-created notes are automatically tagged `created-by:agent`.

## Four ways to change a note

Notes are long, and the transport caps a request body at 1 MB, so resending a
whole note to fix one paragraph is both wasteful and the thing most likely to
fail on the biggest artifacts.

| You want to | Use | What happens |
|---|---|---|
| Fix or restructure part of the body | `notes_edit` | Exact search/replace, all-or-nothing, returns a diff |
| Replace the body, or change title/description/project/tags | `notes_update` | Field-wise patch; omitted fields are untouched |
| Add to the end | `notes_append` | A UTC-timestamped line joins the body |
| Remove an artifact that should not exist | `notes_delete` | Gone, with no pointer left behind |

`notes_edit` takes the note's `id` and a list of `{old_string, new_string}`
edits. Each `old_string` must match the current body exactly and uniquely - or
pass `replace_all` - and if any edit fails to match, **nothing** is written. That
refusal is the feature: a partial apply, or a fuzzy match landing somewhere
plausible, is the silent corruption the exact-match contract exists to prevent.

`notes_update` gains the same staleness guard (`expect_hash`) plus `tags_add` and
`tags_remove`, which are race-friendlier than replacing the whole tag list and
are the only way to clear a tag - an empty `tags` array reads as absent. See
[Concurrency](https://thereisnospoon.org/docs/reference/mcp/sessions-memory-recall/#concurrency-content-hash-and-expect-hash).

Every note mutation now records a `note.written` event, and `notes_read` records
`note.read` - the note-side twin of `memory.read`, which is what lets note demand
count toward [recall's utility nudge](https://thereisnospoon.org/docs/concepts/recall/#the-utility-nudge).

## Notes are how plans get their narrative

A plan is not a primitive - it is a composition keyed by `plan:<slug>`. Tag a
note `plan:<slug>` and it joins that plan's supporting context, so the next agent
inherits the design and the reasoning behind it, not just the step list. See
[Tasks](https://thereisnospoon.org/docs/reference/mcp/tasks/) for the step half of the composition.

Briefings and tasks name a plan by its slug, and the plan's narrative note
usually has a longer slug of its own. So `notes_read slug=<plan slug>`, when no
note has that slug, answers with the plan's narrative note. The answer carries
`plan` (the slug asked for) and a `note` saying so. It does that only when the
narrative is in the scope the lookup searched: the read scope, or the global
scope it falls back to. A plan whose narrative is in another project gets a miss
that names the narrative's slug and its `project=` instead. Reading another
project stays an explicit `project=`, never an inference.

## notes_read takes the handles agents hold

Besides a note's own slug and a plan's, `notes_read slug=` reads two other
handles agents pick up from task bodies, plan tables and prose:

- **A note's id.** When no note has the value as its slug and it is a ULID, it
  reads that note exactly as `id=` does, the same read rules included.
- **A memory's name.** The miss says so and names `memory_read name=<name>`,
  with `project=` when the memory is in another project the caller may read. A
  project, or the global scope, that the caller may not read is never named.

## Projects and scope

`project_list` and `project_create` manage the scopes everything else inherits.
Most agents never call either: a git repo maps itself on the first session and
resolves its project from the agent's working directory, and the agent's session
carries it - bound automatically under Claude Code or Codex, or by
`session_start`.

The `global` project slug is the deliberate cross-project scope. It is a token
you pass on purpose, never a default you fall into - see the fail-closed rule in
the [MCP API overview](https://thereisnospoon.org/docs/reference/mcp/).

## access_request asks the owner for a locked project

`access_request` exists only on a daemon whose `peer_auth` locks a project, or
whose access requests are on without `peer_auth` (`isolation.requests`, or the
`family_fences` feature, which turns them on and off without a restart); every
other install neither lists nor accepts it. It files the same request a call
refused at the lock files by itself, with an optional reason of up to 200
characters that the owner sees quoted and labeled as the agent's own words.

With [access requests](https://thereisnospoon.org/docs/concepts/project-isolation/#asking-for-access) on, it
also asks for a confidential or sealed project no lock covers, as a refusal at
that project's fence would: what the conversation's home and the project call
for. From a confidential home that is a grant of another confidential project
(kind `grant`, with `from`); from an open home, or for a sealed project from
any home, a move of the conversation into the project for good (kind `move`,
with `from` the home it would leave). `write` asks for read and write: a grant
the owner may still approve read-only, or the move. For a locked project,
`write` files the move or grant whose approval opens its lock too; without it
the ask is for the lock's lease, which opens the project only to a conversation
that works in it. A move still waiting tells the agent, first in `next`, to
record what belongs in its current home, since it can write there no longer
once the move is approved. With access requests off, a project no lock covers
is not locked, and nothing is filed.

The answer says what the call did: `filed` is `true` when it filed a new
request, and `false` when it found one already waiting or the agent already
holds the access; `reason` is `added` when this call's reason was stored on the
request, `kept` when a waiting request already had one, and `none` otherwise.
An agent that already holds the access it asks for is answered
`status: approved` with `open_until`, and nothing is filed, until 30 minutes
before it ends. `access` is what the request asked for; once a grant is
approved, `granted` says what it opened (`read` or `write`). A request for read
and write approved read-only answers with `granted: read`, and its `next` says
the write stays refused rather than to retry.

`withdraw`, the id or short id (`R-7F3K`) of a request this agent filed, takes
that request back while it waits for the owner, whichever call filed it. It is
given alone, without `project`, `reason` or `write`, and `project` is required
only without it. The request leaves the owner's queue and the answer is
`status: withdrawn`. A request the owner decided, one that expired, and
another agent's are refused. From the agent's own shell,
[`seam access withdraw`](https://thereisnospoon.org/docs/reference/cli-seam/#seam_access_withdraw) does the
same.

When the agent's client supports MCP elicitation (Claude Code does, and so do
Codex builds that declare it), the request opens an approval dialog in the
session: the owner sees the daemon's
facts, warnings first, and chooses a duration and Touch ID or a passkey. The
dialog's answer is never the approval - any process of the owner's account
could answer it - the proof is: the Touch ID helper's signature or the
passkey's assertion, checked by the daemon. The call waits up to 110 seconds
for it, then answers with the request id; the owner can still decide later
with `seam approve`, or with a passkey on the request's console page when one
is enrolled. Choosing a passkey in the dialog opens the request's page for the
duration chosen there; the passkey signs it with the facts. Where a passkey is
the only way the dialog can finish, the dialog is that page, which asks the
duration. Canceling the Touch ID prompt ends the wait at once
(`dialog: touchid_cancelled`; `touchid_closed` when the helper closed without
approving for another reason), the request still pending. A call refused at a
lock opens the same dialog. The dialog works across a daemon restart: the daemon
keeps a connection's declared dialog modes while a lock or read grants are
configured, for clients on the socket, so an agent that was already connected
keeps the dialog. Once approved, retry the call. A call whose asking process is
not an agent's (a tmux pane, a terminal, an ssh login) files nothing and says
why: an approval would cover every program that process started. A move's
dialog never offers Touch ID, which approves no move: it is the request's
passkey page, or none.

On a daemon without `peer_auth` (the advisory tier) the tool is registered in
words of its own: nothing is locked and no proof is asked, so every ask is a
grant or a move. In a client that shows MCP forms, the dialog's **Approve** or
**Deny** decides the request itself, advisory like `seam approve` and the
console's Approve; a grant's form asks for the access and how long, a move's
only for the decision. `dialog` may then also be `changed` (the request changed
while the dialog showed it, so nothing was approved) or `failed` (the decision
did not go through), both leaving the request pending, as declining, canceling
or 110 seconds without an answer do. The daemon keeps a TCP client's declared
dialog modes in this tier too, so the dialog survives a restart.

## capture_url is SSRF-safe on purpose

`capture_url` fetches a URL and returns its content as markdown. It is the one
tool that makes an outbound request on an agent's behalf, so it is guarded:
destination ports are restricted to `capture.allowed_ports` (80 and 443 by
default, never "any port"), and the fetcher refuses to be talked into reaching
things it should not. See [Configuration](https://thereisnospoon.org/docs/reference/configuration/).

Scope resolves before the network fetch, so an ambiguous durable destination
fails without making a request. Success returns the note's `id`, `slug`, `title`,
resolved `project`, and `source_url` - the URL as requested; redirects are
followed but do not rewrite it. The fetcher validates the initial URL and every
redirect, rejecting non-HTTP schemes, private/loopback destinations, and
disallowed ports. Size is bounded by truncation rather than rejection: at most
2 MB of the response is read, and the stored readable body is capped again at
50,000 runes with a visible `[content truncated]` marker.

## notes_create {#notes_create}

Create a work note -- a research finding, decision record, meeting summary, or any artifact long enough to deserve its own file. Auto-tagged created-by:agent. Notes carry the long form; memory_write carries the compact durable knowledge a future session must not miss, so put the write-up here and the one-line lesson there rather than duplicating either. Pass plan=&lt;slug&gt; when the note is a plan's narrative or supporting context, so it joins that plan's composition beside its tasks. Do not use this for what the repo, AGENTS.md/CLAUDE.md, or the current conversation already records, and use notes_append to extend an existing note rather than creating a near-duplicate of it.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `title` | string | **yes** | note title |
| `body` | string | **yes** | markdown body (aliases: content, text) |
| `description` | string | no | optional one-line summary |
| `plan` | string | no | optional plan slug (plan:&lt;slug&gt; convention): tags this note into that plan's composition so it surfaces on the Plans screen alongside its tasks_add plan=&lt;slug&gt; steps. Use it whenever this note is a plan's narrative or supporting context. |
| `project` | string | no | project slug; defaults to the bound/ambient session's project. An unknown slug CREATES that project -- naming a new one is normal and never an error. Pass project=global ONLY for knowledge that belongs in EVERY project's briefing; it is not a neutral default. With no session and no explicit project the call is rejected as ambiguous. A session bound to a confidential or sealed project can write ONLY into that project. |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |
| `source_url` | string | no | optional source URL |
| `tags` | array | no | tags (a comma-separated string is also accepted) |

## notes_read {#notes_read}

Read a note by id, or by slug within the current project (falling back to a global note of the same slug). A plan's slug is not a note's: it answers with the plan's narrative note when that is in the same scope, and otherwise the miss names it.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `id` | string | no | note id (ULID); pass exactly one of id or slug |
| `project` | string | no | project slug for the slug lookup; defaults to the bound session's project |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |
| `slug` | string | no | note slug, as briefings, plan compositions, and notes_create responses name notes (alias: name) |

## notes_update {#notes_update}

Update a note's fields by id (title, description, body, project, tags). Omitted fields are untouched; the slug and id stay stable. body replaces the WHOLE body, so pass expect_hash (notes_read returns it) to have the write refused rather than silently overwriting an edit that landed after you read the note -- and use notes_append when you only mean to add to it. Tags come in three flavors: tags replaces the whole set, while tags_add and tags_remove edit it in place; prefer add/remove, since a replace discards whatever another agent tagged in between and tags_remove is the only way to clear a tag at all.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `id` | string | **yes** | note id (ULID) |
| `body` | string | no | new body, replacing the whole body (aliases: content, text) |
| `description` | string | no | new description |
| `expect_hash` | string | no | optional precondition: the content_hash you last read for this item (memory_read/notes_read return it). The write is refused if the stored file has changed since -- another agent or the owner edited it -- so re-read and re-apply your change instead of overwriting theirs. Omit it to write unconditionally. |
| `project` | string | no | new project slug ("" or "global" = global scope) |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |
| `tags` | array | no | tags, replacing all (a comma-separated string is also accepted); an empty list is read as absent and leaves the tags untouched -- to drop a tag use tags_remove |
| `tags_add` | array | no | tags to add, leaving the rest in place; a tag already on the note is not duplicated. Applied after tags. |
| `tags_remove` | array | no | tags to drop, matched exactly; a tag the note does not carry is ignored. Applied last, so it also removes what tags/tags_add just set. |
| `title` | string | no | new title |

## notes_edit {#notes_edit}

Edit an existing note in place with exact search/replace, by id, instead of resending its whole body through notes_update. Each edit's old_string must match the current body exactly and uniquely (or pass replace_all); all edits apply together or none do, so a failed match changes nothing. This is the tool for correcting or restructuring part of a long note -- notes_append only ever adds, and notes_update replaces the whole body. Returns a unified diff of what landed plus the new content_hash.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `id` | string | **yes** | note id (ULID), as notes_create returns and briefings and plan compositions carry |
| `edits` | array | **yes** | ordered list of exact search/replace edits, applied in order to the CURRENT body. Each is {old_string, new_string, replace_all?}. old_string must match the body EXACTLY (whitespace and indentation included) and must be unique unless replace_all is true; include surrounding lines to make it unique. All-or-nothing: if any edit fails to match, nothing is written. |
| `expect_hash` | string | no | optional precondition: the content_hash you last read for this item (memory_read/notes_read return it). The write is refused if the stored file has changed since -- another agent or the owner edited it -- so re-read and re-apply your change instead of overwriting theirs. Omit it to write unconditionally. |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |

## notes_append {#notes_append}

Append a UTC-timestamped line to an existing note's body, by id. Use it when a note is already the right home for what you learned -- a running investigation log, a decision record gaining one more data point -- so the note keeps its id, slug, and place in any plan composition instead of fragmenting into near-duplicates. Appending only ever adds: use notes_update to correct or restructure what is already there, and notes_create when the finding deserves an artifact of its own. Needs the note's id (ULID), which notes_create returns and briefings and plan compositions carry; notes_read resolves one from a slug.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `id` | string | **yes** | note id (ULID) |
| `body` | string | **yes** | text to append (aliases: content, text) |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |

## notes_delete {#notes_delete}

Delete a note by id: the markdown file leaves the disk and its index row goes with it. Permanent, and it leaves no pointer behind, so reserve it for notes that should never have existed -- a duplicate, a write into the wrong project, an agent's own scratch. To fix a note's content use notes_update, and to add to it notes_append; neither loses the artifact. A note tagged into a plan (plan:&lt;slug&gt;) is that plan's narrative for whoever inherits it, so read it with notes_read before deciding it is disposable.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `id` | string | **yes** | note id (ULID) |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |

## project_list {#project_list}

List every project (slug, name, description, isolation). Use it to learn the exact slug before a deliberate cross-project write or a project_create -- coining a near-duplicate of a slug that already exists is the failure this prevents -- and to see whether work already has a home. You usually do NOT need it to pick a scope: memory, note, and task calls inherit the project from the session binding, and passing project= is for writing outside that on purpose. Each row carries its isolation state (open|confidential|sealed), which is what a cross-project call has to respect: a confidential or sealed project is readable only from a session bound to it, and a sealed one takes no writes from outside either. It returns identity, not contents; to search what is inside a project, use recall.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |

## project_create {#project_create}

Register a project up front, with a human-readable name and an optional description. You rarely need this: any durable write naming an unknown project slug (memory_write, notes_create, tasks_add, capture_url, trial_record) already registers that project, and a git repo maps itself to one on its first session. Reach for this only to give a project a proper name and description BEFORE anything is written into it, or to create one you will not write to yet -- an auto-registered project is named after its own slug until someone fixes it. Call project_list first: coining a near-duplicate of an existing slug is the failure mode here. To divide an existing project into children, file a split with gardener_propose rather than creating them by hand. The slug defaults to a slugified name; "global" and "all" are reserved, and an existing slug is an error, not an update -- this never renames or edits a project.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `name` | string | **yes** | human-readable project name |
| `description` | string | no | optional one-line description |
| `isolation` | string | no | optional isolation state (open\|confidential\|sealed); omit for open. open shares normally. confidential means nothing leaves: agents in other projects never read this one, and agents bound to it cannot write outside it. sealed adds the inbound half -- agents here see only this project: no global memories, no family, no cross-project reads. Set it at creation for work that is sensitive from the start; there is no tool to change it afterwards, because tightening detaches family and parent links and is an owner decision, made on an owner surface. Isolation requires a standalone project, so do not create an isolated child of another project. One of: `open`, `confidential`, `sealed`. |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |
| `slug` | string | no | optional explicit slug |

## capture_url {#capture_url}

Fetch a web page (SSRF-guarded: private/loopback addresses are rejected) and save its readable content as a note. Returns the new note's id.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `url` | string | **yes** | http(s) URL to capture |
| `project` | string | no | project slug; defaults to the bound/ambient session's project. An unknown slug CREATES that project -- naming a new one is normal and never an error. Pass project=global ONLY for knowledge that belongs in EVERY project's briefing; it is not a neutral default. With no session and no explicit project the call is rejected as ambiguous. A session bound to a confidential or sealed project can write ONLY into that project. |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |

## access_request {#access_request}

Ask the owner for access to a locked project. Present only on a server that locks projects (peer_auth), and answered only on its peer_auth socket. A locked project is closed even to the owner's own agents until the owner approves this agent's request with a proof (Touch ID, a passkey, or seam approve in a terminal of their own, never `!` in an agent's session, which has no terminal); a call refused at the lock already files one, so use this to ask ahead of the work, or to say why. Asking again finds the request already waiting rather than filing another, and a reason given then fills in one the waiting request lacks. The answer says which: filed is true when this call filed a new request, false when it found one already waiting or the access is already held (nothing filed); reason is added when this call's reason was stored on the request, kept when the waiting request already had one, so this one was not used, and none when this call gave no reason or nothing was filed. Once the owner denies a request, refused calls file nothing more and say so: ask again here, with a reason, when the owner tells you to. When this agent's client can show an approval dialog, the call shows the owner the request and waits up to 110 seconds for the decision; otherwise it returns at once with the request's short id and how the owner approves it. An approval opens the project to this agent's process tree until the time the result names: retry the work then. An agent that already holds the access it asks for is answered with it, and nothing is filed, until 30 minutes before it ends. With read grants on (isolation.requests, or the family_fences feature), it also asks for a read of a confidential project no lock covers, and write asks to change the project too. To take back a request this agent filed and did not mean to (a refused call files one by itself), call this with withdraw and the request's id alone, while it still waits: it leaves the owner's queue, undecided.

| Parameter | Type | Required | Description |
|---|---|---|---|
| `project` | string | no | the locked project's slug. Required unless withdraw is given |
| `reason` | string | no | optional: why the work needs the project, in at most 200 characters. The owner sees it labeled as this agent's own words. |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |
| `withdraw` | string | no | optional: the id or short id (R-7F3K) of a request this agent filed, to withdraw it while it waits for the owner. Give it alone, without project, reason or write. A request the owner decided, one that expired, and another agent's are refused |
| `write` | boolean | no | optional, with read grants on (isolation.requests, or the family_fences feature): ask to change the project as well as read it. From a confidential project it asks for a read-and-write grant, which the owner may still approve read-only; from an open project, or for a sealed one, it asks to move this conversation into the project for good, after which it can no longer write where it works now, so record what belongs there first. Without read grants a locked project's approval reads and writes already. |
