/* The console's keys: one registry, one scope stack, one listener.

   Every page-level key is a register() call, and this file's keydown
   listener is the only one on the document that reads a page-level key. A
   widget keeps the keys that mean something only inside it (the palette's
   input, the switcher's field, a chart's roving focus, a tab bar, the 3D
   scene's canvas): its own listener sits on it, or is delegated and returns
   at once for any other target.

   A scope is something that holds the keyboard while it is open
   (scope({name, rank, kind, isOpen, close, layer, key})). The open scopes,
   highest rank first, are the stack. Three kinds:
   - modal (the palette, the ? sheet, a g-chord): only its own keys act.
   - layer (the reading panel, and the page under everything): its keys and
     the shell's act; the page's keys wait while the panel is open.
   - esc (an open menu, a pinned hint, an armed Confirm, the phone drawer,
     the detail pane): it takes Esc alone, and every other key passes.
   Esc closes the top scope that has a close, and only that one. Tab stays
   inside the top scope that names a layer.

   A key is register({key, scope, label, group, when, page, run, ...}):
   - key: 'j', 'Shift+Enter', 'Mod+k' (Cmd or Ctrl), or a list of them. A
     modifier acts only where the key names it.
   - scope: 'page' (default), 'shell' (the page and the panel), a scope's
     name, or '*' (anywhere, a modal scope too).
   - when(): the key acts now. page(): this page has a use for it, which
     puts it first on the ? sheet. Both read at(), never an event.
   - run(e): false means "not mine", and the next key registered is tried.
   - repeat: a held key repeats. typing: it acts in a text field too.
   - screen: the path of the screen it belongs to; at a level that hides
     the screen the key is not listed.
   No key acts while the owner types (an input, a textarea, a select, an
   editable element), while an input method is composing, or on an event
   another listener has already taken.

   The ? sheet (fill) and the palette's Actions (actions) are drawn from the
   same list, so they say what the keys do and nothing else. */
