// site-src/CONTRACTS.md, held to the tree. The export lists, the value lists and
// the token names are parsed from CONTRACTS.md's own fenced blocks
// (```exports, ```members, ```keys, ```values, ```tokens), and each module is
// imported from a build of the tree through its import map, as the page loads
// it. Then the partial rules the build does not check, the world CSS scope, the
// world module's shape, and the four pieces of the core stub that work.
import assert from "node:assert/strict";
import fs from "node:fs";
import { registerHooks } from "node:module";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { after, before, describe, test } from "node:test";
import { ROOT, SRC, BUILD, cleanup, fixture, fnv1a, importMap, ok, write } from "./helpers.mjs";

after(cleanup);

const CONTRACTS = fs.readFileSync(path.join(SRC, "CONTRACTS.md"), "utf8");
const KINDS = new Set(["function", "object", "string", "number", "boolean"]);
const WORLDS_DIR = path.join(SRC, "landing", "worlds");
const worldFiles = fs.readdirSync(WORLDS_DIR).filter((n) => /^\d\d-[a-z][a-z0-9-]*\.html$/.test(n)).sort();
const worldIds = worldFiles.map((n) => n.slice(3, -5));
const TEMPLATE = path.join(WORLDS_DIR, "_template.html");

// ---------------------------------------------------------------- CONTRACTS.md
// Every fenced block whose info string opens with kind: { args, lines }.
function blocks(kind) {
  const out = [];
  for (const m of CONTRACTS.matchAll(/^```([a-z]+)([^\n]*)\n([\s\S]*?)^```[ \t]*$/gm)) {
    if (m[1] !== kind) continue;
    const lines = m[3].split("\n").map((l) => l.trim()).filter(Boolean);
    out.push({ args: m[2].trim().split(/\s+/).filter(Boolean), lines, body: m[3] });
  }
  return out;
}

function block(kind, ...args) {
  const found = blocks(kind).filter((b) => args.every((a, i) => b.args[i] === a));
  assert.equal(found.length, 1, `CONTRACTS.md has ${found.length} \`\`\`${kind} ${args.join(" ")} blocks, not one`);
  return found[0];
}

const at = (value, dotted) => (dotted ? dotted.split(".").reduce((o, k) => (o == null ? undefined : o[k]), value) : value);

// Names with kinds ("name kind"), dotted for members: every name exists with its
// kind, and the top level and every object whose members are listed hold
// exactly the listed names.
function holdsNames(where, value, lines) {
  const entries = lines.map((l) => {
    const [name, kind] = l.split(/\s+/);
    assert.ok(KINDS.has(kind), `${where}: ${name} has the kind ${kind}, not one of ${[...KINDS].join(", ")}`);
    return { name, kind };
  });
  for (const { name, kind } of entries) {
    const v = at(value, name);
    assert.notEqual(v, undefined, `${where} has no ${name}`);
    assert.equal(typeof v, kind, `${where}: ${name} is a ${typeof v}, not a ${kind}`);
  }
  const parents = new Set([""]);
  for (const { name } of entries) if (name.includes(".")) parents.add(name.slice(0, name.lastIndexOf(".")));
  for (const parent of parents) {
    const prefix = parent ? parent + "." : "";
    const listed = entries.map((e) => e.name).filter((n) => n.startsWith(prefix) && !n.slice(prefix.length).includes("."))
      .map((n) => n.slice(prefix.length)).sort();
    const own = Object.keys(at(value, parent)).sort();
    assert.deepEqual(own, listed, `${where}${parent ? "." + parent : ""}: its names (left) and CONTRACTS.md's (right) differ`);
  }
}

// Keys only, dotted for nested objects, compared both ways at every level listed.
function holdsKeys(where, value, lines) {
  for (const k of lines) assert.notEqual(at(value, k), undefined, `${where} has no ${k}`);
  holdsNames(where, value, lines.map((k) => `${k} ${typeof at(value, k)}`));
}

// ---------------------------------------------------------------- loading modules
let map, base, other, required;

