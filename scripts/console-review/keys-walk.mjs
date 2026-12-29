#!/usr/bin/env node
// The keyboard walk: the sidebar's places, then each daily screen with keys
// only (move, read, back, copy, decide, undo), Review decided by group, Help's three tabs and its keys against the key
// registry, the palette's
// Actions, and the registry's refusals (typing, a modifier, an editable
// element, an input method composing). It is a batch of steps for shot.mjs:
// real key presses, and after each a check read from the page.
//
//   node scripts/console-review/keys-walk.mjs --instances /abs/root/instances.json --out /abs/folder
//
// --instances  the record instances.mjs wrote (A the owner's scale, D the Diary)
// --out        where the captures, the batch (keys-walk.json) and the log (keys-walk.log) go
// --reach      load (default) opens each screen as a page; swap reaches it from another screen in place
// The browser is shot.mjs's: SEAMLESS_REVIEW_CHROME, see README.md.
//
// Exit 0 when every check says ok; 1 when one fails or a step could not run;
// 2 for a mistyped invocation. It posts decisions (a task marked done, a
// star, an archive, a group of Review) and takes each back: run it on a
// throwaway instance, as everything here.
import { spawnSync } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = path.dirname(fileURLToPath(import.meta.url));

function args(argv) {
  const out = {};
  for (let i = 0; i < argv.length; i += 2) {
    const k = argv[i];
    if (!['--instances', '--out', '--reach'].includes(k) || argv[i + 1] === undefined) return null;
    out[k.slice(2)] = argv[i + 1];
  }
  if (out.reach !== undefined && out.reach !== 'swap' && out.reach !== 'load') return null;
  return out.instances && out.out && path.isAbsolute(out.instances) && path.isAbsolute(out.out) ? out : null;
}

// --reach swap: every screen is reached by a swap from another one, not by a
// load (the instant shell, navigation.js): the document was kept, and the
// same steps must hold on the view that was swapped in. A screen the server
// does not list (Settings) loads whole, and Review's address goes on to the
// item it shows.
function reached(job) {
  const from = job.url.startsWith('/console/sessions') ? '/console/now' : '/console/sessions';
  return { ...job, url: from, steps: [
    { eval: `(window.__kept = 1, SeamConsole.go(${JSON.stringify(job.url)}), 'reach ' + ${JSON.stringify(job.url)} + ' by a swap')` },
    { wait: 1500 },
    { eval: `(() => { const url = ${JSON.stringify(job.url)}, path = url.split('?')[0], here = location.pathname + location.search;
      const listed = document.querySelector('meta[name="seamless-swap"]').content.split(' ').some((p) => (p.endsWith('/*') ? path.startsWith(p.slice(0, -1)) : p === path));
      return ((here === url || here.startsWith(url + '/')) && (window.__kept === 1) === listed ? 'ok   ' : 'FAIL ') + ${JSON.stringify(job.name)} + (listed ? ': reached by a swap, in the same document -- ' : ': not listed for a swap, loaded whole -- ') + here; })()` },
    ...job.steps,
  ] };
}

// The page's side of a check: W.ok(name, passed, detail) is what a step prints.
const INIT = `(() => {
  const W = window.W = { s: {}, copied: [] };
  W.ae = () => document.activeElement;
  W.row = () => { const a = W.ae(); return a && a.closest ? a.closest('[data-row], [data-ml-list] a.ml-row') : null; };
  W.rid = () => { const r = W.row(); return r ? r.id : ''; };
  W.ring = () => { const r = W.row(); if (!r) return false; const t = SeamRows.target(r); return W.ae() === t && t.matches(':focus-visible'); };
  W.toast = () => { const t = document.getElementById('live-toast'); return t && !t.hidden ? t.textContent : ''; };
  W.undo = () => !!document.querySelector('#live-toast:not([hidden]) button.toast-action');
  W.ok = (name, passed, detail) => (passed ? 'ok   ' : 'FAIL ') + name + (detail === undefined ? '' : ' -- ' + String(detail).slice(0, 160));
  try { Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: (t) => { W.copied.push(t); return Promise.resolve(); } } }); } catch (e) {}
  return 'walk: ' + location.pathname + ', ' + document.querySelectorAll('.main [data-rows] [data-row]').length + ' rows marked, top scope ' + SeamKeys.top();
})()`;

// PLACES reads the sidebar: its rows, the one that is open and the page's.
const PLACES = `(() => {
  const name = (a) => a ? a.dataset.tip : '';
  const tops = () => [...document.querySelectorAll('nav.nav .nav-scroll > a')];
  const open = () => document.querySelector('nav.nav .nav-list:not([hidden])');
  window.P = {
    rows: () => tops().map(name).join(' '),
    row: (label) => tops().find((a) => name(a) === label),
    open: () => open() ? open().getAttribute('aria-label') : '',
    lists: () => [...document.querySelectorAll('nav.nav .nav-list')].map((l) => l.getAttribute('aria-label')).join(' '),
    current: () => name(document.querySelector('nav.nav a[aria-current="page"]')),
    home: () => (tops()[0].querySelector('.count') || { textContent: '0' }).textContent,
    fits: () => { const s = document.querySelector('.nav-scroll'); return s.scrollHeight <= s.clientHeight; },
  };
  return 'places: ' + P.rows();
})()`;

// SECTIONS reads Settings' list.
const SECTIONS = `(() => {
  const links = () => [...document.querySelectorAll('.settings-subnav [data-section-link]')];
  window.T = {
    links,
    rows: () => links().map((a) => a.dataset.sectionLink),
    link: (id) => links().find((a) => a.dataset.sectionLink === id),
    open: () => { const on = links().filter((a) => a.getAttribute('aria-current') === 'page'); return on.length === 1 ? on[0].dataset.sectionLink : on.length + ' rows marked'; },
  };
  return 'sections: ' + T.rows().join(' ');
})()`;

// check: a condition gets up to eight seconds to come true, so a busy machine is no failure; one that says something did
// NOT happen holds at once, and its step's own wait is what gives it the time to.
const check = (name, expr, detail) => ({ eval: `(async () => {
  const is = () => { try { return !!(${expr}); } catch (e) { return false; } };
  for (let i = 0; i < 80 && !is(); i++) await new Promise((r) => setTimeout(r, 100));
  return W.ok(${JSON.stringify(name)}, is()${detail ? ', ' + detail : ''});
})()` });
const stash = (key, expr) => ({ eval: `(W.s[${JSON.stringify(key)}] = (${expr}), 'kept ' + ${JSON.stringify(key)} + ' = ' + W.s[${JSON.stringify(key)}])` });

