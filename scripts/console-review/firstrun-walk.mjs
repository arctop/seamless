#!/usr/bin/env node
// The getting-started path's walk (Home on an install no agent has reached):
// each line's fact is made true through the product's own way in, and the line
// ticks in the open page, with no reload. A batch of steps for shot.mjs, as
// home-walk.mjs is.
//
//   node scripts/console-review/firstrun-walk.mjs --instances /abs/root/instances.json --out /abs/folder
//
// --instances  the record instances.mjs wrote (E, the empty one, is walked)
// --out        where the captures, the batch (firstrun-walk.json, mode 0600: it
//              holds the instance's key) and the log go
// The browser is shot.mjs's: SEAMLESS_REVIEW_CHROME, see README.md.
//
// What it does, in order, on E:
//   1. the open path at 1440, in light and at phone width: one line unfolded,
//      the empty queue one quiet line, no sideways scroll, the whole path
//      within two phone screens, and the command in its own scrolling box;
//   2. a session starts in a repository, by the session-start hook's endpoint,
//      as Claude Code's hook posts it: the second and third lines tick;
//   3. on the phone page, an agent of that session saves the rule over MCP:
//      the fourth line ticks;
//   4. a second session starts in the same repository, and is given the rule:
//      the fifth line ticks, and its link opens the briefing with the rule in
//      it, beside the page;
//   5. the choice at the end: a ticked box survives a live refresh, and a level
//      ends the path with the feature on; the next load has no path.
//
// Exit 0 when every check says ok; 1 when one fails or a step could not run;
// 2 for a mistyped invocation. It writes to E and ends its path for good: give
// it a root of its own, once. The repository it works in is made under --out.
import { spawnSync } from 'node:child_process';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = path.dirname(fileURLToPath(import.meta.url));
const HOME = '/console/';

function args(argv) {
  const out = {};
  for (let i = 0; i < argv.length; i += 2) {
    const k = argv[i];
    if (!['--instances', '--out'].includes(k) || argv[i + 1] === undefined) return null;
    out[k.slice(2)] = argv[i + 1];
  }
  return out.instances && out.out && path.isAbsolute(out.instances) && path.isAbsolute(out.out) ? out : null;
}

// The page's side. W is set once per load, so W being there is the proof that
// a line ticked without one.
const init = (key, repo) => `(() => {
  const W = window.W = {};
  W.ok = (name, passed, detail) => (passed ? 'ok   ' : 'FAIL ') + name + (detail === undefined ? '' : ' -- ' + String(detail).slice(0, 240));
  W.path = () => document.getElementById('first-run');
  W.line = (id) => document.getElementById('first-run-' + id);
  W.state = (id) => { const l = W.line(id); return l ? l.getAttribute('data-first-run-line') : 'none'; };
  W.states = () => ['running', 'start', 'given', 'teach', 'back'].map(W.state).join(' ');
  W.said = (id) => W.line(id).textContent.replace(/\\s+/g, ' ').trim();
  W.until = (test) => new Promise((done) => { const end = Date.now() + 12000; const t = setInterval(() => { if (test() || Date.now() > end) { clearInterval(t); done(test()); } }, 50); });
  const post = (to, body, extra) => fetch(to, { method: 'POST', headers: Object.assign({ 'Content-Type': 'application/json', Authorization: ${JSON.stringify('Bearer ' + key)} }, extra), body: JSON.stringify(body) });
  // What Claude Code's SessionStart hook sends; the answer is the agent's context.
  W.session = (id) => post('/api/hooks/session-start', { session_id: id, cwd: ${JSON.stringify(repo)}, hook_event_name: 'SessionStart', source: 'startup' })
    .then((r) => r.json()).then((j) => j.hookSpecificOutput.additionalContext);
  // An agent of that session: its MCP client, bound to the session by its name.
  W.agent = async (session, tool, args) => {
    let sid = '', n = 0;
    const rpc = async (method, params, note) => {
      const r = await post('/api/mcp', Object.assign({ jsonrpc: '2.0', method, params }, note ? {} : { id: ++n }), Object.assign({ Accept: 'application/json, text/event-stream' }, sid ? { 'Mcp-Session-Id': sid } : {}));
      sid = r.headers.get('Mcp-Session-Id') || sid;
      const text = await r.text();
      if (!r.ok) throw new Error(method + ' ' + r.status + ' ' + text.slice(0, 200));
      const data = text.startsWith('{') ? text : (text.match(/^data: (.*)$/m) || [])[1];
      return data ? JSON.parse(data) : null;
    };
    await rpc('initialize', { protocolVersion: '2025-11-25', capabilities: {}, clientInfo: { name: 'firstrun-walk', version: '1' } });
    await rpc('notifications/initialized', {}, true);
    await rpc('tools/call', { name: 'session_start', arguments: { name: session } });
    const out = await rpc('tools/call', { name: tool, arguments: args });
    return out.result && !out.result.isError ? 'saved' : JSON.stringify(out).slice(0, 200);
  };
  return 'walk: ' + location.pathname + ', ' + W.states();
})()`;

