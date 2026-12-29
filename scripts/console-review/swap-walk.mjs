#!/usr/bin/env node
// The swap walk: what the instant shell must hold (plan:console-next, step
// S12), read from the browser. It is a batch of steps for shot.mjs with its
// probe on: real clicks on real links, and after each a reading from the page.
//
//   node scripts/console-review/swap-walk.mjs --instances /abs/root/instances.json --out /abs/folder
//
// --instances  the record instances.mjs wrote (A the owner's scale, D the Diary)
// --out        where the batch (swap-walk.json) and the log (swap-walk.log) go
// --slice i/n  one part of the walk: its jobs hold nothing for each other, so
//              n parts may run at once, each with an --out of its own
// The browser is shot.mjs's: SEAMLESS_REVIEW_CHROME, see README.md.
//
// Four parts, each printed as lines that start with ok or FAIL:
//   timing  every hop of the owner's round, from the press to the settled
//           frame, and whether the view was swapped or loaded. It judges
//           nothing on a build without the shell, so the same command gives
//           the figures before and after.
//   leaks   each opted-in screen, 20 swaps in and out: the timers, observers,
//           listeners on document and window, and the browser's own counts of
//           listeners and of nodes outside the document are the same after
//           the twentieth round as after the first.
//   edges   what must not be swapped, and what a swap must keep: a modified
//           click, a screen that is not opted in, Back and Forward with the
//           scroll and the row in focus, the title, a page's flags in and
//           out, one stream for the tab, and a swap that fails or meets
//           another build, which loads the whole page once. And what was
//           begun on a view that is gone: a reader's late answer, a refresh,
//           an Undo, a passkey, a second press while the scripts load.
//   styles  a screen's own stylesheet stays loaded after the screen is left:
//           two screens look the same reached in either order as loaded alone.
//
// Exit 0 when every check says ok; 1 when one fails or a step could not run;
// 2 for a mistyped invocation. It writes nothing to the instance: a decision
// it presses is answered in the page (posts, below).
import { spawnSync } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = path.dirname(fileURLToPath(import.meta.url));
const ROUNDS = 20;
const WARM = 10; // rounds before the first reading: the browser's own caches fill up over the first few
let SETTLE_MS = 100; // the step's bar: a press to a settled frame, on localhost, on a machine with nothing else to do (--settle)

function args(argv) {
  const out = {};
  for (let i = 0; i < argv.length; i += 2) {
    const k = argv[i];
    if (!['--instances', '--out', '--settle', '--slice'].includes(k) || argv[i + 1] === undefined) return null;
    out[k.slice(2)] = argv[i + 1];
  }
  const part = /^([1-9]\d*)\/([1-9]\d*)$/.exec(out.slice ?? '1/1');
  if (!part || Number(part[1]) > Number(part[2])) return null;
  out.part = [Number(part[1]) - 1, Number(part[2])];
  if (out.settle !== undefined && !/^[1-9]\d*$/.test(out.settle)) return null;
  return out.instances && out.out && path.isAbsolute(out.instances) && path.isAbsolute(out.out) ? out : null;
}

const nav = (href) => `nav.nav a[href="${href}"]`;
const say = (expr) => ({ eval: expr });
const check = (name, expr, detail) => say(`((${expr}) ? 'ok   ' : 'FAIL ') + ${JSON.stringify(name)}${detail ? ' + " -- " + String(' + detail + ').slice(0, 200)' : ''}`);
// mark: a value on the window, which a swap keeps and a whole-page load does not.
const mark = say('window.__kept = 1, "this document is marked"');
const KEPT = 'window.__kept === 1';
// landed waits until one more swap has landed since the last one it saw
// (the probe counts seam:view), four seconds at most: a step that follows
// reads the view that was asked for, however long the server took.
const landed = say(`new Promise((done) => { const P = __probe, want = (P.seen || P.swaps) + 1, t0 = Date.now(); const look = () => { if (P.swaps >= want || Date.now() - t0 > 4000) { P.seen = P.swaps; done('swaps ' + P.swaps); } else setTimeout(look, 10); }; look(); })`);
const seen = say('(__probe.seen = __probe.swaps, "swaps so far " + __probe.swaps)');
const go = (hrefExpr) => [seen, say(`(SeamConsole.go(${hrefExpr}), 'go ' + ${hrefExpr})`), landed];

// until waits for its condition, eight seconds at most: the check after it
// says what was there.
const until = (expr, what) => say(`new Promise((done) => { const t0 = Date.now(); const look = () => { let is = false; try { is = !!(${expr}); } catch (e) { /* not there yet */ } if (is || Date.now() - t0 > 8000) done((is ? 'seen: ' : 'not seen in 8 s: ') + ${JSON.stringify(what)}); else setTimeout(look, 20); }; look(); })`);
// hold keeps back the next n requests test(url, options) names, until
// letGo(i) sends the i-th one that is left; answered counts the ones whose
// answer the page has had two frames to draw, or to leave.
const hold = (test, n = 1) => say(`(() => { const real = window.__real || (window.__real = window.fetch); const held = window.__held = []; let left = ${n}; window.__answered = 0; const drawn = () => requestAnimationFrame(() => requestAnimationFrame(() => { window.__answered++; }));
  window.fetch = (u, o) => left > 0 && (${test})(String(u), o || {}) ? (left--, new Promise((go) => held.push(go)).then(() => real(u, o)).then((r) => r.text().then((text) => { drawn(); return new Response(text, { status: r.status, headers: r.headers }); }), (e) => { drawn(); throw e; })) : real(u, o);
  return 'holding the next ' + left; })()`);