before(async () => {
  const f = fixture();
  ok(f);
  map = importMap(fs.readFileSync(path.join(f.out, "index.html"), "utf8"));
  base = pathToFileURL(path.join(f.out, "index.html")).href;
  registerHooks({
    resolve(specifier, context, next) {
      if (Object.hasOwn(map, specifier)) return { url: new URL(map[specifier], base).href, shortCircuit: true };
      return next(specifier, context);
    },
  });
  // A second tree: the template built as a tenth world, and section 5's
  // example written as the module of the world it names.
  const g = fixture();
  fs.copyFileSync(TEMPLATE, path.join(g.src, "landing", "worlds", "09-example.html"));
  const example = worldExample();
  write(path.join(g.src, "js", "worlds", example.id + ".js"), example.source);
  ok(g);
  const otherMap = importMap(fs.readFileSync(path.join(g.out, "index.html"), "utf8"));
  const url = new URL(otherMap[`w/worlds/${example.id}`], pathToFileURL(path.join(g.out, "index.html"))).href;
  other = { out: g.out, example, module: await import(url) };
  // What section 5 names inside ground, look and sound, every world module has.
  required = Object.fromEntries(["ground", "look", "sound"].map((k) => [k, Object.keys(other.module.default[k])]));
});

const load = (spec) => import(spec);

