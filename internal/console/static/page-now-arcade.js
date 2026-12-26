SeamConsole.page('page-now-arcade.js', function (main, life) {
  'use strict';
  /* Celebration moments (gamification). Rendered only when the arcade could
     be judged (nowArcade is failure-soft), script included. A [data-moment]
     chip already on screen at load is a fact, not
     news -- prime it silently. A chip that NEWLY appears during a live morph
     is news: toast it, and burst confetti unless motion is reduced. The
     seen-set lives in this closure, which survives morphs (scripts are not
     re-run by patchPage). */
  var seen = {};
  function prime() {
    document.querySelectorAll('[data-moment]').forEach(function (el) { seen[el.getAttribute('data-moment')] = true; });
  }
  function burst(x, y) {
    if (window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;
    var box = document.createElement('div');
    box.className = 'now-confetti';
    box.setAttribute('aria-hidden', 'true');
    for (var i = 0; i < 18; i++) {
      var p = document.createElement('i');
      p.style.setProperty('--cx', ((i * 137) % 100) + '%');
      p.style.setProperty('--cd', (0.6 + ((i * 29) % 40) / 100) + 's');
      p.style.setProperty('--ch', ((i * 47) % 360));
      box.appendChild(p);
    }
    document.body.appendChild(box);
    life.after(function () { box.remove(); }, 1600);
    life.hold(function () { box.remove(); }); // left with the view, the box goes too
  }
  life.on(document, 'seam:content-updated', function () {
    var fresh = [];
    document.querySelectorAll('[data-moment]').forEach(function (el) {
      var id = el.getAttribute('data-moment');
      if (!seen[id]) { seen[id] = true; fresh.push(el); }
    });
    if (!fresh.length) return;
    fresh.forEach(function (el) { el.classList.add('new'); });
    if (window.SeamConsole && window.SeamConsole.flash) window.SeamConsole.flash(fresh[0].textContent.trim());
    burst();
  });
  prime();
});
