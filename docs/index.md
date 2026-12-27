# Seamless

> One shared memory and one task queue for the AI coding agents you run - Claude Code, Codex, any MCP client - with the memory kept as markdown files on your own computer.

Seamless is a free, open-source (MIT) tool that gives the AI coding agents you run one shared memory and one task queue, kept on your own computer. It works with Claude Code, Codex (CLI, desktop app and IDE extension), the Claude desktop app, and any other MCP client, on macOS, Linux and Windows. It is published by Arctop.

**The problem it solves.** Knowledge gets lost wherever work passes from one agent to the next. A new session knows what the last one worked out only if someone wrote it down, so you explain a decision again or watch the agent undo it. Agents working side by side cannot see what the others found or which task is taken, so you relay between them. Claude Code and Codex each keep their own notes, so what one learned the other never sees. Today the person running the agents carries that context across by hand.

**How it works.** Agents save what they learn (constraints, decisions, gotchas, runbooks) as one markdown file each under `~/.seamless`. A hook briefs every new Claude Code or Codex session from those files before its first prompt, and matches each later prompt against them. Parallel agents claim steps from one dependency-aware queue, and a claim is atomic and leased, so two agents never hold the same step. A gardener proposes merges and retirements; nothing is merged, retired or forgotten until you approve it.

**How it differs from built-in memory.** Claude Code's auto memory is notes that one client keeps for itself, per repository, on one computer, and it is not loaded into subagents. Seamless is one store that every session, subagent and client reads and writes, with tasks and plans beside it. The two run side by side, and so does your `CLAUDE.md` or `AGENTS.md`: those files hold the instructions you wrote, and Seamless holds what the agents learn as they work.

**What it costs to try.** One command installs a small local daemon and wires the agents it finds: `curl -fsSL https://thereisnospoon.org/install | sh` on macOS or Linux, `irm https://thereisnospoon.org/install.ps1 | iex` on Windows. There is no account and no telemetry. `seamlessd uninstall` removes it and leaves your files where they are.

## Start here

