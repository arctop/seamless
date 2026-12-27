// Tests of the console review's scripts. They start no browser and no daemon,
// build nothing, and write only under the system's temporary folder. Run them
// with explicit file arguments and a timeout:
//
//   node --test --test-timeout=120000 scripts/console-review/review.test.mjs
//
// They are not part of `make check`: the repository's gate runs no Node.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { chmodSync, existsSync, linkSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { after, test } from 'node:test';
import { fileURLToPath } from 'node:url';

import { LIVE_PORT, LOCK_NAME, Refusal, checkDataDir, checkInside, checkPort, checkRecord, checkRoot, checkTarget, physical } from './guard.mjs';
import { INSTANCES, WORKTREE, daemonEnv, down, featureSwitches, layout, parseFlags, readState, statePath, up, written } from './instances.mjs';
import { MODES, PAGES, fill, firstItem, jobFor } from './pages.mjs';
import { address, checkJob, chromeArgs, parseArgs, resolveChrome, target } from './shot.mjs';
import { judge, sweepFiles } from './sweep.mjs';

const HERE = path.dirname(fileURLToPath(import.meta.url));
const made = [];
function scratch() {
  const dir = realpathSync(mkdtempSync(path.join(os.tmpdir(), 'console-review-test-')));
  made.push(dir);
  return dir;
}
after(() => {
  for (const dir of made) rmSync(dir, { recursive: true, force: true });
});

const refuses = (fn, pattern) => assert.throws(fn, (err) => err instanceof Refusal && pattern.test(err.message), `expected a refusal matching ${pattern}`);

// ---- guard.mjs

test('the live port is refused, as a number, a string and inside a URL', () => {
  assert.equal(LIVE_PORT, 8081);
  refuses(() => checkPort(8081), /8081 is refused/);
  refuses(() => checkPort('8081'), /8081 is refused/);
  for (const url of ['http://127.0.0.1:8081/console/', 'http://localhost:8081', 'http://[::1]:8081/console/plans']) {
    refuses(() => checkTarget(url), /8081 is refused/);
  }
  assert.equal(checkPort('8093'), 8093);
  assert.equal(checkTarget('http://127.0.0.1:8093/console/').port, '8093');
});

test('a port that is not a port is refused, never defaulted', () => {
  for (const bad of ['', 'abc', '80.5', '-1', '80', '70000', '8093x']) refuses(() => checkPort(bad), /not a port number|outside 1024-65535/);
});

test('only this computer is opened, and never the event stream', () => {
  refuses(() => checkTarget('http://example.com/console/'), /only throwaway instances on this computer/);
  refuses(() => checkTarget('http://192.168.1.20:8093/console/'), /only throwaway instances on this computer/);
  refuses(() => checkTarget('ftp://127.0.0.1/x'), /only http, https and file/);
  refuses(() => checkTarget('not a url'), /is not a URL/);
  refuses(() => checkTarget('http://127.0.0.1:8093/console/events'), /never ends/);
  assert.equal(checkTarget('file:///tmp/saved.html').protocol, 'file:');
  assert.equal(checkTarget('http://127.0.0.1:8093/console/events/01ABC').pathname, '/console/events/01ABC');
});