// check: a condition gets up to eight seconds to come true (keys-walk.mjs says why).
const check = (name, expr, detail) => ({ eval: `(async () => {
  const is = () => { try { return !!(${expr}); } catch (e) { return false; } };
  for (let i = 0; i < 80 && !is(); i++) await new Promise((r) => setTimeout(r, 100));
  return W.ok(${JSON.stringify(name)}, is()${detail ? ', ' + detail : ''});
})()` });
const ticks = (name, id, act, detail) => ({ eval: `(async () => { const before = W.state(${JSON.stringify(id)}); const did = await (${act}); await W.until(() => W.state(${JSON.stringify(id)}) === 'done'); return W.ok(${JSON.stringify(name)}, before !== 'done' && W.state(${JSON.stringify(id)}) === 'done', ${detail || 'W.said(' + JSON.stringify(id) + ')'}); })()` });

const RULE = 'run the tests before every commit';

function jobs(out, key, repo) {
  const INIT = { eval: init(key, repo) };
  const shot = (name) => ({ shot: path.join(out, name + '.png') });
  const on = 'E';
  return [
    { url: HOME, on, name: 'firstrun-light', theme: 'light', out: path.join(out, 'firstrun-1-open-light.png'), steps: [INIT] },
    { url: HOME, on, name: 'firstrun-phone', mobile: true, out: path.join(out, 'firstrun-1-open-phone.png'), full: path.join(out, 'firstrun-1-open-phone-full.png'), steps: [
      INIT,
      check('phone: no sideways scroll', 'document.documentElement.scrollWidth <= innerWidth', 'document.documentElement.scrollWidth + " of " + innerWidth'),
      check('phone: the whole path fits two screens', 'W.path().getBoundingClientRect().height <= 2 * innerHeight', 'Math.round(W.path().getBoundingClientRect().height) + " of " + 2 * innerHeight'),
      check('phone: the command is in a box of its own width', '[...document.querySelectorAll(".first-run-copy")].every((b) => b.getBoundingClientRect().right <= innerWidth && getComputedStyle(b.querySelector("pre")).overflowX === "auto")'),
    ] },
    { url: HOME, on, name: 'firstrun-start', out: path.join(out, 'firstrun-1-open.png'), full: path.join(out, 'firstrun-1-open-full.png'), steps: [
      INIT,
      check('open: running is ticked, starting an agent is the open line', 'W.states() === "done now todo todo todo"', 'W.states()'),
      check('open: one line is unfolded, with both agents\' commands', 'document.querySelectorAll("#first-run .steps-body").length === 1 && [...W.line("start").querySelectorAll("[data-copy]")].map((b) => b.getAttribute("data-copy")).join() === "claude,codex"'),
      check('open: the empty queue is one quiet line, with no rail beside it', '!!document.querySelector("p[data-empty=\'home\']") && !document.querySelector(".lib-rail")'),
      check('open: the level is folded at the end', '!document.getElementById("first-run-choice").open'),
      shot('firstrun-1-open'),
      ticks('a session starts in a repository: the second line ticks', 'start', 'W.session("firstrun-walk-one").then((t) => { W.first = t; })'),
      check('the third line ticks too, and says what the session was given', 'W.state("given") === "done" && /Nothing yet/.test(W.said("given"))', 'W.said("given")'),
      check('the first session was given no rule, in truth', '!/' + RULE + '/.test(W.first)'),
      check('teaching it is the open line now', 'W.states() === "done done done now todo"', 'W.states()'),
      shot('firstrun-2-started'),
    ] },
    { url: HOME, on, name: 'firstrun-teach', mobile: true, out: path.join(out, 'firstrun-3-taught-phone.png'), steps: [
      INIT,
      check('phone, later: the prompt to paste is whole in the Copy button', 'W.line("teach").querySelector("[data-copy]").getAttribute("data-copy") === "Save this to Seamless as a constraint: ' + RULE + '."'),
      check('phone, later: no sideways scroll', 'document.documentElement.scrollWidth <= innerWidth', 'document.documentElement.scrollWidth + " of " + innerWidth'),
      { eval: '(W.path().scrollIntoView(), "to the path")' }, { wait: 300 }, shot('firstrun-2-teach-phone'),
      { eval: 'W.session("firstrun-walk-one").then((t) => { W.name = (t.match(/Seam session: (\\S+)/) || [])[1]; return "the session is " + W.name; })' },
      ticks('an agent saves the rule over MCP: the fourth line ticks', 'teach', 'W.agent(W.name, "memory_write", { name: "run-tests-before-commit", kind: "constraint", description: "Run the tests before every commit", body: "Run the tests before every commit." }).then((s) => { W.wrote = s; })', 'W.wrote + ", " + W.said("teach")'),
      check('watching it come back is the open line now', 'W.states() === "done done done done now"', 'W.states()'),
    ] },
    { url: HOME, on, name: 'firstrun-back', out: path.join(out, 'firstrun-5-after.png'), steps: [
      INIT,
      check('the page has the path at its last line', 'W.states() === "done done done done now"', 'W.states()'),
      shot('firstrun-3-back'),
      ticks('a second session in the same repository: the fifth line ticks', 'back', 'W.session("firstrun-walk-two").then((t) => { W.second = t; })'),
      check('the second session was given the rule', '/Run the tests before every commit/.test(W.second)'),
      check('and the third line has the briefing to open', '/A briefing of \\d+ tokens/.test(W.said("given"))', 'W.said("given")'),
      check('it says what happened, and the choice is unfolded', 'document.getElementById("first-run-title").textContent === "You saw it work" && document.getElementById("first-run-choice").open'),
      { wait: 700 }, shot('firstrun-4-done'),
      { eval: '(W.line("back").querySelector("a").focus(), "focus on See it in the briefing")' }, { key: 'Enter', after: 1500 },
      check('the briefing opens beside the page, with the rule in it', 'SeamPanel.isOpen() && /run-tests-before-commit/.test(document.querySelector("[data-panel-project]") ? document.body.innerText : "")'),
      shot('firstrun-4-done-briefing'),
      { key: 'Escape', after: 600 },
      { eval: '(document.querySelector("#first-run-features summary").click(), document.querySelector("#first-run input[name=feature_diary]").click(), W.box = document.querySelector("#first-run input[name=feature_diary]"), "ticked Diary")' },
      { eval: 'W.session("firstrun-walk-three").then(() => W.until(() => /1m ago|just now/.test(W.said("given")))).then(() => "a third session, so the page draws itself again")' }, { wait: 2500 },
      check('a ticked box survives a live refresh', 'W.box.isConnected && W.box.checked && document.getElementById("first-run-features").open'),
      shot('firstrun-4-done-features'),
      { eval: '(document.querySelector("#first-run button[value=standard]").focus(), "focus on Standard")' }, { key: 'Enter', after: 2500 },
      check('a level ends the path, in place', '!W.path() && /Switched to Standard/.test(document.getElementById("live-toast").textContent)', 'document.getElementById("live-toast").textContent.trim()'),
      check('and the feature that was ticked is on', '!!document.querySelector("nav a[href=\'/console/diary\']")'),
      check('the focus is not lost', 'document.activeElement !== document.body', 'document.activeElement.tagName + "#" + document.activeElement.id'),
    ] },
    { url: HOME, on, name: 'firstrun-gone', steps: [INIT, check('the next load has no path', '!W.path()')] },
  ];
}

