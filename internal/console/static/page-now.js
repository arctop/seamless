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
