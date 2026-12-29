#!/usr/bin/env node
// Home's walk: the deck on /console/, then the whole queue on
// /console/inbox decided with keys only, and the live refresh under it. A
// batch of steps for shot.mjs, as keys-walk.mjs is: real key presses, and
// after each a check read from the page.
//
//   node scripts/console-review/home-walk.mjs --instances /abs/root/instances.json --out /abs/folder
//
// --instances  the record instances.mjs wrote (A the owner's scale, E empty)
// --out        where the captures, the batch (home-walk.json) and the log (home-walk.log) go
// The browser is shot.mjs's: SEAMLESS_REVIEW_CHROME, see README.md.
//
// What it does, in order, on A:
//   1. captures Home at 1440, 720 and phone width, and refuses a
//      sideways scroll;
//   1a. the deck: one card, Not now sets a
//      card aside in the address and posts nothing, a whole load of the
//      bare address keeps it aside, Bring them back returns it, and a card
//      under the open one opens instead;
//   2. the briefing: the queue opens on it with no row selected, j opens a row,
//      Esc and the browser's Back return to it, and no key decides on it;
//   3. the live refresh: aims at a row, half-types an answer, then has one
//      item decided elsewhere and two arrive (real posts to the console's own
//      routes, so the daemon's own events redraw the page) and checks that
//      the answer, the aimed row and its place stay, that the line above the
//      queue says what changed, and that Show lets it in;
//   4. the keys' refusals: a and x with the focus outside the queue and the
//      pane decide nothing;
//   5. decides every item that blocks, with keys only, and counts the keys;
//      the last one leaves the briefing.
//
// Exit 0 when every check says ok; 1 when one fails or a step could not run;
// 2 for a mistyped invocation. It DECIDES EVERYTHING that waits on the
// instance and takes nothing back (no route does): run it on a throwaway
// instance, once per root, as everything here.
import { spawnSync } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = path.dirname(fileURLToPath(import.meta.url));
const HOME = '/console/'; // the bare address: inbox.go's homePath
const QUEUE = '/console/inbox'; // the whole queue: inbox.go's homeItemsPath

function args(argv) {
  const out = {};
  for (let i = 0; i < argv.length; i += 2) {
    const k = argv[i];
    if (!['--instances', '--out'].includes(k) || argv[i + 1] === undefined) return null;
    out[k.slice(2)] = argv[i + 1];
  }
  return out.instances && out.out && path.isAbsolute(out.instances) && path.isAbsolute(out.out) ? out : null;
}

