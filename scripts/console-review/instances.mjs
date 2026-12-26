#!/usr/bin/env node
// instances.mjs -- build this worktree's seamlessd and demoseed, seed the four
// throwaway instances a console review looks at, serve each one with a clean
// environment, and stop them again.
//
//   node scripts/console-review/instances.mjs up     --root DIR [--port N] [--from DIR]
//   node scripts/console-review/instances.mjs seed   --root DIR
//   node scripts/console-review/instances.mjs status --root DIR
//   node scripts/console-review/instances.mjs down   --root DIR
//
//   --root DIR   the scratch root: binaries, data dirs, configs, logs and the
//                record (instances.json) all go under it. Used once: a new
//                set of instances takes a new root.
//   --port N     the first of four ports in a row (default 8093): A, D, B, E.
//   --from DIR   a root that `seed` filled (built and seeded, never served):
//                its binaries and data are copied instead of made again, so
//                several sets at once cost one seeding.
//
// The instances:
//   A  the owner's scale   demoseed -review -scale   every screen and feature on
//   D  the Diary fixture   demoseed -diary           every screen and feature on
//   B  small               demoseed -review          the defaults (Basic, features off)
//   E  empty               nothing seeded            the defaults: the first run
//
// What it refuses, before it builds or writes anything: port 8081 (anywhere in
// the four), a port something already listens on, a root inside the
// repository or a Seamless data dir, a data dir or any other file it writes
// that resolves outside the root, a data dir that holds a daemon's lock
// (seamlessd.lock), and a data dir that is not empty. The files it makes are
// made new, never written over. `down` signals only the process ids `up`
// recorded, and only while each is still the daemon it started; a record that
// names another root, or a path outside its own, is refused.
//
// Node 22 or later, built-ins only. macOS and Linux. See README.md.
import { spawn, spawnSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { closeSync, constants, cpSync, existsSync, mkdirSync, openSync, readFileSync, renameSync, rmSync, writeFileSync } from 'node:fs';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { LOCK_NAME, Refusal, checkDataDir, checkInside, checkPort, checkRecord, checkRoot, physical } from './guard.mjs';

export const WORKTREE = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
export const DEFAULT_PORT = 8093;
export const STATE_NAME = 'instances.json';

// INSTANCES is the set a review serves, in port order. `full` runs the console
// at the advanced level with every optional feature on; the others take the
// defaults a new installation has.
export const INSTANCES = [
  { letter: 'A', what: "the owner's scale", seed: ['-review', '-scale'], full: true },
  { letter: 'D', what: 'the Diary fixture', seed: ['-diary'], full: true },
  { letter: 'B', what: 'small, at the defaults', seed: ['-review'], full: false },
  { letter: 'E', what: 'empty: the first run', seed: null, full: false },
];

// parseFlags reads `--name value` and bare `--name` flags. A flag that spec
// does not name is refused, and so is a value flag with no value: a mistyped
// flag must not quietly become a default.
export function parseFlags(argv, spec) {
  const out = {};
  const rest = [];
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    if (!a.startsWith('--')) {
      rest.push(a);
      continue;
    }
    const name = a.slice(2);
    const kind = spec[name];
    if (!kind) throw new Refusal(`unknown flag ${a}: valid flags are ${Object.keys(spec).map((k) => '--' + k).join(', ')}`);
    if (kind === 'bool') {
      out[name] = true;
      continue;
    }
    const value = argv[i + 1];
    if (value === undefined || value.startsWith('--')) throw new Refusal(`${a} needs a value`);
    out[name] = value;
    i++;
  }
  return { flags: out, rest };
}