// move: j puts the ring on a row, j and k move it, on one level.
const move = (screen) => [
  { keys: 'j' }, stash('r1', 'W.rid()'),
  check(`${screen}: j puts the focus ring on the first row`, 'W.s.r1 && W.ring()', 'W.rid()'),
  { keys: 'j' }, stash('r2', 'W.rid()'),
  check(`${screen}: j moves to the next row`, 'W.s.r2 && W.s.r2 !== W.s.r1 && W.ring()', 'W.rid()'),
  { keys: 'k' },
  check(`${screen}: k moves back`, 'W.rid() === W.s.r1 && W.ring()', 'W.rid()'),
];
// read and back: Enter reads the row in place, Esc returns to the row.
const readBack = (screen, scope) => [
  stash('at', 'W.rid()'), stash('path', 'location.pathname'),
  { key: 'Enter', after: 1200 },
  check(`${screen}: Enter reads the row in place (${scope})`, `SeamKeys.top() === ${JSON.stringify(scope)} && location.pathname === W.s.path`, 'SeamKeys.top() + " " + location.pathname'),
  { key: 'Escape', after: 900 },
  check(`${screen}: Esc goes back to the row`, 'SeamKeys.top() === "page" && W.rid() === W.s.at', 'SeamKeys.top() + " " + W.rid() + " " + W.ae().tagName'),
];
// On the Work board the first rows are what waits on the owner. onList puts
// the focus on the first row of the Tasks list itself, and moveFrom is move
// from the row that has the focus.
const onList = { eval: `(() => { const r = document.querySelector('.main #tl-list [data-row]'); if (r) SeamRows.target(r).focus(); return 'on the list: ' + (r ? r.id : 'no row'); })()` };
const moveFrom = (screen) => [
  stash('r1', 'W.rid()'),
  check(`${screen}: the focus ring is on the list's first row`, 'W.s.r1 && W.ring()', 'W.rid()'),
  { keys: 'j' }, stash('r2', 'W.rid()'),
  check(`${screen}: j moves to the next row`, 'W.s.r2 && W.s.r2 !== W.s.r1 && W.ring()', 'W.rid()'),
  { keys: 'k' },
  check(`${screen}: k moves back`, 'W.rid() === W.s.r1 && W.ring()', 'W.rid()'),
];
const copy = (screen, want, what = 'id') => [
  { eval: 'W.copied.length = 0, "clipboard watched"' },
  { key: 'c', after: 500 },
  check(`${screen}: c copies the row's ${what}`, `W.copied.length === 1 && (${want})`, 'W.copied.join(",") + " | " + W.toast()'),
];