// The page's side: W.ok(name, passed, detail) is what a step prints.
const INIT = `(() => {
  const W = window.W = { s: {}, keys: 0, typed: 0, done: [] };
  W.ae = () => document.activeElement;
  W.rail = () => document.getElementById('home-rail');
  W.rows = () => (W.rail() ? [...W.rail().querySelectorAll('a.rail-item[data-home-id]')] : []);
  W.ids = () => W.rows().map((a) => a.getAttribute('data-home-id') + (a.classList.contains('is-gone') ? '(gone)' : '')).join(' ');
  W.blocking = () => W.rows().filter((a) => a.hasAttribute('data-blocking') && !a.classList.contains('is-gone'));
  W.pane = () => { const s = document.querySelector('#lib-reader [data-home-item]'); return s ? s.getAttribute('data-home-item') : ''; };
  W.aimed = () => { const a = W.ae(); return !!a && a.matches('a.rail-item.selected') && a.getAttribute('data-home-id') === W.pane(); };
  W.brief = () => !!document.querySelector('#lib-reader [data-home-brief]') && !W.pane() && !document.querySelector('#home-rail .rail-item.selected') && !!document.querySelector('#home-rest[aria-current="page"]') && location.pathname === '${QUEUE}';
  W.top = () => Math.round(W.ae().getBoundingClientRect().top);
  // The aimed row's place once it stands: the same for ten frames (a busy computer draws a transition late).
  W.still = () => new Promise((done) => { let last = NaN, n = 0; const t = setInterval(() => { const y = W.top(); n = y === last ? n + 1 : 0; last = y; if (n >= 10) { clearInterval(t); done('stands at ' + y); } }, 50); });
  W.head = () => { const m = document.querySelector('.home-count strong'); return m ? Number(m.textContent) : 0; };
  // The deck (Home): the open card, the cards under it, and what is set aside.
  W.card = () => { const c = document.getElementById('home-card'); return c ? c.getAttribute('data-home-id') : ''; };
  W.peeks = () => [...document.querySelectorAll('#home-deck a[data-home-peek]')];
  W.later = () => new URLSearchParams(location.search).get('later') || '';
  W.line = () => { const l = document.querySelector('[data-home-new]'); return l && !l.hidden ? l.firstChild.textContent : ''; };
  W.answer = () => document.querySelector('#lib-reader input[data-home-answer]');
  W.armed = () => !!document.querySelector('#lib-reader button[data-armed]');
  W.toast = () => { const t = document.getElementById('live-toast'); return t && !t.hidden ? t.textContent.trim() : ''; };
  W.ok = (name, passed, detail) => (passed ? 'ok   ' : 'FAIL ') + name + (detail === undefined ? '' : ' -- ' + String(detail).slice(0, 200));
  W.post = (to, body) => fetch(to, { method: 'POST', headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'X-Seam-Follow': '1' }, body }).then((r) => r.status);
  // Decided elsewhere: the gate's own route, as its own page posts it.
  W.clearElsewhere = async (id) => {
    const d = new DOMParser().parseFromString(await (await fetch('/console/inbox/' + id + '?reader=1')).text(), 'text/html');
    const f = d.querySelector('form[data-home-gate]');
    return W.post(f.getAttribute('action'), 'mark=' + f.querySelector('[name=mark]').value + '&note=elsewhere');
  };
  // A new item: a ready task is made to wait on the owner (Tasks' own route).
  W.newGate = async (what) => {
    const d = new DOMParser().parseFromString(await (await fetch('/console/tasks')).text(), 'text/html');
    const g = d.getElementById('tl-g-ready');
    const all = g ? [...new Set(g.innerHTML.match(/\\/console\\/tasks\\/[0-9A-Z]{26}/g) || [])] : [];
    W.s.made = W.s.made || 0;
    if (all.length <= W.s.made) return 'no ready task left';
    const id = all[W.s.made++].slice(-26);
    return W.post('/console/tasks/' + id + '/gate', 'who=owner&what=' + encodeURIComponent(what) + '&decision=' + encodeURIComponent('Now, or after the freeze?'));
  };
  // Every key the walk presses is counted where the registry hears it.
  document.addEventListener('keydown', (e) => { if (/^(Shift|Control|Alt|Meta)$/.test(e.key)) return; if (e.key.length === 1 && SeamKeys.typing(e.target)) W.typed++; else W.keys++; }, true);
  return 'walk: ' + location.pathname + ', ' + W.rows().length + ' rows, ' + W.blocking().length + ' block, head ' + W.head();
})()`;

// check: a condition gets up to eight seconds to come true (keys-walk.mjs says why).
const check = (name, expr, detail) => ({ eval: `(async () => {
  const is = () => { try { return !!(${expr}); } catch (e) { return false; } };
  for (let i = 0; i < 80 && !is(); i++) await new Promise((r) => setTimeout(r, 100));
  return W.ok(${JSON.stringify(name)}, is()${detail ? ', ' + detail : ''});
})()` });
const stash = (key, expr) => ({ eval: `(W.s[${JSON.stringify(key)}] = (${expr}), 'kept ' + ${JSON.stringify(key)} + ' = ' + W.s[${JSON.stringify(key)}])` });
const noSideways = (name) => check(`${name}: no sideways scroll`, 'document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll(".main *")].every((e) => e.getBoundingClientRect().right <= innerWidth + 1 || getComputedStyle(e).position === "fixed" || e.closest("pre, .diffbox, [tabindex=\'0\']"))', 'document.documentElement.scrollWidth + " of " + innerWidth');

