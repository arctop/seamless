SeamConsole.page('page-session.js', function (main, life) {
  /* The shared IX module auto-formats the server-rendered request/response bodies
     (enhance) on load; here we wire the kind filter, reusing the shared IX
     helpers so it matches the live feed. */
  if (!window.IX) return;
  var feed = document.getElementById('ix-sfeed');
  var kinds = document.getElementById('ix-skinds');
  window.IX.wireKindFilter(kinds, feed);
});
SeamConsole.page('page-session.js', function (main, life) {
  /* The timeline is folded: a link to it, or an address that names it, opens it. */
  var fold = document.getElementById('session-timeline');
  if (!fold) return;
  function open() { if (location.hash === '#session-timeline') fold.open = true; }
  life.on(document, 'click', function (e) {
    if (e.target.closest && e.target.closest('a[href="#session-timeline"]')) fold.open = true;
  });
  life.on(window, 'hashchange', open);
  open();
});
SeamConsole.page('page-session.js', function (main, life) {
  /* Proportional timeline -> trace. Clicking a block takes the reader to the
     first event under it. Deliberately NOT scrollIntoView: this page nests the
     trace inside a two-column layout, and scrollIntoView walks every
     scrollable ancestor, yanking the whole layout sideways to satisfy the
     horizontal axis nobody asked about. Setting scrollTop on the one container
     that actually scrolls moves only what should move. */
  var track = document.querySelector('.ptl-track');
  if (!track) return;
  function scroller(el) {
    for (var n = el.parentElement; n; n = n.parentElement) {
      var s = getComputedStyle(n).overflowY;
      if ((s === 'auto' || s === 'scroll') && n.scrollHeight > n.clientHeight + 1) return n;
    }
    return document.scrollingElement || document.documentElement;
  }
  function go(id) {
    var row = document.getElementById(id) || document.querySelector('[data-id="' + id + '"]');
    if (!row) return;
    var box = scroller(row);
    var top = box === (document.scrollingElement || document.documentElement)
      ? row.getBoundingClientRect().top + box.scrollTop
      : row.getBoundingClientRect().top - box.getBoundingClientRect().top + box.scrollTop;
    box.scrollTop = Math.max(0, top - 24);
    row.classList.add('ix-located');
    life.after(function () { row.classList.remove('ix-located'); }, 3400);
  }
  track.addEventListener('click', function (e) {
    var a = e.target.closest ? e.target.closest('a[data-ptl-anchor]') : null;
    if (!a) return;
    e.preventDefault();
    go(a.getAttribute('data-ptl-anchor'));
  });
});
