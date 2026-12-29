window.SEAM_NO_LIVE_REFRESH = true; // this screen is the live feed -- it owns its own updates
(function () {
  var feed = document.getElementById('ix-feed');
  var tabsEl = document.getElementById('ix-tabs');
  var kindsEl = document.getElementById('ix-kinds');
  var emptyEl = document.getElementById('ix-empty');
  var emptyLoadBtn = document.getElementById('ix-empty-load');
  var pauseBtn = document.getElementById('ix-pause');
  var olderWrap = document.querySelector('.ix-more');
  var olderBtn = document.getElementById('ix-older');
  var liveEl = document.getElementById('ix-live');
  var historyMenu = document.getElementById('ix-history-menu');
  var historyBtns = historyMenu ? historyMenu.querySelectorAll('[data-ix-window]') : [];
  var tabsMenu = document.getElementById('ix-tabs-menu');
  var tabsLabel = document.getElementById('ix-tabs-label');
  var historyFeedback = document.getElementById('ix-history-feedback');
  var historyStatus = document.getElementById('ix-history-status');
  var countEl = document.getElementById('ix-count');
  var emptyCopy = document.getElementById('ix-empty-copy');
  var emptyHelp = document.getElementById('ix-empty-help');
  if (!feed || !window.IX) return;

  // Remember only the window the owner last loaded, in this browser
  // (IX.rememberedWindow), and offer it as the first quick-load button.
  // A visit opens with the newest few interactions (#ix-preload, under the
  // "Before you arrived" divider) and adds anything older only when asked.
  var WINDOWS = [60, 300, 900, 3600, 14400, 86400];
  var remembered = window.IX.rememberedWindow(WINDOWS);
  var historySecs = remembered || 300;

  // This page IS the live view -- suppress the global "refresh" pill.
  var pill = document.getElementById('live-pill');
  if (pill) pill.remove();

  var maxRows = 500;         // cap on buffered rows; grows as older pages are loaded
  var rows = {};              // id -> {data, el}
  var order = [];            // ids, newest-first
  var attribution = {};      // session id -> latest non-empty {harness, model}
  var filter = 'all';        // session filter: 'all' | sessionId | '__none__'
  var kindFilter = 'all';    // category filter: 'all' | '__err__' | tool | inject | session | plan
  var paused = false;
  var buffer = [];           // live frames held back while paused / a row is open
  var buffered = {};         // id set keeps reconnect gap-fill from duplicating held rows
  var cursor = null;         // {ts,id,afterTs} for the next page in an added history window
  var last = { ts: new Date().toISOString(), id: '' }; // clean-feed / reconnect anchor
  // Loaded history sits under a "Before you arrived" divider; what arrived
  // live stays above it. arrived is when the server rendered the page (its
  // clock is the events' clock), else this page's load: a row older than it
  // is history the owner added.
  var arrived = feed.getAttribute('data-opened') || last.ts;
  var divider = window.IX.arrivalDivider(arrived);
  feed.appendChild(divider);

  function shortId(id) { return window.IX.shortId(id); }

  function beforeArrival(d) {
    var t = Date.parse(d.ts), a = Date.parse(arrived);
    return !isNaN(t) && !isNaN(a) && t < a;
  }

  // placeDivider moves the divider above the newest visible history row, or
  // hides it while none is in view. Rows are kept newest-first in order.
  function placeDivider() {
    var first = null;
    for (var i = 0; i < order.length; i++) {
      var r = rows[order[i]];
      if (r && r.el && !r.el.hidden && beforeArrival(r.data)) { first = r.el; break; }
    }
    divider.hidden = !first;
    if (first && divider.nextSibling !== first) feed.insertBefore(divider, first);
  }

  function anyOpen() { return !!feed.querySelector('details.ix-row[open]'); }

  function el(tag, cls, text) { return window.IX.el(tag, cls, text); }

  // Category of an event kind -- mirrors internal/console volCategory + the
  // histogram stack keys, so the kind filter and the bars agree.
  function cat(kind) {
    if (/^tool\./.test(kind)) return 'tool';
    if (kind === 'retrieval.injected') return 'inject';
    if (kind === 'hook.prompt') return 'prompt';
    if (kind.indexOf('session.') === 0) return 'session';
    if (kind.indexOf('plan.') === 0 || kind === 'subagent.captured') return 'plan';
    return '';
  }

  function buildRow(d) { return window.IX.buildRow(d); }

  // Session attribution is mutable: a Claude session starts before its
  // transcript has a model, and a later prompt/end row fills it in. Remember
  // non-empty values, apply them to sparse future rows, and patch existing cards
  // from the same session without reloading or rebuilding an open disclosure.
  function rememberAttribution(d) {
    if (!d.sessionId) return;
    var known = attribution[d.sessionId] || { harness: '', model: '' };
    var changed = false;
    if (d.harness && d.harness !== known.harness) { known.harness = d.harness; changed = true; }
    if (d.model && d.model !== known.model) { known.model = d.model; changed = true; }
    attribution[d.sessionId] = known;
    if (!d.harness && known.harness) d.harness = known.harness;
    if (!d.model && known.model) d.model = known.model;
    if (!changed) return;
    order.forEach(function (id) {
      var prior = rows[id];
      if (!prior || prior.data.sessionId !== d.sessionId) return;
      if (known.harness) prior.data.harness = known.harness;
      if (known.model) prior.data.model = known.model;
      window.IX.setAgentPill(prior.el, prior.data.harness, prior.data.model);
    });
  }

  // --- Filtering: session and category apply to the rows already in memory ---
  function matches(d) {
    var sess = filter === 'all' ||
      (filter === '__none__' && !d.sessionId) ||
      filter === d.sessionId;
    var kind = kindFilter === 'all' ||
      (kindFilter === '__err__' ? !!d.isError : cat(d.kind) === kindFilter);
    return sess && kind;
  }

  // The same sentence from the same session, again and again, is one row with
  // how many times it was said, as every feed of the console folds one
  // (collapseRepeats); the number is a button that shows each. Never across
  // the divider, and never a row that is open. It answers how many events the
  // filters keep.
  var unfolded = {};
  function said(d) { return [d.sessionId, d.kind, d.label, d.summary, beforeArrival(d)].join('\u0000'); }
  function times(r, n) {
    var chip = r.el.querySelector('.ix-times');
    if (n < 2) { if (chip) chip.remove(); return; }
    if (!chip) {
      chip = el('button', 'ix-times feed-times');
      chip.type = 'button';
      chip.onclick = function (e) { e.preventDefault(); unfolded[said(r.data)] = true; updateEmpty(); };
      r.el.querySelector('summary').appendChild(chip);
    }
    chip.textContent = '\u00d7' + n;
    chip.setAttribute('aria-label', 'Said ' + n + ' times: show each');
  }
  function foldRepeats() {
    var head = null, n = 0, kept = 0;
    order.forEach(function (id) {
      var r = rows[id], on = matches(r.data);
      r.el.hidden = !on;
      if (!on) return;
      kept++;
      if (head && !r.el.open && !unfolded[said(r.data)] && said(r.data) === said(head.data)) { r.el.hidden = true; n++; return; }
      if (head) times(head, n);
      head = r;
      n = 1;
    });
    if (head) times(head, n);
    return kept;
  }

  function newer(a, b) { // is a strictly newer than b?
    if (!b) return true;
    var at = Date.parse(a.ts), bt = Date.parse(b.ts);
    if (!isNaN(at) && !isNaN(bt) && at !== bt) return at > bt;
    if (a.ts !== b.ts) return String(a.ts) > String(b.ts);
    return String(a.id || '') > String(b.id || '');
  }

  // Insert by timestamp instead of assuming network arrival order. SSE races
  // with a history request, so append/prepend alone can misplace an event.
  function insert(d) {
    if (rows[d.id]) return false; // dedupe
    rememberAttribution(d);
    var node = buildRow(d);
    rows[d.id] = { data: d, el: node };
    var at = order.length;
    for (var i = 0; i < order.length; i++) {
      if (newer(d, rows[order[i]].data)) { at = i; break; }
    }
    if (at === order.length) {
      feed.appendChild(node);
      order.push(d.id);
    } else {
      feed.insertBefore(node, rows[order[at]].el);
      order.splice(at, 0, d.id);
    }
    trim();
    return true;
  }

  function trim() {
    while (order.length > maxRows) {
      var id = order.pop();
      var r = rows[id];
      if (r && r.el && r.el.parentNode) r.el.parentNode.removeChild(r.el);
      delete rows[id];
    }
  }

  function handleLive(d) {
    if (rows[d.id] || buffered[d.id]) {
      if (newer(d, last)) last = { ts: d.ts, id: d.id };
      return;
    }
    if (newer(d, last)) last = { ts: d.ts, id: d.id };
    if (paused || anyOpen()) {
      buffered[d.id] = true;
      buffer.push(d);
      reflectBuffer();
      return;
    }
    insert(d);
    refreshTabs();
    updateEmpty();
  }

  function flushBuffer() {
    if (!buffer.length) return;
    buffer.forEach(function (d) {
      insert(d);
      if (newer(d, last)) last = { ts: d.ts, id: d.id };
    });
    buffer = [];
    buffered = {};
    reflectBuffer();
    refreshTabs();
    updateEmpty();
  }

  function reflectBuffer() {
    pauseBtn.setAttribute('aria-pressed', String(paused));
    pauseBtn.textContent = paused
      ? (buffer.length ? 'Resume · +' + buffer.length : 'Resume')
      : 'Pause';
  }

  function updateEmpty() {
    var visible = foldRepeats();
    if (countEl) countEl.textContent = String(visible);
    emptyEl.hidden = visible > 0;
    if (emptyCopy) {
      emptyCopy.textContent = order.length
        ? 'No interactions match the active type and session filters.'
        : 'Listening for new interactions';
    }
    if (emptyHelp) {
      emptyHelp.textContent = order.length
        ? 'Adjust the event type or the session to bring loaded events back into view.'
        : 'New events will appear here at the top. Load an earlier window when you need context.';
    }
    if (emptyLoadBtn) emptyLoadBtn.hidden = order.length > 0;
    var quick = document.getElementById('ix-quick');
    if (quick) quick.hidden = order.length > 0;
    if (olderWrap) olderWrap.hidden = !cursor;
    placeDivider();
  }

  function refreshTabs() {
    var counts = {}; var names = {}; var faces = {}; var latest = {}; var none = 0;
    order.forEach(function (id) {
      var d = rows[id].data;
      if (!d.sessionId) { none++; return; }
      counts[d.sessionId] = (counts[d.sessionId] || 0) + 1;
      names[d.sessionId] = d.sessionName || shortId(d.sessionId);
      if (d.faceSrc) faces[d.sessionId] = d;
      if (!latest[d.sessionId] || d.ts > latest[d.sessionId]) latest[d.sessionId] = d.ts;
    });
    var sids = Object.keys(counts).sort(function (a, b) {
      return latest[a] < latest[b] ? 1 : latest[a] > latest[b] ? -1 : 0;
    });
    var tabs = [{ key: 'all', label: 'All', n: order.length }];
    sids.forEach(function (sid) { tabs.push({ key: sid, label: names[sid], n: counts[sid] }); });
    if (none) tabs.push({ key: '__none__', label: 'unattributed', n: none });

    // The session the feed is narrowed to left it: back to every session.
    if (!tabs.some(function (t) { return t.key === filter; })) filter = 'all';
    // Drawn again only when it changed, and never under a hand on it: the
    // menu's choices are buttons, one a session, the chosen one marked.
    var drawn = filter + '|' + tabs.map(function (t) { return t.key + t.label + t.n; }).join('|');
    if (drawn === tabsEl.seamDrawn || (tabsEl.seamDrawn && tabsMenu && tabsMenu.open)) return;
    tabsEl.seamDrawn = drawn;
    tabsEl.textContent = '';
    tabs.forEach(function (t) {
      var b = el('button', filter === t.key ? 'on' : '', t.label);
      b.type = 'button';
      // A session's choice wears the agent's face.
      if (faces[t.key]) b.insertBefore(window.IX.faceOf(faces[t.key]), b.firstChild);
      b.setAttribute('data-ix-session', t.key);
      if (filter === t.key) b.setAttribute('aria-current', 'true');
      b.appendChild(el('small', '', String(t.n)));
      tabsEl.appendChild(b);
      if (filter === t.key && tabsLabel) tabsLabel.textContent = t.label;
    });
  }
  tabsEl.addEventListener('click', function (e) {
    var b = e.target.closest ? e.target.closest('[data-ix-session]') : null;
    if (!b) return;
    filter = b.getAttribute('data-ix-session');
    if (tabsMenu) tabsMenu.open = false;
    refreshTabs();
    updateEmpty();
  });
  if (tabsMenu) tabsMenu.addEventListener('toggle', function () { if (!tabsMenu.open) refreshTabs(); });

  // --- Kind (category) filter segments ---
  if (kindsEl) {
    kindsEl.addEventListener('click', function (e) {
      var seg = e.target.closest ? e.target.closest('.ix-seg[data-cat]') : null;
      if (!seg) return;
      kindFilter = seg.getAttribute('data-cat');
      var segs = kindsEl.querySelectorAll('.ix-seg');
      for (var i = 0; i < segs.length; i++) segs[i].classList.toggle('active', segs[i] === seg);
      updateEmpty();
    });
  }

  // --- Explicit history import ---------------------------------------------
  // historyLabel is the chosen window in words, as its menu button says it
  // ("the last hour").
  function historyLabel() {
    for (var i = 0; i < historyBtns.length; i++) {
      if (parseInt(historyBtns[i].getAttribute('data-ix-window'), 10) !== historySecs) continue;
      var label = historyBtns[i].textContent || '';
      return label.charAt(0).toLowerCase() + label.slice(1);
    }
    return 'the chosen window';
  }

  function syncHistoryChoice() {
    // The window loaded last is marked in the menu.
    for (var i = 0; i < historyBtns.length; i++) {
      var on = remembered === parseInt(historyBtns[i].getAttribute('data-ix-window'), 10);
      historyBtns[i].classList.toggle('on', on);
      if (on) historyBtns[i].setAttribute('aria-current', 'true');
      else historyBtns[i].removeAttribute('aria-current');
    }
    if (emptyLoadBtn) {
      emptyLoadBtn.textContent = 'Load ' + historyLabel();
      if (remembered && remembered === historySecs) emptyLoadBtn.title = 'The window you loaded last time, in this browser';
      else emptyLoadBtn.removeAttribute('title');
    }
    // The first button offers this window; the quick list offers the others.
    document.querySelectorAll('[data-ix-quick]').forEach(function (b) {
      b.hidden = parseInt(b.getAttribute('data-ix-quick'), 10) === historySecs;
    });
  }

  function setHistoryBusy(busy) {
    for (var i = 0; i < historyBtns.length; i++) historyBtns[i].disabled = busy;
    if (emptyLoadBtn) emptyLoadBtn.disabled = busy;
    if (olderBtn) olderBtn.disabled = busy;
  }

  function showHistoryStatus(message, tone) {
    if (historyStatus) historyStatus.textContent = message;
    if (historyFeedback) {
      historyFeedback.hidden = !message;
      historyFeedback.setAttribute('data-tone', tone || 'neutral');
    }
  }

  function loadHistory(continueWindow) {
    if (continueWindow && !cursor) return;
    var label = historyLabel();
    var url;
    if (continueWindow) {
      url = '/console/interactions?format=json&afterTs=' + encodeURIComponent(cursor.afterTs) +
        '&before=' + encodeURIComponent(cursor.id) + '&beforeTs=' + encodeURIComponent(cursor.ts);
    } else {
      var secs = historySecs;
      if (WINDOWS.indexOf(secs) === -1) {
        showHistoryStatus('Choose a window to load', 'danger');
        return;
      }
      remembered = secs;
      window.IX.rememberWindow(secs);
      syncHistoryChoice();
      url = '/console/interactions?format=json&history=' + encodeURIComponent(String(secs));
    }

    setHistoryBusy(true);
    showHistoryStatus(continueWindow ? 'Loading older events…' : 'Loading ' + label + '…', 'neutral');
    fetch(url, { headers: { Accept: 'application/json' } })
      .then(function (r) {
        if (!r.ok) throw new Error('history request failed');
        return r.json();
      })
      .then(function (data) {
        var list = data.rows || [];
        var unique = list.filter(function (d) { return !rows[d.id]; });
        maxRows += unique.length;
        unique.forEach(insert);
        cursor = data.nextTs && data.afterTs
          ? { ts: data.nextTs, id: data.nextId, afterTs: data.afterTs }
          : null;
        if (unique.length) {
          showHistoryStatus(continueWindow
            ? 'Loaded ' + unique.length + ' older event' + (unique.length === 1 ? '' : 's')
            : 'Loaded ' + unique.length + ' event' + (unique.length === 1 ? '' : 's') + ' from ' + label, 'ok');
        } else if (cursor) {
          showHistoryStatus('No visible events in this batch; more remain', 'neutral');
        } else {
          showHistoryStatus(continueWindow ? 'That window is fully loaded' : 'Nothing more happened in ' + label, 'neutral');
        }
        refreshTabs();
        updateEmpty();
        setHistoryBusy(false);
      })
      .catch(function () {
        showHistoryStatus('Could not load earlier events; live streaming is unchanged', 'danger');
        setHistoryBusy(false);
      });
  }

  // --- Gap-fill each time the stream opens: newest first, back to the last row seen ---
  // The stream is let go while the page is out of sight (below), so a gap can
  // be long: one ascending page from the last row seen would bring back the
  // oldest rows missed and leave a hole before the newest. The feed keeps at
  // most maxRows, so the gap-fill asks for the newest rows at or after the
  // last one seen (afterTs bounds every page; a row already shown is skipped)
  // and pages back toward it, until it gets there or has a feed's worth. A
  // newer gap-fill ends an older one's paging.
  var filling = 0;
  function gapFill() {
    if (!last) return;
    var mine = ++filling, since = last.ts, got = 0;
    function page(before) {
      var url = '/console/interactions?format=json&afterTs=' + encodeURIComponent(since);
      if (before) url += '&before=' + encodeURIComponent(before.id) + '&beforeTs=' + encodeURIComponent(before.ts);
      fetch(url, { headers: { Accept: 'application/json' } })
        .then(function (r) { if (!r.ok) throw new Error('gap-fill failed'); return r.json(); })
        .then(function (data) {
          if (mine !== filling) return;
          var list = data.rows || [];
          list.forEach(handleLive);
          got += list.length;
          refreshTabs(); updateEmpty();
          if (data.nextTs && data.nextId && got < maxRows) page({ ts: data.nextTs, id: data.nextId });
        })
        .catch(function () {});
    }
    page(null);
  }

  // Start with the live stream only. The page-load timestamp anchors gap-fill,
  // so reconnect recovery never pulls in events from before the user arrived.
  // As the layout's stream does, this one is held only while the page is in
  // sight, one at a time: a held stream keeps one of the few connections a
  // browser opens to the console. Hidden for STREAM_GRACE (the layout's
  // length), the page lets it go; put into the back/forward cache, at once.
  // Shown again, it opens again, gap-filled. Letting it go leaves the live dot
  // as it was: the stream opens again the moment the page is shown.
  var STREAM_GRACE = 10000;
  var es = null;
  var hideTimer = null;
  // A stream the browser gave up on (CLOSED) is no stream: connect replaces it.
  function streaming() { return !!es && es.readyState !== EventSource.CLOSED; }
  function connect() {
    if (streaming()) return;
    if (es) es.close();
    es = new EventSource('/console/events?feed=interactions');
    es.onopen = function () {
      if (liveEl) liveEl.classList.remove('off');
      gapFill();
    };
    es.onmessage = function (ev) {
      var d; try { d = JSON.parse(ev.data); } catch (e) { return; }
      handleLive(d);
    };
    es.onerror = function () { if (liveEl) liveEl.classList.add('off'); };
  }
  function letGo() {
    if (hideTimer) { clearTimeout(hideTimer); hideTimer = null; }
    if (!es) return;
    es.close(); es = null;
  }
  function rest() {
    if (hideTimer || !es) return;
    hideTimer = setTimeout(function () { hideTimer = null; if (document.hidden) letGo(); }, STREAM_GRACE);
  }
  function wake() {
    if (hideTimer) { clearTimeout(hideTimer); hideTimer = null; }
    if (!document.hidden) connect();
  }
  if (window.EventSource) {
    if (!document.hidden) connect();
    document.addEventListener('visibilitychange', function () { if (document.hidden) rest(); else wake(); });
    window.addEventListener('pagehide', letGo);
    window.addEventListener('pageshow', function (e) { if (e.persisted) wake(); });
  } else if (liveEl) {
    liveEl.classList.add('off');
  }

  pauseBtn.onclick = function () {
    paused = !paused;
    if (!paused) flushBuffer();
    reflectBuffer();
  };
  // loadWindow loads one window of earlier events: a choice of the Load
  // earlier menu, or one of the empty state's buttons.
  function loadWindow(secs) {
    if (WINDOWS.indexOf(secs) === -1) return;
    historySecs = secs;
    if (historyMenu) historyMenu.open = false;
    loadHistory(false);
  }
  for (var hb = 0; hb < historyBtns.length; hb++) {
    historyBtns[hb].onclick = function () { loadWindow(parseInt(this.getAttribute('data-ix-window'), 10)); };
  }
  if (emptyLoadBtn) emptyLoadBtn.onclick = function () { loadWindow(historySecs); };
  // One-click alternatives in the empty state: "is anything happening?"
  // never needs the menu first.
  document.querySelectorAll('[data-ix-quick]').forEach(function (b) {
    b.onclick = function () { loadWindow(parseInt(b.getAttribute('data-ix-quick'), 10)); };
  });
  // Keep the session ordering fresh as live events age and arrive.
  setInterval(function () { if (order.length) refreshTabs(); }, 15000);
  if (olderBtn) olderBtn.onclick = function () { loadHistory(true); };
  feed.addEventListener('toggle', function () {
    if (!paused && !anyOpen()) flushBuffer();
  }, true);

  // The newest few interactions the server rendered with the page: history
  // like any other, so they sit under the divider and live rows go above.
  var preload = document.getElementById('ix-preload');
  if (preload) {
    var seed = [];
    try { seed = JSON.parse(preload.textContent || 'null') || []; } catch (e) { seed = []; }
    seed.forEach(insert);
  }

  syncHistoryChoice();
  refreshTabs();
  updateEmpty();
})();