// One decision of the walk. shot.mjs has no branches, so the keys follow the
// fixture: after the live part the first GATES items are gates (oldest
// first), and the rest are not; each step checks that the item is of the
// kind its keys are for.
//   a gate:        a (the caret goes into the answer), the answer, Enter
//   the third one: a, Enter on the empty answer (asks once more), Enter
//   anything else: a (asks in the page), a
// Past the end of the queue the same keys reach nothing.
const GATES = 4;
function decideOne(n) {
  const gate = n <= GATES, bare = n === 3;
  const steps = [
    { eval: `(W.s.skip = W.blocking().length === 0, W.s.id = W.pane(), W.s.head = W.head(), W.s.k0 = W.keys, W.s.skip ? 'queue empty' : W.ok('item ${n}: the keys are aimed at what is read', W.aimed(), W.pane()))` },
    { key: 'a', after: 500 },
  ];
  if (gate) {
    steps.push({ eval: `W.ok('item ${n}: a gate, and a puts the caret in its answer and posts nothing', !!W.answer() && W.ae() === W.answer() && W.pane() === W.s.id && W.head() === W.s.head)` });
    if (bare) {
      steps.push(
        { key: 'Enter', after: 600 },
        { eval: `W.ok('item ${n}: Enter on the empty answer asks once more and posts nothing', W.armed() && SeamKeys.top() === 'confirm' && W.pane() === W.s.id && W.head() === W.s.head, SeamKeys.top())` },
      );
    } else {
      steps.push({ eval: `(document.execCommand('insertText', false, 'Go ahead, walk ${n}'), W.typed += 'Go ahead, walk ${n}'.length, W.ok('item ${n}: a typed answer lifts the question', ((b) => !b || !!(b.form.elements[b.getAttribute('data-confirm-unless')] || { value: '' }).value.trim())(document.querySelector('#lib-reader form[data-home-gate] button[data-confirm]'))))` });
    }
    steps.push({ key: 'Enter', after: 2800 });
  } else {
    steps.push(
      { eval: `W.s.skip ? '.' : W.ok('item ${n}: a asks first and posts nothing', !W.answer() && W.armed() && SeamKeys.top() === 'confirm' && W.pane() === W.s.id && W.head() === W.s.head, SeamKeys.top())` },
      { key: 'a', after: 2800 },
    );
  }
  steps.push({ eval: `W.s.skip ? '.' : (W.done.push(W.s.id.split(':')[0] + ' ' + (W.keys - W.s.k0)), W.ok('decided ${n}: ' + W.s.id.split(':')[0], W.head() === W.s.head - 1 && W.pane() !== W.s.id && (W.aimed() || W.blocking().length === 0), 'head ' + W.head() + ', next ' + (W.pane().split(':')[0] || 'none') + ', keys ' + (W.keys - W.s.k0) + ', toast: ' + W.toast()))` });
  return steps;
}

