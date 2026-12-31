---
title: Quickstart
description: Install Seamless with one command, start Claude Code or Codex in a repo, and confirm the first briefing lands.
---

This is the one happy path: install, start a session, teach it one thing, and
watch the next session open with it. It is one command and a check - everything
between them is automatic.
Every fork in the road is a link, not a branch in these steps.

## Install

::: when os=macos,linux

```bash
curl -fsSL https://thereisnospoon.org/install | sh
```

:::

::: when os=windows

The same install, in PowerShell:

```powershell
irm https://thereisnospoon.org/install.ps1 | iex
```

:::

<!-- The setup configurator: JS-only sugar that composes the canonical
     one-liner with documented env knobs from the picker state above. It
     ships hidden; without JS the labeled blocks above teach the install.
     site-check pins data-cmd-unix/-win to the canonical commands. -->
<div class="cfg" hidden data-cmd-unix="curl -fsSL https://thereisnospoon.org/install | sh" data-cmd-win="irm https://thereisnospoon.org/install.ps1 | iex">
  <p class="cfg-head">Tailor it (optional)</p>
  <label class="cfg-opt"><input type="checkbox" data-cfg="clients"> Wire only the clients picked above (<code>SEAMLESS_CLIENT</code>)</label>
  <label class="cfg-opt"><input type="checkbox" data-cfg="noservice"> Binaries only, no service (<code>SEAMLESS_NO_SERVICE=1</code>)</label>
  <pre class="cfg-out"><code data-cfg-out></code></pre>
</div>

One command does the lot: it fetches the release archive for your platform
(macOS, Linux, and Windows; amd64 and arm64) and checks it against the
release's signed checksums, installs `seamlessd` and `seam`, generates the
bearer key, wires the detected clients - Claude Code, the Claude app chat
surface, Codex - with hooks, MCP, and skills, and starts the daemon as a
per-user service on `127.0.0.1:8081` with data in `~/.seamless`.
No Go, no CGO toolchain, no database server, no Node; the installer needs
`curl` and `tar`. [Install & deploy](/install/) has the override knobs and the
other routes (Homebrew, a clone, `go install`, prebuilt archives);
[The service & where things live](/reference/service/) has the service
controls, logs, and every path.

At a terminal, the installer asks two questions before it installs anything,
and Enter takes the default both times:

1. **How will you use Seamless?** **Standalone** - everything on this computer -
   is the default. **Networked** makes this computer the Server your other
   computers connect to, or a Client of one
   ([networked Seamless](/concepts/networked/)).
2. **Start fresh, or from a backup?** Fresh is the default; a backup restores
   an earlier instance into the new one.

