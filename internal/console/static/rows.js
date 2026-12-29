/* Work rows: a task's id chip wherever a list shows the task (templates/
   task_shared.html's work-id: the Tasks list, a plan's steps, a project's
   tab, Now, a task's peek and its own page).
   The owner hands a task to an agent by its id, so:

   - c copies the whole id of the row that has the focus ([data-work-row],
     or a plan's step, details.step), else of the task the reading panel
     shows, else of the task whose own page this is. It presses the row's
     chip, so a key and a click take one path: the copy handler in
     layout.html, which asks holds() first and calls copied() after.
   - the toast names what was copied.
   - a copied id leaves a mark, in this browser only (localStorage: nothing
     is written to the server): its row reads "copied 3m ago, not claimed
     yet" until the row shows a claim, on every screen that draws the task.
     The chip says what holds its task (data-claim); a mark made while the
     task was open stands while it is open, one made while it was in
     progress with no live claim stands until a live claim holds it.
   - copying an id that already carries the mark shows the mark first and
     copies nothing; a second press, or the toast's button, copies it again.
     Nothing is handed out twice by accident. The toast is the console's one
     (SeamConsole.flash, navigation.js), and the second press counts for as
     long as that toast offers its action.

   The mark is drawn in the span after the chip (.id-trail), which the live
   morph leaves alone (data-live-skip) and this block fills again after
   every patch. One key, one place: c is registered below, with the row keys. */
