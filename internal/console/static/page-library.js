/* The Library's list (templates/library_shared.html): its filter as you
   type (Plans and Tasks load this file for that part of it), a tag of the rail found by typing, and selecting rows to decide them
   together (library_decide.go).

   The filter: the list answers each pause in the typing with the form's own
   address, asked for in place (navigation.js's load, which drops an answer a
   later one overtook), so the match is the server's, the same one Enter
   gives. The first letter adds a history entry and the rest replace it: Back
   leaves the filter in one step. Without this file Enter asks.

   The rail: More under the projects opens the switcher over them. More
   under the tags is a link: the page draws the rest of them in place, with
   a field that keeps the ones holding what is typed, where Enter opens the
   first. With none found, and without this file, the field filters the list.

   Selecting rows.

   A row's box is the selection: it posts with the form as it is, and the bar
   of decisions shows while one is ticked, so both work without this file. Here
   are the ways to tick it from the row (x, shift-click for a range), the count,
   Merge with the memory that stays, and the selection after a live refresh,
   which draws the boxes anew: it is put back by id. A row that changed since
   it was ticked leaves it, and that is said: a decision is only ever over
   what the owner saw. */
SeamConsole.page('page-library.js', function (main, life) {
  'use strict';

  var picked = new Map(); // id -> the value the box had when it was ticked
  var anchor = '';        // where a shift-click's range begins
  var at = 0;             // the place of the first decided row, for the focus after
  var deciding = false;   // a decision is on its way: its landing says the rest

  function form() { return document.getElementById('lib-decide'); }
  function all(css) { return Array.prototype.slice.call(document.querySelectorAll('.lib-decide ' + css)); }
  function boxes() { return all('.ml-pick'); }
  function rows() { return all('a.ml-row'); }
  // A box's value starts with its row's id, and it stands just before the row.
  function idOf(box) { return box.value.split('.')[0]; }
  function rowOf(box) { return document.getElementById('ml-' + idOf(box)); }
  function boxOf(row) {
    var box = row && row.previousElementSibling;
    return box && box.matches('.ml-pick') ? box : null;
  }
  function nameOf(box) {
    var name = rowOf(box).querySelector('.ml-name, .nl-title');
    return name ? name.textContent.trim() : '';
  }
  function here() { return window.SeamRows.at(window.SeamKeys.at()); }

  function tick(box, on) {
    box.checked = on;
    if (on) picked.set(idOf(box), box.value); else picked.delete(idOf(box));
  }

  // draw says what is selected: the count, which decisions a selection with
  // a note in it still takes, and the memories Merge could keep.
  function draw() {
    var bar = form();
    if (!bar) return;
    var on = boxes().filter(function (b) { return b.checked; });
    var notes = on.filter(function (b) { return b.hasAttribute('data-note'); }).length;
    bar.querySelector('[data-bulk-n]').textContent = on.length + ' selected';
    bar.querySelectorAll('[data-bulk-memory]').forEach(function (el) { el.disabled = notes > 0; });
    bar.querySelector('[data-bulk-pick]').hidden = false;
    var merge = bar.querySelector('[data-bulk-merge]');
    if (!merge) return;
    merge.hidden = notes > 0 || on.length < 2;
    var keep = merge.querySelector('select'), was = keep.value;
    keep.disabled = merge.hidden;
    if (merge.hidden) return;
    keep.replaceChildren.apply(keep, on.map(function (b) { return new Option('Keep ' + nameOf(b), idOf(b), false, idOf(b) === was); }));
  }
  function clear() { boxes().forEach(function (b) { tick(b, false); }); picked.clear(); anchor = ''; draw(); }

  // restore puts the selection back on the boxes a refresh drew. What left it
  // is told, not flashed: a decision's Undo goes first.
  function restore() {
    if (deciding) return;
    var left = [], seen = new Map();
    boxes().forEach(function (b) {
      var was = picked.get(idOf(b));
      if (was !== undefined && was !== b.value) { left.push(nameOf(b)); was = undefined; }
      b.checked = was !== undefined;
      if (b.checked) seen.set(idOf(b), was);
    });
    picked = seen;
    draw();
    if (left.length) window.SeamConsole.tell({ text: (left.length === 1 ? left[0] : left.length + ' rows') + ' changed and left the selection' });
  }

  /* ---- The filter, as you type ---------------------------------------------- */

  var QUERY = '.lib-query input[name="q"]';
  var pause = 0;      // the wait after the last letter
  var typed = false;  // this visit to the field already added its history entry
  function ask(form) {
    var url = new URL(form.action, location.href);
    url.search = '';
    new FormData(form).forEach(function (value, key) {
      if (typeof value === 'string' && !(key === 'q' && !value.trim())) url.searchParams.append(key, value);
    });
    var here = new URL(location.href);
    here.searchParams.sort();
    url.searchParams.sort();
    if (url.pathname + url.search === here.pathname + here.search) return;
    window.SeamConsole.load(url.href, { history: typed ? 'replace' : 'push', source: 'query' });
    typed = true;
  }
  life.on(main, 'input', function (e) {
    var input = e.target;
    if (!input.matches || !input.matches(QUERY) || e.isComposing) return;
    // What is being typed is the owner's: an answer that lands late draws
    // the list and leaves the field as it is.
    input.setAttribute('data-live-skip', '');
    life.clear(pause);
    pause = life.after(130, function () { ask(input.form); });
  });
  life.on(main, 'focusout', function (e) {
    if (!e.target.matches || !e.target.matches(QUERY)) return;
    e.target.removeAttribute('data-live-skip');
    typed = false;
  });
  // Enter asks at once, and asks nothing the typing already did.
  life.on(document, 'submit', function (e) {
    var form = e.target;
    if (e.defaultPrevented || !form.matches || !form.matches('form.lib-query') || !main.contains(form)) return;
    e.preventDefault();
    life.clear(pause);
    ask(form);
  }, true);

  /* ---- The rail's tags ------------------------------------------------------ */

  // More draws the rest of the tags through the page's own in-place load,
  // with a field over them; typing in it keeps the tags that hold the text.
  var opened = false;
  function drawTags() {
    var box = main.querySelector('[data-lf-tags]'), find = box && box.querySelector('[data-lf-find]');
    if (!find) return;
    var q = find.value.trim().toLowerCase(), hits = 0;
    box.querySelectorAll('.lf-list .ml-chip').forEach(function (chip) {
      var label = chip.firstChild ? chip.firstChild.nodeValue || '' : '';
      chip.hidden = !!q && label.toLowerCase().indexOf(q) < 0;
      if (!chip.hidden) hits++;
    });
    box.querySelector('[data-lf-none]').hidden = hits > 0;
  }
  life.on(main, 'input', function (e) { if (e.target.matches && e.target.matches('[data-lf-find]')) drawTags(); });
  // Enter in the field opens the first tag it found: the field is a form,
  // so this is its submit and no key is read here. With no tag found the
  // form goes on as it is, and filters the list by the text.
  life.on(main, 'submit', function (e) {
    if (!e.target.matches || !e.target.matches('[data-lf-form]')) return;
    var first = main.querySelector('[data-lf-tags] .lf-list .ml-chip:not([hidden])');
    if (!e.target.querySelector('[data-lf-find]').value.trim()) e.preventDefault();
    else if (first) { e.preventDefault(); first.click(); }
  });
  life.on(main, 'click', function (e) {
    if (e.target.closest('[data-lf-projects]')) {
      var pick = main.querySelector('.lib-rail3 details[data-scope] > summary');
      if (pick) pick.click();
    }
    opened = !!e.target.closest('[data-lf-all]');
  });
  life.on(document, 'seam:content-updated', function () {
    drawTags();
    var find = opened && main.querySelector('[data-lf-find]');
    opened = false;
    if (find) find.focus({ preventScroll: true });
  });

  /* ---- Selecting rows --------------------------------------------------------- */

  life.on(main, 'change', function (e) {
    if (!e.target.matches('.ml-pick')) return;
    tick(e.target, e.target.checked);
    anchor = idOf(e.target);
    draw();
  });
  // Shift-click selects from the last ticked row to this one, as the row it
  // was pressed on is set; the browser's own shift-click opens a window. A box
  // pressed with the pointer hands the focus to its row, where the keys act.
  life.on(main, 'click', function (e) {
    var box = e.target.closest('.ml-pick');
    var row = box ? rowOf(box) : e.target.closest('.lib-decide a.ml-row');
    if (!row || e.metaKey || e.ctrlKey || e.altKey) return;
    if (!e.shiftKey) { if (box && e.detail) row.focus({ preventScroll: true }); return; }
    var list = boxes(), to = box || boxOf(row);
    if (!to) return;
    var on = box ? box.checked : !to.checked;
    var a = list.findIndex(function (b) { return idOf(b) === anchor; }), b = list.indexOf(to);
    if (a < 0) a = b;
    list.slice(Math.min(a, b), Math.max(a, b) + 1).forEach(function (x) { tick(x, on); });
    anchor = idOf(to);
    if (!box) { e.preventDefault(); e.stopPropagation(); }
    row.focus({ preventScroll: true });
    draw();
  }, true);
  life.on(main, 'click', function (e) {
    if (e.target.closest('[data-bulk-all]')) { boxes().forEach(function (b) { tick(b, true); }); draw(); }
    if (e.target.closest('[data-bulk-none]')) { clear(); var r = rows()[0]; if (r) r.focus({ preventScroll: true }); }
  });

  function can() { return boxes().length > 0; }
  life.key({
    key: 'x', group: 'Rows', label: 'Select the row in focus (shift-click selects a range)', page: can,
    when: function () { return !!boxOf(here()); },
    run: function () { var b = boxOf(here()); tick(b, !b.checked); anchor = idOf(b); draw(); }
  });
  life.key({
    key: '.', group: 'Rows', label: 'Decide the selected rows', page: can,
    when: function () { return picked.size > 0; },
    run: function () { form().querySelector('button:not([disabled])').focus(); }
  });
  life.key({
    key: 'Escape', group: 'Rows', label: 'Clear the selection', palette: false, page: can,
    when: function () { return picked.size > 0; },
    run: function () {
      var first = boxes().filter(function (b) { return b.checked; })[0];
      var back = here() || (first && rowOf(first));
      clear();
      if (back) back.focus({ preventScroll: true });
    }
  });

  life.on(document, 'submit', function (e) {
    if (e.defaultPrevented || e.target !== form()) return;
    deciding = true;
    at = Math.max(0, boxes().findIndex(function (b) { return b.checked; }));
  }, true);
  life.on(document, 'seam:submitted', function (e) {
    if (!e.detail || !e.detail.form || e.detail.form.id !== 'lib-decide') return;
    deciding = false;
    if (e.detail.ok) clear(); else restore();
    var list = rows(), row = list[Math.min(at, list.length - 1)];
    if (row) row.focus({ preventScroll: true });
  });
  life.on(document, 'seam:content-updated', restore);
  // Back brings a ticked box back with the page: it counts.
  boxes().forEach(function (b) { if (b.checked) picked.set(idOf(b), b.value); });
  draw();
});
