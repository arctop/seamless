# CONTRACTS.md: the frozen contracts of the new landing (plan one-sky)

Every interface two steps of plan one-sky share is written here: the world
partial, the CSS names, every module's exports and signatures, the world
module's shape, the bus, the storage keys and the director state other steps
read. The stubs under `js/` export exactly the names below, and
`test/contracts.test.mjs` holds them to this file both ways: a name here that a
module lacks fails `make site-test`, and so does a name a module exports that is
not here.

How to build, preview and test, and where each input goes, is in `README.md`.
This file does not restate what the build checks; it names it and adds what the
build does not check.

## Changing this file

These contracts are frozen as of the contracts step (task
01M8J5ZKY9NS590CC7KQCRJRT8, plan one-sky). Changing one after that step needs
that step's owner (once the step is closed, the plan's owner) and a dated line
in the task that asked for the change, saying what changed and why. The change
lands here, in every stub or implementation it touches, and in the contract
test, in one commit.

Two kinds of edit are not changes. A section marked **Reserved for** a named
step is written by that step as it lands, before any other step builds on it.
A clearer sentence or a fixed typo that leaves every name, shape and rule as it
was is an edit, not a change.

An implementation replaces its stub. It may add internal helpers, but no
export, member or key that this file does not list, and it removes none.

## Who holds what

| Rule | Held by |
|---|---|
| frontmatter keys and values; one `<section data-world id>`; truth tags on figures, panes and beats; beat ids, prefixes and `data-say`; `data-session` names; `data-copy` last; bare `<summary>` only in the FAQ; the section's `data-title`, `data-enter`, `data-client`; extras' `// when:` lines; imports of modules the build does not make; static imports of extras; world-owned files with no world | `build.py` (README, "What the build checks") |
| every export, member, kind, key and value list below; the truth words; token names and the form of color tokens; the prompt bar's shell in `frame.html`; the template building as a world; the partial rules marked **(test)**; the world CSS scope; the world module's shape; the four working pieces of the core stub | `test/contracts.test.mjs` |
| `model.STRINGS` equal the Go source; `requestAnimationFrame` only in `core.js`; the AudioContext constructed once, in `core.js`; storage writes only in `model.js` and the preference allowlist; no `infinite` animation outside an allowlist; nothing from another origin; byte budgets | `scripts/site-check.sh` (the gates step) |

Because site-check greps for them, three strings appear in no module comment:
the AudioContext constructor call, `requestAnimationFrame` outside `core.js`,
and a storage write outside `model.js` and `core.js`.

## 1. Documents and modules

Two documents load the modules: **the page** (`index.html`, which holds the
worlds) and **the pane** (`static/w/pane.html`, one agent as its own document).
`w/core` is the entry of both: `head.html` loads it, and the build preloads it
and its static import closure, never an extra.

| Module | Owner (step) | Loaded | Budget group |
|---|---|---|---|
| `w/core` | director | first paint, both documents | first interaction |
| `w/model` | model | statically by core | first interaction |
| `w/agent`, `w/prompt` | prompt bar and agent | statically by core | first interaction |
| `w/hud` | frame and HUD | statically by core, page only | first interaction |
| `w/stage`, `w/sky` | stage renderer | `import()` by core after first paint | stage |
| `w/ground` | stage ground | statically by stage | stage |
| `w/shaders` | generated from `glsl/` | statically by stage and ground | stage |
| `w/audio` | sound engine | `import()` by core after `sound.unlock()`, or at idle while sound is armed | audio |
| `w/audio/<id>` | that world | `import()` by audio | audio |
| `w/worlds/<id>` | that world | `import()` by core as the visitor approaches it | world |
| `w/extras/<name>` | that flourish | by its trigger, or `core.extra(name)` | none (never preloaded) |
| `w/pane` | agent pane | the pane's own entry | pane |
| `w/extras` | generated | statically by core | first interaction |

Import rules:

1. Every import names `w/<path>`, never a relative path or a URL, so the import
   map's hashes apply.
2. `w/model` imports nothing.
3. Nothing statically imports `w/stage`, `w/sky`, `w/ground` or `w/audio` except
   those four among themselves. Core reaches them with `import()`.
4. No module outside `js/extras/` names an extra in an `import()` literal: an
   extra may be cut, and the build refuses an import of a module it does not
   make. Ask `core.extra(name)`, which resolves to `null` when the build has
   none. An extra may import any non-extra statically, and another extra only
   through `core.extra`.
5. A computed specifier (`"w/worlds/" + id`) escapes the build's check, so it is
   used only after `import.meta.resolve(specifier)` has succeeded, which proves
   the import map names it. Core does this for worlds, and audio for patches.
6. A data file is reached with `import.meta.resolve("w/data/<name>.json")` and
   `fetch`.

In the page, core runs the director, binds the keys and arms the extras'
triggers. In a pane it runs none of these: it provides frame, idle, tier,
prefs, announce, model, bus, extra, TRUTH and hash, and its `sound.unlock()`
returns `null`, because sound belongs to the page.

## 2. The world partial

### 2.1 File and frontmatter

`landing/worlds/NN-<id>.html`, opening with a comment of `key: value` lines:
`id`, `title`, `order` (required; id and order match the file name), `enter`
(`seam` or `seamless`) and `client` (optional). No other key. `id` is
lowercase letters, digits and hyphens. All of this is the build's.

- `enter` is how the visitor crosses into this world from the one before: a
  `seam` (true black and true silence for its scroll length) or `seamless` (the
  sky and the score carry through). It is ignored on the first world, which has
  nothing before it.
- `client` is the tool the world's main pane belongs to (`Claude Code`,
  `Codex`). A world whose panes carry the visitor's tool names (the border)
  leaves it out.

### 2.2 The section

```html
<section data-world="monday" id="monday" class="world"> ... </section>
```

Exactly one, with `id` equal to `data-world`: a world's id is its anchor (the
build's). The build writes `data-title`, and `data-enter` and `data-client`
where the frontmatter has them, onto this start tag, so the page reads them
from the DOM and no partial restates them. A partial that writes any of the
three on its section fails the build.

### 2.3 A second session

