# site-src: the new landing (plan one-sky)

The landing at thereisnospoon.org is being rebuilt as a small build: the
sources here, `build.py` to assemble them, and `--check` to hold the committed
output to them, the way the docs and `/example/` are held. Until the cutover
step, nothing here writes under `docs/`. Work here, and look at it with
`make site-preview`.

The design lives in the plan's notes (`notes_read slug=one-sky` lists them).
The interfaces two steps share are frozen in `CONTRACTS.md`: the world
partial, the CSS names, every module's exports, the bus, the storage keys and
the director state. Read it before writing a world, a module or a stylesheet.
This file says how to build, where each input goes and what the build makes of
it.

## Build, preview, test

```bash
make site-build     # python3 site-src/build.py --out site-src/.out (a preview tree; gitignored)
make site-preview   # site-build, then serve it over docs/ at http://127.0.0.1:8898/
make site-test      # node --test over site-src/test/**/*.test.mjs
make site-e2e       # site-build, then site-src/e2e/**/*.e2e.mjs (NODE_PATH from the caller)
make site-stills    # site-build, then site-src/capture.mjs
```

`build.py` (Python 3.9+, standard library only) has three modes:

- `--out DIR` writes a complete preview tree, including the preview-only inputs.
  It replaces DIR whole and refuses a folder it did not write, and any folder
  under `docs/`.
- `--check` builds the published set in memory and compares it with `docs/`,
  naming every changed or stray file. Until `docs/static/w/` exists it validates
  the tree, says there is nothing to compare, and exits 0.
- `--publish` writes the published set into `docs/`. It belongs to the cutover
  step, and after cutover to every change, committed with the change.

`--src DIR` and `--docs DIR` point the build at another tree (the tests use them).
Two builds of the same tree are byte-identical: nothing reads the clock, the
network or the environment.

`preview.py` serves the build, and every path the build did not write comes
from `docs/`, so `/docs/`, `/compare/` and the scenes resolve as they will after
cutover. It binds 127.0.0.1 only, sends `Cache-Control: no-store`, and prints
its address on its first line. `--port 0` picks a free port, for scripts.

## Where inputs go

Everything is found by where it lies. A step adds a file in the right folder
and never edits `build.py`. A name that begins with `_` (anywhere in its path),
and everything under `lab/`, is built for the preview only and never published.

