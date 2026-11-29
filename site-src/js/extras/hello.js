// when: load
// if: document.documentElement.dataset.js === "on"
// A placeholder extra: it proves, in the preview, that an extra starts itself
// from the table the build makes of these lines. Delete it once the first real
// flourish lands under js/extras/.
export default function hello() {
  const proof = document.querySelector("[data-extras-proof]");
  if (proof) proof.textContent = "An extra started itself: w/extras/hello, on its trigger load.";
}