A partial may hold a second session, as world III does (Wednesday, then
Thursday). Its element carries `data-session="<name>"`, a name that is no
world's id, and it is **not an anchor**: it carries no `id` **(test)**. It has
its own client label and crossing, written on the same element:
`data-client="Codex"` and `data-enter="seamless"`, and its beats are prefixed
with its name (`thursday.briefed`, `thursday.turn`). The crossing into it sits
inside the session element, first. The world's address stays `#wednesday`.

### 2.4 Beats

A beat is any element with `data-beat`. Its box is its scroll range, measured
by the director in document order.

| Attribute | Rule |
|---|---|
| `data-beat` | `<prefix>.<name>`, unique on the page; the prefix is the world's id or a session's name in the same partial (build) |
| `data-truth` | what the beat is on the default path (build; section 2.7). The runtime changes it when the visitor's act makes it something else: `wednesday.save` is `illustration` in the source and `real-file` once the visitor saves |
| `data-say` | the plain sentence announced when the beat resolves; also the caption of its sound cues (build) |
| `data-default` | optional: the prompt the bar types by scroll and sends at the end of the beat's range when the visitor has not acted. A beat without it plays its script on its own when scrolled past. Never one of the three real acts (save, reload, open a window) |
| `data-chips` | optional: up to three prompt chips, separated by ` \| `; the first is the story's next move. The item `{own}` is the "write your own" chip, which focuses the input **(test)** |
| `data-branch` | optional: `<beat>:<outcome>`, naming an earlier beat in the same partial **(test)**. The beat belongs to that outcome and is shown only when it happens (`tuesday.silent` is `data-branch="tuesday.arrive:silent"`). A branch off the default path starts `hidden`, so Files view shows the default path |

In `data-default` and `data-chips`, `{rule}` stands for the visitor's rule as
they told it (director state `rule`), and `{a}` and `{b}` for their two tool
names **(test: no other placeholder)**.

A beat resolves once, by the visitor (`by: "visitor"`) or by default when
scrolled past (`by: "default"`). Scrolling back never undoes it; "Replay the
story" clears every outcome. A beat that resolves by default runs its writes as
illustrations (section 4.2, "Two layers").

### 2.5 Crossings

```html
<div class="seam" data-crossing="seam"><p class="seam-line">Nothing crosses here unless you carry it.</p></div>
```

A crossing is the first child of the world's section (or of a second
session's element), and its `data-crossing` is `seam` or `seamless` and equals
the `enter` it stands for: the world's frontmatter, or the session's
`data-enter` **(test)**. Its height is its scroll length, set by the
world's CSS through `--crossing` (one viewport by default; the second seam and
the seamless crossings are half). The director passes the progress through it
to `stage.crossing` and `audio.crossing`. Its line, if any, is small text inside
the gap.

### 2.6 Panes and lines

```html
<div class="pane" data-truth="illustration" data-client="Claude Code" role="log" aria-label="Claude Code · Monday">
  <p class="pane-head">Claude Code · Monday</p>
  <div class="pane-body">
    <p class="line" data-line="prompt" data-from="visitor">&gt; Remember: never force-push main.</p>
    <p class="line" data-line="agent" data-from="illustration">● Understood. I won't force-push main.</p>
    <p class="line" data-line="call" data-from="live">● memory_write(kind: "constraint", name: "never-force-push-main")</p>
    <p class="line" data-line="result" data-from="live">  ⎿ saved  memory/page/never-force-push-main.md</p>
    <pre class="line" data-line="system" data-from="live">&lt;seam-briefing&gt; ...</pre>
  </div>
</div>
```

- A pane's source holds its **default** contents, which is what Files view and
  the no-script page show. `agent.js` renders what actually happens into the
  same shape.
- `data-line` is the line type (`agent.LINES`): `prompt` (`>`), `agent` (`●`),
  `call` (`● tool(...)`), `result` (`⎿`), `system` (session started or ended,
  the briefing block, the `<seam-recall>` block, a notice). The glyph is text,
  the first character of the line, so Files view and find-in-page carry it.
- `data-from` is the line's source (`agent.SOURCES`): `visitor` (their prompt),
  `live` (a real operation on the model and its real result), `recorded`
  (verbatim from `docs/static/scenes.js`), `illustration` (a connective line).
- A line carries no `data-truth` unless it is also a beat: the pane's tag
  covers it, and the ledger lists panes and beats, not lines.
- Where a line carries `data-line` and `data-from`, their values are in those
  lists **(test)**.

### 2.7 Truth: the vocabulary and where a tag renders

```values w/core TRUTH
recorded = recorded
real-file = real file
live = running in your browser
illustration = illustration
```

The left side is the attribute value, the right side the words a visitor
reads. The build holds the same table (`TRUTH` in `build.py`, read by the
test). Every `figure`, `.pane` and `[data-beat]` carries `data-truth` (build),
and so does every `.card` **(test)**.

A tag renders at the foot of every `.pane`, `figure` and `.card` that carries
`data-truth`, as `<button type="button" class="truth">words</button>`, its last
child, created by `hud.js` from the attribute and kept equal to it, opening the
"what this is, and how to check it" popover. A partial never writes a `.truth`
element **(test)** nor types a tag's words, and a `.truth` element never
carries `data-truth`. With no script, the document layer (`base.css`) shows the same
words from the attribute, so Files view and the no-script page carry every tag.

### 2.8 Other attributes and marks

- `data-copy="<text>"`: a copy button's text, the last attribute of its element
  (build; site-check reads it there).
- `data-label`: what the truth ledger calls an element (build).
- `data-scene="<id>"`: the element plays a recorded scene from
  `docs/static/scenes.js` and is tagged `recorded`; its source content is the
  Files view fallback, holding both of the scene's outcome lines verbatim
  (site-check assertion 9). The id is one of the scenes' ids **(test)**.
- A marked block, where a later step writes into a partial it does not own:
  `<!-- <name>:start -->` and `<!-- <name>:end -->`, each once, in that order
  **(test)**. The atlas leaves `gardener`.
- A `<summary>` outside the FAQ carries a class (build).

### 2.9 What the runtime may add

The director may set `hidden="until-found"` on content inside a beat that has
not shown yet, where the browser has it, so find-in-page reaches every word and
a match resolves the beat. The runtime may update `data-truth` (section 2.4),
set `data-state` on a `.board-step`, and toggle `hidden` on branch beats.
Sources never carry `hidden="until-found"`.

### 2.10 The template

