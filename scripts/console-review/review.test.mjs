// Tests of the console review's scripts. They start no browser and no daemon,
// build nothing, and write only under the system's temporary folder. Run them
// with explicit file arguments and a timeout:
//
//   node --test --test-timeout=120000 scripts/console-review/review.test.mjs
//
// They are not part of `make check`: the repository's gate runs no Node.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { after, test } from 'node:test';
import { fileURLToPath } from 'node:url';

import { LIVE_PORT, LOCK_NAME, Refusal, checkDataDir, checkPort, checkRoot, checkTarget, physical } from './guard.mjs';
import { INSTANCES, WORKTREE, daemonEnv, down, featureSwitches, layout, parseFlags, readState } from './instances.mjs';
import { MODES, PAGES, fill, firstItem, jobFor } from './pages.mjs';
import { address, checkJob, chromeArgs, parseArgs, resolveChrome, target } from './shot.mjs';
import { judge } from './sweep.mjs';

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

test('the sweep is 52 pages on the four instances', () => {
  assert.equal(PAGES.length, 52);
  assert.equal(new Set(PAGES.map((p) => p.name)).size, 52, 'names are unique');
  const letters = INSTANCES.map((i) => i.letter);
  for (const p of PAGES) {
    assert.match(p.name, /^[a-z0-9-]+$/);
    assert.ok(letters.includes(p.on), `${p.name} is on a known instance`);
    assert.ok(p.url.startsWith('/console/'), `${p.name} is a console path`);
    assert.doesNotThrow(() => checkTarget('http://127.0.0.1:8093' + p.url.replace(/\{\w+\}/, 'x')));
    assert.equal(/\{(id|day)\}/.test(p.url), !!p.find, `${p.name}: a placeholder and a find rule go together`);
    if (p.find) assert.equal(Object.keys(p.find).length, 1);
  }
  assert.deepEqual(Object.fromEntries(letters.map((l) => [l, PAGES.filter((p) => p.on === l).length])), { A: 44, D: 2, B: 3, E: 3 });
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
  assert.equal(jobs, 156);
  assert.equal(files.size, 156 * 4);
  assert.deepEqual(Object.keys(MODES), ['dark', 'light', 'phone']);
  assert.equal(jobFor(PAGES[0], '/console/', 'phone', '/out').mobile, true);
  assert.equal(jobFor(PAGES[0], '/console/', 'light', '/out').theme, 'light');
  assert.equal(jobFor(PAGES[0], '/console/', 'dark', '/out').out, '/out/dark/overview.png');
});

test('an id comes from the first item a list links to, of the list\'s own kind', () => {
  const html = '<a href="/console/sessions/01MAQDZF359VK6RH3BKDA937KT">s</a> <a href="/console/tasks/01MA2W2055Q234P3FYZBXR5ZXB?from=list">t</a> <a href="/console/tasks/01MADT81X5WNPYQNPVEJWA5HEQ">u</a>';
  assert.equal(firstItem('/console/tasks', html), '01MA2W2055Q234P3FYZBXR5ZXB');
  assert.equal(firstItem('/console/sessions?w=7d', html), '01MAQDZF359VK6RH3BKDA937KT');
  assert.equal(firstItem('/console/notes', html), '');
  assert.equal(firstItem('/console/tasks', '<a href="/console/tasks/new">'), '');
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
    assert.ok(args.includes('--remote-debugging-port=0'));
    assert.equal(args.at(-1), 'about:blank');
  }
});

// ---- sweep.mjs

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