(function () {
  'use strict';

  var KEY = 'seamless-copied-ids';
  var KEEP_MS = 7 * 24 * 60 * 60 * 1000; // a mark older than a week says nothing
  var KEEP_N = 200;
  // How long a second press copies again: as long as the toast offers it.
  function againMs() {
    var flash = window.SeamConsole && window.SeamConsole.flash;
    return (flash && flash.ACTION_MS) || 8000;
  }
  var TICK_MS = 30000;  // the mark's "3m ago" keeps time while one shows
  var CHIP = '.copy-btn[data-work-id]';
  var ROW = '[data-work-row], details.step';
  // What a copied id can still be waiting in, in the order a task moves.
  var WAITS = { open: 0, loose: 1 };

  function readMarks() {
    try {
      var marks = JSON.parse(localStorage.getItem(KEY) || '{}');
      return marks && typeof marks === 'object' && !Array.isArray(marks) ? marks : {};
    } catch (e) { return {}; }
  }
  function writeMarks(marks) {
    var now = Date.now();
    var ids = Object.keys(marks).filter(function (id) {
      var m = marks[id];
      return Array.isArray(m) && typeof m[0] === 'number' && now - m[0] < KEEP_MS;
    });
    ids.sort(function (a, b) { return marks[b][0] - marks[a][0]; });
    var kept = {};
    ids.slice(0, KEEP_N).forEach(function (id) { kept[id] = marks[id]; });
    try { localStorage.setItem(KEY, JSON.stringify(kept)); } catch (e) {}
  }
  // A mark is [when, what held the task then]. It stands while the row shows
  // no claim that came after it.
  function stands(mark, claim) {
    if (!Array.isArray(mark) || Date.now() - mark[0] >= KEEP_MS) return false;
    return Object.prototype.hasOwnProperty.call(WAITS, claim) && WAITS[claim] <= (WAITS[mark[1]] || 0);
  }
  function ago(at) {
    var mins = Math.floor((Date.now() - at) / 60000);
    if (mins < 1) return 'just now';
    if (mins < 60) return mins + 'm ago';
    if (mins < 1440) return Math.floor(mins / 60) + 'h ago';
    return Math.floor(mins / 1440) + 'd ago';
  }
  function markWords(mark) { return 'copied ' + ago(mark[0]) + ', not claimed yet'; }
  function titleOf(chip) {
    var title = chip.getAttribute('data-work-title') || 'the task';
    return title.length > 70 ? title.slice(0, 69) + '\u2026' : title;
  }
  function say(message, action) {
    if (window.SeamConsole && window.SeamConsole.flash) window.SeamConsole.flash(message, 'ok', action);
  }

  // paint draws every chip's mark, and forgets the marks whose task shows a
  // claim. The chip is the fact: the span beside it is only where it shows.
  var timer = 0;
  function paint() {
    if (timer) { clearTimeout(timer); timer = 0; }
    var marks = readMarks();
    var dropped = false;
    var showing = 0;
    document.querySelectorAll(CHIP).forEach(function (chip) {
      var slot = chip.nextElementSibling;
      if (!slot || !slot.classList.contains('id-trail')) return;
      var id = chip.getAttribute('data-copy');
      var mark = marks[id];
      if (mark && !stands(mark, chip.getAttribute('data-claim'))) {
        delete marks[id];
        dropped = true;
        mark = null;
      }
      var words = mark ? markWords(mark) : '';
      if (slot.textContent !== words) slot.textContent = words;
      if (slot.hidden !== !mark) slot.hidden = !mark;
      if (mark) {
        slot.title = 'You copied this id in this browser, and no claim holds the task yet';
        showing++;
      }
    });
    if (dropped) writeMarks(marks);
    if (showing && document.visibilityState !== 'hidden') timer = setTimeout(paint, TICK_MS);
  }

  // holds reports that the copy of chip's id is held back this once: the id
  // already carries the mark, so the mark is shown first.
  var again = { id: '', until: 0 };
  function holds(chip) {
    if (!chip || !chip.matches || !chip.matches(CHIP)) return false;
    var id = chip.getAttribute('data-copy');
    var mark = readMarks()[id];
    if (!mark || !stands(mark, chip.getAttribute('data-claim'))) return false;
    if (again.id === id && Date.now() < again.until) return false;
    again = { id: id, until: Date.now() + againMs() };
    say('Already ' + markWords(mark) + ': ' + titleOf(chip) + '. Press again to copy it again.', {
      label: 'Copy again',
      run: function () {
        var now = null;
        document.querySelectorAll(CHIP).forEach(function (c) { if (!now && c.getAttribute('data-copy') === id) now = c; });
        if (!now) return;
        again = { id: id, until: Date.now() + againMs() };
        now.click();
      }
    });
    return true;
  }
  // copiedIds is copied for a button that copies several ids at once (a plan's
  // "Copy both ids", data-copy-ids: steps that can start, none claimed): each
  // task's row carries the mark, as if its own chip had been pressed.
  function copiedIds(btn) {
    var ids = btn.getAttribute('data-copy').split(' ');
    var marks = readMarks();
    ids.forEach(function (id) { marks[id] = [Date.now(), 'open']; });
    writeMarks(marks);
    say('Copied ' + ids.length + ' ids');
    paint();
  }
  // copied records that chip's id went to the clipboard: the toast names the
  // task, and the row carries the mark while the task waits for a claim.
  function copied(chip) {
    if (chip && chip.hasAttribute && chip.hasAttribute('data-copy-ids')) return copiedIds(chip);
    if (!chip || !chip.matches || !chip.matches(CHIP)) return;
    var id = chip.getAttribute('data-copy');
    var claim = chip.getAttribute('data-claim');
    again = { id: '', until: 0 };
    if (Object.prototype.hasOwnProperty.call(WAITS, claim)) {
      var marks = readMarks();
      marks[id] = [Date.now(), claim];
      writeMarks(marks);
    }
    say('Copied the id of ' + titleOf(chip) + ' (' + id.slice(-8) + ')');
    paint();
  }

  // With no row in focus: the task the panel shows, else the one whose page
  // this is. A plan lists many tasks and is none of them.
  function focusedChip() {
    var at = window.SeamKeys.at();
    var row = at && at.closest ? at.closest('[data-row], ' + ROW) : null;
    // A marked row copies its own first chip (a plan card: its plan: tag).
    if (row) return row.querySelector(row.hasAttribute('data-row') ? '.copy-btn[data-copy]' : CHIP);
    var open = window.SeamPanel && window.SeamPanel.isOpen();
    return document.querySelector((open ? '#read-panel-body:not([aria-busy]) > [data-work-row] ' : '.item-page[data-item="task"] ') + CHIP);
  }
  // copyFocused presses the focused row's chip; false when no task is in focus.
  function copyFocused() {
    var chip = focusedChip();
    if (!chip) return false;
    chip.click();
    return true;
  }

  window.SeamRows = { copyFocused: copyFocused, holds: holds, copied: copied, paint: paint };
  window.SeamRows.chip = focusedChip;
  document.addEventListener('seam:content-updated', paint);
  document.addEventListener('visibilitychange', paint);
  window.addEventListener('storage', function (e) { if (!e.key || e.key === KEY) paint(); });
  // The reading panel and a step's dossier draw a task with no morph: their
  // chips are painted when their content arrives.
  if (window.MutationObserver) {
    var due = 0;
    new MutationObserver(function (records) {
      if (due) return;
      for (var i = 0; i < records.length; i++) {
        var added = records[i].addedNodes;
        for (var j = 0; j < added.length; j++) {
          if (added[j].nodeType === 1 && (added[j].matches(CHIP) || added[j].querySelector(CHIP))) {
            due = setTimeout(function () { due = 0; paint(); }, 0);
            return;
          }
        }
      }
    }).observe(document.body, { childList: true, subtree: true });
  }
  paint();
})();

