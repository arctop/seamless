// Placeholder core (plan one-sky). The contracts step replaces it with the
// stub that exports every name, and the director step with the real core. All
// it does here is start the extras whose trigger is load, so the preview
// exercises the table the build writes into w/extras.js.
import extras from "w/extras";

const idle = (fn) => (window.requestIdleCallback ? window.requestIdleCallback(fn) : setTimeout(fn, 1));

idle(() => {
  for (const x of extras) {
    if (x.when.includes("load") && x.test()) x.load().then((m) => m.default());
  }
});