`landing/worlds/_template.html` is a world partial that uses every rule above.
A name beginning with `_` is never a world, so the page never holds it; the
contract test builds a copy of it as world `09-example` to prove it passes.
Copy it to start a world.

## 3. CSS

### 3.1 Files

The order and bundles are the build's (README, "Where inputs go"):
`w/base.css` is tokens, base, document, hud, prompt and stage; `w/worlds.css`
is each world's `css/worlds/<id>.css` in world order, then long and return.

### 3.2 The document's attributes

`boot.js` sets these on `<html>` before first paint, and the director keeps
them current. CSS keys on them and on nothing else of the director's.

| Attribute | Values |
|---|---|
| `data-js` | `on` once script runs |
| `data-theme` | `dark` or `light` when chosen; absent follows the OS |
| `data-os` | `unix` or `windows` (site-check assertions 12 and 13) |
| `data-view` | `sky` or `files` |
| `data-tier` | `document`, `lite`, `full`, `max` |
| `data-sound` | `off`, `armed`, `on`, `hidden`, `interrupted` |

### 3.3 Tokens

`css/tokens.css` defines exactly these custom properties, all on `:root`, the
themed ones again under `[data-theme="light"]` and the light media query
**(test, both ways)**. The tokens step sets their values; the names are
frozen.

- Chrome, themed: `--paper` is the page's background and `--ink` its text, as
  `docs/static/site.js` reads `--paper` for the browser's toolbar color.