const letGo = (i = 0) => say(`(window.__held.splice(${i}, 1)[0](), 'let go')`);
// posts answers the decisions of this document in the page, one after the
// other: where each lands (a real GET), and the Undo it names. Nothing
// reaches the instance. A landing's rows read as changed by the decision
// (their boxes' values), as they do after a real one.
const posts = (...answers) => say(`(() => { const real = window.fetch, answers = ${JSON.stringify(answers)}; window.__posts = []; window.__submitted = 0; document.addEventListener('seam:submitted', () => { window.__submitted++; });
  window.fetch = (u, o) => { if (o && o.method === 'POST') { const a = answers[window.__posts.length]; window.__posts.push(new URL(u, location.href).pathname); return Promise.resolve(new Response('', { headers: { 'X-Seam-Location': a.to, ...(a.undo ? { 'X-Seam-Undo': a.undo } : {}) } })); }
    return window.__posts.length ? real(u, o).then((r) => r.text().then((text) => new Response(text.replace(/(class="ml-pick"[^>]* value="[^"]+)"/g, '$1-' + window.__posts.length + '"'), { status: r.status, headers: r.headers }))) : real(u, o); };
  return 'the next ' + answers.length + ' decision(s) are answered here'; })()`);
const toast = `((document.querySelector('#live-toast:not([hidden])') || {}).textContent || '')`;

// The owner's round (decision D4): Home, the work, a project, back.
// Each link stands in the sidebar when its turn comes: a place's row, or a screen of the place that is open.
const ROUND = ['/console/now', '/console/sessions', '/console/projects', '/console/plans', '/console/tasks', '/console/'];

// One hop: press the sidebar's link, wait, and read how the view arrived.
const hop = (href) => [
  { click: nav(href), after: 900 },
  say(`(() => { const h = __probe.hop(); const swapped = h.how === 'swap'; return (location.pathname === ${JSON.stringify(href)} && (!swapped || h.settledMs < ${SETTLE_MS}) ? 'ok   ' : 'FAIL ') + 'timing: ' + ${JSON.stringify(href)} + ' ' + h.how + ', settled ' + h.settledMs + ' ms' + (h.firstPaintMs === null ? '' : ', first paint ' + h.firstPaintMs + ' ms'); })()`),
];

// A leak pair: from a screen to another and back, ROUNDS times. there and
// back are steps; the counters are read after the warm rounds, halfway and
// after the last round.
function leakSteps(title, there, back) {
  const steps = [mark, say(`'leaks: ' + ${JSON.stringify(title)}`)];
  for (let i = 0; i < WARM; i++) steps.push(...there, ...back);
  steps.push({ wait: 1300 }, { counters: 'first' });
  for (const label of ['mid', 'last']) {
    for (let i = 0; i < ROUNDS / 2; i++) steps.push(...there, ...back);
    steps.push({ wait: 1300 }, { counters: label });
  }
  steps.push( check(`leaks: ${title}: the document was kept through every round`, KEPT));
  return steps;
}
const press = (href) => [seen, { click: nav(href), after: 0 }, landed];
// open presses the link while the sidebar shows it on every page (a place's row), and goes there as a key does otherwise.
const ROWS = ['/console/', '/console/projects', '/console/diary', '/console/now'];
const open = (href) => (ROWS.includes(href) ? press(href) : go(JSON.stringify(href)));
const hrefOf = (sel) => `document.querySelector(${JSON.stringify(sel)}).getAttribute('href')`;

// What the view looks like to a reader of its styles: every element of the
// view with its box and the properties a stray rule would move.
const LOOK = `(() => [...document.querySelectorAll('.main *')].map((el) => { const r = el.getBoundingClientRect(), s = getComputedStyle(el); return [el.tagName, Math.round(r.width), Math.round(r.height), s.color, s.backgroundColor, s.fontSize, s.fontWeight, s.display, s.position, s.marginTop, s.paddingLeft, s.borderTopWidth, s.gap].join('|'); }))()`;
const keepLook = (key) => say(`(sessionStorage.setItem('look-' + ${JSON.stringify(key)}, JSON.stringify(${LOOK})), 'look kept: ' + ${JSON.stringify(key)})`);
const differs = (key, as) => say(`(() => { const was = JSON.parse(sessionStorage.getItem('look-' + ${JSON.stringify(key)})), now = ${LOOK}; const left = new Map(); for (const l of was) left.set(l, (left.get(l) || 0) + 1); let off = 0; for (const l of now) { const n = left.get(l) || 0; if (n) left.set(l, n - 1); else off++; } sessionStorage.setItem('differs-' + ${JSON.stringify(as)}, String(off)); return ${JSON.stringify(as)} + ': ' + off + ' of ' + now.length + ' elements differ'; })()`);
const sameLook = (key, name) => say(`(() => { const was = JSON.parse(sessionStorage.getItem('look-' + ${JSON.stringify(key)})), now = ${LOOK}; const left = new Map(); for (const l of was) left.set(l, (left.get(l) || 0) + 1); let off = 0; for (const l of now) { const n = left.get(l) || 0; if (n) left.set(l, n - 1); else off++; } const ok = off <= Math.max(3, now.length * 0.01); return (ok ? 'ok   ' : 'FAIL ') + ${JSON.stringify(name)} + ' -- ' + off + ' of ' + now.length + ' elements differ'; })()`);

