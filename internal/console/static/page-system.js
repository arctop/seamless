(function () {
  'use strict';
  /* What the list needs a script for, and the choice of the 3D view. A count in
     the title bar shows the parts in that state alone. The 3D view is off until
     the owner turns it on; the choice is kept in this browser, and the scene's
     script (static/orrery.js) and its data are asked for only then. The live
     morph draws the list again from the server's markup, so what this sets in
     it is set again after every morph; the stage is out of the morph. */
  var KEY = 'seamless-system-view';
  var stage = document.getElementById('sys-stage');
  if (!stage) return;
  var only = '', asked = false;
  var unfolded = new WeakSet();  // the folds the off filter opened, to close again with it
  function sync() {
    var b = document.getElementById('sys-3d');
    if (b) { b.hidden = false; b.setAttribute('aria-pressed', stage.hidden ? 'false' : 'true'); }
    document.querySelectorAll('[data-tally]').forEach(function (t) {
      t.setAttribute('aria-pressed', only && t.getAttribute('data-tally') === only ? 'true' : 'false');
    });
    document.querySelectorAll('.sys-ring').forEach(function (ring) {
      var shown = 0;
      ring.querySelectorAll('li').forEach(function (li) {
        li.hidden = !!only && li.getAttribute('data-state') !== only;
        if (!li.hidden) shown++;
      });
      ring.hidden = !shown;
      // The fold of the off parts: open while only those show, away while
      // another state does, and as the owner left it otherwise.
      var offs = ring.querySelector('.sys-offs');
      if (!offs) return;
      offs.hidden = !!only && only !== 'off';
      if (only === 'off' && !offs.open) { offs.open = true; unfolded.add(offs); }
      else if (only !== 'off' && unfolded.has(offs)) { offs.open = false; unfolded.delete(offs); }
    });
  }
  // A link to a part opens what holds it: its row, and the fold around an
  // off part. Browsers that reveal a target's details do the same.
  function reveal() {
    var part = document.getElementById(location.hash.slice(1));
    if (!part || !part.closest('.sys-index')) return;
    for (var d = part.closest('details'); d; d = d.parentElement.closest('details')) d.open = true;
    part.scrollIntoView({ block: 'nearest' });
  }
  function failed() {
    stage.classList.add('no-gl');
    var note = document.getElementById('sys-nogl');
    note.hidden = false;
    note.textContent = 'The 3D view did not load. Reload the page to try again; every part is listed below.';
  }
  function ask() {
    if (asked || stage.hidden) return;
    asked = true;
    var code = document.createElement('script');
    var loaded = new Promise(function (ok, no) { code.onload = ok; code.onerror = no; });
    code.src = stage.getAttribute('data-scene');
    document.head.appendChild(code);
    var parts = fetch('/console/system?format=json', { headers: { Accept: 'application/json' }, credentials: 'same-origin' })
      .then(function (r) { if (!r.ok) throw new Error('http ' + r.status); return r.json(); });
    Promise.all([parts, loaded]).then(function (got) { window.SeamlessScene.mount(got[0]); }).catch(failed);
  }
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('#sys-3d, [data-tally]');
    if (!b) return;
    if (b.id === 'sys-3d') {
      stage.hidden = !stage.hidden;
      try { localStorage.setItem(KEY, stage.hidden ? 'list' : '3d'); } catch (err) {}
      ask();
    } else {
      only = only === b.getAttribute('data-tally') ? '' : b.getAttribute('data-tally');
    }
    sync();
  });
  document.addEventListener('seam:content-updated', sync);
  window.addEventListener('hashchange', reveal);
  sync();
  ask();
  /* A link from before the list was the page names a part alone (#database):
     the scene picks it, and without the scene it is the part's row. */
  var want = location.hash.slice(1);
  if (stage.hidden && document.getElementById('part-' + want)) location.replace('#part-' + want);
  else reveal();
})();