const a = args(process.argv.slice(2));
if (!a) {
  console.error('usage: node firstrun-walk.mjs --instances /abs/root/instances.json --out /abs/folder');
  process.exit(2);
}
mkdirSync(a.out, { recursive: true });
const record = JSON.parse(readFileSync(a.instances, 'utf8'));
const empty = record.instances.find((i) => i.letter === 'E');
const repo = path.join(a.out, 'example-app');
mkdirSync(repo, { recursive: true });
const made = spawnSync('git', ['init', '-q', repo], { encoding: 'utf8' });
if (!empty || made.status !== 0) {
  console.error('firstrun-walk: ' + (empty ? made.stderr : 'the record has no instance E'));
  process.exit(2);
}
const batch = path.join(a.out, 'firstrun-walk.json');
writeFileSync(batch, JSON.stringify(jobs(a.out, empty.key, repo), null, 1), { mode: 0o600 });
const run = spawnSync(process.execPath, [path.join(HERE, 'shot.mjs'), '--instances', a.instances, '--batch', batch], { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
const log = (run.stdout || '') + (run.stderr || '');
writeFileSync(path.join(a.out, 'firstrun-walk.log'), log);
const said = log.split('\n').filter((l) => l.startsWith('eval => "') || / failed: /.test(l) || /^errors on /.test(l))
  .map((l) => (l.startsWith('eval => "') ? JSON.parse(l.slice('eval => '.length)) : l));
for (const l of said) console.log(l);
const oks = said.filter((l) => l.startsWith('ok   ')).length;
const fails = said.filter((l) => l.startsWith('FAIL ') || / failed: /.test(l) || /^errors on /.test(l)).length;
console.log(`firstrun-walk: ${oks} ok, ${fails} failed (shot.mjs exit ${run.status}); log ${path.join(a.out, 'firstrun-walk.log')}`);
process.exit(fails || run.status ? 1 : 0);
