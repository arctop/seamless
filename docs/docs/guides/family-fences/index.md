# Fence a family of projects

> Family fences - isolate several projects as one unit with compartments inside, open standing flows out of it, change membership as previewed releases, give restricted accounts a family's reach and a control view, and approve the tasks they propose.

[Project isolation](https://thereisnospoon.org/docs/concepts/project-isolation/) fences one project at a
time. That suits a client project or a private notebook, but not a body of
work spread over several repositories: fence each of them and every move
between them becomes a request you approve, so you approve everything or
fence nothing.

**Family fences** isolate a family of projects as one unit. Inside the
family, agents read and write across the members freely. Outside it, the
family presents one fence, confidential or sealed. A member that holds
something more sensitive than the rest can be a **compartment**, which keeps
its own fence against its siblings. The feature is off by default; off, an
install that never fenced a family behaves exactly as it always has.

## A layout that rarely asks you anything

Fences prompt you where content crosses them, so put the edge where crossings
are rare:

| Project | Where it sits | Why |
|---|---|---|
| `example-app`, `example-web`, `example-docs` | plain members of the confidential family `example-co` | The day-to-day work. Agents move and write between them all day, and no move or write between them asks you anything. |
| `example-vault` | a confidential compartment of `example-co` | Secrets the family's work sometimes needs. The family can write into it; nothing comes back out. |
| `example-client` | outside the family, a standalone confidential project | Confidential information that has nothing to do with the family's daily work. Requests come up only at this edge. |
| `example-tracker` | outside the family, an open project, with a standing flow for tasks and notes | Where the family files work for others to see. |

Keep the projects your agents work across every day as plain members. Put a
project in a compartment, or leave it outside the family as a standalone
confidential project, only when keeping its content apart from the family is
worth a request each time an agent needs it.

## Turn it on

- **Settings > Features**, the **Family fences** row, or its box in the
  optional features at the end of Home's getting-started lines.
- Or the config file, `features.family_fences: true`, or the environment,
  `SEAMLESS_FEATURES_FAMILY_FENCES=true`
  ([configuration](https://thereisnospoon.org/docs/reference/configuration/)).

The switch gates the surfaces that make and change fences: the
[Families section](https://thereisnospoon.org/docs/reference/console/#family-fences)'s changes, the restricted
accounts' family-shaped reach, the `family_change` tool and the approval of
proposed tasks. It never gates enforcement: a fence you made keeps holding
with the switch off ([below](#when-the-switch-is-off)).

Two things go with it:

- **Access requests come with the switch.** While it is on, access requests
  are on too, as if `isolation.requests` were true, and turning it off returns
  them to `isolation.requests`'s own value, both without a restart. With them,
  the fences judge each conversation by everything it read
  ([the one rule](https://thereisnospoon.org/docs/concepts/project-isolation/#the-one-rule)), and a crossing
  becomes a request you approve; without them, the fences judge the session
  each call is bound to, and an agent can change its binding: one that read a
  compartment could bind to a plain member and write there. A grant you
  already gave keeps its own end when the switch goes off, and counts again
  only if requests come back on before then. `seamlessd doctor` says when the
  switch is what turned them on.
- **Under peer_auth, an approver passkey.** Every release of a fenced family
  and every approval of proposed tasks takes your passkey there, so
  [enroll one](https://thereisnospoon.org/docs/guides/peer-auth/#enroll-an-approver) before you need it.

## Plain members and compartments

A fenced family has one level for the outside, with the meanings a single
project's isolation has:

- **Confidential.** No project outside the family reads into it, and its
  sessions write nothing out - no global memory, nothing into a project
  outside it - except through the [standing flows](#standing-flows) you open.
  Writes into the family from outside stay allowed, as they are for a
  confidential project: that is how knowledge gets in.
- **Sealed.** Confidential, and nothing enters from outside either. Its
  members' briefings drop your global memories.

Its members are plain or compartments, and the role is the member's own
isolation: an open project is a plain member, a confidential or sealed one a
compartment at that level.

| From | Into | Read | Write |
|---|---|---|---|
| a plain member | another plain member | yes | yes |
| a plain member | a compartment | only through a read grant you approve (a move, for a sealed one) | yes into a confidential one, and the answer leaves out its content; no into a sealed one |
| a confidential compartment | a plain member | yes | no, and no request opens it (two ways that work are below) |
| a sealed compartment | a plain member | no | no |
| a compartment | another compartment | only through a read grant you approve, never when either is sealed | only through a write grant you approve, never when either is sealed |
| outside the family | a member | no (a grant or a move, as for any fenced project) | yes, unless the family or the compartment is sealed |
| a member | outside the family | as the outside project's own fence allows, unless the family or the compartment is sealed | only through a [standing flow](#standing-flows) from a plain member, or, into a confidential project, a write grant you approve, never when the family or the compartment is sealed |

The grants and moves are the [access requests](https://thereisnospoon.org/docs/concepts/project-isolation/#asking-for-access)
the switch turns on, as `isolation.requests` does; without them there are
none, and a cell that names only them reads no.

**From a compartment into a plain member.** A grant opens only a project that
is fenced against the one asking, and a plain member is open to its own
compartments. So a conversation working in `example-vault` cannot write into
`example-app`, and its `access_request` or `seam access request --write` for
it is answered that there is nothing to request. Two ways work:

- **Ask from the plain member.** A conversation working in `example-app` asks
  for a read grant of `example-vault`. Once you approve it, that conversation
  may write what it read there into `example-app`, and into no other plain
  member.
- **Fence the plain member for a while.** Make `example-app` a confidential
  compartment, which is a tightening. Now the conversation in `example-vault`
  can ask for a write grant of it. When the work is written, make
  `example-app` plain again: that is a **release**, so its preview shows you
  what the family can read once more, and it ends the grant.

Plain members share as one project would: sibling findings in each other's
briefings, and reads with an explicit `project=` across them. A compartment's
briefing takes its plain siblings' findings (a sealed compartment's takes
none), and no sibling's briefing ever carries a compartment's. Every briefing
says where it stands, for example:

```text
Isolation: confidential family example-co -- writes outside the family are disabled
Isolation: confidential compartment of family example-co -- writes outside this project are disabled
```

A project belongs to at most one fenced family, and a member of one belongs
to no open family. Its isolation changes only in Settings > Families (the role
change below): the isolation control on its project page refuses a member.
Parent links stay inside one unit, never across the family's edge and never
to or from a compartment, and `gardener_propose` refuses to split a member.

## Fence a family

**Settings > Families** (`/console/families` opens it) holds every family, open
and fenced; it is in Settings' list at every level once the switch is on, and
Settings > Features and Settings > Workspaces both link it. Each
family is drawn as its fence: a dashed line for an open family, a solid one
for confidential, a doubled one for sealed. An open family's card has a
**Fence** menu, and its page **Fence it** tiles, that fence it at a level;
**New family** at confidential or sealed fences a new one of the projects you
pick. An open project joins as a plain member, a confidential or sealed one as
a compartment at its own level; to make a plain member a compartment later,
change its role.

Fencing shows its preview first, like every change below. From a shell,
`seamlessd family preview` prints the same preview and changes nothing, and
`seamlessd family list` shows each fenced family with its level and its
members' roles ([the CLI](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_family)):

```bash
seamlessd family preview fence example-co confidential example-app example-web example-docs
seamlessd family list
```

## Changing a family: releases and tightenings

There are eight kinds of change. Fencing starts in Settings > Families; every
other change is made from the family's own page, `/console/families/<name>`,
and a role or a level can move either way:

| Change | What it is |
|---|---|
| Fence a family | a tightening |
| Attach a project, as a plain member or a compartment | a **release**: the project's content enters the family |
| Detach a member | a **release**: what it holds of the family leaves with it |
| A member's role: plain to compartment, or a compartment tighter | a tightening |
| A member's role: compartment to plain, or a compartment looser | a **release** |
| The family's level: tighter | a tightening |
| The family's level: looser | a **release** |
| Open a standing flow | a **release** |
| End a standing flow | a tightening |
| Unfence the family | a **release** |

A release is any change that lets content reach a place it could not reach
before; everything else is a pure tightening. An attach, a detach and an
unfence are releases by their kind, even when no reach opens: their preview
says so rather than claiming that reach opens. A standing flow opens an edge
of its own, so its preview names what it carries and where: the kinds the
plain members' sessions may send into the destination, which a compartment's
content never rides.

**The preview and its hash.** A change form opens its preview: the fences
that move, what becomes readable or writable where, in the danger tone for a
release, and, as things stand now, the live grants it ends, the live
conversations the new fences judge at their next request, and for a detach
how many of the project's items were written from elsewhere in the family.
What it touches in a locked project your browser has not unlocked stays out of
the page, which says so in one line. The preview's hash covers all of it, and
the hash is what you approve: applying sends it back, and a change whose
effects moved since - another change landed, a member's isolation changed -
is refused with a fresh preview to look at instead.

**What a release takes:**

- **Under peer_auth, your passkey.** Its challenge is the change's hash, so
  the signature covers exactly the preview you saw. Use the browser you
  sign in to the console with, on [the passkey
  origin](https://thereisnospoon.org/docs/guides/peer-auth/#the-passkey-origin), and
  [enroll an approver passkey](https://thereisnospoon.org/docs/guides/peer-auth/#enroll-an-approver) first:
  without one, no release can be applied there. Pure tightenings still can.
- **Without peer_auth, your confirm**, the proof that loosening a single
  project's fence takes. A paired device is refused, but without peer_auth
  Seamless cannot tell your browser from an agent that holds the bearer key,
  so the confirm keeps an honest agent's mistake out, not a determined one
  ([limits](#honest-limits)).

**What a tightening takes:** a confirm carrying the preview's hash. Your
agents may confirm one too (under peer_auth the change record then says an
agent decided), and so may a restricted account whose entry sets
[`tighten`](#tighten-and-family-change).

**What happens to live work.** Every conversation is judged by the new fences
at its next request, as after loosening a project today. A live grant from
or to a project the change moves - into or out of the family, or between
plain member and compartment - ends. A detached project, and every member
of an unfenced family, leaves at the level it presented - standalone
confidential or sealed, never open - and opening it afterwards is a
project's ordinary loosen.

Each applied change is kept in the family's change record on its page, and
records a `family.changed` event.

## Standing flows

A confidential family writes nothing out except through a **standing flow**:
your approval, made once on the family page, for the family's content to go
into one project outside it, for the item kinds you list:

- **`task`** and **`note`**: an agent in a plain member files tasks and notes
  in the destination. Memories and trials never go through a flow: a memory
  would enter every briefing there.
- **`board`**: opens the [message board](https://thereisnospoon.org/docs/reference/mcp/board/#what-may-go-where)'s
  edge between the family's plain members and the destination, both ways.
- **`warrant`**: kept for warrants. A flow of this kind on the family page
  goes into a project, and an executor is no project, so it decides nothing
  for one. Whether a warrant filed from inside the family reaches an
  executor before you sign (and runs unsigned when its action is automatic)
  is the clearance rule, with the executor's `cleared_for` entry in the
  config file's warrants block read as the standing flows of kind `warrant`
  into it: the family's label, `family:example-co`, as the family's flow, a
  project's slug as a flow out of that project. A plain member's content is
  cleared only through the family's label, and a compartment's needs its own
  slug and the family's label together
  ([configuration](https://thereisnospoon.org/docs/reference/configuration/#warrants)).

Opening a flow is a release; ending one is a tightening, and an ended flow
carries nothing more. A flow carries the family's content only: a
conversation that read a compartment holds the compartment's content too, and
no flow carries that out. A [proposed task](#proposed-tasks-and-approval)
into a standalone fenced project outside the family also needs a flow of kind
`task` into it.

## The clearance rule, worked through

Underneath, family fences are the one rule
[project isolation](https://thereisnospoon.org/docs/concepts/project-isolation/#the-one-rule) already has:
**every write must be cleared for everything the conversation holds.** A
family adds one label: a conversation that holds a plain member's content
holds `family:example-co`, and one that holds a compartment's holds the
compartment and `family:example-co`. A family label is cleared into every
member of its family, a compartment only into itself, and nothing into a
project outside the family except through a standing flow that covers the
write's kind.

The rule follows each conversation while access requests are on (the switch,
or `isolation.requests`), and each agent tree of a family-shaped
[restricted account](#restricted-accounts-family-shapes) always. With the layout above:

| The conversation | Its label | The write | Outcome |
|---|---|---|---|
| homed in `example-app`, read `example-web` | `family:example-co` | a memory into `example-web` | written: a member of the family |
| the same | `family:example-co` | a note into `example-vault` | written (a confidential compartment); the answer leaves out the compartment's content |
| the same | `family:example-co` | a task into `example-tracker` | written through the standing flow, and stamped |
| the same | `family:example-co` | a memory into `example-tracker` | refused: the flow carries tasks and notes only |
| the same | `family:example-co` | a memory into the global scope | refused: nothing leaves a confidential family but its flows |
| one that bound a session in `example-vault` | `example-vault`, `family:example-co` | a memory into `example-app` | refused: the compartment is cleared only into itself |
| the same | `example-vault`, `family:example-co` | a task into `example-tracker` | refused: no flow carries a compartment's content |
| the same | `example-vault`, `family:example-co` | a memory into `example-vault` | written |

A refusal names what the conversation holds and where it may still write: the
projects cleared for all of it that its own fences also let it write into. A
sealed compartment it does not work in is never offered, though the family's
content is cleared for it, since the compartment would refuse the write:

```text
memory_write: this session holds content from example-vault, family:example-co, so it writes only into example-vault: a write into project example-app is refused
```

**The stamp's `flow`.** Wherever the rule follows the conversation, a write a
standing flow carries out of the family records where its content may have
come from, as every write across a fence does
([provenance stamps](https://thereisnospoon.org/docs/concepts/project-isolation/#provenance-stamps)):
the stamp names the family's label and the flow, read as
`family:example-co (flow 7Q2M9XKD)`, and a memory or note keeps it in its
frontmatter:

```yaml
may_contain:
  - project: family:example-co
    flow: 01M9...7Q2M9XKD
```

A write inside one family carries no stamp: the whole family is one unit.

## Restricted accounts: family shapes {#restricted-accounts-family-shapes}

Under [peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/#restricted-local-accounts), an entry
under `peer_auth.restricted` may draw its reach from a fenced family instead
of naming projects ([shapes](https://thereisnospoon.org/docs/guides/peer-auth/#shaping-an-accounts-reach)):

```yaml
peer_auth:
  restricted:
    - account: _example_agent
      family: example-co                # the family's plain members
      compartments: [example-vault]     # and content work in this compartment
      exclude: [example-docs]           # taken out of every list
      open: [example-tracker]           # open projects outside the family
    - account: _example_dispatch
      family: example-co
      control: [example-vault, example-client]   # task metadata only
      open_read: [example-tracker]      # open projects it reads and never writes
      tighten: true                     # may confirm the family's pure tightenings
      board_direct: true                # names other accounts' sessions on the board
```

- **`family`** reaches the family's plain members that are not locked.
- **`compartments`** adds content work in the compartments listed, while each
  is a compartment of that family.
- **`open`** adds open projects outside the family. The rule still keeps the
  family's content out of them except through a standing flow.
- **`open_read`** adds open projects outside the family that the account
  [reads and never writes](#read-only-reach-open_read).
- **`exclude`** still works: a project it names is reached in no list,
  whatever it becomes.
- **`control`** and **`tighten`** are below.
- **`board_direct`** lets the account's sessions and any account's address
  each other by name on the [message board](https://thereisnospoon.org/docs/guides/message-board/#addressing-across-accounts-board_direct)
  while both work in plain members of the family that both accounts' own
  entries reach. What a message may be is still the board's edge.

`compartments`, `control`, `open`, `open_read`, `tighten` and `board_direct`
need `family`; `only` never goes with `family` or `open_read`; a project is
never under both `compartments` and `control`, and a project under
`open_read` is under none of `open`, `compartments`, `control` and
`grantable`; and an account listed as a warrant executor cannot also be
restricted. The file is refused at load otherwise. The reach is judged on
every request, from the topology and the locks as they stand then. Each
agent tree of the account is held to the rule: one that read a compartment
writes only where that compartment is cleared, while a tree that read only
plain members writes across them. The label is taken over the whole process
chain, so an agent a tree starts inherits what its ancestors read; a request
without a kernel-reported chain reaches nothing, since nothing it read could
count. With the feature off, a family-shaped entry reaches nothing.

A tree works in a compartment through a session it started there. An agent's
sessions belong to its tree through the conversation its SessionStart hook
recorded. A job with no hook, such as a scheduled script that runs one
`seam call` per tool call, has no conversation: its `session_start` records
the new session against the job's process, which the daemon picks from the
kernel's chain for that connection
([process trees](https://thereisnospoon.org/docs/guides/peer-auth/#process-trees)). Every later
`seam call` the job runs names the session (`session: <name>`) and counts it,
and a tree that the job's process does not head is refused it, as it is any
session it did not start. A `session_start` refused this way starts nothing:
a session it created is ended at once, and one it resumed is left as it was.
A [`seam lock run`](https://thereisnospoon.org/docs/concepts/repo-locks/#running-a-command-under-a-lock)
whose shell has ended goes on as before, since its own process is recorded
with what it was answered.

Its refusals point the account at the projects `project_list` shows, as every
shaped entry's do. `seamlessd doctor` prints a `peer_auth.restricted` row per
entry with the family, its level and what each list reaches now, and fails
the row while the feature is off. The startup log adds `family=`,
`compartments=`, `control=`, `open=`, `open_read=` and `tighten=`, and
`board_direct=true` for an entry that sets it.

Naming a session does not borrow it. A call acts as a session in a member of
the family only when its own tree already holds that member, whether it names
the session with `session`, with `session_id` (on the tools that end a session
or claim, change and release as one) or with `session_start`'s `name`,
whatever `project` or `cwd` that call gives beside it. A connection bound to a
session is judged by the project the session is in as well as by the one it was
bound under. Any other call is refused before it writes anything, and what waits for that
session still waits for it. Plain members count as one here: a tree working in
one of them may name a session in another.

### Read-only reach: `open_read` {#read-only-reach-open_read}

A project under `open_read` is read and never written. Use it for an account
that should see open projects but send nothing out of its family by its own
hand, such as a hub agent whose only outward channel is a separate, guarded
writer. Seamless sees only what it served. The agent's chat and files can
hold family content Seamless never saw, so an open project the account could
write would be a way out, even for a tree whose Seamless label is empty.

While the project is open and not locked, and the request carries a
kernel-reported process chain, as `open` requires:

- **Reads work.** `memory_read`, `notes_read`, `tasks_list`, `recall` and
  `seam task wait`, with `project=` from a session in the family, or from a
  job that has no session.
- **No write of any kind lands there.** A standing flow from the family into
  the project, of any kind, does not open it for this account: the account's
  reach is judged before any flow. That covers tool writes, edits and claims
  of its items, and moves into it.
- **No session is placed there.** `session_start project=` is refused, and a
  SessionStart in a clone the project maps records nothing and answers with a
  notice naming the read-only reach. So no hook capture lands there, and no
  board channel is opened there.
- **No board message goes there.** The account's sessions may not join a
  channel homed there, and a standing flow of kind `board` does not open the
  edge for them.
- **Its searches leave nothing there.** A `recall` into the project records
  its `recall.miss` or `retrieval.injected`, which carry the query, under the
  caller's own project instead, marked `filed_away` (naming no project), and
  the gardener's memory-wanted pass leaves those alone. The same holds for
  every caller and every project it may not write: an `open` project its
  clearance does not clear, or any project outside a fenced home.

Its refusals name the read-only reach ("account X reads project P and does
not write it") and point at `project_list`, where the project's row carries
`read_only: true`. Once the project is fenced or locked, it is no longer
reached at all, judged on the next request; `exclude` still wins over it.
`seamlessd doctor` lists it as `open (read only) [...]` with each project's
state now, and warns about a project that does not exist, is locked or is not
open.

### The control view: `control` {#the-control-view}

A project under `control` - a compartment of the family, or a standalone
confidential or sealed project - is never readable or writable to the
account. Its tasks read through the **control view**: `tasks_list project=`,
`tasks_list id=` and `tasks_ready project=` answer one fixed row per task,
whatever the task sets:

- `id`, `status`, `updated_at`;
- `gate`: whether it is open, and its who, what, decision and ready-when;
- `depends_on`: the ids the account may see;
- `approval`: `state` and the approved content `hash`;
- `plan_ref`: an opaque id for the task's plan, stable for grouping, useless
  for guessing the plan's name (`plan=` takes it);
- `withheld`: the fixed list of what is left out - title, body, plan,
  claimed_by, created_by and commits.

Reading the view **adds no label**: its fields are ids, states, times, hashes
and the gate's words, never what an agent wrote, so the account's later writes
are judged as before. The gate's words are the one deliberate window out of a
controlled project, and an agent that sets a gate there is told the control
view can read it. `seam task wait <id>` waits on a controlled task the same
way ([seam task wait](https://thereisnospoon.org/docs/reference/cli-seam/#seam_task_wait)). Everything else
in the project - memories, notes, trials, recall - is refused as for any
project outside the reach.

The control view also files **proposed tasks**: `tasks_add project=` into a
controlled project files a task held for your approval, and the account may
adjust or drop its own proposal until you approve it.

### `tighten` and `family_change` {#tighten-and-family-change}

An entry that sets `tighten: true` is offered the `family_change` tool while
the feature is on (no other caller sees it, and it is not part of the
[default tool list](https://thereisnospoon.org/docs/reference/mcp/)). It previews, then confirms, a pure
tightening of the account's own family: fencing it, a tighter level, a plain
member made a compartment or a compartment made tighter, or the end of a
standing flow. Call it with `action=preview` for the change's hash and what it
moves, in counts, then with `action=confirm`, the same change and that hash.
A release is refused there: releases are yours, on the console.

### Tab grants: `grantable` {#tab-grants}

A compartment the account's agents need only now and then goes under
`grantable` instead of `compartments`. No tree of the account reaches it until
you grant it to one agent tab, for a bounded time:

```yaml
peer_auth:
  restricted:
    - account: _example_dispatch
      family: example-co
      grantable: [example-vault, example-ledger]   # asked for by one tab at a time
```

- **What it may name.** A compartment of the family, or a standalone
  confidential project. `grantable` needs `family`, and never names a project
  `compartments`, `open` or `open_read` names. It may name one `control` names: the
  account then reads that project's tasks through the control view between
  grants.
- **The ask.** A tab asks with `access_request project=example-vault`, and a
  `session_start project=example-vault` refused for want of a grant files the
  same request. Seamless states the facts itself: the account, the tab's
  session and its agent process, the project, read and write inside it, and
  the lengths you may choose (until the tab's session ends, 1 hour or
  4 hours), each capped by `peer_auth.max_lease`. The agent's reason, at most
  200 characters, is shown as its own words. While the request waits, the tab
  that filed it takes it back with `access_request withdraw=R-7F3K`.
- **What is refused.** A request for a project not under `grantable` files
  nothing, in the same neutral words as every shaped entry's refusals. So does
  a request for a sealed project: a sealed project is reached only by its own
  sessions.
- **Your approval.** Your passkey on the request's console page, or
  `seam approve <id>` in your own terminal. The in-session Touch ID dialog is
  not offered for it, because its approver key lives in your account, not the
  agent's. The request's page and the agent's refusal both say so.
- **While it lasts.** That tab alone (the agent the request named, and the
  processes it starts) reads and writes the project, and
  `session_start project=example-vault` binds there. Another tab of the same
  account does not. A locked grantable project needs no lease besides: the
  grant is the lock's approval for that tab, with the same end. The tab is held
  to the clearance rule like any tree, so once it has read the project it
  writes only inside it: not into the family's plain members, not into the
  open projects on its list, not into global. Its event log follows the same
  rule: a tool call filed under a project the tab's label is not cleared for
  (its home in a plain member, say) is recorded there with its tool and
  outcome only, `withheld: true`, as a leased agent's calls are.
- **The end.** The grant ends at the tab's SessionEnd (`access.revoked`,
  reason `session_ended`) or when its length runs out, whichever comes first.
  It is never extended: a new request is a new approval. An end you did not cut
  short is recorded once as `access.expired`.

**One tab per compartment visit.** The label only grows: a tab that read the
project keeps it after the grant ends, and with the project out of its reach
it writes nowhere at all. Start a new tab for the next piece of work.

Doctor's row for the entry adds `grantable [...]`, each project with its state
now, and warns for one no grant can open (missing, sealed, a plain member, or
not fenced). The startup log adds `grantable=`.

### Conversations only: `converse` {#converse}

A project the account's agents may talk to, but never read, goes under
`converse`. One agent tab of the account may ask you for a
[board conversation](https://thereisnospoon.org/docs/guides/message-board/#conversations-across-a-fence) with a session
of yours working there, and that is all the entry gives it:

```yaml
peer_auth:
  restricted:
    - account: _example_dispatch
      family: example-co
      control: [example-ledger]
      converse: [example-safe, example-legal]   # a conversation you open, nothing else
```

- **What it may name.** A confidential or sealed project, other than a plain
  member of the account's own family (its own unit, where `board_post`
  already carries text). Unlike `grantable`, a sealed project is accepted: a
  conversation crosses into it only through your own opening, and nothing
  else of it is reached. An open project is refused when the agent asks,
  because no fence leaves anything to confine; `open` or `open_read` reach
  one. `converse` needs `family`.
- **Beside `control` and `grantable`.** A project under `control` or
  `grantable` is already one the account may ask a conversation into, with a
  conversation's ordinary conditions. `converse` names a project the account
  reaches no other way, so a slug under `converse` and under any other list
  of the entry (`control` and `grantable` included) is refused when the
  config loads. `converse` therefore never loosens or tightens `control`: a
  control project keeps its control view, its typed control messages and its
  ordinary conversations, and a converse project has none of them.
- **What it gives.** `board_conversation action=request project=example-safe`,
  and nothing else of the project: `project_list` does not list it, and no
  memory, note, task (not even a task's metadata), recall hit, grant or
  control message reaches the account from it. The agent knows the slug only
  because you gave it.
- **Your approval, each time.** Only your passkey on the request's console
  page, or `seam approve C-XXXX` in your own terminal, opens one. The Touch ID
  dialog, an agent (the owner's account's included), a warrant, a standing
  approval or an earlier approval opens nothing: a second request is a new
  decision. You pick the other side from the sessions of your own account
  working in the project; a restricted account's session is never offered and
  is refused. The choices are `session`, `1h` and `2h`, with `1h` preselected
  whatever the agent asked for, and none lasts longer than two hours
  (`session` included; `peer_auth.max_lease` may cut it shorter). No release
  is offered, and one asked for is refused. You close it whenever you like,
  as any conversation.
- **Where it is recorded.** The conversation's record and every event about
  it (requested, opened, closed or denied, expired, and its messages'
  `board.posted`, `board.delivered` and `board.refused`) are filed in the
  project it went into, never in the asking tab's home, and carry
  `reach: converse`. Events carry who, when and counts, never a message's
  text. A [security monitor](https://thereisnospoon.org/docs/guides/security-monitor/) sees the same.

**The tab that talked stays confined, after the conversation too.** From the
first answer it hears, the tab:

- writes only where the project's content may go (the clearance rule above;
  for a sealed project, nowhere it reaches);
- sends nothing on the board anywhere but into that project: not to a session
  at home, not to a channel, not into another conversation
  (`board.refused`, reason `converse`);
- asks for no conversation into another project (`board.refused`, reason
  `converse`, tool `board_conversation`);
- requests no warrant, in any catalog (`access.refused`, reason
  `warrant.converse`), and a warrant it asked before is refused when an
  executor files it (`tasks_file` code `converse`).

None of this ends when the conversation does: with no release, what the tab
heard stays with it. Start a new agent tab for the next piece of work, one tab
per piece of work. Another tab of the same account that heard nothing is
untouched.

**Known limit.** The agent's own transcript (its client's session file) keeps
what it was told, as it keeps everything else the agent saw; Seamless does not
reach into it. A flagged session's transcript copy holds it too.

Doctor's row for the entry adds `converse [...]`, each project with its level
now, and warns for one no conversation can be asked into (missing, open, or a
plain member of the family). The startup log adds `converse=`. A change to an
entry's `converse`, `control` or `grantable` list is recorded as
`access.reach_changed` at the next start
([security monitor](https://thereisnospoon.org/docs/guides/security-monitor/#restricted-entry-lists)).

## Proposed tasks and approval

A proposed task is a real task in its plan, held: not ready, not claimable,
and in no ready queue until you approve it. Your agents see it in the plan's
own group (`tasks_ready plan=`), and an agent that can write the project may
adjust it; it stays proposed.

You approve on the console. A plan's page lists its proposed steps under
**Waiting for your approval**, each with its project, title, whole body,
dependencies and content hash, and so does a proposed task's own page. Press
**Approve** on one, or check several and press **Approve selected**. Under
peer_auth one passkey approves the whole selection, over the batch's hash;
without it, a confirm. If any task in the selection changed since the page
showed it, nothing is approved and you get a fresh view.

Approving records each task's content hash - its project, title, body and
dependencies - and that is what an outside program reads through the control
view as "approved at hash H". A later change to its title, body, dependencies
or project, or a line appended by anyone but you on the console or a session
in its own project, sends it back to **Waiting for your approval**. Status,
gate and claim changes never do, so the progress lines of the agent working it
leave it approved.

The Tasks list holds proposed tasks in their own group, right after Needs
you, and while the feature is on Home and the Tasks badge count them.

## When the switch is off

Turning family fences off deletes nothing and loosens nothing:

- **Every fence keeps holding.** The matrix never reads the switch.
- **Settings > Families still shows each fenced family, read-only.** It stays
  in the list while a fence holds; nothing on it can be pressed, and every
  change route answers that the feature is off.
- **A family-shaped restricted entry reaches nothing**, and `family_change` is
  not offered. The daemon reads the switch at each such request, and a read
  that fails counts as off, even if the switch was on at the last read.
- **Proposed tasks still show, marked proposed,** with nothing to press, and
  stay unclaimable.
- `seamlessd doctor` warns that the feature is off while fences still hold.

Turning it back on gives every surface back as it was. With no fenced family,
off is exactly the behavior of an install that never turned it on.

## Restores and downgrades

**A restore never loosens a fence.** Restoring a backup keeps today's fenced
families, their members and their open standing flows; a family in both keeps
the stricter of its two levels, and each project the stricter of its two
roles. A family dissolved since the backup, or a member detached since, does
not come back sharing. A flow ended since stays ended. A family only the
backup has comes back only where that tightens. The change record only grows
([backups and restore](https://thereisnospoon.org/docs/guides/data/)).

**A downgrade does not know fences.** A release from before family fences
ignores them: a plain member's own isolation is open, so it reads as an open
project there, while a compartment keeps its own fence as a standalone
project. A proposed task reads as an ordinary task, claimable, and a config
with a family-shaped restricted entry does not load. Before you run such a
release against this data, unfence each family - its members then stand
alone at the level they presented, which every release honors - approve or
drop the proposed tasks, and take the family keys out of the config.

## What a monitor sees

Each applied change records `family.changed`, and each approved task
`task.approved`. Both carry ids, fixed words and hashes - the change's kind,
whether it was a release, the proof, the hash you approved - never a
family's name, a member's project or a task's text. Their fields, and where
they land in a [metadata feed](https://thereisnospoon.org/docs/guides/security-monitor/#what-a-frame-carries),
are in the security monitor guide; a release reads high severity.
A [tab grant](#tab-grants) that runs its length records `access.expired`,
once, beside the `access.requested`, `access.granted` and `access.revoked` of
every grant.

## Doctor

`seamlessd doctor` has a `families` row per fenced family - its level, its
plain members, its compartments with their levels, and its open standing
flows - plus a warning while the switch is off and fences hold, a warning
while access requests are off (the switch and `isolation.requests` both off),
a note while the switch is what turns them on, and what a release takes
here: under peer_auth the passkeys enrolled (a warning with none), without it
your confirm. A family-shaped restricted entry has its own row in the
peer_auth section. With the switch off and no family fenced there is no row.

## Honest limits

- **A policy at Seamless's surfaces, not a filesystem boundary.** The fences
  guard briefings, recall, tool reads and writes, the gardener, the board and
  the feed. They do not stop a local process reading
  `~/.seamless/memory/<project>/` directly, and what an agent puts in files,
  commits, pull requests or another tool is outside Seamless.
- **Without peer_auth, the key is the owner.** Every caller with the bearer
  key speaks for you, so an agent holding it could apply a release through
  the console's API. Under peer_auth the daemon runs as its own account,
  restricted accounts meet the fence at the socket, and a release takes your
  passkey.
- **With the switch and `isolation.requests` both off, your own agents are
  judged by their binding**, which they can change. Restricted accounts'
  family-shaped entries are judged by what they read either way.
- **Metadata is a narrow channel.** The control view, typed board messages and
  the id and status of a dependency across a fence carry states and their
  timing, and the gate's words carry text on purpose. That stops accidental
  leakage, not agents that collude.
- **A new conversation starts empty.** An agent started outside a process
  tree, a fork, or `/clear` without peer_auth is a new conversation, and what
  it prints back is invisible to Seamless. A restricted account's fork is the
  exception: it holds what the account's sessions did
  ([process trees](https://thereisnospoon.org/docs/guides/peer-auth/#process-trees)).
- **The console is exempt.** You see everything, as you do for any isolated
  project.