function jobs(out) {
  const shot = (name) => ({ shot: path.join(out, name + '.png') });
  return [
    {
      // The places: one open at a time, each row a link to its first screen,
      // every screen's letter reachable whichever is open.
      url: '/console/sessions', name: 'places', steps: [
        { eval: INIT }, { eval: PLACES },
        check('Places: six rows, and the page\'s own place is the one open', 'P.rows() === "Home Work Diary Agents Library System" || P.rows() === "Home Work Agents Library System"', 'P.rows()'),
        check('Places: Sessions is in Agents, and its row is the current one', 'P.open() === "Agents" && P.current() === "Sessions"', 'P.open() + ": " + P.current()'),
        check('Places: the sidebar fits without scrolling', 'P.fits()', 'innerWidth + "x" + innerHeight'),
        check('Places: Home\'s number is the tab\'s', 'document.title.indexOf("(" + P.home() + ") ") === 0', 'P.home() + " | " + document.title'),
        shot('places-agents'),
        { key: 'g', after: 300 },
        check('Places: g lists the letters place by place', '[...document.querySelectorAll(".chord-hint .chord-place")].map(e => e.textContent).join(" ") === P.lists() && document.querySelectorAll(".chord-hint li:not(.chord-place)").length === document.querySelectorAll("nav.nav a[data-key]").length', 'P.lists()'),
        shot('places-chord'),
        { key: 'Escape', after: 300 },
        // A live refresh patches the nav and leaves the focus on its row.
        { eval: 'document.querySelector("nav.nav a[href=\\"/console/mishaps\\"]").focus(), "on Mishaps"' },
        { eval: '(fetch(location.href, { headers: { "X-Seam-Partial": "1", "X-Seam-Live": "1" } }).then(r => r.text()).then(t => { W.s.patched = SeamConsole.patchPage(new DOMParser().parseFromString(t, "text/html"), "live"); }), "a live refresh asked for")', after: 2500 },
        { wait: 1500 },
        check('Places: a live refresh leaves the focus on the row and the place open', 'W.s.patched && W.ae().getAttribute("href") === "/console/mishaps" && P.open() === "Agents"', 'W.ae().getAttribute("href")'),
        // The letter of a screen in a closed place.
        { keys: 'g m', after: 2000 },
        { eval: INIT }, { eval: PLACES },
        check('Places: g m opens the Library on Memories, and Library is the open place', 'location.pathname + location.search === "/console/library?type=memories" && P.open() === "Library" && P.current() === "Memories and notes"', 'location.pathname + location.search + " " + P.open() + ": " + P.current()'),
        check('Places: the longest list fits too', 'P.fits()', 'document.querySelectorAll("nav.nav a[data-tip]").length + " links"'),
        shot('places-library'),
        // A place's row, by Enter: a page of its own, with no script's state.
        { eval: 'P.row("Work").focus(), "on Work"' },
        { key: 'Enter', after: 2000 },
        { eval: INIT }, { eval: PLACES },
        check('Places: Enter on Work opens its first screen', 'location.pathname === "/console/projects" && P.open() === "Work" && P.current() === "Projects"', 'location.pathname'),
        check('Places: the lists of the others are in the page, hidden', '[...document.querySelectorAll(".nav-list")].filter(l => l.hidden).length === document.querySelectorAll(".nav-list").length - 1'),
        { press: 'Meta+k', after: 600 },
        check('Palette: a screen says the place it is in', '[...document.querySelectorAll("#cmdk-list .cmdk-opt")].some(o => /Review/.test(o.textContent) && /Library/.test(o.textContent))'),
        { type: 'System' }, { wait: 700 },
        check('Palette: a section is found by its name, before the place that has it too', '(t => /^Settings \u203a System/.test(t[0]) && /^System.*opens Settings/.test(t[1]))([...document.querySelectorAll("#cmdk-list .cmdk-opt")].map(o => o.textContent.trim()))', '[...document.querySelectorAll("#cmdk-list .cmdk-opt")].slice(0, 2).map(o => o.textContent.trim()).join(" | ")'),
        shot('places-palette'),
        { key: 'Escape', after: 400 },
      ],
    },
    {
      // Home's queue by its row keys, deciding nothing: home-walk.mjs decides.
      url: '/console/inbox', name: 'home', steps: [
        { eval: INIT },
        stash('head', 'document.querySelector(".mv2-count").textContent.trim()'),
        ...move('Home'),
        { wait: 900 },
        check('Home: the pane follows the row', 'document.querySelector("#lib-reader [data-home-item]").getAttribute("data-home-item") === W.row().getAttribute("data-home-id")', 'location.pathname'),
        { key: ']', after: 900 },
        check('Home: ] goes to the first row of the next lane', 'W.ring() && W.rid() !== W.s.r1 && W.row() === W.row().closest("[data-home-lane]").querySelector("[data-row]")', 'W.row().closest("[data-home-lane]").id'),
        { key: '[', after: 900 },
        check('Home: [ goes back to the first row, and the pane with it', 'W.rid() === W.s.r1 && W.ring() && document.querySelector("#lib-reader [data-home-item]").getAttribute("data-home-item") === W.row().getAttribute("data-home-id")', 'W.rid()'),
        shot('home-ring'),
        { key: 'a', after: 400 },
        check('Home: a on a gate puts the caret in its answer and decides nothing', 'W.ae().matches("#lib-reader input[name=note]") && !W.toast()', 'W.ae().name + " " + W.toast()'),
        { type: 'Saturday' },
        { key: 'Escape', after: 400 },
        check('Home: Esc leaves the answer for its row, what was typed stays, and the count too', 'W.rid() === W.s.r1 && document.querySelector("#lib-reader input[name=note]").value === "Saturday" && document.querySelector(".mv2-count").textContent.trim() === W.s.head', 'W.rid() + " " + W.s.head'),
        { key: 'End', after: 900 },
        check('Home: End goes to the last row, a line nothing counts', 'W.ring() && !W.row().hasAttribute("data-blocking")', 'W.rid()'),
        { eval: '[...document.querySelectorAll(".main a,.main button,.main input,.main select,.main summary,.main [tabindex]")].filter(e=>e.tabIndex>=0&&!e.disabled&&e.getClientRects().length).length + " tab stops in main"' },
      ],
    },
    {
      url: '/console/now', name: 'now', steps: [
        { eval: INIT },
        ...move('Now'),
        ...readBack('Now', 'panel'),
        // An agent's row (agent_shared.html): c copies its name, Right goes in to its claims.
        ...copy('Now', 'W.copied[0] === W.row().querySelector(".agent-name").getAttribute("data-copy")', 'name'),
        { key: 'ArrowRight', after: 300 },
        check('Now: Right goes in to the agent\'s claims', 'W.row().matches(".agent-claim") && W.ring()', 'W.rid()'),
        ...copy('Now, a claim', '/^[0-9A-Z]{26}$/.test(W.copied[0]) && W.rid() === "cl-" + W.copied[0]'),
        { key: 'ArrowLeft', after: 300 },
        check('Now: Left goes back to the agent', 'W.rid() === W.s.r1 && W.ring()', 'W.rid()'),
        shot('now-ring'),
      ],
    },
    {
      // Sessions, by the same row; then a session's page, its timeline folded.
      url: '/console/sessions', name: 'sessions', steps: [
        { eval: INIT },
        ...move('Sessions'),
        ...readBack('Sessions', 'panel'),
        ...copy('Sessions', 'W.copied[0] === W.row().querySelector(".agent-name").getAttribute("data-copy")', 'name'),
        // A live refresh keeps the ring on the row and the page where it was.
        stash('at', 'W.rid()'), stash('y', 'scrollY'),
        { eval: '(fetch(location.href, { headers: { "X-Seam-Partial": "1", "X-Seam-Live": "1" } }).then(r => r.text()).then(t => { W.s.patched = SeamConsole.patchPage(new DOMParser().parseFromString(t, "text/html"), "live"); }), "a live refresh asked for")', after: 2500 },
        check('Sessions: a live refresh leaves the ring on its row and the page where it was', 'W.s.patched && W.rid() === W.s.at && W.ring() && scrollY === W.s.y', 'W.rid() + " " + scrollY'),
        { key: ']', after: 300 },
        check('Sessions: ] goes to the first row of the next state', 'W.row().closest("[data-group]").getAttribute("data-group") !== "live" && W.row() === W.row().closest("[data-group]").querySelector("[data-row]")', 'W.row().closest("[data-group]").getAttribute("data-group")'),
        shot('sessions-ring'),
        { press: 'Shift+Enter', after: 2000 },
        { eval: INIT },
        check('Session: the page answers the five questions, in order', '[...document.querySelectorAll(".session-part")].map(e => e.id).join(" ") === "session-asked session-did session-given session-cost session-wrong"', '[...document.querySelectorAll(".session-part")].map(e => e.id).join(" ")'),
        check('Session: the timeline is folded', '!document.getElementById("session-timeline").open'),
        { eval: 'document.querySelector("#session-timeline > summary").focus(), "on the timeline"' },
        { key: 'Enter', after: 400 },
        check('Session: Enter unfolds it', 'document.getElementById("session-timeline").open'),
        shot('session-timeline'),
      ],
    },
    {
      url: '/console/tasks', name: 'tasks', steps: [
        { eval: INIT },
        // The Work board (S2): j lands on what waits on the owner where the lens draws some, else on the list.
        { keys: 'j' },
        check('Tasks: j lands on what waits on you, where the lens draws some', 'W.ring() && (document.querySelector(".main #work-waits") ? W.row().hasAttribute("data-work-wait") : !!W.row().closest("#tl-list"))', 'W.rid()'),
        onList,
        ...moveFrom('Tasks'),
        ...readBack('Tasks', 'panel'),
        ...copy('Tasks', '/^[0-9A-Z]{26}$/.test(W.copied[0]) && W.s.r1.indexOf(W.copied[0]) > 0'),
        { key: ']', after: 300 }, stash('g2', 'W.row().parentElement.id'),
        check('Tasks: ] goes to the first row of the next group', 'W.s.g2 && W.s.g2 !== "tl-g-needs" && W.ring() && W.row() === W.row().parentElement.querySelector("[data-row]")', 'W.s.g2'),
        { key: '[', after: 300 },
        check('Tasks: [ goes back to the first row of the group before', 'W.rid() === W.s.r1', 'W.rid()'),
        shot('tasks-ring'),
        // A ready task: a marks it done, the toast offers Undo, z takes it back.
        { keys: '] ]' }, stash('ready', 'W.rid()'),
        check('Tasks: two groups down is a ready task', 'W.row().parentElement.id === "tl-g-ready" && W.row().querySelector("button[data-row-key=a][data-task-act=done]")', 'W.row().parentElement.id'),
        { key: 'a', after: 2000 },
        check('Tasks: a marks the focused task done; the toast offers Undo', '/^Marked done/.test(W.toast()) && W.undo() && (!document.getElementById(W.s.ready) || document.getElementById(W.s.ready).parentElement.id !== "tl-g-ready")', 'W.toast()'),
        check('Tasks: the ring is on the row that took its place, not on the body', 'W.ring() && W.rid() !== W.s.ready && W.row().parentElement.id === "tl-g-ready"', 'W.ae().tagName + " " + W.rid()'),
        shot('tasks-decided'),
        { key: 'z', after: 2000 },
        check('Tasks: z presses Undo, and the task is ready again', 'document.getElementById(W.s.ready) && document.getElementById(W.s.ready).parentElement.id === "tl-g-ready"', 'W.toast()'),
        shot('tasks-undone'),
        // Shift+Enter opens the page (the last step: it leaves the list, and W with it).
        { key: 'j' },
        { press: 'Shift+Enter', after: 1500 },
        { eval: '(/^\\/console\\/tasks\\/[0-9A-Z]{26}$/.test(location.pathname) ? "ok   " : "FAIL ") + "Tasks: Shift+Enter opens the task\'s own page -- " + location.pathname' },
      ],
    },
    {
      // Plans: a plan is a card (plan_shared.html's plan-line), and the
      // cards that need you come first. What waits on you is one line of
      // its card, a link to where it is answered: the board takes no answer.
      // A card names the steps that can be worked now, as rows of its own,
      // and Right from one of them opens the card on that step.
      url: '/console/plans', name: 'plans', steps: [
        { eval: INIT },
        ...move('Plans'),
        check('Plans: the first card is one that needs you, where one does', '!document.querySelector(".main .plan-card[data-plan-state=needs_you]") || W.row().getAttribute("data-plan-state") === "needs_you"', 'W.rid()'),
        shot('plans-ring'),
        { eval: `(() => { const c = [...document.querySelectorAll('.main .plan-card[data-row]')].find((e) => e.querySelector('a[data-plan-waits]') && !e.querySelector('button[data-row-key=a]')); const l = c && c.querySelector('a[data-plan-waits]'); W.s.waits = c ? c.id : ''; if (c) SeamRows.target(c).focus(); return W.ok('Plans: what waits on you is one line of its card, a link to where it is answered', !!c && /^\\/console\\/(inbox|plans)\\//.test(l.getAttribute('href')) && !c.querySelector('input[name=note]'), l ? l.getAttribute('href') : ''); })()` },
        { key: 'a', after: 400 },
        check('Plans: a on that card decides nothing', 'W.rid() === W.s.waits && W.ring() && !document.querySelector("button[data-armed]") && !W.toast() && location.pathname === "/console/plans"', 'W.ae().tagName + " " + W.rid() + " " + W.toast()'),
        // A captured plan to approve carries Approve on that line: a asks first, and Esc takes the question back.
        { eval: `(() => { const b = document.querySelector('.main .plan-card[data-row] form.plan-approve button[data-row-key=a]'); const c = b && b.closest('[data-row]'); W.s.cap = c ? c.id : ''; if (c) SeamRows.target(c).focus(); return W.ok('Plans: a captured plan to approve is a card with Approve on it', !!c, W.s.cap); })()` },
        { key: 'a', after: 500 },
        check('Plans: a on it asks first, in the page, and approves nothing', 'W.rid() === W.s.cap && !!W.row().querySelector("button[data-armed]") && !W.toast()', 'document.querySelector(".confirm-note") && document.querySelector(".confirm-note").textContent'),
        { key: 'Escape', after: 400 },
        check('Plans: Esc takes the question back, the focus still on the card', 'W.rid() === W.s.cap && W.ring() && !document.querySelector("button[data-armed]") && SeamKeys.top() === "page"', 'SeamKeys.top() + " " + W.rid()'),
        // On to the first shut card that names a step: its tag copied, then into the step, read in place and copied.
        { eval: `(() => { const c = [...document.querySelectorAll('.main .plan-card[data-row]')].find((e) => e.querySelector(':scope > details.plan-fold:not([open]) [data-plan-steps]') && e.querySelector('.wk-now-row')); W.s.r2 = c ? c.id : ''; if (c) SeamRows.target(c).focus(); return W.ok('Plans: a shut card names a step that can be worked now', !!c, W.s.r2); })()` },
        ...copy('Plans', '/^plan:/.test(W.copied[0])'),
        { key: 'ArrowRight', after: 300 }, stash('line', 'W.rid()'),
        check('Plans: Right goes into the steps the card names', 'W.row().matches(".wk-now-row") && W.row().parentElement.closest("[data-row]").id === W.s.r2 && W.ring()', 'W.rid()'),
        ...readBack('Plans, a named step', 'panel'),
        ...copy('Plans, a named step', '/^[0-9A-Z]{26}$/.test(W.copied[0]) && W.rid() === "now-" + W.copied[0]'),
        // Right from it opens the card: its steps are fetched, and the focus goes to that step among them.
        { key: 'ArrowRight', after: 1500 },
        check('Plans: Right from it opens the card, and its steps load', 'document.getElementById(W.s.r2).querySelector("details.plan-fold").open && !!document.getElementById(W.s.r2).querySelector("[data-plan-steps][data-loaded=\\"1\\"] details.step")', 'W.rid()'),
        check('Plans: the focus is on that step, among the card\'s steps', 'W.row() && W.row().matches("details.step") && "now-" + W.rid() === W.s.line && W.ae().tagName === "SUMMARY" && W.ring()', 'W.ae().tagName + " " + W.rid()'),
        stash('step', 'W.rid()'),
        { key: 'j', after: 300 },
        check('Plans: j inside a card moves among its steps', 'W.row().matches("details.step") && W.rid() !== W.s.step', 'W.rid()'),
        // The step the card named is copied already: this one is another.
        ...copy('Plans, on a step', 'W.copied[0] === W.rid()'),
        // A step whose gate asks you a question keeps the answer behind Answer: a opens it and clears nothing, and Esc goes back to the step.
        { eval: `(() => { const f = document.getElementById(W.s.r2).querySelector('.work-gate details.work-answer:not([open])'); const st = f && f.closest('.step-item').querySelector('details.step'); W.s.gate = st ? st.id : ''; if (st) SeamRows.target(st).focus(); return W.ok('Plans: a step whose gate asks you keeps its answer behind Answer', !!st, W.s.gate); })()` },
        { key: 'a', after: 400 },
        check('Plans: a on that step puts the caret in its answer, and clears nothing', 'W.ae().matches("input[name=note]") && W.ae().closest(".step-item").querySelector("details.step").id === W.s.gate && !W.toast()', 'W.ae().tagName + " " + W.rid()'),
        { key: 'Escape', after: 400 },
        check('Plans: Esc leaves the answer, back to the step', 'W.rid() === W.s.gate && W.ring()', 'W.ae().tagName + " " + W.rid()'),
        shot('plans-step'),
        { key: 'ArrowLeft', after: 300 },
        check('Plans: Left comes back out to the card', 'W.rid() === W.s.r2 && W.ring()', 'W.rid()'),
        // Star and unstar: the same key takes it back.
        stash('star', 'W.row().querySelector("button[data-row-key=s]").getAttribute("aria-pressed")'),
        { key: 's', after: 2000 },
        check('Plans: s stars the focused plan', 'document.getElementById(W.s.r2).querySelector("button[data-row-key=s]").getAttribute("aria-pressed") !== W.s.star', 'W.toast()'),
        check('Plans: the focus is still in the card', 'W.rid() === W.s.r2', 'W.ae().tagName + " " + W.rid()'),
        { key: 's', after: 2000 },
        check('Plans: s again takes the star back', 'document.getElementById(W.s.r2).querySelector("button[data-row-key=s]").getAttribute("aria-pressed") === W.s.star'),
        { eval: '[...document.querySelectorAll(".main a,.main button,.main input,.main select,.main summary,.main [tabindex]")].filter(e=>e.tabIndex>=0&&!e.disabled&&e.getClientRects().length).length + " tab stops in main"' },
        // Enter on a card opens the plan's own page, which knows the way back (the last step: it leaves the board, and W with it).
        { key: 'Enter', after: 2000 },
        { eval: '(/^\\/console\\/plans\\/[^/]+$/.test(location.pathname) && /Back to Plans/.test((document.querySelector("a[data-item-back]") || { textContent: "" }).textContent) ? "ok   " : "FAIL ") + "Plans: Enter on a card opens the plan\'s own page, which knows the way back -- " + location.pathname + " " + (document.querySelector("a[data-item-back]") || { textContent: "" }).textContent.trim()' },
      ],
    },
    {
      // A project's Plans & tasks: what waits on you in it as rows that open
      // on Home, then its plans, the cards Plans draws with their steps in
      // the page.
      url: '/console/projects/example-ops?tab=tasks', name: 'project', steps: [
        { eval: INIT },
        ...move('A project\'s Plans & tasks'),
        check('A project: the first row is what waits on you in it, where something does', 'document.querySelector(".main #work-waits") ? W.row().hasAttribute("data-work-wait") : W.row().classList.contains("plan-card")', 'W.rid()'),
        shot('project-ring'),
        { key: 'End', after: 300 },
        check('A project: End goes to the last row', 'W.ring() && W.rid() !== W.s.r1', 'W.rid()'),
        { key: 'Home', after: 300 },
        check('A project: Home goes to the first', 'W.rid() === W.s.r1', 'W.rid()'),
        // On to the first plan with a star that names a step: its tag copied, into the step, and the card opened on it.
        { eval: `(() => { const c = [...document.querySelectorAll('.main .plan-card[data-row]')].find((e) => e.querySelector('button[data-row-key=s]') && e.querySelector('details.step') && e.querySelector('.wk-now-row')); W.s.pl = c ? c.id : ''; if (c) SeamRows.target(c).focus(); return W.ok('A project: a plan is a card that names a step', !!c, W.s.pl); })()` },
        ...copy('A project\'s Plans & tasks', '/^plan:/.test(W.copied[0])'),
        { key: 'ArrowRight', after: 300 }, stash('line', 'W.rid()'),
        check('A project: Right goes into the steps the card names', 'W.row().matches(".wk-now-row") && W.row().parentElement.closest("[data-row]").id === W.s.pl && W.ring()', 'W.rid()'),
        { key: 'ArrowRight', after: 500 },
        check('A project: Right from it opens the card on that step', 'W.row() && W.row().matches("details.step") && "now-" + W.rid() === W.s.line && document.getElementById(W.s.pl).querySelector("details.plan-fold").open && W.ring()', 'W.rid()'),
        { key: 'ArrowLeft', after: 300 },
        check('A project: Left comes back out to the plan', 'W.rid() === W.s.pl && W.ring()', 'W.rid()'),
        stash('star', 'W.row().querySelector("button[data-row-key=s]").getAttribute("aria-pressed")'),
        { key: 's', after: 2000 },
        check('A project: s stars the focused plan', 'document.getElementById(W.s.pl).querySelector("button[data-row-key=s]").getAttribute("aria-pressed") !== W.s.star', 'W.toast()'),
        { key: 's', after: 2000 },
        check('A project: s again takes it back', 'document.getElementById(W.s.pl).querySelector("button[data-row-key=s]").getAttribute("aria-pressed") === W.s.star'),
        // A row of Waits on you opens its item on Home, where it is answered (the last step: it leaves the tab, and W with it).
        { eval: `(() => { const r = document.querySelector('.main #work-waits [data-row]'); if (r) SeamRows.target(r).focus(); return 'on what waits: ' + (r ? r.id : 'no row'); })()` },
        { key: 'Enter', after: 2000 },
        { eval: '(/^\\/console\\/inbox\\/[^/]+$/.test(location.pathname) ? "ok   " : "FAIL ") + "A project: Enter on a row of Waits on you opens its item on Home -- " + location.pathname' },
      ],
    },
    {
      // The Library: memories and notes in one list, rows selected with x and
      // a shift-click, one decision over them and one Undo.
      url: '/console/library', name: 'library', steps: [
        { eval: INIT },
        { eval: `(() => { const L = window.L = {
          boxes: () => [...document.querySelectorAll('.lib-decide .ml-pick')],
          on: () => L.boxes().filter((b) => b.checked).length,
          said: () => document.querySelector('[data-bulk-n]').textContent,
          bar: () => { const b = document.getElementById('lib-decide'); return !!b && b.checkVisibility() && b.getBoundingClientRect().bottom <= innerHeight; },
          total: () => +document.querySelector('.mv2-count strong').textContent.replace(/[^0-9]/g, ''),
          title: () => document.querySelector('.panel-title, #read-panel h2').textContent.trim(),
          row: (i) => document.querySelectorAll('.lib-decide a.ml-row')[i],
          shift: (i) => { const r = L.row(i).getBoundingClientRect(); return L.row(i).dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, shiftKey: true, detail: 1, clientX: r.x + 40, clientY: r.y + 8 })); } };
          return 'library: ' + L.boxes().length + ' rows with a box, ' + L.total() + ' in all'; })()` },
        ...move('Library'),
        ...readBack('Library', 'panel'),
        // The panel steps through the list's rows, both kinds: from a memory to the note after it, or the other way.
        { eval: `(() => { const r = [...document.querySelectorAll('.lib-decide a.ml-row')]; const i = r.findIndex((a, n) => n && a.matches('.nl-row') !== r[n - 1].matches('.nl-row')); W.s.next = i > 0 ? r[i].id : ''; if (i > 0) r[i - 1].focus(); return W.ok('Library: a memory and a note stand side by side', i > 0, W.s.next); })()` },
        { key: 'Enter', after: 1200 }, { key: 'j', after: 1200 },
        check('Library: j in the panel reads the next row, of the other kind', 'document.getElementById(W.s.next).hasAttribute("data-panel-current") && SeamKeys.top() === "panel"', 'document.querySelector("[data-panel-current]") && document.querySelector("[data-panel-current]").id'),
        shot('library-panel'),
        { key: 'Escape', after: 900 }, { key: 'Home', after: 300 },
        check('Library: no bar while nothing is selected', '!L.bar()'),
        { key: 'x', after: 300 },
        check('Library: x selects the row, and the bar says so', 'L.on() === 1 && L.said() === "1 selected" && L.bar() && W.rid() === W.s.r1', 'L.said()'),
        { eval: '"a shift-click on the fourth row was " + (L.shift(3) ? "NOT " : "") + "taken"' }, { wait: 300 },
        check('Library: shift-click selects the rows between', 'L.on() === 4 && L.said() === "4 selected" && location.pathname === "/console/library"', 'L.said()'),
        shot('library-selected'),
        { key: 'Escape', after: 300 },
        check('Library: Esc clears the selection, the focus still on a row', 'L.on() === 0 && !L.bar() && !!W.row()', 'W.rid()'),
        // Memories alone: archive thirty, and take it back.
        { keys: 'g m', after: 2000 },
        { eval: '(window.L && window.W ? "" : "(a load) ") + location.search' },
        stash('n', 'L.total()'),
        { keys: 'j x', after: 300 }, stash('first', 'W.rid()'),
        { eval: '(L.shift(29), "a shift-click on the thirtieth row")' }, { wait: 300 },
        check('Library: thirty memories are selected, and Merge asks which one stays', 'L.on() === 30 && document.querySelectorAll("[data-bulk-merge] option").length === 30 && document.querySelector("[data-bulk-merge]").checkVisibility()', 'L.said()'),
        // A live refresh draws the boxes anew: the selection is put back.
        { eval: '(fetch(location.href, { headers: { "X-Seam-Partial": "1", "X-Seam-Live": "1" } }).then(r => r.text()).then(t => { W.s.patched = SeamConsole.patchPage(new DOMParser().parseFromString(t, "text/html"), "live"); }), "a live refresh asked for")', after: 2500 },
        check('Library: a live refresh keeps the selection', 'W.s.patched && L.on() === 30 && L.said() === "30 selected"', 'L.said()'),
        shot('library-thirty'),
        { key: '.', after: 300 },
        check('Library: . goes to the decisions', 'W.ae().value === "archive" && W.ae().closest("#lib-decide")', 'W.ae().textContent.trim()'),
        { key: 'Enter', after: 3500 },
        check('Library: Archive is one decision over the thirty, with one Undo', '/^Archived 30 memories/.test(W.toast()) && W.undo() && L.total() === W.s.n - 30 && !document.getElementById(W.s.first) && L.on() === 0', 'W.toast() + " | " + L.total() + " of " + W.s.n'),
        check('Library: the focus is on a row again', '!!W.row()', 'W.rid() + " " + W.ae().tagName'),
        shot('library-archived'),
        { key: 'z', after: 2000 },
        check('Library: z brings all thirty back', '/^Restored 30 memories/.test(W.toast()) && L.total() === W.s.n', 'W.toast() + " | " + L.total()'),
      ],
    },
    {
      url: '/console/diary', on: 'D', name: 'diary', steps: [
        { eval: INIT },
        ...move('Diary'),
        shot('diary-ring'),
        { key: 'ArrowRight', after: 300 },
        check('Diary: Right goes into a thread\'s sessions', 'W.row().classList.contains("dy-sess") && W.ring()', 'W.rid()'),
        // The Diary reads in its own pane, as a click on the link does there.
        ...readBack('Diary, a session', 'pane'),
        { key: 'ArrowLeft', after: 300 },
        check('Diary: Left comes back out to the thread', 'W.rid() === W.s.r1', 'W.rid()'),
        stash('day', 'location.search'),
        { key: 'End', after: 300 }, { key: 'ArrowLeft', after: 1500 },
        check('Diary: from a row with no row above it, Left is the day before', 'location.search !== W.s.day', 'location.search'),
        { key: 't', after: 1500 },
        check('Diary: t is today', 'location.search === W.s.day || !document.querySelector(".main [data-diary-today][aria-keyshortcuts]")', 'location.search'),
      ],
    },
    {
      url: '/console/tasks', name: 'sheet', steps: [
        { eval: INIT },
        { keys: 'j' }, onList,
        // The script and the stylesheet arrive with the first ?.
        { key: '?', after: 1500 },
        check('Help: ? opens it over the page', 'SeamKeys.top() === "sheet"'),
        check('Help: on This screen, which is the page\'s own, in its place', 'W.ae().id === "help-tab-screen" && document.querySelector("#help-screen .help-name").textContent === "Tasks in Work"', 'W.ae().id'),
        shot('help-screen'),
        { key: 'ArrowRight' },
        check('Help: Right goes to Words, the whole glossary', 'W.ae().id === "help-tab-words" && !document.getElementById("help-words").hidden && document.querySelectorAll("#help-list > div:not([hidden])").length > 60', 'document.getElementById("help-count").textContent'),
        { keys: 'Tab Tab' }, { type: 'lease?' },
        check('Help: a ? typed in the filter is text', 'SeamKeys.top() === "sheet" && W.ae().value === "lease?"', 'W.ae().value'),
        { key: 'Backspace' },
        check('Help: the filter keeps the words that hold it, the one named so first', 'document.querySelector("#help-list > div:not([hidden])").dataset.word === "Lease" && document.querySelectorAll("#help-list > div:not([hidden])").length < 30', 'document.getElementById("help-count").textContent'),
        shot('help-words'),
        { press: 'Shift+Tab' }, { press: 'Shift+Tab' }, { key: 'End' },
        check('Help: End goes to the last tab, Keys', 'W.ae().id === "help-tab-keys" && !document.getElementById("help-keys").hidden', 'W.ae().id'),
        // Every key of the registry, and nothing else.
        { eval: `(() => { const l = SeamKeys.list(); const want = l.here.concat(l.rest).map(k => k.keys.join(' ') + '=' + k.label).sort(); const got = [...document.querySelectorAll('#keys-list section[data-keys] [data-key]')].map(d => d.dataset.key + '=' + d.querySelector('dd').textContent).sort(); return W.ok('Sheet: it lists exactly what the registry holds (' + want.length + ' keys)', want.length > 20 && JSON.stringify(want) === JSON.stringify(got), got.length + ' rows'); })()` },
        check('Sheet: Go to lists the letters place by place', '[...document.querySelectorAll("#keys-goto h4")].map(h => h.textContent).join(" ") === [...document.querySelectorAll("nav.nav .nav-list")].map(l => l.getAttribute("aria-label")).join(" ") && document.querySelectorAll("#keys-goto [data-key], #keys-goto dt").length === document.querySelectorAll("nav.nav a[data-key]").length'),
        check('Sheet: this page\'s keys come first', 'document.querySelector("#keys-list section").querySelector("h3").textContent === "On this page" && document.querySelector("#keys-list section [data-key=\\"j ArrowDown\\"]")'),
        check('Sheet: Review\'s keys are listed while the level shows Review', '[...document.querySelectorAll("#keys-list h3")].some(h => h.textContent === "Review") === !!document.querySelector("nav.nav a[href=\\"/console/gardener\\"]")'),
        shot('sheet'),
        { key: 'j' },
        check('Sheet: a page key does nothing while it is open', 'SeamKeys.top() === "sheet"'),
        { key: 'Tab' }, { key: 'Tab' }, { key: 'Tab' },
        check('Sheet: Tab stays inside it', 'document.getElementById("help").contains(W.ae())', 'W.ae().tagName'),
        { key: 'Escape', after: 400 },
        check('Sheet: Esc closes it alone and gives the focus back to the row', 'SeamKeys.top() === "page" && W.ring()', 'W.rid()'),
        { key: '?', after: 700 },
        check('Help: it opens again', 'SeamKeys.top() === "sheet"'),
        { key: '?', after: 400 },
        check('Help: a second ? closes it, back on the row', 'SeamKeys.top() === "page" && W.ring()', 'W.rid()'),
        // Read more, by keys: the guide's section in the panel, then back.
        { key: '?', after: 700 },
        { eval: 'document.querySelector("#help-screen a.btn").focus(), "on Read more"' },
        { key: 'Enter', after: 1500 },
        check('Help: Read more opens the screen\'s section in the reading panel', 'SeamKeys.top() === "panel" && document.querySelector("#read-panel-body h2").textContent === "Tasks" && location.pathname === "/console/tasks"', 'location.hash'),
        shot('help-panel'),
        { key: 'Escape', after: 900 },
        check('Help: Esc leaves the guide, back on the row', 'SeamKeys.top() === "page" && !!W.row()', 'W.rid() + " " + W.ae().tagName'),
        // The palette's Actions are the registry's, for the focused row.
        { press: 'Meta+k', after: 600 },
        check('Palette: Cmd-K opens it', 'SeamKeys.top() === "palette"'),
        // The row's decision by name: its button's words and the row's, or, where its question waits behind Answer, the key that opens the field.
        { eval: `(() => { const t = [...document.querySelectorAll('#cmdk-list .cmdk-opt')].map(o => o.textContent.replace(/\\s+/g, ' ').trim()); const acts = SeamKeys.actions().map(a => a.title); const row = SeamRows.at(SeamKeys.at()); const b = row && [...row.querySelectorAll('button[data-row-key=a]')].find(e => e.checkVisibility()); const want = b ? b.textContent.replace(/\\s+/g, ' ').trim() + ': ' : row && row.querySelector('details.work-answer:not([open])') ? 'Answer the row' : null; return W.ok('Palette: its Actions name what the keys would do on the focused row', want !== null && acts.some(a => a.indexOf(want) === 0) && acts.some(a => /^Copy the id/.test(a)) && acts.every(a => t.some(x => x.indexOf(a) === 0)), want + ' :: ' + acts.join(' | ')); })()` },
        shot('palette'),
        { key: 'j' },
        check('Palette: a key typed in it is text', 'document.getElementById("cmdk-input").value === "j" && SeamKeys.top() === "palette"'),
        { key: 'Escape', after: 400 },
        check('Palette: Esc closes it and the row has the focus again', 'SeamKeys.top() === "page" && !!W.row()', 'W.rid()'),
        // g then a letter still goes; Home opens with the focus on its one open card.
        { keys: 'g o', after: 2000 },
        { eval: '(location.pathname === "/console/" && document.activeElement.id === "home-card" ? "ok   " : "FAIL ") + "g o goes to Home, with the focus on the open card -- " + location.pathname + " " + document.activeElement.id' },
      ],
    },
    {
      // Review, decided by group with keys only. A group is a row: j and k
      // step the groups, Right goes into one and Left comes out, Enter reads
      // a proposal in the pane. a on a group presses its decision, which
      // asks first when it takes several; the toast's Undo (z) takes the
      // whole group back.
      url: '/console/gardener', name: 'review', steps: [
        { eval: INIT },
        stash('n', 'document.querySelector(".mv2-count strong").textContent'),
        { keys: 'j' }, stash('g1', 'W.rid()'),
        check('Review: j puts the focus ring on the first group', '/^rg-/.test(W.s.g1) && W.ring()', 'W.rid()'),
        { keys: 'j' }, stash('g2', 'W.rid()'),
        check('Review: j moves to the next group, not into the first', '/^rg-/.test(W.s.g2) && W.s.g2 !== W.s.g1 && W.ring()', 'W.rid()'),
        { key: 'ArrowRight', after: 400 }, stash('r1', 'W.rid()'),
        check('Review: Right goes into the group, onto its first proposal', '/^ri-/.test(W.s.r1) && W.row().parentElement.closest("[data-row]").id === W.s.g2 && W.ring()', 'W.rid()'),
        { key: 'Enter', after: 1500 },
        check('Review: Enter reads the proposal in the pane, in place', 'location.pathname === "/console/gardener/" + W.s.r1.slice(3) && W.rid() === W.s.r1 && !!document.querySelector("#lib-reader button[data-reader-key=a]")', 'location.pathname'),
        check('Review: its subject is the pane\'s title', 'document.querySelector("#lib-reader .reader-title").textContent.trim() === W.row().querySelector(".rv-subject").textContent.trim()', 'document.querySelector("#lib-reader .reader-title").textContent.trim()'),
        check('Review: Apply and Dismiss are in sight under the evidence', '(() => { const b = document.querySelector("#lib-reader button[data-reader-key=a]").getBoundingClientRect(); return b.top > 0 && b.bottom <= innerHeight; })()', 'Math.round(document.querySelector("#lib-reader button[data-reader-key=a]").getBoundingClientRect().bottom) + " of " + innerHeight'),
        { key: 'ArrowLeft', after: 400 },
        check('Review: Left comes back out to the group', 'W.rid() === W.s.g2 && W.ring()', 'W.rid()'),
        shot('review-ring'),
        stash('size', 'W.row().querySelectorAll("a[data-row]").length'),
        stash('words', 'W.row().querySelector("button[data-row-key=a]").textContent.trim()'),
        check('Review: the group\'s head carries a decision over several', 'W.s.size > 1 && / all \\d+| each of \\d+/.test(W.s.words)', 'W.s.words + ", " + W.s.size + " rows"'),
        { key: 'a', after: 500 },
        check('Review: a on a group asks first, in the page, and decides nothing', '!!W.row().querySelector("button[data-armed]") && !W.toast() && document.querySelector(".mv2-count strong").textContent === W.s.n', 'document.querySelector(".confirm-note") && document.querySelector(".confirm-note").textContent'),
        shot('review-asks'),
        { key: 'a', after: 3000 },
        check('Review: a second a applies the group, and the toast offers one Undo', '/^Applied /.test(W.toast()) && W.undo() && +document.querySelector(".mv2-count strong").textContent === W.s.n - W.s.size && !document.getElementById(W.s.g2)', 'W.toast() + " | " + document.querySelector(".mv2-count strong").textContent + " waiting"'),
        check('Review: the focus is on a row again', '!!W.row() && W.ring()', 'W.rid() + " " + W.ae().tagName'),
        shot('review-applied'),
        // The answer's notice is up for 2.6 s: read it while it shows.
        { key: 'z', after: 1500 },
        check('Review: z takes the whole group back', '/^Restored /.test(W.toast()) && document.querySelector(".mv2-count strong").textContent === W.s.n && document.getElementById(W.s.g2).querySelectorAll("a[data-row]").length === W.s.size', 'W.toast() + " | " + document.querySelector(".mv2-count strong").textContent + " waiting"'),
        shot('review-undone'),
      ],
    },
    {
      // Settings and its sections: one list on every one of them, the letters
      // the five that were screens had, a row read in place or by a load, and
      // what is open kept over a live refresh.
      url: '/console/settings', name: 'settings', steps: [
        { eval: INIT }, { eval: SECTIONS },
        check('Settings: opens on Experience, the first row of its list', 'T.open() === "experience" && T.rows()[0] === "experience"', 'T.rows().join(" ")'),
        check('Settings: every row says how its section stands', 'T.links().every(a => a.querySelector("[data-section-state]") && a.getAttribute("aria-label").indexOf(", ") > 0)', 'T.links().map(a => a.getAttribute("aria-label")).join("; ")'),
        // The five things the owner looks for: each a row of this list.
        check('Settings: a lock, the Diary, the briefing, a backup and the version are one row away', '["locked", "features", "briefing", "backups", "setup"].every(id => T.rows().includes(id))'),
        shot('settings-list'),
        { eval: 'window.__kept = 1, T.link("updates").focus(), "on Updates"' },
        { key: 'Enter', after: 1500 },
        check('Settings: Enter reads a section in place, and the focus stays on its row', 'window.__kept === 1 && T.open() === "updates" && location.search === "?s=updates" && W.ae() === T.link("updates")', 'location.search + " " + W.ae().tagName'),
        // The letters, one page after another.
        { keys: 'g y', after: 2500 }, { eval: INIT }, { eval: SECTIONS },
        check('Settings: g y opens System, in the same list', 'T.open() === "system" && T.rows().includes("experience") && location.pathname + location.search === "/console/settings?s=system"', 'location.pathname + location.search'),
        { eval: '(document.querySelector("#part-hooks").closest("details") || { open: true }).open = true, document.querySelector("#part-hooks").closest("details").querySelector("summary").focus(), "Hooks is open"' },
        { eval: 'document.scrollingElement.scrollTop = 120, W.s.top = document.scrollingElement.scrollTop, "scrolled to " + W.s.top' },
        { eval: '(fetch(location.href, { headers: { "X-Seam-Partial": "1", "X-Seam-Live": "1" } }).then(r => r.text()).then(t => { W.s.patched = SeamConsole.patchPage(new DOMParser().parseFromString(t, "text/html"), "live"); }), "a live refresh asked for")', after: 1500 },
        check('Settings: a live refresh keeps the open part, the focus and the scroll', 'W.s.patched && document.querySelector("#part-hooks").closest("details").open && W.ae().tagName === "SUMMARY" && Math.abs(document.scrollingElement.scrollTop - W.s.top) < 4', 'W.ae().tagName + " " + document.scrollingElement.scrollTop'),
        shot('settings-system'),
        { keys: 'g v', after: 2500 }, { eval: INIT }, { eval: SECTIONS },
        check('Settings: g v opens Privacy', 'T.open() === "privacy"', 'location.search'),
        { keys: 'g z', after: 2500 }, { eval: INIT }, { eval: SECTIONS },
        check('Settings: g z opens Families', 'T.open() === "families"', 'location.search'),
        { eval: 'T.link("locked").focus(), "on Locked projects"' },
        { key: 'Enter', after: 2500 }, { eval: INIT }, { eval: SECTIONS },
        check('Settings: from a section with a page of its own, Enter opens the next one', 'T.open() === "locked" && !!document.querySelector("[data-lock-need]")', 'location.search'),
        shot('settings-locked'),
        { press: 'Meta+k', after: 600 },
        { type: 'Lock a project' }, { wait: 700 },
        check('Palette: "Lock a project" is an action of its own', '/Lock a project/.test(document.querySelector("#cmdk-list .cmdk-opt").textContent)', 'document.querySelector("#cmdk-list .cmdk-opt").textContent'),
        { key: 'Escape', after: 400 },
      ],
    },
    {
      // Labs, with the trials under each lab: j walks a lab and then its
      // trials, both read in place, and Trials' letter comes here.
      url: '/console/sessions', name: 'labs', steps: [
        { keys: 'g x', after: 2500 }, { eval: INIT },
        { eval: 'window.L = { on: () => document.querySelector(".lib-rail .rail-item.selected"), title: () => (document.querySelector("#lib-reader .reader-title") || { textContent: "" }).textContent.trim() }, window.__kept = 1, "labs"' },
        check('Labs: g x, the letter Trials had, opens Labs on its first lab', 'location.pathname.indexOf("/console/labs") === 0 && L.on() && L.on().id.indexOf("ri-lab-") === 0', 'location.pathname + " " + L.on().id'),
        { key: 'j', after: 1500 },
        check('Labs: j goes on to the lab\'s newest trial, read in place', 'window.__kept === 1 && L.on() && L.on().id.indexOf("ri-lab-") < 0 && L.title().indexOf(L.on().dataset.title) === 0', 'L.on().dataset.title + " | " + L.title()'),
        shot('labs-trial'),
        { key: 'k', after: 1500 },
        check('Labs: k goes back to the lab', 'L.on().id.indexOf("ri-lab-") === 0 && L.title().indexOf(L.on().dataset.title) === 0', 'L.title()'),
        shot('labs-lab'),
      ],
    },
    {
      url: '/console/tasks', name: 'refusals', steps: [
        { eval: INIT },
        // Typing: the filter keeps every shortcut letter.
        { key: '/', after: 300 },
        check('/ focuses the page\'s filter', 'W.ae().matches(".main [data-page-filter], .main .lib-query input[name=q]")', 'W.ae().tagName'),
        { keys: 'j k a x c z g ? [ ] \\ o' },
        check('Typing: the shortcut letters typed in a field stay in it', 'W.ae().value === "jkaxczg?[]\\\\o" && SeamKeys.top() === "page" && !W.row()', 'W.ae().value'),
        // The filter asks for the list again as it is typed in: emptied as typing empties it, the list is whole again.
        { eval: 'W.ae().value = "", W.ae().dispatchEvent(new Event("input", { bubbles: true })), "field emptied"' },
        check('Typing: the list is whole again once the filter is empty', 'location.search === "" && !!document.querySelector(".main #tl-list [data-row]")', 'location.search'),
        { key: 'Escape', after: 300 },
        check('Esc leaves the filter', '!SeamKeys.typing(W.ae())', 'W.ae().tagName'),
        // A modifier the key does not name.
        { press: 'Control+j' }, { press: 'Alt+j' }, { press: 'Meta+j' }, { press: 'Shift+J' },
        check('A modifier: Ctrl, Alt, Cmd or Shift with j moves nothing', '!W.row()', 'W.rid()'),
        // An editable element.
        { eval: '(() => { const d = document.createElement("div"); d.id = "walk-edit"; d.contentEditable = "true"; d.innerHTML = "<b>x</b>"; document.querySelector(".main").prepend(d); d.querySelector("b").focus(); d.focus(); return "an editable element has the focus"; })()' },
        { keys: 'j a' },
        check('An editable element: j and a typed in it are text', 'W.ae().id === "walk-edit" && /ja/.test(W.ae().textContent) && !W.undo()', 'W.ae().textContent'),
        { eval: 'document.getElementById("walk-edit").remove(), document.activeElement.blur(), "removed"' },
        // An input method composing: the key event a composition sends.
        { eval: `(() => { const sent = [new KeyboardEvent('keydown', { key: 'j', isComposing: true, bubbles: true, cancelable: true }), new KeyboardEvent('keydown', { key: 'Process', keyCode: 229, bubbles: true, cancelable: true })]; sent.forEach(e => document.body.dispatchEvent(e)); return W.ok('Composing: a key sent while an input method composes moves nothing', !W.row() && sent.every(e => !e.defaultPrevented)); })()` },
        // The same event, not composing, is taken: the check above is no accident.
        { eval: `(() => { const e = new KeyboardEvent('keydown', { key: 'j', bubbles: true, cancelable: true }); document.body.dispatchEvent(e); return W.ok('Control: the same key, not composing, moves to the first row', !!W.row() && e.defaultPrevented, W.rid()); })()` },
        // An event another listener already took.
        { eval: `(() => { const at = W.rid(); const e = new KeyboardEvent('keydown', { key: 'j', bubbles: true, cancelable: true }); e.preventDefault(); document.body.dispatchEvent(e); return W.ok('Taken: a key another listener already took moves nothing', W.rid() === at); })()` },
        // A held decision key decides once.
        { eval: `(() => { let posts = 0; document.addEventListener('submit', (e) => { posts++; e.preventDefault(); e.stopPropagation(); }, true); const e = new KeyboardEvent('keydown', { key: 'a', repeat: true, bubbles: true, cancelable: true }); document.activeElement.dispatchEvent(e); return W.ok('Held: a repeating a posts nothing', posts === 0 && e.defaultPrevented, posts + ' posts'); })()` },
      ],
    },
  ];
}

