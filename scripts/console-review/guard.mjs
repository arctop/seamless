// guard.mjs -- the refusals the console review's scripts share. Each one runs
// before a script builds, seeds, serves or opens anything, so a refused run
// leaves nothing behind. A refusal is a Refusal error; the scripts print its
// message and exit 2.
import { existsSync, lstatSync, readFileSync, readdirSync, readlinkSync } from 'node:fs';
import path from 'node:path';

// LIVE_PORT is the port an installed Seamless serves on unless its config says
// otherwise. No script here serves on it or opens a page on it, on any host.
export const LIVE_PORT = 8081;

// LOCK_NAME is the file a daemon holds inside its data dir for as long as it
// serves (cmd/seamlessd/filelock.go, dataDirLockName). The daemon never
// deletes it, so it marks a data dir a daemon serves now or served before:
// either way it is not a fresh throwaway dir, and the scripts leave it alone.
export const LOCK_NAME = 'seamlessd.lock';

// DB_NAME is the database of a data dir (the storage layout in CLAUDE.md).
export const DB_NAME = 'seam.db';

// EVENT_STREAM is the console's server-sent event stream. A request for it
// never ends, so nothing here opens it as a page.
export const EVENT_STREAM = '/console/events';

export class Refusal extends Error {
  constructor(message) {
    super(message);
    this.name = 'Refusal';
  }
}

// checkPort returns value as a port number, or refuses it: not a whole number
// between 1024 and 65535, or the live port.
export function checkPort(value, what = 'port') {
  const text = String(value).trim();
  if (!/^[0-9]+$/.test(text)) throw new Refusal(`${what} ${JSON.stringify(value)} is not a port number`);
  const port = Number(text);
  if (port < 1024 || port > 65535) throw new Refusal(`${what} ${port} is outside 1024-65535`);
  if (port === LIVE_PORT) {
    throw new Refusal(`${what} ${LIVE_PORT} is refused: an installed Seamless serves there by default, and the review runs only against throwaway instances on ports of their own`);
  }
  return port;
}

const LOOPBACK = new Set(['127.0.0.1', 'localhost', '[::1]']);

// checkTarget returns url parsed, or refuses it: not http on this computer's
// loopback, the live port, or the event stream. A file: URL passes (a saved
// page has no instance behind it).
export function checkTarget(url, what = 'url') {
  let u;
  try {
    u = new URL(url);
  } catch {
    throw new Refusal(`${what} ${JSON.stringify(url)} is not a URL`);
  }
  if (u.protocol === 'file:') return u;
  if (u.protocol !== 'http:' && u.protocol !== 'https:') throw new Refusal(`${what} ${url}: only http, https and file URLs are opened`);
  if (!LOOPBACK.has(u.hostname)) {
    throw new Refusal(`${what} ${url} is refused: the review opens only throwaway instances on this computer (127.0.0.1, localhost or [::1])`);
  }
  if (u.port !== '') checkPort(u.port, `${what} ${url}: port`);
  if (u.pathname === EVENT_STREAM) throw new Refusal(`${what} ${url} is refused: ${EVENT_STREAM} is the event stream and never ends`);
  return u;
}

// physical resolves p the way the kernel will: every symlink on the way
// followed, one that leads to nothing included (a write through it would make
// what it names), and the parts that do not exist yet appended as they are.
export function physical(p) {
  const full = path.resolve(p);
  let real = path.parse(full).root;
  let rest = full.slice(real.length).split(path.sep).filter(Boolean);
  for (let links = 0; rest.length > 0; ) {
    const next = path.join(real, rest[0]);
    rest = rest.slice(1);
    let link = '';
    try {
      if (lstatSync(next).isSymbolicLink()) link = readlinkSync(next);
    } catch (err) {
      if (err.code === 'ENOENT' || err.code === 'ENOTDIR') return path.join(next, ...rest);
      throw new Refusal(`cannot look at ${next}: ${err.message}`);
    }
    if (!link) {
      real = next;
      continue;
    }
    if (++links > 40) throw new Refusal(`${p} leads through more than 40 links`);
    const to = path.resolve(real, link);
    real = path.parse(to).root;
    rest = [...to.slice(real.length).split(path.sep).filter(Boolean), ...rest];
  }
  return real;
}

// inside reports whether p is dir itself or below it. Both are physical paths.
export function inside(dir, p) {
  const rel = path.relative(dir, p);
  return rel === '' || (!rel.startsWith('..') && !path.isAbsolute(rel));
}

