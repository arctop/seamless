SeamConsole.page('page-session.js', function (main, life) {
  /* The timeline is folded, and its rows are fetched the first time it opens:
     by a press, a link to it, or an address that names it. The shared IX module
     filters them by kind, as it does the live feed's. A row's request and
     answer are its event's (/console/events/{id}), fetched when it opens. */
  var fold = document.getElementById('session-timeline');
  if (!fold) return;
  var box = fold.querySelector('[data-timeline]');
  function fetched(url) {
    return fetch(url, { credentials: 'same-origin', headers: { Accept: 'text/html' } })
      .then(function (r) { if (!r.ok) throw new Error('http ' + r.status); return r.text(); });
  }
  function load() {
    if (!box || box.getAttribute('data-loaded')) return;
    box.setAttribute('data-loaded', 'loading');
    fetched(box.getAttribute('data-timeline')).then(function (html) {
      box.innerHTML = html;
      box.setAttribute('data-loaded', '1');
      if (window.IX) window.IX.wireKindFilter(document.getElementById('ix-skinds'), document.getElementById('ix-sfeed'));
      wireTrack(box.querySelector('.ptl-track'));
    }).catch(function () {
      box.innerHTML = '<p class="kit-empty">Could not load the timeline. Close it and open it again.</p>';
      box.removeAttribute('data-loaded');
    });
  }
  life.on(fold, 'toggle', function (e) {
    if (e.target === fold) { if (fold.open) load(); return; }
    var row = e.target.closest('.ix-row'), body = row && row.open && row.querySelector('.ix-body[data-event]');
    if (!body || body.getAttribute('data-loaded')) return;
    body.setAttribute('data-loaded', 'loading');
    fetched(body.getAttribute('data-event')).then(function (html) {
      body.innerHTML = html;
      body.setAttribute('data-loaded', '1');
      if (window.IX) window.IX.enhance(body);
    }).catch(function () {
      body.textContent = 'Could not load this event. Close the row and open it again.';
      body.removeAttribute('data-loaded');
    });
  }, true);
  function open() { if (location.hash === '#session-timeline') fold.open = true; }
  life.on(document, 'click', function (e) {
    if (e.target.closest && e.target.closest('a[href="#session-timeline"]')) fold.open = true;
  });
  life.on(window, 'hashchange', open);
  open();
  if (fold.open) load();

  /* Proportional timeline -> trace. Clicking a block takes the reader to the
     first event under it. Deliberately NOT scrollIntoView: this page nests the
     trace inside a two-column layout, and scrollIntoView walks every
     scrollable ancestor, yanking the whole layout sideways to satisfy the
     horizontal axis nobody asked about. Setting scrollTop on the one container
     that actually scrolls moves only what should move. */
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
  function wireTrack(track) {
    if (!track) return;
    track.addEventListener('click', function (e) {
      var a = e.target.closest ? e.target.closest('a[data-ptl-anchor]') : null;
      if (!a) return;
      e.preventDefault();
      go(a.getAttribute('data-ptl-anchor'));
    });
  }
});
