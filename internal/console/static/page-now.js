SeamConsole.page('page-now.js', function (main, life) {
  'use strict';
  life.set('SEAM_LIVE_ALL_KINDS', true); // the Now page IS the transport pulse: refresh on every kind
  /* Lease countdowns. One interval, re-querying every tick so a morph that
     replaced the rows is picked up without any cached node going stale. */
  life.every(function () {
    var now = Date.now();
    document.querySelectorAll('.now-page [data-lease-exp]').forEach(function (el) {
      var exp = Date.parse(el.getAttribute('data-lease-exp'));
      var v = el.querySelector('.v');
      if (isNaN(exp) || !v) return;
      var left = Math.floor((exp - now) / 1000);
      if (left <= 0) {
        if (v.textContent !== 'lapsed') v.textContent = 'lapsed';
        el.classList.add('lease-lapsed');
        el.classList.remove('lease-warn');
        return;
      }
      // Words, as every other lease in the console reads (render.go
      // leaseLeft): "42m left", never "42:07", which reads as a clock time.
      // Written only when it changes: the same words set again repaint the row.
      var words = left >= 86400 ? Math.floor(left / 86400) + 'd left' : left >= 3600 ? Math.floor(left / 3600) + 'h left' :
        left < 60 ? '<1m left' : Math.floor(left / 60) + 'm left';
      if (v.textContent !== words) v.textContent = words;
      el.classList.remove('lease-lapsed');
      el.classList.toggle('lease-warn', left < 300);
    });
  }, 1000);
});
SeamConsole.page('page-now.js', function (main, life) {
  'use strict';
  /* Plans rail chevrons: all state lives in the scroll position or is recomputed by sync(); listeners
     are delegated because the live morph can replace the rail's nodes. */
  function parts() {
    var rail = document.querySelector('[data-now-rail]');
    if (!rail) return null;
    var sec = rail.closest('.now-zone');
    return {
      rail: rail,
      nav: sec && sec.querySelector('.now-rail-nav'),
      prev: sec && sec.querySelector('[data-now-prev]'),
      next: sec && sec.querySelector('[data-now-next]')
    };
  }
  function sync() {
    var p = parts();
    if (!p || !p.nav) return;
    var overflow = p.rail.scrollWidth - p.rail.clientWidth > 4;
    p.nav.hidden = !overflow;
    if (!overflow) return;
    if (p.prev) p.prev.disabled = p.rail.scrollLeft <= 2;
    if (p.next) p.next.disabled = p.rail.scrollLeft >= p.rail.scrollWidth - p.rail.clientWidth - 2;
  }
  life.on(document, 'click', function (e) {
    var btn = e.target.closest && e.target.closest('[data-now-prev], [data-now-next]');
    if (!btn) return;
    var p = parts();
    if (!p) return;
    var reduce = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    var dir = btn.hasAttribute('data-now-next') ? 1 : -1;
    p.rail.scrollBy({ left: dir * Math.max(p.rail.clientWidth * 0.9, 200), behavior: reduce ? 'auto' : 'smooth' });
  });
  life.on(document, 'scroll', function (e) {
    if (e.target && e.target.nodeType === 1 && e.target.hasAttribute('data-now-rail')) sync();
  }, true);
  life.on(window, 'resize', sync);
  life.on(window, 'load', sync);
  life.on(document, 'seam:content-updated', sync);
  sync();
});
