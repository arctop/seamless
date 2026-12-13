# Repo locks

> The five repo lock tools - declare a lock on a repository's refs (or a host lock on one machine) once, hold it with a lease while landing changes, and queue changes for a lander to land in batches.

A repo lock guards a repository's refs, so agents on several machines land
changes one at a time ([how repo locks work](https://thereisnospoon.org/docs/concepts/repo-locks/)). These
tools belong to the **Repo locks** optional feature, off by default: while it
is off they are neither listed nor callable.

## Naming the repository

A lock has no project, so these tools take none. They name the repository by
its checkout, with the arguments `session_start` takes: `cwd`, `host`,
`repo_root`, `main_worktree_root` and `repo_origin`. The daemon reads the
checkout's git identity from `cwd` only on its own machine with peer_auth off;
from anywhere else, send `repo_root` (and `main_worktree_root`, `repo_origin`)
resolved on the checkout's own machine. `seam lock` always does.

`locks_acquire` and `locks_release` also take a lock's `id` (from `locks_list`
or `locks_declare`) in place of the checkout and the name.

## Host locks

`kind: host` names a [host lock](https://thereisnospoon.org/docs/concepts/repo-locks/#host-locks) instead: a
lock on one machine, keyed by the machine and the `name` (required). The
machine is the caller's own - the `host` its connection names, else the
daemon's - unless `host` names another; any form of the host name works
(`Example-Host.local` is `example-host`). A host lock takes no checkout and no
`refs`, and `locks_declare` takes `slots`, how many sessions may hold it at
once (1 by default, at most 64). `locks_acquire` takes a host lock only from
the machine it names. `locks_list` with `kind: host` lists one machine's host
locks (the caller's, or `host`'s), with `kind: repo` repository locks only, and
with neither, every lock the caller may reach.

## What an answer shows

A lock answers with its `kind` (`repo` or `host`), its `title` (`LOCK seamless
main`, `HOST example-host gate`), its `label` (the repository or machine, and
the name), its `refs`, its `state` (`active`, or `requested` for a declaration waiting for the owner),
whether it is `held`, `since` and `until` for a hold, its `aliases` and its
`projects`. A holder is named (`holder`, `holder_session`) only to a caller who
may read that session; a project is listed only where the caller may list it.

Every lock also answers with:

- `held_by_caller` - true when the lock is held, and by the session this
  connection is bound to: by the agent-process identity its requests carry, or
  by a `session_start` on it. A connection bound to no session reads false,
  whatever session an unbound call would act as.
- `waiting` - how many sessions wait for the lock.
- `next_waiter_session` - the session first in the queue, only where the caller
  may read that session (as for the holder).

A repo lock also answers with `landing`: how many entries of its [landing
queue](#the-landing-queue) are `queued`, and how many are `in_batch`.

A host lock also answers with `host`, `slots`, `held_slots` (live holds),
`free_slots`, `full`, and `holds`: each hold's `since`, `until` and `yours`,
with its `holder` and `holder_session` where the caller may read that session.
`holds_hidden` counts the holds it does not name.

`locks_list` adds `caller_bound` beside `locks`: whether this connection is
bound to an active session at all, the same binding `held_by_caller` reads.

A [restricted account](https://thereisnospoon.org/docs/guides/peer-auth/#repo-locks) sees no `aliases` (the
list is empty), and no caller sees the aliases of a lock a restricted account
declared. A lock a restricted account may not reach is not listed for it, and
by id, by checkout or through `locks_declare` it reads exactly as a lock that
does not exist.

## Waiting for a lock

`locks_acquire` with `wait: true` joins the lock's queue when the lock cannot
be yours now, or keeps your place in it, and answers `acquired: false`,
`queued: true`, your `position` (1 is next) and `place_until`, when your place
lapses unless you ask again. Ask again within two minutes to keep the place;
`seam lock acquire --wait` does so every few seconds. While anyone waits, only
the session first in the queue takes the lock; anyone else's acquire is
refused with the next waiter and their own place. A `locks_release` from a
session that waits and does not hold the lock leaves the queue and answers
`released: false`, `left_queue: true`.

A declaration from a conversation that may not write the global scope (bound
to a confidential project, or confined by `isolation.requests`) is refused in
the fence's own words, and such a conversation's `locks_acquire` records no new
repository identity on the lock.

## Adding projects to a lock

`locks_declare` on a lock that exists answers `declared: false`, and its
`added_projects` lists the projects it added to the lock (an empty list when it
added none). Only the owner principal's declaration adds, and only the slugs it
names in `projects`, which must be existing projects: a declaration that names
none adds nothing, not even the project the checkout maps to. A restricted
account's declaration adds none, and its `note` says only the owner adds
projects. No declaration removes a project, and the lock's refs, slots and
state stay as they were. Each addition is recorded in the event log
(`repo_lock.changed`, action `projects_added`, with the slugs).

## The landing queue {#the-landing-queue}

`locks_land` is a repo lock's [landing queue](https://thereisnospoon.org/docs/concepts/repo-locks/#the-landing-queue),
one tool with five actions; it names its lock as `locks_acquire` does, and
`withdraw`, `settle` and `show` of an entry find the entry's lock themselves.

- `submit` - `ref` (a full ref, never a pattern), `tip` and `base` (full commit
  ids, 40 or 64 hex digits), and optionally `task`, a task you may read. It
  answers the `entry` and `resubmitted`, true when it updated your queued entry
  of the same ref in its place.
- `withdraw` - your queued `entry`, which becomes `ejected` with reason
  `withdrawn`.
- `take` - for the lock's live holder: fills your batch up to `max` entries
  (default and at most 256) and answers the whole `batch`, in queue order, and
  `taken`, how many this call moved into it.
- `settle` - for the holder, on `entries` of its batch, all or none: `outcome`
  `landed` with `landed_sha`, `ejected` with `reason` (`conflict`,
  `gate_failed`, `ref_missing`, `tip_moved` or `other`), or `requeue`.
- `show` - one `entry`, or the lock's queue as `entries`: the batch, the queued
  entries with their `position`, then up to `settled` (default 10) settled
  entries, the most recent first.

An entry answers with its `id`, `lock`, `state` (`queued`, `in_batch`,
`landed`, `ejected`), `position` while queued, `ref`, `tip`, `base`,
`landed_sha` or `reason`, its times, and `yours`. Its `session` and
`submitter_session`, its `taken_by` and `taken_by_session`, and its `task` are
named only where you may read them. A conversation that may not write the
global scope submits only `ref` `refs/heads/land/<task id>` with that `task`.

## locks_list {#locks_list}

List repo locks: each lock's repository and name, the refs it guards, whether it is held, by which session (when you may see that session), since and until when, whether you hold it, how many sessions wait for it and which is next, the repository identities that resolve to it, and the projects whose restricted accounts the declaration lists. Pass a checkout's identity (cwd, or repo_root and repo_origin) to list only that repository's locks, or kind=host for this machine's host locks (host= for another machine's): each with its slots, how many are held, and the holders you may see. A declaration waiting for the owner's approval is listed with state requested. Read-only.

**Optional** - part of *Repo locks*, hidden when the `repo_locks` feature is disabled: the tool leaves `tools/list` and a call to it is refused as an unknown tool, while its stored data stays exactly where it was. See [Optional features](https://thereisnospoon.org/docs/reference/console/#optional-features).

| Parameter | Type | Required | Description |
|---|---|---|---|
| `cwd` | string | no | Absolute working directory inside the repository's checkout. The daemon reads the checkout's git identity from it only on its own machine with peer_auth off; otherwise pass repo_root (and main_worktree_root, repo_origin) resolved on your machine. `seam lock` sends all of them |
| `host` | string | no | Machine the checkout is on (hostname). Defaults to the X-Seamless-Host header, then to the daemon's own host |
| `kind` | string | no | repo (the default): a lock on a repository's refs, named by its checkout and name. host: a lock on a machine, for a job that saturates it whichever repository runs it (a full test gate), named by its name on your machine (host= names another machine's, for a list or a declaration); it guards no refs, may be held by several sessions at once (its slots), and is held only from its own machine. One of: `repo`, `host`. |
| `main_worktree_root` | string | no | Absolute root of the repository's MAIN checkout when repo_root is a linked worktree; defaults to repo_root |
| `repo_origin` | string | no | The repository's origin remote URL: the key a lock is found by from every machine, so the ssh and https forms of one repository are one lock. A side clone whose origin is a local path is the repository at that path |
| `repo_root` | string | no | Absolute root of the checkout, resolved on its own machine |
| `session` | string | no | the session to act as: the name session_start returned, the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, or a session ULID. It scopes and credits this call. Defaults to this connection's session; pass it on every call when session_start reports the connection as stateless |

## locks_declare {#locks_declare}

Declare a lock on a repository's refs, once per repository and name: the lock agents hold while they land changes, so landings happen one at a time across machines. Name the repository by its checkout (cwd, or repo_root, main_worktree_root and repo_origin): its origin URL is the key, so the ssh and https forms of one repository are one lock, and a repository with no origin is locked by host and path. Declaring again, from any project or machine, returns the existing lock with its refs unchanged and records this checkout's identity on it, so a repository that gains or changes its origin keeps its lock. A restricted account's declaration waits for the owner's approval on the console. refs defaults to refs/heads/&lt;name&gt;; projects, the projects whose restricted accounts may hold the lock, defaults to the project the checkout maps to. The owner's declaration of a lock that exists adds the projects it names (projects=) to the ones the lock lists, and answers them in added_projects; the default project is never added, a restricted account's declaration adds none, and no declaration removes one. With kind=host it declares a lock on your machine instead, once per machine and name, named by name alone, with slots (default 1) sessions holding it at once and no refs; its projects default to none, so only the owner's sessions may hold it until it lists one.

**Optional** - part of *Repo locks*, hidden when the `repo_locks` feature is disabled: the tool leaves `tools/list` and a call to it is refused as an unknown tool, while its stored data stays exactly where it was. See [Optional features](https://thereisnospoon.org/docs/reference/console/#optional-features).

| Parameter | Type | Required | Description |
|---|---|---|---|
| `cwd` | string | no | Absolute working directory inside the repository's checkout. The daemon reads the checkout's git identity from it only on its own machine with peer_auth off; otherwise pass repo_root (and main_worktree_root, repo_origin) resolved on your machine. `seam lock` sends all of them |
| `host` | string | no | Machine the checkout is on (hostname). Defaults to the X-Seamless-Host header, then to the daemon's own host |
| `kind` | string | no | repo (the default): a lock on a repository's refs, named by its checkout and name. host: a lock on a machine, for a job that saturates it whichever repository runs it (a full test gate), named by its name on your machine (host= names another machine's, for a list or a declaration); it guards no refs, may be held by several sessions at once (its slots), and is held only from its own machine. One of: `repo`, `host`. |
| `main_worktree_root` | string | no | Absolute root of the repository's MAIN checkout when repo_root is a linked worktree; defaults to repo_root |
| `name` | string | no | The lock's name on its repository, a token: main (the default), release. A line naming a lock shows its repository and its name: LOCK seamless main. A host lock's name (kind=host) has no default: gate, say, shown as HOST &lt;machine&gt; gate |
| `projects` | array | no | Project slugs whose restricted accounts may hold the lock (a comma-separated string is also accepted). Defaults to the project the checkout maps to. On a lock that exists, the owner's declaration adds the ones it names; none is removed |
| `refs` | array | no | The guarded refs: full ref names (refs/heads/main) or patterns with one '*' (refs/tags/v*), at most 16 (a comma-separated string is also accepted). Defaults to refs/heads/&lt;name&gt; |
| `repo_origin` | string | no | The repository's origin remote URL: the key a lock is found by from every machine, so the ssh and https forms of one repository are one lock. A side clone whose origin is a local path is the repository at that path |
| `repo_root` | string | no | Absolute root of the checkout, resolved on its own machine |
| `session` | string | no | the acting agent's session: the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, another session name, or a session ULID. Defaults to this connection's session -- bound automatically for Claude Code and Codex agents -- then a sole active ambient. Pass it when a call reports the agent as ambiguous: the bare call then fails rather than guesses. |
| `session_id` | string | no | the acting agent's session ULID; takes precedence over session and the bound session |
| `slots` | number | no | kind=host only: how many sessions may hold the lock at once, 1 to 64 (default 1) |

## locks_acquire {#locks_acquire}

Take a repo lock for the current session, with a lease, before landing changes on the refs it guards. Re-acquiring a lock you hold refreshes the lease: the heartbeat for a long landing. A lock another session holds under a live lease is refused, naming the holder when you may see that session, since and until; a lapsed lease is taken over. Sessions waiting for a lock take it first come, first served: while any wait, only the next one may take it, and anyone else is refused with the next waiter and their own place. With wait, a refusal joins the queue instead (or keeps your place) and answers queued, with your position; ask again within two minutes to keep the place, or run `seam lock acquire --wait` in the background, which asks every few seconds and returns once you hold the lock. A declaration still waiting for the owner cannot be held. Name the lock by id, or by the checkout and name (default main). Release it with locks_release once the refs have landed; a hold also lapses at the end of its lease. A host lock (kind=host and its name) is taken the same way, from its own machine only, while one of its slots is free; `seam lock run` holds one around a command, refreshing the lease while it runs.

**Optional** - part of *Repo locks*, hidden when the `repo_locks` feature is disabled: the tool leaves `tools/list` and a call to it is refused as an unknown tool, while its stored data stays exactly where it was. See [Optional features](https://thereisnospoon.org/docs/reference/console/#optional-features).

| Parameter | Type | Required | Description |
|---|---|---|---|
| `cwd` | string | no | Absolute working directory inside the repository's checkout. The daemon reads the checkout's git identity from it only on its own machine with peer_auth off; otherwise pass repo_root (and main_worktree_root, repo_origin) resolved on your machine. `seam lock` sends all of them |
| `host` | string | no | Machine the checkout is on (hostname). Defaults to the X-Seamless-Host header, then to the daemon's own host |
| `id` | string | no | lock id (from locks_list or locks_declare); or name the checkout instead |
| `kind` | string | no | repo (the default): a lock on a repository's refs, named by its checkout and name. host: a lock on a machine, for a job that saturates it whichever repository runs it (a full test gate), named by its name on your machine (host= names another machine's, for a list or a declaration); it guards no refs, may be held by several sessions at once (its slots), and is held only from its own machine. One of: `repo`, `host`. |
| `lease_seconds` | number | no | lease duration in seconds before the hold lapses (default 900, at most 14400) |
| `main_worktree_root` | string | no | Absolute root of the repository's MAIN checkout when repo_root is a linked worktree; defaults to repo_root |
| `name` | string | no | The lock's name on its repository, a token: main (the default), release. A line naming a lock shows its repository and its name: LOCK seamless main. A host lock's name (kind=host) has no default: gate, say, shown as HOST &lt;machine&gt; gate |
| `repo_origin` | string | no | The repository's origin remote URL: the key a lock is found by from every machine, so the ssh and https forms of one repository are one lock. A side clone whose origin is a local path is the repository at that path |
| `repo_root` | string | no | Absolute root of the checkout, resolved on its own machine |
| `session` | string | no | the acting agent's session: the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, another session name, or a session ULID. Defaults to this connection's session -- bound automatically for Claude Code and Codex agents -- then a sole active ambient. Pass it when a call reports the agent as ambiguous: the bare call then fails rather than guesses. |
| `session_id` | string | no | the acting agent's session ULID; takes precedence over session and the bound session |
| `wait` | boolean | no | join the lock's queue, or keep your place in it, when the lock cannot be yours now; the answer is queued with your position instead of a refusal (default false) |

## locks_release {#locks_release}

Release a repo lock the current session holds, live or lapsed, so another session can take it: the next waiter, when sessions wait for it. A session that waits for the lock and does not hold it leaves the queue instead. Only the holder may release; the owner can force-release any hold from the console. Name the lock by id, or by the checkout and name (default main), or a host lock by kind=host and its name.

**Optional** - part of *Repo locks*, hidden when the `repo_locks` feature is disabled: the tool leaves `tools/list` and a call to it is refused as an unknown tool, while its stored data stays exactly where it was. See [Optional features](https://thereisnospoon.org/docs/reference/console/#optional-features).

| Parameter | Type | Required | Description |
|---|---|---|---|
| `cwd` | string | no | Absolute working directory inside the repository's checkout. The daemon reads the checkout's git identity from it only on its own machine with peer_auth off; otherwise pass repo_root (and main_worktree_root, repo_origin) resolved on your machine. `seam lock` sends all of them |
| `host` | string | no | Machine the checkout is on (hostname). Defaults to the X-Seamless-Host header, then to the daemon's own host |
| `id` | string | no | lock id (from locks_list or locks_acquire); or name the checkout instead |
| `kind` | string | no | repo (the default): a lock on a repository's refs, named by its checkout and name. host: a lock on a machine, for a job that saturates it whichever repository runs it (a full test gate), named by its name on your machine (host= names another machine's, for a list or a declaration); it guards no refs, may be held by several sessions at once (its slots), and is held only from its own machine. One of: `repo`, `host`. |
| `main_worktree_root` | string | no | Absolute root of the repository's MAIN checkout when repo_root is a linked worktree; defaults to repo_root |
| `name` | string | no | The lock's name on its repository, a token: main (the default), release. A line naming a lock shows its repository and its name: LOCK seamless main. A host lock's name (kind=host) has no default: gate, say, shown as HOST &lt;machine&gt; gate |
| `repo_origin` | string | no | The repository's origin remote URL: the key a lock is found by from every machine, so the ssh and https forms of one repository are one lock. A side clone whose origin is a local path is the repository at that path |
| `repo_root` | string | no | Absolute root of the checkout, resolved on its own machine |
| `session` | string | no | the acting agent's session: the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, another session name, or a session ULID. Defaults to this connection's session -- bound automatically for Claude Code and Codex agents -- then a sole active ambient. Pass it when a call reports the agent as ambiguous: the bare call then fails rather than guesses. |
| `session_id` | string | no | the acting agent's session ULID; takes precedence over session and the bound session |

## locks_land {#locks_land}

A repo lock's landing queue: changes waiting to land on the refs it guards, so one lander stacks and gates many of them once instead of each agent rebasing and gating again whenever another lands first. action=submit adds your gated change: the ref holding it (refs/heads/land/&lt;task&gt;), its tip and the base it was gated on, all full commit ids, and optionally its task; a resubmit of the same ref updates it in its place, refused while it is in a batch. action=withdraw takes your queued entry back out. action=take is for the lock's live holder (locks_acquire first): it fills your batch, at most max entries, first with a batch a holder before you never settled, then in queue order, and answers the whole batch. action=settle is the holder's too, on entries of its batch: outcome landed (landed_sha, the commit each landed as), ejected (reason) or requeue (back to its place); each landed or ejected submitter is told once, at its next Seamless call. action=show reads one entry, or the lock's queue. Seamless runs nothing and pushes nothing: the lander does. Name the lock by id, or by the checkout and name (default main); withdraw, settle and show of an entry find its lock themselves.

**Optional** - part of *Repo locks*, hidden when the `repo_locks` feature is disabled: the tool leaves `tools/list` and a call to it is refused as an unknown tool, while its stored data stays exactly where it was. See [Optional features](https://thereisnospoon.org/docs/reference/console/#optional-features).

| Parameter | Type | Required | Description |
|---|---|---|---|
| `action` | string | **yes** | submit, withdraw, take, settle or show. One of: `submit`, `withdraw`, `take`, `settle`, `show`. |
| `base` | string | no | submit: the full commit id the change was gated on |
| `cwd` | string | no | Absolute working directory inside the repository's checkout. The daemon reads the checkout's git identity from it only on its own machine with peer_auth off; otherwise pass repo_root (and main_worktree_root, repo_origin) resolved on your machine. `seam lock` sends all of them |
| `entries` | array | no | entry ids to settle, all in your batch |
| `entry` | string | no | entry id: the one to withdraw, or to show |
| `host` | string | no | Machine the checkout is on (hostname). Defaults to the X-Seamless-Host header, then to the daemon's own host |
| `id` | string | no | lock id (from locks_list); or name the checkout instead |
| `landed_sha` | string | no | settle landed: the full commit id the entries landed as |
| `main_worktree_root` | string | no | Absolute root of the repository's MAIN checkout when repo_root is a linked worktree; defaults to repo_root |
| `max` | number | no | take: the most entries the batch holds (default and at most 256) |
| `name` | string | no | The lock's name on its repository, a token: main (the default), release. A line naming a lock shows its repository and its name: LOCK seamless main. A host lock's name (kind=host) has no default: gate, say, shown as HOST &lt;machine&gt; gate |
| `outcome` | string | no | settle: landed, ejected or requeue. One of: `landed`, `ejected`, `requeue`. |
| `reason` | string | no | settle ejected: why it did not land: conflict, gate_failed, ref_missing, tip_moved or other. One of: `conflict`, `gate_failed`, `ref_missing`, `tip_moved`, `other`. |
| `ref` | string | no | submit: the full ref holding the change, refs/heads/land/&lt;task&gt;; a conversation that may not write the global scope submits only refs/heads/land/&lt;task id&gt; with that task |
| `repo_origin` | string | no | The repository's origin remote URL: the key a lock is found by from every machine, so the ssh and https forms of one repository are one lock. A side clone whose origin is a local path is the repository at that path |
| `repo_root` | string | no | Absolute root of the checkout, resolved on its own machine |
| `session` | string | no | the acting agent's session: the cc/&lt;id&gt; or cx/&lt;id&gt; on your briefing's 'Seam session' line, another session name, or a session ULID. Defaults to this connection's session -- bound automatically for Claude Code and Codex agents -- then a sole active ambient. Pass it when a call reports the agent as ambiguous: the bare call then fails rather than guesses. |
| `session_id` | string | no | the acting agent's session ULID; takes precedence over session and the bound session |
| `settled` | number | no | show of a lock: how many settled entries follow the open ones, the most recent first (default 10) |
| `task` | string | no | submit: the task the change is for (optional); one open entry per task |
| `tip` | string | no | submit: the full commit id the ref points at |
