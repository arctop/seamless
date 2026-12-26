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

   The Memories list (memories.html, [data-ml-list]: one full-width list, no
   rail and no reader) takes j and k to move a focus ring through its rows,
   and Enter to open the focused row's own page. The Notes list draws the
   same rows. The Tasks list's rows (tasks.html) are no link themselves, so
   each can hold its action's form: j, k and Enter take the row's title link
   (a[data-list-row]) the same way. An action that lands on a row inside a
   folded group (the Tasks list's Recently closed) opens the fold, so the
   row it moved to shows, unless the focus went to the row that took its
   place. Esc in the page's filter gives the focus back.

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
  function mark(href) {
    var p = pathOf(href);
    var sel = null;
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
    nav.querySelector('.reader-location').textContent = noun + (context ? ' / ' + context : '');
    nav.querySelector('.reader-index').textContent = idx >= 0 ? (idx + 1) + ' of ' + list.length : list.length + ' items';
    var prev = nav.querySelector('[data-reader-step="-1"]');
    var next = nav.querySelector('[data-reader-step="1"]');
    prev.disabled = idx <= 0;
    next.disabled = idx < 0 || idx >= list.length - 1;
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
  function load(href, push, focus) {
    var url = href + (href.indexOf('?') >= 0 ? '&' : '?') + 'reader=1';
    fetch(url, { credentials: 'same-origin' })
      .then(function (r) { if (!r.ok) throw new Error('http ' + r.status); return r.text(); })
      .then(function (html) {
        var el = readerEl();
        if (!el) return;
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
        ensureReaderNav();
      })
      .catch(function () {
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
    if (!inRail && !inReader) return;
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
    if (base && location.pathname.indexOf(base) === 0) load(location.pathname + location.search, false);
  });

  // A key the shell already holds this instant: the second key of a g-chord
  // (shell.js shows .chord-hint while it waits: g x is Trials, g k
  // Approvers), or any key while the palette or the shortcut sheet is open.
  // This listener runs before the shell's, so it has to step aside itself.
  function shellHoldsKey() {
    if (document.querySelector('.chord-hint')) return true;
    if (window.SeamPanel && window.SeamPanel.isOpen()) return true;
    var ids = ['cmdk', 'keys'];
    for (var i = 0; i < ids.length; i++) {
      var el = document.getElementById(ids[i]);
      if (el && !el.hidden) return true;
    }
    return false;
  }

  // The Memories list's rows, in the order the page draws them: each row a
  // link (a.ml-row), or, on a list whose rows are no links (the Tasks
  // list), each row's title link (a[data-list-row]). A page draws one kind.
  var LIST_ROW = 'a.ml-row, a[data-list-row]';
  function listRows() {
    var rows = Array.prototype.slice.call(document.querySelectorAll('.main [data-ml-list] a.ml-row'));
    if (rows.length) return rows;
    return Array.prototype.slice.call(document.querySelectorAll('.main [data-ml-list] a[data-list-row]'));
  }
  function listRowOf(el) {
    var row = el && el.closest ? el.closest(LIST_ROW) : null;
    return row && row.closest('[data-ml-list]') ? row : null;
  }
  // The row el sits in: itself, or the title link of the row that holds el
  // (its action, its id chip). j and k count from it, so Tab into a row's
  // action keeps the row's place; Enter still presses the action.
  function listRowAt(el) {
    var row = listRowOf(el);
    if (row || !el || !el.closest) return row;
    var holder = el.closest('[data-ml-list] [data-work-row]');
    return holder ? holder.querySelector('a[data-list-row]') : null;
  }
  // The row the focus ring was last on: a live refresh that replaces its
  // node (a memory moved to another day) puts the ring back on it.
  var listFocus = '';
  document.addEventListener('focusin', function (e) {
    var row = listRowAt(e.target);
    listFocus = row ? row.id : '';
  });
  function focusRow(row) {
    row.focus({ preventScroll: true });
    row.scrollIntoView({ block: 'nearest' });
  }
  // j / k on a list: the next or previous row from the focused one, or the
  // first row when none is. false when the page has no list.
  function stepList(e) {
    var rows = listRows();
    if (!rows.length) return false;
    e.preventDefault();
    var at = rows.indexOf(listRowAt(document.activeElement));
    var next = at < 0 ? 0 : at + (e.key === 'j' ? 1 : -1);
    if (next >= 0 && next < rows.length) focusRow(rows[next]);
    return true;
  }
  // Enter on a focused row opens the item's own page, never the read-in-
  // place panel a click opens (static/panel.js). SeamPanel is asked at the
  // moment of the key: panel.js loads after this file. Its leave records
  // this list as the page's way back.
  function openListRow(e) {
    var row = listRowOf(document.activeElement);
    if (!row || e.shiftKey) return;
    e.preventDefault();
    if (e.repeat) return;
    var href = row.getAttribute('href');
    var panel = window.SeamPanel;
    if (panel && panel.leave) panel.leave(href);
    else location.assign(href);
  }
  document.addEventListener('seam:content-updated', function (e) {
    if (!listFocus || !e.detail || e.detail.source !== 'live') return;
    var ae = document.activeElement;
    if (ae && ae !== document.body) return;
    var row = document.getElementById(listFocus);
    if (row && listRowOf(row)) row.focus({ preventScroll: true });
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
  // its list (the next gate, the next card: keptPlace); to the row the
  // landing names; to the page. A form that saves at once keeps shell.js's
  // rule, and the reading panel posts its own forms (panel.js).
  var ROW = '[data-work-row], [data-need]';
  var FOCUS = 'a[data-list-row], a[href], summary, button:not([disabled]), input:not([type="hidden"]):not([disabled])';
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
    if (!e.target.matches || !e.target.matches(FILTER)) return;
    e.preventDefault();
    var back = shown(filterFrom) ? filterFrom : document.querySelector('.main');
    filterFrom = null;
    if (back) back.focus({ preventScroll: true });
    else e.target.blur();
  }

  // j / k step the selection through the rail (list order, across groups),
  // Gmail-style, or the focus ring through a list (Memories, Notes, Tasks).
  // ("/" -> the page-local filter is search.js's, which owns the key so the
  // palette and the filter never both answer it; "p" -> the project switcher
  // is scope.js's.) Arrow keys are left alone so they keep scrolling the
  // document. While the read-in-place panel is open it takes j and k first
  // (a capture listener that prevents their default), so they return here.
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
  document.addEventListener('keydown', function (e) {
    if (e.metaKey || e.ctrlKey || e.altKey || e.defaultPrevented) return;
    if (e.key === 'Escape') { leaveFilter(e); return; }
    var ae = document.activeElement;
    if (ae && ae.matches && ae.matches('input, textarea, select, [contenteditable=""], [contenteditable="true"]')) return;
    if (shellHoldsKey()) return;
    if (e.key === 'a' || e.key === 'x') {
      if (!gardenerPage()) return;
      var btn = readerKeyButton(e.key);
      if (!btn || !rowHasFocus()) return;
      e.preventDefault();
      var main = document.querySelector('.main');
      if (e.repeat || Date.now() < keysFrom || (main && main.getAttribute('aria-busy') === 'true')) return;
      if (btn.form.requestSubmit) btn.form.requestSubmit(btn);
      else btn.click();
      return;
    }
    if (e.key === 'Enter') {
      openListRow(e);
      return;
    }
    if (e.key !== 'j' && e.key !== 'k') return;
    if (items().length) {
      e.preventDefault();
      var here = gardenerPage() && !rowHasFocus() ? selectedItem() : null;
      if (here) { here.focus({ preventScroll: true }); revealInRail(here); return; }
      stepSelection(e.key === 'j' ? 1 : -1, gardenerPage());
      return;
    }
    if (stepList(e)) return;
    stepItemPage(e);
  });

  // An item's own page: k / j press its previous / next link, a plain link
  // the shared navigation client loads in place. A held key does not repeat,
  // and an end of the list (no link) leaves the key alone.
  function stepItemPage(e) {
    var which = e.key === 'j' ? 'next' : 'prev';
    var link = document.querySelector('.item-page a[data-item-step="' + which + '"]');
    if (!link) return;
    e.preventDefault();
    if (e.repeat) return;
    link.click();
  }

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
