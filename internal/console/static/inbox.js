/* Home (templates/home_shared.html, templates/inbox.html; inbox.go,
   home_deck.go): the deck on Home, and the queue one click from it.

   The queue's frame is the library's: every rail row is a real link, and
   library.js swaps the pane in place when one is pressed. Home's deck is one
   open card (#home-card) with the next few under it, each a real link that
   navigation.js loads in place (data-seam-query). The rows of both are rows
   of the one row model (rows.js): j, k, [ and ], Home, End and Enter move
   the focus. This file adds what is Home's own, and no key listener of its
   own (the keys are registered with keys.js):

   - On the queue the pane follows the focus: a rail row that takes the focus
     opens in the pane, by a press of its own link, so the keys always act on
     what is read.
   - The queue opens on the briefing with no row selected, so j opens the
     first one. Esc goes back to it from an item, by a press of the rail's
     Briefing link: the focus stays on the row it left, where j and k go on
     from, and that row opens again by Enter or a press, never by itself.
   - a and x press the decision of what is read ([data-reader-key]): the
     queue's pane, or the deck's open card, and only while the focus is in
     it, or on the row the pane shows. A decision made on its own page (a
     passkey, an approver key) is a link there, and the key follows it. n
     puts the caret in the answer; l sets the open card aside (Not now).
   - No gate is cleared unanswered by accident: with an empty answer a puts
     the caret in the field first, and the button asks once more before it
     clears with none (data-confirm-unless; shell.js asks).
   - A live refresh does not move what is aimed at: while the rail, or the
     deck, has the focus or the pointer, or an answer in the deck has words
     in it, it is the page's own (data-live-skip), so it keeps its order.
     What arrived and what went meanwhile is said in the line above it, and
     rail rows that went are struck through where they stand. It catches up
     when it is let go, at Show, and before a decision posts.
   - The cards set aside with Not now are the address's (?later=), kept for
     this tab alone (sessionStorage): coming back to Home's bare address
     draws the deck with them set aside again. Nothing is written anywhere
     else.
   - A decision made on the card lands: the card leaves as it posts and the
     next one arrives when the answer is drawn. The greeting is said by this
     browser's clock.
   - 2 to 5 bring the card that wears the number on top, as a press on it
     does. The browser's Back takes a Not now back, and Forward sets the card
     aside again: what is set aside is the address, and the history has it.
   - Words typed in an answer are a draft of their item: kept in memory while
     the page is the one shown (drafts), never stored, put back when the item
     is drawn again, and dropped once its decision landed. */