function jobs(out) {
  const shot = (name) => ({ shot: path.join(out, name + '.png') });
  const walk = [{ eval: INIT }, { key: 'j', after: 900 }, check('walk: j puts the focus on the first row, and the pane shows it', 'W.aimed()', 'W.pane()')];
  // Nine items wait after the live part; the loop runs past the end.
  for (let n = 1; n <= 10; n++) {
    walk.push(...decideOne(n));
    if (n === 1) walk.push(shot('home-walk-after-first'));
  }
  walk.push(
    check('walk: nothing blocks any more, and the head says so', 'W.head() === 0 && W.blocking().length === 0 && /Nothing waits on you/.test(document.querySelector(".mv2-count").textContent)', 'document.querySelector(".mv2-count").textContent.trim()'),
    check('walk: the last decision leaves the briefing, with the focus on it', 'W.brief() && W.ae().id === "home-brief-title"', 'W.ae().tagName + "#" + W.ae().id'),
    check('walk: Recently decided lists the decisions, none with an Undo', 'document.querySelectorAll("#hq-recent .gardener-recent-row").length >= 8 && !document.querySelector("#hq-recent form")', 'document.querySelectorAll("#hq-recent .gardener-recent-row").length + " lines"'),
    { eval: `'KEYS: ' + W.keys + ' key presses and ' + W.typed + ' typed characters decided ' + W.done.length + ' items: ' + W.done.join(', ')` },
    shot('home-walk-done'),
  );

  return [
    { url: HOME, name: 'home-1440', out: path.join(out, 'home-1440.png'), full: path.join(out, 'home-1440-full.png'), metrics: path.join(out, 'home-1440.json'), steps: [{ eval: INIT }, noSideways('1440')] },
    { url: HOME, name: 'home-light', theme: 'light', out: path.join(out, 'home-1440-light.png'), steps: [{ eval: INIT }] },
    { url: HOME, name: 'home-720', w: 720, h: 900, out: path.join(out, 'home-720.png'), full: path.join(out, 'home-720-full.png'), steps: [{ eval: INIT }, noSideways('720')] },
    { url: QUEUE, name: 'queue-720', w: 720, h: 900, out: path.join(out, 'queue-720.png'), steps: [{ eval: INIT }, noSideways('queue at 720'),
      check('720: the rail and the pane stack', 'document.getElementById("lib-reader").getBoundingClientRect().top >= document.querySelector(".lib-rail").getBoundingClientRect().bottom - 1') ] },
    { url: HOME, name: 'home-phone', mobile: true, out: path.join(out, 'home-phone.png'), full: path.join(out, 'home-phone-full.png'), metrics: path.join(out, 'home-phone.json'), steps: [{ eval: INIT }, noSideways('phone')] },
    { url: HOME, on: 'E', name: 'home-empty', out: path.join(out, 'home-empty.png'), steps: [
      { eval: `(document.querySelector('[data-empty="home"]') ? 'ok   ' : 'FAIL ') + 'an empty queue is a state of its own -- ' + document.querySelector('.main').innerText.replace(/\\s+/g, ' ').slice(0, 120)` } ] },
    {
      url: HOME, name: 'home-deck', out: path.join(out, 'home-deck.png'), steps: [
        { eval: INIT },
        stash('posts', '(W.s.n = 0, document.addEventListener("submit", () => { W.s.n++; }, true), 0)'),
        stash('first', 'W.card()'), stash('second', 'W.peeks()[0].getAttribute("data-home-id")'),
        check('deck: one card is open, and the count beside it is the sidebar\'s', '!!W.card() && document.querySelectorAll("#home-deck [data-home-item]").length === 1 && String(W.head()) === document.querySelector(".sidebar [data-badge=queue]").textContent.trim()', 'W.card() + ", " + W.head()'),
        check('deck: at most four cards wait under it', 'W.peeks().length <= 4', 'W.peeks().length'),
        { key: 'l', after: 1200 },
        check('deck: l sets the card aside: the address carries it, the next card is open, nothing is posted', 'W.later() === W.s.first && W.card() === W.s.second && W.s.n === 0', 'location.search'),
        check('deck: and the focus is on the card that took its place', 'W.ae().id === "home-card"', 'W.ae().tagName + "#" + W.ae().id'),
        // A whole load of the bare address: the script asks for what this tab
        // set aside once the document is read, and goes on hearing after it.
        { eval: 'sessionStorage.setItem("walk-deck", W.s.first + " " + W.s.second), "the two cards\' names, kept over the load"' },
        { goto: HOME }, { wait: 1500 }, { eval: INIT },
        stash('first', 'sessionStorage.getItem("walk-deck").split(" ")[0]'), stash('second', 'sessionStorage.getItem("walk-deck").split(" ")[1]'),
        stash('posts', '(W.s.n = 0, document.addEventListener("submit", () => { W.s.n++; }, true), 0)'),
        check('deck: Home\'s bare address keeps what this tab set aside', 'W.card() === W.s.second && W.later() === W.s.first', 'location.search'),
        { eval: 'document.getElementById("home-card").focus(), "focus on the card"' },
        { key: 'l', after: 1200 },
        check('deck: and l still sets a card aside after it', 'W.later() === W.s.first + "," + W.s.second && W.card() !== W.s.second && W.s.n === 0', 'location.search'),
        { eval: 'document.querySelector("[data-home-back]").click(), "a press on Bring them back"' }, { wait: 1200 },
        check('deck: Bring them back returns them', 'W.card() === W.s.first && !W.later() && !sessionStorage.getItem("seamless-home-later")', 'location.search'),
        stash('third', 'W.peeks()[1].getAttribute("data-home-id")'),
        { key: 'j', after: 300 }, { key: 'j', after: 300 },
        stash('posts', '(W.s.n = 0, 0)'),
        { keys: 'a x' },
        check('deck: a and x on a card under the open one decide nothing', 'W.s.n === 0 && !document.querySelector("#home-card button[data-armed]") && W.card() === W.s.first'),
        { key: 'Enter', after: 1200 },
        check('deck: Enter opens that card instead', 'W.card() === W.s.third && new URLSearchParams(location.search).get("card") === W.s.third', 'location.search'),
      ],
    },
    {
      url: QUEUE, name: 'home-briefing', out: path.join(out, 'home-item.png'), steps: [
        { eval: INIT },
        stash('posts', '(W.s.n = 0, document.addEventListener("submit", () => { W.s.n++; }, true), 0)'),
        check('briefing: the queue opens on it, with no row selected', 'W.brief()', 'document.getElementById("home-brief-title").textContent.trim()'),
        check('briefing: at most five plans that moved, three items that wait and three plans that stalled, one link each',
          'document.querySelectorAll("#hb-moved .home-plan").length <= 5 && document.querySelectorAll(".home-wait").length <= 3 && document.querySelectorAll("#hb-stalled .home-plan").length <= 3 && [...document.querySelectorAll("#home-brief .home-plan, .home-wait, .home-say")].every((s) => s.querySelectorAll("a").length === 1)',
          'document.querySelectorAll("#home-brief .home-plan").length + " plans, " + document.querySelectorAll(".home-wait").length + " that wait, " + document.querySelectorAll(".home-say").length + " lines"'),
        { keys: 'a x' },
        check('briefing: a and x decide nothing on it', 'W.s.n === 0 && !W.armed() && W.brief()'),
        { key: 'j', after: 900 },
        check('briefing: j opens the first row', 'W.aimed() && W.ae() === W.rows()[0] && location.pathname.endsWith(W.pane())', 'W.pane()'),
        { key: 'j', after: 900 },
        check('briefing: j again opens the second', 'W.aimed() && W.ae() === W.rows()[1]', 'W.pane()'),
        { key: 'Escape', after: 1500 },
        check('briefing: Esc returns to it, and the row that was open keeps the focus without opening again', 'W.brief() && W.ae() === W.rows()[1]', 'location.pathname + " title " + document.title'),
        { keys: 'a x' },
        check('briefing: a and x still decide nothing', 'W.s.n === 0 && !W.armed() && W.brief()'),
        { key: 'j', after: 900 },
        check('briefing: j goes on from there', 'W.aimed() && W.ae() === W.rows()[2]', 'W.pane()'),
        { eval: 'history.back(), "back"' }, { wait: 900 },
        check('briefing: the browser\'s Back returns to it', 'W.brief()', 'location.pathname'),
        { eval: 'W.rows()[0].click(), "a press on the first row"' }, { wait: 900 },
        check('briefing: a press opens a row', 'W.pane() === W.rows()[0].getAttribute("data-home-id")', 'W.pane()'),
        { eval: 'W.rows()[0].focus(), "focus on it"' }, { key: 'n', after: 300 }, { key: 'Escape', after: 300 },
        check('briefing: Esc in an answer goes to its row first', 'W.aimed()', 'W.pane()'),
        { key: 'Escape', after: 1200 },
        check('briefing: and to the briefing next', 'W.brief()'),
        { eval: 'document.querySelector(".home-ready-row").focus(), "focus on what can start"' }, { key: 'Enter', after: 1200 },
        check('briefing: a task that can start opens beside it', 'SeamPanel.isOpen()'),
        { key: 'Escape', after: 600 },
        check('briefing: Esc closes the panel, and the briefing is still there', '!SeamPanel.isOpen() && W.brief()'),
        // A g-chord's landing asks for the first row that waits (rows.js).
        { eval: 'sessionStorage.setItem("seamless-land", "1"), "a g-chord\'s mark"' }, { goto: QUEUE }, { eval: INIT },
        check('briefing: a g-chord lands on it, not on a row', 'W.brief() && W.ae().id === "home-brief-title"', 'W.ae().tagName + "#" + W.ae().id'),
        { key: 'j', after: 900 },
        check('briefing: and j opens the first row', 'W.aimed() && W.ae() === W.rows()[0]', 'W.pane()'),
      ],
    },
    {
      url: QUEUE, name: 'home-live', steps: [
        { eval: INIT },
        { key: 'j', after: 900 }, stash('at', 'W.pane()'), stash('order', 'W.ids()'),
        check('live: j aims at the first row', 'W.aimed()', 'W.pane()'),
        { key: 'n', after: 400 },
        check('live: n puts the caret in the answer', 'W.ae() === W.answer()'),
        { type: 'half an ans' },
        // One gate is decided elsewhere, and a new one arrives.
        stash('other', 'W.rows().filter((a) => /^gates:/.test(a.getAttribute("data-home-id")))[2].getAttribute("data-home-id")'),
        { eval: 'W.clearElsewhere(W.s.other).then((s) => W.ok("live: another gate is decided elsewhere (its own route)", s === 204, s))' },
        { eval: 'W.newGate("walk ask one").then((s) => W.ok("live: a new gate arrives (Tasks\' own route)", s === 204, s))' },
        { wait: 4000 },
        check('live: while an answer is typed nothing is redrawn: the answer, the caret and the queue stay', 'W.ae() === W.answer() && W.answer().value === "half an ans" && W.ids() === W.s.order', 'W.answer() && W.answer().value'),
        { key: 'Escape', after: 300 }, { eval: 'W.still()' }, stash('top', 'W.top()'),
        check('live: Esc leaves the answer for its row', 'W.aimed() && W.pane() === W.s.at', 'W.ae().id'),
        { wait: 3500 },
        check('live: the refresh that waited leaves the aimed row where it was', 'W.aimed() && W.pane() === W.s.at && W.top() === W.s.top && W.ids().replace(/\\(gone\\)/g, "") === W.s.order', 'W.top() + " was " + W.s.top'),
        check('live: the half-typed answer is still there', 'W.answer() && W.answer().value === "half an ans"', 'W.answer() && W.answer().value'),
        check('live: the line above the queue says what changed', 'W.line() === "1 new item, 1 decided elsewhere" && !!document.querySelector("[data-home-show]")', 'W.line()'),
        check('live: the item decided elsewhere is struck where it stands', 'W.rows().filter((a) => a.classList.contains("is-gone")).map((a) => a.getAttribute("data-home-id")).join() === W.s.other'),
        check('live: the head already counts as the server does', 'W.head() === W.blocking().length + 1', 'W.head() + " with " + W.blocking().length + " rows drawn"'),
        { eval: 'W.newGate("walk ask two").then((s) => W.ok("live: a second gate arrives while a row is aimed at", s === 204, s))' },
        { wait: 4000 },
        check('live: it is counted in the line, and still nothing moved', 'W.line() === "2 new items, 1 decided elsewhere" && W.aimed() && W.top() === W.s.top', 'W.line()'),
        shot('home-live-held'),
        // Show: Shift+Tab from the first row reaches it; Enter presses it.
        { eval: 'document.querySelector("[data-home-show]").focus(), "focus on Show"' },
        { key: 'Enter', after: 3000 },
        check('live: Show lets them in: the queue is the server\'s', 'W.ids() === document.querySelector(".home-page").getAttribute("data-home-order") && !W.line() && W.rows().length === W.s.order.split(" ").length + 1', 'W.rows().length + " rows"'),
        check('live: and the focus is on the row the pane shows', 'W.aimed() && W.pane() === W.s.at', 'W.ae().tagName + "#" + W.ae().id'),
        check('live: the answer is still there', 'W.answer() && W.answer().value === "half an ans"', 'W.answer() && W.answer().value'),
        shot('home-live-shown'),
        // The refusals: with the focus outside the queue and the pane, a and x do nothing.
        { eval: 'document.querySelector("nav a[href=\\"/console/projects\\"]").focus(), "focus in the sidebar, on Work"' },
        stash('posts', '(W.s.n = 0, document.addEventListener("submit", () => { W.s.n++; }, true), 0)'),
        { keys: 'a x' },
        check('refusal: a and x with the focus in the sidebar decide nothing', 'W.s.n === 0 && !W.armed() && SeamKeys.top() === "page" && /^\\/console\\/inbox(\\/.+)?$/.test(location.pathname)', 'SeamKeys.top()'),
        // A row that is not the one read: the key waits for its pane.
        { eval: '(W.rows()[3].focus(), W.ok("refusal: a row that just took the focus is not yet the one read", !W.aimed()))' },
        { key: 'a', after: 50 },
        check('refusal: a pressed before the pane arrives decides nothing', 'W.s.n === 0 && !W.armed()'),
      ],
    },
    { url: QUEUE, name: 'home-walk', steps: walk },
  ];
}

