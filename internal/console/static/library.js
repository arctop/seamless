/* Library-style screens (the Gardener, Labs and Trials, and any screen that
   keeps the rail): a grouped rail on the left and a document reader on the
   right. Every rail item is a real server-rendered link; this module
   upgrades clicks to an in-place reader swap (?reader=1 fragment +
   history.pushState of the item's canonical URL) so the document and rail
   keep their scroll positions and the switch is instant. j / k move the
   selection; on the Gardener, a applies and x dismisses the proposal in
   focus, and only that one (the decision contract, follow.go). The
   delegated handlers stay inert without #lib-reader, but can enhance one
   inserted by an in-place mutation response later.

   The Memories list (library_shared.html, [data-ml-list]: one full-width
   list, no rail and no reader) takes j and k to move a focus ring through
   its rows, and Enter to open the focused row's own page; the Notes list
   draws the same rows, and the Tasks list's (tasks.html) take the row's
   title link (a[data-list-row]). An action that lands on a row inside a
   folded group opens the fold, unless the focus went to the row that took
   its place. Esc in the page's filter gives the focus back.

   On an item's own page (item_shared.html: a memory, a note or a task alone,
   no rail), k and j open the previous and next item of the list it is in by
   pressing the page's own links, which load in place (navigation.js); and
   Waits on someone... in a task's title row opens its form below. */