const a = args(process.argv.slice(2));
if (!a) {
  console.error('usage: node keys-walk.mjs --instances /abs/root/instances.json --out /abs/folder [--reach swap]');
  process.exit(2);
}
mkdirSync(a.out, { recursive: true });
const batch = path.join(a.out, 'keys-walk.json');
writeFileSync(batch, JSON.stringify(a.reach === 'swap' ? jobs(a.out).map(reached) : jobs(a.out), null, 1));
const run = spawnSync(process.execPath, [path.join(HERE, 'shot.mjs'), '--instances', a.instances, '--batch', batch], { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
const log = (run.stdout || '') + (run.stderr || '');
writeFileSync(path.join(a.out, 'keys-walk.log'), log);
const lines = log.split('\n').filter((l) => l.startsWith('eval => "') || / failed: /.test(l) || /^errors on /.test(l));
const said = lines.map((l) => (l.startsWith('eval => "') ? JSON.parse(l.slice('eval => '.length)) : l));
for (const l of said) console.log(l);
const oks = said.filter((l) => l.startsWith('ok   ')).length;
const fails = said.filter((l) => l.startsWith('FAIL ') || / failed: /.test(l) || /^errors on /.test(l)).length;
console.log(`keys-walk: ${oks} ok, ${fails} failed (shot.mjs exit ${run.status}); log ${path.join(a.out, 'keys-walk.log')}`);
process.exit(fails || run.status ? 1 : 0);