SeamConsole.page('inbox.js', function (main, life) {
  'use strict';

  var K = window.SeamKeys;
  // The drafts, by item: what was typed in an answer and not sent. They live
  // as long as this page does and nowhere else: no storage holds an answer
  // the owner did not send, and leaving the page lets them go.
  var drafts = {};
  var OPEN_MS = 90;   // a row passed over on the way down the list is not fetched
  var REST_MS = 400;  // a key pressed twice decides one item

  // The two pages: the queue (a rail and a pane) and Home (the deck).
  function queue() { return document.querySelector('.main .lib-page[data-library="home"]'); }
  function home() { return document.querySelector('.main [data-home]'); }
  function page() { return queue() || home(); }
  function rail() { var p = queue(); return p ? p.querySelector('#home-rail') : null; }
  function deck() { return home() ? document.getElementById('home-stack') : null; }
  function card() { return home() ? document.getElementById('home-card') : null; }
  // What is read: the queue's pane, or the deck's open card.
  function reader() { return queue() ? document.getElementById('lib-reader') : card(); }
  function rowAt(el) {
    var row = el && el.closest ? el.closest('.lib-rail a.rail-item') : null;
    return row && page() ? row : null;
  }
  function shown(el) { return !!(el && el.isConnected && el.getClientRects().length); }

  /* ---- The pane follows the focus ----------------------------------------- */

  var opening = null; // the row a press is already opening
  var left = '';      // the id of the row Esc left: the focus is on it, unopened
  var due = 0;
  life.on(document, 'click', function (e) {
    var row = rowAt(e.target);
    if (row) { opening = row; left = ''; }
  }, true);
  life.on(document, 'focusin', function (e) {
    var row = rowAt(e.target);
    if (due) { clearTimeout(due); due = 0; }
    if (!row) return;
    if (opening && opening !== row) opening = null;
    if (row.id !== left) left = '';
    if (row.classList.contains('selected') || left) return;
    due = life.after(function () {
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
    // With the focus nowhere, Home's open card is what the page reads; the
    // queue reads nothing until a row or its pane has the focus.
    if (!at || at === document.body) return !!card();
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
  life.on(document, 'seam:submitted', function () { restUntil = Date.now() + REST_MS; });
  function words(el) { return (el.textContent || '').replace(/\s+/g, ' ').trim(); }
  function decide(key, label) {
    life.key({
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
  life.key({
    key: 'n', group: 'Home', label: 'Home: put the caret in the answer',
    page: function () { return !!page(); },
    when: function () { var el = reader(); return !!el && !!answerOf(el); },
    run: function () { answerOf(reader()).focus(); }
  });
  // Enter on the open card, or with the focus nowhere, puts the caret in its
  // answer, and Enter there sends it: the button's own key, from the start.
  life.key({
    key: 'Enter', group: 'Home', label: 'Home: write the answer; Enter again sends it', palette: false,
    page: function () { return !!home(); },
    when: function () {
      var at = K.at(), c = card();
      return !!c && (!at || at === document.body || at === c) && !!answerOf(c);
    },
    run: function () { answerOf(card()).focus(); }
  });
  // A word the question offers (Yes, No, one of two) goes in the answer, where
  // it can still be changed: Enter sends it.
  life.on(main, 'click', function (e) {
    var pick = e.target.closest ? e.target.closest('[data-home-pick]') : null;
    var field = pick && pick.form ? answerOf(pick.form) : null;
    if (!field) return;
    field.value = pick.getAttribute('data-home-pick');
    field.dispatchEvent(new Event('input', { bubbles: true }));
    field.focus();
  });
  // The queue opened on an item shows its row, however far down the rail: the
  // rail alone moves, and the page stays at its head.
  (function () {
    var r = rail(), row = r && r.querySelector('a.rail-item.selected');
    for (var box = row && row.parentElement; box && !box.matches('.main'); box = box.parentElement) {
      if (box.scrollHeight <= box.clientHeight || !/auto|scroll/.test(getComputedStyle(box).overflowY)) continue;
      var at = row.getBoundingClientRect(), sight = box.getBoundingClientRect(), end = Math.min(sight.bottom, window.innerHeight);
      if (at.top < sight.top || at.bottom > end) box.scrollTop += at.top - sight.top - (end - sight.top) / 3;
      return;
    }
  })();
  // Esc in the answer goes back to the row the pane shows, so j and k move
  // again; what was typed stays in the field.
  function inAnswer() {
    var at = document.activeElement;
    return !!(page() && at && at.matches && at.matches('input[data-home-answer]'));
  }
  // Where Esc in the answer goes: the row the pane shows, or the open card.
  function answered() { var r = rail(); return r ? r.querySelector('a.rail-item.selected') : card(); }
  life.key({
    key: 'Escape', typing: true, group: 'Home', label: 'Home: leave the answer, back to the row', palette: false,
    page: function () { return !!page(); },
    when: function () { return inAnswer() && !!answered(); },
    run: function () { answered().focus({ preventScroll: true }); }
  });
  // Not now: the open card goes to the back of the deck, in this browser.
  function later() { var c = card(); return c ? c.querySelector('a[data-home-later]') : null; }
  life.key({
    key: 'l', group: 'Home', label: 'Home: not now, set the open card aside and show the next',
    page: function () { return !!home(); },
    when: function () { return !!later(); },
    run: function () {
      // A held key sets one card aside, not the deck.
      if (Date.now() < restUntil) return;
      restUntil = Date.now() + REST_MS;
      later().click();
    }
  });

  // 2 to 5: the card under the open one that wears the number comes on top,
  // by a press of its own link. A key with no card of its number is not this
  // key's, and a held key turns one card.
  function numbered(n) { var h = home(); return h ? h.querySelector('a[data-home-peek][aria-keyshortcuts="' + n + '"]') : null; }
  life.key({
    key: ['2', '3', '4', '5'], group: 'Home', label: 'Home: open the card with that number, of the ones under the open card', palette: false,
    page: function () { return !!home() && !!numbered(2); },
    when: function () { return !!home(); },
    run: function (e) {
      var a = e ? numbered(e.key) : null;
      if (!a || a.hidden) return false;
      if (Date.now() < restUntil) return;
      restUntil = Date.now() + REST_MS;
      a.click();
    }
  });

  // h hands out the next task: it presses the chip of the first one under
  // Hand out next whose id this browser has not copied yet, so h, paste, h,
  // paste gives each agent another. The copy, its toast and its trail are
  // the chip's own (rows.js).
  function handRows() {
    var h = home();
    return h ? Array.prototype.slice.call(h.querySelectorAll('#home-hand .home-ready-row')) : [];
  }
  life.key({
    key: 'h', group: 'Home', label: 'Home: copy the id of the next task to hand out',
    page: function () { return handRows().length > 0; },
    when: function () { return !!home(); },
    run: function () {
      var next = null;
      handRows().forEach(function (row) {
        var trail = row.querySelector('.id-trail');
        if (!next && (!trail || trail.hidden)) next = row;
      });
      if (!next) {
        window.SeamConsole.flash('You copied every task here, and no agent has claimed one yet', 'ok');
        return;
      }
      next.querySelector('.copy-btn[data-work-id]').click();
      next.setAttribute('data-handed', '');
      life.after(function () { next.removeAttribute('data-handed'); }, 280);
    }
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
  life.key({
    key: 'Escape', group: 'Home', label: 'Home: back to the briefing', palette: false,
    page: function () { return !!queue(); },
    when: function () { var el = queue() && reader(); return !!el && !!el.querySelector('[data-home-item]') && !inAnswer(); },
    run: function () {
      var row = openRow();
      var rest = queue().querySelector('.lib-rail a[data-lib-rest]');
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
  life.on(document, 'seam:submitted', function (e) {
    if (!queue() || !briefing() || !e.detail || !e.detail.ok || !e.detail.form) return;
    if (e.detail.form.classList.contains('home-caught')) return;
    focusBriefing();
  });

  /* ---- The answer being written ------------------------------------------- */

  // A field with words in it is the owner's, and a refresh leaves it alone
  // (data-live-skip). Without the mark the first live refresh after a row
  // opened in place would empty it: the page's client has not heard the
  // server on that pane yet (navigation.js, told), and sets the server's value.
  life.on(document, 'input', function (e) {
    if (!e.target || !e.target.matches || !e.target.matches('input[data-home-answer]')) return;
    e.target.toggleAttribute('data-live-skip', !!e.target.value);
    stamp(e.target);
    keep(e.target);
  });
  // An answer belongs to the item it was written on, and its field says
  // which (data-home-for). A redraw keeps a field by its name, and two gates
  // that ask the same thing share one: a field found on another item than
  // its own is emptied. Without that the words sent with one gate stand in
  // the next one's answer, one Enter from being sent again.
  function readID() {
    var el = reader();
    var sheet = el ? el.querySelector('[data-home-item]') : null;
    return sheet ? sheet.getAttribute('data-home-item') || '' : '';
  }
  function stamp(f) {
    if (f.value) f.setAttribute('data-home-for', readID());
    else f.removeAttribute('data-home-for');
  }
  function ownAnswers() {
    var el = reader(), id = readID();
    if (!el) return;
    Array.prototype.forEach.call(el.querySelectorAll('input[data-home-answer][data-home-for]'), function (f) {
      if (f.getAttribute('data-home-for') === id) return;
      f.value = '';
      f.removeAttribute('data-home-for');
      f.removeAttribute('data-live-skip');
    });
  }

  // A draft stays with its item. Another card taking its place empties the
  // field (ownAnswers), and the words come back when the item is read again:
  // set aside and brought back, picked from under the card, or passed and
  // come back to in the queue. They are let go when the decision they were
  // written for landed.
  function keep(f) {
    var id = readID();
    if (!id) return;
    if (f.value) drafts[id] = f.value;
    else delete drafts[id];
  }
  function restore() {
    var el = reader(), id = readID();
    var f = el && id && drafts[id] ? el.querySelector('input[data-home-answer]') : null;
    if (!f || f.value) return;
    f.value = drafts[id];
    f.setAttribute('data-live-skip', '');
    stamp(f);
  }
  var sending = ''; // the item whose decision is on its way
  life.on(document, 'submit', function (e) {
    var el = reader();
    if (e.defaultPrevented || !el || !el.contains(e.target)) return;
    sending = readID();
  }, true);
  life.on(document, 'seam:submitted', function (e) {
    var id = sending;
    sending = '';
    if (id && e.detail && e.detail.ok) delete drafts[id];
  });

  /* ---- A live refresh does not move the row being aimed at ----------------- */

  // What is held is the rail on the queue, and the deck on Home.
  var behind = false; // the server's list is no longer the one drawn
  function holds() { return rail() || deck(); }
  function held() { var r = holds(); return !!r && r.hasAttribute('data-live-skip'); }
  // An answer with words in it keeps the deck: its card is what they answer.
  function typed() {
    var d = deck();
    return !!d && Array.prototype.some.call(d.querySelectorAll('input[data-home-answer]'), function (f) { return !!f.value; });
  }
  function aimedAtRail() {
    var r = holds();
    return !!r && (r.matches(':hover') || r.contains(document.activeElement) || typed());
  }
  function order() {
    var p = page();
    var list = p ? p.getAttribute('data-home-order') || '' : '';
    return list ? list.split(' ') : [];
  }
  function drawn() {
    var r = holds();
    return r ? Array.prototype.map.call(r.querySelectorAll('[data-home-id]'), function (a) { return a.getAttribute('data-home-id'); }) : [];
  }
  function plural(n, one, many) { return n + ' ' + (n === 1 ? one : many); }
  // say writes what arrived and what went into the line above the list, in
  // the place of its gloss, so nothing below it moves.
  function say() {
    var p = page();
    if (!p) return;
    var line = p.querySelector('[data-home-new]');
    var gloss = p.querySelector('[data-home-gloss]');
    if (!line || (!gloss && !deck())) return;
    var want = order(), have = drawn();
    var came = want.filter(function (id) { return have.indexOf(id) < 0; });
    var went = have.filter(function (id) { return want.indexOf(id) < 0; });
    Array.prototype.forEach.call(p.querySelectorAll('#home-rail a.rail-item[data-home-id]'), function (a) {
      a.classList.toggle('is-gone', went.indexOf(a.getAttribute('data-home-id')) >= 0);
    });
    // The deck draws a few of many: one that left it only moved down.
    var moved = !!deck() && want.join(' ') !== have.join(' ');
    behind = held() && (deck() ? moved : came.length > 0 || went.length > 0);
    if (!behind) {
      if (!line.hidden) { line.hidden = true; line.textContent = ''; }
      if (gloss && gloss.hidden) gloss.hidden = false;
      return;
    }
    var parts = [];
    if (deck()) parts.push(want[0] !== have[0] ? 'The first card changed' : 'The next cards changed');
    else {
      if (came.length) parts.push(plural(came.length, 'new item', 'new items'));
      if (went.length) parts.push(plural(went.length, 'decided elsewhere', 'decided elsewhere'));
    }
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
    if (gloss) gloss.hidden = true;
    line.hidden = false;
  }
  // catchUp draws the page as the server has it now, the rail included.
  var fetching = false;
  var shownBy = false; // Show asked for this catch-up
  function catchUp() {
    if (fetching || !page() || !window.SeamConsole) return;
    fetching = true;
    var view = location.pathname + location.search;
    fetch(location.href, { credentials: 'same-origin', headers: { 'X-Seam-Live': '1' }, signal: life.view() })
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
        Array.prototype.forEach.call(document.querySelectorAll('.main input[data-home-answer]'), function (f) {
          if (f.id && f.value) kept[f.id] = f.value;
        });
        var on = readID();
        window.SeamConsole.patchPage(doc, 'home');
        // Another item may be read now (the deck's first card changed), and
        // the words stay with the one they were written on.
        if (readID() === on) Object.keys(kept).forEach(function (id) {
          var f = document.getElementById(id);
          if (!f || f.value) return;
          f.value = kept[id];
          f.setAttribute('data-live-skip', '');
          stamp(f);
        });
      })
      .catch(function () {})
      .then(function () {
        fetching = false;
        say();
        // Show was pressed with the keyboard: the focus goes back to the row
        // the pane shows, not to the top of the page.
        var r = rail();
        var back = shownBy && r ? (r.querySelector('a.rail-item.selected') || r.querySelector('a.rail-item')) : null;
        if (shownBy && !r) back = card();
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
    var r = holds();
    if (!r || !r.hasAttribute('data-live-skip')) return;
    r.removeAttribute('data-live-skip');
    if (behind && !keep) owed = true;
    behind = false;
  }
  var deciding = 0; // a decision is on its way: its landing draws the rail
  function hold() {
    var r = holds();
    if (!r) return;
    if (deciding) { r.removeAttribute('data-live-skip'); return; }
    if (aimedAtRail()) r.setAttribute('data-live-skip', '');
    else letGo(false);
    pump();
  }
  life.on(document, 'focusin', hold);
  life.on(document, 'focusout', function () { life.after(hold, 0); });
  life.on(document, 'mouseover', function (e) { if (rowAt(e.target) || (holds() && holds().contains(e.target))) hold(); });
  life.on(document, 'mouseout', function (e) {
    var r = holds();
    if (r && r.contains(e.target) && !r.contains(e.relatedTarget)) life.after(hold, 0);
  });
  life.on(document, 'click', function (e) {
    var show = e.target.closest ? e.target.closest('[data-home-show]') : null;
    if (!show) return;
    e.preventDefault();
    // The hold goes, and stays away until the redraw lands: the press took
    // the focus from the deck a moment ago, and that focus change's own
    // look at the hold (a timer) comes after the press on a tap.
    passing();
    behind = false;
    shownBy = true;
    catchUp();
  });
  // A decision's landing draws the rail as it then stands: the hold goes
  // before the post, and comes back with the focus.
  // Heard on the way down: the in-place client takes the submit on the way
  // up, and a press that only armed a Confirm was taken before this (shell.js).
  function passing() {
    letGo(true);
    if (deciding) clearTimeout(deciding);
    deciding = life.after(function () { deciding = 0; hold(); }, 10000);
  }
  life.on(document, 'submit', function (e) {
    if (e.defaultPrevented || !page() || !e.target.closest || !e.target.closest('.main')) return;
    passing();
  }, true);
  // The browser's Back and Forward name another deck: what the address says
  // is drawn, whatever is aimed at, and is what is set aside from then on
  // (chose): Back from a Not now brings the card back, and Forward sets it
  // aside again. The rail's rows are the same at every address, so it keeps
  // its hold.
  life.on(window, 'popstate', function () { if (deck()) { chose = true; passing(); } });

  /* ---- The deck: what is set aside, and how a card leaves and arrives ------- */

  var LATER = 'seamless-home-later'; // this tab's cards set aside, as the address carries them
  function stored() { try { return sessionStorage.getItem(LATER) || ''; } catch (e) { return ''; } }
  function store(ids) {
    try {
      if (ids) sessionStorage.setItem(LATER, ids);
      else sessionStorage.removeItem(LATER);
    } catch (e) {}
  }
  function named() { return /[?&](later|card)=/.test(location.search); }
  // The deck's own links (Not now, a card under the open one, Bring them
  // back) and its decisions leave an address the owner chose. Any other way
  // to Home's bare address is a way back: the cards set aside are set aside
  // again.
  var chose = false;
  function aside() {
    var h = home();
    if (!h) return;
    var turning = document.getElementById('home-deck');
    if (named() || chose) {
      chose = false;
      store(h.getAttribute('data-home-later') || '');
      if (turning) turning.removeAttribute('data-turning');
      return;
    }
    var ids = stored();
    if (!ids || !window.SeamConsole) return;
    if (turning) turning.setAttribute('data-turning', '');
    chose = true;
    // An address is drawn whole, a deck under the pointer included.
    passing();
    window.SeamConsole.load(location.pathname + '?later=' + encodeURIComponent(ids), { history: 'replace', source: 'query' })
      .then(function () {
        var d = document.getElementById('home-deck');
        if (d) d.removeAttribute('data-turning');
      });
  }
  // A card leaves when its decision posts, or when another is chosen, and the
  // next one arrives with the answer.
  var acted = false;
  var shownCard = '';
  function cardID() { var c = card(); return c ? c.getAttribute('data-home-id') || '' : ''; }
  function arrive() {
    var c = card();
    var id = cardID();
    var was = shownCard;
    shownCard = id;
    if (!c) return;
    var shown = came;
    came = false;
    stay();
    var mine = acted;
    acted = false;
    if (!was || was === id) { c.removeAttribute('data-arriving'); return; }
    // A card a refresh put first is not yet read: the keys rest a moment.
    if (!mine) restUntil = Date.now() + REST_MS;
    // The card that came by its name has arrived already: it does not arrive twice.
    if (shown) c.removeAttribute('data-arriving');
    else c.setAttribute('data-arriving', '');
    // The owner turned the deck: the next card is where they are, so the
    // keys and a screen reader go on from it. Nothing typed elsewhere is left.
    var at = document.activeElement;
    if (mine && (!at || at === document.body || !document.body.contains(at) || c.contains(at) || (at.closest && at.closest('#home-deck')))) {
      c.focus({ preventScroll: true });
    }
    life.after(function () { var now = card(); if (now) now.removeAttribute('data-arriving'); }, 260);
  }
  var counted = '';
  function count() { var h = home(); var n = h ? h.querySelector('.home-count strong') : null; return n ? n.textContent : ''; }
  function tick() {
    var n = count(), was = counted;
    counted = n;
    if (!was || !n || was === n) return;
    var el = home().querySelector('.home-count');
    el.setAttribute('data-ticked', '');
    life.after(function () { el.removeAttribute('data-ticked'); }, 280);
  }
  life.on(document, 'click', function (e) {
    if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button === 1) return;
    var a = e.target.closest ? e.target.closest('a[data-home-later], a[data-home-peek], a[data-home-back], a[data-home-deck-nav]') : null;
    if (!a || !home()) return;
    chose = true;
    acted = true;
    if (a.hasAttribute('data-home-back')) store('');
    // The address the link names is drawn whole: the hold goes first.
    passing();
    if (!a.hasAttribute('data-home-back')) leave(a.hasAttribute('data-home-peek') ? a : null);
  }, true);
  // The card leaves at once and the next one takes its place by the name the
  // row under the card gave it: the whole of it, with its decision, comes
  // with the answer. Nothing can be decided on a card that is only a name.
  // Should nothing arrive, the card that left is back in a moment.
  var leaving = 0;
  var came = false;
  function leave(to) {
    var c = card();
    if (!c) return;
    if (leaving) clearTimeout(leaving);
    leaving = life.after(stay, 4000);
    var next = to || home().querySelector('a[data-home-peek]');
    var sheet = c.querySelector('.home-sheet');
    if (!next || !sheet || c.querySelector('[data-home-coming]')) { c.setAttribute('data-landing', ''); return; }
    var coming = document.createElement('div');
    coming.className = 'reader-sheet home-sheet home-top home-coming';
    coming.setAttribute('data-home-coming', '');
    coming.setAttribute('aria-hidden', 'true');
    // It shows what the whole card will show in the same place and size: where
    // it is, its title, and what it asks where the row under the card knows.
    var ask = next.getAttribute('data-ask');
    var head = document.createElement('div');
    head.className = 'home-head' + (ask ? ' has-ask' : '') + ' ' + (next.getAttribute('data-ask-fit') || '');
    function part(into, tag, cls, text) {
      var el = document.createElement(tag);
      el.className = cls;
      el.textContent = text;
      into.appendChild(el);
      return el;
    }
    [['home-where', '.home-peek-where'], ['reader-title', '.home-peek-title']].forEach(function (p) {
      var from = next.querySelector(p[1]);
      part(head, 'p', p[0], from ? words(from) : '');
    });
    if (ask) {
      var asks = part(head, 'div', 'home-ask', '');
      part(asks, 'span', 'home-ask-label', next.getAttribute('data-ask-label') || '');
      part(asks, 'p', '', ask);
    }
    coming.appendChild(head);
    // The card that comes by its name stands as tall as the one that left,
    // so nothing under the deck moves until the whole card is there.
    coming.style.minHeight = sheet.offsetHeight + 'px';
    sheet.hidden = true;
    next.hidden = true;
    c.appendChild(coming);
    c.setAttribute('data-arriving', '');
    came = true;
  }
  function stay() {
    if (leaving) { clearTimeout(leaving); leaving = 0; }
    var h = home();
    var c = card();
    if (!h || !c) return;
    c.removeAttribute('data-landing');
    Array.prototype.forEach.call(c.querySelectorAll('[data-home-coming]'), function (el) { el.remove(); });
    Array.prototype.forEach.call(h.querySelectorAll('.home-card > .home-sheet[hidden], a[data-home-peek][hidden]'), function (el) { el.hidden = false; });
  }
  // Heard on the way down, as the hold's listener is: the in-place client
  // takes the submit on the way up.
  life.on(document, 'submit', function (e) {
    var c = card();
    if (e.defaultPrevented || !c || !c.contains(e.target)) return;
    chose = true;
    acted = true;
    sent = true;
    freeing = Number(c.getAttribute('data-home-frees')) || 0;
    leave(null);
  }, true);
  life.on(document, 'seam:content-error', stay);
  // A decision sent from the open card leaves the focus on the card that
  // took its place, never on a button of it: the next key is a choice the
  // owner makes on that card, not one a held key makes for them.
  var sent = false;
  life.on(document, 'seam:submitted', function (e) {
    var c = card();
    var mine = sent;
    sent = false;
    var ok = !!e.detail && e.detail.ok;
    if (mine && ok) decided(freeing);
    freeing = 0;
    if (!c) return;
    if (!ok) { stay(); return; }
    if (mine) c.focus({ preventScroll: true });
  });

  /* ---- This sitting ---------------------------------------------------------- */

  // What was decided on the card since the owner sat down: a mark each and
  // what it freed, kept for this tab (sessionStorage) and never sent. Half
  // an hour with no decision ends the sitting, and the next one starts at one.
  var SITTING = 'seamless-home-sitting';
  var SITTING_MS = 30 * 60 * 1000;
  var PIPS = 12; // past this many the count alone says it
  var freeing = 0;
  function sitting() {
    try {
      var s = JSON.parse(sessionStorage.getItem(SITTING) || 'null');
      return s && s.n > 0 && Date.now() - s.at < SITTING_MS ? s : null;
    } catch (e) { return null; }
  }
  function decided(freed) {
    var s = sitting() || { n: 0, freed: 0 };
    try { sessionStorage.setItem(SITTING, JSON.stringify({ n: s.n + 1, freed: s.freed + freed, at: Date.now() })); } catch (e) {}
    tally(true);
  }
  function tally(grew) {
    var el = document.getElementById('home-sitting');
    if (!el) return;
    var s = sitting();
    el.hidden = !s;
    if (!s) return;
    var says = s.n + ' decided' + (s.freed ? ', ' + plural(s.freed, 'task', 'tasks') + ' moving again' : '');
    if (!grew && el.getAttribute('data-says') === says) return;
    el.setAttribute('data-says', says);
    el.title = 'What you decided here in this sitting, and the tasks that waited behind it';
    el.textContent = '';
    var pips = document.createElement('span');
    pips.className = 'home-pips';
    pips.setAttribute('aria-hidden', 'true');
    for (var i = 0; i < Math.min(s.n, PIPS); i++) pips.appendChild(document.createElement('i'));
    if (grew && s.n <= PIPS) pips.lastChild.className = 'is-new';
    el.appendChild(pips);
    el.appendChild(document.createTextNode(says));
  }

  /* ---- The greeting, by this browser's clock --------------------------------- */

  function greet() {
    var el = home() ? home().querySelector('[data-home-greeting]') : null;
    if (!el) return;
    var h = new Date().getHours();
    var words = h < 5 ? 'Up late' : h < 12 ? 'Good morning' : h < 18 ? 'Good afternoon' : 'Good evening';
    if (el.textContent !== words) el.textContent = words;
  }

  life.on(document, 'seam:content-updated', function () {
    if (deciding) { clearTimeout(deciding); deciding = 0; }
    ownAnswers();
    restore();
    aside();
    arrive();
    tick();
    greet();
    tally(false);
    say();
    hold();
  });
  restore();
  // A g-chord lands on the first row that waits (rows.js), which would open
  // it. The queue opens on the briefing: the focus goes there, and j opens a row.
  if (briefing() && rowAt(document.activeElement)) focusBriefing();
  shownCard = cardID();
  counted = count();
  greet();
  tally(false);
  // The cards set aside come back once the document is read whole. Until
  // then the in-place client does not name this page's scripts in what it
  // asks, and the answer to a load asked this early would end this script's
  // life (navigation.js, sounded): the deck would be drawn, and deaf.
  if (document.readyState === 'loading') {
    if (home() && !named() && stored()) {
      var turned = document.getElementById('home-deck');
      if (turned) turned.setAttribute('data-turning', '');
    }
    life.on(document, 'DOMContentLoaded', aside);
  } else aside();
  hold();
});
