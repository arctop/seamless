// agent: the scripted agent of each world, its panes and its line types, and
// the intent table for free text (site-src/CONTRACTS.md, section 4.3).
//
// STUB, from the contracts step: names only. The prompt bar and agent step
// replaces it and keeps every name.
const nothing = () => undefined;
const off = () => nothing;
const none = () => Promise.resolve(null);

export const LINES = Object.freeze(["prompt", "agent", "call", "result", "system"]);
export const SOURCES = Object.freeze(["visitor", "live", "recorded", "illustration"]);
export const INTENTS = Object.freeze([
  "tell", "save", "recall", "claim", "forget", "supersede", "go", "help", "install", "ls", "cat", "unknown",
]);

export const registerScript = nothing;
export const run = none;
export const pane = nothing;
export const intent = nothing;
export const scene = none;
export const onLine = off;
