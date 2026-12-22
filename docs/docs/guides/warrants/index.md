# Approve actions with warrants

> Let agents ask for actions that a program outside Seamless carries out only once you sign - requesters, executors and catalogs, the automatic tier, signing with a passkey or a hardware key, decline and revoke, scope warrants and renewal, and what Seamless can and cannot promise.

A **warrant** is a request an agent files for one action that a program
outside Seamless will carry out: "run `deploy` of catalog `example-deploy` on
repository R, commit C, before time E". You read it in the console and sign it
with a passkey, or in a terminal with an SSH key (a hardware security key, at
best). The program, the **executor**, holds the credentials for the deploy
target, the code host or the release process. It verifies your signature
itself, offline, against keys it pinned beforehand, claims the warrant once,
acts, and reports a receipt.

Seamless records and renders warrants, stores the signatures and receipts, and
never carries anything out. It never holds an executor's credentials either:
the point is that an agent can ask for something it cannot do, and only your
signature makes it happen.

Warrants are an optional feature, off by default, and they need
[peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/): every requester and executor is an OS account
the peer_auth socket names by its kernel-reported uid, never by what a request
says about itself. The executor's side - what it pins, every check it makes,
the test vectors - is its own page,
[Verify a warrant (for executors)](https://thereisnospoon.org/docs/guides/verify-a-warrant/).

## How a warrant moves {#how-it-moves}

1. An executor declares its **catalog**: the actions it carries out, each with a
   parameter schema, the target and object keys it needs, the preconditions it
   checks before acting, and the ways it accepts an action approved (its
   **tiers**).
2. An agent whose account your config lists as a **requester** files a warrant
   for one action with `warrant_request` (or
   [`seam warrant request`](https://thereisnospoon.org/docs/reference/cli-seam/#seam_warrant_request)):
   parameters, target, the exact hashes of the objects it acts on, an expiry and
   its own words for you.
3. You sign it on the console's [Warrants](https://thereisnospoon.org/docs/reference/console/#warrants) screen,
   or decline it. An action your config names **automatic** skips this step.
4. The executor lists it, verifies it offline, claims it with the hash it
   computed, checks the live target against the signed hashes, acts and sends a
   receipt: executed, or refused with a reason.

Its requester's session is told once, at its next prompt or Seamless tool call,
when the warrant is signed, declined, executed, refused, expired or superseded;
[`seam warrant wait <id>`](https://thereisnospoon.org/docs/reference/cli-seam/#seam_warrant_wait) waits for the
next change in the background.

## Turn it on {#turn-it-on}

With peer_auth on, turn warrants on in **Settings > Features**, with their box
in the optional features at the end of Home's getting-started lines, with
`features.warrants: true` in the config file, or with
`SEAMLESS_FEATURES_WARRANTS=true`. Without peer_auth the Settings row says
warrants need it, and nothing registers whatever the switch says. Turning the
feature off hides the tools and the screen and deletes no warrant; turning it
back on shows every warrant as it was.

The `warrants:` block of the config file says who may do what. It is file only
(no environment variables), and a release that predates it refuses a config
that carries it:

```yaml
features:
  warrants: true

warrants:
  requesters:
    - account: _example_dispatcher       # a peer_auth.restricted account
      catalogs: [example-deploy]
      actions: [example-deploy/open_change, example-deploy/deploy]  # optional narrowing
    - account: owner                     # your own agents
      catalogs: [example-deploy]
  executors:
    - account: _example_executor         # the executor's own OS account
      name: example-deploy               # the audience every warrant to it carries
      catalogs: [example-deploy]
      cleared_for: [example-app]         # fenced projects it may see before you sign
      control: []                        # projects whose task metadata it reads
  tiers:
    example-deploy/open_change: automatic
  slow_prechecks:                      # optional: checks that outlast the page's wait
    example-deploy/deploy: 1m
  ssh_signers: /opt/seamless/etc/warrant_signers   # optional
  max_batch: 20
  pending_per_requester: 20
  requests_per_hour: 60
  default_ttl: 24h
  expiring_lead: 6h
```

`seamless.yaml.example` carries the block, commented out, with every key, and
[the configuration reference](https://thereisnospoon.org/docs/reference/configuration/#warrants) gives each
key's rules and limits.

### Requesters {#requesters}

A requester is a [restricted local account](https://thereisnospoon.org/docs/guides/peer-auth/#restricted-local-accounts)
(as `peer_auth.restricted` names it, by name or uid), `owner` for your own
agents, or `<account>@<relay>` for a restricted account on a relay's computer
that `peer_auth.relays` maps. Each lists the catalogs it may request from and,
optionally, the only actions (`catalog/action`) it may ask for. Anyone else is
refused, and the refusal is recorded as `access.refused` with surface
`warrant_request`. Who filed a warrant comes from the socket and the session
the call is bound to; the only part a requester reports about itself is its
`mission`, which the console labels self-reported.

Each requester may have at most `pending_per_requester` warrants waiting for
you (20 by default) and file at most `requests_per_hour` an hour (60). An
action warrant lives `default_ttl` (24 hours) unless its request names
another life, and never longer than its catalog's `max_ttl_s` or seven days.

### Executors {#executors}

An executor is a program with **its own OS account on this machine**, listed
nowhere else: never your account, never a restricted account, never a
requester. A config that breaks any of these is refused at load, and so is a
relayed executor. Its `name` is the audience every warrant addressed to it
carries, so no other executor can act on one. Each catalog belongs to one
executor.

On the socket an executor's connection is offered the six warrant tools, with
a `control` list the two task reads below, and with a `file_tasks` block one
write, `tasks_file` ([Filing tasks for a requester](#filing-tasks)); nothing
else. It reaches no project's memories or notes. It lists the warrants
addressed to it, claims them, sends receipts and prechecks, and declares its
catalog.

**`cleared_for`** names the fenced projects (or, with family fences, the family
labels) a requesting conversation may hold while the executor still sees its
request before you sign - to post **prechecks**, flags you read on the
warrant's page - and runs it unsigned when the action is automatic. A
conversation that holds nothing fenced, only open projects and the global
scope, is cleared for every executor whatever the list says; one holding a
fenced project the list does not cover waits for your signature, which is the
release: you read it before anything leaves. Inside a fenced family a plain
member is covered by the family's label alone, and a compartment by its own
slug together with the family's label
([family fences](https://thereisnospoon.org/docs/guides/family-fences/#standing-flows)). Empty, only
conversations that hold nothing fenced are cleared.

**A re-check** is the page asking for fresh prechecks. What they describe can
move a minute after they were posted (a change request's head, say), so when
you open the page of a warrant you can sign, its executor's `warrant_list`
carries `recheck_asked_at` on that warrant, for up to a minute. An executor
that supports it runs its prechecks again at once and posts the flags with
`warrant_receipt precheck=true`, changed or not. Only prechecks posted after a
list handed it the mark count as the answer, and the answer takes the mark
down. One that ignores the field works as before: the page waits 20 seconds and
says that nothing came. A page opened again within 15 seconds of an answer asks
nothing, so an executor may refuse to look at one warrant more often than that.

Some checks take longer than those 20 seconds: one that fetches and builds, say.
Name such an action in `warrants.slow_prechecks` with about how long its check
takes (`example-deploy/deploy: 1m`). Its page then says so, shows the flags it
has with their age, lets you sign after the same 20 seconds, and keeps listening
for three times the length you gave. The mark stays on the warrant as long.

**`control`** gives the executor one more read, for a broker that must know
whether a task is ready before it starts an agent on it: for the projects it
lists, each task's id, project, plan, status, kind, whether its gate is open,
its dependencies' statuses and its approval state, and never a title, body,
note or message. Nothing is written. The executor's page has the
[fields and the calls](https://thereisnospoon.org/docs/guides/verify-a-warrant/#control).

### Catalogs {#catalogs}

The executor declares its catalog with `warrant_catalog` (or
[`seam warrant catalog <file>`](https://thereisnospoon.org/docs/reference/cli-seam/#seam_warrant_catalog)), a
`seamless.warrant-catalog/1` document whose fields
[the executor's page lists](https://thereisnospoon.org/docs/guides/verify-a-warrant/#the-catalog). Every
warrant carries the hash of the catalog version it was made under, so a
catalog change cannot reinterpret a signed warrant: a new version supersedes
the warrants not yet signed under the old one, and their requesters are told.
Until an executor declares its catalog, no warrant can be filed for it.

A catalog's words - the action's title and description, each precondition's
description - are the executor's, and the console labels them so. The page
renders every field of the warrant from its signed bytes, never from a layout
an executor or a requester wrote.

## The automatic tier {#automatic}

`warrants.tiers` names, per `catalog/action`, how a warrant for it is approved:

| Tier | Meaning |
|---|---|
| `signed` (the default) | Any proof the catalog accepts: a passkey or an SSH signature |
| `passkey` | A passkey proof only |
| `sshsig` | An SSH signature only |
| `automatic` | No proof: the warrant is claimable as soon as it is filed |

**Only your config makes an action automatic**, and only within what the
executor declared: an action whose catalog `tiers` do not list `automatic`
stays signed whatever the config says (doctor's `warrants.tiers` row warns). So
neither side can loosen the other: an executor cannot make an action automatic
by declaring it, and Seamless cannot push an executor into running unsigned
what it declared signed-only, because the executor checks the tier against its
own catalog offline. An automatic warrant also needs the executor cleared for
the requesting conversation (`cleared_for`); without that it waits for a
signature like any other. A scope warrant is never automatic.

An automatic warrant is recorded, shown and receipted exactly as a signed one
is, and its bytes say `"tier": "automatic"`. Make automatic only actions whose
misuse is cheap, such as opening a change request and not merging it.

To move an action back to signed, change `warrants.tiers` and restart the
daemon. At start, every automatic warrant for it that no executor has claimed
is reissued at the signed tier, as a new warrant that waits for you (the old
one is superseded), and a claim of one filed before the change is refused.

## Sign, decline, revoke {#sign}

The Warrants screen lists what waits for your signature, each with its action,
executor, requester, time left, the start of its hash and the executor's
precheck flags; then the automatic warrants waiting for their executor, the
signed ones not yet claimed, the claimed ones waiting for a receipt, and the
history. Each warrant that waits for you is an item of Home too, in the count on
Home's row in the sidebar. A warrant filed from a project you locked is absent
until you unlock that project in the browser.

Your own agents hear of them too. While any warrant waits for your signature,
a briefing for a session of yours (never a restricted account's or an
executor's) carries one line after its plans:

```text
WARRANTS: 2 awaiting your signature -- /console/warrants
```

It counts what the badge counts, with your agent's own reach: a locked
project's warrants count only while the agent holds a
[lease](https://thereisnospoon.org/docs/guides/peer-auth/#leases-and-the-process-tree) on that project.
Nothing waiting, or the feature off, and the line is absent.

A warrant's page shows every field of the bytes you sign: the catalog's title
and description of the action, the parameters and target, each object's hash,
the preconditions, the expiry (time left and the date), the requester as
Seamless identified it, its words as a labeled quote, the prechecks, and the
hash in groups of eight. Invisible and reordering characters are drawn as
marked escapes. **The bytes you sign** shows them as they are, with a download.

As the page opens it asks the executor to look again, and its sign buttons wait
for the answer, 20 seconds at most. The page then says whether the flags
changed and how long ago the check was, and **Check again** asks once more. The
flags inform you and decide nothing: you can sign whatever they say, with or
without an answer, and the executor checks every precondition again before it
acts. An executor that posts no prechecks is not asked, and nothing waits. For
an action listed in `slow_prechecks` the page says how long the check takes and
updates when the answer comes, whether or not you waited.

**With a passkey.** In the browser you sign in to the console with, on the
[passkey origin](https://thereisnospoon.org/docs/guides/peer-auth/#the-passkey-origin), once a passkey is
enrolled on the [Approvers](https://thereisnospoon.org/docs/reference/console/#approvers) page under this
daemon's relying party. The passkey signs the warrant's hash and asks for your
PIN, fingerprint or face. The assertion is kept as the warrant's proof, which
the executor verifies against the key it pinned.

**With an SSH key.** In your own terminal:

```bash
seam warrant sign <id> --key ~/.ssh/id_ed25519_sk
```

It fetches the warrant's canonical bytes, prints every field read from those
very bytes, asks, then signs exactly them with `ssh-keygen -Y sign -n
seamless-warrant` and attaches the signature. A page served by a compromised
daemon could show one thing and ask your passkey to sign another; the terminal
renders what it signs, so use it for actions that matter most, and give those
actions the `sshsig` tier. A security key must have been made with
`ssh-keygen -t ed25519-sk -O verify-required`, so its signature records that you
entered its PIN; one without user verification is refused. You can also sign
the downloaded bytes with `ssh-keygen -Y sign -n seamless-warrant -f <key>` and
paste the `.sig` on the page.

Seamless checks an SSH signature before it stores it: it parses, names the
`seamless-warrant` namespace, verifies over the bytes and, from a security key,
carries user verification. With `warrants.ssh_signers` set, the key must also
be one that allowed_signers file lists for the namespace. The executor verifies against its
own file in every case.

**Several at once.** On the queue, tick up to `warrants.max_batch` warrants
whose actions the catalog marks batchable and press **Sign the chosen
together**. The batch page lists every warrant with its hash and flags, and one
signature - a passkey, or `seam warrant sign <batch id>` - over the batch's
hash signs exactly those. A renewal never joins a batch.

**Decline** a warrant that waits for you, or **revoke** a signed one no executor
has claimed yet. Neither needs a proof - refusing can only stop work - and the
requester is told. A requester may **withdraw** its own warrant while it still
waits for you. Once you sign or decline a warrant, nobody changes it.

A warrant belongs to the project its session filed it from, as well as to its
requester. Your own agents all file as one requester, and so do the sessions of
one restricted account, so the account alone does not decide who follows a
warrant: `warrant_list` shows a requester its own warrants only from a session
whose project may read the warrant's project, and it withdraws or changes
(`replaces=<id>`) one only from there. A warrant filed in a confidential project
is followed from the sessions working in that project, and is neither listed to
nor withdrawn by the same account's session in an open project; one filed in an
open project is followed from every session that reads it. An agent that filed
a warrant in a fenced project and then moved to another no longer sees it
unless its new project may read the old one; the warrant itself is unchanged
and still waits for you. Executors and your console see what they always did.

Neither the in-session Touch ID dialog nor `seam approve` signs a warrant: both
prove you to Seamless, and neither leaves a signature an executor can check.
Every Warrants route refuses a process an agent started.

## The states {#states}

| State | Means | Next |
|---|---|---|
| `requested` | Filed. A signed-tier warrant waits for you; an automatic one is claimable | signed, claimed (automatic), declined, withdrawn, expired, superseded |
| `signed` | Carries your proof: an action warrant is claimable, a scope warrant is in force | claimed, revoked, expired, superseded |
| `claimed` | One executor holds it, for good: there is no lease and no second claim | executed, refused |
| `executed` | The executor's receipt says it ran | final |
| `refused` | The executor's receipt says it did not run, with a reason (a verification code, `precondition:<id>`, `object_mismatch`) | final |
| `declined` | You declined to sign it | final |
| `withdrawn` | Its requester withdrew it before you decided | final |
| `revoked` | You revoked it after signing, before any claim | final |
| `expired` | Its expiry passed while it was requested or signed | final |
| `superseded` | Replaced: changed while requested, reissued after a tier change, made under an older catalog version, or renewed | final |

A claim is final, so a warrant runs at most once even if its executor dies
mid-action. A claimed warrant with no receipt past its expiry is flagged on the
screen as having none: ask for a new one if the action did not happen. Every
record - the bytes, each proof, each transition, the receipt - is append-only.

## Scope warrants and renewal {#scope-warrants}

A catalog action of kind `scope` grants a standing permission instead of one
action: the accounts, projects and plans it covers, a session budget, an urgent
flag and a renewal period. An external program that starts work - a broker
that launches agent sessions, say - checks for a valid scope warrant before
each start. A scope warrant is always signed and never claimed.

It lives its `renewal_period_s` plus the action's `renewal_grace_s`. To keep it
in force, it is **renewed**: a new scope warrant of the same chain, with the
same catalog, action and executor, a fresh nonce and a fresh expiry. The
requester files one with `warrant_request renews=<id>`, optionally attaching a
digest note for you to read, or you file one from the warrant's page
(**Renew**). The renewal page shows the scope it renews beside the new one with
anything wider flagged, and each attached note, rendered and labeled with who
attached it; the note's body hash goes into the signed bytes, so your
signature records which digest you read. **Go to sign this renewal** readies it
(a renewal filed more than five minutes earlier is made again, so its expiry
runs from your signature) and takes you to its signing page. Once signed, it
supersedes the warrant it renews. A revoked chain is never renewed.

While a scope warrant or a renewal waits for you, any requester listed for its
action whose session may read it may change it (`replaces=<id>`), so a
dispatcher and your own agents can refine one scope together. A renewal you
filed from the console is the exception: no requester changes it, your own
agents included, and a requester's renewal of the same chain waits until you
sign or decline yours. So no agent picks what you sign when you renew it
yourself.

**The validity read** is what the outside program checks:
`warrant_list chain=<id>`, or
[`seam warrant list --chain <id>`](https://thereisnospoon.org/docs/reference/cli-seam/#seam_warrant_list), open
to the chain's executor and the requesters listed for its catalog. It answers
`valid` with `valid_until` and the newest signed warrant's bytes and proof,
`expired`, `revoked` or `none`. Asked with `pending=true` (`--pending`), it
also says what became of the chain's newest unsigned request: `requested`,
`declined`, `withdrawn`, `expired`, `superseded` or `none`, so a program that
told someone a request waits for you learns you declined it without anyone
reporting it. The program verifies the bytes and proof
itself; Seamless's `valid` is only a claim until they verify. A revocation it
honors on Seamless's word alone, since that can only stop work. The result is
a dead man's switch: with no verifiable, unexpired scope warrant, no new work
starts.

`warrant.expiring` is recorded `warrants.expiring_lead` (6 hours by default)
before a signed warrant expires, once. With the
[message board](https://thereisnospoon.org/docs/reference/mcp/board/) on, an agent can pass that on to
another session as a typed `warrant_expiring` message.

## Filing tasks for a requester {#filing-tasks}

An executor can make one write: the task a warrant it claimed asks for. That is
the one guarded channel for words that start inside a
[fenced family](https://thereisnospoon.org/docs/guides/family-fences/) to reach an open project. A family's
agent, listed as a requester, asks for a task with a warrant. A separate
executor, **the guard**, reads the warrant, checks its content by its own rules
and either refuses it or asks Seamless to file it. Your standing approval is the
guard's `cleared_for` together with an automatic tier, so no item waits for
your signature, and every filing still leaves a record you and a security
monitor can read.

Give the guard an OS account of its own and keep it apart from any executor
that carries out actions: it reads a family's words in warrant parameters, so a
fault in it should never be one process away from anything else. Its entry
gets a `file_tasks` block:

```yaml
warrants:
  requesters:
    - account: _example_hub               # a family-shaped peer_auth.restricted account
      catalogs: [outward, example-dispatch]
  executors:
    - account: _example_guard             # the guard's own OS account
      name: guard
      catalogs: [outward]
      cleared_for: ["family:example-co"]  # the family's requests reach the guard unsigned
      file_tasks:
        actions: [outward/file_task]
        into: [example-tracker, example-review]
        proposed: [example-review]        # filed tasks there wait for your approval
        under: example-dispatch/standing  # optional: a standing warrant must cover the project
        label: example-co guard
        max_body_bytes: 16384
    - account: _example_dispatch          # a broker with a scope action, standing
      name: example-dispatch
      catalogs: [example-dispatch]
  tiers:
    outward/file_task: automatic
```

| Key | Rule |
|---|---|
| `actions` | Required: the `catalog/action`s whose warrants it may file, each in one of its own `catalogs` |
| `into` | Required: the projects a filed task may land in, by slug; never the global scope or a family label |
| `proposed` | Optional: those of `into` where a filed task lands **proposed**, held until you approve it |
| `under` | Optional: a `catalog/action` of kind `scope` in a configured executor's catalog. A filing then needs a valid signed scope warrant of that action whose `projects` list the destination (or `*`) |
| `label` | Required: your name for the channel, one line of at most 40 characters (letters, digits, spaces and `. _ ( ) / -`), shown on every task it files |
| `max_body_bytes` | The longest body, in bytes: 16384 by default, at most 65536 |

A config that breaks a rule is refused at load. `file_tasks` is an executor's
key only: a requester or a restricted account never files.

**How a filing goes.**

1. The requester files `warrant_request catalog=outward action=file_task` with
   `params` `{"project", "title", "body", "plan"}`: the destination, a title of
   at most 200 bytes on one line, an optional body, and an optional plan slug.
   A warrant's strings hold no line breaks, so a body of several lines comes as
   `body_lines`, an array of lines that the task's body joins with newlines; a
   warrant carries `body` or `body_lines`, never both. The `outward` catalog's
   schema is the guard's own: make it as strict as the content allows.
2. The guard lists the warrant, runs its own content check, and claims it, or
   sends a `refused` receipt whose reason the requester reads.
3. The guard calls `tasks_file warrant=<id>`. Seamless creates the task from the
   warrant's own params, **byte for byte**: the guard passes the id and nothing
   else, so it can file or refuse a request, never change it. A compromised
   guard files only what a requester asked for, and a requester files only
   through the guard's check.
4. The guard sends its receipt, `executed`, citing the task's id. **Filing does
   not receipt by itself**, so a filed warrant stays claimed until the guard
   does.

Seamless refuses the filing unless the guard claimed the warrant and has not
sent its receipt, the warrant has not expired, the action is one of `actions`,
no task was filed for the warrant before (a warrant files one task, once), the
destination is in `into` and **at that request** is open, not locked and in no
fenced family, the title and body are within their limits, and, with `under`
set, a valid signed chain covers the destination. Each refusal carries a fixed reason code, the same
closed set
[the executor's page lists](https://thereisnospoon.org/docs/guides/verify-a-warrant/#filing-tasks). A project
fenced or locked between the claim and the filing refuses it.

**A claim is not a standing credential.** A claimed warrant files its task
before the warrant's expiry or not at all (`expired`): a guard that claims a
request and files it a month later is refused, and turns the request down
with a `refused` receipt instead. The requester asks again.

**With `under` set, the first refusal after setup usually means the standing
warrant is not signed yet.** Until you sign the chain, or once it lapses or you
revoke it, every filing is refused with `no_valid_chain`. That is the design: a
guard that skips its own check still cannot file without a live standing
warrant.

**The filed task** is an ordinary open step in its project, with these marks:

- its creator is the executor, `executor:guard`;
- it shows **filed via example-co guard for 01K...** on its console page and
  in its JSON (`filed`: the label, the requesting session, the warrant). The
  session is named by its id, read from the warrant's record, never from an
  argument and never by its name: a session's name is the requester's to
  choose, so it could carry words into the destination that no guard checked;
- its mark vouches only for the warrant's own words. While a proposed filing
  waits for your approval, a change of its title or body is refused, by any
  writer, you included: approve it or drop it first. Once approved, or in a
  destination that is not `proposed`, the task is an ordinary task anyone who
  writes there may edit, and the first change of its title or body drops the
  requesting session from the mark, which then reads **filed via example-co
  guard, edited since filing** (`filed.edited` in its JSON);
- it carries a [provenance stamp](https://thereisnospoon.org/docs/concepts/project-isolation/#provenance-stamps) for what the
  requesting conversation held when it asked, the family's label or its fenced
  projects, with the warrant's id as the stamp's reference;
- a restricted requester's account label rides on it as on any task that
  account writes.

In a `proposed` destination the task is held: it is not ready and nobody can
claim it until you approve it on the console, which binds your approval to its
content hash. A proposed filing needs no plan.

Each filing records `task.filed` and each refusal `access.refused` with surface
`tasks_file` ([Events for monitors](#events)). `seamlessd doctor` shows the
block on the executor's row and warns about a destination that is not a
registered open project outside every fenced family, since every filing into
it would be refused.

## Export the keys for executors {#export}

An executor never fetches keys while it verifies. It pins your passkeys from
the **pinned-keys document**: **Export for executors** on the
[Approvers](https://thereisnospoon.org/docs/reference/console/#approvers) page, or
`seamlessd approvers export --warrants`, run as the daemon's account. It lists
the passkeys enrolled under this daemon's relying party, each with its
fingerprint, and the console origins an assertion may come from. Compare each
fingerprint with [`seamlessd approvers list`](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_approvers)
before the executor pins the file. For SSH signatures the executor keeps its
own allowed_signers file, with your key's line, for example
`owner namespaces="seamless-warrant" sk-ssh-ed25519@openssh.com AAAA...`.

Seamless records each export. When a passkey is added or removed afterwards,
the Approvers page says so and `seamlessd doctor` warns (`warrants.keys_export`):
export again and re-pin every executor. Removing a passkey in Seamless does not
reach an executor that still pins it.

## What doctor shows {#doctor}

`seamlessd doctor`, run as the daemon's account, adds rows for the warrants
block:

| Row | What it says |
|---|---|
| `warrants` | Whether the feature is on |
| `warrants.requesters` | Each requester, its kind (your own agents, a restricted account, a relay's restricted account) and uid, its catalogs and any narrowing to actions |
| `warrants.executors` | Each executor, its account and uid, its catalogs, its `control` list, its `cleared_for` and its `file_tasks` block; a warning when a `control` project does not exist yet, or when a `file_tasks.into` project is not a registered open project outside every fenced family |
| `warrants.catalogs` | Each catalog, declared or not, its version and when it was declared, each action with its tiers, and who may request from it |
| `warrants.tiers` | Each tier against what its catalog accepts: a warning when the config asks for more |
| `warrants.slow_prechecks` | Each action whose check is slow, with its length; a warning when its catalog declares no such action |
| `warrants.ssh_signers` | How many keys the file allows for `seamless-warrant`; a failure when it allows none, which serve refuses too |
| `warrants.keys_export` | Whether the last export pins the passkeys enrolled now |

## Restores, rollbacks and imports {#restores}

**The warrant record never rolls back.** A restore from a backup keeps today's
warrant record whole: a warrant you revoked after the backup stays revoked, one
an executor claimed or carried out stays so, and one filed since is kept
([Restore, and undo](https://thereisnospoon.org/docs/guides/data/#restore-in-the-console)). When an
[automatic update](https://thereisnospoon.org/docs/updating/#during-an-update) rolls back after the new
release migrated the database, the migrated database stays if any warrant was
filed, signed, revoked, claimed or carried out in the meantime. An archive
import that merges another instance never copies its warrants, proofs or
catalogs: a proof is that instance's owner's signature, and a claim its
executor's.

## Events for monitors {#events}

Each step records an event, and the
[metadata feed](https://thereisnospoon.org/docs/guides/security-monitor/) carries it to a security monitor.
A frame names the warrant (`item_id`), its project as the target (a keyed hash
for a fenced or locked project), `catalog` and `warrant_action`, and never the
parameters, target values, justification, receipt detail or references.

| Event | Class | Severity | Outcome | Also carries |
|---|---|---|---|---|
| `warrant.requested` | `agent` | `low` | `success` | `tier`, `executor`, `state`, `warrant_reason` (`requested`, `changed`, `tier_switched`, `renewal`, `renewal_refreshed`), `chain_id` and `renews_id` for a scope warrant |
| `warrant.signed` | `auth` | `medium` | `success` | `proof` (`passkey` or `sshsig`), `batch_id` when a batch's proof signed it |
| `warrant.declined` | `auth` | `low` | `success` | `by` |
| `warrant.withdrawn` | `agent` | `info` | `success` | |
| `warrant.revoked` | `auth` | `medium` | `success` | `by` |
| `warrant.claimed` | `agent` | `medium` | `success` | `tier`, `executor` |
| `warrant.executed` | `agent` | `medium` | `success` | `executor` |
| `warrant.refused` | `agent` | `medium` | `failure` | `executor`, `warrant_reason` |
| `warrant.expired` | `agent` | `low` | `unknown` | `from` (the state it expired in), `chain_id` |
| `warrant.superseded` | `agent` | `low` | `success` | `warrant_reason`, `superseded_by`, `chain_id` |
| `warrant.renewed` | `auth` | `medium` | `success` | `executor`, `renews_id`, `chain_id` |
| `warrant.expiring` | `agent` | `low` | `success` | `executor`, `chain_id` |
| `warrant.catalog` | `config` | `medium` | `success` | `executor` |
| `task.filed` | `agent` | `medium` | `success` | the filed task (`item_id`) and its project, `warrant_id`, `executor`, `label`, `catalog`, `warrant_action`, `requester_account`, `requester_session_id`, `content_hash`, `title_bytes`, `body_bytes`, `proposed` |

A refused requester or executor is `access.refused`, with surface
`warrant_request` or `warrant_executor` and reason `warrant.requester` or
`warrant.executor`; a requester whose agent tab talked with a project through
a restricted entry's [`converse` list](https://thereisnospoon.org/docs/guides/family-fences/#converse) is
refused with reason `warrant.converse`, in any catalog. A refused filing is `access.refused`
with surface `tasks_file`, its reason code as `reason`, the `executor` and,
when the guard's call named a stored warrant, its `warrant_id`. Never the
refusal's sentence, and never the guard's argument as it sent it: a monitor
sees attempts as well as filings. A `task.filed` frame never holds the task's title or body.

## What it does not promise {#limits}

- **Seamless never executes.** It records, renders and refuses claims. Whether
  an action happens is the executor's: one that skips verification gets nothing
  from your signature, and a receipt is the executor's word, not proof the
  action ran. Keep the executor's own log.
- **Executors verify offline.** That is what lets a compromised Seamless fail to
  forge a signed warrant, turn a signed action automatic, or replay one an
  executor already ran (each is a check the executor makes against what it
  pinned). It also means Seamless's word reaches an executor only through the
  claim and the validity read: a revocation stops an action warrant at its
  claim, and an executor must not act on a refused claim.
- **The nonce store is the executor's.** Seamless's single claim is a second
  layer; the executor's own record of spent nonces, kept across restarts, is
  the one that stops a replay.
- **A compromised Seamless can still** show you one warrant and ask your passkey
  to sign another (sign with your SSH key in a terminal for what matters most),
  file automatic warrants for the actions you made automatic, and withhold or
  delay warrants (a scope warrant's broker then fails safe).
- **Keys reach executors only when you re-pin.** A passkey removed in Seamless
  stays trusted by every executor that pinned it until you export again and
  re-pin, or remove its line from the executor's allowed_signers file.
- **Clocks matter.** Executors allow 120 seconds of skew each way: run NTP on
  every host involved.
