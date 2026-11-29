// Shared by the build tests: a throwaway copy of site-src to break, and the
// real build.py run against it. Never imports a test, so node --test never
// runs it as one.
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

export const SRC = path.dirname(path.dirname(fileURLToPath(import.meta.url)));
export const ROOT = path.dirname(SRC);
export const BUILD = path.join(SRC, "build.py");

const made = [];

// A copy of the source tree in a fresh temporary folder, without the build
// output, the tests and the end-to-end scripts.
export function fixture() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "site-src-"));
  made.push(dir);
  const src = path.join(dir, "src");
  fs.cpSync(SRC, src, {
    recursive: true,
    filter: (p) => {
      const rel = path.relative(SRC, p).split(path.sep);
      return !(rel[0] === ".out" || rel[0] === "test" || rel[0] === "e2e");
    },
  });
  return { dir, src, out: path.join(dir, "out"), docs: path.join(dir, "docs") };
}

export function cleanup() {
  for (const dir of made.splice(0)) fs.rmSync(dir, { recursive: true, force: true });
}

export function build(...args) {
  const r = spawnSync("python3", ["-I", BUILD, ...args], { encoding: "utf8" });
  return { status: r.status, stdout: r.stdout, stderr: r.stderr };
}

// Build f.src into f.out, and fail the test with the build's own words if it refuses.
export function ok(f, ...extra) {
  const r = build("--src", f.src, "--out", f.out, ...extra);
  if (r.status !== 0) throw new Error("the build refused:\n" + r.stderr);
  return r;
}

// Build f.src expecting a refusal; returns stderr.
export function refused(f) {
  const r = build("--src", f.src, "--out", f.out);
  if (r.status === 0) throw new Error("the build passed, but it should have refused");
  return r.stderr;
}

export function edit(file, from, to) {
  const text = fs.readFileSync(file, "utf8");
  if (!text.includes(from)) throw new Error(`${file} does not contain ${JSON.stringify(from)}`);
  fs.writeFileSync(file, text.replace(from, to));
}

export function write(file, text) {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, text);
}

export function lineOf(file, needle) {
  const lines = fs.readFileSync(file, "utf8").split("\n");
  const i = lines.findIndex((l) => l.includes(needle));
  if (i < 0) throw new Error(`${file} has no line with ${JSON.stringify(needle)}`);
  return i + 1;
}

export function tree(dir) {
  const files = {};
  const walk = (d) => {
    for (const e of fs.readdirSync(d, { withFileTypes: true })) {
      const p = path.join(d, e.name);
      if (e.isDirectory()) walk(p);
      else files[path.relative(dir, p).split(path.sep).join("/")] = fs.readFileSync(p);
    }
  };
  walk(dir);
  return files;
}

export function sha8(buf) {
  return createHash("sha256").update(buf).digest("hex").slice(0, 8);
}

export function importMap(html) {
  const m = html.match(/<script type="importmap">\n([\s\S]*?)\n<\/script>/);
  if (!m) throw new Error("no import map");
  return JSON.parse(m[1]).imports;
}

export function jsonld(html) {
  const m = html.match(/<script type="application\/ld\+json">([\s\S]*?)<\/script>/);
  if (!m) throw new Error("no JSON-LD block");
  return JSON.parse(m[1]);
}

// 32-bit FNV-1a over UTF-8: the function sky.json's hash is made with, written
// again here so a test proves the two languages agree.
export function fnv1a(s) {
  let h = 0x811c9dc5;
  for (const byte of new TextEncoder().encode(s)) {
    h ^= byte;
    h = Math.imul(h, 0x01000193) >>> 0;
  }
  return h >>> 0;
}
