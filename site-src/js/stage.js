// stage: the one canvas behind the document, the camera, crossings, the letter
// effects and the frame governor (site-src/CONTRACTS.md, section 4.6).
//
// STUB, from the contracts step: names only. The stage renderer step replaces
// it and keeps every name; the stage ground step builds the letter effects.
const nothing = () => undefined;
const none = () => Promise.resolve(null);

export const registerWorld = nothing;
export const camera = Object.freeze({
  tilt: none,
  pose: Object.freeze({ horizon: 0.6, tilt: 0 }),
});
export const lift = none;
export const rain = none;
export const evaporate = none;
export const meteor = none;
export const crossing = nothing;
export const still = none;
export const governor = (state) => state;
