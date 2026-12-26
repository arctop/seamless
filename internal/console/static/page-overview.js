(function () {
  'use strict';
  /* The sky folds per browser. The fold is an attribute on the root, set
     before paint by layout.html's head script, so the live morph (which
     only touches .main) never undoes it; the button's aria-expanded is
     re-read from it after every morph. */
  var SKY = 'seamless-sky';
  var root = document.documentElement;
  function skyFolded() { return root.getAttribute('data-sky') === 'folded'; }
  function syncSky() {
    document.querySelectorAll('[data-sky-fold]').forEach(function (b) {
      b.setAttribute('aria-expanded', skyFolded() ? 'false' : 'true');
    });
  }
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-sky-fold]');
    if (!b) return;
    var fold = !skyFolded();
    if (fold) root.setAttribute('data-sky', 'folded');
    else root.removeAttribute('data-sky');
    try { localStorage.setItem(SKY, fold ? 'folded' : 'open'); } catch (err) {}
    syncSky();
    if (!fold) window.dispatchEvent(new Event('resize'));
  });
  document.addEventListener('seam:content-updated', syncSky);
  syncSky();
})();
