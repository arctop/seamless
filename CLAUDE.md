# CLAUDE.md

Quick-reference for AI assistants working in the Seamless repository. For coding
conventions see `AGENTS.md`.

## What is Seamless?

Seamless is a local-first agent memory and coordination substrate. Its clients are
AI agents (Claude Code and friends); the human is an observer/editor. It provides
persistent memory with a lifecycle (supersession, provenance, archival, a
gardener), ambient sessions via Claude Code hooks, a dependency-aware task
ready-queue, research trials, hybrid recall, and a read-mostly observability
console. Go backend, no CGO, single binary + CLI.

It is a ground-up rebuild of Seam v1 (a private predecessor, read-only
reference). As of the P6 cutover (2026-07-10) Seamless is the sole agent-memory system, serving on
port 8081 with data dir `~/.seamless` and env prefix `SEAMLESS_*`. v1 is
decommissioned (launchd services disabled, port 8080 freed) with `~/.seam`
preserved read-only as a fallback archive.

## Project structure

```
cmd/seamlessd/     server daemon: serve, doctor, export, import, backups, restore,
                   setup, install-hooks, map-repo, unmap-repo, retire-project,
                   family, console-open, devices, relay

cmd/seam/          headless CLI (agents + owner observability)  [P2/P5]
cmd/docsgen/       docs site generator: docs-src/ -> docs/docs/ (see SITE.md)
cmd/demoseed/      thin CLI over internal/demokit: the console-fleet seed
                   (branding screenshots), `-review` (that seed plus the
                   states the console must show, plan:console-ux-pass;
                   with `-scale`, at the owner's size: about 1,500
                   memories, 700 notes and 55 projects), `-scenes` (the
                   shared fixture; `-repo` maps the demo repo, `-race` leaves
                   two steps claimable) and `-diary` (the Diary's three
                   weeks around now, plan:diary), each into the throwaway
                   `-data` dir it requires
cmd/seambench/     agent-scenario benchmark: `run` (headless scenario x condition
                   matrix) + `report` (grade, uplift, version deltas). Driven by
                   `make seambench`; see cmd/seambench/README.md
cmd/testshard/     make test/test-race's runner: each package's tests split across
                   go test processes, packed by the durations it recorded last
                   time (<user cache dir>/seamless/testshard-*.tsv, shared by
                   every checkout), longest first; TESTSHARD_SLICE=i/n runs one
                   part of a run split over machines (CI's test-race jobs)
cmd/releasekit/    the release's macOS half: builds and packs the darwin binaries
                   from .goreleaser.yaml's builds and archive, the tag's sha256
                   manifest and release.yml's check of the draft against it,
                   the owner's-signature gate (check-draft, owner-keys,
                   verify-owner over release_signers at two tags), and the
                   Homebrew cask. Driven by scripts/release/
docs-src/          docs site markdown + nav.yaml (source; docs/docs/ is output)
                   docssrc.go embeds the pages the console's Help shows
jcs/               public, standard library only: RFC 8785 JSON canonicalization
                   (a strict parser that refuses duplicate names, invalid UTF-8
                   and lone surrogates; the canonical encoder; ECMAScript number
                   form), cross-tested against the RFC author's implementation;
                   for the hashes signed or compared over JSON (warrants, task
                   content hashes, family-change challenges)
warrant/           public: offline verification of warrants, for executors
                   (docs-src/guides/verify-a-warrant.md is its spec): the v1
                   types (warrant, batch, proof record, catalog and its schema
                   subset, the seamless.warrant-keys/1 export), the strict
                   parser, Verify (the spec's checks 1-10, each refusal a
                   Code), the NonceStore interface, and testdata/vectors
                   (WARRANT_VECTORS=write go test ./warrant -run
                   TestVectorsGenerate rebuilds them). Imports the standard
                   library, jcs and internal/sshsig only, pinned by a test
internal/core/     domain types: Project, Memory, Session, Task, Trial, Event
internal/config/   single YAML + env config (static key, budgets, briefing tunables, llm,
                   peer_auth)
internal/access/   peer_auth policy: who a request speaks for (the owner on TCP or the
                   Unix socket, a restricted local account named by its kernel uid, a caller a mapped relay forwarded)
                   and which projects it may reach (View); leases on locked
                   projects, judged per request; Unix-socket peer credentials.
                   Foundation layer
internal/passkey/  WebAuthn passkey ceremonies over go-webauthn (approver passkeys
                   for locked projects); stateless, imports nothing internal
internal/approval/ approver credentials for locked projects: passkey and Touch ID
                   enrollment over store/approvers.go (migration 032)
internal/devices/  device pairing on a networked server (migration 042): one-time
                   codes, relays' client certificates and per-device keys, the TCP
                   edge that matches them (devices.Bearer: the one bearer check),
                   and the client-side Pair the relay and setup call; paired
                   phones (features.phones, off by default; migration 082): a
                   pairing the phone begins and `seamlessd devices phone` approves,
                   and its sessions on the owner API (devices.PhoneOf)
internal/phonemsg/ the four messages a paired phone signs (pairing, session,
                   decision, unlock), each its own tag over a jcs object: the
                   one place their bytes are made. A leaf over jcs
internal/face/     an agent's face: a pixel portrait twelve by twelve made from one
                   number (the parts, the colors, the SVG a page asks for), and Pick,
                   which chooses a newcomer's to look unlike the ones in the room;
                   stored on a session when it starts (migration 085). A leaf: the
                   standard library only
internal/qr/       a text as a QR code (byte mode, level M, versions 1 to 20) and its
                   SVG path, for the Devices page's pairing text. A leaf, no decoder
internal/relay/    the relay on a client computer (macOS, Linux): the local socket agents
                   dial, the kernel's uid and process chain per request, forwarding over the
                   paired client certificate with the server's certificate pinned; its layout
                   preflight and pairing state (seamlessd relay serve|pair)
internal/store/    SQLite: schema, FTS5, embeddings (BLOB + cosine), migrations;
                   index_work.go mirrors the DB-native work record (tasks,
                   trials, session findings) into the same fts table the files
                   layer fills with memories and notes
internal/events/   append-only event log; SSE fan-out; retrieval stats
internal/validate/ path/title/name guards
internal/agentproc/ names the agent process (claude/codex) that launched a seam
                   process: the identity the session-start hook stamps and the
                   MCP bridge sends, which binds a connection to its session
internal/files/    markdown layer: frontmatter, atomic writes, watcher     [P1]
internal/markdown/ agent markdown -> sanitized console HTML (goldmark + bluemonday)
internal/board/    the message board's typed messages: the versioned control/1
                   and status/1 schemas, their strict validation and canonical
                   form (RFC 8785, the public jcs package); a leaf the MCP
                   tools and seam import. The board's edge policy is
                   store.BoardEdge (store/board_edge.go), beside the matrix
internal/llm/      embeddings from OpenAI (default), Fireworks or Ollama; no chat model [P1]
internal/ownerneeds/ what waits on the owner: the predicates (GateOpen, Reason,
                   LooseClaim, PlanAwaits) and the count by kind, once for the
                   console's badges and tab title and for the briefing's NEEDS
                   YOU line. A leaf: imports neither the console nor retrieve
internal/needs/    the one model of what waits on the owner, as items: a stable
                   id, kind, who asks, since when, whether it blocks, the
                   evidence, the decisions with the proof each takes, and a
                   content hash (RFC 8785, the jcs package). URL-free: the
                   console maps an item to its screen and form (needs_items.go)
                   and answers GET /console/needs. Reads ownerneeds' predicates;
                   a test holds its blocking items equal to ownerneeds' count
internal/notify/   wake signals: that an item of internal/needs began to wait on
                   the owner, as an id, a kind, the item's id and a time, in one
                   sequence a consumer resumes from the last id it saw
                   (need.began/need.ended rows of the event log). Runs only
                   while something follows it; nothing in a default install does
internal/push/     wakes the owner's phones: one Web Push message (RFC 8030,
                   8291, 8292; standard library only) for what begins to wait: a
                   kind, a wake row's id and a time, padded to one length. The
                   endpoint rules, the install's key pair (<data_dir>/push/
                   vapid.pem, made when a phone first asks for it), the Sender
                   (one request through internal/capture's guard), the Worker
                   that follows internal/notify while a phone is registered, and
                   the Handler a phone registers through. The registrations are
                   the phone_push rows (migration 083). pushcfg/ is the leaf
                   that parses phones.push_hosts and phones.push_contact
internal/retrieve/ briefing assembler, prompt-context matcher, recall (RRF),
                   console search                                          [P2/P4]
internal/lifecycle/ supersession, archival, provenance                     [P3]
internal/screening/ write screening (optional feature, off by default): the
                   screens, the hold policy, the held-writes queue the
                   console releases or discards, the corpus review, drift
                   quarantine, lockdown and access.refused; see AGENTS.md
internal/feed/     write screening's metadata feed: event log -> metadata
                   frames -> on-disk spool -> a configured Unix socket
internal/commitfeed/ commit records' snapshot (the commits: option, off by
                   default): sessions, tasks and the commits they recorded ->
                   one JSON file an integrity monitor matches commits against
internal/diary/    the Diary's day model: one local day as threads (plans,
                   projects), session-days, usage from the ledger (each session
                   once), kept items and moments, spotlight scoring, headline
                   and character; Month and Usual for the rail and the stat
                   tiles; Since, the task and plan half alone for the span
                   since the owner's last-seen stamp (no usage: the console
                   asks with the Diary off). Composes store/diary.go's reads
                   through the handle it is given; knows no URLs and no
                   feature state
# (the dependency-aware ready-queue + lease-based claiming live in
#  internal/store/tasks*.go -- there is no internal/tasks package)
internal/gardener/ the propose-only passes (dedup, staleness, stale-stage,
                   dead-weight, stale-copy, stale-plan, stalled-plan,
                   stale-task, memory-wanted, tool-error, copy-relocate -- the
                   canonical list is Propose; each is computed, none asks a
                   chat model), plus the operations an agent files with
                   gardener_propose, and the daemon's upkeep
                   (Housekeep: session reaping, event and delivered-notice
                   pruning, retrieval stats) on the same schedule, which runs
                   whatever gardener.enabled says                          [P4]
internal/plans/    captured CC plan vocabulary: tags, statuses, tracking task;
                   graph.go is the graph pass: one pure computation over a
                   plan's dependency edges
internal/warrants/ the warrants optional feature (needs peer_auth): requesters,
                   executors and the R5 cleared_for hook (principal.go), the
                   request/claim/receipt/catalog lifecycle over store's
                   append-only warrant tables (migration 066), the owner's
                   decline, revoke, batches, SSHSIG and passkey proofs and the
                   switch back to signed (owner.go). The warrant object itself
                   is the public warrant package
internal/mcp/      MCP tools (streamable HTTP, static bearer key or the peer_auth
                   socket); see ToolCount [P2+]
internal/mcp/mcpversion/ the MCP protocol versions: the one Seamless's clients
                   ask for (2025-11-25) and the ones the server serves; imports
                   only mcp-go, so seam links it without the server
internal/hooks/    session hooks + CC plan-mode capture (PostToolUse etc.) [P2/P3]
internal/console/  server-rendered observability UI (html/template + SSE)  [P5]
internal/capture/  SSRF-safe URL fetch, and its dialer for packages that send
                   by themselves (GuardedDialer)                           [P4]
internal/transcripts/ the session flag's transcript copies: a flagged session's
                   JSONL kept gzip under <data_dir>/transcripts, made at its
                   end signal (the daemon's own read, or `seam hook`'s detached
                   upload under peer_auth), or -- when that never came -- by the
                   reaper or the same caller's next hook (pending.go), read by
                   the owner alone, removed with the flag
internal/update/   update check + automatic updates: GitHub release list,
                   install-kind detection, Target/Decide policy, attempt-record
                   fold, <data_dir>/update/state.json, the Status every surface
                   renders (briefing notice, console, doctor, /healthz). Never
                   installs in-process: the daemon spawns a detached `seamlessd
                   update --auto` (cmd/seamlessd/update_spawn*.go) to run the
                   release's installer. Also the build headers (headers.go:
                   BuildToken, ParseBuild) and a client computer's follow
                   contract (client.go: it follows its server's release,
                   recorded under the user cache dir). Imports config, core
                   and shellcmd only
internal/releasesig/ Sigstore check that a release asset came from this repo's
                   release workflow on its exact tag (pinned trusted root,
                   offline): the updater's, and the macOS seam's for the Touch
                   ID approver download (linked there from a darwin-only file);
                   the owner's-signature policy (OwnerNamespace, VerifyOwner)
internal/sshsig/   OpenSSH SSHSIG + allowed_signers verification in pure Go
                   (sk-ssh-ed25519, sk-ecdsa with flags and counter, ed25519,
                   ecdsa): the owner's release signature; sshsigtest signs with
                   software keys for tests. Imports nothing internal
internal/shellcmd/ commands printed or run for root or another account through
                   sudo: sudo and env by absolute path, the per-OS tool table
                   (ToolsFor), POSIX quoting (PosixArg). Imports nothing internal
internal/termvt/   whether a terminal shows ANSI escapes as color: turns on a
                   Windows console's virtual-terminal mode, which conhost leaves
                   off (seamlessd's style.go, seam approve). Imports nothing internal
internal/archive/  instance archives: VACUUM INTO snapshot + corpus + manifest
                   out; guarded tar extract and restore-or-merge back in.
                   Never imports config
internal/backup/   Settings > Backups' service: the backup: settings, backup
                   names, the folder rules and suggestions, the list, one run
                   at a time, the scheduler (.schedule.json), and restore:
                   staged while serving, applied at startup through a
                   recorded swap, undoable. Domain package over archive,
                   store, events, core, config; cmd/seamlessd/backups.go wires
                   it and holds `seamlessd backups`/`restore`
internal/importer/ one-shot import of the v1 (~/.seam) snapshot
internal/demokit/  importable fixture-seeding primitives + the demo spec sets;
                   the shared seam under BOTH branding and the benchmark
internal/bench/    agent-scenario benchmark: scenario table, condition arms,
                   graders (repo assertions + event log + optional LLM judge,
                   the repository's one chat client, which neither seamlessd
                   nor seam links),
                   results/uplift aggregation, the on-disk artifact contract
scripts/fixture/   the shared throwaway fixture: make-myapp.sh (demo repo) +
                   harness.sh --mode record|bench (branding | benchmark arms)
scripts/branding/  GH-Pages surface: record.sh, distill.py (verbatim-audited
                   scene data), console-shots.js -- see its README.md
scripts/console-review/ the console review's harness (manual, Node 22+, no
                   dependencies): instances.mjs (builds this tree, serves four
                   throwaway instances and stops them by PID), shot.mjs (drives
                   a headless Chrome: screenshots, page metrics, steps),
                   pages.mjs + sweep.mjs (every page in dark, light and phone)
                   -- see its README.md, also for a review at a model release
scripts/example/   the site's /example/ page: corpus/ (a reviewed, read-only copy
                   of part of this project's own Seamless), page.html, and
                   build.py, which makes docs/example/index.html of them and
                   is what site-check holds the page to -- see its README.md
scripts/release/   cutting a release on the owner's Mac: macos.sh (darwin build,
                   Developer ID signing, notarization, draft, signed tag),
                   sign.sh (the owner's hardware-key signature over
                   checksums.txt), cask.sh (the Homebrew cask), fetch-draft.sh
                   -- see README.md
macos/SeamApprove/ the optional macOS Touch ID approver app (Swift/SwiftPM, not
                   part of the Go build): SeamApproveCore + the AppKit
                   executable; scripts/approver/ builds (make approver) and
                   notarizes it
android/           the phone app (Kotlin, Gradle; not part of the Go build):
                   core/ is what a phone does with bytes, held to
                   internal/phonemsg/testdata/vectors; app/ the Compose app in
                   two builds, play and free; see android/README.md
```

