// model: the page's Seamless, a working model of the product for one browser
// origin (site-src/CONTRACTS.md, section 4.2). No DOM; storage, bus, locks,
// clock, randomness and the corpus are injected, so Node tests can run it.
//
// STUB, from the contracts step: names only. The model step replaces it and
// keeps every name; STRINGS' values are that step's to write.
const nothing = () => undefined;
const off = () => nothing;
const none = () => Promise.resolve(null);
const empty = () => Promise.resolve([]);

export const STRINGS = Object.freeze({
  briefingOpen: "",
  briefingClose: "",
  briefingHeader: "",
  constraintsHeading: "",
  conventionsHeading: "",
  findingsHeading: "",
  recallOpen: "",
  recallLine: "",
  recallClose: "",
  claimRefused: "",
  claimRefusedFormat: "",
  ageNow: "",
  ageMinutes: "",
  ageHours: "",
  ageDays: "",
});

const MODEL = Object.freeze({
  get installed() {
    return false;
  },
  get session() {
    return null;
  },
  install: nothing,
  uninstall: nothing,
  startSession: nothing,
  write: nothing,
  read: () => null,
  list: () => Object.freeze([]),
  remove: nothing,
  recall: empty,
  briefing: () => "",
  match: () => "",
  tasks: Object.freeze({
    add: nothing,
    ready: () => Object.freeze([]),
    claim: none,
    release: nothing,
    done: nothing,
    list: () => Object.freeze([]),
  }),
  handoff: Object.freeze({
    make: () => "",
    read: () => null,
    accept: () => Object.freeze([]),
    ignore: nothing,
  }),
  events: () => Object.freeze([]),
  get visit() {
    return null;
  },
  markVisit: nothing,
  onChange: off,
  releaseAll: nothing,
  STRINGS,
});

// open({ storage, bus, locks, now, random, corpus }) -> model
export function open() {
  return MODEL;
}

const BUS = Object.freeze({ post: nothing, on: off });

// channel() -> bus: BroadcastChannel("seamless") in a browser
export function channel() {
  return BUS;
}
