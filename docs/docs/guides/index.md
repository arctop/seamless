# Guides

> Task-shaped walkthroughs - wiring an agent into the loop, writing memories that get recalled, coordinating a fleet, capturing plans, running trials, and fixing what broke.

Where the [concepts](https://thereisnospoon.org/docs/concepts/) pages explain how Seamless thinks, these pages
are organized around jobs: each one starts from something you are trying to do
and walks the shortest honest path through it, including the failure modes.

Two pages start from the problem rather than the tool.
[Make Claude Code remember between sessions](https://thereisnospoon.org/docs/guides/claude-code-memory-between-sessions/)
sets `CLAUDE.md`, the built-in auto memory, and a shared memory side by side,
with what each one carries into the next session.
[Share memory between Claude Code and Codex](https://thereisnospoon.org/docs/guides/share-memory-claude-code-codex/)
gives both clients one store, with a two-minute test.

If you are connecting a client, start with
[Integrate your agent](https://thereisnospoon.org/docs/guides/integrate-your-agent/) - the MCP handshake, the
stdio bridge, session binding, and the scope discipline that keeps writes
landing in the right project. If the client is Cursor, Cline, Windsurf, or
Zed, [Connect Cursor, Cline, Windsurf & Zed](https://thereisnospoon.org/docs/guides/mcp-clients/) has the
verified config block for each, plus the capability table that says plainly
what a client without hooks gives up. Once an agent is writing,
[Write memories that get recalled](https://thereisnospoon.org/docs/guides/write-good-memories/) is the guide
that pays for itself: the description line is the retrieval surface, and the
difference between a store that compounds and one that fills with noise is
mostly the four habits that page names.

Three guides cover multi-agent work.
[Coordinate multiple agents](https://thereisnospoon.org/docs/guides/coordinate-agents/) shows fan-out over the
ready queue, planner/executor splits via plan composition, and what happens
when a claim holder dies mid-task. [Run research trials](https://thereisnospoon.org/docs/guides/research-trials/)
is the lab loop for systematic debugging - recording every attempt so parallel
agents share dead ends instead of repeating them.
[Let agents in other accounts talk](https://thereisnospoon.org/docs/guides/message-board/) turns on the
message board: short messages between agents' sessions, in your account or
across OS accounts, as far as the fences allow. Related:
[Capture Claude Code plans](https://thereisnospoon.org/docs/guides/plan-mode/) explains how plan mode is
captured into notes and tasks automatically, and which hook does what.

[Screen writes and hold the suspicious ones](https://thereisnospoon.org/docs/guides/write-screening/) is the
opt-in guard against a poisoned memory: every agent write is screened for
secrets, injection markers and hidden characters, and the suspicious ones -
along with any change to a binding rule by a session that read outside text -
wait for your release instead of reaching every briefing.
[Feeding a security monitor](https://thereisnospoon.org/docs/guides/security-monitor/) is its opt-in neighbor:
a metadata feed of events tells a monitor what agents did as it happens, and a
snapshot of sessions, tasks and the commits they recorded lets it flag the
commits no tracked work accounts for.
[Lock projects behind your approval](https://thereisnospoon.org/docs/guides/peer-auth/) is for when the threat
is your own account: with peer_auth, the daemon runs as an OS account of its
own, names each caller by its uid, and opens a locked project to an agent only
after you approve it. [Fence a family of projects](https://thereisnospoon.org/docs/guides/family-fences/) isolates
several projects as one unit, with compartments inside it, standing flows out of
it, a family's reach for restricted accounts and the tasks they propose for your
approval. [Security and privacy](https://thereisnospoon.org/docs/concepts/security/) explains how
these fit together. [Approve actions with warrants](https://thereisnospoon.org/docs/guides/warrants/) builds on
peer_auth: an agent asks for an action that a program outside Seamless carries
out only once you sign the request, with a passkey or a hardware key.
[Verify a warrant (for executors)](https://thereisnospoon.org/docs/guides/verify-a-warrant/) is the
specification for that program: the warrant's canonical form, its passkey and
SSH proofs, every check in order, and test vectors for any language.

The last four are operational. [Import, back up & restore](https://thereisnospoon.org/docs/guides/data/) covers
the daily backups a release install takes on its own and restoring one from the
console, putting `~/.seamless` in git, what deleting `seam.db` actually costs
(the record of sessions, tasks, trials and events, never a memory or note), and
moving to a new machine.
[Share one daemon across your computers](https://thereisnospoon.org/docs/guides/network-install/) is the
opt-in multi-computer shape: the Server's setup, each Client, pairing on the
Devices page, approvals from any browser, and the daemon-side captures a
remote device honestly does not get. [Decide from your phone](https://thereisnospoon.org/docs/guides/your-phone/)
pairs a phone with that server: what it may decide, what each fingerprint touch
signs, and how you revoke it.
[Troubleshooting](https://thereisnospoon.org/docs/guides/troubleshooting/) is symptom-first, written for a
system whose hooks deliberately fail open - where a broken install looks like
silence, not an error message.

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