/* Rows: one row model on every list (the model is docs-src/reference/
   console.md, "Keyboard"; how a screen gets it is in AGENTS.md).

   The server marks a list data-rows and each of its rows data-row, with an
   id, so a live refresh keeps the row and its focus. The focus is real: on
   the row itself (tabindex="-1"), on its title link where the row has one
   marked (a[data-list-row]), or on its summary (a plan step). The Memories
   and Notes lists' rows are links and count as rows as they are. A row
   inside a row is its child: j and k stay on one level, Right goes in and
   Left comes out. A row's link is its own href, its title link or its first
   link, else its data-href; a decision key presses the row's button[data-row-key], through its
   form, so a Confirm still asks first, and a gate's empty answer gets the caret
   first. */
(function () {
  'use strict';

  var K = window.SeamKeys;
  var ROW = '[data-row], [data-ml-list] a.ml-row';
  var ALL = '.main [data-rows] [data-row], .main [data-ml-list] a.ml-row';
  var WAITS = '[data-row][data-blocking], [data-row][data-need="gate"]';
  var LAND = 'seamless-land';
  var REST_MS = 700; // a key pressed twice decides one row

  function shown(el) {
    return !!(el && el.isConnected && (el.checkVisibility ? el.checkVisibility() : el.getClientRects().length));
  }
  function all() { return Array.prototype.filter.call(document.querySelectorAll(ALL), shown); }
  // target is where a row's focus sits.
  function target(row) {
    return row.matches('a, [tabindex]') ? row : row.querySelector('a[data-list-row], summary') || row;
  }
  function rowAt(el) {
    var row = el && el.closest ? el.closest(ROW) : null;
    return row && row.closest('.main') ? row : null;
  }
  function here() { return rowAt(K.at()); }
  function parentOf(row) { return row.parentElement.closest('[data-row]'); }
  function peers(row) {
    var p = row ? parentOf(row) : null;
    return all().filter(function (r) { return parentOf(r) === p; });
  }
  // A group is the rows that share a parent: a lane, a fold, a card's steps.
  function groupOf(row) { return row.parentElement; }
  function go(row) {
    if (!row) return;
    var t = target(row);
    t.focus({ preventScroll: true });
    t.scrollIntoView({ block: 'nearest' });
  }
  function has() { return !!document.querySelector(ALL); }

  // j / k: the next or previous row of this level, or the first when no row
  // has the focus. The end of the list keeps the key.
  function step(d) {
    var cur = here(), list = peers(cur), at = list.indexOf(cur);
    go(list[at < 0 ? 0 : at + d]);
  }
  // ] / [: the first row of the next or the previous group.
  function jump(d) {
    var cur = here(), list = peers(cur), at = list.indexOf(cur);
    if (at < 0) { go(list[0]); return; }
    var g = groupOf(cur), i = at;
    while (list[i] && groupOf(list[i]) === g) i += d;
    if (d < 0 && list[i]) {
      g = groupOf(list[i]);
      while (list[i - 1] && groupOf(list[i - 1]) === g) i--;
    }
    go(list[i]);
  }
  function inside(cur) { return all().filter(function (r) { return parentOf(r) === cur; })[0]; }
  function enter() {
    var cur = here();
    if (!cur) { step(1); return; } // none in focus yet: the first row takes it
    var child = inside(cur);
    if (!child) {
      var fold = Array.prototype.filter.call(cur.querySelectorAll('details:not([open])'), function (d) {
        return shown(d) && d !== cur && rowAt(d) === cur;
      })[0];
      if (!fold) return false;
      fold.open = true;
      child = inside(cur);
    }
    go(child);
  }
  function leave() {
    var cur = here(), p = cur && parentOf(cur);
    if (!p) return false;
    go(p);
  }
  // Enter and o read the row in place: a press of the row's own link (its
  // title link, else its first link), so each screen reads as a click on it
  // does, in the panel or in the screen's own pane; a row with no link of
  // its own (a plan step) names its item in data-href, which the panel
  // opens. Shift+Enter opens the item's own page, and records this list as
  // its way back.
  function read(full) {
    var row = here();
    if (!row) return false;
    var held = row.getAttribute('data-href');
    var a = row.matches('a[href]') ? row : row.querySelector('a[data-list-row]') || (held ? null : row.querySelector('a[href]'));
    var href = a ? a.getAttribute('href') : held;
    if (!href) return false;
    var panel = window.SeamPanel;
    if (full) {
      if (panel) panel.leave(href);
      else window.SeamConsole.go(href);
    } else if (a) a.click();
    else if (!panel || !panel.open(href, target(row))) window.SeamConsole.go(href);
  }
  function onRow() { var row = here(); return !!row && K.at() === target(row); }

  // The row's button for a decision key: the row's own (not a child row's),
  // enabled, and in sight, so what a Confirm asks can be read.
  function button(key) {
    var row = here();
    if (!row) return null;
    var list = row.querySelectorAll('button[data-row-key="' + key + '"]');
    for (var i = 0; i < list.length; i++) {
      var b = list[i];
      if (!b.disabled && b.form && rowAt(b) === row && shown(b)) return b;
    }
    return null;
  }
  var restUntil = 0;
  document.addEventListener('seam:submitted', function () { restUntil = Date.now() + REST_MS; });
  // No Undo takes a gate's decision back, so one stray key never makes it.
  // While the answer is empty the key puts the caret in its field, and Enter
  // answers; with no field to write in, the button asks first (data-confirm).
  function unanswered(form) {
    var f = form.querySelector('input[type="text"][name="note"]');
    return f && !f.value.trim() && shown(f) ? f : null;
  }
  function press(key) { return pressed(button(key)); }
  function pressed(b) {
    if (!b) return false;
    var main = document.querySelector('.main');
    if (Date.now() < restUntil || (main && main.getAttribute('aria-busy') === 'true')) return;
    var field = unanswered(b.form);
    if (field) { field.focus(); return; }
    if (b.form.requestSubmit) b.form.requestSubmit(b);
    else b.click();
  }
  function words(el) { return (el.textContent || '').replace(/\s+/g, ' ').trim(); }
  function decision(key, label) {
    K.register({
      key: key, group: 'Rows', label: label,
      page: function () { return !!document.querySelector('.main [data-rows] button[data-row-key="' + key + '"]'); },
      when: function () { return !!button(key); },
      title: function () { return words(button(key)) + ': ' + words(target(here())).slice(0, 60); },
      run: function () { return press(key); }
    });
  }
  function undo() { return document.querySelector('#live-toast:not([hidden]) button.toast-action'); }

  // The arrows move the focus only from a row: with none in focus they scroll.
  function move(d) {
    return function (e) {
      if (e && e.key.length > 1 && !here()) return false;
      step(d);
    };
  }
  K.register({ key: ['j', 'ArrowDown'], group: 'Rows', label: 'Next row', repeat: true, palette: false, page: has, when: has, run: move(1) });
  K.register({ key: ['k', 'ArrowUp'], group: 'Rows', label: 'Previous row', repeat: true, palette: false, page: has, when: has, run: move(-1) });
  K.register({ key: ']', group: 'Rows', label: 'Next group', repeat: true, palette: false, page: has, when: has, run: function () { jump(1); } });
  K.register({ key: '[', group: 'Rows', label: 'Previous group', repeat: true, palette: false, page: has, when: has, run: function () { jump(-1); } });
  K.register({ key: 'Home', group: 'Rows', label: 'First row', palette: false, page: has, when: function () { return !!here(); }, run: function () { go(peers(here())[0]); } });
  K.register({ key: 'End', group: 'Rows', label: 'Last row', palette: false, page: has, when: function () { return !!here(); }, run: function () { var l = peers(here()); go(l[l.length - 1]); } });
  K.register({ key: 'ArrowRight', group: 'Rows', label: 'Into the row: its steps', palette: false, page: function () { return !!document.querySelector('.main [data-row] [data-row]'); }, when: function () { return !!here() || !!document.querySelector('.main .wk-grid'); }, run: enter });
  K.register({ key: 'ArrowLeft', group: 'Rows', label: 'Back out to the row above', palette: false, page: function () { return !!document.querySelector('.main [data-row] [data-row]'); }, when: function () { return !!here(); }, run: leave });
  // Enter on a control inside the row presses the control.
  K.register({ key: ['Enter', 'o'], group: 'Rows', label: 'Read the row in place', page: has, when: function () { return !!here(); }, run: function (e) { return e && e.key === 'Enter' && (!onRow() || here().id === 'home-card') ? false : read(false); } });
  K.register({ key: 'Shift+Enter', group: 'Rows', label: 'Open the row\u2019s own page', page: has, when: onRow, run: function () { return read(true); } });
  K.register({
    key: 'c', scope: 'shell', group: 'Rows', label: 'Copy the id of the row in focus, or of the task shown',
    page: function () { return has() || !!document.querySelector('.item-page[data-item="task"]'); },
    when: function () { return !!window.SeamRows.chip(); },
    run: function () { return window.SeamRows.copyFocused(); }
  });
  // C is the id with the task's title, a line that reads by itself in the
  // message to the agent.
  K.register({
    key: 'C', scope: 'shell', group: 'Rows', label: 'Copy the id with its title, as one line for an agent', palette: false,
    page: function () { return !!document.querySelector('.main [data-work-title]'); },
    when: function () { var c = window.SeamRows.chip(); return !!c && c.hasAttribute('data-work-title'); },
    run: function () {
      var c = window.SeamRows.chip(), id = c.getAttribute('data-copy');
      window.SeamConsole.copy('Task ' + id + ': ' + c.getAttribute('data-work-title'), function () { window.SeamRows.copied(c); });
    }
  });
  // The one item read whole, in the reading panel or on its own page, takes
  // the same keys: the button that wears the key, in what is read.
  function itemButton(key) {
    var open = window.SeamPanel && window.SeamPanel.isOpen();
    var list = document.querySelectorAll((open ? '#read-panel-body:not([aria-busy]) ' : '.main .item-page[data-item="task"] ') + 'button[data-row-key="' + key + '"]');
    if (!open && here()) return null; // a row in focus has the key
    return Array.prototype.filter.call(list, function (b) { return !b.disabled && b.form && shown(b); })[0] || null;
  }
  ['a', 'x', 'r'].forEach(function (key) {
    K.register({
      key: key, scope: 'shell', group: 'Rows', label: { a: 'Decide the task shown: send the answer, mark as handled, mark done', x: 'Drop the task shown (asks first)', r: 'Release the claim on the task shown (asks first)' }[key],
      page: function () { return !!itemButton(key); },
      when: function () { return !!itemButton(key); },
      title: function () { return words(itemButton(key)); },
      run: function () { return pressed(itemButton(key)); }
    });
  });
  decision('a', 'The row\u2019s decision: approve, send the answer, mark as handled, mark done (what cannot be undone asks first)');
  decision('x', 'Drop the row (a Confirm asks first)');
  decision('r', 'Release the row\u2019s claim (a Confirm asks first)');
  decision('s', 'Star or unstar the row');
  K.register({
    key: 'z', scope: 'shell', group: 'Rows', label: 'Undo: press the button of the notice while it shows', page: has,
    when: function () { return !!undo(); },
    title: function () { return words(undo()); },
    run: function () { undo().click(); }
  });

  // Esc in an answer goes back to where it was opened from: the row, the
  // reading panel (Esc again closes that) or the task's page. What was typed
  // stays. Home has its own (inbox.js).
  function answerFrom() {
    var at = document.activeElement;
    if (!at || !at.closest || !K.typing(at)) return null;
    var panel = at.closest('#read-panel');
    if (panel) return panel;
    if (!at.matches('input[name="note"]')) return null;
    var row = rowAt(at), step = at.closest('.step-item');
    if (step && step.querySelector('details.step')) return target(step.querySelector('details.step'));
    if (row) return row.id === 'home-card' ? null : target(row);
    return at.closest('.item-page') ? document.getElementById('main') : null;
  }
  K.register({
    key: 'Escape', scope: 'shell', typing: true, group: 'Rows', label: 'Leave the answer, back to its row', palette: false,
    when: function () { return !!answerFrom(); },
    run: function () { answerFrom().focus({ preventScroll: true }); }
  });
  // An Undo gives the focus back to the row it brought back, which its
  // landing names.
  document.addEventListener('seam:submitted', function (e) {
    var row = e.detail && e.detail.undone && e.detail.ok ? document.getElementById(location.hash.slice(1)) : null;
    if (row && row.matches(ROW) && shown(row) && !(window.SeamPanel && window.SeamPanel.isOpen())) go(row);
  });

  // A row keeps the focus across a live refresh by its id: the morph moves
  // a keyed row with its focus, and one it had to draw anew gets it back.
  var last = '';
  document.addEventListener('focusin', function (e) {
    var row = rowAt(e.target);
    last = row ? row.id : '';
  });
  document.addEventListener('seam:content-updated', function (e) {
    if (!last || !e.detail || e.detail.source !== 'live') return;
    var ae = document.activeElement;
    if (ae && ae !== document.body) return;
    var row = document.getElementById(last);
    if (row && row.matches(ROW)) target(row).focus({ preventScroll: true });
  });

  // Landing by a g-chord (shell.js leaves the mark) puts the focus on the
  // first row that waits on the owner, when the page has one.
  // A view swapped in place (navigation.js) lands the same way, ahead of
  // the page's own script, as on a load.
  function land() {
    try {
      if (sessionStorage.getItem(LAND)) {
        sessionStorage.removeItem(LAND);
        var waits = Array.prototype.filter.call(document.querySelectorAll('.main [data-rows] ' + WAITS.split(', ').join(', .main [data-rows] ')), shown)[0];
        if (waits) target(waits).focus({ preventScroll: true });
      }
    } catch (e) {}
  }
  land();
  document.addEventListener('seam:content-updated', function (e) { if (e.detail && e.detail.source === 'swap') land(); });

  window.SeamRows.target = target;
  window.SeamRows.at = rowAt;
})();