Bracketed tags mark the phase that introduces the package; unbuilt ones do not
exist yet.

## Common commands

```bash
make build      # ./bin/seamlessd + ./bin/seam (touches nothing live)
make install    # build + snapshot binaries/config to ~/.local/bin +
                # ~/.config/seamless, repoint the service and hooks, restart.
                # Refuses on a machine the curl installer set up (its service
                # file carries the installer's marker) unless FORCE=1
make test       # unit tests, sharded across processes (cmd/testshard;
                # TESTSHARD=0 runs plain go test)
make test-race  # unit tests with the race detector, sharded the same way
                # (over more than two packages, both wait for the host's `gate`
                # lock, when one is declared: scripts/host-lock.sh)
make check      # the full gate: build, vet, cross-check (darwin/linux/windows
                # vet), fmt-check, docs-check, installer-check, site-check,
                # attribution-check, lint and vulncheck at once, then
                # test-race -count=1.
                # Every go command builds with -trimpath, so a fresh
                # worktree reuses the build cache of the trees before it.
                # CI runs its two stages as jobs: check-static, and
                # test-race in three parts on runners of their own.
                # CI's gate decides: before a push run check-fast and the
                # changed packages' tests, not this (AGENTS.md)
make check-fast # the pre-commit subset (no build/vulncheck/test-race);
                # .githooks/pre-commit runs it
make lint       # golangci-lint
make vet        # go vet
make fmt        # gofmt tracked files -- NOT `gofmt -w .`, which rewrites other
                # agents' worktrees under dot-dirs that go's ./... skips
make run        # build + serve on 127.0.0.1:8081
make doctor     # build + config/DB self-checks
make console    # open the console in a browser, pre-authenticated
make clean      # remove bin/ and coverage files
make approver   # macOS: the Touch ID approver app into bin/approver/ (ad-hoc
                # signed unless APPROVER_* is set; see scripts/approver/)
make approver-test # its Swift unit tests (no keychain, no prompt)

make docs       # regenerate the docs site (docs-src/ -> docs/docs/, committed)
make docs-check # fail if the committed docs site is stale (runs inside `check`)
make docs-serve # regenerate + serve the site at 127.0.0.1:8899/docs/
make site-check # fail if the hand-written landing page (docs/index.html) drifts
                # from the installer or the CLI -- docs-check cannot see it
make indexnow   # submit the sitemap's URLs to the IndexNow engines (manual,
                # run after a deploy is live; DRY=1 previews the payload)
make metrics    # GitHub stars + release-asset download counts (needs gh)
make console-review # MANUAL ONLY: capture every console page on throwaway instances (scripts/console-review/README.md)

# single test
go test ./internal/validate -run TestTitle -v

# Two different things called "benchmark". Do not conflate them:
make bench      # Go hot-path MICRO-benchmarks (ns/op, offline, free)
make seambench  # the AGENT-SCENARIO benchmark: runs a real `claude` over the
                # seeded fixture in each condition arm (vanilla/mechanism/full),
                # grades it, and prints with-vs-without uplift + version deltas.
                # SPENDS REAL API TOKENS; needs a `claude` binary + credentials.
                # MANUAL ONLY -- deliberately not in check, check-fast, the
                # pre-commit hook, CI, the release flow, or any schedule.
                # N=5, BASELINE=<ref>, SCENARIO=, CONDITIONS=, OUT=,
                # RUN_ARGS=, REPORT_ARGS=--no-trials. See cmd/seambench/README.md
```

