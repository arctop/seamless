#!/usr/bin/env node
// sweep.mjs -- the console review's page sweep in one command: build this
// worktree, seed and serve the four throwaway instances (instances.mjs),
// capture every page of pages.mjs in dark, light and phone with its metrics
// and visible text (shot.mjs), write a summary, and stop the instances.
//
//   node scripts/console-review/sweep.mjs [--root DIR] [options]      (or: make console-review)
//
//   --root DIR      the scratch root: instances, captures and the summary go
//                   under it. Without it, a new folder under the system's
//                   temporary folder, named in the first line of output.
//   --port N        the first of four ports in a row (default 8093)
//   --modes LIST    comma list of dark, light, phone (default: all three)
//   --pages LIST    comma list of page names from pages.mjs (default: all)
//   --fonts MODE    raw (default), local or block: see shot.mjs. A build from
//                   before the console shipped its own typefaces wants local
//                   on a computer with no outbound network.
//   --chrome PATH   the browser binary (shot.mjs, "Which browser")
//   --wait MS       settle time after each load (default: shot.mjs's 1500)
//   --keep          leave the instances running at the end. A later run with
//                   the same --root reuses them, so the sweep can be done one
//                   mode at a time, or followed by shot.mjs runs by hand; stop
//                   them with `instances.mjs down --root DIR`.
//
// Output, under <root>/sweep/:
//   <mode>/<page>.png        the viewport          <mode>/<page>.json   metrics
//   <mode>/<page>-full.png   the full height       <mode>/<page>.txt    visible text
//   pages.json               the URLs this run opened (ids and days resolved)
//   jobs-<mode>.json, report-<mode>.json, log-<mode>.txt, result-<mode>.json
//   summary.json, summary.txt   every mode captured under this root so far
//
// Exit code 0 when every page of every asked mode was captured as expected, 1
// when one was not, 2 for a refused or mistyped invocation.
import { spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { createWriteStream, existsSync, mkdirSync, mkdtempSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { Refusal, checkInside, checkPort, physical } from './guard.mjs';
import { describe, down, parseFlags, readState, running, statePath, up } from './instances.mjs';
import { MODES, PAGES, fill, firstItem, jobFor } from './pages.mjs';
import { resolveChrome } from './shot.mjs';

const HERE = path.dirname(fileURLToPath(import.meta.url));
const FONT_MODES = ['raw', 'local', 'block'];

function list(value, valid, what) {
  const names = value.split(',').map((s) => s.trim()).filter(Boolean);
  if (names.length === 0) throw new Refusal(`${what} names nothing`);
  const unknown = names.filter((n) => !valid.includes(n));
  if (unknown.length) throw new Refusal(`${what} names no ${unknown.join(', ')}: valid values are ${valid.join(', ')}`);
  return names;
}

function signedIn(inst) {
  return { Cookie: `seamless_console=${createHash('sha256').update(`seamless-console\0${inst.key}`).digest('hex')}` };
}

async function get(inst, urlPath) {
  const r = await fetch(inst.base + urlPath, { headers: signedIn(inst), signal: AbortSignal.timeout(30_000) });
  if (!r.ok) throw new Error(`${inst.base}${urlPath} answered ${r.status}`);
  return r.text();
}

// resolve fills the {id} and {day} of each page from the running instances
// (pages.mjs, `find`). A page whose value cannot be found is an error: the
// sweep never opens a guessed URL.
export async function resolve(pages, state) {
  const out = [];
  for (const page of pages) {
    const inst = state.instances.find((i) => i.letter === page.on);
    if (!inst) throw new Error(`page ${page.name}: the record has no instance ${page.on}`);
    if (!page.find) {
      out.push({ page, url: page.url });
      continue;
    }
    let value = '';
    if (page.find.list) {
      value = firstItem(page.find.list, await get(inst, page.find.list));
      if (!value) throw new Error(`page ${page.name}: ${inst.base}${page.find.list} links to no item`);
    } else {
      if (!inst.seedLog) throw new Error(`page ${page.name}: instance ${page.on} has no seed summary`);
      const m = page.find.seed.exec(readFileSync(inst.seedLog, 'utf8'));
      if (!m) throw new Error(`page ${page.name}: ${inst.seedLog} has no line matching ${page.find.seed}`);
      value = m[1];
    }
    out.push({ page, url: fill(page, value) });
  }
  return out;
}

// fontHost names the other origin the console's stylesheet imports from, or ''
// when it imports from none (a build that ships its own typefaces).
async function fontHost(inst) {
  const html = await get(inst, '/console/');
  for (const m of html.matchAll(/<link[^>]+rel="stylesheet"[^>]+href="([^"]+)"/g)) {
    if (!m[1].startsWith('/')) continue;
    const css = await get(inst, m[1].replace(/&amp;/g, '&'));
    const imp = /@import\s+url\(\s*['"]?(https?:\/\/[^/'")]+)/.exec(css);
    if (imp) return imp[1];
  }
  return '';
}

let interrupted = false;
let current = null;

// shoot runs one batch through shot.mjs and returns its report. Its output
// goes to logFile; a failure line is also printed here.
function shoot({ chrome, record, jobs, jobsFile, reportFile, logFile, progress }) {
  writeFileSync(jobsFile, JSON.stringify(jobs, null, 1));
  return new Promise((resolvePromise, reject) => {
    const log = createWriteStream(logFile);
    const child = spawn(process.execPath, [path.join(HERE, 'shot.mjs'), '--chrome', chrome, '--instances', record, '--batch', jobsFile, '--report', reportFile], { stdio: ['ignore', 'pipe', 'pipe'] });
    current = child;
    let done = 0;
    let tail = '';
    const take = (chunk) => {
      log.write(chunk);
      tail += chunk;
      const lines = tail.split('\n');
      tail = lines.pop();
      for (const line of lines) {
        if (line.startsWith('FAILED ') || line.startsWith('shot: ')) console.log(`  ${line}`);
        if (/^shot .*-full\.png$/.test(line) && progress && ++done % 13 === 0 && done < jobs.length) console.log(`  ${progress} ${done}/${jobs.length}`);
      }
    };
    child.stdout.setEncoding('utf8').on('data', take);
    child.stderr.setEncoding('utf8').on('data', take);
    child.once('error', reject);
    child.once('close', (code) => {
      current = null;
      log.end();
      if (interrupted) return reject(new Error('interrupted'));
      if (!existsSync(reportFile)) return reject(new Error(`shot.mjs wrote no report (exit ${code}); see ${logFile}`));
      resolvePromise(JSON.parse(readFileSync(reportFile, 'utf8')));
    });
  });
}

// judge says what is wrong with one page's capture, or '' when it is as expected.
export function judge(page, job, entry) {
  if (!entry) return 'no entry in the report';
  if (!entry.ok) return entry.error || 'failed';
  const want = page.expect ?? 200;
  if (entry.status !== want) return `the document answered ${entry.status}, expected ${want}`;
  for (const file of [job.out, job.full, job.metrics, job.text]) {
    if (!existsSync(file) || statSync(file).size === 0) return `${path.basename(file)} is missing or empty`;
  }
  return '';
}

// sweepFiles lists every file a sweep writes, or reads back, under dir. A root is swept more
// than once (--keep), so each is held inside it again before each run.
export function sweepFiles(dir, modes, pages) {
  const files = ['pages.json', 'summary.json', 'summary.txt', 'jobs-probe.json', 'report-probe.json', 'log-probe.txt'];
  for (const mode of modes) files.push(`jobs-${mode}.json`, `report-${mode}.json`, `log-${mode}.txt`);
  for (const mode of Object.keys(MODES)) files.push(`result-${mode}.json`); // the summary reads every mode's
  const shots = [[path.join(dir, 'probe'), modes.slice(0, 1), pages.slice(0, 1)], [dir, modes, pages]].flatMap(([to, ms, ps]) => ms.flatMap((mode) => ps.map((page) => jobFor(page, page.url, mode, to))));
  return [...files.map((f) => path.join(dir, f)), ...shots.flatMap((job) => [job.out, job.full, job.metrics, job.text])];
}

function summarize(dir, state, extra) {
  const modes = {};
  for (const mode of Object.keys(MODES)) {
    const file = path.join(dir, `result-${mode}.json`);
    if (existsSync(file)) modes[mode] = JSON.parse(readFileSync(file, 'utf8'));
  }
  const served = state.instances[0].served || {};
  const summary = {
    root: state.root,
    build: { ...state.build, served: served.version ?? null, served_is_this_tree: !!(state.build.commit && served.commit && state.build.commit.startsWith(served.commit)) },
    instances: state.instances.map((i) => ({ letter: i.letter, what: i.what, base: i.base })),
    ...extra,
    modes,
  };
  const lines = [
    `console review sweep under ${state.root}`,
    `build ${state.build.commit ?? 'unknown'}${state.build.dirty ? ' + uncommitted changes' : ''}, served as ${served.version ?? 'unknown'}${summary.build.served_is_this_tree ? '' : ' (NOT this tree: check the build)'}`,
  ];
  for (const [mode, r] of Object.entries(modes)) {
    lines.push(`${mode.padEnd(6)} ${r.captured}/${r.pages} captured, ${r.failed.length} failed, ${r.page_errors.length} with page errors, ${r.other_origins.length ? `asked ${r.other_origins.join(', ')}` : 'no other origin asked'}, ${Math.round(r.ms / 1000)} s`);
    for (const f of r.failed) lines.push(`       FAILED ${f.name} (${f.url}): ${f.why}`);
  }
  writeFileSync(path.join(dir, 'summary.json'), JSON.stringify(summary, null, 1) + '\n');
  writeFileSync(path.join(dir, 'summary.txt'), lines.join('\n') + '\n');
  return lines.join('\n');
}

async function main(argv) {
  const { flags, rest } = parseFlags(argv, { root: 'value', port: 'value', modes: 'value', pages: 'value', fonts: 'value', chrome: 'value', wait: 'value', keep: 'bool' });
  if (rest.length) throw new Refusal(`unexpected argument ${rest[0]}`);
  const modes = flags.modes ? list(flags.modes, Object.keys(MODES), '--modes') : Object.keys(MODES);
  const names = flags.pages ? list(flags.pages, PAGES.map((p) => p.name), '--pages') : null;
  const pages = names ? PAGES.filter((p) => names.includes(p.name)) : PAGES;
  const fonts = flags.fonts ?? 'raw';
  if (!FONT_MODES.includes(fonts)) throw new Refusal(`invalid --fonts ${JSON.stringify(fonts)}: valid values are ${FONT_MODES.join(', ')}`);
  if (flags.wait !== undefined && !/^[0-9]+$/.test(flags.wait)) throw new Refusal(`--wait ${JSON.stringify(flags.wait)} is not a number of milliseconds`);
  if (flags.port !== undefined) checkPort(flags.port, '--port'); // before the default root is made
  const chrome = resolveChrome(flags.chrome); // before anything is built: a missing browser costs nothing

  const rootArg = flags.root || mkdtempSync(path.join(os.tmpdir(), 'seamless-console-review-'));
  console.log(`root: ${physical(rootArg)}`);
  // An interrupt stops the capture under way and still ends in the `finally`
  // below, so the instances this run serves are stopped (unless --keep).
  const stop = () => {
    interrupted = true;
    if (current) current.kill('SIGTERM');
  };
  process.on('SIGINT', stop);
  process.on('SIGTERM', stop);
  let state = readState(physical(rootArg));
  if (state) {
    if (!running(state)) throw new Refusal(`${statePath(state.root)} records instances that no longer run. A root is used once: stop what is left with \`instances.mjs down --root ${state.root}\` and give a new root`);
    if (flags.port !== undefined) throw new Refusal(`--port has no effect: the instances under ${state.root} already run and are reused`);
    console.log('reusing the running instances:');
    console.log(describe(state));
  } else {
    state = await up({ root: rootArg, port: flags.port });
  }

  let failures = 0;
  try {
    if (interrupted) throw new Error('interrupted');
    const dir = path.join(state.root, 'sweep');
    checkInside(state.root, sweepFiles(dir, modes, pages));
    mkdirSync(dir, { recursive: true });
    const resolved = await resolve(pages, state);
    writeFileSync(path.join(dir, 'pages.json'), JSON.stringify(resolved.map(({ page, url }) => ({ name: page.name, on: page.on, url })), null, 1) + '\n');
    const record = statePath(state.root);
    const opts = { fonts, ...(flags.wait !== undefined ? { wait: Number(flags.wait) } : {}) };

    const host = await fontHost(state.instances[0]);
    if (host && fonts === 'raw') console.log(`note: this build's stylesheet imports from ${host}. On a computer that cannot reach it every page waits on that request: pass --fonts local`);

    // One page first: a browser that does not start, or a page that never
    // finishes loading, stops the run here and not after every page has waited.
    const probeDir = path.join(dir, 'probe');
    const probe = await shoot({ chrome, record, jobs: [jobFor(resolved[0].page, resolved[0].url, modes[0], probeDir, opts)], jobsFile: path.join(dir, 'jobs-probe.json'), reportFile: path.join(dir, 'report-probe.json'), logFile: path.join(dir, 'log-probe.txt') });
    if (!probe[0] || !probe[0].ok) {
      throw new Error(`the first page (${resolved[0].url}) was not captured: ${probe[0]?.error ?? 'no report'}. Nothing else was tried; see ${path.join(dir, 'log-probe.txt')}${host && fonts === 'raw' ? ` (and --fonts local: the stylesheet imports from ${host})` : ''}`);
    }

    for (const mode of modes) {
      console.log(`capturing ${resolved.length} pages in ${mode} (log: ${path.join(dir, `log-${mode}.txt`)})`);
      const started = Date.now();
      const jobs = resolved.map(({ page, url }) => jobFor(page, url, mode, dir, opts));
      const report = await shoot({ chrome, record, jobs, jobsFile: path.join(dir, `jobs-${mode}.json`), reportFile: path.join(dir, `report-${mode}.json`), logFile: path.join(dir, `log-${mode}.txt`), progress: mode });
      const failed = [];
      const pageErrors = [];
      const origins = new Set();
      resolved.forEach(({ page, url }, i) => {
        const entry = report.find((e) => e.name === page.name);
        const why = judge(page, jobs[i], entry);
        if (why) failed.push({ name: page.name, url, why });
        if (entry && entry.pageErrors) pageErrors.push(page.name);
        for (const o of (entry && entry.otherOrigins) || []) origins.add(o);
      });
      failures += failed.length;
      writeFileSync(path.join(dir, `result-${mode}.json`), JSON.stringify({
        at: new Date().toISOString(), fonts, pages: resolved.length, partial: !!names, captured: resolved.length - failed.length, failed, page_errors: pageErrors, other_origins: [...origins].sort(), ms: Date.now() - started,
      }, null, 1) + '\n');
    }
    console.log(summarize(dir, state, { browser: path.basename(chrome) }));
    console.log(`captures and summary: ${dir}`);
  } finally {
    process.off('SIGINT', stop);
    process.off('SIGTERM', stop);
    if (flags.keep) console.log(`the instances keep running: stop them with\n  node scripts/console-review/instances.mjs down --root ${state.root}`);
    else await down({ root: state.root });
  }
  return failures ? 1 : 0;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main(process.argv.slice(2)).then((code) => process.exit(code), (err) => {
    console.error(`sweep: ${err.message}`);
    process.exit(err instanceof Refusal ? 2 : 1);
  });
}