- Worlds: every world has `--<id>-zenith`, `--<id>-horizon` and `--<id>-ground`
  (the ground's ink), and a few have more. The scene's palette follows the
  story, not the theme; only `--atlas-paper`, `--atlas-star-ink` and
  `--home-horizon-light` exist for the light theme.
- Every world and star token holds one color as `oklch(L C H)` with three plain
  numbers (L from 0 to 1), never a `var()` or a `calc()`, because the stage
  reads them with `getComputedStyle` and parses that form **(test)**.

```tokens
--paper
--ink
--ink-muted
--raised
--rule
--focus
--link
--gold
--gold-ink
--star-constraint
--star-convention
--star-decision
--star-gotcha
--star-runbook
--star-protocol
--star-reference
--star-refuted
--star-stage
--monday-zenith
--monday-horizon
--monday-ground
--tuesday-zenith
--tuesday-horizon
--tuesday-ground
--wednesday-zenith
--wednesday-horizon
--wednesday-ground
--night-zenith
--night-horizon
--night-ground
--fleet-zenith
--fleet-horizon
--fleet-ground
--fleet-ground-b
--fleet-ground-c
--border-zenith
--border-horizon
--border-horizon-b
--border-ground
--border-ground-b
--atlas-zenith
--atlas-horizon
--atlas-ground
--atlas-paper
--atlas-star-ink
--observatory-zenith
--observatory-horizon
--observatory-ground
--home-zenith
--home-horizon
--home-horizon-light
--home-ground
--font-voice
--font-matter
--type-headline
--type-world
--type-body
--type-matter
--type-small
--leading-headline
--leading-body
--leading-matter
--width-headline
--width-world
--width-body
--weight-headline
--weight-world
--weight-body
--tracking-headline
--measure
--space-1
--space-2
--space-3
--space-4
--space-5
--space-6
--space-7
--hairline
--target
--horizon
--horizon-phone
--scene-phone
--crossing
--dur-lift
--dur-rain
--dur-evaporate
--dur-meteor
--dur-crossfade
--dur-fade-in
--ease
--z-stage
--z-document
--z-hud
--z-sheet
```

A world's CSS may set its own custom properties, under its scope (below), and
never on `:root`.

### 3.4 Scope

A world's CSS only styles under `[data-world="<id>"]`: every selector in
`css/worlds/<id>.css`, inside `@media`, `@supports`, `@container` and `@layer`
too, begins with that attribute selector, written with double quotes, and its
`@keyframes` names begin with `<id>-`. Nothing else stands at its top level (no
`@font-face`, `@property` or `@import`) **(test)**. A world never styles the
chrome, another world or a shared class outside its section.

### 3.5 Shared classes and their DOM

The names are frozen; `base.css` (the tokens step) styles them, all working
without script.

| Class | DOM |
|---|---|
| `.world` | the world's `<section>` (2.2) |
| `.session` | a second session's element (2.3) |
| `.pane`, `.pane-head`, `.pane-body` | one agent's terminal window (2.6) |
| `.line` | one pane line, a `<p>` or a `<pre>` (2.6) |
| `.chip` | a small pill: `<button type="button" class="chip">` when it acts, `<span class="chip">` when it only shows. A prompt chip carries `data-chip="send"` (sends its text) or `data-chip="own"` (focuses the input); the HUD's rule chip is `<span class="chip chip-rule">` |
| `.prompt`, `.prompt-label`, `.prompt-input`, `.prompt-chips`, `.prompt-send` | the prompt bar (3.6) |
| `.truth` | a truth tag (2.7) |
| `.doubt`, `.doubt-q`, `.doubt-a` | `<details class="doubt" open><summary class="doubt-q">Claude Code already has a memory.</summary><div class="doubt-a">the existing answer</div></details>`: open in the source so the no-script page and Files view show the answer, closed by script in Sky view |
| `.seam`, `.seam-line` | a crossing (2.5) |
| `.card`, `.card-head`, `.card-text`, `.card-actions` | a file as stored: `<article class="card" data-truth="real-file"><p class="card-head">memory/page/never-force-push-main.md</p><pre class="card-text">frontmatter and body</pre><p class="card-actions">buttons</p></article>` |
| `.board`, `.board-step` | the plan board: `<ol class="board" data-truth="live"><li class="board-step" data-step="1" data-after="">title</li></ol>`; `data-after` is the comma-separated steps it waits on, and the runtime sets `data-state` (`blocked`, `ready`, `claimed`, `done`). The titles come from `w/data/board.json` |
| `.star` | a star's DOM twin (section 4.7) |
| `.sr-only` | visually hidden, read by screen readers |

### 3.6 The prompt bar's shell

`frame.html` carries it, once, and `prompt.mount()` takes it **(test)**:

```html
<form class="prompt" id="prompt" action="#" hidden>
  <label class="prompt-label" for="prompt-input">Tell the agent</label>
  <input class="prompt-input" id="prompt-input" name="prompt" type="text" enterkeyhint="send" autocomplete="off" spellcheck="false">
  <div class="prompt-chips" id="prompt-chips" role="group" aria-label="Suggested prompts"></div>
  <button class="prompt-send" type="submit">Send</button>
</form>
```

It is `hidden` until `prompt.mount()` removes the attribute, so the no-script
page never shows a form that does nothing. The chips are `.chip` buttons the
bar puts in `#prompt-chips`. The label's words are the copy deck's. The live
region core announces into is `frame.html`'s `[data-announce]` element.

## 4. Module APIs

Conventions: `-> off` means the call returns a function that undoes it (stops
listening, removes the binding). Functions marked `-> Promise` return one. A
frozen value is `Object.freeze`d. Kinds in the blocks: `function`, `object`
(an `object` may be `null` where the text says so), `string`, `number`,
`boolean`. A member listed under an object makes that object a plain object
whose own keys are exactly the listed members.

Stubs: a stub function does nothing and returns `undefined`, except that a
function documented `-> off` returns a function that does nothing, and one
documented `-> Promise` returns a Promise resolved with `null` (or `[]` where
it resolves to a list). Values are inert defaults of their kind. Four pieces of the core
stub work from the start, because the stage and the sound engine are built and
measured against them before the director lands: `frame` (request, release,
each), `idle`, `sound.unlock()` and `hash`. The core stub also starts the
extras whose trigger is `load` at the first idle slice in the page, as the
placeholder core did.

### 4.1 core

```exports w/core
director           object
director.state     object
director.resolve   function
director.count     function
director.setRule   function
director.setTools  function
director.replay    function
frame              object
frame.request      function
frame.release      function
frame.each         function
idle               function
tier               object
tier.current       string
tier.govern        function
tier.onChange      function
announce           function
prefs              object
prefs.names        object
prefs.get          function
prefs.set          function
prefs.onChange     function
keys               object
keys.enabled       boolean
keys.bind          function
keys.list          function
travel             function
extra              function
on                 function
sound              object
sound.state        string
sound.preference   string
sound.context      object
sound.set          function
sound.onChange     function
sound.unlock       function
model              object
bus                object
TRUTH              object
hash               function
```

```js
director.state                       // the current state (section 7), frozen; a new object after every change
director.resolve(beat, { by, outcome }) -> boolean   // an act resolves a beat; false when it had already resolved
director.count(what, n = 1)          // what: "relay" | "incident"; counted before or since the save by when it happens
director.setRule(text)               // the visitor's rule as they told it (capped at 120 characters)
director.setTools([a, b])            // the visitor's two tool names, set in the border world
director.replay()                    // "Replay the story": clears outcomes, counts and choices; stores nothing, removes nothing

frame.request(reason)                // a reason is a string; frames run while at least one is live
frame.release(reason)                // releasing the last reason cancels the next frame
frame.each(fn) -> off                // fn(time) once per frame, time as requestAnimationFrame gives it
idle(fn)                             // fn() once, at the next idle slice: requestIdleCallback where it exists, else setTimeout.
                                     // One slice of work per call; call idle again for the next

tier.current                         // "document" | "lite" | "full" | "max" (senses, Tiers)
tier.govern(level)                   // the frame governor's verdict: "lite" (for the rest of the visit), "full" or "max";
                                     // capability and preference still bound it
tier.onChange(fn) -> off             // fn(tier)

announce(text)                       // one polite live region ([data-announce]); every beat and every cue has a sentence

prefs.names                          // the eight preference keys (section 6.2), frozen, in that order
prefs.get(key) -> string | object | null      // extras is parsed: an object keyed by setting id
prefs.set(key, value)                // writes only the eight keys; a write is the visitor's own change
prefs.onChange(fn) -> off            // fn(key, value), from this document and from others (the storage event)

keys.enabled                         // single-key shortcuts on (preference keys)
keys.bind(chord, fn, { label }) -> off   // fn(event); label lists it in the help sheet
keys.list() -> [{ chord, label }]

travel(world) -> Promise             // one history.pushState per travel; resolves on arrival
extra(name) -> Promise<module | null>
on(event, fn) -> off                 // event: "beat" | "world" | "claim" (below)

sound.state                          // "off" | "armed" | "on" | "hidden" | "interrupted": the one state every reader uses
sound.preference                     // "on" | "off" (preference sound)
sound.context                        // the document's AudioContext once unlocked, else null
sound.set(state)                     // audio.js reports hidden, interrupted, and the watchdog's return to armed
sound.onChange(fn) -> off            // fn(state, previous)
sound.unlock() -> AudioContext | null

model                                // the document's model (section 4.2), opened by core at boot; null before that
bus                                  // the document's bus (model.channel()); null before boot
TRUTH                                // section 2.7, frozen
hash(text) -> number                 // 32-bit FNV-1a of the UTF-8 bytes: sky.json's hash, a visitor's star's
                                     // place and its pitch (sky.js and audio.js both call this one)
```

Chords, for `keys.bind` and the `key:<chord>` trigger: modifiers `mod` (Cmd
on macOS, Ctrl elsewhere), `ctrl`, `alt`, `meta` and `shift`, joined by `+`
before the key, which is `KeyboardEvent.key` lowercased (`space` for a space):
`/`, `m`, `1`, `?`, `escape`, `arrowdown`, `mod+k`, `shift+w`. `ctrl`, `alt`,
`meta` and `mod` must match exactly; `shift` must be held when named and is
ignored when not, so `?` matches the key that types it. A chord with no
modifier but `shift` is a single-key shortcut: it never fires while focus is in
a text field or `ctrl`, `alt` or `meta` is held, and the `keys` preference
turns them all off. Arrows, space, Enter and Escape keep their native meaning.

Events for `core.on`:

| Event | Payload | When |
|---|---|---|
| `beat` | `{ beat, by, outcome }` | a beat resolved (`by`: `visitor` or `default`) |
| `world` | `{ world, phase }` | `phase` `approach` (the visitor nears it: its module loads, `world:<id>` fires) or `enter` (its section takes the view) |
| `claim` | `{ task, session, won, holder }` | a claim attempt in any document, won or refused |

`sound.unlock()` creates the document's AudioContext if there is none and calls
`resume()` on it, synchronously, inside the gesture's handler and before any
`await`; it is the only place the context is constructed (site-check assertion
23). It is called only from a click, key or pointer handler: the sound switch,
the sound choice in Monday, "Tap to resume sound", and the armed one-time
listeners. The director step adds the rest: it sets the preference and the
state to on, imports `w/audio` and calls `start(ctx)`; with the preference on
at load it arms one-time `pointerup`, `keydown` and `click` listeners and
fetches `w/audio` at idle. The switch decides, never `ctx.state`. Core moves
between off, armed and on by itself; `audio.js` reports hidden, interrupted
and the watchdog's return to armed through `sound.set`.

`travel(world)` adds one history entry per travel, never one per scroll, so
Back returns to where the visitor was. Arriving at a world by address (a link,
a reload, Back) counts as having scrolled there: earlier beats resolve by
default, and nothing is stored.

### 4.2 model

```exports w/model
open      function
channel   function
STRINGS   object
```

```members w/model open()
installed           boolean
session             object
install             function
uninstall           function
startSession        function
write               function
read                function
list                function
remove              function
recall              function
briefing            function
match               function
tasks               object
tasks.add           function
tasks.ready         function
tasks.claim         function
tasks.release       function
tasks.done          function
tasks.list          function
handoff             object
handoff.make        function
handoff.read        function
handoff.accept      function
handoff.ignore      function
events              function
visit               object
markVisit           function
onChange            function
releaseAll          function
STRINGS             object
```

```js
open({ storage, bus, locks, now, random, corpus }) -> model
//   storage: getItem, setItem, removeItem, key(i), length (localStorage)
//   bus:     post(message), on(type, fn) -> off (channel())
//   locks:   request(name, options, callback) -> Promise (navigator.locks)
//   now:     () -> milliseconds since the epoch;  random: () -> [0, 1)
//   corpus:  optional, () -> Promise<files of w/data/corpus.json>; without it recall reads the visitor's files only
channel() -> bus                     // BroadcastChannel("seamless"); where it is missing, post does nothing and
                                     // onChange still hears other documents through the storage event (no key of its own)

model.installed                      // a store exists
model.session                        // this document's session, or null before startSession
model.install() -> [keys written]    // creates seam.db; moves nothing: the caller then writes what the visitor saves
model.uninstall({ purge })           // removes seam.db; purge also removes the memory files (seamlessd uninstall [--purge])
model.startSession({ client, world }) -> { name: "web/3f2a9c1b", client, world, started }   // one per document
model.write({ kind, name, description, body, supersedes }, { illustration }) -> memory      // memory_write
model.read(name) -> memory | null
model.list() -> [memory]             // live memories, stored and illustrations, newest first
model.remove(name)                   // sets invalid_at
model.recall(query, { limit }) -> Promise<[hit]>   // BM25 over the visitor's files and the corpus
model.briefing({ client }) -> string // the <seam-briefing> block, in the product's strings
model.match(prompt) -> string        // the <seam-recall> block for a prompt, or "" when nothing matches
model.tasks.add({ id, title, after }) / ready() / claim(id) -> Promise<{ won, holder }> / release(id) / done(id) / list()
model.handoff.make({ world, rule }) -> string     // a link whose fragment is #sky= and a versioned payload of at most 2 KB
model.handoff.read(fragment) -> payload | null    // validated, text only
model.handoff.accept(payload) -> [memory]         // the visitor's consent to store; the caller has called install()
model.handoff.ignore()
model.events() -> [event]            // the last 50 events (seam.db once a store exists, memory before)
model.visit                          // { at, world } from seam.db, or null
model.markVisit({ world })           // writes the visit record into seam.db; nothing before a store exists
model.onChange(fn) -> off            // fn(change): local changes and changes made by other documents
model.releaseAll()                   // drops this document's claims: the page and each pane call it on pagehide and after 30 s hidden
model.STRINGS                        // the same object as the module's STRINGS
```

**Two layers.** A memory is either a file in the store or an illustration
held in memory. An illustration is listed with `illustration: true`, drawn and
tagged as one, never stored, never part of a handoff, and gone at the next
load. Before a store exists every write is an illustration. Once one exists, a
write is stored unless `{ illustration: true }` is asked for, and two callers
always ask: a beat that resolves by default, and a staged passage (the
observatory's fleet, the gardener's example card). So the visitor's folder
only ever holds what they saved by their own act. An illustration that
supersedes a stored memory changes what `list()` shows and never the file; a
stored write replaces an illustration of the same name. `handoff.make` carries
stored memories only, except that while nothing is stored it carries the one
memory the caller names: the visitor's rule.

A `memory` carries the product's frontmatter (CLAUDE.md, "Memory frontmatter"):
`id` (a ULID), `kind`, `name`, `description`, `project: page`, `created`,
`valid_from`, `invalid_at`, `superseded_by`, `source_session`,
`model: none (scripted agent)`, `tags`, plus `body`, `text` (the file as
stored) and `illustration`. A `hit` is `{ name, kind, description, created,
path, source: "page" | "corpus", score }`.

A `change` is `{ type, remote, ... }`, `remote` true when another document
made it: `install`, `uninstall` (`purge`), `write` (`name`, `illustration`),
`remove` (`name`), `claim` (`task`, `session`, `won`, `holder`), `release`
(`task`, `session`), `done` (`task`), `session` (`name`, `client`, `world`,
`live`), `handoff` (`accepted`).

**Reserved for the model step:** `STRINGS`' values. Its keys are below; the
gates step compares each value with the Go source it names. The model step's
plural fix in the product decides the header's exact form, and it may replace
`briefingHeader` with the keys that form needs, writing them here before the
gates step lands.

```keys w/model STRINGS
briefingOpen
briefingClose
briefingHeader
constraintsHeading
conventionsHeading
findingsHeading
recallOpen
recallLine
recallClose
claimRefused
claimRefusedFormat
ageNow
ageMinutes
ageHours
ageDays
```

| Key | The product's text, 2026-11-28 | Source |
|---|---|---|
| `briefingOpen`, `briefingClose` | `<seam-briefing>`, `</seam-briefing>` | `internal/retrieve/briefing.go` |
| `briefingHeader` | `Seam project: %s -- %d memories%s, %d recent findings.` | `internal/retrieve/briefing.go` (before the plural fix) |
| `constraintsHeading`, `conventionsHeading`, `findingsHeading` | `Constraints (binding for every session):`, `Conventions (project-local choices):`, `Recent findings:` | `internal/retrieve/briefing.go` |
| `recallOpen`, `recallLine`, `recallClose` | `<seam-recall>Seam has possibly relevant memories:`, `- %s (%s): %s`, `Read with memory_read before re-deriving.</seam-recall>` | `internal/retrieve/prompt.go` (renderPromptRecall) |
| `claimRefused`, `claimRefusedFormat` | `task already claimed`, `%w: task %q held by %q` | `internal/store/tasks_claim.go` |
| `ageNow`, `ageMinutes`, `ageHours`, `ageDays` | `just now`, `m`, `h`, `d` | `internal/retrieve/retrieve.go` (humanAge) |

### 4.3 agent

```exports w/agent
registerScript   function
run              function
pane             function
intent           function
scene            function
onLine           function
LINES            object
SOURCES          object
INTENTS          object
```

```js
registerScript(world, beats)         // a world module's beats (section 5); core calls it when the world loads
run({ beat, prompt, by }) -> Promise<string | null>   // one turn: the beat's script resolves it and its outcome is returned;
                                     // a turn for a beat already resolved is answered by the intent table, and gives null
pane(element) -> pane                // { element, client, say(line) -> Element, clear() }
intent(text, { world, seamless }) -> { name, arg }    // the intent table: pure
scene(pane, id) -> Promise           // plays a recorded scene from scenes.js into a pane, verbatim, its lines from: recorded
onLine(fn) -> off                    // fn({ world, pane, line }) after a line renders (the ground's write head listens)
```

A **line** is `{ type, text, from }` (`LINES`, `SOURCES`). A **turn**, what a
beat's script receives, is `{ beat, world, by, prompt, intent, illustration,
pane, say }`: `prompt` is the text sent (or `null`), `intent` is
`intent(prompt)`, `pane` is the pane the beat sits in (else the world's first),
`say(line)` prints into it, and `illustration` is `true` when `by` is
`"default"` or no store exists. A script passes `{ illustration:
turn.illustration }` to every `model.write`, which is the two-layer rule in one
place.

Telling is not saving (mechanics, section 4): until `wednesday.save` has
resolved (director state `seamless`), `tell` tells that world's agent and
writes nothing, and a typed `save` or `recall` is answered "This agent has no
Seamless yet. It arrives on Wednesday." with a chip that goes there. After it,
`tell` and `save` both call `memory_write`; when the save resolved only by
default, that write is an illustration, with "Save for real" beside it. The
first write to storage always goes through a button, never through typed text
alone.

```values w/agent LINES
prompt
agent
call
result
system
```

```values w/agent SOURCES
visitor
live
recorded
illustration
```

```values w/agent INTENTS
tell
save
recall
claim
forget
supersede
go
help
install
ls
cat
unknown
```

### 4.4 prompt

```exports w/prompt
mount     function
offer     function
fill      function
send      function
onSend    function
focus     function
retract   function
restore   function
```

```js
mount(form)                          // takes the shell (3.6) and removes its hidden attribute
offer({ text, chips })               // the current beat's default prompt (or null) and up to three chips, placeholders
                                     // filled ("{own}" stays as is: the write-your-own chip)