function jobs(out) {
  const shot = (name) => ({ shot: path.join(out, name + '.png') });
  // asked counts the patches a swap asks for, by address: the fetches that say X-Seam-Swap.
  const round = [mark, say(`(() => { const real = window.fetch; window.__asked = {}; window.fetch = (u, o) => { if (o && o.headers && o.headers['X-Seam-Swap']) { const p = new URL(u, location.href).pathname; window.__asked[p] = (window.__asked[p] || 0) + 1; } return real(u, o); }; return 'counting the patches asked for'; })()`)];
  for (const href of ROUND) round.push(...hop(href));
  round.push(check('timing: the whole round kept one document and one stream', `${KEPT} && __probe.streams === 1`, '__probe.streams + " stream(s)"'));
  // A press costs one request: the patch, asked for as the link is pressed,
  // and no second one when the pointer's rest on the link runs out.
  round.push({ wait: 400 }, check('timing: each view of the round was asked for once', `${JSON.stringify(ROUND)}.every((href) => window.__asked[href] === 1)`, `${JSON.stringify(ROUND)}.map((href) => window.__asked[href]).join(' ')`));
  return [
    { url: '/console/', name: 'timing', probe: true, wait: 1500, steps: round },

    // ---- leaks: each opted-in screen, in and out ------------------------------
    ...['/console/now', '/console/plans', '/console/tasks', '/console/sessions', '/console/projects', '/console/diary', '/console/gardener'].map((to) => (
      { url: '/console/', name: 'leaks ' + to, probe: true, wait: 1500, steps: leakSteps(`/console/ <-> ${to}`, open(to), press('/console/')) })),
    { url: '/console/now', name: 'leaks home', probe: true, wait: 1500, steps: leakSteps('/console/now <-> /console/', press('/console/'), press('/console/now')) },
    { url: '/console/projects', name: 'leaks project', probe: true, wait: 1500, steps: [
      say(`(window.__to = ${hrefOf('.main a[href^="/console/projects/"]')}, 'a project: ' + window.__to)`),
      ...leakSteps('/console/projects <-> a project', go('window.__to'), press('/console/projects')),
    ] },
    { url: '/console/sessions', name: 'leaks session', probe: true, wait: 1500, steps: [
      say(`(window.__to = ${hrefOf('.main a[href^="/console/sessions/"]')}, 'a session: ' + window.__to)`),
      ...leakSteps('/console/sessions <-> a session', go('window.__to'), press('/console/sessions')),
    ] },
    { url: '/console/plans', name: 'leaks plan', probe: true, wait: 1500, steps: [
      say(`(window.__to = ${hrefOf('.main a[href^="/console/plans/"]')}, 'a plan: ' + window.__to)`),
      ...leakSteps('/console/plans <-> a plan', go('window.__to'), press('/console/plans')),
    ] },
    { url: '/console/tasks', name: 'leaks task', probe: true, wait: 1500, steps: [
      say(`(window.__to = ${hrefOf('.main a[href^="/console/tasks/"]')}, 'a task: ' + window.__to)`),
      ...leakSteps('/console/tasks <-> a task', go('window.__to'), press('/console/tasks')),
    ] },

    // ---- edges ----------------------------------------------------------------
    { url: '/console/', name: 'edges', probe: true, wait: 1500, steps: [
      mark,
      // Focus, the title, the sidebar's marker.
      { click: nav('/console/now'), after: 700 },
      check('edges: a swap puts the focus on the view\'s title', 'document.activeElement.tagName === "H1" && document.querySelector(".main").contains(document.activeElement)', 'document.activeElement.tagName'),
      check('edges: the tab\'s title is the new screen\'s', '/Now · Seamless$/.test(document.title)', 'document.title'),
      check('edges: the sidebar marks the new screen, and only it', 'document.querySelectorAll("nav.nav a[aria-current=page]").length === 1 && document.querySelector("nav.nav a[aria-current=page]").getAttribute("href") === "/console/now"'),
      check('edges: the view names its page', 'document.querySelector(".main").getAttribute("aria-busy") === null && !!document.querySelector(".main .now-page, .main [class*=now]")'),
      shot('swapped-now'),
      // A page's flag follows the view, in and out.
      check('edges: Now\'s flag is set while Now is shown', 'window.SEAM_LIVE_ALL_KINDS === true'),
      ...open('/console/plans'),
      check('edges: and gone with it', '!("SEAM_LIVE_ALL_KINDS" in window)'),
      { click: nav('/console/diary'), after: 900 },
      check('edges: the Diary holds its own refresh while it is shown (a held page, in)', 'window.SEAM_NO_LIVE_REFRESH === true && location.pathname === "/console/diary" && ' + KEPT),
      shot('swapped-diary'),
      ...open('/console/sessions'),
      check('edges: and the next view is refreshed by the stream again (out)', '!("SEAM_NO_LIVE_REFRESH" in window) && ' + KEPT),
      // Back and Forward: the view, the scroll, the address.
      { eval: 'window.scrollTo(0, 400), "scrolled Sessions to " + window.scrollY' },
      { wait: 200 },
      // Left by a script: the tool scrolls a link into view before it presses it.
      ...go('"/console/tasks"'),
      check('edges: a swap lands at the top', 'window.scrollY === 0 && location.pathname === "/console/tasks"', 'window.scrollY'),
      { eval: 'history.back(), "Back"' }, { wait: 900 },
      check('edges: Back restores the view, its address and its scroll, in the same document', `location.pathname === "/console/sessions" && /Sessions/.test(document.title) && window.scrollY === 400 && ${KEPT}`, 'location.pathname + " " + window.scrollY + " " + document.title'),
      { eval: 'history.forward(), "Forward"' }, { wait: 900 },
      check('edges: Forward goes on to the next view', `location.pathname === "/console/tasks" && /Tasks/.test(document.title) && ${KEPT}`, 'location.pathname + " " + document.title'),
      // The open row: a row opened from the keyboard is where Back returns.
      { keys: 'j j' }, say('(window.__row = document.activeElement.closest("[data-row]").id, "the row in focus: " + window.__row)'),
      { click: nav('/console/now'), after: 700 },
      { eval: 'history.back(), "Back"' }, { wait: 900 },
      check('edges: Back returns the focus to the row that had it, also after a press on the sidebar', 'document.activeElement.closest("[data-row]") && document.activeElement.closest("[data-row]").id === window.__row', 'document.activeElement.tagName + " " + window.__row'),
      shot('back-to-row'),
      // A key that opens a screen swaps too, and lands as a chord does.
      { keys: 'g n', after: 900 },
      check('edges: g n opens Now in the same document', `location.pathname === "/console/now" && ${KEPT}`),
      // The stream said something while the next view was on its way: the
      // view is drawn again once; a swap nothing was said during is not.
      say(`(window.__caught = 0, document.addEventListener('seam:catch-up', () => window.__caught++), 'listening for seam:catch-up')`),
      ...go('"/console/plans"'),
      check('edges: a swap the stream was silent during asks for no catch-up', 'window.__caught === 0 && location.pathname === "/console/plans"', 'window.__caught'),
      seen, say(`(SeamConsole.go('/console/now'), document.dispatchEvent(new CustomEvent('seam:event', { detail: { kind: 'task.updated' } })), 'go, with an event on the stream meanwhile')`), landed,
      check('edges: an event heard while the view was on its way is caught up, once', 'window.__caught === 1 && location.pathname === "/console/now"', 'window.__caught'),
      // What is not swapped.
      say(`(() => { const a = document.querySelector(${JSON.stringify(nav('/console/plans'))}); let taken = null; const see = (e) => { taken = e.defaultPrevented; e.preventDefault(); }; window.addEventListener('click', see); a.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, metaKey: true })); window.removeEventListener('click', see); return (taken === false ? 'ok   ' : 'FAIL ') + 'edges: a modified click is left to the browser -- taken: ' + taken; })()`),
      say(`(() => { const a = document.querySelector('.side-foot [data-help-open]'); return 'help is a button: ' + !!a; })()`),
      { click: nav('/console/settings'), after: 1500 },
      check('edges: a screen that is not opted in loads as a whole page', 'location.pathname === "/console/settings" && window.__kept !== 1 && __probe.hop().how === "load"', 'location.pathname + " " + __probe.hop().how'),
      { click: nav('/console/now'), after: 1500 },
      check('edges: and a link from it loads a whole page too', 'location.pathname === "/console/now" && __probe.hop().how === "load"', '__probe.hop().how'),
    ] },
    // A swap that fails becomes a plain navigation, once.
    { url: '/console/', name: 'edges-fail', probe: true, wait: 1500, steps: [
      { eval: 'window.fetch = () => Promise.reject(new TypeError("the walk broke the fetch")), sessionStorage.removeItem("seamless-swap-failed"), "fetch broken"' },
      { click: nav('/console/projects'), after: 1800 },
      check('edges: a swap whose fetch fails loads the whole page, once', 'location.pathname === "/console/projects" && __probe.hop().how === "load" && __probe.loads === 1 && /broke the fetch/.test(sessionStorage.getItem("seamless-swap-failed"))', 'location.pathname + " loads " + __probe.loads + " " + sessionStorage.getItem("seamless-swap-failed")'),
      check('edges: and the page it loaded works: its sidebar marks it', 'document.querySelector("nav.nav a[aria-current=page]").getAttribute("href") === "/console/projects"'),
      // An answer of another build is not drawn over this build's scripts.
      { eval: `(() => { const real = window.fetch; window.fetch = (u, o) => real(u, o).then((r) => (o && o.headers && o.headers['X-Seam-Swap'] ? new Response(r.body, { status: r.status, headers: { 'X-Seam-Build': 'another-build', 'Content-Type': 'text/html' } }) : r)); sessionStorage.removeItem('seamless-swap-failed'); return 'the next swap is answered by another build'; })()` },
      { click: nav('/console/now'), after: 1800 },
      check('edges: a page of another build is loaded whole, never swapped in', 'location.pathname === "/console/now" && __probe.hop().how === "load" && /another build/.test(sessionStorage.getItem("seamless-swap-failed"))', '__probe.hop().how + " " + sessionStorage.getItem("seamless-swap-failed")'),
    ] },

    // An error page is shown as a page. (The browser logs the 404 it was asked for.)
    { url: '/console/projects', name: 'edges-404', probe: true, wait: 1500, steps: [
      mark,
      { eval: '(SeamConsole.go("/console/projects/no-such-project-here"), "go to a project that is not there")' }, { wait: 1800 },
      check('edges: an address that answers with an error is loaded as a page, not swapped in', 'location.pathname === "/console/projects/no-such-project-here" && window.__kept !== 1 && __probe.loads === 1 && /no view to swap in/.test(sessionStorage.getItem("seamless-swap-failed"))', 'location.pathname + " " + sessionStorage.getItem("seamless-swap-failed")'),
    ] },

    // What was begun on a view that is gone reaches no other view.
    { url: '/console/inbox', name: 'edges-late', probe: true, wait: 500, steps: [
      mark,
      hold(`(u) => u.includes('reader=1')`),
      say(`(document.querySelectorAll('#home-rail a.rail-item')[1].click(), 'an item of the queue is pressed')`), until('__held.length === 1', 'its reader is asked for'),
      ...go('"/console/gardener"'), letGo(), until('__answered === 1', 'and answered, on another screen'),
      check('edges: a reader answered after its view was left is not drawn there', `location.pathname.startsWith('/console/gardener') && !document.querySelector('[data-home-item]') && ${KEPT}`, 'location.pathname + " " + !!document.querySelector("[data-home-item]")'),
      ...go('"/console/inbox"'),
      hold(`(u) => u.includes('reader=1')`, 2),
      say(`(() => { const all = [...document.querySelectorAll('#home-rail a.rail-item')]; window.__last = new URL(all[2].href).pathname; all[1].click(); all[2].click(); return 'two items are pressed, then ' + window.__last; })()`),
      until('__held.length === 2', 'both are asked for'), letGo(1), until('__answered === 1', 'the last is answered'), letGo(0), until('__answered === 2', 'then the first'),
      check('edges: of two items pressed the last one is read, whichever is answered last', 'location.pathname === window.__last', 'location.pathname + ", not " + window.__last'),
      // The badges: a frame of the stream that came after the patch was asked for is the newer word.
      hold(`(u, o) => o.headers && o.headers['X-Seam-Swap']`),
      say(`(SeamConsole.go('/console/projects'), 'go')`), until('__held.length === 1', 'the next view is asked for'),
      say(`(() => { const row = document.querySelector('nav.nav a[href="/console/"]').cloneNode(true); row.querySelector('.count').textContent = '77'; SeamConsole.syncBadges({ links: row.outerHTML, waiting: true }); return 'a badge frame comes meanwhile'; })()`),
      seen, letGo(), landed,
      check('edges: a view swapped in keeps the badges the stream named after it was asked for', `location.pathname === '/console/projects' && document.querySelector('nav.nav a[href="/console/"] .count').textContent.trim() === '77' && ${KEPT}`, `document.querySelector('nav.nav a[href="/console/"]').textContent.trim()`),
    ] },
    { url: '/console/diary', on: 'D', name: 'edges-diary', probe: true, wait: 500, steps: [
      mark,
      // Its pane beside the list: none once Back has left the row, and the last of two rows pressed.
      hold(`(u) => /[?&]peek=1/.test(u)`),
      say(`(document.querySelector('.main .dy-page a[data-peek]').click(), 'a row is pressed')`), until('__held.length === 1', 'asked for'),
      say(`(history.back(), 'Back')`), until('!location.hash', 'the row is left'), letGo(), until('__answered === 1', 'and answered then'),
      check('edges: a row left before its answer opens no pane', `document.querySelector('#detail-pane').hidden && ${KEPT}`),
      hold(`(u) => /[?&]peek=1/.test(u)`, 2),
      say(`(() => { const rows = [...document.querySelectorAll('.main .dy-page a[data-peek]')], one = rows[0], two = rows.find((a) => a.pathname !== one.pathname); window.__two = two.getAttribute('href'); one.click(); two.click(); return 'two rows are pressed'; })()`),
      until('__held.length === 2', 'both are asked for'), letGo(1), until('__answered === 1', 'the last is answered'),
      say(`(window.__pane = document.querySelector('#detail-pane').textContent, 'the pane reads ' + window.__pane.trim().slice(0, 40))`), letGo(0), until('__answered === 2', 'then the first'),
      check('edges: of two rows pressed the pane reads the last one, whichever is answered last', `!!window.__pane.trim() && document.querySelector('#detail-pane').textContent === window.__pane && location.hash === '#peek=' + encodeURIComponent(window.__two)`, 'location.hash'),
      hold(`(u, o) => o.headers && o.headers['X-Seam-Live']`),
      say(`(document.dispatchEvent(new CustomEvent('seam:event', { detail: { kind: 'walk' } })), 'an event on the stream')`), until('__held.length === 1', 'the Diary asks for its own refresh'),
      ...go('"/console/projects"'), letGo(), until('__answered === 1', 'and is answered, on another screen'),
      check('edges: the Diary\'s refresh answered after it was left is not drawn', `location.pathname === '/console/projects' && !document.querySelector('.main .dy-page') && !!document.querySelector('.main h1') && ${KEPT}`, 'document.querySelector(".main h1").textContent.trim()'),
    ] },
    // A decision's notice and its Undo, there and on the next screen.
    { url: '/console/library?type=memories', name: 'edges-undo', probe: true, wait: 500, steps: [
      mark,
      posts({ to: '/console/library?type=memories&notice=Starred+by+the+walk.', undo: '/console/library/decide?undo=1' }, { to: '/console/library?type=memories&notice=Taken+back+by+the+walk.' }),
      say(`(() => { const tell = SeamConsole.tell; window.__told = []; SeamConsole.tell = (e) => { window.__told.push(e.text); tell(e); }; return 'listening to what the page tells'; })()`),
      say(`(document.querySelector('.ml-pick').click(), document.querySelector('#lib-decide button[value="star"]').click(), 'a memory is ticked and starred')`), until('__submitted === 1', 'the decision landed'),
      check('edges: a decision over a selection keeps its notice and its Undo', `${toast}.includes('Starred by the walk.') && !!document.querySelector('#live-toast .toast-action')`, toast),
      check('edges: and nothing is said of the rows it changed itself', '!window.__told.length', 'window.__told.join(" | ")'),
      ...go('"/console/plans"'),
      say(`(window.__entries = history.length, document.querySelector('#live-toast .toast-action').click(), 'Undo is pressed on Plans')`), until('__submitted === 2', 'the Undo landed'),
      check('edges: an Undo pressed on another screen is posted and said, and moves nobody', `window.__posts.length === 2 && ${toast}.includes('Taken back') && location.pathname === '/console/plans' && !location.search && history.length === window.__entries && /Plans/.test(document.querySelector('.main h1').textContent) && ${KEPT}`, `location.pathname + location.search + ' ' + ${toast}`),
      { keys: 'j' },
      check('edges: and the screen\'s own keys go on', '!!document.activeElement.closest("[data-row]")', 'document.activeElement.tagName'),
    ] },
    // A decision that lands on another page begins that page's scripts.
    { url: '/console/library?type=notes', name: 'edges-landing', probe: true, wait: 500, steps: [
      mark, ...go(hrefOf('a.ml-row[href^="/console/notes/"]')),
      posts({ to: '/console/library?type=notes&notice=Deleted+by+the+walk.' }),
      say(`(HTMLFormElement.prototype.requestSubmit.call(document.querySelector('.main form[method="post"]')), 'a decision on ' + location.pathname)`), until('__submitted === 1', 'it landed'),
      say(`(document.querySelector('a.ml-row').focus(), 'a row has the focus')`), { keys: 'x' },
      check('edges: a landing on another page runs that page\'s scripts', `location.pathname === '/console/library' && document.querySelectorAll('.ml-pick:checked').length === 1 && ${KEPT}`, `location.pathname + ' ' + document.querySelectorAll('.ml-pick:checked').length + ' ticked'`),
      ...go('"/console/plans"'),
      check('edges: and the next link is swapped', `location.pathname === '/console/plans' && ${KEPT}`),
    ] },
    // Back within a screen, and onto one with the reading panel open.
    { url: '/console/projects', name: 'edges-back', probe: true, wait: 500, steps: [
      mark, ...go('"/console/sessions"'),
      say(`(window.__entries = history.length, 'entries: ' + history.length)`), ...go('"/console/sessions"'),
      check('edges: a press on the link of the screen shown adds no entry', `history.length === window.__entries && ${KEPT}`, 'history.length + ", was " + window.__entries'),
      say(`(scrollTo(0, 400), [...document.querySelectorAll('.main [data-seam-query] a[href], .main a[data-seam-query]')].find((a) => new URL(a.href).search !== location.search && !a.hash).click(), 'a filter is pressed, scrolled to ' + scrollY)`),
      until('location.search && !document.querySelector(".main[aria-busy]")', 'the filter is in'),
      say(`(scrollTo(0, 0), history.back(), 'Back, from the top')`), until('!location.search && scrollY === 400', 'the scroll is back'),
      check('edges: Back over a filter restores the scroll, also after a swap', `location.pathname === '/console/sessions' && scrollY === 400 && ${KEPT}`, 'scrollY'),
      say(`(document.querySelector('.main a[href^="/console/sessions/"]').click(), 'a session is read in the panel')`), until('SeamPanel.isOpen() && document.querySelector("#read-panel [data-panel-full]") && !document.querySelector("[data-panel-step=\'1\']").disabled', 'the panel is open'),
      seen, say(`(document.querySelector('[data-panel-full]').click(), 'Open full page')`), landed,
      seen, say(`(history.back(), 'Back')`), landed, until('SeamPanel.isOpen()', 'the panel is open again'),
      say(`(window.__peek = location.hash, 'reading ' + location.hash)`), { keys: 'j' }, until('location.hash !== window.__peek', 'j went on'),
      check('edges: Back onto an open panel finds its list again: j goes on', `SeamPanel.isOpen() && location.hash.startsWith('#peek=') && location.hash !== window.__peek && ${KEPT}`, 'location.hash'),
    ] },
    // A second press while the view's script is still on its way: from a
    // screen that has not loaded it (Plans has, for its own filter).
    { url: '/console/sessions', name: 'edges-twice', probe: true, wait: 500, steps: [
      mark,
      say(`(() => { const put = document.body.appendChild; window.__let = null; document.body.appendChild = function (n) { if (n.tagName !== 'SCRIPT' || window.__let) return put.call(this, n); n.type = 'held'; put.call(this, n); window.__let = () => { n.remove(); n.removeAttribute('type'); put.call(this, n); }; return n; }; return 'the next script is held'; })()`),
      say(`(SeamConsole.go('/console/library?type=memories'), 'pressed once')`), until('window.__let', 'its script is on its way'),
      hold(`(u, o) => o.headers && o.headers['X-Seam-Swap']`),
      seen, say(`(SeamConsole.go('/console/library?type=memories'), 'and again')`), until('__held.length === 1', 'asked for again'), letGo(), until('__answered === 1', 'and answered'),
      say(`(window.__let(), 'the script comes')`), landed,
      say(`(document.querySelector('a.ml-row').focus(), 'a row has the focus')`), { keys: 'x' },
      check('edges: a second press while the script loads waits for it too', `document.querySelectorAll('.ml-pick:checked').length === 1 && ${KEPT}`, `document.querySelectorAll('.ml-pick:checked').length + ' ticked'`),
    ] },
    // A passkey ceremony ends with its page. Plans draws the form under
    // peer_auth only: the walk brings a form, and a passkey that waits.
    { url: '/console/plans', name: 'edges-passkey', probe: true, wait: 500, steps: [
      mark,
      say(`new Promise((done, failed) => { window.__sent = []; window.SeamPasskey = { supported: () => true, busy: () => true, toJSON: () => ({}), refusal: String, post: (path) => { window.__sent.push(path); return Promise.resolve({ id: 'walk', message: 'Approved by the walk.' }); }, assert: (begun, signal) => new Promise((touch) => { window.__touch = touch; window.__signal = signal; }) };
        document.querySelector('.main').insertAdjacentHTML('beforeend', '<form id="proposals-form" method="post" data-passkey-begin="/walk/begin" data-passkey-finish="/walk/finish"><button>Approve</button></form><p id="proposals-status"></p>');
        const code = document.createElement('script'); code.src = '/console/static/page-proposals.js'; code.onload = () => done('the form is there'); code.onerror = failed; document.body.appendChild(code); })`),
      say(`(document.querySelector('#proposals-form button').click(), 'Approve is pressed')`), until('window.__touch', 'the passkey is asked for'),
      ...go('"/console/projects"'),
      say(`new Promise((done) => { window.__touch({}); requestAnimationFrame(() => requestAnimationFrame(() => done('touched, on another screen'))); })`),
      check('edges: a passkey asked for on a page that was left is called off, and nothing is posted', `window.__sent.join() === '/walk/begin' && !!window.__signal && window.__signal.aborted && ${KEPT}`, 'window.__sent.join(" ")'),
    ] },

    // ---- styles: a screen's stylesheet changes nothing on another screen ------
    // Now moves while it is watched (leases count down), so its look after a
    // swap is held to its look loaded alone a second time: what differs
    // between two loads is the fixture's doing.
    { url: '/console/now', name: 'styles', probe: true, wait: 1500, steps: [
      keepLook('now'),
      { goto: '/console/' }, keepLook('home'), mark,
      // As long after the swap as after a load: Now's script writes its
      // countdowns a second in.
      { click: nav('/console/now'), after: 1600 },
      check('styles: Now was swapped in, with Home\'s stylesheet still loaded', `${KEPT} && [...document.styleSheets].filter((s) => /screen-(home|now)\\.css/.test(s.href || '')).length === 2`),
      differs('now', 'swapped'),
      { click: nav('/console/'), after: 1600 },
      sameLook('home', 'styles: Home after Now looks as Home loaded alone'),
      { goto: '/console/now' },
      differs('now', 'loaded'),
      say(`(() => { const a = Number(sessionStorage.getItem('differs-swapped')), b = Number(sessionStorage.getItem('differs-loaded')); return (a <= b + 5 ? 'ok   ' : 'FAIL ') + 'styles: Now after Home looks as Now loaded alone -- ' + a + ' elements differ after the swap, ' + b + ' between two loads'; })()`),
    ] },
  ];
}