(function () {
  'use strict';

  var scopes = [{ name: 'page', rank: 0, kind: 'layer', isOpen: function () { return true; } }];
  var keys = [];
  var from = null;

  function typing(el) {
    if (!el || !el.tagName) return false;
    var tag = el.tagName;
    return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || !!el.isContentEditable;
  }
  // at is the element the keys act on: the one in focus, or, while the
  // palette or the sheet is open, the one that was (hold).
  function at() { return from && from.isConnected ? from : document.activeElement; }
  function hold(el) { from = el || null; }

  // A widget that reads the named keys itself (arrows, Home, End, Enter).
  var OWN = '[role="tab"], canvas, .chart, .area[data-hover], .mom-cal-grid, #detail-pane, details.menu[open], [data-own-keys]';
  function own(el) { return !!(el && el.closest && el.closest(OWN)); }

  function scope(def) {
    scopes.push(def);
    scopes.sort(function (a, b) { return b.rank - a.rank; });
  }
  function stack() { return scopes.filter(function (s) { return s.isOpen(); }); }
  function top() { return stack()[0].name; }
  function allows(name, open) {
    if (name === '*') return true;
    for (var i = 0; i < open.length; i++) {
      var s = open[i];
      if (s.kind === 'esc') continue;
      if (s.kind === 'modal') return name === s.name;
      return name === s.name || name === 'shell';
    }
    return false;
  }
  function register(def) {
    def.keys = [].concat(def.key);
    def.scope = def.scope || 'page';
    keys.push(def);
    return def;
  }
  // forget takes a key or a scope out again: a page script's, as its screen
  // is left without a new document (navigation.js, life.key and life.scope).
  function forget(def) {
    var i = keys.indexOf(def);
    if (i >= 0) keys.splice(i, 1);
    i = scopes.indexOf(def);
    if (i > 0) scopes.splice(i, 1);
  }

  function combo(e) {
    var k = e.key, mod = e.metaKey || e.ctrlKey;
    if (k.length === 1 && mod) k = k.toLowerCase();
    return (mod ? 'Mod+' : '') + (e.altKey ? 'Alt+' : '') + (e.shiftKey && k.length > 1 ? 'Shift+' : '') + k;
  }
  function done(e) { e.preventDefault(); e.stopPropagation(); }
  function tabStops(layer) {
    return Array.prototype.filter.call(layer.querySelectorAll('a[href], button, input, select, textarea, [tabindex]'), function (el) {
      return el.tabIndex >= 0 && !el.disabled && el.getClientRects().length > 0;
    });
  }
  function trap(e, layer) {
    var stops = tabStops(layer);
    var edge = stops[e.shiftKey ? 0 : stops.length - 1];
    if (edge && document.activeElement !== edge && layer.contains(document.activeElement)) return;
    e.preventDefault();
    var to = stops[e.shiftKey ? stops.length - 1 : 0];
    if (to) to.focus();
  }

  document.addEventListener('keydown', function (e) {
    if (e.defaultPrevented || e.isComposing || e.keyCode === 229) return;
    if (/^(Shift|Control|Alt|Meta|CapsLock)$/.test(e.key)) return;
    var open = stack(), c = combo(e), i, s;
    var busy = typing(e.target) || typing(document.activeElement);
    if (e.key === 'Tab') {
      for (i = 0; i < open.length; i++) {
        var layer = open[i].layer && open[i].layer();
        if (layer) { trap(e, layer); return; }
      }
      return;
    }
    if (c === 'Escape') {
      for (i = 0; i < open.length; i++) {
        s = open[i];
        if (!s.close || (busy && s.typing === false)) continue;
        s.close();
        done(e);
        return;
      }
    }
    s = open[0];
    if (s.kind === 'modal' && s.key && !busy) {
      if (s.key(e, c) !== false) { done(e); return; }
      open = stack();
    }
    var named = /^(Shift\+)?(Arrow|Home|End|Enter)/.test(c) && own(e.target);
    for (i = 0; i < keys.length; i++) {
      var k = keys[i];
      if (k.keys.indexOf(c) < 0 || (busy && !k.typing) || (named && k.scope !== '*')) continue;
      if (!allows(k.scope, open) || (k.when && !k.when())) continue;
      if (e.repeat && !k.repeat) { done(e); return; }
      if (k.run(e) === false) continue;
      done(e);
      return;
    }
  }, true);

  /* ---- What the registry holds, for the ? sheet and the palette ------------ */

  var SHOW = { Mod: '\u2318', Escape: 'esc', Enter: 'enter', Shift: 'shift', ArrowDown: '\u2193', ArrowUp: '\u2191', ArrowLeft: '\u2190', ArrowRight: '\u2192', ' ': 'space' };
  function offered(k) {
    return !k.screen || !!document.querySelector('nav.nav a[href="' + k.screen + '"]');
  }
  // list is every key a level offers, this page's first.
  function list() {
    var here = [], rest = [];
    keys.forEach(function (k) {
      if (!offered(k)) return;
      (k.page && k.page() ? here : rest).push(k);
    });
    return { here: here, rest: rest };
  }
  function row(k) {
    var div = document.createElement('div');
    var dt = document.createElement('dt');
    k.keys.forEach(function (key, i) {
      if (i) dt.appendChild(document.createTextNode(' '));
      key.split('+').forEach(function (part) {
        var kbd = document.createElement('kbd');
        kbd.textContent = SHOW[part] || part;
        dt.appendChild(kbd);
      });
    });
    var dd = document.createElement('dd');
    dd.textContent = k.label;
    div.setAttribute('data-key', k.keys.join(' '));
    div.appendChild(dt);
    div.appendChild(dd);
    return div;
  }
  function section(title, rows) {
    var sec = document.createElement('section');
    var h = document.createElement('h3');
    h.textContent = title;
    var dl = document.createElement('dl');
    rows.forEach(function (k) { dl.appendChild(row(k)); });
    sec.appendChild(h);
    sec.appendChild(dl);
    return sec;
  }
  // fill draws the sheet into box, ahead of what the page wrote there (the
  // "Go to" group): "On this page", then "Anywhere", then each group in the
  // order its first key was registered.
  function fill(box) {
    var l = list(), groups = ['Anywhere'], by = { Anywhere: [] };
    Array.prototype.forEach.call(box.querySelectorAll('section[data-keys]'), function (old) { old.remove(); });
    var tail = box.firstElementChild;
    function add(title, rows) {
      if (!rows.length) return;
      var sec = section(title, rows);
      sec.setAttribute('data-keys', '');
      box.insertBefore(sec, tail);
    }
    add('On this page', l.here);
    l.rest.forEach(function (k) {
      var g = k.group || 'Anywhere';
      if (!by[g]) { by[g] = []; groups.push(g); }
      by[g].push(k);
    });
    groups.forEach(function (g) { add(g, by[g]); });
  }
  // actions is what the palette offers: each key that would act now on the
  // page behind it, by its label (title(), where a key names its row).
  function actions() {
    var open = stack().filter(function (s) { return s.kind !== 'modal'; });
    return keys.filter(function (k) {
      return k.palette !== false && offered(k) && allows(k.scope, open) && (!k.when || k.when());
    }).map(function (k) {
      return { title: k.title ? k.title() : k.label, hint: k.keys[0].length === 1 ? k.keys[0] : '', run: function () { k.run(null); } };
    });
  }

  // Esc is the scopes' key: listed, and run by the stack above, never here.
  register({ key: 'Escape', scope: '*', label: 'Close the top thing: search, this sheet, a menu, the reading panel', when: function () { return false; }, run: function () { return false; } });

  window.SeamKeys = {
    register: register, forget: forget, scope: scope, top: top, typing: typing, own: own,
    at: at, hold: hold, list: list, fill: fill, actions: actions
  };
})();
