// core: the director, the frame scheduler, idle, tiers, preferences, keys,
// travel, extras and the sound unlock (site-src/CONTRACTS.md, section 4.1).
//
// STUB, from the contracts step; the director step replaces it and keeps every
// name. Four pieces work, because the stage and the sound engine are built and
// measured against them before the director lands: frame (request, release,
// each), idle, sound.unlock and hash. In the page, the extras whose trigger is
// load start at the first idle slice, as the placeholder core did. Every other
// name holds an inert value of its kind.
import extras from "w/extras";

const nothing = () => undefined;
const off = () => nothing;
const none = () => Promise.resolve(null);
const freeze = (o) => {
  for (const v of Object.values(o)) if (v && typeof v === "object") freeze(v);
  return Object.freeze(o);
};

// ---------------------------------------------------------------- frame
// One scheduler: frames run while at least one reason is live, and stop when
// the last is released. Nothing else in the tree asks the browser for a frame.
const reasons = new Set();
const subscribers = new Set();
let pending = 0;

function tick(time) {
  pending = 0;
  if (!reasons.size) return;
  for (const fn of [...subscribers]) fn(time);
  if (reasons.size && !pending) pending = requestAnimationFrame(tick);
}

export const frame = Object.freeze({
  request(reason) {
    reasons.add(String(reason));
    if (!pending && typeof requestAnimationFrame === "function") pending = requestAnimationFrame(tick);
  },
  release(reason) {
    reasons.delete(String(reason));
    if (!reasons.size && pending) {
      cancelAnimationFrame(pending);
      pending = 0;
    }
  },
  each(fn) {
    subscribers.add(fn);
    return () => {
      subscribers.delete(fn);
    };
  },
});

// ---------------------------------------------------------------- idle
// One slice of deferred work per call. Safari has no requestIdleCallback.
export function idle(fn) {
  if (typeof requestIdleCallback === "function") requestIdleCallback(() => fn());
  else setTimeout(() => fn(), 1);
}

// ---------------------------------------------------------------- sound
// unlock() makes the document's one audio context and resumes it, at once,
// inside the gesture's handler: the only place the context is made. The
// director step adds the preference, the states and the hand-over to w/audio.
let context = null;

export const sound = Object.freeze({
  get state() {
    return "off";
  },
  get preference() {
    return "off";
  },
  get context() {
    return context;
  },
  set: nothing,
  onChange: off,
  unlock() {
    if (typeof AudioContext !== "function") return null;
    if (!context) context = new AudioContext();
    const resumed = context.resume();
    if (resumed && typeof resumed.catch === "function") resumed.catch(nothing);
    return context;
  },
});

// ---------------------------------------------------------------- hash
// 32-bit FNV-1a over the UTF-8 bytes, as build.py hashes sky.json's names.
export function hash(text) {
  let h = 0x811c9dc5;
  for (const byte of new TextEncoder().encode(String(text))) h = Math.imul(h ^ byte, 0x01000193) >>> 0;
  return h >>> 0;
}

// ---------------------------------------------------------------- names only
const STATE = freeze({
  world: null,
  beat: null,
  progress: 0,
  outcomes: {},
  rule: "never force-push main.",
  tools: ["Claude Code", "Codex"],
  seamless: false,
  stored: false,
  sky: false,
  acted: false,
  tally: {
    relays: { before: 0, since: 0 },
    incidents: 0,
    memories: 0,
    claims: { attempts: 0, won: 0, refused: 0, double: 0 },
  },
});

export const director = Object.freeze({
  get state() {
    return STATE;
  },
  resolve: () => false,
  count: nothing,
  setRule: nothing,
  setTools: nothing,
  replay: nothing,
});

export const tier = Object.freeze({
  get current() {
    return "full";
  },
  govern: nothing,
  onChange: off,
});

export const announce = nothing;

export const prefs = Object.freeze({
  names: Object.freeze(["theme", "os", "sound", "volume", "view", "quality", "keys", "extras"]),
  get: () => null,
  set: nothing,
  onChange: off,
});

export const keys = Object.freeze({
  get enabled() {
    return true;
  },
  bind: off,
  list: () => Object.freeze([]),
});

export const travel = none;
export const extra = none;
export const on = off;

// The document's model and bus: core opens them at boot (the director step).
export let model = null;
export let bus = null;

export const TRUTH = Object.freeze({
  recorded: "recorded",
  "real-file": "real file",
  live: "running in your browser",
  illustration: "illustration",
});

// ---------------------------------------------------------------- extras
// The page starts the extras whose trigger is load at the first idle slice. The
// director step arms every other trigger.
if (typeof document !== "undefined" && document.querySelector("[data-world]")) {
  idle(() => {
    for (const x of extras) {
      if (x.when.includes("load") && x.test()) x.load().then((m) => m.default({ trigger: "load" }));
    }
  });
}
