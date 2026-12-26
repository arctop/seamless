#!/usr/bin/env node
// shot.mjs -- drive a headless Chrome over the DevTools protocol (no
// dependencies) against a THROWAWAY Seamless console, to screenshot and
// measure pages. instances.mjs serves such consoles; README.md has the recipe.
//
// One page:
//   node shot.mjs --instances /abs/root/instances.json --url /console/plans --out /abs/plans.png [options]
// Many pages in one browser:
//   node shot.mjs --instances /abs/root/instances.json --batch /abs/jobs.json   (array of option objects)
//
// Which browser (once per run, not per job):
//   --chrome /path/to/binary                a chrome-headless-shell, or a Chrome or Chromium binary. Without it:
//                                           $SEAMLESS_REVIEW_CHROME, then a chrome-headless-shell on PATH. The
//                                           tool never picks an installed desktop browser by itself (README.md,
//                                           "The browser"); with none of the three it stops and says so.
// Which instance (flags, or keys of a batch job):
//   --instances /abs/root/instances.json    the record instances.mjs wrote (flag only; every job reads it)
//   --on     A|D|B|E                        the instance of that record to open (default A)
//   --base   http://127.0.0.1:8093          or name an instance by hand: its address ...
//   --key    <its key>                      ... and its key. Port 8081 and hosts other than this computer's
//                                           loopback are refused. The browser is held to the same: wherever a
//                                           redirect, a page or a step leads, it opens no document outside these
//                                           rules (the job then fails and says so), and nothing on port 8081.
// What to capture (flags, or keys of a batch job):
//   --url    /console/...                   path to open
//   --out    /abs/file.png                  screenshot of the viewport after the steps
//   --full   /abs/file-full.png             also a full-height capture (capped at --cap px)
//   --cap    6000                           full-height cap in CSS px
//   --theme  dark|light                     (default dark)
//   --w 1440 --h 900                        viewport; --mobile uses 390x844 touch
//   --dpr 1                                 device scale factor
//   --wait 1500                             settle time after load, ms
//   --steps '[...]'                         JSON array of steps run after load, in order:
//        {"click":"css"}  {"hover":"css"}  {"type":"text"}  {"key":"Escape"}
//        {"keys":"g p"}   (space-separated key presses)     {"wait":500}
//        {"eval":"js expression"}  (result printed)         {"scroll":"css"|number}
//        {"shot":"/abs/file.png"}  (viewport capture mid-way)   {"goto":"/console/..."}
//        {"focus":"css"}  {"press":"Meta+k"} (modifier chord)
//        {"shotEl":{"sel":"css","file":"/abs.png","pad":0}}  (one element, any height)
//        {"counters":"label"}  (with --probe: what the page holds now, printed as one JSON line)
//   --metrics /abs/file.json                page metrics (status, weight, DOM size, timings, a11y smells, errors,
//                                           the other origins the page sent requests to)
//   --text   /abs/file.txt                  the page's visible text (innerText of body)
//   --fonts  raw|local|block                for a build that still asks a font host for its typefaces (before
//                                           the console shipped its own). raw (default): requests untouched.
//                                           local: the font host's requests are answered from docs/static/fonts,
//                                           so a computer with no outbound network shows the real typefaces
//                                           instead of waiting on each page. block: they fail at once.
//   --noauth                                send no sign-in cookie (the login page)
//   --collapsed                             start with the sidebar collapsed
//   --reducedMotion                         emulate prefers-reduced-motion
//   --probe                                 count what each document holds (PROBE_JS below), for the
//                                           counters step and for press-to-settled timings (swap-walk.mjs)
//   --name   label                          the job's name in the report (default: its url)
//   The console level is the instance's; change it on Settings > Experience.
// The run's record (flag only):
//   --report /abs/file.json                 one entry per job: ok, the document's HTTP status, whether the load
//                                           event fired, failed steps, page errors, other origins asked, duration
//
// Exit code 0 when every job ran and loaded; 1 when a job failed (the run goes on to the next job first);
// 2 for a refused or mistyped invocation. Node 22 or later.
import { spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { accessSync, constants, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { LIVE_PORT, Refusal, checkTarget } from './guard.mjs';

const HERE = path.dirname(fileURLToPath(import.meta.url));

// The options a flag or a batch job may carry, and what each takes. A name
// outside this table is refused: a mistyped option must not quietly become a
// default (a `--them light` run would otherwise capture dark and say nothing).
const JOB_OPTIONS = {
  on: 'string', base: 'string', key: 'string', url: 'string', out: 'string', full: 'string', cap: 'number',
  theme: ['dark', 'light'], w: 'number', h: 'number', dpr: 'number', wait: 'number', steps: 'steps',
  metrics: 'string', text: 'string', fonts: ['raw', 'local', 'block'], noauth: 'bool', collapsed: 'bool',
  reducedMotion: 'bool', mobile: 'bool', name: 'string', probe: 'bool',
};
const RUN_OPTIONS = { chrome: 'string', instances: 'string', batch: 'string', report: 'string' };
const STEP_KINDS = ['click', 'hover', 'focus', 'type', 'key', 'keys', 'press', 'wait', 'eval', 'scroll', 'goto', 'shot', 'shotEl', 'counters'];
const LOAD_TIMEOUT_MS = 20000;
const START_TIMEOUT_MS = 10000;

// parseArgs reads the command line into the run's options and one job.
export function parseArgs(argv) {
  const run = {};
  const job = {};
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    if (!a.startsWith('--')) throw new Refusal(`unexpected argument ${JSON.stringify(a)} (options start with --; see the header of shot.mjs)`);
    const k = a.slice(2);
    const kind = JOB_OPTIONS[k] ?? RUN_OPTIONS[k];
    if (!kind) throw new Refusal(`unknown option ${a} (see the header of shot.mjs)`);
    const target = k in RUN_OPTIONS ? run : job;
    if (kind === 'bool') {
      target[k] = true;
      continue;
    }
    const next = argv[i + 1];
    if (next === undefined || next.startsWith('--')) throw new Refusal(`${a} needs a value`);
    target[k] = next;
    i++;
  }
  return { run, job };
}

// checkJob returns job with its values checked and typed, or refuses it.
export function checkJob(job, where = 'job') {
  if (!job || typeof job !== 'object' || Array.isArray(job)) throw new Refusal(`${where} is not an object of options`);
  const out = {};
  for (const [k, v] of Object.entries(job)) {
    const kind = JOB_OPTIONS[k];
    if (!kind) throw new Refusal(`${where}: unknown option ${JSON.stringify(k)} (see the header of shot.mjs)`);
    if (Array.isArray(kind)) {
      if (!kind.includes(v)) throw new Refusal(`${where}: invalid ${k} ${JSON.stringify(v)}: valid values are ${kind.join(', ')}`);
      out[k] = v;
    } else if (kind === 'number') {
      const n = Number(v);
      if (v === '' || v === true || !Number.isFinite(n) || n < 0) throw new Refusal(`${where}: ${k} ${JSON.stringify(v)} is not a number`);
      out[k] = n;
    } else if (kind === 'bool') {
      if (typeof v !== 'boolean') throw new Refusal(`${where}: ${k} is true or false, not ${JSON.stringify(v)}`);
      out[k] = v;
    } else if (kind === 'steps') {
      let steps = v;
      if (typeof v === 'string') {
        try {
          steps = JSON.parse(v);
        } catch (e) {
          throw new Refusal(`${where}: steps is not JSON: ${e.message}`);
        }
      }
      if (!Array.isArray(steps)) throw new Refusal(`${where}: steps is a JSON array of steps`);
      for (const st of steps) {
        if (!st || typeof st !== 'object' || !STEP_KINDS.some((kindName) => kindName in st)) {
          throw new Refusal(`${where}: step ${JSON.stringify(st)} is none of ${STEP_KINDS.join(', ')}`);
        }
      }
      out[k] = steps;
    } else {
      if (typeof v !== 'string' || v === '') throw new Refusal(`${where}: ${k} needs a value`);
      out[k] = v;
    }
  }
  if (!out.url) throw new Refusal(`${where}: url is required`);
  return out;
}

// address returns the base URL and key a job opens. A job names an instance of
// the record (`on`, default A) or carries its own base and key; both are held
// to guard.mjs's rules (this computer's loopback, never the live port).
export function address(job, record) {
  if (/^file:/.test(job.url)) return { base: '', key: '' }; // a saved page: no instance, no sign-in
  let base = job.base;
  let key = job.key;
  if (!base) {
    if (!record) throw new Refusal(`${job.url}: no instance to open: pass --instances <root>/instances.json (and --on A|D|B|E), or --base and --key`);
    const letter = job.on || 'A';
    const inst = record.instances.find((i) => i.letter === letter);
    if (!inst) throw new Refusal(`${job.url}: the record has no instance ${JSON.stringify(letter)}: valid values are ${record.instances.map((i) => i.letter).join(', ')}`);
    base = inst.base;
    key = key || inst.key;
  } else if (job.on) {
    throw new Refusal(`${job.url}: give --on or --base, not both`);
  }
  checkTarget(base, 'base');
  if (!key && !job.noauth) throw new Refusal(`${job.url}: no --key for ${base}`);
  return { base: base.replace(/\/+$/, ''), key };
}

// target is the full URL of a job's path or absolute URL, checked the same way.
export function target(base, url) {
  const full = /^(https?|file):/.test(url) ? url : base + url;
  checkTarget(full, 'url');
  return full;
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function executable(file) {
  try {
    accessSync(file, constants.X_OK);
    return statSync(file).isFile();
  } catch {
    return false;
  }
}

const NO_BROWSER = `no browser to drive. Pass --chrome /path/to/chrome-headless-shell, set SEAMLESS_REVIEW_CHROME, or put a chrome-headless-shell on PATH.
The tool starts no installed desktop browser by itself: one that runs, headless too, may install its updater's background agents in the account that ran it. To use one on your own computer, name its binary with --chrome.`;

// resolveChrome names the browser binary to start: the one given, then
// $SEAMLESS_REVIEW_CHROME, then a chrome-headless-shell on PATH. There is no
// further fallback (see NO_BROWSER).
export function resolveChrome(given, env = process.env) {
  const named = given || env.SEAMLESS_REVIEW_CHROME;
  if (named) {
    if (!executable(named)) throw new Refusal(`browser ${named} is not an executable file`);
    return named;
  }
  for (const dir of (env.PATH || '').split(path.delimiter)) {
    if (!dir) continue;
    const candidate = path.join(dir, 'chrome-headless-shell');
    if (executable(candidate)) return candidate;
  }
  throw new Refusal(NO_BROWSER);
}

// chromeArgs is the browser's command line. A chrome-headless-shell is headless
// by itself; a full Chrome or Chromium binary needs its headless mode asked for.
// --enable-unsafe-swiftshader lets a WebGL scene (the System screen's) draw with
// software rendering where there is no GPU, which a headless shell otherwise
// refuses or will refuse; the tool opens only this computer's own pages
// (guard.mjs), which is the trusted content that flag is meant for.
// The tool drives the browser over a pipe it alone holds, never over a
// debugging port: any process on the computer could attach to a port, with no
// credential, and read this account's files through the browser.
// --host-resolver-rules leaves the live port with no address, for every kind
// of request and whatever leads there.
export function chromeArgs(binary, profile) {
  const shell = path.basename(binary).startsWith('chrome-headless-shell');
  return [
    ...(shell ? [] : ['--headless=new']),
    '--remote-debugging-pipe', `--user-data-dir=${profile}`,
    `--host-resolver-rules=MAP *:${LIVE_PORT} ~NOTFOUND`,
    '--no-first-run', '--no-default-browser-check', '--hide-scrollbars',
    '--disable-background-networking', '--disable-component-update', '--disable-sync',
    '--enable-unsafe-swiftshader',
    '--window-size=1440,900', 'about:blank',
  ];
}

// A build from before the console shipped its own typefaces @imports them
// from Google's font host. On a computer that cannot reach it the request
// hangs for over a minute and blocks first paint. The repo's docs site
// self-hosts the same faces, so --fonts=local answers the font requests from
// those files; --fonts=block fails them at once; --fonts=raw (the default)
// lets them through untouched.
const FONT_DIR = path.resolve(HERE, '..', '..', 'docs', 'static', 'fonts');
const FONT_CSS = [
  ['Fraunces', 'fraunces.woff2', '300 700', 'normal'], ['Fraunces', 'fraunces-italic.woff2', '300 700', 'italic'],
  ['Instrument Sans', 'instrument-sans.woff2', '400 700', 'normal'],
  ['IBM Plex Mono', 'ibm-plex-mono-400.woff2', '400', 'normal'], ['IBM Plex Mono', 'ibm-plex-mono-500.woff2', '500 600', 'normal'],
  ['IBM Plex Mono', 'ibm-plex-mono-400-italic.woff2', '400', 'italic'],
].map(([fam, file, weight, style]) => `@font-face{font-family:"${fam}";src:url("https://fonts.gstatic.com/local/${file}") format("woff2");font-weight:${weight};font-style:${style};font-display:swap}`).join('\n');

async function launch(binary) {
  const profile = mkdtempSync(path.join(tmpdir(), 'cdp-shot-'));
  // The browser reads commands on its descriptor 3 and answers on 4, one JSON
  // message after the other, each ended by a zero byte.
  const proc = spawn(binary, chromeArgs(binary, profile), { stdio: ['ignore', 'ignore', 'ignore', 'pipe', 'pipe'] });
  const [toBrowser, fromBrowser] = [proc.stdio[3], proc.stdio[4]];
  let id = 0;
  const pending = new Map();
  const listeners = new Set();
  let gone = null; // why the browser no longer answers
  const lost = (why) => {
    gone = gone || new Error(why);
    for (const { rej } of pending.values()) rej(gone);
    pending.clear();
  };
  proc.once('error', (e) => lost(e.message));
  proc.once('exit', (code, signal) => lost(`the browser ended (${signal || `exit ${code}`})`));
  toBrowser.on('error', (e) => lost(`the browser's pipe closed: ${e.message}`));
  const take = (text) => {
    const m = JSON.parse(text);
    if (m.id && pending.has(m.id)) {
      const { res, rej } = pending.get(m.id);
      pending.delete(m.id);
      if (m.error) rej(new Error(`${m.error.message}`)); else res(m.result);
    } else if (m.method) {
      for (const l of listeners) l(m);
    }
  };
  let parts = []; // the message under way: a capture comes in many chunks
  fromBrowser.on('data', (chunk) => {
    for (let end; (end = chunk.indexOf(0)) >= 0; chunk = chunk.subarray(end + 1)) {
      take(Buffer.concat([...parts, chunk.subarray(0, end)]).toString('utf8'));
      parts = [];
    }
    if (chunk.length) parts.push(chunk);
  });
  const send = (method, params = {}, sessionId) => new Promise((res, rej) => {
    if (gone) { rej(gone); return; }
    const mid = ++id;
    pending.set(mid, { res, rej });
    toBrowser.write(JSON.stringify({ id: mid, method, params, sessionId }) + '\0');
  });
  let closed = false;
  const close = async () => {
    if (closed) return;
    closed = true;
    try { await Promise.race([send('Browser.close'), sleep(3000)]); } catch (e) { /* closing */ }
    await sleep(200);
    try { proc.kill(); } catch (e) { /* gone */ }
    try { rmSync(profile, { recursive: true, force: true }); } catch (e) { /* leave it */ }
  };
  // The browser is this run's child: it never outlives the run, however the run ends.
  const killNow = () => { try { proc.kill('SIGKILL'); } catch (e) { /* gone */ } try { rmSync(profile, { recursive: true, force: true }); } catch (e) { /* leave it */ } };
  process.once('exit', () => { if (!closed) killNow(); });
  for (const sig of ['SIGINT', 'SIGTERM', 'SIGHUP']) process.once(sig, () => { killNow(); process.exit(130); });
  try {
    await Promise.race([send('Browser.getVersion'), sleep(START_TIMEOUT_MS).then(() => { throw new Error(`no answer in ${START_TIMEOUT_MS / 1000} s`); })]);
  } catch (e) {
    closed = true;
    killNow();
    throw new Error(`the browser did not start (${binary}): ${e.message}`);
  }
  return { send, listeners, close, pid: proc.pid };
}

const KEYMAP = {
  Escape: { key: 'Escape', code: 'Escape', vk: 27 }, Enter: { key: 'Enter', code: 'Enter', vk: 13, text: '\r' },
  Tab: { key: 'Tab', code: 'Tab', vk: 9 }, ArrowDown: { key: 'ArrowDown', code: 'ArrowDown', vk: 40 },
  ArrowUp: { key: 'ArrowUp', code: 'ArrowUp', vk: 38 }, ArrowLeft: { key: 'ArrowLeft', code: 'ArrowLeft', vk: 37 },
  ArrowRight: { key: 'ArrowRight', code: 'ArrowRight', vk: 39 }, Backspace: { key: 'Backspace', code: 'Backspace', vk: 8 },
  Space: { key: ' ', code: 'Space', vk: 32, text: ' ' },
  Home: { key: 'Home', code: 'Home', vk: 36 }, End: { key: 'End', code: 'End', vk: 35 },
};
function keyDesc(k) {
  if (KEYMAP[k]) return KEYMAP[k];
  const ch = k;
  const upper = ch.toUpperCase();
  const isLetter = /^[a-z]$/i.test(ch);
  return { key: ch, code: isLetter ? `Key${upper}` : '', vk: upper.charCodeAt(0), text: ch };
}

// What the console's report-only policy would have refused. The browser does not log such a report where this tool
// reads errors, so each page says it itself; an enforced refusal is logged by the browser.
const CSP_REPORTS = `addEventListener('securitypolicyviolation',(e)=>{if(e.disposition==='report')console.error('policy (report only) would refuse '+e.effectiveDirective+': '+e.blockedURI+' '+(e.sourceFile||'')+':'+e.lineNumber);});`;

// The probe (--probe), evaluated in every new document before its own scripts. It counts what a page script can
// leave behind and the browser has no counter for: timers not yet fired or cleared, observers that observe, and
// the listeners on document and window, and the event streams the document opened with the frames they carried. It also notes when a pointer was pressed (in sessionStorage too, on the
// wall clock, so the document a press leads to can read it) and when the view that followed had settled: after
// a whole-page load, the frame after its view transition ended; after an in-place swap, the frame after
// navigation.js said seam:view. window.__probe.count() is read by the counters step.
const PROBE_JS = `(() => {
  if (window.__probe) return;
  const wall = () => performance.timeOrigin + performance.now();
  const P = window.__probe = { timeouts: new Set(), intervals: new Set(), observers: 0, held: [], press: 0, settled: 0, swaps: 0, loads: 0, streams: 0, frames: 0 };
  if (window.EventSource) { const ES = window.EventSource; window.EventSource = class extends ES { constructor(...a) { super(...a); P.streams++; for (const type of ['message', 'counts']) this.addEventListener(type, () => { P.frames++; }); } }; }
  const st = window.setTimeout, ct = window.clearTimeout, si = window.setInterval, ci = window.clearInterval;
  window.setTimeout = function (fn, ms, ...rest) {
    const id = st.call(window, function () { P.timeouts.delete(id); if (typeof fn === 'function') return fn.apply(this, arguments); }, ms, ...rest);
    P.timeouts.add(id); return id;
  };
  window.clearTimeout = function (id) { P.timeouts.delete(id); return ct.call(window, id); };
  window.setInterval = function () { const id = si.apply(window, arguments); P.intervals.add(id); return id; };
  window.clearInterval = function (id) { P.intervals.delete(id); return ci.call(window, id); };
  for (const name of ['MutationObserver', 'ResizeObserver', 'IntersectionObserver']) {
    const O = window[name]; if (!O) continue;
    const on = new WeakSet(), observe = O.prototype.observe, disconnect = O.prototype.disconnect;
    O.prototype.observe = function () { if (!on.has(this)) { on.add(this); P.observers++; } return observe.apply(this, arguments); };
    O.prototype.disconnect = function () { if (on.has(this)) { on.delete(this); P.observers--; } return disconnect.apply(this, arguments); };
  }
  const add = EventTarget.prototype.addEventListener, remove = EventTarget.prototype.removeEventListener;
  const cap = (o) => !!(o === true || (o && o.capture));
  const at = (t, type, fn, o) => P.held.findIndex((h) => h.t === t && h.type === type && h.fn === fn && h.cap === cap(o));
  EventTarget.prototype.addEventListener = function (type, fn, o) {
    if ((this === document || this === window) && fn && at(this, type, fn, o) < 0) {
      const h = { t: this, type, fn, cap: cap(o) };
      P.held.push(h);
      if (o && o.once) add.call(this, type, () => { const i = P.held.indexOf(h); if (i >= 0) P.held.splice(i, 1); }, { once: true, capture: h.cap });
    }
    return add.apply(this, arguments);
  };
  EventTarget.prototype.removeEventListener = function (type, fn, o) {
    if (this === document || this === window) { const i = at(this, type, fn, o); if (i >= 0) P.held.splice(i, 1); }
    return remove.apply(this, arguments);
  };
  // hop says how the view shown was reached from the last press, and how long that took.
  P.hop = () => {
    const paint = performance.getEntriesByType('paint').find((e) => e.name === 'first-contentful-paint');
    return { to: location.pathname, how: P.here ? 'swap' : 'load', settledMs: P.settled && P.press ? Math.round(P.settled - P.press) : null,
      firstPaintMs: !P.here && paint && P.press ? Math.round(performance.timeOrigin + paint.startTime - P.press) : null };
  };
  P.count = () => {
    let attached = 0;
    const walk = document.createTreeWalker(document, NodeFilter.SHOW_ALL);
    while (walk.nextNode()) attached++;
    return { timeouts: P.timeouts.size, intervals: P.intervals.size, observers: P.observers, listeners: P.held.length, attached, swaps: P.swaps, streams: P.streams, frames: P.frames };
  };
  const settle = () => requestAnimationFrame(() => requestAnimationFrame(() => { P.settled = wall(); }));
  add.call(window, 'pointerdown', () => { P.press = wall(); P.settled = 0; P.here = true; try { sessionStorage.setItem('__probe_press', String(P.press)); } catch (e) {} }, true);
  add.call(window, 'pagereveal', (e) => {
    P.loads++;
    try { P.press = Number(sessionStorage.getItem('__probe_press')) || 0; } catch (err) {}
    if (e.viewTransition) e.viewTransition.finished.then(settle, settle); else settle();
  });
  add.call(document, 'seam:view', () => { P.swaps++; settle(); });
})();`;

const METRICS_JS = `(() => {
  const nav = performance.getEntriesByType('navigation')[0] || {};
  const res = performance.getEntriesByType('resource');
  const vis = (el) => { const r = el.getBoundingClientRect(); const s = getComputedStyle(el); return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none'; };
  const name = (el) => (el.getAttribute('aria-label') || el.getAttribute('title') || el.textContent || '').trim();
  const all = document.getElementsByTagName('*');
  const scroller = document.querySelector('main, .main') || document.body;
  const btns = [...document.querySelectorAll('button, a[href], [role=button]')].filter(vis);
  const small = btns.filter((el) => { const r = el.getBoundingClientRect(); return r.width < 24 || r.height < 24; });
  const unnamed = btns.filter((el) => !name(el));
  const inputs = [...document.querySelectorAll('input:not([type=hidden]), select, textarea')].filter(vis);
  const unlabeled = inputs.filter((el) => !(el.labels && el.labels.length) && !el.getAttribute('aria-label') && !el.getAttribute('aria-labelledby') && !el.getAttribute('title'));
  const fonts = {};
  const sizes = {};
  let textNodes = 0;
  const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  while (walker.nextNode()) {
    const n = walker.currentNode; if (!n.nodeValue.trim()) continue;
    const el = n.parentElement; if (!el || !vis(el)) continue;
    const s = getComputedStyle(el); textNodes++;
    const fam = s.fontFamily.split(',')[0].replace(/"/g, '').trim();
    fonts[fam] = (fonts[fam] || 0) + 1;
    const sz = Math.round(parseFloat(s.fontSize) * 10) / 10;
    sizes[sz] = (sizes[sz] || 0) + 1;
  }
  const heads = [...document.querySelectorAll('h1, h2, h3')].filter(vis).map((h) => h.tagName + ' ' + h.textContent.trim().replace(/\\s+/g, ' ').slice(0, 90));
  return {
    url: location.pathname + location.search,
    title: document.title,
    htmlBytes: nav.decodedBodySize || null,
    transferBytes: nav.transferSize || null,
    domContentLoadedMs: Math.round(nav.domContentLoadedEventEnd || 0),
    loadMs: Math.round(nav.loadEventEnd || 0),
    resources: res.length,
    resourceBytes: res.reduce((a, r) => a + (r.decodedBodySize || 0), 0),
    domNodes: all.length,
    docHeight: document.documentElement.scrollHeight,
    innerScrollHeight: scroller ? scroller.scrollHeight : null,
    viewport: [innerWidth, innerHeight],
    screensTall: Math.round((Math.max(document.documentElement.scrollHeight, scroller ? scroller.scrollHeight : 0) / innerHeight) * 10) / 10,
    horizontalOverflow: document.documentElement.scrollWidth > innerWidth + 1,
    scrollWidth: document.documentElement.scrollWidth,
    visibleControls: btns.length,
    smallTargets: small.length,
    unnamedControls: unnamed.length,
    inputs: inputs.length,
    unlabeledInputs: unlabeled.length,
    textNodes, fonts, fontSizes: sizes,
    headings: heads.slice(0, 60),
    words: (document.body.innerText || '').split(/\\s+/).filter(Boolean).length,
    animationsRunning: document.getAnimations ? document.getAnimations().filter((a) => a.playState === 'running').length : null,
  };
})()`;

// runJob opens one page, runs its steps and writes what it asks for. It
// returns the job's entry for the report; a page that cannot be opened throws.
async function runJob(browser, job, record) {
  const { base, key } = address(job, record);
  const first = target(base, job.url);
  const cookie = key && !job.noauth ? createHash('sha256').update(`seamless-console\0${key}`).digest('hex') : '';
  const theme = job.theme || 'dark';
  const mobile = !!job.mobile;
  const w = Number(job.w || (mobile ? 390 : 1440));
  const h = Number(job.h || (mobile ? 844 : 900));
  const dpr = Number(job.dpr || (mobile ? 2 : 1));
  const settle = Number(job.wait ?? 1500);
  const { send, listeners } = browser;
  const { targetId } = await send('Target.createTarget', { url: 'about:blank' });
  const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true });
  const S = (method, params) => send(method, params, sessionId);
  const errors = [];
  // Every origin the page sent a request to, from the protocol's network
  // events: the page's own resource timings leave out some requests.
  const asked = new Set();
  const entry = { name: job.name || job.url, url: job.url, status: null, loaded: true, failedSteps: 0, pageErrors: 0 };
  let loaded = null;
  let mainFrame = null;
  const fonts = job.fonts || 'raw';
  const onEvent = (m) => {
    if (m.sessionId !== sessionId) return;
    if (m.method === 'Page.loadEventFired' && loaded) loaded();
    if (m.method === 'Network.responseReceived' && m.params.type === 'Document' && m.params.frameId === mainFrame) entry.status = m.params.response.status;
    if (m.method === 'Network.requestWillBeSent' && /^https?:/.test(m.params.request.url)) asked.add(new URL(m.params.request.url).origin);
    if (m.method === 'Fetch.requestPaused') {
      const { requestId, request } = m.params;
      if (m.params.resourceType === 'Document') {
        // A document is opened only where a job may point: a redirect, a link
        // or a script that leads anywhere else is stopped here.
        try {
          if (/^https?:/.test(request.url)) checkTarget(request.url, 'the page led to');
          send('Fetch.continueRequest', { requestId }, sessionId).catch(() => {});
        } catch (e) {
          entry.refused = e.message;
          send('Fetch.failRequest', { requestId, errorReason: 'BlockedByClient' }, sessionId).catch(() => {});
        }
        return;
      }
      const cors = [{ name: 'Access-Control-Allow-Origin', value: '*' }];
      if (fonts === 'block') { send('Fetch.failRequest', { requestId, errorReason: 'ConnectionRefused' }, sessionId).catch(() => {}); return; }
      if (request.url.startsWith('https://fonts.googleapis.com/')) {
        send('Fetch.fulfillRequest', { requestId, responseCode: 200, responseHeaders: [{ name: 'Content-Type', value: 'text/css' }, ...cors], body: Buffer.from(FONT_CSS).toString('base64') }, sessionId).catch(() => {});
      } else {
        const file = path.join(FONT_DIR, path.basename(new URL(request.url).pathname));
        if (existsSync(file)) send('Fetch.fulfillRequest', { requestId, responseCode: 200, responseHeaders: [{ name: 'Content-Type', value: 'font/woff2' }, ...cors], body: readFileSync(file).toString('base64') }, sessionId).catch(() => {});
        else send('Fetch.failRequest', { requestId, errorReason: 'Failed' }, sessionId).catch(() => {});
      }
    }
    if (m.method === 'Runtime.exceptionThrown') errors.push('exception: ' + (m.params.exceptionDetails.exception?.description || m.params.exceptionDetails.text).slice(0, 300));
    if (m.method === 'Log.entryAdded' && (m.params.entry.level === 'error' || m.params.entry.level === 'warning')) errors.push(`${m.params.entry.level}: ${m.params.entry.text.slice(0, 300)} ${m.params.entry.url || ''}`);
    if (m.method === 'Runtime.consoleAPICalled' && (m.params.type === 'error' || m.params.type === 'warning')) errors.push(`console.${m.params.type}: ` + m.params.args.map((a) => a.value || a.description || '').join(' ').slice(0, 300));
  };
  listeners.add(onEvent);
  const own = base ? new URL(base).origin : '';
  const otherOrigins = () => [...asked].filter((o) => o !== own).sort();
  try {
    await S('Page.enable'); await S('Runtime.enable'); await S('Log.enable'); await S('Network.enable');
    mainFrame = (await S('Page.getFrameTree')).frameTree.frame.id;
    await S('Fetch.enable', { patterns: [{ urlPattern: '*', resourceType: 'Document' }, ...(fonts === 'raw' ? [] : [{ urlPattern: 'https://fonts.googleapis.com/*' }, { urlPattern: 'https://fonts.gstatic.com/*' }])] });
    // One browser runs every job, and a cookie is kept per host, not per port: set this job's own, or
    // clear the last job's so a --noauth page is really signed out.
    if (cookie) await S('Network.setCookie', { name: 'seamless_console', value: cookie, url: base });
    else if (base) await S('Network.deleteCookies', { name: 'seamless_console', url: base });
    await S('Emulation.setDeviceMetricsOverride', { width: w, height: h, deviceScaleFactor: dpr, mobile });
    if (mobile) await S('Emulation.setTouchEmulationEnabled', { enabled: true });
    await S('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: theme }, ...(job.reducedMotion ? [{ name: 'prefers-reduced-motion', value: 'reduce' }] : [])] });
    await S('Page.addScriptToEvaluateOnNewDocument', { source: `try{localStorage.setItem('seamless-theme',${JSON.stringify(theme)});${job.collapsed ? "localStorage.setItem('seamless-sidebar','collapsed');" : ''}window.confirm=()=>true;}catch(e){}${CSP_REPORTS}` });
    if (job.probe) { await S('Performance.enable'); await S('Page.addScriptToEvaluateOnNewDocument', { source: PROBE_JS }); }
    const goto = async (url) => {
      const full = target(base, url);
      entry.status = null;
      const done = new Promise((res) => { loaded = res; });
      const nav = await S('Page.navigate', { url: full });
      if (nav.errorText) { loaded = null; throw new Error(entry.refused || `${full} did not open: ${nav.errorText}`); }
      const fired = await Promise.race([done.then(() => true), sleep(LOAD_TIMEOUT_MS).then(() => false)]);
      loaded = null;
      if (!fired) {
        entry.loaded = false;
        console.log(`load event did not fire in ${LOAD_TIMEOUT_MS / 1000} s on ${url} (a build that asks a font host, on a computer that cannot reach it? see --fonts)`);
      }
    };
    await goto(first);
    await sleep(settle);
    const evalJS = async (expression) => {
      const r = await S('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true });
      if (r.exceptionDetails) throw new Error('eval: ' + (r.exceptionDetails.exception?.description || r.exceptionDetails.text));
      return r.result.value;
    };
    const center = async (sel) => {
      const p = await evalJS(`(() => { const el = document.querySelector(${JSON.stringify(sel)}); if (!el) return null; el.scrollIntoView({block:'center', inline:'center'}); const r = el.getBoundingClientRect(); return [r.x + r.width/2, r.y + r.height/2]; })()`);
      if (!p) throw new Error(`no element for ${sel}`);
      return p;
    };
    const shot = async (file, opts = {}) => {
      mkdirSync(path.dirname(file), { recursive: true });
      const r = await S('Page.captureScreenshot', { format: 'png', ...opts });
      writeFileSync(file, Buffer.from(r.data, 'base64'));
      console.log(`shot ${file}`);
    };
    const pressKey = async (k, modifiers = 0) => {
      const d = keyDesc(k);
      await S('Input.dispatchKeyEvent', { type: 'keyDown', key: d.key, code: d.code, windowsVirtualKeyCode: d.vk, nativeVirtualKeyCode: d.vk, modifiers, ...(d.text && !modifiers ? { text: d.text } : {}) });
      await S('Input.dispatchKeyEvent', { type: 'keyUp', key: d.key, code: d.code, windowsVirtualKeyCode: d.vk, nativeVirtualKeyCode: d.vk, modifiers });
    };
    for (const st of job.steps || []) {
      try {
        if (st.click) { const [x, y] = await center(st.click); await S('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y }); await S('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', clickCount: 1 }); await S('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', clickCount: 1 }); await sleep(st.after ?? 500); }
        else if (st.hover) { const [x, y] = await center(st.hover); await S('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y }); await sleep(st.after ?? 400); }
        else if (st.focus) { await evalJS(`document.querySelector(${JSON.stringify(st.focus)}).focus()`); await sleep(150); }
        else if (st.type !== undefined) { await S('Input.insertText', { text: st.type }); await sleep(st.after ?? 400); }
        else if (st.key) { await pressKey(st.key); await sleep(st.after ?? 300); }
        else if (st.keys) { for (const k of st.keys.split(' ')) { await pressKey(k); await sleep(120); } await sleep(st.after ?? 400); }
        else if (st.press) { const parts = st.press.split('+'); const k = parts.pop(); let mod = 0; for (const p of parts) mod |= ({ Alt: 1, Control: 2, Ctrl: 2, Meta: 4, Cmd: 4, Shift: 8 })[p] || 0; await pressKey(k, mod); await sleep(st.after ?? 400); }
        else if (st.wait) { await sleep(st.wait); }
        else if (st.eval) { console.log('eval =>', JSON.stringify(await evalJS(st.eval))); }
        else if (st.scroll !== undefined) { if (typeof st.scroll === 'number') await evalJS(`(document.scrollingElement||document.documentElement).scrollTo(0, ${st.scroll}); (document.querySelector('.main')||{}).scrollTop = ${st.scroll}; 1`); else await evalJS(`document.querySelector(${JSON.stringify(st.scroll)}).scrollIntoView({block:'start'}); 1`); await sleep(300); }
        else if (st.goto) { await goto(st.goto); await sleep(settle); }
        else if (st.shot) { await shot(st.shot); }
        else if (st.counters) {
          // The browser's own counters after a collection (every listener and node it holds for this page, a
          // detached one too), beside the probe's.
          if (!job.probe) throw new Error('the counters step needs --probe');
          await S('HeapProfiler.collectGarbage'); await sleep(100); await S('HeapProfiler.collectGarbage');
          const got = Object.fromEntries((await S('Performance.getMetrics')).metrics.map((m) => [m.name, m.value]));
          const mine = await evalJS('window.__probe.count()');
          console.log(`counters ${st.counters} => ${JSON.stringify({ ...mine, browserListeners: got.JSEventListeners, browserNodes: got.Nodes, detached: got.Nodes - mine.attached, documents: got.Documents })}`);
        }
        else if (st.shotEl) {
          // {"shotEl": {"sel": "css", "file": "/abs.png", "pad": 0}}: capture one element, at any height
          const r = await evalJS(`(() => { const el = document.querySelector(${JSON.stringify(st.shotEl.sel)}); if (!el) return null; const b = el.getBoundingClientRect(); return [b.x + scrollX, b.y + scrollY, b.width, b.height]; })()`);
          if (!r) throw new Error(`no element for ${st.shotEl.sel}`);
          const pad = st.shotEl.pad || 0;
          await shot(st.shotEl.file, { captureBeyondViewport: true, clip: { x: Math.max(0, r[0] - pad), y: Math.max(0, r[1] - pad), width: r[2] + 2 * pad, height: r[3] + 2 * pad, scale: 1 } });
        }
      } catch (e) { entry.failedSteps++; console.log(`step ${JSON.stringify(st)} failed: ${e.message}`); }
    }
    if (job.out) await shot(job.out);
    let metrics = null;
    if (job.metrics || job.full) {
      metrics = await evalJS(METRICS_JS);
      metrics.status = entry.status;
      metrics.loaded = entry.loaded;
      metrics.otherOrigins = otherOrigins();
      metrics.errors = errors.slice(0, 20);
      metrics.theme = theme; metrics.job = job.name || job.url;
    }
    if (job.metrics) { mkdirSync(path.dirname(job.metrics), { recursive: true }); writeFileSync(job.metrics, JSON.stringify(metrics, null, 1)); }
    if (job.text) { mkdirSync(path.dirname(job.text), { recursive: true }); writeFileSync(job.text, await evalJS('document.body.innerText')); }
    if (job.full) {
      const cap = Number(job.cap || 6000);
      const tall = Math.min(Math.max(metrics.docHeight, (metrics.innerScrollHeight || 0)), cap);
      if (tall > h) {
        await S('Emulation.setDeviceMetricsOverride', { width: w, height: tall, deviceScaleFactor: dpr, mobile });
        await sleep(700);
      }
      await shot(job.full);
    }
    if (errors.length) console.log(`errors on ${job.url}: ${errors.slice(0, 5).join(' | ')}`);
    if (entry.refused) throw new Error(entry.refused);
    entry.pageErrors = errors.length;
    entry.otherOrigins = otherOrigins();
    return entry;
  } finally {
    listeners.delete(onEvent);
    try { await send('Target.closeTarget', { targetId }); } catch (e) { /* closed */ }
  }
}

async function main(argv) {
  if (Number(process.versions.node.split('.')[0]) < 22) throw new Refusal(`Node 22 or later is needed (this is ${process.versions.node}): nothing older was tried`);
  const { run, job } = parseArgs(argv);
  let jobs;
  if (run.batch) {
    if (Object.keys(job).length) throw new Refusal(`with --batch the options go into the jobs of the file, not onto the command line (${Object.keys(job).map((k) => '--' + k).join(', ')})`);
    const raw = JSON.parse(readFileSync(run.batch, 'utf8'));
    if (!Array.isArray(raw) || raw.length === 0) throw new Refusal(`${run.batch} is not a JSON array of jobs`);
    jobs = raw.map((j, i) => checkJob(j, `job ${i + 1} of ${run.batch}`));
  } else {
    if (!job.url) throw new Refusal('usage: node shot.mjs --instances <root>/instances.json --url /console/... --out /abs/file.png  (see the header)');
    jobs = [checkJob(job, 'the command line')];
  }
  const record = run.instances ? JSON.parse(readFileSync(run.instances, 'utf8')) : null;
  if (record && !Array.isArray(record.instances)) throw new Refusal(`${run.instances} is not a record written by instances.mjs`);
  // Every job is checked before the browser starts: a refused target stops the run, not one job of it.
  for (const j of jobs) target(address(j, record).base, j.url);
  const binary = resolveChrome(run.chrome);

  const browser = await launch(binary);
  const report = [];
  let failed = 0;
  try {
    for (const j of jobs) {
      const started = Date.now();
      let entry;
      try {
        entry = await runJob(browser, j, record);
        entry.ok = entry.loaded;
        if (!entry.loaded) entry.error = `the load event did not fire in ${LOAD_TIMEOUT_MS / 1000} s`;
      } catch (e) {
        entry = { name: j.name || j.url, url: j.url, ok: false, error: e.message };
      }
      entry.ms = Date.now() - started;
      if (!entry.ok) { failed++; console.log(`FAILED ${j.url}: ${entry.error}`); }
      report.push(entry);
    }
  } finally {
    await browser.close();
    if (run.report) { mkdirSync(path.dirname(run.report), { recursive: true }); writeFileSync(run.report, JSON.stringify(report, null, 1)); }
  }
  return failed ? 1 : 0;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main(process.argv.slice(2)).then((code) => process.exit(code), (err) => {
    console.error(`shot: ${err.message}`);
    process.exit(err instanceof Refusal ? 2 : 1);
  });
}