const a = args(process.argv.slice(2));
if (!a) {
  console.error('usage: node home-walk.mjs --instances /abs/root/instances.json --out /abs/folder');
  process.exit(2);
}
mkdirSync(a.out, { recursive: true });
const batch = path.join(a.out, 'home-walk.json');
writeFileSync(batch, JSON.stringify(jobs(a.out), null, 1));
const run = spawnSync(process.execPath, [path.join(HERE, 'shot.mjs'), '--instances', a.instances, '--batch', batch], { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
const log = (run.stdout || '') + (run.stderr || '');
writeFileSync(path.join(a.out, 'home-walk.log'), log);
const lines = log.split('\n').filter((l) => l.startsWith('eval => "') || / failed: /.test(l) || /^errors on /.test(l));
const said = lines.map((l) => (l.startsWith('eval => "') ? JSON.parse(l.slice('eval => '.length)) : l));
for (const l of said) if (/^(ok   |FAIL |KEYS: |walk: )/.test(l) || !l.startsWith('kept ')) console.log(l);
const oks = said.filter((l) => l.startsWith('ok   ')).length;
const fails = said.filter((l) => l.startsWith('FAIL ') || / failed: /.test(l) || /^errors on /.test(l)).length;
console.log(`home-walk: ${oks} ok, ${fails} failed (shot.mjs exit ${run.status}); log ${path.join(a.out, 'home-walk.log')}`);
process.exit(fails || run.status ? 1 : 0);
