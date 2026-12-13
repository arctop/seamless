---
title: Repo locks
description: The five repo lock tools - declare a lock on a repository's refs (or a host lock on one machine) once, hold it with a lease while landing changes, and queue changes for a lander to land in batches.
generate: mcp-tools
tools:
  - locks_list
  - locks_declare
  - locks_acquire
  - locks_release
  - locks_land
---

A repo lock guards a repository's refs, so agents on several machines land
changes one at a time ([how repo locks work](/concepts/repo-locks/)). These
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

`kind: host` names a [host lock](/concepts/repo-locks/#host-locks) instead: a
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

A [restricted account](/guides/peer-auth/#repo-locks) sees no `aliases` (the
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

`locks_land` is a repo lock's [landing queue](/concepts/repo-locks/#the-landing-queue),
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
