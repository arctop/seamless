# Console review: the harness

The console is reviewed as it renders, on throwaway instances, never on a live
one. This folder is what such a review runs on: a script that builds the tree
it sits in and serves four seeded instances, a tool that drives a headless
Chrome against them, and a sweep that captures every page.

Use it for the console review the owner expects at each model release
([below](#a-review-at-a-model-release)), and to look at any console change
before it lands.

```
instances.mjs     build, seed and serve the four instances; stop them by process id
shot.mjs          the browser tool: screenshots, page metrics, visible text, steps
pages.mjs         the sweep's job list: 68 pages, three modes
sweep.mjs         the whole sweep in one command (make console-review)
keys-walk.mjs     the keyboard walk: the sidebar's places, then each daily screen, Settings and Labs with keys only, as steps for shot.mjs
swap-walk.mjs     the swap walk: the instant shell's timings, leaks and edges, as steps for shot.mjs
home-walk.mjs     Home's walk: the queue decided with keys only, and the live refresh under it
firstrun-walk.mjs the first run's walk: Home's getting-started path, ticking in the open page
guard.mjs         the refusals all of them share
review.test.mjs   tests of the above (no browser, no daemon)
```

Needs: the repository's Go toolchain, Node 22 or later (built-ins only, nothing
to install), and a headless Chrome ([The browser](#the-browser)). Written for
macOS and Linux; so far it has run on macOS.

None of it is part of `make check`, CI, a git hook, the release flow or any
schedule. It is run by hand.

## The sweep, in one command

From a clean worktree (see [Build what is on origin](#traps) first):

```bash
make console-review OUT=/a/folder/outside/the/repo
# the same thing:
node scripts/console-review/sweep.mjs --root /a/folder/outside/the/repo
```

It builds `seamlessd` and `demoseed` from this tree, seeds and serves the four
instances, opens the 68 pages of `pages.mjs` in dark (1440x900), light
(1440x900) and phone (390x844, touch), and stops the instances. Without `OUT`
it makes a new folder under the system's temporary folder and names it in its
first line. The whole run took about eight and a half minutes on an Apple
silicon Mac: under a minute to build, seed and serve, then two to three
minutes a mode.

Under `<root>/sweep/`:

```
<mode>/<page>.png         the viewport
<mode>/<page>-full.png    the full height (capped at 6000 px)
<mode>/<page>.json        metrics: HTTP status, HTML bytes, DOM nodes, load times, controls,
                          small targets, unnamed controls, fonts and text sizes in use,
                          running animations, other origins asked, console errors
<mode>/<page>.txt         the visible text
pages.json                the URLs this run opened
summary.txt, summary.json per mode: captured, failed (with the reason), pages with console
                          errors, other origins asked; and the build that was served
log-<mode>.txt            the tool's output
```

A page counts as captured when its document answered the expected status (200;
404 for `notfound`), its load event fired within 20 s, and its four files were
written. The command exits 1 when a page was not, so read `summary.txt` first.
The `notfound` page always counts one console error: the browser logs the 404
it was asked for.
What the console's Content-Security-Policy would refuse counts as one too, while
the policy only reports: `policy (report only) would refuse <directive>`.

Options, passed as `REVIEW_ARGS='...'` to make or straight to `sweep.mjs`:

| Option | Does |
| --- | --- |
| `--port N` | first of four ports in a row (default 8093) |
| `--modes dark,light,phone` | only these modes |
| `--pages home,plans` | only these pages (names from `pages.mjs`) |
| `--chrome PATH` | the browser binary |
| `--fonts raw\|local\|block` | for an older build that asks a font host: see [Traps](#traps) |
| `--wait MS` | settle time after each load (default 1500) |
| `--keep` | leave the instances running at the end |

`--keep` is how a sweep is done in parts or followed by work by hand: a later
run with the same `--root` reuses the running instances, and
`instances.mjs down --root DIR` stops them. Without `--keep` the instances are
stopped at the end, also when a page failed or the run was interrupted
(Ctrl-C).

## The instances

```bash
node scripts/console-review/instances.mjs up     --root DIR [--port N] [--from DIR]
node scripts/console-review/instances.mjs seed   --root DIR
node scripts/console-review/instances.mjs status --root DIR
node scripts/console-review/instances.mjs down   --root DIR
```

Several sets at once (a set for each walk) need one seeding: `seed` builds and
seeds a root and serves nothing, and `up --from` that root copies its binaries
and data. A root that was served is refused as a source.

| | Seeded with | Served as |
| --- | --- | --- |
| A | `demoseed -review -scale`: the owner's scale (about 55 projects, 1,500 active memories, 700 notes, 390 tasks, 1,500 sessions) | advanced level, every optional feature on |
| D | `demoseed -diary`: three weeks around now | advanced level, every optional feature on |
| B | `demoseed -review`: the same states, small | the defaults: Basic, features off |
| E | nothing | the defaults: the first run |

Each daemon gets a clean environment and nothing else: its own home, config
file (empty), data dir, key, port and temporary folder, with the update check
and scheduled backups off. Nothing of the account that runs the script reaches
it, so it cannot find another install's config, key or data. The feature
switches of A and D are read from `internal/config/config.go`, so a feature
added later is on in the next review without a change here. By hand, the same
thing is:

```bash
env -i PATH=/usr/bin:/bin HOME=$R/a-home USER=owner TMPDIR=$R/tmp-a \
  SEAMLESS_CONFIG=$R/a.yaml SEAMLESS_DATA_DIR=$R/a-home/.seamless \
  SEAMLESS_ADDR=127.0.0.1:8093 SEAMLESS_MCP_API_KEY=<a scratch key> \
  SEAMLESS_UPDATE_CHECK=false SEAMLESS_BACKUP_AUTO=false \
  SEAMLESS_CONSOLE_LEVEL=advanced SEAMLESS_FEATURES_DIARY=1 ... \
  $R/bin/seamlessd serve
```

`up` writes `<root>/instances.json` (mode 0600): the build, and for each
instance its address, key, paths and process id. The keys are random and open
only these instances.

A root is used once. `up` refuses, before it builds or writes anything:

- port 8081, anywhere in its four ports (an installed Seamless serves there by
  default), and a port something already listens on;
- a root inside the repository, a root at or below a Seamless data dir, a home
  folder, and a root it has used before;
- a data dir, or any other file it writes, that resolves outside the root (a
  link out of it counts, one that leads to nothing yet too), and a config or a
  log that is there already: `up` makes its files new and writes over none;
- a data dir that holds a daemon's lock (`seamlessd.lock`: a daemon never
  deletes it, so it marks a dir that is or was served);
- a data dir that is not empty.

`down` signals only the process ids `up` recorded, and each one only while it
is still that daemon: the root's own binary, serving, and named by the lock in
that instance's data dir. A process id the system has since reused is left
alone. The record itself is read with care, by `down`, `status` and a later
sweep of the same root: one that names another root, a binary or a data dir
outside its own, or an address the tool would not open, is refused.

## The browser tool

`shot.mjs` drives a headless Chrome over the DevTools protocol. It signs in by
setting the console's cookie (`seamless_console`, the hex SHA-256 of
`"seamless-console\0" + key`), sets the theme through
`localStorage['seamless-theme']`, and captures. Its header lists every option.

```bash
T=scripts/console-review/shot.mjs
I=/the/root/instances.json
node $T --instances $I --url /console/plans --out /abs/plans.png
node $T --instances $I --url /console/tasks --theme light --out /abs/t.png --full /abs/t-full.png --metrics /abs/t.json --text /abs/t.txt
node $T --instances $I --on B --url /console/ --mobile --out /abs/m.png
node $T --instances $I --url /console/ --steps '[{"press":"Meta+k"},{"type":"deploy"},{"wait":800}]' --out /abs/palette.png
node $T --instances $I --url /console/tasks --steps '[{"click":".row-link"},{"wait":800},{"eval":"document.activeElement.outerHTML.slice(0,200)"}]' --out /abs/panel.png
node $T --instances $I --batch /abs/jobs.json --report /abs/report.json
```

`--on A|D|B|E` picks the instance (default A); `--base` and `--key` name one by
hand. `--steps` runs clicks, typing, key chords, waits, scrolls, script
evaluation and element captures before the shot. `--batch` runs many pages in
one browser. A mistyped option is refused, not ignored.

It opens only this computer's loopback addresses, never port 8081, and never
`/console/events`. That holds for the address you give, before anything
starts, and inside the browser for wherever a redirect, a link or a step
leads: a document outside these rules is stopped before it is asked for, and
the job fails and says where it was led. For port 8081 the browser has no
address at all, so nothing on a page reaches it either.

The tool talks to the browser over a pipe that only the two of them hold
(`--remote-debugging-pipe`), and so does the sweep, which runs it. There is no
debugging port: any process on the computer could attach to one with no
credential, for as long as a sweep runs, and read this account's files through
the browser. Never start a review's browser with `--remote-debugging-port`.

"Since you caught up" on Home, and the **new** marks on Plans, a
project's tab and Tasks, count from one stamp the server keeps, which only
**Caught up** moves. A seeded instance has none, so a plain capture shows the
line's offer and no mark. To see them, mark a moment in the past, which the
route takes as `at`, then open the pages:

```bash
node $T --instances $I --on B --url /console/ --out /abs/since.png --steps \
  '[{"eval":"fetch(\"/console/since?format=json\",{method:\"POST\",headers:{\"Content-Type\":\"application/x-www-form-urlencoded\"},body:\"at=\"+encodeURIComponent(new Date(Date.now()-6*3600*1000).toISOString())}).then(r=>r.status)"},{"goto":"/console/"}]'
```

That is a write: the stamp is that instance's for every capture after it, in
every browser, and it never moves back. Pressing **Caught up** in a later
run clears the marks again.

### The keyboard walk

```bash
node scripts/console-review/keys-walk.mjs --instances /the/root/instances.json --out /a/folder
```

It walks Home, Now, Tasks, Plans, a project's Plans & tasks, the Diary and
Review (a group decided and taken back with one Undo) with
keys only (move, read, back, copy, decide, undo), then Help (`?`) and its keys against
the key registry, the palette's Actions, and the cases in which no key may act
(typing, a modifier, an editable element, an input method composing). Each
step prints `ok` or `FAIL` and the run exits 1 on a failure; the captures, the
batch it gave `shot.mjs` and the log are in `--out`. It posts decisions (a
task marked done, a star, thirty memories archived, a group of Review
applied) and takes each back; give it instances of its own all the same.

The walk is run by hand, so nothing fails when a screen changes under it. A
change to a list's rows or to its keys changes the walk in the same commit:
a walk that already fails on what was meant hides the step that fails on
what was not.

With `--reach swap` every screen is reached from another screen in place (the
instant shell, `static/navigation.js`) instead of being opened as a page: the
same steps must hold on a view that was swapped in.

```bash
node scripts/console-review/home-walk.mjs --instances /the/root/instances.json --out /a/folder
```

Home (`/console/`) on A: captures at 1440, 720 and phone width with no
sideways scroll; the briefing it opens on, and the ways to a row and back; the
live refresh while a row is aimed at and an answer is half typed (one item
decided elsewhere and two arriving, by real posts to the console's own routes); the cases in which `a` and `x` decide nothing; then
every item that blocks, decided with keys only, with the count of keys in its
last line. It decides everything that waits and no route takes a decision
back: give it a root of its own, once.

```bash
node scripts/console-review/firstrun-walk.mjs --instances /the/root/instances.json --out /a/folder
```

Home's getting-started path on E, the empty instance: the open path at 1440, in
light and at phone width (no sideways scroll, the whole path within two phone
screens); then each line's fact made true the way an agent makes it, by the
session-start hook's endpoint and MCP, with the line ticking in the open page and
no reload; and the choice at the end, with a box ticked. It runs no agent client,
and it ends E's path for good: once per root.

### The swap walk

```bash
node scripts/console-review/swap-walk.mjs --instances /the/root/instances.json --out /a/folder
```

A press must settle within 100 ms, on a machine with nothing else to do;
`--settle 1500` lets the other checks run beside a busy one. `--slice 1/3`
runs a third of the walk: the parts hold nothing for each other, so three may
run at once on one instance, each with an `--out` of its own.

It presses real links with the tool's probe on (`--probe`: counts of timers,
observers, listeners on the document and the window, event streams, and the
time from a press to the settled frame). Four parts: the owner's round with
each hop's time (on a build without the shell it prints the same figures and
judges nothing, which is how the figures before and after are taken); each
opted-in screen swapped in and out twenty times, with the counts after the
last round held to the counts after the first, the browser's own count of
listeners among them, while nodes outside the document must not grow in both
halves of the rounds; what must not be
swapped and what a swap must keep (a modified click, a screen that is not
opted in, Back and Forward with the scroll and the row in focus, a page's
flags, one stream, a failed fetch, another build); and two screens with a
stylesheet of their own, reached in both orders, compared with each loaded
alone. It writes nothing to the instance.

## The browser

The tool starts the binary `--chrome` names, then `$SEAMLESS_REVIEW_CHROME`,
then a `chrome-headless-shell` on `PATH`. With none of the three it stops and
says what to pass. It never picks an installed desktop browser by itself.

The reason: a desktop browser that runs, headless too, may install its
updater's background agents in the account that ran it. On your own computer
that is yours to decide, so name the binary on purpose with `--chrome`. In an
account that runs agents unattended, use a `chrome-headless-shell`: a
single-purpose build with no updater. Chrome for Testing publishes one for
each Chrome version.

Both kinds work: a `chrome-headless-shell` is headless by itself, and any
other binary is started with `--headless=new`.

What differs in a `chrome-headless-shell` on a computer without a GPU: a WebGL
scene (the System screen's) is drawn by software. It draws, and the tool
passes the flag that allows it, but slowly, and the browser logs driver
warnings that count as console errors on that page. Frame rates and animation
cost measured there say nothing about a real GPU: measure motion in a desktop
browser.

## Traps

- **Build what is on origin, not what is checked out.** A shared checkout can
  be far behind: one review lost its first pass to a tree 199 commits behind
  origin. Fetch, then build a fresh worktree of origin's main:
  `git fetch origin main && git worktree add --detach <dir> origin/main`, and
  run the sweep there. `up` says when the tree is behind its `origin/main` ref
  (as fresh as the last fetch) or has uncommitted changes, and `summary.txt`
  names the commit that was built and the version the instances reported.
- **Nothing live.** Never port 8081, never a live data dir, never
  `make install`, and never a bare `seam` or `seamlessd` from a shell that has
  a live config: they find it. The scripts here start `seamlessd` only with
  the clean environment above. Stop a throwaway daemon by the process id that
  started it (`instances.mjs down`), never by name.
- **An older build asks a font host.** Before the console shipped its own
  typefaces, its stylesheet imported them from another origin. On a computer
  that cannot reach it, every page waits on that request for over a minute.
  `--fonts local` answers it from `docs/static/fonts`; `--fonts block` fails it
  at once. The default, `raw`, touches nothing, which is right for a current
  build: the sweep says so when the stylesheet it is served imports from
  another origin, stops after one page when that page never finishes loading,
  and lists the other origins the pages asked in `summary.txt`.
- **Never fetch `/console/events`.** It is the event stream and never ends.
- **A is for reading.** On Review, `a` applies and `x` dismisses
  the proposal in focus (the rail's selected row or the reader), and on a
  group in focus they decide the whole group (a first `j` puts the focus on
  one). A `j` then a stray key in a `--steps` run still
  decides a proposal on the fixture every later capture reads. Do writes on B,
  and tell every reviewer that A is read-only.
- **One cookie per host, not per port.** All four instances are on
  `127.0.0.1`, each with its own key, so a browser signed in to one sends that
  cookie to the others and is signed out there. The tool sets the right cookie
  for every job. A browser driven by hand needs a profile per instance, or one
  instance opened as `localhost` and another as `127.0.0.1`.
- **A fresh instance has never been welcomed.** Every Home, A's too, opens
  with the getting-started path: E's is the five open lines, and the seeded ones
  carry its one folded line. To see the Home of a long-standing installation,
  press **Hide** on that instance first; that is a write, and the path is then
  gone from that instance for good.
- **The fixture moves while you watch.** Leases lapse and "minutes ago" grows,
  so counts differ between two captures of one page. Judged values such as
  Reach are fixture data: judge the shape, not the value.
- **Captures carry this computer's host name** (the sidebar's account chip).
  Look before you publish one.
- **Several reviewers at once:** give each its own output folder, name the
  build that was verified, and re-render any finding that came from another
  build instead of carrying it over.

## What was not reachable without peer_auth

These instances run without `peer_auth`. There:

- the Warrants, Approvers and Devices screens answer 404 (`/console/warrants`,
  `/console/approvers`, `/console/devices`), with the warrants feature switched
  on too;
- a locked project's unlock and lock pages answer 404
  (`/console/unlock/<project>`, `/console/lock/<project>`). The scale seed's
  `example-vault` is confidential and locks only when the daemon's config says
  `peer_auth: {force_locked: [example-vault]}`;
- passkey ceremonies cannot be walked: enrolling an approver, approving an
  unlock. Adding a browser's passkey is a setting of its own:
  `/console/passkeys/add` answers 404 unless the config says
  `console.sign_in: passkey`, which these instances do not;
- nothing is seen as a restricted account sees it.

A review that must cover them needs a daemon with `peer_auth` on, in an
account layout of its own (`docs-src/guides/peer-auth.md`). This harness does
not build one; say in the review what was only read in code.

The sweep's 68 pages are the screens and lists, one item page of each main
kind (project, plan, task, session, memory, note), the Settings sections, two
days of the Diary fixture, and four or five pages each of B and E. Item pages of the
other kinds (a lock, a held write, a proposal, a family, a lab, a trial, a board
conversation, an access request) are not in the list: open the ones a review
needs with `shot.mjs`, or add them to `pages.mjs`.

## A review at a model release

1. **Get the tree.** `git fetch origin main`, a fresh detached worktree of
   `origin/main`, and work only there.
2. **Sweep.** `make console-review OUT=<dir> REVIEW_ARGS=--keep`. Read
   `<dir>/sweep/summary.txt`: the commit and served version are origin's, every
   mode says 52/52, and each failure has a reason. A failure is a finding or a
   page the list no longer matches; fix `pages.mjs` in the second case.
3. **Read the captures** against the last review's: the same page, mode by
   mode. The metrics files compare directly (`htmlBytes`, `domNodes`,
   `screensTall`, `smallTargets`, `unnamedControls`, `unlabeledInputs`,
   `fontSizes`, `animationsRunning`, `otherOrigins`, `errors`).
4. **Walk what a still image cannot show,** with `shot.mjs --steps` on the kept
   instances: the keyboard model and the palette, a row opened in the panel, a
   decision and its undo (on B), the phone drawer, `--reducedMotion`,
   `--collapsed`, the first run on E, "since you caught up" (above).
5. **Say what was not covered:** the peer_auth screens, item pages outside the
   list, anything judged only in a headless shell (motion), and anything read
   in code and not rendered.
6. **Record** each finding with the commit it was seen on and the capture that
   shows it, and stop the instances:
   `node scripts/console-review/instances.mjs down --root <dir>`.

## Tests

```bash
node --test --test-timeout=120000 scripts/console-review/review.test.mjs
```

Always with the file named and a timeout. They start no browser and no daemon
and build nothing; they hold the refusals above, the clean environment, the
job list, the tool's option checks and, with a stand-in for the browser, the
pipe and what a page gets that leads outside the rules.
