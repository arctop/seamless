/* Home (templates/inbox.html, inbox.go): the queue, decided in place, and
   the owner's briefing while no item is open.

   The frame is the library's: every rail row is a real link, and library.js
   swaps the pane in place when one is pressed. The rows are rows of the one
   row model (rows.js): j, k, [ and ], Home, End and Enter move the focus.
   This file adds what is Home's own, and no key listener of its own (the
   keys are registered with keys.js):

   - The pane follows the focus: a rail row that takes the focus opens in
     the pane, by a press of its own link, so the keys always act on what is
     read.
   - The page opens on the briefing with no row selected, so j opens the
     first one. Esc goes back to it from an item, by a press of the rail's
     Briefing link: the focus stays on the row it left, where j and k go on
     from, and that row opens again by Enter or a press, never by itself.
     After the last decision the focus is on the briefing.
   - a and x press the pane's decision ([data-reader-key]), and only while
     the row in focus is the one the pane shows, or the focus is in the
     pane. A decision made on its own page (a passkey, an approver key) is a
     link there, and the key follows it. n puts the caret in the answer.
   - No gate is cleared unanswered by accident: with an empty answer a puts
     the caret in the field first, and the button asks once more before it
     clears with none (its data-confirm, which stands exactly while the
     field is empty; shell.js asks).
   - A live refresh does not move the row being aimed at: while a row has
     the focus or the pointer, the rail is the page's own (data-live-skip),
     so the list keeps its order. What arrived and what went meanwhile is
     said in the line above the list, and rows that went are struck through
     where they stand. The rail catches up when it is let go, at Show, and
     before a decision posts. */