// featureSwitches lists the environment switches of the optional features, read
// from the worktree's own config code, so a feature added later is on in a
// review without anyone listing it here. Finding none is an error, never an
// empty list: the review would then quietly show no optional screen.
export function featureSwitches(worktree = WORKTREE) {
  const file = path.join(worktree, 'internal', 'config', 'config.go');
  const names = [...readFileSync(file, 'utf8').matchAll(/envBool\("(SEAMLESS_FEATURES_[A-Z0-9_]+)"/g)].map((m) => m[1]);
  if (names.length === 0) throw new Error(`${file} names no SEAMLESS_FEATURES_* switch in an envBool(...) call: instances.mjs reads the optional features from there`);
  return [...new Set(names)].sort();
}

// daemonEnv is the whole environment of one throwaway daemon: nothing of the
// caller's reaches it (the shell's `env -i`), so it finds no other config,
// key, data dir or agent home. `switches` are the feature switches a full
// instance turns on.
export function daemonEnv(inst, switches) {
  const env = {
    PATH: '/usr/bin:/bin',
    HOME: inst.home,
    USER: 'owner',
    TMPDIR: inst.tmp,
    SEAMLESS_CONFIG: inst.config,
    SEAMLESS_DATA_DIR: inst.data,
    SEAMLESS_ADDR: `127.0.0.1:${inst.port}`,
    SEAMLESS_MCP_API_KEY: inst.key,
    SEAMLESS_UPDATE_CHECK: 'false',
    SEAMLESS_BACKUP_AUTO: 'false',
  };
  if (inst.full) {
    env.SEAMLESS_CONSOLE_LEVEL = 'advanced';
    for (const name of switches) env[name] = '1';
  }
  return env;
}

// layout names every path of one instance under root.
export function layout(root, spec, port, key) {
  const l = spec.letter.toLowerCase();
  const home = path.join(root, `${l}-home`);
  return {
    letter: spec.letter,
    what: spec.what,
    full: spec.full,
    seed: spec.seed,
    port,
    base: `http://127.0.0.1:${port}`,
    key,
    home,
    data: path.join(home, '.seamless'),
    tmp: path.join(root, `tmp-${l}`),
    config: path.join(root, `${l}.yaml`),
    log: path.join(root, `${l}.log`),
    seedLog: spec.seed ? path.join(root, `seed-${l}.txt`) : null,
    pid: null,
    stopped_at: null,
  };
}

export function statePath(root) {
  return path.join(root, STATE_NAME);
}

// readState loads the record `up` wrote under root, or null when there is none.
export function readState(root) {
  const file = statePath(root);
  if (!existsSync(file)) return null;
  checkInside(root, [file]);
  return checkRecord(root, JSON.parse(readFileSync(file, 'utf8')));
}

function writeState(state) {
  const file = statePath(state.root);
  const tmp = `${file}.tmp`;
  rmSync(tmp, { force: true });
  writeFileSync(tmp, JSON.stringify(state, null, 2) + '\n', { mode: 0o600, flag: 'wx' });
  renameSync(tmp, file);
}

// written lists every path `up` writes itself; the data dirs have a check of
// their own (checkDataDir), and what is under them is the daemons'.
export function written(state) {
  const file = statePath(state.root);
  return [state.bin, state.seeder, file, `${file}.tmp`, ...state.instances.flatMap((i) => [i.home, i.tmp, i.config, i.log, i.seedLog])].filter(Boolean);
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// portFree reports whether nothing listens on 127.0.0.1:port, by binding it for
// an instant.
export function portFree(port) {
  return new Promise((resolve) => {
    const srv = net.createServer();
    srv.once('error', () => resolve(false));
    srv.listen({ port, host: '127.0.0.1', exclusive: true }, () => srv.close(() => resolve(true)));
  });
}

// processCommand is the command line of pid as the system reports it, or ''
// when no such process runs. A ps that cannot be run is an error, never "no
// such process": `down` would otherwise call a running daemon gone.
export function processCommand(pid) {
  const r = spawnSync('ps', ['-ww', '-p', String(pid), '-o', 'command='], { encoding: 'utf8' });
  if (r.error || r.status === null) throw new Error(`cannot run ps to look at pid ${pid}: ${r.error ? r.error.message : `killed by ${r.signal}`}`);
  if (r.status !== 0) return '';
  return r.stdout.trim();
}

// ours reports whether pid is still the daemon `up` started for inst: the
// same binary under this root, serving, and named by the lock in the
// instance's own data dir. A process id the system has since given to
// another program fails this, and is never signaled.
export function ours(state, inst) {
  if (!inst.pid) return false;
  if (processCommand(inst.pid) !== `${state.bin} serve`) return false;
  let holder = '';
  try {
    holder = readFileSync(path.join(inst.data, LOCK_NAME), 'utf8').trim();
  } catch {
    return false;
  }
  return holder === String(inst.pid);
}

function git(worktree, args) {
  const r = spawnSync('git', ['-C', worktree, ...args], { encoding: 'utf8', env: { ...process.env, GIT_OPTIONAL_LOCKS: '0' } });
  return r.status === 0 ? r.stdout.trim() : null;
}

// buildInfo is what the record says about the tree the binaries come from.
// `behind` counts the commits the local origin/main ref has that HEAD lacks:
// it is only as fresh as the last fetch, and null when there is no such ref.
export function buildInfo(worktree = WORKTREE) {
  const dirty = git(worktree, ['status', '--porcelain']);
  const behind = git(worktree, ['rev-list', '--count', 'HEAD..origin/main']);
  return {
    worktree,
    commit: git(worktree, ['rev-parse', 'HEAD']),
    dirty: dirty === null ? null : dirty !== '',
    behind: behind === null ? null : Number(behind),
  };
}

function run(cmd, args, opts, what) {
  const r = spawnSync(cmd, args, opts);
  if (r.error) throw new Error(`${what}: ${r.error.message}`);
  if (r.status !== 0) throw new Error(`${what}: exit ${r.status}${r.signal ? ` (${r.signal})` : ''}`);
}

function build(state, log) {
  const goflags = (process.env.GOFLAGS || '').split(/\s+/).filter(Boolean);
  if (!goflags.includes('-trimpath')) goflags.push('-trimpath');
  // CGO off and the osusergo tag: the daemon then takes its account and home
  // from the clean environment it is given, not from the system's user record.
  const env = { ...process.env, CGO_ENABLED: '0', GOFLAGS: goflags.join(' ') };
  const go = process.env.GO || 'go';
  mkdirSync(path.dirname(state.bin), { recursive: true, mode: 0o700 });
  for (const bin of [state.bin, state.seeder]) rmSync(bin, { force: true }); // a build that failed before left them
  log(`building seamlessd and demoseed from ${state.build.worktree}`);
  run(go, ['build', '-tags', 'osusergo', '-o', state.bin, './cmd/seamlessd'], { cwd: state.build.worktree, env, stdio: 'inherit' }, 'go build ./cmd/seamlessd');
  run(go, ['build', '-o', state.seeder, './cmd/demoseed'], { cwd: state.build.worktree, env, stdio: 'inherit' }, 'go build ./cmd/demoseed');
}

// seeded reads the record `seed` left under dir, for --from. Its data must
// never have been served: a daemon writes to what it serves, and a copy of a
// database in use is not a copy of its content.
function seeded(dir) {
  const from = readState(physical(dir));
  if (!from) throw new Refusal(`--from ${dir}: ${statePath(physical(dir))} does not exist: fill the root with \`seed\` first`);
  for (const inst of from.instances) {
    if (inst.pid || existsSync(path.join(inst.data, LOCK_NAME))) throw new Refusal(`--from ${dir}: instance ${inst.letter} was served there; copy from a root that only \`seed\` filled`);
    if (inst.seed && !existsSync(inst.data)) throw new Refusal(`--from ${dir}: instance ${inst.letter} was never seeded there`);
  }
  return from;
}

// copyTree copies a file or folder, sharing its blocks where the disk can.
const copyTree = (from, to) => cpSync(from, to, { recursive: true, errorOnExist: true, force: false, mode: constants.COPYFILE_FICLONE });

function seed(state, inst, log, from) {
  mkdirSync(inst.home, { recursive: true, mode: 0o700 });
  mkdirSync(inst.tmp, { recursive: true, mode: 0o700 });
  writeFileSync(inst.config, '', { mode: 0o600, flag: 'wx' });
  if (from && inst.seed) {
    const was = from.instances.find((i) => i.letter === inst.letter);
    copyTree(was.data, inst.data);
    copyTree(was.seedLog, inst.seedLog); // the page list reads its summary
    return;
  }
  if (!inst.seed) {
    mkdirSync(inst.data, { recursive: true, mode: 0o700 });
    return;
  }
  log(`seeding ${inst.letter} (${inst.what}): demoseed ${inst.seed.join(' ')}`);
  const out = openSync(inst.seedLog, 'wx', 0o600);
  try {
    const env = { PATH: '/usr/bin:/bin', HOME: inst.home, USER: 'owner', TMPDIR: inst.tmp };
    run(state.seeder, [...inst.seed, '-data', inst.data], { cwd: inst.home, env, stdio: ['ignore', out, out], timeout: 15 * 60 * 1000 }, `demoseed for ${inst.letter} (see ${inst.seedLog})`);
  } finally {
    closeSync(out);
  }
}

async function serve(state, inst, switches, log) {
  const out = openSync(inst.log, 'ax', 0o600);
  let child;
  try {
    child = spawn(state.bin, ['serve'], { cwd: inst.home, env: daemonEnv(inst, switches), detached: true, stdio: ['ignore', out, out] });
  } finally {
    closeSync(out);
  }
  let exited = null;
  child.once('exit', (code, signal) => {
    exited = signal || `exit ${code}`;
  });
  await new Promise((resolve, reject) => {
    child.once('spawn', resolve);
    child.once('error', reject);
  });
  child.unref();
  inst.pid = child.pid;
  inst.started_at = new Date().toISOString();
  writeState(state);

  const deadline = Date.now() + 90_000;
  for (;;) {
    if (exited) throw new Error(`instance ${inst.letter} stopped while starting (${exited}); see ${inst.log}`);
    try {
      const r = await fetch(`${inst.base}/healthz`, { signal: AbortSignal.timeout(2000) });
      if (r.ok) {
        const body = await r.json();
        if (body.status === 'ok' && ours(state, inst)) {
          inst.served = { version: body.version ?? null, commit: body.commit ?? null, distribution: body.distribution ?? null };
          writeState(state);
          log(`serving ${inst.letter} (${inst.what}) at ${inst.base}, pid ${inst.pid}`);
          return;
        }
      }
    } catch {
      // not listening yet
    }
    if (Date.now() > deadline) throw new Error(`instance ${inst.letter} did not answer ${inst.base}/healthz in 90 s; see ${inst.log}`);
    await sleep(250);
  }
}

// up builds, seeds and serves the four instances under opts.root and returns
// the record it wrote there. Every refusal comes before the first write.
// opts.from copies another root's binaries and data; opts.serve false stops
// after the seeding (the `seed` command).
export async function up(opts = {}) {
  const log = opts.log || console.log;
  const worktree = opts.worktree || WORKTREE;
  for (const dir of ['cmd/seamlessd', 'cmd/demoseed']) {
    if (!existsSync(path.join(worktree, dir))) throw new Refusal(`${worktree} has no ${dir}: run this from a Seamless worktree`);
  }
  const first = checkPort(opts.port ?? DEFAULT_PORT, '--port');
  const ports = INSTANCES.map((_, i) => checkPort(first + i, `the four ports start at --port ${first}: port`));
  const root = checkRoot(opts.root, { worktree, home: os.homedir() });
  if (existsSync(statePath(root))) {
    throw new Refusal(`${statePath(root)} exists: instances were already started under this root. Stop them with \`down\`, and give a new root for a new set`);
  }
  const from = opts.from ? seeded(opts.from) : null;
  const instances = INSTANCES.map((spec, i) => layout(root, spec, ports[i], `review-${randomBytes(18).toString('hex')}`));
  for (const inst of instances) checkDataDir(root, inst.data);
  const state = {
    version: 1,
    root,
    bin: path.join(root, 'bin', 'seamlessd'),
    seeder: path.join(root, 'bin', 'demoseed'),
    build: from ? from.build : buildInfo(worktree),
    created_at: new Date().toISOString(),
    instances,
  };
  // Everything else the run writes stays under the root too: a link planted
  // at one of these names would lead a write out of it.
  checkInside(root, written(state));
  for (const p of instances.flatMap((i) => [i.config, i.log, i.seedLog])) {
    if (p && existsSync(p)) throw new Refusal(`${p} exists: a root is used once. Give a new one`);
  }
  for (const port of opts.serve === false ? [] : ports) {
    if (!(await portFree(port))) throw new Refusal(`port ${port} is in use: give another --port (four in a row are needed)`);
  }
  const switches = featureSwitches(worktree);

  mkdirSync(root, { recursive: true, mode: 0o700 });
  if (state.build.behind) log(`note: this tree is ${state.build.behind} commits behind its origin/main ref; a review reads what is on origin (fetch, then build a worktree of origin/main)`);
  if (state.build.dirty) log('note: this tree has uncommitted changes; the record says so');
  if (from) for (const bin of ['bin', 'seeder']) copyTree(from[bin], state[bin]);
  else build(state, log);
  writeState(state);
  try {
    for (const inst of instances) seed(state, inst, log, from);
    if (opts.serve === false) return state;
    for (const inst of instances) await serve(state, inst, switches, log);
  } catch (err) {
    await down({ root, log });
    throw err;
  }
  return state;
}

// down stops the daemons `up` recorded under opts.root, each by its own process
// id and only while that id is still the daemon it started (see ours). It
// returns the record. A daemon that ignores the request for 20 s is killed.
export async function down(opts = {}) {
  const log = opts.log || console.log;
  if (!opts.root) throw new Refusal('a scratch root is required (--root DIR)');
  const root = physical(opts.root);
  const state = readState(root);
  if (!state) throw new Refusal(`${statePath(root)} does not exist: nothing was started under this root`);
  for (const inst of state.instances) {
    if (!inst.pid || inst.stopped_at) continue;
    if (!ours(state, inst)) {
      const now = processCommand(inst.pid);
      log(now ? `${inst.letter}: pid ${inst.pid} is no longer this root's daemon (${now.slice(0, 80)}): left alone` : `${inst.letter}: pid ${inst.pid} is already gone`);
      inst.stopped_at = new Date().toISOString();
      inst.stopped_how = now ? 'not ours' : 'gone';
      writeState(state);
      continue;
    }
    process.kill(inst.pid, 'SIGTERM');
    let how = 'SIGTERM';
    const deadline = Date.now() + 20_000;
    while (processCommand(inst.pid) === `${state.bin} serve`) {
      if (Date.now() > deadline) {
        process.kill(inst.pid, 'SIGKILL');
        how = 'SIGKILL after 20 s';
        await sleep(500);
        break;
      }
      await sleep(200);
    }
    inst.stopped_at = new Date().toISOString();
    inst.stopped_how = how;
    writeState(state);
    log(`stopped ${inst.letter}: pid ${inst.pid} (${how})`);
  }
  return state;
}

// running reports whether every recorded instance is still served by the
// daemon `up` started.
export function running(state) {
  return state.instances.every((inst) => !inst.stopped_at && ours(state, inst));
}

export function describe(state) {
  const lines = [`root      ${state.root}`, `build     ${state.build.commit ?? 'unknown commit'}${state.build.dirty ? ' + uncommitted changes' : ''} (${state.build.worktree})`];
  for (const inst of state.instances) {
    const live = !inst.stopped_at && ours(state, inst);
    lines.push(`${inst.letter}  ${inst.base}  ${live ? `pid ${inst.pid}` : 'stopped'.padEnd(9)}  ${inst.what}`);
  }
  lines.push(`keys      in ${statePath(state.root)} (shot.mjs reads them: --instances ${statePath(state.root)} --on A)`);
  return lines.join('\n');
}

async function main(argv) {
  const [command, ...rest] = argv;
  const { flags, rest: extra } = parseFlags(rest, { root: 'value', port: 'value', from: 'value' });
  if (extra.length) throw new Refusal(`unexpected argument ${extra[0]}`);
  if (flags.from !== undefined && command !== 'up') throw new Refusal(`${command} does not take --from`);
  switch (command) {
    case 'seed':
      if (flags.port !== undefined) throw new Refusal('seed takes --root only');
      await up({ root: flags.root, serve: false });
      return;
    case 'up': {
      const state = await up({ root: flags.root, port: flags.port, from: flags.from });
      console.log(describe(state));
      return;
    }
    case 'down':
      if (flags.port !== undefined) throw new Refusal('down takes --root only');
      await down({ root: flags.root });
      return;
    case 'status': {
      if (flags.port !== undefined) throw new Refusal('status takes --root only');
      if (!flags.root) throw new Refusal('a scratch root is required (--root DIR)');
      const state = readState(physical(flags.root));
      if (!state) throw new Refusal(`${statePath(physical(flags.root))} does not exist: nothing was started under this root`);
      console.log(describe(state));
      return;
    }
    default:
      throw new Refusal(`usage: instances.mjs up|seed|down|status --root DIR [--port N] [--from DIR]  (got ${command === undefined ? 'no command' : JSON.stringify(command)})`);
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main(process.argv.slice(2)).catch((err) => {
    console.error(`instances: ${err.message}`);
    process.exit(err instanceof Refusal ? 2 : 1);
  });
}