fill(progress)                       // scroll-to-type: shows the first part of the offered text, 0 to 1
send(text, by)                       // by: "visitor" | "default"; a chip tap is the visitor's
onSend(fn) -> off                    // fn({ text, by }); the director is the listener that turns it into agent.run
focus()                              // the "/" key
retract(sentence)                    // the bar steps aside with one line ("Nothing needs you right now.")
restore()
```

Focusing the input or tapping a chip takes over from scroll-to-type at once.

### 4.5 hud

```exports w/hud
mount        function
setRule      function
dropRule     function
addSetting   function
refresh      function
```

```js
mount(header)                        // takes the frame's header
setRule(text)                        // shows the rule chip
dropRule()                           // leaves the rule chip behind at a seam
addSetting({ id, label, sheet, get, set }) -> off   // sheet: "sound" | "quality"; a flourish's own switch
refresh()                            // reads director state and the model again (core calls it on beat, world, claim and model changes)
```

The counters (relays, incidents, memories; "relays since saving" after the
save) are drawn from director state's `tally` and the model; no world sets a
counter. A world reports a relay or an incident with `director.count`. A
setting added with `addSetting` keeps its value under the `extras` preference,
keyed by its `id`: the HUD reads `get()` to draw the switch and calls
`set(value)` when the visitor flips it, and the flourish writes
`prefs.set("extras", ...)` then.

### 4.6 stage

```exports w/stage
registerWorld   function
camera          object
camera.tilt     function
camera.pose     object
lift            function
rain            function
evaporate       function
meteor          function
crossing        function
still           function
governor        function
```

```js
registerWorld(world)                 // a world module (section 5); core calls it when the world loads
camera.tilt(to) -> Promise           // to: "sky" | "ground"; a cut under reduced motion and in the tiers that show stills
camera.pose                          // { horizon, tilt } as drawn now
lift(from, to) -> Promise            // a pane line's letters rise into a star: from an Element or a DOMRect, to a memory name or a DOMRect
rain(from, to) -> Promise            // starlight turns back into letters: from a memory name or a DOMRect, to an Element or a DOMRect
evaporate(world) -> Promise          // a session's ground lifts off, far to near
meteor(from) -> Promise              // an unsaved line crosses the sky and burns out
crossing(type, progress)             // type: "seam" | "seamless"; progress 0 to 1 through the crossing
still(world, { shape, theme }) -> Promise   // the ?still=<world>&shape=<desktop|phone>&theme=<dark|light> hook: poses look.still
governor(state, sample) -> state     // pure: sample is { interval, work } in ms; the frame governor (senses, Tiers)
```

Every effect works in every tier: in `full` and `max` it is drawn, and in
`document` and `lite` it is a crossfade with the same announced sentence. Each
resolves when it ends. **Reserved for the stage renderer step:** the fields of
the governor's `state`.

### 4.7 sky

```exports w/sky
stars       function
pick        function
ring        function
setOrigin   function
twin        function
```

```js
stars() -> [star]                    // { name, kind, x, y, mine, illustration }: x and y in CSS px of the viewport
pick(x, y) -> star | null            // for the pointer and the keyboard
ring(name, on = true)                // the hairline ring: the visitor's own stars, a superseded one dimmed to a ring
setOrigin(x, y) | setOrigin(null)    // draw the field from a screen-space origin (the windows flourish), or none
twin(name) -> Element | null         // the star's DOM twin
```

Each of the visitor's stars, and in the atlas every star, has a DOM twin:
`<button type="button" class="star" data-star="<name>" data-kind="<kind>">`,
placed where the sky draws the star, focusable, named for a screen reader. In
the full tiers it is invisible and serves the keyboard and screen readers; in
the tiers that show stills (`document`, `lite`) it is the star itself, drawn
with its ring over the still, so the first star rises for a visitor who never
gets a canvas. Placement: `x` by `created` across the corpus's span, `y` by the
kind's band (`w/data/sky.json`'s `kinds`) with jitter from `core.hash(name)`.

### 4.8 ground

```exports w/ground
layer     object
compact   function
effect    function
```

```js
layer                                // what the stage draws the ground and the letters with
compact(world, amount)               // compaction: the ridge sinks and the rows squeeze, amount 0 to 1
effect(name, from, to) -> Promise    // "lift" | "rain" | "evaporate" | "meteor": stage's effects call this
```

The ground grows a row as each pane line renders (it listens to
`agent.onLine`); its rows are the world's pane lines and `ground.lines` from
the world module. **Reserved for the stage renderer step:** the members of
`layer`, the interface by which the stage draws the ground, written here when
the renderer lands and before the ground step builds on it.

### 4.9 audio

```exports w/audio
start           function
cue             function
setKey          function
setGround       function
seam            function
crossing        function
briefing        function
registerPatch   function
```

```js
start(ctx) -> Promise                // takes the context core.sound.unlock() created; this module never creates one
cue(name, data)                      // a phrase scheduled whole on the context clock; data may carry { pan } (-1 to 1)
setKey(key)                          // a world's id (its own key, before the sky) or "home" (the shared key, from the save on)
setGround(height)                    // 0 to 1: the drone's fullness follows the ground's height
seam(on)                             // true silence while true
crossing(progress)                   // 0 to 1 through a seamless crossing
briefing(memories)                   // [{ name, kind }] in briefing order: their pitches, descending
registerPatch(id, patch)             // a world's patch (js/audio/<id>.js, default export), or any other id (the ensemble's parts)
```

Cue names a pane sends on the bus and the page plays: `tick` (a tool call),
`won` (a claim won), `refused` (a claim refused). The engine's own: `bell` (a
star; `{ name }`), `keys` (a keystroke of the tune; `{ text, index }`), `tune`
(the rule's tune; `{ text }`), `meteor`, `hands-off`, `finale`. Every cue has
its sentence in the live region. **Reserved for the sound engine step:** the
fields of a `patch`, and any cue names it adds, written here before a world
step writes its patch.

### 4.10 extras

A module under `js/extras/` opens with `// when: <trigger>[, <trigger>...]`
and may add `// if: <one JavaScript expression>`. The build turns those lines
into `w/extras.js`, one frozen row per extra:
`{ name, when: [triggers], test: () => (<if, or true>), load: () => import("w/extras/<name>") }`
(README, "What the build generates"), and fails on a trigger it does not know.