(function () {
  'use strict';

  var K = window.SeamKeys;
  var OPEN_MS = 90;   // a row passed over on the way down the list is not fetched
  var REST_MS = 400;  // a key pressed twice decides one item

  function page() { return document.querySelector('.lib-page[data-library="home"]'); }
  function rail() { var p = page(); return p ? p.querySelector('#home-rail') : null; }
  function reader() { return page() ? document.getElementById('lib-reader') : null; }
  function rowAt(el) {
    var row = el && el.closest ? el.closest('.lib-rail a.rail-item') : null;
    return row && page() ? row : null;
  }
  function shown(el) { return !!(el && el.isConnected && el.getClientRects().length); }

  /* ---- The pane follows the focus ----------------------------------------- */

  var opening = null; // the row a press is already opening
  var left = '';      // the id of the row Esc left: the focus is on it, unopened
  var due = 0;
  document.addEventListener('click', function (e) {
    var row = rowAt(e.target);
    if (row) { opening = row; left = ''; }
  }, true);
  document.addEventListener('focusin', function (e) {
    var row = rowAt(e.target);
    if (due) { clearTimeout(due); due = 0; }
    if (!row) return;
    if (opening && opening !== row) opening = null;
    if (row.id !== left) left = '';
    if (row.classList.contains('selected') || left) return;
    due = setTimeout(function () {
      due = 0;
      if (document.activeElement !== row || row.classList.contains('selected') || opening === row) return;
      row.click();
    }, OPEN_MS);
  });

  /* ---- The decision keys -------------------------------------------------- */

  function control(key) {
    var el = reader();
    var c = el ? el.querySelector('[data-reader-key="' + key + '"]') : null;
    return c && !c.disabled && shown(c) ? c : null;
  }
  // The keys act on what is read: the focus is in the pane, or on the row
  // the pane shows. Anywhere else (the sidebar, another row whose pane has
  // not arrived yet) they do nothing.
  function aimed() {
    var at = K.at();
    if (!at || at === document.body) return false;
    var el = reader();
    if (el && el.contains(at)) return true;
    var row = rowAt(at);
    if (!row || !row.classList.contains('selected')) return false;
    var sheet = el ? el.querySelector('[data-home-item]') : null;
    return !!sheet && sheet.getAttribute('data-home-item') === row.getAttribute('data-home-id');
  }
  function answerOf(form) {
    var f = form ? form.querySelector('input[data-home-answer]') : null;
    return f && shown(f) ? f : null;
  }
  var restUntil = 0;
  document.addEventListener('seam:submitted', function () { restUntil = Date.now() + REST_MS; });
  function words(el) { return (el.textContent || '').replace(/\s+/g, ' ').trim(); }
  function decide(key, label) {
    K.register({
      key: key, group: 'Home', label: label,
      page: function () { return !!page(); },
      when: function () { return !!page() && !!control(key) && aimed(); },
      title: function () {
        var sheet = reader().querySelector('.reader-title');
        return words(control(key)) + ': ' + (sheet ? words(sheet).slice(0, 60) : '');
      },
      run: function () {
        var c = control(key);
        var main = document.querySelector('.main');
        if (Date.now() < restUntil || (main && main.getAttribute('aria-busy') === 'true')) return;
        if (!c.form) { c.click(); return; }
        // An empty answer gets the caret first; the button itself asks once
        // more before it clears with none.
        var field = answerOf(c.form);
        if (field && !field.value.trim() && !c.hasAttribute('data-armed')) { field.focus(); return; }
        if (c.form.requestSubmit) c.form.requestSubmit(c);
        else c.click();
      }
    });
  }
  decide('a', 'Home: decide the item shown (answer and clear, approve, release); a decision that takes a passkey opens its page');
  decide('x', 'Home: refuse the item shown (discard, deny, decline)');
  K.register({
    key: 'n', group: 'Home', label: 'Home: put the caret in the answer',
    page: function () { return !!page(); },
    when: function () { var el = reader(); return !!el && !!answerOf(el); },
    run: function () { answerOf(reader()).focus(); }
  });
  // Esc in the answer goes back to the row the pane shows, so j and k move
  // again; what was typed stays in the field.
  function inAnswer() {
    var at = document.activeElement;
    return !!(page() && at && at.matches && at.matches('input[data-home-answer]'));
  }
  K.register({
    key: 'Escape', typing: true, group: 'Home', label: 'Home: leave the answer, back to the row', palette: false,
    page: function () { return !!page(); },
    when: function () { return inAnswer() && !!rail().querySelector('a.rail-item.selected'); },
    run: function () { rail().querySelector('a.rail-item.selected').focus(); }
  });

  /* ---- The briefing -------------------------------------------------------- */

  function briefing() { var el = reader(); return el ? el.querySelector('[data-home-brief]') : null; }
  function openRow() { var r = rail(); return r ? r.querySelector('a.rail-item.selected') : null; }
  function focusBriefing() {
    var title = document.getElementById('home-brief-title');
    if (title) title.focus({ preventScroll: true });
  }
  // Esc from an item goes back to the briefing; from its answer the key
  // above goes to the row first. A pane with no row in the rail (decided
  // elsewhere, a housekeeping line) leaves the focus on the briefing.
  K.register({
    key: 'Escape', group: 'Home', label: 'Home: back to the briefing', palette: false,
    page: function () { return !!page(); },
    when: function () { var el = reader(); return !!el && !!el.querySelector('[data-home-item]') && !inAnswer(); },
    run: function () {
      var row = openRow();
      var rest = page().querySelector('.lib-rail a[data-lib-rest]');
      if (due) { clearTimeout(due); due = 0; }
      if (row) {
        left = row.id;
        row.focus({ preventScroll: true });
      } else rest.focus({ preventScroll: true });
      rest.click();
    }
  });
  // The last decision leaves the briefing: the focus is on it, not on the
  // first control beside it (library.js puts it there).
  document.addEventListener('seam:submitted', function (e) {
    if (!page() || !briefing() || !e.detail || !e.detail.ok || !e.detail.form) return;
    if (e.detail.form.classList.contains('home-caught')) return;
    focusBriefing();
  });

  /* ---- An empty answer asks once more ------------------------------------- */

  // The button's data-confirm stands exactly while its field is empty. The
  // server draws it standing; a live refresh resets it, and this puts it
  // back as the field says.
  function syncAnswers() {
    var el = reader();
    if (!el) return;
    Array.prototype.forEach.call(el.querySelectorAll('form[data-home-gate]'), function (form) {
      var field = form.querySelector('input[data-home-answer]');
      var btn = form.querySelector('button[data-empty-confirm]');
      if (!field || !btn || btn.hasAttribute('data-armed')) return;
      if (field.value.trim()) btn.removeAttribute('data-confirm');
      else btn.setAttribute('data-confirm', btn.getAttribute('data-empty-confirm'));
    });
  }
  // A field with words in it is the owner's, and a refresh leaves it alone
  // (data-live-skip). Without the mark the first live refresh after a row
  // opened in place would empty it: the page's client has not heard the
  // server on that pane yet (navigation.js, told), and sets the server's value.
  document.addEventListener('input', function (e) {
    if (!e.target || !e.target.matches || !e.target.matches('input[data-home-answer]')) return;
    e.target.toggleAttribute('data-live-skip', !!e.target.value);
    syncAnswers();
  });

  /* ---- A live refresh does not move the row being aimed at ----------------- */

  var behind = false; // the server's list is no longer the one drawn
  function held() { var r = rail(); return !!r && r.hasAttribute('data-live-skip'); }
  function aimedAtRail() {
    var r = rail();
    return !!r && (r.matches(':hover') || r.contains(document.activeElement));
  }
  function order() {
    var p = page();
    var list = p ? p.getAttribute('data-home-order') || '' : '';
    return list ? list.split(' ') : [];
  }
  function drawn() {
    var r = rail();
    return r ? Array.prototype.map.call(r.querySelectorAll('a.rail-item[data-home-id]'), function (a) { return a.getAttribute('data-home-id'); }) : [];
  }
  function plural(n, one, many) { return n + ' ' + (n === 1 ? one : many); }
  // say writes what arrived and what went into the line above the list, in
  // the place of its gloss, so nothing below it moves.
  function say() {
    var p = page();
    if (!p) return;
    var line = p.querySelector('[data-home-new]');
    var gloss = p.querySelector('[data-home-gloss]');
    if (!line || !gloss) return;
    var want = order(), have = drawn();
    var came = want.filter(function (id) { return have.indexOf(id) < 0; });
    var went = have.filter(function (id) { return want.indexOf(id) < 0; });
    Array.prototype.forEach.call(p.querySelectorAll('#home-rail a.rail-item[data-home-id]'), function (a) {
      a.classList.toggle('is-gone', went.indexOf(a.getAttribute('data-home-id')) >= 0);
    });
    behind = held() && (came.length > 0 || went.length > 0);
    if (!behind) {
      if (!line.hidden) { line.hidden = true; line.textContent = ''; }
      if (gloss.hidden) gloss.hidden = false;
      return;
    }
    var parts = [];
    if (came.length) parts.push(plural(came.length, 'new item', 'new items'));
    if (went.length) parts.push(plural(went.length, 'decided elsewhere', 'decided elsewhere'));
    var text = parts.join(', ');
    if (line.getAttribute('data-says') !== text) {
      line.setAttribute('data-says', text);
      line.textContent = text;
      var btn = document.createElement('button');
      btn.type = 'button';
      btn.setAttribute('data-home-show', '');
      btn.textContent = 'Show';
      line.appendChild(btn);
    }
    gloss.hidden = true;
    line.hidden = false;
  }
  // catchUp draws the page as the server has it now, the rail included.
  var fetching = false;
  var shownBy = false; // Show asked for this catch-up
  function catchUp() {
    if (fetching || !page() || !window.SeamConsole) return;
    fetching = true;
    var view = location.pathname + location.search;
    fetch(location.href, { credentials: 'same-origin', headers: { 'X-Seam-Live': '1' } })
      .then(function (r) { if (!r.ok) throw new Error('http ' + r.status); return r.text(); })
      .then(function (html) {
        if (location.pathname + location.search !== view) return;
        var doc = new DOMParser().parseFromString(html, 'text/html');
        // Not as a live refresh: that one skips whatever the server said
        // before, and it said the rail's rows while the rail was held.
        if (!doc.querySelector('.sidebar')) return;
        // A whole redraw sets a field to the server's value: an answer
        // being written is the owner's, and stays.
        var kept = {};
        Array.prototype.forEach.call(document.querySelectorAll('#lib-reader input[data-home-answer]'), function (f) {
          if (f.id && f.value) kept[f.id] = f.value;
        });
        window.SeamConsole.patchPage(doc, 'home');
        Object.keys(kept).forEach(function (id) {
          var f = document.getElementById(id);
          if (f && !f.value) f.value = kept[id];
        });
        syncAnswers();
      })
      .catch(function () {})
      .then(function () {
        fetching = false;
        say();
        // Show was pressed with the keyboard: the focus goes back to the row
        // the pane shows, not to the top of the page.
        var r = rail();
        var back = shownBy && r ? (r.querySelector('a.rail-item.selected') || r.querySelector('a.rail-item')) : null;
        shownBy = false;
        if (back && (!document.activeElement || document.activeElement === document.body)) back.focus();
      });
  }
  // The rail catches up once it is let go, but never under a field being
  // typed in: the live refresh waits for that too (layout.html).
  var owed = false;
  function pump() {
    if (!owed || K.typing(document.activeElement)) return;
    owed = false;
    catchUp();
  }
  function letGo(keep) {
    var r = rail();
    if (!r || !r.hasAttribute('data-live-skip')) return;
    r.removeAttribute('data-live-skip');
    if (behind && !keep) owed = true;
    behind = false;
  }
  var deciding = 0; // a decision is on its way: its landing draws the rail
  function hold() {
    var r = rail();
    if (!r) return;
    if (deciding) { r.removeAttribute('data-live-skip'); return; }
    if (aimedAtRail()) r.setAttribute('data-live-skip', '');
    else letGo(false);
    pump();
  }
  document.addEventListener('focusin', hold);
  document.addEventListener('focusout', function () { setTimeout(hold, 0); });
  document.addEventListener('mouseover', function (e) { if (rowAt(e.target) || (rail() && rail().contains(e.target))) hold(); });
  document.addEventListener('mouseout', function (e) {
    var r = rail();
    if (r && r.contains(e.target) && !r.contains(e.relatedTarget)) setTimeout(hold, 0);
  });
  document.addEventListener('click', function (e) {
    var show = e.target.closest ? e.target.closest('[data-home-show]') : null;
    if (!show) return;
    e.preventDefault();
    var r = rail();
    if (r) r.removeAttribute('data-live-skip');
    behind = false;
    shownBy = true;
    catchUp();
  });
  // A decision's landing draws the rail as it then stands: the hold goes
  // before the post, and comes back with the focus.
  // Heard on the way down: the in-place client takes the submit on the way
  // up, and a press that only armed a Confirm was taken before this (shell.js).
  document.addEventListener('submit', function (e) {
    if (e.defaultPrevented || !page() || !e.target.closest || !e.target.closest('.main')) return;
    letGo(true);
    if (deciding) clearTimeout(deciding);
    deciding = setTimeout(function () { deciding = 0; hold(); }, 10000);
  }, true);

  document.addEventListener('seam:content-updated', function () {
    if (deciding) { clearTimeout(deciding); deciding = 0; }
    syncAnswers();
    say();
    hold();
  });
  syncAnswers();
  // A g-chord lands on the first row that waits (rows.js), which would open
  // it. Home opens on the briefing: the focus goes there, and j opens a row.
  if (briefing() && rowAt(document.activeElement)) focusBriefing();
  hold();
})();
