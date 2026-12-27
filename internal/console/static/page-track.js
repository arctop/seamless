SeamConsole.page('page-track.js', function (main, life) {
  /* The step track's readout (work_track.go's stepTrack): a plan's steps as
     one picture, a cell a step. The picture is the server's and is whole
     without this file. Here the cell under the pointer, or under the arrow
     keys while the track has the focus, is outlined and named: its title and
     its state in the task words. A click, or Enter, opens that step in the
     reading panel (its own page without one).

     The titles are not in the page: a track names where they are (data-src,
     a JSON list in the cells' order) and they are asked for once, when the
     track is first reached. Until they arrive a cell says its state alone.
     Every listener is delegated from the document and every node is looked
     up again, so a live refresh that redraws a track leaves nothing stale. */
  var TRACK = '.trk[data-src]';
  var WORDS = { d: 'done', x: 'dropped', l: 'in progress', o: 'no live claim', w: 'waiting on you', r: 'ready', p: 'waiting on others', b: 'blocked' };
  var loaded = {};  // src -> the cells, or 'loading'
  var cur = null, tip = null;
  var at = { track: null, i: -1 };

  function cellsOf(track) { return track.getAttribute('data-cells') || ''; }
  function colsOf(track) { return Math.max(1, parseInt(track.getAttribute('data-cols'), 10) || 1); }
  function rowsOf(track) { return Math.max(1, Math.ceil(cellsOf(track).length / colsOf(track))); }

  function load(track) {
    var src = track.getAttribute('data-src');
    if (!src || loaded[src]) return;
    loaded[src] = 'loading';
    fetch(src, { credentials: 'same-origin', headers: { Accept: 'application/json' }, signal: life.view() })
      .then(function (r) { if (!r.ok) throw new Error('http ' + r.status); return r.json(); })
      .then(function (data) {
        loaded[src] = (data && data.cells) || [];
        if (at.track && at.track.isConnected && at.track.getAttribute('data-src') === src) show(at.track, at.i);
      })
      .catch(function () { delete loaded[src]; }); // the next reach asks again
  }
  function cell(track, i) {
    var list = loaded[track.getAttribute('data-src')];
    return Array.isArray(list) ? list[i] : null;
  }

  // The outline and the label are one pair of nodes for the page, moved into
  // the track they speak for.
  function parts(track) {
    if (!cur) {
      cur = document.createElement('span');
      cur.className = 'trk-cur';
      cur.setAttribute('aria-hidden', 'true');
      tip = document.createElement('span');
      tip.className = 'trk-tip';
      tip.setAttribute('role', 'status');
    }
    if (cur.parentNode !== track) { track.appendChild(cur); track.appendChild(tip); }
  }
  function hide() {
    if (cur && cur.parentNode) cur.parentNode.removeChild(cur);
    if (tip && tip.parentNode) tip.parentNode.removeChild(tip);
    at = { track: null, i: -1 };
  }
  function show(track, i) {
    var states = cellsOf(track), n = states.length;
    if (i < 0 || i >= n) { hide(); return; }
    var cols = colsOf(track), rows = rowsOf(track);
    var svg = track.querySelector('.trk-svg');
    if (!svg) return;
    parts(track);
    at = { track: track, i: i };
    // An svg has no offsetLeft or clientWidth: both boxes are measured, and
    // the cell is placed in the track's own box.
    var col = i % cols, row = Math.floor(i / cols);
    var box = svg.getBoundingClientRect(), frame = track.getBoundingClientRect();
    var x0 = box.left - frame.left, y0 = box.top - frame.top;
    var w = box.width / cols, h = box.height / rows;
    cur.style.left = (x0 + col * w - 2) + 'px';
    cur.style.top = (y0 + row * h - 2) + 'px';
    cur.style.width = Math.max(8, w + 2) + 'px';
    cur.style.height = (h + 4) + 'px';
    var c = cell(track, i);
    tip.textContent = '';
    var b = document.createElement('b');
    b.textContent = c ? c[1] : 'Step ' + (i + 1) + ' of ' + n;
    var s = document.createElement('span');
    s.textContent = (c && c[2]) || WORDS[states.charAt(i)] || '';
    tip.appendChild(b);
    tip.appendChild(s);
    // The label stands over its cell, kept inside the track's width.
    var mid = x0 + (col + 0.5) * w;
    var half = tip.offsetWidth / 2;
    var left = Math.min(Math.max(0, mid - half), Math.max(0, frame.width - tip.offsetWidth));
    tip.style.left = left + 'px';
    tip.style.bottom = (frame.height - (y0 + row * h) + 7) + 'px';
  }
  function indexAt(track, e) {
    var svg = track.querySelector('.trk-svg');
    if (!svg) return -1;
    var box = svg.getBoundingClientRect();
    if (!box.width || !box.height) return -1;
    var cols = colsOf(track), rows = rowsOf(track);
    var col = Math.floor((e.clientX - box.left) / box.width * cols);
    var row = Math.floor((e.clientY - box.top) / box.height * rows);
    if (col < 0 || col >= cols || row < 0 || row >= rows) return -1;
    var i = row * cols + col;
    return i < cellsOf(track).length ? i : -1;
  }
  function open(track, i) {
    var c = cell(track, i);
    if (!c) { load(track); return; }
    var href = '/console/tasks/' + encodeURIComponent(c[0]);
    if (!window.SeamPanel || !window.SeamPanel.open(href, track)) window.SeamConsole.go(href);
  }
  function trackOf(el) { return el && el.closest ? el.closest(TRACK) : null; }

  // A step that closes while the page is open lands: its cell, and the count
  // beside it, flash once when a refresh draws it closed. What closed is the
  // end of the track's closed run (planTrackSteps), so the cells between the
  // count this page last drew and the new one are the ones that landed.
  var WON_MS = 900;
  var closedOf = {}; // src -> how many of its cells were closed when last drawn
  function closedIn(track) { return cellsOf(track).replace(/[^dx]/g, '').length; }
  function landed(track, from, to) {
    var svg = track.querySelector('.trk-svg');
    if (!svg) return;
    var cols = colsOf(track), rows = rowsOf(track);
    var box = svg.getBoundingClientRect(), frame = track.getBoundingClientRect();
    for (var i = from; i < Math.min(to, from + 24); i++) {
      var el = document.createElement('i');
      el.className = 'trk-won';
      el.setAttribute('aria-hidden', 'true');
      el.style.left = (box.left - frame.left + (i % cols) * box.width / cols) + 'px';
      el.style.top = (box.top - frame.top + Math.floor(i / cols) * box.height / rows) + 'px';
      el.style.width = Math.max(4, box.width / cols) + 'px';
      el.style.height = (box.height / rows) + 'px';
      track.appendChild(el);
    }
    var fig = track.parentNode.querySelector('.wk-plan-num b, .wk-cock-fig strong');
    if (fig) fig.setAttribute('data-ticked', '');
    life.after(function () {
      Array.prototype.forEach.call(track.querySelectorAll('.trk-won'), function (el) { el.remove(); });
      if (fig) fig.removeAttribute('data-ticked');
    }, WON_MS);
  }
  function compare() {
    document.querySelectorAll(TRACK).forEach(function (track) {
      var src = track.getAttribute('data-src');
      var now = closedIn(track), was = closedOf[src];
      closedOf[src] = now;
      if (was !== undefined && now > was) landed(track, was, now);
    });
  }
  life.on(document, 'seam:content-updated', compare);
  compare();

  life.on(document, 'pointermove', function (e) {
    var track = trackOf(e.target);
    if (!track) { if (at.track && document.activeElement !== at.track) hide(); return; }
    load(track);
    var i = indexAt(track, e);
    if (i < 0) { if (document.activeElement !== track) hide(); return; }
    if (at.track !== track || at.i !== i) show(track, i);
  });
  life.on(document, 'pointerdown', function (e) {
    // A touch has no hover: the first touch of a cell names it, the click
    // that follows opens it.
    var track = trackOf(e.target);
    if (!track || e.pointerType === 'mouse') return;
    load(track);
    var i = indexAt(track, e);
    if (i >= 0) show(track, i);
  });
  life.on(document, 'click', function (e) {
    var track = trackOf(e.target);
    if (!track || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button === 1) return;
    var i = indexAt(track, e);
    if (i < 0) return;
    e.preventDefault();
    show(track, i);
    open(track, i);
  });
  life.on(document, 'focusin', function (e) {
    var track = trackOf(e.target);
    if (!track || e.target !== track) return;
    load(track);
    if (at.track !== track) {
      // The keys start at the first step still open: what the eye looks for.
      var first = cellsOf(track).search(/[^dx]/);
      show(track, first < 0 ? 0 : first);
    }
  });
  life.on(document, 'focusout', function (e) {
    if (trackOf(e.target) === e.target && at.track === e.target) hide();
  });
  // The track reads its own keys (data-own-keys, keys.js): the arrows walk
  // the cells, Home and End reach the ends, Enter opens the step.
  life.on(document, 'keydown', function (e) {
    var track = e.target && e.target.matches && e.target.matches(TRACK) ? e.target : null;
    if (!track || e.metaKey || e.ctrlKey || e.altKey) return;
    var n = cellsOf(track).length, cols = colsOf(track);
    var i = at.track === track ? at.i : 0;
    switch (e.key) {
      case 'ArrowRight': i = Math.min(n - 1, i + 1); break;
      case 'ArrowLeft': i = Math.max(0, i - 1); break;
      case 'ArrowDown': i = Math.min(n - 1, i + cols); break;
      case 'ArrowUp': i = Math.max(0, i - cols); break;
      case 'Home': i = 0; break;
      case 'End': i = n - 1; break;
      case 'Enter': case ' ':
        e.preventDefault();
        open(track, i);
        return;
      default: return;
    }
    e.preventDefault();
    show(track, i);
  });
  // A live refresh may redraw the track under the outline: it goes with it.
  life.on(document, 'seam:content-updated', function () {
    if (at.track && !at.track.isConnected) hide();
  });
  return hide;
});
