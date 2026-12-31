---
title: Configuration
description: Every configuration key, its type and default, plus the annotated example file and the four layers that resolve them.
generate: config
---

Seamless reads a single YAML file. Every key also has a `SEAMLESS_*` environment
override.

## Where the config comes from

The file is looked up in this order, first hit wins:

1. `$SEAMLESS_CONFIG`
2. `~/.config/seamless/seamless.yaml`
3. `./seamless.yaml`, for `seamlessd` only

The third step is the daemon's: `seamlessd serve` and its one-shot commands
read a `seamless.yaml` in the working directory (the pre-install layout, where
`make run` serves a checkout's gitignored `seamless.yaml`). The `seam` CLI never does - not its commands, not `seam hook`, not
`seam mcp-proxy` or `seam mcp-headers`. Your agent client runs those in the
agent's repository, and a `seamless.yaml` committed there would otherwise
decide which server the session's hooks and bridge talk to. A `seam` command
that finds neither of the first two runs on the defaults and the environment.

To point `seam` at a file anywhere else, name it: `SEAMLESS_CONFIG=/path/to/seamless.yaml seam ...`,
or `--config` on `seam hook`, `seam mcp-proxy` and `seam mcp-headers`. The hooks
and MCP registration `seamlessd install-hooks` writes carry `--config` with the
absolute path of the file it loaded (or the one its own `--config` names), so
they read that file from any directory. `seam doctor` names the file it loaded,
and notes a `./seamless.yaml` it did not read.

## Precedence

Four layers resolve each key. Later layers win:

1. **Defaults** - the built-in values in the table below.
2. **File** - whatever the YAML sets.
3. **Environment** - `SEAMLESS_*` overrides the file.
4. **Runtime override (DB)** - the console's Settings forms store some blocks in
   the database. They win over file *and* env, take effect without a daemon
   restart, and stay until reset.

That fourth layer covers four blocks where the stored row simply wins:

| Block | Written by | When it takes effect |
|---|---|---|
| `briefing:` | Settings → [Briefing](/reference/console/#briefing) | From the next session start. |
| `features:` | Settings → [Features](/reference/console/#optional-features), or the boxes at the end of Home's [getting-started lines](/reference/console/#getting-started) | Immediately in the console; an agent sees it from its next session (tool lists and briefings alike), write screening from its next write, and the Diary's [mid-session usage](/reference/hooks/#mid-session-usage) from the next Claude Code prompt or subagent (a session's edits within an hour). Tool-time rules' [hook](/reference/hooks/#tool-time-rules) answers follow it from the next Bash call, but the hook itself is added or removed by the next `seamlessd install-hooks`. |
| `console.level` | Settings → [Experience](/reference/console/#experience), or the end of Home's getting-started lines | Immediately, in the console only. |
| `backup:` | Settings → [Backups](/reference/console/#backups) | From the next scheduled backup. |

The `update:` block's two switches, `update.check` and `update.auto`, are merged
the other way round: the **more restrictive** value wins. Settings →
[Updates](/reference/console/#updates) can always turn either off, and can turn
it on when file and env do not say `false` - but an explicit `check: false` or
`auto: false` in the file (or `SEAMLESS_UPDATE_CHECK=false`,
`SEAMLESS_UPDATE_AUTO=false`) is final, and the console shows that switch locked
with where it was set. `check: false` promises no update traffic at all, so it
is never one click from untrue, and with checks off nothing installs by itself
either. See [the update block](#the-update-check).

The `gardener:` block's two switches, `gardener.agents_may_apply` and
`gardener.auto_apply`, are stored by Settings →
[Gardener](/reference/console/#settings-gardener)
and simply win over the file until reset, with one exception: an explicit
`agents_may_apply: false` in the file (or
`SEAMLESS_GARDENER_AGENTS_MAY_APPLY=false`) is final, and the console shows that
switch locked. Both take effect at once: every check reads them when it
decides. See [The gardener](/concepts/gardener/).

It exists so you can change what agents get injected - and what they can reach -
while they are running, and it is the one place where the config file is not the
last word: check the console before concluding a `briefing:`, `features:`,
`console.level` or `backup:` setting is being ignored. No form ever writes your config file,
and **Reset** on each clears the stored row and hands that block back to
file/env.

Overrides can be in force without you having set them. Upgrading an
installation that already holds trial data seeds a stored `features:` override
with research on, so a feature that now ships off does not disappear from under
data you were already using. The console labels it a stored override, not your
choice; **Reset** clears it like any other.

### The console level

`console.level` (`SEAMLESS_CONSOLE_LEVEL`) is how much of the
[console](/reference/console/#choose-how-much-you-see) you see: `basic`,
`standard`, or `advanced`. It is presentation only - briefings, MCP tools,
hooks, recall, and the gardener are identical at every level - and a screen a
level leaves out of the sidebar still opens from a link. A value outside those
three stops the daemon at startup with an error naming them; an empty value
means the default, `basic`.

A fresh installation starts at `basic`. Upgrading an installation that had
already recorded sessions stores `advanced` once, as the same kind of runtime
override (labeled "set by the upgrade" in Settings → Experience), so an upgrade
never hides a screen you were using. Like any override, it wins over this key
until **Reset** hands the level back to file/env.

### The update check {#the-update-check}

The `update:` block drives the daemon's
[automatic update checks](/updating/#automatic-update-checks) and
[automatic updates](/updating/#automatic-updates):

- `check` (`SEAMLESS_UPDATE_CHECK`) is optional. Left unset, a release build
  checks and a build from source does not; `true` or `false` decides either
  way. `false` means no request to GitHub at all, and so no automatic update
  either.
- `check_interval` (`SEAMLESS_UPDATE_CHECK_INTERVAL`) is the time between
  checks: a Go duration from `1h` to `720h`, default `6h`. Write the unit - a
  bare number other than `0` is refused rather than guessed at, since `6` could
  mean six seconds or six hours.
- `auto` (`SEAMLESS_UPDATE_AUTO`) is optional, and unset means on: an install
  made by the curl or PowerShell installer installs a newer release by itself.
  Homebrew, builds from source and layouts the daemon cannot vouch for are only
  told, whatever `auto` says
  ([who updates itself](/updating/#who-updates-itself)); a client computer
  follows its server instead (below). `false` keeps the
  check and its notices and leaves installing to you (`seamlessd update`, or
  **Update now** in the console). Like `check: false`, it is final, and the
  console cannot turn it back on. With checks off, `auto` is off too.
- `max_defer` (`SEAMLESS_UPDATE_MAX_DEFER`) is how long a pending automatic
  update waits for a quiet daemon - no live agent session, no request in
  flight - before it takes the next lull in requests instead: a Go duration from
  `1m` to `720h`, default `24h`. `0` is refused. After 1.5 times `max_defer` it
  installs as soon as no request is in flight, and after twice `max_defer`
  whatever is in flight ([when it installs](/updating/#when-it-installs)).
- `min_age` (`SEAMLESS_UPDATE_MIN_AGE`) is the soak: how long a release must have
  been published before an automatic update takes it, measured on GitHub's
  clock. A Go duration from `0` (no wait) to `720h`, default `24h`. Installing by
  hand ignores it.
- `release_signers` (`SEAMLESS_UPDATE_RELEASE_SIGNERS`) is optional and unset by
  default: the absolute path (or `~/...`) of an OpenSSH allowed_signers file of
  the owner's release keys. With it set, every update installs only a release
  whose `checksums.txt.sshsig` verifies against a key the file lists
  ([owner-signed releases](/updating/#owner-signed-releases)). The console can
  neither set nor clear it. Under peer_auth the file must be root's, through
  directories only root can write, or `serve` refuses to start. New after
  v0.8.3, and left commented out in the example file.

Set `auto`, `max_defer`, `min_age` and `release_signers` in the file, not in
the daemon's environment. Any `SEAMLESS_*` variable besides `SEAMLESS_CONFIG`
in the daemon's environment makes the install notify-only - the installer
rewrites the service without it - so `SEAMLESS_UPDATE_AUTO=true` can never
turn automatic updates on, the two durations set there switch them off rather
than tune them, and `SEAMLESS_UPDATE_RELEASE_SIGNERS` there pins only what you
install by hand.

On a client computer (`role: client`), which runs no daemon, `auto` and `check`
decide whether its `seam` and `seamlessd`
[follow the server's release](/updating/#client-computers) at a session start:
left unset they do, and `false` in either stops it. There the environment the
hooks run in counts as well (`SEAMLESS_UPDATE_AUTO`, `SEAMLESS_UPDATE_CHECK`),
and no console overrides either. `release_signers` holds what a client installs
to the owner's keys, as it does a daemon's updates; `check_interval`,
`max_defer` and `min_age` are the daemon's and do nothing on a client.

The first five keys are new in v0.7.0, and `release_signers` after v0.8.3.
seamlessd releases before a key refuse config keys they do not know, so a file
that sets one runs only with a release that knows it. The example file spells
out the keys whose default has a value and leaves `check`, `auto` and
`release_signers`, whose default is unset, commented out.

### Embeddings {#embeddings}

`llm.provider` names who turns text into vectors, which is what lets search and
recall match by meaning. With no provider set up, both match words alone.

| Provider | What it needs | Default model |
|---|---|---|
| `openai` (the default) | `llm.openai.api_key` | `text-embedding-3-large` |
| `fireworks` | `llm.fireworks.api_key` | `fireworks/qwen3-embedding-8b` |
| `ollama` | Ollama running, with the model pulled | `qwen3-embedding:8b` |

For [Fireworks AI](https://docs.fireworks.ai/guides/querying-embeddings-models),
which hosts open models:

```yaml
llm:
  provider: fireworks
  fireworks:
    api_key: "<your Fireworks key>"
```

- **`embedding_model`** is a model id, or the path of a dedicated deployment,
  `accounts/<account>/deployments/<deployment>`. Seamless sends up to the first
  8,000 characters of a memory or note, so choose a model that takes that much:
  one limited to 512 tokens refuses the longer ones, and those stay out of
  search by meaning.
- **`embedding_dims`** is 0, the model's own size. The Qwen3 embedding models and
  `nomic-ai/nomic-embed-text-v1.5` also take a smaller number, for shorter
  vectors. Any other model refuses one.
- **Voyage models** are made to be told whether a text is a document or a query.
  Seamless does not tell them, so they work below their best.
- **What Fireworks keeps** of the text it is sent can differ by model: read its
  terms for the one you choose.

After you change the provider, the model or its size:

1. Restart the daemon. `seamlessd doctor`'s `embedder` row says whether the
   provider answers.
2. Choose **Re-embed all** in Settings → [Knowledge
   engine](/reference/console/#knowledge-engine). Vectors of two models cannot be
   compared, so until then what was embedded before is found by words alone.
3. Look at what search finds. `search.semantic_floor` and
   `gardener.dedup_threshold` are similarity scores set for OpenAI's
   `text-embedding-3` models, and another model scores the same texts
   differently.

An older seamlessd refuses a config file that has an `llm.fireworks` block:
remove the block before you go back to one. What is sent to a provider is in
[Security](/concepts/security/#outbound).

### Retired chat keys {#retired-chat-keys}

Seamless runs no chat model: `llm:` configures embeddings, and nothing else.
The keys that named a chat model, and those of the two gardener passes that
asked one, are retired:

- `llm.openai.chat_model` (`SEAMLESS_OPENAI_CHAT_MODEL`) and
  `llm.ollama.chat_model` (`SEAMLESS_OLLAMA_CHAT_MODEL`)
- `llm.anthropic.api_key`, `llm.anthropic.base_url` and
  `llm.anthropic.chat_model` (`SEAMLESS_ANTHROPIC_API_KEY`,
  `SEAMLESS_ANTHROPIC_BASE_URL`, `SEAMLESS_ANTHROPIC_CHAT_MODEL`)
- `gardener.digest_days` (`SEAMLESS_GARDENER_DIGEST_DAYS`)
- `gardener.trigger_mishaps` (`SEAMLESS_GARDENER_TRIGGER_MISHAPS`) and
  `gardener.trigger_mishap_days` (`SEAMLESS_GARDENER_TRIGGER_MISHAP_DAYS`)

A file that still sets them loads as before. The daemon reads none of them, no
number they hold can stop it, and the environment variables do nothing.
`seamlessd doctor` names each one it finds, in the file and in its own
environment, on its `retired chat keys` row, so you can remove them. Remove a
heading (`gardener:`, `ollama:`) along with them when nothing is left under it:
the config does not load with an empty one. What else the change means for an
older install is in [Update](/updating/#no-chat-model).

`llm.provider: anthropic` still loads too. Anthropic has no embeddings API, so
it turns embeddings off: recall and search match words only, and the
gardener's near-duplicate pass has nothing to compare. Doctor's `llm` row says
so; set `openai`, `fireworks` or `ollama` to turn embeddings on.

### Scheduled backups {#backups}

The `backup:` block drives [scheduled backups](/guides/data/#backups-in-the-console):

- `auto` (`SEAMLESS_BACKUP_AUTO`) is optional. Left unset, a release build
  backs up on a schedule and a build from source does not, so a throwaway
  daemon never writes backups. `true` or `false` decides either way.
- `every` (`SEAMLESS_BACKUP_EVERY`) is the time between scheduled backups: a Go
  duration from `1h` to `720h`, default `24h`.
- `keep` (`SEAMLESS_BACKUP_KEEP`) is how many automatic backups to keep, from 1
  to 100, default 7. Pruning removes only this install's automatic backups past
  the newest `keep`, after the next one is written: never a backup you made, a
  safety backup taken before a restore, an updater's pre-update backup, or
  another install's backup in a shared folder.
- `dir` (`SEAMLESS_BACKUP_DIR`) is the folder backups go to: an absolute path,
  or one starting with `~/`. Empty means `<data_dir>/backups`. A folder inside
  the data directory other than that one is refused. The safety backup taken
  before a restore always stays in `<data_dir>/backups`.

The console's **Settings → Backups** is the recommended place for all four: it
checks a folder before it is used, and what it saves wins over the file and the
environment until you reset it there. The daemon's environment is a poor place
for them: any `SEAMLESS_*` variable there besides `SEAMLESS_CONFIG` makes an
install that updates itself [only notify](#the-update-check).

The block is new after v0.8.1. seamlessd releases before it refuse config keys
they do not know, so a file that sets any of these runs only with a release that
knows them, and a rollback to an older release would refuse it. That is why the
example file leaves the block commented out.

### Peer-user authentication {#peer-auth}

The `peer_auth:` block turns on a Unix-socket listener whose callers the daemon
identifies by the uid the kernel reports, and locks the projects you list until
you approve an agent's access. It is off by default, and off is exactly the
behavior of every earlier release. The guide is
[Lock projects behind your approval](/guides/peer-auth/); in short:

- `enabled` (`SEAMLESS_PEER_AUTH_ENABLED`) switches it on.
- `owner` (`SEAMLESS_PEER_AUTH_OWNER`) is the OS account - a user name or a
  numeric uid - the TCP bearer key stands for, and whose socket connections act
  as the owner. Required when enabled.
- `socket.path` (`SEAMLESS_PEER_AUTH_SOCKET_PATH`) is the socket's absolute path,
  outside `data_dir`. Required when enabled.
- `socket.mode` (`SEAMLESS_PEER_AUTH_SOCKET_MODE`) is its permission bits in
  octal, default `0666`: every local account may knock, and the kernel still
  names each one. `socket.group` (`SEAMLESS_PEER_AUTH_SOCKET_GROUP`) hands the
  socket to a group, for a mode such as `0660`.
- `force_locked` lists force-locked projects: locks only this file can remove.
  The console can set and remove locks of its own with a passkey, but it can
  never change one listed here. Each locked project is closed to every owner
  request - its name shows, its content does not, writes are refused - unless the
  request rides a socket connection whose process holds a lease the owner
  approved. The TCP bearer key never holds one. The lock is not the `sealed`
  isolation state (which says what flows in and out of a project): a locked
  project is normally `confidential`, and `serve` refuses a force-locked one that
  is `open`. File-only. `locked`, this key's earlier name, still loads, and
  `seamlessd doctor` warns until it is renamed.
- `users` is a retired key. A config that sets it to a non-empty map is refused
  when it loads, even while the block is disabled, with a message that says
  to list the projects under `force_locked` and remove `users`
  ([the guide](/guides/peer-auth/#configure-it) has it word for word).
- `max_lease` caps every lease the owner approves on a locked project, and
  every grant to an agent tab of a restricted account (`grantable`, below),
  "until this session ends" included: at most `24h`, unset `10h`. File-only.
- `restricted` lists restricted local accounts, each an OS user name or a
  numeric uid: a second account on the machine whose agents work beside
  yours. It connects over the socket only - the kernel names it, and it never
  holds the bearer key - and reaches every project that is `open` and not
  locked, reading and writing, plus the global scope read-only. It cannot
  create a project, files no access requests and holds no leases. Its writes
  are labeled with its name, and a constraint, convention, protocol or stage it
  writes waits for you to promote it
  ([Restricted local accounts](/guides/peer-auth/#restricted-local-accounts)).
  Refused while `enabled` is false, and for the owner. File-only.

  An entry may instead be a mapping that shapes the account's reach
  ([Shaping an account's reach](/guides/peer-auth/#shaping-an-accounts-reach)):
  `{account: <name>, exclude: [<slug>, ...]}` reaches every open, unlocked
  project but those, and `{account: <name>, only: [<slug>, ...]}` reaches only
  those - any number of open projects, or one confidential or sealed project on
  its own, which the account then reads and writes. `exclude` and `only` never
  appear together, and an unknown key, or a key given twice, is refused with
  its name and line. An `exclude` that names a project that does not exist
  disables that entry alone (serve starts, refuses that account, and doctor
  fails the row). New after v0.8.5: an earlier release refuses the mapping
  form when it loads. A relay's restricted accounts take the same shapes
  (`relays` below).

  With [family fences](/guides/family-fences/) on, a mapping may draw the
  reach from a fenced family instead: `family`, with `compartments`,
  `control`, `open`, `open_read`, `grantable`, `exclude` and `tighten`
  ([Family shapes](/guides/family-fences/#restricted-accounts-family-shapes)).
  `open_read: [<slug>, ...]` lists open projects outside the family that the
  account reads and never writes, not even through a standing flow, and in
  which none of its sessions is placed
  ([read-only reach](/guides/family-fences/#read-only-reach-open_read)). It
  needs `family`, never appears with `only`, and names no project that
  `open`, `compartments`, `control` or `grantable` names. New after
  v0.12.7: an earlier release refuses `open_read` when it loads.
  A mapping that names a fenced family ([Family shapes](/guides/family-fences/#restricted-accounts-family-shapes))
  may also set `board_direct: true`: with the message board and family fences
  on, the account's sessions may name a live session of any account on the
  board, and any account's sessions may name its, while both work in plain
  members of that family that both accounts' own entries reach; every other
  name of another account's session
  answers as a missing one, and every message is still judged by the board's
  edge ([Addressing across accounts](/guides/message-board/#addressing-across-accounts-board_direct)).
  It needs `family`, and is true or false. New after v0.12.7: an earlier
  release refuses `board_direct` when it loads.
- `relays` maps paired relays ([the guide](/guides/peer-auth/#agents-on-another-computer-relays)):
  each relay's name as the Devices page shows it, to `owner_uid`, your uid on
  that computer. Through a mapped relay that uid is you, judged as the socket
  is. An optional `restricted: {<name>: <uid>}` names that computer's restricted
  accounts, labeled `<name>@<relay>`. A value there may instead be a mapping,
  `{uid: <uid>, exclude: [<slug>, ...]}` or `{uid: <uid>, only: [<slug>, ...]}`,
  which shapes that account's reach as a mapping under `restricted` does, with
  the same checks; an `exclude` that names a project that does not exist
  disables that account alone. New after v0.10.2: an earlier release refuses
  the mapping form when it loads. Any other uid is refused, and so is every
  request of an unmapped relay. Refused while `enabled` is false. File-only.
  A relay's pairing also records the uid it named as yours there (`seamlessd
  relay pair --owner-uid`): `owner_uid` here is what judges, and doctor warns
  when the two differ. Without peer_auth the recorded uid alone is served
  through the relay ([who a relay serves](/guides/network-install/#who-a-relay-serves-without-peer-auth)).
- A family-shaped entry of `restricted`, or of a relay's `restricted`
  ([Family shapes](/guides/family-fences/#restricted-accounts-family-shapes)),
  may list `grantable: [<slug>, ...]`: compartments of its family, or
  standalone confidential projects, that one of its agent tabs may ask for. A
  tab reaches one, to read and write, only by your grant to that tab, approved
  with a passkey or `seam approve`, until the tab's session ends or the grant's
  length runs out, `max_lease` at most
  ([tab grants](/guides/family-fences/#tab-grants)). It needs `family` and
  names no project that `compartments`, `open` or `open_read` names; a sealed
  project is never granted. New after v0.12.7: an earlier release refuses `grantable`
  when it loads.
- A family-shaped entry may also list `converse: [<slug>, ...]`: confidential
  or sealed projects that one of its agent tabs may ask you for a board
  conversation into, and nothing else of them - no reach, no control view,
  no grant. Each conversation opens only by your passkey or `seam approve`,
  with a session of your own account, for at most two hours (`1h`
  preselected), with no release, and is recorded in that project alone; the
  tab that talked stays confined to it, after the conversation too
  ([converse](/guides/family-fences/#converse)). It needs `family` and names
  no project any other list of the entry names, `control` and `grantable`
  included. New after v0.13.0: an earlier release refuses `converse` when it
  loads. Every start records `access.reach_changed` for an entry's `control`,
  `grantable` or `converse` list that changed since the last
  ([security monitor](/guides/security-monitor/#restricted-entry-lists)).
- `passkeys.rp_id` and `passkeys.origins` name the WebAuthn relying party of
  the owner's approver passkeys ([seamlessd approvers](/reference/cli-seamlessd/#seamlessd_approvers)).
  Unset, a TLS install whose `server_url` names a host uses that exact host as
  `rp_id` and its https address as the origin; any other install uses
  `localhost` and the console's own address on localhost. `rp_id` is a host
  name, never an IP address; each origin is https, or http on localhost, on
  `rp_id` or a subdomain of it. A passkey is bound to its `rp_id` for life:
  changing it, or the `server_url` it was derived from, strands every passkey
  enrolled under the old one, and `seamlessd doctor` and the daemon's log name
  the ones it strands. File-only.

A client of such a daemon names the socket as its `server_url`:
`unix:///absolute/path.sock`. It needs no `mcp.api_key`, and its hooks and MCP
registration go through the `seam` CLI (`install-hooks` does that by itself for
a socket URL).

The block is new after v0.7.4; releases before it refuse config keys they do
not know, so the example file leaves it commented out.

### Access requests at a confidential fence {#isolation-requests}

The `isolation:` block is what [project isolation](/concepts/project-isolation/)
does beyond each project's own state. It holds one key, and it is off by
default; off is exactly the behavior of every earlier release.

- `requests` (`SEAMLESS_ISOLATION_REQUESTS`, default `false`) lets a confidential
  or sealed project's fence ask instead of only refusing, and makes the fence
  judge the agent's **conversation** - its client session without `peer_auth`,
  its process tree under it - instead of the session a connection is bound to.
  [Asking for access](/concepts/project-isolation/#asking-for-access) has the
  whole model. Turning it on changes these, and nothing else:
  - **One home, one rule.** A conversation has one home, the project its own
    session is in, and a label: every confidential or sealed project whose
    content it may hold. Every write must be cleared for everything it holds:
    once the label holds anything, it writes only into the projects your
    approvals cleared, never an open project or the global scope.
  - **Refusals file requests.** A read or write refused at a fenced project,
    and `session_start` into one, file what the home and the project call for:
    a **move** into the project for good (from an open home, or into a sealed
    project), or a **grant** of it (between confidential projects, read-only
    unless you choose read and write). Nothing is ever granted to or from a
    sealed project. A locked project's refusal still files the lock's request.
  - **Bindings stop at the home.** For a Claude Code or Codex agent,
    `session_start` binds nothing outside what its home may read and write, and
    `session=` and `session_id=` act as a session outside the home only there.
  - **Approvals.** You decide each request with `seam approve`, on the
    console's Access requests page or, in a client that shows MCP forms, in
    the agent's in-session dialog. Without `peer_auth` that decision is
    advisory, and `access_request` is registered so the agent can ask ahead;
    under it, a grant or a move takes the same proofs as a lease, and one into
    a locked project opens its lock too.
  - **The record follows the home.** The SessionEnd harvest, Codex `Stop`
    findings, plan and subagent captures, prompt recall and a resume's
    briefing go to and read from the home; after a move, the project it moved
    into.
  - **Provenance stamps** on what a conversation writes while it holds another
    fenced project's content (frontmatter `may_contain` on memories and
    notes), which the gardener's stale-copy and copy-relocate passes read.
  - **Receipts**: `tasks_update` gains `reference`, and a moved conversation
    may close a task it claimed before the move.
  - **The console** shows a conversation's moves, grants and writes on its
    sessions' pages, and a **Came from** filter on a project's page.

  The [family fences](/guides/family-fences/) feature (`features.family_fences`,
  or its console switch) turns `requests` on as well while it is on, whatever
  this key says; turning the feature off returns access requests to this key's
  value at the next call, with no restart, and a grant already given keeps its
  own end.

  A grant lasts until the conversation's session ends, 1 hour or 4 hours,
  capped by `peer_auth.max_lease` (`10h` when unset); a move lasts for good.

Without `peer_auth` the approval is **advisory**: `seam approve` and the
console's Approve commit it with the bearer key, and so does Approve in the
agent's in-session dialog, so any process that holds the key can approve a
request, its own included. Under `peer_auth` a grant or a move is bound to the
asking agent's process tree, as a locked project's lease is, and needs the same
proofs: `seam approve` in your terminal (through `sudo` to the daemon's
account), a passkey, or a Touch ID key, which approves no move. Locks work
without this switch; grants and moves do not.

The block is new after v0.7.4; releases before it refuse config keys they do
not know, so the example file leaves it commented out.

### Warrants {#warrants}

The `warrants:` block says who may file [warrants](/guides/warrants/), which
executors carry them out, and which actions run unsigned. A warrant is a
structured request your signature approves and a program outside Seamless
verifies offline and carries out; Seamless never runs an action. The block
works only with `features.warrants` on and only under
[`peer_auth`](#peer-auth), because every requester and executor is an OS
account the socket names. It is file-only: no key has an environment variable.

- `requesters` lists who may file warrants. Each entry is a mapping:
  - `account` is a `peer_auth.restricted` account (as that list names it),
    `owner` for your own agents, or `<account>@<relay>` for a restricted
    account `peer_auth.relays` maps on that relay's computer. Each account is
    listed once.
  - `catalogs` lists the catalogs it may request from, at least one, each
    served by an executor below.
  - `actions` (optional) narrows it to these actions, each `catalog/action` of
    one of its own catalogs.

  Anyone else is refused, recorded as `access.refused` with surface
  `warrant_request`.
- `executors` lists the programs that list, claim and receipt warrants. Each
  entry is a mapping:
  - `account` is the executor's own OS account on this machine, a user name or
    a numeric uid. It is never the owner's, never a `peer_auth.restricted`
    account and never a requester, and one account serves one executor. A
    relayed executor (`<account>@<relay>`) is refused.
  - `name` is the audience every warrant addressed to it carries,
    `[a-z][a-z0-9-]{0,63}`, unique across executors.
  - `catalogs` lists the catalogs it declares and serves, at least one. A
    catalog belongs to one executor.
  - `cleared_for` (optional) lists the fenced projects, or family labels
    (`family:<name>`), a requesting conversation may hold while the executor
    still sees its request before you sign and runs it unsigned when its
    action is automatic. A conversation that holds nothing fenced is cleared
    for every executor; inside a fenced family a plain member is covered by
    its family's label, and a compartment by its own slug together with that
    label. Empty, a request from a conversation that holds anything fenced
    waits for your signature.
  - `control` (optional) lists the projects whose tasks it reads as metadata
    only: status, kind, open gate, dependencies and approval, never a title or
    body. Project slugs only, each once, never the global scope or a family
    label.
  - `file_tasks` (optional) lets it file the task a warrant it claimed asks
    for, with the `tasks_file` tool
    ([Filing tasks for a requester](/guides/warrants/#filing-tasks)). A
    mapping:
    - `actions` lists the `catalog/action`s whose warrants it may file, at
      least one, each in one of its own `catalogs`, each once.
    - `into` lists the projects a filed task may land in, at least one:
      project slugs, each once, never the global scope or a family label. A
      filing is refused into one that is, at the request, locked, fenced, a
      fenced family's member or not a registered project.
    - `proposed` (optional) lists those of `into` where a filed task lands
      proposed, held until you approve it.
    - `under` (optional) is a `catalog/action` of kind `scope` in some
      executor's catalog: a filing then needs a valid signed scope warrant of
      it whose `projects` list the destination, or `*`.
    - `label` is your name for the channel, shown on every task it files: one
      line of at most 40 characters, letters, digits, spaces and
      `. _ ( ) / -`, starting with a letter or digit.
    - `max_body_bytes` (default `16384`, at most `65536`) caps a filed task's
      body, in bytes.
- `tiers` maps `catalog/action` to how a warrant for it is approved:
  `automatic` (no proof), `signed` (any proof the catalog accepts), `passkey`
  or `sshsig` (only that proof). An absent action is `signed`. Each key's
  catalog must be an executor's. An action is automatic only where the
  executor's declared catalog lists `automatic` for it; anywhere else it stays
  signed, and doctor's `warrants.tiers` row says so. A change takes effect at
  the next start.
- `slow_prechecks` (optional) maps `catalog/action` to about how long its
  executor takes over the action's prechecks: whole seconds, from `10s` to
  `10m`. Name the ones that take longer than the 20 seconds a warrant's page
  waits for [a re-check](/guides/warrants/#executors). The page then says how
  long the check takes, keeps listening for three times that long, and does not
  report a missing answer. The wait before you can sign stays 20 seconds, and
  no check changes. Each key's catalog must be an executor's, and doctor's
  `warrants.slow_prechecks` row warns about an action the declared catalog does
  not have. A change takes effect at the next start. A release that predates
  the key refuses a config that carries it, so add it once every binary that
  reads the file is updated.
- `ssh_signers` (optional) is an OpenSSH allowed_signers file. With it set, an
  external SSH signature is checked against it (namespace `seamless-warrant`,
  flags `0x05`) before it is stored. A file that cannot be read, or allows no
  key in that namespace, stops `serve` and fails doctor's
  `warrants.ssh_signers` row. Executors verify every signature themselves
  either way.
- `max_batch` (default `20`, at most `100`) caps how many warrants one batch
  signature covers.
- `pending_per_requester` (default `20`, from 1 to 10000) caps the warrants
  one requester may have waiting for you.
- `requests_per_hour` (default `60`, from 1 to 100000) caps the warrants one
  requester may file in an hour.
- `default_ttl` (default `24h`) is how long an action warrant lasts when its
  request names no expiry: whole seconds, from `1m` to `168h`. Its catalog's
  `max_ttl_s` and the 7-day cap still bound it.
- `expiring_lead` (default `6h`) is how long before a warrant's expiry the
  `warrant.expiring` event is recorded: whole seconds, at most `168h`.

A config that lists requesters, executors, tiers or slow prechecks while
`peer_auth.enabled` is false is refused when it loads, and so is any entry that breaks the rules
above. Doctor's warrants rows name each requester's kind and uid, each
executor's account and uid and its `file_tasks` block, each tier against its
catalog's bound, and each catalog
([What doctor shows](/guides/warrants/#doctor)).

The block is new after v0.11.9; releases before it refuse config keys they do
not know, so the example file leaves it commented out.

### Phones {#phones}

`features.phones` (`SEAMLESS_FEATURES_PHONES`) lets a phone with the Seamless
app [pair with this server](/guides/your-phone/) and open short sessions on its
[owner API](/reference/owner-api/) (`/api/owner/v1`). It is off by default, and
unlike the other `features:` keys it is no console switch: the file and the
environment alone turn it on, no stored override covers it, and a restart
applies it. It needs TLS on the daemon's own listener (`tls.cert_file` and
`tls.key_file`), since nothing of a phone's is served over plain http,
loopback included. Asked for where it cannot start, it stays off, and
`seamlessd doctor` (`phones`), **Settings > Features** in the console and one
line at startup say why. Off, the owner API does not exist and no phone pairs
or opens a session; no phone is deleted, and the ones the server still holds
stay listed and revocable.

The keys of the `phones:` block are read from the file alone:

- `certificates` lists the server certificates a phone may see where TLS ends
  somewhere other than this daemon, at a proxy in front of it. Each entry is
  the SHA-256 fingerprint of a certificate's DER form: 64 hex digits, or what
  `openssl x509 -noout -fingerprint -sha256` prints. At most 8. The
  certificate the daemon's own listener serves is always accepted beside
  them. The first entry is the one the pairing text names, so list the
  certificate phones see now first, and the next one after it before a
  renewal. A proxy that ends TLS must dial the daemon over TLS too, and has
  [two more duties](/guides/your-phone/#behind-a-proxy). Anything that is not
  such a fingerprint stops the daemon at startup.
- `keep_out_of_locked_projects` (default false) keeps every paired phone away
  from locked projects: none unlocks one to read it, and none decides anything
  about one, a denial included. Those stay with a passkey, the Touch ID key and
  the terminal. A phone still decides everything else it may. It means
  something only under `peer_auth`, where projects are locked.
- `push_hosts` lists the push servers a phone may be woken through, and no other
  is used. Each entry is one host, by its name or its address, with `:port` when
  that is not 443; there are no patterns and no ranges. Empty, the default,
  allows none, so no push leaves this server. A push server on your own network
  keeps wake-ups off the internet; a public one, Google's (`fcm.googleapis.com`)
  included, works only with an entry of its own.
- `push_contact` is what every push tells the push service of you, a `mailto:`
  or `https:` address. Empty, the default, tells it nothing.

The first version of the phone app
[registers for no push](/guides/your-phone/#notifications), so these last two
change nothing yet.

All of it is new after v0.14.4; that release and the ones before it refuse
config keys they do not know, so the example file leaves them commented out.

### Feeding a security monitor {#security-monitor}

`screening.feed_socket` and `screening.feed_spool` deliver a metadata feed of
events to a Unix socket, and the `commits:` block records the commits agents
made and writes a commit-matching snapshot for a monitor to read. Both are off
by default, and off is exactly the earlier behavior.
[Feeding a security monitor](/guides/security-monitor/) has each contract and
how to turn each on.

## Generating a key

`mcp.api_key` guards `/api/mcp` and the console. On a true first run - no
config file anywhere in the search order and no `SEAMLESS_MCP_API_KEY` in the
environment - `seamlessd serve` (or `install-hooks`) generates one and writes
it to `~/.config/seamless/seamless.yaml`, so a fresh install never handles the
key by hand. An existing config file is never edited, even when its key is
empty; set one yourself:

```bash
openssl rand -hex 32
```

The daemon still starts with an empty key, but every MCP and hook request is
rejected until one is set - `seamlessd doctor` reports it as a warning.
