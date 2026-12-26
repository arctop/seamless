/* Help: the dialog that ? opens (plan:console-next S11), with three tabs. This
   screen says what the page behind is for and leads into its section of the
   guide, Words is the glossary with a filter, and Keys is the key registry's
   sheet (keys.js fill), this page's keys first.

   shell.js loads this file, and through it help.css, the first time Help
   opens; a page carries the empty layer (#help) and nothing else. The dialog
   itself is GET /console/help/sheet?at=<this page>, drawn again each time, so
   a page that changed in place is the one it speaks of. Everything it shows is
   in the binary: it needs no network.

   window.SeamHelp(tab, word) opens it: tab is 'screen' (the default), 'words'
   or 'keys', and word filters Words. A second ?, Esc, the close button and the
   scrim leave it, and the focus goes back to where it was. */
(function () {
  'use strict';

  var box = document.getElementById('help');
  var K = window.SeamKeys, S = window.SeamShell;
  if (!box || window.SeamHelp) return;

  var css = document.createElement('link');
  css.rel = 'stylesheet';
  css.href = box.getAttribute('data-css');
  var styled = new Promise(function (done) { css.onload = css.onerror = done; });
  document.head.appendChild(css);

  var back = null;    // where the focus was
  var behind = null;  // undoes what holds the page behind
  var asking = false;

  function isOpen() { return !box.hidden; }
  function $(id) { return document.getElementById(id); }
  function tabs() { return Array.prototype.slice.call(box.querySelectorAll('[data-help-tab]')); }

  function open(tab, word) {
    if (isOpen()) { select(tab || 'screen', word); return; }
    if (asking) return;
    asking = true;
    back = document.activeElement;
    var at = location.pathname + location.search;
    fetch('/console/help/sheet?at=' + encodeURIComponent(at), { credentials: 'same-origin', headers: { Accept: 'text/html' } })
      .then(function (r) {
        if (new URL(r.url || location.href, location.href).pathname === '/console/login') {
          location.assign('/console/login?next=' + encodeURIComponent(at));
          return null;
        }
        if (!r.ok) throw new Error('http ' + r.status);
        return Promise.all([r.text(), styled]);
      })
      .then(function (got) { if (got) show(got[0], tab || 'screen', word); })
      .catch(function () { S.say('Help could not load: this page lost the server. Try again once it is back.'); })
      .finally(function () { asking = false; });
  }

  function show(html, tab, word) {
    box.innerHTML = html;
    // The keys act on what had the focus, so "On this page" is the page's.
    K.hold(back);
    K.fill($('keys-list'));
    fillGoto();
    box.hidden = false;
    behind = S.hold(box, '.skip-link, .shell, #read-panel');
    select(tab, word);
  }

  function close() {
    if (!isOpen()) return;
    box.hidden = true;
    box.textContent = '';
    K.hold(null);
    if (behind) { behind(); behind = null; }
    if (back && back.isConnected && back.focus) { try { back.focus(); } catch (e) {} }
  }

  // select shows a tab. The focus goes to it, or to the filter when a word
  // is asked for.
  function select(name, word) {
    tabs().forEach(function (t) {
      var on = t.getAttribute('data-help-tab') === name;
      t.setAttribute('aria-selected', on ? 'true' : 'false');
      t.classList.toggle('on', on);
      t.tabIndex = on ? 0 : -1;
      $(t.getAttribute('aria-controls')).hidden = !on;
      if (on) t.focus();
    });
    if (word) {
      $('help-filter').value = word;
      filter();
      $('help-filter').focus();
    }
  }

  // Go to: the sidebar's own links and their letters.
  function fillGoto() {
    S.gotoLinks().forEach(function (a) {
      var row = document.createElement('div');
      var dt = document.createElement('dt');
      var kbd = document.createElement('kbd');
      kbd.textContent = a.getAttribute('data-key');
      dt.appendChild(kbd);
      var dd = document.createElement('dd');
      var label = a.querySelector('.nav-label');
      dd.textContent = label ? label.textContent : a.getAttribute('data-tip') || a.getAttribute('href');
      row.appendChild(dt);
      row.appendChild(dd);
      $('keys-goto').appendChild(row);
    });
  }

  // filter keeps the terms that hold what is typed, those named so first.
  function filter() {
    var q = $('help-filter').value.trim().toLowerCase();
    var list = $('help-list');
    var rows = Array.prototype.slice.call(list.children);
    if (!list.seamOrder) list.seamOrder = rows;
    var named = [], rest = [];
    list.seamOrder.forEach(function (row) {
      var name = row.getAttribute('data-word').toLowerCase();
      var hit = !q || name.indexOf(q) >= 0 || row.textContent.toLowerCase().indexOf(q) >= 0;
      row.hidden = !hit;
      if (hit) (q && name.indexOf(q) >= 0 ? named : rest).push(row);
    });
    named.concat(rest).forEach(function (row) { list.appendChild(row); });
    var n = named.length + rest.length;
    $('help-count').textContent = n === 1 ? '1 word' : n + ' words';
  }

  box.addEventListener('input', function (e) { if (e.target.id === 'help-filter') filter(); });
  box.addEventListener('click', function (e) {
    var t = e.target;
    if (t === box || t.closest('[data-help-close]')) { close(); return; }
    var tab = t.closest('[data-help-tab]');
    if (tab) { select(tab.getAttribute('data-help-tab')); return; }
    var word = t.closest('[data-help-word]');
    if (word) { select('words', word.getAttribute('data-help-word')); return; }
    // The guide opens in the reading panel, over the page Help stood on. A
    // modified click, and a page of the website, are the browser's.
    var a = t.closest('a[href^="/console/help"]');
    if (!a || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    var href = a.getAttribute('href'), from = back === document.body ? null : back;
    close();
    if (window.SeamPanel && window.SeamPanel.open(href, from)) e.preventDefault();
  });
  // The arrow keys move between the tabs, as in any tab list.
  box.addEventListener('keydown', function (e) {
    var tab = e.target.closest && e.target.closest('[data-help-tab]');
    if (!tab || e.metaKey || e.ctrlKey || e.altKey) return;
    var all = tabs(), i = all.indexOf(tab);
    var to = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: all.length - 1 }[e.key];
    if (to === undefined) return;
    e.preventDefault();
    select(all[(to + all.length) % all.length].getAttribute('data-help-tab'));
  });

  // Modal: while Help is open only its own keys act (keys.js). A second ?
  // closes it, unless it is typed into the filter.
  K.scope({
    name: 'sheet', rank: 80, kind: 'modal', isOpen: isOpen, close: close, layer: function () { return box; },
    key: function (e, combo) { if (combo !== '?') return false; close(); }
  });

  window.SeamHelp = open;
})();