| Trigger | Fires |
|---|---|
| `load` | the first idle slice after first paint |
| `store` | at load, when a store exists |
| `link` | at load, when the fragment begins `#sky=` |
| `hello` | another document says hello on the bus |
| `world:<id>` | the visitor approaches that world |
| `key:<chord>` | that chord (section 4.1) |
| `event:<name>` | that window event |
| `call` | only when another module asks `core.extra(name)` |

Core arms each trigger in the page without polling and without a frame. When
one fires and `test()` holds, core imports the module once and calls its
default export once, `default({ trigger, detail })`, where `detail` is the
hello message, the KeyboardEvent, the Event, or `{ world }`. A module is
started at most once per document, however many of its triggers fire.
`core.extra(name)` imports the module and resolves to it, or to `null` when
the table has no such row or its `test()` fails; when the row lists `call`, it
also starts the module (once) before resolving. An extra may export more than
its default: the windows flourish's `pane(ctx)` is what a pane calls.

Extras hear the director through `core.on("beat" | "world" | "claim", fn)`,
the model through `model.onChange`, and sound through `core.sound.onChange`.
They add switches with `hud.addSetting`, write into marked blocks (2.8), and
edit no hub. Cutting a flourish is deleting its files.

## 5. The world module

`js/worlds/<id>.js`, imported by core as the visitor approaches the world and
handed to `stage.registerWorld`, `agent.registerScript(id, beats)` and the
sound engine. Its default export has exactly these keys **(test)**:

```js
export default {
  id: "monday",                      // equals the file name and the partial's id
  ground: {                          // what the ground is made of (senses, The ground)
    face: "mono",                    // "mono" | "mono-italic" | "sans" | "sans-condensed"
    size: 15,                        // CSS px at the nearest row
    leading: 1.5,
    ink: "--monday-ground",          // a token name
    shape: "flat",                   // "flat" | "ridge" | "separate" | "split" | "world" (glsl/worlds/<id>.glsl)
    lines: [],                       // rows beyond the pane's own: the recorded scene's text, in order
  },
  look: {                            // the picture; colors come from the world's tokens
    horizon: 0.6,                    // the horizon's height from the top, as a fraction
    turn: 0,                         // degrees the field turns across the world (the night: 12)
    still: { beat: "monday.tell", progress: 1 },   // the still pose: a moment of the story
  },
  sound: { key: "D" },               // the world's own key before the sky
  beats: {                           // the script: one function per beat id of this partial
    "monday.tell": async (turn) => "told",          // returns the outcome; nothing returned is "done"
  },
};
```

`look.still.beat` and every key of `beats` are beats of this world's partial
**(test)**. The tiers that show stills draw the still captured at that pose;
the capture sets it through `stage.still`. **Reserved for the stage ground
step and the sound engine step:** further fields inside `ground` and `sound`
respectively, written here before a world step writes its module; the names
above hold.

## 6. The bus and storage

### 6.1 Bus messages

