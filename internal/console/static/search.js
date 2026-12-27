/* Command palette: Cmd/Ctrl-K, any [data-cmdk-open] trigger, or "/" on a page
   with no filter of its own opens a search-or-jump overlay on every console
   page. It answers in three layers:

   - instantly, from the page itself: the sidebar's screens ("Jump to"), a few
     actions, and the recently opened entities shell.js remembers; and, from
     one read as it opens (GET /console/help/find, help.go), what the sidebar
     leaves out -- a screen or a Settings section above the level, an optional
     feature that is off -- each with where it lives, and the glossary's words;
   - after two characters, from GET /console/search?format=json&fast=1 -- the
     same route the Search page uses, with fast=1 so a query per keystroke never
     triggers a remote embedding call (see console/search.go).

   The server's groups follow the page's rules: each kind is fetched one past
   what it shows, starred matches take their slots first, and a cut kind says
   so (group.more) with the page that shows the rest (group.moreHref). The
   palette shows the count as "5+" and ends the group with "More in Search".
   Each group head wears its kind's accent (group.accent, muted for the
   retired memories), the same one the Search page's chips and rows wear.

   The server reads the words the way the page does (console/search.go): a
   word it took as a filter comes back in data.filters and is named in one
   quiet line, a session row carries the line of its findings that matched,
   and a search that found nothing may come back with data.suggestions, the
   nearest indexed words, each a row that searches again without leaving.

   Inert when #cmdk is absent (the login page has no palette). */
