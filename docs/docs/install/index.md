# Install & deploy

> The one-command install and every other route to the same place - Homebrew, a clone, go install - plus the override knobs and the security posture you are accepting.

Installing Seamless is one command: a script downloads a release archive
containing the `seamlessd` daemon and `seam` CLI for macOS, Linux, or Windows,
verifies it against the release's signed checksums, and registers the daemon as
a per-user service - launchd, systemd, or a Scheduled Task - listening on
loopback unless you set this computer up as a Server. No Docker, database
server, or Go toolchain. The [Quickstart](https://thereisnospoon.org/docs/quickstart/) runs that command and moves on;
this page is what it did, and what to do when you want to steer it yourself.
Where everything lands - the service, logs, ports, and every path - is on
[The service & where things live](https://thereisnospoon.org/docs/reference/service/).

## Install in one command

**macOS · Linux:**

```bash
curl -fsSL https://thereisnospoon.org/install | sh
```


**Windows:**

The [PowerShell installer](https://thereisnospoon.org/install.ps1) does the
same steps with a Scheduled Task in place of launchd/systemd:

```powershell
irm https://thereisnospoon.org/install.ps1 | iex
```


This is the path for using Seamless (as opposed to working on it). The POSIX
script needs `curl` and `tar`; the PowerShell one needs nothing beyond Windows
itself. No Go toolchain is involved. In order, it:

1. resolves the latest release and downloads the archive for your platform
   (macOS, Linux, and Windows; amd64 and arm64), **verifying its SHA-256**
   against the release's `checksums.txt` before unpacking anything, and checks
   that manifest's hardware-key signature from the project's owner
   ([below](#security-posture)); when `cosign` is available it also verifies
   the manifest's keyless signature against this repository's release
   workflow identity;
2. asks the new [`seamlessd setup`](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_setup)
   how this computer will be used, before anything is installed:
   **Standalone** (everything on this computer, the default) or **Networked** -
   the **Server**, which the other computers connect to, or a **Client** of
   one ([the model](https://thereisnospoon.org/docs/concepts/networked/)). A first Server install sets up
   [its address](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_setup_address) - the name
   the other computers reach it at, its certificate, and a bind holding every
   address of the name - and ends with what each Client needs. A first
   Standalone or Server install then starts fresh or
   [from a backup](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_setup_import), which
   setup restores into the still-empty data directory. A Client gives its
   Server's address and a pairing code, compares the Server's certificate
   fingerprint, and pairs - a relay on macOS and Linux, a key of its own on
   Windows - keeping no data of its own. Windows is offered Standalone and
   Client only: a Windows computer is never the Server, and as a Client it is
   always a key device, whose agents never open a locked project. Only a
   person at a terminal who set no `SEAMLESS_*` variable is asked; a script
   answers with `SEAMLESS_SETUP`, `SEAMLESS_SERVER_NAME`, `SEAMLESS_IMPORT` and
   `SEAMLESS_PAIR_CODE`, and without them installs exactly as before. A re-run
   offers only the changes setup can make
   ([Share one daemon across your computers](https://thereisnospoon.org/docs/guides/network-install/) has
   the whole story);
3. installs `seamlessd` and `seam` into `~/.local/bin`;
4. runs `seamlessd install-hooks`, which generates the bearer key into
   `~/.config/seamless/seamless.yaml` on first run, detects Claude Code, the
   Claude app chat surface, and Codex, and installs that set's hooks, MCP
   registrations, and skills;
5. installs and starts the [per-user service](https://thereisnospoon.org/docs/reference/service/) - launchd
   on macOS, systemd `--user` on Linux, an at-logon Scheduled Task on
   Windows - and polls `/healthz` for about 30 seconds until the daemon
   answers as the release it just installed.

That is the order of a first install. Once a config exists, steps 4 and 5
swap: the service restarts on the new build and must answer before the
clients are rewired, so a failure while wiring them still leaves the new
release serving.

Step 4 detects three install targets - **Claude Code**, the **Claude app chat
surface** (`claude-desktop`, the app's `mcpServers` bridge; it has no hooks or
skills), and **Codex** - and wires the detected set. That one selection
drives hooks, MCP registrations, and the maintained skills together -
`seam-onboard` and `seam-mishaps` always, `seam-research` only while its
[optional feature](https://thereisnospoon.org/docs/reference/console/#optional-features) is on. On a terminal
the run confirms the selection with a multi-select menu - answers are numbers or names, comma-separated
(`1,3`), defaulting to the detected set; headless, the detected set is wired
as-is. With nothing detected, a run on a terminal warns and asks whether to
install at all (defaulting to no), and a headless run aborts - the installer
never silently wires a client that is not there. `SEAMLESS_NO_HOOKS` skips the
detection along with the wiring, so a headless run with it never stops here.
Set `SEAMLESS_CLIENT` to make
the choice explicit: one target, a comma list, or `all` (every target the
platform can host - the chat surface exists only where the Claude app runs, so
`all` never fails on Linux over it). See [Codex local setup](https://thereisnospoon.org/docs/codex-cli/) for
the shared app/CLI/IDE profile and Codex's trust gate, and
[Claude app chat setup](https://thereisnospoon.org/docs/claude-app/) for what the chat surface does and does
not get.

On every OS, Claude's copies live under `$HOME/.claude/skills`; Codex's live
under `$CODEX_HOME/skills` when set, otherwise `$HOME/.codex/skills` (the same
paths are `%USERPROFILE%`-relative on Windows). Invoke `/seam-onboard` in Claude
Code or `$seam-onboard` in Codex. The skill asks before adding its marked block
to global/project `CLAUDE.md` or `AGENTS.md`; it never silently edits either.

**Windows:**

The Windows installer is per-user by the same principle as the others: it runs
as **you**, never elevates, and registers the Scheduled Task under your own
account (`LogonType Interactive`), so a single signed-in user is all it needs and
no administrator prompt ever appears. `~/.config/seamless` and `~/.seamless`
resolve under `%USERPROFILE%`, exactly the paths the daemon already searches.


Re-running it upgrades in place: binaries are swapped by rename (safe while the
daemon holds them open), the service restarts on the new build, and your config
and `~/.seamless` are preserved. The selected clients are reconciled to those
new stable paths: owned stale hooks and the Codex stdio registration are
repaired, current definitions are untouched, foreign hooks are preserved, and
the recurring skill is refreshed. A machine whose config already says
`role: client` stays a client of its `server_url` - no knobs needed, and no
service registered. It is [one shell
script](https://thereisnospoon.org/install) with no dependencies to audit.

| Override | Effect |
|---|---|
| `SEAMLESS_VERSION=0.3.0` | install that version instead of the latest |
| `SEAMLESS_INSTALL_DIR=~/bin` | put the binaries somewhere else |
| `SEAMLESS_CHECKSUMS_SHA256=<sha256>` | pin the release's `checksums.txt` to this SHA-256 (64 hex digits, either case): any other manifest is refused before anything is unpacked. Meant for a caller that has verified the manifest's signature itself (seamlessd's updater), so without `cosign` the run reports the signature as verified by seamlessd instead of warning |
| `SEAMLESS_CLIENT=claude\|claude-desktop\|codex\|all` | choose which target(s) to wire instead of auto-detection; comma lists work (`claude,claude-desktop`) |
| `SEAMLESS_SERVER_URL=https://studio.local:8081` | install as a **client** of a Seamless daemon running elsewhere: install no service, and keep no data dir here. Requires `SEAMLESS_PAIR_CODE` or `SEAMLESS_MCP_API_KEY`, and wins over the `role` and `server_url` an existing config names. See [Share one daemon across your computers](https://thereisnospoon.org/docs/guides/network-install/) |
| `SEAMLESS_MCP_API_KEY=<key>` | the server's bearer key, for a client of it paired by hand: with `SEAMLESS_SERVER_URL`, a client of the server's own key, which pairs nothing. `SEAMLESS_SERVER_URL` with neither this nor `SEAMLESS_PAIR_CODE` is a hard error. `seamlessd client-config` on the server prints the whole command |
| `SEAMLESS_SETUP=standalone\|server\|client` | answer [`seamlessd setup`](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_setup)'s question - how this computer will be used - without being asked; `client` needs `SEAMLESS_SERVER_URL` and `SEAMLESS_PAIR_CODE` (or the key) too, and Windows takes `standalone` or `client` |
| `SEAMLESS_IMPORT=~/seamless-old-mac.tar.gz` | start a first install from this backup - a `seamlessd export` archive or one from Settings > Backups - restored into the empty data directory before anything is installed, as `seamlessd import` restores one ([details](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_setup_import)). A relative path is the directory you ran the installer in. Refused on a computer already set up (`seamlessd restore` is for that) and on a client, whose data is its server's |
| `SEAMLESS_IMPORT_LOCKS=keep\|remove` | what that import does with the backup's [locked projects](https://thereisnospoon.org/docs/guides/data/#locked-projects) when no passkey can open them here, as `--keep-locks` and `--remove-locks` answer `seamlessd import`; without it such a backup stops the install with nothing changed |
| `SEAMLESS_SERVER_NAME` | the name the other computers reach a Server at ([setup's address step](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_setup_address)); with `SEAMLESS_SETUP=server` only |
| `SEAMLESS_TLS_CERT`, `SEAMLESS_TLS_KEY` | that name's certificate and key, full paths; none for this computer's Tailscale name |
| `SEAMLESS_PAIR_CODE` | a client's pairing code, from the server's Devices page or `seamlessd devices code` there (one computer, 10 minutes): with `SEAMLESS_SERVER_URL`, setup pairs this computer before anything is installed - a relay, whose root step it prints, or a key of its own. See [Share one daemon across your computers](https://thereisnospoon.org/docs/guides/network-install/#step-3-pair-a-client) |
| `SEAMLESS_SERVER_FINGERPRINT` | the server certificate's SHA-256, as its setup printed it (the server's one-liners carry it): setup compares it before the code is sent, and sends nothing on a mismatch. Without it, a script pairs only with a certificate this computer already trusts |
| `SEAMLESS_PAIR_AS=relay\|key` | what a client pairs as: `relay`, the default on macOS and Linux, or `key`, for a computer where you have no root (a container, CI). Windows is always `key` |
| `SEAMLESS_PEER_AUTH=1` | turn locked projects on once the install is done (macOS and Linux): setup runs [`seamlessd peer-auth setup`](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_peer_auth) `--yes`, which moves the daemon to an account of its own; `sudo` asks for your password. Not with `SEAMLESS_NO_SERVICE` or a client install, and refused on Windows |
| `SEAMLESS_NO_HOOKS=1` | skip agent hooks, MCP registration, and skills, and the client detection that would choose them |
| `SEAMLESS_NO_ONBOARD_SKILL=1` | skip the selected client(s)' one-shot onboarding skill |
| `SEAMLESS_NO_RESEARCH_SKILL=1` | skip the selected client(s)' recurring research skill |
| `SEAMLESS_NO_MISHAPS_SKILL=1` | skip the selected client(s)' recurring mishap impact review skill |
| `SEAMLESS_NO_SERVICE=1` | install the binaries only; run `seamlessd serve` yourself |
| `SEAMLESS_ALLOW_ROOT=1` | permit running as root (single-user containers) |

**macOS · Linux:**

Set them ahead of the shell, not the curl:
`curl -fsSL https://thereisnospoon.org/install | SEAMLESS_VERSION=0.3.0 sh`.


**Windows:**

The same knobs are environment variables you set before the pipe -
`$env:SEAMLESS_VERSION='0.3.0'; irm https://thereisnospoon.org/install.ps1 | iex`
- with the one exception of `SEAMLESS_ALLOW_ROOT`, which is POSIX-only (the
Windows task is per-user by construction, so there is no root case to allow).


Everything here is per-user by construction - `~/.local/bin`, `~/.config`,
`~/.seamless`, a user service - so run it as yourself. Under `curl | sudo sh` it
would all land in root's home where your agents will never look, which is why
the script refuses root unless you insist.

## Installing without the one-liner

The other routes end up in the same place with more of the steps left to you.

### Homebrew

```bash
brew install arctop/tap/seamless
```

Every release publishes a cask to the `arctop/homebrew-tap` tap, on macOS and
Linux alike. It delivers the **binaries only** - `seamlessd` and `seam` on your
PATH, with the Gatekeeper quarantine attribute stripped on macOS (a fallback:
the binaries are notarized, but an offline first launch could still be
refused). It does not wire clients or register a service, so
finish with the two commands the cask's caveats print:

```bash
seamlessd install-hooks   # bearer key on first run, hooks, MCP, skills
seamlessd serve           # or set up the service yourself
```

Installed from the old `0spoon/tap`? `brew update` will not move you (Homebrew
does not re-home a cask to a third-party tap on its own), so switch once:

```bash
brew uninstall --cask seamless
brew untap 0spoon/tap
brew install arctop/tap/seamless
```

From then on `brew upgrade` follows `arctop/tap`.

`brew upgrade` moves you to the latest release. The hooks keep working - they
resolve `seam` through brew's stable bin path - but restart the daemon
yourself so it runs the new build.

### From a clone

```bash
make install                    # -> ~/.local/bin + ~/.config/seamless/seamless.yaml
make install PREFIX=/opt/seam   # custom prefix (binaries land in $PREFIX/bin)
make uninstall                  # remove service, hooks, MCP, skills + binaries (data kept)
```

`make install` is the same destination from your own build, and it is macOS-only
(it renders the launchd plist from `deploy/launchd/`). It snapshots the binaries
and config to stable locations, then points launchd **and** the selected clients'
hooks/MCP definitions at the copies. Nothing live resolves through your working
tree, so `make build`, a branch switch, and a moved or cleaned repo cannot change
what the running daemon and every agent's hooks execute. Swapping them is `make
install`, deliberately - [Contributing](https://thereisnospoon.org/docs/internals/contributing/) covers using
it as the edit-test loop.

The config lands in `~/.config/seamless/`, the path both `seamlessd` and `seam`
search after `$SEAMLESS_CONFIG`, so the hooks and the CLI resolve it from any
directory. (`seam` never reads a `./seamless.yaml`; only `seamlessd` does, as
the last step of [its search](https://thereisnospoon.org/docs/reference/configuration/#where-the-config-comes-from).)
It is seeded **only when absent** - an install never clobbers a config holding
your bearer key. Delete it to re-seed.

`make install` refuses to replace an install the one-liner made, before it
writes anything: it would swap the release for a source build, and automatic
updates would stop. It tells them apart by the comment the installer writes
into the service's plist or systemd unit. To try a build on such a machine, run
`make build` and start `./bin/seamlessd` with a scratch config. To take the
install over anyway, run `make install FORCE=1`; running the installer again
hands it back.

On a `role: client` config, `make install` branches the same way the one-liner
does: it installs the binaries and wires the agent clients, prints the service
step as skipped naming the server, and polls **that server's** `/healthz`
instead of a local one - an unanswered server is a warning, not a failed
install. A client runs no daemon here, so rendering the plist would hand launchd
a job `seamlessd serve` refuses by design.

### Go install and release archives

The remaining routes end up in the same place with less done for you:
`go install github.com/arctop/seamless/cmd/...@latest` needs Go 1.27+ and
reports the release it was installed at (`seamlessd 0.6.0 (commit unknown, built
unknown, source build)` - the module proxy records no commit or build date), so
`seamlessd update --check` compares it like any release, though as a source
build it does not check for updates by itself; the
[GitHub releases](https://github.com/arctop/seamless/releases) carry the same
prebuilt archives the installer fetches. From a bare binary, `seamlessd serve`
covers the essentials - first run seeds the config - and `seamlessd install-hooks`
wires the detected Claude Code/Codex clients; what you take on yourself is the
service.

## The service {#the-service}

The installer registered `seamlessd` as a per-user service - launchd on macOS,
systemd `--user` on Linux, an at-logon Scheduled Task on Windows - and
`seamlessd start|stop|restart|status` controls it the same way everywhere. The
native commands, log locations, and every path Seamless touches are on
[The service & where things live](https://thereisnospoon.org/docs/reference/service/).

## Upgrading {#upgrading}

From v0.7.0, an install the installer made updates itself: each new release is
installed a day after it is published, at a moment no agent is using the daemon
([automatic updates](https://thereisnospoon.org/docs/updating/#automatic-updates)). `seamlessd update` upgrades
in place to the newest release right now, on every OS - backed up, confirmed,
and rolled back if the new release does not come up. An install on v0.6.0 or
older has no update check: run `seamlessd update` once by hand.
[Update & uninstall](https://thereisnospoon.org/docs/updating/) has the full procedure, the pinning knobs,
and how the release's installer and checksums are signature-verified first.

## Uninstalling {#uninstalling}

`seamlessd uninstall` reverses the whole install and keeps your knowledge by
default. See [Update & uninstall](https://thereisnospoon.org/docs/updating/#uninstall).

## Security posture

What you are accepting when you run this:

- **One static bearer key** guards `/api/mcp` and the console. Not JWT, not
  OAuth, no user accounts. It is a single-user tool and the key is in your
  config file with `0600` permissions. Three things narrow its role:
  [passkey sign-in](https://thereisnospoon.org/docs/reference/console/#sign-in-with-a-passkey) stops it
  signing a browser in to the console, a [paired computer](https://thereisnospoon.org/docs/concepts/networked/#pairing)
  holds a credential of its own, and under [peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/) a
  caller on the Unix socket needs no key at all - the kernel names it.
- **Default agent registrations do not copy that key.** Claude Code calls
  `seam mcp-headers` through `headersHelper`; Codex launches `seam mcp-proxy`.
  Both read the 0600 Seamless config at connection time, and neither puts the
  bearer value in client config or subprocess argv. A manual Codex direct-HTTP
  registration with `http_headers` does copy it into `config.toml`; use that
  tradeoff deliberately.
- **Loopback bind** by default (`127.0.0.1:8081`). Nothing off your machine can
  reach it. Widening it is an explicit opt-in, and the daemon logs a `SECURITY`
  warning every time it starts on a non-loopback address.
- **A paired computer is you.** On a networked Server, a computer paired with a
  one-time code holds a credential of its own, revocable on the console's
  Devices page, and reaches what the bearer key reaches - no more
  ([pairing](https://thereisnospoon.org/docs/concepts/networked/#pairing)). A client set up with the
  Server's own key holds that key itself.
- **A Host-header allowlist** guards against DNS rebinding: the daemon answers
  the loopback names, a concrete bind host, the host of `server_url`, and
  anything in `allowed_hosts`. Every other `Host` gets `421 Misdirected
  Request`. A wildcard bind (`0.0.0.0`) with no host named anywhere is the one
  unguarded case - naming even one host arms the guard there too.
- **SSRF guards on capture.** `capture_url` is the one tool that makes an
  outbound request on an agent's behalf, and its destination ports are restricted
  to `capture.allowed_ports` (80 and 443 by default) - never "any port".
- **No product telemetry.** Seamless sends no usage or analytics data. The
  outbound traffic is: text to be embedded, once you configure OpenAI or Fireworks (use
  Ollama to keep it local; [exactly what is sent](https://thereisnospoon.org/docs/concepts/security/#outbound)),
  URLs an agent explicitly asks
  `capture_url` to fetch, the GitHub release check and download that an
  explicit `seamlessd update` performs, and - on a release build - the
  [background update check](https://thereisnospoon.org/docs/updating/#automatic-update-checks): one anonymous
  request to GitHub's releases API every 6 hours, carrying no identifiers. On
  an install the installer made, an
  [automatic update](https://thereisnospoon.org/docs/updating/#automatic-updates) adds the same downloads
  `seamlessd update` makes. `update.check: false` turns both off and means no
  update traffic at all.
- **Release authenticity has three layers.** Every installer verifies the
  archive's SHA-256 against `checksums.txt`. When `cosign` is installed it also
  verifies the manifest's keyless signature against this repository's release
  workflow identity; without cosign it warns clearly and continues with checksum
  integrity only - unless `SEAMLESS_CHECKSUMS_SHA256` pins the manifest to one
  its caller already verified, in which case any other manifest is refused and
  the run says the signature was verified by seamlessd. `seamlessd update` -
  and every automatic update -
  separately verifies the target release's installer script and `checksums.txt`
  against their Sigstore bundles, in-process and by that release's exact tag,
  before executing anything, and pins the installer to that `checksums.txt`. `curl | sh` still means trusting the bytes served by the
  site, so read the script first if that boundary is not acceptable;
  `go install` lands in the same place.
- **The owner signs every release after v0.8.3** with a hardware key:
  `checksums.txt.sshsig`, an OpenSSH signature over `checksums.txt`, which lists
  every archive and both installer scripts
  ([owner-signed releases](https://thereisnospoon.org/docs/updating/#owner-signed-releases)). Both installers
  carry the owner's keys (the repository's `release_signers`) and check it with
  `ssh-keygen`: a release after v0.8.3 without the signature, or with one that
  does not verify against those keys, is refused. An `ssh-keygen` that cannot
  verify a hardware key's signature (OpenSSH before 8.2, which includes the
  OpenSSH some Windows 10 builds ship) - or none at all - warns and goes on,
  as a missing cosign does. A `SEAMLESS_VERSION` at or below v0.8.3 predates
  the owner's signatures and installs as before.
- **The trust root of a fresh install is the site.** The installer you pipe to
  a shell is served from thereisnospoon.org, which publishes only from release
  tags and the maintainers' `site-*` tags, each deploy only once the owner
  approves it, and the keys it checks the owner's signature against are the
  ones it carries. So a fresh install trusts whoever can publish the site - TLS
  authenticates the host, nothing authenticates the script before it runs.
  What the installer's checks then add is that a release whose assets the
  owner did not sign is refused while the site still serves the owner's
  script. To pin the owner's keys on an install from then on, set
  [`update.release_signers`](https://thereisnospoon.org/docs/updating/#owner-signed-releases).

### Going beyond loopback, deliberately

A static bearer key is adequate *because* the listener is on loopback; the two
are a matched pair. Widen `addr` and that key becomes the only thing between a
network peer and your entire knowledge store - so widening it is three
deliberate steps, not one. A Server's first install takes the first two with
[`seamlessd setup`](https://thereisnospoon.org/docs/reference/cli-seamlessd/#seamlessd_setup_address): a
name, its certificate, and a bind that holds every address of the name.

1. **Bind wide and say what you are called.** `addr: 0.0.0.0:8081` plus
   `server_url: https://studio.local:8081`. The second key is what clients
   dial, and its host joins the allowlist, so the guard stays on.
2. **Add TLS.** `tls.cert_file` + `tls.key_file` makes the listener https
   (TLS 1.2 floor) and marks the console session cookie `Secure`. Without it
   the bearer key, every hook payload, and the whole console travel in the
   clear; `seamlessd doctor` reports that as a warning on the `bind` line.
3. **Keep the blast radius small.** There is still no rate limiting and no
   user accounts: one key admits the whole corpus, and so does every computer
   paired with the Server. [Locked projects](https://thereisnospoon.org/docs/guides/peer-auth/) close a
   project to them, and under `peer_auth` a relay's
   [restricted accounts](https://thereisnospoon.org/docs/guides/peer-auth/#restricted-local-accounts) reach
   only what you list. A network you trust - your LAN, your tailnet - is the
   supported boundary. The public internet is not.

[Share one daemon across your computers](https://thereisnospoon.org/docs/guides/network-install/) is the
walkthrough - the Server's setup, each Client, pairing, and what a remote
device does *not* get. If you only need to reach your own daemon from
elsewhere, a tunnel (Tailscale, SSH forwarding, Cloudflare Tunnel) over a
loopback bind is still the smaller change and the safer one.

See [Configuration](https://thereisnospoon.org/docs/reference/configuration/) for every key.
