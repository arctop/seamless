# Security and privacy

> What Seamless protects and from whom - what a fresh install does, what can leave your computer, the five layers you can add, and the limits, stated plainly.

Seamless holds what your agents learn about your work: its rules, its
decisions, sometimes the names of its clients. This page is the map of how that
is protected. It covers what a fresh install does, what can leave your
computer, the five layers you can add when the work calls for them, and what
none of them cover. Each layer has a guide of its own; this page says what each
one is for and links there.

## What Seamless defends against {#threat-model}

An agent is capable and usually well behaved, and it can still be tricked. A
web page, an issue, an email or a file it reads can carry instructions, and an
agent that follows them acts with everything it can reach. Seamless is built
around that case. Each layer narrows what a tricked agent can read, what it can
plant for the sessions that come after it, and what it can open without you.

The other risks are the usual ones for software that runs on your computer: a
program elsewhere on your network, another account on the same computer, a
release that is not what it claims to be, lost data, and, once you pair one, a
[stolen phone](#phone).

## A fresh install {#fresh-install}

A **Standalone** install, the installer's default, starts like this:

- **It answers this computer only.** The daemon listens on `127.0.0.1:8081`,
  and a request naming any host it does not serve gets `421`, which closes DNS
  rebinding.
- **A key guards it.** The first run writes a random 32-byte key into
  `~/.config/seamless/seamless.yaml` with `0600` permissions. The agent
  registrations read it from there when they connect; none copies it into the
  agent's own config ([how](https://thereisnospoon.org/docs/install/#security-posture)). The console signs in
  with it, or with a [passkey](https://thereisnospoon.org/docs/reference/console/#sign-in-with-a-passkey) once
  you switch to passkey sign-in.
- **Your knowledge is files on your disk.** Memories and notes are markdown
  under `~/.seamless`, and sessions, tasks and events live in a SQLite file
  beside them. There is no Seamless account and no hosted service.
- **It backs itself up.** A release install takes a backup every day and keeps
  the last seven, in `~/.seamless/backups`. A restore can be undone
  ([backups](https://thereisnospoon.org/docs/guides/data/)).
- **Updates prove where they came from** before they install
  ([below](#releases-and-updates)).

Every project starts `open`, and the five layers below start off.

## What leaves your computer {#outbound}

Seamless sends no usage data. On its own it makes one kind of request: a
release build asks GitHub's release list for new versions every six hours. The
request is anonymous: it carries no version, token, host or install id. An
install the installer made then downloads the updates it installs, also from
GitHub. `update.check: false` turns all of that off.

Everything else is something you set up or an agent asked for:

- **An embeddings provider, once you set one up.** Seamless calls one kind of
  model, an embedding model, which turns text into numbers for search by
  meaning. It runs no chat model. With an OpenAI key set, this is what goes to
  OpenAI, or to the server `llm.openai.base_url` names; with
  [Fireworks](https://thereisnospoon.org/docs/reference/configuration/#embeddings) chosen instead, to Fireworks
  AI, or to the server `llm.fireworks.base_url` names:
  - the name, description and body of each memory and note, when it is
    written, changed or re-embedded, up to its first 8,000 characters. This
    covers every project, fenced and locked ones included;
  - what is searched for: each `recall` query, each search on the console's
    Search page, and the title of a plan Claude Code saves in plan mode. With
    [research labs](https://thereisnospoon.org/docs/guides/research-trials/#prior-work) on, also a lab's name
    and goal each time it is opened, and what an agent says it is about to try,
    since both look for prior work;
  - the name and description of each new memory, to look for one that already
    says it. With [write screening](#screening) on, a memory whose text the
    screens hold is not looked up, and nothing of it is sent before you release
    it;
  - one fixed test phrase, each time `seamlessd doctor` runs.

  Session findings, tasks and events are never sent. [Ollama](https://thereisnospoon.org/docs/reference/configuration/)
  gets the same texts and keeps them on your computer, unless
  `llm.ollama.base_url` names another one. The texts go to the address you set
  and nowhere else: a redirect is not followed, and `seamlessd doctor` names
  the setting to correct. With no provider, or with embeddings switched off on
  the console, nothing is sent and search is by words alone.
- **`capture_url`** fetches only the URLs an agent asks for, on ports 80 and
  443 unless `capture.allowed_ports` says otherwise, and refuses private,
  loopback and link-local addresses.
- **Your own computers.** A networked Client talks to your Server. A Client
  that follows its Server's release, and a relay that updates itself, download
  that release from GitHub. Setting up a Server under its Tailscale name asks
  Tailscale for the certificate.
- **The Touch ID approver**, if you choose to install it: the app comes from
  GitHub, and so do its updates.
- **A push service, once a paired phone registers for one**
  ([below](#push)): Google's, or the UnifiedPush server you chose. Your server
  sends it a wake when something begins to wait on you: encrypted for that
  phone, always of one length, with no project, title or agent in it. With no
  phone registered, nothing is sent, and the first version of the phone app
  registers for none.

The console adds nothing to this list. The daemon serves it whole: its pages,
stylesheet, scripts and typefaces name no other host, and an image in text an
agent wrote is shown as a link, fetched only if you click it.

Every answer of the console also says so to the browser, in a
`Content-Security-Policy` header: a page may run only the console's own script
files (no script written into a page, no `eval`), use only its own stylesheet,
typefaces and images, and send requests and forms only to the console itself.
The console draws text that agents wrote in the same place where you approve
access, warrants and devices. Its sanitizer keeps that text from becoming
markup that runs, and the policy is the second line behind it: a script that
got through is not one of the console's files, so the browser does not run it.

For one release the policy **reports only**: it is sent as
`Content-Security-Policy-Report-Only`, so the browser writes what it would
have refused into its own console (the developer tools) and refuses nothing.
No report is sent anywhere, not even to Seamless. Three rules are enforced
already, because they forbid things the console has none of: nothing may show
the console in a frame, and a page may hold no `<base>` and no plugin content.
The release after enforces the whole policy. If your browser's console shows
a Content-Security-Policy report on a Seamless page, with no browser extension
at work on it, that is a bug worth [reporting](#report).

### What a push gives away {#push}

The first version of the phone app uses no push: it looks at your server
[every 15 minutes](https://thereisnospoon.org/docs/guides/your-phone/#notifications) instead. This is what holds
for a phone that registers for one.

A push only wakes the phone. It says that something of one kind (an access
request, a gate) began to wait, and when the push was sent; the phone then asks
your server.

- **The push service learns** that this phone was woken, when, how often, from
  which address and under which key, and it can tie your server's address to
  the phone's account. Pushes follow the moments things begin to wait, so it can
  learn when your agents work. It learns nothing of what waits: the message is
  encrypted for the phone, and every message has the same length.
- **The phone learns** a kind, an id and a time, for an item in a
  [locked project](#locked) it has not opened too: that something of this kind
  began to wait at this time. Never which project, and never its content.
- **Where a push may go** is your list alone: the push servers you name, one by
  one, in the config file (`phones.push_hosts`). It is empty by default, so no
  push leaves your server until you name one, and Google's push host needs an
  entry like any other. A phone that names another host is refused, and the list
  is asked again at every push. No redirect is followed, no proxy is used, and
  what the push service answers is not read beyond its status.
- **When a phone names a new address**, the event log says so
  (`access.phone_push`): which phone, and the host its pushes go to from then on.

One phone gets at most one push in ten seconds, whatever begins to wait.

Two things are outside Seamless's reach: what it puts in an agent's context
travels to that agent's model provider with the rest of the conversation, and
the agent's own client keeps its transcripts. Where text needs judgment - a
summary, a cleanup of old memories - that agent does the work, not Seamless.

## The five layers {#layers}

The console's [Privacy](https://thereisnospoon.org/docs/reference/console/#privacy) screen draws these for
your own server: which are on, which wait on an earlier one, and how far a
compromised agent gets in each arrangement.

```text
From a fresh install inward
1 · Project fences open · confidential · sealed Keep one project's knowledge away from agents working anywhere else.
2 · Write screening held writes · provenance marks · quarantine Keep planted instructions and leaked secrets out of what agents read.
3 · Seamless in its own account peer_auth Move the data out of your agents' reach, and let the kernel name every caller.
4 · Locked projects Touch ID · passkey · seam approve A locked project opens only for an agent you approve, for as long as you choose.
5 · Restricted agent accounts peer_auth.restricted Agents run as an account of their own and reach only what you open to it.
Layers 1 and 2 work in any install, on every OS. Layers 3 to 5 build on each other and run on macOS and Linux.
```

### 1. Project fences {#fences}

A project is `open` by default and shares the way a personal knowledge base
should. Make it `confidential` and nothing in it reaches an agent working in
another project, whether through briefings, recall, tool reads, family
surfaces or the gardener. Make it `sealed` and nothing outside reaches in
either: global memories and family stop at its edge. A refusal never echoes
the content it protects.

With access requests on, an agent that needs a fenced project asks, and you
approve a read-only or read-and-write grant, or a move of the whole
conversation into the project. What a conversation writes after reading fenced
content carries a provenance stamp
([project isolation](https://thereisnospoon.org/docs/concepts/project-isolation/)).

A fence binds what Seamless serves. Until layer 3 it does not stop an agent
that reads `~/.seamless` directly, and it trusts the session an agent says it
belongs to.

### 2. Write screening {#screening}

Briefings and recall make the shared memory the most leveraged place to plant
a prompt injection: a poisoned constraint reaches every session until someone
notices. Write screening checks every agent write to a memory or note, on your
computer, for secrets, instructions aimed at agents, hidden text and
characters, long encoded blobs and links outside an allowlist.

- A write that fails waits on the console's **Held writes** screen until you release
  or discard it, and the agent is told not to rephrase its way past the hold.
- A supersede or delete of a constraint is always held, and so is a change to
  a rule from a session that read outside text.
- Injected memories say whether you confirmed them or an agent wrote them.
- A memory or note file changed on disk by anything but Seamless is
  quarantined until you accept it, and a lockdown switch narrows briefings to
  what you confirmed.

It is off by default, and the getting-started lines on the console's Home end by
offering it ([write screening](https://thereisnospoon.org/docs/guides/write-screening/)). The screens are
heuristics: they catch the known shapes of an attack and surface the rest for
review.

### 3. Seamless in its own account {#own-account}

Out of the box Seamless runs as you, so any program of yours can read its
files and its key. `peer_auth` moves it into an operating-system account of its
own with a `0700` data directory, and serves agents on a Unix socket where the
kernel reports each caller's account. Your agents reach Seamless through that
socket, and its data directory is out of their reach. The daemon refuses to start
if another account could rewrite its data, its socket's directory, its config
or its binary ([peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/)).

### 4. Locked projects {#locked}

Under `peer_auth` you can lock a project. A locked project is closed to every
agent, its own included, until you approve one:

- in a terminal of your own, with `seam approve` and your password;
- in the console, with a passkey;
- with Touch ID, through the optional Seamless Approve app on a Mac with Apple
  silicon.

An approval is a lease on that agent's process tree, as the kernel reports it,
for the session, an hour or four hours, capped at ten hours unless you
change the cap. The Touch ID prompt is built from the daemon's facts, never
from the agent's own words, so a request cannot dress itself up as something
else ([locked projects](https://thereisnospoon.org/docs/guides/peer-auth/)).

### 5. Restricted agent accounts {#restricted}

Run unattended agents as an operating-system account of their own and list it
under `peer_auth.restricted`. That account reaches the open, unlocked projects,
or only the ones you name. It reads global memories without writing them,
cannot create projects or ask for access, and its changes to binding rules wait
for you on the Held writes screen
([restricted local accounts](https://thereisnospoon.org/docs/guides/peer-auth/#restricted-local-accounts)).

## Your other computers {#networked}

Networked mode shares one daemon across your computers with no service in
between ([networked Seamless](https://thereisnospoon.org/docs/concepts/networked/)):

- The **Server** gets a name and a certificate at setup and serves https, TLS
  1.2 or later.
- A **Client** checks the Server's certificate fingerprint, then pairs with a
  one-time code: 80 bits, ten minutes, used once, stored hashed. Pairing over
  plain http is refused.
- On macOS and Linux the Client runs a **relay** that pins the Server's exact
  certificate, holds a client certificate of its own, and reports each local
  caller's account and process chain. A Windows Client holds a key of its own
  and never opens a locked project.
- Every paired device can be revoked on the console's **Devices** page.

Your own network or tailnet is the boundary. The public internet is not a
supported one.

## Your phone {#phone}

A phone you pair can decide what waits on you
([decide from your phone](https://thereisnospoon.org/docs/guides/your-phone/)). It is off by default. The phone
holds two keys made in its secure hardware: one opens short sessions that only
read, and one signs, one decision for each fingerprint touch. The server builds
the signed message again from its own state, so a signature holds for that item,
that choice and that phone, once. Only a terminal on the server pairs a phone,
and no phone ever signs in to the console, changes a lock, restores a backup,
enrolls a key or signs a warrant.

- **A stolen phone, locked.** Its thief cannot take the keys out of it, and a
  wake that arrives says no more than that something of a kind waits.
- **A stolen phone, unlocked and in the app.** It reads what you read there:
  what waits, the work, and a locked project you had opened, for the rest of its
  3 hours at most. It decides nothing and opens nothing more: each decision
  takes your fingerprint or face, and the PIN does not stand in for it. A finger
  the thief adds ends the signing key for good. Somebody who can make you touch
  it can decide what you can.
- **A hostile push service.** It learns that this phone was woken, when, how
  often, from which address and under which server key. It can hold a wake back
  or send an old one again. It cannot read one or make one up, and no wake
  decides anything.
- **A hostile network.** It can cut the phone off. It cannot read along: the
  phone holds the server to the certificate it paired with, or to a renewed one
  that a public authority issued for the same name. An impostor who got such a
  certificate wrongly could show the phone false content and no more. The phone
  signs the certificate it saw into every session, so your server opens none for
  the impostor. Anyone who reaches the server can ask to pair, and can crowd out
  a phone that waits to be paired, never one that is paired
  ([what they can do](https://thereisnospoon.org/docs/guides/your-phone/#who-else-can-ask)).

Revoking a phone works at once, also when the phone cannot be reached. It ends
the phone's access and every lease and read grant its key approved, and leaves
[the rest it decided](https://thereisnospoon.org/docs/guides/your-phone/#what-stays). To keep phones out of
locked projects altogether, set
[`phones.keep_out_of_locked_projects`](https://thereisnospoon.org/docs/guides/your-phone/#keep-phones-out).

## Releases and updates {#releases-and-updates}

- The installers check every archive against the release's `checksums.txt`,
  and that file against the maintainer's hardware-key signature
  (`checksums.txt.sshsig`, on every release after v0.8.3) using the keys they
  carry. With `cosign` installed they also verify its Sigstore signature.
- `seamlessd update`, and every automatic update, verifies the release's
  installer and `checksums.txt` against their Sigstore bundles in-process,
  pinned to this repository's release workflow at that exact tag and to a
  trusted root built into the binary, before it runs anything.
- macOS binaries are signed with a Developer ID and notarized by Apple.
- An automatic update waits a day after a release is published, backs up
  first, and rolls back if the new version does not come up.
- `update.release_signers` pins the maintainer's keys, so that every later
  update needs their signature as well
  ([owner-signed releases](https://thereisnospoon.org/docs/updating/#owner-signed-releases)).

A fresh install trusts the site that serves the installer. Read the script
first if that boundary matters to you.

## For a security monitor {#monitoring}

Two optional outputs let a separate tool watch what agents do without reading
what they wrote: a **metadata feed** of every event to a Unix socket you name,
and a **commit-matching snapshot** of the sessions and tasks that recorded each
commit ([security monitor](https://thereisnospoon.org/docs/guides/security-monitor/)). Both are off by
default.

## What Seamless does not claim {#limits}

- **No encryption at rest.** Memories and notes are plain markdown, the
  database is plain SQLite, and backups are not encrypted. Disk encryption is
  the operating system's job.
- **Your own account, without layer 3.** Any program running as you can read
  `~/.seamless` and the key, whatever the fences say.
- **Root.** Root, and anyone who can become the daemon's account, reads
  everything. A passwordless `sudo` to it voids the arrangement.
- **What a session already read.** An approval that ends does not unread what
  is in the agent's transcript.
- **Seamless guards its own surfaces.** An agent can still copy what it read
  into a file, a commit or a pull request.
- **Hooks fail open.** A daemon that is down never blocks an agent, so a
  session can start without its briefing.
- **Your embeddings provider.** Text sent to be embedded is in the hands of
  the provider you configure ([above](#outbound)).
- **The app on your phone.** The server checks every signature and trusts
  nothing the app says of itself. But what you see before you touch is drawn by
  the app, so a tampered one could spend your touch on another item that waits.
  Get it from [the two places it comes from](https://thereisnospoon.org/docs/guides/your-phone/#get-the-app).
- **Windows** has no `peer_auth`, relay or Server role.

## Choosing a setup {#choosing}

| You want | Turn on | Guide |
|---|---|---|
| One person, one computer, ordinary projects | Nothing: a Standalone install | [Quickstart](https://thereisnospoon.org/docs/quickstart/) |
| Client work that must not leak into other projects | `confidential` or `sealed` on those projects | [Project isolation](https://thereisnospoon.org/docs/concepts/project-isolation/) |
| Agents that read the web, issues or email | Write screening | [Write screening](https://thereisnospoon.org/docs/guides/write-screening/) |
| A project even your own agents open only with your approval | `peer_auth`, then lock the project | [peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/) |
| Unattended agents with a narrower reach | A restricted agent account | [Restricted accounts](https://thereisnospoon.org/docs/guides/peer-auth/#restricted-local-accounts) |
| One memory across your computers | Networked mode | [Network install](https://thereisnospoon.org/docs/guides/network-install/) |
| To decide what waits while you are away from your computer | `features.phones`, then pair the phone | [Your phone](https://thereisnospoon.org/docs/guides/your-phone/) |

## Report a security problem {#report}

Report a vulnerability privately through
[GitHub's private vulnerability reporting](https://github.com/arctop/seamless/security/advisories/new),
not in a public issue. The repository's
[security policy](https://github.com/arctop/seamless/blob/main/SECURITY.md)
says what is in scope.
