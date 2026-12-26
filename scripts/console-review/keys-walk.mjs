#!/usr/bin/env node
// The keyboard walk: each daily screen with keys only (move, read, back,
// copy, decide, undo), Help's three tabs and its keys against the key
// registry, the palette's
// Actions, and the registry's refusals (typing, a modifier, an editable
// element, an input method composing). It is a batch of steps for shot.mjs:
// real key presses, and after each a check read from the page.
//
//   node scripts/console-review/keys-walk.mjs --instances /abs/root/instances.json --out /abs/folder
//
// --instances  the record instances.mjs wrote (A the owner's scale, D the Diary)
// --out        where the captures, the batch (keys-walk.json) and the log (keys-walk.log) go
// The browser is shot.mjs's: SEAMLESS_REVIEW_CHROME, see README.md.
//
// Exit 0 when every check says ok; 1 when one fails or a step could not run;
// 2 for a mistyped invocation. It posts decisions (mark as handled, a star)
// and takes each back: run it on a throwaway instance, as everything here.
import { spawnSync } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = path.dirname(fileURLToPath(import.meta.url));

function args(argv) {
  const out = {};
  for (let i = 0; i < argv.length; i += 2) {
    const k = argv[i];
    if (!['--instances', '--out'].includes(k) || argv[i + 1] === undefined) return null;
    out[k.slice(2)] = argv[i + 1];
  }
  return out.instances && out.out && path.isAbsolute(out.instances) && path.isAbsolute(out.out) ? out : null;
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

const check = (name, expr, detail) => ({ eval: `W.ok(${JSON.stringify(name)}, !!(${expr})${detail ? ', ' + detail : ''})` });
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
const copy = (screen, want) => [
  { eval: 'W.copied.length = 0, "clipboard watched"' },
  { key: 'c', after: 500 },
  check(`${screen}: c copies the row's id`, `W.copied.length === 1 && (${want})`, 'W.copied.join(",") + " | " + W.toast()'),
];

function jobs(out) {
  const shot = (name) => ({ shot: path.join(out, name + '.png') });
  return [
    {
      url: '/console/', name: 'overview', steps: [
        { eval: INIT },
        ...move('Overview'),
        ...readBack('Overview', 'panel'),
        shot('overview-ring'),
        // The first card's action cannot be taken back: a asks first, Esc puts it back.
        stash('acts', 'document.querySelectorAll(".main button[data-armed]").length'),
        { key: 'a', after: 500 },
        check('Overview: a on a card whose action asks first arms its Confirm, and posts nothing', 'SeamKeys.top() === "confirm" && document.querySelector(".main [data-row]:focus-within button[data-armed]")', 'SeamKeys.top()'),
        shot('overview-armed'),
        { key: 'Escape', after: 400 },
        check('Overview: Esc disarms it and keeps the row', '!document.querySelector("button[data-armed]") && W.rid() === W.s.r1', 'W.rid()'),
        // A gate's card: a marks it as handled. (That answer names no Undo:
        // the Tasks walk below undoes a decision that has one.)
        { keys: 'j j j' }, stash('gate', 'W.rid()'),
        check('Overview: three more rows down is a gate that waits on the owner', '/^need-gates-/.test(W.s.gate)', 'W.s.gate'),
        { key: 'a', after: 300 },
        check('Overview: a on a gate puts the caret in its answer and decides nothing', '!!document.getElementById(W.s.gate) && W.ae().name === "note" && !W.toast()', 'W.ae().name + " " + W.toast()'),
        { type: 'Saturday night' },
        { key: 'Enter', after: 2000 },
        check('Overview: Enter decides the focused card, and the toast says so', '!document.getElementById(W.s.gate) && /^Marked as handled/.test(W.toast())', 'W.toast()'),
        check('Overview: after the decision the ring is on the row that took its place', 'W.ring() && W.rid() !== W.s.gate', 'W.rid() + " " + W.ae().tagName'),
        // The next gate asks no question, so its card has no field: the key asks.
        { eval: `(() => { const c = [...document.querySelectorAll('.main [data-row][data-need="gate"], .main [data-row][id^="need-gates-"]')].find((e) => !e.querySelector('[name=note]')); W.s.plain = c ? c.id : ''; if (c) SeamRows.target(c).focus(); return W.ok('Overview: a gate with no question is there', !!c, W.s.plain); })()` },
        { key: 'a', after: 500 },
        check('Overview: a on a gate with no question asks first and posts nothing', 'SeamKeys.top() === "confirm" && !!document.getElementById(W.s.plain)', 'SeamKeys.top()'),
        shot('overview-gate-asks'),
        { key: 'a', after: 2000 },
        check('Overview: a again marks it as handled', '!document.getElementById(W.s.plain) && /^Marked as handled/.test(W.toast())', 'W.toast()'),
        shot('overview-decided'),
        // Copy: a task row of Work in motion.
        { key: 'End', after: 300 },
        check('Overview: End goes to the last row', '/^mo-/.test(W.rid()) && W.ring()', 'W.rid()'),
        ...copy('Overview', '/^[0-9A-Z]{26}$/.test(W.copied[0])'),
        { eval: '[...document.querySelectorAll(".main a,.main button,.main input,.main select,.main summary,.main [tabindex]")].filter(e=>e.tabIndex>=0&&!e.disabled&&e.getClientRects().length).length + " tab stops in main"' },
      ],
    },
    {
      url: '/console/tasks', name: 'tasks', steps: [
        { eval: INIT },
        ...move('Tasks'),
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
      url: '/console/plans', name: 'plans', steps: [
        { eval: INIT },
        ...move('Plans'),
        check('Plans: j and k stay on the cards', 'W.row().classList.contains("plan-card")', 'W.rid()'),
        shot('plans-ring'),
        ...readBack('Plans', 'panel'),
        ...copy('Plans', '/^plan:/.test(W.copied[0])'),
        // The second card has steps.
        { key: 'j' },
        { key: 'ArrowRight', after: 1500 }, { key: 'ArrowRight', after: 600 },
        check('Plans: Right goes into the card\'s steps (a fold opens first)', 'W.row() && W.row().matches("details.step") && W.ae().tagName === "SUMMARY" && W.ring()', 'W.ae().tagName + " " + W.rid()'),
        stash('step', 'W.rid()'),
        ...copy('Plans, on a step', 'W.copied[0] === W.s.step'),
        { key: 'j', after: 300 },
        check('Plans: j inside a card moves among its steps', 'W.row().matches("details.step") && W.rid() !== W.s.step', 'W.rid()'),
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
      ],
    },
    {
      url: '/console/projects/example-ops?tab=tasks', name: 'project', steps: [
        { eval: INIT },
        ...move('A project\'s Plans & tasks'),
        shot('project-ring'),
        ...readBack('A project\'s Plans & tasks', 'panel'),
        ...copy('A project\'s Plans & tasks', '/^(plan:|[0-9A-Z]{26}$)/.test(W.copied[0])'),
        { key: 'End', after: 300 },
        check('A project: End goes to the last row', 'W.ring() && W.rid() !== W.s.r1', 'W.rid()'),
        { key: 'Home', after: 300 },
        check('A project: Home goes to the first', 'W.rid() === W.s.r1', 'W.rid()'),
        stash('star', 'W.row().querySelector("button[data-row-key=s]").getAttribute("aria-pressed")'),
        { key: 's', after: 2000 },
        check('A project: s stars the focused plan', 'document.getElementById(W.s.r1).querySelector("button[data-row-key=s]").getAttribute("aria-pressed") !== W.s.star', 'W.toast()'),
        { key: 's', after: 2000 },
        check('A project: s again takes it back', 'document.getElementById(W.s.r1).querySelector("button[data-row-key=s]").getAttribute("aria-pressed") === W.s.star'),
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
        { keys: 'j' },
        // The script and the stylesheet arrive with the first ?.
        { key: '?', after: 1500 },
        check('Help: ? opens it over the page', 'SeamKeys.top() === "sheet"'),
        check('Help: on This screen, which is the page\'s own', 'W.ae().id === "help-tab-screen" && document.querySelector("#help-screen .help-name").textContent === "Tasks"', 'W.ae().id'),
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
        check('Sheet: this page\'s keys come first', 'document.querySelector("#keys-list section").querySelector("h3").textContent === "On this page" && document.querySelector("#keys-list section [data-key=\\"j ArrowDown\\"]")'),
        check('Sheet: the Gardener\'s keys are listed while the level shows the Gardener', '[...document.querySelectorAll("#keys-list h3")].some(h => h.textContent === "Gardener") === !!document.querySelector("nav.nav a[href=\\"/console/gardener\\"]")'),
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
        { eval: `(() => { const t = [...document.querySelectorAll('#cmdk-list .cmdk-opt')].map(o => o.textContent.replace(/\\s+/g, ' ').trim()); const acts = SeamKeys.actions().map(a => a.title); return W.ok('Palette: its Actions name what the keys would do on the focused row', acts.some(a => /^Mark as handled: /.test(a)) && acts.some(a => /^Copy the id/.test(a)) && acts.every(a => t.some(x => x.indexOf(a) === 0)), acts.join(' | ')); })()` },
        shot('palette'),
        { key: 'j' },
        check('Palette: a key typed in it is text', 'document.getElementById("cmdk-input").value === "j" && SeamKeys.top() === "palette"'),
        { key: 'Escape', after: 400 },
        check('Palette: Esc closes it and the row has the focus again', 'SeamKeys.top() === "page" && !!W.row()', 'W.rid()'),
        // g then a letter still goes, and lands on the first row that waits.
        { keys: 'g o', after: 2000 },
        { eval: '(location.pathname === "/console/" && document.activeElement.matches("[data-row][data-blocking]") ? "ok   " : "FAIL ") + "g o goes to the Overview, with the focus on the first card that waits -- " + location.pathname + " " + document.activeElement.id' },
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
        { eval: 'W.ae().value = "", "field emptied"' },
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
  console.error('usage: node keys-walk.mjs --instances /abs/root/instances.json --out /abs/folder');
  process.exit(2);
}
mkdirSync(a.out, { recursive: true });
const batch = path.join(a.out, 'keys-walk.json');
writeFileSync(batch, JSON.stringify(jobs(a.out), null, 1));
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
