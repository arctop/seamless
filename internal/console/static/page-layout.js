(function () {
  // Static "live" pills (Knowledge sky, Projects topbar). #ix-live is excluded --
  // the Interactions screen drives it from its own feed=interactions stream.
  // Re-queried each call (not cached): the topbar lives inside .main, so a morph
  // can replace these nodes and a held reference would go stale.
  var connected = false;
  function setLive(on) { document.querySelectorAll('.topbar .live:not(#ix-live)').forEach(function (p) { p.classList.toggle('off', !on); }); }
  if (!window.EventSource) { setLive(false); return; }
  var pill = document.getElementById('live-pill');
  var toast = document.getElementById('live-toast');
  // Both wordmarks carry the orb, and the phone bar's comes first in the
  // document (hidden on desktop), so light them all rather than the first match.
  // The orb rests while connected, so a dropped stream shows as .off (dimmed)
  // rather than as the absence of motion.
  var orbs = document.querySelectorAll('a.brand .dot');
  function setOrb(on) { orbs.forEach(function (o) { o.classList.toggle('on', on); o.classList.toggle('off', !on); }); }

  var n = 0;            // qualifying events since the last applied refresh
  var pending = false;  // a refresh is due but was deferred to a safe moment
  var busy = false;     // a fetch is in flight
  var again = false;    // events arrived mid-fetch -> refresh once more after
  var debounce = null;

  /* What this page shows (screen_events.go). The stream names each sorted
       event's group on its row, and the page's main element the groups that
       change nothing on it (data-live-quiet): the page is not drawn again
       for those. navigation.js reads the list (watch) from the view shown,
       and while the address and the view disagree every event counts. The
       sidebar's badges come on the stream (watch.join, below). */
  var watch = window.SeamConsole && window.SeamConsole.watch();

  function fieldFocused() { var a = document.activeElement; return !!(a && a.matches && a.matches('input, textarea, select, [contenteditable=""], [contenteditable="true"]')); }
  function selecting() { var s = window.getSelection && window.getSelection(); return !!(s && s.type === 'Range' && String(s).trim()); }
  function paneOpen() { return !!document.querySelector('.list-detail-split.detail-open'); }
  function cmdkOpen() { var c = document.getElementById('cmdk'); return !!(c && !c.hidden); }
  // Safe to swap content out from under the user right now?
  function safe() { return !document.hidden && !fieldFocused() && !selecting() && !paneOpen() && !cmdkOpen(); }

  // A catch-up (below) counts no events of its own: it only knows some may
  // have gone by while the stream was down.
  function showPill() { if (!pill) return; pill.textContent = (n ? n + ' update' + (n > 1 ? 's' : '') : 'may be out of date') + ' · tap to refresh'; pill.hidden = false; }
  function hidePill() { if (pill) pill.hidden = true; }
  // The toast and its timer are navigation.js's (SeamConsole.flash, tell):
  // what an event says here waits there while a toast is up, so it never
  // takes an Undo down.
  function tell(event) { if (window.SeamConsole) window.SeamConsole.tell(event); }
  // An event the owner should read of: fixed words and the screen that acts
  // on it, never the event's own text. What waits on the owner is no event
  // here: attention.js says it from the badges' counts.
  var ASKS = {
    'agent.mishap': { text: 'An agent reported a mishap.', href: '/console/mishaps', label: 'Review mishaps' }
  };

  // A refresh with no answer after LIVE_TIMEOUT is given up. Its fetch waits
  // for one of the few connections a browser opens to the console, and while
  // every one is held it waits forever (measured in Chrome with six console
  // tabs open). Given up, it leaves the pill, as any refresh that fails does.
  // A live answer takes well under a second; 15 s is far past a slow one.
  var LIVE_TIMEOUT = 15000;
  // manual: the owner tapped the pill. Only that refresh says "Updated": one
  // the stream starts changes the page in place without a word, or every
  // event an agent records would flash a toast at the owner.
  function apply(manual) {
    if (busy) { again = true; return; }
    busy = true;
    var began = Date.now();
    // The page names the server-versioned views it holds (the Knowledge sky's chart),
    // so the answer carries only what changed in them.
    var headers = { 'X-Seam-Live': '1' };
    if (window.SeamConsole) window.SeamConsole.heldViews(headers);
    var view = location.pathname + location.search;
    var stop = window.AbortController ? new AbortController() : null;
    var limit = stop ? setTimeout(function () { stop.abort(); }, LIVE_TIMEOUT) : null;
    fetch(location.href, { credentials: 'same-origin', headers: headers, signal: stop ? stop.signal : undefined })
      .then(function (r) { if (!r.ok) throw new Error('http ' + r.status); return r.text(); })
      .then(function (html) {
        // An answer about the view the page showed before an in-place load
        // says nothing of the one it shows now: ask again.
        if (location.pathname + location.search !== view) { again = true; return; }
        var doc = new DOMParser().parseFromString(html, 'text/html');
        if (!doc.querySelector('.sidebar')) {
          // Authentication is a real view transition, not a data refresh.
          location.assign('/console/login?next=' + encodeURIComponent(location.pathname + location.search));
          return;
        }
        if (!window.SeamConsole || !window.SeamConsole.patchPage(doc, 'live')) throw new Error('invalid console document');
        setLive(connected); // the morph may have swapped the topbar's live indicator
        n = 0; pending = false; hidePill();
        if (manual === true && toast && toast.hidden) tell({ text: 'Updated' }); // any other line is worth more
        // strip enter/pulse markers once their animations have played (longest
        // is the count pulse at 450ms) so nothing replays on a later reveal
        setTimeout(function () {
          document.querySelectorAll('.live-in, nav.nav .count.bump').forEach(function (el) { el.classList.remove('live-in', 'bump'); });
        }, 600);
      })
      .catch(function (error) {
        // The page did not hold what the answer was drawn against; it has
        // forgotten its held views, so the next refresh is answered whole.
        if (window.SeamConsole && window.SeamConsole.stale(error)) { again = true; return; }
        pending = true; showPill(); // failed or given up: leave the manual affordance
      })
      .finally(function () { if (limit) clearTimeout(limit); busy = false; rested = Date.now() + Math.max(LIVE_REST, LIVE_SHARE * (Date.now() - began)); if (again) { again = false; schedule(); } });
  }
  // A refresh the stream starts waits for the burst of writes to end (700 ms,
  // LIVE_WAIT at most), rests in proportion to what the last one cost (a busy
  // server's page is not drawn without end), and never lands under a hand
  // that scrolls or presses.
  var LIVE_REST = 2000, LIVE_SHARE = 8, LIVE_WAIT = 4000, LIVE_HAND = 600;
  var rested = 0, first = 0, hand = 0;
  ['wheel', 'touchmove', 'pointerdown'].forEach(function (type) { window.addEventListener(type, function () { hand = Date.now(); }, { passive: true, capture: true }); });
  function still() { return Date.now() - hand >= LIVE_HAND; }
  function trigger() {
    if (!still()) { debounce = setTimeout(trigger, LIVE_HAND); return; }
    first = 0;
    if (safe()) apply(); else { pending = true; showPill(); }
  }
  function schedule() {
    var now = Date.now();
    if (debounce) clearTimeout(debounce);
    first = first || now;
    debounce = setTimeout(trigger, Math.max(0, rested - now, Math.min(700, first + LIVE_WAIT - now)));
  }

  // One stream per page at a time, and only while the page is in sight. The
  // console is served over plain http, where a browser opens only a few
  // connections to it (six in Chrome) and each open stream keeps one: with
  // six console tabs open, every other request waited for a connection
  // forever (measured in Chrome). So a page hidden for STREAM_GRACE lets its
  // stream go, and a page put into the back/forward cache lets it go at once;
  // a quick look at another tab keeps it. Shown again, the page opens a new
  // stream and, once it is open, catches up once, since events went by unseen
  // meanwhile; so does a stream the browser had to open again after an error.
  // Letting a stream go leaves the orb and the live dots as they were.
  var STREAM_GRACE = 10000;
  var es = null;
  var hideTimer = null;
  var missed = false; // events may have gone by unseen: catch up once the stream opens
  // A stream the browser gave up on (CLOSED) is no stream: connect replaces it.
  function streaming() { return !!es && es.readyState !== EventSource.CLOSED; }
  function connect() {
    if (streaming()) return;
    if (es) es.close();
    es = new EventSource('/console/events');
    es.onopen = function () {
      connected = true; setOrb(true); setLive(true);
      if (missed) { missed = false; catchUp(); }
    };
    /* Every stream opens by naming the daemon's build (sse.go): one the tab
         reconnected to after an upgrade names the new one, on every page,
         whether or not the page fetches anything on its own (build.js). */
    es.addEventListener('build', function (ev) {
      if (window.SeamConsole && window.SeamConsole.noticeBuild) window.SeamConsole.noticeBuild(ev.data);
    });
    /* The stream's two page frames (sse.go), read in navigation.js: the
         sidebar's badges, applied on every page, and what was recorded
         lately, from which it works out how many kinds of news this document
         missed because it was drawn before them. It hands the count here,
         once per document, on the first stream it joins: they count as events
         just heard. Later streams are the gap's (missed, above). */
    if (watch) watch.join(es, function (late) { n += late; schedule(); });
    es.onmessage = function (ev) {
      // Ignore transport-level rows (tool.call / hook.prompt): those live on the
      // Interactions screen and would fire a refresh on every tool call. A page
      // whose whole point is the transport pulse (Now) opts back in via
      // window.SEAM_LIVE_ALL_KINDS; the debounce still coalesces the bursts.
      try {
        var d = JSON.parse(ev.data), k = d.kind;
        // Every event, transport included, goes to the shell's ambient layer (the
        // Seam, the sky's activity level) over this one stream -- never a second
        // EventSource.
        document.dispatchEvent(new CustomEvent('seam:event', { detail: d }));
        if ((k === 'tool.call' || k === 'hook.prompt') && !window.SEAM_LIVE_ALL_KINDS) return;
        // Momentum payoff moment: one quiet toast line, only while the console
        // happens to be open. The event's summary already carries the copy.
        if (k === 'memory.first_reuse' && d.summary) tell({ text: d.summary });
        // A newer release was seen ("Seamless v0.7.3 is available ..."): the
        // summary is built server-side from the parsed version, never from the
        // release's own text (eventSummary).
        if (k === 'update.available' && d.summary) tell({ text: d.summary });
        if (Object.prototype.hasOwnProperty.call(ASKS, k)) tell(ASKS[k]);
      } catch (e) {}
      // Pages that own their liveness (live feeds, forms, JS-built islands) opt out
      // via window.SEAM_NO_LIVE_REFRESH. Checked lazily so per-page scripts (which
      // run after this one) have set the flag by the time the first event lands.
      if (window.SEAM_NO_LIVE_REFRESH) return;
      // An event of a group this page does not show changes nothing here.
      if (watch && !watch.shows(d)) return;
      n++; schedule();
    };
    es.onerror = function () { connected = false; setOrb(false); setLive(false); missed = true; };
  }
  function letGo() {
    if (hideTimer) { clearTimeout(hideTimer); hideTimer = null; }
    if (!es) return;
    es.close(); es = null; missed = true;
  }
  // rest starts the grace as the page is hidden; wake ends it, and opens the
  // stream again, as the page is shown.
  function rest() {
    if (hideTimer || !es) return;
    hideTimer = setTimeout(function () { hideTimer = null; if (document.hidden) letGo(); }, STREAM_GRACE);
  }
  function wake() {
    if (hideTimer) { clearTimeout(hideTimer); hideTimer = null; }
    if (!document.hidden) connect();
  }
  // The catch-up, once the stream is open again. A page script that keeps its
  // own view live (SEAM_NO_LIVE_REFRESH) can redraw itself on
  // seam:stream-resumed; any other page refreshes once, through trigger, so
  // it waits for the same safe moment as any live refresh, with no toast.
  function catchUp() {
    if (watch) watch.caughtUp(); // nothing left to learn from the stream's opening frame
    document.dispatchEvent(new CustomEvent('seam:stream-resumed'));
    if (window.SEAM_NO_LIVE_REFRESH) return;
    trigger();
  }
  // A page opened out of sight (a tab opened in the background) connects once
  // it is shown.
  if (document.hidden) missed = true; else connect();
  document.addEventListener('visibilitychange', function () { if (document.hidden) rest(); else wake(); });
  window.addEventListener('pagehide', letGo);
  window.addEventListener('pageshow', function (e) { if (e.persisted) wake(); });

  // A view swapped in place of the one shown (navigation.js, seam:view) is
  // as the server just drew it: what was counted or put off for the view
  // before it is dropped, and the stream stays as it is. When the stream
  // said something that view may lack, navigation.js says so (seam:catch-up)
  // and the view is drawn again once, like for an event just heard.
  document.addEventListener('seam:view', function () {
    n = 0; pending = false; hidePill(); rested = first = 0;
    if (debounce) { clearTimeout(debounce); debounce = null; }
    setLive(connected);
  });
  document.addEventListener('seam:catch-up', function () {
    if (window.SEAM_NO_LIVE_REFRESH) return;
    n++; schedule();
  });

  // Flush a deferred refresh once the moment turns safe again (tab refocus, pane
  // or palette close, selection cleared). Cheap poll, decoupled from those events.
  setInterval(function () { if (pending && !busy && still() && safe()) apply(); }, 1500);
  if (pill) pill.onclick = function () { apply(true); };
})();
(function () {
  /* Whole-row clicks: a .row-link[data-href] row (a project's tabs, Sessions, Search, Mishaps, a plan's steps in the reading
     panel) opens what it names. An item reads in the panel (static/panel.js:
     SeamPanel.open answers false for anything it does not read); anything
     else opens as its page. Inner links, buttons and forms act on their own,
     and a row inside the Diary's or Interactions' detail split is the
     split's (below). data-peek is only a hint: the row's href decides. */
  document.addEventListener('click', function (e) {
    if (e.defaultPrevented) return;
    var row = e.target.closest ? e.target.closest('.row-link[data-href]') : null;
    if (!row || row.closest('.list-detail-split')) return;
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
    if (e.target.closest('a, button, form, summary')) return; // links, actions, folds: as usual
    var sel = window.getSelection && window.getSelection();
    if (sel && sel.type === 'Range' && sel.toString()) return;
    var href = row.getAttribute('data-href');
    if (window.SeamPanel && window.SeamPanel.open(href, row)) return;
    window.SeamConsole.go(href);
  });
})();
(function () {
  /* Detail split: the Diary and Interactions keep a pane of their own beside
     the list (every other screen reads in the panel, static/panel.js). Inside
     the .list-detail-split, a [data-peek] row/link loads the entity's fragment
     (?peek=1) into #detail-pane. The clicked row is marked
     .selected/aria-current; a #peek= hash and one history entry make Back
     deselect, while links in the pane drill into it (each a new entry, so Back
     steps back through them). A history entry the reading panel owns
     (state.seamPanel) is the panel's, never the pane's. Inert unless the page
     has the split. */
  // Nodes are looked up each time: a refresh in place may have replaced them.
  function split() { return document.querySelector('.list-detail-split'); }
  function pane() { return document.getElementById('detail-pane'); }
  function pbody() { var p = pane(); return p ? p.querySelector('.detail-pane-body') : null; }
  var lastTrigger = null; // element to restore focus to on deselect
  var pushed = false;     // true once we own a browser-history entry for the pane

  function peekURL(href) { return href + (href.indexOf('?') >= 0 ? '&' : '?') + 'peek=1'; }
  function targetHref(el) {
    if (el.getAttribute('href')) return el.getAttribute('href');
    var h = el.closest('[data-href]');
    return h ? h.getAttribute('data-href') : null;
  }
  function mark(href) {
    var s = split();
    if (!s) return;
    s.querySelectorAll('.row-link.selected').forEach(function (r) {
      r.classList.remove('selected'); r.removeAttribute('aria-current');
    });
    if (!href) return;
    s.querySelectorAll('.row-link[data-href]').forEach(function (r) {
      if (r.getAttribute('data-href') === href) { r.classList.add('selected'); r.setAttribute('aria-current', 'true'); }
    });
  }
  // Opening the pane caps the list into a box of its own, which starts
  // scrolled to its top: the item just clicked, far down a long list or a
  // day's entry, would jump out of sight. anchorOf notes where it sits on
  // screen before the pane opens, and restore scrolls the box to put it back
  // there (or as near as the box allows).
  function anchorOf(el) {
    if (!el || !el.isConnected) return null;
    var lp = el.closest('.list-pane');
    return lp ? { el: el, lp: lp, top: el.getBoundingClientRect().top } : null;
  }
  function restore(k) {
    if (!k || !k.el.isConnected || k.lp.scrollHeight <= k.lp.clientHeight) return;
    var box = k.lp.getBoundingClientRect(), r = k.el.getBoundingClientRect();
    var lo = Math.max(box.top, 0) + 8, hi = Math.min(box.bottom, window.innerHeight) - r.height - 8;
    k.lp.scrollTop += r.top - Math.max(lo, Math.min(k.top, hi));
  }
  // Only the newest read is drawn: none after the pane closed or its view was left.
  var asked = 0;
  function load(href) {
    var mine = ++asked, view = window.SeamConsole.view();
    return fetch(peekURL(href), { signal: view }).then(function (r) {
      if (!r.ok) throw new Error('http ' + r.status);
      return r.text();
    }).then(function (html) {
      var b = pbody(), p = pane(), s = split();
      if (!b || !p || !s || mine !== asked) return;
      b.innerHTML = html;
      if (window.IX) window.IX.enhance(b);
      var openLink = p.querySelector('.detail-open');
      if (openLink) openLink.setAttribute('href', href);
      var keep = p.hidden ? anchorOf(lastTrigger) : null;
      p.hidden = false;
      s.classList.add('detail-open');
      restore(keep);
      b.scrollTop = 0;
    }).catch(function () {
      if (view.aborted || mine !== asked) return;
      if (window.SeamConsole) window.SeamConsole.flash('Could not update the detail view. The current data is unchanged.', 'error');
    });
  }
  function teardown() {
    asked++;
    var p = pane(), s = split(), b = pbody();
    if (p) p.hidden = true;
    if (s) s.classList.remove('detail-open');
    if (b) b.innerHTML = '';
    mark(null);
    pushed = false;
    if (lastTrigger && typeof lastTrigger.focus === 'function') { try { lastTrigger.focus(); } catch (e) {} }
    lastTrigger = null;
  }
  // open loads a fresh selection. From the list: push one entry (first open) or
  // replace it (switching rows) so Back deselects. From inside the pane (a drill):
  // always push, so Back returns to the previous item.
  function open(href, drill) {
    if (!href) return;
    var wasHidden = pane().hidden;
    load(href);
    mark(href);
    var hash = '#peek=' + encodeURIComponent(href);
    try {
      if (wasHidden) { history.pushState({ peek: 1 }, '', hash); pushed = true; }
      else if (drill) { history.pushState({ peek: 1 }, '', hash); }
      else { history.replaceState({ peek: 1 }, '', hash); }
    } catch (e) {}
  }
  // requestClose is the user-initiated deselect (X / Escape). Step history back if
  // we pushed (popstate then tears down); otherwise strip the deep-link hash.
  function requestClose() {
    if (pushed) { history.back(); return; }
    if (location.hash.indexOf('#peek=') === 0) {
      try { history.replaceState(null, '', location.pathname + location.search); } catch (e) {}
    }
    teardown();
  }

  function panelEntry() { return !!(history.state && history.state.seamPanel); }

  document.addEventListener('click', function (e) {
    if (e.defaultPrevented) return;
    var closeHit = e.target.closest ? e.target.closest('.detail-close') : null;
    if (closeHit) { e.preventDefault(); requestClose(); return; }
    var peek = e.target.closest ? e.target.closest('[data-peek]') : null;
    if (peek && !peek.closest('.list-detail-split')) peek = null; // outside the split: the reading panel's
    if (peek) {
      if (e.metaKey || e.ctrlKey || e.shiftKey || e.button === 1) return; // modified click -> new tab
      if (e.target.closest('button, form')) return;                       // inline actions act normally
      var plainLink = e.target.closest('a[href]');
      if (plainLink && !plainLink.hasAttribute('data-peek')) return;      // a plain link navigates
      var href = targetHref(peek);
      if (!href) return;
      e.preventDefault();
      lastTrigger = e.target.closest('a[href]') || peek;
      open(href, !!e.target.closest('#detail-pane'));
      return;
    }
    var row = e.target.closest ? e.target.closest('.row-link[data-href]') : null;
    var s = split();
    if (!row || !s || !s.contains(row)) return;
    if (e.target.closest('a, button')) return;
    var sel = window.getSelection && window.getSelection();
    if (sel && sel.type === 'Range' && sel.toString()) return;
    window.SeamConsole.go(row.getAttribute('data-href'));
  });

  window.SeamKeys.scope({ name: 'pane', rank: 10, kind: 'esc', isOpen: function () { var p = pane(); return !!p && !p.hidden; }, close: requestClose });
  // Browser Back/Forward: reflect the URL's #peek= state in the pane.
  window.addEventListener('popstate', function () {
    if (panelEntry() || !split() || !pane()) return;
    var mm = location.hash.match(/^#peek=(.+)$/);
    if (mm) { var hp = decodeURIComponent(mm[1]); pushed = true; load(hp); mark(hp); }
    else { asked++; var p = pane(); if (p && !p.hidden) teardown(); }
  });
  // Deep-link on load: adopt the current #peek without pushing (Back leaves the
  // page rather than reopening), matching a shared/bookmarked detail URL.
  // A view swapped in place (seam:view) is adopted the same way: the pane
  // of the view before it went with that view.
  function adopt() {
    pushed = false;
    lastTrigger = null;
    var m = panelEntry() || !split() || !pane() ? null : location.hash.match(/^#peek=(.+)$/);
    if (m) {
      try { var h0 = decodeURIComponent(m[1]); load(h0); mark(h0); } catch (e) {}
    }
  }
  adopt();
  document.addEventListener('seam:view', adopt);
})();
(function () {
  var btn = document.getElementById('theme-toggle');
  var root = document.documentElement;
  var osDark = window.matchMedia ? window.matchMedia('(prefers-color-scheme: dark)') : null;
  // The choice is 'system' (nothing stored, no data-theme: follow the OS),
  // 'light', or 'dark'; the theme on screen is the choice, or the OS's.
  function choice() {
    var t = root.getAttribute('data-theme');
    return t === 'dark' || t === 'light' ? t : 'system';
  }
  function effective() {
    var c = choice();
    if (c !== 'system') return c;
    return osDark && osDark.matches ? 'dark' : 'light';
  }
  // The affordance is a fixed-size icon button, so its state lives in the label
  // rather than in visible text -- nothing reflows when the theme flips. Under
  // System a click picks the theme opposite the OS's, and the label says so.
  function label() {
    if (!btn) return;
    var next = effective() === 'dark' ? 'Light theme' : 'Dark theme';
    if (choice() === 'system') next += effective() === 'dark' ? ' instead of the system\u2019s dark' : ' instead of the system\u2019s light';
    btn.setAttribute('aria-label', next);
    btn.setAttribute('title', next);
  }
  label();
  function announce() {
    document.dispatchEvent(new CustomEvent('seam:theme', { detail: { theme: choice(), effective: effective() } }));
  }
  // One setter for the per-browser theme, shared with Settings -> Experience,
  // so the toggle and the radios can never disagree: both write through here
  // and both listen for seam:theme. 'system' forgets the choice.
  function set(theme) {
    if (theme === 'system') {
      root.removeAttribute('data-theme');
      try { localStorage.removeItem('seamless-theme'); } catch (e) {}
    } else if (theme === 'dark' || theme === 'light') {
      root.setAttribute('data-theme', theme);
      try { localStorage.setItem('seamless-theme', theme); } catch (e) {}
    } else {
      return;
    }
    label();
    announce();
  }
  window.SeamTheme = { set: set, choice: choice, effective: effective };
  if (btn) btn.onclick = function () { set(effective() === 'dark' ? 'light' : 'dark'); };
  // Under System the OS can switch while the page is open: the stylesheet
  // follows by itself; the label and the listeners follow here.
  if (osDark) {
    var onOS = function () { if (choice() === 'system') { label(); announce(); } };
    if (osDark.addEventListener) osDark.addEventListener('change', onOS);
    else if (osDark.addListener) osDark.addListener(onOS);
  }
})();
(function () {
  /* Quick-copy: document-level delegation on .copy-btn[data-copy], so it keeps
     working after the reading panel or a detail pane swaps its content. Copies
     the FULL value, flashes a check for ~1s, and stops propagation so the row
     is not selected too. A task's id chip (shell.js's Work rows) is asked
     first, and told after: an id this browser already copied, with no claim on
     its task yet, shows that instead. A button that names what it copies gets
     its own label back after the flash. */
  function flash(btn) {
    var label = btn.getAttribute('aria-label');
    if (label && label !== 'Copied') btn.seamCopyLabel = label;
    btn.classList.add('copied');
    btn.setAttribute('aria-label', 'Copied');
    setTimeout(function () {
      btn.classList.remove('copied');
      btn.setAttribute('aria-label', btn.seamCopyLabel || 'Copy');
    }, 1100);
  }
  // fallbackCopy copies where the page has no clipboard API (plain http from
  // another computer), and answers whether it did. The focus stays where it was.
  function fallbackCopy(text) {
    var ok = false;
    var at = document.activeElement;
    var ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.top = '-1000px';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    try { ok = document.execCommand('copy'); } catch (e) {}
    document.body.removeChild(ta);
    if (at && at.focus) at.focus({ preventScroll: true });
    return ok;
  }
  document.addEventListener('click', function (e) {
    var btn = e.target.closest ? e.target.closest('.copy-btn[data-copy]') : null;
    if (!btn) return;
    e.preventDefault();
    e.stopPropagation();
    var rows = window.SeamRows;
    if (rows && rows.holds(btn)) return;
    copy(btn.getAttribute('data-copy'), function () { flash(btn); if (rows) rows.copied(btn); });
  });
  // copy puts text on the clipboard and calls done once it is there, or says
  // that it is not. The palette copies an id through it too.
  function copy(text, done) {
    var fallback = function () {
      if (fallbackCopy(text)) done();
      else if (window.SeamConsole) window.SeamConsole.flash('Could not copy. The clipboard is unchanged.', 'error');
    };
    if (navigator.clipboard && navigator.clipboard.writeText) navigator.clipboard.writeText(text).then(done, fallback);
    else fallback();
  }
  if (window.SeamConsole) window.SeamConsole.copy = copy;
})();
