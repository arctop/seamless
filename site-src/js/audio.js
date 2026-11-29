// audio: the score engine, which plays on the one context core.sound.unlock()
// made and never makes one of its own (site-src/CONTRACTS.md, section 4.9).
//
// STUB, from the contracts step: names only. The sound engine step replaces it
// and keeps every name.
const nothing = () => undefined;
const none = () => Promise.resolve(null);

export const start = none;
export const cue = nothing;
export const setKey = nothing;
export const setGround = nothing;
export const seam = nothing;
export const crossing = nothing;
export const briefing = nothing;
export const registerPatch = nothing;
