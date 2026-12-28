# Repo locks

> A lock on a repository's refs - its main branch, or a tag pattern - that agents on several machines declare once and hold while they land changes, so landings happen one at a time; a landing queue, so one lander lands many changes in a batch; and host locks, for jobs that saturate one machine.

A repo lock guards a repository's refs - its main branch, or a pattern such
as every release tag - so that agents working on several machines land their
changes one at a time. An agent declares a repository's lock once, takes it
before it lands, and lets it go when the refs have landed. While one agent
holds the lock, another agent's attempt to take it is refused, naming the
holder (when the asker may see that session), since when it has held it and
until when. A repo lock's [landing queue](#the-landing-queue) lets one lander
land many agents' changes in a batch. A [host lock](#host-locks) is the same
mechanism for one machine instead of one repository, and
[`seam lock run`](#running-a-command-under-a-lock) holds either kind for exactly
as long as a command runs.

Repo locks are an [optional feature](https://thereisnospoon.org/docs/reference/console/#optional-features),
off by default. Turn them on in the console under **Settings → Features**
(**Repo locks**), or in the configuration file with `features.repo_locks:
true`, or with `SEAMLESS_FEATURES_REPO_LOCKS=true`. While the feature is off,
the five `locks_*` tools are neither listed nor callable, the Repo locks screen is
gone, and `seam lock` says the feature is off. Turning it off deletes no lock.

## A lock belongs to a repository

A lock is never a project's. Project mappings are path prefixes, not
repositories: one mapping can cover many repositories, a repository can be
carved out of it for another project, and sessions of two projects work in one
repository by design. A lock owned by a project could not be unique, and two
projects could each lock the same repository and split the mutex. So a lock
has no project, and every surface shows it with its repository and its name:
`LOCK seamless main`.

A lock carries no free text either. Its state is the resource (its guarded
refs), the holder (a session), since and until.

## Declared once, keyed by the origin

`seam lock declare` (or the `locks_declare` tool) declares a lock from inside
the repository's checkout. The repository is named by its git identity, which
`seam lock` reads on its own machine:

- **The origin URL is the key.** It is normalized, so the ssh and https forms
  of one repository (`git@host:owner/repo.git`, `https://host/owner/repo`) are
  one lock, from every machine.
- **Host and path are the fallback.** A repository with no origin is locked by
  its machine and its main checkout root. Every checkout seen is recorded the
  same way, so a repository that gains or changes its origin keeps its lock.
- **A side clone is its origin's repository.** A clone whose origin is a local
  path is a checkout of the repository at that path.

A second declaration of the same repository and name, from any project or any
machine, returns the first lock with its refs and state unchanged and records
the new checkout's identity on it; the owner's may also add projects to it
(below). Two locks on one repository and name cannot exist.

A lock's name is a token (`main` by default, or `release`), and it guards
`refs/heads/<name>` unless the declaration names other refs: full ref names
under `refs/`, or patterns with one `*`, such as `refs/tags/v*`. A declaration
also lists the projects whose restricted accounts may hold the lock (by
default the project the checkout maps to).

A lock's projects are not fixed when it is declared. The owner's declaration
of a lock that exists adds the projects it names (`projects`, or
`seam lock declare --projects`) to the ones the lock lists, and says which it
added, so a lock can list a project created after it. It adds only the projects it names,
never the checkout's default; a restricted account's declaration adds none;
and no declaration removes a project. This holds for host locks too.

A declaration from a [restricted account](https://thereisnospoon.org/docs/guides/peer-auth/) waits for the
owner: it is stored as requested, nobody can hold it, and the owner approves
or discards it on the console's Repo locks page. It must list a project the account
may write, or the account could not see its own lock. Everyone else declares
directly.

A declaration writes its refs and the checkout's identity where every caller
reads them, so it is a write into the global scope: a conversation that may not
write there (one bound to a confidential project, or confined by
`isolation.requests`) is refused a declaration, and records no new identity of
a checkout when it acquires a lock. It still lists, acquires, heartbeats and
releases locks.

## Holding a lock

Holding a lock works the way [claiming a task](https://thereisnospoon.org/docs/concepts/lease-based-task-claiming/)
does, with the same compare-and-set:

- **Acquire** takes a free lock for the current session, with a lease (900
  seconds by default, at most 4 hours).
- **Heartbeat** is acquiring again: the holder's lease is refreshed, and the
  hold keeps the time it began.
- **A lapsed lease is free.** A hold is live only while its lease has not run
  out; at the moment it expires, another session may take the lock, and the
  answer says it took over a lapsed hold.
- **Release** lets the lock go; only the holder may.
- **Force-release** is the owner's override, on the console's Repo locks page (or
  `seam lock release --force`): it ends any hold, live or lapsed.
- **A hold keeps its session live.** While its lease is live, the idle reaper
  does not end the session holding it, however quiet its landing goes, as with
  a live [task claim](https://thereisnospoon.org/docs/concepts/sessions/#liveness).
- **A session's holds end with it.** `session_end` and the SessionEnd hook
  free every lock the session holds; the reaper frees the lapsed holds of a
  session it ends.
- **A lost hold is news to its holder.** A holder whose lapsed hold another
  session took, whose hold the owner force-released, or whose lapsed hold the
  reaper freed is told once, as for a [lost claim](https://thereisnospoon.org/docs/reference/hooks/#claim-notices):
  a `Lock lost: ...` line naming the lock by id and name.

## Waiting for a lock

A busy lock is taken first come, first served. `seam lock acquire --wait` (or
`locks_acquire` with `wait`) joins the lock's queue instead of being refused,
and asks again every few seconds until the lock is the session's:

- **No barging.** While anyone waits, only the head of the queue may take the
  lock, the moment it is free or its hold lapses. Anyone else is refused with
  the next waiter and their own place in the queue (or that they are not in
  it). The holder's own heartbeat is never refused.
- **A place lasts while its waiter keeps asking.** A waiter that has not asked
  again within two minutes loses its place, and so does one whose session ended
  or is no longer live, so a killed or interrupted wait never blocks the
  sessions behind it. A waiter that asks again after losing its place joins at
  the back. A session that has ended cannot wait: its wait is refused, with the
  reason, and has to name an active one.
- **A daemon that cannot answer has refused nothing.** While it restarts, or is
  too loaded to read what it needs, a wait asks again, a little longer apart
  each time, and says so once on stderr. Its place is kept when the daemon is
  back within those two minutes.
- **The grant is an ordinary hold.** The head takes the lock with its next
  attempt, with a lease of its own, and leaves the queue; every other surface
  sees an ordinary holder.
- **Leaving.** `locks_release` from a session that waits and does not hold the
  lock leaves the queue. `seam lock acquire --wait --timeout 10m` gives up after
  ten minutes: it leaves the queue and exits 1. Interrupting it leaves the queue
  too. A session's places end with the session, as its holds do.

`seam lock acquire --wait` is made for an agent harness's background mode: it
prints its place on stderr when the place changes, and exits 0 once the
session holds the lock, so the agent is re-invoked then. `seam lock list` and
the console's Repo locks page show each lock's queue: how many sessions wait, and
which is next (named where the reader may see that session).

## The landing queue {#the-landing-queue}

When every tree on a branch must have passed the full gate exactly as it is,
agents that finish together pay for it: each one that loses the race for the
lock rebases onto the winner's commit and runs the gate again, so with N agents
the last may gate N times. A lock's landing queue has them hand their changes to
one lander instead, which stacks them, gates the stack once and lands it:

- **Submit.** An agent whose change is gated pushes it to a ref of its own
  (`refs/heads/land/<task>`) and submits it to the lock:
  `seam lock submit --task <id> --base <sha>`, with the ref, its tip (the
  checkout's HEAD by default) and the base it was gated on, all full commit ids.
  The entry joins the back of the queue. A lock holds one open entry per ref,
  and one per task: a resubmit of the same ref by its submitter updates its tip
  and base in its place, and is refused while the entry is in a batch.
- **Take.** The lander, holding the lock (or running under
  `seam lock run --name land`), takes a batch: `seam lock take --max 8` moves
  that many queued entries, in queue order, into its batch, after any batch a
  holder before it took and never settled.
- **Settle.** Having landed what it could, the lander settles each entry of its
  batch: `--landed <sha>` with the commit it landed as, `--ejected <reason>`
  (`conflict`, `gate_failed`, `ref_missing`, `tip_moved` or `other`), or
  `--requeue`, back to its place in the queue.
- **The submitter is told.** A landed or ejected entry's submitter is told once,
  at its next prompt or Seamless call (`Landed: your entry ... landed as ...`),
  as for a [lost claim](https://thereisnospoon.org/docs/reference/hooks/#claim-notices), and
  `seam lock wait-entry <entry>` waits for it in the background: exit 0 landed,
  1 ejected, 124 when `--timeout` runs out. Settling writes nothing else: it
  clears no gate and closes no task.
- **Withdraw.** The submitter takes a queued entry back out with
  `seam lock withdraw <entry>`.

Seamless runs no code of the repository and pushes nothing: the lander does
the stacking, the gate and the push. The queue belongs to whichever lock the
change is submitted to, `main` by default; a deployment whose landers must not
hold `main` while they gate declares a lock of its own (`--name land`) and
submits there. An entry carries a ref, commit ids, a task id, sessions and a
reason code, never free text. Its ref and commits are shown to everyone who
reaches the lock, since they are in the shared repository; its submitter and
task only to a reader who may see them. A conversation that may not write the
global scope (bound to a confidential project) submits only
`refs/heads/land/<task id>` with that task: a ref made of ids. A settled entry
stays readable for a week.

## Host locks {#host-locks}

Some work contends for a machine rather than a repository. A full test gate
can keep every core of the machine it runs on busy, so two gates of different
repositories slow each other down as much as two gates of one. A host lock
guards one machine, so such jobs take turns there:

- **Keyed by machine and name.** `seam lock declare --host-lock gate` declares
  `HOST example-host gate` on the machine it runs on. The machine is its host
  name, lower-cased and cut at the first dot, so `Example-Host.local` and
  `example-host` are one machine, whatever account asks.
- **Slots.** `--slots 2` lets up to two sessions hold it at once (one by
  default, at most 64). Each hold has its own lease, heartbeat and release.
  The queue works as for a repo lock, with no barging: a free slot goes to the
  head of the queue.
- **No refs.** A host lock guards no ref and answers to no repository, so the
  commit-time hooks ignore it and no briefing names it.
- **Held from its own machine.** A session takes a host lock only from the
  machine the lock names; a `locks_acquire` from another machine is refused.
  It may list a host lock of any machine.
- **The rest is a repo lock's.** Leases, heartbeats and lapsed holds, the queue,
  force-release (which ends every hold), a hold keeping its session live, a
  session's holds ending with it, and the `Lock lost:` notice (naming the host
  lock) all work as above. A full lock with a lapsed hold is taken over the
  same way: the session that takes the slot frees every lapsed hold.
- **Restricted accounts.** A restricted account's declaration waits for the
  owner and must list a project it may write, as for a repo lock, and it holds
  the lock only through such a project. A reader who may not see a holder is
  told only how busy the lock is: `busy, 1 of 1 slots held, 2 waiting`.

Every `locks_*` tool takes `kind=host` with the lock's `name`; the machine is
the caller's own unless `host` names another. `seam lock` takes
`--host-lock NAME` in place of `--name`, and `seam lock list --host` lists
this machine's host locks.

## Running a command under a lock {#running-a-command-under-a-lock}

`seam lock run` holds a lock for exactly as long as a command runs:

```sh
seam lock run --host-lock gate -- make check
seam lock run --name land -- ./scripts/land.sh
```

- **It waits its turn.** A busy lock puts the run in the lock's queue, with one
  line on stderr while its place stays the same:
  `seam lock run: waiting for HOST example-host gate: busy, 1 of 1 slots held, 2 waiting (number 1)`.
  `--timeout 10m` gives up after ten minutes.
- **It rides out a restart.** A run asks a daemon that stopped answering again
  until the timeout, and keeps its place in the queue as any wait does. A
  daemon it cannot reach at all from the start fails it after 30 seconds.
- **Runs take turns, one session's too.** Each run has a hold and a place of its
  own. Two runs an agent starts side by side in a one-slot lock run one after
  the other, and neither's end frees the lock under the other. For the same
  reason `locks_release` from the session leaves a run's hold to the run. A
  run started while its session holds the lock itself (`seam lock acquire`)
  takes that hold over and releases it at its end.
- **It holds the lock while the command runs**, refreshing the hold every
  quarter of its lease (`--lease`, two minutes by default), and releases it
  when the command ends. A run killed outright stops refreshing, so its hold
  lapses within the lease.
- **It goes on after its agent's shell has ended.** A run can outlive the shell
  that started it (a stopped task, a closed terminal). It keeps refreshing its
  hold, and releases it when the command ends. Under a
  [family-shaped account](https://thereisnospoon.org/docs/guides/family-fences/#restricted-accounts-family-shapes),
  whose sessions belong to the process tree that started them, that is because
  the run's own process is recorded with what it was answered. A run started
  before that record existed is refused everything but its release, so the next
  waiter need not wait out the lease. It proves itself by an id it mints and
  sends only to the daemon, which shows it nowhere.
- **It exits with the command's status**, or 128 plus the signal's number when
  a signal ended the command, and prints nothing of its own. A failure of the
  lock itself - no such lock, the feature off, a declaration still waiting for
  the owner, the timeout, a daemon that is not there - exits 75 with a
  `seam lock run:` line on stderr saying why, and the command never runs.
- **Signals reach the command.** The command runs in a process group of its
  own, and SIGINT, SIGTERM and SIGHUP are passed on to that group.
- **Nested runs pass through.** The command's environment carries
  `SEAMLESS_LOCK_HELD`, naming each lock the runs around it hold. A
  `seam lock run` of the same lock inside the command runs its own command
  without waiting (at one slot it would otherwise wait for itself forever),
  and `seam lock acquire` or `seam lock release` of that lock says the
  enclosing run holds it and leaves the hold alone. An entry whose run is not
  an ancestor of the process is stale and counts for nothing.
- **From a terminal**, where no agent session binds the call, a run starts a
  session of its own to hold the lock as.

## What a session is told

With repo locks on, a session that starts in a checkout of a repository with
a declared lock - any checkout or worktree of it, on any machine - is told in
its briefing, before it does anything:

- one `LOCK` line per lock it may see: `free`, or who holds it, for how long
  and until when, with the queue's length while anyone waits;
- `LOCK hooks off` when its checkout runs no lock hook;
- the other live sessions in a checkout of the repository, by name with their
  idle minutes, counting the ones it may not see.

Its prompts then repeat a lock's line once whenever the lock's holder
changes, so a session waiting for a lock learns when it is free. A lock
outside the session's reach, and a declaration still waiting for the owner,
get no line. The lines and their rules are in
[the hooks reference](https://thereisnospoon.org/docs/reference/hooks/#repo-locks).

## Who may see and hold a lock

A lock has no project, so no project fence judges it:

- **The owner** sees and holds every lock, from any conversation on any host:
  a lock's state carries no content.
- **A [restricted account](https://thereisnospoon.org/docs/guides/peer-auth/#repo-locks)**, on this machine or
  through a relay, sees and holds (and waits for) a lock, of either kind, only when one of its
  listed projects is a project the account may write, judged on every request.
  The owner alone sets the listed projects: in the declaration, and by naming
  more in a later one, which adds them. Outside that reach the lock does not
  exist for it: not listed, and refused in a missing lock's words.
- **A holder or a waiter is named** only to a reader who may see that session;
  anyone else reads "another session". A restricted reader sees no repository
  identity at all, and no agent sees the identities of a lock a restricted
  account declared; the console shows them to the owner.

A lock is a coordination signal between cooperating agents: holding one tells
every other agent that the refs it guards are being landed. On its own it does
not stop anyone from pushing; the hooks below do.

## Checked at commit time

Two git hooks a repository can add make git check the lock where a guarded ref
moves: reference-transaction, for every ref update in the checkout (a commit, a
merge, a rebase, a reset, a tag), and pre-push, for the refs a push updates on
the remote. Each runs `seam lock check`, which refuses an update that moves a
guarded ref unless the caller may move it: an agent session only while it holds
the lock, an agent with no live session (its environment says it is Claude
Code or Codex) never, anyone else, such as the owner at a terminal, unless
another session holds it. The refusal names the lock, the holder, since and
until. A missing
`seam` or an unreachable daemon warns and lets the update through. See
[commit-time lock checks](https://thereisnospoon.org/docs/guides/coordinate-agents/#commit-time-lock-checks)
for the hook lines and what each refusal means, and `seam doctor` for a
checkout whose repository declares a lock but runs no hook.