| Source | Becomes |
|---|---|
| `landing/head.html` | the top of `index.html`, through `</head>` |
| `landing/frame.html` | the rest of `index.html`, from `<body>` to `</html>`; holds `{{RETURN}}`, `{{WORLDS}}` and `{{LONG}}` |
| `landing/return.html` | the return card, at `{{RETURN}}`, when present |
| `landing/worlds/NN-<id>.html` | a world, at `{{WORLDS}}`, in NN order (a `_name.html` here is a template, never a world) |
| `landing/long/*.html` | the long version, at `{{LONG}}`: compare, keys, faq, colophon, then any other by name |
| `landing/pane.html` | `static/w/pane.html`, when present (it must carry `noindex`) |
| `landing/_<name>.html` | `/_<name>.html`, preview only (the style plate) |
| `landing/curl.txt` | `/curl.txt` |
| `css/{tokens,base,document,hud,prompt,stage}.css` | `w/base.css`, the first paint, in that order |
| `css/worlds/<id>.css`, then `css/long.css`, `css/return.css` | `w/worlds.css`, in world order |
| any other `css/<name>.css` | `w/<name>.css`, its own hashed file (`pane.css`, `pages.css`, `print.css`, a flourish's own) |
| `js/boot.js` | inlined at `{{BOOT}}`, never fetched |
| `js/**/*.js` | `w/**/*.js`, named `w/<path>` in the import maps |
| `js/extras/<name>.js` | `w/extras/<name>.js`, never preloaded, started by `w/extras.js` (below) |
| `glsl/**/*.{glsl,frag,vert}` | `w/shaders.js`: `export default` an object keyed by the path under `glsl/` |
| `fonts/*`, `stills/*` | `w/fonts/*`, `w/stills/*` (`stills/manifest.json` stays here) |
| `og/og.png` | `/static/og.png`; anything else in `og/` is preview only, at `/og/` |
| `pages/<path>` | `/<path>`: the other pages, with their marks resolved |
| `lab/<path>` | `/lab/<path>`, preview only |
| `data/board.txt` | `w/data/board.json` |

Published outputs: `docs/index.html`, `docs/static/w/**`, `docs/static/og.png`,
`docs/curl.txt` and the pages. `docs/static/w/` belongs to the build entirely:
`--check` names any file in it that no source makes.

A world owns `landing/worlds/NN-<id>.html`, `css/worlds/<id>.css`,
`js/worlds/<id>.js`, `js/audio/<id>.js`, `glsl/worlds/<id>.glsl` and
`test/worlds/<id>.test.mjs`. A file under any of those folders whose id no world
has fails the build.

## What the build checks

In every world partial (and in the return card, the pane and the long version,
where they apply), each failure is named with its file and line:

- the partial opens with a frontmatter comment: `id`, `title` and `order`
  (required), `enter` (`seam` or `seamless`) and `client`. No other key is
  allowed. The id and the order must match the file name;
- one `<section data-world="<id>" id="<id>">`: a world's id is its anchor. The
  build writes `data-title`, and `data-enter` and `data-client` where the
  frontmatter has them, onto it, so a partial that writes them itself fails;
- every `figure`, `.pane` and `[data-beat]` has `data-truth`: `recorded`,
  `real-file`, `live` (read as "running in your browser") or `illustration`;
- every beat is `<prefix>.<name>`, unique on the page, with a `data-say`
  sentence. The prefix is the world's id, or a second session's name declared
  in the same partial with `data-session="<name>"` (world III's `thursday.*`),
  which may not be a world's id;
- `data-copy` is the last attribute of its element (site-check reads it there);
- a bare `<summary>` appears only in `landing/long/faq.html`.

It also refuses an unknown mark, a module importing something the build does
not make, a non-extra importing an extra statically, an extra without a
`// when:` line, and an FAQ answer that site-check could not read (a double
quote, or `</`).

## Marks

The build fills these in HTML (and `{{asset:...}}` in CSS). Write `&#123;&#123;` for
two literal braces.

| Mark | Is |
|---|---|
| `{{asset:<path>}}` | the stamped URL of `w/<path>` from this document: `static/w/base.css?v=1a2b3c4d` |
| `{{IMPORTMAP}}` | the `<script type="importmap">`: every file under `w/` by name, modules without `.js` |
| `{{PRELOAD}}` | `modulepreload` for `w/core` and what it imports statically, extras never |
| `{{BOOT}}` | the text of `js/boot.js`, to go inside a `<script>` |
| `{{FAQ_JSONLD}}` | the FAQPage's Question list, generated from `landing/long/faq.html` |
| `{{EXHIBIT}}` | night.exhibit's figure (below); once on the page while the night world exists |
| `{{EXHIBIT_WRITTEN}}`, `{{EXHIBIT_BRIEFED}}`, `{{EXHIBIT_DAYS}}` | 18 August, 20 November, 94: the exhibit's dates, so copy never types them |
| `{{CORPUS_COUNT}}` | how many memory files the corpus holds |
| `{{TRUTH_LEDGER}}` | the truth ledger table, once, in `landing/long/colophon.html` |
| `{{RETURN}}`, `{{WORLDS}}`, `{{LONG}}` | in `landing/frame.html` only |

Every hashed URL is `?v=` plus the first eight hex of the file's sha256, as
`scripts/site-stamp.sh` stamps the other pages. Import maps carry `./` or `../`
paths, as the spec requires. A module finds a data file's stamped URL with
`import.meta.resolve("w/data/sky.json")`.

## What the build generates

- `w/data/corpus.json`: `{files: [{path, project, name, kind, description,
  created, text}]}`, the memory files of `scripts/example/corpus/memory/`
  verbatim, oldest first: 24 files, July to November 2026, the earliest of
  2026-07-16.
- `w/data/sky.json`: `{span: {from, to}, kinds, stars: [{name, kind, project,
  created, path, x, band, hash}]}`. `x` runs from 0 (the oldest) to 1 (the
  newest). `band` indexes `kinds` (constraint, convention, decision, gotcha,
  runbook, protocol, reference, refuted, stage). `hash` is 32-bit FNV-1a of the
  name's UTF-8 bytes. A visitor's own star is placed and pitched by the same
  hash, so the sky and the score derive jitter and pitch from it the same way.
- `w/data/since.json`: `{releases: [{version, date, anchor, line}]}` from
  `docs-src/changelog.md`, newest first. `line` is the first feature, else the
  first entry, without its commit prefix. A release rewrites the changelog, so
  after cutover the changelog target must rebuild the site (the cutover step
  adds that).
- `w/data/board.json`: `{steps: [{id, title, after}]}` from `data/board.txt`:
  six real step titles of the plan, without their model tags.
- The exhibit: the memory `zsh-equals-expansion-breaks-bare-double-equals` as
  stored, beside the first block and the constraints of the corpus's briefing,
  with its first constraint line marked. The corpus's own cuts stay as `[…]`,
  and the excerpt's end is marked the same way. It is a `figure` tagged
  `real-file`, with `data-written`, `data-briefed` and `data-days`.
- The truth ledger: one row for each tagged element in the return card, the
  worlds and the long version, in page order: where, what (`data-label`, else the
  beat id, the id, the `aria-label`, or "pane in <beat>"), and the tag's words.
- The FAQ's JSON-LD: one Question per `<details>` whose `<summary>` is bare. The
  answer is its text, with each link's absolute address after its words, and an
  in-page anchor left bare. A summary that opens with "…" takes the text of the
  `.faq-stem` before it. Fed the hand-written landing's FAQ, it writes that
  page's JSON-LD exactly (a test holds this).
- `w/extras.js`: one frozen row per module under `js/extras/`:
  `{name, when: [triggers], test: () => (<// if: expression, or true>), load: () => import("w/extras/<name>")}`.
  An extra opens with `// when: <trigger>[, <trigger>...]` and may add
  `// if: <one JavaScript expression>`. The triggers are `load`, `store`,
  `link`, `hello`, `world:<id>`, `key:<chord>`, `event:<name>` and `call`. A
  module that only other modules ask for says `// when: call`. Adding a
  flourish is adding its file, and cutting it is deleting the file.

## Fonts

(The fonts step adds its line here.)

## Capture

(The stills and capture step adds its line here.)

## End to end

(The end-to-end step adds its line here. `make site-e2e` runs every
`site-src/e2e/**/*.e2e.mjs` with `SITE_OUT` set to the preview tree, one file
at a time. `preview.py --port 0` prints the address it took on its first line.)