(function () {
  'use strict';

  // Re-queried lazily: the SSE live client can morph the rail in place.
  function items() { return Array.prototype.slice.call(document.querySelectorAll('.lib-rail .rail-item')); }
  function readerEl() { return document.getElementById('lib-reader'); }
  // The Gardener's reader carries its decision keys: a press of the key
  // presses its button (button[data-reader-key]). No other library screen
  // has any, and a/x mean nothing there.
  function gardenerPage() { return !!document.querySelector('.lib-page[data-library="gardener"]'); }
  function readerKeyButton(key) {
    var el = readerEl();
    var btn = el ? el.querySelector('button[data-reader-key="' + key + '"]') : null;
    return btn && !btn.disabled && btn.form ? btn : null;
  }
  // A decision key acts only on the row in focus: the rail's selected row,
  // whose proposal the reader shows, or the reader itself. With the focus
  // anywhere else (the body, the sidebar, a filter, another row) a and x do
  // nothing.
  function selectedItem() { return document.querySelector('.lib-rail .rail-item.selected'); }
  function rowHasFocus() {
    var ae = document.activeElement;
    if (!ae || ae === document.body || !ae.closest) return false;
    var el = readerEl();
    if (el && el.contains(ae)) return true;
    var row = ae.closest('.lib-rail .rail-item');
    return !!row && row.classList.contains('selected');
  }
  // The reader's strip names the decision keys only while they would act.
  function syncKeyHint() {
    var keys = document.querySelector('.reader-nav [data-decision-keys]');
    var on = rowHasFocus();
    if (keys && keys.hidden === on) keys.hidden = !on;
  }
  document.addEventListener('focusin', syncKeyHint);
  document.addEventListener('focusout', function () { setTimeout(syncKeyHint, 0); });
  // Where the reader's items live (data-base). Where the pane at rest has an
  // address outside it (Home's briefing at /console/), data-rest names it.
  function basePath() {
    var el = readerEl();
    return el ? el.getAttribute('data-base') || '' : '';
  }
  function pathOf(href) {
    try { return new URL(href, location.origin).pathname; } catch (e) { return href; }
  }
  // The group header is sticky inside the rail, so "visible" starts below it --
  // an item scrolled to the rail's top edge would sit hidden under its header.
  function stickyTop(a) {
    var group = a.closest('.rail-group');
    var head = group && group.querySelector('.rail-group-hd');
    return head ? head.offsetHeight : 0;
  }
  // Scroll the rail's list (never the page) to show the item. Stepping (j/k,
  // clicks) moves only as far as needed; a fresh page centers the selection so
  // it never parks against an edge with its neighbors out of view.
  function revealInRail(a, center) {
    var disclosure = a.closest ? a.closest('details') : null;
    if (disclosure) disclosure.open = true;
    var rail = a.closest('.rail-scroll') || a.closest('.lib-rail');
    if (!rail) return;
    var r = rail.getBoundingClientRect(), b = a.getBoundingClientRect();
    if (center) {
      if (rail.scrollHeight > rail.clientHeight) rail.scrollTop += (b.top - r.top) - (r.height - b.height) / 2;
      return;
    }
    var top = r.top + 8 + stickyTop(a);
    if (b.top < top) rail.scrollTop += b.top - top;
    else if (b.bottom > r.bottom - 8) rail.scrollTop += b.bottom - r.bottom + 8;
  }
  // A screen whose pane says something with no row selected has a link to it
  // (Home's briefing: a[data-lib-rest]), which is current while none is.
  function restLink() { return document.querySelector('.lib-rail a[data-lib-rest]'); }
  function atRest() {
    var rest = restLink();
    return rest && rest.getAttribute('aria-current') === 'page' ? rest : null;
  }
  function mark(href) {
    var p = pathOf(href);
    var sel = null;
    var rest = restLink();
    if (rest) {
      if (pathOf(rest.getAttribute('href')) === p) rest.setAttribute('aria-current', 'page');
      else rest.removeAttribute('aria-current');
    }
    items().forEach(function (a) {
      var on = pathOf(a.getAttribute('href')) === p;
      a.classList.toggle('selected', on);
      if (on) { a.setAttribute('aria-current', 'page'); sel = a; }
      else { a.removeAttribute('aria-current'); }
    });
    return sel;
  }
  function selectedIndex(list) {
    var idx = -1;
    list.forEach(function (a, i) { if (a.classList.contains('selected')) idx = i; });
    return idx;
  }
  function updateReaderNav() {
    var el = readerEl();
    if (!el) return;
    var nav = el.querySelector('.reader-nav');
    if (!nav) return;
    var list = items(), idx = selectedIndex(list), sel = idx >= 0 ? list[idx] : null;
    var noun = el.getAttribute('aria-label') || 'Item';
    var context = sel && sel.getAttribute('data-context');
    var rest = atRest();
    nav.querySelector('.reader-location').textContent = rest ? rest.textContent.trim() : noun + (context ? ' / ' + context : '');
    nav.querySelector('.reader-index').textContent = idx >= 0 ? (idx + 1) + ' of ' + list.length : list.length + (list.length === 1 ? ' item' : ' items');
    var prev = nav.querySelector('[data-reader-step="-1"]');
    var next = nav.querySelector('[data-reader-step="1"]');
    prev.disabled = idx <= 0;
    next.disabled = (idx < 0 && !rest) || idx >= list.length - 1;
  }
  function ensureReaderNav() {
    var el = readerEl();
    if (!el) return;
    var nav = el.querySelector('.reader-nav');
    if (!nav) {
      nav = document.createElement('nav');
      nav.id = 'reader-nav';
      nav.className = 'reader-nav';
      nav.setAttribute('aria-label', 'Reader navigation');
      nav.setAttribute('data-live-skip', '');

      var copy = document.createElement('div');
      copy.className = 'reader-nav-copy';
      var locationLabel = document.createElement('span');
      locationLabel.className = 'reader-location';
      var indexLabel = document.createElement('span');
      indexLabel.className = 'reader-index';
      copy.appendChild(locationLabel);
      copy.appendChild(indexLabel);

      var actions = document.createElement('div');
      actions.className = 'reader-nav-actions';
      var hint = document.createElement('span');
      hint.className = 'reader-keyhint';
      hint.innerHTML = '<kbd>k</kbd> previous <kbd>j</kbd> next' +
        (gardenerPage() && readerKeyButton('a') ? '<span data-decision-keys hidden> <kbd>a</kbd> apply <kbd>x</kbd> dismiss</span>' : '');
      if (gardenerPage()) hint.title = 'a and x act on the row in focus';
      var prev = document.createElement('button');
      prev.className = 'reader-step';
      prev.type = 'button';
      prev.textContent = '\u2190';
      prev.title = 'Previous item (k)';
      prev.setAttribute('aria-label', 'Previous item');
      prev.setAttribute('data-reader-step', '-1');
      var next = document.createElement('button');
      next.className = 'reader-step';
      next.type = 'button';
      next.textContent = '\u2192';
      next.title = 'Next item (j)';
      next.setAttribute('aria-label', 'Next item');
      next.setAttribute('data-reader-step', '1');
      actions.appendChild(hint);
      actions.appendChild(prev);
      actions.appendChild(next);
      nav.appendChild(copy);
      nav.appendChild(actions);
      el.insertBefore(nav, el.firstChild);
    }
    updateReaderNav();
    syncKeyHint();
  }
  // focus: the row the step selects takes the focus (the Gardener).
  function stepSelection(delta, focus) {
    var list = items();
    if (!list.length) return;
    var idx = selectedIndex(list);
    var next = idx === -1 ? 0 : idx + delta;
    if (next < 0 || next >= list.length) return;
    load(list[next].getAttribute('href'), true, focus);
  }
  // The page draws its sort and grouping links (data-lib-here) for the item
  // open when it loaded. After a swap they follow the item now in the reader,
  // each keeping its own query, so a sort never snaps the reader back; the
  // star's way back (data-lib-next) is the URL the reader is on, filters and
  // all. A later live refresh draws the same links from the server.
  function followReader(href) {
    var here;
    try { here = new URL(href, location.origin); } catch (e) { return; }
    document.querySelectorAll('.lib-page a[data-lib-here]').forEach(function (a) {
      try { a.setAttribute('href', here.pathname + new URL(a.getAttribute('href'), location.origin).search); } catch (e) {}
    });
    var el = readerEl();
    if (el) el.querySelectorAll('input[data-lib-next]').forEach(function (input) { input.value = here.pathname + here.search; });
  }
  // Only the newest read is drawn, and none after its view was left.
  var asked = 0;
  function load(href, push, focus) {
    var url = href + (href.indexOf('?') >= 0 ? '&' : '?') + 'reader=1';
    var mine = ++asked, view = window.SeamConsole.view();
    fetch(url, { credentials: 'same-origin', signal: view })
      .then(function (r) { if (!r.ok) throw new Error('http ' + r.status); return r.text(); })
      .then(function (html) {
        var el = readerEl();
        if (!el || mine !== asked) return;
        el.innerHTML = html;
        if (window.IX && window.IX.enhance) { try { window.IX.enhance(el); } catch (e) {} }
        if (push) { try { history.pushState({ lib: 1 }, '', href); } catch (e) {} }
        followReader(href);
        var sel = mark(href);
        if (sel) {
          var t = sel.getAttribute('data-title');
          if (t && window.SeamConsole) window.SeamConsole.title(t + ' · Seamless');
          revealInRail(sel);
          if (focus) sel.focus({ preventScroll: true });
        }
        var rest = atRest();
        if (rest && window.SeamConsole) window.SeamConsole.title(rest.getAttribute('data-title') + ' · Seamless');
        ensureReaderNav();
      })
      .catch(function () {
        if (view.aborted || mine !== asked) return;
        // Keep the current reader intact. A fetch failure is not permission to
        // turn a data update into a document navigation.
        if (window.SeamConsole) window.SeamConsole.flash('Could not update the reader. The current data is unchanged.', 'error');
      });
  }

  document.addEventListener('click', function (e) {
    var step = e.target.closest ? e.target.closest('[data-reader-step]') : null;
    if (step) {
      e.preventDefault();
      if (!step.disabled) stepSelection(parseInt(step.getAttribute('data-reader-step'), 10));
      return;
    }
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button === 1) return;
    var a = e.target.closest ? e.target.closest('a[href]') : null;
    if (!a) return;
    // A copy button inside a row copies; it does not open the row. The button
    // sits inside the anchor, so ask the click's target, not the anchor.
    if (e.target.closest('.copy-btn')) return;
    var inRail = !!a.closest('.lib-rail') && a.classList.contains('rail-item');
    // Inside the reader, links to siblings of the same entity (e.g. a
    // supersession neighbor) swap in place too; everything else navigates.
    var el = readerEl();
    var base = basePath();
    var inReader = el && el.contains(a) && base && pathOf(a.getAttribute('href')).indexOf(base + '/') === 0;
    if (!inRail && !inReader && !a.matches('a[data-lib-rest]')) return;
    e.preventDefault();
    // The chosen row takes the focus the decision keys read: a click does
    // not give a link the focus in every browser.
    load(a.getAttribute('href'), true, gardenerPage());
  });

  // Browser Back/Forward across swapped selections.
  window.addEventListener('popstate', function () {
    // A filter/sort history step needs the whole server-rendered view patched;
    // the shared navigation client owns it. Reader-only history stays cheap.
    if (window.SeamConsole && window.SeamConsole.needsView(location.href)) return;
    var base = basePath();
    if (base && (location.pathname.indexOf(base) === 0 || location.pathname === readerEl().getAttribute('data-rest'))) load(location.pathname + location.search, false);
  });

  // An action posted from a list lands on its row's #anchor (navigation.js
  // scrolls to it once the page is patched and the address set). A row in
  // a folded group has no box to scroll to: open the fold, then show the
  // row. Only a mutation's landing does this; a live refresh leaves the
  // owner's folds as they are.
  document.addEventListener('seam:content-updated', function (e) {
    if (!e.detail || e.detail.source !== 'mutation') return;
    setTimeout(function () {
      // The focus went to the row that took the decided row's place: stay.
      if (keptPlace) { keptPlace = false; return; }
      var id;
      try { id = decodeURIComponent(location.hash.slice(1)); } catch (err) { return; }
      var row = id ? document.getElementById(id) : null;
      var fold = row && row.closest ? row.closest('.main [data-ml-list] details:not([open])') : null;
      if (!fold) return;
      fold.open = true;
      row.scrollIntoView({ block: 'start' });
      var link = fellFocus() ? firstFocus(row) : null;
      if (link) link.focus({ preventScroll: true });
    }, 0);
  });

  /* ---- Focus after a decision (the decision contract, follow.go) ------------ */

  // A decision takes its button away, and the focus with it: left alone it
  // falls to the body. So a focus that fell goes, in this order: on a screen
  // with a rail, to the row the reader now shows; to the decided row's own
  // place, where the row is still there; to the row that took its place in
  // its list (the next gate: keptPlace); to the row the
  // landing names; to the page. A form that saves at once keeps shell.js's
  // rule, and the reading panel posts its own forms (panel.js).
  var ROW = '[data-row], [data-work-row]';
  var FOCUS = '[data-row][tabindex], a[data-list-row], a[href], summary, button:not([disabled]), input:not([type="hidden"]):not([disabled])';
  var decided = null;     // where the decision in flight was posted from
  var keptPlace = false;
  var keysFrom = 0;       // decision keys are dropped until then
  var KEYS_REST_MS = 400; // a key held, or pressed twice, decides one proposal
  // checkVisibility, where there is one: a closed fold's rows keep their boxes.
  function shown(el) {
    return !!(el && el.isConnected && (el.checkVisibility ? el.checkVisibility() : el.getClientRects().length));
  }
  function firstFocus(el) {
    if (!shown(el)) return null;
    // A marked row takes the focus where the row keys put it (rows.js).
    if (el.hasAttribute('data-row')) el = window.SeamRows.target(el);
    if (el.matches(FOCUS)) return el;
    var all = el.querySelectorAll(FOCUS);
    for (var i = 0; i < all.length; i++) if (shown(all[i])) return all[i];
    return null;
  }
  function fellFocus() {
    var ae = document.activeElement;
    return !ae || ae === document.body || ae.classList.contains('main') || !shown(ae) || !!ae.disabled;
  }
  function rowsIn(list) {
    return Array.prototype.filter.call(list.children, function (el) { return el.id || el.matches(ROW); });
  }
  document.addEventListener('submit', function (e) {
    decided = null;
    keptPlace = false;
    var form = e.target;
    if (e.defaultPrevented || !form || !form.closest || !form.closest('.main') || form.hasAttribute('data-autosave')) return;
    var method = (e.submitter && e.submitter.hasAttribute('formmethod') ? e.submitter.formMethod : form.method || 'get').toLowerCase();
    if (method !== 'post') return;
    var row = form.closest(ROW) || form.closest('.main [id]');
    var list = row ? row.parentNode : null;
    decided = {
      form: form, row: row, id: row ? row.id : '', list: list, at: list ? rowsIn(list).indexOf(row) : -1,
      slot: form.parentNode, rail: !!form.closest('.lib-page')
    };
  });
  document.addEventListener('seam:submitted', function (e) {
    var detail = e.detail || {};
    var d = decided && decided.form === detail.form ? decided : null;
    decided = null;
    if (detail.form && !d) return;
    if (detail.ok && gardenerPage()) keysFrom = Date.now() + KEYS_REST_MS;
    if (!fellFocus()) return;
    var target = null;
    if (!d || d.rail) target = firstFocus(selectedItem());
    if (!target && d && d.row) {
      var row = d.row.isConnected ? d.row : (d.id ? document.getElementById(d.id) : null);
      var list = d.list && d.list.isConnected ? d.list : null;
      if (shown(row) && (!list || row.parentNode === list)) {
        target = (d.slot && d.slot.isConnected && firstFocus(d.slot)) || firstFocus(row);
      } else if (list) {
        var rows = rowsIn(list).filter(shown);
        target = firstFocus(rows[Math.min(d.at, rows.length - 1)]);
        keptPlace = !!target;
      }
      if (!target) target = firstFocus(row);
    }
    if (!target) {
      var id = '';
      try { id = decodeURIComponent(location.hash.slice(1)); } catch (err) {}
      target = (id && firstFocus(document.getElementById(id))) || document.querySelector('.main');
    }
    if (!target) return;
    target.focus({ preventScroll: true });
    if (!target.classList.contains('main')) target.scrollIntoView({ block: 'nearest' });
  });

  /* ---- Esc leaves the page's filter ------------------------------------------ */

  // "/" puts the cursor in the page's filter (search.js). Esc takes it out:
  // back to what had the focus before (the row), or to the page, where j
  // starts from the top. What was typed stays.
  var FILTER = '.main [data-page-filter], .main .lib-query input[name="q"]';
  var filterFrom = null;
  document.addEventListener('focusin', function (e) {
    if (!e.target.matches || !e.target.matches(FILTER)) return;
    filterFrom = e.relatedTarget && e.relatedTarget !== e.target ? e.relatedTarget : null;
  });
  function leaveFilter(e) {
    var at = document.activeElement, main = document.querySelector('.main');
    if (shown(filterFrom)) filterFrom.focus({ preventScroll: true });
    filterFrom = null;
    // What had the focus may take it no longer (the heading a swap gave it
    // to, once the list drew it anew): the page takes it then.
    if (document.activeElement !== at) return;
    if (main) main.focus({ preventScroll: true });
    else at.blur();
  }

  // The library's keys (keys.js; a list's row keys are rows.js's). j / k
  // step the selection through the rail (list order, across groups). While
  // the read-in-place panel is open, j and k are the panel's.
  //
  // On the Gardener, a applies the proposal in focus and x dismisses it,
  // only while its row or the reader has the focus (rowHasFocus). Each
  // submits its reader button, so the in-page confirm (shell.js) still asks
  // before an apply that cannot be undone -- a second a confirms -- and the
  // decision posts like a click. j and k bring the focus with them: the
  // first, pressed with no row in focus, takes the row the reader shows. A
  // held key does not repeat, and a key pressed while a decision is still
  // posting (.main[aria-busy]), or just after one landed (keysFrom), is
  // dropped rather than deciding twice.
  var K = window.SeamKeys;
  function decide(key, label) {
    K.register({
      key: key, group: 'Review', screen: '/console/gardener', label: label, page: gardenerPage,
      when: function () { return gardenerPage() && !!readerKeyButton(key) && rowHasFocus(); },
      run: function () {
        var btn = readerKeyButton(key);
        var main = document.querySelector('.main');
        if (Date.now() < keysFrom || (main && main.getAttribute('aria-busy') === 'true')) return;
        if (btn.form.requestSubmit) btn.form.requestSubmit(btn);
        else btn.click();
      }
    });
  }
  decide('a', 'Apply the row in focus (press again to confirm a change that cannot be undone)');
  decide('x', 'Dismiss the row in focus');
  function rail(key, d, label) {
    K.register({
      key: key, group: 'Readers', label: label, repeat: true, palette: false,
      page: function () { return items().length > 0; }, when: function () { return items().length > 0; },
      run: function () {
        var here = gardenerPage() && !rowHasFocus() ? selectedItem() : null;
        if (here) { here.focus({ preventScroll: true }); revealInRail(here); return; }
        stepSelection(d, gardenerPage());
      }
    });
  }
  rail('j', 1, 'Next item of the rail');
  rail('k', -1, 'Previous item of the rail');
  function itemStep(key, which, label) {
    function link() { return document.querySelector('.item-page a[data-item-step="' + which + '"]'); }
    K.register({
      key: key, group: 'Readers', label: label, palette: false,
      page: function () { return !!link(); }, when: function () { return !!link(); },
      run: function () { link().click(); }
    });
  }
  // An item's own page: k / j press its previous / next link, a plain link
  // the shared navigation client loads in place. A held key does not repeat,
  // and an end of the list (no link) leaves the key alone.
  itemStep('j', 'next', 'Next item, on an item\u2019s own page');
  itemStep('k', 'prev', 'Previous item, on an item\u2019s own page');
  K.register({
    key: 'Escape', typing: true, group: 'Anywhere', label: 'Leave the page\u2019s filter, back to the row', palette: false,
    when: function () { var at = document.activeElement; return !!(at && at.matches && at.matches(FILTER)); },
    run: leaveFilter
  });

  // A task's own page: Waits on someone... in the title row opens the form
  // under the body (#item-wait) and puts the cursor in its first field.
  // Without script the link scrolls to it.
  document.addEventListener('click', function (e) {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button === 1) return;
    var opener = e.target.closest ? e.target.closest('a[data-open-wait]') : null;
    if (!opener) return;
    var box = document.querySelector('#item-wait details[data-task-wait]');
    if (!box) return;
    e.preventDefault();
    box.open = true;
    box.scrollIntoView({ block: 'nearest' });
    var first = box.querySelector('input[name="who"]');
    if (first) first.focus({ preventScroll: true });
  });

  function enhanceReader(initial) {
    if (!readerEl()) return;
    // The list URL auto-opens a default selection server-side; pin its
    // canonical URL so a live refresh cannot choose a different item mid-read.
    // Later full-view patches already canonicalize through navigation.js.
    if (initial) {
      var layout = document.querySelector('.lib-layout');
      var auto = layout && layout.getAttribute('data-auto-url');
      if (auto) { try { history.replaceState(null, '', auto); } catch (e) {} }
    }
    var selected = items().filter(function (a) { return a.classList.contains('selected'); })[0];
    if (selected) revealInRail(selected, initial);
    ensureReaderNav();
  }

  // A fold whose content is worth a read of its own (details[data-fetched])
  // asks for it the first time it opens; closed and opened again after a
  // failure, it asks again. One the live refresh leaves alone (data-live-skip)
  // is read again when the page around it changed.
  function fill(fold, again) {
    var box = fold.open && fold.lastElementChild;
    if (!box || box.dataset.loaded === 'loading' || (box.dataset.loaded && !again)) return;
    box.dataset.loaded = 'loading';
    fetch(fold.dataset.fetched, { headers: { Accept: 'text/html' } })
      .then(function (r) { if (!r.ok) throw new Error('http ' + r.status); return r.text(); })
      .then(function (html) { box.innerHTML = html; box.dataset.loaded = '1'; })
      .catch(function () {
        if (!again) box.textContent = 'Could not load this. Close it and open it again.';
        delete box.dataset.loaded;
      });
  }
  document.addEventListener('toggle', function (e) {
    if (e.target.matches('details[data-fetched]')) fill(e.target);
  }, true);
  document.addEventListener('seam:content-updated', function () {
    document.querySelectorAll('details[data-fetched][open]:has(> [data-live-skip])').forEach(function (f) { fill(f, true); });
  });

  enhanceReader(true);
  document.addEventListener('seam:content-updated', function () { enhanceReader(false); });

  // Live refreshes morph the server-rendered page and can remove this small
  // JS-owned navigation strip. Restore it after any such replacement; the
  // guard makes the observer settle after the single insertion.
  if (window.MutationObserver) {
    var main = document.querySelector('.main');
    if (main) new MutationObserver(function () {
      if (readerEl() && !readerEl().querySelector('.reader-nav')) ensureReaderNav();
    }).observe(main, { childList: true, subtree: true });
  }
})();
