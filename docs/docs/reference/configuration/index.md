# Configuration

> Every configuration key, its type and default, plus the annotated example file and the four layers that resolve them.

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
| `briefing:` | Settings → [Briefing](https://thereisnospoon.org/docs/reference/console/#briefing) | From the next session start. |
| `features:` | Settings → [Features](https://thereisnospoon.org/docs/reference/console/#optional-features), or the boxes at the end of Home's [getting-started lines](https://thereisnospoon.org/docs/reference/console/#getting-started) | Immediately in the console; an agent sees it from its next session (tool lists and briefings alike), write screening from its next write, and the Diary's [mid-session usage](https://thereisnospoon.org/docs/reference/hooks/#mid-session-usage) from the next Claude Code prompt or subagent (a session's edits within an hour). Tool-time rules' [hook](https://thereisnospoon.org/docs/reference/hooks/#tool-time-rules) answers follow it from the next Bash call, but the hook itself is added or removed by the next `seamlessd install-hooks`. |
| `console.level` | Settings → [Experience](https://thereisnospoon.org/docs/reference/console/#experience), or the end of Home's getting-started lines | Immediately, in the console only. |
| `backup:` | Settings → [Backups](https://thereisnospoon.org/docs/reference/console/#backups) | From the next scheduled backup. |

The `update:` block's two switches, `update.check` and `update.auto`, are merged
the other way round: the **more restrictive** value wins. Settings →
[Updates](https://thereisnospoon.org/docs/reference/console/#updates) can always turn either off, and can turn
it on when file and env do not say `false` - but an explicit `check: false` or
`auto: false` in the file (or `SEAMLESS_UPDATE_CHECK=false`,
`SEAMLESS_UPDATE_AUTO=false`) is final, and the console shows that switch locked
with where it was set. `check: false` promises no update traffic at all, so it
is never one click from untrue, and with checks off nothing installs by itself
either. See [the update block](#the-update-check).

The `gardener:` block's two switches, `gardener.agents_may_apply` and
`gardener.auto_apply`, are stored by Settings →
[Gardener](https://thereisnospoon.org/docs/reference/console/#settings-gardener)
and simply win over the file until reset, with one exception: an explicit
`agents_may_apply: false` in the file (or
`SEAMLESS_GARDENER_AGENTS_MAY_APPLY=false`) is final, and the console shows that
switch locked. Both take effect at once: every check reads them when it
decides. See [The gardener](https://thereisnospoon.org/docs/concepts/gardener/).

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
[console](https://thereisnospoon.org/docs/reference/console/#choose-how-much-you-see) you see: `basic`,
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
[automatic update checks](https://thereisnospoon.org/docs/updating/#automatic-update-checks) and
[automatic updates](https://thereisnospoon.org/docs/updating/#automatic-updates):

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
  ([who updates itself](https://thereisnospoon.org/docs/updating/#who-updates-itself)); a client computer
  follows its server instead (below). `false` keeps the
  check and its notices and leaves installing to you (`seamlessd update`, or
  **Update now** in the console). Like `check: false`, it is final, and the
  console cannot turn it back on. With checks off, `auto` is off too.
- `max_defer` (`SEAMLESS_UPDATE_MAX_DEFER`) is how long a pending automatic
  update waits for a quiet daemon - no live agent session, no request in
  flight - before it takes the next lull in requests instead: a Go duration from
  `1m` to `720h`, default `24h`. `0` is refused. After 1.5 times `max_defer` it
  installs as soon as no request is in flight, and after twice `max_defer`
  whatever is in flight ([when it installs](https://thereisnospoon.org/docs/updating/#when-it-installs)).
- `min_age` (`SEAMLESS_UPDATE_MIN_AGE`) is the soak: how long a release must have
  been published before an automatic update takes it, measured on GitHub's
  clock. A Go duration from `0` (no wait) to `720h`, default `24h`. Installing by
  hand ignores it.
- `release_signers` (`SEAMLESS_UPDATE_RELEASE_SIGNERS`) is optional and unset by
  default: the absolute path (or `~/...`) of an OpenSSH allowed_signers file of
  the owner's release keys. With it set, every update installs only a release
  whose `checksums.txt.sshsig` verifies against a key the file lists
  ([owner-signed releases](https://thereisnospoon.org/docs/updating/#owner-signed-releases)). The console can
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
[follow the server's release](https://thereisnospoon.org/docs/updating/#client-computers) at a session start:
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
   engine](https://thereisnospoon.org/docs/reference/console/#knowledge-engine). Vectors of two models cannot be
   compared, so until then what was embedded before is found by words alone.
3. Look at what search finds. `search.semantic_floor` and
   `gardener.dedup_threshold` are similarity scores set for OpenAI's
   `text-embedding-3` models, and another model scores the same texts
   differently.

An older seamlessd refuses a config file that has an `llm.fireworks` block:
remove the block before you go back to one. What is sent to a provider is in
[Security](https://thereisnospoon.org/docs/concepts/security/#outbound).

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
older install is in [Update](https://thereisnospoon.org/docs/updating/#no-chat-model).

`llm.provider: anthropic` still loads too. Anthropic has no embeddings API, so
it turns embeddings off: recall and search match words only, and the
gardener's near-duplicate pass has nothing to compare. Doctor's `llm` row says
so; set `openai`, `fireworks` or `ollama` to turn embeddings on.

### Scheduled backups {#backups}

The `backup:` block drives [scheduled backups](https://thereisnospoon.org/docs/guides/data/#backups-in-the-console):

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
[Lock projects behind your approval](https://thereisnospoon.org/docs/guides/peer-auth/); in short:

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
  ([the guide](https://thereisnospoon.org/docs/guides/peer-auth/#configure-it) has it word for word).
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
  ([Restricted local accounts](https://thereisnospoon.org/docs/guides/peer-auth/#restricted-local-accounts)).
  Refused while `enabled` is false, and for the owner. File-only.

  An entry may instead be a mapping that shapes the account's reach
  ([Shaping an account's reach](https://thereisnospoon.org/docs/guides/peer-auth/#shaping-an-accounts-reach)):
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

  With [family fences](https://thereisnospoon.org/docs/guides/family-fences/) on, a mapping may draw the
  reach from a fenced family instead: `family`, with `compartments`,
  `control`, `open`, `open_read`, `grantable`, `exclude` and `tighten`
  ([Family shapes](https://thereisnospoon.org/docs/guides/family-fences/#restricted-accounts-family-shapes)).
  `open_read: [<slug>, ...]` lists open projects outside the family that the
  account reads and never writes, not even through a standing flow, and in
  which none of its sessions is placed
  ([read-only reach](https://thereisnospoon.org/docs/guides/family-fences/#read-only-reach-open_read)). It
  needs `family`, never appears with `only`, and names no project that
  `open`, `compartments`, `control` or `grantable` names. New after
  v0.12.7: an earlier release refuses `open_read` when it loads.
  A mapping that names a fenced family ([Family shapes](https://thereisnospoon.org/docs/guides/family-fences/#restricted-accounts-family-shapes))
  may also set `board_direct: true`: with the message board and family fences
  on, the account's sessions may name a live session of any account on the
  board, and any account's sessions may name its, while both work in plain
  members of that family that both accounts' own entries reach; every other
  name of another account's session
  answers as a missing one, and every message is still judged by the board's
  edge ([Addressing across accounts](https://thereisnospoon.org/docs/guides/message-board/#addressing-across-accounts-board_direct)).
  It needs `family`, and is true or false. New after v0.12.7: an earlier
  release refuses `board_direct` when it loads.
- `relays` maps paired relays ([the guide](https://thereisnospoon.org/docs/guides/peer-auth/#agents-on-another-computer-relays)):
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
  through the relay ([who a relay serves](https://thereisnospoon.org/docs/guides/network-install/#who-a-relay-serves-without-peer-auth)).
- A family-shaped entry of `restricted`, or of a relay's `restricted`
  ([Family shapes](https://thereisnospoon.org/docs/guides/family-fences/#restricted-accounts-family-shapes)),
  may list `grantable: [<slug>, ...]`: compartments of its family, or
  standalone confidential projects, that one of its agent tabs may ask for. A
  tab reaches one, to read and write, only by your grant to that tab, approved
  with a passkey or `seam approve`, until the tab's session ends or the grant's
  length runs out, `max_lease` at most
  ([tab grants](https://thereisnospoon.org/docs/guides/family-fences/#tab-grants)). It needs `family` and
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
  ([converse](https://thereisnospoon.org/docs/guides/family-fences/#converse)). It needs `family` and names
  no project any other list of the entry names, `control` and `grantable`
  included. New after v0.13.0: an earlier release refuses `converse` when it
  loads. Every start records `access.reach_changed` for an entry's `control`,
  `grantable` or `converse` list that changed since the last
  ([security monitor](https://thereisnospoon.org/docs/guides/security-monitor/#restricted-entry-lists)).
- `passkeys.rp_id` and `passkeys.origins` name the WebAuthn relying party of
  the owner's approver passkeys ([seamlessd approvers](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_approvers)).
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

The `isolation:` block is what [project isolation](https://thereisnospoon.org/docs/concepts/project-isolation/)
does beyond each project's own state. It holds one key, and it is off by
default; off is exactly the behavior of every earlier release.

- `requests` (`SEAMLESS_ISOLATION_REQUESTS`, default `false`) lets a confidential
  or sealed project's fence ask instead of only refusing, and makes the fence
  judge the agent's **conversation** - its client session without `peer_auth`,
  its process tree under it - instead of the session a connection is bound to.
  [Asking for access](https://thereisnospoon.org/docs/concepts/project-isolation/#asking-for-access) has the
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

  The [family fences](https://thereisnospoon.org/docs/guides/family-fences/) feature (`features.family_fences`,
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

The `warrants:` block says who may file [warrants](https://thereisnospoon.org/docs/guides/warrants/), which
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
    ([Filing tasks for a requester](https://thereisnospoon.org/docs/guides/warrants/#filing-tasks)). A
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
  waits for [a re-check](https://thereisnospoon.org/docs/guides/warrants/#executors). The page then says how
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
([What doctor shows](https://thereisnospoon.org/docs/guides/warrants/#doctor)).

The block is new after v0.11.9; releases before it refuse config keys they do
not know, so the example file leaves it commented out.

### Phones {#phones}

`features.phones` (`SEAMLESS_FEATURES_PHONES`) lets a phone with the Seamless
app [pair with this server](https://thereisnospoon.org/docs/guides/your-phone/) and open short sessions on its
[owner API](https://thereisnospoon.org/docs/reference/owner-api/) (`/api/owner/v1`). It is off by default, and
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
  [two more duties](https://thereisnospoon.org/docs/guides/your-phone/#behind-a-proxy). Anything that is not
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
[registers for no push](https://thereisnospoon.org/docs/guides/your-phone/#notifications), so these last two
change nothing yet.

All of it is new after v0.14.4; that release and the ones before it refuse
config keys they do not know, so the example file leaves them commented out.

### Feeding a security monitor {#security-monitor}

`screening.feed_socket` and `screening.feed_spool` deliver a metadata feed of
events to a Unix socket, and the `commits:` block records the commits agents
made and writes a commit-matching snapshot for a monitor to read. Both are off
by default, and off is exactly the earlier behavior.
[Feeding a security monitor](https://thereisnospoon.org/docs/guides/security-monitor/) has each contract and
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

## Every key

| Key | Type | Default |
|---|---|---|
| `addr` | string | `127.0.0.1:8081` |
| `data_dir` | string | `~/.seamless` |
| `role` | string | `server` |
| `server_url` | string | - |
| `allowed_hosts` | []string | - |
| `tls.cert_file` | string | - |
| `tls.key_file` | string | - |
| `tls.ca_file` | string | - |
| `mcp.api_key` | string | - |
| `budgets.max_briefing_tokens` | int | `1500` |
| `budgets.recall_budget_tokens` | int | `1000` |
| `budgets.tool_event_max_chars` | int | - |
| `briefing.constraint_max_full` | int | `4` |
| `briefing.convention_max_full` | int | `4` |
| `briefing.memory_max_age_days` | int | - |
| `briefing.memory_max_items` | int | - |
| `briefing.findings_count` | int | `3` |
| `briefing.findings_max_age_days` | int | - |
| `briefing.ready_tasks_shown` | int | `3` |
| `briefing.pending_plan_max_days` | int | `7` |
| `briefing.stage_unknown_max_age_days` | int | `7` |
| `briefing.hard_cap_multiplier` | int | `2` |
| `briefing.include_parent_memories` | bool | `true` |
| `briefing.sibling_findings_count` | int | `2` |
| `briefing.include_sibling_memories` | bool | - |
| `briefing.utility_weight` | float64 | `0.4` |
| `briefing.utility_mode` | string | `auto` |
| `features.research` | bool | - |
| `features.screening` | bool | - |
| `features.repo_locks` | bool | - |
| `features.diary` | bool | - |
| `features.tool_rules` | bool | - |
| `features.message_board` | bool | - |
| `features.family_fences` | bool | - |
| `features.warrants` | bool | - |
| `features.phones` | bool | - |
| `screening.url_allowlist` | []string | - |
| `screening.blob_min_length` | int | `200` |
| `screening.drift_interval` | duration | `5m` |
| `screening.lockdown_file` | string | - |
| `screening.feed_socket` | string | - |
| `screening.feed_spool` | string | - |
| `commits.record` | bool | - |
| `commits.snapshot_file` | string | - |
| `commits.snapshot_interval` | duration | `5m` |
| `commits.snapshot_window` | duration | `720h` |
| `console.level` | string | `basic` |
| `console.sign_in` | string | `key` |
| `search.semantic_floor` | float64 | `0.3` |
| `llm.provider` | string | `openai` |
| `llm.openai.api_key` | string | - |
| `llm.openai.base_url` | string | `https://api.openai.com/v1` |
| `llm.openai.embedding_model` | string | `text-embedding-3-large` |
| `llm.openai.embedding_dims` | int | `3072` |
| `llm.fireworks.api_key` | string | - |
| `llm.fireworks.base_url` | string | `https://api.fireworks.ai/inference/v1` |
| `llm.fireworks.embedding_model` | string | `fireworks/qwen3-embedding-8b` |
| `llm.fireworks.embedding_dims` | int | - |
| `llm.ollama.base_url` | string | `http://127.0.0.1:11434` |
| `llm.ollama.embedding_model` | string | `qwen3-embedding:8b` |
| `llm.ollama.embedding_dims` | int | - |
| `gardener.enabled` | bool | `true` |
| `gardener.interval_minutes` | int | `60` |
| `gardener.dedup_threshold` | float64 | `0.88` |
| `gardener.staleness_days` | int | `90` |
| `gardener.tool_event_retention_days` | int | `30` |
| `gardener.injected_text_days` | int | - |
| `gardener.stale_plan_days` | int | `14` |
| `gardener.stale_stage_days` | int | `14` |
| `gardener.session_idle_minutes` | int | `45` |
| `gardener.agents_may_apply` | bool, optional | unset |
| `gardener.auto_apply` | []string | - |
| `gardener.stale_task_days` | int | `60` |
| `gardener.stalled_plan_days` | int | `30` |
| `capture.allowed_ports` | []int | `[80, 443]` |
| `plan_capture.enabled` | bool | `true` |
| `plan_capture.auto_task` | bool | `true` |
| `plan_capture.inject_related` | bool | `true` |
| `update.check` | bool, optional | unset |
| `update.check_interval` | duration | `6h` |
| `update.auto` | bool, optional | unset |
| `update.max_defer` | duration | `24h` |
| `update.min_age` | duration | `24h` |
| `update.release_signers` | string | - |
| `backup.auto` | bool, optional | unset |
| `backup.every` | duration | `24h` |
| `backup.keep` | int | `7` |
| `backup.dir` | string | - |
| `peer_auth.enabled` | bool | - |
| `peer_auth.owner` | string | - |
| `peer_auth.socket.path` | string | - |
| `peer_auth.socket.mode` | string | - |
| `peer_auth.socket.group` | string | - |
| `peer_auth.force_locked` | []string | - |
| `peer_auth.locked` | []string | - |
| `peer_auth.max_lease` | duration | - |
| `peer_auth.passkeys.rp_id` | string | - |
| `peer_auth.passkeys.origins` | []string | - |
| `peer_auth.users` | map of string to any | - |
| `peer_auth.restricted` | []config.RestrictedAccount | - |
| `peer_auth.relays` | map of string to {owner_uid uint32, restricted map of string to {}} | - |
| `isolation.requests` | bool | - |
| `warrants.requesters` | []config.WarrantRequester | - |
| `warrants.executors` | []config.WarrantExecutor | - |
| `warrants.tiers` | map of string to string | - |
| `warrants.slow_prechecks` | map of string to duration | - |
| `warrants.ssh_signers` | string | - |
| `warrants.max_batch` | int | `20` |
| `warrants.pending_per_requester` | int | `20` |
| `warrants.requests_per_hour` | int | `60` |
| `warrants.default_ttl` | duration | `24h` |
| `warrants.expiring_lead` | duration | `6h` |
| `phones.certificates` | []string | - |
| `phones.keep_out_of_locked_projects` | bool | - |
| `phones.push_hosts` | []string | - |
| `phones.push_contact` | string | - |
| `board.rate_per_session` | int | `60` |
| `board.rate_per_account` | int | `300` |
| `board.rate_window` | duration | `10m` |
| `board.max_text_bytes` | int | `4096` |
| `board.max_typed_bytes` | int | `1024` |
| `board.max_refs` | int | `16` |
| `board.max_pending` | int | `50` |
| `board.max_channel_members` | int | `64` |
| `board.retention` | duration | - |
| `board.conversation_max_messages` | int | `200` |
| `board.conversation_max_bytes` | int | `262144` |

## Annotated example

This is `seamless.yaml.example` from the repository, verbatim.

```yaml
# Seamless configuration example: every key, at its default. Safe to commit --
# it holds no secrets.
#
# `make install` seeds ~/.config/seamless/seamless.yaml from this file when that
# config does not exist yet, and never overwrites it afterwards. So fill in your
# secrets THERE, not here: the installed copy is the live one, and the daemon and
# hooks read it from any directory.
#
# Every key also has a SEAMLESS_* environment override, and env wins over the
# file. Config file search order: $SEAMLESS_CONFIG, ~/.config/seamless/seamless.yaml,
# then, for seamlessd only, ./seamless.yaml (gitignored -- the pre-install
# layout's config). The seam CLI, its hooks and its MCP bridge never read the
# working directory's file: run them with SEAMLESS_CONFIG=$PWD/seamless.yaml.

# HTTP bind address. Change it here and re-run `make install`: this file is the
# single source of truth for the bind, and the Makefile reads the port back out
# of it rather than assuming 8081.
#
# An IPv4 address also listens, on the same port, on its interface's IPv6
# addresses that reach no further, where it has them: ::1 beside 127.0.0.1, a
# unique local address (fc00::/7, such as a tailnet's fd7a:...) beside a
# private or tailnet one, never a global IPv6 address beside a private IPv4
# one. So a dual-stack name is this daemon whichever address a client tries
# first. A wildcard already listens everywhere; doctor's bind row lists the pair.
# env: SEAMLESS_ADDR
addr: "127.0.0.1:8081"

# Data directory: SQLite database + markdown trees (memory/, notes/). A leading
# ~ is expanded to the home directory.
# env: SEAMLESS_DATA_DIR
data_dir: "~/.seamless"

# This install's part in a deployment. `server` (the default) runs the daemon
# here. `client` runs no daemon at all: serve refuses, there is no database and
# no corpus on this machine, and every surface -- the seam CLI, the hooks, the
# MCP registration -- dials server_url instead. A client REQUIRES server_url.
# env: SEAMLESS_ROLE
role: "server"

# The base URL clients dial, as a bare scheme://host[:port] with no path, query
# or fragment. Empty means "derive it from addr", which is what a loopback
# install wants. Set it when the bind address is not the address clients use: a
# wildcard bind, a LAN name, a TLS listener. Naming it also adds its host to the
# Host-header allowlist, which is what arms that guard on a wildcard bind.
# A wildcard host here is refused at load (0.0.0.0, ::, [::0], ...): that
# answers "where do I listen", not "where do I dial", so it belongs in addr
# instead.
# Give no user in it (https://user:password@host): Seamless uses none, the
# HTTP client would send it as Basic auth on every request that carries no
# key, and seamlessd doctor warns. Every message, log line and page shows the
# address without it, and a Server whose server_url names one mints no
# pairing code and prints no one-liner (seamlessd client-config refuses too).
# A client of a peer_auth daemon (see peer_auth below) names its socket here
# instead -- unix:///absolute/path.sock -- and needs no mcp.api_key: the daemon
# identifies the calling OS account by the uid the kernel reports.
# env: SEAMLESS_SERVER_URL
server_url: ""

# EXTRA Host-header values the daemon answers to, beyond the loopback names, a
# concrete bind host, and the host of server_url. Requests arriving under any
# other Host get 421 (the DNS-rebinding guard). Naming even one host turns the
# guard on for a wildcard bind, which otherwise has no allowlist to apply.
# env: SEAMLESS_ALLOWED_HOSTS (comma-separated, e.g. "studio.local,192.168.1.10")
allowed_hosts: []

tls:
  # PEM certificate chain and private key. Both set -> the daemon serves https
  # (TLS 1.2 floor) instead of http, and the console session cookie is marked
  # Secure. One without the other is refused at load: it cannot serve TLS. The
  # certificate's SANs must cover the host of server_url, which is what
  # `seamlessd doctor` checks. A leading ~ is expanded.
  # env: SEAMLESS_TLS_CERT_FILE / SEAMLESS_TLS_KEY_FILE
  cert_file: ""
  key_file: ""
  # CLIENT-side extra root CA: the certificate the `seam` CLI adds to the system
  # trust store when dialing an https server_url, for a private CA or a
  # self-signed server. It is the client half of the pair above -- setting
  # cert_file together with role: client is refused.
  # env: SEAMLESS_TLS_CA_FILE
  ca_file: ""
  # Device pairing has no key of its own: a server that serves other computers
  # (TLS here, an addr beyond loopback, or a server_url naming another host)
  # pairs them, each with a one-time code from the console's Devices page or
  # `seamlessd devices code`. A relay (macOS and Linux clients) presents a
  # client certificate over its own key, so it needs TLS on this listener; a
  # key device (Windows, a container, CI) gets a key of its own. A default
  # loopback install pairs nothing.

mcp:
  # Static bearer key protecting /api/mcp and the console. On a true first run
  # (no config file anywhere) `seamlessd serve` generates one into
  # ~/.config/seamless/seamless.yaml; a file you author yourself needs one set
  # by hand:
  #   openssl rand -hex 32
  # An empty key is reported as a warning by `seamlessd doctor`.
  # env: SEAMLESS_MCP_API_KEY
  api_key: ""

budgets:
  # Hard token budget for the SessionStart briefing.
  # env: SEAMLESS_MAX_BRIEFING_TOKENS
  max_briefing_tokens: 1500
  # Default token budget for a recall search's response (a kind listing, recall
  # kind=<kind> with no query, is bounded by its limit instead).
  # env: SEAMLESS_RECALL_BUDGET_TOKENS
  recall_budget_tokens: 1000
  # Per-field cap (in runes) on captured Interactions transport events (tool-call
  # args/result, hook prompt, session findings). 0 = the default, 20000: what a
  # tool answers is a copy of what Seamless keeps elsewhere, and listing a large
  # plan answers megabytes. -1 = no cap, every field stored in full.
  # env: SEAMLESS_TOOL_EVENT_MAX_CHARS
  tool_event_max_chars: 0

# Briefing injection tunables: what the SessionStart <seam-briefing> auto-injects.
# Defaults reproduce the built-in behavior; every knob is also editable live in
# the console (Settings -> Briefing injection), which stores a runtime override
# in the database that WINS over this file and env until reset. Constraints and
# active-plan rollups are never dropped by these knobs (constraint_max_full only
# shapes how constraints render); a pinned stage is exempt too while its Status
# header marks a live gate.
briefing:
  # Top-ranked constraints rendered as full bullets in the briefing's
  # Constraints section; the rest collapse into one compact "+N more, equally
  # binding" line that still names every one. 0 = no tiering (all full).
  # env: SEAMLESS_BRIEFING_CONSTRAINT_MAX_FULL
  constraint_max_full: 4
  # Top-ranked conventions rendered as full bullets in the budget-competing
  # Conventions section; the rest stay behind the section's count line
  # ("recall kind=convention"). Starred conventions always render full.
  # 0 = no tiering, like constraint_max_full.
  # env: SEAMLESS_BRIEFING_CONVENTION_MAX_FULL
  convention_max_full: 4
  # Drop memory-index lines not updated within this many days. 0 = no filter.
  # env: SEAMLESS_BRIEFING_MEMORY_MAX_AGE_DAYS
  memory_max_age_days: 0
  # Cap on memory-index lines before budget packing. 0 = budget-only.
  # env: SEAMLESS_BRIEFING_MEMORY_MAX_ITEMS
  memory_max_items: 0
  # Recent findings injected. 0 hides the section.
  # env: SEAMLESS_BRIEFING_FINDINGS_COUNT
  findings_count: 3
  # Drop findings older than this many days. 0 = no filter.
  # env: SEAMLESS_BRIEFING_FINDINGS_MAX_AGE_DAYS
  findings_max_age_days: 0
  # Ready-task titles listed in the "Ready tasks" section. 0 hides the section.
  # env: SEAMLESS_BRIEFING_READY_TASKS_SHOWN
  ready_tasks_shown: 3
  # Days a captured, unapproved Claude Code plan earns an "awaiting approval"
  # line. 0 = no age cutoff.
  # env: SEAMLESS_BRIEFING_PENDING_PLAN_MAX_DAYS
  pending_plan_max_days: 7
  # Grace window (days since last update) a stage memory stays pinned when its
  # Status header is missing or not a live gate (open|in_progress|blocked).
  # 0 = pin forever.
  # env: SEAMLESS_BRIEFING_STAGE_UNKNOWN_MAX_AGE_DAYS
  stage_unknown_max_age_days: 7
  # Times budgets.max_briefing_tokens = the absolute truncation ceiling. 0 = 2.
  # env: SEAMLESS_BRIEFING_HARD_CAP_MULTIPLIER
  hard_cap_multiplier: 2
  # A child project inherits its shared parent's active memories.
  # env: SEAMLESS_BRIEFING_INCLUDE_PARENT_MEMORIES
  include_parent_memories: true
  # Recent findings from family-member projects. 0 hides the section.
  # env: SEAMLESS_BRIEFING_SIBLING_FINDINGS_COUNT
  sibling_findings_count: 2
  # Fold family members' memories in as a low-priority "Sibling memories"
  # section (their constraints/stages never cross over). Off by default.
  # env: SEAMLESS_BRIEFING_INCLUDE_SIBLING_MEMORIES
  include_sibling_memories: false
  # Utility's share of the memory-index sort key: (1-w)*recency + w*utility,
  # where utility is the time-decayed demand score from retrieval_stats.
  # 0 = pure recency (legacy). Constraints/stages/favorites stay pinned.
  # env: SEAMLESS_BRIEFING_UTILITY_WEIGHT
  utility_weight: 0.4
  # Gate for the briefing's utility re-ordering: auto = per project once the
  # gardener's readiness latch trips; on = everywhere now; off = never. The
  # bounded recall/prompt-recall utility boosts are always on.
  # env: SEAMLESS_BRIEFING_UTILITY_MODE
  utility_mode: auto

# Optional features. These ship OFF: a fresh installation exposes none of them
# until you turn one on -- here, via env, or live in the console (Settings ->
# Features), which stores a runtime override in the database that WINS over this
# file and env until reset. Turning a feature off hides its console screens, its
# MCP tools, and its agent-facing mentions; it never deletes stored data, and
# re-enabling restores every surface. An installation that already holds research
# data keeps the feature on across the upgrade (a one-time seeded override).
# Momentum and gamification are not here: they are always on. A file that
# still names features.momentum or features.gamification loads, the keys switch
# nothing, and `seamlessd doctor` names them for removal.
features:
  # Research labs and trials: the Labs and Trials console screens, the trials
  # search scope, and the lab_open, trial_record, trial_query MCP tools.
  # env: SEAMLESS_FEATURES_RESEARCH
  research: false
  # Write screening: every agent write to a memory or note is screened for
  # secrets, injection markers, hidden Unicode, long encoded blobs and URLs
  # outside screening.url_allowlist. A suspicious write -- and any change to a
  # constraint, convention, protocol or stage by a session an agent guard
  # marked as having read outside text, and any supersede or delete of a
  # constraint -- is held out of briefings, recall and the gardener until you
  # release it on the console's Held writes screen; injected memories say whether you
  # confirmed them or an agent wrote them. Off, writes land exactly as before.
  # The Home welcome card offers it too. Tunables: the screening block below.
  # env: SEAMLESS_FEATURES_SCREENING
  screening: false
  # Repo locks: locks on a repository's refs (its main branch, or a tag
  # pattern) that agents declare once and hold while they land changes, so
  # landings happen one at a time across machines. The Locks console screen,
  # the locks_list, locks_declare, locks_acquire and locks_release MCP tools,
  # and seam lock. Off, no lock is deleted.
  # env: SEAMLESS_FEATURES_REPO_LOCKS
  repo_locks: false
  # The Diary: a console screen with one entry per day -- what was worked on,
  # which agents did it, and what it took in agent time and model tokens, with
  # short question-and-answer sessions folded away -- and an Open in Diary link
  # on a Sessions day view. The usage ledger and the event log it reads are
  # recorded whether it is on or off, so turning it on shows the history at
  # once. On, it also keeps a live Claude Code session's usage ledger current
  # from its prompts: read after a prompt is answered, at most once every three
  # minutes a conversation. The console's toggle applies without a restart.
  # env: SEAMLESS_FEATURES_DIARY
  diary: false
  # Tool-time rules: a memory may carry triggers, patterns over the Bash
  # commands agents run (frontmatter triggers, or memory_write's and
  # memory_edit's triggers argument, which exists only while this is on).
  # Claude Code's PreToolUse hook matches every Bash and Monitor command
  # against the triggers in the session's scope: a match shows the agent that
  # memory beside the command's result, or refuses the command when the trigger
  # says refuse and you confirmed the memory under write screening (which holds
  # an agent's write that leaves a refuse trigger until you release it, the
  # release confirming it; without screening a refuse only warns). seamlessd
  # install-hooks wires the hook only while this is on, so run it (or let an
  # update run it) after turning it on or off; doctor warns while the two
  # disagree. Off, no trigger is deleted.
  # env: SEAMLESS_FEATURES_TOOL_RULES
  tool_rules: false
  # Message board: the board_post, board_read and board_channel MCP tools and
  # seam board, with which agents' sessions send each other short messages,
  # directly or in channels they join. A message names its sender as the
  # transport and the session the call acts as established it, and is never
  # edited: a correction is a new message that replies to it. The Home welcome
  # card offers it too. Off, the tools are hidden and seam board says so; no
  # message is deleted. It replaced tells: a file that still sets
  # features.tell loads, the key switches nothing, and doctor warns.
  # env: SEAMLESS_FEATURES_MESSAGE_BOARD
  message_board: false
  # Family fences: a family of projects isolated as one unit, with
  # compartments inside it that keep their own fence, and the family-shaped
  # entries of peer_auth.restricted (family, compartments, control, open,
  # open_read, tighten), which reach nothing while this is off. An account whose entry
  # sets tighten gets the family_change MCP tool, with which it confirms its
  # family's pure tightenings, never a release, only while this is on. A fence
  # that exists keeps holding with this off, and turning it off deletes
  # nothing.
  # env: SEAMLESS_FEATURES_FAMILY_FENCES
  family_fences: false
  # Warrants: structured requests an agent files (warrant_request), you sign
  # with a passkey or an external SSH signature, and an executor outside
  # Seamless verifies offline, claims once and carries out (warrant_claim,
  # warrant_receipt). Seamless never executes an action. It needs peer_auth --
  # every requester and executor is an OS account the socket names -- and the
  # warrants block below; with peer_auth off nothing registers. Off, no
  # warrant is deleted.
  # env: SEAMLESS_FEATURES_WARRANTS
  warrants: false
  # Phones: a phone with the Seamless app pairs with this server and opens
  # short sessions on its owner API (/api/owner/v1), and nowhere else: its
  # session token is no key on MCP, the hooks, A2A or the console. A phone
  # makes two keys in its hardware and asks to pair; `seamlessd devices phone`,
  # run in a terminal on this server as the daemon's account, shows it and
  # pairs it after you compared what it shows with the phone's own screen. No
  # passkey and no console button pairs one. Unlike the features above this is
  # no console switch and has no runtime override: this file and the env alone
  # turn it on, and a restart applies it. It needs TLS served by this daemon
  # itself (tls.cert_file and tls.key_file): nothing of a phone's crosses
  # plain http, loopback included, so a proxy that ends TLS must dial this
  # daemon over TLS too (the phones block below). Asked for where it cannot
  # start, it stays off, and `seamlessd doctor`, the console's Settings >
  # Features and one line at startup say why. Off, no phone pairs or opens a
  # session and the owner API does not exist; no phone is deleted. The key is
  # new after v0.14.4 and older releases refuse config keys they do not know,
  # so it is left commented out here.
  # env: SEAMLESS_FEATURES_PHONES
  # phones: false

# The write screens behind features.screening (inert while it is off).
screening:
  # Hosts a URL in a screened write may point at without a verdict; each entry
  # covers its subdomains too. Unset or empty turns the URL screen off. A URL
  # to any other host holds the write for your review.
  # env: SEAMLESS_SCREENING_URL_ALLOWLIST (comma-separated)
  # url_allowlist: [example.com, docs.example.org]
  # The shortest unbroken base64 or hex run that counts as a long encoded blob
  # (hashes, ids and PEM certificate lines stay below the default).
  # env: SEAMLESS_SCREENING_BLOB_MIN_LENGTH
  blob_min_length: 200
  # How often the drift watch compares every memory and note file with the
  # hash Seamless last wrote for it. A file changed or planted outside Seamless
  # stays on disk untouched but is kept out of briefings and prompt recall
  # until you accept it on the Held writes screen. 0 turns the watch off.
  # env: SEAMLESS_SCREENING_DRIFT_INTERVAL
  drift_interval: 5m
  # A file whose existence turns lockdown on (another program can create it
  # during an incident; lockdown only ever narrows what agents receive, and
  # the console cannot lift a lockdown this file holds). Unset: the Held
  # screen's switch is the only way in. A leading ~ expands.
  # env: SEAMLESS_SCREENING_LOCKDOWN_FILE
  # lockdown_file: /path/to/lockdown.flag
  # The Unix socket of a metadata feed's consumer: every event's metadata --
  # kind, time, session, agent process, project (isolated ones as a keyed
  # hash), item kind, sizes and verdict codes, never arguments, results,
  # bodies or prompts -- is spooled and delivered there as NDJSON batches over
  # HTTP. Unset: no feed. A leading ~ expands.
  # env: SEAMLESS_SCREENING_FEED_SOCKET
  # feed_socket: /path/to/consumer/ingest.sock
  # Where the feed spools while its consumer is down (bounded: the oldest
  # events go first, and are counted). Unset: <data_dir>/feed.
  # env: SEAMLESS_SCREENING_FEED_SPOOL
  # feed_spool: /path/to/spool

# Commit records, for an integrity monitor that matches a branch's commits to
# the tracked work that made them. Off by default, and off is exactly the
# previous behavior: no argument offered, nothing recorded, no snapshot.
commits:
  # Offer the commits argument on session_end and tasks_update: the full ids
  # (40 or 64 hex digits) of the commits a session made or a task's work
  # produced, recorded on that session or task.
  # env: SEAMLESS_COMMITS_RECORD
  record: false
  # Where the daemon writes the commit-matching snapshot: one JSON document,
  # replaced whole on every write (mode 0640; its directory must exist),
  # listing the sessions live in the window -- name, repository, start and
  # end -- and the tasks a commit in it may name, each with the commits it
  # recorded. Identifiers and times only. Unset: no snapshot. A leading ~
  # expands.
  # env: SEAMLESS_COMMITS_SNAPSHOT_FILE
  # snapshot_file: /path/to/outbox/snapshot-seamless_feed.json
  # How often the snapshot is rewritten (it is also written at start).
  # env: SEAMLESS_COMMITS_SNAPSHOT_INTERVAL
  snapshot_interval: 5m
  # How far back the snapshot reaches: a commit seen earlier is outside it.
  # env: SEAMLESS_COMMITS_SNAPSHOT_WINDOW
  snapshot_window: 720h

# The observability console. Presentation only: nothing here changes what your
# agents receive -- briefings, MCP tools, hooks, recall, and the gardener are
# identical at every level.
console:
  # How much of the console you see. One of: basic | standard | advanced.
  #   basic    -- the essentials: what your agents remember (Memories, Notes),
  #               what they did (Sessions), cleanup suggestions (Gardener).
  #   standard -- adds following the work: Now, Projects, Plans, Tasks.
  #   advanced -- every screen and knob, including Interactions and Retrieval.
  # Hidden screens stay reachable by URL (they show a banner), so no link ever
  # breaks. The console's own picker (Settings -> Experience, or the welcome
  # card on Home) stores a choice in the database that WINS over this file and
  # env until reset. A fresh installation starts at basic; an installation that
  # already recorded sessions before levels existed starts at advanced (a
  # one-time seeded choice), so an upgrade never hides a screen you were using.
  # env: SEAMLESS_CONSOLE_LEVEL
  level: basic
  # How a browser signs in to the console. One of: key | passkey.
  #   key     -- the default: the static bearer key (mcp.api_key), traded for a
  #              cookie at /console/login. seamlessd console-open does it for you.
  #   passkey -- a passkey you enrolled, in any browser, the server's included,
  #              so no browser needs the key. The key then signs no browser in;
  #              the seam CLI keeps sending it. The passkey belongs to the
  #              relying party under peer_auth.passkeys (or the one derived from
  #              a TLS server_url, else localhost), with or without peer_auth.
  #              To add one, open the address `seamlessd approvers add` prints on
  #              the device that will hold it, then approve the code that page
  #              shows with `seamlessd approvers approve --code <code>` on this
  #              machine (as the daemon's account under peer_auth).
  # Releases up to v0.8.4 refuse the key, so setting it pins this file to a
  # newer one. File only (no env).
  # sign_in: key

# Console search (the full page's fused semantic+lexical retrieval). Agent
# recall is not affected by these knobs.
search:
  # Minimum cosine similarity a semantic-only hit needs to appear in results;
  # hits the keyword leg also matched are exempt. Without a floor the cosine leg
  # is pure nearest-neighbor, so any query -- including nonsense -- fills the
  # page to its limit. 0 disables the floor. Useful values depend on the
  # embedding model; 0.3 suits OpenAI text-embedding-3-*. After changing the
  # provider or model, check it, and gardener.dedup_threshold, against results.
  # env: SEAMLESS_SEARCH_SEMANTIC_FLOOR
  semantic_floor: 0.3

llm:
  # The provider Seamless asks for embeddings, which semantic search and the
  # near-duplicate checks read; it runs no chat model. OpenAI is the default and
  # the first-class provider. One of: openai | fireworks | ollama.
  # env: SEAMLESS_LLM_PROVIDER
  provider: "openai"

  openai:
    # env: SEAMLESS_OPENAI_API_KEY
    api_key: ""
    base_url: "https://api.openai.com/v1"
    embedding_model: "text-embedding-3-large"
    # Native dimensionality of the embedding model. 0 = auto-detect from the
    # first embedding response (the store records dims per row regardless).
    # Maximum: 65536.
    embedding_dims: 3072

  fireworks:
    # Fireworks AI (fireworks.ai): open embedding models, hosted.
    # env: SEAMLESS_FIREWORKS_API_KEY
    api_key: ""
    base_url: "https://api.fireworks.ai/inference/v1"
    # A model id, or a dedicated deployment's path
    # (accounts/<account>/deployments/<deployment>). The default runs on
    # Fireworks's shared service. Seamless sends up to 8,000 characters of an
    # item, so a model that takes 512 tokens refuses the longer ones.
    embedding_model: "fireworks/qwen3-embedding-8b"
    # 0 = the model's own size, which every model accepts. A resizable model
    # (qwen3-embedding-*, nomic-embed-text-v1.5) takes a smaller one, for shorter
    # vectors; any other refuses it. Maximum: 65536.
    embedding_dims: 0

  ollama:
    base_url: "http://127.0.0.1:11434"
    embedding_model: "qwen3-embedding:8b"
    # 0 = auto-detect; maximum 65536.
    embedding_dims: 0

gardener:
  # Background suggestions. On, each pass looks for duplicates, stale memories,
  # finished plans, knowledge gaps and recurring errors and files proposals;
  # nothing changes until a proposal is applied. Off, no background pass
  # proposes anything (an agent's gardener_propose still does).
  # Either way the same schedule runs the upkeep: idle sessions are reaped and
  # their claims returned, old tool events pruned, retrieval stats refreshed and
  # proposals whose memory is gone settled. Safe to leave enabled.
  # env: SEAMLESS_GARDENER_ENABLED
  enabled: true
  # Minutes between gardener passes: the upkeep, then, when enabled, the
  # proposal passes (dedup, staleness, stale-stage, dead-weight, stale-copy,
  # stale-plan, stalled-plan, stale-task, memory-wanted, tool-error,
  # copy-relocate).
  # env: SEAMLESS_GARDENER_INTERVAL_MINUTES
  interval_minutes: 60
  # Cosine similarity at/above which two active memories are proposed for a merge.
  # env: SEAMLESS_GARDENER_DEDUP_THRESHOLD
  dedup_threshold: 0.88
  # Days of no activity (no update, injection, or read) before a memory is
  # proposed for archiving. Constraints and stages are never archived this way
  # (dead stages are handled by stale_stage_days below).
  # env: SEAMLESS_GARDENER_STALENESS_DAYS
  staleness_days: 90
  # Age (days) beyond which transport-level Interactions events (tool.call,
  # tool.repeated, hook.prompt) are pruned, and so are claim notices delivered
  # and lock renewals recorded that long ago. 0 disables the prune. Other domain
  # events and pending notices are never pruned.
  # env: SEAMLESS_TOOL_EVENT_RETENTION_DAYS
  tool_event_retention_days: 30
  # Age (days) beyond which the text that reached an agent is deleted from the
  # event log: a session's or a subagent's briefing, and what a prompt matched.
  # Which memories it held, for which session and when is kept for good, and so
  # are the prompt, and the text of one that was cut short to fit, which alone
  # says what got through. 0, the default, deletes nothing; otherwise at least
  # 30. Settings > Backups in the console shows what each age would save here,
  # and a choice made there wins over this one. An age set here holds from the
  # next start. Commented out here: a release older than this key would refuse
  # it.
  # env: SEAMLESS_GARDENER_INJECTED_TEXT_DAYS
  # injected_text_days: 0
  # Days after which a captured Claude Code plan still in draft/presented is
  # proposed for abandonment (retag plan-status:abandoned). 0 disables the pass.
  # env: SEAMLESS_GARDENER_STALE_PLAN_DAYS
  stale_plan_days: 14
  # Days without an update after which a stage memory that is not a live gate
  # (Status done, missing, or unrecognized) is proposed for archiving.
  # 0 disables the pass.
  # env: SEAMLESS_GARDENER_STALE_STAGE_DAYS
  stale_stage_days: 14
  # Minutes of no activity before an active session that holds no live task
  # claim counts as dead: the reaper expires it and the console stops showing it
  # as live. One knob drives both, so they never drift. Work that goes quiet for
  # longer (a long test run, a wait on CI) keeps its session live by holding a
  # claim, whose lease is at most 4 hours.
  # Must be positive; omit the key to retain the built-in 45m default.
  # env: SEAMLESS_GARDENER_SESSION_IDLE_MINUTES
  session_idle_minutes: 45
  # Whether agents may resolve proposals: gardener_apply's apply, dismiss and
  # hide, and the console's Gardener decisions from an agent's process. Unset
  # means on. false leaves every decision to you, and is final: the console
  # cannot turn it back on (Settings -> Gardener can turn it off, and wins over
  # an unset or true value until you reset it there). Both
  # keys stay commented out here: a release older than them would refuse them.
  # env: SEAMLESS_GARDENER_AGENTS_MAY_APPLY
  # agents_may_apply: true
  # The proposal kinds a pass applies by itself the moment it raises one,
  # recorded as applied automatically and undoable from the console. Only
  # memory_wanted, tool_error, abandon_plan and ship_plan may be named; any other
  # kind is refused at load. Empty (the default) applies nothing by itself. The
  # console's choice wins over this until you reset it there.
  # env: SEAMLESS_GARDENER_AUTO_APPLY (comma-separated)
  # auto_apply: [memory_wanted, tool_error]
  # The work record's passes, shown at their defaults; 0 disables one. Both
  # keys stay commented out here: a release older than them would refuse them.
  # Days an open, ready step (no unfinished blocker, no open gate, not starred)
  # goes untouched before it is proposed for settling: dropped, or done when
  # commits recorded on the task or a mapped repo's history name it.
  # env: SEAMLESS_GARDENER_STALE_TASK_DAYS
  # stale_task_days: 60
  # Days a composed plan goes with nothing moving before it is proposed for
  # settling: a stalled plan (open steps, none claimed, none waiting on people)
  # has its open steps dropped, an empty one (a plan note and no steps) has its
  # note marked abandoned. Captured plans are stale_plan_days' business.
  # env: SEAMLESS_GARDENER_STALLED_PLAN_DAYS
  # stalled_plan_days: 30

capture:
  # Destination ports the capture_url tool may dial, enforced in the dialer on
  # the initial URL and on every redirect hop (alongside the private-IP and
  # scheme guards). This is an SSRF control: widen it only for a host you trust,
  # and never to reach anything on your own network. An empty list or a missing
  # key means the 80/443 default -- it does NOT mean "any port". Ports outside
  # 1-65535 are rejected at startup.
  # env: SEAMLESS_CAPTURE_ALLOWED_PORTS (comma-separated, e.g. "80,443,8080")
  allowed_ports: [80, 443]

plan_capture:
  # Capture Claude Code plan-mode activity via the PostToolUse/SubagentStop/
  # PermissionRequest hooks: plan-file saves upsert cc-plan notes, planning
  # subagents cache as cc-agent notes, approval flips the plan note's status.
  # env: SEAMLESS_PLAN_CAPTURE_ENABLED
  enabled: true
  # Create an "Implement plan: ..." tracking task when a plan is approved.
  # env: SEAMLESS_PLAN_CAPTURE_AUTO_TASK
  auto_task: true
  # On a session's first captured plan iteration, return related prior plans and
  # memories to the planning agent as additionalContext.
  # env: SEAMLESS_PLAN_CAPTURE_INJECT_RELATED
  inject_related: true

# Update check and automatic updates. The daemon asks GitHub's releases API
# whether a newer Seamless release exists -- one anonymous request that carries
# no identifiers -- and tells you when one does. auto, max_defer and min_age
# decide whether and when it also installs one by itself, which only an install
# the curl or PowerShell installer made ever does -- and a peer_auth system
# daemon whose account owns its binary directory (docs: guides/peer-auth,
# Updates). Homebrew, builds from source, client machines and layouts the
# daemon cannot vouch for are only told.
# Set auto, max_defer and min_age here, not in the daemon's environment: any
# SEAMLESS_* variable besides SEAMLESS_CONFIG there makes the install
# notify-only, so their env variables below can turn automatic updates off but
# never on.
update:
  # Unset (the default) means on for release builds and off for builds from
  # source. false means zero update traffic: no request to GitHub at all, and so
  # no automatic update either. The key is left commented out because seamlessd
  # releases before v0.7.0 reject config keys they do not know, so setting it
  # pins this file to v0.7.0 or newer.
  # env: SEAMLESS_UPDATE_CHECK
  # check: false
  # Time between checks, as a Go duration (6h, 90m, 1h30m) from 1h to 720h. A
  # bare number is refused rather than guessed at: write 6h, not 6.
  # env: SEAMLESS_UPDATE_CHECK_INTERVAL
  check_interval: 6h
  # Whether the daemon installs a newer release by itself. Unset (the default)
  # means on. false keeps the check and its notices and leaves installing to you
  # (seamlessd update); a false here or in the environment is final, and the
  # console cannot turn it back on. Commented out for the same reason as check.
  # env: SEAMLESS_UPDATE_AUTO
  # auto: false
  # How long a pending automatic update waits for a quiet daemon -- no live
  # agent session, no request in flight -- before it takes the next lull in
  # requests instead. A Go duration from 1m to 720h.
  # env: SEAMLESS_UPDATE_MAX_DEFER
  max_defer: 24h
  # How long a release must have been out before an automatic update takes it,
  # so a bad one can be pulled first. A Go duration from 0 (no wait) to 720h.
  # Installing by hand (seamlessd update) does not wait.
  # env: SEAMLESS_UPDATE_MIN_AGE
  min_age: 24h
  # Pin the keys a release must be signed with: the path of an OpenSSH
  # allowed_signers file, such as a copy of the repository's release_signers.
  # With it set, the updater installs a release -- by itself or by hand, and
  # the release it would roll back to -- only when the release's
  # checksums.txt.sshsig verifies against a key the file lists, in the
  # namespace seamless-release; otherwise it refuses and says why. Unset (the
  # default) pins nothing. An absolute path (a leading ~ expands). Under
  # peer_auth the file must be root's, through directories only root can
  # write, so that not even the daemon's account can change it. Releases up to
  # v0.8.3 reject the key, so setting it pins this file to a newer one.
  # env: SEAMLESS_UPDATE_RELEASE_SIGNERS
  # release_signers: /opt/seamless/etc/release_signers

# Scheduled backups. On a schedule, the daemon archives the whole instance --
# the database, every memory and note, and a list of what each project holds
# -- into one folder, and keeps the newest few. A run is skipped when nothing
# changed since the last backup, or when the disk lacks room for it. Set this
# in the console instead (Settings -> Backups): it also lists the backups in
# the folder and restores one, and what it saves wins over this file and env
# until you reset it there.
# The block is new after v0.8.1 and releases before it refuse config keys they
# do not know, so it is left commented out here: setting any of it pins this
# file to a release that knows it.
# backup:
#   # Unset (the default) means on for release builds and off for builds from
#   # source. false turns scheduled backups off; true turns them on for a
#   # build from source too.
#   # env: SEAMLESS_BACKUP_AUTO
#   auto: false
#   # Time between scheduled backups, as a Go duration from 1h to 720h.
#   # env: SEAMLESS_BACKUP_EVERY
#   every: 24h
#   # How many automatic backups to keep, from 1 to 100. Older automatic ones
#   # are deleted after the next one is written. Backups you make yourself,
#   # the safety backup taken before a restore and the updater's pre-update
#   # backups are never deleted automatically.
#   # env: SEAMLESS_BACKUP_KEEP
#   keep: 7
#   # The folder backups go to: an absolute path (a leading ~ expands), such as
#   # a synced folder or an external disk. Unset: <data_dir>/backups. The
#   # safety backup taken before a restore always stays in <data_dir>/backups.
#   # env: SEAMLESS_BACKUP_DIR
#   dir: ""

# Peer-user authentication: a Unix socket whose callers the daemon identifies by
# the uid the kernel reports (never by anything the client sends), and the
# projects locked behind the owner's approval. Off by default, and off is
# exactly the behavior of every earlier release. On:
#   - the TCP bearer key is the owner account: it reaches every project that is
#     not locked, and so does the owner on the socket;
#   - a locked project is closed to every owner request -- its name shows, its
#     content does not, writes are refused -- unless the request rides a socket
#     connection whose process holds a lease the owner approved; the TCP bearer
#     key never holds one;
#   - an account under restricted reaches the open projects that are not locked
#     (or the narrower set its entry names) and reads -- never writes -- the
#     global scope; any other uid on the socket is refused (403);
#   - the console is the owner's alone, and shows a locked project by name and
#     counts only until it is unlocked in that browser;
#   - the daemon reads no agent files (transcripts, plan files): seam hook reads
#     them and sends the findings, token totals, model, plan and subagent
#     captures, from clients whose server_url is the socket.
# serve refuses to start unless the boundary would hold on disk too: the daemon
# runs as its own account (not the owner, not root), data_dir is that account's
# and 0700, the socket's directory and every directory above the data, the
# config file and the seamlessd binary are writable by nobody but root and the
# daemon's account, every named project exists, and every locked project is
# confidential or sealed. `seamlessd doctor`, run as the daemon's account,
# reports each of those. See the peer_auth guide in the docs for the deployment
# and the cutover from an existing install.
# The block is new after v0.7.4 and releases before it refuse config keys they
# do not know, so it is left commented out here.
# peer_auth:
#   # env: SEAMLESS_PEER_AUTH_ENABLED
#   enabled: false
#   # The OS account (user name or numeric uid) the TCP bearer key stands for.
#   # env: SEAMLESS_PEER_AUTH_OWNER
#   owner: ""
#   socket:
#     # Absolute path. Its directory may be searchable by the accounts that
#     # connect, and writable by nobody but the daemon's account or root. Not
#     # inside data_dir, which is 0700.
#     # env: SEAMLESS_PEER_AUTH_SOCKET_PATH
#     path: ""
#     # Octal permission bits. Connecting needs write permission on the socket;
#     # the kernel still names every peer, so 0666 lets every local account
#     # knock and refuses the unconfigured ones. Empty means 0666.
#     # env: SEAMLESS_PEER_AUTH_SOCKET_MODE
#     mode: "0666"
#     # Optional group (name or gid) to hand the socket to, with a mode such as
#     # 0660 to let only that group's members connect at all.
#     # env: SEAMLESS_PEER_AUTH_SOCKET_GROUP
#     group: ""
#   # Force-locked projects: locks only this file can remove. The console can
#   # set and remove locks of its own with a passkey, but never one listed here.
#   # Each locked project is closed to every owner request -- its name shows,
#   # its content does not, writes are refused -- unless the request rides a
#   # socket connection whose process holds a lease the owner approved; the TCP
#   # bearer key never holds one. The lock is not the sealed isolation state: a
#   # locked project is normally confidential. File only (no env). The earlier
#   # name, locked, still loads.
#   force_locked: []
#   # Caps every lease the owner approves on a locked project, and every grant
#   # to an agent tab (grantable, below), "until this session ends" included.
#   # At most 24h; unset means 10h. File only (no env).
#   max_lease: 10h
#   # The WebAuthn relying party of the owner's approver passkeys (seamlessd
#   # approvers). Unset: on a TLS install whose server_url names a host, rp_id
#   # is that host and the origin its https address; otherwise rp_id localhost
#   # and the console's own address on localhost. rp_id is a host name, never
#   # an IP; each origin is https, or http on localhost, on rp_id or a
#   # subdomain. Changing rp_id (or the server_url it came from) later strands
#   # every passkey enrolled under the old one. File only (no env).
#   passkeys:
#     rp_id: ""
#     origins: []
#   # Restricted local accounts (user names or numeric uids): a second OS
#   # account whose agents work beside the owner's. It connects over the socket
#   # only (the kernel names it; it never holds the bearer key), reads and
#   # writes every open project that is not locked, and reads the global scope.
#   # It cannot create projects, files no access requests and holds no leases.
#   # Its writes are labeled with its name, and a constraint, convention,
#   # protocol or stage it writes is a proposal until you promote it. Refused
#   # while peer_auth is disabled, and for the owner. File only (no env).
#   # An entry may instead shape the account's reach (an earlier release than
#   # the one that added this refuses the form at load):
#   #   - account: _example_agent
#   #     exclude: [example-vault]   # every open, unlocked project but these
#   #   - account: _example_desk
#   #     only: [example-desk]       # only these: open projects, or one
#   #                                # confidential or sealed project alone
#   # exclude and only never appear together. An exclude naming a project that
#   # does not exist disables that entry (serve still starts; doctor names it).
#   # With features.family_fences on, an entry may name a fenced family:
#   #   - account: _example_worker
#   #     family: example-co              # its plain members that are not locked
#   #     compartments: [example-co-vault] # and these compartments of it
#   #     open: [example-tracker]          # and these open projects outside it
#   #     exclude: [example-co-docs]       # but never these
#   #   - account: _example_hub
#   #     family: example-co
#   #     grantable: [example-co-vault]    # reached only by your grant to one agent
#   #                                      # tab (a passkey or seam approve), until
#   #                                      # that tab's session ends or max_lease; it
#   #                                      # then writes nowhere. Needs family; never
#   #                                      # a project compartments, open or
#   #                                      # open_read names, and never a sealed one
#   #     converse: [example-co-safe]      # a board conversation you open each time
#   #                                      # (a passkey or seam approve), with a
#   #                                      # session of yours there, at most 2h, no
#   #                                      # release, and nothing else of it; the tab
#   #                                      # that talked stays confined to it. Needs
#   #                                      # family; never a project another list
#   #                                      # names, control and grantable included
#   #   - account: _example_dispatch
#   #     family: example-co
#   #     control: [example-co-vault]      # task metadata only, never content
#   #     open_read: [example-tracker]     # open projects it reads, never writes
#   #     tighten: true                    # confirms the family's pure tightenings
#   #     board_direct: true               # its sessions and any account's name
#   #                                      # each other on the message board in
#   #                                      # the family's plain members
#   # compartments, control, open, open_read, grantable, converse, tighten and
#   # board_direct need family; family and open_read never appear with only; no
#   # project is under both compartments and control, nor under open_read and
#   # any of open, compartments, control and grantable, nor under converse and
#   # any other list. Each agent tree writes only where
#   # everything it read is cleared to go; an open_read project takes no write,
#   # session or message of the account's, a standing flow's included.
#   restricted: []
#   # Paired relays whose requests are judged as this socket's: each relay's
#   # name (as the Devices page shows it) to your uid on that computer
#   # (owner_uid, never 0), and optionally its restricted accounts there
#   # (restricted: {<account name>: <uid there>}, labeled <name>@<relay>).
#   # An account there may instead shape its reach as an entry of restricted
#   # does (an earlier release than the one that added this refuses the form
#   # at load):
#   #   example-laptop:
#   #     owner_uid: 501
#   #     restricted:
#   #       _example_agent: 502
#   #       _example_desk: {uid: 503, only: [example-desk]}
#   # Any other uid there is refused, and so is every request of a relay not
#   # listed. Refused while peer_auth is disabled. File only (no env).
#   relays: {}
#   # users is retired: a non-empty users map is refused at load, even while the
#   # block is disabled. List those projects under force_locked and remove users (the
#   # peer_auth guide has the steps).

# Project isolation beyond each project's own state (open, confidential or
# sealed, set on the console's project Overview or with seam project
# isolation). Off by default, and off is exactly the previous behavior.
#   requests: the fence judges the agent's conversation (its client session;
#   under peer_auth its process tree) instead of the session it is bound to,
#   and a call refused at a confidential or sealed project's fence files a
#   request the owner may approve: from an open project a move into the project
#   for good, between confidential projects a grant (read-only, or read and
#   write as the owner chooses), into a sealed project a move. Once a
#   conversation holds a fenced project's content it writes only where the
#   owner's approvals let that content go, never into an open project or the
#   global scope. Without peer_auth the approval is advisory: seam approve and
#   the console's Approve commit it with the bearer key, and Approve in the
#   agent's in-session dialog decides it too, so any process holding the key
#   can approve. Under peer_auth it takes the same proofs as a locked project's
#   lease.
# The block is new after v0.7.4 and releases before it refuse config keys they
# do not know, so it is left commented out here.
# isolation:
#   # env: SEAMLESS_ISOLATION_REQUESTS
#   requests: false

# Warrants (features.warrants, under peer_auth): who may file warrants, the
# executors that carry them out, and which actions run unsigned. Every
# principal is an OS account the peer_auth socket names, so requesters,
# executors and tiers are refused while peer_auth is disabled. Seamless
# records warrants, renders them for your signature and stores the proofs;
# an executor verifies each one offline against keys it pinned (seam warrant
# verify, and the "Verify a warrant" guide). File only (no env). The block is
# new in this release and older releases refuse config keys they do not know,
# so it is left commented out here.
# warrants:
#   # Each requester: restricted account (peer_auth.restricted), owner, or
#   # <account>@<relay> of a relay's restricted account; the catalogs it may
#   # use, and optionally the only actions (catalog/action) it may ask for.
#   requesters:
#     - account: _example_dispatcher
#       catalogs: [example-code-host]
#       actions: [example-code-host/create_change]
#   # Each executor: its own OS account, listed nowhere else (never the owner,
#   # a restricted account or a requester); its name, the audience its
#   # warrants carry; the catalogs it declares; the projects (or family
#   # labels) whose conversations' requests it may see before a signature,
#   # and run unsigned when automatic; and, optionally, the projects whose
#   # tasks it reads as metadata only (status, kind, open gate, dependencies,
#   # approval; never a title or body), for a broker that checks readiness.
#   executors:
#     - account: _example_executor
#       name: example-code-host
#       catalogs: [example-code-host]
#       cleared_for: []
#       control: []
#     # A guard (optional file_tasks): it files the task a warrant it claimed
#     # asks for (tasks_file), from the warrant's own params, byte for byte,
#     # into the projects it lists, each open, unlocked and in no fenced
#     # family at the request. See the warrants guide, "Filing tasks for a
#     # requester".
#     - account: _example_guard
#       name: guard
#       catalogs: [outward]
#       cleared_for: ["family:example-co"]
#       file_tasks:
#         actions: [outward/file_task]   # its own catalogs' actions
#         into: [example-tracker]        # project slugs, never global
#         proposed: []                   # of into: filed tasks wait for approval
#         under: ""                      # optional scope catalog/action
#         label: example-co guard        # one line, at most 40 characters
#         max_body_bytes: 16384          # at most 65536
#   # Per catalog/action: automatic (no proof; only where the executor's
#   # catalog lists automatic), signed (any proof the catalog accepts),
#   # passkey or sshsig (only that proof). Absent, an action is signed.
#   tiers:
#     example-code-host/create_change: automatic
#   # Per catalog/action, about how long its executor's prechecks take, for
#   # those that take longer than the 20 seconds a warrant's page waits for
#   # fresh ones: the page then says so and keeps listening, instead of saying
#   # that no answer came (10s to 10m). Newer than the rest of this block: a
#   # release without it refuses the key.
#   slow_prechecks:
#     example-code-host/release: 1m
#   # An allowed_signers file: with it, an SSHSIG proof is checked against it
#   # (namespace seamless-warrant, flags 0x05) before it is stored.
#   ssh_signers: ""
#   max_batch: 20
#   pending_per_requester: 20
#   requests_per_hour: 60
#   default_ttl: 24h
#   expiring_lead: 6h

# The message board's limits and retention (features.message_board). The
# limits apply to every post while the board is on; each refused post is
# recorded as a board.refused event with its reason. Every key is shown at its
# default. The block is new in this release and older releases refuse config
# keys they do not know, so it is left commented out here.
# board:
#   # Posts one sender session may make within rate_window (a channel post
#   # counts once, whatever its members).
#   # env: SEAMLESS_BOARD_RATE_PER_SESSION
#   rate_per_session: 60
#   # Posts one principal may make within rate_window: a restricted account's
#   # sessions together, or every session of your own account together.
#   # env: SEAMLESS_BOARD_RATE_PER_ACCOUNT
#   rate_per_account: 300
#   # The window both rates count in, from 1m to 24h.
#   # env: SEAMLESS_BOARD_RATE_WINDOW
#   rate_window: 10m
#   # The most bytes a text message holds (at most 16384).
#   # env: SEAMLESS_BOARD_MAX_TEXT_BYTES
#   max_text_bytes: 4096
#   # The most bytes a typed message's canonical form holds (at most 1024).
#   # env: SEAMLESS_BOARD_MAX_TYPED_BYTES
#   max_typed_bytes: 1024
#   # The most task and note ids one message points at (at most 16).
#   # env: SEAMLESS_BOARD_MAX_REFS
#   max_refs: 16
#   # The most messages that may wait for one session: a direct post past it
#   # is refused, and a channel post skips that member, which is told once
#   # how many posts it missed.
#   # env: SEAMLESS_BOARD_MAX_PENDING
#   max_pending: 50
#   # The most members a channel holds: a join past it is refused.
#   # env: SEAMLESS_BOARD_MAX_CHANNEL_MEMBERS
#   max_channel_members: 64
#   # How long a message is kept: the gardener's upkeep deletes older ones
#   # that wait for nobody, whether or not the board is on. 0 keeps every
#   # message; otherwise at least 24h.
#   # env: SEAMLESS_BOARD_RETENTION
#   retention: 0
#   # A board conversation (under peer_auth: two named sessions on two sides
#   # of a fence, opened by the owner alone) carries at most this many
#   # messages, both ways together (at most 100000).
#   # env: SEAMLESS_BOARD_CONVERSATION_MAX_MESSAGES
#   conversation_max_messages: 200
#   # ...and at most this many bytes of messages in all (at most 67108864).
#   # Each message is held to max_text_bytes too.
#   # env: SEAMLESS_BOARD_CONVERSATION_MAX_BYTES
#   conversation_max_bytes: 262144

# Paired phones (features.phones: off by default, and turned on in this file
# or the environment only). Every key of this block is read from the file
# alone, once, when the daemon starts: none has an environment override and
# the console changes none. The block is new after v0.14.4 and older
# releases refuse config keys they do not know, so it is left commented out
# here.
# phones:
#   # The server certificates a phone may see. A phone checks the server's
#   # certificate itself: it signs the SHA-256 fingerprint of the certificate it
#   # saw into its pairing and into every session it opens, and the server
#   # compares that with the certificate it serves. The certificate this
#   # daemon's own listener serves is always accepted. Where TLS ends somewhere
#   # else, at a proxy in front of the daemon, a phone sees the proxy's
#   # certificate, which the daemon cannot know: list it here, as 64 hex digits
#   # or as `openssl x509 -noout -fingerprint -sha256` prints it. The first one
#   # is the one the pairing text on the Devices page and `seamlessd devices
#   # phone` name, so list the certificate phones see now first and, before a
#   # renewal, the next one after it; at most 8.
#   certificates: []
#   # Keep every paired phone away from locked projects. With true, no phone
#   # approves anything that opens one (a lock's access request or its
#   # refresh, and a read grant, a tab request or a move whose target is
#   # locked) and no phone unlocks one to read it: those stay with a passkey,
#   # the Touch ID key and the terminal. A phone decides nothing about
#   # an item of a locked project then, a denial included, and still decides
#   # everything else. It means something only under peer_auth, where projects
#   # are locked.
#   keep_out_of_locked_projects: false
#   # The first version of the phone app registers for no push, so the two keys
#   # below change nothing yet.
#   #
#   # The push servers a phone may be woken through, and no other is used. Empty,
#   # the default, allows none: no push leaves this server. A push server of your
#   # own (UnifiedPush) keeps wake-ups on your network; a public one, Google's
#   # (fcm.googleapis.com) included, works only when it is listed. An entry is one
#   # host, by its name or its address, with ":port" when that is not 443: no
#   # patterns and no ranges.
#   push_hosts: []   # ["push.example.lan", "push.example.lan:8443"]
#   # What every push tells the push service of you: a mailto: or https: address.
#   # Empty tells it nothing; set it only if your push service refuses a push
#   # without one.
#   push_contact: ""
```