// checkInside refuses the first of paths that a write would take out of root,
// a physical path: one that is outside it, or a link that leads out of it.
export function checkInside(root, paths) {
  for (const p of paths) {
    const real = physical(p);
    if (real === root || !inside(root, real)) throw new Refusal(`${p} resolves to ${real}, outside the scratch root ${root}`);
  }
}

// checkRecord returns state, the record instances.mjs left under root, or
// refuses it: a record that names another root, a daemon or a data dir outside
// this one, or an address no script here opens was not written for this root.
// Every reuse of a root (down, status, a later sweep) reads it through here.
export function checkRecord(root, state) {
  const what = `the record under ${root}`;
  if (!state || typeof state !== 'object' || !Array.isArray(state.instances)) throw new Refusal(`${what} is not one instances.mjs wrote`);
  if (state.root !== root) throw new Refusal(`${what} names another root (${state.root})`);
  checkInside(root, [state.bin, ...state.instances.flatMap((i) => [i.data, ...(i.seedLog ? [i.seedLog] : [])])].map(String));
  for (const inst of state.instances) if (inst.base !== undefined) checkTarget(inst.base, `${what}: instance ${inst.letter}:`);
  return state;
}

// dataDirAbove names the nearest folder at or above p that holds a daemon's
// lock or a database: a Seamless data dir. Empty when there is none.
export function dataDirAbove(p) {
  for (let dir = p; ; dir = path.dirname(dir)) {
    if (existsSync(path.join(dir, LOCK_NAME)) || existsSync(path.join(dir, DB_NAME))) return dir;
    if (path.dirname(dir) === dir) return '';
  }
}

// checkRoot returns the scratch root as a physical path, or refuses it: the
// file system's root, a home folder itself, a folder inside the repository
// (captures and fixtures do not belong in a working tree), or a folder at or
// below a Seamless data dir. It creates nothing: the caller makes the folder
// once every other check has passed.
export function checkRoot(root, { worktree = '', home = '' } = {}) {
  if (!root || typeof root !== 'string') throw new Refusal('a scratch root is required (--root DIR): every instance and capture goes under it');
  const real = physical(root);
  if (path.dirname(real) === real) throw new Refusal(`scratch root ${real} is the file system's root`);
  if (home && real === physical(home)) throw new Refusal(`scratch root ${real} is a home folder: give a folder of its own`);
  if (worktree && inside(physical(worktree), real)) {
    throw new Refusal(`scratch root ${real} is inside the repository ${physical(worktree)}: give a folder outside it`);
  }
  const live = dataDirAbove(real);
  if (live) throw new Refusal(`scratch root ${real} is at or below a Seamless data dir (${live}): give a folder of its own`);
  return real;
}

// lockHolder words the process id a lock file names, for a message. The id is
// a description only: whether that process still runs is not judged here.
function lockHolder(lock) {
  try {
    const pid = readFileSync(lock, 'utf8').trim();
    return /^[0-9]+$/.test(pid) ? `, which names pid ${pid}` : '';
  } catch {
    return '';
  }
}

// checkDataDir returns dir as a physical path, or refuses it as the data dir
// of a throwaway instance: outside the scratch root (a link that leads out of
// it counts), holding a daemon's lock, or holding anything at all. root is
// what checkRoot returned.
export function checkDataDir(root, dir) {
  const real = physical(dir);
  if (!inside(root, real) || real === root) {
    throw new Refusal(`data dir ${dir} resolves to ${real}, outside the scratch root ${root}: a throwaway instance keeps its data under the root it was given`);
  }
  for (let d = real; d !== root && path.dirname(d) !== d; d = path.dirname(d)) {
    const lock = path.join(d, LOCK_NAME);
    if (existsSync(lock)) {
      throw new Refusal(`data dir ${real} holds a daemon's lock (${lock}${lockHolder(lock)}): a daemon serves it or served it before. Give a new scratch root`);
    }
  }
  if (existsSync(real)) {
    if (!lstatSync(real).isDirectory()) throw new Refusal(`data dir ${real} is not a folder`);
    const held = readdirSync(real);
    if (held.length > 0) throw new Refusal(`data dir ${real} is not empty (${held.slice(0, 3).join(', ')}): a throwaway instance is seeded into a fresh folder. Give a new scratch root`);
  }
  return real;
}