test('a scratch root is refused when it is no folder of its own', () => {
  const base = scratch();
  refuses(() => checkRoot(''), /scratch root is required/);
  refuses(() => checkRoot('/'), /file system's root/);
  refuses(() => checkRoot(base, { home: base }), /home folder/);
  const repo = path.join(base, 'repo');
  mkdirSync(path.join(repo, 'scripts'), { recursive: true });
  refuses(() => checkRoot(path.join(repo, 'tmp', 'review'), { worktree: repo }), /inside the repository/);
  refuses(() => checkRoot(repo, { worktree: repo }), /inside the repository/);

  const live = path.join(base, 'live');
  mkdirSync(live);
  writeFileSync(path.join(live, 'seam.db'), '');
  refuses(() => checkRoot(live), /at or below a Seamless data dir/);
  refuses(() => checkRoot(path.join(live, 'review')), /at or below a Seamless data dir/);
  const served = path.join(base, 'served');
  mkdirSync(served);
  writeFileSync(path.join(served, LOCK_NAME), '123\n');
  refuses(() => checkRoot(path.join(served, 'a', 'b')), /at or below a Seamless data dir/);

  const fresh = path.join(base, 'fresh');
  assert.equal(checkRoot(fresh, { worktree: repo, home: os.homedir() }), fresh);
  assert.equal(existsSync(fresh), false, 'checkRoot creates nothing');
});

test('a data dir outside the scratch root is refused, a link out of it included', () => {
  const base = scratch();
  const root = path.join(base, 'root');
  const elsewhere = path.join(base, 'elsewhere');
  mkdirSync(root);
  mkdirSync(path.join(elsewhere, '.seamless'), { recursive: true });
  refuses(() => checkDataDir(root, path.join(elsewhere, '.seamless')), /outside the scratch root/);
  refuses(() => checkDataDir(root, path.join(root, '..', 'elsewhere', '.seamless')), /outside the scratch root/);
  refuses(() => checkDataDir(root, root), /outside the scratch root/);
  // <root>/a-home is a link to a folder outside the root: the data dir below it is outside too.
  symlinkSync(elsewhere, path.join(root, 'a-home'));
  refuses(() => checkDataDir(root, path.join(root, 'a-home', '.seamless')), /outside the scratch root/);
  assert.equal(physical(path.join(root, 'a-home', '.seamless')), path.join(elsewhere, '.seamless'));
});

test("a data dir that holds a daemon's lock is refused, and so is one that holds anything", () => {
  const root = path.join(scratch(), 'root');
  const data = path.join(root, 'a-home', '.seamless');
  assert.equal(checkDataDir(root, data), data, 'a data dir that does not exist yet passes');
  mkdirSync(data, { recursive: true });
  assert.equal(checkDataDir(root, data), data, 'an empty data dir passes');
  writeFileSync(path.join(data, LOCK_NAME), '4242\n');
  refuses(() => checkDataDir(root, data), /holds a daemon's lock/);
  rmSync(path.join(data, LOCK_NAME));
  writeFileSync(path.join(data, 'seam.db'), '');
  refuses(() => checkDataDir(root, data), /is not empty/);
  rmSync(path.join(data, 'seam.db'));
  writeFileSync(path.join(root, 'a-home', LOCK_NAME), '4242\n');
  refuses(() => checkDataDir(root, data), /holds a daemon's lock/);
});

test('a path is followed the way the kernel follows it, a link that leads to nothing included', () => {
  const base = scratch();
  const root = path.join(base, 'root');
  mkdirSync(path.join(root, 'in'), { recursive: true });
  const link = (to, name) => {
    symlinkSync(to, path.join(root, name));
    return path.join(root, name);
  };
  assert.equal(physical(path.join(root, 'new', 'file')), path.join(root, 'new', 'file'));
  assert.equal(physical(link(path.join(base, 'not-there.yaml'), 'dangling')), path.join(base, 'not-there.yaml'));
  assert.equal(physical(link('../not-there', 'relative')), path.join(base, 'not-there'));
  assert.equal(physical(path.join(link('dangling', 'chain'), 'below')), path.join(base, 'not-there.yaml', 'below'));
  assert.equal(physical(path.join(link('in', 'inner'), 'x')), path.join(root, 'in', 'x'));
  link('loop-b', 'loop-a');
  refuses(() => physical(link('loop-a', 'loop-b')), /more than 40 links/);

  assert.doesNotThrow(() => checkInside(root, [path.join(root, 'a'), path.join(root, 'inner', 'x')]));
  for (const out of [root, base, path.join(root, '..', 'x'), path.join(root, 'dangling'), path.join(root, 'relative', 'x')]) {
    refuses(() => checkInside(root, [path.join(root, 'a'), out]), /outside the scratch root/);
  }
});

test('a record is read only as the one of its own root', () => {
  const root = path.join(scratch(), 'root');
  mkdirSync(root);
  const record = (over = {}, inst = {}) => ({ root, bin: path.join(root, 'bin', 'seamlessd'), instances: [{ letter: 'A', base: 'http://127.0.0.1:8093', data: path.join(root, 'a-home', '.seamless'), ...inst }], ...over });
  assert.deepEqual(checkRecord(root, record()), record());
  refuses(() => checkRecord(root, {}), /is not one instances\.mjs wrote/);
  refuses(() => checkRecord(root, record({ root: '/elsewhere' })), /names another root \(\/elsewhere\)/);
  refuses(() => checkRecord(root, record({ bin: '/usr/local/bin/seamlessd' })), /outside the scratch root/);
  refuses(() => checkRecord(root, record({}, { data: path.join(os.homedir(), '.seamless') })), /outside the scratch root/);
  refuses(() => checkRecord(root, record({}, { data: undefined })), /outside the scratch root/);
  refuses(() => checkRecord(root, record({}, { seedLog: '/etc/hosts' })), /outside the scratch root/);
  refuses(() => checkRecord(root, record({}, { base: 'http://127.0.0.1:8081' })), /8081 is refused/);
  refuses(() => checkRecord(root, record({}, { base: 'http://192.168.1.20:8093' })), /only throwaway instances on this computer/);
  // What down, status and a sweep of a used root read goes through it.
  writeFileSync(path.join(root, 'instances.json'), JSON.stringify(record({ root: '/elsewhere' })));
  refuses(() => readState(root), /names another root/);
  for (const [script, args] of [['instances.mjs', ['down']], ['instances.mjs', ['status']], ['sweep.mjs', ['--chrome', process.execPath]]]) {
    const r = spawnSync(process.execPath, [path.join(HERE, script), ...args, '--root', root], { encoding: 'utf8', timeout: 60_000 });
    assert.equal(r.status, 2, r.stderr);
    assert.match(r.stderr, /names another root/);
  }
});

// ---- instances.mjs

test('a mistyped flag is refused', () => {
  const spec = { root: 'value', keep: 'bool' };
  assert.deepEqual(parseFlags(['--root', '/x', '--keep'], spec), { flags: { root: '/x', keep: true }, rest: [] });
  refuses(() => parseFlags(['--rooot', '/x'], spec), /unknown flag --rooot/);
  refuses(() => parseFlags(['--root'], spec), /--root needs a value/);
  refuses(() => parseFlags(['--root', '--keep'], spec), /--root needs a value/);
});

test("a daemon's environment is exactly the instance's own", () => {
  process.env.SEAMLESS_CONSOLE_REVIEW_TEST_LEAK = 'leak';
  const [a, , b] = INSTANCES;
  const full = daemonEnv(layout('/r', a, 8093, 'key-a'), ['SEAMLESS_FEATURES_DIARY', 'SEAMLESS_FEATURES_RESEARCH']);
  assert.deepEqual(full, {
    PATH: '/usr/bin:/bin',
    HOME: '/r/a-home',
    USER: 'owner',
    TMPDIR: '/r/tmp-a',
    SEAMLESS_CONFIG: '/r/a.yaml',
    SEAMLESS_DATA_DIR: '/r/a-home/.seamless',
    SEAMLESS_ADDR: '127.0.0.1:8093',
    SEAMLESS_MCP_API_KEY: 'key-a',
    SEAMLESS_UPDATE_CHECK: 'false',
    SEAMLESS_BACKUP_AUTO: 'false',
    SEAMLESS_CONSOLE_LEVEL: 'advanced',
    SEAMLESS_FEATURES_DIARY: '1',
    SEAMLESS_FEATURES_RESEARCH: '1',
  });
  const plain = daemonEnv(layout('/r', b, 8095, 'key-b'), ['SEAMLESS_FEATURES_DIARY']);
  assert.deepEqual(Object.keys(plain).sort(), ['HOME', 'PATH', 'SEAMLESS_ADDR', 'SEAMLESS_BACKUP_AUTO', 'SEAMLESS_CONFIG', 'SEAMLESS_DATA_DIR', 'SEAMLESS_MCP_API_KEY', 'SEAMLESS_UPDATE_CHECK', 'TMPDIR', 'USER']);
  delete process.env.SEAMLESS_CONSOLE_REVIEW_TEST_LEAK;
});

test('the instances are A, D, B and E, and only the defaults ones leave the features off', () => {
  assert.deepEqual(INSTANCES.map((i) => i.letter), ['A', 'D', 'B', 'E']);
  assert.deepEqual(INSTANCES.filter((i) => i.full).map((i) => i.letter), ['A', 'D']);
  assert.equal(INSTANCES.find((i) => i.letter === 'E').seed, null);
});

test('the feature switches come from the config code, and none found is an error', () => {
  const tree = scratch();
  mkdirSync(path.join(tree, 'internal', 'config'), { recursive: true });
  const file = path.join(tree, 'internal', 'config', 'config.go');
  writeFileSync(file, [
    'var RetiredFeatureEnv = []string{"SEAMLESS_FEATURES_OLD"}',
    'if err := envBool("SEAMLESS_FEATURES_ZETA", &c.Features.Zeta); err != nil {',
    'if err := envBool("SEAMLESS_FEATURES_ALPHA", &c.Features.Alpha); err != nil {',
    'if err := envBool("SEAMLESS_UPDATE_CHECK", &c.Update.Check); err != nil {',
  ].join('\n'));
  assert.deepEqual(featureSwitches(tree), ['SEAMLESS_FEATURES_ALPHA', 'SEAMLESS_FEATURES_ZETA']);
  writeFileSync(file, 'package config\n');
  assert.throws(() => featureSwitches(tree), /names no SEAMLESS_FEATURES_\* switch/);
  // This worktree's own config code still has the shape the pattern reads.
  const real = featureSwitches(WORKTREE);
  assert.ok(real.length > 0);
  for (const name of real) assert.match(name, /^SEAMLESS_FEATURES_[A-Z0-9_]+$/);
});

// up's refusals, through the command line. GO names a program that does not
// exist, so a refusal that failed to fire would stop at the build, never at a
// served daemon.
function runUp(root, port) {
  return spawnSync(process.execPath, [path.join(HERE, 'instances.mjs'), 'up', '--root', root, '--port', String(port)], {
    encoding: 'utf8',
    env: { ...process.env, GO: path.join(os.tmpdir(), 'no-such-go-for-console-review-test') },
    timeout: 60_000,
  });
}

test('up refuses port 8081 anywhere in its four ports, before it writes anything', () => {
  for (const first of [8081, 8080, 8079, 8078]) {
    const root = path.join(scratch(), 'root');
    const r = runUp(root, first);
    assert.equal(r.status, 2, r.stderr);
    assert.match(r.stderr, /8081 is refused/);
    assert.equal(existsSync(root), false, 'the root was not even created');
  }
});

test("up refuses a data dir that holds a daemon's lock", () => {
  const root = path.join(scratch(), 'root');
  const data = path.join(root, 'd-home', '.seamless');
  mkdirSync(data, { recursive: true });
  writeFileSync(path.join(data, LOCK_NAME), '4242\n');
  const r = runUp(root, 18093);
  assert.equal(r.status, 2, r.stderr);
  assert.match(r.stderr, /d-home\/\.seamless holds a daemon's lock/);
  assert.equal(existsSync(path.join(root, 'bin')), false, 'nothing was built');
  assert.equal(existsSync(path.join(root, 'instances.json')), false, 'nothing was recorded');
  assert.equal(readFileSync(path.join(data, LOCK_NAME), 'utf8'), '4242\n', 'the lock was left as it was');
});

test('up refuses a data dir that resolves outside the scratch root', () => {
  const base = scratch();
  const root = path.join(base, 'root');
  const elsewhere = path.join(base, 'elsewhere');
  mkdirSync(root);
  mkdirSync(elsewhere);
  symlinkSync(elsewhere, path.join(root, 'b-home'));
  const r = runUp(root, 18093);
  assert.equal(r.status, 2, r.stderr);
  assert.match(r.stderr, /b-home\/\.seamless resolves to .*elsewhere\/\.seamless, outside the scratch root/);
  assert.deepEqual(readdirNames(elsewhere), [], 'nothing was written outside the root');
  assert.equal(existsSync(path.join(root, 'bin')), false, 'nothing was built');
});

test('up refuses a link at any path it writes, and a file that is there already', () => {
  const key = 'k';
  const names = written({ root: '/r', bin: '/r/bin/seamlessd', seeder: '/r/bin/demoseed', instances: INSTANCES.map((spec, i) => layout('/r', spec, 18093 + i, key)) }).map((p) => path.relative('/r', p));
  for (const name of ['bin/demoseed', 'instances.json.tmp', 'a-home', 'tmp-d', 'b.yaml', 'e.log', 'seed-a.txt', 'seed-d.txt', 'seed-b.txt']) assert.ok(names.includes(name), `${name} is checked`);
  const outside = path.join(scratch(), 'not-there');
  const victim = path.join(scratch(), 'victim.txt');
  writeFileSync(victim, 'precious');
  for (const [name, to] of [['a.yaml', outside], ['seed-a.txt', victim], ['instances.json.tmp', victim], ['bin', path.dirname(victim)], ['e.log', outside]]) {
    const root = path.join(scratch(), 'root');
    mkdirSync(root);
    symlinkSync(to, path.join(root, name));
    const r = runUp(root, 18093);
    assert.equal(r.status, 2, r.stderr);
    assert.match(r.stderr, /outside the scratch root/, name);
  }
  // A second name of a file outside is no link to follow: a file up would make is never there before it.
  const root = path.join(path.dirname(victim), 'root');
  mkdirSync(root);
  linkSync(victim, path.join(root, 'seed-b.txt'));
  const r = runUp(root, 18093);
  assert.equal(r.status, 2, r.stderr);
  assert.match(r.stderr, /seed-b\.txt exists: a root is used once/);
  assert.equal(readFileSync(victim, 'utf8'), 'precious');
  assert.equal(existsSync(outside), false, 'nothing was made outside the root');
});

function readdirNames(dir) {
  return spawnSync('ls', ['-A', dir], { encoding: 'utf8' }).stdout.split('\n').filter(Boolean);
}

test('up refuses a data dir that is not empty, a root it already used, and a root inside the repository', () => {
  const root = path.join(scratch(), 'root');
  mkdirSync(path.join(root, 'a-home', '.seamless', 'memory'), { recursive: true });
  let r = runUp(root, 18093);
  assert.equal(r.status, 2, r.stderr);
  assert.match(r.stderr, /a-home\/\.seamless is not empty/);

  const used = path.join(scratch(), 'root');
  mkdirSync(used);
  writeFileSync(path.join(used, 'instances.json'), '{}');
  r = runUp(used, 18093);
  assert.equal(r.status, 2, r.stderr);
  assert.match(r.stderr, /instances were already started under this root/);

  const inRepo = path.join(WORKTREE, 'tmp', 'console-review-test-root');
  r = runUp(inRepo, 18093);
  assert.equal(r.status, 2, r.stderr);
  assert.match(r.stderr, /inside the repository/);
  assert.equal(existsSync(inRepo), false);
});

test('up copies only from a root that was seeded and never served', async () => {
  const from = scratch();
  const root = path.join(scratch(), 'set');
  await assert.rejects(up({ root, from, port: 18093 }), (err) => err instanceof Refusal && /fill the root with `seed` first/.test(err.message));
  const instances = INSTANCES.map((spec, i) => layout(from, spec, 18093 + i, 'review-key'));
  const record = { version: 1, root: from, bin: path.join(from, 'bin', 'seamlessd'), seeder: path.join(from, 'bin', 'demoseed'), build: { worktree: WORKTREE }, created_at: 'then', instances };
  writeFileSync(statePath(from), JSON.stringify(record));
  await assert.rejects(up({ root, from, port: 18093 }), (err) => err instanceof Refusal && /was never seeded there/.test(err.message));
  for (const inst of instances) mkdirSync(inst.data, { recursive: true });
  writeFileSync(path.join(instances[0].data, LOCK_NAME), '1');
  await assert.rejects(up({ root, from, port: 18093 }), (err) => err instanceof Refusal && /instance A was served there/.test(err.message));
  assert.equal(existsSync(root), false, 'nothing was written');
});

test('down signals no process that is not the daemon it started', async () => {
  const root = path.join(scratch(), 'root');
  const data = path.join(root, 'a-home', '.seamless');
  mkdirSync(data, { recursive: true });
  // The record names this test's own process and a process id nothing has.
  writeFileSync(path.join(data, LOCK_NAME), `${process.pid}\n`);
  const state = {
    version: 1,
    root,
    bin: path.join(root, 'bin', 'seamlessd'),
    instances: [
      { letter: 'A', pid: process.pid, data, stopped_at: null },
      { letter: 'D', pid: 99999999, data: path.join(root, 'd-home', '.seamless'), stopped_at: null },
    ],
  };
  writeFileSync(path.join(root, 'instances.json'), JSON.stringify(state));
  const lines = [];
  await down({ root, log: (l) => lines.push(l) });
  assert.match(lines[0], new RegExp(`^A: pid ${process.pid} is no longer this root's daemon .*left alone$`));
  assert.equal(lines[1], 'D: pid 99999999 is already gone');
  const now = readState(root);
  assert.deepEqual(now.instances.map((i) => i.stopped_how), ['not ours', 'gone']);
  await assert.rejects(down({ root: path.join(root, 'nothing-here') }), /nothing was started under this root/);
});

// ---- pages.mjs

test('the sweep is 68 pages on the four instances', () => {
  assert.equal(PAGES.length, 68);
  assert.equal(new Set(PAGES.map((p) => p.name)).size, 68, 'names are unique');
  const letters = INSTANCES.map((i) => i.letter);
  for (const p of PAGES) {
    assert.match(p.name, /^[a-z0-9-]+$/);
    assert.ok(letters.includes(p.on), `${p.name} is on a known instance`);
    assert.ok(p.url.startsWith('/console/'), `${p.name} is a console path`);
    assert.doesNotThrow(() => checkTarget('http://127.0.0.1:8093' + p.url.replace(/\{\w+\}/, 'x')));
    assert.equal(/\{(id|day)\}/.test(p.url), !!p.find, `${p.name}: a placeholder and a find rule go together`);
    if (p.find) assert.equal(Object.keys(p.find).length, 1);
  }
  assert.deepEqual(Object.fromEntries(letters.map((l) => [l, PAGES.filter((p) => p.on === l).length])), { A: 57, D: 2, B: 5, E: 4 });
  assert.equal(PAGES.find((p) => p.name === 'notfound').expect, 404);
  assert.equal(PAGES.find((p) => p.name === 'login').noauth, true);
});

test('every page in every mode is a job shot.mjs accepts, with files of its own', () => {
  const files = new Set();
  let jobs = 0;
  for (const mode of Object.keys(MODES)) {
    for (const p of PAGES) {
      const job = jobFor(p, p.url.replace(/\{\w+\}/, 'x'), mode, '/out', { fonts: 'local', wait: 0 });
      assert.doesNotThrow(() => checkJob(job, p.name));
      for (const f of [job.out, job.full, job.metrics, job.text]) files.add(f);
      jobs++;
    }
  }
  assert.equal(jobs, 204);
  assert.equal(files.size, 204 * 4);
  assert.deepEqual(Object.keys(MODES), ['dark', 'light', 'phone']);
  assert.equal(jobFor(PAGES[0], '/console/', 'phone', '/out').mobile, true);
  assert.equal(jobFor(PAGES[0], '/console/', 'light', '/out').theme, 'light');
  assert.equal(jobFor(PAGES[0], '/console/', 'dark', '/out').out, '/out/dark/home.png');
});

test('an id comes from the first item a list links to, of the page\'s own kind', () => {
  const html = '<a href="/console/sessions/01MAQDZF359VK6RH3BKDA937KT">s</a> <a href="/console/tasks/01MA2W2055Q234P3FYZBXR5ZXB?from=list">t</a> <a href="/console/tasks/01MADT81X5WNPYQNPVEJWA5HEQ">u</a>';
  assert.equal(firstItem('/console/tasks/{id}', html), '01MA2W2055Q234P3FYZBXR5ZXB');
  assert.equal(firstItem('/console/sessions/{id}', html), '01MAQDZF359VK6RH3BKDA937KT');
  assert.equal(firstItem('/console/notes/{id}', html), '');
  assert.equal(firstItem('/console/tasks/{id}', '<a href="/console/tasks/new">'), '');
  assert.equal(fill({ url: '/console/tasks/{id}' }, '01X'), '/console/tasks/01X');
  assert.equal(fill({ url: '/console/diary?day={day}' }, '2026-12-22'), '/console/diary?day=2026-12-22');
});

test('the seed patterns read the summaries demoseed prints', () => {
  const scale = ['measure (paths under the console, any port):', '  memory page    /console/memories/01MAQEGTP8T6M0N06EHDV2SGVP', '  note page      /console/notes/01M9D6XER0VB2NQGQ9VZQ7WST7', '  memories list  /console/memories'].join('\n');
  const diary = ['  day            back  role            sessions  ledger rows', '  Wed 2026-12-23    2  workday                3           18', '  Tue 2026-12-22    3  seven-agents           6           39', '  Mon 2026-12-21    4  workday                3           18'].join('\n');
  const find = (name) => PAGES.find((p) => p.name === name).find.seed;
  assert.equal(find('memory').exec(scale)[1], '01MAQEGTP8T6M0N06EHDV2SGVP');
  assert.equal(find('note').exec(scale)[1], '01M9D6XER0VB2NQGQ9VZQ7WST7');
  assert.equal(find('diary-fixture').exec(diary)[1], '2026-12-22');
  assert.equal(find('diary-fixture').exec(scale), null);
});

// ---- shot.mjs

test('the tool refuses an option it does not know', () => {
  assert.deepEqual(parseArgs(['--url', '/console/', '--mobile', '--chrome', '/x', '--theme', 'light']), { run: { chrome: '/x' }, job: { url: '/console/', mobile: true, theme: 'light' } });
  refuses(() => parseArgs(['--url', '/console/', '--them', 'light']), /unknown option --them/);
  refuses(() => parseArgs(['--url']), /--url needs a value/);
  refuses(() => parseArgs(['/console/']), /unexpected argument/);
  refuses(() => checkJob({ url: '/console/', theme: 'sepia' }), /invalid theme "sepia": valid values are dark, light/);
  refuses(() => checkJob({ url: '/console/', fonts: 'remote' }), /invalid fonts "remote": valid values are raw, local, block/);
  refuses(() => checkJob({ url: '/console/', wait: 'soon' }), /wait "soon" is not a number/);
  refuses(() => checkJob({ url: '/console/', steps: '[{"clik":"a"}]' }), /is none of click, hover/);
  refuses(() => checkJob({ url: '/console/', steps: '{' }), /steps is not JSON/);
  refuses(() => checkJob({ url: '/console/', zoom: 'x' }), /unknown option "zoom"/);
  refuses(() => checkJob({ theme: 'dark' }), /url is required/);
  assert.deepEqual(checkJob({ url: '/console/', w: '800', steps: '[{"click":"a"},{"wait":5}]', noauth: true }), { url: '/console/', w: 800, steps: [{ click: 'a' }, { wait: 5 }], noauth: true });
});

test('a job opens an instance of the record or one named by hand, never the live port', () => {
  const record = { instances: [{ letter: 'A', base: 'http://127.0.0.1:8093', key: 'ka' }, { letter: 'D', base: 'http://127.0.0.1:8094', key: 'kd' }] };
  assert.deepEqual(address({ url: '/console/' }, record), { base: 'http://127.0.0.1:8093', key: 'ka' });
  assert.deepEqual(address({ url: '/console/diary', on: 'D' }, record), { base: 'http://127.0.0.1:8094', key: 'kd' });
  assert.deepEqual(address({ url: '/console/', base: 'http://localhost:8095/', key: 'k' }, null), { base: 'http://localhost:8095', key: 'k' });
  assert.deepEqual(address({ url: 'file:///tmp/page.html' }, null), { base: '', key: '' });
  refuses(() => address({ url: '/console/', on: 'Z' }, record), /no instance "Z": valid values are A, D/);
  refuses(() => address({ url: '/console/' }, null), /no instance to open/);
  refuses(() => address({ url: '/console/', base: 'http://127.0.0.1:8095' }, null), /no --key/);
  refuses(() => address({ url: '/console/', base: 'http://127.0.0.1:8081', key: 'k' }, null), /8081 is refused/);
  refuses(() => address({ url: '/console/', base: 'http://console.example.com', key: 'k' }, null), /only throwaway instances on this computer/);
  refuses(() => address({ url: '/console/', base: 'http://127.0.0.1:8095', key: 'k', on: 'A' }, record), /--on or --base, not both/);
  assert.equal(target('http://127.0.0.1:8093', '/console/plans'), 'http://127.0.0.1:8093/console/plans');
  refuses(() => target('http://127.0.0.1:8093', '/console/events'), /never ends/);
  refuses(() => target('http://127.0.0.1:8093', 'http://127.0.0.1:8081/console/'), /8081 is refused/);
});

test('the browser is the one named, then a headless shell on PATH, and never a guess', () => {
  const dir = scratch();
  const shell = path.join(dir, 'chrome-headless-shell');
  writeFileSync(shell, '#!/bin/sh\n');
  chmodSync(shell, 0o755);
  const other = path.join(dir, 'some-browser');
  writeFileSync(other, '#!/bin/sh\n');
  chmodSync(other, 0o755);
  const plain = path.join(dir, 'not-executable');
  writeFileSync(plain, '');

  assert.equal(resolveChrome(other, { PATH: dir }), other, 'the binary given wins');
  assert.equal(resolveChrome('', { SEAMLESS_REVIEW_CHROME: other, PATH: dir }), other, 'then the environment');
  assert.equal(resolveChrome('', { PATH: `/nonexistent${path.delimiter}${dir}` }), shell, 'then a headless shell on PATH');
  refuses(() => resolveChrome(plain, {}), /is not an executable file/);
  refuses(() => resolveChrome(path.join(dir, 'missing'), {}), /is not an executable file/);
  // With nothing named and no headless shell on PATH there is no further
  // search: no installed desktop browser is ever picked.
  refuses(() => resolveChrome('', { PATH: '/usr/bin:/bin' }), /no browser to drive[\s\S]*--chrome/);
  refuses(() => resolveChrome('', {}), /no browser to drive/);
});

test('only a full browser is asked for its headless mode', () => {
  assert.equal(chromeArgs('/x/chrome-headless-shell', '/p').includes('--headless=new'), false);
  assert.equal(chromeArgs('/x/chromium', '/p').includes('--headless=new'), true);
  for (const bin of ['/x/chrome-headless-shell', '/x/chromium']) {
    const args = chromeArgs(bin, '/p');
    assert.ok(args.includes('--user-data-dir=/p'));
    assert.equal(args.at(-1), 'about:blank');
  }
});

test('the browser is driven over a pipe, with no debugging port, and has no address for the live port', () => {
  for (const bin of ['/x/chrome-headless-shell', '/x/chromium']) {
    const args = chromeArgs(bin, '/p');
    assert.ok(args.includes('--remote-debugging-pipe'));
    assert.equal(args.some((a) => a.startsWith('--remote-debugging-port')), false, 'any process could attach to a port');
    assert.ok(args.includes('--host-resolver-rules=MAP *:8081 ~NOTFOUND'));
  }
});

// A stand-in for the browser: it speaks the protocol on descriptors 3 and 4 as
// a browser does, a capture in many pieces, and says where each page led.
function standIn(dir, leads) {
  const file = path.join(dir, 'chrome-headless-shell');
  writeFileSync(file, `#!${process.execPath}
const fs = require('node:fs');
const out = fs.createWriteStream(null, { fd: 4 });
const say = (m) => out.write(JSON.stringify(m) + '\\0');
const log = (line) => fs.appendFileSync(${JSON.stringify(path.join(dir, 'log'))}, line + '\\n');
const leads = ${JSON.stringify(leads)};
const results = { 'Target.createTarget': { targetId: 't' }, 'Target.attachToTarget': { sessionId: 's' }, 'Page.getFrameTree': { frameTree: { frame: { id: 'f' } } },
  'Runtime.evaluate': { result: { value: 'x'.repeat(3000000) + '\u00e9' } } };
let waiting = null;
const loaded = (id) => { say({ id, result: {} }); say({ method: 'Page.loadEventFired', sessionId: 's', params: {} }); };
let text = '';
fs.createReadStream(null, { fd: 3, encoding: 'utf8' }).on('data', (chunk) => {
  text += chunk;
  for (let end; (end = text.indexOf('\\0')) >= 0; text = text.slice(end + 1)) {
    const m = JSON.parse(text.slice(0, end));
    if (m.method === 'Browser.close') process.exit(0);
    if (m.method === 'Page.navigate') {
      log('navigate ' + m.params.url);
      waiting = m.id;
      say({ method: 'Fetch.requestPaused', sessionId: 's', params: { requestId: 'r', resourceType: 'Document', request: { url: leads || m.params.url } } });
      continue;
    }
    if (m.method.startsWith('Fetch.') && m.method !== 'Fetch.enable') {
      log(m.method);
      if (m.method === 'Fetch.failRequest') say({ id: waiting, result: { errorText: 'net::ERR_BLOCKED_BY_CLIENT' } });
      else loaded(waiting);
    }
    say({ id: m.id, result: results[m.method] || {} });
  }
}).on('end', () => process.exit(0));
`);
  chmodSync(file, 0o755);
  return file;
}
function shoot(leads) {
  const dir = scratch();
  const text = path.join(dir, 'page.txt');
  const r = spawnSync(process.execPath, [path.join(HERE, 'shot.mjs'), '--chrome', standIn(dir, leads), '--base', 'http://127.0.0.1:8093', '--key', 'k', '--url', '/console/', '--wait', '0', '--text', text], { encoding: 'utf8', timeout: 60_000 });
  return { ...r, log: readFileSync(path.join(dir, 'log'), 'utf8').trim().split('\n'), text: existsSync(text) ? readFileSync(text, 'utf8') : null };
}

test('the tool and the browser talk over the pipe, a long answer in pieces included', () => {
  const r = shoot('');
  assert.equal(r.status, 0, r.stdout + r.stderr);
  assert.deepEqual(r.log, ['navigate http://127.0.0.1:8093/console/', 'Fetch.continueRequest']);
  assert.equal(r.text.length, 3000001);
  assert.equal(r.text.at(-1), '\u00e9', 'a letter of two bytes, whole');
});

test('a page that leads outside the rules is stopped before it is asked for, and the job fails', () => {
  for (const [leads, words] of [
    ['http://127.0.0.1:8081/console/', /FAILED \/console\/: the page led to .*8081 is refused/],
    ['http://example.com/', /FAILED \/console\/: the page led to .*only throwaway instances on this computer/],
    ['http://127.0.0.1:8093/console/events', /FAILED \/console\/: the page led to .*never ends/],
  ]) {
    const r = shoot(leads);
    assert.equal(r.status, 1, r.stdout + r.stderr);
    assert.match(r.stdout, words);
    assert.deepEqual(r.log.slice(1), ['Fetch.failRequest']);
    assert.equal(r.text, null, 'nothing was captured');
  }
});

test('a browser that does not start is said to be the reason', () => {
  const dir = scratch();
  const file = path.join(dir, 'chrome-headless-shell');
  writeFileSync(file, '#!/bin/sh\nexit 3\n');
  chmodSync(file, 0o755);
  const r = spawnSync(process.execPath, [path.join(HERE, 'shot.mjs'), '--chrome', file, '--base', 'http://127.0.0.1:8093', '--key', 'k', '--url', '/console/'], { encoding: 'utf8', timeout: 60_000 });
  assert.equal(r.status, 1, r.stdout + r.stderr);
  assert.match(r.stderr, /the browser did not start .*chrome-headless-shell.*: the browser ended \(exit 3\)/);
});

// ---- sweep.mjs

test('every file a sweep writes is held inside its root', () => {
  const root = path.join(scratch(), 'root');
  const dir = path.join(root, 'sweep');
  const files = sweepFiles(dir, ['dark', 'phone'], PAGES.slice(0, 2));
  for (const mode of ['dark', 'phone']) {
    for (const p of PAGES.slice(0, 2)) {
      const job = jobFor(p, p.url, mode, dir);
      for (const f of [job.out, job.full, job.metrics, job.text]) assert.ok(files.includes(f), f);
    }
    for (const f of [`jobs-${mode}.json`, `report-${mode}.json`, `log-${mode}.txt`, `result-${mode}.json`]) assert.ok(files.includes(path.join(dir, f)), f);
  }
  for (const f of ['pages.json', 'summary.json', 'summary.txt', 'jobs-probe.json', 'report-probe.json', 'log-probe.txt', path.join('probe', 'dark', `${PAGES[0].name}.png`)]) assert.ok(files.includes(path.join(dir, f)), f);
  assert.doesNotThrow(() => checkInside(root, files));
  mkdirSync(dir, { recursive: true });
  symlinkSync(path.join(root, '..', 'not-there'), path.join(dir, 'phone'));
  refuses(() => checkInside(root, files), /sweep\/phone\/.* outside the scratch root/);
});

test('a capture is judged by its status, its load and its files', () => {
  const dir = scratch();
  const job = { out: path.join(dir, 'p.png'), full: path.join(dir, 'p-full.png'), metrics: path.join(dir, 'p.json'), text: path.join(dir, 'p.txt') };
  for (const f of Object.values(job)) writeFileSync(f, 'x');
  const page = { name: 'p' };
  assert.equal(judge(page, job, { ok: true, status: 200 }), '');
  assert.equal(judge(page, job, undefined), 'no entry in the report');
  assert.equal(judge(page, job, { ok: false, error: 'the load event did not fire in 20 s' }), 'the load event did not fire in 20 s');
  assert.equal(judge(page, job, { ok: true, status: 404 }), 'the document answered 404, expected 200');
  assert.equal(judge({ name: 'p', expect: 404 }, job, { ok: true, status: 404 }), '');
  assert.equal(judge({ name: 'p', expect: 404 }, job, { ok: true, status: 200 }), 'the document answered 200, expected 404');
  writeFileSync(job.metrics, '');
  assert.equal(judge(page, job, { ok: true, status: 200 }), 'p.json is missing or empty');
  rmSync(job.full);
  assert.equal(judge(page, job, { ok: true, status: 200 }), 'p-full.png is missing or empty');
});