const a = args(process.argv.slice(2));
if (!a) {
  console.error('usage: node swap-walk.mjs --instances /abs/root/instances.json --out /abs/folder [--settle ms] [--slice i/n]');
  process.exit(2);
}
if (a.settle) SETTLE_MS = Number(a.settle);
mkdirSync(a.out, { recursive: true });
const batch = path.join(a.out, 'swap-walk.json');
writeFileSync(batch, JSON.stringify(jobs(a.out).filter((_, i) => i % a.part[1] === a.part[0]), null, 1));
const run = spawnSync(process.execPath, [path.join(HERE, 'shot.mjs'), '--instances', a.instances, '--batch', batch], { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
const log = (run.stdout || '') + (run.stderr || '');
writeFileSync(path.join(a.out, 'swap-walk.log'), log);

// The counters come in pairs (first, last): the same numbers, or a leak.
// While the stream is silent between the two readings every count is held
// exactly. A frame the stream carried meanwhile redraws the view or its
// badges (the fixture moves: a lease lapses), which changes what the view
// itself holds: then the timers that repeat, the observers and the listeners
// on document and window are still held exactly, and what goes with the
// view's nodes must have grown by less than one a round, which is what a
// leak a swap could not do.
const HELD = ['timeouts', 'intervals', 'observers', 'listeners', 'browserListeners', 'detached', 'documents'];
const WITH_THE_VIEW = ['timeouts', 'browserListeners', 'detached'];
// Nodes outside the document are the browser's to collect when it likes: their
// count wanders a little, and jumps by thousands when the browser keeps or
// drops one parsed page more. A jump comes with a document, and there are a
// few of them: Home and Review over 130 rounds kept three to five more, then
// stood still to the node for the last sixty. A view that is held is held
// every round. So nodes leak when both halves grew, each by five a round or
// more (far under what one held view weighs), and not with a document each;
// documents leak when every other round left one.
const A_ROUND = { detached: 5 };
const said = [];
let first = null;
let mid = null;
let title = '';
for (const l of log.split('\n')) {
  if (l.startsWith('eval => "')) {
    const text = JSON.parse(l.slice('eval => '.length));
    if (text.startsWith('leaks: ')) title = text;
    else if (text.startsWith('ok   ') || text.startsWith('FAIL ')) said.push(text);
  } else if (l.startsWith('counters first => ')) {
    first = JSON.parse(l.slice('counters first => '.length));
  } else if (l.startsWith('counters mid => ')) {
    mid = JSON.parse(l.slice('counters mid => '.length));
  } else if (l.startsWith('counters last => ') && first && mid) {
    const last = JSON.parse(l.slice('counters last => '.length));
    const frames = last.frames - first.frames;
    const half = (ROUNDS / 2) * A_ROUND.detached;
    const leaked = (k) => {
      if (k === 'documents') return last[k] - first[k] >= ROUNDS / 2;
      if (k === 'detached') return mid[k] - first[k] >= half && last[k] - mid[k] >= half && !(mid.documents > first.documents && last.documents > mid.documents);
      // A timer the first view still had pending may have run out by the last
      // reading: less of what goes with the view is no leak.
      return WITH_THE_VIEW.includes(k) ? last[k] - first[k] >= (frames ? ROUNDS : 1) : last[k] !== first[k];
    };
    const moved = HELD.filter(leaked).map((k) => `${k} ${first[k]} -> ${mid[k]} -> ${last[k]}`);
    const drift = HELD.filter((k) => last[k] !== first[k] && !leaked(k)).map((k) => `${k} ${first[k]} -> ${last[k]}`);
    const swapped = last.swaps - first.swaps === 2 * ROUNDS;
    said.push(`${moved.length || !swapped ? 'FAIL ' : 'ok   '}${title}: after ${ROUNDS} rounds (${last.swaps} swaps${swapped ? '' : ', the views were loaded, not swapped'}) ${moved.length ? moved.join(', ') : HELD.map((k) => `${k} ${last[k]}`).join(', ')}${drift.length ? ` (the stream carried ${frames} frame(s) between the readings and the view was redrawn: ${drift.join(', ')})` : ''}`);
    first = null;
    mid = null;
  } else if (/ failed: /.test(l) || (/^errors on /.test(l) && !/^errors on \/console\/projects: error: Failed to load resource: the server responded with a status of 404/.test(l)) || /^FAILED /.test(l)) {
    said.push(l);
  }
}
for (const l of said) console.log(l);
const oks = said.filter((l) => l.startsWith('ok   ')).length;
const fails = said.length - oks;
console.log(`swap-walk: ${oks} ok, ${fails} failed (shot.mjs exit ${run.status}); log ${path.join(a.out, 'swap-walk.log')}`);
process.exit(fails || run.status ? 1 : 0);