One `BroadcastChannel("seamless")` per document, `core.bus`. A message is an
object whose `t` names its type and whose `from` is the sender's session name;
a document never hears its own. There is no clock message: one audio context
has one clock.

| `t` | Fields | Sent |
|---|---|---|
| `hello` | `from, client, world` | a document starts its session, and again on `pageshow` from the back-forward cache |
| `bye` | `from` | on `pagehide` |
| `write` | `from, key` | the store changed: `key` is the storage key written or removed (illustrations are never sent) |
| `go` | `from, task, at` | the director starts a race: each document claims at `at`, about 120 ms ahead on the shared wall clock (`Date.now()`) |
| `claimed` | `from, task` | the winner of a claim |
| `released` | `from, task` | a claim given up (done, released, or the document leaving) |
| `cue` | `from, name, data` | a pane's event for the page to sound: `tick`, `won`, `refused` |
| `geometry` | `from, x, y, w, h` | the windows flourish: `screenX`, `screenY`, `innerWidth`, `innerHeight` in screen units, at most ten a second while they change. The page sends the first; a pane that receives one asks `core.extra("windows")` and answers through its `pane(ctx)` |

### 6.2 Storage keys

Nothing under `seamless/` is written before the visitor saves (`wednesday.save`
or "Save for real") or accepts a handoff. Saving writes two keys. Every write
of these two kinds goes through `model.js`:

| Key | Holds |
|---|---|
| `seamless/memory/page/<name>.md` | one memory file, the product's markdown with frontmatter |
| `seamless/seam.db` | JSON: sessions, tasks, the visit record, the last 50 events |

Preferences may be written at any time, only when the visitor changes one, and
only through `core.prefs`. They are bare keys; `theme` and `os` are shared with
the docs and keep the docs' values:

```values w/core prefs.names
theme
os
sound
volume
view
quality
keys
extras
```

| Key | Values (absent is the default) |
|---|---|
| `theme` | `dark`, `light` (absent follows the OS) |
| `os` | `macos`, `linux`, `windows`, `all` (the docs' vocabulary; the landing folds macos and linux to `unix`) |
| `sound` | `on`, `off` (absent is off) |
| `volume` | `0` to `100` (absent is 70) |
| `view` | `sky`, `files` (absent is sky) |
| `quality` | `auto`, `still`, `lite`, `full` (absent is auto) |
| `keys` | `on`, `off`: single-key shortcuts (absent is on) |
| `extras` | JSON, an object keyed by a flourish's setting id (`haptics`, `hdr`, `headphones`) |

Nothing else: no other localStorage key, no sessionStorage, no cookie, no
IndexedDB, no Cache Storage, no service worker. The old `seamless.visit` and
`seamless.reading` are gone; the visit record lives inside `seam.db`. The
colophon lists every key.

## 7. Director state

`core.director.state`, a frozen object that is a pure function of the model
plus the choices so far, so scrolling back and forth cannot desynchronize
anything. The HUD, the tally at Home and every world read it; only the director
writes it, through the acts in section 4.1.

```keys w/core director.state
world
beat
progress
outcomes
rule
tools
seamless
stored
sky
acted
tally
tally.relays
tally.relays.before
tally.relays.since
tally.incidents
tally.memories
tally.claims
tally.claims.attempts
tally.claims.won
tally.claims.refused
tally.claims.double
```

| Field | Is |
|---|---|
| `world`, `beat`, `progress` | the world and beat in view, and the progress through that beat's range (0 to 1); `null`, `null`, `0` above the first |
| `outcomes` | `{ "<beat>": { by, outcome } }` for every resolved beat |
| `rule` | the visitor's rule as they told it, without its "Remember:" (default `never force-push main.`) |
| `tools` | the visitor's two tool names (default `["Claude Code", "Codex"]`), set in the border world, read at Home; never stored |
| `seamless` | `wednesday.save` has resolved, by the visitor or by default: from here the agents have Seamless |
| `stored` | a store exists (`model.installed`) |
| `sky` | looking up is unlocked: a star exists, and a default save counts |
| `acted` | the visitor resolved a beat themselves; the tally is tagged `live` when true and `illustration` when not |
| `tally.relays.before`, `tally.relays.since` | times the rule was repeated to an agent after the first telling, before the save and since it |
| `tally.incidents` | what went wrong for want of the rule (Tuesday's force-push) |
| `tally.memories` | memories written, stored or illustrated, from the model's events |
| `tally.claims.attempts`, `.won`, `.refused`, `.double` | claim attempts and their results in every document; `double` counts a claim won while another document held the same task, and stays 0 |

The tally keeps no counter of its own: these are the director's state, which
the HUD and the race already show.

## 8. Where the task and the build disagreed

The task that asked for this file (01M8J5ZKY9NS590CC7KQCRJRT8) and the build
the scaffold step left differed in a few places. The build wins, except where
noted.

- `data-default` and `data-chips` were listed as required attributes. The build
  requires neither, and a beat that only plays (`monday.use`) has no prompt to
  offer, so both are optional (2.4).
- A world's `enter` and `client` were validated and then dropped, so the page
  could not read them without restating them in every partial. The build now
  writes them, and `data-title`, onto the section (2.2). This is the one
  change this step made to `build.py`.
- `idle` was to be `setTimeout` alone in the stub; it uses
  `requestIdleCallback` where it exists, as its contract says, because that is
  no larger.
- The task named three working pieces of the core stub. `hash` is a fourth:
  `sky.js` and `audio.js` are built against the stub before the director lands,
  and a visitor's star must be placed and pitched by the same function that
  made `sky.json`'s hashes.
- A few names the task did not list are here because two steps share them:
  `core.on`, `core.model`, `core.bus`, `core.TRUTH`, `core.hash`,
  `director.count`, `prefs.names`, `frame.each`, `model.channel`,
  `model.session`, `model.events`, `model.visit` and `model.markVisit`,
  `agent.run`, `agent.onLine`, `agent.scene`, `hud.refresh`, `sky.twin` and
  `ground.layer`.
- The fleet step names `landing/worlds/04-fleet.board.json` for the board's
  titles. The build reads `data/board.txt` into `w/data/board.json` and ignores
  a `.json` among the partials: the titles live in `data/board.txt`.
- The Tuesday step says to set the relay and incident counters through `hud`.
  They are director state, so a world reports them with `director.count`, and
  the HUD draws them (4.5).