function worldExample() {
  const b = blocks("js").find((x) => /^export default \{/m.test(x.body) && /\bbeats:/.test(x.body));
  assert.ok(b, "CONTRACTS.md section 5 has no world module example");
  const id = b.body.match(/^\s*id: "([a-z][a-z0-9-]*)"/m)[1];
  return { id, source: b.body };
}

// ---------------------------------------------------------------- the stubs
describe("every module exports exactly what CONTRACTS.md lists", () => {
  for (const b of blocks("exports")) {
    const [spec] = b.args;
    test(`${spec}`, async () => {
      assert.ok(map[spec], `the import map has no ${spec}`);
      holdsNames(spec, await load(spec), b.lines);
    });
  }

  test("the modules CONTRACTS.md lists are the stubs this step owns, at least", () => {
    const listed = blocks("exports").map((b) => b.args[0]).sort();
    for (const name of ["core", "model", "agent", "prompt", "hud", "stage", "sky", "ground", "audio"]) {
      assert.ok(listed.includes("w/" + name), `CONTRACTS.md lists no exports for w/${name}`);
    }
  });

  test("model.open() returns the members listed, and writes nothing", async () => {
    const b = block("members", "w/model", "open()");
    const { open } = await load("w/model");
    const deps = fakes();
    const model = open(deps);
    holdsNames("model.open()", model, b.lines);
    assert.equal(deps.storage.length, 0, "opening the model wrote to storage");
  });

  for (const b of blocks("keys")) {
    const [spec, dotted] = b.args;
    test(`${spec} ${dotted} has the keys listed`, async () => {
      holdsKeys(`${spec} ${dotted}`, at(await load(spec), dotted), b.lines);
    });
  }

  test("STRINGS holds strings only, and the model's STRINGS is the module's", async () => {
    const { STRINGS, open } = await load("w/model");
    for (const [k, v] of Object.entries(STRINGS)) assert.equal(typeof v, "string", k);
    assert.ok(Object.isFrozen(STRINGS));
    assert.equal(open(fakes()).STRINGS, STRINGS);
  });

  for (const b of blocks("values")) {
    const [spec, dotted] = b.args;
    test(`${spec} ${dotted} holds the values listed`, async () => {
      const value = at(await load(spec), dotted);
      assert.ok(Object.isFrozen(value), `${spec} ${dotted} is not frozen`);
      if (Array.isArray(value)) assert.deepEqual([...value], b.lines);
      else assert.deepEqual({ ...value }, Object.fromEntries(b.lines.map((l) => l.split(/\s*=\s*/))));
    });
  }

  test("the truth words are build.py's", () => {
    const py = fs.readFileSync(BUILD, "utf8").match(/^TRUTH = \{\n([\s\S]*?)^\}/m)[1];
    const fromBuild = Object.fromEntries([...py.matchAll(/^\s*"([^"]+)": "([^"]+)",/gm)].map((m) => [m[1], m[2]]));
    const fromDoc = Object.fromEntries(block("values", "w/core", "TRUTH").lines.map((l) => l.split(/\s*=\s*/)));
    assert.deepEqual(fromDoc, fromBuild);
  });
});

function fakes() {
  const data = new Map();
  const storage = {
    getItem: (k) => (data.has(k) ? data.get(k) : null),
    setItem: (k, v) => void data.set(k, String(v)),
    removeItem: (k) => void data.delete(k),
    key: (i) => [...data.keys()][i] ?? null,
    get length() {
      return data.size;
    },
  };
  const bus = { post() {}, on: () => () => {} };
  const locks = { request: async (name, options, callback) => (callback || options)({ name, mode: "exclusive" }) };
  return { storage, bus, locks, now: () => Date.UTC(2026, 10, 28, 12), random: () => 0.5, corpus: async () => [] };
}

// ---------------------------------------------------------------- core's working pieces
describe("the four pieces of the core stub that work", () => {
  test("frame runs while a reason is live, once per frame, and stops with the last release", async () => {
    const { frame } = await load("w/core");
    const queue = new Map();
    let id = 0;
    globalThis.requestAnimationFrame = (cb) => (queue.set(++id, cb), id);
    globalThis.cancelAnimationFrame = (n) => void queue.delete(n);
    const flush = (t) => {
      const due = [...queue.values()];
      queue.clear();
      for (const cb of due) cb(t);
    };
    try {
      const seen = [];
      const stop = frame.each((t) => seen.push(t));
      frame.request("scroll");
      frame.request("scroll");
      frame.request("beat");
      assert.equal(queue.size, 1, "one frame asked for, however many reasons");
      flush(16);
      flush(33);
      assert.deepEqual(seen, [16, 33]);
      frame.release("scroll");
      flush(50);
      assert.deepEqual(seen, [16, 33, 50], "a reason is still live");
      frame.release("beat");
      assert.equal(queue.size, 0, "the last release cancels the next frame");
      flush(66);
      assert.deepEqual(seen, [16, 33, 50]);
      stop();
      frame.request("pointer");
      flush(83);
      frame.release("pointer");
      assert.deepEqual(seen, [16, 33, 50], "a function that stopped listening hears no frame");
      assert.equal(queue.size, 0);
    } finally {
      delete globalThis.requestAnimationFrame;
      delete globalThis.cancelAnimationFrame;
    }
  });

  test("idle calls back once with no arguments, through requestIdleCallback or setTimeout", async () => {
    const { idle } = await load("w/core");
    assert.equal(typeof globalThis.requestIdleCallback, "undefined", "Node grew requestIdleCallback; fake its absence");
    const viaTimeout = await new Promise((resolve) => idle((...args) => resolve(args)));
    assert.deepEqual(viaTimeout, []);
    let asked = 0;
    globalThis.requestIdleCallback = (cb) => {
      asked++;
      cb({ didTimeout: false, timeRemaining: () => 10 });
    };
    try {
      const viaIdle = await new Promise((resolve) => idle((...args) => resolve(args)));
      assert.equal(asked, 1);
      assert.deepEqual(viaIdle, []);
    } finally {
      delete globalThis.requestIdleCallback;
    }
  });

  test("sound.unlock makes one context and resumes it before it returns", async () => {
    const { sound } = await load("w/core");
    assert.equal(sound.unlock(), null, "with no Web Audio there is no context");
    assert.equal(sound.context, null);
    let made = 0;
    let resumed = 0;
    globalThis.AudioContext = class {
      constructor(...args) {
        made++;
        this.args = args;
      }
      resume() {
        resumed++;
        return Promise.resolve();
      }
    };
    try {
      const ctx = sound.unlock();
      assert.equal(made, 1);
      assert.equal(resumed, 1, "resume() is called synchronously, inside the gesture");
      assert.deepEqual(ctx.args, [], "no options: no sampleRate");
      assert.equal(sound.context, ctx);
      assert.equal(sound.unlock(), ctx, "one context per document");
      assert.equal(made, 1);
      assert.equal(resumed, 2, "a second unlock resumes the same context");
    } finally {
      delete globalThis.AudioContext;
    }
  });

  test("hash is sky.json's FNV-1a", async () => {
    const { hash } = await load("w/core");
    for (const s of ["", "never-force-push-main", "zsh-equals-expansion-breaks-bare-double-equals", "café ☕"]) {
      assert.equal(hash(s), fnv1a(s), JSON.stringify(s));
    }
    const sky = JSON.parse(fs.readFileSync(new URL(map["w/data/sky.json"], base), "utf8"));
    for (const star of sky.stars) assert.equal(hash(star.name), star.hash, star.name);
  });

  test("in the page, the core stub starts the load extras at the first idle slice", async (t) => {
    const table = (await load("w/extras")).default;
    if (!table.some((x) => x.name === "hello")) return t.skip("the placeholder extra hello is gone");
    const proof = { textContent: "" };
    globalThis.document = {
      documentElement: { dataset: { js: "on" } },
      querySelector: (s) => (s === "[data-world]" ? {} : s === "[data-extras-proof]" ? proof : null),
    };
    try {
      await import(new URL(map["w/core"], base).href + "&page");
      for (let i = 0; i < 100 && !proof.textContent; i++) await new Promise((r) => setTimeout(r, 10));
      assert.match(proof.textContent, /w\/extras\/hello, on its trigger load/);
    } finally {
      delete globalThis.document;
    }
  });
});

// ---------------------------------------------------------------- tokens and the prompt bar
describe("the stylesheet names and the prompt bar's shell", () => {
  const css = fs.readFileSync(path.join(SRC, "css", "tokens.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
  const declared = new Map();
  for (const m of css.matchAll(/(--[a-z0-9-]+)\s*:\s*([^;]+);/g)) if (!declared.has(m[1])) declared.set(m[1], m[2].trim());

  test("tokens.css defines exactly the token names CONTRACTS.md lists", () => {
    assert.deepEqual([...declared.keys()].sort(), [...block("tokens").lines].sort());
  });

  test("every world has its three colors, and every world and star color is a plain oklch()", () => {
    for (const id of worldIds) {
      for (const part of ["zenith", "horizon", "ground"]) assert.ok(declared.has(`--${id}-${part}`), `no --${id}-${part}`);
    }
    const colors = [...declared].filter(([k]) => k.startsWith("--star-") || worldIds.some((id) => k.startsWith(`--${id}-`)));
    assert.ok(colors.length >= 27 + 9);
    for (const [k, v] of colors) {
      const m = v.match(/^oklch\(([\d.]+) ([\d.]+) ([\d.]+)\)$/);
      assert.ok(m, `${k}: ${v} is not oklch(L C H) of three plain numbers`);
      assert.ok(Number(m[1]) <= 1, `${k}: L is a number from 0 to 1`);
    }
  });

  test("frame.html carries the prompt bar's shell as CONTRACTS.md writes it", () => {
    const frame = fs.readFileSync(path.join(SRC, "landing", "frame.html"), "utf8");
    const shell = blocks("html").find((b) => b.body.includes('class="prompt"'));
    assert.ok(shell, "CONTRACTS.md has no prompt bar shell");
    const have = tags(frame);
    for (const want of tags(shell.body)) {
      const same = have.filter((t) => t.tag === want.tag && [...want.classes].every((c) => t.classes.has(c)));
      assert.equal(same.length, 1, `frame.html holds ${same.length} <${want.tag} class="${want.attrs.class}">, not one`);
      for (const [k, v] of Object.entries(want.attrs)) {
        if (k !== "class") assert.equal(same[0].attrs[k], v, `<${want.tag} class="${want.attrs.class}"> ${k}`);
      }
    }
  });
});

// ---------------------------------------------------------------- partials
// A small HTML scan: start tags with their attributes and their open ancestors.
const VOID = new Set(["area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "source", "track", "wbr"]);

function tags(html) {
  const text = html.replace(/<!--[\s\S]*?-->/g, (c) => c.replace(/[^\n]/g, " "));
  const out = [];
  const stack = [];
  for (const m of text.matchAll(/<(\/?)([a-zA-Z][a-zA-Z0-9-]*)((?:\s+[^\s"'>/=]+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'>]+))?)*)\s*(\/?)>/g)) {
    const tag = m[2].toLowerCase();
    if (m[1]) {
      const i = stack.map((t) => t.tag).lastIndexOf(tag);
      if (i >= 0) stack.length = i;
      continue;
    }
    const attrs = {};
    for (const a of m[3].matchAll(/([^\s"'>/=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+)))?/g)) {
      attrs[a[1].toLowerCase()] = a[2] ?? a[3] ?? a[4] ?? "";
    }
    const t = { tag, attrs, classes: new Set((attrs.class || "").split(/\s+/).filter(Boolean)), parents: [...stack],
      line: text.slice(0, m.index).split("\n").length };
    out.push(t);
    if (!m[4] && !VOID.has(tag)) stack.push(t);
  }
  return out;
}

function frontmatter(html) {
  const m = html.match(/^\s*<!--[ \t]*\n([\s\S]*?)\n[ \t]*-->/);
  return Object.fromEntries((m ? m[1] : "").split("\n").filter((l) => l.includes(":")).map((l) => [l.slice(0, l.indexOf(":")).trim(), l.slice(l.indexOf(":") + 1).trim()]));
}

const SCENES = new Set([...fs.readFileSync(path.join(ROOT, "docs", "static", "scenes.js"), "utf8").matchAll(/"id": "([a-z0-9-]+)"/g)].map((m) => m[1]));
const PLACEHOLDERS = new Set(["rule", "a", "b"]);

// Every rule CONTRACTS.md marks (test) for a partial; returns the problems and
// how many times each construct was seen.
function partialRules(name, html) {
  const problems = [];
  const seen = {};
  const saw = (k) => (seen[k] = (seen[k] || 0) + 1);
  const fail = (t, msg) => problems.push(`${name}:${t ? t.line : 0}: ${msg}`);
  const fm = frontmatter(html);
  const all = tags(html);
  const beats = [];
  const LINES = block("values", "w/agent", "LINES").lines;
  const SOURCES = block("values", "w/agent", "SOURCES").lines;
  for (const t of all) {
    const a = t.attrs;
    if (a["data-beat"] !== undefined) beats.push(a["data-beat"]);
    if (a["data-session"] !== undefined) {
      saw("session");
      if (a.id !== undefined) fail(t, `the session ${a["data-session"]} carries an id: a second session is not an anchor`);
      if (a["data-enter"] !== undefined && !["seam", "seamless"].includes(a["data-enter"])) fail(t, `data-enter=${a["data-enter"]}`);
    }
    if (a["data-chips"] !== undefined) {
      saw("chips");
      const items = a["data-chips"].split(" | ");
      if (items.length > 3 || items.some((x) => !x.trim())) fail(t, `data-chips holds up to three chips separated by " | ": ${a["data-chips"]}`);
      for (const x of items) {
        if (x === "{own}") saw("own");
        else for (const p of x.matchAll(/\{([^}]*)\}/g)) if (!PLACEHOLDERS.has(p[1])) fail(t, `data-chips: unknown placeholder {${p[1]}}`);
      }
    }
    if (a["data-default"] !== undefined) {
      saw("default");
      for (const p of a["data-default"].matchAll(/\{([^}]*)\}/g)) if (!PLACEHOLDERS.has(p[1])) fail(t, `data-default: unknown placeholder {${p[1]}}`);
    }
    if (a["data-branch"] !== undefined) {
      saw("branch");
      const m = a["data-branch"].match(/^([a-z][a-z0-9-]*\.[a-z][a-z0-9-]*):([a-z][a-z0-9-]*)$/);
      if (a["data-beat"] === undefined) fail(t, "data-branch belongs on a beat");
      else if (!m) fail(t, `data-branch is <beat>:<outcome>, not ${a["data-branch"]}`);
      else if (!beats.slice(0, -1).includes(m[1])) fail(t, `data-branch names ${m[1]}, which is no earlier beat in this partial`);
    }
    if (t.classes.has("seam")) {
      saw("seam");
      const c = a["data-crossing"];
      if (!["seam", "seamless"].includes(c)) fail(t, `a crossing's data-crossing is seam or seamless, not ${c}`);
      const owner = [...t.parents].reverse().find((p) => p.attrs["data-session"] !== undefined || p.attrs["data-world"] !== undefined);
      const enter = owner && (owner.attrs["data-session"] !== undefined ? owner.attrs["data-enter"] : fm.enter);
      if (enter && c !== enter) fail(t, `the crossing says ${c}, but it stands for enter: ${enter}`);
    }
    if (t.classes.has("card")) {
      saw("card");
      if (a["data-truth"] === undefined) fail(t, "a .card carries data-truth");
    }
    if (t.classes.has("truth")) fail(t, "a partial never writes a .truth tag: hud.js renders it from data-truth");
    if (a["data-scene"] !== undefined) {
      saw("scene");
      if (!SCENES.has(a["data-scene"])) fail(t, `data-scene=${a["data-scene"]} is no scene in docs/static/scenes.js`);
      if (a["data-truth"] !== "recorded") fail(t, "an element with data-scene is tagged recorded");
    }
    if (a["data-line"] !== undefined) {
      saw("line");
      if (!LINES.includes(a["data-line"])) fail(t, `data-line=${a["data-line"]}`);
    }
    if (a["data-from"] !== undefined) {
      saw("from");
      if (!SOURCES.includes(a["data-from"])) fail(t, `data-from=${a["data-from"]}`);
    }
  }
  const marks = [...html.matchAll(/<!--\s*([a-z][a-z0-9-]*):(start|end)\s*-->/g)].map((m) => [m[1], m[2], m.index]);
  for (const id of new Set(marks.map((m) => m[0]))) {
    saw("marked");
    const starts = marks.filter((m) => m[0] === id && m[1] === "start");
    const ends = marks.filter((m) => m[0] === id && m[1] === "end");
    if (starts.length !== 1 || ends.length !== 1 || starts[0][2] > ends[0][2]) problems.push(`${name}: the marked block ${id} needs one start, then one end`);
  }
  return { problems, seen };
}

describe("the partial rules the build does not check", () => {
  test("the template passes the build as a world, and the build writes its section's attributes", () => {
    const html = fs.readFileSync(path.join(other.out, "index.html"), "utf8");
    assert.match(html, /<section data-world="example" id="example" class="world" data-title="The example" data-enter="seam" data-client="Claude Code">/);
    assert.match(html, /data-beat="later\.briefed"/);
  });

  test("the template uses every rule, and keeps them", () => {
    const { problems, seen } = partialRules("_template.html", fs.readFileSync(TEMPLATE, "utf8"));
    assert.deepEqual(problems, []);
    for (const k of ["session", "chips", "own", "default", "branch", "seam", "card", "scene", "line", "from", "marked"]) {
      assert.ok(seen[k], `the template shows no ${k}, so the rule is never exercised`);
    }
  });

  test("the rules catch what they are for", () => {
    const bad = [
      '<!--\nid: x\ntitle: X\norder: 0\nenter: seam\n-->',
      '<section data-world="x" id="x"><div class="seam" data-crossing="seamless"></div>',
      '<div class="session" data-session="y" id="y"></div>',
      '<p data-beat="x.a" data-chips="a | b | c | d" data-default="Remember: {rules}"></p>',
      '<p data-beat="x.b" data-branch="x.nope:silent"></p>',
      '<article class="card"></article><span class="truth">illustration</span>',
      '<figure data-truth="illustration" data-scene="no-such-scene"></figure>',
      '<p class="line" data-line="shout" data-from="rumor"></p>',
      "<!-- gardener:end --><!-- gardener:start -->",
      "</section>",
    ].join("\n");
    const { problems } = partialRules("bad.html", bad);
    for (const want of [/stands for enter: seam/, /carries an id/, /up to three chips/, /unknown placeholder \{rules\}/, /no earlier beat/,
      /a \.card carries data-truth/, /never writes a \.truth tag/, /no scene in docs/, /tagged recorded/, /data-line=shout/, /data-from=rumor/,
      /marked block gardener/]) {
      assert.ok(problems.some((p) => want.test(p)), `no problem matches ${want}:\n${problems.join("\n")}`);
    }
  });

  for (const file of worldFiles) {
    test(`landing/worlds/${file}`, () => {
      assert.deepEqual(partialRules(file, fs.readFileSync(path.join(WORLDS_DIR, file), "utf8")).problems, []);
    });
  }
});

// ---------------------------------------------------------------- world CSS and world modules
// The selectors of a stylesheet's style rules at the top level and inside
// grouping at-rules, its keyframes names, and what else stands at its top.
function cssRules(text) {
  const css = text.replace(/\/\*[\s\S]*?\*\//g, "");
  const out = { selectors: [], keyframes: [], other: [] };
  const stack = [];
  let start = 0;
  for (let i = 0; i < css.length; i++) {
    const c = css[i];
    if (c === '"' || c === "'") {
      // a string never opens or closes a block: skip to its end
      for (i++; i < css.length && css[i] !== c; i++) if (css[i] === "\\") i++;
    } else if (c === "{") {
      const prelude = css.slice(start, i).trim();
      const parent = stack.at(-1);
      let kind = "rule";
      if (prelude.startsWith("@")) {
        const name = prelude.slice(1).split(/[\s(]/)[0];
        if (["media", "supports", "container", "layer"].includes(name)) kind = "group";
        else if (name.endsWith("keyframes")) {
          kind = "frames";
          out.keyframes.push(prelude.split(/\s+/)[1] || "");
        } else {
          kind = "other";
          if (!parent || parent === "group") out.other.push(prelude);
        }
      } else if (!parent || parent === "group") out.selectors.push(prelude);
      stack.push(kind);
      start = i + 1;
    } else if (c === "}") {
      stack.pop();
      start = i + 1;
    } else if (c === ";") {
      if (!stack.length && css.slice(start, i).trim().startsWith("@")) out.other.push(css.slice(start, i).trim());
      start = i + 1;
    }
  }
  return out;
}

function splitSelectors(prelude) {
  const out = [];
  let depth = 0;
  let cur = "";
  for (const c of prelude) {
    if (c === "(" || c === "[") depth++;
    if (c === ")" || c === "]") depth--;
    if (c === "," && !depth) {
      out.push(cur.trim());
      cur = "";
    } else cur += c;
  }
  if (cur.trim()) out.push(cur.trim());
  return out;
}

function scopeProblems(id, text) {
  const { selectors, keyframes, other } = cssRules(text);
  const problems = [];
  const scope = `[data-world="${id}"]`;
  for (const prelude of selectors) for (const s of splitSelectors(prelude)) if (!s.startsWith(scope)) problems.push(`selector outside ${scope}: ${s}`);
  for (const k of keyframes) if (!k.startsWith(id + "-")) problems.push(`@keyframes ${k} does not begin with ${id}-`);
  for (const o of other) problems.push(`not a world's to write: ${o}`);
  return problems;
}

describe("world stylesheets and world modules", () => {
  test("the scope check passes a scoped sheet and names everything outside it", () => {
    const good = '[data-world="tuesday"] .pane { color: var(--ink); }\n@media (max-width: 40rem) { [data-world="tuesday"] .pane, [data-world="tuesday"] :is(.a, .b) { gap: 0; } }\n' +
      '[data-world="tuesday"] { --crossing: 50svh; }\n@keyframes tuesday-drift { from { opacity: 0; } to { opacity: 1; } }\n' +
      '[data-world="tuesday"] .card { & .card-head { margin: 0; } }\n[data-world="tuesday"] .x::before { content: "{"; }\n';
    assert.deepEqual(scopeProblems("tuesday", good), []);
    const bad = ':root { --tuesday-zenith: red; }\n.pane { color: red; }\n[data-world="monday"] .pane {}\n@media print { .hud { display: none; } }\n' +
      '@keyframes drift { from { opacity: 0; } }\n@font-face { font-family: x; }\n@import "x.css";\n[data-world="tuesday"] .a, .b {}\n';
    const problems = scopeProblems("tuesday", bad);
    for (const want of [":root", ".pane", '[data-world="monday"] .pane', ".hud", "@keyframes drift", "@font-face", "@import", ".b"]) {
      assert.ok(problems.some((p) => p.includes(want)), `no problem names ${want}:\n${problems.join("\n")}`);
    }
  });

  const sheets = fs.existsSync(path.join(SRC, "css", "worlds")) ? fs.readdirSync(path.join(SRC, "css", "worlds")).filter((n) => n.endsWith(".css")) : [];
  for (const name of sheets) {
    test(`css/worlds/${name} styles only under its world`, () => {
      assert.deepEqual(scopeProblems(name.slice(0, -4), fs.readFileSync(path.join(SRC, "css", "worlds", name), "utf8")), []);
    });
  }

  const beatsOf = (id) => {
    const file = worldFiles.find((n) => n.slice(3, -5) === id);
    return file ? [...fs.readFileSync(path.join(WORLDS_DIR, file), "utf8").matchAll(/data-beat="([^"]+)"/g)].map((m) => m[1]) : [];
  };

  async function shapeProblems(mod, id, required) {
    const problems = [];
    const w = mod.default;
    if (!w || typeof w !== "object") return [`${id}: no default export object`];
    const keys = Object.keys(w).sort();
    if (keys.join() !== "beats,ground,id,look,sound") problems.push(`${id}: its keys are ${keys.join(", ")}, not beats, ground, id, look, sound`);
    if (w.id !== id) problems.push(`${id}: id is ${w.id}`);
    for (const part of ["ground", "look", "sound", "beats"]) {
      if (!w[part] || typeof w[part] !== "object") {
        problems.push(`${id}: ${part} is not an object`);
        continue;
      }
      for (const k of required[part] || []) if (!(k in w[part])) problems.push(`${id}: ${part} has no ${k}`);
    }
    const beats = beatsOf(id);
    if (w.look && w.look.still && !beats.includes(w.look.still.beat)) problems.push(`${id}: look.still.beat ${w.look.still.beat} is no beat of its partial`);
    for (const [b, fn] of Object.entries(w.beats || {})) {
      if (!beats.includes(b)) problems.push(`${id}: beats.${b} is no beat of its partial`);
      if (typeof fn !== "function") problems.push(`${id}: beats.${b} is not a function`);
    }
    return problems;
  }

  test("section 5's world module example has the shape it describes", async () => {
    const { example, module: mod } = other;
    assert.ok(required.look.includes("still"), "section 5's look has no still pose");
    assert.deepEqual(await shapeProblems(mod, example.id, required), []);
    const broken = { default: { ...mod.default, extra: 1, id: "other", look: { still: { beat: "nowhere.at-all" } }, beats: { "monday.nope": 1 } } };
    const problems = await shapeProblems(broken, example.id, required);
    for (const want of [/its keys are/, /id is other/, /look has no horizon/, /look\.still\.beat nowhere/, /beats\.monday\.nope is no beat/, /is not a function/]) {
      assert.ok(problems.some((p) => want.test(p)), `no problem matches ${want}`);
    }
  });

  const modules = fs.existsSync(path.join(SRC, "js", "worlds")) ? fs.readdirSync(path.join(SRC, "js", "worlds")).filter((n) => n.endsWith(".js")) : [];
  for (const name of modules) {
    test(`js/worlds/${name} has the world module's shape`, async () => {
      const id = name.slice(0, -3);
      assert.deepEqual(await shapeProblems(await load(`w/worlds/${id}`), id, required), []);
    });
  }
});