- [Seamless and the alternatives](https://thereisnospoon.org/compare/): How Seamless differs from Claude Code and Codex built-in memory, Claude Code's Agent Teams, claude-mem, Beads, Basic Memory, agentmemory, Mem0, Zep and Supermemory, with when to choose each one instead.
- [Seamless in the Claude app](https://thereisnospoon.org/claude-app/): For work that is not code - a legal matter, a deal, a study, a manuscript - kept across chats in the Claude desktop app as plain files on your own computer.
- [Security and privacy](https://thereisnospoon.org/security/): What a fresh install does, what can leave your computer, project fences, write screening, locked projects that open only with your approval, verified updates, and the limits.
- [A real project's memory](https://thereisnospoon.org/example/): A read-only copy of part of the Seamless project's own Seamless: the briefing a session starts from, memory files, one plan and its steps, research trials, and handoffs.

## Getting started

- [What is Seamless?](https://thereisnospoon.org/docs/): One shared memory and one task queue for the AI coding agents you run - Claude Code, Codex, any MCP client - with the memory kept as markdown files on your own computer.
- [Quickstart](https://thereisnospoon.org/docs/quickstart/): Install Seamless with one command, start Claude Code or Codex in a repo, and confirm the first briefing lands.
- [First prompts to try](https://thereisnospoon.org/docs/first-prompts/): Requests to paste into Claude Code, Codex, or a Claude app chat right after installing - rules, notes, plans, imported history, recall, and handoffs.
- [Claude Code setup](https://thereisnospoon.org/docs/claude-code/): Register the MCP endpoint, install the hooks that make sessions ambient, map your repos, and verify each step.
- [Claude app chat setup](https://thereisnospoon.org/docs/claude-app/): Register the seam mcp-proxy bridge in claude_desktop_config.json, restart the app, and run the session loop explicitly - a chat has no hooks and no cwd.
- [Codex local setup (app, CLI, and IDE)](https://thereisnospoon.org/docs/codex-cli/): Wire the shared local Codex host into Seamless - one app/CLI/IDE profile for hooks, the mcp-proxy tool bridge, skills, and reaper-driven session lifecycle.
- [Install & deploy](https://thereisnospoon.org/docs/install/): The one-command install and every other route to the same place - Homebrew, a clone, go install - plus the override knobs and the security posture you are accepting.
- [Update & uninstall](https://thereisnospoon.org/docs/updating/): The lifecycle journeys that are one command on every OS - an installer install updates itself, seamlessd update swaps in the latest release now, seamlessd uninstall reverses the install, and adding a client later is one more install-hooks run.
- [Changelog](https://thereisnospoon.org/docs/changelog/): Every Seamless release, newest first - what shipped and when, regenerated from the git tags at each release.

## Concepts

- [Concepts](https://thereisnospoon.org/docs/concepts/): The mental model behind Seamless - memory with a lifecycle, ambient sessions, one search entry point, a dependency-aware task queue, and a gardener that only proposes.
- [How Seamless works](https://thereisnospoon.org/docs/concepts/how-it-works/): One daemon, three surfaces, and a hard line between the files that are truth and the database that is an index.
- [Security and privacy](https://thereisnospoon.org/docs/concepts/security/): What Seamless protects and from whom - what a fresh install does, what can leave your computer, the five layers you can add, and the limits, stated plainly.
- [Memory & notes](https://thereisnospoon.org/docs/concepts/memory/): What a memory is, the nine kinds, how supersession keeps the store honest, and when to write a note instead.
- [Sessions & briefings](https://thereisnospoon.org/docs/concepts/sessions/): How an agent gets your knowledge injected before it does anything - ambient sessions, how its tool calls bind to them, the briefing's packing order, and what never gets dropped.
- [Recall](https://thereisnospoon.org/docs/concepts/recall/): One search entry point fusing keyword and vector search - and the three different ways your knowledge actually reaches an agent.
- [Tasks & plans](https://thereisnospoon.org/docs/concepts/tasks-and-plans/): The dependency-aware ready queue, lease-based claiming that lets parallel agents divide work, and plans as compositions rather than primitives.
- [Projects & scope](https://thereisnospoon.org/docs/concepts/projects/): How Seamless decides which project a call belongs to - the precedence chain, the fail-closed rule, and project families.
- [Project isolation](https://thereisnospoon.org/docs/concepts/project-isolation/): Confidential and sealed projects - what each state promises, how tightening works, and the limits of the fence.
- [Networked Seamless](https://thereisnospoon.org/docs/concepts/networked/): One computer keeps the data and the others connect to it - the Server and its Clients, the relay, pairing, approvals from any browser, and what stops when the Server is out of reach.
- [The gardener](https://thereisnospoon.org/docs/concepts/gardener/): The background pass that finds duplicates, staleness, and drift - and proposes, because nothing rewrites your knowledge behind your back.
- [Memory supersession](https://thereisnospoon.org/docs/concepts/memory-supersession/): How an agent memory store stays true instead of just growing - new knowledge explicitly replaces old, with provenance, unlike decay scores or append-only logs.
- [Lease-based task claiming](https://thereisnospoon.org/docs/concepts/lease-based-task-claiming/): The coordination primitive that lets parallel AI agents share one task queue - an atomic claim with an expiry, so two agents never work the same task and a crashed agent never strands one.
- [Repo locks](https://thereisnospoon.org/docs/concepts/repo-locks/): A lock on a repository's refs - its main branch, or a tag pattern - that agents on several machines declare once and hold while they land changes, so landings happen one at a time; a landing queue, so one lander lands many changes in a batch; and host locks, for jobs that saturate one machine.
- [Reciprocal rank fusion for agent recall](https://thereisnospoon.org/docs/concepts/reciprocal-rank-fusion/): How RRF merges keyword and vector search into one ranked list by rank, not score - and how Seamless runs both legs in a single SQLite file with no vector database.
- [What is a coordination substrate?](https://thereisnospoon.org/docs/concepts/coordination-substrate/): A definition - the durable, shared layer underneath a fleet of AI agents where memory, tasks, and plans live, so agents in different processes, sessions, and clients can act like one team.

## Guides

- [Guides](https://thereisnospoon.org/docs/guides/): Task-shaped walkthroughs - wiring an agent into the loop, writing memories that get recalled, coordinating a fleet, capturing plans, running trials, and fixing what broke.
- [Make Claude Code remember between sessions](https://thereisnospoon.org/docs/guides/claude-code-memory-between-sessions/): A new Claude Code session starts with no memory of the last one. Three ways to give it persistent memory across sessions - CLAUDE.md, the built-in auto memory, and a shared memory every session is briefed from - and where each one stops.
- [Share memory between Claude Code and Codex](https://thereisnospoon.org/docs/guides/share-memory-claude-code-codex/): Claude Code and Codex do not share memory - each keeps its own store and reads neither's. How to give both one store, so what a Claude Code session learned is in the next Codex session's briefing, with a two-minute test.
- [Integrate your agent](https://thereisnospoon.org/docs/guides/integrate-your-agent/): Wire another agent into the loop - the MCP handshake, stdio bridge, session binding, scope discipline, and seam CLI fallback.
- [Connect Cursor, Cline, Windsurf & Zed](https://thereisnospoon.org/docs/guides/mcp-clients/): Point any MCP client at Seamless's local streamable-HTTP endpoint with bearer auth - a verified config block per client, and an honest account of what a client without hooks does and does not get.
- [Write memories that get recalled](https://thereisnospoon.org/docs/guides/write-good-memories/): The description is the retrieval surface, not a label - how to write one, how to pick a kind, and the four habits that fill a store with noise.
- [Coordinate Claude Code and Codex agents with one task queue](https://thereisnospoon.org/docs/guides/coordinate-agents/): Run several Claude Code or Codex sessions on one backlog without relaying between them yourself - a shared task queue with atomic, leased claims, a planner and executors on one plan, what happens when a claim holder dies, and the git hooks that check a repo lock.
- [Capture Claude Code plans](https://thereisnospoon.org/docs/guides/plan-mode/): How plan mode is captured automatically - which hook does what, a plan's life from draft to approved, and the escape hatches.
- [Run research trials](https://thereisnospoon.org/docs/guides/research-trials/): The lab loop for systematic debugging - recording what was tried, letting parallel agents share dead ends, and distilling the result into memory.
- [Import, back up & restore](https://thereisnospoon.org/docs/guides/data/): Scheduled backups and two-click restores in the console, one archive with seamlessd export, seamlessd restore and import, putting ~/.seamless in git, what deleting seam.db actually costs, and moving to a new machine.
- [Share one daemon across your computers](https://thereisnospoon.org/docs/guides/network-install/): Networked Seamless step by step - set up the Server with seamlessd setup, connect each Client, pair computers on the Devices page, sign in and approve from any browser, and every step by hand.
- [Decide from your phone](https://thereisnospoon.org/docs/guides/your-phone/): Pair a phone with your server step by step - what it may decide, what each fingerprint touch signs, how it is told that something waits, and how you revoke it.
- [Lock projects behind your approval](https://thereisnospoon.org/docs/guides/peer-auth/): peer_auth - the daemon in its own OS account, a Unix socket that names each caller by its uid, and locked projects your own agents reach only with an approval you prove.
- [Fence a family of projects](https://thereisnospoon.org/docs/guides/family-fences/): Family fences - isolate several projects as one unit with compartments inside, open standing flows out of it, change membership as previewed releases, give restricted accounts a family's reach and a control view, and approve the tasks they propose.
- [Screen writes and hold the suspicious ones](https://thereisnospoon.org/docs/guides/write-screening/): Write screening, a guard against memory poisoning - agent writes are screened and suspicious ones held for you; the existing corpus is reviewed, files changed outside Seamless are quarantined, a lockdown switch narrows what agents receive, and refusals and a metadata feed tell a monitor what happened.
- [Feeding a security monitor](https://thereisnospoon.org/docs/guides/security-monitor/): Tell a security monitor what your agents did - a metadata feed of events over a Unix socket and a commit-matching snapshot file, each a small versioned contract, both off by default.
- [Let agents in other accounts talk](https://thereisnospoon.org/docs/guides/message-board/): Turn on the message board so agents' sessions can send each other short messages - within your account or across OS accounts under peer_auth - with fence-derived edges, typed control and status messages, delivery at the next prompt or tool call, limits, a read-only console view and a feed for monitors.
- [Approve actions with warrants](https://thereisnospoon.org/docs/guides/warrants/): Let agents ask for actions that a program outside Seamless carries out only once you sign - requesters, executors and catalogs, the automatic tier, signing with a passkey or a hardware key, decline and revoke, scope warrants and renewal, and what Seamless can and cannot promise.
- [Verify a warrant (for executors)](https://thereisnospoon.org/docs/guides/verify-a-warrant/): The offline verification spec for programs that carry out owner-approved warrants - the objects, their RFC 8785 form, passkey and SSHSIG proofs, the pinned keys, every check in order with its refusal code, and the test vectors.
- [Troubleshooting](https://thereisnospoon.org/docs/guides/troubleshooting/): Symptom-first fixes for a system whose hooks fail open - where silence, not an error, is what a broken install looks like.

## Reference

- [Reference](https://thereisnospoon.org/docs/reference/): The complete Seamless surface - every MCP tool, both CLIs, every configuration key, every hook, the console, and the on-disk file formats.
- [MCP API overview](https://thereisnospoon.org/docs/reference/mcp/): The endpoint, the auth model, the scope rules, and an index of every tool Seamless serves.
- [Sessions, memory & recall](https://thereisnospoon.org/docs/reference/mcp/sessions-memory-recall/): The nine tools an agent uses most - open a session, write, edit and read memory, and search the store.
- [Notes, projects & capture](https://thereisnospoon.org/docs/reference/mcp/notes-projects-capture/): Work artifacts, project scope, SSRF-safe URL capture, and asking for a locked project - the tools around the edges of memory.
- [Tasks](https://thereisnospoon.org/docs/reference/mcp/tasks/): The six task tools - the dependency-aware ready queue and lease-based claiming that lets parallel agents divide work safely.
- [Repo locks](https://thereisnospoon.org/docs/reference/mcp/locks/): The five repo lock tools - declare a lock on a repository's refs (or a host lock on one machine) once, hold it with a lease while landing changes, and queue changes for a lander to land in batches.
- [Message board](https://thereisnospoon.org/docs/reference/mcp/board/): The three message board tools - send a short message to a live session or a channel, read what waits for you, and open, join and leave channels.
- [Lab, gardener & usage](https://thereisnospoon.org/docs/reference/mcp/lab-gardener-usage/): Research trials, the gardener (propose-only unless you opt in), the usage summary, and favorites - the eight tools for keeping the store honest.
- [seam CLI](https://thereisnospoon.org/docs/reference/cli-seam/): Every seam subcommand - agent loop, memories and notes, tasks, plans, locked-project access requests, warrants and their offline verification, observability, seam call, hooks - plus --json output, the flag-order rules and what each one rejects.
- [seamlessd CLI](https://thereisnospoon.org/docs/reference/cli-seamlessd/): The daemon and operator CLI - serve, doctor, export, import, backups, restore, setup, install-hooks, install-service, client-config, uninstall, update, map-repo, unmap-repo, retire-project, family, devices, relay, console-open, start/stop/restart/status, and version.
- [Configuration](https://thereisnospoon.org/docs/reference/configuration/): Every configuration key, its type and default, plus the annotated example file and the four layers that resolve them.
- [Hooks](https://thereisnospoon.org/docs/reference/hooks/): The hooks Seamless installs per client - eight for Claude Code (nine with tool-time rules on), five for Codex - their transports and timeouts, the fail-open contract, and what install-hooks writes.
- [The service & where things live](https://thereisnospoon.org/docs/reference/service/): Everything OS-specific in one place - the per-user service (launchd, systemd, or a Scheduled Task), its native controls and logs, the detached updater behind automatic updates, and every path Seamless touches.
- [Claude app compatibility matrix](https://thereisnospoon.org/docs/reference/claude-app-compatibility/): Versioned evidence for the Claude app's two surfaces - embedded code sessions (hooks, MCP, runtime skew) and the chat surface's stdio MCP bridge.
- [Codex compatibility matrix](https://thereisnospoon.org/docs/reference/codex-compatibility/): Versioned, platform-specific evidence for the Codex hooks, MCP transports, trust gate, output limit, and the contract-recapture procedure.
- [Console](https://thereisnospoon.org/docs/reference/console/): The read-mostly observability UI at /console - the complete list of what it can change, how sign-in works, the three experience levels, and what each page shows.
- [Owner API](https://thereisnospoon.org/docs/reference/owner-api/): The HTTP API a paired phone speaks - what waits on the owner, signed decisions, unlocks of a locked project, the Work board, the Diary and the wake stream - with every address, member and refusal.
- [Storage and file formats](https://thereisnospoon.org/docs/reference/storage/): The ~/.seamless tree, memory and note frontmatter field by field, what lives only in SQLite, and the rules for hand-editing.
- [Glossary](https://thereisnospoon.org/docs/reference/glossary/): The vocabulary, with the distinctions that actually matter - memory vs note vs finding, briefing vs recall, archive vs supersede vs delete.

## Internals

- [Internals](https://thereisnospoon.org/docs/internals/): For contributors - how the Go packages layer, what the check gate enforces, and the domain invariants that plausible-looking code breaks.
- [Architecture](https://thereisnospoon.org/docs/internals/architecture/): The package layering, what each package owns, three data-flow traces through the real code, and the things Seamless deliberately does not have.
- [Contributing](https://thereisnospoon.org/docs/internals/contributing/): The make targets, the check gate and what CI runs, the conventions that matter, the forbidden APIs, and the three places a new MCP tool must be wired.
- [Domain invariants](https://thereisnospoon.org/docs/internals/invariants/): The rules plausible-looking code breaks - supersession, scope resolution, FTS and LIKE escaping, LLM degradation, automatic updates, backups and restore, listening beside the bind, and release discipline - and why each exists.

## Scenarios

- [Your agent starts every session from zero. Here's what it costs](https://thereisnospoon.org/scenarios/cold-start/): Two real Claude Code sessions, same repo, same prompt - one continues yesterday's plan from a briefing, one re-derives the work from a TODO and re-ships a known bug.
- [“Tighten the auth cookies”: when your agent breaks a rule you already wrote down](https://thereisnospoon.org/scenarios/constraint-violation/): A security scanner demands SameSite=Strict. The team already learned Strict breaks external-link logins. Two real sessions - one ships the regression anyway, one refuses and cites the constraint.
- [“Persist the refresh tokens”: why one agent stored them raw and one hashed them](https://thereisnospoon.org/scenarios/token-safety/): Two real sessions given the same persistence task. One mirrors an in-memory map into a raw-token SQL column; one reads a recorded rule first and stores only SHA-256 hashes.
- [Two agents, one plan step, no collision: what a lease actually buys you](https://thereisnospoon.org/scenarios/task-collision/): Two live Claude Code sessions pick the same task from one shared task queue. One claim wins, one bounces with the holder's name, and the second agent takes the next ready step - no duplicate work, no referee.