A script that sets no `SEAMLESS_*` variable is never asked and installs
Standalone ([the answers as variables](/install/#install-in-one-command)).

Seamless is early in its development cycle, and releases with improvements and
bug fixes land often. The installer's install keeps itself current: from v0.7.0
it installs each new release by itself, a day after it is published, at a
moment no agent is using it, or at the latest within a few days. To update
right now, `seamlessd update` is the one command, on every OS. It also backs
your data up every day and keeps the last seven. See
[Update & uninstall](/updating/#automatic-updates) and [backups](/guides/data/).

Piping a stranger's script into a shell deserves a read first - it is
[one file](https://thereisnospoon.org/install).

On a true first run - no config file anywhere - the bearer key is generated and
written to `~/.config/seamless/seamless.yaml`. Nothing to copy, nothing to
paste. No model key is required either: without one, recall runs on plain
full-text search. Add OpenAI, Fireworks or Ollama in the
[configuration](/reference/configuration/#embeddings) when you want semantic recall; the
key pays for embeddings and nothing else, since Seamless runs no chat model.

`seamlessd doctor` is the checkpoint: it validates the config, reports the
database and its schema without changing either, and asserts the tool count. If
it is green, the daemon will start.

## Now open your client

The installer already wired the clients it found, so there is no second setup
step.

::: when client=claude

Start Claude Code in any git repo - restart it first if it was already
running, so it reloads hooks, MCP, and skills:

```bash
cd ~/code/myrepo && claude
```

The same setup covers code sessions inside the Claude desktop app - they
share `~/.claude`. See [Claude Code setup](/claude-code/).

:::

::: when client=codex

Start Codex in any git repo - restart it first if it was already running, so
it reloads hooks, MCP, and skills:

```bash
cd ~/code/myrepo && codex
```

Codex asks you to approve the hooks once: open `/hooks`, review the exact
Seamless commands, and accept them - until then, no briefing appears
([why](/codex-cli/#trust-the-hooks-once)). See
[Codex local setup](/codex-cli/).

:::

::: when client=claude-desktop

Restart the Claude app once - it reads its config only at startup. A chat has
no hooks and no working directory, so have it run `session_start` with
`project=<slug>` - or with the repo's absolute path as `cwd`. See
[Claude app chat setup](/claude-app/).

:::

The first session inside a git repo also registers it: the SessionStart hook
resolves your cwd to its git root, derives a project slug from that
directory's name, and records the mapping - so agents inherit project scope
without passing `project` on every call, and without you creating a project
first. See [Projects & scope](/concepts/projects/) for the precedence chain
and the `seamlessd map-repo` override.

## Confirm it works

Open the console and watch it happen:

```bash
seamlessd console-open                               # opens the console, signed in
```

It opens on **Home**. Until an agent has worked here, Home starts with these
five lines, and each one ticks by itself when it happens:

1. **Seamless is running.** The line names its version and the folder your data
   stays in.
2. **Start an agent in a repository.** Open a terminal in one of your git
   repositories and run `claude` or `codex`. An agent that was already open has
   to be started again, once.
3. **See what it was given.** Every session starts with a briefing: its
   repository's rules and recent work. In a repository Seamless knows nothing
   about yet there is nothing to give, and the line says so.
4. **Teach it one thing.** Say this to your agent, or say it with a rule of your
   own:

   ```text
   Save this to Seamless as a constraint: run the tests before every commit.
   ```

5. **Watch it come back.** Quit the agent and start it again in the same
   repository. The new session is given the rule before your first prompt.

Once the fifth line ticks, Home asks how much of the console you want to see and
offers the [optional features](/reference/console/#optional-features). **Hide**
takes the lines away at any time; they stay here
([what Home shows](/reference/console/#home)).

From then on a session's context opens with an injected briefing:

<figure class="doc-figure" data-tone="ok" aria-labelledby="quickstart-briefing-caption">
  <div class="sample-panel">
    <div class="sample-panel-head"><span>Injected context</span><span>SessionStart</span></div>
    <div class="sample-panel-body"><span class="sample-muted">&lt;seam-briefing&gt;</span><br><span class="sample-strong">Seam project: seamless</span> -- 58 memories (4 constraints), 3 recent findings.<br><br><span class="sample-strong">Constraints (binding for every session):</span><br>- errcheck-check-blank-two-category-rule: errcheck runs with check-blank ...<br><span class="sample-muted">...<br>&lt;/seam-briefing&gt;</span></div>
  </div>
  <figcaption id="quickstart-briefing-caption">Seeing this envelope proves the hook resolved the repository and delivered a budgeted briefing.</figcaption>
</figure>

If you see that block, the loop is closed: the hook resolved your cwd to a
project, the daemon assembled a briefing within its token budget, and the agent
started with your knowledge already in context.

## Next steps

- Try the [first prompts](/first-prompts/): plain requests that save a rule, a
  note, or a plan, pull in what past sessions learned, and hand off at the end.
- Run `/seam-onboard` in Claude Code or `$seam-onboard` in Codex once - it
  shows the Seamless-awareness block it can add to global or project
  instructions (`CLAUDE.md` or `AGENTS.md`) and edits only with your approval.
- Wire a client the installer did not find:
  [Add or remove one client](/updating/#add-or-remove-one-client).
- Look up any tool, key, or command in the [Reference](/reference/).