## Tech stack

| Layer | Choice |
|---|---|
| Language | Go 1.27+ (no CGO) |
| Database | SQLite (`modernc.org/sqlite`, WAL, FTS5) |
| Vectors | float32 BLOBs in SQLite + brute-force cosine (no ChromaDB) |
| Embeddings | OpenAI (default, first-class), Fireworks AI or Ollama; Seamless runs no chat model |
| IDs | ULID (`oklog/ulid/v2`), never UUID |
| Auth | single static bearer key, localhost bind (no JWT); optional peer_auth Unix socket that names each caller by its kernel-reported uid |
| Console | `html/template` + vanilla JS + SSE (no node/React) |
| Tests | testify/require, table-driven, fresh/in-memory SQLite |

## Configuration

Single YAML file (`$SEAMLESS_CONFIG`, `~/.config/seamless/seamless.yaml`, or
`./seamless.yaml` -- the last for seamlessd only: seam, its hooks and its MCP
bridge never read the working directory's file, `config.LoadClient`; see
`seamless.yaml.example` for every key) with `SEAMLESS_*`
env overrides -- env wins over file, file over defaults. The `briefing:` block
tunes what the SessionStart `<seam-briefing>` auto-injects (section counts,
recency filters, family cross-over, hard-cap multiplier, and the
utility-vs-recency index order via utility_mode/utility_weight); those knobs are also
editable live in the console (Settings -> Briefing), which stores a
runtime override in the DB that wins over file/env until reset and applies from
the next session start without a daemon restart. `gardener.session_idle_minutes`
is the single live/idle threshold shared by the session reaper, the console and
automatic updates' idle gate. The gardener's two switches,
`gardener.agents_may_apply` (default on) and `gardener.auto_apply` (default
empty; memory_wanted, tool_error, abandon_plan and ship_plan only), have a
console override (Settings -> Gardener) that wins until
reset, except that `agents_may_apply: false` in the file/env is final and locks
its switch; every check reads them live. The `update:` block (check, check_interval, auto,
max_defer, min_age) drives the update check and automatic updates; its console
override (Settings -> Updates) merges the other way round: `check: false` or
`auto: false` in the file/env is final and locks its toggle (false check means
no update traffic at all). `update.release_signers` (off by default) pins the
owner's release keys: every update then installs only a release whose
`checksums.txt.sshsig` verifies against them (file/env only, no console
override). On a client computer (role: client), `update.auto` and
`update.check` decide whether its seam and seamlessd follow the server's
release at a session start (unset follows; either false stops it). The `backup:` block (auto, every, keep, dir) drives scheduled backups; unset auto is on for release builds and off for source
builds, and its console override (Settings -> Backups) simply wins until reset.
`gardener.injected_text_days` (default 0: every text is kept) is the age past
which the text that reached agents is deleted from the event log; the choice on
Settings -> Backups wins over it until reset, read at every upkeep.
Durations are `config.Duration` ("6h"; a bare
number other than 0 is refused). The `peer_auth:` block (off by default; see
docs-src/guides/peer-auth.md) adds a Unix-socket listener whose callers are
named by the kernel's peer uid, locks the projects it lists until the owner
approves an agent's access, and lists restricted local accounts; a client of it
sets `server_url: unix:///path.sock` and needs no key.
The `commits:` block (off by default; docs-src/guides/security-monitor.md) offers
session_end and tasks_update a `commits` argument (`record`) and writes the
commit-matching snapshot to `snapshot_file`.
The `phones:` block (file only) is read with `features.phones` on:
`certificates`, `push_hosts` (the push servers a phone may be woken through, and no
other: single hosts; empty sends nothing) and `push_contact`.
`console.sign_in: passkey` (off by default; file only) signs browsers in to the
console with an enrolled passkey instead of the key; a device adds its passkey
on `/console/passkeys/add` and the owner approves the code it shows with
`seamlessd approvers approve` (as the daemon's account under peer_auth).

## Storage layout

```
~/.seamless/
  seam.db                          SQLite: indexes, sessions, tasks, trials, events, embeddings,
                                   the usage ledger (session_usage), ...
  seamlessd.lock                   serve's one-daemon-per-data-dir lock (holder's PID; never delete it)
  memory/{project|_global}/{name}.md   one memory per file (source of truth)
  notes/{project|_global}/{slug}.md    work artifacts (source of truth)
  transcripts/<session ULID>.jsonl.gz  flagged sessions' transcript copies (0700/0600; the
                                   owner's alone, removed with the flag; streamed into every
                                   backup that holds the database, restored with it)
  backups/                         scheduled backups (unless backup.dir names another folder),
                                   *-before-restore safety backups, and the updater's
                                   pre-update-v*.tar.gz archives (newest 2)
  backups/.schedule.json           the scheduler's record: runs, failure streak, folder, install_id
  restore/pending.json             a restore staged or under way (stage staged|swapping|applied|merging);
                                   while it exists updates refuse (restore_pending)
  restore/last.json                the last restore's result, until dismissed
  restore/<id>/{archive.tar.gz,new,previous}  a restore's verified copy, the prepared data,
                                   and the data a replace set aside (never delete by hand)
  update/state.json                the update check's record (release daemons only)
  update/update.lock               the updater's lock (never delete it)
  update/attempt.json, attempts.jsonl, logs/   the updater's records (it writes, the daemon reads)
  feed/                            write screening's metadata-feed spool (only with screening.feed_socket set)
  push/vapid.pem                   the key pushes to the owner's phones are signed with (0700/0600; made when a phone
                                   first asks for it; in no backup, and a restore leaves it alone)
```

A relay on a client computer keeps root's layout instead: `/opt/seamless/relay/`
(the relay's account, 0700) holds `relay.json` (0600: server address, pinned
certificate fingerprint, device, the relay's certificate and key),
`server-ca-<hash>.pem` and `relay.lock`; it serves `/opt/seamless/run/seamlessd.sock`.
A relay the owner handed its binary (the relay's account owns `/opt/seamless/bin`)
updates itself and keeps beside it `.seamlessd.update.json` (0644, its record),
`.seamlessd.update.lock`, and during a swap `.seamlessd.new` and `.seamlessd.rollback`.
A client computer has no data dir: its update record goes under the user
cache dir (`~/Library/Caches/seamless` on macOS, `~/.cache/seamless` on Linux)
in `client-update/` (follow.json, follow.log, update.lock), beside the Touch ID
app refresh's `touchid-update.{json,log,lock}` on any Mac running seam, and,
on any computer whose seam runs Claude Code hooks, `usage-nudge/` (one empty
file a session: when its edits may next nudge the daemon for its usage);
`seamlessd uninstall --purge` deletes those files and nothing else there.

Files are the source of truth for durable knowledge; the DB is the record for
high-churn state (sessions, tasks, trials, events, telemetry) and a rebuildable
index for the files. A session's model tokens live in the usage ledger
(`session_usage`, migration 053: per quarter-hour, model and thread, no text),
written by every harvest whether or not the Diary is on; the session's token
totals are always the sum of its rows (store/ledger.go). A Claude Code
session's run time (`session_run`, migration 060: seconds working per
quarter-hour, and the background-commands-only part) is written beside it by
the same reads (store/ledger_run.go, harvest/run.go).

Under `peer_auth` the data dir belongs to the daemon's own OS account instead
(the guide's layout: `/opt/seamless/data`, 0700), and serve refuses to start
when it, the socket's directory, the config file or the binary could be
rewritten by another account.

## Memory frontmatter

```yaml
---
id: 01K...                 # ULID
kind: gotcha               # constraint|convention|runbook|protocol|gotcha|decision|refuted|reference|stage
name: chroma-boot-race
description: one line, <=150 chars -- the ONLY text shown in indexes
project: seam              # empty = global
created: 2026-07-10T18:00:00Z
updated: 2026-07-10T18:00:00Z
valid_from: 2026-07-10T18:00:00Z
invalid_at: null           # set on supersession/archive; invalid memories leave indexes
superseded_by: null        # ULID of the replacement
source_session: 01K...     # the writing session's ULID (not its cc/... name)
model: claude-fable-5      # the model that produced the content, verbatim as the provider names it
tags: [x, y]
may_contain:               # provenance stamps (isolation.requests only); never removed by a write
  - project: example-legal
    grant: 01M7...
triggers:                  # tool-time rules (features.tool_rules); at most 8
  - tool: Bash             # the one tool a trigger names
    command: 'make\s+install'  # RE2 over the command, <= 512 bytes
    mode: warn             # warn (default) | refuse (owner-confirmed memories only)
    message: 'run make build'  # optional, one line <= 200 bytes, shown instead of the description
---
body markdown
```

## MCP surface

The authoritative count is `internal/mcp.ToolCount` (asserted by doctor and by
`catalog_test`); `mcp.Catalog()` is the same list as data, and the docs site
renders its reference from it. Do not transcribe a number here -- three different
stale counts is exactly how this section drifted before.

sessions (`session_start/update/end`), memory (`memory_write/append/read/delete`,
write carries `supersedes`), discovery (`recall` -- the only search tool,
RRF-fused, spanning durable knowledge AND the work record: memories, notes,
tasks, trials, session findings),
notes (`notes_create/read/update/append/delete`), projects (`project_list/create`),
tasks (`tasks_add/update/ready/list` -- `tasks_list id=<id>` loads a single task
by its globally-unique id, and `tasks_update` adds and removes blockers with
`add_depends_on`/`remove_depends_on`, appends a line to a task's body with
`body_append`, and keeps every body it replaces, read back with
`tasks_list id=<id> body_revisions=true` -- plus `tasks_claim`/`tasks_release`
for atomic lease-based claiming), research lab (`lab_open`, `trial_record`,
`trial_query`, whose `about` is the prior-work check an experiment starts
with), repo locks (`locks_list/declare/acquire/release/land` -- an
optional feature, off by default: a lock on a repository's refs, keyed by its
origin URL, held with a lease as a claim is; `kind=host` is a host lock, one
machine's, with slots, which `seam lock run` holds around a command;
`locks_land` is a repo lock's landing queue, which its holder takes and settles
in batches), gardener (`gardener_proposals`, `gardener_apply`, plus
`gardener_propose`, which files the exact operations an agent supplies -- merge,
archive, reproject, rekind, consolidate, split -- with no model call, and only
ever proposes), utility
(`capture_url`, `usage_summary`, `favorite_set` -- star/unstar any entity;
starred memories pin into briefings and boost recall), message board
(`board_post/read/channel` -- an optional feature, off by default: short
append-only messages between agents' sessions, to one session or a channel,
across accounts where `store.BoardEdge` allows, each delivered once as a
`<seam-message>` block at the recipient's next prompt or tool call, `seam board`
from a shell; it replaced the retired `session_tell`). Project and session are inherited from the
session binding; agents in mapped repos rarely pass `project` explicitly. A
Claude Code or Codex agent's connection is bound to its own ambient session
automatically (the agent-process identity, `internal/mcp/agent_binding.go`), so
those agents never need `session_start`.

## Plans as composition

A "plan" is not a primitive -- it is a composition keyed by `plan:<slug>`:

- **Narrative + supporting knowledge**: one primary note, plus any further notes
  tagged `plan:<slug>`, so the next agent inherits the design and its supporting
  context. `notes_create` already accepts `tags`.
- **Steps**: tasks created with `plan:<slug>` (`tasks_add plan=...`). Plan-step
  tasks are excluded from the default `tasks_ready`/`tasks_list` (no queue
  pollution) and surfaced with `plan=<slug>`.
- **Claiming**: `tasks_claim` atomically moves a ready task to `in_progress` with
  a lease (default 900s, at most 4 hours); while the lease is live the claim keeps
  its session live, so the idle reaper leaves a quiet holder alone; re-claiming
  refreshes the lease (heartbeat); an expired lease is reclaimable, and a holder
  whose claim is taken over, force-released or reaped is told once. A live claim
  refuses every other session's update except clearing a step's gate (gate_clear,
  with gate_note, alone): the gate waits on a person, so it clears over the claim
  and the holder is told once (`Gate cleared:`). `tasks_release` (or closing the task, or `session_end`)
  frees it. `seam task wait <id>` waits in an agent's background mode until a
  task is done, dropped, gated, released or lapsed, or a notice (a cleared
  gate, a lost claim, a message board message) waits for the waiting session
  (`seam board wait` waits for a board message alone); a holder that gates its own step
  keeps its claim and waits `--until gate-cleared,notice` (tasks_update's
  `next` says so). The briefing surfaces each active plan as a `PLAN: <slug> -- ...` line.

Claude Code plan mode feeds this automatically (`internal/hooks` capture +
`internal/plans` vocabulary): plan-file saves upsert a `cc-plan-<basename>` note
(`plan-status:draft|presented|approved|abandoned|shipped` tag -- the last two
are the gardener's stale-plan settlements: shipped when git evidence shows the
work landed unapproved, abandoned otherwise), planning subagents cache
as `cc-agent-<id>` notes in the composition, approval creates the tracking task,
and the briefing lists unapproved captures as `PLAN (awaiting approval)` lines.
Owner surfaces: `/console/plans` and `seam plan list|show|check|approve` (check =
git-stamp staleness; approve = escape hatch when CC skips the approval hook).

## One fixture, two workflows

`scripts/fixture/harness.sh` stands up the shared throwaway fixture -- the
`myapp` demo repo plus a seeded Seamless instance on a non-live port, never the
live `~/.seamless`/`~/.claude`/`~/.codex`. Above that seam the two halves are
independent and non-interfering:

- **Branding** (`--mode record`): record interactive with/without takes, distill
  them **verbatim** into `docs/static/scenes.js`, publish. Entry point
  `scripts/branding/record.sh`; recipe in `scripts/branding/README.md`.
- **Benchmark** (`--mode bench`): build the `vanilla`/`mechanism`/`full`
  condition arms, run scenarios **headless**, grade, report uplift. Entry point
  `make seambench`; recipe in `cmd/seambench/README.md`.

The demo repo must contain zero Seamless vocabulary (memory
`scene-demo-repo-must-be-seamless-free`), or the without/vanilla side reads its
way out of character. Grading discipline for benchmark code is in `AGENTS.md`.

## Working here

- Conventions live in `AGENTS.md`. Read it before writing code.