(function () {
  var overlay = document.getElementById('cmdk');
  if (!overlay) return;

  var panel = overlay.querySelector('.cmdk');
  var input = document.getElementById('cmdk-input');
  var list = document.getElementById('cmdk-list');
  var allLink = document.getElementById('cmdk-all');

  // A title as the console shows it (render.go's shownTitle): its spaced
  // double hyphen a colon. The search answer carries the stored title.
  function shownTitle(t) { return String(t || '').replace(/ -{2} /g, ': '); }
  // A plan's starts at what the plan is for (itempage_plan.go's planTitleText).
  function rowTitle(r) {
    var t = shownTitle(r.title), out = t;
    if (r.kind !== 'plan') return t;
    ['plan:', r.id + ':'].forEach(function (lead) {
      var rest = out.slice(lead.length).trim();
      if (rest && out.toLowerCase().indexOf(lead.toLowerCase()) === 0) out = rest;
    });
    return out === t || out === r.id ? out : out.charAt(0).toUpperCase() + out.slice(1);
  }

  // repeats says an id only spells its row's title again: a note's slug does,
  // and beside the title it says nothing.
  function repeats(id, title) {
    function flat(s) { return String(s || '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, ''); }
    var a = flat(id), b = flat(title);
    return a.indexOf(b) === 0 || b.indexOf(a) === 0;
  }

  // shell.js, which opens Help, loads after this file.
  var shell = { openHelp: function (tab, word) { window.SeamShell.openHelp(tab, word); } };

  var MIN_CHARS = 2;      // matches the server's floor (store's ftsQuery drops 1-char tokens)
  var DEBOUNCE_MS = 180;
  var PER_GROUP = 5;

  var rows = [];          // flat list of {href, run} in render order, for arrow keys
  var sel = -1;
  var timer = null;
  var inflight = null;    // AbortController for the outstanding fetch
  var restoreFocus = null;

  function isOpen() { return !overlay.hidden; }

  function searchHref(q) {
    return '/console/search?q=' + encodeURIComponent(q || '');
  }

  // The search scopes the console level offers, rendered on the sidebar nav
  // (it is re-rendered whenever the level changes the screen set). The server's
  // JSON is level-blind by contract, so the palette -- a presentation surface --
  // narrows the groups it shows here instead.
  function visibleScopes() {
    var nav = document.querySelector('nav.nav[data-scopes]');
    if (!nav) return null;
    return (nav.getAttribute('data-scopes') || '').split(' ').filter(Boolean);
  }
  // A group belongs to its scope: the archived and superseded memories are
  // memories (group.scope); an older answer without it names its kind.
  function shown(g, scopes) {
    return !scopes || scopes.indexOf(g.scope || g.kind) !== -1;
  }
  function scopeHint() {
    var scopes = visibleScopes();
    if (!scopes || !scopes.length) return 'Keep typing to search.';
    var words = scopes.slice();
    if (words.length > 1) words[words.length - 1] = 'and ' + words[words.length - 1];
    return 'Keep typing to search ' + words.join(words.length > 2 ? ', ' : ' ') + '.';
  }

  /* ---- Local sources: pages, actions, recents ------------------------------ */

  // Pages come from the sidebar, a closed place's list included: each screen
  // says its place, and Home how many need the owner. A place with a list is a
  // row only once something is typed, after the screens: "System" is the screen
  // first. Search and the Settings sections ride along as hidden [data-jump]
  // links inside the same nav. What the sidebar does not offer comes from the
  // server (askFind), named with where it lives.
  function pages(q) {
    var out = [], tops = [];
    document.querySelectorAll('nav.nav a[href]').forEach(function (a) {
      if (a.hasAttribute('data-more')) return;
      var list = a.closest('.nav-list'), below = a.nextElementSibling;
      var holds = !list && below && below.classList.contains('nav-list');
      if (holds && !q) return;
      (holds ? tops : out).push({
        title: a.getAttribute('data-jump') || a.getAttribute('data-tip'),
        hint: a.getAttribute('data-hint') || (list ? list.getAttribute('aria-label') : holds ? 'opens ' + below.querySelector('a').dataset.tip :
          a.querySelector('[data-badge="queue"]') ? window.SeamConsole.needWords() : ''),
        about: a.getAttribute('data-hint') || found.screens[a.getAttribute('href')] || '',
        href: a.getAttribute('href'),
        key: a.getAttribute('data-key'),
        icon: a.querySelector('svg')
      });
    });
    return out.concat(tops);
  }
  // found is GET /console/help/find's last answer. It is asked for again each
  // time the palette opens, so it follows the level and the features; until it
  // arrives the palette answers from the page alone.
  var found = { places: [], words: [], screens: {} };
  function askFind() {
    fetch('/console/help/find', { headers: { Accept: 'application/json' } })
      .then(function (r) { if (!r.ok) throw new Error('find failed: ' + r.status); return r.json(); })
      .then(function (data) {
        found = { places: data.places || [], words: data.words || [], screens: data.screens || {} };
        var q = input.value.trim();
        if (isOpen() && q) render(localGroups(q), last.remote, last.status);
      })
      .catch(function () {});
  }
  function actions() {
    var out = [];
    var theme = document.getElementById('theme-toggle');
    if (theme) {
      // The theme on screen, which under System is the OS's, not the attribute's.
      var onScreen = window.SeamTheme ? window.SeamTheme.effective() : document.documentElement.getAttribute('data-theme');
      out.push({ title: 'Switch to ' + (onScreen === 'dark' ? 'light' : 'dark') + ' theme', run: function () { theme.click(); } });
    }
    // What the keys would do now on the page behind (keys.js): the shell's,
    // and the focused row's ("Mark as handled: <task>", "Copy the id").
    out = out.concat(window.SeamKeys.actions());
    out.push({ title: 'Words: what the console\u2019s terms mean', run: function () { shell.openHelp('words'); } });
    out.push({ title: 'Keyboard shortcuts', run: function () { shell.openHelp('keys'); } });
    // A navigation, not a run(): the level is chosen on its own Settings page.
    out.push({ title: 'Change experience level', href: '/console/settings?s=experience' });
    // What a lock needs here, and each project's way to its lock page.
    out.push({ title: 'Lock a project', href: '/console/settings?s=locked' });
    return out;
  }
  function recents() {
    var raw;
    try { raw = JSON.parse(localStorage.getItem('seamless-recent') || '[]'); } catch (e) { raw = []; }
    if (!Array.isArray(raw)) return [];
    var here = location.pathname;
    return raw.filter(function (r) { return r && r.href && r.title && r.href !== here; }).slice(0, 5);
  }
  // A forgiving match: every query character in order, word starts preferred.
  function score(text, q) {
    text = (text || '').toLowerCase();
    q = q.toLowerCase();
    if (!q) return 1;
    var at = text.indexOf(q);
    if (at === 0) return 4;
    if (at > 0) return text.charAt(at - 1) === ' ' ? 3 : 2;
    var i = 0;
    for (var j = 0; j < text.length && i < q.length; j++) if (text.charAt(j) === q.charAt(i)) i++;
    return i === q.length ? 1 : 0;
  }
  // called scores a row by its title, or by its last part: a section is
  // "Settings \u203a System", and "System" is its name.
  function called(title, q) { return Math.max(score(title, q), score((title || '').split(' \u203a ').pop(), q)); }
  // starts says a word of text begins with q.
  function starts(text, q) { return (' ' + (text || '').toLowerCase()).indexOf(' ' + q.toLowerCase()) >= 0; }
  // ranked keeps what q names, best first: by its title, or by a word of the
  // line that says what it is for ("version" finds Your setup), which counts
  // for more than letters scattered over a title. A line counts only while no
  // title fits, and strict drops the scattered letters.
  function ranked(items, q, strict) {
    var named = items.some(function (it) { return called(it.title, q) >= 2; });
    return items.map(function (it) {
      var s = called(it.title, q);
      if (s < 2 && !named && q.length >= MIN_CHARS && starts(it.about, q)) s = 1.5;
      return { it: it, s: s === 1 && strict ? 0 : s };
    }).filter(function (x) { return x.s > 0; }).sort(function (a, b) { return b.s - a.s; });
  }
  function items(list) { return list.map(function (x) { return x.it; }); }
  function localGroups(q) {
    var groups = [];
    var jump = ranked(pages(q), q);
    var acts = actions().filter(function (a) { return score(a.title, q) > 0; });
    if (!q) {
      var rec = recents();
      if (rec.length) groups.push({ label: 'Recent', icon: 'history', rows: rec.map(function (r) { return { title: r.title, meta: r.kind, href: r.href }; }) });
      groups.push({ label: 'Jump to', icon: 'compass', rows: items(jump).map(pageRow) });
      if (acts.length) groups.push({ label: 'Actions', icon: 'zap', rows: acts.map(actionRow) });
      return groups;
    }
    // A screen the sidebar leaves out goes first when its name fits better.
    var away = q.length < MIN_CHARS ? [] : ranked(found.places.map(function (p) {
      return { title: p.title, about: p.line, where: p.where, href: p.href };
    }), q, true);
    if (jump.length) groups.push({ label: 'Jump to', icon: 'compass', rows: items(jump).slice(0, 4).map(pageRow) });
    if (away.length) {
      var row = { label: 'Not in your sidebar', icon: 'eye-off', rows: items(away).slice(0, 4).map(placeRow) };
      if (jump.length && away[0].s <= jump[0].s) groups.push(row); else groups.unshift(row);
    }
    if (acts.length) groups.push({ label: 'Actions', icon: 'zap', rows: acts.slice(0, 3).map(actionRow) });
    var terms = q.length < 3 ? [] : found.words.filter(function (w) { return w.title.toLowerCase().indexOf(q.toLowerCase()) === 0; });
    if (terms.length) groups.push({ label: 'Words', icon: 'book-open', rows: terms.slice(0, 2).map(wordRow) });
    return groups;
  }
  function pageRow(p) {
    return { title: p.title, meta: p.hint || '', key: p.key ? 'g ' + p.key : '', href: p.href, svg: p.icon };
  }
  function placeRow(p) { return { title: p.title, desc: p.about, meta: p.where, href: p.href }; }
  function wordRow(w) {
    return { title: w.title, desc: w.line, meta: 'open in Help', run: function () { shell.openHelp('words', w.title); } };
  }
  function actionRow(a) {
    return { title: a.title, meta: a.meta || '', key: a.hint || '', run: a.run, href: a.href };
  }

  /* ---- Open / close -------------------------------------------------------- */

  function open() {
    if (isOpen()) return;
    restoreFocus = document.activeElement;
    window.SeamKeys.hold(restoreFocus);
    overlay.hidden = false;
    input.value = '';
    allLink.setAttribute('href', searchHref(''));
    render(localGroups(''), null);
    input.focus();
    askFind();
  }

  function close() {
    if (!isOpen()) return;
    if (inflight) { inflight.abort(); inflight = null; }
    if (timer) { clearTimeout(timer); timer = null; }
    overlay.hidden = true;
    panel.classList.remove('loading');
    list.innerHTML = '';
    rows = [];
    sel = -1;
    window.SeamKeys.hold(null);
    if (restoreFocus && typeof restoreFocus.focus === 'function') {
      try { restoreFocus.focus(); } catch (e) {}
    }
    restoreFocus = null;
  }

  function setSelected(i) {
    var opts = list.querySelectorAll('.cmdk-opt');
    if (!opts.length) { sel = -1; input.removeAttribute('aria-activedescendant'); return; }
    if (i < 0) i = opts.length - 1;
    if (i >= opts.length) i = 0;
    sel = i;
    opts.forEach(function (o, n) {
      var on = n === i;
      o.classList.toggle('selected', on);
      o.setAttribute('aria-selected', on ? 'true' : 'false');
    });
    var cur = opts[i];
    input.setAttribute('aria-activedescendant', cur.id);
    if (cur.scrollIntoView) cur.scrollIntoView({ block: 'nearest' });
  }

  function note(cls, text) {
    var d = document.createElement('li');
    d.className = cls;
    d.setAttribute('role', 'presentation');
    d.textContent = text;
    list.appendChild(d);
  }

  /* render paints local groups, then (when present) the server's groups. Every
     field goes in via textContent EXCEPT snippetHtml, which is the ONE innerHTML
     in this file: it is server-generated HTML from console/search.go's
     highlightSnippet, which escapes the item text before substituting <mark>.
     The page icons are cloned nodes from the sidebar, never strings. */
  var last = {};
  function render(local, remote, status) {
    last = { remote: remote, status: status };
    rows = [];
    sel = -1;
    input.removeAttribute('aria-activedescendant');
    list.innerHTML = '';

    // What was typed names a result: it goes first, unless a screen's name
    // begins with the same words.
    var q = input.value.trim(), best = named(remote, q);
    var screen = (local || []).some(function (g) { return g.rows.some(function (r) { return score(r.title, q) === 4; }); });
    if (best.length && !screen) group('Best match', 0, best.map(resultRow), 'local');
    (local || []).forEach(function (g) { group(g.label, g.rows.length, g.rows, 'local'); });
    if (best.length && screen) group('Best match', 0, best.map(resultRow), 'local');

    // The words the server read as filters ("gotcha": the memories of that
    // kind), said once above what they narrowed.
    if (remote && remote.filters && remote.filters.length && remote.groups && remote.groups.length) {
      note('cmdk-note', 'Filtered by ' + remote.filters.map(function (f) { return f.label; }).join(', ') + '.');
    }

    if (remote && remote.groups && remote.groups.length) {
      var scopes = visibleScopes();
      remote.groups.forEach(function (g) {
        if (!shown(g, scopes)) return;
        var items = (g.rows || []).slice(0, PER_GROUP).filter(function (r) { return best.indexOf(r) < 0; }).map(resultRow);
        // A cut kind: its count is a floor, and its last row opens the page
        // that shows the rest.
        if (g.more && g.moreHref) items.push({ title: 'More in Search', meta: g.label, href: g.moreHref, more: true });
        group(g.label, g.count + (g.more ? '+' : ''), items, 'remote', g);
      });
    }
    if (status) note(status.cls, status.text);
    if (rows.length) setSelected(0);
  }

  // resultRow is a row of the server's answer as the palette draws it.
  function resultRow(r) {
    var bits = [];
    if (r.favorite) bits.push('starred');
    // A session's matched line takes the place of its status, so the status
    // moves beside the project.
    if (r.kind === 'session' && r.snippetHtml && r.description) bits.push(r.description);
    if (r.retired) bits.push(r.supersededBy ? r.retired + ' by ' + r.supersededBy.name : r.retired);
    if (r.identifier && !repeats(r.identifier, r.title)) bits.push(r.identifier);
    if (r.matchedId) bits.push(r.matchedId);
    bits.push(r.project || 'global');
    bits.push(r.age);
    return {
      title: rowTitle(r), desc: r.description || '', snippetHtml: r.snippetHtml, meta: bits.join(' · '), href: r.href,
      copy: r.kind === 'task' ? r.id : r.kind === 'plan' ? 'plan:' + r.id : ''
    };
  }

  // named are the results the words name, best first, three at most: a title
  // or a slug that is what was typed, then one that begins with it, then a
  // title that has every one of several words; an open task before a closed
  // one, what is in force before what was replaced, the work before the notes
  // about it.
  function named(remote, q) {
    var out = [], scopes = visibleScopes();
    q = q.toLowerCase();
    if (!q || !remote) return out;
    var parts = q.split(/\s+/);
    (remote.groups || []).forEach(function (g) {
      if (!shown(g, scopes)) return;
      (g.rows || []).slice(0, PER_GROUP).forEach(function (r) {
        var s = 0;
        [rowTitle(r), shownTitle(r.title), r.identifier || ''].forEach(function (t) {
          t = t.toLowerCase();
          s = Math.max(s, t === q ? 4 : t.indexOf(q) === 0 ? 2 : parts.length > 1 && parts.every(function (w) { return starts(t.replace(/[^\p{L}\p{N}]+/gu, ' '), w); }) ? 1 : 0);
        });
        if (s) out.push({ r: r, s: s + (r.kind === 'plan' || r.kind === 'project' ? 0.4 : r.kind === 'task' ? 0.2 : 0) - (r.retired || /^(done|dropped)/.test(r.kind === 'task' && r.description || '') ? 0.9 : 0) });
      });
    });
    return out.sort(function (a, b) { return b.s - a.s; }).slice(0, 3).map(function (x) { return x.r; });
  }

  function group(label, count, items, source, g) {
    if (!items.length) return;
    var head = document.createElement('li');
    head.className = 'cmdk-group' + (source === 'local' ? ' local' : '');
    head.setAttribute('role', 'presentation');
    if (g && g.accent) head.setAttribute('data-search-kind', g.accent);
    if (g && g.retired) head.setAttribute('data-retired', '');
    head.textContent = label + ' ';
    if (source !== 'local') {
      var n = document.createElement('span');
      n.className = 'n';
      n.textContent = count;
      head.appendChild(n);
    }
    list.appendChild(head);

    items.forEach(function (r) {
      var li = document.createElement('li');
      li.className = 'cmdk-opt' + (source === 'local' ? ' cmdk-local' : '') + (r.more ? ' cmdk-more' : '');
      li.id = 'cmdk-opt-' + rows.length;
      li.setAttribute('role', 'option');
      li.setAttribute('aria-selected', 'false');

      if (r.svg) {
        var ic = r.svg.cloneNode(true);
        ic.setAttribute('class', 'ico cmdk-ico');
        li.appendChild(ic);
      }
      var t = document.createElement('span');
      t.className = 't';
      t.textContent = r.title;
      li.appendChild(t);

      if (r.snippetHtml || r.desc) {
        var d = document.createElement('span');
        d.className = 'd';
        if (r.snippetHtml) d.innerHTML = r.snippetHtml; // server-escaped; see the note above
        else d.textContent = r.desc;
        li.appendChild(d);
      }
      if (r.meta) {
        var meta = document.createElement('span');
        meta.className = 'meta';
        meta.textContent = r.meta;
        li.appendChild(meta);
      }
      if (r.key) {
        var k = document.createElement('kbd');
        k.className = 'cmdk-key';
        k.textContent = r.key;
        li.appendChild(k);
      }

      var idx = rows.length;
      li.addEventListener('mousemove', function () { if (sel !== idx) setSelected(idx); });
      li.addEventListener('click', function (e) { choose(rows[idx], e.metaKey || e.ctrlKey); });
      list.appendChild(li);
      rows.push({ href: r.href, run: r.run, keep: r.keep, copy: r.copy });
    });
  }

  // A row that runs something closes the palette first, unless it keeps it
  // open (a suggestion searches again in place).
  function choose(row, newTab) {
    if (!row) return;
    if (row.run) { if (!row.keep) close(); row.run(); return; }
    go(row.href, newTab);
  }

  // The nearest indexed words for a search that found nothing: each row
  // types its query into the palette and searches again.
  function suggestionGroup(data) {
    var found = (data && data.suggestions) || [];
    if (!found.length) return [];
    return [{ label: 'Did you mean', rows: found.map(function (s) {
      return { title: s.query, meta: 'search again', keep: true, run: function () {
        input.value = s.query;
        input.dispatchEvent(new Event('input'));
        input.focus();
      } };
    }) }];
  }

  function go(href, newTab) {
    if (!href) return;
    if (newTab) { window.open(href, '_blank'); return; }
    close();
    if (window.SeamConsole && window.SeamConsole.go) window.SeamConsole.go(href);
    else location.href = href;
  }

  function run(q) {
    if (inflight) inflight.abort();
    var ctl = new AbortController();
    inflight = ctl;
    panel.classList.add('loading');
    fetch(searchHref(q) + '&format=json&fast=1', {
      headers: { Accept: 'application/json' },
      signal: ctl.signal
    }).then(function (r) {
      if (!r.ok) throw new Error('search failed: ' + r.status);
      return r.json();
    }).then(function (data) {
      if (ctl !== inflight) return; // superseded by a newer keystroke
      panel.classList.remove('loading');
      var local = localGroups(q);
      var scopes = visibleScopes();
      var none = !(data.groups || []).some(function (g) { return shown(g, scopes); });
      var status = none ? { cls: 'cmdk-empty', text: local.length ? 'No knowledge or work matches "' + q + '".' : 'No results for "' + q + '".' } : null;
      render(none ? local.concat(suggestionGroup(data)) : local, data, status);
    }).catch(function (err) {
      if (err && err.name === 'AbortError') return;
      if (ctl !== inflight) return;
      panel.classList.remove('loading');
      // Surface it: a silently empty palette reads as "nothing matched".
      render(localGroups(q), null, { cls: 'cmdk-error', text: 'Search is unavailable right now.' });
    });
  }

  input.addEventListener('input', function () {
    var q = input.value.trim();
    allLink.setAttribute('href', searchHref(q));
    if (timer) clearTimeout(timer);
    if (inflight) { inflight.abort(); inflight = null; }
    panel.classList.remove('loading');
    var local = localGroups(q);
    if (q.length < MIN_CHARS) {
      render(local, null, q ? { cls: 'cmdk-empty', text: scopeHint() } : null);
      return;
    }
    render(local, null, null);
    panel.classList.add('loading');
    timer = setTimeout(function () { run(q); }, DEBOUNCE_MS);
  });

  input.addEventListener('keydown', function (e) {
    if (e.key === 'ArrowDown') { e.preventDefault(); setSelected(sel + 1); return; }
    if (e.key === 'ArrowUp') { e.preventDefault(); setSelected(sel - 1); return; }
    if (e.key === 'Enter') {
      e.preventDefault();
      var q = input.value.trim();
      if (sel >= 0 && rows[sel]) { choose(rows[sel], e.metaKey || e.ctrlKey); }
      else if (q) { go(searchHref(q), e.metaKey || e.ctrlKey); }
      return;
    }
    // Cmd/Ctrl+C copies the highlighted task's or plan's id, the form an agent
    // takes, while no text is selected in the field.
    if ((e.metaKey || e.ctrlKey) && e.key === 'c' && input.selectionStart === input.selectionEnd && rows[sel] && rows[sel].copy) {
      var id = rows[sel].copy;
      e.preventDefault();
      window.SeamConsole.copy(id, function () { window.SeamConsole.flash('Copied ' + id + '.'); });
      return;
    }
    // Trap Tab inside the dialog. Only two stops exist (the input and the
    // see-all link), so either direction lands on the other one.
    if (e.key === 'Tab') {
      e.preventDefault();
      allLink.focus();
    }
  });

  allLink.addEventListener('keydown', function (e) {
    if (e.key === 'Tab') { e.preventDefault(); input.focus(); }
  });

  // Backdrop click closes; a click inside the panel must not.
  overlay.addEventListener('click', function (e) {
    if (!panel.contains(e.target)) close();
  });

  // Any element can open the palette (the sidebar's search field, the phone
  // bar's search button); delegated so a morph-replaced trigger keeps working.
  document.addEventListener('click', function (e) {
    var trigger = e.target.closest ? e.target.closest('[data-cmdk-open]') : null;
    if (!trigger) return;
    e.preventDefault();
    open();
  });

  // The page's own filter, when it has one (library rails, Sessions, Projects,
  // the Search page's query). "/" means "narrow what I am looking at" first.
  function pageFilter() {
    var el = document.querySelector('.main [data-page-filter], .main .lib-query input[name="q"]');
    return el && el.offsetParent !== null ? el : null;
  }

  // The palette's scope and keys (keys.js). It is modal: while it is open
  // only its own keys act, Esc closes it alone, and its input keeps the
  // arrows, Enter and Tab (the listeners above). "/" is the page's: it waits
  // while the reading panel is open.
  var K = window.SeamKeys;
  K.scope({ name: 'palette', rank: 90, kind: 'modal', isOpen: isOpen, close: close });
  K.register({
    key: 'Mod+k', scope: '*', typing: true, label: 'Search or jump to a page', palette: false,
    run: function () { if (isOpen()) close(); else open(); }
  });
  K.register({
    key: '/', label: 'Filter this page (search when it has no filter)', palette: false,
    run: function () {
      var filter = pageFilter();
      if (filter) { filter.focus(); if (filter.select) filter.select(); }
      else open();
    }
  });
})();
